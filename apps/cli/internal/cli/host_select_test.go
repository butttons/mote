package cli

import (
	"encoding/json"
	"github.com/butttons/mote/apps/cli/internal/client"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestHostsConfig(t *testing.T, home string, hosts []map[string]any) {
	t.Helper()
	configDir := filepath.Join(home, ".config", "mote")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatalf("mkdir configDir: %v", err)
	}
	data, err := json.Marshal(hosts)
	if err != nil {
		t.Fatalf("marshal hosts: %v", err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "hosts.json"), data, 0o600); err != nil {
		t.Fatalf("write hosts.json: %v", err)
	}
}

func TestSelectHostByFlag(t *testing.T) {
	home := t.TempDir()
	configDir := filepath.Join(home, ".config", "mote")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "auth-token"), []byte("local-secret\n"), 0o600); err != nil {
		t.Fatalf("write auth-token: %v", err)
	}
	getenv := testGetenv(home, nil)

	configured := []client.Host{
		{Name: "mac-mini", URL: "https://sim.example.com", Token: "tok-mini"},
		{Name: "studio", URL: "https://studio.example.com", Token: "tok-studio"},
	}

	// Empty selector returns all hosts unchanged.
	got, err := selectHostByFlag(configured, "", getenv)
	if err != nil || len(got) != 2 {
		t.Fatalf("empty selector = (%v, %v), want 2 hosts", got, err)
	}

	// Configured name (case-insensitive) preserves configured URL + token.
	got, err = selectHostByFlag(configured, "MAC-MINI", getenv)
	if err != nil || len(got) != 1 || got[0].URL != "https://sim.example.com" || got[0].Token != "tok-mini" {
		t.Fatalf("name selector = (%v, %v)", got, err)
	}

	// Configured URL (with trailing slash) preserves configured name + token.
	got, err = selectHostByFlag(configured, "https://studio.example.com/", getenv)
	if err != nil || len(got) != 1 || got[0].Name != "studio" || got[0].Token != "tok-studio" {
		t.Fatalf("configured url selector = (%v, %v)", got, err)
	}

	// Direct loopback URL not in hosts.json uses local auth-token when env token is unset.
	got, err = selectHostByFlag(configured, "http://127.0.0.1:6080/", getenv)
	if err != nil || len(got) != 1 || got[0].URL != "http://127.0.0.1:6080" || got[0].Token != "local-secret" {
		t.Fatalf("direct loopback selector = (%v, %v)", got, err)
	}

	// Direct remote URL does not leak local auth-token, but honors MOTE_AUTH_TOKEN.
	got, err = selectHostByFlag(configured, "https://other.example.com", getenv)
	if err != nil || len(got) != 1 || got[0].URL != "https://other.example.com" || got[0].Token != "" {
		t.Fatalf("direct remote selector without env token = (%v, %v)", got, err)
	}
	got, err = selectHostByFlag(configured, "https://other.example.com", testGetenv(home, map[string]string{
		"MOTE_AUTH_TOKEN": "env-tok",
	}))
	if err != nil || len(got) != 1 || got[0].Token != "env-tok" {
		t.Fatalf("direct remote selector with env token = (%v, %v)", got, err)
	}

	// Invalid scheme or unknown name returns an error.
	if _, err := selectHostByFlag(configured, "ftp://127.0.0.1:6080", getenv); err == nil {
		t.Fatal("expected error for invalid URL scheme")
	}
	if _, err := selectHostByFlag(configured, "missing", getenv); err == nil || !strings.Contains(err.Error(), "unknown host") {
		t.Fatalf("expected unknown host error, got %v", err)
	}
}

func TestStatusHostFlag(t *testing.T) {
	remote := newMockDaemon(t)
	remote.setHealth(map[string]any{"host": "mac-mini.local", "status": "online", "version": "0.1.0", "activeSessions": 0, "maxSessions": 4})
	local := newMockDaemon(t)
	local.setHealth(map[string]any{"host": "mbp.local", "status": "online", "version": "0.1.0", "activeSessions": 1, "maxSessions": 4})

	home := t.TempDir()
	writeTestHostsConfig(t, home, []map[string]any{
		{"name": "mac-mini", "url": remote.server.URL, "token": "tok-remote"},
	})
	getenv := testGetenv(home, nil)

	// Target configured host by name.
	code, stdout, stderr := runCLI(t, []string{"status", "--host", "mac-mini", "--json"}, getenv)
	if code != 0 {
		t.Fatalf("status --host mac-mini code=%d stderr=%q", code, stderr)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("invalid status json: %v (%q)", err, stdout)
	}
	healthObj, _ := payload["health"].(map[string]any)
	if healthObj["host"] != "mac-mini.local" {
		t.Fatalf("expected mac-mini.local, got %#v", healthObj)
	}
	if len(local.getRequests()) != 0 {
		t.Fatalf("expected no requests to local daemon, got %d", len(local.getRequests()))
	}

	// Target unconfigured host by direct URL (overrides hosts.json).
	beforeRemote := len(remote.getRequests())
	code, stdout, stderr = runCLI(t, []string{"status", "--host", local.server.URL, "--json"}, getenv)
	if code != 0 {
		t.Fatalf("status --host <url> code=%d stderr=%q", code, stderr)
	}
	payload = nil
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("invalid status json: %v (%q)", err, stdout)
	}
	healthObj, _ = payload["health"].(map[string]any)
	if healthObj["host"] != "mbp.local" {
		t.Fatalf("expected mbp.local, got %#v", healthObj)
	}
	if len(remote.getRequests()) != beforeRemote {
		t.Fatalf("expected direct URL status not to hit configured remote host")
	}

	// Unknown host name and empty --host fail cleanly.
	code, _, stderr = runCLI(t, []string{"status", "--host", "nope"}, getenv)
	if code != 1 || !strings.Contains(stderr, "unknown host") {
		t.Fatalf("status --host nope code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, []string{"status", "--host="}, getenv)
	if code != 1 || !strings.Contains(stderr, "--host must be a non-empty") {
		t.Fatalf("status --host= code=%d stderr=%q", code, stderr)
	}
}

func TestAttachHostFlag(t *testing.T) {
	remote := newMockDaemon(t)
	local := newMockDaemon(t)

	home := t.TempDir()
	writeTestHostsConfig(t, home, []map[string]any{
		{"name": "mac-mini", "url": remote.server.URL, "token": "tok-remote"},
	})
	getenv := testGetenv(home, nil)

	// Target configured host by name.
	code, stdout, stderr := runCLI(t, []string{"attach", "UDID-REMOTE", "--host", "mac-mini", "-q"}, getenv)
	if code != 0 || strings.TrimSpace(stdout) != "sess_lease" {
		t.Fatalf("attach --host mac-mini code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	remoteReqs := remote.getRequests()
	if len(remoteReqs) != 1 || remoteReqs[0].Auth != "Bearer tok-remote" {
		t.Fatalf("remote attach requests = %+v", remoteReqs)
	}
	if len(local.getRequests()) != 0 {
		t.Fatalf("expected no requests to local daemon, got %d", len(local.getRequests()))
	}

	// Target unconfigured host by direct URL (overrides hosts.json).
	code, stdout, stderr = runCLI(t, []string{"attach", "UDID-LOCAL", "--host", local.server.URL, "-q"}, getenv)
	if code != 0 || strings.TrimSpace(stdout) != "sess_lease" {
		t.Fatalf("attach --host <url> code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	localReqs := local.getRequests()
	if len(localReqs) != 1 || localReqs[0].Method != "POST" || localReqs[0].Path != "/api/sessions" {
		t.Fatalf("local attach requests = %+v", localReqs)
	}
	body := bodyObject(localReqs[0].Body)
	if body["attach"] != true || body["deviceId"] != "UDID-LOCAL" {
		t.Fatalf("local attach body = %#v", body)
	}
	if len(remote.getRequests()) != 1 {
		t.Fatalf("expected direct URL attach not to hit configured remote host")
	}

	// Unknown host name and empty --host fail cleanly.
	code, _, stderr = runCLI(t, []string{"attach", "UDID-X", "--host", "nope"}, getenv)
	if code != 1 || !strings.Contains(stderr, "unknown host") {
		t.Fatalf("attach --host nope code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, []string{"attach", "UDID-X", "--host="}, getenv)
	if code != 1 || !strings.Contains(stderr, "--host must be a non-empty") {
		t.Fatalf("attach --host= code=%d stderr=%q", code, stderr)
	}
}
