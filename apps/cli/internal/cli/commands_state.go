package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var cliStateNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

type appStateSnapshot struct {
	Name      string `json:"name"`
	SizeBytes int64  `json:"sizeBytes"`
	UpdatedAt string `json:"updatedAt"`
}

func isSafeCliStateName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	return cliStateNamePattern.MatchString(name)
}

func runState(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args.Positionals) == 0 {
		return fail(stderr, "state subcommand is required. Try: mote state save|restore|list|delete")
	}
	subcommand := strings.ToLower(strings.TrimSpace(args.Positionals[0]))
	subArgs := withPositionals(args, args.Positionals[1:])
	switch subcommand {
	case "save", "restore":
		return runStateSaveOrRestore(subcommand, subArgs, getenv, stdout, stderr)
	case "list":
		return runStateList(subArgs, getenv, stdout, stderr)
	case "delete", "remove":
		return runStateDelete(subArgs, getenv, stdout, stderr)
	default:
		return fail(stderr, "unknown state subcommand %q. Try: mote state save|restore|list|delete", subcommand)
	}
}

func runStateSaveOrRestore(subcommand string, args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit, rest := splitOptionalActionSession(args.Positionals, getenv)
	if len(rest) > 2 {
		return fail(stderr, "Usage: mote state %s [sessionId] <name> <app> [--launch] [--json]", subcommand)
	}
	name := ""
	app := ""
	if len(rest) > 0 {
		name = strings.TrimSpace(rest[0])
	}
	if len(rest) > 1 {
		app = strings.TrimSpace(rest[1])
	}
	if name == "" {
		if value, ok := args.stringFlag("name"); ok {
			name = strings.TrimSpace(value)
		}
	}
	if app == "" {
		if value, ok := args.stringFlag("app"); ok {
			app = strings.TrimSpace(value)
		}
	}
	if app == "" {
		if value, ok := args.stringFlagAny("bundle", "bundle-id", "package", "package-id"); ok {
			app = strings.TrimSpace(value)
		}
	}
	if name == "" || app == "" {
		return fail(stderr, "Usage: mote state %s [sessionId] <name> <app> [--launch] [--json]", subcommand)
	}
	if !isSafeCliStateName(name) {
		return fail(stderr, `state name must use letters, numbers, ".", "_" or "-" and cannot contain path separators.`)
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	payload := map[string]any{"name": name, "app": app}
	if args.truthyFlag("launch") {
		payload["launch"] = true
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "POST", sessionID, "/state/"+subcommand, payload, 300_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	verb := "Saved"
	if subcommand == "restore" {
		verb = "Restored"
	}
	successLine := fmt.Sprintf("%s app state %q (%s) on session %s.", verb, name, app, sessionID)
	return outputStateActionResponse(raw, outputFormat, successLine, stdout)
}

func outputStateActionResponse(raw []byte, outputFormat, successLine string, stdout io.Writer) int {
	if outputFormat == formatJSON {
		client.PrintJSON(stdout, raw)
		return client.ExitOK
	}
	if outputFormat == formatToon {
		var record map[string]json.RawMessage
		if json.Unmarshal(raw, &record) == nil {
			lines := []string{}
			keys := []string{"ok", "sessionId", "name", "app", "platform", "sizeBytes", "updatedAt", "launched"}
			for _, key := range keys {
				if value, ok := record[key]; ok && strings.TrimSpace(string(value)) != "" && string(value) != "null" {
					lines = append(lines, key+": "+strings.TrimSpace(string(value)))
				}
			}
			if len(lines) > 0 {
				fmt.Fprintln(stdout, strings.Join(lines, "\n"))
				return client.ExitOK
			}
		}
		fmt.Fprintln(stdout, successLine)
		return client.ExitOK
	}
	fmt.Fprintln(stdout, successLine)
	return client.ExitOK
}

func parseStateListResponse(raw []byte) []appStateSnapshot {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] == '[' {
		var states []appStateSnapshot
		if json.Unmarshal(trimmed, &states) == nil {
			return states
		}
		return nil
	}
	var envelope struct {
		States    []appStateSnapshot `json:"states"`
		Snapshots []appStateSnapshot `json:"snapshots"`
	}
	if json.Unmarshal(trimmed, &envelope) != nil {
		return nil
	}
	if envelope.States != nil {
		return envelope.States
	}
	return envelope.Snapshots
}

func runStateList(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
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
	for _, host := range hosts {
		body, err := client.RequestJSON("GET", strings.TrimRight(host.URL, "/")+"/api/state", nil, 30_000, host.Token)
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
		return client.ExitOK
	}
	states := parseStateListResponse(raw)
	if outputFormat == formatToon {
		if len(states) == 0 {
			fmt.Fprintln(stdout, "states: 0")
			return client.ExitOK
		}
		lines := []string{fmt.Sprintf("states[%d]{name,sizeBytes,updatedAt}:", len(states))}
		for _, snapshot := range states {
			fields := []string{
				toonTableField(snapshot.Name),
				strconv.FormatInt(snapshot.SizeBytes, 10),
				toonTableField(snapshot.UpdatedAt),
			}
			lines = append(lines, "  "+strings.Join(fields, ","))
		}
		fmt.Fprintln(stdout, strings.Join(lines, "\n"))
		return client.ExitOK
	}
	if len(states) == 0 {
		fmt.Fprintln(stdout, "No saved app states.")
		return client.ExitOK
	}
	for _, snapshot := range states {
		fmt.Fprintf(stdout, "%s  %d bytes  %s\n", snapshot.Name, snapshot.SizeBytes, snapshot.UpdatedAt)
	}
	return client.ExitOK
}

func runStateDelete(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args.Positionals) == 0 || strings.TrimSpace(args.Positionals[0]) == "" {
		return fail(stderr, "Usage: mote state delete <name> [--json]")
	}
	name := strings.TrimSpace(args.Positionals[0])
	if !isSafeCliStateName(name) {
		return fail(stderr, `state name must use letters, numbers, ".", "_" or "-" and cannot contain path separators.`)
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
		body, err := client.RequestJSON("DELETE", strings.TrimRight(host.URL, "/")+"/api/state/"+url.PathEscape(name), nil, 30_000, host.Token)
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
		return client.ExitOK
	}
	if outputFormat == formatToon {
		fmt.Fprintf(stdout, "ok: true\nname: %s\n", name)
		return client.ExitOK
	}
	fmt.Fprintf(stdout, "Deleted app state %q.\n", name)
	return client.ExitOK
}
