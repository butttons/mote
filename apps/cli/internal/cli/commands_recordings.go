package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func runRecordings(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args.Positionals) > 0 {
		sub := strings.ToLower(strings.TrimSpace(args.Positionals[0]))
		subArgs := withPositionals(args, args.Positionals[1:])
		switch sub {
		case "list":
			return runRecordingsList(subArgs, getenv, stdout, stderr)
		case "delete":
			return runRecordingsDelete(subArgs, getenv, stdout, stderr)
		case "prune":
			return runRecordingsPrune(subArgs, getenv, stdout, stderr)
		default:
			return fail(stderr, "unknown recordings subcommand %q. Try: mote recordings [list | delete <id> [--video-only] | prune [--older-than-days N]]", sub)
		}
	}
	return runRecordingsList(args, getenv, stdout, stderr)
}

func runRecordingsList(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, true))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	var raw []byte
	var lastErr error
	var chosenHost client.Host
	for _, host := range hosts {
		body, err := client.RequestJSON("GET", strings.TrimRight(host.URL, "/")+"/api/recordings", nil, 30_000, host.Token)
		if err == nil {
			raw = body
			chosenHost = host
			lastErr = nil
			break
		}
		lastErr = err
	}
	if lastErr != nil {
		return client.FailError(stderr, lastErr)
	}
	var response client.RecordingsResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		return fail(stderr, "invalid recordings response: %v", err)
	}
	for i := range response.Recordings {
		if response.Recordings[i].ViewURL == "" && chosenHost.URL != "" && response.Recordings[i].ID != "" {
			response.Recordings[i].ViewURL = client.ViewerBaseURL(chosenHost.URL, getenv) + "/" + client.ViewerDomain(chosenHost.URL) + "/recordings/" + url.PathEscape(response.Recordings[i].ID)
		}
	}
	if outputFormat == formatJSON {
		if enriched, err := json.Marshal(response); err == nil {
			client.PrintJSON(stdout, enriched)
			return 0
		}
		client.PrintJSON(stdout, raw)
		return 0
	}
	if outputFormat == formatToon {
		fmt.Fprintln(stdout, formatRecordingRowsToon(response.Recordings))
		return 0
	}
	if len(response.Recordings) == 0 {
		fmt.Fprintln(stdout, "No recordings.")
		return 0
	}
	for _, rec := range response.Recordings {
		name := rec.Name
		if rec.RunLabel != "" {
			name += " [" + rec.RunLabel + "]"
		}
		line := fmt.Sprintf("%s  %s  %s  %s  %.1fs  video=%t",
			rec.ID, name, rec.Platform, rec.Device, rec.DurationSec, rec.HasVideo)
		if rec.StorageState != "" {
			line += "  storage=" + rec.StorageState
		}
		if rec.VideoError != "" {
			line += "  videoError=" + rec.VideoError
		}
		if errMsg := rec.UploadError; errMsg != "" {
			line += "  uploadError=" + errMsg
		} else if rec.StorageError != "" {
			line += "  uploadError=" + rec.StorageError
		}
		if rec.ViewURL != "" {
			line += "  " + rec.ViewURL
		}
		fmt.Fprintln(stdout, line)
	}
	return 0
}

// parseClipTimestamp parses a recording offset into seconds.
// Accepted formats:
//   - plain seconds: "45", "12.5"
//   - colon format:  "1:30" (mm:ss), "01:02:03" (hh:mm:ss), optional fractional seconds
//   - Go duration:   "1m30s", "90s", "500ms"
func parseClipTimestamp(raw string) (float64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, fmt.Errorf("timestamp cannot be empty")
	}

	if strings.Contains(trimmed, ":") {
		if strings.HasPrefix(trimmed, "-") {
			return 0, fmt.Errorf("timestamp %q must be >= 0", raw)
		}
		parts := strings.Split(trimmed, ":")
		if len(parts) != 2 && len(parts) != 3 {
			return 0, fmt.Errorf("invalid timestamp %q (expected seconds, mm:ss, hh:mm:ss, or duration like 1m30s)", raw)
		}
		parsePartInt := func(s string) (int64, error) {
			if s == "" {
				return 0, fmt.Errorf("invalid timestamp %q", raw)
			}
			v, err := strconv.ParseInt(s, 10, 64)
			if err != nil || v < 0 {
				return 0, fmt.Errorf("invalid timestamp %q", raw)
			}
			return v, nil
		}
		parsePartSec := func(s string) (float64, error) {
			v, ok := parseFiniteNumber(s)
			if !ok || v < 0 || v >= 60 {
				return 0, fmt.Errorf("invalid seconds in timestamp %q", raw)
			}
			return v, nil
		}
		if len(parts) == 2 {
			mins, err := parsePartInt(parts[0])
			if err != nil {
				return 0, err
			}
			secs, err := parsePartSec(parts[1])
			if err != nil {
				return 0, err
			}
			return float64(mins*60) + secs, nil
		}
		hours, err := parsePartInt(parts[0])
		if err != nil {
			return 0, err
		}
		mins, err := parsePartInt(parts[1])
		if err != nil || mins >= 60 {
			return 0, fmt.Errorf("invalid minutes in timestamp %q", raw)
		}
		secs, err := parsePartSec(parts[2])
		if err != nil {
			return 0, err
		}
		return float64(hours*3600+mins*60) + secs, nil
	}

	// Plain numeric seconds.
	if val, ok := parseFiniteNumber(trimmed); ok {
		if val < 0 {
			return 0, fmt.Errorf("timestamp %q must be >= 0", raw)
		}
		return val, nil
	}

	// Go duration format (e.g. 1m30s, 90s, 500ms).
	d, err := time.ParseDuration(trimmed)
	if err != nil {
		return 0, fmt.Errorf("invalid timestamp %q (expected seconds, mm:ss, hh:mm:ss, or duration like 1m30s)", raw)
	}
	secs := d.Seconds()
	if math.IsNaN(secs) || math.IsInf(secs, 0) || secs < 0 {
		return 0, fmt.Errorf("timestamp %q must be >= 0", raw)
	}
	return secs, nil
}

func validateShareFlagPresence(args ParsedArgs, names ...string) (string, bool, error) {
	for _, name := range names {
		raw, exists := args.Flags[name]
		if !exists {
			continue
		}
		str, ok := raw.(string)
		if !ok || strings.TrimSpace(str) == "" {
			return "", false, fmt.Errorf("--%s requires a timestamp value (e.g. 12.5, 1:30, 1m30s)", name)
		}
		return str, true, nil
	}
	return "", false, nil
}

func isTimeoutOrGatewayStatus(status int) bool {
	return status == 502 || status == 504 || status == 524
}

func formatShareError(err error) string {
	var apiErr *client.APIRequestError
	if !errors.As(err, &apiErr) {
		return err.Error()
	}
	msg := strings.TrimSpace(apiErr.Message)
	if apiErr.Status > 0 {
		statusText := client.StatusError(apiErr.Status)
		statusCodeStr := strconv.Itoa(apiErr.Status)
		if msg == "" || msg == statusCodeStr {
			msg = "HTTP " + statusText
		} else if !strings.Contains(msg, statusCodeStr) {
			msg = fmt.Sprintf("HTTP %s: %s", statusText, msg)
		}
	}
	hintNeeded := isTimeoutOrGatewayStatus(apiErr.Status)
	if !hintNeeded {
		if detailsMap, ok := apiErr.Details.(map[string]any); ok {
			if rawStatus, ok := detailsMap["status"].(float64); ok && isTimeoutOrGatewayStatus(int(rawStatus)) {
				hintNeeded = true
			}
		}
	}
	if hintNeeded {
		msg += " (hint: retry with --from/--to to trim the shared clip and reduce upload size)"
	}
	return msg
}

func runShare(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args.Positionals) == 0 || strings.TrimSpace(args.Positionals[0]) == "" {
		return fail(stderr, "recording id is required. Usage: mote share <recordingId> [--from <ts>] [--to <ts>] [--json]")
	}
	recordingID := strings.TrimSpace(args.Positionals[0])
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}

	payload := map[string]any{}
	var fromSec, toSec *float64
	asyncOnly := args.boolFlag("async")

	if rawFrom, hasFrom, err := validateShareFlagPresence(args, "from", "start"); err != nil {
		return fail(stderr, "%v", err)
	} else if hasFrom {
		trimmedFrom := strings.TrimSpace(rawFrom)
		if strings.HasPrefix(trimmedFrom, "@") {
			if len(trimmedFrom) < 2 {
				return fail(stderr, "invalid --from mark reference %q (expected @<label>)", rawFrom)
			}
			payload["fromSec"] = trimmedFrom
		} else {
			v, parseErr := parseClipTimestamp(rawFrom)
			if parseErr != nil {
				return fail(stderr, "invalid --from timestamp: %v", parseErr)
			}
			fromSec = &v
			payload["fromSec"] = v
		}
	}

	if rawTo, hasTo, err := validateShareFlagPresence(args, "to", "end"); err != nil {
		return fail(stderr, "%v", err)
	} else if hasTo {
		trimmedTo := strings.TrimSpace(rawTo)
		if strings.HasPrefix(trimmedTo, "@") {
			if len(trimmedTo) < 2 {
				return fail(stderr, "invalid --to mark reference %q (expected @<label>)", rawTo)
			}
			payload["toSec"] = trimmedTo
		} else {
			v, parseErr := parseClipTimestamp(rawTo)
			if parseErr != nil {
				return fail(stderr, "invalid --to timestamp: %v", parseErr)
			}
			toSec = &v
			payload["toSec"] = v
		}
	}

	if fromSec != nil && toSec != nil && *toSec <= *fromSec {
		return fail(stderr, "--to (%.2fs) must be greater than --from (%.2fs)", *toSec, *fromSec)
	}
	if toSec != nil && *toSec <= 0 {
		return fail(stderr, "--to must be greater than 0")
	}

	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	var raw []byte
	var lastErr error
	var chosenHost client.Host
	asyncPayload := map[string]any{"async": true}
	for k, v := range payload {
		asyncPayload[k] = v
	}
	for _, host := range hosts {
		shareURL := strings.TrimRight(host.URL, "/") + "/api/recordings/" + url.PathEscape(recordingID) + "/share"
		body, err := client.RequestJSON("POST", shareURL, asyncPayload, 30_000, host.Token)
		if err == nil {
			raw = body
			chosenHost = host
			lastErr = nil
			break
		}
		lastErr = err
	}
	if lastErr != nil {
		fmt.Fprintf(stderr, "Error: %s\n", formatShareError(lastErr))
		return client.ExitCodeForError(lastErr)
	}

	var jobResp struct {
		OK     bool   `json:"ok"`
		JobID  string `json:"jobId"`
		Status string `json:"status"`
		Stage  string `json:"stage"`
	}
	if json.Unmarshal(raw, &jobResp) == nil && jobResp.JobID != "" {
		if asyncOnly {
			if outputFormat == formatJSON {
				client.PrintJSON(stdout, raw)
				return 0
			}
			fmt.Fprintf(stdout, "Share job started: %s (%s)\n", jobResp.JobID, jobResp.Status)
			return 0
		}
		lastStage := ""
		pollURL := strings.TrimRight(chosenHost.URL, "/") + "/api/recordings/" + url.PathEscape(recordingID) + "/share/jobs/" + url.PathEscape(jobResp.JobID)
		deadline := time.Now().Add(10 * time.Minute)
		for {
			if time.Now().After(deadline) {
				return fail(stderr, "timed out waiting for share job %s", jobResp.JobID)
			}
			var poll struct {
				JobID  string          `json:"jobId"`
				Status string          `json:"status"`
				Stage  string          `json:"stage"`
				Result json.RawMessage `json:"result"`
				Error  string          `json:"error"`
			}
			pollBody, pollErr := client.RequestJSON("GET", pollURL, nil, 30_000, chosenHost.Token)
			if pollErr != nil {
				return fail(stderr, "failed polling share job %s: %v", jobResp.JobID, pollErr)
			}
			if err := json.Unmarshal(pollBody, &poll); err != nil {
				return fail(stderr, "invalid share job response: %v", err)
			}
			if outputFormat != formatJSON && poll.Stage != "" && poll.Stage != lastStage && poll.Status == "running" {
				lastStage = poll.Stage
				fmt.Fprintf(stderr, "Sharing %s: %s...\n", recordingID, poll.Stage)
			}
			switch poll.Status {
			case "done":
				raw = poll.Result
				goto doneShare
			case "error":
				msg := poll.Error
				if msg == "" {
					msg = "share job failed"
				}
				return fail(stderr, "%s", msg)
			}
			time.Sleep(1500 * time.Millisecond)
		}
	}
doneShare:
	if outputFormat == formatJSON {
		client.PrintJSON(stdout, raw)
		return 0
	}
	var result struct {
		OK               bool     `json:"ok"`
		ID               string   `json:"id"`
		URL              string   `json:"url"`
		RecordingURL     string   `json:"recordingUrl"`
		FullRecordingURL string   `json:"fullRecordingUrl"`
		TrimmedFromSec   *float64 `json:"trimmedFromSec"`
		TrimmedToSec     *float64 `json:"trimmedToSec"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return fail(stderr, "invalid share response: %v", err)
	}
	if !result.OK {
		return fail(stderr, "share failed")
	}
	if outputFormat == formatToon {
		fmt.Fprintf(stdout, "ok: true\nid: %s\nurl: %s\n", result.ID, result.URL)
		return 0
	}
	if result.ID != "" {
		if result.TrimmedFromSec != nil && result.TrimmedToSec != nil {
			fmt.Fprintf(stdout, "Shared %s (trimmed %.1fs–%.1fs)\n%s\n", result.ID, *result.TrimmedFromSec, *result.TrimmedToSec, result.URL)
		} else {
			fmt.Fprintf(stdout, "Shared %s\n%s\n", result.ID, result.URL)
		}
	} else {
		fmt.Fprintln(stdout, result.URL)
	}
	return 0
}

func runRecordingsDelete(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args.Positionals) == 0 || strings.TrimSpace(args.Positionals[0]) == "" {
		return fail(stderr, "recording id is required. Usage: mote recordings delete <id> [--video-only] [--json]")
	}
	recordingID := strings.TrimSpace(args.Positionals[0])
	videoOnly := args.boolFlag("video-only")
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	endpoint := "/api/recordings/" + url.PathEscape(recordingID)
	if videoOnly {
		endpoint += "/video"
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	var raw []byte
	var lastErr error
	for _, host := range hosts {
		body, err := client.RequestJSON("DELETE", strings.TrimRight(host.URL, "/")+endpoint, nil, 30_000, host.Token)
		if err == nil {
			raw = body
			lastErr = nil
			break
		}
		lastErr = err
	}
	if lastErr != nil {
		return client.FailError(stderr, lastErr)
	}
	if outputFormat == formatJSON {
		client.PrintJSON(stdout, raw)
		return 0
	}
	if videoOnly {
		fmt.Fprintf(stdout, "Deleted video for recording %s.\n", recordingID)
	} else {
		fmt.Fprintf(stdout, "Deleted recording %s.\n", recordingID)
	}
	return 0
}

func runRecordingsPrune(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	payload := map[string]any{}
	if rawDays, ok := args.stringFlag("older-than-days"); ok {
		days, err := strconv.Atoi(strings.TrimSpace(rawDays))
		if err != nil || days < 0 {
			return fail(stderr, "--older-than-days must be a non-negative integer.")
		}
		payload["olderThanDays"] = days
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	var raw []byte
	var lastErr error
	for _, host := range hosts {
		body, err := client.RequestJSON("POST", strings.TrimRight(host.URL, "/")+"/api/recordings/prune-videos", payload, 60_000, host.Token)
		if err == nil {
			raw = body
			lastErr = nil
			break
		}
		lastErr = err
	}
	if lastErr != nil {
		return client.FailError(stderr, lastErr)
	}
	if outputFormat == formatJSON {
		client.PrintJSON(stdout, raw)
		return 0
	}
	var result struct {
		OK          bool  `json:"ok"`
		PrunedCount int   `json:"prunedCount"`
		FreedBytes  int64 `json:"freedBytes"`
	}
	if err := json.Unmarshal(raw, &result); err == nil {
		fmt.Fprintf(stdout, "Pruned %d recording video(s) (%d bytes freed).\n", result.PrunedCount, result.FreedBytes)
		return 0
	}
	fmt.Fprintln(stdout, string(raw))
	return 0
}
