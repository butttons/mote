package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// RecordingCrashReportsFile is the artifact written into a recording directory
// by WriteCrashReports.
const RecordingCrashReportsFile = "crashes.json"

const maxCrashStackLines = 30

// CrashReport is a normalized crash report from an iOS diagnostic report or an
// Android crash logcat block.
type CrashReport struct {
	Platform      string    `json:"platform"`
	Process       string    `json:"process,omitempty"`
	BundleID      string    `json:"bundleId,omitempty"`
	Timestamp     time.Time `json:"timestamp"`
	ExceptionType string    `json:"exceptionType,omitempty"`
	Stack         []string  `json:"stack,omitempty"`
	Source        string    `json:"source,omitempty"`
	IsTargetApp   *bool     `json:"isTargetApp,omitempty"`
}

// execRunner is the minimal command execution surface used by
// CollectCrashReports for Android logcat. It is satisfied by CommandRunner and
// can be replaced in tests.
type execRunner interface {
	Run(command string, args []string, options CommandOptions) (CommandOutput, error)
}

// crashExecRunner is a package variable so tests can inject a fake adb runner.
var crashExecRunner execRunner = NewExecCommandRunner()

// CollectCrashReports collects crash reports for an app on iOS or Android.
//
// iOS scans ~/Library/Logs/DiagnosticReports for .ips and .crash files modified
// after since whose bundle identifier or app name matches bundleID. Android
// reads the device crash logcat buffer via adb and parses FATAL EXCEPTION and
// native SIGSEGV/SIGABRT blocks.
func CollectCrashReports(ctx context.Context, platform, serialOrUDID, bundleID string, since time.Time) ([]CrashReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "ios":
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("resolve home directory: %w", err)
		}
		reportsDir := filepath.Join(home, "Library", "Logs", "DiagnosticReports")
		reports, err := collectIOSCrashReports(reportsDir, bundleID, since)
		if err != nil {
			return nil, err
		}
		sortCrashReports(reports)
		return reports, nil
	case "android":
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		reports, err := collectAndroidCrashReports(ctx, serialOrUDID, bundleID, since)
		if err != nil {
			return nil, err
		}
		sortCrashReports(reports)
		return reports, nil
	default:
		return nil, fmt.Errorf("unsupported crash report platform %q", platform)
	}
}

// WriteCrashReports writes reports to <recordingDir>/crashes.json.
func WriteCrashReports(recordingDir string, reports []CrashReport) error {
	recordingDir = strings.TrimSpace(recordingDir)
	if recordingDir == "" {
		return errors.New("recording directory is required")
	}
	if reports == nil {
		reports = []CrashReport{}
	}
	if err := os.MkdirAll(recordingDir, 0o755); err != nil {
		return fmt.Errorf("create recording directory: %w", err)
	}
	data, err := json.MarshalIndent(reports, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal crash reports: %w", err)
	}
	data = append(data, '\n')
	path := filepath.Join(recordingDir, RecordingCrashReportsFile)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write crash reports: %w", err)
	}
	return nil
}

// ReadRecordingCrashes reads <recordingDir>/crashes.json for a recording id.
func ReadRecordingCrashes(recordingsDir, id string) []CrashReport {
	if !IsSafeRecordingID(id) {
		return []CrashReport{}
	}
	data, err := os.ReadFile(RecordingFilePath(recordingsDir, id, RecordingCrashReportsFile))
	if err != nil {
		return []CrashReport{}
	}
	var reports []CrashReport
	if err := json.Unmarshal(data, &reports); err != nil || reports == nil {
		return []CrashReport{}
	}
	return reports
}

func sortCrashReports(reports []CrashReport) {
	sort.SliceStable(reports, func(i, j int) bool {
		ti, tj := reports[i].Timestamp, reports[j].Timestamp
		if ti.Equal(tj) {
			return reports[i].Source < reports[j].Source
		}
		return ti.After(tj)
	})
}

// ---------------------------------------------------------------------------
// iOS DiagnosticReports

var (
	iosCrashThreadCrashedRe  = regexp.MustCompile(`^Thread\s+\d+\s+Crashed:`)
	iosCrashThreadHeaderRe   = regexp.MustCompile(`^Thread\s+\d+(?:\s+Crashed)?\s*:`)
	iosCrashProcessPIDRe     = regexp.MustCompile(`^(.*?)\s*\[\d+\]\s*$`)
	iosCrashTriggeredThreadR = regexp.MustCompile(`Triggered by Thread:\s*(\d+)`)
)

func collectIOSCrashReports(reportsDir, bundleID string, since time.Time) ([]CrashReport, error) {
	entries, err := os.ReadDir(reportsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []CrashReport{}, nil
		}
		return nil, fmt.Errorf("read DiagnosticReports: %w", err)
	}
	reports := []CrashReport{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".ips" && ext != ".crash" {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if !since.IsZero() && !info.ModTime().After(since) {
			continue
		}
		path := filepath.Join(reportsDir, name)
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var report CrashReport
		var ok bool
		if ext == ".ips" {
			report, ok = parseIPSCrashReport(raw, path, info.ModTime())
		} else {
			report, ok = parseClassicCrashReport(raw, path, info.ModTime())
		}
		if !ok {
			continue
		}
		if !iosCrashMatchesBundle(report, name, bundleID) {
			continue
		}
		reports = append(reports, report)
	}
	return reports, nil
}

func iosCrashMatchesBundle(report CrashReport, filename, bundleID string) bool {
	bundleID = strings.TrimSpace(bundleID)
	if bundleID == "" {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(report.BundleID), bundleID) {
		return true
	}
	appName := bundleID
	if idx := strings.LastIndex(bundleID, "."); idx >= 0 && idx < len(bundleID)-1 {
		appName = bundleID[idx+1:]
	}
	if report.Process != "" {
		if strings.EqualFold(report.Process, bundleID) || strings.EqualFold(report.Process, appName) {
			return true
		}
	}
	lowerName := strings.ToLower(filename)
	if strings.Contains(lowerName, strings.ToLower(bundleID)) {
		return true
	}
	if appName != "" && strings.Contains(lowerName, strings.ToLower(appName)) {
		return true
	}
	return false
}

func parseIPSCrashReport(raw []byte, path string, modTime time.Time) (CrashReport, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return CrashReport{}, false
	}
	var header map[string]any
	var body map[string]any

	if idx := bytes.IndexByte(trimmed, '\n'); idx != -1 {
		if err := json.Unmarshal(bytes.TrimSpace(trimmed[:idx]), &header); err == nil {
			rest := bytes.TrimSpace(trimmed[idx+1:])
			if len(rest) > 0 {
				_ = json.Unmarshal(rest, &body)
			}
		}
	}
	if header == nil {
		var single map[string]any
		if err := json.Unmarshal(trimmed, &single); err == nil {
			header = single
			body = single
		}
	}
	if header == nil {
		return CrashReport{}, false
	}

	report := CrashReport{
		Platform: "ios",
		Source:   path,
		BundleID: mapStringValue(header, "bundleID", "bundleId", "bundle_id", "identifier", "Identifier"),
		Process:  mapStringValue(header, "app_name", "name", "procName", "process", "Process"),
	}
	if report.BundleID == "" && body != nil {
		report.BundleID = mapStringValue(body, "bundleID", "bundleId", "bundle_id", "identifier", "Identifier")
	}
	if report.Process == "" && body != nil {
		report.Process = mapStringValue(body, "app_name", "name", "procName", "process", "Process")
	}
	if report.Process == "" {
		base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		if idx := strings.Index(base, "-"); idx > 0 {
			base = base[:idx]
		}
		report.Process = base
	}

	if ts := mapStringValue(header, "timestamp", "captureTime", "date"); ts != "" {
		report.Timestamp = parseCrashTimestamp(ts)
	}
	if report.Timestamp.IsZero() && body != nil {
		if ts := mapStringValue(body, "timestamp", "captureTime", "date"); ts != "" {
			report.Timestamp = parseCrashTimestamp(ts)
		}
	}
	if report.Timestamp.IsZero() {
		report.Timestamp = modTime
	}

	if body != nil {
		if exMap, ok := body["exception"].(map[string]any); ok {
			exType := mapStringValue(exMap, "type")
			signal := mapStringValue(exMap, "signal")
			switch {
			case exType != "" && signal != "" && !strings.Contains(exType, signal):
				report.ExceptionType = exType + " (" + signal + ")"
			case exType != "":
				report.ExceptionType = exType
			case signal != "":
				report.ExceptionType = signal
			}
		}
		images := ipsImageNames(body)
		frames := ipsCrashedThreadFrames(body)
		for i, frame := range frames {
			if i >= maxCrashStackLines {
				break
			}
			report.Stack = append(report.Stack, formatIOSFrame(i, frame, images))
		}
	}
	return report, true
}

func ipsCrashedThreadFrames(body map[string]any) []map[string]any {
	threads := anySliceOf(body["threads"])
	if len(threads) > 0 {
		faultingIdx := intFromAny(body["faultingThread"], -1)
		var faultFrames []map[string]any
		var firstFrames []map[string]any
		for i, rawThread := range threads {
			thread, ok := rawThread.(map[string]any)
			if !ok {
				continue
			}
			frames := mapSliceOf(thread["frames"])
			if len(frames) == 0 {
				continue
			}
			if triggered, _ := thread["triggered"].(bool); triggered {
				return frames
			}
			if i == faultingIdx {
				faultFrames = frames
			}
			if firstFrames == nil {
				firstFrames = frames
			}
		}
		if len(faultFrames) > 0 {
			return faultFrames
		}
		if len(firstFrames) > 0 {
			return firstFrames
		}
	}
	if frames := mapSliceOf(body["lastExceptionBacktrace"]); len(frames) > 0 {
		return frames
	}
	return nil
}

func ipsImageNames(body map[string]any) []string {
	raw := anySliceOf(body["usedImages"])
	if len(raw) == 0 {
		raw = anySliceOf(body["images"])
	}
	names := make([]string, 0, len(raw))
	for _, item := range raw {
		m, _ := item.(map[string]any)
		name := mapStringValue(m, "name")
		if name == "" {
			if p := mapStringValue(m, "path"); p != "" {
				name = filepath.Base(p)
			}
		}
		names = append(names, name)
	}
	return names
}

func formatIOSFrame(index int, frame map[string]any, images []string) string {
	image := ""
	imageIndex := intFromAny(frame["imageIndex"], -1)
	if imageIndex >= 0 && imageIndex < len(images) {
		image = images[imageIndex]
	}
	if image == "" {
		image = mapStringValue(frame, "image", "imageName")
	}
	symbol := mapStringValue(frame, "symbol", "symbolName")
	offset := int64FromAny(frame["imageOffset"], 0)
	location := intFromAny(frame["symbolLocation"], 0)

	var b strings.Builder
	fmt.Fprintf(&b, "%d", index)
	if image != "" {
		fmt.Fprintf(&b, "  %s", image)
	}
	fmt.Fprintf(&b, "  0x%x", offset)
	if symbol != "" {
		fmt.Fprintf(&b, "  %s", symbol)
		if location > 0 {
			fmt.Fprintf(&b, " + %d", location)
		}
	}
	return b.String()
}

func parseClassicCrashReport(raw []byte, path string, modTime time.Time) (CrashReport, bool) {
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	report := CrashReport{Platform: "ios", Source: path}
	var dateTime string
	triggeredThread := ""
	sawHeader := false

	for _, line := range lines {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		switch strings.ToLower(key) {
		case "process":
			report.Process = parseCrashProcessValue(value)
			sawHeader = true
		case "identifier":
			report.BundleID = value
			sawHeader = true
		case "date/time":
			dateTime = value
			sawHeader = true
		case "exception type":
			report.ExceptionType = value
			sawHeader = true
		case "triggered by thread":
			triggeredThread = value
		}
	}
	if !sawHeader && report.Process == "" && report.BundleID == "" && report.ExceptionType == "" {
		return CrashReport{}, false
	}
	if report.Timestamp.IsZero() {
		report.Timestamp = parseCrashTimestamp(dateTime)
	}
	if report.Timestamp.IsZero() {
		report.Timestamp = modTime
	}
	report.Stack = parseClassicCrashStack(lines, triggeredThread)
	return report, true
}

func parseCrashProcessValue(value string) string {
	if m := iosCrashProcessPIDRe.FindStringSubmatch(value); len(m) == 2 {
		value = m[1]
	}
	return strings.TrimSpace(value)
}

func parseClassicCrashStack(lines []string, triggeredThread string) []string {
	start := -1
	for i, line := range lines {
		if iosCrashThreadCrashedRe.MatchString(line) {
			start = i
			break
		}
	}
	if start == -1 && triggeredThread != "" {
		prefix := "Thread " + strings.TrimSpace(triggeredThread)
		for i, line := range lines {
			if strings.HasPrefix(strings.TrimSpace(line), prefix) && iosCrashThreadHeaderRe.MatchString(strings.TrimSpace(line)) {
				start = i
				break
			}
		}
	}
	if start == -1 {
		for i, line := range lines {
			if iosCrashThreadHeaderRe.MatchString(strings.TrimSpace(line)) {
				start = i
				break
			}
		}
	}
	if start == -1 {
		return nil
	}
	stack := []string{}
	for _, line := range lines[start+1:] {
		if len(stack) >= maxCrashStackLines {
			break
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if len(stack) == 0 {
				continue
			}
			break
		}
		if iosCrashThreadHeaderRe.MatchString(trimmed) ||
			strings.HasPrefix(trimmed, "Thread ") ||
			strings.HasPrefix(trimmed, "Binary Images:") ||
			strings.HasPrefix(trimmed, "Crashed Thread:") {
			break
		}
		stack = append(stack, trimmed)
	}
	if len(stack) == 0 {
		return nil
	}
	return stack
}

func parseCrashTimestamp(value string) time.Time {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return time.Time{}
	}
	// Some reports append extra trailing text; keep the timestamp prefix.
	if idx := strings.Index(trimmed, " ("); idx > 0 {
		trimmed = strings.TrimSpace(trimmed[:idx])
	}
	layouts := []string{
		"2006-01-02 15:04:05.999999999 -0700",
		"2006-01-02 15:04:05.000000000 -0700",
		"2006-01-02 15:04:05 -0700",
		"2006-01-02 15:04:05.999999999 -07:00",
		"2006-01-02 15:04:05 -07:00",
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, trimmed); err == nil {
			return t
		}
	}
	return time.Time{}
}

func mapStringValue(m map[string]any, keys ...string) string {
	if m == nil {
		return ""
	}
	for _, key := range keys {
		if v, ok := m[key]; ok {
			if s, ok := v.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					return trimmed
				}
			}
		}
	}
	return ""
}

func anySliceOf(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func mapSliceOf(v any) []map[string]any {
	raw := anySliceOf(v)
	if len(raw) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func intFromAny(v any, fallback int) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i)
		}
	}
	return fallback
}

func int64FromAny(v any, fallback int64) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int:
		return int64(n)
	case int64:
		return n
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i
		}
	}
	return fallback
}

// ---------------------------------------------------------------------------
// Android crash logcat

var (
	androidLogcatLineRe     = regexp.MustCompile(`^(\d{2})-(\d{2})\s+(\d{2}):(\d{2}):(\d{2})\.(\d{3})\s+(\d+)\s+(\d+)\s+([VDIWEFA])\s+(.*)$`)
	androidLogcatTimeLineRe = regexp.MustCompile(`^(\d{2})-(\d{2})\s+(\d{2}):(\d{2}):(\d{2})\.(\d{3})\s+([VDIWEFA])/([^\s(:]+)\s*\(\s*(\d+)\s*\):\s*(.*)$`)
	androidFatalSignalRe    = regexp.MustCompile(`(?i)fatal signal\s+\d+\s*\(([^)]+)\)`)
	androidSignalTokenRe  = regexp.MustCompile(`\b(SIG(?:SEGV|ABRT|BUS|ILL|FPE|TRAP|SYS|KILL))\b`)
	androidProcessLineRe  = regexp.MustCompile(`(?i)^Process:\s*([^\s,]+)`)
	androidNativePkgRe    = regexp.MustCompile(`>>>\s*([^\s<]+)\s*<<<`)
	androidCmdlineLineRe  = regexp.MustCompile(`(?i)^Cmdline:\s*([^\s,]+)`)
	androidThrowableFQNRe = regexp.MustCompile(`^[A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)+$`)
)

type androidLogcatEntry struct {
	ts        time.Time
	hasTime   bool
	pid       int
	tid       int
	priority  string
	tag       string
	message   string
	hasPrefix bool
}

type androidCrashBlock struct {
	report          CrashReport
	kind            string // "fatal" or "native"
	exceptionLocked bool
}

func collectAndroidCrashReports(ctx context.Context, serialOrUDID, bundleID string, since time.Time) ([]CrashReport, error) {
	if crashExecRunner == nil {
		return nil, errors.New("android crash runner is not configured")
	}
	args := []string{}
	if serial := strings.TrimSpace(serialOrUDID); serial != "" {
		args = append(args, "-s", serial)
	}
	args = append(args, "logcat", "-b", "crash", "-d", "-v", "time")
	output, err := crashExecRunner.Run("adb", args, CommandOptions{TimeoutMs: 15000})
	if err != nil {
		return nil, fmt.Errorf("read android crash logcat: %w", err)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	raw := output.StdoutText
	if raw == "" {
		raw = string(output.Stdout)
	}
	reports := parseAndroidCrashLogcat(raw, time.Now())
	filtered := make([]CrashReport, 0, len(reports))
	for _, report := range reports {
		if !since.IsZero() && !report.Timestamp.IsZero() && report.Timestamp.Before(since) {
			continue
		}
		if bid := strings.TrimSpace(bundleID); bid != "" {
			matches := report.Process != "" && androidProcessMatchesBundle(report.Process, bid)
			report.IsTargetApp = &matches
			if report.Process != "" && !matches {
				continue
			}
		}
		filtered = append(filtered, report)
	}
	return filtered, nil
}

func androidProcessMatchesBundle(process, bundleID string) bool {
	process = strings.TrimSpace(process)
	bundleID = strings.TrimSpace(bundleID)
	if process == "" || bundleID == "" {
		return true
	}
	if strings.EqualFold(process, bundleID) {
		return true
	}
	base := process
	if idx := strings.Index(base, ":"); idx >= 0 {
		base = base[:idx]
	}
	return strings.EqualFold(base, bundleID)
}

func androidPackageFromProcess(process string) string {
	process = strings.TrimSpace(process)
	if idx := strings.Index(process, ":"); idx >= 0 {
		process = process[:idx]
	}
	return process
}

func parseAndroidCrashLogcat(raw string, now time.Time) []CrashReport {
	if now.IsZero() {
		now = time.Now()
	}
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(text, "\n")

	reports := []CrashReport{}
	var current *androidCrashBlock
	var lastTS time.Time

	finalize := func() {
		if current == nil {
			return
		}
		report := current.report
		if len(report.Stack) > maxCrashStackLines {
			report.Stack = report.Stack[:maxCrashStackLines]
		}
		if report.Platform == "" {
			report.Platform = "android"
		}
		if report.Source == "" {
			report.Source = "android-logcat"
		}
		reports = append(reports, report)
		current = nil
	}

	for _, line := range lines {
		entry := parseAndroidLogcatLine(line, now)
		if entry.hasTime {
			lastTS = entry.ts
		}
		clean := strings.TrimSpace(entry.message)
		if clean == "" {
			continue
		}

		if strings.Contains(strings.ToUpper(clean), "FATAL EXCEPTION") {
			finalize()
			ts := entry.ts
			if !entry.hasTime {
				ts = lastTS
			}
			current = &androidCrashBlock{
				kind: "fatal",
				report: CrashReport{
					Platform:      "android",
					Timestamp:     ts,
					ExceptionType: clean,
					Source:        "android-logcat",
				},
			}
			continue
		}

		if signal := androidNativeCrashSignal(clean); signal != "" {
			finalize()
			ts := entry.ts
			if !entry.hasTime {
				ts = lastTS
			}
			current = &androidCrashBlock{
				kind: "native",
				report: CrashReport{
					Platform:      "android",
					Timestamp:     ts,
					ExceptionType: signal,
					Source:        "android-logcat",
				},
			}
			continue
		}

		if current == nil {
			continue
		}

		if current.kind == "fatal" {
			applyAndroidFatalLine(current, clean)
		} else {
			applyAndroidNativeLine(current, clean)
		}
	}
	finalize()
	return reports
}

func parseAndroidLogcatLine(raw string, now time.Time) androidLogcatEntry {
	if m := androidLogcatLineRe.FindStringSubmatch(raw); m != nil {
		month, _ := strconv.Atoi(m[1])
		day, _ := strconv.Atoi(m[2])
		hour, _ := strconv.Atoi(m[3])
		minute, _ := strconv.Atoi(m[4])
		second, _ := strconv.Atoi(m[5])
		millis, _ := strconv.Atoi(m[6])
		pid, _ := strconv.Atoi(m[7])
		tid, _ := strconv.Atoi(m[8])
		priority := m[9]
		rest := m[10]
		tag := ""
		message := rest
		if idx := strings.Index(rest, ":"); idx >= 0 {
			tag = strings.TrimSpace(rest[:idx])
			message = strings.TrimLeft(rest[idx+1:], " ")
		} else {
			tag = strings.TrimSpace(rest)
		}
		loc := now.Location()
		ts := time.Date(now.Year(), time.Month(month), day, hour, minute, second, millis*int(time.Millisecond), loc)
		if ts.After(now.Add(24 * time.Hour)) {
			ts = ts.AddDate(-1, 0, 0)
		}
		return androidLogcatEntry{
			ts:        ts,
			hasTime:   true,
			pid:       pid,
			tid:       tid,
			priority:  priority,
			tag:       tag,
			message:   message,
			hasPrefix: true,
		}
	}
	if m := androidLogcatTimeLineRe.FindStringSubmatch(raw); m != nil {
		month, _ := strconv.Atoi(m[1])
		day, _ := strconv.Atoi(m[2])
		hour, _ := strconv.Atoi(m[3])
		minute, _ := strconv.Atoi(m[4])
		second, _ := strconv.Atoi(m[5])
		millis, _ := strconv.Atoi(m[6])
		priority := m[7]
		tag := strings.TrimSpace(m[8])
		pid, _ := strconv.Atoi(m[9])
		message := m[10]
		loc := now.Location()
		ts := time.Date(now.Year(), time.Month(month), day, hour, minute, second, millis*int(time.Millisecond), loc)
		if ts.After(now.Add(24 * time.Hour)) {
			ts = ts.AddDate(-1, 0, 0)
		}
		return androidLogcatEntry{
			ts:        ts,
			hasTime:   true,
			pid:       pid,
			priority:  priority,
			tag:       tag,
			message:   message,
			hasPrefix: true,
		}
	}
	return androidLogcatEntry{message: raw}
}

func androidNativeCrashSignal(message string) string {
	if m := androidFatalSignalRe.FindStringSubmatch(message); len(m) == 2 {
		if token := androidSignalTokenRe.FindString(strings.ToUpper(m[1])); token != "" {
			return token
		}
		inner := strings.TrimSpace(m[1])
		if idx := strings.IndexAny(inner, " ,"); idx >= 0 {
			inner = inner[:idx]
		}
		if inner != "" {
			return inner
		}
	}
	lower := strings.ToLower(message)
	if token := androidSignalTokenRe.FindString(strings.ToUpper(message)); token != "" {
		if strings.Contains(lower, "fatal") || strings.Contains(lower, "signal") {
			return token
		}
	}
	return ""
}

func applyAndroidFatalLine(block *androidCrashBlock, clean string) {
	if pkg := extractAndroidProcessLine(clean); pkg != "" {
		block.report.Process = pkg
		block.report.BundleID = androidPackageFromProcess(pkg)
		return
	}
	if strings.HasPrefix(strings.TrimSpace(clean), "Caused by:") {
		rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(clean), "Caused by:"))
		if exType, ok := extractAndroidExceptionType(rest); ok && !block.exceptionLocked {
			block.report.ExceptionType = exType
			block.exceptionLocked = true
		}
		block.appendStack(clean)
		return
	}
	if exType, ok := extractAndroidExceptionType(clean); ok {
		if !block.exceptionLocked {
			block.report.ExceptionType = exType
			block.exceptionLocked = true
		}
		block.appendStack(clean)
		return
	}
	if isAndroidStackLine(clean) {
		block.appendStack(clean)
	}
}

func applyAndroidNativeLine(block *androidCrashBlock, clean string) {
	if m := androidNativePkgRe.FindStringSubmatch(clean); len(m) == 2 {
		pkg := strings.TrimSpace(m[1])
		if pkg != "" {
			block.report.Process = pkg
			block.report.BundleID = androidPackageFromProcess(pkg)
		}
		return
	}
	if pkg := extractAndroidProcessLine(clean); pkg != "" {
		block.report.Process = pkg
		block.report.BundleID = androidPackageFromProcess(pkg)
		return
	}
	if m := androidCmdlineLineRe.FindStringSubmatch(clean); len(m) == 2 {
		pkg := strings.TrimSpace(m[1])
		if pkg != "" {
			block.report.Process = pkg
			block.report.BundleID = androidPackageFromProcess(pkg)
		}
		return
	}
	if strings.HasPrefix(clean, "#") || strings.HasPrefix(clean, "Abort message:") {
		block.appendStack(clean)
	}
}

func (b *androidCrashBlock) appendStack(line string) {
	if len(b.report.Stack) >= maxCrashStackLines {
		return
	}
	b.report.Stack = append(b.report.Stack, strings.TrimSpace(line))
}

func extractAndroidProcessLine(clean string) string {
	if m := androidProcessLineRe.FindStringSubmatch(clean); len(m) == 2 {
		return strings.TrimSpace(m[1])
	}
	return ""
}

func extractAndroidExceptionType(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return "", false
	}
	candidate := trimmed
	if idx := strings.IndexByte(candidate, ':'); idx >= 0 {
		candidate = candidate[:idx]
	}
	candidate = strings.TrimSpace(candidate)
	if !androidThrowableFQNRe.MatchString(candidate) {
		return "", false
	}
	// Ignore obvious non-class lines such as "Caused by" handled separately.
	if strings.HasPrefix(candidate, "at.") || strings.HasPrefix(candidate, "java.lang.Thread") {
		// A thread header line looks like "java.lang.Thread" on its own; keep
		// real throwables only when they carry an exception-ish suffix or a message.
		if !strings.Contains(trimmed, ":") {
			return "", false
		}
	}
	return candidate, true
}

func isAndroidStackLine(clean string) bool {
	trimmed := strings.TrimSpace(clean)
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(trimmed, "at ") || strings.HasPrefix(trimmed, "Caused by:") || strings.HasPrefix(trimmed, "Suppressed:") {
		return true
	}
	if strings.HasPrefix(trimmed, "...") && strings.HasSuffix(trimmed, " more") {
		return true
	}
	return false
}
