package daemon

import (
	"fmt"
	"math"
	"strings"
)

func formatAttachedDeviceList(devices []AttachedDevice) string {
	parts := make([]string, 0, len(devices))
	for _, device := range devices {
		parts = append(parts, fmt.Sprintf("%s (%s)", device.DeviceID, device.Platform))
	}
	if len(parts) == 0 {
		return "(none)"
	}
	return strings.Join(parts, ", ")
}

func (s *SessionManager) createAttachedSession(body map[string]any) (*Session, *ApiError) {
	requestedPlatform := ""
	if raw, exists := body["platform"]; exists && raw != nil {
		platformString, ok := raw.(string)
		if !ok {
			return nil, NewApiError(400, "INVALID_PLATFORM", `Request body must include "platform": "ios" | "android".`, nil)
		}
		normalized := strings.ToLower(strings.TrimSpace(platformString))
		if normalized != "ios" && normalized != "android" {
			return nil, NewApiError(400, "INVALID_PLATFORM", `Request body must include "platform": "ios" | "android".`, nil)
		}
		requestedPlatform = normalized
	}
	deviceID := ""
	for _, key := range []string{"deviceId", "udid", "serial"} {
		raw, exists := body[key]
		if !exists || raw == nil {
			continue
		}
		str, ok := raw.(string)
		if !ok {
			return nil, NewApiError(400, "INVALID_DEVICE", fmt.Sprintf(`"%s" must be a string when provided.`, key), nil)
		}
		if deviceID == "" && strings.TrimSpace(str) != "" {
			deviceID = strings.TrimSpace(str)
		}
	}
	if val, exists := body["name"]; exists && val != nil {
		if _, ok := val.(string); !ok {
			return nil, NewApiError(400, "INVALID_NAME", `"name" must be a string or null when provided.`, nil)
		}
	}
	if val, exists := body["record"]; exists && val != nil {
		if _, ok := val.(bool); !ok {
			return nil, NewApiError(400, "INVALID_REQUEST", `"record" must be a boolean when provided.`, nil)
		}
	}
	if val, exists := body["autoDismissAlerts"]; exists && val != nil {
		if _, ok := val.(bool); !ok {
			return nil, NewApiError(400, "INVALID_REQUEST", `"autoDismissAlerts" must be a boolean when provided.`, nil)
		}
	}
	if val, exists := body["networkProxy"]; exists && val != nil {
		if _, ok := val.(bool); !ok {
			return nil, NewApiError(400, "INVALID_REQUEST", `"networkProxy" must be a boolean when provided.`, nil)
		}
	}
	recordRequested := s.config.RecordByDefault
	if val, exists := body["record"]; exists {
		if b, ok := val.(bool); ok {
			recordRequested = b
		}
	}
	autoDismissAlerts, _ := body["autoDismissAlerts"].(bool)
	networkProxy, _ := body["networkProxy"].(bool)
	agent, _, apiErr := parseOptionalString(body, "agent")
	if apiErr != nil {
		return nil, apiErr
	}
	gitCommit, _, apiErr := parseOptionalString(body, "gitCommit")
	if apiErr != nil {
		return nil, apiErr
	}
	gitBranch, _, apiErr := parseOptionalString(body, "gitBranch")
	if apiErr != nil {
		return nil, apiErr
	}
	urlValue, _, apiErr := parseOptionalString(body, "url")
	if apiErr != nil {
		return nil, apiErr
	}
	autoScreenshots, apiErr := parseAutoScreenshots(body)
	if apiErr != nil {
		return nil, apiErr
	}
	var idleTimeoutSec *int
	if val, exists := body["idleTimeoutSec"]; exists {
		if val == nil {
			idleTimeoutSec = nil
		} else if num, ok := numberValue(val); ok && num > 0 {
			sec := int(math.Round(num))
			if sec < 1 {
				sec = 1
			}
			idleTimeoutSec = &sec
		} else {
			return nil, NewApiError(400, "INVALID_IDLE_TIMEOUT", `"idleTimeoutSec" must be a positive number or null.`, nil)
		}
	} else if val, exists := body["idleTimeoutMinutes"]; exists {
		if val == nil {
			idleTimeoutSec = nil
		} else if num, ok := numberValue(val); ok && num > 0 {
			sec := int(math.Round(num * 60))
			if sec < 1 {
				sec = 1
			}
			idleTimeoutSec = &sec
		} else {
			return nil, NewApiError(400, "INVALID_IDLE_TIMEOUT", `"idleTimeoutMinutes" must be a positive number or null.`, nil)
		}
	} else {
		sec := int(math.Round(float64(s.config.DefaultIdleTimeoutSec)))
		if sec < 1 {
			sec = 1
		}
		idleTimeoutSec = &sec
	}
	recordingResolution := s.config.RecordingResolution
	if val, exists := body["recordingResolution"]; exists && val != nil {
		res, ok := IsRecordingResolution(val)
		if !ok {
			return nil, NewApiError(400, "INVALID_REQUEST", `"recordingResolution" must be one of "540p", "720p", "1080p", "original".`, nil)
		}
		recordingResolution = res
	}
	recordingFps := s.config.RecordingFps
	if val, exists := body["recordingFps"]; exists && val != nil {
		fps, ok := IsRecordingFps(val)
		if !ok {
			return nil, NewApiError(400, "INVALID_REQUEST", `"recordingFps" must be one of 24, 30, 60.`, nil)
		}
		recordingFps = fps
	}
	providedName := ""
	if val, ok := body["name"].(string); ok {
		providedName = strings.TrimSpace(val)
	}
	createdBy := "local"
	if val, ok := body["createdBy"].(string); ok && strings.TrimSpace(val) != "" {
		createdBy = strings.TrimSpace(val)
	}

	booted := s.driver.ListBootedDevices(requestedPlatform)
	var chosen *AttachedDevice
	if deviceID != "" {
		for i := range booted {
			if strings.EqualFold(booted[i].DeviceID, deviceID) {
				matched := booted[i]
				chosen = &matched
				break
			}
		}
		if chosen == nil {
			allBooted := booted
			if len(allBooted) == 0 {
				allBooted = s.driver.ListBootedDevices("")
			}
			if len(allBooted) == 0 {
				return nil, NewApiError(400, "DEVICE_NOT_FOUND", fmt.Sprintf(`Attached device "%s" was not found. No booted simulators or emulators are available.`, deviceID), nil)
			}
			return nil, NewApiError(400, "DEVICE_NOT_FOUND", fmt.Sprintf(`Attached device "%s" was not found. Booted devices: %s`, deviceID, formatAttachedDeviceList(allBooted)), nil)
		}
	} else {
		if len(booted) == 0 {
			return nil, NewApiError(409, "NO_BOOTED_DEVICES", "No booted iOS simulators or Android emulators found to attach.", nil)
		}
		if len(booted) > 1 {
			return nil, NewApiError(400, "AMBIGUOUS_ATTACH_DEVICE", fmt.Sprintf("Multiple booted devices found. Specify --platform ios|android or a deviceId. Booted devices: %s", formatAttachedDeviceList(booted)), nil)
		}
		selected := booted[0]
		chosen = &selected
	}
	platform := chosen.Platform
	if requestedPlatform != "" && platform != requestedPlatform {
		return nil, NewApiError(400, "DEVICE_NOT_FOUND", fmt.Sprintf(`Attached device "%s" is %s, not %s. Booted devices: %s`, chosen.DeviceID, platform, requestedPlatform, formatAttachedDeviceList(booted)), nil)
	}
	now := nowMillis()
	id := "sess_" + randomHex(6)
	name := providedName
	if name == "" {
		name = platform + "-" + id[len(id)-6:]
	}
	deviceName := chosen.Name
	if deviceName == "" {
		deviceName = chosen.DeviceID
	}
	runtimeName := chosen.Runtime
	if runtimeName == "" {
		if platform == "ios" {
			runtimeName = "iOS"
		} else {
			runtimeName = "Android"
		}
	}
	width, height := chosen.Width, chosen.Height
	if width <= 0 || height <= 0 {
		resolution := chosen.Resolution
		if resolution == "" {
			if platform == "ios" {
				resolution = ResolutionForIos(deviceName)
			} else {
				resolution = ResolutionForAndroid(deviceName)
			}
		}
		width, height = parseResolutionDim(resolution, platform)
	}
	state := sessionState{
		id:                  id,
		name:                name,
		platform:            platform,
		templateID:          chosen.DeviceID,
		templateName:        deviceName,
		runtime:             runtimeName,
		deviceID:            chosen.DeviceID,
		status:              "running",
		createdBy:           createdBy,
		createdAtMs:         now,
		startedAtMs:         now,
		lastActivityAtMs:    now,
		idleTimeoutSec:      idleTimeoutSec,
		recordingResolution: recordingResolution,
		recordingFps:        recordingFps,
		autoDismissAlerts:   autoDismissAlerts,
		autoScreenshots:     autoScreenshots,
		networkProxy:        networkProxy,
		agent:               agent,
		gitCommit:           gitCommit,
		gitBranch:           gitBranch,
		url:                 urlValue,
		screenWidth:         width,
		screenHeight:        height,
		attached:            true,
		owned:               false,
	}
	if platform == "ios" {
		state.udid = chosen.DeviceID
	} else {
		state.serial = chosen.DeviceID
	}

	s.mu.Lock()
	activeCount := 0
	for _, record := range s.records {
		if record.state.status != "stopped" {
			activeCount++
		}
	}
	if activeCount >= s.config.MaxSessions {
		maxSessions := s.config.MaxSessions
		s.mu.Unlock()
		return nil, NewApiError(409, "MAX_SESSIONS_REACHED", fmt.Sprintf("Maximum active sessions reached (%d). Stop a session or raise MOTE_MAX_SESSIONS.", maxSessions), nil)
	}
	record := &sessionRecord{state: state, events: []ActivityEntry{}, screenshots: []Screenshot{}}
	s.records[id] = record
	createdEntry := createEntry(id, now, RecordActivityDraft{
		Kind:    "session",
		Command: "session.created",
		Detail:  fmt.Sprintf("Attached %s device %s (%s)", platform, deviceName, chosen.DeviceID),
		Status:  "ok",
		Actor:   "system",
	})
	startedEntry := createEntry(id, now, RecordActivityDraft{
		Kind:    "session",
		Command: "session.started",
		Detail:  fmt.Sprintf("Session %s is attached to %s (%s)", name, deviceName, chosen.DeviceID),
		Status:  "ok",
		Actor:   "system",
	})
	s.appendEntriesLocked(id, createdEntry, startedEntry)
	public := s.toPublicSessionLocked(record)
	s.mu.Unlock()
	s.publish(HostEvent{Type: "activity", Entry: &createdEntry})
	s.publish(HostEvent{Type: "activity", Entry: &startedEntry})

	if recordRequested {
		s.startRecordingForSession(id, false)
	}
	udid := ""
	serial := ""
	if platform == "ios" {
		udid = chosen.DeviceID
	} else {
		serial = chosen.DeviceID
	}
	if appState, stateErr := s.driver.InspectAppState(InspectAppStateParams{
		Platform: platform,
		DeviceID: chosen.DeviceID,
		UDID:     udid,
		Serial:   serial,
	}); stateErr == nil {
		if appState.HasForegroundApp || appState.HasInstalledApps || len(appState.AppCatalog) > 0 {
			s.mu.Lock()
			if rec := s.records[id]; rec != nil {
				if appState.HasForegroundApp {
					rec.state.foregroundApp = appState.ForegroundApp
					rec.state.hasForegroundApp = true
				}
				if appState.HasInstalledApps {
					rec.state.installedUserApps = append([]string{}, appState.InstalledUserApps...)
					rec.state.hasInstalledUserApps = true
				}
				if len(appState.AppCatalog) > 0 {
					rec.state.appCatalog = append([]ParsedIosAppEntry{}, appState.AppCatalog...)
				}
			}
			s.mu.Unlock()
		}
	}
	s.mu.Lock()
	if rec := s.records[id]; rec != nil {
		public = s.toPublicSessionLocked(rec)
	}
	s.mu.Unlock()
	if networkProxy {
		s.startNetworkProxyForSession(id)
		s.mu.Lock()
		if rec := s.records[id]; rec != nil {
			public = s.toPublicSessionLocked(rec)
		}
		s.mu.Unlock()
	}
	s.publish(HostEvent{Type: "session.updated", Session: &public})
	s.publish(HostEvent{Type: "devices.changed"})
	s.driver.StartDriverWarmup(platform, udid, serial)
	return &public, nil
}
