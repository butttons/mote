package daemon

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPrecompileNativeHelpersOnlyOnDarwin(t *testing.T) {
	var calls atomic.Int32
	fn := func() string {
		calls.Add(1)
		return "/tmp/fake-helper"
	}

	precompileNativeHelpersForOS("linux", fn, fn, fn)
	if got := calls.Load(); got != 0 {
		t.Fatalf("linux precompile called %d helpers, want 0", got)
	}

	precompileNativeHelpersForOS("darwin", fn, fn, fn)
	if got := calls.Load(); got != 3 {
		t.Fatalf("darwin precompile called %d helpers, want 3", got)
	}
}

type fakeWarmableAndroidDriver struct {
	mu          sync.Mutex
	warmed      []string
	warmCh      chan string
	closeDelay  time.Duration
	closedCh    chan string
	closedCount atomic.Int32
}

func (f *fakeWarmableAndroidDriver) Dump(serial string) (string, error) {
	return testAndroidDriverJSON, nil
}
func (f *fakeWarmableAndroidDriver) Tap(serial string, x, y float64) error { return nil }
func (f *fakeWarmableAndroidDriver) Swipe(serial string, x1, y1, x2, y2 float64, durationMs int) error {
	return nil
}
func (f *fakeWarmableAndroidDriver) Text(serial string, text string) error        { return nil }
func (f *fakeWarmableAndroidDriver) Screenshot(serial string) ([]byte, error)     { return makeTestPNG(10, 10), nil }
func (f *fakeWarmableAndroidDriver) Close()                                       {}
func (f *fakeWarmableAndroidDriver) CloseSerial(serial string) {
	if f.closeDelay > 0 {
		time.Sleep(f.closeDelay)
	}
	f.closedCount.Add(1)
	if f.closedCh != nil {
		select {
		case f.closedCh <- serial:
		default:
		}
	}
}
func (f *fakeWarmableAndroidDriver) Warm(serial string) error {
	f.mu.Lock()
	f.warmed = append(f.warmed, serial)
	f.mu.Unlock()
	if f.warmCh != nil {
		select {
		case f.warmCh <- serial:
		default:
		}
	}
	return nil
}

func TestEagerDriverWarmupOnAttachAndLease(t *testing.T) {
	// 1. Android attach & lease trigger background Warm(serial).
	warmCh := make(chan string, 4)
	androidDriver := &fakeWarmableAndroidDriver{warmCh: warmCh}

	env := setupTestEnv(t, testServerOptions{configure: func(config *Config, fake *fakeRunner) {
		fake.bootedAndroid = []string{"emulator-5554"}
	}})
	env.driver.SetAndroidAutomationDriver(androidDriver)

	status, attached := env.requestJSON("POST", "/api/sessions", map[string]any{
		"attach": true, "platform": "android", "deviceId": "emulator-5554", "record": false,
	})
	if status != 201 {
		t.Fatalf("attach android = %d %#v", status, attached)
	}
	select {
	case serial := <-warmCh:
		if serial != "emulator-5554" {
			t.Fatalf("warmed serial = %q, want emulator-5554", serial)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for eager Android driver warmup on attach")
	}

	// Lease a new Android session.
	status, leased := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "android", "templateId": "Pixel_8_API_36", "record": false,
	})
	if status != 201 {
		t.Fatalf("lease android = %d %#v", status, leased)
	}
	leasedSerial := leased["device"].(map[string]any)["udid"].(string)
	select {
	case serial := <-warmCh:
		if serial != leasedSerial {
			t.Fatalf("warmed leased serial = %q, want %q", serial, leasedSerial)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for eager Android driver warmup on lease")
	}

	// 2. iOS attach triggers background ios-driver Warm(udid).
	markerPath := filepath.Join(t.TempDir(), "ios-warmed.txt")
	fakeIosHelper := filepath.Join(t.TempDir(), "fake-ios-driver")
	helperScript := "#!/bin/sh\n" +
		"udid=\"$1\"\n" +
		"printf '%s\\n' \"$udid\" >> '" + markerPath + "'\n" +
		"printf '{\"ready\":true,\"udid\":\"%s\"}\\n' \"$udid\"\n" +
		"while IFS= read -r line; do\n" +
		"  case \"$line\" in\n" +
		"    *'\"quit\"'*) printf '{\"id\":1,\"ok\":true}\\n'; exit 0 ;;\n" +
		"    *) printf '{\"id\":1,\"ok\":true}\\n' ;;\n" +
		"  esac\n" +
		"done\n"
	if err := os.WriteFile(fakeIosHelper, []byte(helperScript), 0o755); err != nil {
		t.Fatal(err)
	}
	iosDriver := NewIosPersistentDriver(IosPersistentDriverOptions{
		HelperPath:   fakeIosHelper,
		ReadyTimeout: 2 * time.Second,
		QuitTimeout:  200 * time.Millisecond,
	})
	t.Cleanup(func() { iosDriver.Close() })

	udid := "CCCCCCCC-CCCC-4CCC-8CCC-CCCCCCCCCCCC"
	iosEnv := setupTestEnv(t, testServerOptions{configure: func(config *Config, fake *fakeRunner) {
		fake.bootedIOS = []fakeBootedDevice{{UDID: udid, Name: "iPhone 17 Pro", State: "Booted"}}
	}})
	iosEnv.driver.SetIosPersistentDriver(iosDriver)

	status, iosAttached := iosEnv.requestJSON("POST", "/api/sessions", map[string]any{
		"attach": true, "platform": "ios", "deviceId": udid, "record": false,
	})
	if status != 201 {
		t.Fatalf("attach ios = %d %#v", status, iosAttached)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(markerPath); err == nil && strings.Contains(string(data), udid) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for eager iOS driver warmup for %s", udid)
}

type hashSkipAdbRunner struct {
	mu          sync.Mutex
	remoteHash  string
	remoteDexOk bool
	calls       [][]string
	pushCount   int
}

func (r *hashSkipAdbRunner) Run(command string, args []string, options CommandOptions) (CommandOutput, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, append([]string{command}, args...))
	if len(args) >= 3 && args[2] == "push" {
		r.pushCount++
		r.remoteDexOk = true
		return CommandOutput{}, nil
	}
	if len(args) >= 4 && args[2] == "shell" {
		script := args[3]
		if strings.Contains(script, "cat "+androidDriverRemoteDexSHA256) {
			if r.remoteDexOk && r.remoteHash != "" {
				return CommandOutput{StdoutText: r.remoteHash + "\n"}, nil
			}
			return CommandOutput{}, nil
		}
		if strings.Contains(script, "> "+androidDriverRemoteDexSHA256) {
			// Extract hash written via: printf '%s\n' <hash> > <path>
			fields := strings.Fields(script)
			for i, field := range fields {
				if field == ">" && i > 0 {
					r.remoteHash = fields[i-1]
					break
				}
			}
			return CommandOutput{}, nil
		}
	}
	return CommandOutput{}, nil
}

func (r *hashSkipAdbRunner) SpawnDetached(command string, args []string, options CommandOptions) (int, error) {
	return 0, nil
}
func (r *hashSkipAdbRunner) Which(command string) string      { return "" }
func (r *hashSkipAdbRunner) Kill(pid int, signal string) bool { return false }

func TestPushAndroidDriverDexHashSkip(t *testing.T) {
	oldCache := nativeHelperCacheDirOverride
	nativeHelperCacheDirOverride = t.TempDir()
	t.Cleanup(func() { nativeHelperCacheDirOverride = oldCache })

	runner := &hashSkipAdbRunner{}

	// First push: missing on device -> pushes DEX and writes .sha256.
	if err := pushAndroidDriverDex(runner, "adb", "emulator-5554"); err != nil {
		t.Fatalf("first pushAndroidDriverDex: %v", err)
	}
	if runner.pushCount != 1 {
		t.Fatalf("first pushCount = %d, want 1", runner.pushCount)
	}
	if runner.remoteHash != androidDriverDexSHA256() {
		t.Fatalf("written remoteHash = %q, want %q", runner.remoteHash, androidDriverDexSHA256())
	}

	// Second push: remote .sha256 matches -> skips adb push!
	if err := pushAndroidDriverDex(runner, "adb", "emulator-5554"); err != nil {
		t.Fatalf("second pushAndroidDriverDex: %v", err)
	}
	if runner.pushCount != 1 {
		t.Fatalf("second pushCount = %d, want 1 (should have hash-skipped)", runner.pushCount)
	}

	// Stale remote hash -> pushes again and updates .sha256.
	runner.remoteHash = "0000000000000000000000000000000000000000000000000000000000000000"
	if err := pushAndroidDriverDex(runner, "adb", "emulator-5554"); err != nil {
		t.Fatalf("stale pushAndroidDriverDex: %v", err)
	}
	if runner.pushCount != 2 {
		t.Fatalf("stale pushCount = %d, want 2", runner.pushCount)
	}
	if runner.remoteHash != androidDriverDexSHA256() {
		t.Fatalf("updated remoteHash = %q, want %q", runner.remoteHash, androidDriverDexSHA256())
	}
}

func TestDetachSessionReturnsImmediatelyWithAsyncTeardown(t *testing.T) {
	closedCh := make(chan string, 1)
	slowAndroidDriver := &fakeWarmableAndroidDriver{
		closeDelay: 120 * time.Millisecond,
		closedCh:   closedCh,
	}
	axHub := NewAxTreeHub(AxTreeHubOptions{
		AndroidDriver: slowAndroidDriver,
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

	status, attached := env.requestJSON("POST", "/api/sessions", map[string]any{
		"attach": true, "platform": "android", "deviceId": "emulator-5554", "record": false,
	})
	if status != 201 {
		t.Fatalf("attach = %d %#v", status, attached)
	}
	sessionID := attached["id"].(string)

	// Populate axTreeHub target so StopSession triggers slowAndroidDriver.CloseSerial.
	status, _ = env.requestJSON("GET", "/api/sessions/"+sessionID+"/snapshot", nil)
	if status != 200 {
		t.Fatalf("snapshot = %d", status)
	}

	started := time.Now()
	status, stopped := env.requestJSON("POST", "/api/sessions/"+sessionID+"/stop", map[string]any{})
	elapsed := time.Since(started)
	if status != 200 || stopped["status"] != "stopped" || stopped["attached"] != true {
		t.Fatalf("detach = %d %#v", status, stopped)
	}
	if elapsed >= 80*time.Millisecond {
		t.Fatalf("detach blocked on teardown: took %v (want <80ms, closeDelay=120ms)", elapsed)
	}

	// Verify the background teardown actually completes.
	select {
	case serial := <-closedCh:
		if serial != "emulator-5554" {
			t.Fatalf("closed serial = %q, want emulator-5554", serial)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async detach teardown to close driver")
	}
}

func TestAxTreeCacheReuseAndInvalidation(t *testing.T) {
	var dumpCount atomic.Int32
	var clockMu sync.Mutex
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	axHub := NewAxTreeHub(AxTreeHubOptions{
		CacheTTL: 300 * time.Millisecond,
		NowFn:    nowFn,
		SleepFn: func(d time.Duration) {
			advance(d)
		},
		DumpAndroidXml: func(serial string) (string, error) {
			dumpCount.Add(1)
			return defaultAndroidAXXML, nil
		},
	})
	env := setupTestEnv(t, testServerOptions{
		axTreeHub: axHub,
		configure: func(config *Config, fake *fakeRunner) {
			fake.bootedAndroid = []string{"emulator-5554"}
		},
	})

	status, attached := env.requestJSON("POST", "/api/sessions", map[string]any{
		"attach": true, "platform": "android", "deviceId": "emulator-5554", "record": false,
	})
	if status != 201 {
		t.Fatalf("attach = %d %#v", status, attached)
	}
	sessionID := attached["id"].(string)

	// 1. wait "Continue" populates the 300ms cache with 1 dump.
	status, waited := env.requestJSON("POST", "/api/sessions/"+sessionID+"/wait", map[string]any{
		"text": "Continue",
	})
	if status != 200 || waited["matched"] != true {
		t.Fatalf("wait = %d %#v", status, waited)
	}
	if got := dumpCount.Load(); got != 1 {
		t.Fatalf("dumps after wait = %d, want 1", got)
	}

	// 2. find within 300ms reuses cached tree without a second dump.
	advance(50 * time.Millisecond)
	status, found := env.requestJSON("POST", "/api/sessions/"+sessionID+"/find", map[string]any{
		"text": "Continue",
	})
	if status != 200 || found["exists"] != true {
		t.Fatalf("find = %d %#v", status, found)
	}
	if got := dumpCount.Load(); got != 1 {
		t.Fatalf("dumps after cached find = %d, want 1", got)
	}

	// 3. tap by selector within 300ms reuses cached tree without a second dump,
	//    then invalidates the cache immediately.
	advance(50 * time.Millisecond)
	status, tapped := env.requestJSON("POST", "/api/sessions/"+sessionID+"/tap", map[string]any{
		"selector": "Continue",
	})
	if status != 200 || tapped["ok"] != true {
		t.Fatalf("tap = %d %#v", status, tapped)
	}
	if got := dumpCount.Load(); got != 1 {
		t.Fatalf("dumps after cached tap = %d, want 1", got)
	}
	if axHub.HasFreshSnapshot(sessionID) {
		t.Fatal("expected tap to invalidate AX snapshot cache immediately")
	}

	// 4. Subsequent selector tap after invalidation performs a fresh dump.
	status, tapped2 := env.requestJSON("POST", "/api/sessions/"+sessionID+"/tap", map[string]any{
		"selector": "Continue",
	})
	if status != 200 || tapped2["ok"] != true {
		t.Fatalf("second tap = %d %#v", status, tapped2)
	}
	if got := dumpCount.Load(); got != 2 {
		t.Fatalf("dumps after invalidated tap = %d, want 2", got)
	}

	// 5. Verify other mutating actions (fill, scroll, swipe, button/home/back, open) invalidate cache.
	mutatingActions := []struct {
		name string
		path string
		body map[string]any
	}{
		{"fill", "/fill", map[string]any{"selector": "Email input", "text": "a@b.com"}},
		{"scroll", "/scroll", map[string]any{"direction": "down"}},
		{"swipe", "/swipe", map[string]any{"x1": 0.5, "y1": 0.7, "x2": 0.5, "y2": 0.3}},
		{"home", "/input", map[string]any{"type": "button", "button": "home"}},
		{"back", "/input", map[string]any{"type": "button", "button": "back"}},
		{"open", "/open", map[string]any{"app": "com.example.app"}},
	}
	for _, action := range mutatingActions {
		status, _ = env.requestJSON("GET", "/api/sessions/"+sessionID+"/snapshot", nil)
		if status != 200 || !axHub.HasFreshSnapshot(sessionID) {
			t.Fatalf("snapshot before %s failed or not fresh (status=%d)", action.name, status)
		}
		status, res := env.requestJSON("POST", "/api/sessions/"+sessionID+action.path, action.body)
		if status != 200 {
			t.Fatalf("%s failed: %d %#v", action.name, status, res)
		}
		if axHub.HasFreshSnapshot(sessionID) {
			t.Fatalf("mutating action %s did not invalidate AX cache", action.name)
		}
	}

	// 6. TTL expiry (>300ms) invalidates cache.
	status, _ = env.requestJSON("GET", "/api/sessions/"+sessionID+"/snapshot", nil)
	if status != 200 || !axHub.HasFreshSnapshot(sessionID) {
		t.Fatalf("snapshot before TTL test failed")
	}
	beforeExpiryDumps := dumpCount.Load()
	advance(350 * time.Millisecond)
	if axHub.HasFreshSnapshot(sessionID) {
		t.Fatal("expected AX cache to expire after 300ms TTL")
	}
	status, _ = env.requestJSON("POST", "/api/sessions/"+sessionID+"/find", map[string]any{"text": "Continue"})
	if status != 200 {
		t.Fatalf("find after TTL = %d", status)
	}
	if dumpCount.Load() != beforeExpiryDumps+1 {
		t.Fatalf("expected fresh dump after TTL expiry: before=%d after=%d", beforeExpiryDumps, dumpCount.Load())
	}
}

func TestAdaptiveSettlePollSchedule(t *testing.T) {
	var mu sync.Mutex
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	sleeps := []time.Duration{}

	hub := NewAxTreeHub(AxTreeHubOptions{
		NowFn: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		},
		SleepFn: func(d time.Duration) {
			mu.Lock()
			sleeps = append(sleeps, d)
			now = now.Add(d)
			mu.Unlock()
		},
		DumpAndroidXml: func(serial string) (string, error) {
			return defaultAndroidAXXML, nil
		},
	})
	target := AxSessionTarget{SessionID: "sess_settle", Platform: "android", Serial: "emulator-5554", Width: 1080, Height: 2400}

	// QuietMs = 250ms requires sleeps: 25ms + 50ms + 100ms + 100ms = 275ms (>= 250ms).
	res, err := hub.SettleSnapshot("sess_settle", &target, SettleSnapshotOptions{
		QuietMs:   250,
		TimeoutMs: 2000,
	})
	if err != nil {
		t.Fatalf("SettleSnapshot error: %v", err)
	}
	if !res.Settled {
		t.Fatalf("expected Settled=true")
	}
	want := []time.Duration{
		25 * time.Millisecond,
		50 * time.Millisecond,
		100 * time.Millisecond,
		100 * time.Millisecond,
	}
	if len(sleeps) != len(want) {
		t.Fatalf("adaptive settle sleeps = %v, want %v", sleeps, want)
	}
	for i := range want {
		if sleeps[i] != want[i] {
			t.Fatalf("sleep[%d] = %v, want %v (all=%v)", i, sleeps[i], want[i], sleeps)
		}
	}
}

func TestRecordingTranscodeVideoToolboxAndFallback(t *testing.T) {
	// Case 1: darwin + h264_videotoolbox succeeds on first attempt.
	t.Run("darwin videotoolbox success", func(t *testing.T) {
		toolDir := t.TempDir()
		ffmpeg := writeFakeTranscodeFfmpeg(t, toolDir, "vt-ok-ffmpeg", `printf '%s\n' "$*" >> "$0.invocations"
out=""
for arg in "$@"; do out="$arg"; done
printf 'VT-ENCODED' > "$out"
`)
		t.Setenv("MOTE_FFMPEG_PATH", ffmpeg)

		dir := t.TempDir()
		input := filepath.Join(dir, "video.mp4")
		output := filepath.Join(dir, "video-720p.mp4")
		if err := os.WriteFile(input, []byte("RAW"), 0o644); err != nil {
			t.Fatal(err)
		}
		if apiErr := transcodeRecordingVideoForOS(input, output, Resolution720p, "darwin"); apiErr != nil {
			t.Fatalf("transcodeRecordingVideoForOS error: %v", apiErr)
		}
		got, err := os.ReadFile(output)
		if err != nil || string(got) != "VT-ENCODED" {
			t.Fatalf("output = %q err=%v", got, err)
		}
		invocations, err := os.ReadFile(ffmpeg + ".invocations")
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(invocations)), "\n")
		if len(lines) != 1 {
			t.Fatalf("expected 1 ffmpeg invocation, got %d: %q", len(lines), invocations)
		}
		if !strings.Contains(lines[0], "-c:v h264_videotoolbox") || !strings.Contains(lines[0], "-b:v 1500k") {
			t.Fatalf("expected h264_videotoolbox with -b:v 1500k, got %q", lines[0])
		}
	})

	// Case 2: darwin + h264_videotoolbox fails -> falls back cleanly to libx264.
	t.Run("darwin videotoolbox fallback to libx264", func(t *testing.T) {
		toolDir := t.TempDir()
		ffmpeg := writeFakeTranscodeFfmpeg(t, toolDir, "vt-fallback-ffmpeg", `printf '%s\n' "$*" >> "$0.invocations"
case "$*" in
  *h264_videotoolbox*)
    echo "Error initializing videotoolbox encoder" >&2
    exit 1
    ;;
esac
out=""
for arg in "$@"; do out="$arg"; done
printf 'X264-FALLBACK' > "$out"
`)
		t.Setenv("MOTE_FFMPEG_PATH", ffmpeg)

		dir := t.TempDir()
		input := filepath.Join(dir, "video.mp4")
		output := filepath.Join(dir, "video-720p.mp4")
		if err := os.WriteFile(input, []byte("RAW"), 0o644); err != nil {
			t.Fatal(err)
		}
		if apiErr := transcodeRecordingVideoForOS(input, output, Resolution720p, "darwin"); apiErr != nil {
			t.Fatalf("fallback transcode failed: %v", apiErr)
		}
		got, err := os.ReadFile(output)
		if err != nil || string(got) != "X264-FALLBACK" {
			t.Fatalf("output = %q err=%v", got, err)
		}
		invocations, err := os.ReadFile(ffmpeg + ".invocations")
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(invocations)), "\n")
		if len(lines) != 2 {
			t.Fatalf("expected 2 ffmpeg invocations (videotoolbox then libx264), got %d: %q", len(lines), invocations)
		}
		if !strings.Contains(lines[0], "h264_videotoolbox") {
			t.Fatalf("first attempt should try h264_videotoolbox: %q", lines[0])
		}
		if !strings.Contains(lines[1], "libx264") {
			t.Fatalf("second attempt should fall back to libx264: %q", lines[1])
		}
	})

	// Case 3: linux skips videotoolbox and uses libx264 directly.
	t.Run("linux uses libx264 directly", func(t *testing.T) {
		toolDir := t.TempDir()
		ffmpeg := writeFakeTranscodeFfmpeg(t, toolDir, "linux-ffmpeg", `printf '%s\n' "$*" >> "$0.invocations"
out=""
for arg in "$@"; do out="$arg"; done
printf 'X264-LINUX' > "$out"
`)
		t.Setenv("MOTE_FFMPEG_PATH", ffmpeg)

		dir := t.TempDir()
		input := filepath.Join(dir, "video.mp4")
		output := filepath.Join(dir, "video-540p.mp4")
		if err := os.WriteFile(input, []byte("RAW"), 0o644); err != nil {
			t.Fatal(err)
		}
		if apiErr := transcodeRecordingVideoForOS(input, output, Resolution540p, "linux"); apiErr != nil {
			t.Fatalf("linux transcode failed: %v", apiErr)
		}
		invocations, err := os.ReadFile(ffmpeg + ".invocations")
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(invocations)), "\n")
		if len(lines) != 1 || !strings.Contains(lines[0], "libx264") {
			t.Fatalf("linux invocations = %q, want single libx264 call", invocations)
		}
	})
}

func TestInstallHashSkipCache(t *testing.T) {
	fake := newFakeRunner()
	config := LoadConfig(func(string) string { return "" })
	config.BuildCacheDir = t.TempDir()
	driver := NewDeviceDriver(config, fake)

	apkPath := filepath.Join(t.TempDir(), "sample.apk")
	if err := os.WriteFile(apkPath, []byte("apk-bytes-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	countAdbInstalls := func() int {
		n := 0
		for _, call := range fake.snapshotCalls() {
			if call.Command == "adb" {
				for _, arg := range call.Args {
					if arg == "install" {
						n++
						break
					}
				}
			}
		}
		return n
	}

	grantFalse := false
	// 1. First install executes adb install and returns Cached=false.
	res1, apiErr := driver.InstallApp(InstallAppParams{
		Platform:         "android",
		DeviceID:         "emulator-5554",
		Serial:           "emulator-5554",
		FilePath:         apkPath,
		Filename:         "sample.apk",
		GrantPermissions: &grantFalse,
	})
	if apiErr != nil || !res1.OK || res1.Cached {
		t.Fatalf("first install = %#v err=%v", res1, apiErr)
	}
	if got := countAdbInstalls(); got != 1 {
		t.Fatalf("adb install count after first install = %d, want 1", got)
	}

	// 2. Reinstalling unchanged APK on same device skips adb install and returns Cached=true.
	res2, apiErr := driver.InstallApp(InstallAppParams{
		Platform:         "android",
		DeviceID:         "emulator-5554",
		Serial:           "emulator-5554",
		FilePath:         apkPath,
		Filename:         "sample.apk",
		GrantPermissions: &grantFalse,
	})
	if apiErr != nil || !res2.OK || !res2.Cached {
		t.Fatalf("cached install = %#v err=%v", res2, apiErr)
	}
	if got := countAdbInstalls(); got != 1 {
		t.Fatalf("adb install count after cached reinstall = %d, want 1", got)
	}

	// 3. Different device misses the cache and runs adb install.
	res3, apiErr := driver.InstallApp(InstallAppParams{
		Platform:         "android",
		DeviceID:         "emulator-5556",
		Serial:           "emulator-5556",
		FilePath:         apkPath,
		Filename:         "sample.apk",
		GrantPermissions: &grantFalse,
	})
	if apiErr != nil || !res3.OK || res3.Cached {
		t.Fatalf("other-device install = %#v err=%v", res3, apiErr)
	}
	if got := countAdbInstalls(); got != 2 {
		t.Fatalf("adb install count after other device = %d, want 2", got)
	}

	// 4. Modifying file size/modTime invalidates cache and reinstalls.
	if err := os.WriteFile(apkPath, []byte("apk-bytes-v2-longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	res4, apiErr := driver.InstallApp(InstallAppParams{
		Platform:         "android",
		DeviceID:         "emulator-5554",
		Serial:           "emulator-5554",
		FilePath:         apkPath,
		Filename:         "sample.apk",
		GrantPermissions: &grantFalse,
	})
	if apiErr != nil || !res4.OK || res4.Cached {
		t.Fatalf("modified install = %#v err=%v", res4, apiErr)
	}
	if got := countAdbInstalls(); got != 3 {
		t.Fatalf("adb install count after modified file = %d, want 3", got)
	}

	// 5. Destroying an owned device evicts its cache entries.
	_ = driver.DestroyDevice(DestroyDeviceParams{
		Platform: "android",
		DeviceID: "emulator-5554",
		Serial:   "emulator-5554",
		Attached: false,
	})
	res5, apiErr := driver.InstallApp(InstallAppParams{
		Platform:         "android",
		DeviceID:         "emulator-5554",
		Serial:           "emulator-5554",
		FilePath:         apkPath,
		Filename:         "sample.apk",
		GrantPermissions: &grantFalse,
	})
	if apiErr != nil || !res5.OK || res5.Cached {
		t.Fatalf("post-destroy install = %#v err=%v", res5, apiErr)
	}
	if got := countAdbInstalls(); got != 4 {
		t.Fatalf("adb install count after device destroy = %d, want 4", got)
	}

	// 6. URL-based installs also hit the install cache on repeat install to the same device.
	artifactServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.android.package-archive")
		_, _ = w.Write([]byte("url-apk-payload"))
	}))
	defer artifactServer.Close()

	urlRes1, apiErr := driver.InstallApp(InstallAppParams{
		Platform:         "android",
		DeviceID:         "emulator-5554",
		Serial:           "emulator-5554",
		URL:              artifactServer.URL + "/build.apk",
		GrantPermissions: &grantFalse,
	})
	if apiErr != nil || !urlRes1.OK || urlRes1.Cached {
		t.Fatalf("first URL install = %#v err=%v", urlRes1, apiErr)
	}
	if got := countAdbInstalls(); got != 5 {
		t.Fatalf("adb install count after first URL install = %d, want 5", got)
	}
	urlRes2, apiErr := driver.InstallApp(InstallAppParams{
		Platform:         "android",
		DeviceID:         "emulator-5554",
		Serial:           "emulator-5554",
		URL:              artifactServer.URL + "/build.apk",
		GrantPermissions: &grantFalse,
	})
	if apiErr != nil || !urlRes2.OK || !urlRes2.Cached {
		t.Fatalf("second URL install = %#v err=%v", urlRes2, apiErr)
	}
	if got := countAdbInstalls(); got != 5 {
		t.Fatalf("adb install count after cached URL install = %d, want 5", got)
	}
}
