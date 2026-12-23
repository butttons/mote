package cli

import (
	"encoding/json"
	"github.com/butttons/mote/apps/cli/internal/client"
	"strings"
	"testing"
)

func lastLeaseBody(t *testing.T, daemon *mockDaemon) map[string]any {
	t.Helper()
	requests := daemon.getRequests()
	for i := len(requests) - 1; i >= 0; i-- {
		if requests[i].Method == "POST" && requests[i].Path == "/api/sessions" {
			body, _ := requests[i].Body.(map[string]any)
			return body
		}
	}
	t.Fatal("lease did not POST /api/sessions")
	return nil
}

func TestLeaseAutoDismissDefaults(t *testing.T) {
	daemon := newMockDaemon(t)
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": daemon.server.URL})

	code, _, stderr := runCLI(t, []string{"lease", "--platform", "ios", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("default lease code=%d stderr=%q", code, stderr)
	}
	if got := lastLeaseBody(t, daemon)["autoDismissAlerts"]; got != true {
		t.Fatalf("default autoDismissAlerts = %v; want true", got)
	}

	code, _, stderr = runCLI(t, []string{"lease", "--platform", "ios", "--no-auto-dismiss-alerts", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("no-auto-dismiss lease code=%d stderr=%q", code, stderr)
	}
	if got := lastLeaseBody(t, daemon)["autoDismissAlerts"]; got != false {
		t.Fatalf("--no-auto-dismiss-alerts body = %v; want false", got)
	}

	code, _, stderr = runCLI(t, []string{"lease", "--platform", "ios", "--auto-dismiss-alerts", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("auto-dismiss lease code=%d stderr=%q", code, stderr)
	}
	if got := lastLeaseBody(t, daemon)["autoDismissAlerts"]; got != true {
		t.Fatalf("--auto-dismiss-alerts body = %v; want true", got)
	}

	code, _, stderr = runCLI(t, []string{"lease", "--platform", "ios", "--auto-dismiss-alerts", "--no-auto-dismiss-alerts"}, getenv)
	if code != 1 || !strings.Contains(stderr, "cannot be used together") {
		t.Fatalf("conflict code=%d stderr=%q", code, stderr)
	}
}

func TestLeaseAgentAutoDetection(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"mote-agent", map[string]string{"MOTE_AGENT": "CustomAgent", "PASEO_AGENT": "Paseo", "CLAUDECODE": "1"}, "CustomAgent"},
		{"paseo-agent", map[string]string{"PASEO_AGENT": "PaseoAgent", "CLAUDECODE": "1"}, "PaseoAgent"},
		{"claudecode", map[string]string{"CLAUDECODE": "1"}, "Claude"},
		{"claude-code", map[string]string{"CLAUDE_CODE": "true"}, "Claude"},
		{"codex-sandbox", map[string]string{"CODEX_SANDBOX": "1"}, "Codex"},
		{"codex", map[string]string{"CODEX": "1"}, "Codex"},
		{"opencode", map[string]string{"OPENCODE": "1"}, "OpenCode"},
		{"cursor", map[string]string{"CURSOR_AGENT": "1"}, "Cursor"},
		{"none", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			daemon := newMockDaemon(t)
			env := map[string]string{"MOTE_URL": daemon.server.URL}
			for key, value := range tc.env {
				env[key] = value
			}
			home := t.TempDir()
			code, _, stderr := runCLI(t, []string{"lease", "--platform", "ios", "--json"}, testGetenv(home, env))
			if code != 0 || stderr != "" {
				t.Fatalf("lease code=%d stderr=%q", code, stderr)
			}
			body := lastLeaseBody(t, daemon)
			if tc.want == "" {
				if _, exists := body["agent"]; exists {
					t.Fatalf("expected no agent, got %v", body["agent"])
				}
				return
			}
			if body["agent"] != tc.want {
				t.Fatalf("agent = %v; want %q", body["agent"], tc.want)
			}
		})
	}

	// Explicit --agent always wins over environment detection.
	daemon := newMockDaemon(t)
	home := t.TempDir()
	env := map[string]string{"MOTE_URL": daemon.server.URL, "MOTE_AGENT": "FromEnv"}
	code, _, stderr := runCLI(t, []string{"lease", "--platform", "ios", "--agent", "Explicit", "--json"}, testGetenv(home, env))
	if code != 0 || stderr != "" {
		t.Fatalf("explicit lease code=%d stderr=%q", code, stderr)
	}
	if got := lastLeaseBody(t, daemon)["agent"]; got != "Explicit" {
		t.Fatalf("explicit agent = %v; want Explicit", got)
	}
}

func TestLeaseQuietAndLsAlias(t *testing.T) {
	daemon := newMockDaemon(t)
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": daemon.server.URL})

	for _, args := range [][]string{
		{"lease", "--platform", "ios", "-q"},
		{"lease", "--platform", "ios", "--quiet"},
		{"lease", "--platform", "ios", "--quiet", "--json"},
	} {
		code, stdout, stderr := runCLI(t, args, getenv)
		if code != 0 || stderr != "" || stdout != "sess_lease\n" {
			t.Fatalf("args %v code=%d stdout=%q stderr=%q", args, code, stdout, stderr)
		}
	}

	code, stdout, stderr := runCLI(t, []string{"ls", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("ls --json code=%d stderr=%q", code, stderr)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(stdout), &decoded); err != nil {
		t.Fatalf("invalid ls json: %v\n%s", err, stdout)
	}
	if decoded["health"] == nil || decoded["sessions"] == nil {
		t.Fatalf("ls json = %#v", decoded)
	}
}

func TestOutputFormatFlag(t *testing.T) {
	daemon := newMockDaemon(t)
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": daemon.server.URL})

	code, stdout, stderr := runCLI(t, []string{"snapshot", "sess_1", "--format", "json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("snapshot --format json code=%d stderr=%q", code, stderr)
	}
	var snap map[string]any
	if err := json.Unmarshal([]byte(stdout), &snap); err != nil {
		t.Fatalf("invalid snapshot --format json: %v\n%s", err, stdout)
	}

	code, stdout, stderr = runCLI(t, []string{"snapshot", "sess_1", "--format=human"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "Foreground app: com.apple.Preferences") {
		t.Fatalf("snapshot --format=human code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	code, stdout, stderr = runCLI(t, []string{"snapshot", "sess_1", "--format", "toon"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "@e2 [button] \"Wi-Fi\" value=\"On\" (20, 120)") {
		t.Fatalf("snapshot --format toon code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	code, _, stderr = runCLI(t, []string{"snapshot", "sess_1", "--format", "xml"}, getenv)
	if code != 1 || !strings.Contains(stderr, "--format must be one of") {
		t.Fatalf("invalid format code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, []string{"snapshot", "sess_1", "--format"}, getenv)
	if code != 1 || !strings.Contains(stderr, "--format must be one of") {
		t.Fatalf("missing format code=%d stderr=%q", code, stderr)
	}

	code, stdout, stderr = runCLI(t, []string{"status", "--format", "json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("status --format json code=%d stderr=%q", code, stderr)
	}
	if err := json.Unmarshal([]byte(stdout), &map[string]any{}); err != nil {
		t.Fatalf("invalid status --format json: %v\n%s", err, stdout)
	}

	code, stdout, stderr = runCLI(t, []string{"activity", "sess_1"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "activity[2]{time,actor,kind,detail,status}:") || !strings.Contains(stdout, "08:02:12,agent,tap") {
		t.Fatalf("activity toon code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	code, stdout, stderr = runCLI(t, []string{"find", "sess_1", "label=Wi-Fi"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "exists: true") || !strings.Contains(stdout, "@e2 [button] \"Wi-Fi\" value=\"On\" (20, 120)") {
		t.Fatalf("find toon code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, []string{"find", "sess_1", "Wi-Fi", "exists"}, getenv)
	if code != 0 || stderr != "" || stdout != "exists: true\n" {
		t.Fatalf("find exists toon code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	code, stdout, stderr = runCLI(t, []string{"tap", "sess_1", "@e2", "--format", "json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("tap --format json code=%d stderr=%q", code, stderr)
	}
	if err := json.Unmarshal([]byte(stdout), &map[string]any{}); err != nil {
		t.Fatalf("invalid tap json: %v\n%s", err, stdout)
	}
	code, stdout, stderr = runCLI(t, []string{"tap", "sess_1", "@e2", "--human"}, getenv)
	if code != 0 || stderr != "" || stdout != "Tapped @e2 on session sess_1.\n" {
		t.Fatalf("tap --human code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestBatchSnapshotOnErrorFlagAndOutput(t *testing.T) {
	daemon := newMockDaemon(t)
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": daemon.server.URL})

	failureActions := `[{"type":"tap","ref":"@e99"}]`

	code, stdout, stderr := runCLI(t, []string{"batch", "sess_1", failureActions}, getenv)
	if code != 1 || stderr != "" {
		t.Fatalf("batch failure code=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{"ok: false", "stoppedAt: 0", "errorSnapshot: 1 element", `@e9 [statictext] "Error banner" (12, 34)`} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("batch failure toon missing %q:\n%s", want, stdout)
		}
	}
	lastBatchBody := func() map[string]any {
		requests := daemon.getRequests()
		for i := len(requests) - 1; i >= 0; i-- {
			if requests[i].Method == "POST" && requests[i].Path == "/api/sessions/sess_1/batch" {
				body, _ := requests[i].Body.(map[string]any)
				return body
			}
		}
		t.Fatal("batch did not POST /api/sessions/sess_1/batch")
		return nil
	}
	body := lastBatchBody()
	if _, exists := body["snapshotOnError"]; exists {
		t.Fatalf("default batch body should omit snapshotOnError: %#v", body)
	}

	code, stdout, stderr = runCLI(t, []string{"batch", "sess_1", failureActions, "--no-snapshot-on-error"}, getenv)
	if code != 1 || stderr != "" {
		t.Fatalf("batch no-snapshot code=%d stderr=%q", code, stderr)
	}
	if strings.Contains(stdout, "errorSnapshot") {
		t.Fatalf("--no-snapshot-on-error should not render errorSnapshot:\n%s", stdout)
	}
	body = lastBatchBody()
	if value, ok := body["snapshotOnError"]; !ok || value != false {
		t.Fatalf("--no-snapshot-on-error body = %#v; want snapshotOnError=false", body)
	}

	code, stdout, stderr = runCLI(t, []string{"batch", "sess_1", failureActions, "--json"}, getenv)
	if code != 1 || stderr != "" {
		t.Fatalf("batch failure json code=%d stderr=%q", code, stderr)
	}
	var parsed client.BatchResponse
	if err := json.Unmarshal([]byte(stdout), &parsed); err != nil {
		t.Fatalf("invalid batch failure json: %v\n%s", err, stdout)
	}
	if parsed.ErrorSnapshot == nil || len(parsed.ErrorSnapshot.Elements) != 1 || parsed.ErrorSnapshot.Summary != "1 element" {
		t.Fatalf("batch errorSnapshot = %#v", parsed.ErrorSnapshot)
	}

	code, stdout, stderr = runCLI(t, []string{"batch", "sess_1", failureActions, "--human"}, getenv)
	if code != 1 || stderr != "" || !strings.Contains(stdout, "Error snapshot: 1 element") || !strings.Contains(stdout, "@e9") {
		t.Fatalf("batch failure human code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestRecordingsCommand(t *testing.T) {
	daemon := newMockDaemon(t)
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": daemon.server.URL})

	code, stdout, stderr := runCLI(t, []string{"recordings"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("recordings code=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{
		"recordings[1]{id,name,platform,device,durationSec,recordedAt,hasVideo,markerCount}:",
		"sess_rec,demo-recording,ios,iPhone 17 Pro,12.5,2026-12-18T08:00:00.000Z,true,3",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("recordings toon missing %q:\n%s", want, stdout)
		}
	}

	code, stdout, stderr = runCLI(t, []string{"recordings", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("recordings --json code=%d stderr=%q", code, stderr)
	}
	var parsed client.RecordingsResponse
	if err := json.Unmarshal([]byte(stdout), &parsed); err != nil {
		t.Fatalf("invalid recordings json: %v\n%s", err, stdout)
	}
	if len(parsed.Recordings) != 1 || parsed.Recordings[0].ID != "sess_rec" {
		t.Fatalf("recordings json = %#v", parsed.Recordings)
	}

	code, stdout, stderr = runCLI(t, []string{"recordings", "--human"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "sess_rec") {
		t.Fatalf("recordings human code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}
