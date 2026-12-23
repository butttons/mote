package cli

import (
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"strings"
)

func runClipboard(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit, rest := splitOptionalActionSession(args.Positionals, getenv)
	if len(rest) == 0 || strings.TrimSpace(rest[0]) == "" {
		return fail(stderr, "Usage: mote clipboard [sessionId] <get | set <text>> [--json]")
	}
	sub := strings.ToLower(strings.TrimSpace(rest[0]))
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

	switch sub {
	case "get":
		if len(rest) > 1 {
			return fail(stderr, "Usage: mote clipboard [sessionId] get [--json]")
		}
		_, raw, err := client.RequestOnHosts(hosts, "GET", sessionID, "/clipboard", nil, 30_000)
		if err != nil {
			return client.FailError(stderr, err)
		}
		if outputFormat == formatJSON {
			client.PrintJSON(stdout, raw)
			return client.ExitOK
		}
		var resp struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &resp) == nil {
			fmt.Fprintln(stdout, resp.Text)
			return client.ExitOK
		}
		fmt.Fprintln(stdout, string(raw))
		return client.ExitOK

	case "set":
		if len(rest) < 2 {
			return fail(stderr, "Usage: mote clipboard [sessionId] set <text> [--json]")
		}
		text := strings.Join(rest[1:], " ")
		_, raw, err := client.RequestOnHosts(hosts, "POST", sessionID, "/clipboard", map[string]any{"text": text}, 30_000)
		if err != nil {
			return client.FailError(stderr, err)
		}
		return outputSimpleActionResponse(raw, outputFormat, fmt.Sprintf("Set clipboard on session %s.", sessionID), sessionID, stdout)

	default:
		return fail(stderr, "Usage: mote clipboard [sessionId] <get | set <text>> [--json]")
	}
}
