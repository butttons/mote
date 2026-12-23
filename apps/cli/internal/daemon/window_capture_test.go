package daemon

import (
	"bytes"
	"strings"
	"testing"
)

func TestIosWindowCaptureUsesHelperWithTitleAndOut(t *testing.T) {
	fake := newFakeRunner()
	driver := NewDeviceDriver(&Config{}, fake, DeviceDriverOptions{
		NativeIosScreenshot:           testBoolPtr(false),
		ResolveIosWindowCaptureHelper: func() string { return "ios-window-capture" },
	})
	data, devErr := driver.CaptureScreenshot(CaptureScreenshotParams{
		Platform:   "ios",
		UDID:       "UDID-123",
		DeviceName: "iPhone 17 Pro",
		Window:     true,
	})
	if devErr != nil {
		t.Fatalf("window screenshot error: %v", devErr)
	}
	if len(data) < 24 || string(data[:4]) != "\x89PNG" {
		t.Fatalf("window screenshot wasn't PNG: len=%d", len(data))
	}
	wantPNG := makeTestPNG(1206, 2622)
	if !bytes.Equal(data, wantPNG) {
		t.Fatalf("window screenshot bytes differ from fake helper output")
	}

	var windowCall *fakeCall
	for _, call := range fake.snapshotCalls() {
		if call.Command == "ios-window-capture" {
			c := call
			windowCall = &c
			break
		}
	}
	if windowCall == nil {
		t.Fatalf("ios-window-capture was not invoked: %#v", fake.snapshotCalls())
	}
	joined := strings.Join(windowCall.Args, " ")
	if !strings.Contains(joined, "--title iPhone 17 Pro") || !strings.Contains(joined, "--out ") {
		t.Fatalf("window capture args = %#v", windowCall.Args)
	}
}

func TestIosWindowCaptureErrorsWhenHelperUnavailable(t *testing.T) {
	fake := newFakeRunner()
	driver := NewDeviceDriver(&Config{}, fake, DeviceDriverOptions{
		NativeIosScreenshot:           testBoolPtr(false),
		ResolveIosWindowCaptureHelper: func() string { return "" },
	})
	_, devErr := driver.CaptureScreenshot(CaptureScreenshotParams{
		Platform:   "ios",
		UDID:       "UDID-123",
		DeviceName: "iPhone 17 Pro",
		Window:     true,
	})
	if devErr == nil || devErr.Code != "SCREENSHOT_FAILED" || !strings.Contains(devErr.Message, "ios-window-capture") {
		t.Fatalf("unavailable helper error = %#v", devErr)
	}
}

func TestScreenshotEndpointWindowFlag(t *testing.T) {
	env := setupTestEnv(t, testServerOptions{
		resolveWindowCaptureHelper: func() string { return "ios-window-capture" },
	})
	status, created := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "ios", "templateId": "iPhone 16", "name": "window-shot",
	})
	if status != 201 {
		t.Fatalf("create session = %d %#v", status, created)
	}
	sessionID := created["id"].(string)

	status, shot := env.requestJSON("POST", "/api/sessions/"+sessionID+"/screenshot", map[string]any{"window": true})
	if status != 200 {
		t.Fatalf("window screenshot = %d %#v", status, shot)
	}
	if shot["width"].(float64) != 1206 || shot["height"].(float64) != 2622 {
		t.Fatalf("window screenshot dimensions = %#v", shot)
	}
	found := false
	for _, call := range env.fake.snapshotCalls() {
		if call.Command != "ios-window-capture" {
			continue
		}
		joined := strings.Join(call.Args, " ")
		if strings.Contains(joined, "--title iPhone 16") && strings.Contains(joined, "--out ") {
			found = true
		}
	}
	if !found {
		t.Fatalf("ios-window-capture call missing or wrong title: %#v", env.fake.snapshotCalls())
	}

	status, invalid := env.requestJSON("POST", "/api/sessions/"+sessionID+"/screenshot", map[string]any{"window": "yes"})
	if status != 400 || invalid["code"] != "INVALID_REQUEST" {
		t.Fatalf("invalid window body = %d %#v", status, invalid)
	}
}
