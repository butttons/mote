package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type bridgeCLIRequest struct {
	method string
	path   string
	body   map[string]any
}

func newBridgeCLIServer(t *testing.T) (*httptest.Server, func() []bridgeCLIRequest) {
	t.Helper()
	var mu sync.Mutex
	requests := []bridgeCLIRequest{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		var body map[string]any
		if len(bodyBytes) > 0 {
			_ = json.Unmarshal(bodyBytes, &body)
		}
		mu.Lock()
		requests = append(requests, bridgeCLIRequest{method: r.Method, path: r.URL.Path, body: body})
		mu.Unlock()
		switch {
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/state/save"):
			writeJSON(w, 200, map[string]any{
				"ok": true, "sessionId": "sess_x", "name": body["name"], "app": body["app"],
				"platform": "ios", "sizeBytes": 128, "updatedAt": "2026-12-18T10:00:00Z", "launched": body["launch"] == true,
			})
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/state/restore"):
			writeJSON(w, 200, map[string]any{
				"ok": true, "sessionId": "sess_x", "name": body["name"], "app": body["app"],
				"platform": "ios", "sizeBytes": 128, "launched": body["launch"] == true,
			})
		case r.Method == "GET" && r.URL.Path == "/api/state":
			writeJSON(w, 200, map[string]any{
				"states": []map[string]any{
					{"name": "checkpoint", "sizeBytes": 128, "updatedAt": "2026-12-18T10:00:00Z"},
				},
			})
		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/api/state/"):
			writeJSON(w, 200, map[string]any{"ok": true, "name": strings.TrimPrefix(r.URL.Path, "/api/state/")})
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/biometric"):
			writeJSON(w, 200, map[string]any{
				"ok": true, "sessionId": "sess_x", "action": body["action"], "platform": "ios",
			})
		default:
			writeJSON(w, 404, map[string]any{"error": "not found", "code": "NOT_FOUND"})
		}
	}))
	t.Cleanup(server.Close)
	return server, func() []bridgeCLIRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]bridgeCLIRequest{}, requests...)
	}
}

func TestStateCLICommands(t *testing.T) {
	server, getRequests := newBridgeCLIServer(t)
	getenv := testGetenv(t.TempDir(), map[string]string{"MOTE_URL": server.URL, "MOTE_SESSION": "sess_x"})

	code, stdout, stderr := runCLI(t, []string{"state", "save", "sess_x", "checkpoint", "com.example.app", "--json"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, `"ok": true`) {
		t.Fatalf("state save code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	reqs := getRequests()
	last := reqs[len(reqs)-1]
	if last.method != "POST" || last.path != "/api/sessions/sess_x/state/save" {
		t.Fatalf("state save request = %#v", last)
	}
	assertJSONEqual(t, last.body, map[string]any{"name": "checkpoint", "app": "com.example.app"})

	code, _, stderr = runCLI(t, []string{"state", "save", "checkpoint", "com.example.app", "--launch", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("state save --launch code=%d stderr=%q", code, stderr)
	}
	reqs = getRequests()
	last = reqs[len(reqs)-1]
	if last.path != "/api/sessions/sess_x/state/save" {
		t.Fatalf("state save default session request = %#v", last)
	}
	assertJSONEqual(t, last.body, map[string]any{"name": "checkpoint", "app": "com.example.app", "launch": true})

	code, _, stderr = runCLI(t, []string{"state", "restore", "checkpoint", "com.example.app", "--launch", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("state restore code=%d stderr=%q", code, stderr)
	}
	reqs = getRequests()
	last = reqs[len(reqs)-1]
	if last.method != "POST" || last.path != "/api/sessions/sess_x/state/restore" {
		t.Fatalf("state restore request = %#v", last)
	}
	assertJSONEqual(t, last.body, map[string]any{"name": "checkpoint", "app": "com.example.app", "launch": true})

	code, _, stderr = runCLI(t, []string{"state", "save", "bad/name", "com.example.app"}, getenv)
	if code != 1 || !strings.Contains(stderr, "state name must use") {
		t.Fatalf("state save invalid name code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, []string{"state", "save", "checkpoint"}, getenv)
	if code != 1 || !strings.Contains(stderr, "Usage:") {
		t.Fatalf("state save missing app code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, []string{"state", "bogus"}, getenv)
	if code != 1 || !strings.Contains(stderr, "unknown state subcommand") {
		t.Fatalf("state bogus subcommand code=%d stderr=%q", code, stderr)
	}

	code, stdout, stderr = runCLI(t, []string{"state", "list", "--json"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, `"checkpoint"`) {
		t.Fatalf("state list code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	reqs = getRequests()
	last = reqs[len(reqs)-1]
	if last.method != "GET" || last.path != "/api/state" {
		t.Fatalf("state list request = %#v", last)
	}
	code, stdout, stderr = runCLI(t, []string{"state", "list"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "states[1]{name,sizeBytes,updatedAt}:") || !strings.Contains(stdout, "checkpoint,128,2026-12-18T10:00:00Z") {
		t.Fatalf("state list toon code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	code, stdout, stderr = runCLI(t, []string{"state", "delete", "checkpoint", "--json"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, `"ok": true`) {
		t.Fatalf("state delete code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	reqs = getRequests()
	last = reqs[len(reqs)-1]
	if last.method != "DELETE" || last.path != "/api/state/checkpoint" {
		t.Fatalf("state delete request = %#v", last)
	}
	code, _, stderr = runCLI(t, []string{"state", "delete"}, getenv)
	if code != 1 || !strings.Contains(stderr, "Usage:") {
		t.Fatalf("state delete missing name code=%d stderr=%q", code, stderr)
	}

	code, stdout, stderr = runCLI(t, []string{"state", "--help"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "mote state save|restore") {
		t.Fatalf("state help code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, []string{"--help"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "mote state save|restore") || !strings.Contains(stdout, "mote device biometric") {
		t.Fatalf("global help code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestBiometricCLICommand(t *testing.T) {
	server, getRequests := newBridgeCLIServer(t)
	getenv := testGetenv(t.TempDir(), map[string]string{"MOTE_URL": server.URL, "MOTE_SESSION": "sess_x"})

	code, stdout, stderr := runCLI(t, []string{"device", "biometric", "match", "--json"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, `"action": "match"`) {
		t.Fatalf("device biometric match code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	reqs := getRequests()
	last := reqs[len(reqs)-1]
	if last.method != "POST" || last.path != "/api/sessions/sess_x/biometric" {
		t.Fatalf("biometric request = %#v", last)
	}
	assertJSONEqual(t, last.body, map[string]any{"action": "match"})

	code, _, stderr = runCLI(t, []string{"device", "biometric", "sess_x", "fail", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("device biometric fail code=%d stderr=%q", code, stderr)
	}
	reqs = getRequests()
	last = reqs[len(reqs)-1]
	if last.path != "/api/sessions/sess_x/biometric" {
		t.Fatalf("biometric fail request = %#v", last)
	}
	assertJSONEqual(t, last.body, map[string]any{"action": "fail"})

	code, _, stderr = runCLI(t, []string{"device", "biometric", "maybe"}, getenv)
	if code != 1 || !strings.Contains(stderr, `Biometric action must be "match" or "fail"`) {
		t.Fatalf("device biometric invalid action code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, []string{"device", "biometric"}, getenv)
	if code != 1 || !strings.Contains(stderr, "Usage:") {
		t.Fatalf("device biometric missing action code=%d stderr=%q", code, stderr)
	}
	code, stdout, stderr = runCLI(t, []string{"device", "--help"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "biometric") {
		t.Fatalf("device help code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}
