package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestOpenForceStopFlagSentToDaemon(t *testing.T) {
	var mu sync.Mutex
	var lastBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/sessions/sess_1/open" {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			lastBody = body
			mu.Unlock()
			writeJSON(w, 200, map[string]any{"ok": true, "sessionId": "sess_1", "app": body["app"]})
			return
		}
		writeJSON(w, 404, map[string]any{"error": "not found"})
	}))
	defer server.Close()

	getenv := testGetenv(t.TempDir(), map[string]string{"MOTE_HOSTS": server.URL})
	code, stdout, stderr := runCLI(t, []string{"open", "sess_1", "com.example.app", "--force-stop", "--human"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("open --force-stop code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	mu.Lock()
	body := lastBody
	mu.Unlock()
	if body["app"] != "com.example.app" || body["forceStop"] != true {
		t.Fatalf("unexpected open body: %#v", body)
	}
}

func TestLogsFiltersAndOutputFormats(t *testing.T) {
	var mu sync.Mutex
	var lastQuery string
	rawLines := []string{
		"12-21 19:00:01.001  100  200 D WifiScoreCard: noisy metric",
		"12-21 19:00:01.002  100  200 W BufferPoolAccessor2.0: bufferpool2",
		"12-21 19:00:01.003  555  666 I ReactNativeJS: ready com.example.app",
		"12-21 19:00:01.004  555  666 I ReactNativeJS: other line",
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/sessions/sess_1/logs" {
			mu.Lock()
			lastQuery = r.URL.RawQuery
			mu.Unlock()
			// Intentionally return unfiltered lines to verify client-side filtering too.
			writeJSON(w, 200, map[string]any{"lines": rawLines, "updatedAt": 123456})
			return
		}
		writeJSON(w, 404, map[string]any{"error": "not found"})
	}))
	defer server.Close()

	getenv := testGetenv(t.TempDir(), map[string]string{"MOTE_HOSTS": server.URL})

	// Default (no --json) prints plain readable text lines.
	code, stdout, stderr := runCLI(t, []string{
		"logs", "sess_1", "--lines", "50",
		"--app", "com.example.app",
		"--tag", "ReactNativeJS",
		"--grep", "ready",
	}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("logs text code=%d stderr=%q", code, stderr)
	}
	wantLine := "12-21 19:00:01.003  555  666 I ReactNativeJS: ready com.example.app\n"
	if stdout != wantLine {
		t.Fatalf("logs plain stdout = %q, want %q", stdout, wantLine)
	}
	mu.Lock()
	query := lastQuery
	mu.Unlock()
	for _, want := range []string{"lines=50", "app=com.example.app", "tag=ReactNativeJS", "grep=ready"} {
		if !strings.Contains(query, want) {
			t.Fatalf("expected query param %q in %q", want, query)
		}
	}

	// --json keeps JSON output with filtered lines.
	code, stdout, stderr = runCLI(t, []string{
		"logs", "sess_1",
		"--tag", "ReactNativeJS",
		"--grep", "ready",
		"--json",
	}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("logs --json code=%d stderr=%q", code, stderr)
	}
	var doc struct {
		Lines     []string `json:"lines"`
		UpdatedAt int64    `json:"updatedAt"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("invalid logs json: %v\n%s", err, stdout)
	}
	if len(doc.Lines) != 1 || !strings.Contains(doc.Lines[0], "ready com.example.app") || doc.UpdatedAt != 123456 {
		t.Fatalf("unexpected filtered logs json: %+v", doc)
	}
}
