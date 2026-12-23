package daemon

import (
	"testing"
)

func TestDeviceDriverBiometricCommands(t *testing.T) {
	fake := newFakeRunner()
	driver := NewDeviceDriver(nil, fake)

	if err := driver.Biometric(BiometricParams{Platform: "ios", UDID: "UDID-IOS", Action: "match"}); err != nil {
		t.Fatalf("iOS biometric match error: %v", err)
	}
	if !fake.hasCall("xcrun", "simctl", "spawn", "UDID-IOS", "notifyutil", "-p", "com.apple.BiometricKit_Sim.fingerTouch.match") {
		t.Fatalf("missing iOS match command: %#v", fake.snapshotCalls())
	}
	if err := driver.Biometric(BiometricParams{Platform: "ios", UDID: "UDID-IOS", Action: "FAIL"}); err != nil {
		t.Fatalf("iOS biometric fail error: %v", err)
	}
	if !fake.hasCall("xcrun", "simctl", "spawn", "UDID-IOS", "notifyutil", "-p", "com.apple.BiometricKit_Sim.fingerTouch.nomatch") {
		t.Fatalf("missing iOS nomatch command: %#v", fake.snapshotCalls())
	}
	if err := driver.Biometric(BiometricParams{Platform: "ios", DeviceID: "UDID-FALLBACK", Action: "match"}); err != nil {
		t.Fatalf("iOS biometric deviceId fallback error: %v", err)
	}
	if !fake.hasCall("xcrun", "simctl", "spawn", "UDID-FALLBACK", "notifyutil", "-p", "com.apple.BiometricKit_Sim.fingerTouch.match") {
		t.Fatalf("missing iOS deviceId fallback command: %#v", fake.snapshotCalls())
	}

	if err := driver.Biometric(BiometricParams{Platform: "android", Serial: "emulator-5554", Action: "match"}); err != nil {
		t.Fatalf("Android biometric match error: %v", err)
	}
	if !fake.hasCall("adb", "-s", "emulator-5554", "emu", "finger", "touch", "1") {
		t.Fatalf("missing Android match command: %#v", fake.snapshotCalls())
	}
	if err := driver.Biometric(BiometricParams{Platform: "android", DeviceID: "emulator-5556", Action: "fail"}); err != nil {
		t.Fatalf("Android biometric fail error: %v", err)
	}
	if !fake.hasCall("adb", "-s", "emulator-5556", "emu", "finger", "touch", "2") {
		t.Fatalf("missing Android nomatch command: %#v", fake.snapshotCalls())
	}

	if err := driver.Biometric(BiometricParams{Platform: "ios", UDID: "UDID-IOS", Action: "maybe"}); err == nil || err.Code != "INVALID_REQUEST" {
		t.Fatalf("invalid action error = %#v", err)
	}
	if err := driver.Biometric(BiometricParams{Platform: "windows", Action: "match"}); err == nil || err.Code != "BIOMETRIC_FAILED" {
		t.Fatalf("unsupported platform error = %#v", err)
	}
	noAdb := newFakeRunner()
	noAdb.setAvailable("adb", false)
	noAdbDriver := NewDeviceDriver(nil, noAdb)
	if err := noAdbDriver.Biometric(BiometricParams{Platform: "android", Serial: "emulator-5554", Action: "match"}); err == nil || err.Code != "BIOMETRIC_FAILED" {
		t.Fatalf("missing adb error = %#v", err)
	}
}

func TestBiometricAPIBridge(t *testing.T) {
	env := setupTestEnv(t)
	status, created := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "ios", "templateId": "iPhone 17 Pro", "name": "biometric-ios", "record": false,
	})
	if status != 201 {
		t.Fatalf("create iOS session = %d %#v", status, created)
	}
	iosID := created["id"].(string)
	udid := createdUDID(env, iosID)

	status, matched := env.requestJSON("POST", "/api/sessions/"+iosID+"/biometric", map[string]any{"action": "match"})
	if status != 200 || matched["ok"] != true || matched["sessionId"] != iosID || matched["action"] != "match" || matched["platform"] != "ios" {
		t.Fatalf("iOS biometric match = %d %#v", status, matched)
	}
	if !env.fake.hasCall("xcrun", "simctl", "spawn", udid, "notifyutil", "-p", "com.apple.BiometricKit_Sim.fingerTouch.match") {
		t.Fatalf("missing iOS match call: %#v", env.fake.snapshotCalls())
	}
	status, failed := env.requestJSON("POST", "/api/sessions/"+iosID+"/biometric", map[string]any{"action": "fail"})
	if status != 200 || failed["ok"] != true || failed["action"] != "fail" {
		t.Fatalf("iOS biometric fail = %d %#v", status, failed)
	}
	if !env.fake.hasCall("xcrun", "simctl", "spawn", udid, "notifyutil", "-p", "com.apple.BiometricKit_Sim.fingerTouch.nomatch") {
		t.Fatalf("missing iOS nomatch call: %#v", env.fake.snapshotCalls())
	}

	activity, activityErr := env.manager.Activity(iosID)
	if activityErr != nil {
		t.Fatalf("activity error: %v", activityErr)
	}
	seenMatch, seenFail := false, false
	for _, entry := range activity {
		if entry.Command == "biometric" && entry.Status == "ok" && entry.Args == "match" {
			seenMatch = true
		}
		if entry.Command == "biometric" && entry.Status == "ok" && entry.Args == "fail" {
			seenFail = true
		}
	}
	if !seenMatch || !seenFail {
		t.Fatalf("biometric activity match=%v fail=%v entries=%#v", seenMatch, seenFail, activity)
	}

	status, invalid := env.requestJSON("POST", "/api/sessions/"+iosID+"/biometric", map[string]any{"action": "maybe"})
	if status != 400 || invalid["code"] != "INVALID_REQUEST" {
		t.Fatalf("invalid biometric action = %d %#v", status, invalid)
	}
	status, missingAction := env.requestJSON("POST", "/api/sessions/"+iosID+"/biometric", map[string]any{})
	if status != 400 || missingAction["code"] != "INVALID_REQUEST" {
		t.Fatalf("missing biometric action = %d %#v", status, missingAction)
	}
	status, missingSession := env.requestJSON("POST", "/api/sessions/sess_missing/biometric", map[string]any{"action": "match"})
	if status != 404 || missingSession["code"] != "SESSION_NOT_FOUND" {
		t.Fatalf("unknown session biometric = %d %#v", status, missingSession)
	}

	// Android match/fail and failure fallback.
	status, androidCreated := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "android", "templateId": "Pixel_8_API_36", "name": "biometric-android", "record": false,
	})
	if status != 201 {
		t.Fatalf("create Android session = %d %#v", status, androidCreated)
	}
	androidID := androidCreated["id"].(string)
	androidSession, sessionErr := env.manager.GetSession(androidID)
	if sessionErr != nil {
		t.Fatalf("get Android session: %v", sessionErr)
	}
	androidSerial := androidSession.Device.UDID
	status, androidMatch := env.requestJSON("POST", "/api/sessions/"+androidID+"/biometric", map[string]any{"action": "match"})
	if status != 200 || androidMatch["ok"] != true || androidMatch["platform"] != "android" {
		t.Fatalf("Android biometric match = %d %#v", status, androidMatch)
	}
	if !env.fake.hasCall("adb", "-s", androidSerial, "emu", "finger", "touch", "1") {
		t.Fatalf("missing Android match call: %#v", env.fake.snapshotCalls())
	}
	status, androidFail := env.requestJSON("POST", "/api/sessions/"+androidID+"/biometric", map[string]any{"action": "fail"})
	if status != 200 || androidFail["ok"] != true {
		t.Fatalf("Android biometric fail = %d %#v", status, androidFail)
	}
	if !env.fake.hasCall("adb", "-s", androidSerial, "emu", "finger", "touch", "2") {
		t.Fatalf("missing Android nomatch call: %#v", env.fake.snapshotCalls())
	}

	env.fake.setAvailable("adb", false)
	status, driverFailed := env.requestJSON("POST", "/api/sessions/"+androidID+"/biometric", map[string]any{"action": "match"})
	if status != 502 || driverFailed["code"] != "BIOMETRIC_FAILED" {
		t.Fatalf("Android biometric failure = %d %#v", status, driverFailed)
	}

	// Stopped sessions reject biometric operations.
	if _, stopErr := env.manager.StopSession(iosID); stopErr != nil {
		t.Fatalf("stop iOS session: %v", stopErr)
	}
	status, stopped := env.requestJSON("POST", "/api/sessions/"+iosID+"/biometric", map[string]any{"action": "match"})
	if status != 409 || stopped["code"] != "SESSION_NOT_RUNNING" {
		t.Fatalf("biometric after stop = %d %#v", status, stopped)
	}
}
