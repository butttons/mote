package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

func padRight(value string, width int) string {
	length := utf8.RuneCountInString(value)
	if length >= width {
		return value
	}
	return value + strings.Repeat(" ", width-length)
}

func availability(available bool) string {
	if available {
		return "available"
	}
	return "unavailable"
}

func formatStatus(health client.Health, sessions []client.Session, devices []client.DeviceTemplate, devicesProvided bool) string {
	lines := []string{}
	hostLabel := health.Host
	if hostLabel == "" {
		hostLabel = "unknown"
	}
	if health.Status != "" {
		lines = append(lines, fmt.Sprintf("Host: %s (%s)", hostLabel, health.Status))
	} else {
		lines = append(lines, fmt.Sprintf("Host: %s", hostLabel))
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
		lines = append(lines, fmt.Sprintf("Platforms: ios=%s android=%s", availability(hasIOS), availability(hasAndroid)))
	}
	active := float64(len(sessions))
	if health.ActiveSessions != nil {
		active = *health.ActiveSessions
	}
	maxLabel := "?"
	if health.MaxSessions != nil {
		maxLabel = formatNumber(*health.MaxSessions)
	}
	lines = append(lines, fmt.Sprintf("Active sessions: %s/%s", formatNumber(active), maxLabel))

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
		lines = append(lines, "Warm pool: "+strings.Join(items, "; "))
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
		lines = append(lines, "Persisted: "+strings.Join(items, "; "))
	}
	if len(health.SavedStates) > 0 {
		lines = append(lines, "Saved states: "+strings.Join(health.SavedStates, ", "))
	}

	if len(sessions) == 0 {
		lines = append(lines, "", "No active sessions. Lease one with: mote lease --platform ios")
		return strings.Join(lines, "\n")
	}

	nowMs := float64(time.Now().UnixMilli())
	rows := make([][]string, 0, len(sessions))
	for _, session := range sessions {
		name := "-"
		if session.Name != nil {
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
		} else if session.Platform != "" {
			device = "-"
		}
		status := session.Status
		if status == "" {
			status = "unknown"
		}
		expires := "-"
		if status != "stopped" && session.IdleTimeoutSec != nil && session.LastActivityAt != nil {
			remainingMs := *session.LastActivityAt + *session.IdleTimeoutSec*1000 - nowMs
			if !math.IsNaN(remainingMs) && !math.IsInf(remainingMs, 0) {
				minutes := math.Max(0, math.Round(remainingMs/60_000))
				expires = fmt.Sprintf("%dm", int(minutes))
			}
		}
		rows = append(rows, []string{session.ID, name, platform, device, status, expires})
	}

	header := []string{"ID", "NAME", "PLATFORM", "DEVICE", "STATUS", "EXPIRES"}
	widths := make([]int, len(header))
	for i, column := range header {
		widths[i] = utf8.RuneCountInString(column)
		for _, row := range rows {
			if length := utf8.RuneCountInString(row[i]); length > widths[i] {
				widths[i] = length
			}
		}
	}
	formatRow := func(row []string) string {
		cells := make([]string, len(row))
		for i, cell := range row {
			cells[i] = padRight(cell, widths[i])
		}
		return strings.TrimRight(strings.Join(cells, "  "), " ")
	}

	lines = append(lines, "", formatRow(header))
	for _, row := range rows {
		lines = append(lines, formatRow(row))
	}
	return strings.Join(lines, "\n")
}

func jsonQuote(value string) string {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return strings.TrimSuffix(buf.String(), "\n")
}

func formatSnapshot(snapshot client.Snapshot) string {
	elements := snapshot.Elements
	if elements == nil {
		elements = []client.AxElement{}
	}
	headerLines := []string{}
	if snapshot.ForegroundApp != "" {
		headerLines = append(headerLines, fmt.Sprintf("Foreground app: %s", snapshot.ForegroundApp))
	}
	if snapshot.InstalledUserApps != nil {
		apps := "(none)"
		if len(snapshot.InstalledUserApps) > 0 {
			apps = strings.Join(snapshot.InstalledUserApps, ", ")
		}
		headerLines = append(headerLines, fmt.Sprintf("Installed user apps: %s", apps))
	}

	elapsed := ""
	if snapshot.ElapsedMs != nil {
		elapsed = fmt.Sprintf(" (%dms)", int(math.Round(*snapshot.ElapsedMs)))
	}

	if len(elements) == 0 {
		emptyLine := fmt.Sprintf("No accessibility elements found%s.", elapsed)
		if len(headerLines) > 0 {
			return strings.Join(headerLines, "\n") + "\n\n" + emptyLine
		}
		return emptyLine
	}

	refWidth := 0
	roleWidth := 0
	for _, el := range elements {
		if length := utf8.RuneCountInString(el.Ref); length > refWidth {
			refWidth = length
		}
		if length := utf8.RuneCountInString(el.Role); length > roleWidth {
			roleWidth = length
		}
	}
	lines := make([]string, 0, len(elements)+2)
	for _, el := range elements {
		parts := []string{padRight(el.Ref, refWidth), padRight(el.Role, roleWidth)}
		if el.Label != "" {
			parts = append(parts, jsonQuote(el.Label))
		}
		if el.Value != "" {
			parts = append(parts, "value="+jsonQuote(el.Value))
		}
		if el.Identifier != "" {
			parts = append(parts, "id="+el.Identifier)
		}
		f := el.Frame
		parts = append(parts, fmt.Sprintf("frame=(%s,%s %sx%s)",
			formatNumber(f.X), formatNumber(f.Y), formatNumber(f.W), formatNumber(f.H)))
		if !el.Enabled {
			parts = append(parts, "[disabled]")
		}
		lines = append(lines, strings.Join(parts, "  "))
	}
	suffix := ""
	if len(elements) != 1 {
		suffix = "s"
	}
	lines = append(lines, "", fmt.Sprintf("%d element%s%s", len(elements), suffix, elapsed))
	if len(headerLines) > 0 {
		return strings.Join(headerLines, "\n") + "\n\n" + strings.Join(lines, "\n")
	}
	return strings.Join(lines, "\n")
}

func formatBriefElement(el client.AxElement) string {
	parts := []string{el.Ref, el.Role}
	if el.Label != "" {
		parts = append(parts, jsonQuote(el.Label))
	}
	if el.Value != "" {
		parts = append(parts, "value="+jsonQuote(el.Value))
	}
	if el.Identifier != "" {
		parts = append(parts, "id="+el.Identifier)
	}
	if !el.Enabled {
		parts = append(parts, "[disabled]")
	}
	return strings.Join(parts, " ")
}

func formatDiff(diff *client.Diff) string {
	var added, removed []client.AxElement
	var changed []client.AxChange
	if diff != nil {
		added = diff.Added
		removed = diff.Removed
		changed = diff.Changed
	}
	if len(added) == 0 && len(removed) == 0 && len(changed) == 0 {
		return "No changes."
	}
	lines := make([]string, 0, len(added)+len(removed)+len(changed)+2)
	for _, el := range added {
		lines = append(lines, "+ "+formatBriefElement(el))
	}
	for _, el := range removed {
		lines = append(lines, "- "+formatBriefElement(el))
	}
	for _, pair := range changed {
		lines = append(lines, "~ "+formatBriefElement(pair.Before)+" -> "+formatBriefElement(pair.After))
	}
	lines = append(lines, "", fmt.Sprintf("+%d added, -%d removed, ~%d changed", len(added), len(removed), len(changed)))
	return strings.Join(lines, "\n")
}
