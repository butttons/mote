package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestStopWaitUploadJSON(t *testing.T) {
	var recCalls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/sessions/sess_upload/stop", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"sess_upload","status":"stopped"}`))
	})
	mux.HandleFunc("/api/recordings/sess_upload", func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&recCalls, 1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			// Nested wrapper, still uploading on first poll.
			_, _ = w.Write([]byte(`{"recording":{"id":"sess_upload","sessionId":"sess_upload","hasVideo":true,"storageState":"uploading","videoError":"","uploadError":""}}`))
			return
		}
		_, _ = w.Write([]byte(`{"recording":{"id":"sess_upload","sessionId":"sess_upload","hasVideo":true,"storageState":"remote","videoError":"","uploadError":"","viewUrl":"https://mote.now/app/test/recordings/sess_upload"}}`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": server.URL})

	code, stdout, stderr := runCLI(t, []string{"stop", "sess_upload", "--wait-upload", "--timeout", "10", "--json"}, getenv)
	if code != 0 {
		t.Fatalf("stop --wait-upload --json code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if atomic.LoadInt32(&recCalls) < 2 {
		t.Fatalf("expected at least 2 recording polls while uploading->remote, got %d", recCalls)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, stdout)
	}
	if payload["hasVideo"] != true {
		t.Fatalf("expected top-level hasVideo=true, got %#v", payload)
	}
	if payload["storageState"] != "remote" {
		t.Fatalf("expected top-level storageState=remote, got %#v", payload)
	}
	if payload["viewUrl"] != "https://mote.now/app/test/recordings/sess_upload" {
		t.Fatalf("expected top-level viewUrl, got %#v", payload["viewUrl"])
	}
	rec, ok := payload["recording"].(map[string]any)
	if !ok || rec["storageState"] != "remote" || rec["hasVideo"] != true {
		t.Fatalf("expected enriched recording object, got %#v", payload["recording"])
	}
}
