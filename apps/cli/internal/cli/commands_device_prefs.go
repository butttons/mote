package cli

import (
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"net/url"
	"strings"
)

func runPrefs(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args.Positionals) == 0 {
		return fail(stderr, "Usage: mote device prefs <get|set|delete> ...")
	}
	action := strings.ToLower(strings.TrimSpace(args.Positionals[0]))
	subArgs := withPositionals(args, args.Positionals[1:])
	switch action {
	case "get":
		return runPrefsGet(subArgs, getenv, stdout, stderr)
	case "set":
		return runPrefsSet(subArgs, getenv, stdout, stderr)
	case "delete":
		return runPrefsDelete(subArgs, getenv, stdout, stderr)
	default:
		return fail(stderr, "Unknown prefs subcommand %q. Use get, set, or delete.", action)
	}
}

func runPrefsGet(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit, rest := splitOptionalActionSession(args.Positionals, getenv)
	if len(rest) < 1 || len(rest) > 2 {
		return fail(stderr, "Usage: mote device prefs get [sessionId] <app> [key] [--file <name>] [--json]")
	}
	app := strings.TrimSpace(rest[0])
	key := ""
	if len(rest) == 2 {
		key = rest[1]
	}
	file, _ := args.stringFlag("file")
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	q := url.Values{}
	q.Set("app", app)
	if key != "" {
		q.Set("key", key)
	}
	if file != "" {
		q.Set("file", file)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "GET", sessionID, "/prefs?"+q.Encode(), nil, 30_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	if outputFormat == "json" {
		_, _ = fmt.Fprintln(stdout, strings.TrimSpace(string(raw)))
		return 0
	}
	var resp struct {
		Entries []struct {
			Key   string `json:"key"`
			Type  string `json:"type"`
			Value any    `json:"value"`
		} `json:"entries"`
	}
	if jsonErr := json.Unmarshal(raw, &resp); jsonErr != nil {
		_, _ = fmt.Fprintln(stdout, strings.TrimSpace(string(raw)))
		return 0
	}
	for _, e := range resp.Entries {
		_, _ = fmt.Fprintf(stdout, "%s (%s) = %v\n", e.Key, e.Type, e.Value)
	}
	return 0
}

func runPrefsSet(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit, rest := splitOptionalActionSession(args.Positionals, getenv)
	if len(rest) != 3 {
		return fail(stderr, "Usage: mote device prefs set [sessionId] <app> <key> <value> [--type string|int|bool|float] [--file <name>] [--json]")
	}
	app := strings.TrimSpace(rest[0])
	key := rest[1]
	value := rest[2]
	prefType, _ := args.stringFlag("type")
	if prefType != "" {
		prefType = strings.ToLower(strings.TrimSpace(prefType))
		switch prefType {
		case "string", "int", "bool", "float":
		default:
			return fail(stderr, "--type must be string, int, bool, or float.")
		}
	}
	file, _ := args.stringFlag("file")
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	payload := map[string]any{
		"app":   app,
		"key":   key,
		"value": value,
	}
	if prefType != "" {
		payload["type"] = prefType
	}
	if file != "" {
		payload["file"] = file
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "PUT", sessionID, "/prefs", payload, 30_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	return outputSimpleActionResponse(raw, outputFormat, fmt.Sprintf("Set preference %s on %s.", key, app), sessionID, stdout)
}

func runPrefsDelete(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit, rest := splitOptionalActionSession(args.Positionals, getenv)
	if len(rest) != 2 {
		return fail(stderr, "Usage: mote device prefs delete [sessionId] <app> <key> [--file <name>] [--json]")
	}
	app := strings.TrimSpace(rest[0])
	key := rest[1]
	file, _ := args.stringFlag("file")
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	q := url.Values{}
	q.Set("app", app)
	q.Set("key", key)
	if file != "" {
		q.Set("file", file)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "DELETE", sessionID, "/prefs?"+q.Encode(), nil, 30_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	return outputSimpleActionResponse(raw, outputFormat, fmt.Sprintf("Deleted preference %s on %s.", key, app), sessionID, stdout)
}
