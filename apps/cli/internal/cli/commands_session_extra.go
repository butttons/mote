package cli

import (
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var (
	cliLogcatThreadtimeTagRe = regexp.MustCompile(`^\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}\.\d+\s+\d+\s+\d+\s+[VDIWEFA]\s+([^:]+?)\s*:`)
	cliLogcatBriefTagRe      = regexp.MustCompile(`^[VDIWEFA]/([^(]+?)\(\s*\d+\):`)
	cliIosCompactTagRe       = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}\.\d+\s+[A-Za-z]+\s+([^\[:\s]+)(?:\[|:|\s)`)
)

func cliExtractLogTag(line string) (string, bool) {
	if m := cliLogcatThreadtimeTagRe.FindStringSubmatch(line); m != nil {
		return strings.TrimSpace(m[1]), true
	}
	if m := cliLogcatBriefTagRe.FindStringSubmatch(line); m != nil {
		return strings.TrimSpace(m[1]), true
	}
	if m := cliIosCompactTagRe.FindStringSubmatch(line); m != nil {
		return strings.TrimSpace(m[1]), true
	}
	return "", false
}

func filterCLILogLines(lines []string, app, tag, grep string) []string {
	app = strings.ToLower(strings.TrimSpace(app))
	tag = strings.TrimSpace(tag)
	grep = strings.ToLower(strings.TrimSpace(grep))
	if app == "" && tag == "" && grep == "" {
		return lines
	}
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		lower := strings.ToLower(line)
		if app != "" && !strings.Contains(lower, app) {
			continue
		}
		if tag != "" {
			if extracted, ok := cliExtractLogTag(line); ok {
				if !strings.EqualFold(extracted, tag) {
					continue
				}
			} else if !strings.Contains(lower, strings.ToLower(tag)) {
				continue
			}
		}
		if grep != "" && !strings.Contains(lower, grep) {
			continue
		}
		out = append(out, line)
	}
	return out
}

const (
	defaultLogsTailLines     = 100
	defaultSnapshotMaxOutput = 120
)

// boundLogLines keeps the most recent limit lines when len(lines) > limit,
// returning the kept slice and the number of omitted lines.
func boundLogLines(lines []string, limit int) ([]string, int) {
	if limit <= 0 || len(lines) <= limit {
		return lines, 0
	}
	omitted := len(lines) - limit
	return lines[omitted:], omitted
}

// boundSnapshotElements caps snapshot elements for non-JSON output while
// leaving the original slice untouched.
func boundSnapshotElements(snapshot client.Snapshot, limit int) (client.Snapshot, int) {
	if limit <= 0 || len(snapshot.Elements) <= limit {
		return snapshot, 0
	}
	omitted := len(snapshot.Elements) - limit
	bounded := snapshot
	bounded.Elements = snapshot.Elements[:limit]
	return bounded, omitted
}

func formatAppsCompact(raw []byte) (string, bool) {
	var doc struct {
		Apps []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(raw, &doc); err == nil && doc.Apps != nil {
		if len(doc.Apps) == 0 {
			return "apps: 0", true
		}
		lines := make([]string, 0, len(doc.Apps)+1)
		lines = append(lines, fmt.Sprintf("apps[%d]{id,name,version}:", len(doc.Apps)))
		for _, app := range doc.Apps {
			lines = append(lines, "  "+strings.Join([]string{
				toonTableField(app.ID),
				toonTableField(app.Name),
				toonTableField(app.Version),
			}, ","))
		}
		return strings.Join(lines, "\n"), true
	}
	var strDoc struct {
		Apps []string `json:"apps"`
	}
	if err := json.Unmarshal(raw, &strDoc); err == nil && strDoc.Apps != nil {
		if len(strDoc.Apps) == 0 {
			return "apps: 0", true
		}
		lines := make([]string, 0, len(strDoc.Apps)+1)
		lines = append(lines, fmt.Sprintf("apps[%d]:", len(strDoc.Apps)))
		for _, app := range strDoc.Apps {
			lines = append(lines, "  "+app)
		}
		return strings.Join(lines, "\n"), true
	}
	return "", false
}

// runSessionGet implements the read-only session commands (logs, apps, vitals).
// suffix is the /api/sessions/:id/<suffix>.
func runSessionGet(name, suffix string, args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit := ""
	if len(args.Positionals) > 0 {
		explicit = args.Positionals[0]
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	var appFilter, tagFilter, grepFilter string
	explicitLines := false
	if name == "logs" {
		query := url.Values{}
		if lines, ok := args.stringFlag("lines"); ok && strings.TrimSpace(lines) != "" {
			explicitLines = true
			query.Set("lines", strings.TrimSpace(lines))
		}
		if app, ok := args.stringFlag("app"); ok && strings.TrimSpace(app) != "" {
			appFilter = strings.TrimSpace(app)
			query.Set("app", appFilter)
		}
		if tag, ok := args.stringFlag("tag"); ok && strings.TrimSpace(tag) != "" {
			tagFilter = strings.TrimSpace(tag)
			query.Set("tag", tagFilter)
		}
		if grep, ok := args.stringFlag("grep"); ok && strings.TrimSpace(grep) != "" {
			grepFilter = strings.TrimSpace(grep)
			query.Set("grep", grepFilter)
		}
		if encoded := query.Encode(); encoded != "" {
			suffix += "?" + encoded
		}
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "GET", sessionID, suffix, nil, 90_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	if name == "logs" {
		outputFormat, formatErr := resolveOutputFormat(args, formatHuman)
		if formatErr != nil {
			return fail(stderr, "%v", formatErr)
		}
		var doc struct {
			Lines     []string `json:"lines"`
			UpdatedAt int64    `json:"updatedAt"`
		}
		if unmarshalErr := json.Unmarshal(raw, &doc); unmarshalErr == nil {
			if doc.Lines == nil {
				doc.Lines = []string{}
			}
			filtered := filterCLILogLines(doc.Lines, appFilter, tagFilter, grepFilter)
			if outputFormat == formatJSON {
				if appFilter != "" || tagFilter != "" || grepFilter != "" {
					doc.Lines = filtered
					client.PrintMarshaledJSON(stdout, doc)
				} else {
					client.PrintJSON(stdout, raw)
				}
				return client.ExitOK
			}
			kept := filtered
			omitted := 0
			if !args.boolFlag("full") && !explicitLines {
				kept, omitted = boundLogLines(filtered, defaultLogsTailLines)
			}
			for _, line := range kept {
				fmt.Fprintln(stdout, line)
			}
			if omitted > 0 {
				fmt.Fprintf(stdout, "... (%d lines omitted; pass --full for all)\n", omitted)
			}
			return client.ExitOK
		}
	}
	if name == "apps" {
		outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, true))
		if formatErr != nil {
			return fail(stderr, "%v", formatErr)
		}
		if outputFormat == formatToon || outputFormat == formatHuman {
			if compact, ok := formatAppsCompact(raw); ok {
				fmt.Fprintln(stdout, compact)
				return client.ExitOK
			}
		}
	}
	client.PrintJSON(stdout, raw)
	return client.ExitOK
}

// runDismissAlert asks the daemon to dismiss a blocking system alert now.
func runDismissAlert(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit := ""
	if len(args.Positionals) > 0 {
		explicit = args.Positionals[0]
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "POST", sessionID, "/dismiss-alert", map[string]any{}, 60_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	client.PrintJSON(stdout, raw)
	return client.ExitOK
}

// runButton presses any hardware button: home, back, app_switcher, rotate.
func runButton(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args.Positionals) == 0 {
		return fail(stderr, "Usage: mote button [sessionId] <home|back|app_switcher|rotate> [--json]")
	}
	button := strings.ToLower(strings.TrimSpace(args.Positionals[len(args.Positionals)-1]))
	switch button {
	case "home", "back", "app_switcher", "rotate":
	default:
		return fail(stderr, "Unknown button %q. Use home, back, app_switcher or rotate.", button)
	}
	rest := args
	rest.Positionals = args.Positionals[:len(args.Positionals)-1]
	return runDeviceButton(button, rest, getenv, stdout, stderr)
}

// runGesture posts a multi-touch / edge gesture to the daemon.
func runGesture(kind string, args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	positionals := args.Positionals
	explicit := ""
	if len(positionals) > 0 && strings.HasPrefix(positionals[0], "sess_") {
		explicit, positionals = positionals[0], positionals[1:]
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	body := map[string]any{}
	switch kind {
	case "edge-swipe":
		if len(positionals) != 1 {
			return fail(stderr, "Usage: mote edge-swipe [sessionId] <left|right|top|bottom> [--duration ms]")
		}
		body["edge"] = strings.ToLower(positionals[0])
	case "pinch":
		if len(positionals) == 1 && strings.HasPrefix(positionals[0], "@") {
			body["ref"] = positionals[0]
		} else if len(positionals) == 2 {
			x, errX := strconv.ParseFloat(positionals[0], 64)
			y, errY := strconv.ParseFloat(positionals[1], 64)
			if errX != nil || errY != nil {
				return fail(stderr, "pinch coordinates must be normalized numbers (0-1).")
			}
			body["x"], body["y"] = x, y
		} else if len(positionals) != 0 {
			return fail(stderr, "Usage: mote pinch [sessionId] [@ref | x y] [--scale 2] [--duration ms]")
		}
		if v, ok := args.stringFlag("scale"); ok {
			scale, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil || scale <= 0 {
				return fail(stderr, "--scale must be a positive number (2 zooms in, 0.5 zooms out).")
			}
			body["scale"] = scale
		}
	}
	if v, ok := args.stringFlag("duration"); ok {
		d, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil || d <= 0 {
			return fail(stderr, "--duration must be a positive number of milliseconds.")
		}
		body["durationMs"] = d
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "POST", sessionID, "/"+kind, body, 60_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	client.PrintJSON(stdout, raw)
	return client.ExitOK
}
