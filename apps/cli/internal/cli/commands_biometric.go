package cli

import (
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"strings"
)

func runBiometric(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit, rest := splitOptionalActionSession(args.Positionals, getenv)
	if len(rest) == 0 || strings.TrimSpace(rest[0]) == "" || len(rest) > 1 {
		return fail(stderr, "Usage: mote biometric [sessionId] match|fail [--json]")
	}
	action := strings.ToLower(strings.TrimSpace(rest[0]))
	if action != "match" && action != "fail" {
		return fail(stderr, `Biometric action must be "match" or "fail".`)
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
	_, raw, err := client.RequestOnHosts(hosts, "POST", sessionID, "/biometric", map[string]any{"action": action}, 60_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	successLine := fmt.Sprintf("Simulated biometric %s on session %s.", action, sessionID)
	if outputFormat == formatJSON {
		client.PrintJSON(stdout, raw)
		return client.ExitOK
	}
	if outputFormat == formatToon {
		var record map[string]json.RawMessage
		if json.Unmarshal(raw, &record) == nil {
			lines := []string{}
			for _, key := range []string{"ok", "sessionId", "action", "platform"} {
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
