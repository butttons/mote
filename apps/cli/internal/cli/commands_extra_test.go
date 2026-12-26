package cli

import (
	"encoding/base64"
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

func TestManifestHelpers(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "apps", "mobile", "src")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	manifestJSON := `{
		"ios": {"bundleId": "com.example.app", "easProfile": "preview-simulator"},
		"android": {"packageId": "com.example.app", "easProfile": "preview-simulator"},
		"autoDismissAlerts": true,
		"grantPermissions": true
	}`
	if err := os.WriteFile(filepath.Join(root, "mote.json"), []byte(manifestJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	found, err := findMoteManifest(nested)
	if err != nil {
		t.Fatalf("findMoteManifest error: %v", err)
	}
	if found == nil || found.Path != filepath.Join(root, "mote.json") {
		t.Fatalf("findMoteManifest = %#v", found)
	}
	if found.Manifest.IOS == nil || found.Manifest.IOS.BundleID != "com.example.app" || found.Manifest.IOS.EasProfile != "preview-simulator" {
		t.Fatalf("ios manifest = %#v", found.Manifest.IOS)
	}
	if found.Manifest.Android == nil || found.Manifest.Android.PackageID != "com.example.app" {
		t.Fatalf("android manifest = %#v", found.Manifest.Android)
	}
	if found.Manifest.AutoDismissAlerts == nil || !*found.Manifest.AutoDismissAlerts {
		t.Fatal("autoDismissAlerts not parsed")
	}
	if found.Manifest.GrantPermissions == nil || !*found.Manifest.GrantPermissions {
		t.Fatal("grantPermissions not parsed")
	}

	var badParsed any
	_ = json.Unmarshal([]byte(`{"autoDismissAlerts":"yes"}`), &badParsed)
	if _, err := parseMoteManifest(badParsed); err == nil || !strings.Contains(err.Error(), "boolean") {
		t.Fatalf("expected boolean validation error, got %v", err)
	}

	if got := parseEasBuildListURL([]byte(`[{"id":"b1","artifacts":{"buildUrl":"https://builds.example.com/app.tar.gz"}}]`)); got != "https://builds.example.com/app.tar.gz" {
		t.Fatalf("parseEasBuildListURL array = %q", got)
	}
	if got := parseEasBuildListURL([]byte(`{"builds":[{"artifacts":{"applicationArchiveUrl":"https://builds.example.com/app.apk"}}]}`)); got != "https://builds.example.com/app.apk" {
		t.Fatalf("parseEasBuildListURL object = %q", got)
	}
	if got := parseEasBuildListURL([]byte(`[]`)); got != "" {
		t.Fatalf("parseEasBuildListURL empty = %q", got)
	}
}

func TestEnsureCommand(t *testing.T) {
	type request struct {
		Method string
		Path   string
		Body   map[string]any
	}
	requests := []request{}
	mu := sync.Mutex{}
	installed := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		var body map[string]any
		if len(bodyBytes) > 0 {
			_ = json.Unmarshal(bodyBytes, &body)
		}
		mu.Lock()
		requests = append(requests, request{Method: r.Method, Path: r.URL.Path, Body: body})
		mu.Unlock()
		if r.Method == "POST" && r.URL.Path == "/api/sessions/sess_ensure/install" {
			mu.Lock()
			installed = []string{"com.example.app"}
			mu.Unlock()
			writeJSON(w, 200, map[string]any{"ok": true, "bundleId": "com.example.app"})
			return
		}
		if r.Method == "POST" && r.URL.Path == "/api/sessions/sess_ensure/open" {
			writeJSON(w, 200, map[string]any{
				"ok":              true,
				"sessionId":       "sess_ensure",
				"app":             body["app"],
				"dismissedAlerts": []string{"Allow"},
			})
			return
		}
		mu.Lock()
		currentInstalled := append([]string(nil), installed...)
		mu.Unlock()
		if r.URL.Path == "/api/sessions/sess_ensure/snapshot" {
			writeJSON(w, 200, map[string]any{"ok": true, "elements": []any{}, "installedUserApps": currentInstalled})
			return
		}
		if r.URL.Path == "/api/sessions/sess_ensure" {
			writeJSON(w, 200, map[string]any{
				"id":                "sess_ensure",
				"name":              "qa",
				"platform":          "ios",
				"status":            "running",
				"installedUserApps": currentInstalled,
			})
			return
		}
		writeJSON(w, 404, map[string]any{"error": "not found"})
	}))
	defer server.Close()

	projectDir := t.TempDir()
	subDir := filepath.Join(projectDir, "src")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "mote.json"), []byte(`{
		"ios": {"bundleId": "com.example.app", "easProfile": "preview-simulator"},
		"autoDismissAlerts": true,
		"grantPermissions": true
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	oldResolver := ensureEasBuildResolver
	defer func() { ensureEasBuildResolver = oldResolver }()
	called := 0
	ensureEasBuildResolver = func(platform, easProfile, cwd string, getenv func(string) string) (EasBuildInfo, error) {
		called++
		if platform != "ios" || easProfile != "preview-simulator" || cwd != projectDir {
			t.Fatalf("resolver args = %s %s %s", platform, easProfile, cwd)
		}
		return EasBuildInfo{URL: "https://builds.example.com/latest-ios.tar.gz", ID: "b1", GitCommit: "abc1234", Profile: "preview-simulator"}, nil
	}

	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_HOSTS": server.URL})
	code, stdout, stderr := runCLI(t, []string{"ensure", "sess_ensure", "--cwd", subDir, "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("ensure code=%d stderr=%q", code, stderr)
	}
	if called != 1 {
		t.Fatalf("resolver called %d times", called)
	}
	var output map[string]any
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("invalid ensure json: %v\n%s", err, stdout)
	}
	if output["ok"] != true || output["sessionId"] != "sess_ensure" || output["platform"] != "ios" || output["appId"] != "com.example.app" {
		t.Fatalf("ensure output = %#v", output)
	}
	if output["installed"] != true || output["alreadyInstalled"] != false || output["buildUrl"] != "https://builds.example.com/latest-ios.tar.gz" {
		t.Fatalf("ensure output install fields = %#v", output)
	}
	if _, hasReplaced := output["replaced"]; hasReplaced {
		t.Fatalf("fresh install should omit replaced, got %#v", output)
	}

	mu.Lock()
	recorded := append([]request(nil), requests...)
	mu.Unlock()
	if len(recorded) != 4 {
		t.Fatalf("ensure requests = %#v", recorded)
	}
	if recorded[2].Path != "/api/sessions/sess_ensure/install" {
		t.Fatalf("expected install request at index 2, got %#v", recorded[2])
	}
	if recorded[2].Body["url"] != "https://builds.example.com/latest-ios.tar.gz" || recorded[2].Body["launch"] != false || recorded[2].Body["grantPermissions"] != true {
		t.Fatalf("install body = %#v", recorded[2].Body)
	}
	if recorded[3].Path != "/api/sessions/sess_ensure/open" || recorded[3].Body["app"] != "com.example.app" || recorded[3].Body["autoDismissAlerts"] != true {
		t.Fatalf("open request = %#v", recorded[3])
	}

	// Second run: app is already installed, so resolver and install are skipped.
	called = 0
	code, stdout, stderr = runCLI(t, []string{"ensure", "sess_ensure", "--cwd", subDir, "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("second ensure code=%d stderr=%q", code, stderr)
	}
	if called != 0 {
		t.Fatalf("resolver should not run when app is installed")
	}
	var secondOutput map[string]any
	if err := json.Unmarshal([]byte(stdout), &secondOutput); err != nil {
		t.Fatalf("invalid second ensure json: %v", err)
	}
	if secondOutput["installed"] != false || secondOutput["alreadyInstalled"] != true {
		t.Fatalf("second ensure output = %#v", secondOutput)
	}
	if _, hasReplaced := secondOutput["replaced"]; hasReplaced {
		t.Fatalf("already-installed ensure should omit replaced, got %#v", secondOutput)
	}

	// Explicit --url forces reinstall even though the app is already installed.
	code, stdout, stderr = runCLI(t, []string{
		"ensure", "sess_ensure", "--cwd", subDir,
		"--url", "https://builds.example.com/force-reinstall.tar.gz", "--json",
	}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("forced ensure code=%d stderr=%q", code, stderr)
	}
	if called != 0 {
		t.Fatalf("resolver should not run when --url is explicit")
	}
	var forcedOutput map[string]any
	if err := json.Unmarshal([]byte(stdout), &forcedOutput); err != nil {
		t.Fatalf("invalid forced ensure json: %v", err)
	}
	if forcedOutput["installed"] != true || forcedOutput["alreadyInstalled"] != false || forcedOutput["replaced"] != true || forcedOutput["buildUrl"] != "https://builds.example.com/force-reinstall.tar.gz" {
		t.Fatalf("forced ensure output = %#v", forcedOutput)
	}
	mu.Lock()
	forcedRequests := append([]request(nil), requests...)
	mu.Unlock()
	foundForcedInstall := false
	for _, req := range forcedRequests {
		if req.Method == "POST" && req.Path == "/api/sessions/sess_ensure/install" &&
			req.Body["url"] == "https://builds.example.com/force-reinstall.tar.gz" {
			foundForcedInstall = true
		}
	}
	if !foundForcedInstall {
		t.Fatalf("forced ensure did not install from explicit url: %#v", forcedRequests)
	}
}

func TestDoctorReport(t *testing.T) {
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
	oldScreen, oldAccessibility := screenRecordingProbe, accessibilityProbe
	screenRecordingProbe = func(func(string) string) (bool, string, string) {
		return true, "granted", filepath.Join(binDir, "ios-window-capture")
	}
	accessibilityProbe = func(func(string) string) (bool, string, string) {
		return true, "granted", filepath.Join(binDir, "permission-probe")
	}
	t.Cleanup(func() {
		screenRecordingProbe = oldScreen
		accessibilityProbe = oldAccessibility
	})
	scripts := map[string]string{
		"xcrun":       "#!/bin/sh\necho '== Runtimes =='\necho 'iOS 26.4 (26.4 - 23E123) - com.apple.CoreSimulator.SimRuntime.iOS-26-4'\n",
		"adb":         "#!/bin/sh\necho 'Android Debug Bridge version 1.0.41'\n",
		"ffmpeg":      "#!/bin/sh\necho 'ffmpeg version 8.0.1 Copyright (c) 2000-2025'\n",
		"swiftc":      "#!/bin/sh\necho 'Swift version 6.0'\n",
		"clang":       "#!/bin/sh\necho 'Apple clang version 17.0.0'\n",
		"cloudflared": "#!/bin/sh\necho 'cloudflared version 2026.10.2'\n",
		"ngrok":       "#!/bin/sh\necho 'ngrok version 3.18.0'\n",
		"tailscale":   "#!/bin/sh\necho '1.106.4'\n",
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
				"activeSessions": 1,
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
	code, stdout, stderr := runCLI(t, []string{"doctor", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("doctor code=%d stderr=%q stdout=%s", code, stderr, stdout)
	}
	var report doctorReport
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("invalid doctor json: %v\n%s", err, stdout)
	}
	if !report.OK || report.Summary.Total != 16 || report.Summary.Passed != 16 {
		t.Fatalf("doctor report = %#v", report)
	}
	ids := make([]string, 0, len(report.Checks))
	for _, check := range report.Checks {
		ids = append(ids, check.ID)
	}
	expectedIDs := []string{
		"xcrun-simctl", "ios-dyld-cache", "adb", "ffmpeg", "swiftc", "clang", "cloudflared", "ngrok", "tailscale",
		"screen-recording", "accessibility", "config", "hosts", "daemon", "storage", "telemetry",
	}
	if strings.Join(ids, ",") != strings.Join(expectedIDs, ",") {
		t.Fatalf("doctor check ids = %v, want %v", ids, expectedIDs)
	}
	if strings.Contains(stdout, "agent-device") {
		t.Fatalf("doctor must not check agent-device:\n%s", stdout)
	}
}

func TestHostInitAddAndList(t *testing.T) {
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"PATH": "/usr/bin:/bin"})

	code, stdout, stderr := runCLI(t, []string{
		"host", "init", "--port", "6099", "--url", "https://sim.example.com", "--no-qr",
	}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("host init code=%d stderr=%q", code, stderr)
	}
	configDir := filepath.Join(home, ".config", "mote")
	tokenPath := filepath.Join(configDir, "auth-token")
	tokenData, err := os.ReadFile(tokenPath)
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSpace(string(tokenData))
	if len(token) != 64 || strings.ContainsAny(token, "ghijklmnopqrstuvwxyz") {
		t.Fatalf("token = %q", token)
	}
	info, err := os.Stat(tokenPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("token mode = %o", info.Mode().Perm())
	}
	configData, err := os.ReadFile(filepath.Join(configDir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := json.Unmarshal(configData, &config); err != nil {
		t.Fatal(err)
	}
	if config["port"] != float64(6099) || config["publicUrl"] != "https://sim.example.com" {
		t.Fatalf("config = %#v", config)
	}
	if !strings.Contains(stdout, "Pairing URL:") || !strings.Contains(stdout, "https://sim.example.com/app#pair=") {
		t.Fatalf("host init output missing pairing URL:\n%s", stdout)
	}
	pairingLine := ""
	for _, line := range strings.Split(stdout, "\n") {
		if strings.Contains(line, "#pair=") {
			pairingLine = strings.TrimSpace(line)
			break
		}
	}
	encoded := pairingLine[strings.Index(pairingLine, "#pair=")+len("#pair="):]
	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("decode pair payload: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(decoded, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["url"] != "https://sim.example.com" || payload["token"] != token {
		t.Fatalf("pair payload = %#v", payload)
	}

	// Re-running keeps the token and existing publicUrl.
	code, stdout, stderr = runCLI(t, []string{"host", "init", "--port", "6100", "--no-qr"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("second host init code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "Token: loaded") {
		t.Fatalf("expected loaded token message:\n%s", stdout)
	}
	configData, _ = os.ReadFile(filepath.Join(configDir, "config.json"))
	_ = json.Unmarshal(configData, &config)
	if config["port"] != float64(6100) || config["publicUrl"] != "https://sim.example.com" {
		t.Fatalf("second config = %#v", config)
	}

	code, stdout, stderr = runCLI(t, []string{
		"host", "add", "https://host-b.example.com", "--token", "tok-b", "--name", "b",
	}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "Added host b") {
		t.Fatalf("host add code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, []string{"host", "list"}, testGetenv(home, map[string]string{
		"MOTE_HOSTS": "https://sim.example.com,https://host-b.example.com",
		"PATH":       "/usr/bin:/bin",
	}))
	if code != 0 || stderr != "" || !strings.Contains(stdout, "host-b.example.com") || !strings.Contains(stdout, "NAME") {
		t.Fatalf("host list code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	hostsData, err := os.ReadFile(filepath.Join(configDir, "hosts.json"))
	if err != nil {
		t.Fatal(err)
	}
	var entries []map[string]any
	if err := json.Unmarshal(hostsData, &entries); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0]["url"] != "https://host-b.example.com" || entries[0]["token"] != "tok-b" || entries[0]["name"] != "b" {
		t.Fatalf("hosts.json = %#v", entries)
	}
}

func TestHostAddPersistsTokenAndUsesSavedToken(t *testing.T) {
	daemon := newMockDaemon(t)
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"PATH": "/usr/bin:/bin"})

	code, stdout, stderr := runCLI(t, []string{
		"host", "add", daemon.server.URL, "--token", "saved-token", "--name", "mock-host",
	}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "Added host mock-host") {
		t.Fatalf("host add code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	hostsPath := filepath.Join(home, ".config", "mote", "hosts.json")
	info, err := os.Stat(hostsPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("hosts.json mode = %o, want 600", info.Mode().Perm())
	}
	hostsData, err := os.ReadFile(hostsPath)
	if err != nil {
		t.Fatal(err)
	}
	var entries []map[string]any
	if err := json.Unmarshal(hostsData, &entries); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0]["url"] != daemon.server.URL || entries[0]["token"] != "saved-token" || entries[0]["name"] != "mock-host" {
		t.Fatalf("hosts.json = %#v", entries)
	}

	// Updating the host without --token preserves the saved token.
	code, _, stderr = runCLI(t, []string{"host", "add", daemon.server.URL, "--name", "renamed"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("host update code=%d stderr=%q", code, stderr)
	}

	// Commands without MOTE_AUTH_TOKEN use the active host's saved token.
	code, stdout, stderr = runCLI(t, []string{"status", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("status code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	requests := daemon.getRequests()
	if len(requests) == 0 {
		t.Fatal("status made no requests")
	}
	for _, request := range requests {
		if request.Auth != "Bearer saved-token" {
			t.Fatalf("request %s missing saved bearer token: %q", request.Path, request.Auth)
		}
	}
}
