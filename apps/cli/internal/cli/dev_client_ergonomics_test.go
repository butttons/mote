package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestLeaseNoPoolFlag(t *testing.T) {
	var mu sync.Mutex
	bodies := []map[string]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/sessions":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			bodies = append(bodies, body)
			mu.Unlock()
			writeJSON(w, 201, map[string]any{
				"id":       "sess_nopool",
				"name":     body["name"],
				"platform": "ios",
				"status":   "running",
				"poolHit":  false,
			})
		default:
			writeJSON(w, 404, map[string]any{"error": "not found"})
		}
	}))
	defer server.Close()

	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_HOSTS": server.URL})

	// With --no-pool before --platform to verify boolean parsing does not consume next arg.
	code, stdout, stderr := runCLI(t, []string{"lease", "--no-pool", "--platform", "ios", "--name", "fresh-run", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("lease --no-pool code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// Default lease omits noPool.
	code, stdout, stderr = runCLI(t, []string{"lease", "--platform", "ios", "--name", "default-run", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("default lease code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("expected 2 lease requests, got %d: %#v", len(bodies), bodies)
	}
	if bodies[0]["noPool"] != true {
		t.Fatalf("expected noPool=true on first lease, got %#v", bodies[0])
	}
	if _, exists := bodies[1]["noPool"]; exists {
		t.Fatalf("expected noPool omitted on default lease, got %#v", bodies[1])
	}
}

func TestEnsureProfileAwareAndForce(t *testing.T) {
	var mu sync.Mutex
	installedProfile := "preview-simulator"
	installedURL := "https://builds.example.com/preview.tar.gz"
	installCount := 0
	var lastInstallBody map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/sessions/sess_prof":
			writeJSON(w, 200, map[string]any{
				"id":                "sess_prof",
				"name":              "prof",
				"platform":          "ios",
				"status":            "running",
				"installedUserApps": []string{"com.example.app"},
				"appBuilds": map[string]any{
					"com.example.app": map[string]any{
						"buildUrl": installedURL,
						"profile":  installedProfile,
					},
				},
			})
		case r.Method == "GET" && r.URL.Path == "/api/sessions/sess_prof/snapshot":
			writeJSON(w, 200, map[string]any{
				"ok":                true,
				"elements":          []any{},
				"installedUserApps": []string{"com.example.app"},
			})
		case r.Method == "POST" && r.URL.Path == "/api/sessions/sess_prof/install":
			installCount++
			lastInstallBody = body
			if bi, ok := body["buildInfo"].(map[string]any); ok {
				if p, ok := bi["profile"].(string); ok && p != "" {
					installedProfile = p
				}
				if u, ok := bi["buildUrl"].(string); ok && u != "" {
					installedURL = u
				}
			}
			writeJSON(w, 200, map[string]any{"ok": true, "bundleId": "com.example.app"})
		case r.Method == "POST" && r.URL.Path == "/api/sessions/sess_prof/open":
			writeJSON(w, 200, map[string]any{"ok": true, "sessionId": "sess_prof", "app": body["app"], "dismissedAlerts": []string{}})
		default:
			writeJSON(w, 404, map[string]any{"error": "not found"})
		}
	}))
	defer server.Close()

	oldResolver := ensureEasBuildResolver
	defer func() { ensureEasBuildResolver = oldResolver }()
	ensureEasBuildResolver = func(platform, easProfile, cwd string, getenv func(string) string) (EasBuildInfo, error) {
		return EasBuildInfo{
			URL:     "https://builds.example.com/" + easProfile + ".tar.gz",
			Profile: easProfile,
		}, nil
	}

	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_HOSTS": server.URL})

	// 1. Same profile -> short-circuits with alreadyInstalled: true.
	code, stdout, stderr := runCLI(t, []string{
		"ensure", "sess_prof", "--app", "com.example.app", "--profile", "preview-simulator", "--cwd", home, "--json",
	}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("same-profile ensure code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatal(err)
	}
	if out["installed"] != false || out["alreadyInstalled"] != true {
		t.Fatalf("expected alreadyInstalled short-circuit, got %#v", out)
	}

	// 2. Different profile -> reinstalls and reports replaced: true.
	code, stdout, stderr = runCLI(t, []string{
		"ensure", "sess_prof", "--app", "com.example.app", "--profile", "development-simulator", "--no-auto-dismiss-alerts", "--cwd", home, "--json",
	}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("diff-profile ensure code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	out = nil
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatal(err)
	}
	if out["installed"] != true || out["alreadyInstalled"] != false || out["replaced"] != true || out["profile"] != "development-simulator" {
		t.Fatalf("expected reinstall on profile mismatch, got %#v", out)
	}
	mu.Lock()
	if installCount != 1 {
		t.Fatalf("expected 1 install, got %d", installCount)
	}
	bi, _ := lastInstallBody["buildInfo"].(map[string]any)
	mu.Unlock()
	if bi["profile"] != "development-simulator" {
		t.Fatalf("expected buildInfo.profile=development-simulator, got %#v", lastInstallBody)
	}

	// 3. Same profile with --force -> reinstalls even though profile matches.
	code, stdout, stderr = runCLI(t, []string{
		"ensure", "sess_prof", "--app", "com.example.app", "--profile", "development-simulator", "--force", "--no-auto-dismiss-alerts", "--cwd", home, "--json",
	}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("force ensure code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	out = nil
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatal(err)
	}
	if out["installed"] != true || out["alreadyInstalled"] != false || out["replaced"] != true {
		t.Fatalf("expected reinstall with --force, got %#v", out)
	}
	mu.Lock()
	if installCount != 2 {
		t.Fatalf("expected 2 installs after --force, got %d", installCount)
	}
	mu.Unlock()

	// 4. Explicit --url sends buildInfo containing buildUrl and profile.
	code, stdout, stderr = runCLI(t, []string{
		"ensure", "sess_prof", "--app", "com.example.app", "--profile", "preview-simulator", "--url", "https://builds.example.com/custom.tar.gz", "--cwd", home, "--json",
	}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("url ensure code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	mu.Lock()
	bi, _ = lastInstallBody["buildInfo"].(map[string]any)
	mu.Unlock()
	if bi["buildUrl"] != "https://builds.example.com/custom.tar.gz" || bi["profile"] != "preview-simulator" {
		t.Fatalf("expected buildInfo on explicit --url install, got %#v", lastInstallBody)
	}
}

func TestEnsureAutoDismissExpoDevClientPopup(t *testing.T) {
	oldDelay := expoDevClientDismissPollDelay
	expoDevClientDismissPollDelay = 0
	defer func() { expoDevClientDismissPollDelay = oldDelay }()

	var mu sync.Mutex
	snapshotCalls := 0
	tappedRefs := []string{}
	failPostOpenSnapshot := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/sessions/sess_dev":
			writeJSON(w, 200, map[string]any{
				"id":                "sess_dev",
				"name":              "dev",
				"platform":          "ios",
				"status":            "running",
				"installedUserApps": []string{"com.example.app"},
			})
		case r.Method == "GET" && r.URL.Path == "/api/sessions/sess_dev/snapshot":
			snapshotCalls++
			// First snapshot is pre-open installed-apps check; subsequent are post-open polls.
			if snapshotCalls > 1 && failPostOpenSnapshot {
				writeJSON(w, 500, map[string]any{"error": "boom"})
				return
			}
			elements := []map[string]any{}
			if snapshotCalls == 3 {
				elements = []map[string]any{
					{"ref": "@e1", "role": "AXStaticText", "label": "This is the developer menu", "enabled": true, "frame": map[string]any{"x": 10, "y": 100, "w": 300, "h": 40}},
					{"ref": "@e2", "role": "AXButton", "label": "Got it", "enabled": true, "frame": map[string]any{"x": 10, "y": 200, "w": 100, "h": 44}},
				}
			}
			writeJSON(w, 200, map[string]any{
				"ok":                true,
				"elements":          elements,
				"installedUserApps": []string{"com.example.app"},
			})
		case r.Method == "POST" && r.URL.Path == "/api/sessions/sess_dev/open":
			writeJSON(w, 200, map[string]any{"ok": true, "sessionId": "sess_dev", "app": body["app"], "dismissedAlerts": []string{}})
		case r.Method == "POST" && r.URL.Path == "/api/sessions/sess_dev/tap":
			if ref, ok := body["ref"].(string); ok {
				tappedRefs = append(tappedRefs, ref)
			}
			writeJSON(w, 200, map[string]any{"ok": true})
		default:
			writeJSON(w, 404, map[string]any{"error": "not found"})
		}
	}))
	defer server.Close()

	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_HOSTS": server.URL})

	// 1. development-simulator + auto-dismiss-alerts => polls and taps "Got it".
	code, stdout, stderr := runCLI(t, []string{
		"ensure", "sess_dev", "--app", "com.example.app", "--profile", "development-simulator", "--auto-dismiss-alerts", "--cwd", home, "--json",
	}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("dev ensure code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	var out struct {
		DismissedAlerts []string `json:"dismissedAlerts"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.DismissedAlerts) != 1 || out.DismissedAlerts[0] != "Got it" {
		t.Fatalf("expected dismissedAlerts=[\"Got it\"], got %#v", out.DismissedAlerts)
	}
	mu.Lock()
	if len(tappedRefs) != 1 || tappedRefs[0] != "@e2" {
		t.Fatalf("expected tap on @e2, got %#v", tappedRefs)
	}
	// Reset counters for negative test.
	snapshotCalls = 0
	tappedRefs = nil
	mu.Unlock()

	// 2. development-simulator + --no-auto-dismiss-alerts => no post-open snapshot polling.
	code, stdout, stderr = runCLI(t, []string{
		"ensure", "sess_dev", "--app", "com.example.app", "--profile", "development-simulator", "--no-auto-dismiss-alerts", "--cwd", home, "--json",
	}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("no-auto-dismiss ensure code=%d stderr=%q", code, stderr)
	}
	mu.Lock()
	if snapshotCalls != 1 || len(tappedRefs) != 0 {
		t.Fatalf("expected only 1 pre-open snapshot and 0 taps, got snapshots=%d taps=%#v", snapshotCalls, tappedRefs)
	}
	snapshotCalls = 0
	mu.Unlock()

	// 3. preview-simulator + auto-dismiss-alerts => no post-open dev-client polling.
	code, stdout, stderr = runCLI(t, []string{
		"ensure", "sess_dev", "--app", "com.example.app", "--profile", "preview-simulator", "--auto-dismiss-alerts", "--cwd", home, "--json",
	}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("preview ensure code=%d stderr=%q", code, stderr)
	}
	mu.Lock()
	if snapshotCalls != 1 {
		t.Fatalf("expected only 1 pre-open snapshot for preview-simulator, got %d", snapshotCalls)
	}
	snapshotCalls = 0
	failPostOpenSnapshot = true
	mu.Unlock()

	// 4. Best-effort: snapshot error during dev-client dismissal does not fail ensure.
	code, _, stderr = runCLI(t, []string{
		"ensure", "sess_dev", "--app", "com.example.app", "--profile", "development-simulator", "--auto-dismiss-alerts", "--cwd", home, "--json",
	}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("best-effort dev ensure should succeed, got code=%d stderr=%q", code, stderr)
	}
}

func TestFilePushCLI(t *testing.T) {
	var receivedBody []byte
	var receivedFilename string
	var receivedContentType string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/api/sessions/sess_file/files" {
			receivedFilename = r.Header.Get("X-Filename")
			receivedContentType = r.Header.Get("Content-Type")
			receivedBody, _ = io.ReadAll(r.Body)
			writeJSON(w, 200, map[string]any{
				"ok":         true,
				"sessionId":  "sess_file",
				"platform":   "ios",
				"filename":   receivedFilename,
				"remotePath": "/tmp/sim/data/Media/Downloads/" + receivedFilename,
				"sizeBytes":  len(receivedBody),
			})
			return
		}
		writeJSON(w, 404, map[string]any{"error": "not found"})
	}))
	defer server.Close()

	home := t.TempDir()
	samplePath := filepath.Join(home, "sample.txt")
	content := "hello simulator downloads"
	if err := os.WriteFile(samplePath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	getenv := testGetenv(home, map[string]string{"MOTE_HOSTS": server.URL})

	code, stdout, stderr := runCLI(t, []string{"file", "push", "sess_file", samplePath, "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("file push code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if string(receivedBody) != content || receivedFilename != "sample.txt" || receivedContentType != "application/octet-stream" {
		t.Fatalf("unexpected upload: body=%q filename=%q ct=%q", string(receivedBody), receivedFilename, receivedContentType)
	}
	if !strings.Contains(stdout, `"remotePath"`) || !strings.Contains(stdout, "sample.txt") {
		t.Fatalf("unexpected json stdout: %s", stdout)
	}

	// Rejects directory path.
	code, _, stderr = runCLI(t, []string{"file", "push", "sess_file", home}, getenv)
	if code == 0 || !strings.Contains(stderr, "not a regular file") {
		t.Fatalf("expected error for directory, got code=%d stderr=%q", code, stderr)
	}
}
