package daemon

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type scriptRunner struct {
	fn func(command string, args []string, options CommandOptions) (CommandOutput, error)
}

func (r *scriptRunner) Run(command string, args []string, options CommandOptions) (CommandOutput, error) {
	return r.fn(command, args, options)
}

func (r *scriptRunner) SpawnDetached(command string, args []string, options CommandOptions) (int, error) {
	return 1, nil
}

func (r *scriptRunner) Which(command string) string { return command }

func (r *scriptRunner) Kill(pid int, signal string) bool { return true }

func TestOpenAndroidAppWaitsForForeground(t *testing.T) {
	origTimeout := androidOpenForegroundTimeout
	origInterval := androidOpenForegroundPollInterval
	origSettle := androidOpenSettleDelay
	androidOpenForegroundTimeout = 2 * time.Second
	androidOpenForegroundPollInterval = 5 * time.Millisecond
	androidOpenSettleDelay = 0
	t.Cleanup(func() {
		androidOpenForegroundTimeout = origTimeout
		androidOpenForegroundPollInterval = origInterval
		androidOpenSettleDelay = origSettle
	})

	var polls atomic.Int32
	runner := &scriptRunner{fn: func(command string, args []string, options CommandOptions) (CommandOutput, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "resolve-activity") {
			return CommandOutput{ExitCode: 0, StdoutText: "com.android.settings/.Settings\n"}, nil
		}
		if strings.Contains(joined, "am start") {
			return CommandOutput{ExitCode: 0, StdoutText: "Starting: Intent\n"}, nil
		}
		if strings.Contains(joined, "dumpsys window") {
			n := polls.Add(1)
			if n < 3 {
				return CommandOutput{ExitCode: 0, StdoutText: "mCurrentFocus=Window{123 u0 com.google.android.apps.nexuslauncher/.NexusLauncherActivity}\n"}, nil
			}
			return CommandOutput{ExitCode: 0, StdoutText: "mCurrentFocus=Window{456 u0 com.android.settings/.Settings}\n"}, nil
		}
		return CommandOutput{ExitCode: 0}, nil
	}}

	driver := NewDeviceDriver(&Config{}, runner)

	err := driver.OpenApp(OpenAppParams{
		Platform: "android",
		DeviceID: "emulator-5554",
		Serial:   "emulator-5554",
		App:      "com.android.settings",
	})
	if err != nil {
		t.Fatalf("OpenApp returned error: %v", err)
	}
	if got := polls.Load(); got != 3 {
		t.Fatalf("expected 3 foreground polls, got %d", got)
	}
}

func TestOpenAndroidAppSkipsStartingWindows(t *testing.T) {
	origTimeout := androidOpenForegroundTimeout
	origInterval := androidOpenForegroundPollInterval
	origSettle := androidOpenSettleDelay
	androidOpenForegroundTimeout = 2 * time.Second
	androidOpenForegroundPollInterval = 5 * time.Millisecond
	androidOpenSettleDelay = 0
	t.Cleanup(func() {
		androidOpenForegroundTimeout = origTimeout
		androidOpenForegroundPollInterval = origInterval
		androidOpenSettleDelay = origSettle
	})

	var polls atomic.Int32
	runner := &scriptRunner{fn: func(command string, args []string, options CommandOptions) (CommandOutput, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "resolve-activity") {
			return CommandOutput{ExitCode: 0, StdoutText: "com.android.settings/.Settings\n"}, nil
		}
		if strings.Contains(joined, "am start") {
			return CommandOutput{ExitCode: 0, StdoutText: "Starting: Intent\n"}, nil
		}
		if strings.Contains(joined, "dumpsys window") {
			switch polls.Add(1) {
			case 1:
				return CommandOutput{ExitCode: 0, StdoutText: "mCurrentFocus=Window{111 u0 Splash Screen com.android.settings}\n"}, nil
			case 2:
				return CommandOutput{ExitCode: 0, StdoutText: "mCurrentFocus=Window{222 u0 SnapshotStartingWindow for taskId=42 com.android.settings}\n"}, nil
			default:
				return CommandOutput{ExitCode: 0, StdoutText: "mCurrentFocus=Window{456 u0 com.android.settings/.Settings}\n"}, nil
			}
		}
		return CommandOutput{ExitCode: 0}, nil
	}}

	driver := NewDeviceDriver(&Config{}, runner)

	err := driver.OpenApp(OpenAppParams{
		Platform: "android",
		DeviceID: "emulator-5554",
		Serial:   "emulator-5554",
		App:      "com.android.settings",
	})
	if err != nil {
		t.Fatalf("OpenApp returned error: %v", err)
	}
	if got := polls.Load(); got != 3 {
		t.Fatalf("expected 3 foreground polls skipping starting windows, got %d", got)
	}
}

func TestOpenAndroidAppForegroundTimeoutDoesNotFail(t *testing.T) {
	origTimeout := androidOpenForegroundTimeout
	origInterval := androidOpenForegroundPollInterval
	androidOpenForegroundTimeout = 25 * time.Millisecond
	androidOpenForegroundPollInterval = 5 * time.Millisecond
	t.Cleanup(func() {
		androidOpenForegroundTimeout = origTimeout
		androidOpenForegroundPollInterval = origInterval
	})

	var polls atomic.Int32
	runner := &scriptRunner{fn: func(command string, args []string, options CommandOptions) (CommandOutput, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "resolve-activity") {
			return CommandOutput{ExitCode: 0, StdoutText: "com.android.settings/.Settings\n"}, nil
		}
		if strings.Contains(joined, "am start") {
			return CommandOutput{ExitCode: 0, StdoutText: "Starting: Intent\n"}, nil
		}
		if strings.Contains(joined, "dumpsys window") {
			polls.Add(1)
			return CommandOutput{ExitCode: 0, StdoutText: "mCurrentFocus=Window{123 u0 com.google.android.apps.nexuslauncher/.NexusLauncherActivity}\n"}, nil
		}
		return CommandOutput{ExitCode: 0}, nil
	}}

	driver := NewDeviceDriver(&Config{}, runner)

	err := driver.OpenApp(OpenAppParams{
		Platform: "android",
		DeviceID: "emulator-5554",
		Serial:   "emulator-5554",
		App:      "com.android.settings",
	})
	if err != nil {
		t.Fatalf("OpenApp should not fail on foreground timeout, got: %v", err)
	}
	if got := polls.Load(); got < 2 {
		t.Fatalf("expected multiple foreground polls before timeout, got %d", got)
	}
}

func TestOpenAndroidAppForceStopRunsBeforeLaunch(t *testing.T) {
	origTimeout := androidOpenForegroundTimeout
	androidOpenForegroundTimeout = 20 * time.Millisecond
	t.Cleanup(func() { androidOpenForegroundTimeout = origTimeout })

	var calls []string
	runner := &scriptRunner{fn: func(command string, args []string, options CommandOptions) (CommandOutput, error) {
		calls = append(calls, command+" "+strings.Join(args, " "))
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "resolve-activity") {
			return CommandOutput{ExitCode: 0, StdoutText: "com.example.app/.MainActivity\n"}, nil
		}
		if strings.Contains(joined, "dumpsys window") {
			return CommandOutput{ExitCode: 0, StdoutText: "mCurrentFocus=Window{456 u0 com.example.app/.MainActivity}\n"}, nil
		}
		return CommandOutput{ExitCode: 0}, nil
	}}

	driver := NewDeviceDriver(&Config{}, runner)
	if err := driver.OpenApp(OpenAppParams{
		Platform:  "android",
		DeviceID:  "emulator-5554",
		Serial:    "emulator-5554",
		App:       "com.example.app",
		ForceStop: true,
	}); err != nil {
		t.Fatalf("OpenApp force-stop failed: %v", err)
	}
	forceStopIdx, startIdx := -1, -1
	for i, call := range calls {
		if strings.Contains(call, "shell am force-stop com.example.app") {
			forceStopIdx = i
		}
		if strings.Contains(call, "shell am start -n com.example.app/.MainActivity") {
			startIdx = i
		}
	}
	if forceStopIdx == -1 || startIdx == -1 || forceStopIdx >= startIdx {
		t.Fatalf("expected force-stop before am start, calls=%v", calls)
	}

	// Deep links must never run am force-stop on a URL.
	calls = nil
	if err := driver.OpenApp(OpenAppParams{
		Platform:  "android",
		DeviceID:  "emulator-5554",
		Serial:    "emulator-5554",
		App:       "myapp://home",
		ForceStop: true,
	}); err != nil {
		t.Fatalf("OpenApp deep link with force-stop failed: %v", err)
	}
	for _, call := range calls {
		if strings.Contains(call, "force-stop") {
			t.Fatalf("deep link must not call am force-stop, calls=%v", calls)
		}
	}
}

func TestAndroidStopSessionReturnsBeforeSlowTeardown(t *testing.T) {
	closedCh := make(chan string, 1)
	slowDriver := &fakeWarmableAndroidDriver{
		closeDelay: 120 * time.Millisecond,
		closedCh:   closedCh,
	}
	axHub := NewAxTreeHub(AxTreeHubOptions{
		AndroidDriver: slowDriver,
		DumpAndroidXml: func(serial string) (string, error) {
			return defaultAndroidAXXML, nil
		},
	})
	env := setupTestEnv(t, testServerOptions{
		axTreeHub: axHub,
		configure: func(config *Config, fake *fakeRunner) {
			fake.bootedAndroid = []string{"emulator-5554"}
		},
	})

	status, created := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "android", "deviceId": "emulator-5554", "record": false,
	})
	if status != 201 {
		t.Fatalf("create = %d %#v", status, created)
	}
	sessionID := fmt.Sprint(created["id"])

	// Populate axTreeHub target so StopSession triggers slowDriver.CloseSerial.
	status, _ = env.requestJSON("GET", "/api/sessions/"+sessionID+"/snapshot", nil)
	if status != 200 {
		t.Fatalf("snapshot = %d", status)
	}

	started := time.Now()
	status, stopped := env.requestJSON("POST", "/api/sessions/"+sessionID+"/stop", map[string]any{})
	elapsed := time.Since(started)
	if status != 200 || stopped["status"] != "stopped" {
		t.Fatalf("stop = %d %#v", status, stopped)
	}
	if elapsed >= 80*time.Millisecond {
		t.Fatalf("stop blocked on teardown: took %v (want <80ms, closeDelay=120ms)", elapsed)
	}

	select {
	case serial := <-closedCh:
		if serial != "emulator-5554" {
			t.Fatalf("closed serial = %q, want emulator-5554", serial)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async Android stop teardown to close driver")
	}
}
