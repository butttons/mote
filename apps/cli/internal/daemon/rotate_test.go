package daemon

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type rotateTestRunner struct {
	mu                sync.Mutex
	calls             []string
	androidRotation   string
	helperStdout      string // override; default echoes the requested orientation
	helperStderr      string
	helperExit        int
	helperSpawnErr    error
	helperOrientation map[string]string // last orientation reported per udid
}

func (r *rotateTestRunner) Run(command string, args []string, options CommandOptions) (CommandOutput, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	base := filepath.Base(command)
	r.calls = append(r.calls, base+" "+strings.Join(args, " "))
	switch base {
	case "adb":
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "settings get system user_rotation") {
			return CommandOutput{StdoutText: r.androidRotation + "\n"}, nil
		}
		if strings.Contains(joined, "settings put system user_rotation") && len(args) > 0 {
			r.androidRotation = args[len(args)-1]
		}
		return CommandOutput{}, nil
	case "ios-device-control":
		if r.helperSpawnErr != nil {
			return CommandOutput{}, r.helperSpawnErr
		}
		stdout := r.helperStdout
		if stdout == "" && r.helperExit == 0 && len(args) >= 3 {
			if r.helperOrientation == nil {
				r.helperOrientation = map[string]string{}
			}
			r.helperOrientation[args[0]] = args[2]
			stdout = `{"ok":true,"orientation":"` + args[2] + `","locked":false}` + "\n"
		}
		return CommandOutput{StdoutText: stdout, StderrText: r.helperStderr, ExitCode: r.helperExit}, nil
	}
	return CommandOutput{}, &CommandError{Command: command, Args: args, Message: "unexpected command " + command}
}

func (r *rotateTestRunner) SpawnDetached(command string, args []string, options CommandOptions) (int, error) {
	return 0, nil
}

func (r *rotateTestRunner) Which(command string) string {
	return filepath.Base(command)
}

func (r *rotateTestRunner) Kill(pid int, signal string) bool { return true }

func (r *rotateTestRunner) snapshotCalls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.calls))
	copy(out, r.calls)
	return out
}

func TestNextAndroidUserRotation(t *testing.T) {
	cases := map[string]string{
		"1":       "0",
		"3":       "0",
		"0":       "1",
		"2":       "1",
		"null":    "1",
		"":        "1",
		" 3\n":    "0",
		"  0 ":    "1",
		"garbage": "1",
	}
	for current, want := range cases {
		if got := nextAndroidUserRotation(current); got != want {
			t.Fatalf("nextAndroidUserRotation(%q) = %q, want %q", current, got, want)
		}
	}
}

func TestRotateAndroidQueriesDisablesAutoRotateAndToggles(t *testing.T) {
	for _, tc := range []struct {
		name    string
		current string
		want    string
	}{
		{name: "portrait zero", current: "0", want: "1"},
		{name: "portrait two", current: "2", want: "1"},
		{name: "portrait null", current: "null", want: "1"},
		{name: "landscape one", current: "1", want: "0"},
		{name: "landscape three", current: "3", want: "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &rotateTestRunner{androidRotation: tc.current}
			driver := NewDeviceDriver(nil, runner)
			err := driver.SendInput(SendInputParams{
				Platform: "android",
				Serial:   "emulator-5554",
				Input:    InputRequest{Type: "button", Button: "rotate"},
			})
			if err != nil {
				t.Fatalf("rotate failed: %v", err)
			}
			calls := runner.snapshotCalls()
			wantCalls := []string{
				"adb -s emulator-5554 shell settings get system user_rotation",
				"adb -s emulator-5554 shell settings put system accelerometer_rotation 0",
				"adb -s emulator-5554 shell settings put system user_rotation " + tc.want,
			}
			if len(calls) != len(wantCalls) {
				t.Fatalf("calls = %#v, want %#v", calls, wantCalls)
			}
			for i := range wantCalls {
				if calls[i] != wantCalls[i] {
					t.Fatalf("call %d = %q, want %q", i, calls[i], wantCalls[i])
				}
			}
			if runner.androidRotation != tc.want {
				t.Fatalf("androidRotation = %q, want %q", runner.androidRotation, tc.want)
			}
		})
	}
}

func newRotateIosDriver(runner *rotateTestRunner) *DeviceDriver {
	return NewDeviceDriver(nil, runner, DeviceDriverOptions{
		ResolveIosDeviceControlHelper: func() string { return "ios-device-control" },
	})
}

func TestIosRotateTarget(t *testing.T) {
	cases := map[string]string{
		"":                   "landscapeLeft",
		"portrait":           "landscapeLeft",
		"portraitUpsideDown": "landscapeLeft",
		"landscapeLeft":      "portrait",
		"landscapeRight":     "portrait",
		"garbage":            "portrait",
	}
	for current, want := range cases {
		if got := iosRotateTarget(current); got != want {
			t.Fatalf("iosRotateTarget(%q) = %q, want %q", current, got, want)
		}
	}
}

func TestRotateIosTogglesPerSessionThroughDeviceControlHelper(t *testing.T) {
	runner := &rotateTestRunner{}
	driver := newRotateIosDriver(runner)

	rotate := func(sessionID string) {
		t.Helper()
		err := driver.SendInput(SendInputParams{
			Platform:  "ios",
			SessionID: sessionID,
			UDID:      "UDID-A",
			Input:     InputRequest{Type: "button", Button: "rotate"},
		})
		if err != nil {
			t.Fatalf("rotate %s failed: %v", sessionID, err)
		}
	}

	rotate("sess_a")
	rotate("sess_a")
	rotate("sess_b")

	calls := runner.snapshotCalls()
	want := []string{
		"ios-device-control UDID-A rotate landscapeLeft",
		"ios-device-control UDID-A rotate portrait",
		"ios-device-control UDID-A rotate landscapeLeft",
	}
	if len(calls) != len(want) {
		t.Fatalf("calls = %#v, want %#v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("call %d = %q, want %q", i, calls[i], want[i])
		}
		if strings.Contains(calls[i], "osascript") {
			t.Fatalf("rotation must not script Simulator.app: %q", calls[i])
		}
	}
	if driver.sessionOrientation["sess_a"] != "portrait" {
		t.Fatalf("sess_a orientation = %q, want portrait", driver.sessionOrientation["sess_a"])
	}
	if driver.sessionOrientation["sess_b"] != "landscapeLeft" {
		t.Fatalf("sess_b orientation = %q, want landscapeLeft", driver.sessionOrientation["sess_b"])
	}
}

func TestRotateIosHelperErrorIsReportedAndKeepsState(t *testing.T) {
	runner := &rotateTestRunner{
		helperStdout: `{"ok":false,"error":"com.apple.coredevice.feature.remote.devicecontrol.orientation is not available (is the simulator booted?)"}` + "\n",
		helperExit:   1,
	}
	driver := newRotateIosDriver(runner)
	params := SendInputParams{
		Platform:  "ios",
		SessionID: "sess_ios",
		UDID:      "UDID-A",
		Input:     InputRequest{Type: "button", Button: "rotate"},
	}
	err := driver.SendInput(params)
	if err == nil {
		t.Fatal("expected error when the helper reports failure")
	}
	if !strings.Contains(err.Message, "iOS simulator rotation failed") || !strings.Contains(err.Message, "is the simulator booted") {
		t.Fatalf("error = %q, want the helper's reason", err.Message)
	}
	if driver.sessionOrientation["sess_ios"] != "" {
		t.Fatalf("orientation changed on failure: %q", driver.sessionOrientation["sess_ios"])
	}
	runner.helperStdout, runner.helperExit = "", 0
	if err := driver.SendInput(params); err != nil {
		t.Fatalf("retry failed: %v", err)
	}
	if driver.sessionOrientation["sess_ios"] != "landscapeLeft" {
		t.Fatalf("orientation after retry = %q, want landscapeLeft", driver.sessionOrientation["sess_ios"])
	}
}

func TestRotateIosSpawnFailureIsReported(t *testing.T) {
	runner := &rotateTestRunner{helperSpawnErr: errors.New("spawn ios-device-control ENOENT")}
	driver := newRotateIosDriver(runner)
	err := driver.SendInput(SendInputParams{
		Platform:  "ios",
		SessionID: "sess_ios",
		UDID:      "UDID-A",
		Input:     InputRequest{Type: "button", Button: "rotate"},
	})
	if err == nil || !strings.Contains(err.Message, "iOS simulator rotation failed") {
		t.Fatalf("error = %#v", err)
	}
}

func TestRotateIosRequiresHelperAndUdid(t *testing.T) {
	driver := NewDeviceDriver(nil, &rotateTestRunner{}, DeviceDriverOptions{
		ResolveIosDeviceControlHelper: func() string { return "" },
	})
	err := driver.SendInput(SendInputParams{Platform: "ios", SessionID: "s", UDID: "U", Input: InputRequest{Type: "button", Button: "rotate"}})
	if err == nil || !strings.Contains(err.Message, "device-control helper") {
		t.Fatalf("missing helper error = %#v", err)
	}
	driver = newRotateIosDriver(&rotateTestRunner{})
	err = driver.SendInput(SendInputParams{Platform: "ios", SessionID: "s", Input: InputRequest{Type: "button", Button: "rotate"}})
	if err == nil || !strings.Contains(err.Message, "UDID") {
		t.Fatalf("missing udid error = %#v", err)
	}
}

func TestIosRotateDirectionTargetAndMissingService(t *testing.T) {
	cases := []struct{ current, dir, want string }{
		{"", "left", "landscapeLeft"},
		{"portrait", "right", "landscapeRight"},
		{"landscapeLeft", "left", "portraitUpsideDown"},
		{"landscapeRight", "left", "portrait"},
	}
	for _, c := range cases {
		if got := iosRotateDirectionTarget(c.current, c.dir); got != c.want {
			t.Fatalf("%q %s = %q want %q", c.current, c.dir, got, c.want)
		}
	}
	if !iosOrientationServiceMissing("com.apple.coredevice.feature.remote.devicecontrol.orientation is not available (is the simulator booted?): Failed to find service x") {
		t.Fatal("expected missing-service detection")
	}
	if iosOrientationServiceMissing("the simulator did not answer within 8s") {
		t.Fatal("timeouts must not trigger the GSEvent fallback")
	}
}

func TestResolveIosTextSizeAcceptsCamelCase(t *testing.T) {
	got, err := resolveIosTextSize("extraLarge")
	if err != nil || got != "extra-large" {
		t.Fatalf("got %q, %v", got, err)
	}
	got, err = resolveIosTextSize("accessibilityExtraExtraLarge")
	if err != nil || got != "accessibility-extra-extra-large" {
		t.Fatalf("got %q, %v", got, err)
	}
}
