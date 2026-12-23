package telemetry

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type capturedRequest struct {
	method      string
	path        string
	contentType string
	body        map[string]any
	rawBody     []byte
}

func setupTelemetryEnv(t *testing.T, home string, extra map[string]string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("DO_NOT_TRACK", "")
	t.Setenv("MOTE_NO_TELEMETRY", "")
	t.Setenv("MOTE_TELEMETRY_URL", "")
	t.Setenv("CI", "")
	t.Setenv("GITHUB_ACTIONS", "")
	t.Setenv("BUILDKITE", "")
	t.Setenv("GITLAB_CI", "")
	for key, value := range extra {
		t.Setenv(key, value)
	}
}

func startTelemetryServer(t *testing.T) (*httptest.Server, <-chan capturedRequest) {
	t.Helper()
	ch := make(chan capturedRequest, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		ch <- capturedRequest{
			method:      r.Method,
			path:        r.URL.Path,
			contentType: r.Header.Get("Content-Type"),
			body:        body,
			rawBody:     raw,
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	return srv, ch
}

func waitRequest(t *testing.T, ch <-chan capturedRequest) capturedRequest {
	t.Helper()
	select {
	case req := <-ch:
		return req
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for telemetry request")
		return capturedRequest{}
	}
}

func writeTestConfig(t *testing.T, home string, doc map[string]any) string {
	t.Helper()
	path := filepath.Join(home, ".mote", "config.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readTestConfig(t *testing.T, home string) map[string]any {
	t.Helper()
	path := filepath.Join(home, ".mote", "config.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	defer func() { os.Stderr = old }()
	fn()
	_ = w.Close()
	data, _ := io.ReadAll(r)
	_ = r.Close()
	return string(data)
}

func TestOptOutChecksShortCircuitBeforeNetwork(t *testing.T) {
	cases := []struct {
		name       string
		env        map[string]string
		config     map[string]any
		wantConfig bool
	}{
		{name: "DO_NOT_TRACK=1", env: map[string]string{"DO_NOT_TRACK": "1"}},
		{name: "DO_NOT_TRACK=anything", env: map[string]string{"DO_NOT_TRACK": "false"}},
		{name: "MOTE_NO_TELEMETRY=1", env: map[string]string{"MOTE_NO_TELEMETRY": "1"}},
		{name: "MOTE_NO_TELEMETRY=true", env: map[string]string{"MOTE_NO_TELEMETRY": "true"}},
		{name: "config telemetry false", config: map[string]any{"telemetry": false}, wantConfig: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			extra := map[string]string{}
			for k, v := range tc.env {
				extra[k] = v
			}
			var server *httptest.Server
			var count *atomic.Int32
			if tc.env != nil || tc.config != nil {
				var requests atomic.Int32
				count = &requests
				server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests.Add(1)
					w.WriteHeader(http.StatusNoContent)
				}))
				t.Cleanup(server.Close)
				extra["MOTE_TELEMETRY_URL"] = server.URL + "/v1/events"
			}
			setupTelemetryEnv(t, home, extra)
			if tc.config != nil {
				writeTestConfig(t, home, tc.config)
			}

			stderr := captureStderr(t, func() {
				TrackCommand("lease", "ios", "0.1.0", true, 10)
				TrackCrash("lease", "0.1.0", "boom", []byte("stack"))
			})
			if stderr != "" {
				t.Fatalf("notice should not print when opted out, got %q", stderr)
			}
			time.Sleep(75 * time.Millisecond)
			if count != nil && count.Load() != 0 {
				t.Fatalf("expected zero network calls, got %d", count.Load())
			}
			configPath := filepath.Join(home, ".mote", "config.json")
			if !tc.wantConfig {
				if _, err := os.Stat(configPath); !os.IsNotExist(err) {
					t.Fatalf("config should not be created when opted out by env: err=%v", err)
				}
			} else {
				doc := readTestConfig(t, home)
				if _, ok := doc["installId"]; ok {
					t.Fatalf("opted-out config should not get installId: %#v", doc)
				}
				if _, ok := doc["telemetryNoticeShown"]; ok {
					t.Fatalf("opted-out config should not set notice flag: %#v", doc)
				}
			}
		})
	}
}

func TestDO_NOT_TRACKZeroAndEmptyStayEnabled(t *testing.T) {
	for _, value := range []string{"", "0"} {
		t.Run("value="+value, func(t *testing.T) {
			home := t.TempDir()
			srv, ch := startTelemetryServer(t)
			writeTestConfig(t, home, map[string]any{"installId": "id-1", "telemetryNoticeShown": true})
			setupTelemetryEnv(t, home, map[string]string{
				"DO_NOT_TRACK":       value,
				"MOTE_TELEMETRY_URL": srv.URL + "/v1/events",
			})
			TrackCommand("tap", "", "0.1.0", true, 1)
			req := waitRequest(t, ch)
			if req.body["event"] != "cmd" {
				t.Fatalf("expected cmd event, got %#v", req.body)
			}
		})
	}
}

func TestTrackCommandPayloadInstallIDPersistenceAndNotice(t *testing.T) {
	home := t.TempDir()
	srv, ch := startTelemetryServer(t)
	setupTelemetryEnv(t, home, map[string]string{"MOTE_TELEMETRY_URL": srv.URL + "/v1/events"})

	var stderr string
	stderr = captureStderr(t, func() {
		TrackCommand("lease", "ios", "0.1.0", true, 142)
	})
	if strings.Count(stderr, noticeText) != 1 {
		t.Fatalf("expected one first-run notice, got %q", stderr)
	}

	req := waitRequest(t, ch)
	if req.method != http.MethodPost || req.path != "/v1/events" {
		t.Fatalf("unexpected request %s %s", req.method, req.path)
	}
	if req.contentType != "application/json" {
		t.Fatalf("content-type = %q", req.contentType)
	}
	uuidPattern := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	installID, _ := req.body["install_id"].(string)
	if !uuidPattern.MatchString(installID) {
		t.Fatalf("install_id is not a UUID v4: %q", installID)
	}
	wantFields := map[string]any{
		"install_id":  installID,
		"event":       "cmd",
		"cmd":         "lease",
		"platform":    "ios",
		"os":          runtime.GOOS,
		"arch":        runtime.GOARCH,
		"version":     "0.1.0",
		"ok":          true,
		"ci":          false,
		"duration_ms": float64(142),
	}
	for key, want := range wantFields {
		if got := req.body[key]; got != want {
			t.Fatalf("payload[%q] = %#v, want %#v (payload=%#v)", key, got, want, req.body)
		}
	}
	if len(req.body) != len(wantFields) {
		t.Fatalf("unexpected payload fields: %#v", req.body)
	}

	doc := readTestConfig(t, home)
	if got, _ := doc["installId"].(string); got != installID {
		t.Fatalf("persisted installId = %q, want %q", got, installID)
	}
	if shown, _ := doc["telemetryNoticeShown"].(bool); !shown {
		t.Fatalf("telemetryNoticeShown not persisted: %#v", doc)
	}

	stderr = captureStderr(t, func() {
		TrackCommand("tap", "", "0.1.0", false, 7)
	})
	if stderr != "" {
		t.Fatalf("notice should only print once, got %q", stderr)
	}
	req2 := waitRequest(t, ch)
	if got, _ := req2.body["install_id"].(string); got != installID {
		t.Fatalf("second install_id = %q, want %q", got, installID)
	}
	if got := req2.body["ok"]; got != false {
		t.Fatalf("second ok = %#v, want false", got)
	}
	if got := req2.body["duration_ms"]; got != float64(7) {
		t.Fatalf("second duration_ms = %#v, want 7", got)
	}
	if _, exists := req2.body["platform"]; exists {
		t.Fatalf("empty platform should be omitted: %#v", req2.body)
	}
}

func TestTrackCommandCIDetection(t *testing.T) {
	for _, key := range []string{"CI", "GITHUB_ACTIONS", "BUILDKITE", "GITLAB_CI"} {
		t.Run(key, func(t *testing.T) {
			home := t.TempDir()
			srv, ch := startTelemetryServer(t)
			writeTestConfig(t, home, map[string]any{"installId": "id-ci", "telemetryNoticeShown": true})
			setupTelemetryEnv(t, home, map[string]string{
				key:                  "true",
				"MOTE_TELEMETRY_URL": srv.URL + "/v1/events",
			})
			TrackCommand("status", "", "0.1.0", true, 3)
			req := waitRequest(t, ch)
			if req.body["ci"] != true {
				t.Fatalf("%s should set ci=true, got %#v", key, req.body["ci"])
			}
		})
	}
}

func TestTrackCrashScrubsStackAndTruncates(t *testing.T) {
	home := t.TempDir()
	srv, ch := startTelemetryServer(t)
	writeTestConfig(t, home, map[string]any{"installId": "crash-install", "telemetryNoticeShown": true})
	setupTelemetryEnv(t, home, map[string]string{"MOTE_TELEMETRY_URL": srv.URL + "/v1/events"})

	stack := "goroutine 1 [running]:\n" +
		"main.run(...)\n" +
		"\t" + filepath.Join(home, "Work", "local-sim", "apps", "cli", "main.go") + ":123 +0x1d\n" +
		"runtime/debug.Stack()\n" +
		"\t/usr/local/go/src/runtime/debug/stack.go:26 +0x5e\n" +
		"open " + filepath.Join(home, "secret.txt") + ": permission denied\n" +
		strings.Repeat("x", 5000)

	TrackCrash("tap", "0.1.0", errors.New("secret panic value"), []byte(stack))
	req := waitRequest(t, ch)
	if req.body["event"] != "crash" || req.body["cmd"] != "tap" {
		t.Fatalf("unexpected crash payload: %#v", req.body)
	}
	if req.body["error_kind"] != "error" {
		t.Fatalf("error_kind = %#v, want error", req.body["error_kind"])
	}
	gotStack, _ := req.body["stack"].(string)
	if !strings.Contains(gotStack, "apps/cli/main.go:123") {
		t.Fatalf("stack should keep apps/cli relative path, got %q", gotStack)
	}
	if strings.Contains(gotStack, home) || strings.Contains(gotStack, "/usr/local/go") {
		t.Fatalf("stack leaked absolute/home path: %q", gotStack)
	}
	if strings.Contains(gotStack, "secret panic value") {
		t.Fatalf("stack leaked panic value: %q", gotStack)
	}
	if len(gotStack) > maxStackChars || len([]rune(gotStack)) > maxStackChars {
		t.Fatalf("stack too long: %d bytes / %d runes", len(gotStack), len([]rune(gotStack)))
	}
	if got := req.body["install_id"]; got != "crash-install" {
		t.Fatalf("install_id = %#v", got)
	}
	if got := panicKind("boom"); got != "string" {
		t.Fatalf("panicKind(string) = %q, want string", got)
	}
}

func TestTrackCommandIsFireAndForget(t *testing.T) {
	home := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(350 * time.Millisecond)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	writeTestConfig(t, home, map[string]any{"installId": "id-fast", "telemetryNoticeShown": true})
	setupTelemetryEnv(t, home, map[string]string{"MOTE_TELEMETRY_URL": srv.URL + "/v1/events"})

	start := time.Now()
	TrackCommand("status", "", "0.1.0", true, 1)
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("TrackCommand blocked for %v", elapsed)
	}
}

func TestTrackCrashHonorsTimeout(t *testing.T) {
	home := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(600 * time.Millisecond)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	writeTestConfig(t, home, map[string]any{"installId": "id-slow", "telemetryNoticeShown": true})
	setupTelemetryEnv(t, home, map[string]string{"MOTE_TELEMETRY_URL": srv.URL + "/v1/events"})

	start := time.Now()
	TrackCrash("tap", "0.1.0", "boom", []byte("stack"))
	elapsed := time.Since(start)
	if elapsed > 500*time.Millisecond {
		t.Fatalf("TrackCrash should time out at 250ms, took %v", elapsed)
	}
}

func TestStatusAndSetEnabled(t *testing.T) {
	home := t.TempDir()
	env := map[string]string{"HOME": home}
	getenv := func(key string) string { return env[key] }

	if enabled, reason := Status(getenv); !enabled || reason != "" {
		t.Fatalf("default status = %v, %q; want enabled", enabled, reason)
	}
	if err := SetEnabled(getenv, false); err != nil {
		t.Fatal(err)
	}
	doc := readTestConfig(t, home)
	if doc["telemetry"] != false {
		t.Fatalf("telemetry = %#v, want false", doc["telemetry"])
	}
	if enabled, reason := Status(getenv); enabled || reason != "config" {
		t.Fatalf("disabled status = %v, %q; want config", enabled, reason)
	}

	writeTestConfig(t, home, map[string]any{"installId": "keep-me", "telemetryNoticeShown": true, "telemetry": false})
	if err := SetEnabled(getenv, true); err != nil {
		t.Fatal(err)
	}
	doc = readTestConfig(t, home)
	if doc["telemetry"] != true || doc["installId"] != "keep-me" {
		t.Fatalf("SetEnabled did not preserve existing config: %#v", doc)
	}
	if enabled, _ := Status(getenv); !enabled {
		t.Fatal("expected enabled after SetEnabled(true)")
	}

	env["DO_NOT_TRACK"] = "1"
	if enabled, reason := Status(getenv); enabled || reason != "DO_NOT_TRACK" {
		t.Fatalf("DO_NOT_TRACK status = %v, %q", enabled, reason)
	}
	env["DO_NOT_TRACK"] = "0"
	env["MOTE_NO_TELEMETRY"] = "true"
	if enabled, reason := Status(getenv); enabled || reason != "MOTE_NO_TELEMETRY" {
		t.Fatalf("MOTE_NO_TELEMETRY status = %v, %q", enabled, reason)
	}
	env["MOTE_NO_TELEMETRY"] = "false"
	if enabled, _ := Status(getenv); !enabled {
		t.Fatal("MOTE_NO_TELEMETRY=false should not disable")
	}
}

func TestEndpointURL(t *testing.T) {
	empty := func(string) string { return "" }
	if got := endpointURL(empty); got != DefaultEndpoint {
		t.Fatalf("default endpoint = %q, want %q", got, DefaultEndpoint)
	}
	override := func(key string) string {
		if key == "MOTE_TELEMETRY_URL" {
			return "http://127.0.0.1:9999/custom"
		}
		return ""
	}
	if got := endpointURL(override); got != "http://127.0.0.1:9999/custom" {
		t.Fatalf("override endpoint = %q", got)
	}
}
