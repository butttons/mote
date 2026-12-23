package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type InspectMarker struct {
	T          float64  `json:"t"`
	Kind       string   `json:"kind"`
	Label      string   `json:"label"`
	OK         bool     `json:"ok"`
	Error      string   `json:"error,omitempty"`
	Actor      string   `json:"actor,omitempty"`
	DurationMs *float64 `json:"durationMs,omitempty"`
	Artifact   string   `json:"artifact,omitempty"`
}

type InspectSlowStep struct {
	T          float64 `json:"t"`
	Kind       string  `json:"kind"`
	Label      string  `json:"label"`
	DurationMs float64 `json:"durationMs"`
	Error      string  `json:"error,omitempty"`
}

type InspectCrash struct {
	Platform      string   `json:"platform"`
	Process       string   `json:"process,omitempty"`
	BundleID      string   `json:"bundleId,omitempty"`
	Timestamp     string   `json:"timestamp,omitempty"`
	ExceptionType string   `json:"exceptionType,omitempty"`
	Stack         []string `json:"stack,omitempty"`
	Source        string   `json:"source,omitempty"`
}

type InspectResult struct {
	OK           bool              `json:"ok"`
	RecordingID  string            `json:"recordingId"`
	Name         string            `json:"name,omitempty"`
	SessionID    string            `json:"sessionId,omitempty"`
	Platform     string            `json:"platform,omitempty"`
	Device       string            `json:"device,omitempty"`
	Agent        string            `json:"agent,omitempty"`
	RecordedAt   string            `json:"recordedAt,omitempty"`
	DurationSec  float64           `json:"durationSec"`
	HasVideo     *bool             `json:"hasVideo,omitempty"`
	VideoError   string            `json:"videoError,omitempty"`
	StorageState string            `json:"storageState,omitempty"`
	UploadError  string            `json:"uploadError,omitempty"`
	ActionCount  int               `json:"actionCount"`
	ErrorCount   int               `json:"errorCount"`
	CrashCount   int               `json:"crashCount"`
	Errors       []InspectMarker   `json:"errors"`
	Crashes      []InspectCrash    `json:"crashes"`
	SlowestSteps []InspectSlowStep `json:"slowestSteps"`
	Markers      []InspectMarker   `json:"markers,omitempty"`
	Logs         []string          `json:"logs,omitempty"`
	Source       string            `json:"source,omitempty"`
}

type rawInspectDurationBounds struct {
	DurationMs *float64 `json:"durationMs"`
}

type rawInspectMarker struct {
	T          float64                   `json:"t"`
	Kind       string                    `json:"kind"`
	Label      string                    `json:"label"`
	OK         *bool                     `json:"ok"`
	Error      string                    `json:"error"`
	Actor      string                    `json:"actor"`
	DurationMs *float64                  `json:"durationMs"`
	Artifact   string                    `json:"artifact"`
	Geometry   *rawInspectDurationBounds `json:"geometry"`
}

func isSafeInspectRecordingID(id string) bool {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			continue
		}
		return false
	}
	return true
}

func parseInspectMarkers(raw []byte) []InspectMarker {
	trimmed := bytes.TrimSpace(raw)
	markers := []InspectMarker{}
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return markers
	}
	var rawMarkers []rawInspectMarker
	if err := json.Unmarshal(trimmed, &rawMarkers); err != nil {
		return markers
	}
	for _, item := range rawMarkers {
		marker := InspectMarker{
			T:        item.T,
			Kind:     item.Kind,
			Label:    item.Label,
			OK:       item.OK != nil && *item.OK,
			Error:    item.Error,
			Actor:    item.Actor,
			Artifact: item.Artifact,
		}
		if item.DurationMs != nil {
			value := *item.DurationMs
			marker.DurationMs = &value
		} else if item.Geometry != nil && item.Geometry.DurationMs != nil {
			value := *item.Geometry.DurationMs
			marker.DurationMs = &value
		}
		markers = append(markers, marker)
	}
	return markers
}

func parseInspectCrashes(raw []byte) []InspectCrash {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []InspectCrash{}
	}
	if trimmed[0] == '[' {
		var crashes []InspectCrash
		if err := json.Unmarshal(trimmed, &crashes); err == nil && crashes != nil {
			return crashes
		}
		return []InspectCrash{}
	}
	var envelope struct {
		Crashes []InspectCrash `json:"crashes"`
	}
	if err := json.Unmarshal(trimmed, &envelope); err == nil && envelope.Crashes != nil {
		return envelope.Crashes
	}
	return []InspectCrash{}
}

func readInspectLocalCrashes(getenv func(string) string, recordingID string) []InspectCrash {
	dir := filepath.Join(localRecordingsDir(getenv), recordingID)
	data, err := os.ReadFile(filepath.Join(dir, "crashes.json"))
	if err != nil {
		return []InspectCrash{}
	}
	return parseInspectCrashes(data)
}

func inspectMarkerFailed(marker InspectMarker) bool {
	return !marker.OK || strings.TrimSpace(marker.Error) != ""
}

func splitInspectLogLines(text string) []string {
	lines := []string{}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimRight(line, "\r")
		if strings.TrimSpace(trimmed) == "" {
			continue
		}
		lines = append(lines, trimmed)
	}
	return lines
}

func compactInspectJSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprint(value)
	}
	return string(data)
}

func inspectLogLinesFromJSON(value any) ([]string, bool) {
	switch typed := value.(type) {
	case nil:
		return []string{}, true
	case string:
		return splitInspectLogLines(typed), true
	case []any:
		lines := []string{}
		for _, item := range typed {
			nested, ok := inspectLogLinesFromJSON(item)
			if !ok {
				lines = append(lines, compactInspectJSON(item))
				continue
			}
			lines = append(lines, nested...)
		}
		return lines, true
	case map[string]any:
		for _, key := range []string{"lines", "logs", "entries"} {
			if nestedValue, ok := typed[key]; ok {
				if nested, ok := inspectLogLinesFromJSON(nestedValue); ok {
					return nested, true
				}
			}
		}
		return []string{compactInspectJSON(typed)}, true
	default:
		return []string{fmt.Sprint(typed)}, true
	}
}

func parseInspectLogs(raw []byte) []string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return []string{}
	}
	var value any
	if err := json.Unmarshal(trimmed, &value); err == nil {
		if lines, ok := inspectLogLinesFromJSON(value); ok {
			return lines
		}
	}
	return splitInspectLogLines(string(raw))
}

func localRecordingsDir(getenv func(string) string) string {
	if dir := strings.TrimSpace(getenv("MOTE_RECORDINGS_DIR")); dir != "" {
		return dir
	}
	return filepath.Join(client.HomeDir(getenv), ".local", "share", "mote", "recordings")
}

func readInspectLocalMeta(getenv func(string) string, recordingID string) *client.RecordingMeta {
	dir := filepath.Join(localRecordingsDir(getenv), recordingID)
	data, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		return nil
	}
	var meta client.RecordingMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil
	}
	if meta.ID == "" {
		meta.ID = recordingID
	}
	return &meta
}

func readInspectLocalMarkers(getenv func(string) string, recordingID string) []InspectMarker {
	dir := filepath.Join(localRecordingsDir(getenv), recordingID)
	data, err := os.ReadFile(filepath.Join(dir, "markers.json"))
	if err != nil {
		return []InspectMarker{}
	}
	return parseInspectMarkers(data)
}

func readInspectLocalLogs(getenv func(string) string, recordingID string) []string {
	dir := filepath.Join(localRecordingsDir(getenv), recordingID)
	data, err := os.ReadFile(filepath.Join(dir, "logs.ndjson"))
	if err != nil {
		return []string{}
	}
	return splitInspectLogLines(string(data))
}

func buildInspectResult(recordingID string, meta client.RecordingMeta, markers []InspectMarker, logs []string, errorsOnly bool, source string, crashArgs ...[]InspectCrash) InspectResult {
	if meta.ID == "" {
		meta.ID = recordingID
	}
	errorsList := []InspectMarker{}
	for _, marker := range markers {
		if inspectMarkerFailed(marker) {
			errorsList = append(errorsList, marker)
		}
	}
	visibleMarkers := markers
	if errorsOnly {
		visibleMarkers = errorsList
	}
	slowest := computeInspectSlowestSteps(visibleMarkers, 5)
	if slowest == nil {
		slowest = []InspectSlowStep{}
	}
	crashes := []InspectCrash{}
	if len(crashArgs) > 0 && crashArgs[0] != nil {
		crashes = crashArgs[0]
	}
	hasVideo := meta.HasVideo
	uploadErr := meta.UploadError
	if uploadErr == "" {
		uploadErr = meta.StorageError
	}
	result := InspectResult{
		OK:           true,
		RecordingID:  meta.ID,
		Name:         meta.Name,
		SessionID:    meta.SessionID,
		Platform:     meta.Platform,
		Device:       meta.Device,
		Agent:        meta.Agent,
		RecordedAt:   meta.RecordedAt,
		DurationSec:  meta.DurationSec,
		HasVideo:     &hasVideo,
		VideoError:   meta.VideoError,
		StorageState: meta.StorageState,
		UploadError:  uploadErr,
		ActionCount:  len(markers),
		ErrorCount:   len(errorsList),
		CrashCount:   len(crashes),
		Errors:       errorsList,
		Crashes:      crashes,
		SlowestSteps: slowest,
		Markers:      visibleMarkers,
		Source:       source,
	}
	if logs != nil {
		result.Logs = logs
	}
	return result
}

func computeInspectSlowestSteps(markers []InspectMarker, limit int) []InspectSlowStep {
	steps := []InspectSlowStep{}
	for _, marker := range markers {
		if marker.DurationMs == nil || *marker.DurationMs <= 0 {
			continue
		}
		duration := *marker.DurationMs
		errorText := ""
		if inspectMarkerFailed(marker) {
			errorText = marker.Error
		}
		steps = append(steps, InspectSlowStep{
			T:          marker.T,
			Kind:       marker.Kind,
			Label:      marker.Label,
			DurationMs: duration,
			Error:      errorText,
		})
	}
	sort.SliceStable(steps, func(i, j int) bool {
		if steps[i].DurationMs == steps[j].DurationMs {
			return steps[i].T < steps[j].T
		}
		return steps[i].DurationMs > steps[j].DurationMs
	})
	if limit > 0 && len(steps) > limit {
		steps = steps[:limit]
	}
	return steps
}

func formatInspectTimestamp(seconds float64) string {
	if seconds < 0 {
		seconds = 0
	}
	totalTenths := int64(seconds*10 + 0.5)
	tenths := totalTenths % 10
	totalSeconds := totalTenths / 10
	minutes := totalSeconds / 60
	secs := totalSeconds % 60
	if minutes > 0 {
		return fmt.Sprintf("%d:%04.1f", minutes, float64(secs)+float64(tenths)/10)
	}
	return fmt.Sprintf("%.1fs", seconds)
}

func formatInspectDuration(seconds float64) string {
	if seconds < 0 {
		seconds = 0
	}
	if seconds < 60 {
		return fmt.Sprintf("%.1fs", seconds)
	}
	totalSeconds := int(seconds)
	minutes := totalSeconds / 60
	secs := totalSeconds % 60
	return fmt.Sprintf("%d:%02d (%.1fs)", minutes, secs, seconds)
}

func formatInspectMarkerLine(marker InspectMarker) string {
	parts := []string{formatInspectTimestamp(marker.T), marker.Kind}
	if marker.Label != "" {
		parts = append(parts, marker.Label)
	}
	line := strings.Join(parts, "  ")
	if marker.Error != "" {
		line += "  " + marker.Error
	}
	return line
}

func formatInspectSlowLine(step InspectSlowStep) string {
	line := fmt.Sprintf("%.1fs  %s  %s", step.DurationMs/1000, formatInspectTimestamp(step.T), step.Kind)
	if step.Label != "" {
		line += "  " + step.Label
	}
	if step.Error != "" {
		line += "  " + step.Error
	}
	return line
}

func formatInspectHuman(result InspectResult, errorsOnly bool, logsRequested bool) string {
	lines := []string{}
	header := result.RecordingID
	if result.Name != "" && result.Name != result.RecordingID {
		header += " — " + result.Name
	}
	if result.Platform != "" || result.Device != "" {
		metaParts := []string{}
		if result.Platform != "" {
			metaParts = append(metaParts, result.Platform)
		}
		if result.Device != "" {
			metaParts = append(metaParts, result.Device)
		}
		header += " (" + strings.Join(metaParts, ", ") + ")"
	}
	lines = append(lines, "Recording: "+header)
	lines = append(lines, fmt.Sprintf("Duration: %s · Actions: %d · Errors: %d", formatInspectDuration(result.DurationSec), result.ActionCount, result.ErrorCount))
	if result.VideoError != "" {
		lines = append(lines, "Video error: "+result.VideoError)
	}
	if result.UploadError != "" {
		lines = append(lines, "Upload error: "+result.UploadError)
	}
	var marks []InspectMarker
	for _, m := range result.Markers {
		if m.Kind == "mark" {
			marks = append(marks, m)
		}
	}
	if len(marks) > 0 {
		lines = append(lines, "Marks:")
		for _, m := range marks {
			lines = append(lines, fmt.Sprintf("  %s  @%s", formatInspectTimestamp(m.T), m.Label))
		}
	}
	if errorsOnly {
		if len(result.Errors) == 0 {
			lines = append(lines, "Error markers: none")
		} else {
			lines = append(lines, "Error markers:")
			for _, marker := range result.Errors {
				lines = append(lines, "  "+formatInspectMarkerLine(marker))
			}
		}
	} else {
		if len(result.Errors) == 0 {
			lines = append(lines, "Error markers: none")
		} else {
			lines = append(lines, "Error markers:")
			for _, marker := range result.Errors {
				lines = append(lines, "  "+formatInspectMarkerLine(marker))
			}
		}
		if len(result.SlowestSteps) == 0 {
			lines = append(lines, "Slowest steps: none")
		} else {
			lines = append(lines, "Slowest steps:")
			for _, step := range result.SlowestSteps {
				lines = append(lines, "  "+formatInspectSlowLine(step))
			}
		}
	}
	if len(result.Crashes) == 0 {
		lines = append(lines, "Crashes: none")
	} else {
		lines = append(lines, fmt.Sprintf("Crashes (%d):", len(result.Crashes)))
		for _, crash := range result.Crashes {
			parts := []string{}
			if crash.Timestamp != "" {
				parts = append(parts, crash.Timestamp)
			}
			if crash.Platform != "" {
				parts = append(parts, crash.Platform)
			}
			if crash.Process != "" {
				parts = append(parts, crash.Process)
			}
			if crash.ExceptionType != "" {
				parts = append(parts, crash.ExceptionType)
			}
			if crash.BundleID != "" {
				parts = append(parts, "("+crash.BundleID+")")
			}
			lines = append(lines, "  "+strings.Join(parts, "  "))
		}
	}
	if logsRequested {
		if len(result.Logs) == 0 {
			lines = append(lines, "Logs: none")
		} else {
			lines = append(lines, fmt.Sprintf("Logs (last %d):", len(result.Logs)))
			for _, line := range result.Logs {
				lines = append(lines, "  "+line)
			}
		}
	}
	return strings.Join(lines, "\n")
}

func formatInspectToon(result InspectResult, errorsOnly bool, logsRequested bool) string {
	lines := []string{
		"ok: true",
		"recordingId: " + result.RecordingID,
	}
	if result.Name != "" {
		lines = append(lines, "name: "+jsonQuote(result.Name))
	}
	if result.Platform != "" {
		lines = append(lines, "platform: "+result.Platform)
	}
	if result.Device != "" {
		lines = append(lines, "device: "+jsonQuote(result.Device))
	}
	lines = append(lines,
		fmt.Sprintf("durationSec: %g", result.DurationSec),
		fmt.Sprintf("actionCount: %d", result.ActionCount),
		fmt.Sprintf("errorCount: %d", result.ErrorCount),
		fmt.Sprintf("crashCount: %d", result.CrashCount),
	)
	for _, marker := range result.Errors {
		lines = append(lines, "error: "+formatInspectMarkerLine(marker))
	}
	for _, crash := range result.Crashes {
		parts := []string{crash.Process, crash.BundleID, crash.ExceptionType}
		lines = append(lines, "crash: "+strings.TrimSpace(strings.Join(parts, " ")))
	}
	if !errorsOnly {
		for _, step := range result.SlowestSteps {
			lines = append(lines, "slow: "+formatInspectSlowLine(step))
		}
	}
	if logsRequested {
		if len(result.Logs) == 0 {
			lines = append(lines, "logs: none")
		} else {
			for _, line := range result.Logs {
				lines = append(lines, "log: "+line)
			}
		}
	}
	if result.Source != "" {
		lines = append(lines, "source: "+result.Source)
	}
	return strings.Join(lines, "\n")
}

func filterInspectLogs(lines []string, app, tag, grep string) []string {
	appLower := strings.ToLower(strings.TrimSpace(app))
	tagLower := strings.ToLower(strings.TrimSpace(tag))
	grepLower := strings.ToLower(strings.TrimSpace(grep))
	if appLower == "" && tagLower == "" && grepLower == "" {
		return lines
	}
	filtered := make([]string, 0, len(lines))
	for _, line := range lines {
		lower := strings.ToLower(line)
		if appLower != "" && !strings.Contains(lower, appLower) {
			continue
		}
		if tagLower != "" && !strings.Contains(lower, tagLower) {
			continue
		}
		if grepLower != "" && !strings.Contains(lower, grepLower) {
			continue
		}
		filtered = append(filtered, line)
	}
	return filtered
}

func truncateInspectLogs(lines []string, tail int) []string {
	if tail <= 0 || len(lines) <= tail {
		return append([]string{}, lines...)
	}
	return append([]string{}, lines[len(lines)-tail:]...)
}

func runInspect(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args.Positionals) == 0 || strings.TrimSpace(args.Positionals[0]) == "" {
		return fail(stderr, "recording id is required. Usage: mote inspect <recordingId> [--errors] [--logs] [--json]")
	}
	recordingID := strings.TrimSpace(args.Positionals[0])
	if !isSafeInspectRecordingID(recordingID) {
		return fail(stderr, "invalid recording id: %q", recordingID)
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	errorsOnly := args.truthyFlag("errors")
	logsRequested := args.truthyFlag("logs")
	appFilter, _ := args.stringFlag("app")
	tagFilter, _ := args.stringFlag("tag")
	grepFilter, _ := args.stringFlag("grep")
	tailCount := 20
	if rawLines, ok := args.stringFlag("lines"); ok {
		parsed, parseErr := strconv.Atoi(strings.TrimSpace(rawLines))
		if parseErr != nil || parsed <= 0 {
			return fail(stderr, "--lines must be a positive integer.")
		}
		tailCount = parsed
	}

	var meta *client.RecordingMeta
	var markers []InspectMarker
	var crashes []InspectCrash
	var logs []string
	source := ""
	var lastErr error
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	for _, host := range hosts {
		rawURL := strings.TrimRight(host.URL, "/") + "/api/recordings/" + url.PathEscape(recordingID)
		raw, requestErr := client.RequestJSON("GET", rawURL, nil, 20_000, host.Token)
		if requestErr != nil {
			lastErr = requestErr
			continue
		}
		var detail struct {
			Recording *client.RecordingMeta `json:"recording"`
			Markers   json.RawMessage       `json:"markers"`
			Crashes   json.RawMessage       `json:"crashes"`
			Logs      json.RawMessage       `json:"logs"`
		}
		if unmarshalErr := json.Unmarshal(raw, &detail); unmarshalErr != nil {
			lastErr = fmt.Errorf("invalid recording response: %v", unmarshalErr)
			continue
		}
		if detail.Recording == nil {
			var direct client.RecordingMeta
			if unmarshalErr := json.Unmarshal(raw, &direct); unmarshalErr == nil && (direct.ID != "" || direct.Name != "" || direct.DurationSec > 0) {
				detail.Recording = &direct
			}
		}
		if detail.Recording == nil {
			lastErr = fmt.Errorf("invalid recording response: missing recording metadata")
			continue
		}
		meta = detail.Recording
		if meta.ID == "" {
			meta.ID = recordingID
		}
		markers = parseInspectMarkers(detail.Markers)
		source = "host"
		if len(bytes.TrimSpace(detail.Crashes)) > 0 {
			crashes = parseInspectCrashes(detail.Crashes)
		}
		if crashes == nil {
			crashes = []InspectCrash{}
		}
		if len(bytes.TrimSpace(detail.Crashes)) == 0 {
			if crashesRaw, crashesErr := client.RequestJSON("GET", rawURL+"/crashes", nil, 20_000, host.Token); crashesErr == nil {
				crashes = parseInspectCrashes(crashesRaw)
			}
		}
		if logsRequested {
			if len(bytes.TrimSpace(detail.Logs)) > 0 {
				logs = parseInspectLogs(detail.Logs)
			}
			if len(logs) == 0 {
				logsRaw, logsErr := client.RequestJSON("GET", rawURL+"/logs", nil, 20_000, host.Token)
				if logsErr == nil {
					logs = parseInspectLogs(logsRaw)
				}
			}
		}
		lastErr = nil
		break
	}
	if meta == nil {
		if localMeta := readInspectLocalMeta(getenv, recordingID); localMeta != nil {
			meta = localMeta
			markers = readInspectLocalMarkers(getenv, recordingID)
			crashes = readInspectLocalCrashes(getenv, recordingID)
			source = "local"
		}
	}
	if meta == nil {
		if lastErr != nil {
			return client.FailError(stderr, lastErr)
		}
		return fail(stderr, "recording %s not found on host or in local recordings.", recordingID)
	}
	if len(markers) == 0 && source == "local" {
		markers = readInspectLocalMarkers(getenv, recordingID)
	}
	if len(crashes) == 0 && source == "local" {
		crashes = readInspectLocalCrashes(getenv, recordingID)
	}
	if crashes == nil {
		crashes = []InspectCrash{}
	}
	if logsRequested {
		if len(logs) == 0 {
			logs = readInspectLocalLogs(getenv, recordingID)
		}
		logs = filterInspectLogs(logs, appFilter, tagFilter, grepFilter)
		logs = truncateInspectLogs(logs, tailCount)
	} else {
		logs = nil
	}

	result := buildInspectResult(recordingID, *meta, markers, logs, errorsOnly, source, crashes)
	if outputFormat == formatJSON {
		client.PrintMarshaledJSON(stdout, result)
		return 0
	}
	if outputFormat == formatToon {
		fmt.Fprintln(stdout, formatInspectToon(result, errorsOnly, logsRequested))
		return 0
	}
	fmt.Fprintln(stdout, formatInspectHuman(result, errorsOnly, logsRequested))
	return 0
}
