package cli

import (
	"bytes"
	"encoding/json"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type recordedRequest struct {
	Method  string
	Path    string
	Query   string
	Body    any
	Auth    string
	RawBody string
}

type mockDaemon struct {
	server *httptest.Server

	mu       sync.Mutex
	requests []recordedRequest

	health   map[string]any
	devices  []map[string]any
	sessions []map[string]any
	activity []map[string]any
}

func newMockDaemon(t *testing.T) *mockDaemon {
	t.Helper()
	humanAt := time.Date(2026, 12, 18, 8, 2, 10, 0, time.Local).UnixMilli()
	agentAt := time.Date(2026, 12, 18, 8, 2, 12, 0, time.Local).UnixMilli()
	m := &mockDaemon{
		health: map[string]any{
			"host":           "mac-mini",
			"status":         "online",
			"version":        "0.1.0",
			"apiVersion":     1,
			"activeSessions": 1,
			"maxSessions":    4,
		},
		devices: []map[string]any{
			{
				"id":         "iphone-17-pro",
				"platform":   "ios",
				"name":       "iPhone 17 Pro",
				"runtime":    "iOS 26.4",
				"resolution": "1206x2622",
				"warm":       1,
				"booting":    0,
				"bootEtaSec": nil,
			},
		},
		sessions: []map[string]any{
			{
				"id":               "sess_1",
				"name":             "demo",
				"platform":         "ios",
				"status":           "running",
				"device":           map[string]any{"templateId": "iphone-17-pro", "name": "iPhone 17 Pro", "runtime": "iOS 26.4"},
				"idleTimeoutSec":   1800,
				"lastActivityAt":   1000000,
				"foregroundApp":    "com.apple.Preferences",
				"installedUserApp": []string{},
			},
			{
				"id":       "sess_0",
				"name":     "old",
				"platform": "ios",
				"status":   "stopped",
			},
		},
		activity: []map[string]any{
			{
				"id":         "evt_human",
				"sessionId":  "sess_1",
				"at":         float64(humanAt),
				"kind":       "tap",
				"command":    "tap",
				"detail":     "tap 540, 1968",
				"status":     "ok",
				"durationMs": nil,
				"actor":      "human",
				"geometry":   map[string]any{"kind": "tap", "x": 0.5, "y": 0.82},
			},
			{
				"id":         "evt_agent",
				"sessionId":  "sess_1",
				"at":         float64(agentAt),
				"kind":       "tap",
				"command":    "tap",
				"ref":        "@e4",
				"detail":     "tap @e4 (402, 437)",
				"status":     "ok",
				"durationMs": 12,
				"actor":      "agent",
				"geometry": map[string]any{
					"kind":  "tap",
					"ref":   "@e4",
					"label": "Continue",
					"x":     0.5,
					"y":     0.25,
				},
			},
		},
	}
	m.server = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.server.Close)
	return m
}

func (m *mockDaemon) setHealth(values map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, value := range values {
		m.health[key] = value
	}
}

func (m *mockDaemon) setDevices(devices []map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.devices = devices
}

func (m *mockDaemon) getRequests() []recordedRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	copied := make([]recordedRequest, len(m.requests))
	copy(copied, m.requests)
	return copied
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func bodyObject(body any) map[string]any {
	if object, ok := body.(map[string]any); ok {
		return object
	}
	return map[string]any{}
}

func (m *mockDaemon) handle(w http.ResponseWriter, r *http.Request) {
	bodyBytes, _ := io.ReadAll(r.Body)
	var body any
	if len(bytes.TrimSpace(bodyBytes)) > 0 {
		_ = json.Unmarshal(bodyBytes, &body)
	}

	m.mu.Lock()
	m.requests = append(m.requests, recordedRequest{
		Method:  r.Method,
		Path:    r.URL.Path,
		Query:   r.URL.RawQuery,
		Body:    body,
		Auth:    r.Header.Get("Authorization"),
		RawBody: string(bodyBytes),
	})
	health := m.health
	devices := m.devices
	sessions := m.sessions
	activity := append([]map[string]any(nil), m.activity...)
	m.mu.Unlock()

	path := r.URL.Path
	switch {
	case r.Method == "GET" && path == "/api/health":
		writeJSON(w, 200, health)
		return
	case r.Method == "GET" && path == "/api/sessions":
		writeJSON(w, 200, sessions)
		return
	case r.Method == "GET" && path == "/api/devices":
		writeJSON(w, 200, devices)
		return
	case r.Method == "POST" && path == "/api/sessions":
		request := bodyObject(body)
		platform := "ios"
		if value, ok := request["platform"].(string); ok && value != "" {
			platform = value
		}
		name := "sess_lease"
		if value, ok := request["name"].(string); ok && value != "" {
			name = value
		}
		deviceName := "iPhone 17 Pro"
		templateID := "iphone-17-pro"
		runtime := "iOS 26.4"
		if platform == "android" {
			deviceName = "Pixel 8"
			templateID = "pixel-8"
			runtime = "Android 16"
		}
		writeJSON(w, 201, map[string]any{
			"id":       "sess_lease",
			"name":     name,
			"platform": platform,
			"status":   "booting",
			"device": map[string]any{
				"templateId": templateID,
				"name":       deviceName,
				"runtime":    runtime,
				"udid":       "UDID-1",
			},
			"foregroundApp":     "com.example.app",
			"installedUserApps": []string{"com.example.app"},
		})
		return
	case r.Method == "GET" && path == "/api/sessions/sess_1/activity":
		filtered := append([]map[string]any(nil), activity...)
		if actorFilter := r.URL.Query().Get("actor"); actorFilter != "" {
			next := []map[string]any{}
			for _, entry := range filtered {
				if entry["actor"] == actorFilter {
					next = append(next, entry)
				}
			}
			filtered = next
		}
		if rawLimit := r.URL.Query().Get("limit"); rawLimit != "" {
			if limit, err := strconv.Atoi(rawLimit); err == nil && limit > 0 && limit < len(filtered) {
				filtered = filtered[len(filtered)-limit:]
			}
		}
		writeJSON(w, 200, map[string]any{"sessionId": "sess_1", "activity": filtered})
		return
	case r.Method == "GET" && path == "/api/sessions/sess_1/snapshot":
		writeJSON(w, 200, map[string]any{
			"ok":            true,
			"elapsedMs":     18.4,
			"foregroundApp": "com.apple.Preferences",
			"installedUserApps": []string{
				"com.apple.Preferences",
			},
			"elements": []map[string]any{
				{"ref": "@e1", "role": "AXApplication", "label": "Settings", "value": "", "frame": map[string]any{"x": 0, "y": 0, "w": 402, "h": 874}, "enabled": true},
				{"ref": "@e2", "role": "AXButton", "label": "Wi-Fi", "value": "On", "frame": map[string]any{"x": 20, "y": 120, "w": 360, "h": 44}, "enabled": true},
			},
		})
		return
	case r.Method == "POST" && path == "/api/sessions/sess_1/batch":
		request := bodyObject(body)
		actionValues, _ := request["actions"].([]any)
		stopOnError := true
		if value, ok := request["stopOnError"].(bool); ok {
			stopOnError = value
		}
		results := make([]map[string]any, 0, len(actionValues))
		allOK := true
		stoppedAt := -1
		for index, item := range actionValues {
			record, _ := item.(map[string]any)
			typ, _ := record["type"].(string)
			if typ == "" {
				if tag, ok := record["_tag"].(string); ok {
					typ = tag
				}
			}
			if typ == "" {
				typ = "unknown"
			}
			ok := true
			errText := ""
			if ref, _ := record["ref"].(string); ref == "@e99" {
				ok = false
				errText = "Ref not found"
			}
			if typ == "bogus" || typ == "unknown" {
				ok = false
				errText = "Unsupported batch action type"
			}
			step := map[string]any{"index": index, "type": typ, "ok": ok, "elapsedMs": float64(3 + index)}
			if !ok {
				allOK = false
				step["error"] = errText
				results = append(results, step)
				if stopOnError {
					stoppedAt = index
					break
				}
				continue
			}
			switch typ {
			case "snapshot":
				step["elements"] = []any{}
			case "wait":
				step["matched"] = true
			case "find":
				step["exists"] = true
			}
			results = append(results, step)
		}
		response := map[string]any{"ok": allOK, "results": results, "elapsedMs": 31}
		if stoppedAt >= 0 {
			response["stoppedAt"] = stoppedAt
			snapshotOnError := true
			if value, ok := request["snapshotOnError"].(bool); ok {
				snapshotOnError = value
			}
			if snapshotOnError {
				response["errorSnapshot"] = map[string]any{
					"ok":        true,
					"elapsedMs": 7.5,
					"summary":   "1 element",
					"elements": []map[string]any{
						{"ref": "@e9", "role": "AXStaticText", "label": "Error banner", "value": "", "frame": map[string]any{"x": 12, "y": 34, "w": 100, "h": 20}, "enabled": true},
					},
				}
			}
		}
		writeJSON(w, 200, response)
		return
	case r.Method == "POST" && path == "/api/sessions/sess_1/open":
		request := bodyObject(body)
		writeJSON(w, 200, map[string]any{
			"ok":        true,
			"sessionId": "sess_1",
			"app":       request["app"],
		})
		return
	case r.Method == "POST" && path == "/api/sessions/sess_1/input":
		request := bodyObject(body)
		if settle, _ := request["settle"].(bool); settle {
			writeJSON(w, 200, map[string]any{
				"ok":        true,
				"sessionId": "sess_1",
				"event":     map[string]any{"id": "evt_1"},
				"diff": map[string]any{
					"added": []map[string]any{
						{"ref": "@e4", "role": "AXStaticText", "label": "Saved", "value": "", "frame": map[string]any{"x": 20, "y": 200, "w": 100, "h": 20}, "enabled": true},
					},
					"removed": []any{},
					"changed": []any{},
				},
				"elements": []any{},
			})
			return
		}
		writeJSON(w, 200, map[string]any{
			"ok":        true,
			"sessionId": "sess_1",
			"event":     map[string]any{"id": "evt_1"},
		})
		return
	case r.Method == "POST" && path == "/api/sessions/sess_1/wait":
		writeJSON(w, 200, map[string]any{
			"ok":        true,
			"matched":   true,
			"elapsedMs": 145,
			"elements":  []any{},
			"element": map[string]any{
				"ref":     "@e2",
				"role":    "AXButton",
				"label":   "Continue",
				"value":   "",
				"frame":   map[string]any{"x": 20, "y": 500, "w": 360, "h": 44},
				"enabled": true,
			},
		})
		return
	case r.Method == "POST" && path == "/api/sessions/sess_1/find":
		request := bodyObject(body)
		if existsOnly, _ := request["existsOnly"].(bool); existsOnly {
			writeJSON(w, 200, map[string]any{"ok": true, "exists": true, "count": 1, "elapsedMs": 12})
			return
		}
		writeJSON(w, 200, map[string]any{
			"ok":        true,
			"exists":    true,
			"count":     1,
			"elapsedMs": 14,
			"elements": []map[string]any{
				{"ref": "@e2", "role": "AXButton", "label": "Wi-Fi", "value": "On", "frame": map[string]any{"x": 20, "y": 120, "w": 360, "h": 44}, "enabled": true},
			},
		})
		return
	case r.Method == "GET" && path == "/api/sessions/sess_1/diff":
		writeJSON(w, 200, map[string]any{
			"ok":          true,
			"hadPrevious": true,
			"elapsedMs":   11,
			"diff": map[string]any{
				"added": []map[string]any{
					{"ref": "@e5", "role": "AXStaticText", "label": "Connected", "value": "", "frame": map[string]any{"x": 20, "y": 300, "w": 150, "h": 24}, "enabled": true},
				},
				"removed": []any{},
				"changed": []any{},
			},
			"elements": []any{},
		})
		return
	case r.Method == "POST" && path == "/api/sessions/sess_1/stop":
		writeJSON(w, 200, map[string]any{"id": "sess_1", "status": "stopped"})
		return
	case r.Method == "POST" && path == "/api/sessions/sess_1/screenshot":
		writeJSON(w, 200, map[string]any{"name": "shot.png", "url": "/artifact.png", "width": 100, "height": 200})
		return
	case r.Method == "GET" && path == "/api/recordings":
		writeJSON(w, 200, map[string]any{
			"recordings": []map[string]any{
				{
					"id":           "sess_rec",
					"sessionId":    "sess_rec",
					"name":         "demo-recording",
					"platform":     "ios",
					"device":       "iPhone 17 Pro",
					"recordedAt":   "2026-12-18T08:00:00.000Z",
					"durationSec":  12.5,
					"markerCount":  3,
					"hasVideo":     true,
					"hasThumbnail": true,
				},
			},
		})
		return
	case r.Method == "GET" && path == "/artifact.png":
		w.Header().Set("Content-Type", "image/png")
		w.WriteHeader(200)
		_, _ = w.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3})
		return
	default:
		writeJSON(w, 404, map[string]any{"error": "not found"})
		return
	}
}

func testGetenv(home string, values map[string]string) func(string) string {
	env := map[string]string{"HOME": home}
	for key, value := range values {
		env[key] = value
	}
	return func(key string) string { return env[key] }
}

func runCLI(t *testing.T, argv []string, getenv func(string) string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(argv, getenv, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func assertJSONEqual(t *testing.T, got, want any) {
	t.Helper()
	gotBytes, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal got: %v", err)
	}
	wantBytes, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal want: %v", err)
	}
	if string(gotBytes) != string(wantBytes) {
		t.Fatalf("JSON mismatch:\n got: %s\nwant: %s", gotBytes, wantBytes)
	}
}

func TestParseArgs(t *testing.T) {
	parsed := parseArgs([]string{"lease", "--platform", "ios", "--device=iPhone 17 Pro", "--name", "pr-123", "--json"})
	if !reflect.DeepEqual(parsed.Positionals, []string{"lease"}) {
		t.Fatalf("positionals = %#v", parsed.Positionals)
	}
	if value, ok := parsed.stringFlag("platform"); !ok || value != "ios" {
		t.Fatalf("platform = %q, %v", value, ok)
	}
	if value, ok := parsed.stringFlag("device"); !ok || value != "iPhone 17 Pro" {
		t.Fatalf("device = %q, %v", value, ok)
	}
	if value, ok := parsed.stringFlag("name"); !ok || value != "pr-123" {
		t.Fatalf("name = %q, %v", value, ok)
	}
	if !parsed.boolFlag("json") {
		t.Fatal("expected json boolean flag")
	}

	metadata := parseArgs([]string{
		"lease", "--platform", "ios", "--record", "--agent", "claude-code",
		"--git-commit", "deadbeef", "--git-branch", "feat/mcp-doctor", "--url", "myapp://home",
	})
	if !metadata.boolFlag("record") {
		t.Fatal("expected record boolean")
	}
	for key, want := range map[string]string{
		"agent":      "claude-code",
		"git-commit": "deadbeef",
		"git-branch": "feat/mcp-doctor",
		"url":        "myapp://home",
	} {
		if got, ok := metadata.stringFlag(key); !ok || got != want {
			t.Fatalf("%s = %q, %v; want %q", key, got, ok, want)
		}
	}

	equalsBool := parseArgs([]string{"lease", "--record=true"})
	if equalsBool.boolFlag("record") || !equalsBool.truthyFlag("record") {
		t.Fatal("expected --record=true to be truthy but not a boolean flag")
	}

	terminated := parseArgs([]string{"-h", "tap", "sess", "--", "--not-a-flag", "-x"})
	if !terminated.boolFlag("help") {
		t.Fatal("expected -h to set help")
	}
	if !reflect.DeepEqual(terminated.Positionals, []string{"tap", "sess", "--not-a-flag", "-x"}) {
		t.Fatalf("terminated positionals = %#v", terminated.Positionals)
	}

	aliases := parseArgs([]string{"wait", "sess", "text", "Hi", "--timeout-ms", "2500"})
	if value, ok := aliases.stringFlagAny("timeout", "timeout-ms", "timeoutMs"); !ok || value != "2500" {
		t.Fatalf("timeout alias = %q, %v", value, ok)
	}

	if !isNumericToken("0.5") || !isNumericToken("200") || isNumericToken("@e1") || isNumericToken("abc") {
		t.Fatal("unexpected isNumericToken behavior")
	}
	if !looksLikeSelector("@e2") || !looksLikeSelector("id=email") || !looksLikeSelector("label==") || looksLikeSelector("Wi-Fi") {
		t.Fatal("unexpected looksLikeSelector behavior")
	}
}

func TestConfigPrecedence(t *testing.T) {
	home := t.TempDir()

	hosts := client.LoadHosts(testGetenv(home, nil))
	if len(hosts) != 1 || hosts[0].URL != client.DefaultHostURL || hosts[0].Name != "127.0.0.1:6080" {
		t.Fatalf("default hosts = %#v", hosts)
	}

	hosts = client.LoadHosts(testGetenv(home, map[string]string{
		"MOTE_URL":        "localhost:7000/",
		"MOTE_AUTH_TOKEN": "env-token",
	}))
	if len(hosts) != 1 || hosts[0].URL != "http://localhost:7000" || hosts[0].Token != "env-token" {
		t.Fatalf("MOTE_URL/MOTE_AUTH_TOKEN hosts = %#v", hosts)
	}

	moteConfigDir := filepath.Join(home, ".config", "mote")
	if err := os.MkdirAll(moteConfigDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(moteConfigDir, "auth-token"), []byte("mote-file-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hosts = client.LoadHosts(testGetenv(home, map[string]string{"MOTE_URL": "http://127.0.0.1:6080"}))
	if hosts[0].Token != "mote-file-token" {
		t.Fatalf("mote auth-token token = %q", hosts[0].Token)
	}

	// Legacy ~/.config/local-sim tokens are ignored; only ~/.config/mote is read.
	localSimDir := filepath.Join(home, ".config", "local-sim")
	if err := os.MkdirAll(localSimDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localSimDir, "auth-token"), []byte("local-sim-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(moteConfigDir, "auth-token")); err != nil {
		t.Fatal(err)
	}
	hosts = client.LoadHosts(testGetenv(home, map[string]string{"MOTE_URL": "http://127.0.0.1:6080"}))
	if hosts[0].Token != "" {
		t.Fatalf("legacy local-sim auth-token should be ignored, got %q", hosts[0].Token)
	}

	hostsJSON := `[{"name":"one","url":"one.example.com","token":"file-token"},{"url":"http://127.0.0.1:6080"}]`
	if err := os.WriteFile(filepath.Join(moteConfigDir, "hosts.json"), []byte(hostsJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	hosts = client.LoadHosts(testGetenv(home, map[string]string{
		"MOTE_AUTH_TOKEN": "env-token",
		"MOTE_URL":        "http://ignored.example.com",
	}))
	if len(hosts) != 2 {
		t.Fatalf("hosts.json hosts = %#v", hosts)
	}
	if hosts[0] != (client.Host{Name: "one", URL: "https://one.example.com", Token: "file-token"}) {
		t.Fatalf("hosts[0] = %#v", hosts[0])
	}
	if hosts[1] != (client.Host{Name: "127.0.0.1:6080", URL: "http://127.0.0.1:6080", Token: "env-token"}) {
		t.Fatalf("hosts[1] = %#v", hosts[1])
	}

	hosts = client.LoadHosts(testGetenv(home, map[string]string{
		"MOTE_HOSTS":      "http://host-a:6080, https://host-b.example.com/",
		"MOTE_AUTH_TOKEN": "env-token",
	}))
	if len(hosts) != 2 || hosts[0].URL != "http://host-a:6080" || hosts[1].URL != "https://host-b.example.com" || hosts[1].Token != "env-token" {
		t.Fatalf("MOTE_HOSTS hosts = %#v", hosts)
	}
}

func TestStatusAndAuth(t *testing.T) {
	daemon := newMockDaemon(t)
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{
		"MOTE_URL":        daemon.server.URL,
		"MOTE_AUTH_TOKEN": "secret-token",
	})

	code, stdout, stderr := runCLI(t, []string{"status"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("status code=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{"host: mac-mini", "status: online", "platforms: ios=available android=unavailable", "activeSessions: 1/4", "sess_1,demo,ios,iPhone 17 Pro,running"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("status toon output missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "sess_0") {
		t.Fatalf("status output should filter stopped sessions:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, []string{"status", "--human"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("status --human code=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{"Host: mac-mini", "ios=available", "android=unavailable", "Active sessions: 1/4", "sess_1", "demo", "iPhone 17 Pro"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("status human output missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "sess_0") {
		t.Fatalf("status human output should filter stopped sessions:\n%s", stdout)
	}
	code, stdout, stderr = runCLI(t, []string{"ls"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "host: mac-mini") || !strings.Contains(stdout, "sess_1") {
		t.Fatalf("ls alias code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	requests := daemon.getRequests()
	seenPaths := map[string]bool{}
	for _, request := range requests {
		seenPaths[request.Path] = true
		if request.Auth != "Bearer secret-token" {
			t.Fatalf("request %s missing bearer token: %q", request.Path, request.Auth)
		}
	}
	for _, path := range []string{"/api/health", "/api/sessions", "/api/devices"} {
		if !seenPaths[path] {
			t.Fatalf("status did not hit %s", path)
		}
	}

	code, stdout, stderr = runCLI(t, []string{"status", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("status --json code=%d stderr=%q", code, stderr)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(stdout), &decoded); err != nil {
		t.Fatalf("invalid status json: %v\n%s", err, stdout)
	}
	healthObj, _ := decoded["health"].(map[string]any)
	if healthObj["host"] != "mac-mini" {
		t.Fatalf("status json health = %#v", decoded["health"])
	}
	sessions, _ := decoded["sessions"].([]any)
	if len(sessions) != 2 {
		t.Fatalf("status json sessions len = %d", len(sessions))
	}
}

func TestMultiHostStatusAndLeaseSelection(t *testing.T) {
	busy := newMockDaemon(t)
	busy.setHealth(map[string]any{"host": "busy-host", "activeSessions": 3, "maxSessions": 4, "status": "online"})
	busy.setDevices([]map[string]any{{"id": "iphone-17-pro", "platform": "ios", "name": "iPhone 17 Pro", "warm": 5}})

	idle := newMockDaemon(t)
	idle.setHealth(map[string]any{"host": "idle-host", "activeSessions": 1, "maxSessions": 4, "status": "online"})
	idle.setDevices([]map[string]any{{"id": "iphone-17-pro", "platform": "ios", "name": "iPhone 17 Pro", "warm": 0}})

	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{
		"MOTE_HOSTS":      busy.server.URL + "," + idle.server.URL,
		"MOTE_AUTH_TOKEN": "env-token",
	})

	code, stdout, stderr := runCLI(t, []string{"status", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("multi status code=%d stderr=%q", code, stderr)
	}
	var statusJSON struct {
		Hosts []struct {
			Host struct {
				URL string `json:"url"`
			} `json:"host"`
			Health struct {
				Host string `json:"host"`
			} `json:"health"`
		} `json:"hosts"`
	}
	if err := json.Unmarshal([]byte(stdout), &statusJSON); err != nil {
		t.Fatalf("invalid multi status json: %v", err)
	}
	if len(statusJSON.Hosts) != 2 || statusJSON.Hosts[0].Health.Host != "busy-host" || statusJSON.Hosts[1].Health.Host != "idle-host" {
		t.Fatalf("multi status hosts = %#v", statusJSON.Hosts)
	}

	code, stdout, stderr = runCLI(t, []string{"lease", "--platform", "ios", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("multi lease code=%d stderr=%q", code, stderr)
	}
	var leaseJSON map[string]any
	if err := json.Unmarshal([]byte(stdout), &leaseJSON); err != nil {
		t.Fatalf("invalid lease json: %v", err)
	}
	hostObj, _ := leaseJSON["host"].(map[string]any)
	if hostObj["url"] != idle.server.URL {
		t.Fatalf("lease selected %v; want idle host %s", hostObj["url"], idle.server.URL)
	}
	for _, request := range idle.getRequests() {
		if request.Method == "POST" && request.Path == "/api/sessions" {
			if request.Auth != "Bearer env-token" {
				t.Fatalf("lease POST missing auth: %q", request.Auth)
			}
		}
	}
	for _, request := range busy.getRequests() {
		if request.Method == "POST" && request.Path == "/api/sessions" {
			t.Fatalf("busy host should not have received lease POST: %#v", request)
		}
	}
}

func TestLeaseMetadataFlags(t *testing.T) {
	daemon := newMockDaemon(t)
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": daemon.server.URL})

	code, stdout, stderr := runCLI(t, []string{
		"lease", "--platform", "ios", "--device", "iphone-17-pro", "--name", "pr-123",
		"--idle", "15m", "--record", "--agent", "claude-code",
		"--git-commit", "deadbeef", "--git-branch", "feat/mcp-doctor", "--url", "myapp://home", "--json",
	}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("lease code=%d stderr=%q", code, stderr)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("invalid lease json: %v", err)
	}
	if payload["sessionId"] != "sess_lease" {
		t.Fatalf("lease payload = %#v", payload)
	}
	if payload["viewUrl"] != daemon.server.URL+"/app/"+strings.TrimPrefix(daemon.server.URL, "http://")+"/sessions/sess_lease" {
		t.Fatalf("viewUrl = %v", payload["viewUrl"])
	}

	requests := daemon.getRequests()
	var leaseRequest *recordedRequest
	for index := range requests {
		if requests[index].Method == "POST" && requests[index].Path == "/api/sessions" {
			leaseRequest = &requests[index]
			break
		}
	}
	if leaseRequest == nil {
		t.Fatal("lease did not POST /api/sessions")
	}
	assertJSONEqual(t, leaseRequest.Body, map[string]any{
		"platform":          "ios",
		"templateId":        "iphone-17-pro",
		"name":              "pr-123",
		"idleTimeoutSec":    float64(900),
		"record":            true,
		"autoDismissAlerts": true,
		"agent":             "claude-code",
		"gitCommit":         "deadbeef",
		"gitBranch":         "feat/mcp-doctor",
		"url":               "myapp://home",
	})

	// TOON output by default for structured commands.
	code, stdout, stderr = runCLI(t, []string{"lease", "--platform", "android", "--no-record"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("lease android code=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{"sessionId: sess_lease", "name: sess_lease", "platform: android", "device: Pixel 8", "deviceId: UDID-1"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("lease toon output missing %q:\n%s", want, stdout)
		}
	}
	for _, want := range []string{"viewUrl: " + daemon.server.URL + "/app/" + strings.TrimPrefix(daemon.server.URL, "http://") + "/sessions/sess_lease"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("lease toon output missing %q:\n%s", want, stdout)
		}
	}
	requests = daemon.getRequests()
	lastLease := requests[len(requests)-1]
	assertJSONEqual(t, lastLease.Body, map[string]any{
		"platform":          "android",
		"templateId":        "",
		"name":              nil,
		"record":            false,
		"autoDismissAlerts": true,
	})

	// Minimal body and validation.
	code, _, _ = runCLI(t, []string{"lease", "--platform", "ios", "--json"}, getenv)
	if code != 0 {
		t.Fatalf("minimal lease code=%d", code)
	}
	requests = daemon.getRequests()
	lastLease = requests[len(requests)-1]
	assertJSONEqual(t, lastLease.Body, map[string]any{
		"platform":          "ios",
		"templateId":        "",
		"name":              nil,
		"autoDismissAlerts": true,
	})

	code, _, stderr = runCLI(t, []string{"lease"}, getenv)
	if code != 1 || !strings.Contains(stderr, "--platform <ios|android> is required.") {
		t.Fatalf("missing platform code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, []string{"lease", "--platform", "ios", "--record", "--no-record"}, getenv)
	if code != 1 || !strings.Contains(stderr, "--record and --no-record cannot be used together.") {
		t.Fatalf("record conflict code=%d stderr=%q", code, stderr)
	}
}

func TestSnapshotOpenAndDiff(t *testing.T) {
	daemon := newMockDaemon(t)
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": daemon.server.URL})

	code, stdout, stderr := runCLI(t, []string{"snapshot", "sess_1"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("snapshot code=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{"foregroundApp: com.apple.Preferences", "installedUserApps: com.apple.Preferences", "@e1 [application] \"Settings\" (0, 0)", "@e2 [button] \"Wi-Fi\" value=\"On\" (20, 120)", "elements: 2"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("snapshot toon output missing %q:\n%s", want, stdout)
		}
	}
	code, stdout, stderr = runCLI(t, []string{"snapshot", "sess_1", "--human"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("snapshot --human code=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{"Foreground app: com.apple.Preferences", "Installed user apps: com.apple.Preferences", "@e2", `"Wi-Fi"`, `value="On"`, "2 elements (18ms)"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("snapshot human output missing %q:\n%s", want, stdout)
		}
	}

	code, stdout, stderr = runCLI(t, []string{"snapshot", "sess_1", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("snapshot --json code=%d stderr=%q", code, stderr)
	}
	var snap map[string]any
	if err := json.Unmarshal([]byte(stdout), &snap); err != nil {
		t.Fatalf("invalid snapshot json: %v", err)
	}
	if snap["ok"] != true || snap["elapsedMs"] != 18.4 {
		t.Fatalf("snapshot json = %#v", snap)
	}

	code, stdout, stderr = runCLI(t, []string{"open", "sess_1", "com.apple.Preferences", "--human"}, getenv)
	if code != 0 || stderr != "" || stdout != "Opened com.apple.Preferences on session sess_1.\n" {
		t.Fatalf("open code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	code, stdout, stderr = runCLI(t, []string{"open", "sess_1", "https://example.com", "--auto-dismiss-alerts", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("open --json code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, `"app": "https://example.com"`) {
		t.Fatalf("open --json stdout = %s", stdout)
	}

	code, stdout, stderr = runCLI(t, []string{"diff", "sess_1", "--human"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("diff code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, `+ @e5 AXStaticText "Connected"`) || !strings.Contains(stdout, "+1 added, -0 removed, ~0 changed") {
		t.Fatalf("diff output = %s", stdout)
	}

	code, stdout, stderr = runCLI(t, []string{"diff", "sess_1", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("diff --json code=%d stderr=%q", code, stderr)
	}
	var diffJSON map[string]any
	if err := json.Unmarshal([]byte(stdout), &diffJSON); err != nil || diffJSON["ok"] != true {
		t.Fatalf("diff json=%v output=%s", err, stdout)
	}

	requests := daemon.getRequests()
	var openBodies []any
	for _, request := range requests {
		if request.Method == "POST" && request.Path == "/api/sessions/sess_1/open" {
			openBodies = append(openBodies, request.Body)
		}
	}
	if len(openBodies) != 2 {
		t.Fatalf("expected 2 open requests, got %d", len(openBodies))
	}
	assertJSONEqual(t, openBodies[0], map[string]any{"app": "com.apple.Preferences"})
	assertJSONEqual(t, openBodies[1], map[string]any{"app": "https://example.com", "autoDismissAlerts": true})
}

func TestTapFillTypeCommands(t *testing.T) {
	daemon := newMockDaemon(t)
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": daemon.server.URL})

	steps := []struct {
		args     []string
		wantOut  string
		wantBody map[string]any
	}{
		{[]string{"tap", "sess_1", "@e2"}, "Tapped @e2 on session sess_1.\n", map[string]any{"type": "tap", "ref": "@e2"}},
		{[]string{"tap", "sess_1", "0.5", "0.25"}, "Tapped (0.5, 0.25) on session sess_1.\n", map[string]any{"_tag": "tap", "x": 0.5, "y": 0.25}},
		{[]string{"tap", "sess_1", "200", "400"}, "Tapped (200, 400) on session sess_1.\n", map[string]any{"type": "tap", "x": float64(200), "y": float64(400)}},
		{[]string{"press", "sess_1", "@e2", "--settle"}, "", map[string]any{"type": "tap", "ref": "@e2", "settle": true}},
		{[]string{"click", "sess_1", "label=Wi-Fi"}, "Tapped label=Wi-Fi on session sess_1.\n", map[string]any{"type": "tap", "selector": "label=Wi-Fi"}},
		{[]string{"fill", "sess_1", "@e3", "hello", "world"}, "Filled @e3 on session sess_1.\n", map[string]any{"type": "fill", "ref": "@e3", "text": "hello world"}},
		{[]string{"fill", "sess_1", "id=email", "alice@example.com", "--settle"}, "", map[string]any{"type": "fill", "selector": "id=email", "text": "alice@example.com", "settle": true}},
		{[]string{"type", "sess_1", "hello", "world"}, "Typed text on session sess_1.\n", map[string]any{"_tag": "text", "text": "hello world"}},
	}

	for index, step := range steps {
		argv := append(append([]string{}, step.args...), "--human")
		code, stdout, stderr := runCLI(t, argv, getenv)
		if code != 0 || stderr != "" {
			t.Fatalf("step %d (%v) code=%d stderr=%q", index, step.args, code, stderr)
		}
		if step.wantOut != "" && stdout != step.wantOut {
			t.Fatalf("step %d stdout = %q; want %q", index, stdout, step.wantOut)
		}
		if step.wantOut == "" && !strings.Contains(stdout, `+ @e4 AXStaticText "Saved"`) {
			t.Fatalf("step %d settle stdout missing diff:\n%s", index, stdout)
		}
	}

	requests := daemon.getRequests()
	inputRequests := make([]recordedRequest, 0, len(steps))
	for _, request := range requests {
		if request.Method == "POST" && request.Path == "/api/sessions/sess_1/input" {
			inputRequests = append(inputRequests, request)
		}
	}
	if len(inputRequests) != len(steps) {
		t.Fatalf("input requests = %d; want %d", len(inputRequests), len(steps))
	}
	for index, step := range steps {
		assertJSONEqual(t, inputRequests[index].Body, step.wantBody)
	}
}

func TestLongPressScrollSwipeAndButtons(t *testing.T) {
	daemon := newMockDaemon(t)
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": daemon.server.URL})

	steps := []struct {
		args     []string
		wantOut  string
		wantBody map[string]any
	}{
		{[]string{"longpress", "sess_1", "@e2", "1200", "--settle"}, "", map[string]any{"type": "longpress", "ref": "@e2", "durationMs": float64(1200), "settle": true}},
		{[]string{"longpress", "sess_1", "id=card_1"}, "Long-pressed id=card_1 on session sess_1.\n", map[string]any{"type": "longpress", "selector": "id=card_1"}},
		{[]string{"longpress", "sess_1", "0.5", "0.6", "900"}, "Long-pressed (0.5, 0.6) (900ms) on session sess_1.\n", map[string]any{"type": "longpress", "x": 0.5, "y": 0.6, "durationMs": float64(900)}},
		{[]string{"scroll", "sess_1", "down", "0.5", "--settle"}, "", map[string]any{"type": "scroll", "direction": "down", "amount": 0.5, "settle": true}},
		{[]string{"scroll", "sess_1", "refresh"}, "Scrolled refresh on session sess_1.\n", map[string]any{"type": "scroll", "direction": "refresh"}},
		{[]string{"swipe", "sess_1", "0.5", "0.8", "0.5", "0.2", "300", "--settle"}, "", map[string]any{"_tag": "swipe", "x1": 0.5, "y1": 0.8, "x2": 0.5, "y2": 0.2, "durationMs": float64(300), "settle": true}},
		{[]string{"swipe", "sess_1", "200", "600", "200", "200"}, "Swiped (200, 600) -> (200, 200) on session sess_1.\n", map[string]any{"type": "swipe", "x1": float64(200), "y1": float64(600), "x2": float64(200), "y2": float64(200)}},
		{[]string{"back", "sess_1", "--settle"}, "", map[string]any{"_tag": "button", "button": "back", "settle": true}},
		{[]string{"home", "sess_1"}, "Pressed home on session sess_1.\n", map[string]any{"_tag": "button", "button": "home"}},
	}

	for index, step := range steps {
		argv := append(append([]string{}, step.args...), "--human")
		code, stdout, stderr := runCLI(t, argv, getenv)
		if code != 0 || stderr != "" {
			t.Fatalf("step %d (%v) code=%d stderr=%q", index, step.args, code, stderr)
		}
		if step.wantOut != "" {
			if stdout != step.wantOut {
				t.Fatalf("step %d stdout=%q want=%q", index, stdout, step.wantOut)
			}
		} else if !strings.Contains(stdout, `+ @e4 AXStaticText "Saved"`) {
			t.Fatalf("step %d stdout missing settle diff:\n%s", index, stdout)
		}
	}

	requests := daemon.getRequests()
	var inputRequests []recordedRequest
	for _, request := range requests {
		if request.Method == "POST" && request.Path == "/api/sessions/sess_1/input" {
			inputRequests = append(inputRequests, request)
		}
	}
	if len(inputRequests) != len(steps) {
		t.Fatalf("input requests = %d; want %d", len(inputRequests), len(steps))
	}
	for index, step := range steps {
		assertJSONEqual(t, inputRequests[index].Body, step.wantBody)
	}

	for _, args := range [][]string{
		{"scroll", "sess_1", "sideways"},
		{"scroll", "sess_1", "down", "1.5"},
		{"longpress", "sess_1", "0.5"},
		{"longpress", "sess_1", "@e2", "0"},
		{"swipe", "sess_1", "a", "b", "c", "d"},
		{"swipe", "sess_1", "0.5", "0.5", "0.5", "0.1", "-1"},
	} {
		code, _, stderr := runCLI(t, args, getenv)
		if code != 1 || !strings.HasPrefix(stderr, "Error: ") {
			t.Fatalf("args %v code=%d stderr=%q", args, code, stderr)
		}
	}
}

func TestWaitFindStopAndScreenshot(t *testing.T) {
	daemon := newMockDaemon(t)
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": daemon.server.URL})

	code, stdout, stderr := runCLI(t, []string{"wait", "sess_1", "text", "Continue", "--timeout", "5000", "--human"}, getenv)
	if code != 0 || stderr != "" || stdout != "Matched on session sess_1 -> @e2 (145ms).\n" {
		t.Fatalf("wait text code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, []string{"wait", "sess_1", "absent", "Loading...", "--human"}, getenv)
	if code != 0 || stderr != "" || stdout != "Matched on session sess_1 -> @e2 (145ms).\n" {
		t.Fatalf("wait absent code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, _, stderr = runCLI(t, []string{"wait", "sess_1", "id=btn_continue", "--timeout", "2500", "--human"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("wait selector code=%d stderr=%q", code, stderr)
	}

	code, stdout, stderr = runCLI(t, []string{"find", "sess_1", "label=Wi-Fi", "--human"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "@e2") || !strings.Contains(stdout, "1 element (14ms)") {
		t.Fatalf("find formatted code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, []string{"find", "sess_1", "Wi-Fi", "exists", "--human"}, getenv)
	if code != 0 || stderr != "" || stdout != "true\n" {
		t.Fatalf("find exists code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, []string{"find", "sess_1", "id=email", "--json"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, `"exists": true`) {
		t.Fatalf("find json code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	code, stdout, stderr = runCLI(t, []string{"stop", "sess_1", "--human"}, getenv)
	if code != 0 || stderr != "" || stdout != "Stopped session sess_1.\n" {
		t.Fatalf("stop code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, []string{"close", "sess_1", "--json"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, `"status": "stopped"`) {
		t.Fatalf("close json code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	outPath := filepath.Join(t.TempDir(), "nested", "screen.png")
	code, stdout, stderr = runCLI(t, []string{"screenshot", "sess_1", "--out", outPath, "--human"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("screenshot code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "Saved "+outPath) || !strings.Contains(stdout, "(11 bytes)") || !strings.Contains(stdout, "Artifact URL: "+daemon.server.URL+"/artifact.png") {
		t.Fatalf("screenshot stdout = %s", stdout)
	}
	written, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(written, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3}) {
		t.Fatalf("screenshot bytes = %v", written)
	}
	code, stdout, stderr = runCLI(t, []string{"screenshot", "sess_1", "--json", "--out", filepath.Join(t.TempDir(), "shot2.png")}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, `"path":`) || !strings.Contains(stdout, `"screenshot":`) {
		t.Fatalf("screenshot json code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	requests := daemon.getRequests()
	var waitBodies []any
	var findBodies []any
	stopCount := 0
	for _, request := range requests {
		switch {
		case request.Method == "POST" && request.Path == "/api/sessions/sess_1/wait":
			waitBodies = append(waitBodies, request.Body)
		case request.Method == "POST" && request.Path == "/api/sessions/sess_1/find":
			findBodies = append(findBodies, request.Body)
		case request.Method == "POST" && request.Path == "/api/sessions/sess_1/stop":
			stopCount++
			assertJSONEqual(t, request.Body, map[string]any{})
		}
	}
	if len(waitBodies) != 3 {
		t.Fatalf("wait requests = %d", len(waitBodies))
	}
	assertJSONEqual(t, waitBodies[0], map[string]any{"text": "Continue", "timeoutMs": float64(5000)})
	assertJSONEqual(t, waitBodies[1], map[string]any{"absent": "Loading..."})
	assertJSONEqual(t, waitBodies[2], map[string]any{"selector": "id=btn_continue", "timeoutMs": float64(2500)})
	if len(findBodies) != 3 {
		t.Fatalf("find requests = %d", len(findBodies))
	}
	assertJSONEqual(t, findBodies[0], map[string]any{"selector": "label=Wi-Fi"})
	assertJSONEqual(t, findBodies[1], map[string]any{"text": "Wi-Fi", "existsOnly": true})
	assertJSONEqual(t, findBodies[2], map[string]any{"selector": "id=email"})
	if stopCount != 2 {
		t.Fatalf("stop requests = %d", stopCount)
	}

	var artifactAuth string
	for _, request := range requests {
		if request.Path == "/artifact.png" {
			artifactAuth = request.Auth
		}
	}
	_ = artifactAuth
}

func TestBatchCommand(t *testing.T) {
	daemon := newMockDaemon(t)
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": daemon.server.URL})

	inline := `[{"type":"tap","ref":"@e2"},{"type":"fill","selector":"id=email","text":"a@b.com"}]`
	code, stdout, stderr := runCLI(t, []string{"batch", "sess_1", "--json-actions", inline, "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("batch inline code=%d stderr=%q", code, stderr)
	}
	var batchJSON struct {
		OK        bool              `json:"ok"`
		ElapsedMs float64           `json:"elapsedMs"`
		Results   []json.RawMessage `json:"results"`
	}
	if err := json.Unmarshal([]byte(stdout), &batchJSON); err != nil {
		t.Fatalf("invalid batch json: %v\n%s", err, stdout)
	}
	if !batchJSON.OK || batchJSON.ElapsedMs != 31 || len(batchJSON.Results) != 2 {
		t.Fatalf("batch json = %#v", batchJSON)
	}

	batchBodies := func() []any {
		var bodies []any
		for _, request := range daemon.getRequests() {
			if request.Method == "POST" && request.Path == "/api/sessions/sess_1/batch" {
				bodies = append(bodies, request.Body)
			}
		}
		return bodies
	}
	bodies := batchBodies()
	if len(bodies) != 1 {
		t.Fatalf("batch requests = %d; want 1", len(bodies))
	}
	assertJSONEqual(t, bodies[0], map[string]any{
		"actions": []any{
			map[string]any{"type": "tap", "ref": "@e2"},
			map[string]any{"type": "fill", "selector": "id=email", "text": "a@b.com"},
		},
	})

	// Positional inline JSON (apps/cli compatible signature) and non-JSON output.
	code, stdout, stderr = runCLI(t, []string{"batch", "sess_1", `[{"type":"tap","ref":"@e2"},{"type":"snapshot"}]`, "--human"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("batch positional code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "[0] tap ok") || !strings.Contains(stdout, "[1] snapshot ok") || !strings.Contains(stdout, "2/2 ok (31ms)") {
		t.Fatalf("batch positional stdout = %s", stdout)
	}

	// --file with --continue-on-error forwards stopOnError=false and reports failures.
	filePath := filepath.Join(t.TempDir(), "actions.json")
	fileActions := `{"actions":[{"type":"tap","ref":"@e99"},{"type":"snapshot"}]}`
	if err := os.WriteFile(filePath, []byte(fileActions), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = runCLI(t, []string{"batch", "sess_1", "--file", filePath, "--continue-on-error", "--human"}, getenv)
	if code != 1 || stderr != "" {
		t.Fatalf("batch continue-on-error code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "[0] tap failed") || !strings.Contains(stdout, "Ref not found") || !strings.Contains(stdout, "1/2 ok") {
		t.Fatalf("batch continue-on-error stdout = %s", stdout)
	}
	bodies = batchBodies()
	assertJSONEqual(t, bodies[len(bodies)-1], map[string]any{
		"actions": []any{
			map[string]any{"type": "tap", "ref": "@e99"},
			map[string]any{"type": "snapshot"},
		},
		"stopOnError": false,
	})

	// --stdin support.
	originalStdin := stdinReader
	stdinReader = strings.NewReader(`[{"type":"snapshot"}]`)
	code, stdout, stderr = runCLI(t, []string{"batch", "sess_1", "--stdin", "--human"}, getenv)
	stdinReader = originalStdin
	if code != 0 || stderr != "" || !strings.Contains(stdout, "1/1 ok") {
		t.Fatalf("batch stdin code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// Validation
	code, _, stderr = runCLI(t, []string{"batch", "sess_1"}, getenv)
	if code != 1 || !strings.Contains(stderr, "provide batch actions as inline JSON") {
		t.Fatalf("batch missing source code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, []string{"batch", "sess_1", "--file", filePath, "--json-actions", "[]"}, getenv)
	if code != 1 || !strings.Contains(stderr, "not both") {
		t.Fatalf("batch both sources code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, []string{"batch", "sess_1", "--json-actions", "{"}, getenv)
	if code != 1 || !strings.Contains(stderr, "batch actions must be valid JSON") {
		t.Fatalf("batch invalid json code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, []string{"batch", "sess_1", "--json-actions", `[]`}, getenv)
	if code != 1 || !strings.Contains(stderr, "batch actions array cannot be empty.") {
		t.Fatalf("batch empty actions code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, []string{"batch", "sess_1", "--json-actions", `{"foo":1}`}, getenv)
	if code != 1 || !strings.Contains(stderr, "batch JSON must be an array of actions") {
		t.Fatalf("batch bad envelope code=%d stderr=%q", code, stderr)
	}
}

func TestErrorsAndUsage(t *testing.T) {
	daemon := newMockDaemon(t)
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": daemon.server.URL})

	code, stdout, stderr := runCLI(t, []string{"--version"}, getenv)
	if code != 0 || stderr != "" || strings.TrimSpace(stdout) != cliVersion {
		t.Fatalf("version code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, []string{"--help"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "mote batch <sessionId>") {
		t.Fatalf("help code=%d stderr=%q", code, stderr)
	}
	code, stdout, stderr = runCLI(t, nil, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "Usage:") {
		t.Fatalf("no args code=%d stdout=%q", code, stdout)
	}
	code, _, stderr = runCLI(t, []string{"bogus"}, getenv)
	if code != 1 || !strings.Contains(stderr, `unknown command "bogus"`) {
		t.Fatalf("bogus code=%d stderr=%q", code, stderr)
	}

	// Daemon error payload becomes the CLI error message.
	code, _, stderr = runCLI(t, []string{"tap", "sess_missing", "@e1"}, getenv)
	if code != 1 || !strings.Contains(stderr, "Error: not found") {
		t.Fatalf("missing session code=%d stderr=%q", code, stderr)
	}

	// Validation errors
	for _, testCase := range []struct {
		args    []string
		wantErr string
	}{
		{[]string{"open", "sess_1"}, "session id and app/URL are required"},
		{[]string{"fill", "sess_1", "@e1"}, "mote fill"},
		{[]string{"type", "sess_1"}, "mote type"},
		{[]string{"wait", "sess_1"}, "mote wait"},
		{[]string{"wait", "sess_1", "text", "Hi", "--timeout", "0"}, "--timeout must be a positive number"},
		{[]string{"find", "sess_1"}, "mote find"},
	} {
		code, _, stderr := runCLI(t, testCase.args, getenv)
		if code != 1 || !strings.Contains(stderr, testCase.wantErr) {
			t.Fatalf("args %v code=%d stderr=%q want %q", testCase.args, code, stderr, testCase.wantErr)
		}
	}
}

func TestFindFieldKeywordGrammar(t *testing.T) {
	daemon := newMockDaemon(t)
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": daemon.server.URL})

	cases := []struct {
		args       []string
		wantStdout string
		wantBody   map[string]any
	}{
		{
			args:       []string{"find", "sess_1", "text", "Get Started", "exists"},
			wantStdout: "true\n",
			wantBody:   map[string]any{"text": "Get Started", "existsOnly": true},
		},
		{
			args:       []string{"find", "sess_1", "text", "Get Started"},
			wantStdout: "@e2",
			wantBody:   map[string]any{"text": "Get Started"},
		},
		{
			args:       []string{"find", "sess_1", "role", "Button", "exists"},
			wantStdout: "true\n",
			wantBody:   map[string]any{"selector": "role=Button", "existsOnly": true},
		},
		{
			args:       []string{"find", "sess_1", "label", "Get Started", "exists"},
			wantStdout: "true\n",
			wantBody:   map[string]any{"selector": `label="Get Started"`, "existsOnly": true},
		},
		{
			args:       []string{"find", "sess_1", "id", "submit_btn", "exists"},
			wantStdout: "true\n",
			wantBody:   map[string]any{"selector": "id=submit_btn", "existsOnly": true},
		},
		{
			args:       []string{"find", "sess_1", "value", "On", "exists"},
			wantStdout: "true\n",
			wantBody:   map[string]any{"selector": "value=On", "existsOnly": true},
		},
		{
			args:       []string{"find", "sess_1", `text="Get Started"`, "exists"},
			wantStdout: "true\n",
			wantBody:   map[string]any{"selector": `text="Get Started"`, "existsOnly": true},
		},
	}

	for _, tc := range cases {
		argv := append(append([]string{}, tc.args...), "--human")
		code, stdout, stderr := runCLI(t, argv, getenv)
		if code != 0 || stderr != "" || !strings.Contains(stdout, tc.wantStdout) {
			t.Fatalf("args %v code=%d stdout=%q stderr=%q", tc.args, code, stdout, stderr)
		}
	}

	daemon.mu.Lock()
	reqs := append([]recordedRequest(nil), daemon.requests...)
	daemon.mu.Unlock()

	if len(reqs) != len(cases) {
		t.Fatalf("find requests = %d, want %d", len(reqs), len(cases))
	}
	for i, tc := range cases {
		if reqs[i].Method != "POST" || reqs[i].Path != "/api/sessions/sess_1/find" {
			t.Fatalf("req[%d] = %s %s", i, reqs[i].Method, reqs[i].Path)
		}
		assertJSONEqual(t, reqs[i].Body, tc.wantBody)
	}
}

func TestActivityCommand(t *testing.T) {
	daemon := newMockDaemon(t)
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": daemon.server.URL})

	code, stdout, stderr := runCLI(t, []string{"activity", "sess_1", "--human"}, getenv)
	want := "[human] 08:02:10 tap (0.50, 0.82)\n[agent] 08:02:12 tap @e4 \"Continue\"\n"
	if code != 0 || stderr != "" || stdout != want {
		t.Fatalf("activity code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	code, stdout, stderr = runCLI(t, []string{"activity", "sess_1", "--actor", "agent", "--limit", "1", "--human"}, getenv)
	if code != 0 || stderr != "" || stdout != "[agent] 08:02:12 tap @e4 \"Continue\"\n" {
		t.Fatalf("activity filtered code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	reqs := daemon.getRequests()
	last := reqs[len(reqs)-1]
	if last.Method != "GET" || last.Path != "/api/sessions/sess_1/activity" || last.Query != "actor=agent&limit=1" {
		t.Fatalf("activity request = %+v", last)
	}

	code, stdout, stderr = runCLI(t, []string{"activity", "sess_1", "--actor=human", "--json"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, `"actor": "human"`) || strings.Contains(stdout, `"actor": "agent"`) {
		t.Fatalf("activity json code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	reqs = daemon.getRequests()
	last = reqs[len(reqs)-1]
	if last.Query != "actor=human" {
		t.Fatalf("activity json query = %q", last.Query)
	}

	for _, argv := range [][]string{
		{"activity", "sess_1", "--actor", "robot"},
		{"activity", "sess_1", "--limit", "0"},
		{"activity", "sess_1", "--limit", "abc"},
		{"activity", "sess_1", "--limit"},
	} {
		code, _, stderr := runCLI(t, argv, getenv)
		if code != 1 || !strings.HasPrefix(stderr, "Error: ") {
			t.Fatalf("args %v code=%d stderr=%q", argv, code, stderr)
		}
	}

	fill := client.ActivityEntry{
		At:      float64(time.Date(2026, 12, 18, 8, 2, 14, 0, time.Local).UnixMilli()),
		Actor:   "agent",
		Kind:    "fill",
		Command: "fill",
		Ref:     "@e2",
		Geometry: &client.ActivityGeometry{
			Kind: "fill",
			Ref:  "@e2",
			Text: "hi@example.com",
		},
	}
	if got := describeActivity(fill); got != `fill @e2 "hi@example.com"` {
		t.Fatalf("fill description = %q", got)
	}
}

func TestScreenshotWindowFlag(t *testing.T) {
	daemon := newMockDaemon(t)
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": daemon.server.URL})

	outPath := filepath.Join(t.TempDir(), "window.png")
	code, stdout, stderr := runCLI(t, []string{"screenshot", "sess_1", "--window", "--out", outPath, "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("screenshot --window code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, `"path":`) {
		t.Fatalf("screenshot --window stdout = %q", stdout)
	}
	if _, err := os.Stat(outPath); err != nil {
		t.Fatalf("screenshot --window did not write output: %v", err)
	}

	foundWindowBody := false
	for _, request := range daemon.getRequests() {
		if request.Method == "POST" && request.Path == "/api/sessions/sess_1/screenshot" {
			body := bodyObject(request.Body)
			if window, ok := body["window"].(bool); ok && window {
				foundWindowBody = true
			}
		}
	}
	if !foundWindowBody {
		t.Fatalf("screenshot request body did not include window: true: %#v", daemon.getRequests())
	}
}

func TestTapSingleNumericArgIsSelector(t *testing.T) {
	daemon := newMockDaemon(t)
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": daemon.server.URL})

	code, _, stderr := runCLI(t, []string{"tap", "sess_1", "9876543210"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("tap numeric selector code=%d stderr=%q", code, stderr)
	}

	found := false
	for _, req := range daemon.getRequests() {
		if req.Method == "POST" && req.Path == "/api/sessions/sess_1/input" {
			body := bodyObject(req.Body)
			if body["type"] == "tap" && body["selector"] == "9876543210" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("expected tap request with selector \"9876543210\", got: %#v", daemon.getRequests())
	}
}
