package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestDefaultSessionResolution(t *testing.T) {
	daemon := newMockDaemon(t)
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": daemon.server.URL})

	code, stdout, stderr := runCLI(t, []string{"snapshot"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "@e1") {
		t.Fatalf("snapshot default session code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, []string{"activity"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "activity[") {
		t.Fatalf("activity default session code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// MOTE_SESSION wins even when several sessions are active.
	daemon.mu.Lock()
	daemon.sessions = append(daemon.sessions, map[string]any{"id": "sess_2", "name": "second", "platform": "ios", "status": "running"})
	daemon.mu.Unlock()
	envSession := testGetenv(home, map[string]string{"MOTE_URL": daemon.server.URL, "MOTE_SESSION": "sess_1"})
	code, _, stderr = runCLI(t, []string{"snapshot"}, envSession)
	if code != 0 || stderr != "" {
		t.Fatalf("MOTE_SESSION snapshot code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, []string{"snapshot"}, getenv)
	if code != 1 || !strings.Contains(stderr, "Multiple active sessions") || !strings.Contains(stderr, "sess_1") {
		t.Fatalf("multiple default session code=%d stderr=%q", code, stderr)
	}

	daemon.mu.Lock()
	daemon.sessions = []map[string]any{{"id": "sess_0", "platform": "ios", "status": "stopped"}}
	daemon.mu.Unlock()
	code, _, stderr = runCLI(t, []string{"snapshot"}, getenv)
	if code != 1 || !strings.Contains(stderr, "No active sessions") {
		t.Fatalf("zero default session code=%d stderr=%q", code, stderr)
	}
}

func TestSkillAndPerCommandHelp(t *testing.T) {
	daemon := newMockDaemon(t)
	getenv := testGetenv(t.TempDir(), map[string]string{"MOTE_URL": daemon.server.URL})

	code, stdout, stderr := runCLI(t, []string{"skill"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("skill code=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{"name: mote", "# Mote", "Decision table", "references/agent-loop.md", "references/pr-replays.md", "mote v" + cliVersion, "mote skill --list", "mote skill <topic>", "mote <cmd> --help"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("skill output missing %q:\n%s", want, stdout)
		}
	}

	for _, listArgs := range [][]string{{"skill", "--list"}, {"skill", "list"}} {
		code, stdout, stderr = runCLI(t, listArgs, getenv)
		if code != 0 || stderr != "" {
			t.Fatalf("%v code=%d stderr=%q", listArgs, code, stderr)
		}
		for _, want := range []string{"agent-loop", "expo-and-rn", "host-and-mcp", "pr-replays", "xcode-and-android", "Fast Agent UI Loop", "PR Replays & Trimmed Share Links"} {
			if !strings.Contains(stdout, want) {
				t.Fatalf("%v missing %q:\n%s", listArgs, want, stdout)
			}
		}
	}

	for _, topicArg := range []string{"agent-loop", "agent-loop.md", "references/agent-loop.md"} {
		code, stdout, stderr = runCLI(t, []string{"skill", topicArg}, getenv)
		if code != 0 || stderr != "" {
			t.Fatalf("skill %s code=%d stderr=%q", topicArg, code, stderr)
		}
		if !strings.Contains(stdout, "# Fast Agent UI Loop") {
			t.Fatalf("skill %s missing heading:\n%s", topicArg, stdout)
		}
	}

	code, stdout, stderr = runCLI(t, []string{"skill", "pr-replays"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("skill pr-replays code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "# PR Replays & Trimmed Share Links") {
		t.Fatalf("skill pr-replays missing heading:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, []string{"skill", "--help"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("skill --help code=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{"mote skill [topic | --list]", "Topics:", "agent-loop", "expo-and-rn", "host-and-mcp", "pr-replays", "xcode-and-android"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("skill --help missing %q:\n%s", want, stdout)
		}
	}

	code, _, stderr = runCLI(t, []string{"skill", "nonexistent-topic"}, getenv)
	if code == 0 || !strings.Contains(stderr, "unknown skill topic") || !strings.Contains(stderr, "agent-loop") || !strings.Contains(stderr, "pr-replays") {
		t.Fatalf("unknown skill topic code=%d stderr=%q", code, stderr)
	}

	code, stdout, stderr = runCLI(t, []string{"host", "--help"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("host --help code=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{"mote host <init|start|pair|add|list|recover|restart>", "pair [--url", "add <url>"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("host --help missing %q:\n%s", want, stdout)
		}
	}

	code, stdout, stderr = runCLI(t, []string{"tap", "--help"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("tap --help code=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{"Usage:", "mote tap [sessionId]", "Selector grammar", "Exit codes"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("tap --help missing %q:\n%s", want, stdout)
		}
	}
	code, stdout, _ = runCLI(t, []string{"--help"}, getenv)
	if code != 0 || !strings.Contains(stdout, "Quickstart:") || !strings.Contains(stdout, "MOTE_SESSION") {
		t.Fatalf("global help code=%d stdout=%q", code, stdout)
	}
}

func TestSkillDocsInSyncWithRepo(t *testing.T) {
	skillsRoot := filepath.Join("..", "..", "..", "..", "skills", "mote")
	if _, err := os.Stat(skillsRoot); os.IsNotExist(err) {
		t.Skip("skills/mote not present outside repo checkout")
	}

	repoFiles := map[string][]byte{}
	skillData, err := os.ReadFile(filepath.Join(skillsRoot, "SKILL.md"))
	if err != nil {
		t.Fatalf("read skills/mote/SKILL.md: %v", err)
	}
	repoFiles["skilldocs/SKILL.md"] = skillData

	refsDir := filepath.Join(skillsRoot, "references")
	entries, err := os.ReadDir(refsDir)
	if err != nil {
		t.Fatalf("read skills/mote/references: %v", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(refsDir, entry.Name()))
		if err != nil {
			t.Fatalf("read reference %s: %v", entry.Name(), err)
		}
		repoFiles["skilldocs/references/"+entry.Name()] = data
	}

	for embedPath, want := range repoFiles {
		got, err := skillDocsFS.ReadFile(embedPath)
		if err != nil {
			t.Fatalf("embedded file %s missing (run ./motex build to sync skills/mote): %v", embedPath, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("embedded file %s differs from skills/mote (run ./motex build to sync skills/mote)", embedPath)
		}
	}

	err = fs.WalkDir(skillDocsFS, "skilldocs", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		if _, ok := repoFiles[p]; !ok {
			t.Fatalf("stale embedded file %s not found in skills/mote (run ./motex build to sync skills/mote)", p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk embedded skilldocs: %v", err)
	}
}

func TestNewDeviceCommandsAndSemanticExitCodes(t *testing.T) {
	type request struct {
		Method string
		Path   string
		Body   map[string]any
	}
	var mu sync.Mutex
	requests := []request{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		var body map[string]any
		if len(bodyBytes) > 0 {
			_ = json.Unmarshal(bodyBytes, &body)
		}
		mu.Lock()
		requests = append(requests, request{Method: r.Method, Path: r.URL.Path, Body: body})
		mu.Unlock()
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/sessions":
			writeJSON(w, 200, []map[string]any{{"id": "sess_x", "name": "x", "platform": "ios", "status": "running"}})
		case strings.HasSuffix(r.URL.Path, "/clear-data"):
			writeJSON(w, 200, map[string]any{"ok": true, "sessionId": "sess_x", "app": body["app"]})
		case strings.HasSuffix(r.URL.Path, "/appearance"):
			writeJSON(w, 200, map[string]any{"ok": true, "sessionId": "sess_x", "appearance": body["appearance"]})
		case strings.HasSuffix(r.URL.Path, "/location"):
			writeJSON(w, 200, map[string]any{"ok": true, "sessionId": "sess_x", "latitude": body["latitude"], "longitude": body["longitude"]})
		case strings.HasSuffix(r.URL.Path, "/push"):
			writeJSON(w, 200, map[string]any{"ok": true, "sessionId": "sess_x", "bundleId": body["bundleId"]})
		case strings.HasSuffix(r.URL.Path, "/wait"):
			if body["idle"] == true {
				writeJSON(w, 200, map[string]any{"ok": true, "matched": true, "idle": true, "elapsedMs": 301.0})
				return
			}
			writeJSON(w, 408, map[string]any{"error": "Timed out waiting for text", "code": "WAIT_TIMEOUT"})
		case strings.HasSuffix(r.URL.Path, "/input"):
			if body["selector"] == "Missing" {
				writeJSON(w, 400, map[string]any{"error": `No element matched selector "Missing". Closest elements: @e2 [button] "Continue".`, "code": "SELECTOR_NOT_FOUND", "details": map[string]any{"closestElements": []any{}}})
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true, "sessionId": "sess_x", "event": map[string]any{"id": "evt_1"}})
		default:
			writeJSON(w, 404, map[string]any{"error": "not found", "code": "NOT_FOUND"})
		}
	}))
	defer srv.Close()
	getenv := testGetenv(t.TempDir(), map[string]string{"MOTE_URL": srv.URL, "MOTE_SESSION": "sess_x"})

	payloadPath := filepath.Join(t.TempDir(), "push.json")
	if err := os.WriteFile(payloadPath, []byte(`{"aps":{"alert":"Hello"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		args []string
		want map[string]any
		path string
	}{
		{[]string{"device", "clear-data", "com.example.app", "--json"}, map[string]any{"app": "com.example.app"}, "/api/sessions/sess_x/clear-data"},
		{[]string{"device", "appearance", "dark", "--json"}, map[string]any{"appearance": "dark"}, "/api/sessions/sess_x/appearance"},
		{[]string{"device", "location", "37.5", "-122.5", "--json"}, map[string]any{"latitude": 37.5, "longitude": -122.5}, "/api/sessions/sess_x/location"},
		{[]string{"device", "push", payloadPath, "--bundle", "com.example.app", "--json"}, map[string]any{"bundleId": "com.example.app", "payload": map[string]any{"aps": map[string]any{"alert": "Hello"}}}, "/api/sessions/sess_x/push"},
	}
	for _, tc := range cases {
		code, _, stderr := runCLI(t, tc.args, getenv)
		if code != 0 || stderr != "" {
			t.Fatalf("args %v code=%d stderr=%q", tc.args, code, stderr)
		}
		mu.Lock()
		last := requests[len(requests)-1]
		mu.Unlock()
		if last.Method != "POST" || last.Path != tc.path {
			t.Fatalf("args %v request = %+v", tc.args, last)
		}
		assertJSONEqual(t, last.Body, tc.want)
	}

	// Default session resolution for new commands when MOTE_SESSION is absent.
	autoGetenv := testGetenv(t.TempDir(), map[string]string{"MOTE_URL": srv.URL})
	code, _, stderr := runCLI(t, []string{"device", "appearance", "light"}, autoGetenv)
	if code != 0 || stderr != "" {
		t.Fatalf("appearance default session code=%d stderr=%q", code, stderr)
	}

	// wait idle payload + output.
	code, stdout, stderr := runCLI(t, []string{"wait", "idle", "--timeout", "5000", "--json"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, `"idle": true`) {
		t.Fatalf("wait idle code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	mu.Lock()
	lastWait := requests[len(requests)-1]
	mu.Unlock()
	assertJSONEqual(t, lastWait.Body, map[string]any{"idle": true, "timeoutMs": float64(5000)})

	// Semantic exit codes.
	code, _, stderr = runCLI(t, []string{"tap", "Missing"}, getenv)
	if code != 2 || !strings.Contains(stderr, "Closest elements") {
		t.Fatalf("selector miss exit code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, []string{"wait", "text", "Never"}, getenv)
	if code != 3 {
		t.Fatalf("timeout exit code=%d stderr=%q", code, stderr)
	}
	unreachableEnv := testGetenv(t.TempDir(), map[string]string{"MOTE_URL": "http://127.0.0.1:1", "MOTE_SESSION": "sess_x"})
	code, _, stderr = runCLI(t, []string{"snapshot"}, unreachableEnv)
	if code != 4 || !strings.Contains(stderr, "Cannot reach mote daemon") {
		t.Fatalf("unreachable exit code=%d stderr=%q", code, stderr)
	}
}

func TestAutoScreenshotsCLIFlag(t *testing.T) {
	daemon := newMockDaemon(t)
	getenv := testGetenv(t.TempDir(), map[string]string{"MOTE_URL": daemon.server.URL})

	code, _, stderr := runCLI(t, []string{"lease", "--platform", "ios", "--auto-screenshots", "off", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("lease auto-screenshots off code=%d stderr=%q", code, stderr)
	}
	body := lastLeaseBody(t, daemon)
	if body["autoScreenshots"] != "off" {
		t.Fatalf("lease autoScreenshots body = %#v", body)
	}
	code, _, stderr = runCLI(t, []string{"lease", "--platform", "ios", "--auto-screenshots", "bogus"}, getenv)
	if code != 1 || !strings.Contains(stderr, "--auto-screenshots must be one of") {
		t.Fatalf("invalid auto-screenshots code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, []string{"attach", "UDID-1", "--auto-screenshots", "on-action", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("attach auto-screenshots code=%d stderr=%q", code, stderr)
	}
	requests := daemon.getRequests()
	found := false
	for i := len(requests) - 1; i >= 0; i-- {
		if requests[i].Method == "POST" && requests[i].Path == "/api/sessions" {
			bodyMap, _ := requests[i].Body.(map[string]any)
			if bodyMap["attach"] == true && bodyMap["autoScreenshots"] == "on-action" {
				found = true
			}
			break
		}
	}
	if !found {
		t.Fatalf("attach autoScreenshots missing: %#v", requests)
	}
}
