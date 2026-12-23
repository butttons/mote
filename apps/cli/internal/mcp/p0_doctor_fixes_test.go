package mcp

import (
	"net/http"
	"strings"
	"testing"

	"github.com/butttons/mote/apps/cli/internal/client"
)

func bodyObject(body any) map[string]any {
	if object, ok := body.(map[string]any); ok {
		return object
	}
	return map[string]any{}
}

func mcpLeaseSessionFixture() map[string]any {
	return map[string]any{
		"id":       "sess_reused",
		"name":     "reuse-me",
		"platform": "ios",
		"status":   "running",
		"device": map[string]any{
			"templateId": "iphone-17-pro",
			"name":       "iPhone 17 Pro",
			"runtime":    "iOS 26.4",
			"udid":       "UDID-1",
		},
	}
}

func TestMCPLeaseReuseSessionIDNonEmpty(t *testing.T) {
	client.CloseWSRPCClients()
	t.Cleanup(client.CloseWSRPCClients)
	daemon := newMCPTestDaemon(t, func(request mcpTestRequest) mcpTestResponse {
		if request.Method == http.MethodPost && request.Path == "/api/sessions" {
			return mcpTestJSON(http.StatusOK, map[string]any{
				"session": mcpLeaseSessionFixture(),
				"reused":  true,
			})
		}
		return mcpTestJSON(http.StatusNotFound, map[string]any{"error": "not found"})
	})
	c := connectMCPPipeClient(t, false, mcpTestEnv(daemon.URL()))
	lease := toolJSON(t, c.callTool("session_lease", map[string]any{
		"platform": "ios",
		"name":     "reuse-me",
	}))
	if lease["sessionId"] != "sess_reused" {
		t.Fatalf("session_lease sessionId = %#v, want sess_reused; lease=%#v", lease["sessionId"], lease)
	}
}

func TestMCPMultiHostStopsOnNonSessionNotFound(t *testing.T) {
	client.CloseWSRPCClients()
	t.Cleanup(client.CloseWSRPCClients)

	const (
		selectorMessage = `Selector "Nope" not found. Closest matches: @e1 "Continue", @e2 "Cancel", @e3 "Done"`
		waitTimeoutMsg  = `Timed out waiting for text "Never". Closest matches: @e1 "Loading"`
	)
	failing := newMCPTestDaemon(t, func(request mcpTestRequest) mcpTestResponse {
		switch {
		case request.Method == http.MethodPost && request.Path == "/api/sessions/sess_1/input":
			return mcpTestJSON(404, map[string]any{
				"error": selectorMessage,
				"code":  "SELECTOR_NOT_FOUND",
			})
		case request.Method == http.MethodPost && request.Path == "/api/sessions/sess_1/wait":
			return mcpTestJSON(408, map[string]any{
				"error": waitTimeoutMsg,
				"code":  "WAIT_TIMEOUT",
			})
		default:
			return mcpTestSessionNotFound("sess_1")
		}
	})
	healthy := newMCPTestDaemon(t, mcpTestDefaultHandler)
	c := connectMCPPipeClient(t, false, mcpTestEnv(failing.URL(), healthy.URL()))

	tap := c.callTool("session_tap", map[string]any{"sessionId": "sess_1", "selector": "Nope"})
	if !tap.IsError || len(tap.Content) == 0 || !strings.Contains(tap.Content[0].Text, selectorMessage) {
		t.Fatalf("session_tap error = %#v", tap)
	}
	if len(healthy.recorded()) != 0 {
		t.Fatalf("healthy host must not be probed after SELECTOR_NOT_FOUND: %#v", healthy.recorded())
	}

	wait := c.callTool("session_wait", map[string]any{"sessionId": "sess_1", "text": "Never"})
	if !wait.IsError || len(wait.Content) == 0 || !strings.Contains(wait.Content[0].Text, waitTimeoutMsg) {
		t.Fatalf("session_wait error = %#v", wait)
	}
	if len(healthy.recorded()) != 0 {
		t.Fatalf("healthy host must not be probed after WAIT_TIMEOUT: %#v", healthy.recorded())
	}

	snapshot := toolJSON(t, c.callTool("session_snapshot", map[string]any{"sessionId": "sess_1"}))
	if snapshot["ok"] != true || len(healthy.recorded()) == 0 {
		t.Fatalf("SESSION_NOT_FOUND fallback snapshot = %#v healthy=%#v", snapshot, healthy.recorded())
	}
}

func TestMCPWaitIdleAndBatchIdle(t *testing.T) {
	client.CloseWSRPCClients()
	t.Cleanup(client.CloseWSRPCClients)

	daemon := newMCPTestDaemon(t, func(request mcpTestRequest) mcpTestResponse {
		switch {
		case request.Method == http.MethodPost && request.Path == "/api/sessions/sess_1/wait":
			return mcpTestJSON(http.StatusOK, map[string]any{
				"ok":        true,
				"matched":   true,
				"idle":      true,
				"elapsedMs": 12,
				"elements":  []any{},
			})
		case request.Method == http.MethodPost && request.Path == "/api/sessions/sess_1/batch":
			return mcpTestJSON(http.StatusOK, map[string]any{
				"ok":        true,
				"elapsedMs": 5,
				"results":   []any{},
			})
		default:
			return mcpTestJSON(http.StatusNotFound, map[string]any{"error": "not found"})
		}
	})
	c := connectMCPPipeClient(t, false, mcpTestEnv(daemon.URL()))

	wait := toolJSON(t, c.callTool("session_wait", map[string]any{
		"sessionId": "sess_1",
		"idle":      true,
	}))
	if wait["ok"] != true || wait["matched"] != true || wait["idle"] != true {
		t.Fatalf("session_wait idle = %#v", wait)
	}

	batch := toolJSON(t, c.callTool("session_batch", map[string]any{
		"sessionId": "sess_1",
		"actions": []any{
			map[string]any{"type": "wait", "idle": true},
		},
	}))
	if batch["ok"] != true {
		t.Fatalf("session_batch idle = %#v", batch)
	}

	var waitBody, batchBody map[string]any
	for _, request := range daemon.recorded() {
		switch request.Path {
		case "/api/sessions/sess_1/wait":
			waitBody = bodyObject(request.Body)
		case "/api/sessions/sess_1/batch":
			batchBody = bodyObject(request.Body)
		}
	}
	if waitBody["idle"] != true {
		t.Fatalf("session_wait request body = %#v", waitBody)
	}
	if _, exists := waitBody["text"]; exists {
		t.Fatalf("session_wait idle should not send text: %#v", waitBody)
	}
	actions, _ := batchBody["actions"].([]any)
	if len(actions) != 1 {
		t.Fatalf("session_batch actions = %#v", batchBody["actions"])
	}
	action, _ := actions[0].(map[string]any)
	if action["type"] != "wait" || action["idle"] != true {
		t.Fatalf("session_batch wait action = %#v", action)
	}

	invalid := c.callTool("session_wait", map[string]any{"sessionId": "sess_1"})
	if !invalid.IsError || len(invalid.Content) == 0 {
		t.Fatalf("session_wait missing condition = %#v", invalid)
	}
	if strings.Contains(invalid.Content[0].Text, ". at ") ||
		strings.HasSuffix(strings.TrimSpace(invalid.Content[0].Text), " at") {
		t.Fatalf("session_wait validation has trailing ' at ' typo: %q", invalid.Content[0].Text)
	}
}
