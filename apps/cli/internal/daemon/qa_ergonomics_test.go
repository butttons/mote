package daemon

import (
	"strings"
	"testing"
)

func TestInferAndroidForegroundPackageFromElements(t *testing.T) {
	t.Run("picks majority non-system app over stale launcher nodes", func(t *testing.T) {
		elements := []AxElement{
			{Identifier: "com.google.android.apps.nexuslauncher:id/workspace"},
			{Identifier: "android:id/content"},
			{Identifier: "com.android.systemui:id/status_bar"},
			{Identifier: "com.example.app:id/header"},
			{Identifier: "com.example.app:id/title"},
			{Identifier: "com.example.app:id/cta_button"},
		}
		if got := inferAndroidForegroundPackageFromElements(elements); got != "com.example.app" {
			t.Fatalf("got %q, want %q", got, "com.example.app")
		}
	})

	t.Run("single widget on launcher does not override launcher", func(t *testing.T) {
		elements := []AxElement{
			{Identifier: "com.google.android.apps.nexuslauncher:id/workspace"},
			{Identifier: "com.google.android.apps.nexuslauncher:id/hotseat"},
			{Identifier: "com.example.app:id/widget_title"},
		}
		if got := inferAndroidForegroundPackageFromElements(elements); got != "" {
			t.Fatalf("expected empty inference for widget on launcher, got %q", got)
		}
	})

	t.Run("ignores system packages and ties", func(t *testing.T) {
		sysOnly := []AxElement{
			{Identifier: "android:id/content"},
			{Identifier: "com.android.systemui:id/clock"},
			{Identifier: "com.google.android.gms:id/title"},
		}
		if got := inferAndroidForegroundPackageFromElements(sysOnly); got != "" {
			t.Fatalf("expected empty inference for system-only tree, got %q", got)
		}
		tie := []AxElement{
			{Identifier: "com.example.one:id/a"},
			{Identifier: "com.example.two:id/b"},
		}
		if got := inferAndroidForegroundPackageFromElements(tie); got != "" {
			t.Fatalf("expected empty inference for tie, got %q", got)
		}
	})
}

func TestResolveForegroundHintReplacesStaleAndroidLauncher(t *testing.T) {
	state := sessionState{
		platform:         "android",
		foregroundApp:    "com.google.android.apps.nexuslauncher",
		hasForegroundApp: true,
	}
	if got := resolveForegroundHint(state, "com.example.app"); got != "com.example.app" {
		t.Fatalf("expected stale launcher to be replaced, got %q", got)
	}
	state.foregroundApp = "com.other.app"
	if got := resolveForegroundHint(state, "com.example.app"); got != "" {
		t.Fatalf("non-launcher unknown hint should not override, got %q", got)
	}
}

func TestExecuteSnapshotActionResolvesAndroidForegroundFromAxTree(t *testing.T) {
	axHub := NewAxTreeHub(AxTreeHubOptions{
		DumpAndroidXml: func(serial string) (string, error) {
			return `<hierarchy rotation="0">
  <node class="android.widget.FrameLayout" resource-id="com.example.app:id/root" text="" content-desc="" bounds="[0,0][1080,2400]" enabled="true">
    <node class="android.widget.TextView" resource-id="com.example.app:id/title" text="Welcome" content-desc="" bounds="[0,100][500,200]" enabled="true" />
  </node>
</hierarchy>`, nil
		},
	})
	env := setupTestEnv(t, testServerOptions{
		axTreeHub: axHub,
		configure: func(config *Config, fake *fakeRunner) {
			fake.androidForeground = "com.google.android.apps.nexuslauncher/.NexusLauncherActivity"
		},
	})
	status, session := env.requestJSON("POST", "/api/sessions", map[string]any{"platform": "android", "name": "qa-fg"})
	if status != 201 {
		t.Fatalf("lease status=%d body=%#v", status, session)
	}
	sessionID := session["id"].(string)

	env.manager.mu.Lock()
	rec := env.manager.records[sessionID]
	rec.state.foregroundApp = "com.google.android.apps.nexuslauncher"
	rec.state.hasForegroundApp = true
	env.manager.mu.Unlock()

	status, body := env.requestJSON("GET", "/api/sessions/"+sessionID+"/snapshot", nil)
	if status != 200 {
		t.Fatalf("snapshot status=%d body=%#v", status, body)
	}
	if got := body["foregroundApp"]; got != "com.example.app" {
		t.Fatalf("foregroundApp = %#v, want %q", got, "com.example.app")
	}
}

func TestExecuteOpenActionForceStopValidation(t *testing.T) {
	env := setupTestEnv(t, testServerOptions{})
	status, session := env.requestJSON("POST", "/api/sessions", map[string]any{"platform": "android", "name": "qa-open"})
	if status != 201 {
		t.Fatalf("lease status=%d body=%#v", status, session)
	}
	sessionID := session["id"].(string)

	status, body := env.requestJSON("POST", "/api/sessions/"+sessionID+"/open", map[string]any{
		"app":       "com.example.app",
		"forceStop": "yes",
	})
	if status != 400 {
		t.Fatalf("expected 400 for non-boolean forceStop, got %d (%#v)", status, body)
	}

	status, body = env.requestJSON("POST", "/api/sessions/"+sessionID+"/open", map[string]any{
		"app":       "com.example.app",
		"forceStop": true,
	})
	if status != 200 || body["ok"] != true {
		t.Fatalf("expected 200 for boolean forceStop, got %d (%#v)", status, body)
	}

	foundForceStop := false
	env.fake.mu.Lock()
	for _, call := range env.fake.calls {
		if call.Command == "adb" && strings.Contains(strings.Join(call.Args, " "), "shell am force-stop com.example.app") {
			foundForceStop = true
			break
		}
	}
	env.fake.mu.Unlock()
	if !foundForceStop {
		t.Fatal("expected adb shell am force-stop com.example.app to be invoked")
	}
}

func TestFilterLogLinesAndQueryParams(t *testing.T) {
	lines := []string{
		"12-21 19:00:01.001  100  200 D WifiScoreCard: noisy metric",
		"12-21 19:00:01.002  100  200 W BufferPoolAccessor2.0: bufferpool2",
		"12-21 19:00:01.003  555  666 I ReactNativeJS: Booting com.example.app",
		"12-21 19:00:01.004  555  666 E ReactNativeJS: Boom timeout on com.example.app",
		"12-21 19:00:01.005  555  666 I OtherTag: com.example.app healthy",
	}

	byTag := filterLogLines(lines, SessionLogsFilter{Tag: "ReactNativeJS"})
	if len(byTag) != 2 {
		t.Fatalf("tag filter got %d lines: %v", len(byTag), byTag)
	}
	byAll := filterLogLines(lines, SessionLogsFilter{App: "com.example.app", Tag: "reactnativejs", Grep: "timeout"})
	if len(byAll) != 1 || !strings.Contains(byAll[0], "Boom timeout") {
		t.Fatalf("combined filter got %v", byAll)
	}

	// Verify driver fetches expanded tail + filters logs.
	var seenArgs []string
	runner := &scriptRunner{fn: func(command string, args []string, options CommandOptions) (CommandOutput, error) {
		seenArgs = append([]string(nil), args...)
		return CommandOutput{ExitCode: 0, StdoutText: strings.Join(lines, "\n")}, nil
	}}
	drv := NewDeviceDriver(&Config{}, runner)
	filtered, devErr := drv.SessionLogs(SessionLogsParams{
		Platform: "android",
		DeviceID: "emulator-5554",
		Serial:   "emulator-5554",
		Lines:    10,
		Tag:      "ReactNativeJS",
		Grep:     "Booting",
	})
	if devErr != nil {
		t.Fatalf("SessionLogs error: %v", devErr)
	}
	if len(filtered) != 1 || !strings.Contains(filtered[0], "Booting") {
		t.Fatalf("filtered logs = %v", filtered)
	}
	if joined := strings.Join(seenArgs, " "); !strings.Contains(joined, "-t 500") {
		t.Fatalf("expected expanded logcat tail when filtering, got args: %v", seenArgs)
	}
}

func TestLogsAndVitalsHTTPMetadata(t *testing.T) {
	env := setupTestEnv(t, testServerOptions{
		configure: func(config *Config, fake *fakeRunner) {
			fake.androidLogs = []string{
				"12-21 19:00:01.001  100  200 D WifiScoreCard: noise",
				"12-21 19:00:01.002  555  666 I ReactNativeJS: ready com.example.app",
			}
		},
	})

	status, iosSess := env.requestJSON("POST", "/api/sessions", map[string]any{"platform": "ios", "device": "iPhone 17 Pro", "name": "qa-ios-vitals"})
	if status != 201 {
		t.Fatalf("ios lease status=%d body=%#v", status, iosSess)
	}
	iosID := iosSess["id"].(string)
	status, iosVitals := env.requestJSON("GET", "/api/sessions/"+iosID+"/vitals", nil)
	if status != 200 {
		t.Fatalf("ios vitals status=%d body=%#v", status, iosVitals)
	}
	if iosVitals["scope"] != "app" || iosVitals["cpuNote"] == "" || iosVitals["cpuCores"].(float64) < 1 {
		t.Fatalf("ios vitals metadata = %#v", iosVitals)
	}

	status, androidSess := env.requestJSON("POST", "/api/sessions", map[string]any{"platform": "android", "name": "qa-android-vitals"})
	if status != 201 {
		t.Fatalf("android lease status=%d body=%#v", status, androidSess)
	}
	androidID := androidSess["id"].(string)
	status, androidVitals := env.requestJSON("GET", "/api/sessions/"+androidID+"/vitals", nil)
	if status != 200 {
		t.Fatalf("android vitals status=%d body=%#v", status, androidVitals)
	}
	if androidVitals["scope"] != "emulator" || androidVitals["cpuNote"] == "" || androidVitals["cpuCores"].(float64) < 1 {
		t.Fatalf("android vitals metadata = %#v", androidVitals)
	}

	status, logsBody := env.requestJSON("GET", "/api/sessions/"+androidID+"/logs?tag=ReactNativeJS&app=com.example.app&grep=ready", nil)
	if status != 200 {
		t.Fatalf("logs status=%d body=%#v", status, logsBody)
	}
	gotLines, _ := logsBody["lines"].([]any)
	if len(gotLines) != 1 || !strings.Contains(gotLines[0].(string), "ready com.example.app") {
		t.Fatalf("filtered HTTP logs = %#v", logsBody)
	}
}
