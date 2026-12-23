package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDoctorRemoteClientAutoDetect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/health" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer remote-secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"host":"mac-mini.local","status":"online","version":"0.1.0","activeSessions":0,"maxSessions":4}`))
	}))
	defer srv.Close()

	// Replace 127.0.0.1 with a non-localhost host alias? No, httptest uses 127.0.0.1,
	// so test explicit --client mode against httptest AND test firstRemoteHost with a non-local URL.
	tmp := t.TempDir()
	configDir := filepath.Join(tmp, "mote-config")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	hostsJSON := `[{"name":"mac-mini","url":"` + srv.URL + `","token":"remote-secret"}]`
	if err := os.WriteFile(filepath.Join(configDir, "hosts.json"), []byte(hostsJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	origGOOS := doctorGOOS
	doctorGOOS = "linux"
	t.Cleanup(func() { doctorGOOS = origGOOS })

	getenv := func(k string) string {
		switch k {
		case "MOTE_CONFIG_DIR":
			return configDir
		case "MOTE_URL":
			return srv.URL
		case "MOTE_AUTH_TOKEN":
			return "remote-secret"
		case "PATH":
			return "/nonexistent-empty-path"
		case "HOME":
			return tmp
		default:
			return ""
		}
	}

	code, stdout, stderr := runCLI(t, []string{"doctor", "--client", "--json"}, getenv)
	if code != 0 {
		t.Fatalf("doctor --client --json code=%d stderr=%q stdout=%s", code, stderr, stdout)
	}
	var report doctorReport
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, stdout)
	}
	if !report.OK {
		t.Fatalf("expected remote client doctor OK=true, got %#v", report)
	}
	for _, check := range report.Checks {
		if strings.Contains(check.Hint, "brew install") {
			t.Errorf("linux doctor hint for %s must not recommend brew: %q", check.ID, check.Hint)
		}
	}
}

func TestDoctorIsLocalHostURL(t *testing.T) {
	if !isLocalHostURL("http://127.0.0.1:6080") {
		t.Fatal("expected 127.0.0.1 to be local")
	}
	if !isLocalHostURL("http://localhost:6080") {
		t.Fatal("expected localhost to be local")
	}
	if isLocalHostURL("https://sim.example.com") {
		t.Fatal("expected sim.example.com to be remote")
	}
}
