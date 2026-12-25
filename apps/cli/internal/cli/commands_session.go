package cli

import (
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func parseRecordingMetaResponse(body []byte) *client.RecordingMeta {
	var wrapper struct {
		Recording *client.RecordingMeta `json:"recording"`
	}
	if json.Unmarshal(body, &wrapper) == nil && wrapper.Recording != nil && wrapper.Recording.ID != "" {
		return wrapper.Recording
	}
	var m client.RecordingMeta
	if json.Unmarshal(body, &m) == nil && m.ID != "" {
		return &m
	}
	return nil
}

func runStop(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit := ""
	if len(args.Positionals) > 0 {
		if args.Positionals[0] == "" {
			return fail(stderr, "session id is required. Usage: mote stop [sessionId]")
		}
		explicit = args.Positionals[0]
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	forget := args.truthyFlag("forget")
	waitUpload := args.boolFlag("wait-upload")
	timeoutSec := 120
	if rawTimeout, ok := args.stringFlag("timeout"); ok {
		if parsed, parseErr := strconv.Atoi(strings.TrimSpace(rawTimeout)); parseErr == nil && parsed > 0 {
			timeoutSec = parsed
		}
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	var chosenHost client.Host
	var raw json.RawMessage
	var err error
	if forget {
		chosenHost, raw, err = client.RequestOnHosts(hosts, "DELETE", sessionID, "?forget=true", nil, 30_000)
	} else {
		chosenHost, raw, err = client.RequestOnHosts(hosts, "POST", sessionID, "/stop", map[string]any{}, 30_000)
	}
	if err != nil {
		return client.FailError(stderr, err)
	}

	// Check finalized recording metadata for silent video failures or --wait-upload.
	var recMeta *client.RecordingMeta
	if !forget && chosenHost.URL != "" {
		recURL := strings.TrimRight(chosenHost.URL, "/") + "/api/recordings/" + url.PathEscape(sessionID)
		fetchRecMeta := func() *client.RecordingMeta {
			body, getErr := client.RequestJSON("GET", recURL, nil, 15_000, chosenHost.Token)
			if getErr != nil {
				return nil
			}
			return parseRecordingMetaResponse(body)
		}
		recMeta = fetchRecMeta()
		if waitUpload {
			deadline := time.Now().Add(time.Duration(timeoutSec) * time.Second)
			notFoundDeadline := time.Now().Add(10 * time.Second)
			if notFoundDeadline.After(deadline) {
				notFoundDeadline = deadline
			}
			for time.Now().Before(deadline) {
				if recMeta == nil {
					if !time.Now().Before(notFoundDeadline) {
						break
					}
				} else if recMeta.StorageState != "uploading" {
					break
				}
				time.Sleep(1500 * time.Millisecond)
				if m := fetchRecMeta(); m != nil {
					recMeta = m
				}
			}
		}
		if recMeta != nil {
			if recMeta.ViewURL == "" {
				recMeta.ViewURL = client.ViewerBaseURL(chosenHost.URL, getenv) + "/" + client.ViewerDomain(chosenHost.URL) + "/recordings/" + url.PathEscape(recMeta.ID)
			}
			if !recMeta.HasVideo || recMeta.VideoError != "" {
				reason := recMeta.VideoError
				if reason == "" {
					reason = "no video was saved"
				}
				fmt.Fprintf(stderr, "warning: recording %s finished without video (%s)\n", recMeta.ID, reason)
			}
			if errMsg := recMeta.UploadError; errMsg != "" {
				fmt.Fprintf(stderr, "warning: recording %s upload failed (%s)\n", recMeta.ID, errMsg)
			} else if recMeta.StorageError != "" {
				fmt.Fprintf(stderr, "warning: recording %s upload failed (%s)\n", recMeta.ID, recMeta.StorageError)
			}
		}
	}

	switch outputFormat {
	case formatJSON:
		if waitUpload && recMeta != nil {
			var stopObj map[string]any
			if json.Unmarshal(raw, &stopObj) == nil && stopObj != nil {
				stopObj["recording"] = recMeta
				stopObj["hasVideo"] = recMeta.HasVideo
				stopObj["storageState"] = recMeta.StorageState
				stopObj["videoError"] = recMeta.VideoError
				uploadErr := recMeta.UploadError
				if uploadErr == "" {
					uploadErr = recMeta.StorageError
				}
				stopObj["uploadError"] = uploadErr
				stopObj["viewUrl"] = recMeta.ViewURL
				if enriched, mErr := json.Marshal(stopObj); mErr == nil {
					client.PrintJSON(stdout, enriched)
					break
				}
			}
		}
		client.PrintJSON(stdout, raw)
	case formatToon:
		var payload struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		}
		if json.Unmarshal(raw, &payload) == nil && payload.ID != "" {
			fmt.Fprintf(stdout, "id: %s\n", payload.ID)
			if payload.Status != "" {
				fmt.Fprintf(stdout, "status: %s\n", payload.Status)
			}
		} else {
			fmt.Fprintf(stdout, "sessionId: %s\nstatus: stopped\n", sessionID)
		}
		if waitUpload && recMeta != nil {
			fmt.Fprintf(stdout, "hasVideo: %t\nstorageState: %s\n", recMeta.HasVideo, recMeta.StorageState)
			if recMeta.ViewURL != "" {
				fmt.Fprintf(stdout, "viewUrl: %s\n", recMeta.ViewURL)
			}
		}
	default:
		if forget {
			fmt.Fprintf(stdout, "Stopped session %s and removed any persisted state.\n", sessionID)
		} else {
			fmt.Fprintf(stdout, "Stopped session %s.\n", sessionID)
		}
		if waitUpload && recMeta != nil {
			line := fmt.Sprintf("Recording %s: hasVideo=%t storageState=%s", recMeta.ID, recMeta.HasVideo, recMeta.StorageState)
			if recMeta.VideoError != "" {
				line += " videoError=" + recMeta.VideoError
			}
			if recMeta.UploadError != "" {
				line += " uploadError=" + recMeta.UploadError
			} else if recMeta.StorageError != "" {
				line += " uploadError=" + recMeta.StorageError
			}
			fmt.Fprintln(stdout, line)
			if recMeta.ViewURL != "" {
				fmt.Fprintf(stdout, "View: %s\n", recMeta.ViewURL)
			}
		}
	}
	return 0
}

var absoluteURLPattern = regexp.MustCompile(`(?i)^https?://`)

func screenshotLongPressPayload(args ParsedArgs) (map[string]any, error) {
	raw, exists := args.Flags["long-press"]
	if !exists {
		return nil, nil
	}
	var parts []string
	switch value := raw.(type) {
	case []string:
		parts = value
	case string:
		parts = strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ' ' })
	default:
		return nil, fmt.Errorf("--long-press requires <nx> <ny> <ms>")
	}
	if len(parts) != 3 {
		return nil, fmt.Errorf("--long-press requires <nx> <ny> <ms>")
	}
	x, okX := parseFiniteNumber(parts[0])
	y, okY := parseFiniteNumber(parts[1])
	if !okX || !okY || x < 0 || x > 1 || y < 0 || y > 1 {
		return nil, fmt.Errorf("--long-press <nx> <ny> must be decimal normalized coordinates (0.0-1.0)")
	}
	durationMs, err := strconv.Atoi(strings.TrimSpace(parts[2]))
	if err != nil || durationMs <= 0 {
		return nil, fmt.Errorf("--long-press <ms> must be a positive integer duration")
	}
	longPress := map[string]any{"x": x, "y": y, "durationMs": durationMs}
	if rawSettle, hasSettle := args.Flags["settle"]; hasSettle {
		var settleMs int
		switch value := rawSettle.(type) {
		case string:
			parsed, parseErr := strconv.Atoi(strings.TrimSpace(value))
			if parseErr != nil || parsed < 0 {
				return nil, fmt.Errorf("--settle <ms> must be a non-negative integer duration")
			}
			settleMs = parsed
		case bool:
			return nil, fmt.Errorf("--settle requires <ms> when used with --long-press")
		default:
			return nil, fmt.Errorf("--settle <ms> must be a non-negative integer duration")
		}
		longPress["settleMs"] = settleMs
	}
	return longPress, nil
}

func runScreenshot(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit := ""
	if len(args.Positionals) > 1 {
		return fail(stderr, "unexpected argument(s): %s. Usage: mote screenshot [sessionId] [--out|-o <file>] [--window [--long-press <nx> <ny> <ms> [--settle <ms>]]] [--json]", strings.Join(args.Positionals[1:], " "))
	}
	if len(args.Positionals) > 0 {
		if args.Positionals[0] == "" {
			return fail(stderr, "session id is required. Usage: mote screenshot [sessionId] [--out|-o <file>] [--window [--long-press <nx> <ny> <ms> [--settle <ms>]]] [--json]")
		}
		explicit = args.Positionals[0]
	}
	if rawOut, hasOut := args.Flags["out"]; hasOut {
		outStr, ok := rawOut.(string)
		if !ok || strings.TrimSpace(outStr) == "" {
			return fail(stderr, "--out (-o) requires a file path")
		}
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	payload := map[string]any{}
	window := args.boolFlag("window")
	if window {
		payload["window"] = true
	}
	if v, ok := args.stringFlagAny("image-format", "imageFormat"); ok && strings.TrimSpace(v) != "" {
		payload["format"] = strings.ToLower(strings.TrimSpace(v))
	}
	if v, ok := args.stringFlag("quality"); ok && strings.TrimSpace(v) != "" {
		q, convErr := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if convErr != nil || q < 1 || q > 100 {
			return fail(stderr, "--quality must be a number from 1 to 100.")
		}
		payload["quality"] = q
	}
	longPress, longPressErr := screenshotLongPressPayload(args)
	if longPressErr != nil {
		return fail(stderr, "%v", longPressErr)
	}
	if longPress != nil {
		if !window {
			return fail(stderr, "--long-press requires --window.")
		}
		payload["longPress"] = longPress
	}
	host, raw, err := client.RequestOnHosts(hosts, "POST", sessionID, "/screenshot", payload, 60_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	var shot client.Screenshot
	if err := json.Unmarshal(raw, &shot); err != nil {
		return fail(stderr, "invalid screenshot response: %v", err)
	}
	if shot.URL == "" {
		return fail(stderr, "Screenshot response did not include an artifact URL.")
	}
	artifactURL := shot.URL
	if !absoluteURLPattern.MatchString(artifactURL) {
		artifactURL = strings.TrimRight(host.URL, "/") + artifactURL
	}
	bytes, err := client.RequestBytes(artifactURL, 60_000, host.Token)
	if err != nil {
		return client.FailError(stderr, err)
	}

	fileName := sessionID + ".png"
	if shot.Name != "" {
		fileName = shot.Name
	}
	if outFlag, ok := args.stringFlag("out"); ok {
		fileName = outFlag
	}
	absPath, err := filepath.Abs(fileName)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		return fail(stderr, "%v", err)
	}
	if err := os.WriteFile(absPath, bytes, 0o644); err != nil {
		return fail(stderr, "%v", err)
	}

	switch outputFormat {
	case formatJSON:
		client.PrintMarshaledJSON(stdout, struct {
			Host       hostRef         `json:"host"`
			Path       string          `json:"path"`
			Screenshot json.RawMessage `json:"screenshot"`
		}{
			Host:       hostRef{Name: host.Name, URL: host.URL},
			Path:       absPath,
			Screenshot: json.RawMessage(raw),
		})
	case formatToon:
		fmt.Fprintf(stdout, "path: %s\nbytes: %d\nartifactUrl: %s\n", absPath, len(bytes), artifactURL)
	default:
		fmt.Fprintf(stdout, "Saved %s (%d bytes)\n", absPath, len(bytes))
		fmt.Fprintf(stdout, "Artifact URL: %s\n", artifactURL)
	}
	return 0
}

func runSnapshot(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit := ""
	if len(args.Positionals) > 0 {
		if args.Positionals[0] == "" {
			return fail(stderr, "session id is required. Usage: mote snapshot [sessionId] [--full] [--json]\nRun: mote status")
		}
		explicit = args.Positionals[0]
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, true))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	query := url.Values{}
	for flag, key := range map[string]string{"role": "role", "text-contains": "textContains", "id": "id", "max-nodes": "maxNodes"} {
		if v, ok := args.stringFlag(flag); ok && strings.TrimSpace(v) != "" {
			query.Set(key, strings.TrimSpace(v))
		}
	}
	if args.truthyFlag("in-viewport") {
		query.Set("inViewport", "true")
	}
	if args.truthyFlag("all") {
		query.Set("all", "true")
	}
	suffix := "/snapshot"
	if len(query) > 0 {
		suffix += "?" + query.Encode()
	}
	_, raw, err := client.RequestOnHosts(hosts, "GET", sessionID, suffix, nil, 30_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	if outputFormat == formatJSON {
		client.PrintJSON(stdout, raw)
		return 0
	}
	var snapshot client.Snapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return fail(stderr, "invalid snapshot response: %v", err)
	}
	_, explicitMaxNodes := args.stringFlag("max-nodes")
	omitted := 0
	if !args.boolFlag("full") && !args.truthyFlag("all") && !explicitMaxNodes {
		snapshot, omitted = boundSnapshotElements(snapshot, defaultSnapshotMaxOutput)
	}
	if outputFormat == formatToon {
		fmt.Fprintln(stdout, formatSnapshotToon(snapshot))
	} else {
		fmt.Fprintln(stdout, formatSnapshot(snapshot))
	}
	if omitted > 0 {
		fmt.Fprintf(stdout, "... (%d elements omitted; pass --full for all)\n", omitted)
	}
	return 0
}

func runDiff(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if args.boolFlag("visual") || args.truthyFlag("visual") {
		return runVisualDiff(args, stdout, stderr)
	}
	explicit := ""
	if len(args.Positionals) > 0 {
		if args.Positionals[0] == "" {
			return fail(stderr, "session id is required. Usage: mote diff [sessionId] [--json] (or mote diff --visual <before.png> <after.png>)")
		}
		explicit = args.Positionals[0]
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "GET", sessionID, "/diff", nil, 30_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	if outputFormat == formatJSON {
		client.PrintJSON(stdout, raw)
		return 0
	}
	var response client.DiffResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		return fail(stderr, "invalid diff response: %v", err)
	}
	if outputFormat == formatToon {
		fmt.Fprintln(stdout, formatDiffToon(response.Diff))
		return 0
	}
	fmt.Fprintln(stdout, formatDiff(response.Diff))
	return 0
}

func runOpen(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	pos := args.Positionals
	if len(pos) == 0 {
		return fail(stderr, "session id and app/URL are required. Usage: mote open [sessionId] <app-or-url> [--force-stop] [--auto-dismiss-alerts] [--json]")
	}
	explicit, rest := splitOptionalActionSession(pos, getenv)
	if len(rest) == 0 || rest[0] == "" {
		return fail(stderr, "session id and app/URL are required. Usage: mote open [sessionId] <app-or-url> [--force-stop] [--auto-dismiss-alerts] [--json]")
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	app := rest[0]
	autoDismissFlag := args.truthyFlag("auto-dismiss-alerts")
	noAutoDismissFlag := args.truthyFlag("no-auto-dismiss-alerts")
	if autoDismissFlag && noAutoDismissFlag {
		return fail(stderr, "--auto-dismiss-alerts and --no-auto-dismiss-alerts cannot be used together.")
	}
	payload := map[string]any{"app": app}
	if args.truthyFlag("force-stop") {
		payload["forceStop"] = true
	}
	if autoDismissFlag {
		payload["autoDismissAlerts"] = true
	} else if noAutoDismissFlag {
		payload["autoDismissAlerts"] = false
	}
	waitFor, waitTimeoutMs, waitEnabled, waitOptErr := parseOpenWaitOptions(args, app)
	if waitOptErr != nil {
		return fail(stderr, "%v", waitOptErr)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "POST", sessionID, "/open", payload, 60_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	if waitEnabled {
		if code := waitAfterOpen(hosts, sessionID, app, waitFor, waitTimeoutMs, stderr); code != client.ExitOK {
			return code
		}
	}
	switch outputFormat {
	case formatJSON:
		client.PrintJSON(stdout, raw)
	case formatToon:
		var record map[string]json.RawMessage
		lines := []string{}
		if json.Unmarshal(raw, &record) == nil {
			if value, ok := record["ok"]; ok {
				lines = append(lines, "ok: "+strings.TrimSpace(string(value)))
			}
			if value, ok := record["sessionId"]; ok {
				var sid string
				if json.Unmarshal(value, &sid) == nil && sid != "" {
					lines = append(lines, "sessionId: "+sid)
				}
			}
			if value, ok := record["app"]; ok {
				var opened string
				if json.Unmarshal(value, &opened) == nil && opened != "" {
					lines = append(lines, "app: "+opened)
				}
			}
		}
		if len(lines) == 0 {
			lines = []string{"ok: true", "sessionId: " + sessionID, "app: " + app}
		}
		fmt.Fprintln(stdout, strings.Join(lines, "\n"))
	default:
		fmt.Fprintf(stdout, "Opened %s on session %s.\n", app, sessionID)
	}
	return 0
}

func runWait(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	pos := args.Positionals
	if len(pos) == 0 {
		return fail(stderr, "Usage: mote wait [sessionId] <idle | text \"...\" | absent \"...\" | selector> [--timeout <ms>] [--json]")
	}
	explicit, rest := splitOptionalActionSession(pos, getenv)
	if len(rest) == 0 {
		return fail(stderr, "Usage: mote wait [sessionId] <idle | text \"...\" | absent \"...\" | selector> [--timeout <ms>] [--json]")
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	first := rest[0]
	rest = rest[1:]
	payload := map[string]any{}

	if first == "idle" {
		if len(rest) > 0 {
			return fail(stderr, "Usage: mote wait [sessionId] idle [--timeout <ms>] [--json]")
		}
		payload["idle"] = true
	} else if first == "text" {
		if len(rest) == 0 {
			return fail(stderr, "Usage: mote wait [sessionId] text \"<text>\" [--timeout <ms>]")
		}
		payload["text"] = strings.Join(rest, " ")
	} else if first == "absent" {
		if len(rest) == 0 {
			return fail(stderr, "Usage: mote wait [sessionId] absent \"<text>\" [--timeout <ms>]")
		}
		payload["absent"] = strings.Join(rest, " ")
	} else {
		payload["selector"] = strings.Join(append([]string{first}, rest...), " ")
	}

	timeoutForRequest := 30_000
	timeoutMs := 10_000
	if rawTimeout, ok := args.stringFlagAny("timeout", "timeout-ms", "timeoutMs"); ok {
		parsed, valid := parseFiniteNumber(rawTimeout)
		if !valid || parsed <= 0 {
			return fail(stderr, "--timeout must be a positive number of milliseconds.")
		}
		timeoutMs = int(math.Round(parsed))
		payload["timeoutMs"] = timeoutMs
	}
	if args.boolFlag("exact") {
		payload["exact"] = true
	}
	if requestTimeout := timeoutMs + 10_000; requestTimeout > timeoutForRequest {
		timeoutForRequest = requestTimeout
	}

	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "POST", sessionID, "/wait", payload, timeoutForRequest)
	if err != nil {
		return client.FailError(stderr, err)
	}
	if outputFormat == formatJSON {
		client.PrintJSON(stdout, raw)
		return 0
	}
	var response client.WaitResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		return fail(stderr, "invalid wait response: %v", err)
	}
	if outputFormat == formatToon {
		lines := []string{"matched: " + fmt.Sprint(response.Matched)}
		if response.ElapsedMs != nil {
			lines = append(lines, fmt.Sprintf("elapsedMs: %d", int(math.Round(*response.ElapsedMs))))
		}
		if response.Element != nil {
			lines = append(lines, "element: "+formatSnapshotElementToon(*response.Element))
		}
		fmt.Fprintln(stdout, strings.Join(lines, "\n"))
		return 0
	}
	ms := ""
	if response.ElapsedMs != nil {
		ms = fmt.Sprintf(" (%dms)", int(math.Round(*response.ElapsedMs)))
	}
	matchedRef := ""
	if response.Element != nil && response.Element.Ref != "" {
		matchedRef = " -> " + response.Element.Ref
	}
	fmt.Fprintf(stdout, "Matched on session %s%s%s.\n", sessionID, matchedRef, ms)
	return 0
}

func isFindFieldKeyword(token string) bool {
	switch strings.ToLower(token) {
	case "text", "role", "label", "id", "value":
		return true
	default:
		return false
	}
}

func formatFindSelectorClause(field, value string) string {
	if strings.ContainsAny(value, " \t\r\n\"'\\=") {
		return fmt.Sprintf("%s=%q", field, value)
	}
	return field + "=" + value
}

func runFind(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	pos := args.Positionals
	if len(pos) == 0 {
		return fail(stderr, "Usage: mote find [sessionId] <selector-or-text | text|role|label|id|value \"<query>\"> [exists] [--json]")
	}
	explicit, rest := splitOptionalActionSession(pos, getenv)
	if len(rest) == 0 {
		return fail(stderr, "Usage: mote find [sessionId] <selector-or-text | text|role|label|id|value \"<query>\"> [exists] [--json]")
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, true))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	existsOnly := args.boolFlag("exists")
	queryParts := rest
	if len(rest) >= 2 && rest[len(rest)-1] == "exists" {
		existsOnly = true
		queryParts = rest[:len(rest)-1]
	}
	payload := map[string]any{}
	if len(queryParts) >= 2 && isFindFieldKeyword(queryParts[0]) {
		field := strings.ToLower(queryParts[0])
		value := strings.Join(queryParts[1:], " ")
		if strings.TrimSpace(value) == "" {
			return fail(stderr, "Usage: mote find [sessionId] <selector-or-text | text|role|label|id|value \"<query>\"> [exists] [--json]")
		}
		if field == "text" {
			payload["text"] = value
		} else {
			payload["selector"] = formatFindSelectorClause(field, value)
		}
	} else {
		query := strings.Join(queryParts, " ")
		if strings.TrimSpace(query) == "" {
			return fail(stderr, "Usage: mote find [sessionId] <selector-or-text | text|role|label|id|value \"<query>\"> [exists] [--json]")
		}
		if looksLikeSelector(query) {
			payload["selector"] = query
		} else {
			payload["text"] = query
		}
	}
	if existsOnly {
		payload["existsOnly"] = true
	}
	if args.boolFlag("exact") {
		payload["exact"] = true
	}

	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "POST", sessionID, "/find", payload, 30_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	if outputFormat == formatJSON {
		client.PrintJSON(stdout, raw)
		return 0
	}
	var response client.FindResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		return fail(stderr, "invalid find response: %v", err)
	}
	if outputFormat == formatToon {
		fmt.Fprintln(stdout, formatFindToon(response, existsOnly))
		return 0
	}
	if existsOnly {
		if response.Exists {
			fmt.Fprintln(stdout, "true")
		} else {
			fmt.Fprintln(stdout, "false")
		}
		return 0
	}
	fmt.Fprintln(stdout, formatSnapshot(client.Snapshot{
		ElapsedMs: response.ElapsedMs,
		Elements:  response.Elements,
	}))
	return 0
}
