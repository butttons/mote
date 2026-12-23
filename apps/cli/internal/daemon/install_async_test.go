package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func createAndroidTestSession(t *testing.T, env *testServerEnv) string {
	t.Helper()
	status, created := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "android", "templateId": "Pixel_8_API_36", "name": "async-install-test", "record": false,
	})
	if status != 201 {
		t.Fatalf("create android session = %d %#v", status, created)
	}
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("created session missing id: %#v", created)
	}
	return id
}

func waitForInstallJob(t *testing.T, env *testServerEnv, sessionID, jobID string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last map[string]any
	for time.Now().Before(deadline) {
		status, job := env.requestJSON("GET", "/api/sessions/"+sessionID+"/install/"+jobID, nil)
		if status != 200 {
			t.Fatalf("poll job = %d %#v", status, job)
		}
		last = job
		state, _ := job["status"].(string)
		if state == "done" || state == "error" {
			return job
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("install job %s did not finish: %#v", jobID, last)
	return nil
}

func TestInstallAsyncJobLifecycle(t *testing.T) {
	artifact := bytes.Repeat([]byte("apk-payload-"), 16*1024)
	artifactServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/app.apk" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.android.package-archive")
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(artifact)))
		// Write in chunks so progress events are observed while the download runs.
		for offset := 0; offset < len(artifact); offset += 32 * 1024 {
			end := offset + 32*1024
			if end > len(artifact) {
				end = len(artifact)
			}
			_, _ = w.Write(artifact[offset:end])
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			time.Sleep(time.Millisecond)
		}
	}))
	defer artifactServer.Close()
	artifactURL := artifactServer.URL + "/app.apk"

	env := setupTestEnv(t)
	sessionID := createAndroidTestSession(t, env)

	status, started := env.requestJSON("POST", "/api/sessions/"+sessionID+"/install?async=true", map[string]any{
		"url":              artifactURL,
		"launch":           false,
		"grantPermissions": false,
	})
	if status != 202 {
		t.Fatalf("async install start = %d %#v", status, started)
	}
	if started["ok"] != true || started["status"] != "running" || started["stage"] != "downloading" {
		t.Fatalf("initial async install status = %#v", started)
	}
	jobID, _ := started["jobId"].(string)
	if jobID == "" {
		t.Fatalf("initial async install missing jobId: %#v", started)
	}

	done := waitForInstallJob(t, env, sessionID, jobID)
	if done["status"] != "done" || done["stage"] != "done" {
		t.Fatalf("async install result = %#v", done)
	}
	if done["progressBytes"].(float64) <= 0 || done["totalBytes"].(float64) <= 0 {
		t.Fatalf("async install progress missing: %#v", done)
	}
	if done["progressBytes"].(float64) != done["totalBytes"].(float64) {
		t.Fatalf("async install did not finish at totalBytes: %#v", done)
	}

	// JSON body async:true is also accepted.
	status, startedBody := env.requestJSON("POST", "/api/sessions/"+sessionID+"/install", map[string]any{
		"url":              artifactURL,
		"async":            true,
		"launch":           false,
		"grantPermissions": false,
	})
	if status != 202 {
		t.Fatalf("async install body start = %d %#v", status, startedBody)
	}
	bodyJobID, _ := startedBody["jobId"].(string)
	if bodyJobID == "" || bodyJobID == jobID {
		t.Fatalf("async install body jobId = %#v", startedBody)
	}
	if bodyDone := waitForInstallJob(t, env, sessionID, bodyJobID); bodyDone["status"] != "done" {
		t.Fatalf("async install body result = %#v", bodyDone)
	}

	// Unknown job id returns 404.
	status, missing := env.requestJSON("GET", "/api/sessions/"+sessionID+"/install/job_missing", nil)
	if status != 404 || missing["code"] != "INSTALL_JOB_NOT_FOUND" {
		t.Fatalf("missing install job = %d %#v", status, missing)
	}

	// Sync POST stays backwards compatible.
	status, syncResult := env.requestJSON("POST", "/api/sessions/"+sessionID+"/install", map[string]any{
		"url":              artifactURL,
		"launch":           false,
		"grantPermissions": false,
	})
	if status != 200 || syncResult["ok"] != true {
		t.Fatalf("sync install = %d %#v", status, syncResult)
	}

	// Async failures surface through job status error/stage error.
	status, failing := env.requestJSON("POST", "/api/sessions/"+sessionID+"/install?async=true", map[string]any{
		"url":              artifactServer.URL + "/missing.apk",
		"grantPermissions": false,
	})
	if status != 202 {
		t.Fatalf("failing async install start = %d %#v", status, failing)
	}
	failingJobID, _ := failing["jobId"].(string)
	failed := waitForInstallJob(t, env, sessionID, failingJobID)
	if failed["status"] != "error" || failed["stage"] != "error" {
		t.Fatalf("failed install job = %#v", failed)
	}
	if message, _ := failed["error"].(string); !strings.Contains(message, "download") {
		t.Fatalf("failed install job error = %#v", failed)
	}
}

func TestInstallAsyncBinaryUpload(t *testing.T) {
	env := setupTestEnv(t)
	sessionID := createAndroidTestSession(t, env)

	body := bytes.Repeat([]byte("apk-binary-"), 4096)
	req, err := http.NewRequest("POST", env.server.URL+"/api/sessions/"+sessionID+"/install?async=true&filename=upload.apk", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Filename", "upload.apk")
	if env.authToken != "" {
		req.Header.Set("Authorization", "Bearer "+env.authToken)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 202 {
		t.Fatalf("binary async upload = %d %s", resp.StatusCode, raw)
	}
	var started map[string]any
	if err := json.Unmarshal(raw, &started); err != nil {
		t.Fatalf("decode binary async start: %v %s", err, raw)
	}
	jobID, _ := started["jobId"].(string)
	if jobID == "" {
		t.Fatalf("binary async start missing jobId: %#v", started)
	}
	done := waitForInstallJob(t, env, sessionID, jobID)
	if done["status"] != "done" || done["stage"] != "done" {
		t.Fatalf("binary async result = %#v", done)
	}
}
