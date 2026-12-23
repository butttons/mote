package cli

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestShareCommand(t *testing.T) {
	var method, path string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		path = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		gotBody = map[string]any{}
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"id":"cloud-1","url":"https://mote.now/r/cloud-1"}`))
	}))
	defer srv.Close()
	getenv := testGetenv(t.TempDir(), map[string]string{"MOTE_URL": srv.URL})

	code, stdout, stderr := runCLI(t, []string{"share", "rec_123", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("share --json code=%d stderr=%q", code, stderr)
	}
	if method != http.MethodPost || path != "/api/recordings/rec_123/share" {
		t.Fatalf("request = %s %s", method, path)
	}
	if len(gotBody) != 1 || gotBody["async"] != true {
		t.Fatalf("untrimmed payload should request async=true, got %#v", gotBody)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(stdout), &body); err != nil || body["ok"] != true || body["url"] != "https://mote.now/r/cloud-1" {
		t.Fatalf("share json = %v %s", err, stdout)
	}

	code, stdout, stderr = runCLI(t, []string{"share", "rec_123", "--from", "1:30", "--to", "2m15s", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("share trimmed code=%d stderr=%q", code, stderr)
	}
	if gotBody["fromSec"] != float64(90) || gotBody["toSec"] != float64(135) {
		t.Fatalf("trimmed payload = %#v, want fromSec=90 toSec=135", gotBody)
	}

	code, stdout, stderr = runCLI(t, []string{"share", "rec_123", "--start", "12.5", "--end", "45", "--human"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "https://mote.now/r/cloud-1") {
		t.Fatalf("share aliases code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if gotBody["fromSec"] != 12.5 || gotBody["toSec"] != float64(45) {
		t.Fatalf("alias payload = %#v, want fromSec=12.5 toSec=45", gotBody)
	}

	code, _, stderr = runCLI(t, []string{"share"}, getenv)
	if code == 0 || !strings.Contains(stderr, "recording id is required") {
		t.Fatalf("share missing arg code=%d stderr=%q", code, stderr)
	}

	code, _, stderr = runCLI(t, []string{"share", "rec_123", "--from", "30", "--to", "10"}, getenv)
	if code == 0 || !strings.Contains(stderr, "must be greater than --from") {
		t.Fatalf("share reversed range code=%d stderr=%q", code, stderr)
	}

	code, _, stderr = runCLI(t, []string{"share", "rec_123", "--from", "-5"}, getenv)
	if code == 0 || !strings.Contains(stderr, "must be >= 0") {
		t.Fatalf("share negative from code=%d stderr=%q", code, stderr)
	}

	code, _, stderr = runCLI(t, []string{"share", "rec_123", "--from"}, getenv)
	if code == 0 || !strings.Contains(stderr, "--from requires a timestamp value") {
		t.Fatalf("share bare --from code=%d stderr=%q", code, stderr)
	}
}

func TestParseClipTimestamp(t *testing.T) {
	valid := []struct {
		input string
		want  float64
	}{
		{"0", 0},
		{"45", 45},
		{"12.5", 12.5},
		{" 12.5 ", 12.5},
		{"1:30", 90},
		{"01:05.5", 65.5},
		{"01:02:03", 3723},
		{"1:02:03.25", 3723.25},
		{"1m30s", 90},
		{"90s", 90},
		{"500ms", 0.5},
		{"1h2m3s", 3723},
	}
	for _, tc := range valid {
		got, err := parseClipTimestamp(tc.input)
		if err != nil {
			t.Errorf("parseClipTimestamp(%q) unexpected error: %v", tc.input, err)
			continue
		}
		if math.Abs(got-tc.want) > 1e-6 {
			t.Errorf("parseClipTimestamp(%q) = %v, want %v", tc.input, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"   ",
		"abc",
		"-5",
		"-1m",
		"-01:00",
		"1:-10",
		"1:60",
		"1:99",
		"01:60:00",
		"01:00:60",
		"1:2:3:4",
		"NaN",
		"Inf",
		":30",
		"1:",
	}
	for _, raw := range invalid {
		if got, err := parseClipTimestamp(raw); err == nil {
			t.Errorf("parseClipTimestamp(%q) = %v, want error", raw, got)
		}
	}
}

func TestShareErrorReporting(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       string
		wantSubstr []string
		denySubstr []string
	}{
		{
			name:       "cloudflare 524 html",
			status:     524,
			body:       "<!DOCTYPE html><html><title>524: A timeout occurred</title></html>",
			wantSubstr: []string{"524", "A Timeout Occurred", "--from/--to"},
			denySubstr: []string{"<html", "DOCTYPE"},
		},
		{
			name:       "proxy 502 plain text",
			status:     502,
			body:       "Bad Gateway from upstream",
			wantSubstr: []string{"502 Bad Gateway", "Bad Gateway from upstream", "--from/--to"},
		},
		{
			name:       "daemon cloud 524 json",
			status:     502,
			body:       `{"error":"Mote Cloud upload failed (HTTP 524): timeout","code":"CLOUD_UPLOAD_FAILED","details":{"status":524}}`,
			wantSubstr: []string{"HTTP 524", "--from/--to"},
		},
		{
			name:       "not found has no trim hint",
			status:     404,
			body:       `{"error":"Recording missing not found.","code":"RECORDING_NOT_FOUND"}`,
			wantSubstr: []string{"404 Not Found", "Recording missing not found."},
			denySubstr: []string{"--from/--to"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			getenv := testGetenv(t.TempDir(), map[string]string{"MOTE_URL": srv.URL})
			code, _, stderr := runCLI(t, []string{"share", "rec_big"}, getenv)
			if code == 0 {
				t.Fatalf("expected non-zero exit code")
			}
			for _, sub := range tc.wantSubstr {
				if !strings.Contains(stderr, sub) {
					t.Errorf("stderr %q missing %q", stderr, sub)
				}
			}
			for _, sub := range tc.denySubstr {
				if strings.Contains(stderr, sub) {
					t.Errorf("stderr %q unexpectedly contains %q", stderr, sub)
				}
			}
		})
	}
}
