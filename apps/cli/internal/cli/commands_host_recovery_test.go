package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestHostRecoverAndRestartCLI(t *testing.T) {
	var gotRecoverBody map[string]any
	var gotRestart bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/host/recover":
			_ = json.NewDecoder(r.Body).Decode(&gotRecoverBody)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"stoppedSessions":1,"reapedClones":2,"reapedQemuProcesses":3,"freedCacheBytes":300,"simServiceReset":false}`))
		case "/api/host/restart":
			gotRestart = true
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"restarting":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	getenv := func(key string) string {
		if key == "MOTE_HOSTS" {
			return srv.URL
		}
		if key == "MOTE_AUTH_TOKEN" {
			return "test-token"
		}
		return ""
	}

	var out, errBuf bytes.Buffer
	code := runHostRecover(parseArgs([]string{"--force", "--json"}), getenv, &out, &errBuf)
	if code != 0 {
		t.Fatalf("recover failed (%d): %s", code, errBuf.String())
	}
	if gotRecoverBody["force"] != true {
		t.Fatalf("expected force=true in request body, got %+v", gotRecoverBody)
	}
	if !strings.Contains(out.String(), `"reapedClones":2`) {
		t.Fatalf("unexpected recover output: %s", out.String())
	}
	if !strings.Contains(out.String(), `"reapedQemuProcesses":3`) {
		t.Fatalf("expected reapedQemuProcesses in recover JSON output: %s", out.String())
	}

	out.Reset()
	errBuf.Reset()
	code = runHostRecover(parseArgs([]string{"--force"}), getenv, &out, &errBuf)
	if code != 0 {
		t.Fatalf("recover text failed (%d): %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "reapedQemu=3") {
		t.Fatalf("expected reapedQemu=3 in recover text output: %s", out.String())
	}

	out.Reset()
	errBuf.Reset()
	code = runHostRestart(parseArgs([]string{"--json"}), getenv, &out, &errBuf)
	if code != 0 {
		t.Fatalf("restart failed (%d): %s", code, errBuf.String())
	}
	if !gotRestart {
		t.Fatal("expected /api/host/restart to be called")
	}
}

func TestInstallLaunchAgentHasKeepAliveAndThrottleInterval(t *testing.T) {
	dir := t.TempDir()
	getenv := func(key string) string {
		if key == "HOME" {
			return dir
		}
		return ""
	}
	plistPath, _, _, err := installLaunchAgent(dir, 6080, getenv)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)
	if !strings.Contains(content, "<key>KeepAlive</key>\n  <true/>") {
		t.Fatalf("expected KeepAlive=true in plist:\n%s", content)
	}
	if !strings.Contains(content, "<key>ThrottleInterval</key>\n  <integer>5</integer>") {
		t.Fatalf("expected ThrottleInterval=5 in plist:\n%s", content)
	}
}
