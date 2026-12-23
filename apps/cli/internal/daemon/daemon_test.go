package daemon

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHealthAuthAndConfigPersistence(t *testing.T) {
	env := setupTestEnv(t, testServerOptions{authToken: "secret-token"})

	// Unauthorized HTTP and WS paths.
	status, body := env.requestJSONWithAuth("GET", "/api/health", nil, "")
	if status != 401 || body["code"] != "UNAUTHORIZED" || body["error"] != "A valid bearer token is required." {
		t.Fatalf("unauthorized health = %d %#v", status, body)
	}
	status, _ = env.requestJSONWithAuth("GET", "/api/health?token=wrong", nil, "")
	if status != 401 {
		t.Fatalf("wrong query token status = %d", status)
	}
	// OPTIONS is always allowed and includes CORS headers.
	req, _ := http.NewRequest("OPTIONS", env.server.URL+"/api/sessions", nil)
	req.Header.Set("Origin", "https://mote.example.com")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 204 || resp.Header.Get("Access-Control-Allow-Origin") != "*" ||
		resp.Header.Get("Access-Control-Allow-Methods") != "GET, POST, PUT, PATCH, DELETE, OPTIONS" ||
		resp.Header.Get("Access-Control-Allow-Headers") != "Authorization, Content-Type, X-Filename" {
		t.Fatalf("OPTIONS = %d headers=%v", resp.StatusCode, resp.Header)
	}

	// Authorization via Bearer header and ?token=.
	status, health := env.requestJSONWithAuth("GET", "/api/health", nil, "secret-token")
	if status != 200 {
		t.Fatalf("health status = %d body=%#v", status, health)
	}
	if health["host"] != "test-host" || health["status"] != "online" || health["apiVersion"].(float64) != 1 {
		t.Fatalf("health = %#v", health)
	}
	caps := health["capabilities"].(map[string]any)
	for _, key := range []string{"videoWs", "wsInput", "logs", "logsWs", "install", "config", "renameSession", "recordings", "snapshot", "wsRpc"} {
		if caps[key] != true {
			t.Fatalf("capability %s = %#v", key, caps[key])
		}
	}
	if health["activeSessions"].(float64) != 0 || health["maxSessions"].(float64) != 4 {
		t.Fatalf("health counters = %#v", health)
	}
	status, _ = env.requestWithAuth("GET", "/api/health?token=secret-token", nil, "")
	if status != 200 {
		t.Fatalf("query-token health status = %d", status)
	}

	// Config defaults and patch validation.
	status, cfg := env.requestJSON("GET", "/api/config", nil)
	if status != 200 {
		t.Fatalf("config GET = %d", status)
	}
	if cfg["recordByDefault"] != false || cfg["recordingResolution"] != "720p" ||
		cfg["recordingFps"].(float64) != 30 || cfg["warmPoolSize"].(float64) != 0 ||
		cfg["maxSessions"].(float64) != 4 || cfg["recordingRetentionDays"].(float64) != 7 {
		t.Fatalf("config defaults = %#v", cfg)
	}
	for _, invalidBody := range []map[string]any{
		{"recordByDefault": "yes"},
		{"maxSessions": "lots"},
		{"recordingResolution": "4k"},
		{"recordingResolution": 720},
		{"recordingFps": 25},
		{"recordingFps": "30"},
		{"warmPoolSize": 3},
		{"warmPoolSize": -1},
		{"warmPoolSize": 1.5},
		{"pinnedDevices": "iPhone 17 Pro"},
		{"deviceLabels": map[string]any{"Pixel_8_API_36": 8}},
	} {
		status, body := env.requestJSON("PATCH", "/api/config", invalidBody)
		if status != 400 || body["code"] != "INVALID_CONFIG" {
			t.Fatalf("invalid config %#v = %d %#v", invalidBody, status, body)
		}
	}
	status, patched := env.requestJSON("PATCH", "/api/config", map[string]any{
		"recordByDefault":        true,
		"recordingResolution":    "1080p",
		"recordingFps":           24,
		"warmPoolSize":           2,
		"maxSessions":            99,
		"defaultIdleTimeoutSec":  900,
		"pinnedDevices":          []string{"iPhone 17 Pro", " iPhone 17 Pro ", "Pixel_8_API_36"},
		"deviceLabels":           map[string]any{"Pixel_8_API_36": " Pixel 8 ", " iPhone 17 Pro ": "Primary", "": "ignored"},
		"recordingRetentionDays": 14,
	})
	if status != 200 {
		t.Fatalf("config PATCH = %d %#v", status, patched)
	}
	if patched["maxSessions"].(float64) != 16 || patched["recordByDefault"] != true ||
		patched["recordingResolution"] != "1080p" || patched["recordingFps"].(float64) != 24 ||
		patched["warmPoolSize"].(float64) != 2 || patched["defaultIdleTimeoutSec"].(float64) != 900 ||
		patched["recordingRetentionDays"].(float64) != 14 {
		t.Fatalf("patched config = %#v", patched)
	}
	pinned := patched["pinnedDevices"].([]any)
	if len(pinned) != 2 || pinned[0] != "iPhone 17 Pro" || pinned[1] != "Pixel_8_API_36" {
		t.Fatalf("pinnedDevices = %#v", pinned)
	}
	labels := patched["deviceLabels"].(map[string]any)
	if labels["Pixel_8_API_36"] != "Pixel 8" || labels["iPhone 17 Pro"] != "Primary" || len(labels) != 2 {
		t.Fatalf("deviceLabels = %#v", labels)
	}
	configData, err := os.ReadFile(filepath.Join(env.config.ConfigDir, "config.json"))
	if err != nil {
		t.Fatalf("read persisted config: %v", err)
	}
	var persisted map[string]any
	if err := json.Unmarshal(configData, &persisted); err != nil {
		t.Fatalf("parse persisted config: %v", err)
	}
	if persisted["recordByDefault"] != true || persisted["recordingResolution"] != "1080p" ||
		persisted["recordingFps"].(float64) != 24 || persisted["warmPoolSize"].(float64) != 2 ||
		persisted["maxSessions"].(float64) != 16 {
		t.Fatalf("persisted config = %#v", persisted)
	}
	status, cfgAfter := env.requestJSON("GET", "/api/config", nil)
	if status != 200 || cfgAfter["recordByDefault"] != true || cfgAfter["recordingResolution"] != "1080p" {
		t.Fatalf("config after = %d %#v", status, cfgAfter)
	}

	// Devices row shape.
	status, devices := env.requestArray("GET", "/api/devices", nil)
	if status != 200 || len(devices) != 2 { // pinnedDevices now filters the list
		t.Fatalf("devices = %d %#v", status, devices)
	}
	first := devices[0].(map[string]any)
	if first["name"] != "iPhone 17 Pro" || first["platform"] != "ios" || first["runtime"] != "iOS 26.4" ||
		first["resolution"] != "1206×2622" || first["warm"].(float64) != 0 || first["bootEtaSec"].(float64) != 30 {
		t.Fatalf("first device = %#v", first)
	}
	for _, row := range devices {
		entry := row.(map[string]any)
		if _, ok := entry["udid"]; ok {
			t.Fatalf("device row leaked udid: %#v", entry)
		}
	}
}

func TestSessionLifecycleIdempotencyAndInputs(t *testing.T) {
	env := setupTestEnv(t)

	status, created := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "ios", "templateId": "iPhone 17 Pro", "name": "api-test", "idleTimeoutSec": 600,
	})
	if status != 201 {
		t.Fatalf("create session = %d %#v", status, created)
	}
	sessionID, _ := created["id"].(string)
	if !strings.HasPrefix(sessionID, "sess_") || created["status"] != "running" || created["name"] != "api-test" ||
		created["platform"] != "ios" || created["createdBy"] != "local" || created["recording"] != false ||
		created["attached"] != false || created["owned"] != true || created["endedAt"] != nil ||
		created["idleTimeoutSec"].(float64) != 600 || created["lastCommand"] != nil ||
		created["failedCommands"].(float64) != 0 || created["artifacts"].(float64) != 0 {
		t.Fatalf("created session = %#v", created)
	}
	if _, ok := created["events"]; ok {
		t.Fatal("session response leaked events")
	}
	device := created["device"].(map[string]any)
	if device["templateId"] != "11111111-1111-4111-8111-111111111111" || device["name"] != "iPhone 17 Pro" ||
		device["runtime"] != "iOS 26.4" || device["resolution"] != "1206×2622" ||
		!strings.HasPrefix(device["udid"].(string), "00000000-0000-4000-8000-") {
		t.Fatalf("created device = %#v", device)
	}

	// Activity entries.
	status, activity := env.requestJSON("GET", "/api/sessions/"+sessionID+"/activity", nil)
	if status != 200 || activity["sessionId"] != sessionID {
		t.Fatalf("activity = %d %#v", status, activity)
	}
	entries := activity["activity"].([]any)
	if len(entries) != 2 {
		t.Fatalf("activity entries = %#v", entries)
	}
	firstEntry := entries[0].(map[string]any)
	secondEntry := entries[1].(map[string]any)
	if firstEntry["command"] != "session.created" || secondEntry["command"] != "session.started" ||
		firstEntry["actor"] != "system" || secondEntry["actor"] != "system" || firstEntry["durationMs"] != nil {
		t.Fatalf("activity entries = %#v", entries)
	}

	// Idempotent reuse by name + platform unless forceNew.
	status, reused := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "ios", "templateId": "iPhone 16", "name": " api-test ",
	})
	if status != 200 || reused["reused"] != true {
		t.Fatalf("reuse = %d %#v", status, reused)
	}
	if reused["id"] != sessionID {
		t.Fatalf("reuse session id = %#v", reused)
	}
	status, android := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "android", "templateId": "Pixel_8_API_36", "name": "api-test",
	})
	if status != 201 || android["id"] == sessionID {
		t.Fatalf("android session = %d %#v", status, android)
	}
	status, list := env.requestArray("GET", "/api/sessions", nil)
	if status != 200 || len(list) != 2 {
		t.Fatalf("sessions list = %d %#v", status, list)
	}

	// Normalized input routes through NativeInputHub and records activity.
	status, tap := env.requestJSON("POST", "/api/sessions/"+sessionID+"/input", map[string]any{
		"_tag": "tap", "x": 0.5, "y": 0.5,
	})
	if status != 200 || tap["ok"] != true || tap["sessionId"] != sessionID {
		t.Fatalf("tap = %d %#v", status, tap)
	}
	event := tap["event"].(map[string]any)
	if event["kind"] != "tap" || event["command"] != "tap" || event["detail"] != "tap 201, 437" ||
		event["status"] != "ok" || event["durationMs"] == nil || event["actor"] != "agent" {
		t.Fatalf("tap event = %#v", event)
	}
	status, button := env.requestJSON("POST", "/api/sessions/"+sessionID+"/input", map[string]any{
		"_tag": "button", "button": "home",
	})
	if status != 200 || button["event"].(map[string]any)["detail"] != "button home" ||
		button["event"].(map[string]any)["kind"] != "press" {
		t.Fatalf("button = %d %#v", status, button)
	}
	status, swipe := env.requestJSON("POST", "/api/sessions/"+sessionID+"/input", map[string]any{
		"_tag": "swipe", "x1": 0.5, "y1": 0.5, "x2": 0.5, "y2": 0.25, "durationMs": 300,
	})
	if status != 200 || swipe["event"].(map[string]any)["detail"] != "swipe 201,437 -> 201,219" {
		t.Fatalf("swipe = %d %#v", status, swipe)
	}
	status, textResp := env.requestJSON("POST", "/api/sessions/"+sessionID+"/input", map[string]any{
		"_tag": "text", "text": "hello",
	})
	if status != 200 || textResp["event"].(map[string]any)["detail"] != `type "hello"` {
		t.Fatalf("text = %d %#v", status, textResp)
	}
	status, keyResp := env.requestJSON("POST", "/api/sessions/"+sessionID+"/input", map[string]any{
		"_tag": "key", "key": "enter",
	})
	if status != 200 || keyResp["event"].(map[string]any)["detail"] != "key enter" {
		t.Fatalf("key = %d %#v", status, keyResp)
	}
	status, invalid := env.requestJSON("POST", "/api/sessions/"+sessionID+"/input", map[string]any{
		"_tag": "tap", "x": "nope", "y": 0.5,
	})
	if status != 400 || invalid["code"] != "INVALID_INPUT" {
		t.Fatalf("invalid input = %d %#v", status, invalid)
	}
	// Invalid JSON body.
	req, _ := http.NewRequest("POST", env.server.URL+"/api/sessions", bytes.NewBufferString("{not json"))
	req.Header.Set("Content-Type", "application/json")
	badResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != 400 {
		t.Fatalf("invalid JSON status = %d", badResp.StatusCode)
	}

	// Screenshot + artifact serving.
	status, shot := env.requestJSON("POST", "/api/sessions/"+sessionID+"/screenshot", map[string]any{})
	if status != 200 || shot["sessionId"] != sessionID || shot["width"].(float64) != 1179 ||
		shot["height"].(float64) != 2556 {
		t.Fatalf("screenshot = %d %#v", status, shot)
	}
	artifactURL, _ := shot["url"].(string)
	if !strings.HasPrefix(artifactURL, "/api/artifacts/") {
		t.Fatalf("screenshot url = %q", artifactURL)
	}
	status, artifact := env.request("GET", artifactURL, nil)
	if status != 200 || len(artifact) < 8 || string(artifact[:4]) != "\x89PNG" {
		t.Fatalf("artifact = %d len=%d", status, len(artifact))
	}
	status, missingArtifact := env.requestJSON("GET", "/api/artifacts/does-not-exist.png", nil)
	if status != 404 || missingArtifact["code"] != "ARTIFACT_NOT_FOUND" {
		t.Fatalf("missing artifact = %d %#v", status, missingArtifact)
	}
	status, screenshots := env.requestArray("GET", "/api/sessions/"+sessionID+"/screenshots", nil)
	if status != 200 || len(screenshots) != 1 {
		t.Fatalf("screenshots = %d %#v", status, screenshots)
	}

	// Rename, stop, logs, delete.
	status, renamed := env.requestJSON("PATCH", "/api/sessions/"+sessionID, map[string]any{"name": "  renamed  "})
	if status != 200 || renamed["name"] != "renamed" {
		t.Fatalf("rename = %d %#v", status, renamed)
	}
	status, blank := env.requestJSON("PATCH", "/api/sessions/"+sessionID, map[string]any{"name": "   "})
	if status != 400 || blank["code"] != "INVALID_NAME" {
		t.Fatalf("blank rename = %d %#v", status, blank)
	}
	status, stopped := env.requestJSON("POST", "/api/sessions/"+sessionID+"/stop", map[string]any{})
	if status != 200 || stopped["status"] != "stopped" || stopped["endedAt"] == nil {
		t.Fatalf("stop = %d %#v", status, stopped)
	}
	status, logs := env.requestJSON("GET", "/api/sessions/"+sessionID+"/logs", nil)
	if status != 200 || len(logs["lines"].([]any)) != 0 {
		t.Fatalf("stopped logs = %d %#v", status, logs)
	}
	status, deleted := env.requestJSON("DELETE", "/api/sessions/"+sessionID, nil)
	if status != 200 || deleted["ok"] != true || deleted["session"].(map[string]any)["status"] != "stopped" {
		t.Fatalf("delete = %d %#v", status, deleted)
	}
	status, missing := env.requestJSON("GET", "/api/sessions/sess_missing", nil)
	if status != 404 || missing["code"] != "SESSION_NOT_FOUND" {
		t.Fatalf("missing session = %d %#v", status, missing)
	}
	status, unknownRoute := env.requestJSON("GET", "/api/nope", nil)
	if status != 404 || unknownRoute["code"] != "NOT_FOUND" {
		t.Fatalf("unknown route = %d %#v", status, unknownRoute)
	}
	status, leftoverAndroid := env.requestJSON("POST", "/api/sessions/"+android["id"].(string)+"/stop", map[string]any{})
	if status != 200 || leftoverAndroid["status"] != "stopped" {
		t.Fatalf("stop android = %d %#v", status, leftoverAndroid)
	}
}

func TestBatchErrorSnapshotAndShortcuts(t *testing.T) {
	env := setupTestEnv(t)
	status, created := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "android", "templateId": "Pixel_8_API_36", "name": "batch-test", "record": false,
	})
	if status != 201 {
		t.Fatalf("create android = %d %#v", status, created)
	}
	sessionID := created["id"].(string)

	status, snap := env.requestJSON("GET", "/api/sessions/"+sessionID+"/snapshot", nil)
	if status != 200 || snap["ok"] != true || len(snap["elements"].([]any)) != 3 {
		t.Fatalf("snapshot = %d %#v", status, snap)
	}

	status, batch := env.requestJSON("POST", "/api/sessions/"+sessionID+"/batch", map[string]any{
		"actions": []any{
			map[string]any{"type": "snapshot"},
			map[string]any{"type": "tap", "ref": "@e99"},
			map[string]any{"type": "tap", "ref": "@e2"},
		},
	})
	if status != 200 || batch["ok"] != false || batch["stoppedAt"].(float64) != 1 {
		t.Fatalf("batch error = %d %#v", status, batch)
	}
	results := batch["results"].([]any)
	if len(results) != 2 {
		t.Fatalf("batch results = %#v", results)
	}
	if r1 := results[1].(map[string]any); r1["code"] != "REF_NOT_FOUND" || r1["ok"] != false {
		t.Fatalf("batch error result = %#v", r1)
	}
	errorSnapshot, ok := batch["errorSnapshot"].(map[string]any)
	if !ok || len(errorSnapshot["elements"].([]any)) != 3 || errorSnapshot["summary"] != "3 elements" {
		t.Fatalf("batch errorSnapshot = %#v", batch["errorSnapshot"])
	}

	status, disabled := env.requestJSON("POST", "/api/sessions/"+sessionID+"/batch", map[string]any{
		"snapshotOnError": false,
		"actions":         []any{map[string]any{"type": "tap", "ref": "@e99"}},
	})
	if status != 200 || disabled["ok"] != false || disabled["errorSnapshot"] != nil {
		t.Fatalf("snapshotOnError=false = %d %#v", status, disabled)
	}

	status, continuing := env.requestJSON("POST", "/api/sessions/"+sessionID+"/batch", map[string]any{
		"stopOnError": false,
		"actions": []any{
			map[string]any{"type": "snapshot"},
			map[string]any{"type": "tap", "ref": "@e99"},
			map[string]any{"type": "tap", "ref": "@e2"},
			map[string]any{"type": "bogus_action"},
		},
	})
	if status != 200 || continuing["ok"] != false || continuing["stoppedAt"] != nil || continuing["errorSnapshot"] != nil {
		t.Fatalf("stopOnError=false = %d %#v", status, continuing)
	}
	contResults := continuing["results"].([]any)
	if len(contResults) != 4 {
		t.Fatalf("continuing results = %#v", contResults)
	}
	wantOK := []bool{true, false, true, false}
	for i, want := range wantOK {
		if got := contResults[i].(map[string]any)["ok"]; got != want {
			t.Fatalf("result %d ok = %#v want %v", i, got, want)
		}
	}
	if code := contResults[3].(map[string]any)["code"]; code != "INVALID_ACTION" {
		t.Fatalf("unsupported code = %#v", code)
	}

	status, invalidObject := env.requestJSON("POST", "/api/sessions/"+sessionID+"/batch", map[string]any{
		"actions": []any{"not-an-object"},
	})
	if status != 200 || invalidObject["ok"] != false || invalidObject["errorSnapshot"] == nil {
		t.Fatalf("invalid action object = %d %#v", status, invalidObject)
	}

	// Home/back shorthand actions route to button input.
	status, shorthand := env.requestJSON("POST", "/api/sessions/"+sessionID+"/batch", map[string]any{
		"actions": []any{map[string]any{"type": "home"}, map[string]any{"type": "back"}},
	})
	if status != 200 || shorthand["ok"] != true {
		t.Fatalf("shorthand batch = %d %#v", status, shorthand)
	}
	commands := env.androidShell.snapshotCalls()
	if len(commands) == 0 {
		t.Fatal("expected native android input calls")
	}
	hasHome := false
	hasBack := false
	for _, call := range commands {
		if strings.Contains(call, "KEYCODE_HOME") {
			hasHome = true
		}
		if strings.Contains(call, "KEYCODE_BACK") {
			hasBack = true
		}
	}
	if !hasHome || !hasBack {
		t.Fatalf("android shell calls missing home/back: %#v", commands)
	}

	// Envelope validation.
	status, empty := env.requestJSON("POST", "/api/sessions/"+sessionID+"/batch", map[string]any{"actions": []any{}})
	if status != 400 || empty["code"] != "INVALID_REQUEST" {
		t.Fatalf("empty actions = %d %#v", status, empty)
	}
	tooMany := make([]any, 101)
	for i := range tooMany {
		tooMany[i] = map[string]any{"type": "snapshot"}
	}
	status, many := env.requestJSON("POST", "/api/sessions/"+sessionID+"/batch", map[string]any{"actions": tooMany})
	if status != 400 || many["code"] != "INVALID_REQUEST" {
		t.Fatalf("too many actions = %d %#v", status, many)
	}
	status, missingBatch := env.requestJSON("POST", "/api/sessions/sess_missing/batch", map[string]any{"actions": []any{}})
	if status != 404 || missingBatch["code"] != "SESSION_NOT_FOUND" {
		t.Fatalf("missing batch = %d %#v", status, missingBatch)
	}
	status, stopped := env.requestJSON("POST", "/api/sessions/"+sessionID+"/stop", map[string]any{})
	if status != 200 || stopped["status"] != "stopped" {
		t.Fatalf("stop batch session = %d %#v", status, stopped)
	}
}

func TestAttachDetachAndAutoPick(t *testing.T) {
	udid := "AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA"
	env := setupTestEnv(t, testServerOptions{configure: func(config *Config, fake *fakeRunner) {
		fake.bootedIOS = []fakeBootedDevice{{UDID: udid, Name: "iPhone 17 Pro", State: "Booted"}}
	}})

	status, attached := env.requestJSON("POST", "/api/sessions", map[string]any{
		"attach": true, "deviceId": udid, "name": "attached-test", "record": false,
	})
	if status != 201 {
		t.Fatalf("attach = %d %#v", status, attached)
	}
	sessionID := attached["id"].(string)
	if attached["attached"] != true || attached["owned"] != false || attached["status"] != "running" ||
		attached["recording"] != false || attached["platform"] != "ios" {
		t.Fatalf("attached session = %#v", attached)
	}
	device := attached["device"].(map[string]any)
	if device["udid"] != udid || device["name"] != "iPhone 17 Pro" || device["runtime"] != "iOS 26.4" {
		t.Fatalf("attached device = %#v", device)
	}
	if env.fake.hasCall("xcrun", "clone") || env.fake.hasCall("xcrun", "boot") {
		t.Fatalf("attach must not clone or boot: %#v", env.fake.snapshotCalls())
	}

	// Commands work on the attached session.
	status, tap := env.requestJSON("POST", "/api/sessions/"+sessionID+"/input", map[string]any{
		"type": "tap", "x": 0.5, "y": 0.5,
	})
	if status != 200 || tap["event"].(map[string]any)["detail"] != "tap 201, 437" {
		t.Fatalf("attached tap = %d %#v", status, tap)
	}
	status, shot := env.requestJSON("POST", "/api/sessions/"+sessionID+"/screenshot", map[string]any{})
	if status != 200 || shot["sessionId"] != sessionID {
		t.Fatalf("attached screenshot = %d %#v", status, shot)
	}

	// Stop detaches without shutting down or deleting the simulator.
	status, stopped := env.requestJSON("POST", "/api/sessions/"+sessionID+"/stop", map[string]any{})
	if status != 200 || stopped["status"] != "stopped" || stopped["attached"] != true {
		t.Fatalf("attached stop = %d %#v", status, stopped)
	}
	if env.fake.hasCall("xcrun", "shutdown") || env.fake.hasCall("xcrun", "delete") {
		t.Fatalf("attached stop touched simulator lifecycle: %#v", env.fake.snapshotCalls())
	}
	if len(env.fake.bootedIOS) != 1 || env.fake.bootedIOS[0].UDID != udid {
		t.Fatalf("attached simulator was removed: %#v", env.fake.bootedIOS)
	}

	// Auto-pick single booted device via platform; DELETE also detaches.
	status, auto := env.requestJSON("POST", "/api/sessions", map[string]any{
		"attach": true, "platform": "ios", "record": false,
	})
	if status != 201 || auto["device"].(map[string]any)["udid"] != udid {
		t.Fatalf("auto attach = %d %#v", status, auto)
	}
	autoID := auto["id"].(string)
	status, deleted := env.requestJSON("DELETE", "/api/sessions/"+autoID, nil)
	if status != 200 || deleted["ok"] != true || deleted["session"].(map[string]any)["status"] != "stopped" {
		t.Fatalf("detach delete = %d %#v", status, deleted)
	}
	if env.fake.hasCall("xcrun", "shutdown") || env.fake.hasCall("xcrun", "delete") {
		t.Fatalf("detach delete touched simulator lifecycle: %#v", env.fake.snapshotCalls())
	}

	// Unknown device gives a clear error listing booted UDIDs.
	status, missing := env.requestJSON("POST", "/api/sessions", map[string]any{
		"attach": true, "deviceId": "not-a-udid", "record": false,
	})
	if status != 400 || missing["code"] != "DEVICE_NOT_FOUND" ||
		!strings.Contains(missing["error"].(string), udid) {
		t.Fatalf("missing attach = %d %#v", status, missing)
	}
}

func TestAttachAmbiguityAndPlatformSelection(t *testing.T) {
	udidA := "AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA"
	udidB := "BBBBBBBB-BBBB-4BBB-8BBB-BBBBBBBBBBBB"
	env := setupTestEnv(t, testServerOptions{configure: func(config *Config, fake *fakeRunner) {
		fake.bootedIOS = []fakeBootedDevice{
			{UDID: udidA, Name: "iPhone 17 Pro", State: "Booted"},
			{UDID: udidB, Name: "iPhone 16", State: "Booted"},
		}
		fake.bootedAndroid = []string{"emulator-5554"}
	}})
	status, ambiguous := env.requestJSON("POST", "/api/sessions", map[string]any{"attach": true, "record": false})
	if status != 400 || ambiguous["code"] != "AMBIGUOUS_ATTACH_DEVICE" {
		t.Fatalf("ambiguous attach = %d %#v", status, ambiguous)
	}
	msg := ambiguous["error"].(string)
	if !strings.Contains(msg, udidA) || !strings.Contains(msg, udidB) || !strings.Contains(msg, "emulator-5554") {
		t.Fatalf("ambiguous message missing ids: %q", msg)
	}
	status, android := env.requestJSON("POST", "/api/sessions", map[string]any{
		"attach": true, "platform": "android", "record": false,
	})
	if status != 201 {
		t.Fatalf("attach android = %d %#v", status, android)
	}
	if android["platform"] != "android" || android["device"].(map[string]any)["udid"] != "emulator-5554" {
		t.Fatalf("attached android = %#v", android)
	}
	status, ambiguousIOS := env.requestJSON("POST", "/api/sessions", map[string]any{
		"attach": true, "platform": "ios", "record": false,
	})
	if status != 400 || ambiguousIOS["code"] != "AMBIGUOUS_ATTACH_DEVICE" {
		t.Fatalf("ambiguous ios = %d %#v", status, ambiguousIOS)
	}
	status, selected := env.requestJSON("POST", "/api/sessions", map[string]any{
		"attach": true, "deviceId": udidB, "record": false,
	})
	if status != 201 || selected["device"].(map[string]any)["udid"] != udidB {
		t.Fatalf("selected attach = %d %#v", status, selected)
	}
	// Android detach must not run `adb emu kill`.
	androidID := android["id"].(string)
	status, _ = env.requestJSON("POST", "/api/sessions/"+androidID+"/stop", map[string]any{})
	if status != 200 {
		t.Fatalf("stop android attach = %d", status)
	}
	if env.fake.hasCall("adb", "emu", "kill") {
		t.Fatalf("attached android stop killed emulator: %#v", env.fake.snapshotCalls())
	}
}

func TestWebSocketRPCAndEventStream(t *testing.T) {
	env := setupTestEnv(t, testServerOptions{authToken: "rpc-secret"})

	if _, code, err := dialTestWS(t, env.server.URL+"/api/ws/rpc", nil); err == nil || code != 401 {
		t.Fatalf("unauthorized RPC ws = code %d err %v", code, err)
	}
	if _, code, err := dialTestWS(t, env.server.URL+"/api/ws/rpc?token=wrong", nil); err == nil || code != 401 {
		t.Fatalf("wrong-token RPC ws = code %d err %v", code, err)
	}
	client, code, err := dialTestWS(t, env.server.URL+"/api/ws/rpc?token=rpc-secret", nil)
	if err != nil || code != 101 {
		t.Fatalf("RPC ws dial = code %d err %v", code, err)
	}
	defer client.close()

	sendRPC := func(id any, method, path string, body any, withBody bool) {
		msg := map[string]any{"id": id, "method": method, "path": path}
		if withBody {
			msg["body"] = body
		}
		client.sendJSON(msg)
	}
	readRPC := func() map[string]any {
		reply, err := client.readJSON(3 * time.Second)
		if err != nil {
			t.Fatalf("read RPC reply: %v", err)
		}
		return reply
	}

	sendRPC("req-1", "GET", "/api/health", nil, false)
	reply := readRPC()
	if reply["id"] != "req-1" || reply["status"].(float64) != 200 || reply["contentType"] == "" || reply["elapsedMs"] == nil {
		t.Fatalf("health RPC reply = %#v", reply)
	}
	healthBody := reply["body"].(map[string]any)
	if healthBody["capabilities"].(map[string]any)["wsRpc"] != true {
		t.Fatalf("health RPC body = %#v", healthBody)
	}

	sendRPC("req-2", "POST", "/api/sessions", map[string]any{
		"platform": "ios", "templateId": "iPhone 17 Pro", "name": "ws-rpc", "record": false,
	}, true)
	createdReply := readRPC()
	if createdReply["status"].(float64) != 201 {
		t.Fatalf("create RPC reply = %#v", createdReply)
	}
	createdBody := createdReply["body"].(map[string]any)
	sessionID := createdBody["id"].(string)
	if !strings.HasPrefix(sessionID, "sess_") {
		t.Fatalf("RPC session id = %#v", createdBody)
	}

	sendRPC("req-3", "GET", "/api/sessions/sess_missing", nil, false)
	missingReply := readRPC()
	if missingReply["status"].(float64) != 404 || missingReply["body"].(map[string]any)["code"] != "SESSION_NOT_FOUND" {
		t.Fatalf("missing RPC reply = %#v", missingReply)
	}

	// Concurrent multiplexed requests.
	sendRPC("c1", "GET", "/api/health", nil, false)
	sendRPC("c2", "GET", "/api/devices", nil, false)
	sendRPC("c3", "POST", "/api/sessions", map[string]any{"platform": "ios", "templateId": "iPhone 17 Pro", "name": "ws-rpc-2", "record": false}, true)
	sendRPC("c4", "PATCH", "/api/sessions/sess_missing", map[string]any{"name": "nope"}, true)
	statuses := map[string]int{}
	for i := 0; i < 4; i++ {
		r := readRPC()
		id, _ := r["id"].(string)
		statuses[id] = int(r["status"].(float64))
	}
	if statuses["c1"] != 200 || statuses["c2"] != 200 || statuses["c3"] != 201 || statuses["c4"] != 404 {
		t.Fatalf("concurrent RPC statuses = %#v", statuses)
	}

	// Screenshot + binary artifact base64 response.
	sendRPC("req-shot", "POST", "/api/sessions/"+sessionID+"/screenshot", map[string]any{}, true)
	shotReply := readRPC()
	if shotReply["status"].(float64) != 200 {
		t.Fatalf("screenshot RPC reply = %#v", shotReply)
	}
	shotBody := shotReply["body"].(map[string]any)
	artifactURL := shotBody["url"].(string)
	sendRPC("req-art", "GET", artifactURL, nil, false)
	artifactReply := readRPC()
	if artifactReply["status"].(float64) != 200 || artifactReply["contentType"] != "image/png" || artifactReply["encoding"] != "base64" {
		t.Fatalf("artifact RPC reply = %#v", artifactReply)
	}
	encoded := artifactReply["body"].(string)
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(decoded) < 8 || string(decoded[:4]) != "\x89PNG" {
		t.Fatalf("artifact RPC base64 invalid: err=%v len=%d", err, len(decoded))
	}

	sendRPC("req-stream", "GET", "/api/sessions/"+sessionID+"/stream", nil, false)
	streamReply := readRPC()
	if streamReply["status"].(float64) != 400 || streamReply["body"].(map[string]any)["code"] != "STREAMING_UNSUPPORTED" {
		t.Fatalf("stream RPC reply = %#v", streamReply)
	}

	// Invalid JSON and binary frames.
	client.sendText("{oops")
	badJSON := readRPC()
	if badJSON["status"].(float64) != 400 || badJSON["body"].(map[string]any)["code"] != "INVALID_JSON" || badJSON["id"] != nil {
		t.Fatalf("invalid JSON RPC reply = %#v", badJSON)
	}
	if err := client.conn.writeFrame(wsOpcodeBinary, []byte("binary")); err != nil {
		t.Fatal(err)
	}
	binaryReply := readRPC()
	if binaryReply["status"].(float64) != 400 || binaryReply["body"].(map[string]any)["code"] != "INVALID_REQUEST" || binaryReply["id"] != nil {
		t.Fatalf("binary RPC reply = %#v", binaryReply)
	}

	// /api/ws event stream auth + frames.
	if _, code, _ := dialTestWS(t, env.server.URL+"/api/ws", nil); code != 401 {
		t.Fatalf("unauthorized /api/ws code = %d", code)
	}
	beforeSubs := env.hub.Size()
	eventsClient, code, err := dialTestWS(t, env.server.URL+"/api/ws?token=rpc-secret", nil)
	if err != nil || code != 101 {
		t.Fatalf("events ws dial = code %d err %v", code, err)
	}
	defer eventsClient.close()
	// Wait until handleEventWS registers its EventHub listener after sending 101.
	subDeadline := time.Now().Add(2 * time.Second)
	for env.hub.Size() <= beforeSubs && time.Now().Before(subDeadline) {
		time.Sleep(time.Millisecond)
	}
	if env.hub.Size() <= beforeSubs {
		t.Fatalf("timed out waiting for /api/ws EventHub subscriber (before=%d after=%d)", beforeSubs, env.hub.Size())
	}
	status, wsCreated := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "ios", "templateId": "iPhone 17 Pro", "name": "ws-events", "record": false,
	})
	if status != 201 {
		t.Fatalf("create ws-events = %d %#v", status, wsCreated)
	}
	wsSessionID := wsCreated["id"].(string)
	sawSessionUpdated := false
	sawActivity := false
	sawDevices := false
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !(sawSessionUpdated && sawActivity && sawDevices) {
		msg, err := eventsClient.readJSON(500 * time.Millisecond)
		if err != nil {
			continue
		}
		switch msg["type"] {
		case "session.updated":
			if s := msg["session"].(map[string]any); s["id"] == wsSessionID && s["status"] == "running" {
				sawSessionUpdated = true
			}
		case "activity":
			if e := msg["entry"].(map[string]any); e["sessionId"] == wsSessionID && e["command"] == "session.created" {
				sawActivity = true
			}
		case "devices.changed":
			sawDevices = true
		}
	}
	if !sawSessionUpdated || !sawActivity || !sawDevices {
		t.Fatalf("missing /api/ws frames updated=%v activity=%v devices=%v", sawSessionUpdated, sawActivity, sawDevices)
	}
}

func TestThumbnailCacheAndFallback(t *testing.T) {
	if ClampThumbWidth("") != 320 || ClampThumbWidth("nope") != 320 || ClampThumbWidth("10") != 80 ||
		ClampThumbWidth("999") != 640 || ClampThumbWidth("200") != 200 {
		t.Fatal("ClampThumbWidth mismatch")
	}
	if !IsSupportedThumbSource("shot.png") || !IsSupportedThumbSource("SHOT.JPG") || IsSupportedThumbSource("video.mp4") {
		t.Fatal("IsSupportedThumbSource mismatch")
	}
	if GetArtifactThumbnail(ArtifactThumbnailOptions{SourcePath: filepath.Join(t.TempDir(), "missing.png"), Filename: "missing.png", Width: 320}) != nil {
		t.Fatal("expected nil thumbnail for missing file")
	}

	toolDir := t.TempDir()
	fakeTool := filepath.Join(toolDir, "fake-resize")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> \"$0.calls\"\nout=\"\"\nprev=\"\"\nfor arg in \"$@\"; do\n  if [ \"$prev\" = \"--out\" ]; then out=\"$arg\"; fi\n  prev=\"$arg\"\ndone\nif [ -z \"$out\" ]; then\n  for arg in \"$@\"; do out=\"$arg\"; done\nfi\nprintf \"FAKEJPEG\" > \"$out\"\n"
	if err := os.WriteFile(fakeTool, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cacheDir := t.TempDir()
	t.Setenv("MOTE_SIPS_PATH", fakeTool)
	t.Setenv("MOTE_FFMPEG_PATH", fakeTool)
	t.Setenv("MOTE_THUMB_CACHE_DIR", cacheDir)

	artifactsDir := t.TempDir()
	png := makeTestPNG(1179, 2556)
	if err := os.WriteFile(filepath.Join(artifactsDir, "shot.png"), png, 0o644); err != nil {
		t.Fatal(err)
	}
	env := setupTestEnv(t, testServerOptions{configure: func(config *Config, fake *fakeRunner) {
		config.ArtifactsDir = artifactsDir
	}})
	thumbURL := env.server.URL + "/api/artifacts/shot.png?thumb=1&w=999"
	firstResp, err := http.Get(thumbURL)
	if err != nil {
		t.Fatal(err)
	}
	firstBody, _ := io.ReadAll(firstResp.Body)
	firstResp.Body.Close()
	if firstResp.StatusCode != 200 || firstResp.Header.Get("Content-Type") != "image/jpeg" ||
		firstResp.Header.Get("Cache-Control") != "public, max-age=86400" || string(firstBody) != "FAKEJPEG" {
		t.Fatalf("thumbnail response = %d headers=%v body=%q", firstResp.StatusCode, firstResp.Header, firstBody)
	}
	callsRaw, err := os.ReadFile(fakeTool + ".calls")
	if err != nil {
		t.Fatalf("read calls: %v", err)
	}
	calls := strings.Split(strings.TrimSpace(string(callsRaw)), "\n")
	if strings.Contains(string(callsRaw), "--resampleWidth") {
		idx := -1
		for i, line := range calls {
			if line == "--resampleWidth" {
				idx = i
			}
		}
		if idx == -1 || idx+1 >= len(calls) || calls[idx+1] != "640" {
			t.Fatalf("sips width args = %#v", calls)
		}
	} else if !strings.Contains(string(callsRaw), "scale='min(640,iw)':-2") {
		t.Fatalf("ffmpeg resize args missing scale: %#v", calls)
	}

	// Cached second request does not invoke the tool again.
	secondResp, err := http.Get(thumbURL)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(secondResp.Body)
	secondResp.Body.Close()
	callsAfter, _ := os.ReadFile(fakeTool + ".calls")
	if string(callsAfter) != string(callsRaw) {
		t.Fatal("thumbnail cache miss on second request")
	}

	// Failing resize falls back to original image.
	failingTool := filepath.Join(toolDir, "failing-resize")
	if err := os.WriteFile(failingTool, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOTE_SIPS_PATH", failingTool)
	t.Setenv("MOTE_FFMPEG_PATH", failingTool)
	if err := os.WriteFile(filepath.Join(artifactsDir, "fallback.png"), png, 0o644); err != nil {
		t.Fatal(err)
	}
	fallbackResp, err := http.Get(env.server.URL + "/api/artifacts/fallback.png?thumb=1")
	if err != nil {
		t.Fatal(err)
	}
	fallbackBody, _ := io.ReadAll(fallbackResp.Body)
	fallbackResp.Body.Close()
	if fallbackResp.StatusCode != 200 || fallbackResp.Header.Get("Content-Type") != "image/png" ||
		string(fallbackBody) != string(png) {
		t.Fatalf("fallback thumbnail = %d headers=%v len=%d", fallbackResp.StatusCode, fallbackResp.Header, len(fallbackBody))
	}
}

func TestSystemAlertDetectionAndPostLaunchOpen(t *testing.T) {
	attElements := []AxElement{
		{Ref: "@e1", Role: "AXStaticText", Label: "Allow app to track your activity?", Value: "", Frame: AxElementFrame{X: 40, Y: 300, W: 320, H: 40}, Enabled: true},
		{Ref: "@e2", Role: "AXButton", Label: "Allow", Value: "", Frame: AxElementFrame{X: 40, Y: 420, W: 320, H: 44}, Enabled: true},
		{Ref: "@e3", Role: "AXButton", Label: "Ask App Not to Track", Value: "", Frame: AxElementFrame{X: 40, Y: 370, W: 320, H: 44}, Enabled: true},
	}
	if button := FindSystemAlertButton(attElements); button == nil || button.Label != "Ask App Not to Track" {
		t.Fatalf("ATT button = %#v", button)
	}
	allowOnly := []AxElement{{
		Ref: "@e1", Role: "AXButton", Label: "Allow", Value: "", Frame: AxElementFrame{X: 40, Y: 420, W: 320, H: 44}, Enabled: true,
	}}
	if button := FindSystemAlertButton(allowOnly); button == nil || button.Label != "Allow" {
		t.Fatalf("Allow button = %#v", button)
	}
	inAppAllow := &AxSnapshotResult{
		OK:            true,
		RootPid:       12345,
		IsSpringBoard: false,
		Elements:      allowOnly,
	}
	if button := FindSystemAlertButtonForSnapshot(inAppAllow); button != nil {
		t.Fatalf("in-app bare Allow button should be ignored when rootPid is known and not SpringBoard: %#v", button)
	}
	springBoardAllow := &AxSnapshotResult{
		OK:            true,
		RootPid:       11116,
		IsSpringBoard: true,
		Elements:      allowOnly,
	}
	if button := FindSystemAlertButtonForSnapshot(springBoardAllow); button == nil || button.Label != "Allow" {
		t.Fatalf("SpringBoard bare Allow button should match: %#v", button)
	}
	openPrompt := []AxElement{
		{Ref: "@e1", Role: "AXStaticText", Label: `Open in "Demo"?`, Value: "", Frame: AxElementFrame{X: 40, Y: 300, W: 320, H: 40}, Enabled: true},
		{Ref: "@e2", Role: "AXButton", Label: "Cancel", Value: "", Frame: AxElementFrame{X: 40, Y: 420, W: 150, H: 44}, Enabled: true},
		{Ref: "@e3", Role: "AXButton", Label: "Open", Value: "", Frame: AxElementFrame{X: 210, Y: 420, W: 150, H: 44}, Enabled: true},
	}
	if button := FindSystemAlertButton(openPrompt); button == nil || button.Label != "Open" {
		t.Fatalf("iOS 26 Open button = %#v", button)
	}
	normalContinue := []AxElement{
		{Ref: "@e1", Role: "AXStaticText", Label: "Sign in to your account", Value: "", Frame: AxElementFrame{X: 20, Y: 200, W: 360, H: 40}, Enabled: true},
		{Ref: "@e2", Role: "AXButton", Label: "Continue", Value: "", Frame: AxElementFrame{X: 20, Y: 600, W: 360, H: 48}, Enabled: true},
	}
	if button := FindSystemAlertButton(normalContinue); button != nil {
		t.Fatalf("unrelated Continue button should be ignored: %#v", button)
	}

	cleanXML := `<hierarchy><node class="android.widget.FrameLayout" bounds="[0,0][1080,2400]" enabled="true" /></hierarchy>`
	promptXML := `<hierarchy><node class="android.widget.FrameLayout" bounds="[0,0][1080,2400]" enabled="true">
		<node class="android.widget.TextView" text="Open in &quot;Demo&quot;?" bounds="[40,900][1040,1000]" enabled="true" />
		<node class="android.widget.Button" text="Cancel" bounds="[100,1200][500,1320]" enabled="true" />
		<node class="android.widget.Button" text="Open" bounds="[580,1200][980,1320]" enabled="true" />
	</node></hierarchy>`
	frames := []string{cleanXML, promptXML, cleanXML}
	frameIndex := 0
	hub := NewAxTreeHub(AxTreeHubOptions{
		Config: &Config{},
		DumpAndroidXml: func(serial string) (string, error) {
			if frameIndex >= len(frames) {
				return cleanXML, nil
			}
			frame := frames[frameIndex]
			frameIndex++
			return frame, nil
		},
	})
	androidShell := newFakeAndroidShellExecutor()
	inputHub := NewNativeInputHub(NativeInputHubOptions{
		Config:  &Config{},
		Manager: nil,
		CreateAndroidChannel: func(serial string) AndroidShellExecutor {
			return androidShell
		},
	})
	settleDelay := 0
	dismissed := DismissSystemAlerts(DismissSystemAlertsOptions{
		SessionID:           "sess_alert_open",
		AxTarget:            AxSessionTarget{SessionID: "sess_alert_open", Platform: "android", Serial: "emulator-5554", Width: 1080, Height: 2400},
		InputTarget:         InputSessionTarget{SessionID: "sess_alert_open", Platform: "android", Serial: "emulator-5554", Width: 1080, Height: 2400},
		AxTreeHub:           hub,
		NativeInputHub:      inputHub,
		MaxAttempts:         5,
		SettleDelayMs:       &settleDelay,
		WaitForFirstAlertMs: 600,
	})
	if len(dismissed) != 1 || dismissed[0] != "Open" {
		t.Fatalf("dismissed post-launch alerts = %#v", dismissed)
	}
	calls := androidShell.snapshotCalls()
	if len(calls) != 1 || calls[0] != "input tap 780 1260" {
		t.Fatalf("post-launch alert tap calls = %#v", calls)
	}
}

func TestOcrNotificationPromptFindsDontAllowAndAllow(t *testing.T) {
	boxes := []ocrBox{
		{Text: "“App” Would Like to Send You Notifications", X: 0.1, Y: 0.4, W: 0.8, H: 0.05, Confidence: 0.9},
		{Text: "Don’t Allow", X: 0.1, Y: 0.55, W: 0.3, H: 0.04, Confidence: 0.9},
		{Text: "Allow", X: 0.6, Y: 0.55, W: 0.3, H: 0.04, Confidence: 0.9},
	}
	if !isSystemAlertOcr(boxes) {
		t.Fatal("expected notification prompt to be recognized")
	}
	els := ocrBoxesToElements(boxes, 400, 800, 2)
	btn := FindSystemAlertButton(els)
	if btn == nil || btn.Label != "Allow" {
		t.Fatalf("expected Allow, got %+v", btn)
	}
	if math.Abs(btn.Frame.X-240) > 0.01 || math.Abs(btn.Frame.Y-440) > 0.01 {
		t.Fatalf("unexpected frame %+v", btn.Frame)
	}
	if isSystemAlertOcr([]ocrBox{{Text: "Continue", Confidence: 0.9}}) {
		t.Fatal("ordinary screen must not look like an alert")
	}
}

func TestOcrPermissionPromptRecognized(t *testing.T) {
	boxes := []ocrBox{
		{Text: "Allow “App” to use your location?", Confidence: 0.9},
		{Text: "Allow While Using App", X: 0.1, Y: 0.6, W: 0.8, H: 0.05, Confidence: 0.9},
		{Text: "Don’t Allow", X: 0.1, Y: 0.7, W: 0.8, H: 0.05, Confidence: 0.9},
	}
	if !isSystemAlertOcr(boxes) {
		t.Fatal("permission prompt should be recognized")
	}
	if btn := FindSystemAlertButton(ocrBoxesToElements(boxes, 400, 800, 2)); btn == nil || btn.Label != "Allow While Using App" {
		t.Fatalf("got %+v", btn)
	}
}
