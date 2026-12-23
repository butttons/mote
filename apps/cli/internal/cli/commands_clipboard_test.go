package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClipboardAndLocationCLI(t *testing.T) {
	type reqLog struct {
		method string
		path   string
		body   map[string]any
	}
	var last reqLog
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		last = reqLog{method: r.Method, path: r.URL.Path, body: body}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/health":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "online", "apiVersion": 1})
		case r.Method == "GET" && r.URL.Path == "/api/sessions":
			_ = json.NewEncoder(w).Encode(map[string]any{"sessions": []map[string]any{{"id": "sess_1", "status": "running"}}})
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/clipboard"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "sessionId": "sess_1", "text": "hello world"})
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/clipboard"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "sessionId": "sess_1"})
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/location"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "sessionId": "sess_1", "lat": 35.6586, "lng": 139.7454})
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	getenv := testGetenv(t.TempDir(), map[string]string{"MOTE_URL": srv.URL, "MOTE_SESSION": "sess_1"})

	// device clipboard get --json
	code, stdout, stderr := runCLI(t, []string{"device", "clipboard", "sess_1", "get", "--json"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, `"hello world"`) {
		t.Fatalf("device clipboard get code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if last.method != "GET" || last.path != "/api/sessions/sess_1/clipboard" {
		t.Fatalf("device clipboard get req = %#v", last)
	}

	// device clipboard set --json
	code, stdout, stderr = runCLI(t, []string{"device", "clipboard", "sess_1", "set", "foo", "bar", "--json"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, `"ok": true`) {
		t.Fatalf("device clipboard set code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if last.method != "POST" || last.path != "/api/sessions/sess_1/clipboard" || last.body["text"] != "foo bar" {
		t.Fatalf("device clipboard set req = %#v", last)
	}

	// device help
	code, stdout, stderr = runCLI(t, []string{"device", "--help"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "clipboard") {
		t.Fatalf("device --help code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// device location --json
	code, stdout, stderr = runCLI(t, []string{"device", "location", "sess_1", "35.6586", "139.7454", "--json"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, `35.6586`) {
		t.Fatalf("device location code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if last.method != "POST" || last.path != "/api/sessions/sess_1/location" {
		t.Fatalf("device location req = %#v", last)
	}

	// device location invalid range
	code, _, _ = runCLI(t, []string{"device", "location", "sess_1", "95", "0"}, getenv)
	if code == 0 {
		t.Fatalf("expected non-zero exit for invalid lat")
	}
}
