package daemon

import (
	"testing"
)

func TestHealthAdvertisesDeviceOverridesCapability(t *testing.T) {
	env := setupTestEnv(t)
	status, health := env.requestJSON("GET", "/api/health", nil)
	if status != 200 {
		t.Fatalf("health status = %d body=%#v", status, health)
	}
	caps, ok := health["capabilities"].(map[string]any)
	if !ok {
		t.Fatalf("health capabilities missing: %#v", health)
	}
	if caps["deviceOverrides"] != true {
		t.Fatalf("capabilities.deviceOverrides = %#v", caps["deviceOverrides"])
	}
}

func TestDeviceDriverApplyOverrides(t *testing.T) {
	fake := newFakeRunner()
	driver := NewDeviceDriver(nil, fake)

	if err := driver.ApplyDeviceOverrides(DeviceOverridesParams{
		Platform: "ios",
		UDID:     "UDID-IOS",
		DeviceOverrides: DeviceOverrides{
			Appearance:       "dark",
			TextSize:         "xl",
			IncreaseContrast: "on",
			ReduceMotion:     "on",
			Location:         "37.7749,-122.4194",
		},
	}); err != nil {
		t.Fatalf("iOS overrides error: %v", err)
	}
	checks := [][]string{
		{"simctl", "ui", "UDID-IOS", "appearance", "dark"},
		{"simctl", "ui", "UDID-IOS", "content_size", "extra-large"},
		{"simctl", "ui", "UDID-IOS", "increase_contrast", "enabled"},
		{"simctl", "spawn", "UDID-IOS", "defaults", "write", "com.apple.Accessibility", "ReduceMotionEnabled", "-bool", "true"},
		{"simctl", "location", "UDID-IOS", "set", "37.7749,-122.4194"},
	}
	for _, call := range checks {
		if !fake.hasCall("xcrun", call...) {
			t.Fatalf("missing iOS call %v: %#v", call, fake.snapshotCalls())
		}
	}
	if err := driver.ApplyDeviceOverrides(DeviceOverridesParams{
		Platform:        "ios",
		DeviceID:        "UDID-FALLBACK",
		DeviceOverrides: DeviceOverrides{Appearance: "light", TextSize: "xxxl", IncreaseContrast: "off", ReduceMotion: "off", Location: "clear"},
	}); err != nil {
		t.Fatalf("iOS fallback overrides error: %v", err)
	}
	if !fake.hasCall("xcrun", "simctl", "ui", "UDID-FALLBACK", "content_size", "extra-extra-extra-large") ||
		!fake.hasCall("xcrun", "simctl", "ui", "UDID-FALLBACK", "increase_contrast", "disabled") ||
		!fake.hasCall("xcrun", "simctl", "spawn", "UDID-FALLBACK", "defaults", "write", "com.apple.Accessibility", "ReduceMotionEnabled", "-bool", "false") ||
		!fake.hasCall("xcrun", "simctl", "location", "UDID-FALLBACK", "clear") {
		t.Fatalf("missing iOS fallback calls: %#v", fake.snapshotCalls())
	}

	if err := driver.ApplyDeviceOverrides(DeviceOverridesParams{
		Platform:        "android",
		Serial:          "emulator-5554",
		DeviceOverrides: DeviceOverrides{Appearance: "light", TextSize: "xl", IncreaseContrast: "on", ReduceMotion: "on", Location: "37.7749,-122.4194"},
	}); err != nil {
		t.Fatalf("Android overrides error: %v", err)
	}
	androidChecks := [][]string{
		{"-s", "emulator-5554", "shell", "cmd", "uimode", "night", "no"},
		{"-s", "emulator-5554", "shell", "settings", "put", "system", "font_scale", "1.25"},
		{"-s", "emulator-5554", "shell", "settings", "put", "secure", "high_text_contrast_enabled", "1"},
		{"-s", "emulator-5554", "shell", "settings", "put", "global", "animator_duration_scale", "0"},
		{"-s", "emulator-5554", "emu", "geo", "fix", "-122.4194", "37.7749"},
	}
	for _, call := range androidChecks {
		if !fake.hasCall("adb", call...) {
			t.Fatalf("missing Android call %v: %#v", call, fake.snapshotCalls())
		}
	}
	if err := driver.ApplyDeviceOverrides(DeviceOverridesParams{
		Platform:        "android",
		Serial:          "emulator-5554",
		DeviceOverrides: DeviceOverrides{Appearance: "dark", TextSize: "xs", IncreaseContrast: "off", ReduceMotion: "off"},
	}); err != nil {
		t.Fatalf("Android alias overrides error: %v", err)
	}
	if !fake.hasCall("adb", "-s", "emulator-5554", "shell", "cmd", "uimode", "night", "yes") ||
		!fake.hasCall("adb", "-s", "emulator-5554", "shell", "settings", "put", "system", "font_scale", "0.8") ||
		!fake.hasCall("adb", "-s", "emulator-5554", "shell", "settings", "put", "secure", "high_text_contrast_enabled", "0") ||
		!fake.hasCall("adb", "-s", "emulator-5554", "shell", "settings", "put", "global", "animator_duration_scale", "1") {
		t.Fatalf("missing Android alias calls: %#v", fake.snapshotCalls())
	}
	if err := driver.ApplyDeviceOverrides(DeviceOverridesParams{
		Platform:        "android",
		Serial:          "emulator-5554",
		DeviceOverrides: DeviceOverrides{TextSize: "1.3"},
	}); err != nil {
		t.Fatalf("Android raw text size error: %v", err)
	}
	if !fake.hasCall("adb", "-s", "emulator-5554", "shell", "settings", "put", "system", "font_scale", "1.3") {
		t.Fatalf("missing raw font_scale call: %#v", fake.snapshotCalls())
	}

	if err := driver.ApplyDeviceOverrides(DeviceOverridesParams{Platform: "ios", UDID: "UDID-IOS"}); err == nil || err.Code != "INVALID_REQUEST" {
		t.Fatalf("empty overrides error = %#v", err)
	}
	if err := driver.ApplyDeviceOverrides(DeviceOverridesParams{Platform: "ios", UDID: "UDID-IOS", DeviceOverrides: DeviceOverrides{Appearance: "blue"}}); err == nil || err.Code != "INVALID_REQUEST" {
		t.Fatalf("bad appearance error = %#v", err)
	}
	if err := driver.ApplyDeviceOverrides(DeviceOverridesParams{Platform: "ios", UDID: "UDID-IOS", DeviceOverrides: DeviceOverrides{IncreaseContrast: "maybe"}}); err == nil || err.Code != "INVALID_REQUEST" {
		t.Fatalf("bad on/off error = %#v", err)
	}
	if err := driver.ApplyDeviceOverrides(DeviceOverridesParams{Platform: "ios", UDID: "UDID-IOS", DeviceOverrides: DeviceOverrides{Location: "1,2,3"}}); err == nil || err.Code != "INVALID_REQUEST" {
		t.Fatalf("bad location error = %#v", err)
	}
	if err := driver.ApplyDeviceOverrides(DeviceOverridesParams{Platform: "android", Serial: "emulator-5554", DeviceOverrides: DeviceOverrides{TextSize: "huge"}}); err == nil || err.Code != "INVALID_REQUEST" {
		t.Fatalf("bad android text size error = %#v", err)
	}
	if err := driver.ApplyDeviceOverrides(DeviceOverridesParams{Platform: "android", Serial: "emulator-5554", DeviceOverrides: DeviceOverrides{Location: "clear"}}); err == nil || err.Code != "DEVICE_OVERRIDE_FAILED" {
		t.Fatalf("android clear location error = %#v", err)
	}
	if err := driver.ApplyDeviceOverrides(DeviceOverridesParams{Platform: "windows", DeviceOverrides: DeviceOverrides{Appearance: "dark"}}); err == nil || err.Code != "DEVICE_OVERRIDE_FAILED" {
		t.Fatalf("unsupported platform error = %#v", err)
	}
	noAdb := newFakeRunner()
	noAdb.setAvailable("adb", false)
	noAdbDriver := NewDeviceDriver(nil, noAdb)
	if err := noAdbDriver.ApplyDeviceOverrides(DeviceOverridesParams{Platform: "android", Serial: "emulator-5554", DeviceOverrides: DeviceOverrides{Appearance: "dark"}}); err == nil || err.Code != "DEVICE_OVERRIDE_FAILED" {
		t.Fatalf("missing adb error = %#v", err)
	}
}

func TestDeviceOverridesAPIBridge(t *testing.T) {
	env := setupTestEnv(t)
	status, created := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "ios", "templateId": "iPhone 17 Pro", "name": "device-ios", "record": false,
	})
	if status != 201 {
		t.Fatalf("create iOS session = %d %#v", status, created)
	}
	iosID := created["id"].(string)
	udid := createdUDID(env, iosID)
	status, body := env.requestJSON("POST", "/api/sessions/"+iosID+"/device", map[string]any{
		"appearance":       "dark",
		"textSize":         "xxl",
		"increaseContrast": "on",
		"reduceMotion":     "on",
		"location":         "37.7749,-122.4194",
	})
	if status != 200 || body["ok"] != true || body["sessionId"] != iosID || body["platform"] != "ios" ||
		body["appearance"] != "dark" || body["textSize"] != "xxl" || body["increaseContrast"] != "on" || body["reduceMotion"] != "on" {
		t.Fatalf("iOS device overrides = %d %#v", status, body)
	}
	for _, call := range [][]string{
		{"simctl", "ui", udid, "appearance", "dark"},
		{"simctl", "ui", udid, "content_size", "extra-extra-large"},
		{"simctl", "ui", udid, "increase_contrast", "enabled"},
		{"simctl", "spawn", udid, "defaults", "write", "com.apple.Accessibility", "ReduceMotionEnabled", "-bool", "true"},
		{"simctl", "location", udid, "set", "37.7749,-122.4194"},
	} {
		if !env.fake.hasCall("xcrun", call...) {
			t.Fatalf("missing iOS call %v: %#v", call, env.fake.snapshotCalls())
		}
	}
	activity, activityErr := env.manager.Activity(iosID)
	if activityErr != nil {
		t.Fatalf("activity error: %v", activityErr)
	}
	seenDevice := false
	for _, entry := range activity {
		if entry.Command == "device" && entry.Status == "ok" {
			seenDevice = true
		}
	}
	if !seenDevice {
		t.Fatalf("missing device activity: %#v", activity)
	}

	status, androidCreated := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "android", "templateId": "Pixel_8_API_36", "name": "device-android", "record": false,
	})
	if status != 201 {
		t.Fatalf("create Android session = %d %#v", status, androidCreated)
	}
	androidID := androidCreated["id"].(string)
	androidSession, sessionErr := env.manager.GetSession(androidID)
	if sessionErr != nil {
		t.Fatalf("get Android session: %v", sessionErr)
	}
	serial := androidSession.Device.UDID
	status, body = env.requestJSON("POST", "/api/sessions/"+androidID+"/device", map[string]any{
		"appearance":       "light",
		"textSize":         "l",
		"increaseContrast": "off",
		"reduceMotion":     "on",
		"location":         "1.5,2.5",
	})
	if status != 200 || body["ok"] != true || body["platform"] != "android" {
		t.Fatalf("Android device overrides = %d %#v", status, body)
	}
	if !env.fake.hasCall("adb", "-s", serial, "shell", "cmd", "uimode", "night", "no") ||
		!env.fake.hasCall("adb", "-s", serial, "shell", "settings", "put", "system", "font_scale", "1.1") ||
		!env.fake.hasCall("adb", "-s", serial, "shell", "settings", "put", "secure", "high_text_contrast_enabled", "0") ||
		!env.fake.hasCall("adb", "-s", serial, "shell", "settings", "put", "global", "animator_duration_scale", "0") ||
		!env.fake.hasCall("adb", "-s", serial, "emu", "geo", "fix", "2.5", "1.5") {
		t.Fatalf("missing Android override calls: %#v", env.fake.snapshotCalls())
	}

	status, empty := env.requestJSON("POST", "/api/sessions/"+iosID+"/device", map[string]any{})
	if status != 400 || empty["code"] != "INVALID_REQUEST" {
		t.Fatalf("empty device overrides = %d %#v", status, empty)
	}
	status, invalid := env.requestJSON("POST", "/api/sessions/"+iosID+"/device", map[string]any{"textSize": "nonsense"})
	if status != 400 || invalid["code"] != "INVALID_REQUEST" {
		t.Fatalf("invalid iOS text size = %d %#v", status, invalid)
	}
	status, missing := env.requestJSON("POST", "/api/sessions/sess_missing/device", map[string]any{"appearance": "dark"})
	if status != 404 || missing["code"] != "SESSION_NOT_FOUND" {
		t.Fatalf("unknown session device = %d %#v", status, missing)
	}
	if _, stopErr := env.manager.StopSession(iosID); stopErr != nil {
		t.Fatalf("stop iOS session: %v", stopErr)
	}
	status, stopped := env.requestJSON("POST", "/api/sessions/"+iosID+"/device", map[string]any{"appearance": "dark"})
	if status != 409 || stopped["code"] != "SESSION_NOT_RUNNING" {
		t.Fatalf("device after stop = %d %#v", status, stopped)
	}
	env.fake.setAvailable("adb", false)
	status, failed := env.requestJSON("POST", "/api/sessions/"+androidID+"/device", map[string]any{"appearance": "dark"})
	if status != 502 || failed["code"] != "DEVICE_OVERRIDE_FAILED" {
		t.Fatalf("Android device override failure = %d %#v", status, failed)
	}
}
