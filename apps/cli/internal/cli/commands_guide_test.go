package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/butttons/mote/apps/cli/internal/client"
)

func TestGuideOfflineAndTopics(t *testing.T) {
	// Point MOTE_HOSTS at an unreachable port to prove zero network calls.
	getenv := testGetenv(t.TempDir(), map[string]string{"MOTE_HOSTS": "http://127.0.0.1:1"})

	// Default (no topic) renders embedded SKILL.md identically for guide and skill alias.
	code, guideOut, stderr := runCLI(t, []string{"guide"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("guide default code=%d stderr=%q", code, stderr)
	}
	if strings.TrimSpace(guideOut) == "" {
		t.Fatalf("guide default output was empty")
	}
	code, skillOut, stderr := runCLI(t, []string{"skill"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("skill alias default code=%d stderr=%q", code, stderr)
	}
	if skillOut != guideOut {
		t.Fatalf("expected `mote skill` alias output to match `mote guide`")
	}

	// All embedded reference topics render cleanly offline.
	topics, err := loadSkillTopics()
	if err != nil {
		t.Fatalf("loadSkillTopics: %v", err)
	}
	if len(topics) == 0 {
		t.Fatalf("expected embedded skill reference topics")
	}
	for _, topic := range topics {
		code, out, errOut := runCLI(t, []string{"guide", topic.name}, getenv)
		if code != 0 || errOut != "" {
			t.Fatalf("guide %s code=%d stderr=%q", topic.name, code, errOut)
		}
		if strings.TrimSpace(out) == "" {
			t.Fatalf("guide %s output was empty", topic.name)
		}
	}

	// list and --list list every embedded topic.
	for _, argv := range [][]string{{"guide", "list"}, {"guide", "--list"}, {"skill", "list"}} {
		code, out, errOut := runCLI(t, argv, getenv)
		if code != 0 || errOut != "" {
			t.Fatalf("%v code=%d stderr=%q", argv, code, errOut)
		}
		for _, topic := range topics {
			if !strings.Contains(out, topic.name) {
				t.Fatalf("%v missing topic %q in:\n%s", argv, topic.name, out)
			}
		}
	}

	// Unknown topic returns valid topics and list hint.
	code, _, stderr = runCLI(t, []string{"guide", "nonexistent"}, getenv)
	if code != 1 || !strings.Contains(stderr, "--list") {
		t.Fatalf("guide nonexistent code=%d stderr=%q", code, stderr)
	}

	// Too many topics fails cleanly.
	code, _, stderr = runCLI(t, []string{"guide", "agent-loop", "extra"}, getenv)
	if code != 1 || !strings.Contains(stderr, "at most one topic") {
		t.Fatalf("guide too many args code=%d stderr=%q", code, stderr)
	}
}

func TestLogsBoundedByDefaultAndFullOverride(t *testing.T) {
	lines := make([]string, 150)
	for i := range lines {
		lines[i] = fmt.Sprintf("log line %03d", i+1)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/sessions/sess_1/logs" {
			writeJSON(w, 200, map[string]any{"lines": lines, "updatedAt": 42})
			return
		}
		writeJSON(w, 404, map[string]any{"error": "not found"})
	}))
	defer server.Close()
	getenv := testGetenv(t.TempDir(), map[string]string{"MOTE_HOSTS": server.URL})

	// Default caps to last 100 lines with clear omission footer.
	code, stdout, stderr := runCLI(t, []string{"logs", "sess_1"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("logs default code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "... (50 lines omitted; pass --full for all)") {
		t.Fatalf("expected omission footer, got tail:\n%s", stdout[max(0, len(stdout)-200):])
	}
	if strings.Contains(stdout, "log line 001\n") || !strings.Contains(stdout, "log line 051\n") || !strings.Contains(stdout, "log line 150\n") {
		t.Fatalf("expected tail lines 051..150, got unexpected content")
	}

	// --full disables truncation.
	code, stdout, stderr = runCLI(t, []string{"logs", "sess_1", "--full"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("logs --full code=%d stderr=%q", code, stderr)
	}
	if strings.Contains(stdout, "lines omitted") || !strings.Contains(stdout, "log line 001\n") || !strings.Contains(stdout, "log line 150\n") {
		t.Fatalf("logs --full should print all 150 lines without footer")
	}

	// Explicit --lines bypasses client-side default cap.
	code, stdout, stderr = runCLI(t, []string{"logs", "sess_1", "--lines", "150"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("logs --lines 150 code=%d stderr=%q", code, stderr)
	}
	if strings.Contains(stdout, "lines omitted") || !strings.Contains(stdout, "log line 001\n") {
		t.Fatalf("logs --lines 150 should honor explicit limit")
	}

	// --json preserves all lines.
	code, stdout, stderr = runCLI(t, []string{"logs", "sess_1", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("logs --json code=%d stderr=%q", code, stderr)
	}
	var doc struct {
		Lines []string `json:"lines"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if len(doc.Lines) != 150 {
		t.Fatalf("logs --json len(lines) = %d, want 150", len(doc.Lines))
	}
}

func TestSnapshotBoundedByDefaultAndFullOverride(t *testing.T) {
	elements := make([]client.AxElement, 145)
	for i := range elements {
		elements[i] = client.AxElement{
			Ref:     fmt.Sprintf("@e%d", i+1),
			Role:    "AXStaticText",
			Label:   fmt.Sprintf("item %d", i+1),
			Enabled: true,
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/sessions/sess_1/snapshot" {
			writeJSON(w, 200, client.Snapshot{
				ForegroundApp: "com.example.app",
				Elements:      elements,
			})
			return
		}
		writeJSON(w, 404, map[string]any{"error": "not found"})
	}))
	defer server.Close()
	getenv := testGetenv(t.TempDir(), map[string]string{"MOTE_HOSTS": server.URL})

	code, stdout, stderr := runCLI(t, []string{"snapshot", "sess_1"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("snapshot default code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "... (25 elements omitted; pass --full for all)") {
		t.Fatalf("expected snapshot omission footer, got:\n%s", stdout[max(0, len(stdout)-200):])
	}

	code, stdout, stderr = runCLI(t, []string{"snapshot", "sess_1", "--full"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("snapshot --full code=%d stderr=%q", code, stderr)
	}
	if strings.Contains(stdout, "elements omitted") || !strings.Contains(stdout, "@e145") {
		t.Fatalf("snapshot --full should include all 145 elements without footer")
	}

	code, stdout, stderr = runCLI(t, []string{"snapshot", "sess_1", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("snapshot --json code=%d stderr=%q", code, stderr)
	}
	var snap client.Snapshot
	if err := json.Unmarshal([]byte(stdout), &snap); err != nil {
		t.Fatalf("invalid snapshot json: %v", err)
	}
	if len(snap.Elements) != 145 {
		t.Fatalf("snapshot --json len(elements) = %d, want 145", len(snap.Elements))
	}
}

func TestSelfTeachingErrorHints(t *testing.T) {
	getenv := testGetenv(t.TempDir(), map[string]string{"MOTE_HOSTS": "http://127.0.0.1:1"})

	// Unknown top-level command.
	code, _, stderr := runCLI(t, []string{"nope"}, getenv)
	if code != 1 || !strings.Contains(stderr, "Run: mote guide list") {
		t.Fatalf("unknown cmd code=%d stderr=%q", code, stderr)
	}

	// Missing/unknown host subcommand.
	code, _, stderr = runCLI(t, []string{"host"}, getenv)
	if code != 1 || !strings.Contains(stderr, "Run: mote guide host-and-mcp") {
		t.Fatalf("host missing subcmd code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, []string{"host", "bogus"}, getenv)
	if code != 1 || !strings.Contains(stderr, "Run: mote guide host-and-mcp") {
		t.Fatalf("host bogus code=%d stderr=%q", code, stderr)
	}

	// Missing --platform on lease.
	code, _, stderr = runCLI(t, []string{"lease"}, getenv)
	if code != 1 || !strings.Contains(stderr, "Run: mote guide agent-loop") {
		t.Fatalf("lease missing platform code=%d stderr=%q", code, stderr)
	}

	// Empty session ID on snapshot.
	code, _, stderr = runCLI(t, []string{"snapshot", ""}, getenv)
	if code != 1 || !strings.Contains(stderr, "Run: mote status") {
		t.Fatalf("snapshot empty session code=%d stderr=%q", code, stderr)
	}

	// DEVICE_AMBIGUOUS on lease suggests exact --device command.
	ambigServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/sessions" {
			writeJSON(w, 409, map[string]any{
				"error": "Multiple devices match",
				"code":  "DEVICE_AMBIGUOUS",
				"details": map[string]any{
					"candidates": []any{
						map[string]any{"name": "iPhone 17", "runtime": "26.2", "id": "ios-17-262"},
						map[string]any{"name": "iPhone 17", "runtime": "26.4", "id": "ios-17-264"},
					},
				},
			})
			return
		}
		writeJSON(w, 404, map[string]any{"error": "not found"})
	}))
	defer ambigServer.Close()
	ambigEnv := testGetenv(t.TempDir(), map[string]string{"MOTE_HOSTS": ambigServer.URL})
	code, _, stderr = runCLI(t, []string{"lease", "--platform", "ios", "--device", "iPhone 17"}, ambigEnv)
	if code != 1 || !strings.Contains(stderr, `Run: mote lease --platform ios --device "<id>"`) {
		t.Fatalf("ambiguous lease code=%d stderr=%q", code, stderr)
	}

	// client.ErrorHint covers common API error codes.
	cases := []struct {
		err  error
		want string
	}{
		{&client.APIRequestError{Code: "SELECTOR_NOT_FOUND", Message: "nope"}, "Run: mote snapshot"},
		{&client.APIRequestError{Code: "SESSION_NOT_FOUND", Message: "gone"}, "Run: mote status"},
		{&client.APIRequestError{Code: "DEVICE_AMBIGUOUS", Message: "many"}, "Run: mote guide agent-loop"},
		{&client.UnreachableError{Message: "down"}, "Run: mote doctor"},
	}
	for _, tc := range cases {
		if got := client.ErrorHint(tc.err); got != tc.want {
			t.Fatalf("ErrorHint(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestCompactPipedOutputNoANSI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/health":
			writeJSON(w, 200, map[string]any{"host": "local", "status": "online", "activeSessions": 1, "maxSessions": 4})
		case "/api/sessions":
			name := "demo"
			writeJSON(w, 200, []client.Session{{ID: "sess_1", Name: &name, Platform: "ios", Status: "running"}})
		case "/api/devices":
			writeJSON(w, 200, []client.DeviceTemplate{{Platform: "ios", Name: "iPhone 17"}})
		case "/api/sessions/sess_1/apps":
			writeJSON(w, 200, map[string]any{
				"apps": []map[string]any{
					{"id": "com.example.app", "name": "Example", "version": "1.0.0"},
				},
			})
		default:
			writeJSON(w, 404, map[string]any{"error": "not found"})
		}
	}))
	defer server.Close()
	getenv := testGetenv(t.TempDir(), map[string]string{"MOTE_HOSTS": server.URL})

	code, statusOut, stderr := runCLI(t, []string{"status"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("status code=%d stderr=%q", code, stderr)
	}
	if strings.Contains(statusOut, "\x1b[") || !strings.Contains(statusOut, "sessions[1]{id,name,platform,device,status,expires}:") {
		t.Fatalf("unexpected piped status output:\n%s", statusOut)
	}

	code, appsOut, stderr := runCLI(t, []string{"apps", "sess_1"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("apps code=%d stderr=%q", code, stderr)
	}
	if strings.Contains(appsOut, "\x1b[") || !strings.Contains(appsOut, "apps[1]{id,name,version}:") || !strings.Contains(appsOut, "com.example.app,Example,1.0.0") {
		t.Fatalf("unexpected piped apps output:\n%s", appsOut)
	}
}
