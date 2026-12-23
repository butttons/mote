package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func leaseSessionFixture() map[string]any {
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

func TestLeaseReuseSessionIDNonEmpty(t *testing.T) {
	modes := []struct {
		name string
		body func(map[string]any) map[string]any
	}{
		{
			name: "top-level",
			body: func(session map[string]any) map[string]any {
				session["reused"] = true
				return session
			},
		},
		{
			name: "legacy-wrapper",
			body: func(session map[string]any) map[string]any {
				return map[string]any{"session": session, "reused": true}
			},
		},
	}
	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && r.URL.Path == "/api/sessions" {
					writeJSON(w, 200, mode.body(leaseSessionFixture()))
					return
				}
				writeJSON(w, 404, map[string]any{"error": "not found"})
			}))
			defer daemon.Close()

			getenv := testGetenv(t.TempDir(), map[string]string{"MOTE_URL": daemon.URL})
			code, stdout, stderr := runCLI(t, []string{
				"lease", "--platform", "ios", "--name", "reuse-me", "--json",
			}, getenv)
			if code != 0 || stderr != "" {
				t.Fatalf("lease code=%d stderr=%q stdout=%s", code, stderr, stdout)
			}
			var payload map[string]any
			if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
				t.Fatalf("invalid lease json: %v\n%s", err, stdout)
			}
			if payload["sessionId"] != "sess_reused" {
				t.Fatalf("sessionId = %#v, want sess_reused; payload=%s", payload["sessionId"], stdout)
			}
			sessionObject, _ := payload["session"].(map[string]any)
			if sessionObject["id"] != "sess_reused" {
				t.Fatalf("session.id = %#v, want sess_reused; payload=%s", sessionObject["id"], stdout)
			}
		})
	}
}

func TestMultiHostStopsOnNonSessionNotFound(t *testing.T) {
	const (
		selectorMessage = `Selector "Nope" not found. Closest matches: @e1 "Continue", @e2 "Cancel", @e3 "Done"`
		waitTimeoutMsg  = `Timed out waiting for text "Never". Closest matches: @e1 "Loading"`
	)

	var host1Requests atomic.Int32
	host1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host1Requests.Add(1)
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/sessions/sess_1/input":
			writeJSON(w, 404, map[string]any{
				"error": selectorMessage,
				"code":  "SELECTOR_NOT_FOUND",
				"details": map[string]any{
					"closest": []any{`@e1 "Continue"`, `@e2 "Cancel"`, `@e3 "Done"`},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/sessions/sess_1/wait":
			writeJSON(w, 408, map[string]any{
				"error": waitTimeoutMsg,
				"code":  "WAIT_TIMEOUT",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/sessions/sess_1/snapshot":
			writeJSON(w, 404, map[string]any{
				"error": "Session sess_1 not found.",
				"code":  "SESSION_NOT_FOUND",
			})
		default:
			writeJSON(w, 404, map[string]any{"error": "not found"})
		}
	}))
	defer host1.Close()
	healthy := newMockDaemon(t)
	getenv := testGetenv(t.TempDir(), map[string]string{
		"MOTE_HOSTS": host1.URL + "," + healthy.server.URL,
	})

	code, _, stderr := runCLI(t, []string{"tap", "sess_1", "Nope"}, getenv)
	if code != 2 || !strings.Contains(stderr, selectorMessage) {
		t.Fatalf("selector error code=%d stderr=%q", code, stderr)
	}
	if len(healthy.getRequests()) != 0 {
		t.Fatalf("healthy host must not be probed after SELECTOR_NOT_FOUND: %#v", healthy.getRequests())
	}

	code, _, stderr = runCLI(t, []string{"wait", "sess_1", "text", "Never"}, getenv)
	if code != 3 || !strings.Contains(stderr, waitTimeoutMsg) {
		t.Fatalf("wait timeout code=%d stderr=%q", code, stderr)
	}
	if len(healthy.getRequests()) != 0 {
		t.Fatalf("healthy host must not be probed after WAIT_TIMEOUT: %#v", healthy.getRequests())
	}

	// 404 SESSION_NOT_FOUND still falls through to the host that owns the session.
	code, _, stderr = runCLI(t, []string{"snapshot", "sess_1", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("SESSION_NOT_FOUND fallback code=%d stderr=%q", code, stderr)
	}
	if len(healthy.getRequests()) == 0 {
		t.Fatal("healthy host should be tried after 404 SESSION_NOT_FOUND")
	}
	if host1Requests.Load() != 3 {
		t.Fatalf("host1 requests = %d, want 3", host1Requests.Load())
	}
}

func TestDoctorFixOpensSystemSettingsPanes(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS System Settings panes only apply on darwin")
	}
	oldScreen, oldAccessibility, oldOpen := screenRecordingProbe, accessibilityProbe, openSettingsPane
	t.Cleanup(func() {
		screenRecordingProbe = oldScreen
		accessibilityProbe = oldAccessibility
		openSettingsPane = oldOpen
	})
	screenRecordingProbe = func(func(string) string) (bool, string, string) {
		return false, "not granted", "/fake/ios-window-capture"
	}
	accessibilityProbe = func(func(string) string) (bool, string, string) {
		return false, "not granted", "/fake/probe"
	}
	var opened []string
	openSettingsPane = func(_ func(string) string, paneURL string) error {
		opened = append(opened, paneURL)
		return nil
	}

	home := t.TempDir()
	configDir := filepath.Join(home, ".config", "mote")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "config.json"), []byte(`{"port":6080}`), 0o600); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(home, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	scripts := map[string]string{
		"xcrun":       "#!/bin/sh\necho '== Runtimes =='\necho 'iOS 26.4 (26.4 - 23E123) - com.apple.CoreSimulator.SimRuntime.iOS-26-4'\n",
		"adb":         "#!/bin/sh\necho 'Android Debug Bridge version 1.0.41'\n",
		"ffmpeg":      "#!/bin/sh\necho 'ffmpeg version 8.0.1 Copyright (c) 2000-2025'\n",
		"swiftc":      "#!/bin/sh\necho 'Swift version 6.0'\n",
		"clang":       "#!/bin/sh\necho 'Apple clang version 17.0.0'\n",
		"cloudflared": "#!/bin/sh\necho 'cloudflared version 2026.10.2'\n",
	}
	for name, content := range scripts {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" {
			writeJSON(w, 200, map[string]any{
				"host":           "mac-mini",
				"status":         "online",
				"version":        "0.1.0",
				"activeSessions": 0,
				"maxSessions":    4,
			})
			return
		}
		writeJSON(w, 404, map[string]any{"error": "not found"})
	}))
	defer daemon.Close()

	getenv := testGetenv(home, map[string]string{
		"MOTE_URL": daemon.URL,
		"PATH":     binDir + ":/usr/bin:/bin",
	})

	code, stdout, stderr := runCLI(t, []string{"doctor", "--fix", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("doctor --fix code=%d stderr=%q stdout=%s", code, stderr, stdout)
	}
	var report doctorReport
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("invalid doctor json: %v\n%s", err, stdout)
	}
	if !report.OK {
		t.Fatalf("optional missing permissions should not fail overall doctor report: %#v", report)
	}
	missing := strings.Join(report.Missing, ",")
	if !strings.Contains(missing, "screen-recording") || !strings.Contains(missing, "accessibility") {
		t.Fatalf("missing = %v", report.Missing)
	}
	wantOpened := []string{screenRecordingPaneURL, accessibilityPaneURL}
	if strings.Join(opened, "\n") != strings.Join(wantOpened, "\n") {
		t.Fatalf("opened panes = %v, want %v", opened, wantOpened)
	}
	if !strings.Contains(stdout, "opened System Settings") {
		t.Fatalf("doctor --fix json missing opened detail:\n%s", stdout)
	}

	before := len(opened)
	code, stdout, stderr = runCLI(t, []string{"doctor", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("doctor json code=%d stderr=%q stdout=%s", code, stderr, stdout)
	}
	if len(opened) != before {
		t.Fatalf("doctor without --fix opened panes: %v", opened[before:])
	}
}
