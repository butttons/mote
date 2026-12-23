package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const testAndroidDriverJSON = `[
  {"text":"","contentDesc":"","resourceId":"","className":"android.widget.FrameLayout","bounds":"[0,0][1080,2400]","clickable":false,"enabled":true,"focused":false,"scrollable":false,"checkable":false,"checked":false},
  {"text":"Continue","contentDesc":"","resourceId":"com.app:id/btn_continue","className":"android.widget.Button","bounds":"[100,1000][980,1120]","clickable":true,"enabled":true,"focused":false,"scrollable":false,"checkable":false,"checked":false},
  {"text":"a@b.com","contentDesc":"Email input","resourceId":"com.app:id/email","className":"android.widget.EditText","bounds":"[100,600][980,700]","clickable":true,"enabled":false,"focused":true,"scrollable":false,"checkable":false,"checked":false},
  {"text":"","contentDesc":"Legacy node","resourceId":"","className":"android.view.View","bounds":"[0,0][10,10]","clickable":false,"focused":false,"scrollable":false,"checkable":false,"checked":false}
]`

func TestParseAndroidDriverJSON(t *testing.T) {
	elements, err := ParseAndroidDriverJSON(testAndroidDriverJSON)
	if err != nil {
		t.Fatalf("ParseAndroidDriverJSON error: %v", err)
	}
	if len(elements) != 4 {
		t.Fatalf("elements = %d, want 4", len(elements))
	}
	if elements[0].Ref != "@e1" || elements[0].Role != "FrameLayout" || elements[0].Label != "" || !elements[0].Enabled {
		t.Fatalf("element 0 = %#v", elements[0])
	}
	if elements[0].Frame != (AxElementFrame{X: 0, Y: 0, W: 1080, H: 2400}) {
		t.Fatalf("element 0 frame = %#v", elements[0].Frame)
	}

	button := elements[1]
	if button.Ref != "@e2" || button.Role != "Button" || button.Label != "Continue" || button.Value != "" ||
		button.Identifier != "com.app:id/btn_continue" || !button.Enabled {
		t.Fatalf("button = %#v", button)
	}
	if button.Frame != (AxElementFrame{X: 100, Y: 1000, W: 880, H: 120}) {
		t.Fatalf("button frame = %#v", button.Frame)
	}

	email := elements[2]
	if email.Role != "EditText" || email.Label != "Email input" || email.Value != "a@b.com" ||
		email.Identifier != "com.app:id/email" || email.Enabled {
		t.Fatalf("email = %#v", email)
	}

	legacy := elements[3]
	if legacy.Role != "View" || legacy.Label != "Legacy node" || !legacy.Enabled {
		t.Fatalf("legacy = %#v", legacy)
	}
}

func TestParseAndroidDriverJSONRejectsInvalidPayloads(t *testing.T) {
	for _, raw := range []string{"", "{}", "[", "null", `[{"text":`} {
		if _, err := ParseAndroidDriverJSON(raw); err == nil {
			t.Fatalf("ParseAndroidDriverJSON(%q) should fail", raw)
		}
	}
}

func TestAndroidSnapshotUsesDriverPrimaryAndFallsBackToXML(t *testing.T) {
	fallbackCalls := 0
	hub := NewAxTreeHub(AxTreeHubOptions{
		DumpAndroidDriver: func(serial string) (string, error) {
			if serial != "emulator-5554" {
				t.Fatalf("serial = %q", serial)
			}
			return testAndroidDriverJSON, nil
		},
		DumpAndroidXml: func(serial string) (string, error) {
			fallbackCalls++
			return defaultAndroidAXXML, nil
		},
	})
	target := AxSessionTarget{SessionID: "sess_android", Platform: "android", Serial: "emulator-5554", Width: 1080, Height: 2400}
	result, err := hub.CaptureSnapshot(target)
	if err != nil {
		t.Fatalf("CaptureSnapshot error: %v", err)
	}
	if len(result.Elements) != 4 || result.Elements[1].Label != "Continue" {
		t.Fatalf("driver elements = %#v", result.Elements)
	}
	if fallbackCalls != 0 {
		t.Fatalf("XML fallback called %d times on happy path", fallbackCalls)
	}

	fallbackHub := NewAxTreeHub(AxTreeHubOptions{
		DumpAndroidDriver: func(serial string) (string, error) {
			return "", &DeviceError{Message: "driver unavailable"}
		},
		DumpAndroidXml: func(serial string) (string, error) {
			fallbackCalls++
			return defaultAndroidAXXML, nil
		},
	})
	result, err = fallbackHub.CaptureSnapshot(target)
	if err != nil {
		t.Fatalf("fallback CaptureSnapshot error: %v", err)
	}
	if len(result.Elements) != 3 || result.Elements[1].Label != "Continue" {
		t.Fatalf("fallback elements = %#v", result.Elements)
	}
	if fallbackCalls != 1 {
		t.Fatalf("XML fallback called %d times, want 1", fallbackCalls)
	}

	invalidJSONHub := NewAxTreeHub(AxTreeHubOptions{
		DumpAndroidDriver: func(serial string) (string, error) {
			return "{not-json", nil
		},
		DumpAndroidXml: func(serial string) (string, error) {
			fallbackCalls++
			return defaultAndroidAXXML, nil
		},
	})
	if _, err := invalidJSONHub.CaptureSnapshot(target); err != nil {
		t.Fatalf("invalid JSON fallback error: %v", err)
	}
	if fallbackCalls != 2 {
		t.Fatalf("XML fallback called %d times after invalid JSON, want 2", fallbackCalls)
	}

	bothFailHub := NewAxTreeHub(AxTreeHubOptions{
		DumpAndroidDriver: func(serial string) (string, error) {
			return "", &DeviceError{Message: "driver down"}
		},
		DumpAndroidXml: func(serial string) (string, error) {
			return "", &DeviceError{Message: "uiautomator down"}
		},
	})
	if _, err := bothFailHub.CaptureSnapshot(target); err == nil || !strings.Contains(err.Error(), "uiautomator down") {
		t.Fatalf("both-fail error = %v", err)
	}
}

type fakeAndroidAccessibilityDriver struct {
	dump        func(serial string) (string, error)
	closed      []string
	closedAll   bool
	closeSerial int
	closeAll    int
}

func (f *fakeAndroidAccessibilityDriver) Dump(serial string) (string, error) {
	if f.dump != nil {
		return f.dump(serial)
	}
	return testAndroidDriverJSON, nil
}

func (f *fakeAndroidAccessibilityDriver) CloseSerial(serial string) {
	f.closed = append(f.closed, serial)
	f.closeSerial++
}

func (f *fakeAndroidAccessibilityDriver) Close() {
	f.closedAll = true
	f.closeAll++
}

func TestAndroidDriverCleanupOnStopAndCloseAll(t *testing.T) {
	driver := &fakeAndroidAccessibilityDriver{}
	hub := NewAxTreeHub(AxTreeHubOptions{
		AndroidDriver: driver,
		DumpAndroidXml: func(serial string) (string, error) {
			return defaultAndroidAXXML, nil
		},
	})
	target := AxSessionTarget{SessionID: "sess_android", Platform: "android", Serial: "emulator-5554", Width: 1080, Height: 2400}
	if _, err := hub.CaptureSnapshot(target); err != nil {
		t.Fatalf("CaptureSnapshot error: %v", err)
	}
	hub.StopSession("sess_android")
	if len(driver.closed) != 1 || driver.closed[0] != "emulator-5554" {
		t.Fatalf("closed serials = %#v", driver.closed)
	}
	hub.CloseAll()
	if !driver.closedAll || driver.closeAll != 1 {
		t.Fatalf("CloseAll calls = %d", driver.closeAll)
	}
}

type androidDriverRecordRunner struct {
	calls [][]string
}

func (r *androidDriverRecordRunner) Run(command string, args []string, options CommandOptions) (CommandOutput, error) {
	r.calls = append(r.calls, append([]string{command}, args...))
	return CommandOutput{}, nil
}

func (r *androidDriverRecordRunner) SpawnDetached(command string, args []string, options CommandOptions) (int, error) {
	return 0, nil
}

func (r *androidDriverRecordRunner) Which(command string) string { return "" }

func (r *androidDriverRecordRunner) Kill(pid int, signal string) bool { return false }

func TestPushAndroidDriverDexRunsOnEveryStart(t *testing.T) {
	oldCache := nativeHelperCacheDirOverride
	nativeHelperCacheDirOverride = t.TempDir()
	t.Cleanup(func() { nativeHelperCacheDirOverride = oldCache })

	runner := &androidDriverRecordRunner{}
	for i := 0; i < 2; i++ {
		if err := pushAndroidDriverDex(runner, "adb", "emulator-5554"); err != nil {
			t.Fatalf("pushAndroidDriverDex #%d: %v", i+1, err)
		}
	}
	pushCount := 0
	for _, call := range runner.calls {
		joined := strings.Join(call, " ")
		if strings.Contains(joined, " push ") && strings.Contains(joined, androidDriverRemoteDex) {
			pushCount++
		}
	}
	if pushCount != 2 {
		t.Fatalf("push calls = %d, want 2 (fresh read-only emulator per session); calls=%#v", pushCount, runner.calls)
	}
}

func TestParseAndroidDriverPID(t *testing.T) {
	if got := parseAndroidDriverPID("12345\n"); got != 12345 {
		t.Fatalf("pid = %d, want 12345", got)
	}
	if got := parseAndroidDriverPID("warning: ignored\n9876"); got != 9876 {
		t.Fatalf("pid with warning = %d, want 9876", got)
	}
	if got := parseAndroidDriverPID("no pid here"); got != 0 {
		t.Fatalf("missing pid = %d, want 0", got)
	}
}

func TestEmbeddedAndroidDriverDexIsPresent(t *testing.T) {
	if len(androidDriverDex) < 4 || string(androidDriverDex[:4]) != "dex\n" {
		t.Fatalf("embedded android driver dex is missing or invalid (len=%d)", len(androidDriverDex))
	}
}

type recordedAndroidDriverRequest struct {
	method      string
	path        string
	contentType string
	body        []byte
}

func TestAndroidUiAutomationDriverHTTPPrimitives(t *testing.T) {
	testPNG := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3}
	var mu sync.Mutex
	requests := []recordedAndroidDriverRequest{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, recordedAndroidDriverRequest{
			method:      r.Method,
			path:        r.URL.Path,
			contentType: r.Header.Get("Content-Type"),
			body:        body,
		})
		mu.Unlock()
		switch r.URL.Path {
		case "/tap", "/swipe", "/text":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{\"ok\":true}"))
		case "/screenshot":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(testPNG)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil {
		t.Fatal(err)
	}

	driver := NewAndroidUiAutomationDriver(nil, &androidDriverRecordRunner{})
	driver.clients["emulator-5554"] = &androidDriverClient{serial: "emulator-5554", adbBin: "adb", port: port, pid: 1}

	if err := driver.Tap("emulator-5554", 10.5, 20.25); err != nil {
		t.Fatalf("Tap error: %v", err)
	}
	if err := driver.Swipe("emulator-5554", 1.5, 2.5, 3.5, 4.5, 1234); err != nil {
		t.Fatalf("Swipe error: %v", err)
	}
	if err := driver.Swipe("emulator-5554", 1, 2, 3, 4, -5); err != nil {
		t.Fatalf("negative Swipe error: %v", err)
	}
	if err := driver.Text("emulator-5554", "hello world"); err != nil {
		t.Fatalf("Text error: %v", err)
	}
	shot, err := driver.Screenshot("emulator-5554")
	if err != nil || string(shot) != string(testPNG) {
		t.Fatalf("Screenshot = %x, %v", shot, err)
	}

	mu.Lock()
	captured := append([]recordedAndroidDriverRequest{}, requests...)
	mu.Unlock()
	if len(captured) != 5 {
		t.Fatalf("requests = %#v", captured)
	}
	want := []struct{ method, path string }{
		{"POST", "/tap"},
		{"POST", "/swipe"},
		{"POST", "/swipe"},
		{"POST", "/text"},
		{"GET", "/screenshot"},
	}
	for i, item := range want {
		if captured[i].method != item.method || captured[i].path != item.path {
			t.Fatalf("request %d = %#v, want %s %s", i, captured[i], item.method, item.path)
		}
		if item.method == "POST" && captured[i].contentType != "application/json" {
			t.Fatalf("request %d content-type = %q", i, captured[i].contentType)
		}
	}
	var tapBody map[string]any
	if err := json.Unmarshal(captured[0].body, &tapBody); err != nil || tapBody["x"] != 10.5 || tapBody["y"] != 20.25 {
		t.Fatalf("tap body = %s err=%v", captured[0].body, err)
	}
	var swipeBody map[string]any
	if err := json.Unmarshal(captured[1].body, &swipeBody); err != nil ||
		swipeBody["x1"] != 1.5 || swipeBody["y1"] != 2.5 || swipeBody["x2"] != 3.5 || swipeBody["y2"] != 4.5 ||
		swipeBody["durationMs"] != float64(1234) {
		t.Fatalf("swipe body = %s err=%v", captured[1].body, err)
	}
	var negativeSwipeBody map[string]any
	if err := json.Unmarshal(captured[2].body, &negativeSwipeBody); err != nil || negativeSwipeBody["durationMs"] != float64(0) {
		t.Fatalf("negative swipe body = %s err=%v", captured[2].body, err)
	}
	var textBody map[string]any
	if err := json.Unmarshal(captured[3].body, &textBody); err != nil || textBody["text"] != "hello world" {
		t.Fatalf("text body = %s err=%v", captured[3].body, err)
	}

	if err := driver.Tap("emulator-5554", math.NaN(), 1); err == nil {
		t.Fatal("Tap(NaN) should fail")
	}
	if err := driver.Swipe("emulator-5554", 0, 0, math.Inf(1), 1, 10); err == nil {
		t.Fatal("Swipe(Inf) should fail")
	}
	if err := driver.Tap("", 1, 2); err == nil {
		t.Fatal("Tap without serial should fail")
	}
	mu.Lock()
	afterInvalid := len(requests)
	mu.Unlock()
	if afterInvalid != len(captured) {
		t.Fatalf("invalid inputs hit HTTP: %d extra requests", afterInvalid-len(captured))
	}
}

func TestAndroidUiAutomationDriverHTTPErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/not-ok":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{\"ok\":false,\"error\":\"inject failed\"}"))
		case "/invalid-json":
			_, _ = w.Write([]byte("not-json"))
		case "/http-400":
			w.WriteHeader(400)
			_, _ = w.Write([]byte("{\"ok\":false,\"error\":\"bad request\"}"))
		case "/empty":
			w.WriteHeader(200)
		default:
			w.WriteHeader(500)
			_, _ = w.Write([]byte("boom"))
		}
	}))
	defer server.Close()
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil {
		t.Fatal(err)
	}
	driver := NewAndroidUiAutomationDriver(nil, &androidDriverRecordRunner{})
	client := &androidDriverClient{serial: "emulator-5554", adbBin: "adb", port: port, pid: 1}

	if err := driver.postDriverJSON(client, "/not-ok", map[string]any{}); err == nil || !strings.Contains(err.Error(), "inject failed") {
		t.Fatalf("not-ok error = %v", err)
	}
	if err := driver.postDriverJSON(client, "/invalid-json", map[string]any{}); err == nil || !strings.Contains(err.Error(), "invalid JSON") {
		t.Fatalf("invalid-json error = %v", err)
	}
	if err := driver.postDriverJSON(client, "/http-400", map[string]any{}); err == nil || !strings.Contains(err.Error(), "HTTP 400") {
		t.Fatalf("http-400 error = %v", err)
	}
	if err := driver.postDriverJSON(client, "/empty", map[string]any{}); err != nil {
		t.Fatalf("empty JSON response error = %v", err)
	}
	if _, err := driver.fetchDriverBytes(client, "/screenshot"); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("screenshot HTTP error = %v", err)
	}
	if _, err := driver.fetchDriverBytes(client, "/empty"); err == nil || !strings.Contains(err.Error(), "empty response") {
		t.Fatalf("screenshot empty error = %v", err)
	}
}

func TestAndroidUiAutomationDriverCloseCleansUpClients(t *testing.T) {
	runner := &androidDriverRecordRunner{}
	driver := NewAndroidUiAutomationDriver(nil, runner)
	driver.clients["emulator-5554"] = &androidDriverClient{serial: "emulator-5554", adbBin: "adb", port: 12345, pid: 777}
	driver.clients["emulator-5556"] = &androidDriverClient{serial: "emulator-5556", adbBin: "adb", port: 12346, pid: 888}

	driver.CloseSerial("emulator-5554")
	if len(driver.clients) != 1 || driver.clients["emulator-5554"] != nil {
		t.Fatalf("clients after CloseSerial = %#v", driver.clients)
	}
	joined := ""
	for _, call := range runner.calls {
		joined += strings.Join(call, " ") + "\n"
	}
	for _, want := range []string{"forward --remove tcp:12345", "kill -9 777", androidDriverCleanupScript} {
		if !strings.Contains(joined, want) {
			t.Fatalf("CloseSerial missing %q in %s", want, joined)
		}
	}

	driver.Close()
	if len(driver.clients) != 0 {
		t.Fatalf("clients after Close = %#v", driver.clients)
	}
	joined = ""
	for _, call := range runner.calls {
		joined += strings.Join(call, " ") + "\n"
	}
	for _, want := range []string{"forward --remove tcp:12346", "kill -9 888"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("Close missing %q in %s", want, joined)
		}
	}
}

type fakeAndroidAutomationDriver struct {
	dump            string
	tapErr          error
	swipeErr        error
	textErr         error
	screenshotErr   error
	screenshot      []byte
	tapCalls        []string
	swipeCalls      []string
	textCalls       []string
	screenshotCalls []string
	closedSerials   []string
	closed          bool
}

var _ AndroidAutomationDriver = (*fakeAndroidAutomationDriver)(nil)

func (f *fakeAndroidAutomationDriver) Dump(serial string) (string, error) {
	if f.dump != "" {
		return f.dump, nil
	}
	return testAndroidDriverJSON, nil
}
func (f *fakeAndroidAutomationDriver) CloseSerial(serial string) {
	f.closedSerials = append(f.closedSerials, serial)
}
func (f *fakeAndroidAutomationDriver) Close() { f.closed = true }
func (f *fakeAndroidAutomationDriver) Tap(serial string, x, y float64) error {
	f.tapCalls = append(f.tapCalls, fmt.Sprintf("%s:%.1f,%.1f", serial, x, y))
	return f.tapErr
}
func (f *fakeAndroidAutomationDriver) Swipe(serial string, x1, y1, x2, y2 float64, durationMs int) error {
	f.swipeCalls = append(f.swipeCalls, fmt.Sprintf("%s:%.1f,%.1f,%.1f,%.1f,%d", serial, x1, y1, x2, y2, durationMs))
	return f.swipeErr
}
func (f *fakeAndroidAutomationDriver) Text(serial string, text string) error {
	f.textCalls = append(f.textCalls, serial+":"+text)
	return f.textErr
}
func (f *fakeAndroidAutomationDriver) Screenshot(serial string) ([]byte, error) {
	f.screenshotCalls = append(f.screenshotCalls, serial)
	if f.screenshotErr != nil {
		return nil, f.screenshotErr
	}
	if len(f.screenshot) == 0 {
		return nil, fmt.Errorf("no screenshot available")
	}
	return f.screenshot, nil
}

func TestAndroidAutomationDriverPrimaryAndADBFallback(t *testing.T) {
	fake := newFakeRunner()
	auto := &fakeAndroidAutomationDriver{dump: testAndroidDriverJSON, screenshot: makeTestPNG(1080, 2400)}
	driver := NewDeviceDriver(nil, fake, DeviceDriverOptions{AndroidAutomationDriver: auto})

	if err := driver.SendInput(SendInputParams{Platform: "android", Serial: "emulator-5554", Input: InputRequest{Type: "tap", X: 100, Y: 200}}); err != nil {
		t.Fatalf("primary tap error: %v", err)
	}
	if len(auto.tapCalls) != 1 || auto.tapCalls[0] != "emulator-5554:100.0,200.0" {
		t.Fatalf("primary tap calls = %#v", auto.tapCalls)
	}
	if len(fake.snapshotCalls()) != 0 {
		t.Fatalf("unexpected adb calls on primary tap: %#v", fake.snapshotCalls())
	}
	if err := driver.SendInput(SendInputParams{Platform: "android", Serial: "emulator-5554", Input: InputRequest{Type: "swipe", X1: 10, Y1: 20, X2: 30, Y2: 40, DurationMs: testIntPtr(450)}}); err != nil {
		t.Fatalf("primary swipe error: %v", err)
	}
	if len(auto.swipeCalls) != 1 || auto.swipeCalls[0] != "emulator-5554:10.0,20.0,30.0,40.0,450" {
		t.Fatalf("primary swipe calls = %#v", auto.swipeCalls)
	}
	if err := driver.SendInput(SendInputParams{Platform: "android", Serial: "emulator-5554", Input: InputRequest{Type: "text", Text: "hello"}}); err != nil {
		t.Fatalf("primary text error: %v", err)
	}
	if len(auto.textCalls) != 1 || auto.textCalls[0] != "emulator-5554:hello" {
		t.Fatalf("primary text calls = %#v", auto.textCalls)
	}
	shot, deviceErr := driver.CaptureScreenshot(CaptureScreenshotParams{Platform: "android", Serial: "emulator-5554"})
	if deviceErr != nil || len(shot) == 0 || len(auto.screenshotCalls) != 1 {
		t.Fatalf("primary screenshot = %d bytes, %v, calls=%#v", len(shot), deviceErr, auto.screenshotCalls)
	}
	if len(fake.snapshotCalls()) != 0 {
		t.Fatalf("unexpected adb calls on primary paths: %#v", fake.snapshotCalls())
	}

	auto.tapErr = errors.New("tap inject failed")
	auto.swipeErr = errors.New("swipe inject failed")
	auto.textErr = errors.New("text inject failed")
	auto.screenshotErr = errors.New("screenshot failed")

	if err := driver.SendInput(SendInputParams{Platform: "android", Serial: "emulator-5554", Input: InputRequest{Type: "tap", X: 100, Y: 200}}); err != nil {
		t.Fatalf("fallback tap error: %v", err)
	}
	if !fake.hasCall("adb", "-s", "emulator-5554", "shell", "input", "tap", "100", "200") {
		t.Fatalf("missing adb tap fallback: %#v", fake.snapshotCalls())
	}
	if err := driver.SendInput(SendInputParams{Platform: "android", Serial: "emulator-5554", Input: InputRequest{Type: "swipe", X1: 10, Y1: 20, X2: 30, Y2: 40, DurationMs: testIntPtr(450)}}); err != nil {
		t.Fatalf("fallback swipe error: %v", err)
	}
	if !fake.hasCall("adb", "-s", "emulator-5554", "shell", "input", "swipe", "10", "20", "30", "40", "450") {
		t.Fatalf("missing adb swipe fallback: %#v", fake.snapshotCalls())
	}
	if err := driver.SendInput(SendInputParams{Platform: "android", Serial: "emulator-5554", Input: InputRequest{Type: "text", Text: "hello"}}); err != nil {
		t.Fatalf("fallback text error: %v", err)
	}
	if !fake.hasCall("adb", "-s", "emulator-5554", "shell", "input", "text", "'hello'") {
		t.Fatalf("missing adb text fallback: %#v", fake.snapshotCalls())
	}
	shot, deviceErr = driver.CaptureScreenshot(CaptureScreenshotParams{Platform: "android", Serial: "emulator-5554"})
	if deviceErr != nil || len(shot) == 0 || !fake.hasCall("adb", "-s", "emulator-5554", "exec-out", "screencap", "-p") {
		t.Fatalf("fallback screenshot = %d bytes, %v calls=%#v", len(shot), deviceErr, fake.snapshotCalls())
	}
	if err := driver.SendInput(SendInputParams{Platform: "android", Serial: "emulator-5554", Input: InputRequest{Type: "button", Button: "home"}}); err != nil {
		t.Fatalf("button fallback error: %v", err)
	}
	if !fake.hasCall("adb", "-s", "emulator-5554", "shell", "input", "keyevent", "KEYCODE_HOME") {
		t.Fatalf("missing adb button fallback: %#v", fake.snapshotCalls())
	}
}

func TestNativeInputHubPrefersAndroidAutomationAndFallsBack(t *testing.T) {
	shell := newFakeAndroidShellExecutor()
	auto := &fakeAndroidAutomationDriver{dump: testAndroidDriverJSON}
	hub := NewNativeInputHub(NativeInputHubOptions{
		AndroidAutomationDriver: auto,
		CreateAndroidChannel: func(serial string) AndroidShellExecutor {
			return shell
		},
		FillFocusDelayMs: testIntPtr(0),
		GestureTimeScale: testFloatPtr(0),
	})
	target := InputSessionTarget{SessionID: "sess_android", Platform: "android", Serial: "emulator-5554", Width: 1080, Height: 2400}

	if !hub.TapNormalized(target, 0.5, 0.25) {
		t.Fatal("TapNormalized failed")
	}
	if len(auto.tapCalls) != 1 || auto.tapCalls[0] != "emulator-5554:540.0,600.0" {
		t.Fatalf("automation tap calls = %#v", auto.tapCalls)
	}
	if len(shell.snapshotCalls()) != 0 {
		t.Fatalf("shell should not be used on primary tap: %#v", shell.snapshotCalls())
	}
	if !hub.SwipeNormalized(target, 0, 0, 1, 1, 300) {
		t.Fatal("SwipeNormalized failed")
	}
	if len(auto.swipeCalls) != 1 || auto.swipeCalls[0] != "emulator-5554:0.0,0.0,1080.0,2400.0,300" {
		t.Fatalf("automation swipe calls = %#v", auto.swipeCalls)
	}
	if len(shell.snapshotCalls()) != 0 {
		t.Fatalf("shell should not be used on primary swipe: %#v", shell.snapshotCalls())
	}
	if !hub.TypeText(target, "hello world") {
		t.Fatal("TypeText failed")
	}
	if len(auto.textCalls) != 1 || auto.textCalls[0] != "emulator-5554:hello world" {
		t.Fatalf("automation text calls = %#v", auto.textCalls)
	}
	if len(shell.snapshotCalls()) != 0 {
		t.Fatalf("shell should not be used on primary text: %#v", shell.snapshotCalls())
	}

	auto.tapErr = errors.New("fail")
	auto.swipeErr = errors.New("fail")
	auto.textErr = errors.New("fail")
	if !hub.TapNormalized(target, 0.5, 0.25) {
		t.Fatal("TapNormalized fallback failed")
	}
	if !hub.SwipeNormalized(target, 0, 0, 1, 1, 300) {
		t.Fatal("SwipeNormalized fallback failed")
	}
	if !hub.TypeText(target, "hi") {
		t.Fatal("TypeText fallback failed")
	}
	calls := shell.snapshotCalls()
	if len(calls) != 3 {
		t.Fatalf("shell fallback calls = %#v", calls)
	}
	if calls[0] != "input tap 540 600" {
		t.Fatalf("tap fallback command = %q", calls[0])
	}
	if calls[1] != "input swipe 0 0 1080 2400 300" {
		t.Fatalf("swipe fallback command = %q", calls[1])
	}
	if !strings.Contains(calls[2], "input text") || !strings.Contains(calls[2], "hi") {
		t.Fatalf("text fallback command = %q", calls[2])
	}
}

func TestParseAndroidDriverJSONShowingHintClearsValue(t *testing.T) {
	raw := `[
		{"text":"First name","contentDesc":"","resourceId":"","className":"android.widget.EditText","bounds":"[0,0][100,50]","clickable":true,"enabled":true,"showingHint":true},
		{"text":"Ada","contentDesc":"","resourceId":"","className":"android.widget.EditText","bounds":"[0,60][100,110]","clickable":true,"enabled":true}
	]`
	els, err := ParseAndroidDriverJSON(raw)
	if err != nil {
		t.Fatalf("ParseAndroidDriverJSON failed: %v", err)
	}
	if len(els) != 2 {
		t.Fatalf("got %d elements, want 2", len(els))
	}
	if els[0].Label != "First name" || els[0].Value != "" {
		t.Fatalf("hint EditText = {Label:%q Value:%q}, want {Label:\"First name\" Value:\"\"}", els[0].Label, els[0].Value)
	}
	if els[1].Label != "Ada" || els[1].Value != "Ada" {
		t.Fatalf("filled EditText = {Label:%q Value:%q}, want {Label:\"Ada\" Value:\"Ada\"}", els[1].Label, els[1].Value)
	}
}

type fakeAndroidClearButtonDriver struct {
	fakeAndroidAutomationDriver
	clearCalls  []string
	buttonCalls []string
	clearErr    error
	buttonErr   error
}

func (f *fakeAndroidClearButtonDriver) Clear(serial string) error {
	f.clearCalls = append(f.clearCalls, serial)
	return f.clearErr
}

func (f *fakeAndroidClearButtonDriver) Button(serial, name string) error {
	f.buttonCalls = append(f.buttonCalls, serial+":"+name)
	return f.buttonErr
}

func TestAndroidClearAndButtonPreferDriverWithShellFallback(t *testing.T) {
	shell := newFakeAndroidShellExecutor()
	auto := &fakeAndroidClearButtonDriver{}
	hub := NewNativeInputHub(NativeInputHubOptions{
		AndroidAutomationDriver: auto,
		CreateAndroidChannel: func(serial string) AndroidShellExecutor {
			return shell
		},
		FillFocusDelayMs: testIntPtr(0),
		GestureTimeScale: testFloatPtr(0),
	})
	target := InputSessionTarget{SessionID: "sess_android", Platform: "android", Serial: "emulator-5554", Width: 1080, Height: 2400}

	if !hub.SendButton(target, "home") {
		t.Fatal("SendButton home failed")
	}
	if len(auto.buttonCalls) != 1 || auto.buttonCalls[0] != "emulator-5554:home" {
		t.Fatalf("button calls = %#v", auto.buttonCalls)
	}
	if !hub.clearFocusedField(target) {
		t.Fatal("clearFocusedField failed")
	}
	if len(auto.clearCalls) != 1 || auto.clearCalls[0] != "emulator-5554" {
		t.Fatalf("clear calls = %#v", auto.clearCalls)
	}
	if len(shell.snapshotCalls()) != 0 {
		t.Fatalf("shell should not be used when driver handles button/clear: %#v", shell.snapshotCalls())
	}

	auto.buttonErr = errors.New("fail")
	auto.clearErr = errors.New("fail")
	if !hub.SendButton(target, "back") {
		t.Fatal("SendButton fallback failed")
	}
	if !hub.clearFocusedField(target) {
		t.Fatal("clearFocusedField fallback failed")
	}
	calls := shell.snapshotCalls()
	if len(calls) != 3 {
		t.Fatalf("fallback shell calls = %#v", calls)
	}
	if calls[0] != "input keyevent KEYCODE_BACK" {
		t.Fatalf("button fallback = %q", calls[0])
	}
}

func TestAndroidUnlockDismissesKeyguardSequence(t *testing.T) {
	shell := newFakeAndroidShellExecutor()
	hub := NewNativeInputHub(NativeInputHubOptions{
		CreateAndroidChannel: func(serial string) AndroidShellExecutor {
			return shell
		},
	})
	target := InputSessionTarget{SessionID: "sess_android_unlock", Platform: "android", Serial: "emulator-5554", Width: 1080, Height: 2400}

	if !hub.SendButton(target, "unlock") {
		t.Fatal("SendButton unlock failed")
	}
	calls := shell.snapshotCalls()
	wantShell := "input keyevent KEYCODE_WAKEUP && wm dismiss-keyguard && input keyevent KEYCODE_MENU"
	if len(calls) != 1 || calls[0] != wantShell {
		t.Fatalf("unlock shell calls = %#v, want [%q]", calls, wantShell)
	}

	fake := newFakeRunner()
	driver := NewDeviceDriver(&Config{}, fake)
	if devErr := driver.sendViaAdb(SendInputParams{
		Platform: "android",
		Serial:   "emulator-5554",
		Input:    InputRequest{Type: "button", Button: "unlock"},
	}); devErr != nil {
		t.Fatalf("sendViaAdb unlock failed: %v", devErr)
	}
	adbCalls := fake.snapshotCalls()
	wantAdb := []string{
		"adb -s emulator-5554 shell input keyevent KEYCODE_WAKEUP",
		"adb -s emulator-5554 shell wm dismiss-keyguard",
		"adb -s emulator-5554 shell input keyevent KEYCODE_MENU",
	}
	if len(adbCalls) != len(wantAdb) {
		t.Fatalf("sendViaAdb unlock calls = %#v, want %#v", adbCalls, wantAdb)
	}
	for i := range wantAdb {
		got := adbCalls[i].Command + " " + strings.Join(adbCalls[i].Args, " ")
		if got != wantAdb[i] {
			t.Fatalf("adbCalls[%d] = %q, want %q", i, got, wantAdb[i])
		}
	}
}

type fakeAndroidSetTextDriver struct {
	fakeAndroidAutomationDriver
	setTextCalls []string
	setTextErr   error
}

func (f *fakeAndroidSetTextDriver) SetText(serial, text string, clear bool) error {
	f.setTextCalls = append(f.setTextCalls, fmt.Sprintf("%s:%q:%v", serial, text, clear))
	return f.setTextErr
}

func TestAndroidFillPrefersSetTextDriver(t *testing.T) {
	shell := newFakeAndroidShellExecutor()
	auto := &fakeAndroidSetTextDriver{}
	hub := NewNativeInputHub(NativeInputHubOptions{
		AndroidAutomationDriver: auto,
		CreateAndroidChannel: func(serial string) AndroidShellExecutor {
			return shell
		},
		FillFocusDelayMs: testIntPtr(0),
		GestureTimeScale: testFloatPtr(0),
	})
	target := InputSessionTarget{SessionID: "sess_android", Platform: "android", Serial: "emulator-5554", Width: 1080, Height: 2400}

	if !hub.FillFocusedNormalizedWithClear(target, "Ada", true) {
		t.Fatal("FillFocusedNormalizedWithClear failed")
	}
	if len(auto.setTextCalls) != 1 || auto.setTextCalls[0] != `emulator-5554:"Ada":true` {
		t.Fatalf("setTextCalls = %#v", auto.setTextCalls)
	}
	if len(shell.snapshotCalls()) != 0 || len(auto.textCalls) != 0 {
		t.Fatalf("expected no fallback calls, got shell=%#v text=%#v", shell.snapshotCalls(), auto.textCalls)
	}

	auto.setTextErr = errors.New("not editable")
	if !hub.FillFocusedNormalizedWithClear(target, "Lovelace", false) {
		t.Fatal("FillFocusedNormalizedWithClear fallback failed")
	}
	if len(auto.textCalls) != 1 || auto.textCalls[0] != "emulator-5554:Lovelace" {
		t.Fatalf("expected text fallback, got %#v", auto.textCalls)
	}
}

func TestIsTransientAndroidOpenError(t *testing.T) {
	if !isTransientAndroidOpenError(&DeviceError{Message: "exit 252", Stderr: "No activities found to run, monkey aborted."}) {
		t.Fatal("expected monkey aborted to be transient")
	}
	if isTransientAndroidOpenError(&DeviceError{Message: "permission denied", Stderr: ""}) {
		t.Fatal("expected permission denied to not be transient")
	}
}

func TestMoteDriverClearsCacheAndSetsTouchscreenSource(t *testing.T) {
	srcBytes, err := os.ReadFile("native/android-driver/MoteDriver.java")
	if err != nil {
		t.Fatalf("read MoteDriver.java: %v", err)
	}
	src := string(srcBytes)
	if !strings.Contains(src, `UiAutomation.class.getMethod("clearCache")`) {
		t.Fatal("MoteDriver.java must look up UiAutomation.clearCache() to avoid stale AccessibilityCache reads")
	}
	if got := strings.Count(src, "clearAccessibilityCache();"); got < 3 {
		t.Fatalf("expected clearAccessibilityCache() before dump, focus poll, and after ACTION_SET_TEXT; got %d calls", got)
	}
	if got := strings.Count(src, "setSource(InputDevice.SOURCE_TOUCHSCREEN);"); got < 4 {
		t.Fatalf("expected InputDevice.SOURCE_TOUCHSCREEN on touch, tap down/up, and swipe down/move/up events; got %d", got)
	}
}
