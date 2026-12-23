package daemon

import (
	"bufio"
	"bytes"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func testInt64Ptr(v int64) *int64 { return &v }

func testIntPtr(v int) *int           { return &v }
func testBoolPtr(v bool) *bool        { return &v }
func testFloatPtr(v float64) *float64 { return &v }

func makeTestPNG(width, height int) []byte {
	buf := make([]byte, 24)
	copy(buf, []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})
	binary.BigEndian.PutUint32(buf[8:12], 13)
	copy(buf[12:16], "IHDR")
	binary.BigEndian.PutUint32(buf[16:20], uint32(width))
	binary.BigEndian.PutUint32(buf[20:24], uint32(height))
	return buf
}

type fakeCall struct {
	Command string
	Args    []string
}

type fakeIosTemplate struct {
	UDID    string
	Name    string
	Runtime string
	State   string
}

type fakeBootedDevice struct {
	UDID  string
	Name  string
	State string
}

type fakeIosApp struct {
	BundleID        string
	ApplicationType string
	DisplayName     string
	Name            string
}

type fakeClone struct {
	Name   string
	Booted bool
}

type fakeRunner struct {
	mu sync.Mutex

	available            map[string]bool
	calls                []fakeCall
	iosTemplates         []fakeIosTemplate
	bootedIOS            []fakeBootedDevice
	androidAVDs          []string
	bootedAndroid        []string
	iosInstalledApps     []fakeIosApp
	iosRunningBundleIDs  []string
	androidUserPackages  []string
	androidForeground    string
	androidResolve       string
	androidBootCompleted string
	androidGetState      string
	iosLogs              []string
	androidLogs          []string
	iosDataContainers    map[string]string
	androidStateArchives map[string][]byte
	runWithInputs        [][]byte
	failRenameFor        map[string]string

	cloneCounter  int
	clones        map[string]*fakeClone
	emulators     map[string]int
	killedPIDs    []int
	agentSessions map[string]map[string]any
}

func newFakeRunner() *fakeRunner {
	return &fakeRunner{
		available: map[string]bool{
			"xcrun": true, "emulator": true, "adb": true, "aapt2": true, "tar": true, "unzip": true, "ios-window-capture": true, "ios-frame-capture": true,
		},
		iosTemplates: []fakeIosTemplate{
			{UDID: "11111111-1111-4111-8111-111111111111", Name: "iPhone 17 Pro", Runtime: "iOS 26.4", State: "Shutdown"},
			{UDID: "22222222-2222-4222-8222-222222222222", Name: "iPhone 16", Runtime: "iOS 26.4", State: "Shutdown"},
		},
		androidAVDs:          []string{"Pixel_8_API_36"},
		clones:               map[string]*fakeClone{},
		emulators:            map[string]int{},
		agentSessions:        map[string]map[string]any{},
		iosDataContainers:    map[string]string{},
		androidStateArchives: map[string][]byte{},
		androidResolve:       "{pkg}/.MainActivity",
		androidBootCompleted: "1",
		androidGetState:      "device",
		iosLogs: []string{
			"2026-12-17 14:00:00.000 Df Test[1:2] info line",
			"2026-12-17 14:00:01.000 W/Test[1:2] WARN slow frame",
			"2026-12-17 14:00:02.000 E/Test[1:2] ERROR boom",
		},
		androidLogs: []string{
			"12-17 14:00:00.000  1000  1000 I/ActivityManager: Start",
			"12-17 14:00:01.000  1000  1000 W/ActivityManager: Slow",
			"12-17 14:00:02.000  1000  1000 E/ActivityManager: Boom",
		},
	}
}

func (f *fakeRunner) addCall(command string, args []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	copied := append([]string{}, args...)
	f.calls = append(f.calls, fakeCall{Command: filepath.Base(command), Args: copied})
}

func (f *fakeRunner) snapshotCalls() []fakeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]fakeCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func (f *fakeRunner) hasCall(command string, contains ...string) bool {
	for _, call := range f.snapshotCalls() {
		if call.Command != command {
			continue
		}
		ok := true
		for _, part := range contains {
			found := false
			for _, arg := range call.Args {
				if arg == part {
					found = true
					break
				}
			}
			if !found {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func (f *fakeRunner) Run(command string, args []string, options CommandOptions) (CommandOutput, error) {
	f.addCall(command, args)
	base := filepath.Base(command)
	f.mu.Lock()
	available := f.available[base] || f.available[command]
	f.mu.Unlock()
	if !available {
		return CommandOutput{}, &CommandError{Command: command, Args: args, Message: fmt.Sprintf("spawn %s ENOENT", command)}
	}
	out := f.handle(base, args)
	if out.ExitCode != 0 && !options.AllowFailure {
		return CommandOutput{}, &CommandError{
			Command:  command,
			Args:     args,
			ExitCode: out.ExitCode,
			Stderr:   out.StderrText,
			Message:  fmt.Sprintf("Command failed (%d): %s %s %s", out.ExitCode, command, strings.Join(args, " "), out.StderrText),
		}
	}
	return out, nil
}

func (f *fakeRunner) RunWithInput(command string, args []string, input []byte, options CommandOptions) (CommandOutput, error) {
	f.addCall(command, args)
	base := filepath.Base(command)
	f.mu.Lock()
	f.runWithInputs = append(f.runWithInputs, append([]byte{}, input...))
	available := f.available[base] || f.available[command]
	f.mu.Unlock()
	if !available {
		return CommandOutput{}, &CommandError{Command: command, Args: args, Message: fmt.Sprintf("spawn %s ENOENT", command)}
	}
	return CommandOutput{}, nil
}

func (f *fakeRunner) setIosDataContainer(udid, app, dir string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.iosDataContainers == nil {
		f.iosDataContainers = map[string]string{}
	}
	f.iosDataContainers[udid+"|"+app] = dir
}

func (f *fakeRunner) setAndroidStateArchive(serial, app string, data []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.androidStateArchives == nil {
		f.androidStateArchives = map[string][]byte{}
	}
	f.androidStateArchives[serial+"|"+app] = append([]byte{}, data...)
}

func (f *fakeRunner) setAvailable(name string, available bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.available[name] = available
}

func (f *fakeRunner) snapshotRunWithInputs() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([][]byte, len(f.runWithInputs))
	for i, input := range f.runWithInputs {
		out[i] = append([]byte{}, input...)
	}
	return out
}

func outputText(text string) CommandOutput {
	return CommandOutput{Stdout: []byte(text), StdoutText: text}
}

func outputError(text string, code int) CommandOutput {
	return CommandOutput{Stderr: []byte(text), StderrText: text, ExitCode: code}
}

func simctlDeviceJSON(udid, name, state string) map[string]any {
	return map[string]any{
		"udid":        udid,
		"name":        name,
		"isAvailable": true,
		"state":       state,
	}
}

func (f *fakeRunner) handle(base string, args []string) CommandOutput {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch base {
	case "xcrun":
		if len(args) == 0 || args[0] != "simctl" {
			return outputText("")
		}
		action := ""
		if len(args) > 1 {
			action = args[1]
		}
		switch action {
		case "list":
			bootedOnly := false
			availableOnly := false
			for _, arg := range args {
				if arg == "booted" {
					bootedOnly = true
				}
				if arg == "available" {
					availableOnly = true
				}
			}
			devices := []map[string]any{}
			if bootedOnly {
				for _, device := range f.bootedIOS {
					state := device.State
					if state == "" {
						state = "Booted"
					}
					devices = append(devices, simctlDeviceJSON(device.UDID, device.Name, state))
				}
			} else {
				for _, template := range f.iosTemplates {
					state := template.State
					if state == "" {
						state = "Shutdown"
					}
					devices = append(devices, simctlDeviceJSON(template.UDID, template.Name, state))
				}
				if availableOnly {
					devices = append(devices, simctlDeviceJSON("99999999-9999-4999-8999-999999999999", "mote-stale", "Shutdown"))
				} else {
					for udid, clone := range f.clones {
						state := "Shutdown"
						if clone.Booted {
							state = "Booted"
						}
						devices = append(devices, simctlDeviceJSON(udid, clone.Name, state))
					}
				}
			}
			payload, _ := json.Marshal(map[string]any{
				"devices": map[string]any{
					"com.apple.CoreSimulator.SimRuntime.iOS-26-4": devices,
				},
			})
			return outputText(string(payload))
		case "clone":
			source := ""
			name := "clone"
			if len(args) > 2 {
				source = args[2]
			}
			if len(args) > 3 {
				name = args[3]
			}
			exists := false
			for _, template := range f.iosTemplates {
				if template.UDID == source {
					exists = true
					break
				}
			}
			if !exists {
				if _, ok := f.clones[source]; ok {
					exists = true
				}
			}
			if !exists {
				return outputError("Invalid device: "+source, 1)
			}
			f.cloneCounter++
			udid := fmt.Sprintf("00000000-0000-4000-8000-%012d", f.cloneCounter)
			f.clones[udid] = &fakeClone{Name: name}
			return outputText(udid + "\n")
		case "boot":
			udid := ""
			if len(args) > 2 {
				udid = args[2]
			}
			clone, ok := f.clones[udid]
			if !ok {
				return outputError("Invalid device: "+udid, 1)
			}
			clone.Booted = true
			return outputText("")
		case "shutdown":
			udid := ""
			if len(args) > 2 {
				udid = args[2]
			}
			if clone, ok := f.clones[udid]; ok {
				clone.Booted = false
			}
			return outputText("")
		case "rename":
			udid := ""
			newName := ""
			if len(args) > 2 {
				udid = args[2]
			}
			if len(args) > 3 {
				newName = args[3]
			}
			if msg, shouldFail := f.failRenameFor[udid]; shouldFail {
				return outputError(msg, 1)
			}
			if clone, ok := f.clones[udid]; ok {
				clone.Name = newName
				return outputText("")
			}
			for i := range f.iosTemplates {
				if f.iosTemplates[i].UDID == udid {
					f.iosTemplates[i].Name = newName
					return outputText("")
				}
			}
			return outputError("Invalid device: "+udid, 1)
		case "delete":
			udid := ""
			if len(args) > 2 {
				udid = args[2]
			}
			if _, ok := f.clones[udid]; ok {
				delete(f.clones, udid)
				return outputText("")
			}
			for i, device := range f.bootedIOS {
				if device.UDID == udid {
					f.bootedIOS = append(f.bootedIOS[:i], f.bootedIOS[i+1:]...)
					return outputText("")
				}
			}
			return outputError("Invalid device: "+udid, 1)
		case "io":
			if len(args) > 4 {
				_ = os.WriteFile(args[4], makeTestPNG(1179, 2556), 0o644)
			}
			return outputText("")
		case "listapps":
			entries := []string{}
			for _, app := range f.iosInstalledApps {
				appType := app.ApplicationType
				if appType == "" {
					appType = "User"
				}
				display := ""
				if app.DisplayName != "" {
					display = fmt.Sprintf("        CFBundleDisplayName = %q;\n", app.DisplayName)
				}
				nameLine := ""
				if app.Name != "" {
					nameLine = fmt.Sprintf("        CFBundleName = %q;\n", app.Name)
				}
				entries = append(entries, fmt.Sprintf("    %q = {\n        ApplicationType = %s;\n%s%s        CFBundleIdentifier = %q;\n    };", app.BundleID, appType, display, nameLine, app.BundleID))
			}
			return outputText("{\n" + strings.Join(entries, "\n") + "\n}\n")
		case "get_app_container":
			udid := ""
			app := ""
			if len(args) > 2 {
				udid = args[2]
			}
			if len(args) > 3 {
				app = args[3]
			}
			if container := f.iosDataContainers[udid+"|"+app]; container != "" {
				return outputText(container + "\n")
			}
			if container := f.iosDataContainers[app]; container != "" {
				return outputText(container + "\n")
			}
			return outputText("")
		case "spawn":
			if len(args) > 4 && args[3] == "launchctl" && args[4] == "list" {
				lines := []string{"PID\tStatus\tLabel"}
				pid := 41000
				for _, bundle := range f.iosRunningBundleIDs {
					pid += 10
					lines = append(lines, fmt.Sprintf("%d\t0\tUIKitApplication:%s[abcd][rb-legacy]", pid, bundle))
				}
				return outputText(strings.Join(lines, "\n") + "\n")
			}
			return outputText(strings.Join(f.iosLogs, "\n") + "\n")
		case "install", "launch", "privacy", "openurl":
			return outputText("")
		}
		return outputText("")
	case "ios-frame-capture":
		if len(args) < 2 || args[0] == "" || args[1] == "" {
			return outputError("usage: ios-frame-capture <udid> <out.png>", 2)
		}
		png := makeTestPNG(1179, 2556)
		if err := os.WriteFile(args[1], png, 0o644); err != nil {
			return outputError(err.Error(), 1)
		}
		payload, _ := json.Marshal(map[string]any{"ok": true, "out": args[1], "width": 1179, "height": 2556, "bytes": len(png)})
		return outputText(string(payload) + "\n")
	case "ios-window-capture":
		title := ""
		outPath := ""
		for i := 0; i+1 < len(args); i++ {
			switch args[i] {
			case "--title":
				title = args[i+1]
			case "--out":
				outPath = args[i+1]
			}
		}
		if title == "" || outPath == "" {
			return outputError("usage: --title and --out required", 2)
		}
		png := makeTestPNG(1206, 2622)
		if err := os.WriteFile(outPath, png, 0o644); err != nil {
			return outputError(err.Error(), 1)
		}
		payload, _ := json.Marshal(map[string]any{"ok": true, "title": title, "out": outPath, "width": 1206, "height": 2622})
		return outputText(string(payload) + "\n")
	case "emulator":
		if len(args) > 0 && args[0] == "-list-avds" {
			return outputText(strings.Join(f.androidAVDs, "\n") + "\n")
		}
		return outputText("")
	case "adb":
		serial := ""
		rest := args
		for i := 0; i < len(args); i++ {
			if args[i] == "-s" && i+1 < len(args) {
				serial = args[i+1]
				rest = args[i+2:]
				break
			}
		}
		if len(rest) == 0 {
			return outputText("")
		}
		if rest[0] == "devices" {
			lines := []string{"List of devices attached"}
			for _, booted := range f.bootedAndroid {
				lines = append(lines, booted+"\tdevice")
			}
			return outputText(strings.Join(lines, "\n") + "\n")
		}
		if rest[0] == "exec-out" && len(rest) > 2 && rest[1] == "run-as" {
			app := rest[2]
			if data, ok := f.androidStateArchives[serial+"|"+app]; ok {
				return CommandOutput{Stdout: data, StdoutText: string(data)}
			}
			if data, ok := f.androidStateArchives[app]; ok {
				return CommandOutput{Stdout: data, StdoutText: string(data)}
			}
			return outputError("run-as: package not debuggable: "+app, 1)
		}
		if rest[0] == "exec-out" && len(rest) > 1 && rest[1] == "screencap" {
			png := makeTestPNG(1080, 2400)
			return CommandOutput{Stdout: png, StdoutText: string(png)}
		}
		if rest[0] == "logcat" {
			return outputText(strings.Join(f.androidLogs, "\n") + "\n")
		}
		if rest[0] == "get-state" {
			return outputText(f.androidGetState + "\n")
		}
		if rest[0] == "install" {
			return outputText("")
		}
		if rest[0] == "emu" && len(rest) > 1 && rest[1] == "kill" {
			if _, ok := f.emulators[serial]; !ok {
				return outputError(fmt.Sprintf("error: device '%s' not found", serial), 1)
			}
			delete(f.emulators, serial)
			return outputText("")
		}
		if rest[0] == "shell" && len(rest) > 1 {
			joined := strings.Join(rest[1:], " ")
			switch {
			case strings.Contains(joined, "getprop sys.boot_completed"):
				return outputText(f.androidBootCompleted + "\n")
			case strings.Contains(joined, "cmd package resolve-activity"):
				pkg := rest[len(rest)-1]
				if f.androidResolve == "" || f.androidResolve == "false" {
					return outputError("Error: Activity not found for "+pkg, 1)
				}
				component := strings.ReplaceAll(f.androidResolve, "{pkg}", pkg)
				return outputText("priority=0 preferredOrder=0 match=0x108000 specificIndex=-1 isDefault=true\n" + component + "\n")
			case strings.Contains(joined, "pm list packages"):
				lines := make([]string, 0, len(f.androidUserPackages))
				for _, pkg := range f.androidUserPackages {
					lines = append(lines, "package:"+pkg)
				}
				return outputText(strings.Join(lines, "\n"))
			case strings.Contains(joined, "dumpsys window"):
				if f.androidForeground == "" {
					return outputText("mCurrentFocus=null\n")
				}
				return outputText("  mCurrentFocus=Window{123456 u0 " + f.androidForeground + "}\n  mFocusedApp=ActivityRecord{abcdef u0 " + f.androidForeground + " t12}\n")
			}
			return outputText("")
		}
		return outputText("")
	case "aapt2":
		if len(args) > 1 && args[0] == "dump" && args[1] == "packagename" {
			return outputText("com.example.android.demo\n")
		}
		return outputText("")
	}
	return outputText("")
}

func (f *fakeRunner) SpawnDetached(command string, args []string, options CommandOptions) (int, error) {
	f.addCall(command, args)
	base := filepath.Base(command)
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.available[base] && !f.available[command] {
		return 0, &CommandError{Command: command, Args: args, Message: fmt.Sprintf("spawn %s ENOENT", command)}
	}
	if base == "emulator" {
		avd := "unknown"
		port := 5554
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "-avd" {
				avd = args[i+1]
			}
			if args[i] == "-port" {
				fmt.Sscanf(args[i+1], "%d", &port)
			}
		}
		_ = avd
		serial := fmt.Sprintf("emulator-%d", port)
		pid := 6000 + len(f.emulators)
		f.emulators[serial] = pid
		return pid, nil
	}
	return 5000, nil
}

func (f *fakeRunner) Which(command string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	base := filepath.Base(command)
	if f.available[base] || f.available[command] {
		return command
	}
	return ""
}

func (f *fakeRunner) Kill(pid int, signal string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.killedPIDs = append(f.killedPIDs, pid)
	for serial, candidate := range f.emulators {
		if candidate == pid {
			delete(f.emulators, serial)
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// Fake native input channels

type fakeIosHidExecutor struct {
	mu    sync.Mutex
	calls []string
	ok    bool
	alive bool
}

func newFakeIosHidExecutor() *fakeIosHidExecutor {
	return &fakeIosHidExecutor{ok: true, alive: true}
}

func (f *fakeIosHidExecutor) IsAlive() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.alive
}
func (f *fakeIosHidExecutor) record(call string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
	return f.ok
}
func (f *fakeIosHidExecutor) SendTouch(phase string, x, y float64) bool {
	return f.record(fmt.Sprintf("touch %s %.4f %.4f", phase, x, y))
}
func (f *fakeIosHidExecutor) SendButton(name string) bool { return f.record("button " + name) }
func (f *fakeIosHidExecutor) SendKey(code int, phase string) bool {
	return f.record(fmt.Sprintf("key %d %s", code, phase))
}
func (f *fakeIosHidExecutor) Close() {
	f.mu.Lock()
	f.alive = false
	f.mu.Unlock()
}
func (f *fakeIosHidExecutor) snapshotCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.calls...)
}

type fakeAndroidShellExecutor struct {
	mu    sync.Mutex
	calls []string
	ok    bool
	alive bool
}

func newFakeAndroidShellExecutor() *fakeAndroidShellExecutor {
	return &fakeAndroidShellExecutor{ok: true, alive: true}
}
func (f *fakeAndroidShellExecutor) IsAlive() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.alive
}
func (f *fakeAndroidShellExecutor) Exec(command string, timeoutMs int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, command)
	return f.ok
}
func (f *fakeAndroidShellExecutor) Close() {
	f.mu.Lock()
	f.alive = false
	f.mu.Unlock()
}
func (f *fakeAndroidShellExecutor) snapshotCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.calls...)
}

// ---------------------------------------------------------------------------
// Controllable video source for tests

type testVideoFactory struct {
	mu        sync.Mutex
	callbacks []VideoSourceCallbacks
	targets   []VideoSessionTarget
	stopCount int
}

func (f *testVideoFactory) Factory(target VideoSessionTarget, callbacks VideoSourceCallbacks) VideoSourceHandle {
	f.mu.Lock()
	f.targets = append(f.targets, target)
	f.callbacks = append(f.callbacks, callbacks)
	f.mu.Unlock()
	return &functionVideoSource{stop: func() {
		f.mu.Lock()
		f.stopCount++
		f.mu.Unlock()
	}}
}

func (f *testVideoFactory) callbacksSnapshot() []VideoSourceCallbacks {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]VideoSourceCallbacks{}, f.callbacks...)
}

// ---------------------------------------------------------------------------
// Test server harness

type testServerEnv struct {
	t            *testing.T
	config       *Config
	fake         *fakeRunner
	driver       *DeviceDriver
	hub          *EventHub
	manager      *SessionManager
	server       *DaemonServerHandle
	iosHid       *fakeIosHidExecutor
	androidShell *fakeAndroidShellExecutor
	videoFactory *testVideoFactory
	authToken    string
}

type testServerOptions struct {
	configure                  func(config *Config, fake *fakeRunner)
	axTreeHub                  *AxTreeHub
	nativeInputHub             *NativeInputHub
	authToken                  string
	resolveWindowCaptureHelper func() string
	resolveFrameCaptureHelper  func() string
}

const defaultAndroidAXXML = `<?xml version='1.0' encoding='UTF-8' standalone='yes' ?>
<hierarchy rotation="0">
  <node index="0" text="" resource-id="" class="android.widget.FrameLayout" content-desc="" enabled="true" bounds="[0,0][1080,2400]">
    <node index="0" text="Continue" resource-id="com.app:id/btn_continue" class="android.widget.Button" content-desc="" enabled="true" bounds="[100,1000][980,1120]" />
    <node index="1" text="" resource-id="com.app:id/email" class="android.widget.EditText" content-desc="Email input" enabled="true" bounds="[100,600][980,700]" />
  </node>
</hierarchy>`

func setupTestEnv(t *testing.T, options ...testServerOptions) *testServerEnv {
	t.Helper()
	opts := testServerOptions{}
	if len(options) > 0 {
		opts = options[0]
	}
	home := t.TempDir()
	configDir := filepath.Join(home, ".config", "mote")
	artifactsDir := filepath.Join(home, "artifacts")
	recordingsDir := filepath.Join(home, "recordings")
	buildCacheDir := filepath.Join(home, "builds")
	webDistDir := filepath.Join(home, "web", "dist")
	getenvMap := map[string]string{
		"HOME":                         home,
		"MOTE_CONFIG_DIR":              configDir,
		"MOTE_PORT":                    "0",
		"MOTE_HOST":                    "127.0.0.1",
		"MOTE_ARTIFACTS_DIR":           artifactsDir,
		"MOTE_RECORDINGS_DIR":          recordingsDir,
		"MOTE_BUILD_CACHE_DIR":         buildCacheDir,
		"MOTE_WEB_DIST_DIR":            webDistDir,
		"MOTE_IDLE_REAPER_INTERVAL_MS": "600000",
	}
	getenv := func(key string) string {
		if value, ok := getenvMap[key]; ok {
			return value
		}
		return os.Getenv(key)
	}
	config := LoadConfig(getenv)
	config.Port = 0
	config.Host = "127.0.0.1"
	config.MaxSessions = 4
	config.ConfigDir = configDir
	config.ArtifactsDir = artifactsDir
	config.RecordingsDir = recordingsDir
	config.BuildCacheDir = buildCacheDir
	config.WebDistDir = webDistDir
	config.CorsOrigin = "*"
	config.AuthToken = opts.authToken
	config.LocalTrust = false
	fake := newFakeRunner()
	if opts.configure != nil {
		opts.configure(config, fake)
	}
	driver := NewDeviceDriver(config, fake, DeviceDriverOptions{
		NativeIosScreenshot:           testBoolPtr(false),
		ResolveIosFrameCaptureHelper:  opts.resolveFrameCaptureHelper,
		AndroidReadyTimeoutMs:         testIntPtr(1000),
		AndroidReadyPollMs:            testIntPtr(5),
		ResolveIosWindowCaptureHelper: opts.resolveWindowCaptureHelper,
	})
	hub := NewEventHub()
	manager := NewSessionManager(SessionManagerOptions{
		Config:   config,
		Driver:   driver,
		Hub:      hub,
		Hostname: "test-host",
	})
	iosHid := newFakeIosHidExecutor()
	androidShell := newFakeAndroidShellExecutor()
	nativeInputHub := opts.nativeInputHub
	if nativeInputHub == nil {
		nativeInputHub = NewNativeInputHub(NativeInputHubOptions{
			Config:  config,
			Manager: manager,
			CreateIosChannel: func(udid string) IosHidExecutor {
				return iosHid
			},
			CreateAndroidChannel: func(serial string) AndroidShellExecutor {
				return androidShell
			},
			PbcopyIos:     func(udid, text string) bool { return true },
			LaunchIosHome: func(udid string) bool { return true },
		})
	}
	axTreeHub := opts.axTreeHub
	if axTreeHub == nil {
		axTreeHub = NewAxTreeHub(AxTreeHubOptions{
			Config: config,
			Runner: fake,
			CreateIosChannel: func(udid string) *IosAxChannel {
				return nil
			},
			DumpAndroidXml: func(serial string) (string, error) {
				return defaultAndroidAXXML, nil
			},
		})
	}
	videoFactory := &testVideoFactory{}
	server, err := StartDaemonServer(ServerOptions{
		Config:             config,
		Manager:            manager,
		Hub:                hub,
		Runner:             fake,
		AxTreeHub:          axTreeHub,
		NativeInputHub:     nativeInputHub,
		VideoSourceFactory: videoFactory.Factory,
		LogSourceFactory: func(target LogSessionTarget, callbacks LogSourceCallbacks) LogSourceHandle {
			return &noopLogSource{}
		},
	})
	if err != nil {
		t.Fatalf("start server: %v", err)
	}
	t.Cleanup(func() { _ = server.Close() })
	return &testServerEnv{
		t:            t,
		config:       config,
		fake:         fake,
		driver:       driver,
		hub:          hub,
		manager:      manager,
		server:       server,
		iosHid:       iosHid,
		androidShell: androidShell,
		videoFactory: videoFactory,
		authToken:    opts.authToken,
	}
}

func (e *testServerEnv) request(method, path string, body any) (int, []byte) {
	return e.requestWithAuth(method, path, body, e.authToken)
}

func (e *testServerEnv) requestWithAuth(method, path string, body any, token string) (int, []byte) {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			e.t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequest(method, e.server.URL+path, reader)
	if err != nil {
		e.t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatalf("request %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, data
}

func (e *testServerEnv) requestJSON(method, path string, body any) (int, map[string]any) {
	return e.requestJSONWithAuth(method, path, body, e.authToken)
}

func (e *testServerEnv) requestJSONWithAuth(method, path string, body any, token string) (int, map[string]any) {
	status, raw := e.requestWithAuth(method, path, body, token)
	if len(bytes.TrimSpace(raw)) == 0 {
		return status, map[string]any{}
	}
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		e.t.Fatalf("decode %s %s (%d): %v body=%s", method, path, status, err, raw)
	}
	if obj, ok := parsed.(map[string]any); ok {
		return status, obj
	}
	return status, map[string]any{"array": parsed}
}

func (e *testServerEnv) requestArray(method, path string, body any) (int, []any) {
	status, raw := e.request(method, path, body)
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		e.t.Fatalf("decode %s %s (%d): %v body=%s", method, path, status, err, raw)
	}
	arr, _ := parsed.([]any)
	return status, arr
}

// ---------------------------------------------------------------------------
// Minimal RFC6455 test client

type testWSClient struct {
	t    *testing.T
	conn *wsConn
}

func dialTestWS(t *testing.T, rawURL string, headers http.Header) (*testWSClient, int, error) {
	t.Helper()
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, 0, err
	}
	conn, err := net.DialTimeout("tcp", parsed.Host, 3*time.Second)
	if err != nil {
		return nil, 0, err
	}
	keyBytes := make([]byte, 16)
	for i := range keyBytes {
		keyBytes[i] = byte(i + 1)
	}
	key := base64.StdEncoding.EncodeToString(keyBytes)
	var req strings.Builder
	fmt.Fprintf(&req, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n", parsed.RequestURI(), parsed.Host, key)
	for name, values := range headers {
		for _, value := range values {
			fmt.Fprintf(&req, "%s: %s\r\n", name, value)
		}
	}
	req.WriteString("\r\n")
	if _, err := conn.Write([]byte(req.String())); err != nil {
		_ = conn.Close()
		return nil, 0, err
	}
	reader := bufio.NewReader(conn)
	statusLine, err := reader.ReadString('\n')
	if err != nil {
		_ = conn.Close()
		return nil, 0, err
	}
	statusCode := 0
	fmt.Sscanf(statusLine, "HTTP/1.1 %d", &statusCode)
	// Consume headers.
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			_ = conn.Close()
			return nil, statusCode, err
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}
	if statusCode != 101 {
		_ = conn.Close()
		return nil, statusCode, fmt.Errorf("status %d", statusCode)
	}
	ws := &wsConn{conn: conn, br: reader}
	return &testWSClient{t: t, conn: ws}, statusCode, nil
}

func (c *testWSClient) sendText(text string) {
	c.t.Helper()
	if err := c.conn.writeFrame(wsOpcodeText, []byte(text)); err != nil {
		c.t.Fatalf("write frame: %v", err)
	}
}

func (c *testWSClient) sendJSON(value any) {
	c.t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		c.t.Fatalf("marshal ws json: %v", err)
	}
	c.sendText(string(data))
}

func (c *testWSClient) readText(timeout time.Duration) (string, []byte, error) {
	c.t.Helper()
	_ = c.conn.conn.SetReadDeadline(time.Now().Add(timeout))
	_, payload, err := c.conn.readMessage()
	if err != nil {
		return "", nil, err
	}
	return string(payload), payload, nil
}

func (c *testWSClient) readJSON(timeout time.Duration) (map[string]any, error) {
	text, _, err := c.readText(timeout)
	if err != nil {
		return nil, err
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		return nil, err
	}
	return parsed, nil
}

func (c *testWSClient) close() {
	_ = c.conn.conn.Close()
}

var _ = sha1.Sum
var _ = time.Second
