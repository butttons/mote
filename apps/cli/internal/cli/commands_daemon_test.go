package cli

import (
	"strings"
	"testing"
)

func lastRecordedBody(t *testing.T, daemon *mockDaemon) map[string]any {
	t.Helper()
	requests := daemon.getRequests()
	if len(requests) == 0 {
		t.Fatal("no requests recorded")
	}
	body := bodyObject(requests[len(requests)-1].Body)
	return body
}

func TestAttachCLIAndDetachAlias(t *testing.T) {
	daemon := newMockDaemon(t)
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": daemon.server.URL})

	code, stdout, stderr := runCLI(t, []string{"attach", "UDID-1", "--platform", "ios"}, getenv)
	if code != 0 {
		t.Fatalf("attach code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "Session ID: sess_lease") {
		t.Fatalf("attach stdout=%q", stdout)
	}
	requests := daemon.getRequests()
	last := requests[len(requests)-1]
	if last.Method != "POST" || last.Path != "/api/sessions" {
		t.Fatalf("attach request = %+v", last)
	}
	body := bodyObject(last.Body)
	if body["attach"] != true || body["record"] != false || body["deviceId"] != "UDID-1" || body["platform"] != "ios" {
		t.Fatalf("attach body = %#v", body)
	}
	if _, exists := body["idleTimeoutSec"]; exists {
		t.Fatalf("unexpected idleTimeoutSec in attach body: %#v", body)
	}

	// --record forces recording on.
	code, _, stderr = runCLI(t, []string{"attach", "UDID-1", "--record", "-q"}, getenv)
	if code != 0 {
		t.Fatalf("attach --record code=%d stderr=%q", code, stderr)
	}
	body = lastRecordedBody(t, daemon)
	if body["record"] != true || body["attach"] != true {
		t.Fatalf("attach --record body = %#v", body)
	}

	// --no-record explicitly disables recording; quiet prints only the id.
	code, stdout, stderr = runCLI(t, []string{"attach", "--no-record", "-q"}, getenv)
	if code != 0 || strings.TrimSpace(stdout) != "sess_lease" {
		t.Fatalf("attach --no-record -q code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	body = lastRecordedBody(t, daemon)
	if body["record"] != false || body["attach"] != true {
		t.Fatalf("attach --no-record body = %#v", body)
	}
	if _, exists := body["deviceId"]; exists {
		t.Fatalf("omitted deviceId should not be sent: %#v", body)
	}

	// Invalid flags.
	code, _, stderr = runCLI(t, []string{"attach", "--platform", "windows"}, getenv)
	if code != 1 || !strings.Contains(stderr, "--platform must be ios or android") {
		t.Fatalf("bad platform code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, []string{"attach", "--record", "--no-record"}, getenv)
	if code != 1 || !strings.Contains(stderr, "--record and --no-record") {
		t.Fatalf("conflicting record flags code=%d stderr=%q", code, stderr)
	}

	// detach is an alias for stop.
	code, stdout, stderr = runCLI(t, []string{"detach", "sess_1"}, getenv)
	if code != 0 {
		t.Fatalf("detach code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "Stopped session sess_1") && !strings.Contains(stdout, "status: stopped") {
		t.Fatalf("detach stdout=%q", stdout)
	}
	requests = daemon.getRequests()
	foundStop := false
	for _, req := range requests {
		if req.Method == "POST" && req.Path == "/api/sessions/sess_1/stop" {
			foundStop = true
			break
		}
	}
	if !foundStop {
		t.Fatalf("expected POST /api/sessions/sess_1/stop in requests: %+v", requests)
	}
}

func TestDaemonCLIFlagValidationAndUsage(t *testing.T) {
	daemon := newMockDaemon(t)
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": daemon.server.URL})
	code, stdout, _ := runCLI(t, []string{"--help"}, getenv)
	if code != 0 || !strings.Contains(stdout, "mote daemon|up") || !strings.Contains(stdout, "mote attach [deviceId]") ||
		!strings.Contains(stdout, "mote device lock [sessionId]") || !strings.Contains(stdout, "mote device unlock [sessionId]") {
		t.Fatalf("help code=%d stdout=%q", code, stdout)
	}
	code, _, stderr := runCLI(t, []string{"daemon", "--port", "99999"}, getenv)
	if code != 1 || !strings.Contains(stderr, "--port must be an integer between 0 and 65535") {
		t.Fatalf("daemon invalid port code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, []string{"up", "--host="}, getenv)
	if code != 1 || !strings.Contains(stderr, "--host must be a non-empty") {
		t.Fatalf("up invalid host code=%d stderr=%q", code, stderr)
	}

	code, _, stderr = runCLI(t, []string{"device", "lock", "sess_1"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("device lock code=%d stderr=%q", code, stderr)
	}
	body := lastRecordedBody(t, daemon)
	if body["_tag"] != "button" || body["button"] != "lock" {
		t.Fatalf("lock body = %#v", body)
	}
	code, _, stderr = runCLI(t, []string{"device", "unlock", "sess_1"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("device unlock code=%d stderr=%q", code, stderr)
	}
	body = lastRecordedBody(t, daemon)
	if body["_tag"] != "button" || body["button"] != "unlock" {
		t.Fatalf("unlock body = %#v", body)
	}
	code, _, stderr = runCLI(t, []string{"device", "lock"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("device lock default session code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, []string{"device", "unlock"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("device unlock default session code=%d stderr=%q", code, stderr)
	}
}
