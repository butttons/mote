package daemon

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func newLocalReq(host, remote string, headers map[string]string) *http.Request {
	r := httptest.NewRequest("GET", "http://"+host+"/api/health", nil)
	r.Host = host
	r.RemoteAddr = remote
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	return r
}

func TestIsLocalTokenless(t *testing.T) {
	cases := []struct {
		name    string
		host    string
		remote  string
		headers map[string]string
		want    bool
	}{
		{"localhost loopback", "localhost:6080", "127.0.0.1:5000", nil, true},
		{"127.0.0.1 loopback", "127.0.0.1:6080", "127.0.0.1:5000", nil, true},
		{"ipv6 loopback", "[::1]:6080", "[::1]:5000", nil, true},
		{"same-origin Origin", "localhost:6080", "127.0.0.1:5000", map[string]string{"Origin": "http://localhost:6080"}, true},
		{"hosted viewer Origin", "localhost:6080", "127.0.0.1:5000", map[string]string{"Origin": "https://mote.now"}, true},
		{"hosted viewer Origin via tunnel Host", "sim.example.com", "127.0.0.1:5000", map[string]string{"Origin": "https://mote.now"}, false},
		{"cross-site Origin", "localhost:6080", "127.0.0.1:5000", map[string]string{"Origin": "https://evil.example"}, false},
		{"tunnel Host from loopback peer", "sim.example.com", "127.0.0.1:5000", nil, false},
		{"tunnel forwarding headers", "localhost:6080", "127.0.0.1:5000", map[string]string{"X-Forwarded-For": "203.0.113.9"}, false},
		{"cloudflare header", "localhost:6080", "127.0.0.1:5000", map[string]string{"CF-Connecting-IP": "203.0.113.9"}, false},
		{"LAN host", "192.168.1.20:6080", "192.168.1.30:5000", nil, false},
		{"localhost Host from LAN peer", "localhost:6080", "192.168.1.30:5000", nil, false},
	}
	for _, tc := range cases {
		if got := isLocalTokenless(newLocalReq(tc.host, tc.remote, tc.headers), []string{"https://mote.now"}); got != tc.want {
			t.Errorf("%s: isLocalTokenless = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestServesViewer(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost:6080": true, "127.0.0.1:6080": true, "[::1]:6080": true,
		"192.168.1.20:6080": true, "10.0.0.5": true, "172.16.4.2:6080": true, "mac-mini.local:6080": true,
		"sim.example.com": false, "8.8.8.8:6080": false, "172.32.0.1": false,
	} {
		if got := servesViewer(newLocalReq(host, "127.0.0.1:1", nil)); got != want {
			t.Errorf("servesViewer(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestViewerAndTokenlessOverHTTP(t *testing.T) {
	env := setupTestEnv(t, testServerOptions{
		authToken: "secret-token",
		configure: func(config *Config, _ *fakeRunner) { config.LocalTrust = true },
	})
	if err := os.MkdirAll(env.config.WebDistDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(env.config.WebDistDir, "index.html"), []byte("<html>mote</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	get := func(path, host string, headers map[string]string) int {
		req, _ := http.NewRequest("GET", env.server.URL+path, nil)
		req.Host = host
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if got := get("/api/health", "localhost:6080", nil); got != 200 {
		t.Errorf("localhost without token = %d, want 200", got)
	}
	if got := get("/api/health", "sim.example.com", nil); got != 401 {
		t.Errorf("tunnel host without token = %d, want 401", got)
	}
	if got := get("/api/health", "localhost:6080", map[string]string{"Origin": "https://evil.example"}); got != 401 {
		t.Errorf("cross-site without token = %d, want 401", got)
	}
	if got := get("/app/localhost/sessions", "localhost:6080", nil); got != 200 {
		t.Errorf("viewer on localhost = %d, want 200", got)
	}
	if got := get("/app/localhost/sessions", "192.168.1.20:6080", nil); got != 200 {
		t.Errorf("viewer on LAN = %d, want 200", got)
	}
	if got := get("/app", "sim.example.com", nil); got != 404 {
		t.Errorf("viewer on tunnel host = %d, want 404", got)
	}
}
