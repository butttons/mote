package mcp

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestSessionMarkAndStateListDelete(t *testing.T) {
	daemon := newMCPTestDaemon(t, func(req mcpTestRequest) mcpTestResponse {
		switch {
		case req.Method == http.MethodPost && req.Path == "/api/sessions/sess_1/mark":
			return mcpTestResponse{Status: 200, Body: map[string]any{"ok": true, "label": "checkout", "actor": "agent"}}
		case req.Method == http.MethodGet && req.Path == "/api/state":
			return mcpTestResponse{Status: 200, Body: map[string]any{"states": []map[string]any{{"name": "logged-in"}}}}
		case req.Method == http.MethodDelete && req.Path == "/api/state/logged-in":
			return mcpTestResponse{Status: 200, Body: map[string]any{"ok": true, "name": "logged-in"}}
		case req.Method == http.MethodPost && req.Path == "/api/sessions/sess_1/state/save":
			return mcpTestResponse{Status: 200, Body: map[string]any{"ok": true, "name": "logged-in"}}
		default:
			return mcpTestResponse{Status: 404, Body: map[string]any{"error": "not found", "code": "NOT_FOUND"}}
		}
	})

	getenv := func(key string) string {
		if key == "MOTE_HOSTS" || key == "MOTE_URL" {
			return daemon.URL()
		}
		return ""
	}
	server := newMoteMCPServer(newMoteClient(getenv, false))

	t.Run("session_mark", func(t *testing.T) {
		res := server.callTool("session_mark", map[string]any{"sessionId": "sess_1", "label": "checkout"})
		if res.IsError {
			t.Fatalf("unexpected error: %+v", res)
		}
		var body map[string]any
		if err := json.Unmarshal([]byte(res.Content[0].Text), &body); err != nil {
			t.Fatalf("invalid json: %v", err)
		}
		if body["label"] != "checkout" {
			t.Fatalf("expected label=checkout, got %+v", body)
		}
	})

	t.Run("session_state list", func(t *testing.T) {
		res := server.callTool("session_state", map[string]any{"action": "list"})
		if res.IsError {
			t.Fatalf("unexpected error: %+v", res)
		}
		var body map[string]any
		if err := json.Unmarshal([]byte(res.Content[0].Text), &body); err != nil {
			t.Fatalf("invalid json: %v", err)
		}
		if _, ok := body["states"]; !ok {
			t.Fatalf("expected states in response, got %+v", body)
		}
	})

	t.Run("session_state delete", func(t *testing.T) {
		res := server.callTool("session_state", map[string]any{"action": "delete", "name": "logged-in"})
		if res.IsError {
			t.Fatalf("unexpected error: %+v", res)
		}
		var body map[string]any
		if err := json.Unmarshal([]byte(res.Content[0].Text), &body); err != nil {
			t.Fatalf("invalid json: %v", err)
		}
		if body["name"] != "logged-in" {
			t.Fatalf("expected name=logged-in, got %+v", body)
		}
	})

	t.Run("session_state save", func(t *testing.T) {
		res := server.callTool("session_state", map[string]any{
			"action":    "save",
			"sessionId": "sess_1",
			"name":      "logged-in",
			"app":       "com.example.app",
		})
		if res.IsError {
			t.Fatalf("unexpected error: %+v", res)
		}
	})
}
