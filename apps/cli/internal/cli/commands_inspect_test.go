package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectCommandFromHost(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/recordings/rec_inspect", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"recording": {
				"id": "rec_inspect",
				"sessionId": "sess_inspect",
				"name": "checkout-flow",
				"platform": "ios",
				"device": "iPhone 17 Pro",
				"durationSec": 125.5,
				"recordedAt": "2026-01-02T03:04:05.000Z",
				"expiresAt": null,
				"markerCount": 3,
				"hasVideo": true,
				"hasThumbnail": true
			},
			"markers": [
				{"t": 10, "kind": "open", "label": "Launch app", "ok": true},
				{"t": 42.5, "kind": "tap", "label": "Tap Continue", "ok": false, "error": "Ref not found", "agent": null},
				{"t": 80, "kind": "wait", "label": "Wait for feed", "ok": true, "durationMs": 2500, "geometry": {"kind": "tap", "durationMs": 999}}
			]
		}`))
	})
	logLines := make([]string, 0, 25)
	for i := 1; i <= 25; i++ {
		logLines = append(logLines, fmt.Sprintf(`{"ts":"2026-01-02T03:04:%02d.000Z","level":"info","tag":"App","message":"log line %d"}`, i, i))
	}
	encode := func() []byte {
		data, _ := json.Marshal(map[string]any{"recordingId": "rec_inspect", "lines": logLines})
		return data
	}
	mux.HandleFunc("/api/recordings/rec_inspect/logs", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(encode())
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": server.URL})

	code, stdout, stderr := runCLI(t, []string{"inspect", "rec_inspect", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("inspect --json code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("invalid inspect json: %v\n%s", err, stdout)
	}
	if result["ok"] != true || result["recordingId"] != "rec_inspect" || result["name"] != "checkout-flow" {
		t.Fatalf("inspect header = %#v", result)
	}
	if result["durationSec"].(float64) != 125.5 || result["actionCount"].(float64) != 3 || result["errorCount"].(float64) != 1 {
		t.Fatalf("inspect summary = %#v", result)
	}
	errorsList := result["errors"].([]any)
	if len(errorsList) != 1 {
		t.Fatalf("inspect errors = %#v", result["errors"])
	}
	errorMarker := errorsList[0].(map[string]any)
	if errorMarker["label"] != "Tap Continue" || errorMarker["error"] != "Ref not found" || errorMarker["ok"] != false {
		t.Fatalf("inspect error marker = %#v", errorMarker)
	}
	slowest := result["slowestSteps"].([]any)
	if len(slowest) != 1 {
		t.Fatalf("inspect slowest = %#v", result["slowestSteps"])
	}
	step := slowest[0].(map[string]any)
	if step["label"] != "Wait for feed" || step["durationMs"].(float64) != 2500 {
		t.Fatalf("inspect slowest step = %#v", step)
	}
	if _, hasLogs := result["logs"]; hasLogs {
		t.Fatalf("logs should be omitted without --logs: %#v", result["logs"])
	}

	// --errors filters markers/slowest to failed markers only.
	code, stdout, stderr = runCLI(t, []string{"inspect", "rec_inspect", "--errors", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("inspect --errors code=%d stderr=%q", code, stderr)
	}
	var filtered map[string]any
	if err := json.Unmarshal([]byte(stdout), &filtered); err != nil {
		t.Fatalf("invalid inspect --errors json: %v\n%s", err, stdout)
	}
	if filtered["actionCount"].(float64) != 3 || filtered["errorCount"].(float64) != 1 {
		t.Fatalf("inspect --errors summary = %#v", filtered)
	}
	markers := filtered["markers"].([]any)
	if len(markers) != 1 || markers[0].(map[string]any)["label"] != "Tap Continue" {
		t.Fatalf("inspect --errors markers = %#v", filtered["markers"])
	}
	if strings.Contains(stdout, "Wait for feed") {
		t.Fatalf("inspect --errors leaked non-error marker: %s", stdout)
	}

	// --logs returns the tail (default 20) and respects --lines.
	code, stdout, stderr = runCLI(t, []string{"inspect", "rec_inspect", "--logs", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("inspect --logs code=%d stderr=%q", code, stderr)
	}
	var logged map[string]any
	if err := json.Unmarshal([]byte(stdout), &logged); err != nil {
		t.Fatalf("invalid inspect --logs json: %v\n%s", err, stdout)
	}
	logs := logged["logs"].([]any)
	if len(logs) != 20 || !strings.Contains(logs[len(logs)-1].(string), "log line 25") || strings.Contains(logs[0].(string), "log line 1\"") {
		t.Fatalf("inspect --logs tail = %d %#v", len(logs), logs)
	}
	code, stdout, stderr = runCLI(t, []string{"inspect", "rec_inspect", "--logs", "--lines", "2", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("inspect --logs --lines code=%d stderr=%q", code, stderr)
	}
	logged = map[string]any{}
	if err := json.Unmarshal([]byte(stdout), &logged); err != nil {
		t.Fatalf("invalid inspect --lines json: %v", err)
	}
	logs = logged["logs"].([]any)
	if len(logs) != 2 || !strings.Contains(logs[0].(string), "log line 24") || !strings.Contains(logs[1].(string), "log line 25") {
		t.Fatalf("inspect --lines 2 logs = %#v", logs)
	}

	// Human output is concise and includes the key sections.
	code, stdout, stderr = runCLI(t, []string{"inspect", "rec_inspect", "--human"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("inspect --human code=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{"Recording: rec_inspect", "Duration:", "Actions: 3", "Errors: 1", "Error markers:", "Ref not found", "Slowest steps:", "Wait for feed"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("inspect --human missing %q:\n%s", want, stdout)
		}
	}
}

func TestInspectCommandLocalFallback(t *testing.T) {
	home := t.TempDir()
	recordingsDir := filepath.Join(home, "recordings")
	recDir := filepath.Join(recordingsDir, "rec_local")
	if err := os.MkdirAll(recDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recDir, "meta.json"), []byte(`{
		"id": "rec_local", "sessionId": "sess_local", "name": "local-replay",
		"platform": "android", "device": "Pixel 8", "durationSec": 61.2,
		"recordedAt": "2026-01-02T03:04:05.000Z", "markerCount": 2
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recDir, "markers.json"), []byte(`[
		{"t": 1.5, "kind": "tap", "label": "Open", "ok": true, "durationMs": 300},
		{"t": 12.0, "kind": "wait", "label": "Wait", "ok": false, "error": "timeout", "durationMs": 9000}
	]`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recDir, "logs.ndjson"), []byte("{\"message\":\"first\"}\n{\"message\":\"second\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	getenv := testGetenv(home, map[string]string{
		"MOTE_URL":            "http://127.0.0.1:1",
		"MOTE_RECORDINGS_DIR": recordingsDir,
	})

	code, stdout, stderr := runCLI(t, []string{"inspect", "rec_local", "--logs", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("inspect local code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("invalid local inspect json: %v\n%s", err, stdout)
	}
	if result["source"] != "local" || result["recordingId"] != "rec_local" || result["actionCount"].(float64) != 2 || result["errorCount"].(float64) != 1 {
		t.Fatalf("local inspect result = %#v", result)
	}
	if result["durationSec"].(float64) != 61.2 {
		t.Fatalf("local inspect duration = %#v", result["durationSec"])
	}
	slowest := result["slowestSteps"].([]any)
	if len(slowest) != 2 || slowest[0].(map[string]any)["label"] != "Wait" || slowest[0].(map[string]any)["durationMs"].(float64) != 9000 {
		t.Fatalf("local inspect slowest = %#v", result["slowestSteps"])
	}
	logs := result["logs"].([]any)
	if len(logs) != 2 || !strings.Contains(logs[0].(string), "first") || !strings.Contains(logs[1].(string), "second") {
		t.Fatalf("local inspect logs = %#v", result["logs"])
	}

	code, stdout, stderr = runCLI(t, []string{"inspect", "rec_local", "--format", "toon"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("inspect local toon code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "recordingId: rec_local") || !strings.Contains(stdout, "errorCount: 1") || !strings.Contains(stdout, "slow: 9.0s") {
		t.Fatalf("local inspect toon = %q", stdout)
	}

	code, _, stderr = runCLI(t, []string{"inspect"}, getenv)
	if code == 0 || !strings.Contains(stderr, "recording id is required") {
		t.Fatalf("inspect missing id code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, []string{"inspect", "../escape"}, getenv)
	if code == 0 || !strings.Contains(stderr, "invalid recording id") {
		t.Fatalf("inspect invalid id code=%d stderr=%q", code, stderr)
	}
}
