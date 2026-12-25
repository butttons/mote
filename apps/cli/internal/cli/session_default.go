package cli

import (
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"strings"
)

func looksLikeSessionID(token string) bool {
	return strings.HasPrefix(strings.TrimSpace(token), "sess_")
}

func splitOptionalActionSession(pos []string, getenv func(string) string) (string, []string) {
	if len(pos) == 0 {
		return "", pos
	}
	first := strings.TrimSpace(pos[0])
	if looksLikeSessionID(first) {
		return first, pos[1:]
	}
	if envSession := strings.TrimSpace(getenv("MOTE_SESSION")); envSession != "" && first == envSession {
		return first, pos[1:]
	}
	return "", pos
}

func resolveSessionForCommand(explicit string, getenv func(string) string) (string, error) {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return trimmed, nil
	}
	if envSession := strings.TrimSpace(getenv("MOTE_SESSION")); envSession != "" {
		return envSession, nil
	}
	hosts := client.LoadHosts(getenv)
	var active []client.Session
	var lastErr error
	reachable := 0
	for _, host := range hosts {
		raw, err := client.RequestJSON("GET", strings.TrimRight(host.URL, "/")+"/api/sessions", nil, 20_000, host.Token)
		if err != nil {
			lastErr = err
			continue
		}
		var sessions []client.Session
		if err := json.Unmarshal(raw, &sessions); err != nil {
			lastErr = fmt.Errorf("invalid sessions response from %s: %v", host.URL, err)
			continue
		}
		reachable++
		for _, session := range sessions {
			if session.Status == "running" || session.Status == "idle" {
				active = append(active, session)
			}
		}
	}
	if reachable == 0 {
		if lastErr != nil {
			return "", fmt.Errorf("%w\nRun: mote doctor", lastErr)
		}
		return "", fmt.Errorf("No active sessions found and no hosts are reachable.\nRun: mote doctor")
	}
	if len(active) == 1 {
		return active[0].ID, nil
	}
	if len(active) == 0 {
		return "", fmt.Errorf("No active sessions found. Pass <sessionId> or set MOTE_SESSION.\nRun: mote lease --platform ios\nRun: mote guide agent-loop")
	}
	labels := make([]string, 0, len(active))
	for _, session := range active {
		label := session.ID
		if session.Name != nil && strings.TrimSpace(*session.Name) != "" {
			label += " (" + strings.TrimSpace(*session.Name) + ")"
		}
		labels = append(labels, label)
	}
	return "", fmt.Errorf("Multiple active sessions found: %s. Pass <sessionId> or set MOTE_SESSION.\nRun: mote status", strings.Join(labels, ", "))
}
