package cli

import (
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"strings"
)

// parseWebEvalArgs parses `[sessionId] <expression>` from positional arguments.
func parseWebEvalArgs(positionals []string) (sessionID, expression string, err error) {
	switch len(positionals) {
	case 0:
		return "", "", fmt.Errorf("expression is required. Usage: mote web eval [sessionId] <expression> [--json]")
	case 1:
		expr := strings.TrimSpace(positionals[0])
		if expr == "" {
			return "", "", fmt.Errorf("expression must not be empty")
		}
		return "", expr, nil
	default:
		sid := strings.TrimSpace(positionals[0])
		expr := strings.TrimSpace(strings.Join(positionals[1:], " "))
		if expr == "" {
			return "", "", fmt.Errorf("expression must not be empty")
		}
		return sid, expr, nil
	}
}

func runWeb(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args.Positionals) == 0 || args.boolFlag("help") {
		fmt.Fprint(stdout, commandHelpText("web"))
		return client.ExitOK
	}
	sub := args.Positionals[0]
	rest := args.Positionals[1:]
	switch sub {
	case "eval":
		return runWebEval(withPositionals(args, rest), getenv, stdout, stderr)
	case "console":
		return runWebLogStream(withPositionals(args, rest), "console", getenv, stdout, stderr)
	case "network":
		return runWebLogStream(withPositionals(args, rest), "network", getenv, stdout, stderr)
	default:
		return fail(stderr, "unknown web subcommand %q. Try: mote web eval|console|network [sessionId] [--json]", sub)
	}
}

// parseWebLogArgs parses `[sessionId]` and `--limit N` for `mote web console|network`.
func parseWebLogArgs(args ParsedArgs) (sessionID string, limit int, err error) {
	if len(args.Positionals) > 1 {
		return "", 0, fmt.Errorf("too many arguments. Usage: mote web console|network [sessionId] [--limit N] [--json]")
	}
	if len(args.Positionals) == 1 {
		sessionID = strings.TrimSpace(args.Positionals[0])
	}
	limit = 100
	if rawVal, ok := args.stringFlag("limit"); ok {
		raw := strings.TrimSpace(rawVal)
		if raw != "" {
			n := 0
			if _, scanErr := fmt.Sscanf(raw, "%d", &n); scanErr != nil || n <= 0 {
				return "", 0, fmt.Errorf("invalid --limit value %q: must be a positive integer", raw)
			}
			limit = n
		}
	}
	return sessionID, limit, nil
}

func runWebLogStream(args ParsedArgs, kind string, getenv func(string) string, stdout, stderr io.Writer) int {
	explicitSID, limit, err := parseWebLogArgs(args)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicitSID, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	path := fmt.Sprintf("/web/%s?limit=%d", kind, limit)
	_, raw, reqErr := client.RequestOnHosts(hosts, "GET", sessionID, path, nil, 15_000)
	if reqErr != nil {
		return client.FailError(stderr, reqErr)
	}
	if outputFormat == formatJSON {
		client.PrintJSON(stdout, raw)
		return client.ExitOK
	}
	var payload struct {
		OK      bool             `json:"ok"`
		Entries []map[string]any `json:"entries"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		fmt.Fprintln(stdout, strings.TrimSpace(string(raw)))
		return client.ExitOK
	}
	if len(payload.Entries) == 0 {
		fmt.Fprintf(stdout, "(no %s entries)\n", kind)
		return client.ExitOK
	}
	for _, e := range payload.Entries {
		if kind == "console" {
			level, _ := e["level"].(string)
			text, _ := e["text"].(string)
			urlStr, _ := e["url"].(string)
			if urlStr != "" {
				fmt.Fprintf(stdout, "[%s] %s (%s)\n", level, text, urlStr)
			} else {
				fmt.Fprintf(stdout, "[%s] %s\n", level, text)
			}
			continue
		}
		method, _ := e["method"].(string)
		urlStr, _ := e["url"].(string)
		status, _ := e["status"].(float64)
		dur, _ := e["durationMs"].(float64)
		if status > 0 {
			fmt.Fprintf(stdout, "%d %s %s (%.0fms)\n", int(status), method, urlStr, dur)
		} else {
			fmt.Fprintf(stdout, "--- %s %s\n", method, urlStr)
		}
	}
	return client.ExitOK
}

func runWebEval(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicitSID, expr, err := parseWebEvalArgs(args.Positionals)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicitSID, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, reqErr := client.RequestOnHosts(hosts, "POST", sessionID, "/web/eval", map[string]any{
		"expression": expr,
	}, 30_000)
	if reqErr != nil {
		return client.FailError(stderr, reqErr)
	}
	if outputFormat == formatJSON {
		client.PrintJSON(stdout, raw)
		return client.ExitOK
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		fmt.Fprintln(stdout, strings.TrimSpace(string(raw)))
		return client.ExitOK
	}
	if ok, _ := m["ok"].(bool); !ok {
		exc, _ := m["exception"].(string)
		if exc == "" {
			exc = "JavaScript evaluation failed"
		}
		fmt.Fprintf(stderr, "Error: %s\n", exc)
		return 1
	}
	fmt.Fprintln(stdout, m["value"])
	return client.ExitOK
}
