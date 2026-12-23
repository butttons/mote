package cli

import (
	"bytes"
	"encoding/json"
	"github.com/butttons/mote/apps/cli/internal/client"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/butttons/mote/apps/cli/internal/forward"
)

func TestBuildExpoDevClientURL(t *testing.T) {
	got := buildExpoDevClientURL("exp+zomunk", 8088)
	want := "exp+zomunk://expo-development-client/?url=http%3A%2F%2F127.0.0.1%3A8088"
	if got != want {
		t.Fatalf("buildExpoDevClientURL() = %q, want %q", got, want)
	}
	gotTrimmed := buildExpoDevClientURL("exp+zomunk://", 19000)
	wantTrimmed := "exp+zomunk://expo-development-client/?url=http%3A%2F%2F127.0.0.1%3A19000"
	if gotTrimmed != wantTrimmed {
		t.Fatalf("buildExpoDevClientURL(trimmed) = %q, want %q", gotTrimmed, wantTrimmed)
	}
}

func TestForwardReadyEventIncludesExpoURL(t *testing.T) {
	ev := forwardReadyEvent{
		Event:     "ready",
		SessionID: "sess_1",
		Host:      "https://sim.example.com",
		Platform:  "ios",
		Mappings:  []forward.ReadyMapping{{LocalPort: 8081, RemotePort: 8088, AutoPicked: true}},
		ExpoURL:   buildExpoDevClientURL("exp+zomunk", 8088),
	}
	data, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal error: %v", err)
	}
	if !strings.Contains(string(data), `"expoUrl":"exp+zomunk://expo-development-client/?url=http%3A%2F%2F127.0.0.1%3A8088"`) {
		t.Fatalf("expected expoUrl in JSON, got %s", string(data))
	}
}

func TestParseOpenWaitOptions(t *testing.T) {
	// Disabled when --wait-for omitted
	_, _, enabled, err := parseOpenWaitOptions(parseArgs([]string{"sess_1", "com.example.app"}), "com.example.app")
	if err != nil || enabled {
		t.Fatalf("expected disabled with nil error, got enabled=%v err=%v", enabled, err)
	}
	// Default timeout for app ID = 20000
	target, timeoutMs, enabled, err := parseOpenWaitOptions(parseArgs([]string{"--wait-for", "Home"}), "com.example.app")
	if err != nil || !enabled || target != "Home" || timeoutMs != openWaitDefaultAppTimeoutMs {
		t.Fatalf("unexpected app wait opts: target=%q timeout=%d enabled=%v err=%v", target, timeoutMs, enabled, err)
	}
	// Default timeout for dev-client URL = 60000
	target, timeoutMs, enabled, err = parseOpenWaitOptions(parseArgs([]string{"--wait-for", "role=button"}), "exp+zomunk://expo-development-client/?url=http%3A%2F%2F127.0.0.1%3A8088")
	if err != nil || !enabled || target != "role=button" || timeoutMs != openWaitDefaultURLTimeoutMs {
		t.Fatalf("unexpected url wait opts: target=%q timeout=%d enabled=%v err=%v", target, timeoutMs, enabled, err)
	}
	// Explicit timeout override
	_, timeoutMs, enabled, err = parseOpenWaitOptions(parseArgs([]string{"--wait-for", "Ready", "--timeout", "12345"}), "com.example.app")
	if err != nil || !enabled || timeoutMs != 12345 {
		t.Fatalf("unexpected override timeout: %d enabled=%v err=%v", timeoutMs, enabled, err)
	}
	// Invalid timeout
	if _, _, _, err := parseOpenWaitOptions(parseArgs([]string{"--wait-for", "Ready", "--timeout", "abc"}), "com.example.app"); err == nil {
		t.Fatalf("expected error for non-numeric timeout")
	}
}

func TestWaitAfterOpenSuccessAndTimeout(t *testing.T) {
	matched := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/sessions/sess_abc/wait" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "matched": matched})
	}))
	defer srv.Close()

	hosts := []client.Host{{Name: "test", URL: srv.URL}}
	var stderr bytes.Buffer
	if code := waitAfterOpen(hosts, "sess_abc", "com.example.app", "Home", 1000, &stderr); code != client.ExitOK {
		t.Fatalf("expected exitOK, got %d stderr=%s", code, stderr.String())
	}

	matched = false
	stderr.Reset()
	code := waitAfterOpen(hosts, "sess_abc", "exp+zomunk://expo-development-client/?url=http%3A%2F%2F127.0.0.1%3A8088", "Home", 1000, &stderr)
	if code != exitOpenWaitTimeout {
		t.Fatalf("expected exitOpenWaitTimeout (%d), got %d", exitOpenWaitTimeout, code)
	}
	if !strings.Contains(stderr.String(), "bundling or on a splash screen") {
		t.Fatalf("expected bundling hint in stderr, got %q", stderr.String())
	}
}

func TestHostFlagParityAcrossCommands(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/sessions/sess_1/open":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "sessionId": "sess_1", "app": "com.example.app"})
		case "/api/sessions/sess_1/stop":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "sess_1", "status": "stopped"})
		case "/api/sessions/sess_1/input":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case "/api/sessions/sess_1/activity":
			_ = json.NewEncoder(w).Encode(map[string]any{"sessionId": "sess_1", "activity": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	env := func(key string) string {
		if key == "MOTE_HOSTS" {
			return srv.URL
		}
		return ""
	}

	cases := []struct {
		name string
		fn   func(ParsedArgs, func(string) string, *bytes.Buffer, *bytes.Buffer) int
		argv []string
	}{
		{"open", func(a ParsedArgs, e func(string) string, out, errb *bytes.Buffer) int {
			return runOpen(a, e, out, errb)
		}, []string{"sess_1", "com.example.app", "--host", "missing-host"}},
		{"stop", func(a ParsedArgs, e func(string) string, out, errb *bytes.Buffer) int {
			return runStop(a, e, out, errb)
		}, []string{"sess_1", "--host", "missing-host"}},
		{"activity", func(a ParsedArgs, e func(string) string, out, errb *bytes.Buffer) int {
			return runActivity(a, e, out, errb)
		}, []string{"sess_1", "--host", "missing-host"}},
	}

	for _, tc := range cases {
		var out, errb bytes.Buffer
		code := tc.fn(parseArgs(tc.argv), env, &out, &errb)
		if code == 0 || !strings.Contains(errb.String(), `unknown host "missing-host"`) {
			t.Fatalf("%s: expected unknown host error, got code=%d stderr=%q", tc.name, code, errb.String())
		}
	}

	// Direct URL works with --host
	var out, errb bytes.Buffer
	code := runStop(parseArgs([]string{"sess_1", "--host", srv.URL}), func(string) string { return "" }, &out, &errb)
	if code != 0 {
		t.Fatalf("stop with --host direct URL failed: code=%d stderr=%q", code, errb.String())
	}
}
