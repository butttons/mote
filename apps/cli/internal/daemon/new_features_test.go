package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUnifiedSelectorGrammarAndClosestElements(t *testing.T) {
	button := AxElement{Ref: "@e4", Role: "AXButton", Label: "Continue", Value: "Next", Identifier: "continue_btn", Enabled: true}
	if !MatchesSelector(button, "Continue") || !MatchesSelector(button, "continue") {
		t.Fatal("plain string should match label fuzzily")
	}
	if !MatchesSelector(button, "continue_btn") {
		t.Fatal("plain string should match identifier fuzzily")
	}
	if !MatchesSelector(button, "Next") {
		t.Fatal("plain string should match value fuzzily")
	}
	if !MatchesSelector(button, "@e4") || !MatchesSelector(button, "id=continue_btn") || !MatchesSelector(button, `label=="Continue"`) {
		t.Fatal("explicit selector forms should match")
	}
	if MatchesSelector(button, "id=Next") {
		t.Fatal("id= must stay scoped to identifier")
	}
	elements := []AxElement{
		{Ref: "@e1", Role: "AXStaticText", Label: "Loading"},
		{Ref: "@e2", Role: "AXButton", Label: "Continue"},
		{Ref: "@e3", Role: "AXButton", Label: "Cancel"},
		{Ref: "@e4", Role: "AXTextField", Label: "Email"},
	}
	closest := ClosestElements(elements, "Continu", 3)
	if len(closest) != 3 || closest[0].Ref != "@e2" {
		t.Fatalf("closest = %#v", closest)
	}
}

func TestActionableSelectorErrorAndWaitIdleAndPrimitives(t *testing.T) {
	env := setupTestEnv(t)
	status, created := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "android", "templateId": "Pixel_8_API_36", "name": "ergonomics", "record": false,
	})
	if status != 201 {
		t.Fatalf("create android session = %d %#v", status, created)
	}
	sessionID := created["id"].(string)
	if created["autoScreenshots"] != AutoScreenshotsOnError {
		t.Fatalf("default autoScreenshots = %#v", created["autoScreenshots"])
	}

	status, miss := env.requestJSON("POST", "/api/sessions/"+sessionID+"/input", map[string]any{
		"type": "tap", "selector": "ContinuX",
	})
	if status != 400 || miss["code"] != "SELECTOR_NOT_FOUND" {
		t.Fatalf("selector miss = %d %#v", status, miss)
	}
	if msg, _ := miss["error"].(string); !strings.Contains(msg, "Continue") || !strings.Contains(msg, "Closest elements") {
		t.Fatalf("selector miss error not actionable: %q", msg)
	}
	details, _ := miss["details"].(map[string]any)
	closest, _ := details["closestElements"].([]any)
	if len(closest) != 3 {
		t.Fatalf("closestElements = %#v", details)
	}

	status, hit := env.requestJSON("POST", "/api/sessions/"+sessionID+"/input", map[string]any{
		"type": "tap", "selector": "Continue",
	})
	if status != 200 || hit["ok"] != true {
		t.Fatalf("plain selector tap = %d %#v", status, hit)
	}

	status, idle := env.requestJSON("POST", "/api/sessions/"+sessionID+"/wait", map[string]any{
		"idle": true, "idleMs": 50, "timeoutMs": 3000,
	})
	if status != 200 || idle["matched"] != true || idle["idle"] != true {
		t.Fatalf("wait idle = %d %#v", status, idle)
	}

	status, cleared := env.requestJSON("POST", "/api/sessions/"+sessionID+"/clear-data", map[string]any{"app": "com.example.app"})
	if status != 200 || cleared["ok"] != true {
		t.Fatalf("clear-data = %d %#v", status, cleared)
	}
	if !env.fake.hasCall("adb", "shell", "pm", "clear", "com.example.app") {
		t.Fatalf("missing pm clear call: %#v", env.fake.snapshotCalls())
	}
	status, appearance := env.requestJSON("POST", "/api/sessions/"+sessionID+"/appearance", map[string]any{"appearance": "dark"})
	if status != 200 || appearance["appearance"] != "dark" {
		t.Fatalf("appearance = %d %#v", status, appearance)
	}
	if !env.fake.hasCall("adb", "shell", "cmd", "uimode", "night", "yes") {
		t.Fatalf("missing appearance call: %#v", env.fake.snapshotCalls())
	}
	status, loc := env.requestJSON("POST", "/api/sessions/"+sessionID+"/location", map[string]any{"latitude": 37.7749, "longitude": -122.4194})
	if status != 200 || loc["ok"] != true {
		t.Fatalf("location = %d %#v", status, loc)
	}
	if !env.fake.hasCall("adb", "emu", "geo", "fix", "-122.4194", "37.7749") {
		t.Fatalf("missing location call: %#v", env.fake.snapshotCalls())
	}
	status, pushUnsupported := env.requestJSON("POST", "/api/sessions/"+sessionID+"/push", map[string]any{
		"payload": map[string]any{"aps": map[string]any{"alert": "hi"}},
	})
	if status != 502 || pushUnsupported["code"] != "PUSH_UNSUPPORTED" {
		t.Fatalf("android push = %d %#v", status, pushUnsupported)
	}

	// iOS primitives: appearance/location/push and clear-data (privacy + container lookup).
	iosStatus, iosCreated := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "ios", "templateId": "iPhone 17 Pro", "name": "ios-primitives", "record": false,
	})
	if iosStatus != 201 {
		t.Fatalf("create ios session = %d %#v", iosStatus, iosCreated)
	}
	iosID := iosCreated["id"].(string)
	status, _ = env.requestJSON("POST", "/api/sessions/"+iosID+"/appearance", map[string]any{"appearance": "light"})
	if status != 200 || !env.fake.hasCall("xcrun", "simctl", "ui", createdUDID(env, iosID), "appearance", "light") {
		t.Fatalf("ios appearance = %d calls=%#v", status, env.fake.snapshotCalls())
	}
	status, _ = env.requestJSON("POST", "/api/sessions/"+iosID+"/location", map[string]any{"latitude": 1.5, "longitude": 2.5})
	if status != 200 || !env.fake.hasCall("xcrun", "simctl", "location", createdUDID(env, iosID), "set", "1.5,2.5") {
		t.Fatalf("ios location = %d calls=%#v", status, env.fake.snapshotCalls())
	}
	status, push := env.requestJSON("POST", "/api/sessions/"+iosID+"/push", map[string]any{
		"bundleId": "com.example.app",
		"payload":  map[string]any{"aps": map[string]any{"alert": "hi"}},
	})
	if status != 200 || push["ok"] != true {
		t.Fatalf("ios push = %d %#v", status, push)
	}
	status, _ = env.requestJSON("POST", "/api/sessions/"+iosID+"/clear-data", map[string]any{"app": "com.example.app"})
	if status != 200 || !env.fake.hasCall("xcrun", "simctl", "privacy", createdUDID(env, iosID), "reset", "all", "com.example.app") {
		t.Fatalf("ios clear-data = %d calls=%#v", status, env.fake.snapshotCalls())
	}
}

func createdUDID(env *testServerEnv, sessionID string) string {
	session, _ := env.manager.GetSession(sessionID)
	if session == nil {
		return ""
	}
	return session.Device.UDID
}

func TestActiveRecordingLogsNDJSON(t *testing.T) {
	dir := t.TempDir()
	recordingsDir := filepath.Join(dir, "recordings")
	ffmpeg := ""
	rec, err := StartActiveRecording(StartActiveRecordingOptions{
		RecordingsDir: recordingsDir,
		ID:            "rec_logs",
		SessionID:     "rec_logs",
		Platform:      "ios",
		FfmpegCommand: &ffmpeg,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(recordingsDir, "rec_logs", RecordingLogsFile)); err != nil {
		t.Fatalf("logs.ndjson missing after initialize: %v", err)
	}
	rec.AppendLog(DeviceLogEntry{Ts: "2026-01-01T00:00:00Z", Level: "info", Tag: "App", Message: "started"})
	rec.AppendLog(DeviceLogEntry{Ts: "2026-01-01T00:00:01Z", Level: "error", Tag: "App", Message: "boom"})
	if _, err := rec.Finalize(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(recordingsDir, "rec_logs", RecordingLogsFile))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("logs.ndjson lines = %q", data)
	}
	var entry DeviceLogEntry
	if err := json.Unmarshal([]byte(lines[1]), &entry); err != nil || entry.Message != "boom" || entry.Level != "error" {
		t.Fatalf("log entry = %#v err=%v", entry, err)
	}
}

func TestActiveRecordingLogsNDJSONCap(t *testing.T) {
	t.Setenv("MOTE_MAX_LOG_BYTES", "250")
	dir := t.TempDir()
	recordingsDir := filepath.Join(dir, "recordings")
	ffmpeg := ""
	rec, err := StartActiveRecording(StartActiveRecordingOptions{
		RecordingsDir: recordingsDir,
		ID:            "rec_logs_cap",
		SessionID:     "rec_logs_cap",
		Platform:      "ios",
		FfmpegCommand: &ffmpeg,
	})
	if err != nil {
		t.Fatal(err)
	}
	payload := strings.Repeat("x", 60)
	for i := 0; i < 10; i++ {
		rec.AppendLog(DeviceLogEntry{Ts: "2026-01-01T00:00:00Z", Level: "info", Tag: "App", Message: payload})
	}
	if _, err := rec.Finalize(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(recordingsDir, "rec_logs_cap", RecordingLogsFile))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) < 2 || len(lines) >= 10 {
		t.Fatalf("expected truncation before 10 lines, got %d lines: %q", len(lines), data)
	}
	var last DeviceLogEntry
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil {
		t.Fatalf("failed to parse final truncation line %q: %v", lines[len(lines)-1], err)
	}
	if last.Level != "warn" || !strings.HasPrefix(last.Message, "[mote] log capture truncated at ") {
		t.Fatalf("unexpected truncation notice: %#v", last)
	}
	if got := formatLogCapLimit(DefaultMaxLogBytes); got != "5 MB" {
		t.Fatalf("formatLogCapLimit(DefaultMaxLogBytes) = %q, want %q", got, "5 MB")
	}
}

func TestAutoScreenshotsOnErrorAndAction(t *testing.T) {
	env := setupTestEnv(t)
	status, created := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "android", "templateId": "Pixel_8_API_36", "name": "auto-shots", "record": false, "autoScreenshots": "on-error",
	})
	if status != 201 {
		t.Fatalf("create = %d %#v", status, created)
	}
	sessionID := created["id"].(string)
	status, _ = env.requestJSON("POST", "/api/sessions/"+sessionID+"/input", map[string]any{"type": "tap", "selector": "Missing"})
	if status != 400 {
		t.Fatalf("expected failed input, got %d", status)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		screenshots, _ := env.manager.Screenshots(sessionID)
		if len(screenshots) >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("auto screenshot was not captured for on-error")
		}
		time.Sleep(20 * time.Millisecond)
	}

	status, offSession := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "android", "templateId": "Pixel_8_API_36", "name": "auto-off", "record": false, "autoScreenshots": "off",
	})
	if status != 201 {
		t.Fatalf("create off = %d %#v", status, offSession)
	}
	offID := offSession["id"].(string)
	status, _ = env.requestJSON("POST", "/api/sessions/"+offID+"/input", map[string]any{"type": "tap", "selector": "Missing"})
	if status != 400 {
		t.Fatalf("expected failed input off, got %d", status)
	}
	time.Sleep(150 * time.Millisecond)
	screenshots, _ := env.manager.Screenshots(offID)
	if len(screenshots) != 0 {
		t.Fatalf("autoScreenshots=off captured %d screenshots", len(screenshots))
	}

	status, actionSession := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "android", "templateId": "Pixel_8_API_36", "name": "auto-action", "record": false, "autoScreenshots": "on-action",
	})
	if status != 201 {
		t.Fatalf("create on-action = %d %#v", status, actionSession)
	}
	actionID := actionSession["id"].(string)
	status, _ = env.requestJSON("POST", "/api/sessions/"+actionID+"/input", map[string]any{"type": "tap", "selector": "Continue"})
	if status != 200 {
		t.Fatalf("expected successful input, got %d", status)
	}
	deadline = time.Now().Add(2 * time.Second)
	for {
		screenshots, _ := env.manager.Screenshots(actionID)
		if len(screenshots) >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("auto screenshot was not captured for on-action")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
