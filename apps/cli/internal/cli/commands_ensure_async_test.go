package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestEnsureUsesAsyncInstallAndPollsJob(t *testing.T) {
	var mu sync.Mutex
	installQueries := []string{}
	installBodies := []map[string]any{}
	pollPaths := []string{}
	snapshotCalls := 0
	openCalls := 0

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var body map[string]any
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/sessions/sess_async":
			_, _ = w.Write([]byte(`{"id":"sess_async","name":"async","platform":"ios","status":"running","installedUserApps":[]}`))
		case r.Method == "GET" && r.URL.Path == "/api/sessions/sess_async/snapshot":
			mu.Lock()
			snapshotCalls++
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true,"elements":[],"installedUserApps":[]}`))
		case r.Method == "POST" && r.URL.Path == "/api/sessions/sess_async/install":
			mu.Lock()
			installQueries = append(installQueries, r.URL.RawQuery)
			installBodies = append(installBodies, body)
			mu.Unlock()
			w.WriteHeader(202)
			_, _ = w.Write([]byte(`{"ok":true,"jobId":"job_async_1","status":"running","stage":"downloading","progressBytes":0,"totalBytes":2048}`))
		case r.Method == "GET" && r.URL.Path == "/api/sessions/sess_async/install/job_async_1":
			mu.Lock()
			pollPaths = append(pollPaths, r.URL.Path)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true,"jobId":"job_async_1","status":"done","stage":"done","progressBytes":2048,"totalBytes":2048}`))
		case r.Method == "POST" && r.URL.Path == "/api/sessions/sess_async/open":
			mu.Lock()
			openCalls++
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true,"sessionId":"sess_async","app":"com.example.app","dismissedAlerts":[]}`))
		default:
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":"not found"}`))
		}
	}))
	defer server.Close()

	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"MOTE_URL": server.URL})
	code, stdout, stderr := runCLI(t, []string{
		"ensure", "sess_async",
		"--app", "com.example.app",
		"--url", "https://builds.example.com/app.tar.gz",
		"--cwd", home,
		"--json",
	}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("ensure async code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	var output map[string]any
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("invalid ensure json: %v\n%s", err, stdout)
	}
	if output["installed"] != true || output["launched"] != true {
		t.Fatalf("ensure async output = %#v", output)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(installQueries) != 1 || !strings.Contains(installQueries[0], "async=true") {
		t.Fatalf("install query = %#v", installQueries)
	}
	if len(installBodies) != 1 || installBodies[0]["async"] != true {
		t.Fatalf("install body = %#v", installBodies)
	}
	if len(pollPaths) != 1 || pollPaths[0] != "/api/sessions/sess_async/install/job_async_1" {
		t.Fatalf("poll paths = %#v", pollPaths)
	}
	if snapshotCalls != 1 || openCalls != 1 {
		t.Fatalf("snapshotCalls=%d openCalls=%d", snapshotCalls, openCalls)
	}
}
