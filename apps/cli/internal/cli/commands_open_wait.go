package cli

import (
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"strconv"
	"strings"
)

const (
	openWaitDefaultAppTimeoutMs = 20_000
	openWaitDefaultURLTimeoutMs = 60_000
	exitOpenWaitTimeout         = 3
)

func openWaitDefaultTimeoutMs(app string) int {
	lower := strings.ToLower(strings.TrimSpace(app))
	if strings.Contains(lower, "expo-development-client") || strings.Contains(lower, "://") {
		return openWaitDefaultURLTimeoutMs
	}
	return openWaitDefaultAppTimeoutMs
}

func parseOpenWaitOptions(args ParsedArgs, app string) (target string, timeoutMs int, enabled bool, err error) {
	raw, ok := args.stringFlag("wait-for")
	if !ok {
		return "", 0, false, nil
	}
	target = strings.TrimSpace(raw)
	if target == "" {
		return "", 0, false, fmt.Errorf("--wait-for requires a non-empty text or selector.")
	}
	timeoutMs = openWaitDefaultTimeoutMs(app)
	if rawTimeout, hasTimeout := args.stringFlag("timeout"); hasTimeout {
		parsed, parseErr := strconv.Atoi(strings.TrimSpace(rawTimeout))
		if parseErr != nil || parsed <= 0 {
			return "", 0, false, fmt.Errorf("--timeout must be a positive integer in milliseconds.")
		}
		timeoutMs = parsed
	}
	return target, timeoutMs, true, nil
}

func waitAfterOpen(hosts []client.Host, sessionID string, app string, target string, timeoutMs int, stderr io.Writer) int {
	payload := map[string]any{
		"timeoutMs": timeoutMs,
	}
	if strings.Contains(target, "=") {
		payload["selector"] = target
	} else {
		payload["text"] = target
	}
	_, raw, err := client.RequestOnHosts(hosts, "POST", sessionID, "/wait", payload, timeoutMs+15_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	var resp client.WaitResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return fail(stderr, "invalid wait response: %v", err)
	}
	if !resp.Matched {
		hint := ""
		lower := strings.ToLower(app)
		if strings.Contains(lower, "expo-development-client") || strings.Contains(lower, "://") {
			hint = " (the screen may still be bundling or on a splash screen)"
		}
		fmt.Fprintf(stderr, "Timed out waiting for %q on session %s after %dms%s.\n", target, sessionID, timeoutMs, hint)
		return exitOpenWaitTimeout
	}
	return client.ExitOK
}
