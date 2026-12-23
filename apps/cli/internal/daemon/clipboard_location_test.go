package daemon

import (
	"testing"
)

type clipboardStubRunner struct {
	*fakeRunner
	iosText     string
	androidText string
}

func (r *clipboardStubRunner) Run(command string, args []string, options CommandOptions) (CommandOutput, error) {
	if command == "xcrun" && len(args) == 3 && args[0] == "simctl" && args[1] == "pbpaste" {
		r.addCall(command, args)
		return CommandOutput{StdoutText: r.iosText}, nil
	}
	if command == "adb" && len(args) == 6 && args[2] == "shell" && args[3] == "cmd" && args[4] == "clipboard" && args[5] == "get" {
		r.addCall(command, args)
		return CommandOutput{StdoutText: r.androidText + "\n"}, nil
	}
	return r.fakeRunner.Run(command, args, options)
}

func TestDeviceDriverClipboardAndLocationCommands(t *testing.T) {
	fake := &clipboardStubRunner{
		fakeRunner:  newFakeRunner(),
		iosText:     "copied-ios",
		androidText: "copied-android",
	}
	driver := NewDeviceDriver(nil, fake)

	// iOS clipboard get/set
	gotIOS, err := driver.GetClipboard(ClipboardParams{Platform: "ios", UDID: "UDID-IOS"})
	if err != nil || gotIOS != "copied-ios" {
		t.Fatalf("iOS GetClipboard = %q err=%v", gotIOS, err)
	}
	if !fake.hasCall("xcrun", "simctl", "pbpaste", "UDID-IOS") {
		t.Fatalf("missing iOS pbpaste call: %#v", fake.snapshotCalls())
	}
	if err := driver.SetClipboard(ClipboardParams{Platform: "ios", UDID: "UDID-IOS", Text: "hello ios"}); err != nil {
		t.Fatalf("iOS SetClipboard error: %v", err)
	}
	if !fake.hasCall("xcrun", "simctl", "pbcopy", "UDID-IOS") {
		t.Fatalf("missing iOS pbcopy call: %#v", fake.snapshotCalls())
	}
	inputs := fake.snapshotRunWithInputs()
	if len(inputs) == 0 || string(inputs[0]) != "hello ios" {
		t.Fatalf("expected pbcopy stdin %q, got %#v", "hello ios", inputs)
	}

	// Android clipboard get/set
	gotAndroid, err := driver.GetClipboard(ClipboardParams{Platform: "android", Serial: "emulator-5554"})
	if err != nil || gotAndroid != "copied-android" {
		t.Fatalf("Android GetClipboard = %q err=%v", gotAndroid, err)
	}
	if !fake.hasCall("adb", "-s", "emulator-5554", "shell", "cmd", "clipboard", "get") {
		t.Fatalf("missing Android clipboard get call: %#v", fake.snapshotCalls())
	}
	if err := driver.SetClipboard(ClipboardParams{Platform: "android", Serial: "emulator-5554", Text: "hello android"}); err != nil {
		t.Fatalf("Android SetClipboard error: %v", err)
	}
	if !fake.hasCall("adb", "-s", "emulator-5554", "shell", "cmd", "clipboard", "set", "'hello android'") {
		t.Fatalf("missing Android clipboard set call: %#v", fake.snapshotCalls())
	}

	// iOS location set
	if err := driver.SetLocation(LocationParams{Platform: "ios", UDID: "UDID-IOS", Latitude: 35.6586, Longitude: 139.7454}); err != nil {
		t.Fatalf("iOS SetLocation error: %v", err)
	}
	if !fake.hasCall("xcrun", "simctl", "location", "UDID-IOS", "set", "35.6586,139.7454") {
		t.Fatalf("missing iOS location call: %#v", fake.snapshotCalls())
	}

	// Android location set: MUST pass <lng> <lat>
	if err := driver.SetLocation(LocationParams{Platform: "android", Serial: "emulator-5554", Latitude: 35.6586, Longitude: 139.7454}); err != nil {
		t.Fatalf("Android SetLocation error: %v", err)
	}
	if !fake.hasCall("adb", "-s", "emulator-5554", "emu", "geo", "fix", "139.7454", "35.6586") {
		t.Fatalf("missing Android geo fix <lng> <lat> call: %#v", fake.snapshotCalls())
	}
}

func TestClipboardAndLocationAPIBridge(t *testing.T) {
	env := setupTestEnv(t)
	status, created := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "ios", "templateId": "iPhone 17 Pro", "name": "clip-loc-ios", "record": false,
	})
	if status != 201 {
		t.Fatalf("create iOS session = %d %#v", status, created)
	}
	iosID := created["id"].(string)

	// GET clipboard
	status, got := env.requestJSON("GET", "/api/sessions/"+iosID+"/clipboard", nil)
	if status != 200 || got["ok"] != true || got["sessionId"] != iosID {
		t.Fatalf("iOS GET clipboard = %d %#v", status, got)
	}

	// POST clipboard
	status, setResp := env.requestJSON("POST", "/api/sessions/"+iosID+"/clipboard", map[string]any{"text": "new text"})
	if status != 200 || setResp["ok"] != true || setResp["sessionId"] != iosID {
		t.Fatalf("iOS POST clipboard = %d %#v", status, setResp)
	}

	// POST clipboard missing text -> 400
	status, badClip := env.requestJSON("POST", "/api/sessions/"+iosID+"/clipboard", map[string]any{})
	if status != 400 {
		t.Fatalf("iOS POST clipboard missing text = %d %#v", status, badClip)
	}

	// POST location valid
	status, locResp := env.requestJSON("POST", "/api/sessions/"+iosID+"/location", map[string]any{"lat": 35.6586, "lng": 139.7454})
	if status != 200 || locResp["ok"] != true || locResp["sessionId"] != iosID || locResp["lat"] != 35.6586 || locResp["lng"] != 139.7454 {
		t.Fatalf("iOS POST location = %d %#v", status, locResp)
	}

	// POST location out of range -> 400
	status, badLat := env.requestJSON("POST", "/api/sessions/"+iosID+"/location", map[string]any{"lat": 91, "lng": 0})
	if status != 400 {
		t.Fatalf("invalid lat = %d %#v", status, badLat)
	}
	status, badLng := env.requestJSON("POST", "/api/sessions/"+iosID+"/location", map[string]any{"lat": 0, "lng": -181})
	if status != 400 {
		t.Fatalf("invalid lng = %d %#v", status, badLng)
	}

	// Verify activity recording
	activity, err := env.manager.Activity(iosID)
	if err != nil {
		t.Fatalf("activity error: %v", err)
	}
	seenClip, seenLoc := false, false
	for _, entry := range activity {
		if entry.Kind == "clipboard" && entry.Command == "clipboard" && entry.Status == "ok" {
			seenClip = true
		}
		if entry.Kind == "location" && entry.Command == "location" && entry.Status == "ok" {
			seenLoc = true
		}
	}
	if !seenClip || !seenLoc {
		t.Fatalf("expected clipboard (%v) and location (%v) activity entries, got %#v", seenClip, seenLoc, activity)
	}

	// Android session checks
	status, createdAndroid := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "android", "templateId": "Pixel_8_API_36", "name": "clip-loc-android", "record": false,
	})
	if status != 201 {
		t.Fatalf("create Android session = %d %#v", status, createdAndroid)
	}
	androidID := createdAndroid["id"].(string)

	status, gotAndroid := env.requestJSON("GET", "/api/sessions/"+androidID+"/clipboard", nil)
	if status != 200 || gotAndroid["ok"] != true {
		t.Fatalf("Android GET clipboard = %d %#v", status, gotAndroid)
	}
	status, _ = env.requestJSON("POST", "/api/sessions/"+androidID+"/location", map[string]any{"lat": 37.7749, "lng": -122.4194})
	if status != 200 {
		t.Fatalf("Android POST location = %d", status)
	}
	if !env.fake.hasCall("adb", "-s", "emulator-5554", "emu", "geo", "fix", "-122.4194", "37.7749") {
		t.Fatalf("missing Android geo fix <lng> <lat> call: %#v", env.fake.snapshotCalls())
	}
}
