package daemon

import (
	"fmt"
	"strings"
)

type BiometricParams struct {
	Platform string
	DeviceID string
	UDID     string
	Serial   string
	Action   string
}

func (d *DeviceDriver) Biometric(params BiometricParams) *DeviceError {
	action := strings.ToLower(strings.TrimSpace(params.Action))
	if action != "match" && action != "fail" {
		return deviceErrorCode(`Biometric action must be "match" or "fail".`, "INVALID_REQUEST", "")
	}
	if params.Platform == "ios" {
		udid := params.UDID
		if udid == "" {
			udid = params.DeviceID
		}
		signal := "com.apple.BiometricKit_Sim.fingerTouch.match"
		if action == "fail" {
			signal = "com.apple.BiometricKit_Sim.fingerTouch.nomatch"
		}
		if _, err := d.run("xcrun", []string{
			"simctl", "spawn", udid, "notifyutil", "-p", signal,
		}, 10000, false); err != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to simulate biometric %s on iOS simulator: %s", action, err.Message), "BIOMETRIC_FAILED", err.Stderr)
		}
		return nil
	}
	if params.Platform == "android" {
		adbBin, err := d.findAndroidBinary("adb")
		if err != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to simulate biometric %s on Android emulator: %s", action, err.Message), "BIOMETRIC_FAILED", "")
		}
		serial := params.Serial
		if serial == "" {
			serial = params.DeviceID
		}
		finger := "1"
		if action == "fail" {
			finger = "2"
		}
		if _, runErr := d.run(adbBin, []string{
			"-s", serial, "emu", "finger", "touch", finger,
		}, 10000, false); runErr != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to simulate biometric %s on Android emulator: %s", action, runErr.Message), "BIOMETRIC_FAILED", runErr.Stderr)
		}
		return nil
	}
	return deviceErrorCode(fmt.Sprintf("Biometric simulation is not supported on platform %q.", params.Platform), "BIOMETRIC_FAILED", "")
}

func (s *SessionManager) Biometric(id, action string, actor ...string) (map[string]any, *ApiError) {
	actorName := "agent"
	if len(actor) > 0 && actor[0] != "" {
		actorName = actor[0]
	}
	action = strings.ToLower(strings.TrimSpace(action))
	if action != "match" && action != "fail" {
		return nil, NewApiError(400, "INVALID_REQUEST", `"action" must be "match" or "fail".`, nil)
	}
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	if record.state.status != "running" && record.state.status != "idle" {
		status := record.state.status
		s.mu.Unlock()
		return nil, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", id, status), nil)
	}
	state := record.state
	s.mu.Unlock()
	startedAt := nowMillis()
	driverErr := s.driver.Biometric(BiometricParams{
		Platform: state.platform,
		DeviceID: state.deviceID,
		UDID:     state.udid,
		Serial:   state.serial,
		Action:   action,
	})
	durationMs := nowMillis() - startedAt
	if driverErr != nil {
		_, _ = s.RecordActivity(id, RecordActivityDraft{
			Kind:       "device",
			Command:    "biometric",
			Args:       action,
			Detail:     "biometric " + action,
			Status:     "failed",
			DurationMs: int64Pointer(durationMs),
			Error:      driverErr.Message,
			Actor:      actorName,
		})
		return nil, NewApiError(502, "BIOMETRIC_FAILED", driverErr.Message, map[string]any{"action": action, "platform": state.platform})
	}
	_, _ = s.RecordActivity(id, RecordActivityDraft{
		Kind:       "device",
		Command:    "biometric",
		Args:       action,
		Detail:     "biometric " + action,
		Status:     "ok",
		DurationMs: int64Pointer(durationMs),
		Actor:      actorName,
	})
	return map[string]any{
		"ok":        true,
		"sessionId": id,
		"action":    action,
		"platform":  state.platform,
	}, nil
}
