package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type recordingIosHid struct {
	mu    sync.Mutex
	calls []string
}

func (r *recordingIosHid) IsAlive() bool { return true }
func (r *recordingIosHid) record(call string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, call)
	return true
}
func (r *recordingIosHid) SendTouch(phase string, x, y float64) bool {
	return r.record(fmt.Sprintf("touch %s %.4f %.4f", phase, x, y))
}
func (r *recordingIosHid) SendButton(name string) bool { return r.record("button " + name) }
func (r *recordingIosHid) SendKey(code int, phase string) bool {
	return r.record(fmt.Sprintf("key %d %s", code, phase))
}
func (r *recordingIosHid) Close() {}

func (r *recordingIosHid) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.calls...)
}

func newTestIosNativeHub(t *testing.T, executor *recordingIosHid, pbcopy func(udid, text string) bool) *NativeInputHub {
	t.Helper()
	if pbcopy == nil {
		pbcopy = func(udid, text string) bool { return true }
	}
	return NewNativeInputHub(NativeInputHubOptions{
		CreateIosChannel: func(udid string) IosHidExecutor { return executor },
		PbcopyIos:        pbcopy,
		FillFocusDelayMs: testIntPtr(0),
		GestureTimeScale: testFloatPtr(0),
	})
}

func TestSendButtonIOSHomePrefersHidButton(t *testing.T) {
	executor := &recordingIosHid{}
	var launchedUDID string
	hub := NewNativeInputHub(NativeInputHubOptions{
		CreateIosChannel: func(udid string) IosHidExecutor { return executor },
		LaunchIosHome: func(udid string) bool {
			launchedUDID = udid
			return true
		},
	})
	target := InputSessionTarget{SessionID: "sess_ios", Platform: "ios", UDID: "UDID-1"}
	if !hub.SendButton(target, "home") {
		t.Fatal("SendButton home returned false")
	}
	if calls := executor.snapshot(); len(calls) != 1 || calls[0] != "button home" {
		t.Fatalf("home HID calls = %#v; want [button home]", calls)
	}
	if launchedUDID != "" {
		t.Fatalf("home should not fall back to simctl launch when HID succeeds, got %q", launchedUDID)
	}
}

func TestSendButtonIOSHomeFallsBackToSpringboard(t *testing.T) {
	var launchedUDID string
	hub := NewNativeInputHub(NativeInputHubOptions{
		CreateIosChannel: func(udid string) IosHidExecutor { return nil },
		LaunchIosHome: func(udid string) bool {
			launchedUDID = udid
			return true
		},
	})
	target := InputSessionTarget{SessionID: "sess_ios", Platform: "ios", UDID: "UDID-1"}
	if !hub.SendButton(target, "home") {
		t.Fatal("SendButton home returned false")
	}
	if launchedUDID != "UDID-1" {
		t.Fatalf("fallback launched UDID = %q; want UDID-1", launchedUDID)
	}
}

func TestAsciiCharToHidMappings(t *testing.T) {
	cases := []struct {
		ch    rune
		code  int
		shift bool
	}{
		{'a', 0x04, false},
		{'z', 0x1d, false},
		{'A', 0x04, true},
		{'Z', 0x1d, true},
		{'1', 0x1e, false},
		{'9', 0x26, false},
		{'0', 0x27, false},
		{'!', 0x1e, true},
		{'@', 0x1f, true},
		{' ', 0x2c, false},
		{'/', 0x38, false},
		{'?', 0x38, true},
	}
	for _, tc := range cases {
		stroke, ok := AsciiCharToHid(tc.ch)
		if !ok || stroke.Code != tc.code || stroke.Shift != tc.shift {
			t.Fatalf("AsciiCharToHid(%q) = %#v, %v; want code=%#x shift=%v", tc.ch, stroke, ok, tc.code, tc.shift)
		}
	}
	if _, ok := AsciiCharToHid('é'); ok {
		t.Fatal("non-ASCII rune should not map to a HID stroke")
	}
}

func TestTypeTextIOSDirectASCIIAnyLength(t *testing.T) {
	executor := &recordingIosHid{}
	pbcopied := false
	hub := newTestIosNativeHub(t, executor, func(udid, text string) bool {
		pbcopied = true
		return true
	})
	target := InputSessionTarget{SessionID: "sess_ios", Platform: "ios", UDID: "UDID-1", Width: 440, Height: 956}

	if !hub.TypeText(target, "a1Z") {
		t.Fatal("TypeText returned false")
	}
	want := []string{
		"key 4 ",
		"key 30 ",
		"key 225 down",
		"key 29 ",
		"key 225 up",
	}
	if got := executor.snapshot(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("TypeText keys = %#v; want %#v", got, want)
	}

	// Long printable ASCII should be typed directly instead of using the pasteboard.
	executor.calls = nil
	if !hub.TypeText(target, "alice@example.com") {
		t.Fatal("long TypeText returned false")
	}
	if pbcopied {
		t.Fatal("long ASCII TypeText should not copy to pasteboard")
	}
	if len(executor.snapshot()) == 0 {
		t.Fatal("long ASCII TypeText sent no key events")
	}
}

func TestFillFocusedIOSClearsThenTypes(t *testing.T) {
	executor := &recordingIosHid{}
	pbcopied := false
	hub := newTestIosNativeHub(t, executor, func(udid, text string) bool {
		pbcopied = true
		return true
	})
	target := InputSessionTarget{SessionID: "sess_ios_fill", Platform: "ios", UDID: "UDID-1", Width: 440, Height: 956}

	if !hub.FillFocusedNormalized(target, "Hi") {
		t.Fatal("FillFocusedNormalized returned false")
	}
	want := []string{
		"key 227 down",
		"key 4 ",
		"key 227 up",
		"key 42 ",
		"key 225 down",
		"key 11 ",
		"key 225 up",
		"key 12 ",
	}
	if got := executor.snapshot(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("fill keys = %#v; want %#v", got, want)
	}
	if pbcopied {
		t.Fatal("ASCII fill should not copy to pasteboard")
	}
}

func TestTypeTextIOSUnicodeUsesPaste(t *testing.T) {
	executor := &recordingIosHid{}
	var copiedUDID, copiedText string
	hub := newTestIosNativeHub(t, executor, func(udid, text string) bool {
		copiedUDID, copiedText = udid, text
		return true
	})
	target := InputSessionTarget{SessionID: "sess_ios_paste", Platform: "ios", UDID: "UDID-9", Width: 440, Height: 956}

	if !hub.TypeText(target, "café 🚀") {
		t.Fatal("TypeText unicode returned false")
	}
	if copiedUDID != "UDID-9" || copiedText != "café 🚀" {
		t.Fatalf("pbcopy = (%q, %q)", copiedUDID, copiedText)
	}
	want := []string{"key 227 down", "key 25 ", "key 227 up"}
	if got := executor.snapshot(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("paste keys = %#v; want %#v", got, want)
	}
}

func TestPbcopyToIosSimulatorCommandSelection(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "xcrun")
	logPath := filepath.Join(dir, "calls.log")
	script := `#!/bin/sh
echo "$*" >> "` + logPath + `"
if [ "$1" = "devicectl" ]; then
  cat >/dev/null
  exit 0
fi
exit 1
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if !pbcopyToIosSimulator("UDID-ABC", "hello") {
		t.Fatal("pbcopyToIosSimulator returned false")
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	calls := strings.TrimSpace(string(raw))
	if calls != "devicectl device pasteboard copy -d UDID-ABC" {
		t.Fatalf("xcrun calls = %q", calls)
	}

	// Older Xcode without a working devicectl pasteboard command falls back to simctl.
	script = `#!/bin/sh
echo "$*" >> "` + logPath + `"
cat >/dev/null
if [ "$1" = "simctl" ]; then
  exit 0
fi
exit 1
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(logPath); err != nil {
		t.Fatal(err)
	}
	if !pbcopyToIosSimulator("UDID-ABC", "hello") {
		t.Fatal("pbcopyToIosSimulator fallback returned false")
	}
	raw, err = os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 || lines[0] != "devicectl device pasteboard copy -d UDID-ABC" || lines[1] != "simctl pbcopy UDID-ABC" {
		t.Fatalf("xcrun fallback calls = %#v", lines)
	}
}

func TestParseWsInputMessageEdgeMultiTouchAndScroll(t *testing.T) {
	msg, ok := ParseWsInputMessage([]byte(`{"type":"pointer","phase":"down","x":0.5,"y":0.97,"edge":3}`))
	if !ok || msg.Type != "pointer" || msg.Phase != "down" || msg.Edge != 3 {
		t.Fatalf("pointer with edge = %#v ok=%v", msg, ok)
	}
	if _, ok := ParseWsInputMessage([]byte(`{"type":"pointer","phase":"down","x":0.5,"y":0.5,"edge":9}`)); ok {
		t.Fatal("expected invalid edge=9 to be rejected")
	}

	mt, ok := ParseWsInputMessage([]byte(`{"type":"multitouch","phase":"move","x1":0.2,"y1":0.3,"x2":0.8,"y2":0.7}`))
	if !ok || mt.Type != "multitouch" || mt.Phase != "move" || mt.X != 0.2 || mt.Y != 0.3 || mt.X2 != 0.8 || mt.Y2 != 0.7 {
		t.Fatalf("multitouch = %#v ok=%v", mt, ok)
	}

	sc, ok := ParseWsInputMessage([]byte(`{"type":"scroll","dx":0,"dy":0.12,"x":0.4,"y":0.6}`))
	if !ok || sc.Type != "scroll" || sc.DY != 0.12 || sc.X != 0.4 || sc.Y != 0.6 {
		t.Fatalf("scroll = %#v ok=%v", sc, ok)
	}
	if _, ok := ParseWsInputMessage([]byte(`{"type":"scroll","dx":0,"dy":0}`)); ok {
		t.Fatal("expected zero scroll delta to be rejected")
	}

	cmdJSON := string((IosHidCommand{Type: "touch", Phase: "move", X: 0.4, Y: 0.96, Edge: 3, NoReply: true}).JSON())
	if !strings.Contains(cmdJSON, `"edge":3`) || !strings.Contains(cmdJSON, `"noreply":true`) {
		t.Fatalf("unexpected touch command json: %s", cmdJSON)
	}
	scrollJSON := string((IosHidCommand{Type: "scroll", DX: 0.05, DY: -0.1, X: 0.5, Y: 0.5, NoReply: true}).JSON())
	if !strings.Contains(scrollJSON, `"type":"scroll"`) || !strings.Contains(scrollJSON, `"dy":-0.1`) {
		t.Fatalf("unexpected scroll command json: %s", scrollJSON)
	}
}

func TestIosNativeHidSourcesSupportDtuhiddAndLegacyFallback(t *testing.T) {
	hidSrc, err := nativeSources.ReadFile("native/ios-hid-input.m")
	if err != nil {
		t.Fatalf("read ios-hid-input.m: %v", err)
	}
	driverSrc, err := nativeSources.ReadFile("native/ios-driver.m")
	if err != nil {
		t.Fatalf("read ios-driver.m: %v", err)
	}
	for _, tc := range []struct {
		name     string
		src      string
		required []string
	}{
		{
			name: "ios-hid-input.m",
			src:  string(hidSrc),
			required: []string{
				"com.apple.coredevice.feature.remote.hid.digitizer",
				"IndigoDigitizerEvent",
				"IndigoButtonEvent",
				"IndigoKeyboardButtonEvent",
				"deviceRuntimeMajorVersion",
				"runtimeMajor >= 27",
				"SimDeviceLegacyHIDClient",
				"IndigoHIDMessageForMouseNSEvent",
				"IndigoHIDMessageForButton",
			},
		},
		{
			name: "ios-driver.m",
			src:  string(driverSrc),
			required: []string{
				"com.apple.coredevice.feature.remote.hid.digitizer",
				"IndigoDigitizerEvent",
				"deviceRuntimeMajorVersion",
				"runtimeMajor >= 27",
				"SimDeviceLegacyHIDClient",
				"IndigoHIDMessageForMouseNSEvent",
			},
		},
	} {
		for _, needle := range tc.required {
			if !strings.Contains(tc.src, needle) {
				t.Errorf("%s missing expected symbol/guard %q", tc.name, needle)
			}
		}
	}
}
