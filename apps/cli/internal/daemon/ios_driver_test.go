package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeExecutableScript(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o755); err != nil {
		t.Fatalf("write script %s: %v", path, err)
	}
}

type iosDriverMockSetup struct {
	script string
	log    string
}

func setupIosDriverMock(t *testing.T, crashOnce bool) iosDriverMockSetup {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "ios-driver-mock.sh")
	logPath := filepath.Join(dir, "ios-driver-mock.log")
	writeExecutableScript(t, scriptPath, "#!/bin/sh\nexec \"$MOTE_IOS_DRIVER_MOCK_BIN\" -test.run='^TestIosDriverMockProcess$' \"$@\"\n")
	t.Setenv("MOTE_IOS_DRIVER_MOCK", "1")
	t.Setenv("MOTE_IOS_DRIVER_MOCK_BIN", bin)
	t.Setenv("MOTE_IOS_DRIVER_MOCK_LOG", logPath)
	if crashOnce {
		t.Setenv("MOTE_IOS_DRIVER_MOCK_CRASH_FILE", filepath.Join(dir, "crash-once"))
	} else {
		t.Setenv("MOTE_IOS_DRIVER_MOCK_CRASH_FILE", "")
	}
	return iosDriverMockSetup{script: scriptPath, log: logPath}
}

func setupBrokenIosDriverHelper(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "broken-ios-driver.sh")
	writeExecutableScript(t, path, "#!/bin/sh\nexit 1\n")
	return path
}

func readMockLog(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		t.Fatalf("read mock log: %v", err)
	}
	return string(data)
}

func countMockLogLines(logText, prefix string) int {
	count := 0
	for _, line := range strings.Split(logText, "\n") {
		if strings.HasPrefix(line, prefix) {
			count++
		}
	}
	return count
}

// TestIosDriverMockProcess is the mock ios-driver JSON-RPC process used by
// ios_driver_test.go. It exits immediately under normal test runs and only
// enters the server loop when invoked by the mock wrapper script.
func TestIosDriverMockProcess(t *testing.T) {
	if os.Getenv("MOTE_IOS_DRIVER_MOCK") != "1" {
		return
	}
	udid := ""
	if len(os.Args) > 0 {
		udid = os.Args[len(os.Args)-1]
	}
	logPath := os.Getenv("MOTE_IOS_DRIVER_MOCK_LOG")
	logLine := func(line string) {
		if logPath == "" {
			return
		}
		f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = f.WriteString(line + "\n")
			_ = f.Close()
		}
	}
	write := func(payload map[string]any) {
		data, err := json.Marshal(payload)
		if err != nil {
			os.Exit(2)
		}
		_, _ = os.Stdout.Write(append(data, '\n'))
	}
	logLine("START " + udid)
	write(map[string]any{"ready": true, "udid": udid})

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req map[string]any
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			write(map[string]any{"id": nil, "ok": false, "error": "invalid json"})
			continue
		}
		id := req["id"]
		cmd, _ := req["cmd"].(string)
		logLine("CMD " + udid + " " + cmd + " " + line)
		switch cmd {
		case "ping":
			write(map[string]any{"id": id, "ok": true})
		case "dump":
			if crashFile := os.Getenv("MOTE_IOS_DRIVER_MOCK_CRASH_FILE"); crashFile != "" {
				if _, err := os.Stat(crashFile); os.IsNotExist(err) {
					_ = os.WriteFile(crashFile, []byte("crashed"), 0o600)
					logLine("CRASH " + udid)
					os.Exit(7)
				}
			}
			write(map[string]any{
				"id":        id,
				"ok":        true,
				"elapsedMs": 12.5,
				"elements": []any{
					map[string]any{
						"ref":        "@e1",
						"role":       "AXButton",
						"label":      "Continue",
						"value":      "",
						"frame":      map[string]any{"x": 10.0, "y": 20.0, "w": 100.0, "h": 40.0},
						"enabled":    true,
						"identifier": "btn.continue",
					},
				},
			})
		case "tap":
			write(map[string]any{"id": id, "ok": true, "elapsedMs": 1.5})
		case "swipe":
			write(map[string]any{"id": id, "ok": true, "elapsedMs": 260.0})
		case "screenshot":
			outPath, _ := req["out"].(string)
			if outPath == "" {
				write(map[string]any{"id": id, "ok": false, "error": "missing out"})
				continue
			}
			png := makeTestPNG(120, 240)
			if err := os.WriteFile(outPath, png, 0o600); err != nil {
				write(map[string]any{"id": id, "ok": false, "error": err.Error()})
				continue
			}
			write(map[string]any{
				"id": id, "ok": true, "out": outPath,
				"width": 120, "height": 240, "bytes": len(png),
			})
		case "quit":
			logLine("QUIT " + udid)
			write(map[string]any{"id": id, "ok": true})
			os.Exit(0)
		default:
			write(map[string]any{"id": id, "ok": false, "error": "unsupported command"})
		}
	}
	os.Exit(0)
}

func TestIosPersistentDriverCommandsAndCleanQuit(t *testing.T) {
	mock := setupIosDriverMock(t, false)
	driver := NewIosPersistentDriver(IosPersistentDriverOptions{
		ResolveHelper:     func() string { return mock.script },
		ReadyTimeout:      2 * time.Second,
		PingTimeout:       2 * time.Second,
		DumpTimeout:       2 * time.Second,
		InputTimeout:      2 * time.Second,
		ScreenshotTimeout: 2 * time.Second,
	})
	t.Cleanup(driver.Close)
	ctx := context.Background()
	udid := "UDID-COMMANDS"

	if err := driver.Ping(ctx, udid); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	snapshot, err := driver.Dump(ctx, udid)
	if err != nil {
		t.Fatalf("Dump: %v", err)
	}
	if !snapshot.OK || snapshot.ElapsedMs != 12.5 || len(snapshot.Elements) != 1 {
		t.Fatalf("Dump snapshot = %#v", snapshot)
	}
	element := snapshot.Elements[0]
	if element.Ref != "@e1" || element.Role != "AXButton" || element.Label != "Continue" ||
		element.Identifier != "btn.continue" || element.Frame != (AxElementFrame{X: 10, Y: 20, W: 100, H: 40}) || !element.Enabled {
		t.Fatalf("Dump element = %#v", element)
	}
	if err := driver.Tap(ctx, udid, 0.5, 0.25); err != nil {
		t.Fatalf("Tap: %v", err)
	}
	if err := driver.Swipe(ctx, udid, 0.1, 0.2, 0.8, 0.9, 300); err != nil {
		t.Fatalf("Swipe: %v", err)
	}
	shot, err := driver.Screenshot(ctx, udid)
	if err != nil {
		t.Fatalf("Screenshot: %v", err)
	}
	if !bytes.Equal(shot, makeTestPNG(120, 240)) {
		t.Fatalf("Screenshot bytes mismatch: len=%d", len(shot))
	}

	logText := readMockLog(t, mock.log)
	if starts := countMockLogLines(logText, "START "+udid); starts != 1 {
		t.Fatalf("expected one persistent process, START count=%d log=%s", starts, logText)
	}
	for _, want := range []string{
		"CMD " + udid + " ping ",
		"CMD " + udid + " dump ",
		"CMD " + udid + " tap ",
		`"x":0.5`,
		`"y":0.25`,
		"CMD " + udid + " swipe ",
		`"durationMs":300`,
		"CMD " + udid + " screenshot ",
	} {
		if !strings.Contains(logText, want) {
			t.Fatalf("mock log missing %q:\n%s", want, logText)
		}
	}

	driver.CloseUDID(udid)
	driver.mu.Lock()
	remaining := len(driver.clients)
	driver.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("clients after CloseUDID = %d", remaining)
	}
	logText = readMockLog(t, mock.log)
	if !strings.Contains(logText, "CMD "+udid+" quit ") || !strings.Contains(logText, "QUIT "+udid) {
		t.Fatalf("CloseUDID did not send clean quit:\n%s", logText)
	}
}

func TestIosPersistentDriverCloseStopsAllProcesses(t *testing.T) {
	mock := setupIosDriverMock(t, false)
	driver := NewIosPersistentDriver(IosPersistentDriverOptions{
		ResolveHelper: func() string { return mock.script },
	})
	ctx := context.Background()
	for _, udid := range []string{"UDID-A", "UDID-B"} {
		if err := driver.Tap(ctx, udid, 0.5, 0.5); err != nil {
			t.Fatalf("Tap %s: %v", udid, err)
		}
	}
	driver.Close()
	driver.mu.Lock()
	remaining := len(driver.clients)
	driver.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("clients after Close = %d", remaining)
	}
	logText := readMockLog(t, mock.log)
	for _, udid := range []string{"UDID-A", "UDID-B"} {
		if !strings.Contains(logText, "QUIT "+udid) {
			t.Fatalf("Close did not quit %s:\n%s", udid, logText)
		}
	}
}

func TestIosPersistentDriverCrashRecovery(t *testing.T) {
	mock := setupIosDriverMock(t, true)
	driver := NewIosPersistentDriver(IosPersistentDriverOptions{
		ResolveHelper: func() string { return mock.script },
		DumpTimeout:   2 * time.Second,
	})
	t.Cleanup(driver.Close)
	ctx := context.Background()
	udid := "UDID-CRASH"

	if _, err := driver.Dump(ctx, udid); err == nil {
		t.Fatal("expected first Dump to fail when mock process crashes")
	}
	driver.mu.Lock()
	remaining := len(driver.clients)
	driver.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("crashed client was not cleaned up: clients=%d", remaining)
	}
	snapshot, err := driver.Dump(ctx, udid)
	if err != nil {
		t.Fatalf("Dump after crash recovery: %v", err)
	}
	if len(snapshot.Elements) != 1 || snapshot.Elements[0].Label != "Continue" {
		t.Fatalf("recovered snapshot = %#v", snapshot)
	}
	logText := readMockLog(t, mock.log)
	if starts := countMockLogLines(logText, "START "+udid); starts != 2 {
		t.Fatalf("expected respawn after crash, START count=%d log=%s", starts, logText)
	}
	if crashes := countMockLogLines(logText, "CRASH "+udid); crashes != 1 {
		t.Fatalf("expected one crash, count=%d log=%s", crashes, logText)
	}
}

func TestIosPersistentDriverWiredIntoAxTreeNativeInputAndScreenshot(t *testing.T) {
	mock := setupIosDriverMock(t, false)
	driver := NewIosPersistentDriver(IosPersistentDriverOptions{
		ResolveHelper: func() string { return mock.script },
	})
	t.Cleanup(driver.Close)

	// AX tree primary path.
	axFallbackCalled := false
	axHub := NewAxTreeHub(AxTreeHubOptions{
		IosPersistentDriver: driver,
		CreateIosChannel: func(udid string) *IosAxChannel {
			axFallbackCalled = true
			return nil
		},
	})
	target := AxSessionTarget{SessionID: "sess_ios_wired", Platform: "ios", UDID: "UDID-WIRED", Width: 1206, Height: 2622}
	snapshot, err := axHub.CaptureSnapshot(target)
	if err != nil {
		t.Fatalf("CaptureSnapshot: %v", err)
	}
	if axFallbackCalled {
		t.Fatal("AX tree fallback should not run when persistent driver succeeds")
	}
	if len(snapshot.Elements) != 1 || snapshot.Elements[0].Label != "Continue" {
		t.Fatalf("AX snapshot = %#v", snapshot)
	}
	axHub.StopSession(target.SessionID)
	if logText := readMockLog(t, mock.log); !strings.Contains(logText, "QUIT UDID-WIRED") {
		t.Fatalf("session stop did not CloseUDID:\n%s", logText)
	}

	// Native input primary path and ios-hid fallback.
	executor := &recordingIosHid{}
	inputHub := NewNativeInputHub(NativeInputHubOptions{
		IosPersistentDriver: driver,
		CreateIosChannel:    func(udid string) IosHidExecutor { return executor },
		GestureTimeScale:    testFloatPtr(0),
		PbcopyIos:           func(udid, text string) bool { return true },
	})
	inputTarget := InputSessionTarget{SessionID: "sess_input", Platform: "ios", UDID: "UDID-IN", Width: 402, Height: 874}
	if !inputHub.TapNormalized(inputTarget, 0.5, 0.25) {
		t.Fatal("TapNormalized failed")
	}
	if !inputHub.SwipeNormalized(inputTarget, 0.1, 0.2, 0.8, 0.9, 300) {
		t.Fatal("SwipeNormalized failed")
	}
	if calls := executor.snapshot(); len(calls) != 0 {
		t.Fatalf("ios-hid fallback should not run on persistent success: %#v", calls)
	}
	logText := readMockLog(t, mock.log)
	if !strings.Contains(logText, "CMD UDID-IN tap ") || !strings.Contains(logText, "CMD UDID-IN swipe ") {
		t.Fatalf("native input did not use persistent driver:\n%s", logText)
	}
	inputHub.StopSession(inputTarget.SessionID)

	brokenDriver := NewIosPersistentDriver(IosPersistentDriverOptions{
		ResolveHelper: func() string { return setupBrokenIosDriverHelper(t) },
		ReadyTimeout:  500 * time.Millisecond,
	})
	t.Cleanup(brokenDriver.Close)
	fallbackExecutor := &recordingIosHid{}
	fallbackHub := NewNativeInputHub(NativeInputHubOptions{
		IosPersistentDriver: brokenDriver,
		CreateIosChannel:    func(udid string) IosHidExecutor { return fallbackExecutor },
		GestureTimeScale:    testFloatPtr(0),
	})
	if !fallbackHub.TapNormalized(inputTarget, 0.5, 0.25) {
		t.Fatal("TapNormalized fallback failed")
	}
	if !fallbackHub.SwipeNormalized(inputTarget, 0.1, 0.2, 0.8, 0.9, 300) {
		t.Fatal("SwipeNormalized fallback failed")
	}
	calls := fallbackExecutor.snapshot()
	if len(calls) < 3 || !strings.HasPrefix(calls[0], "touch down ") || !strings.HasPrefix(calls[len(calls)-1], "touch up ") {
		t.Fatalf("ios-hid fallback calls = %#v", calls)
	}

	// Non-window screenshot primary path and simctl fallback.
	fake := newFakeRunner()
	screenshotDriver := NewDeviceDriver(nil, fake, DeviceDriverOptions{
		IosPersistentDriver: driver,
		NativeIosScreenshot: testBoolPtr(false),
	})
	shot, devErr := screenshotDriver.CaptureScreenshot(CaptureScreenshotParams{
		Platform: "ios",
		UDID:     "UDID-SHOT",
	})
	if devErr != nil {
		t.Fatalf("primary screenshot error: %v", devErr)
	}
	if !bytes.Equal(shot, makeTestPNG(120, 240)) {
		t.Fatalf("primary screenshot bytes mismatch: len=%d", len(shot))
	}
	if calls := fake.snapshotCalls(); len(calls) != 0 {
		t.Fatalf("fallback helpers should not run on primary screenshot: %#v", calls)
	}

	fallbackScreenshotDriver := NewDeviceDriver(nil, fake, DeviceDriverOptions{
		IosPersistentDriver: brokenDriver,
		NativeIosScreenshot: testBoolPtr(false),
	})
	shot, devErr = fallbackScreenshotDriver.CaptureScreenshot(CaptureScreenshotParams{
		Platform: "ios",
		UDID:     "UDID-SHOT-FALLBACK",
	})
	if devErr != nil {
		t.Fatalf("fallback screenshot error: %v", devErr)
	}
	if !bytes.Equal(shot, makeTestPNG(1179, 2556)) {
		t.Fatalf("fallback screenshot bytes mismatch: len=%d", len(shot))
	}
	if !fake.hasCall("xcrun", "simctl", "io", "UDID-SHOT-FALLBACK", "screenshot") {
		t.Fatalf("missing simctl fallback screenshot: %#v", fake.snapshotCalls())
	}
}

func TestIosPersistentDriverScreenshotTempFileCleanup(t *testing.T) {
	mock := setupIosDriverMock(t, false)
	driver := NewIosPersistentDriver(IosPersistentDriverOptions{
		ResolveHelper: func() string { return mock.script },
	})
	t.Cleanup(driver.Close)
	if _, err := driver.Screenshot(context.Background(), "UDID-TMP"); err != nil {
		t.Fatalf("Screenshot: %v", err)
	}
	logText := readMockLog(t, mock.log)
	lineStart := strings.Index(logText, "CMD UDID-TMP screenshot ")
	if lineStart < 0 {
		t.Fatalf("screenshot command missing:\n%s", logText)
	}
	lineEnd := strings.IndexByte(logText[lineStart:], '\n')
	if lineEnd < 0 {
		lineEnd = len(logText) - lineStart
	}
	line := logText[lineStart : lineStart+lineEnd]
	var request struct {
		Out string `json:"out"`
	}
	if err := json.Unmarshal([]byte(line[strings.Index(line, "{"):]), &request); err != nil {
		t.Fatalf("parse screenshot request %q: %v", line, err)
	}
	if request.Out == "" {
		t.Fatal("screenshot request missing out path")
	}
	if _, err := os.Stat(request.Out); !os.IsNotExist(err) {
		t.Fatalf("screenshot temp file %s was not cleaned up (err=%v)", request.Out, err)
	}
}
