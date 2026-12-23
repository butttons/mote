package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeCrashRunner struct {
	mu      sync.Mutex
	calls   int
	command string
	args    []string
	options CommandOptions
	output  CommandOutput
	err     error
}

func (f *fakeCrashRunner) Run(command string, args []string, options CommandOptions) (CommandOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.command = command
	f.args = append([]string(nil), args...)
	f.options = options
	return f.output, f.err
}

func mustMarshalCrashFixture(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	return data
}

func writeCrashFixture(t *testing.T, dir, name string, data []byte, modTime time.Time) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if err := os.Chtimes(path, modTime, modTime); err != nil {
		t.Fatalf("chtimes %s: %v", path, err)
	}
	return path
}

func logcatCrashLine(ts time.Time, priority, tag, message string) string {
	return fmt.Sprintf("%s %5d %5d %s %s: %s", ts.Format("01-02 15:04:05.000"), 1234, 1234, priority, tag, message)
}

func TestCrashLogsIOSParsesIPSAndClassicReports(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	reportsDir := filepath.Join(home, "Library", "Logs", "DiagnosticReports")
	now := time.Now()
	since := now.Add(-time.Hour)
	recent := now.Add(-time.Minute)

	ipsTS := time.Date(2025, 1, 15, 10, 20, 30, 0, time.FixedZone("PST", -8*3600))
	frames := make([]any, 0, 35)
	for i := 0; i < 35; i++ {
		frames = append(frames, map[string]any{
			"imageIndex":     0,
			"imageOffset":    0x1000 + i,
			"symbol":         fmt.Sprintf("-[MyApp frame%d]", i),
			"symbolLocation": 12 + i,
		})
	}
	header := map[string]any{
		"app_name":  "MyApp",
		"bundleID":  "com.example.myapp",
		"timestamp": ipsTS.Format("2006-01-02 15:04:05.00 -0700"),
	}
	body := map[string]any{
		"exception":      map[string]any{"type": "EXC_BAD_ACCESS", "signal": "SIGSEGV"},
		"faultingThread": 1,
		"threads": []any{
			map[string]any{
				"triggered": false,
				"frames":    []any{map[string]any{"imageIndex": 1, "imageOffset": 1, "symbol": "other-thread"}},
			},
			map[string]any{"triggered": true, "frames": frames},
		},
		"usedImages": []any{
			map[string]any{"name": "MyApp"},
			map[string]any{"name": "Other"},
		},
	}
	ipsData := append(mustMarshalCrashFixture(t, header), '\n')
	ipsData = append(ipsData, mustMarshalCrashFixture(t, body)...)
	ipsData = append(ipsData, '\n')
	ipsPath := writeCrashFixture(t, reportsDir, "MyApp-2025-01-15-102030.ips", ipsData, recent)

	crashTS := time.Date(2025, 1, 16, 11, 22, 33, 123400000, time.FixedZone("PST", -8*3600))
	crashLines := []string{
		"Incident Identifier: ABC",
		"Process:             MyApp [999]",
		"Identifier:          com.example.myapp",
		"Date/Time:           " + crashTS.Format("2006-01-02 15:04:05.0000 -0700"),
		"Exception Type:      EXC_ARM_DA_ALIGN (SIGBUS)",
		"Triggered by Thread: 1",
		"",
		"Thread 0:",
		"0   libsystem_kernel.dylib 0x1 __workq_kernreturn + 8",
		"Thread 1 Crashed:",
	}
	for i := 0; i < 35; i++ {
		crashLines = append(crashLines, fmt.Sprintf("%d   libsystem_kernel.dylib 0x%x frame%d + %d", i, 0x200+i, i, i))
	}
	crashLines = append(crashLines, "", "Binary Images:", "0x1 - 0x2 MyApp")
	crashPath := writeCrashFixture(t, reportsDir, "MyApp-2025-01-16-112233.crash", []byte(strings.Join(crashLines, "\n")), recent)

	// Old report is filtered out by modtime.
	writeCrashFixture(t, reportsDir, "MyApp-old.ips", ipsData, since.Add(-time.Minute))
	// Recent report for another bundle is filtered out.
	otherHeader := map[string]any{
		"app_name":  "OtherApp",
		"bundleID":  "com.other.app",
		"timestamp": ipsTS.Format("2006-01-02 15:04:05.00 -0700"),
	}
	otherBody := map[string]any{
		"exception": map[string]any{"type": "EXC_CRASH", "signal": "SIGABRT"},
	}
	otherData := append(mustMarshalCrashFixture(t, otherHeader), '\n')
	otherData = append(otherData, mustMarshalCrashFixture(t, otherBody)...)
	otherData = append(otherData, '\n')
	writeCrashFixture(t, reportsDir, "OtherApp-recent.ips", otherData, recent)
	// Malformed and non-report files are skipped.
	writeCrashFixture(t, reportsDir, "MyApp-bad.ips", []byte("{not json"), recent)
	writeCrashFixture(t, reportsDir, "MyApp-notes.txt", []byte("FATAL EXCEPTION"), recent)

	reports, err := CollectCrashReports(context.Background(), "ios", "", "com.example.myapp", since)
	if err != nil {
		t.Fatalf("CollectCrashReports error: %v", err)
	}
	if len(reports) != 2 {
		t.Fatalf("reports = %d, want 2: %#v", len(reports), reports)
	}
	if reports[0].Source != crashPath {
		t.Fatalf("reports not sorted newest first: %q then %q", reports[0].Source, reports[1].Source)
	}

	find := func(path string) *CrashReport {
		for i := range reports {
			if reports[i].Source == path {
				return &reports[i]
			}
		}
		return nil
	}

	ips := find(ipsPath)
	if ips == nil {
		t.Fatalf("missing ips report; got %#v", reports)
	}
	if ips.Platform != "ios" || ips.Process != "MyApp" || ips.BundleID != "com.example.myapp" {
		t.Fatalf("ips report header = %#v", ips)
	}
	if !ips.Timestamp.Equal(ipsTS) {
		t.Fatalf("ips timestamp = %v, want %v", ips.Timestamp, ipsTS)
	}
	if ips.ExceptionType != "EXC_BAD_ACCESS (SIGSEGV)" {
		t.Fatalf("ips exception type = %q", ips.ExceptionType)
	}
	if len(ips.Stack) != 30 {
		t.Fatalf("ips stack len = %d, want 30", len(ips.Stack))
	}
	if !strings.Contains(ips.Stack[0], "-[MyApp frame0]") ||
		!strings.Contains(ips.Stack[0], "MyApp") ||
		!strings.Contains(ips.Stack[0], "0x1000") {
		t.Fatalf("ips stack[0] = %q", ips.Stack[0])
	}
	if !strings.Contains(ips.Stack[29], "frame29") {
		t.Fatalf("ips stack[29] = %q", ips.Stack[29])
	}
	for _, line := range ips.Stack {
		if strings.Contains(line, "frame30") || strings.Contains(line, "other-thread") {
			t.Fatalf("ips stack unexpectedly contains %q", line)
		}
	}

	classic := find(crashPath)
	if classic == nil {
		t.Fatalf("missing classic crash report; got %#v", reports)
	}
	if classic.Platform != "ios" || classic.Process != "MyApp" || classic.BundleID != "com.example.myapp" {
		t.Fatalf("classic header = %#v", classic)
	}
	if !classic.Timestamp.Equal(crashTS) {
		t.Fatalf("classic timestamp = %v, want %v", classic.Timestamp, crashTS)
	}
	if classic.ExceptionType != "EXC_ARM_DA_ALIGN (SIGBUS)" {
		t.Fatalf("classic exception type = %q", classic.ExceptionType)
	}
	if len(classic.Stack) != 30 {
		t.Fatalf("classic stack len = %d, want 30", len(classic.Stack))
	}
	if !strings.Contains(classic.Stack[0], "frame0") || !strings.Contains(classic.Stack[29], "frame29") {
		t.Fatalf("classic stack boundaries = %q ... %q", classic.Stack[0], classic.Stack[29])
	}
	for _, line := range classic.Stack {
		if strings.Contains(line, "frame30") || strings.Contains(line, "__workq_kernreturn") {
			t.Fatalf("classic stack unexpectedly contains %q", line)
		}
	}
}

func TestCrashLogsIOSMatchesAppNameAndHandlesMissingDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	reportsDir := filepath.Join(home, "Library", "Logs", "DiagnosticReports")
	mod := time.Now().Add(-time.Minute)

	crash := strings.Join([]string{
		"Process: MyApp [42]",
		"Date/Time: 2025-02-03 04:05:06.7890 -0800",
		"Exception Type: EXC_CRASH (SIGABRT)",
		"Thread 0 Crashed:",
		"0   libsystem_kernel.dylib 0x1 abort + 12",
		"",
	}, "\n")
	appPath := writeCrashFixture(t, reportsDir, "MyApp-2025-02-03.crash", []byte(crash), mod)
	writeCrashFixture(t, reportsDir, "OtherApp-2025-02-03.crash", []byte("Process: OtherApp [43]\nException Type: EXC_BAD_ACCESS\n"), mod)

	reports, err := CollectCrashReports(context.Background(), "ios", "", "com.example.myapp", time.Time{})
	if err != nil {
		t.Fatalf("CollectCrashReports error: %v", err)
	}
	if len(reports) != 1 {
		t.Fatalf("reports = %d, want 1: %#v", len(reports), reports)
	}
	if reports[0].Source != appPath || reports[0].Process != "MyApp" || reports[0].ExceptionType != "EXC_CRASH (SIGABRT)" {
		t.Fatalf("report = %#v", reports[0])
	}
	if len(reports[0].Stack) != 1 || !strings.Contains(reports[0].Stack[0], "abort") {
		t.Fatalf("report stack = %#v", reports[0].Stack)
	}

	missingHome := t.TempDir()
	t.Setenv("HOME", missingHome)
	reports, err = CollectCrashReports(context.Background(), "ios", "", "com.example.myapp", time.Time{})
	if err != nil {
		t.Fatalf("CollectCrashReports missing dir error: %v", err)
	}
	if len(reports) != 0 {
		t.Fatalf("reports in missing dir = %#v", reports)
	}
}

func TestCrashLogsAndroidParsesFatalAndNativeBlocks(t *testing.T) {
	now := time.Now()
	fatalTS := now.Add(-2 * time.Minute)
	nativeTS := now.Add(-time.Minute)
	oldTS := now.Add(-time.Hour)
	since := now.Add(-10 * time.Minute)

	lines := []string{}
	// Old matching block, filtered by since.
	lines = append(lines,
		logcatCrashLine(oldTS, "E", "AndroidRuntime", "FATAL EXCEPTION: main"),
		logcatCrashLine(oldTS, "E", "AndroidRuntime", "Process: com.example.app, PID: 1234"),
		logcatCrashLine(oldTS, "E", "AndroidRuntime", "java.lang.IllegalStateException: old"),
	)
	// Current fatal block.
	lines = append(lines,
		logcatCrashLine(fatalTS, "E", "AndroidRuntime", "FATAL EXCEPTION: main"),
		logcatCrashLine(fatalTS, "E", "AndroidRuntime", "Process: com.example.app, PID: 1234"),
		logcatCrashLine(fatalTS, "E", "AndroidRuntime", "java.lang.IllegalStateException: boom"),
	)
	for i := 0; i < 35; i++ {
		lines = append(lines, logcatCrashLine(fatalTS, "E", "AndroidRuntime",
			fmt.Sprintf("\tat com.example.app.MainActivity.method%d(MainActivity.kt:%d)", i, i)))
	}
	// Current block for a different package, filtered by bundleID.
	lines = append(lines,
		logcatCrashLine(fatalTS, "E", "AndroidRuntime", "FATAL EXCEPTION: main"),
		logcatCrashLine(fatalTS, "E", "AndroidRuntime", "Process: com.other.app, PID: 4321"),
		logcatCrashLine(fatalTS, "E", "AndroidRuntime", "java.lang.RuntimeException: other"),
	)
	// Native SIGSEGV block.
	lines = append(lines,
		logcatCrashLine(nativeTS, "F", "libc", "Fatal signal 11 (SIGSEGV), code 1 (SEGV_MAPERR), fault addr 0x0 in tid 2001 (RenderThread), pid 2000"),
		logcatCrashLine(nativeTS, "F", "DEBUG", "pid: 2000, tid: 2001, name: RenderThread  >>> com.example.app <<<"),
	)
	for i := 0; i < 3; i++ {
		lines = append(lines, logcatCrashLine(nativeTS, "F", "DEBUG",
			fmt.Sprintf("    #%02d pc 000000000000%04x  /data/app/libfoo.so (crash+%d)", i, i*16, i)))
	}
	raw := strings.Join(lines, "\n") + "\n"

	fake := &fakeCrashRunner{output: CommandOutput{StdoutText: raw}}
	old := crashExecRunner
	crashExecRunner = fake
	defer func() { crashExecRunner = old }()

	reports, err := CollectCrashReports(context.Background(), "android", "emulator-5554", "com.example.app", since)
	if err != nil {
		t.Fatalf("CollectCrashReports error: %v", err)
	}
	if fake.calls != 1 {
		t.Fatalf("runner calls = %d, want 1", fake.calls)
	}
	if fake.command != "adb" {
		t.Fatalf("command = %q, want adb", fake.command)
	}
	wantArgs := []string{"-s", "emulator-5554", "logcat", "-b", "crash", "-d", "-v", "time"}
	if len(fake.args) != len(wantArgs) {
		t.Fatalf("args = %#v, want %#v", fake.args, wantArgs)
	}
	for i := range wantArgs {
		if fake.args[i] != wantArgs[i] {
			t.Fatalf("args = %#v, want %#v", fake.args, wantArgs)
		}
	}
	if fake.options.TimeoutMs <= 0 {
		t.Fatalf("timeout = %d, want > 0", fake.options.TimeoutMs)
	}

	if len(reports) != 2 {
		t.Fatalf("reports = %d, want 2: %#v", len(reports), reports)
	}
	native := reports[0]
	if native.Process != "com.example.app" || native.BundleID != "com.example.app" {
		t.Fatalf("native process/bundle = %#v", native)
	}
	if native.ExceptionType != "SIGSEGV" {
		t.Fatalf("native exception type = %q", native.ExceptionType)
	}
	if native.Timestamp.UnixMilli() != nativeTS.UnixMilli() {
		t.Fatalf("native timestamp = %v, want ~%v", native.Timestamp, nativeTS)
	}
	if len(native.Stack) != 3 || !strings.Contains(native.Stack[0], "#00 pc") {
		t.Fatalf("native stack = %#v", native.Stack)
	}

	fatal := reports[1]
	if fatal.Process != "com.example.app" || fatal.BundleID != "com.example.app" {
		t.Fatalf("fatal process/bundle = %#v", fatal)
	}
	if fatal.ExceptionType != "java.lang.IllegalStateException" {
		t.Fatalf("fatal exception type = %q", fatal.ExceptionType)
	}
	if fatal.Timestamp.UnixMilli() != fatalTS.UnixMilli() {
		t.Fatalf("fatal timestamp = %v, want ~%v", fatal.Timestamp, fatalTS)
	}
	if len(fatal.Stack) != 30 {
		t.Fatalf("fatal stack len = %d, want 30", len(fatal.Stack))
	}
	if !strings.Contains(fatal.Stack[0], "IllegalStateException") {
		t.Fatalf("fatal stack[0] = %q", fatal.Stack[0])
	}
	if !strings.Contains(fatal.Stack[1], "method0") || !strings.Contains(fatal.Stack[29], "method28") {
		t.Fatalf("fatal stack boundaries = %q ... %q", fatal.Stack[1], fatal.Stack[29])
	}
	for _, line := range fatal.Stack {
		if strings.Contains(line, "method29") || strings.Contains(line, "com.other.app") {
			t.Fatalf("fatal stack unexpectedly contains %q", line)
		}
	}
}

func TestCrashLogsAndroidLogcatYearRollover(t *testing.T) {
	now := time.Date(2025, 1, 2, 0, 10, 0, 0, time.UTC)
	raw := strings.Join([]string{
		"12-31 23:55:00.000  100  100 E AndroidRuntime: FATAL EXCEPTION: main",
		"12-31 23:55:00.000  100  100 E AndroidRuntime: Process: com.example.app, PID: 100",
		"12-31 23:55:00.000  100  100 E AndroidRuntime: java.lang.RuntimeException: boom",
		"12-31 23:55:00.000  100  100 E AndroidRuntime: \tat com.example.app.Foo.bar(Foo.kt:7)",
	}, "\n")
	reports := parseAndroidCrashLogcat(raw, now)
	if len(reports) != 1 {
		t.Fatalf("reports = %d, want 1: %#v", len(reports), reports)
	}
	report := reports[0]
	wantTS := time.Date(2024, 12, 31, 23, 55, 0, 0, time.UTC)
	if !report.Timestamp.Equal(wantTS) {
		t.Fatalf("timestamp = %v, want %v", report.Timestamp, wantTS)
	}
	if report.Process != "com.example.app" || report.ExceptionType != "java.lang.RuntimeException" {
		t.Fatalf("report = %#v", report)
	}
	if len(report.Stack) != 2 || !strings.Contains(report.Stack[1], "Foo.bar") {
		t.Fatalf("stack = %#v", report.Stack)
	}
}

func TestCrashLogsAndroidRunnerErrorAndUnsupportedPlatform(t *testing.T) {
	old := crashExecRunner
	defer func() { crashExecRunner = old }()

	crashExecRunner = &fakeCrashRunner{err: errors.New("device offline")}
	reports, err := CollectCrashReports(context.Background(), "android", "serial-1", "com.example.app", time.Time{})
	if err == nil || !strings.Contains(err.Error(), "device offline") {
		t.Fatalf("err = %v, want device offline", err)
	}
	if len(reports) != 0 {
		t.Fatalf("reports = %#v, want none", reports)
	}

	empty := &fakeCrashRunner{output: CommandOutput{StdoutText: ""}}
	crashExecRunner = empty
	reports, err = CollectCrashReports(context.Background(), "android", "", "", time.Time{})
	if err != nil {
		t.Fatalf("CollectCrashReports empty error: %v", err)
	}
	if len(reports) != 0 {
		t.Fatalf("reports = %#v, want none", reports)
	}
	wantArgs := []string{"logcat", "-b", "crash", "-d", "-v", "time"}
	if len(empty.args) != len(wantArgs) {
		t.Fatalf("empty-serial args = %#v, want %#v", empty.args, wantArgs)
	}
	for i := range wantArgs {
		if empty.args[i] != wantArgs[i] {
			t.Fatalf("empty-serial args = %#v, want %#v", empty.args, wantArgs)
		}
	}

	if _, err := CollectCrashReports(context.Background(), "windows", "", "", time.Time{}); err == nil {
		t.Fatal("unsupported platform should error")
	}
}

func TestCrashLogsWriteCrashReports(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "rec-1")
	ts := time.Date(2025, 3, 4, 5, 6, 7, 0, time.FixedZone("PST", -8*3600))
	reports := []CrashReport{{
		Platform:      "ios",
		Process:       "MyApp",
		BundleID:      "com.example.myapp",
		Timestamp:     ts,
		ExceptionType: "EXC_BAD_ACCESS (SIGSEGV)",
		Stack:         []string{"0  MyApp  0x1000  main + 1"},
		Source:        "/tmp/MyApp.ips",
	}}
	if err := WriteCrashReports(dir, reports); err != nil {
		t.Fatalf("WriteCrashReports error: %v", err)
	}
	path := filepath.Join(dir, RecordingCrashReportsFile)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read crashes.json: %v", err)
	}
	var got []CrashReport
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal crashes.json: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("crashes.json len = %d, want 1", len(got))
	}
	if got[0].Platform != "ios" || got[0].Process != "MyApp" || got[0].BundleID != "com.example.myapp" ||
		got[0].ExceptionType != "EXC_BAD_ACCESS (SIGSEGV)" || got[0].Source != "/tmp/MyApp.ips" {
		t.Fatalf("crashes.json report = %#v", got[0])
	}
	if !got[0].Timestamp.Equal(ts) {
		t.Fatalf("crashes.json timestamp = %v, want %v", got[0].Timestamp, ts)
	}
	if len(got[0].Stack) != 1 || got[0].Stack[0] != "0  MyApp  0x1000  main + 1" {
		t.Fatalf("crashes.json stack = %#v", got[0].Stack)
	}

	emptyDir := filepath.Join(t.TempDir(), "rec-empty")
	if err := WriteCrashReports(emptyDir, nil); err != nil {
		t.Fatalf("WriteCrashReports nil error: %v", err)
	}
	emptyData, err := os.ReadFile(filepath.Join(emptyDir, RecordingCrashReportsFile))
	if err != nil {
		t.Fatalf("read empty crashes.json: %v", err)
	}
	if strings.TrimSpace(string(emptyData)) != "[]" {
		t.Fatalf("empty crashes.json = %q, want []", string(emptyData))
	}
	if err := WriteCrashReports("", reports); err == nil {
		t.Fatal("WriteCrashReports empty dir should error")
	}
}
