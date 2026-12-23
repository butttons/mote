package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDeviceOverridesCLI(t *testing.T) {
	var method, path string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		path = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		body = map[string]any{}
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"sessionId":"sess_1","platform":"ios","appearance":"dark","textSize":"xl","increaseContrast":"on","reduceMotion":"on","location":"37.7749,-122.4194"}`))
	}))
	defer srv.Close()
	getenv := testGetenv(t.TempDir(), map[string]string{"MOTE_URL": srv.URL})

	code, stdout, stderr := runCLI(t, []string{
		"device", "sess_1",
		"--appearance", "dark",
		"--text-size", "xl",
		"--increase-contrast", "on",
		"--reduce-motion", "on",
		"--location", "37.7749,-122.4194",
		"--json",
	}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("device code=%d stderr=%q", code, stderr)
	}
	if method != http.MethodPost || path != "/api/sessions/sess_1/device" {
		t.Fatalf("request = %s %s", method, path)
	}
	if body["appearance"] != "dark" || body["textSize"] != "xl" || body["increaseContrast"] != "on" ||
		body["reduceMotion"] != "on" || body["location"] != "37.7749,-122.4194" {
		t.Fatalf("device payload = %#v", body)
	}
	if !strings.Contains(stdout, `"ok": true`) {
		t.Fatalf("device stdout = %q", stdout)
	}

	// clear location and single override
	code, _, stderr = runCLI(t, []string{"device", "sess_1", "--location", "clear", "--json"}, getenv)
	if code != 0 || stderr != "" || body["location"] != "clear" || len(body) != 1 {
		t.Fatalf("device clear code=%d stderr=%q body=%#v", code, stderr, body)
	}

	// validation errors
	for _, argv := range [][]string{
		{"device", "sess_1"},
		{"device", "sess_1", "--appearance", "blue"},
		{"device", "sess_1", "--text-size", "huge"},
		{"device", "sess_1", "--increase-contrast", "maybe"},
		{"device", "sess_1", "--reduce-motion", "maybe"},
		{"device", "sess_1", "--location", "not-a-location"},
		{"device", "sess_1", "--location", "91,0"},
		{"device", "sess_1", "extra"},
	} {
		code, _, stderr = runCLI(t, argv, getenv)
		if code == 0 || stderr == "" {
			t.Fatalf("expected validation error for %v, code=%d stderr=%q", argv, code, stderr)
		}
	}

	code, stdout, stderr = runCLI(t, []string{"device", "--help"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "--appearance light|dark") || !strings.Contains(stdout, "--text-size <size>") {
		t.Fatalf("device help code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, _ = runCLI(t, []string{"--help"}, getenv)
	if code != 0 || !strings.Contains(stdout, "mote device [sessionId]") {
		t.Fatalf("root help missing device: code=%d", code)
	}
}
