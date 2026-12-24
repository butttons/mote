package daemon

import (
	"fmt"
	"log"
	"strings"
)

// TemplateInfo describes a device template along with its golden template and
// warm-pool state.
type TemplateInfo struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Label             string   `json:"label,omitempty"`
	Platform          string   `json:"platform"`
	Runtime           string   `json:"runtime"`
	HasGolden         bool     `json:"hasGolden"`
	GoldenName        string   `json:"goldenName,omitempty"`
	GoldenUDID        string   `json:"goldenUdid,omitempty"`
	WarmCount         int      `json:"warmCount"`
	BootingCount      int      `json:"bootingCount"`
	InstalledUserApps []string `json:"installedUserApps,omitempty"`
}

// PromoteTemplateResult is returned by POST /api/templates/promote.
type PromoteTemplateResult struct {
	OK           bool   `json:"ok"`
	TemplateID   string `json:"templateId"`
	Device       string `json:"device"`
	Runtime      string `json:"runtime"`
	GoldenName   string `json:"goldenName"`
	GoldenUDID   string `json:"goldenUdid"`
	RecycledPool int    `json:"recycledPool"`
}

// ResetTemplateResult is returned by POST /api/templates/reset.
type ResetTemplateResult struct {
	OK           bool   `json:"ok"`
	TemplateID   string `json:"templateId"`
	Device       string `json:"device"`
	Runtime      string `json:"runtime"`
	GoldenName   string `json:"goldenName"`
	Deleted      bool   `json:"deleted"`
	RecycledPool int    `json:"recycledPool"`
}

// RecyclePoolResult is returned by POST /api/warm-pool/recycle.
type RecyclePoolResult struct {
	OK           bool   `json:"ok"`
	TemplateID   string `json:"templateId,omitempty"`
	Device       string `json:"device,omitempty"`
	Runtime      string `json:"runtime,omitempty"`
	RecycledPool int    `json:"recycledPool"`
}

func (d *DeviceDriver) findGoldenIosTemplates(deviceName, runtime string) ([]simctlDeviceEntry, *DeviceError) {
	entries, err := d.listSimctlDevices(false)
	if err != nil {
		return nil, err
	}
	expected := normalizeGoldenName(goldenTemplateName(deviceName, runtime))
	var matches []simctlDeviceEntry
	for _, entry := range entries {
		if normalizeGoldenName(entry.Name) == expected {
			matches = append(matches, entry)
		}
	}
	return matches, nil
}

func (d *DeviceDriver) shutdownIosSimulatorBestEffort(udid string) {
	if udid == "" {
		return
	}
	d.closeIosPersistentUDID(udid)
	d.closeIosScreenshotChannel(udid)
	_, _ = d.run("xcrun", []string{"simctl", "shutdown", udid}, 60000, true)
}

// PromoteIosSimulatorToGolden shuts down promotedUDID and atomically swaps it
// into the golden template name mote-template-<deviceName>-<runtime>. If an
// existing golden template exists, it is renamed aside first and rolled back
// if renaming the promoted simulator fails.
func (d *DeviceDriver) PromoteIosSimulatorToGolden(promotedUDID, deviceName, runtime string) (string, *DeviceError) {
	udid := strings.TrimSpace(promotedUDID)
	if udid == "" {
		return "", deviceErrorCode("Promoted simulator UDID is required.", "DEVICE_UDID_MISSING", "")
	}
	goldenName := goldenTemplateName(deviceName, runtime)

	// 1. Shut down the simulator being promoted.
	d.shutdownIosSimulatorBestEffort(udid)

	// 2. Find any existing golden template(s) matching this device+runtime.
	existing, listErr := d.findGoldenIosTemplates(deviceName, runtime)
	if listErr != nil {
		return "", listErr
	}
	type renamedOld struct {
		udid     string
		origName string
		tempName string
	}
	var moved []renamedOld
	for _, entry := range existing {
		if entry.UDID == udid {
			continue
		}
		if strings.ToLower(entry.State) != "shutdown" {
			d.shutdownIosSimulatorBestEffort(entry.UDID)
		}
		tempName := "mote-template-old-" + randomHex(4)
		if _, err := d.run("xcrun", []string{"simctl", "rename", entry.UDID, tempName}, 30000, false); err != nil {
			// Roll back any previously renamed old goldens.
			for i := len(moved) - 1; i >= 0; i-- {
				_, _ = d.run("xcrun", []string{"simctl", "rename", moved[i].udid, moved[i].origName}, 30000, true)
			}
			return "", deviceErrorCode(
				fmt.Sprintf("Failed to rename existing golden template %s: %s", entry.UDID, err.Message),
				"GOLDEN_SWAP_FAILED",
				err.Stderr,
			)
		}
		moved = append(moved, renamedOld{
			udid:     entry.UDID,
			origName: entry.Name,
			tempName: tempName,
		})
	}

	// 3. Rename the promoted simulator to the golden template name.
	if _, err := d.run("xcrun", []string{"simctl", "rename", udid, goldenName}, 30000, false); err != nil {
		// Roll back old golden template(s).
		for i := len(moved) - 1; i >= 0; i-- {
			_, _ = d.run("xcrun", []string{"simctl", "rename", moved[i].udid, moved[i].origName}, 30000, true)
		}
		return "", deviceErrorCode(
			fmt.Sprintf("Failed to rename promoted simulator %s to %q: %s", udid, goldenName, err.Message),
			"GOLDEN_RENAME_FAILED",
			err.Stderr,
		)
	}

	// 4. Delete old golden template(s) (best-effort; log if cleanup fails).
	for _, old := range moved {
		if _, err := d.run("xcrun", []string{"simctl", "delete", old.udid}, 30000, true); err != nil {
			log.Printf("template promote: failed to delete old golden simulator %s (%s): %v", old.udid, old.tempName, err)
		}
	}

	// 5. Stop tracking this UDID as a managed clone.
	d.mu.Lock()
	delete(d.managedClones, udid)
	d.mu.Unlock()

	return goldenName, nil
}

// DeleteGoldenIosTemplate shuts down and deletes any existing golden template
// matching deviceName and runtime. Returns deleted=false when none exists.
func (d *DeviceDriver) DeleteGoldenIosTemplate(deviceName, runtime string) (bool, string, *DeviceError) {
	goldenName := goldenTemplateName(deviceName, runtime)
	existing, err := d.findGoldenIosTemplates(deviceName, runtime)
	if err != nil {
		return false, goldenName, err
	}
	if len(existing) == 0 {
		return false, goldenName, nil
	}
	for _, entry := range existing {
		if strings.ToLower(entry.State) != "shutdown" {
			d.shutdownIosSimulatorBestEffort(entry.UDID)
		}
		if _, delErr := d.run("xcrun", []string{"simctl", "delete", entry.UDID}, 30000, false); delErr != nil {
			return false, goldenName, deviceErrorCode(
				fmt.Sprintf("Failed to delete golden template %s (%s): %s", entry.Name, entry.UDID, delErr.Message),
				"GOLDEN_DELETE_FAILED",
				delErr.Stderr,
			)
		}
	}
	return true, goldenName, nil
}

// ListTemplateInfos returns template metadata including golden template status,
// warm-pool counts, and installed user apps.
func (s *SessionManager) ListTemplateInfos() ([]TemplateInfo, *ApiError) {
	templates, err := s.driver.ListTemplates()
	if err != nil {
		return nil, NewApiError(500, "DEVICE_DISCOVERY_FAILED", err.Message, nil)
	}
	templates = filterPinnedTemplatesByPlatform(templates, s.config.PinnedDevices)

	goldenByNormalized := map[string]simctlDeviceEntry{}
	if entries, listErr := s.driver.listSimctlDevices(false); listErr != nil {
		log.Printf("ios template golden lookup failed: %s", listErr.Message)
	} else {
		for _, entry := range entries {
			if strings.HasPrefix(strings.ToLower(entry.Name), "mote-template-") {
				key := normalizeGoldenName(entry.Name)
				prev, exists := goldenByNormalized[key]
				// Prefer shutdown entry if multiple exist.
				if !exists || (strings.ToLower(prev.State) != "shutdown" && strings.ToLower(entry.State) == "shutdown") {
					goldenByNormalized[key] = entry
				}
			}
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	rows := make([]TemplateInfo, 0, len(templates))
	for _, template := range templates {
		bootingSessions := 0
		for _, record := range s.records {
			if record.state.templateID == template.ID && record.state.status == "booting" {
				bootingSessions++
			}
		}
		warmCount := 0
		bootingCount := template.Booting + bootingSessions
		var installedApps []string
		if s.warmPool != nil {
			counts := s.warmPool.CountsForTemplate(template.ID)
			warmCount = counts.Warm
			bootingCount += counts.Booting
			installedApps = s.warmPool.InstalledAppsForTemplate(template.ID)
		}
		info := TemplateInfo{
			ID:                template.ID,
			Name:              template.Name,
			Label:             deviceLabelFor(s.config.DeviceLabels, template),
			Platform:          template.Platform,
			Runtime:           template.Runtime,
			WarmCount:         warmCount,
			BootingCount:      bootingCount,
			InstalledUserApps: installedApps,
		}
		if template.Platform == "ios" {
			expected := normalizeGoldenName(goldenTemplateName(template.Name, template.Runtime))
			if golden, ok := goldenByNormalized[expected]; ok {
				info.HasGolden = true
				info.GoldenName = golden.Name
				info.GoldenUDID = golden.UDID
			}
		}
		rows = append(rows, info)
	}
	return rows, nil
}

func (s *SessionManager) resolveIosTemplateForAdmin(device, runtime string) (*DriverTemplate, *ApiError) {
	templates, err := s.driver.ListTemplates()
	if err != nil {
		return nil, NewApiError(500, "DEVICE_DISCOVERY_FAILED", err.Message, nil)
	}
	templates = filterPinnedTemplatesByPlatform(templates, s.config.PinnedDevices)
	iosTemplates := make([]DriverTemplate, 0, len(templates))
	for _, t := range templates {
		if t.Platform == "ios" {
			iosTemplates = append(iosTemplates, t)
		}
	}
	tmpl, apiErr := resolveTemplate(iosTemplates, "ios", device, runtime, s.config.DeviceLabels)
	if apiErr != nil {
		return nil, apiErr
	}
	if tmpl == nil {
		return nil, NewApiError(404, "DEVICE_NOT_FOUND",
			fmt.Sprintf("No iOS device matches %q%s.", device, runtimeSuffix(runtime)),
			map[string]any{"platform": "ios", "device": device, "runtime": runtime})
	}
	return tmpl, nil
}

// PromoteSessionToTemplate detaches an active iOS clone session without
// deleting its simulator, atomically swaps that simulator into the golden
// template name, and optionally recycles the warm pool for that template.
func (s *SessionManager) PromoteSessionToTemplate(sessionID string, recyclePool bool) (*PromoteTemplateResult, *ApiError) {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return nil, NewApiError(400, "INVALID_REQUEST", `"sessionId" is required.`, nil)
	}

	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	if record.state.status == "stopped" {
		s.mu.Unlock()
		return nil, NewApiError(400, "SESSION_STOPPED", fmt.Sprintf("Session %s is already stopped and cannot be promoted.", id), nil)
	}
	if record.state.stopping {
		s.mu.Unlock()
		return nil, NewApiError(409, "SESSION_STOPPING", fmt.Sprintf("Session %s is already stopping.", id), nil)
	}
	if record.state.platform != "ios" {
		platform := record.state.platform
		s.mu.Unlock()
		return nil, NewApiError(400, "UNSUPPORTED_PLATFORM", fmt.Sprintf("Only iOS simulator sessions can be promoted to a golden template (got %q).", platform), nil)
	}
	if record.state.attached {
		s.mu.Unlock()
		return nil, NewApiError(400, "ATTACHED_SESSION_UNSUPPORTED", "Attached local simulator sessions cannot be promoted to a golden template.", nil)
	}
	udid := strings.TrimSpace(record.state.udid)
	if udid == "" {
		udid = strings.TrimSpace(record.state.deviceID)
	}
	if udid == "" {
		s.mu.Unlock()
		return nil, NewApiError(400, "DEVICE_UDID_MISSING", fmt.Sprintf("Session %s does not have a simulator UDID.", id), nil)
	}
	if strings.TrimSpace(record.state.templateName) == "" || strings.TrimSpace(record.state.runtime) == "" {
		s.mu.Unlock()
		return nil, NewApiError(400, "TEMPLATE_METADATA_MISSING", fmt.Sprintf("Session %s is missing device or runtime metadata.", id), nil)
	}
	record.state.stopping = true
	state := record.state
	hasActiveRecording := s.activeRecordings[id] != nil
	s.mu.Unlock()

	// Cleanly stop recording & network proxy, then detach/remove the session
	// from SessionManager WITHOUT deleting its simulator UDID.
	if hasActiveRecording {
		crashReports := s.collectCrashReports(state)
		s.finalizeRecordingForSession(id, state, crashReports)
	}
	s.stopNetworkProxyForSession(id)
	if state.persist {
		s.removePersistedSession(state.platform, state.name)
	}

	s.mu.Lock()
	delete(s.records, id)
	delete(s.thumbnailCache, id)
	s.mu.Unlock()

	// Triggers server.go listener to stop video/log/input/ax/web/forward hubs
	// and detach recording recorder without calling DestroyDevice.
	s.publish(HostEvent{Type: "session.removed", ID: id})

	goldenName, derr := s.driver.PromoteIosSimulatorToGolden(udid, state.templateName, state.runtime)
	if derr != nil {
		s.publish(HostEvent{Type: "devices.changed"})
		code := derr.Code
		if code == "" {
			code = "TEMPLATE_PROMOTE_FAILED"
		}
		return nil, NewApiError(500, code, derr.Message, nil)
	}

	recycled := 0
	if recyclePool && s.warmPool != nil {
		recycled, _ = s.warmPool.Recycle(state.templateID)
	}
	s.publish(HostEvent{Type: "devices.changed"})

	return &PromoteTemplateResult{
		OK:           true,
		TemplateID:   state.templateID,
		Device:       state.templateName,
		Runtime:      state.runtime,
		GoldenName:   goldenName,
		GoldenUDID:   udid,
		RecycledPool: recycled,
	}, nil
}

// ResetGoldenTemplate resolves an iOS template, deletes its golden simulator if
// present, and optionally recycles its warm pool.
func (s *SessionManager) ResetGoldenTemplate(device, runtime string, recyclePool bool) (*ResetTemplateResult, *ApiError) {
	trimmedDevice := strings.TrimSpace(device)
	if trimmedDevice == "" {
		return nil, NewApiError(400, "INVALID_REQUEST", `"device" is required.`, nil)
	}
	tmpl, apiErr := s.resolveIosTemplateForAdmin(trimmedDevice, runtime)
	if apiErr != nil {
		return nil, apiErr
	}
	deleted, goldenName, derr := s.driver.DeleteGoldenIosTemplate(tmpl.Name, tmpl.Runtime)
	if derr != nil {
		code := derr.Code
		if code == "" {
			code = "GOLDEN_DELETE_FAILED"
		}
		return nil, NewApiError(500, code, derr.Message, nil)
	}
	recycled := 0
	if recyclePool && s.warmPool != nil {
		recycled, _ = s.warmPool.Recycle(tmpl.ID)
	}
	s.publish(HostEvent{Type: "devices.changed"})
	return &ResetTemplateResult{
		OK:           true,
		TemplateID:   tmpl.ID,
		Device:       tmpl.Name,
		Runtime:      tmpl.Runtime,
		GoldenName:   goldenName,
		Deleted:      deleted,
		RecycledPool: recycled,
	}, nil
}

// RecycleWarmPool drains/recycles warm clones for the matching iOS template,
// or all warm clones when device is empty.
func (s *SessionManager) RecycleWarmPool(device, runtime string) (*RecyclePoolResult, *ApiError) {
	trimmedDevice := strings.TrimSpace(device)
	if trimmedDevice != "" {
		tmpl, apiErr := s.resolveIosTemplateForAdmin(trimmedDevice, runtime)
		if apiErr != nil {
			return nil, apiErr
		}
		recycled := 0
		if s.warmPool != nil {
			recycled, _ = s.warmPool.Recycle(tmpl.ID)
		}
		return &RecyclePoolResult{
			OK:           true,
			TemplateID:   tmpl.ID,
			Device:       tmpl.Name,
			Runtime:      tmpl.Runtime,
			RecycledPool: recycled,
		}, nil
	}
	recycled := 0
	if s.warmPool != nil {
		recycled, _ = s.warmPool.Recycle("")
	}
	return &RecyclePoolResult{
		OK:           true,
		RecycledPool: recycled,
	}, nil
}
