package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	formatToon  = "toon"
	formatJSON  = "json"
	formatHuman = "human"
)

// resolveOutputFormat applies explicit format flags on top of a command's
// default format. --json and --human are shorthands for --format json|human.
func resolveOutputFormat(args ParsedArgs, defaultFormat string) (string, error) {
	format := defaultFormat
	if raw, ok := args.Flags["format"]; ok {
		value, isString := raw.(string)
		if !isString || strings.TrimSpace(value) == "" {
			return "", fmt.Errorf("--format must be one of toon, json, or human.")
		}
		normalized := strings.ToLower(strings.TrimSpace(value))
		switch normalized {
		case formatToon, formatJSON, formatHuman:
			format = normalized
		default:
			return "", fmt.Errorf("--format must be one of toon, json, or human (got %q).", value)
		}
	}
	if args.boolFlag("json") {
		format = formatJSON
	}
	if args.boolFlag("human") {
		format = formatHuman
	}
	return format, nil
}

func isTerminalWriter(w io.Writer) bool {
	file, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// defaultOutputFormat returns TOON for structured commands (always) and for
// non-TTY stdout (agent/piped usage). Interactive non-structured commands keep
// the human-friendly default.
func defaultOutputFormat(w io.Writer, structured bool) string {
	if structured || !isTerminalWriter(w) {
		return formatToon
	}
	return formatHuman
}

func toonRole(role string) string {
	trimmed := strings.TrimSpace(role)
	if trimmed == "" {
		return "unknown"
	}
	lowered := strings.ToLower(trimmed)
	if strings.HasPrefix(lowered, "ax") && len(lowered) > 2 {
		return lowered[2:]
	}
	return lowered
}

func toonTableField(value string) string {
	if value == "" {
		return ""
	}
	if strings.ContainsAny(value, ",\"\n\r") {
		return jsonQuote(value)
	}
	return value
}

func formatSnapshotElementToon(el client.AxElement) string {
	parts := []string{el.Ref, "[" + toonRole(el.Role) + "]"}
	if el.Label != "" {
		parts = append(parts, jsonQuote(el.Label))
	}
	if el.Value != "" && el.Value != el.Label {
		parts = append(parts, "value="+jsonQuote(el.Value))
	}
	if el.Identifier != "" {
		parts = append(parts, "id="+el.Identifier)
	}
	if !el.Enabled {
		parts = append(parts, "[disabled]")
	}
	f := el.Frame
	parts = append(parts, fmt.Sprintf("(%s, %s)", formatNumber(f.X), formatNumber(f.Y)))
	return strings.Join(parts, " ")
}

func formatSnapshotToon(snapshot client.Snapshot) string {
	lines := []string{}
	if snapshot.ForegroundApp != "" {
		lines = append(lines, "foregroundApp: "+snapshot.ForegroundApp)
	}
	if snapshot.InstalledUserApps != nil {
		apps := "(none)"
		if len(snapshot.InstalledUserApps) > 0 {
			apps = strings.Join(snapshot.InstalledUserApps, ", ")
		}
		lines = append(lines, "installedUserApps: "+apps)
	}
	if snapshot.ElapsedMs != nil {
		lines = append(lines, fmt.Sprintf("elapsedMs: %d", int(math.Round(*snapshot.ElapsedMs))))
	}
	elements := snapshot.Elements
	if elements == nil {
		elements = []client.AxElement{}
	}
	lines = append(lines, fmt.Sprintf("elements: %d", len(elements)))
	for _, el := range elements {
		lines = append(lines, formatSnapshotElementToon(el))
	}
	return strings.Join(lines, "\n")
}

func sessionExpiresLabel(session client.Session, nowMs float64) string {
	if session.Status == "stopped" || session.IdleTimeoutSec == nil || session.LastActivityAt == nil {
		return "-"
	}
	remainingMs := *session.LastActivityAt + *session.IdleTimeoutSec*1000 - nowMs
	if math.IsNaN(remainingMs) || math.IsInf(remainingMs, 0) {
		return "-"
	}
	minutes := math.Max(0, math.Round(remainingMs/60_000))
	return fmt.Sprintf("%dm", int(minutes))
}

func statusSessionCells(session client.Session, nowMs float64) []string {
	name := "-"
	if session.Name != nil && *session.Name != "" {
		name = *session.Name
	}
	platform := session.Platform
	if platform == "" {
		platform = "-"
	}
	device := "-"
	if session.Device != nil {
		if session.Device.Name != "" {
			device = session.Device.Name
		} else if session.Device.TemplateID != "" {
			device = session.Device.TemplateID
		}
	}
	status := session.Status
	if status == "" {
		status = "unknown"
	}
	return []string{session.ID, name, platform, device, status, sessionExpiresLabel(session, nowMs)}
}

func formatStatusToon(health client.Health, sessions []client.Session, devices []client.DeviceTemplate, devicesProvided bool) string {
	lines := []string{}
	hostLabel := health.Host
	if hostLabel == "" {
		hostLabel = "unknown"
	}
	lines = append(lines, "host: "+hostLabel)
	if health.Status != "" {
		lines = append(lines, "status: "+health.Status)
	}
	if devicesProvided {
		hasIOS := false
		hasAndroid := false
		for _, device := range devices {
			if device.Platform == "ios" {
				hasIOS = true
			}
			if device.Platform == "android" {
				hasAndroid = true
			}
		}
		lines = append(lines, fmt.Sprintf("platforms: ios=%s android=%s", availability(hasIOS), availability(hasAndroid)))
	}
	active := float64(len(sessions))
	if health.ActiveSessions != nil {
		active = *health.ActiveSessions
	}
	maxLabel := "?"
	if health.MaxSessions != nil {
		maxLabel = formatNumber(*health.MaxSessions)
	}
	lines = append(lines, fmt.Sprintf("activeSessions: %s/%s", formatNumber(active), maxLabel))
	if len(health.WarmSims) > 0 {
		items := make([]string, 0, len(health.WarmSims))
		for _, ws := range health.WarmSims {
			entry := ws.DeviceName
			if ws.Runtime != "" {
				entry += " (" + ws.Runtime + ")"
			}
			if ws.Label != "" {
				entry += " · label: " + ws.Label
			}
			if len(ws.InstalledApps) > 0 {
				entry += " · apps: " + strings.Join(ws.InstalledApps, ", ")
			}
			items = append(items, entry)
		}
		lines = append(lines, "warmPool: "+strings.Join(items, "; "))
	}
	if len(health.PersistedSessions) > 0 {
		items := make([]string, 0, len(health.PersistedSessions))
		for _, ps := range health.PersistedSessions {
			parts := []string{}
			if ps.Platform != "" {
				parts = append(parts, ps.Platform)
			}
			if ps.DeviceName != "" {
				parts = append(parts, ps.DeviceName)
			}
			if ps.Runtime != "" {
				parts = append(parts, ps.Runtime)
			}
			if len(parts) > 0 {
				items = append(items, fmt.Sprintf("%s (%s)", ps.Name, strings.Join(parts, " · ")))
			} else {
				items = append(items, ps.Name)
			}
		}
		lines = append(lines, "persisted: "+strings.Join(items, "; "))
	}
	if len(health.SavedStates) > 0 {
		lines = append(lines, "savedStates: "+strings.Join(health.SavedStates, ", "))
	}
	if len(sessions) == 0 {
		lines = append(lines, "sessions: 0")
		return strings.Join(lines, "\n")
	}
	lines = append(lines, fmt.Sprintf("sessions[%d]{id,name,platform,device,status,expires}:", len(sessions)))
	nowMs := float64(time.Now().UnixMilli())
	for _, session := range sessions {
		cells := statusSessionCells(session, nowMs)
		for i := range cells {
			cells[i] = toonTableField(cells[i])
		}
		lines = append(lines, "  "+strings.Join(cells, ","))
	}
	return strings.Join(lines, "\n")
}

func formatLeaseToon(host client.Host, session client.Session, platform, deviceLabel, deviceID, viewURL string) string {
	lines := []string{}
	if host.Name != "" {
		lines = append(lines, "host: "+host.Name)
	}
	if host.URL != "" {
		lines = append(lines, "hostUrl: "+host.URL)
	}
	lines = append(lines, "sessionId: "+session.ID)
	if session.Name != nil && *session.Name != "" {
		lines = append(lines, "name: "+*session.Name)
	}
	if platform == "" {
		platform = session.Platform
	}
	if platform != "" {
		lines = append(lines, "platform: "+platform)
	}
	if deviceLabel != "" {
		lines = append(lines, "device: "+deviceLabel)
	}
	if deviceID != "" {
		lines = append(lines, "deviceId: "+deviceID)
	}
	if session.ForegroundApp != "" {
		lines = append(lines, "foregroundApp: "+session.ForegroundApp)
	}
	if session.InstalledUserApps != nil {
		apps := "(none)"
		if len(session.InstalledUserApps) > 0 {
			apps = strings.Join(session.InstalledUserApps, ", ")
		}
		lines = append(lines, "installedUserApps: "+apps)
	}
	lines = append(lines, "viewUrl: "+viewURL)
	return strings.Join(lines, "\n")
}

func formatBatchToon(response client.BatchResponse, actionCount int) string {
	lines := []string{}
	lines = append(lines, "ok: "+strconv.FormatBool(response.OK))
	if response.ElapsedMs != nil {
		lines = append(lines, fmt.Sprintf("elapsedMs: %d", int(math.Round(*response.ElapsedMs))))
	}
	if response.StoppedAt != nil {
		lines = append(lines, "stoppedAt: "+strconv.Itoa(*response.StoppedAt))
	}
	lines = append(lines, fmt.Sprintf("results[%d]{index,type,ok,elapsedMs,error}:", len(response.Results)))
	for _, step := range response.Results {
		ms := ""
		if step.ElapsedMs != nil {
			ms = strconv.Itoa(int(math.Round(*step.ElapsedMs)))
		}
		stepType := step.Type
		if stepType == "" {
			stepType = "action"
		}
		fields := []string{
			strconv.Itoa(step.Index),
			toonTableField(stepType),
			strconv.FormatBool(step.OK),
			ms,
		}
		if step.Error != "" {
			fields = append(fields, toonTableField(step.Error))
		}
		lines = append(lines, "  "+strings.Join(fields, ","))
	}
	if response.ErrorSnapshot != nil {
		summary := response.ErrorSnapshot.Summary
		if summary == "" {
			summary = fmt.Sprintf("%d elements", len(response.ErrorSnapshot.Elements))
		}
		lines = append(lines, "errorSnapshot: "+summary)
		for _, el := range response.ErrorSnapshot.Elements {
			lines = append(lines, "  "+formatSnapshotElementToon(el))
		}
	}
	return strings.Join(lines, "\n")
}

func formatFindToon(response client.FindResponse, existsOnly bool) string {
	if existsOnly {
		return "exists: " + strconv.FormatBool(response.Exists)
	}
	lines := []string{}
	lines = append(lines, "exists: "+strconv.FormatBool(response.Exists))
	count := len(response.Elements)
	if response.Count != nil {
		count = *response.Count
	}
	lines = append(lines, fmt.Sprintf("count: %d", count))
	if response.ElapsedMs != nil {
		lines = append(lines, fmt.Sprintf("elapsedMs: %d", int(math.Round(*response.ElapsedMs))))
	}
	lines = append(lines, fmt.Sprintf("elements: %d", len(response.Elements)))
	for _, el := range response.Elements {
		lines = append(lines, formatSnapshotElementToon(el))
	}
	return strings.Join(lines, "\n")
}

func formatActivityToon(sessionID string, entries []client.ActivityEntry) string {
	lines := []string{}
	if sessionID != "" {
		lines = append(lines, "sessionId: "+sessionID)
	}
	if len(entries) == 0 {
		lines = append(lines, "activity: 0")
		return strings.Join(lines, "\n")
	}
	lines = append(lines, fmt.Sprintf("activity[%d]{time,actor,kind,detail,status}:", len(entries)))
	for _, entry := range entries {
		actor := firstNonEmptyActivity(entry.Actor, "unknown")
		timestamp := time.UnixMilli(int64(entry.At)).Format("15:04:05")
		kind := firstNonEmptyActivity(entry.Kind, entry.Command, "event")
		status := firstNonEmptyActivity(entry.Status, "ok")
		fields := []string{
			timestamp,
			toonTableField(actor),
			toonTableField(kind),
			toonTableField(describeActivity(entry)),
			toonTableField(status),
		}
		lines = append(lines, "  "+strings.Join(fields, ","))
	}
	return strings.Join(lines, "\n")
}

func formatDiffToon(diff *client.Diff) string {
	var added, removed []client.AxElement
	var changed []client.AxChange
	if diff != nil {
		added = diff.Added
		removed = diff.Removed
		changed = diff.Changed
	}
	if len(added) == 0 && len(removed) == 0 && len(changed) == 0 {
		return "diff: none"
	}
	lines := make([]string, 0, len(added)+len(removed)+len(changed)+1)
	for _, el := range added {
		lines = append(lines, "+ "+formatSnapshotElementToon(el))
	}
	for _, el := range removed {
		lines = append(lines, "- "+formatSnapshotElementToon(el))
	}
	for _, pair := range changed {
		lines = append(lines, "~ "+formatSnapshotElementToon(pair.Before)+" -> "+formatSnapshotElementToon(pair.After))
	}
	lines = append(lines, fmt.Sprintf("+%d added, -%d removed, ~%d changed", len(added), len(removed), len(changed)))
	return strings.Join(lines, "\n")
}

func formatInputResponseToon(raw []byte) string {
	var record map[string]json.RawMessage
	if err := json.Unmarshal(raw, &record); err != nil {
		return ""
	}
	lines := []string{}
	if value, ok := record["ok"]; ok {
		lines = append(lines, "ok: "+string(bytes.TrimSpace(value)))
	}
	if value, ok := record["sessionId"]; ok {
		var sessionID string
		if json.Unmarshal(value, &sessionID) == nil && sessionID != "" {
			lines = append(lines, "sessionId: "+sessionID)
		}
	}
	if value, ok := record["event"]; ok {
		var event struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(value, &event) == nil && event.ID != "" {
			lines = append(lines, "event: "+event.ID)
		}
	}
	if value, ok := record["verified"]; ok {
		lines = append(lines, "verified: "+string(bytes.TrimSpace(value)))
	}
	if value, ok := record["warning"]; ok {
		var warning string
		if json.Unmarshal(value, &warning) == nil && strings.TrimSpace(warning) != "" {
			lines = append(lines, "warning: "+warning)
		}
	}
	if value, ok := record["diff"]; ok {
		var diff client.Diff
		if json.Unmarshal(value, &diff) == nil {
			lines = append(lines, formatDiffToon(&diff))
		}
	}
	if value, ok := record["elements"]; ok {
		var elements []client.AxElement
		if json.Unmarshal(value, &elements) == nil && len(elements) > 0 {
			lines = append(lines, fmt.Sprintf("elements: %d", len(elements)))
			for _, el := range elements {
				lines = append(lines, formatSnapshotElementToon(el))
			}
		}
	}
	if len(lines) == 0 {
		return strings.TrimSpace(string(raw))
	}
	return strings.Join(lines, "\n")
}

func formatRecordingRowsToon(recordings []client.RecordingMeta) string {
	if len(recordings) == 0 {
		return "recordings: 0"
	}
	lines := []string{
		fmt.Sprintf("recordings[%d]{id,name,platform,device,durationSec,recordedAt,hasVideo,markerCount}:", len(recordings)),
	}
	for _, rec := range recordings {
		fields := []string{
			toonTableField(rec.ID),
			toonTableField(rec.Name),
			toonTableField(rec.Platform),
			toonTableField(rec.Device),
			formatNumber(rec.DurationSec),
			toonTableField(rec.RecordedAt),
			strconv.FormatBool(rec.HasVideo),
			strconv.Itoa(rec.MarkerCount),
		}
		lines = append(lines, "  "+strings.Join(fields, ","))
	}
	return strings.Join(lines, "\n")
}

func formatDoctorToon(report doctorReport) string {
	lines := []string{
		"ok: " + strconv.FormatBool(report.OK),
		fmt.Sprintf("summary: %d/%d", report.Summary.Passed, report.Summary.Total),
	}
	for _, check := range report.Checks {
		state := "fail"
		if check.OK {
			state = "ok"
		}
		line := fmt.Sprintf("%s: %s", check.ID, state)
		if check.Detail != "" {
			line += " " + check.Detail
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}
