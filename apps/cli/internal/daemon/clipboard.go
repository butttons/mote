package daemon

import (
	"errors"
	"fmt"
	"strings"
)

type ClipboardParams struct {
	Platform string
	DeviceID string
	UDID     string
	Serial   string
	Text     string
}

type inputCommandRunner interface {
	RunWithInput(command string, args []string, input []byte, options CommandOptions) (CommandOutput, error)
}

func (d *DeviceDriver) runWithInput(command string, args []string, input []byte, timeoutMs int) (CommandOutput, *DeviceError) {
	if r, ok := d.runner.(inputCommandRunner); ok {
		out, err := r.RunWithInput(command, args, input, CommandOptions{TimeoutMs: timeoutMs, Env: utf8LocaleEnv()})
		if err != nil {
			var cmdErr *CommandError
			stderr := ""
			msg := err.Error()
			if errors.As(err, &cmdErr) && cmdErr != nil {
				stderr = cmdErr.Stderr
				msg = cmdErr.Message
			}
			return out, deviceErrorCode(msg, "COMMAND_FAILED", stderr)
		}
		return out, nil
	}
	out, err := d.run(command, args, timeoutMs, false)
	return out, err
}

func (d *DeviceDriver) GetClipboard(params ClipboardParams) (string, *DeviceError) {
	if params.Platform == "ios" {
		udid := params.UDID
		if udid == "" {
			udid = params.DeviceID
		}
		out, err := d.runner.Run("xcrun", []string{"simctl", "pbpaste", udid}, CommandOptions{TimeoutMs: 10000, Env: utf8LocaleEnv()})
		if err != nil {
			var cmdErr *CommandError
			stderr := ""
			if errors.As(err, &cmdErr) && cmdErr != nil {
				stderr = cmdErr.Stderr
			}
			return "", deviceErrorCode(fmt.Sprintf("Failed to read clipboard on iOS simulator: %s", err.Error()), "CLIPBOARD_FAILED", stderr)
		}
		return out.StdoutText, nil
	}
	if params.Platform == "android" {
		adbBin, err := d.findAndroidBinary("adb")
		if err != nil {
			return "", deviceErrorCode(fmt.Sprintf("Failed to read clipboard on Android emulator: %s", err.Message), "CLIPBOARD_FAILED", "")
		}
		serial := params.Serial
		if serial == "" {
			serial = params.DeviceID
		}
		out, runErr := d.run(adbBin, []string{"-s", serial, "shell", "cmd", "clipboard", "get"}, 10000, false)
		if runErr != nil {
			return "", deviceErrorCode(fmt.Sprintf("Failed to read clipboard on Android emulator: %s", runErr.Message), "CLIPBOARD_FAILED", runErr.Stderr)
		}
		if strings.Contains(strings.ToLower(out.StdoutText+out.StderrText), "no shell command implementation") {
			return "", deviceErrorCode("Clipboard is not supported via `adb shell cmd clipboard` on this Android API level.", "CLIPBOARD_UNSUPPORTED", strings.TrimSpace(out.StdoutText))
		}
		return strings.TrimSuffix(strings.TrimSuffix(out.StdoutText, "\n"), "\r"), nil
	}
	return "", deviceErrorCode(fmt.Sprintf("Clipboard is not supported on platform %q.", params.Platform), "CLIPBOARD_FAILED", "")
}

func (d *DeviceDriver) SetClipboard(params ClipboardParams) *DeviceError {
	if params.Platform == "ios" {
		udid := params.UDID
		if udid == "" {
			udid = params.DeviceID
		}
		if _, err := d.runWithInput("xcrun", []string{"simctl", "pbcopy", udid}, []byte(params.Text), 10000); err != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to set clipboard on iOS simulator: %s", err.Message), "CLIPBOARD_FAILED", err.Stderr)
		}
		return nil
	}
	if params.Platform == "android" {
		adbBin, err := d.findAndroidBinary("adb")
		if err != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to set clipboard on Android emulator: %s", err.Message), "CLIPBOARD_FAILED", "")
		}
		serial := params.Serial
		if serial == "" {
			serial = params.DeviceID
		}
		out, runErr := d.run(adbBin, []string{"-s", serial, "shell", "cmd", "clipboard", "set", quoteAndroidShellArg(params.Text)}, 10000, false)
		if runErr != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to set clipboard on Android emulator: %s", runErr.Message), "CLIPBOARD_FAILED", runErr.Stderr)
		}
		if strings.Contains(strings.ToLower(out.StdoutText+out.StderrText), "no shell command implementation") {
			return deviceErrorCode("Clipboard is not supported via `adb shell cmd clipboard` on this Android API level.", "CLIPBOARD_UNSUPPORTED", strings.TrimSpace(out.StdoutText))
		}
		return nil
	}
	return deviceErrorCode(fmt.Sprintf("Clipboard is not supported on platform %q.", params.Platform), "CLIPBOARD_FAILED", "")
}

func (s *SessionManager) GetClipboard(id string, actor ...string) (map[string]any, *ApiError) {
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
	text, driverErr := s.driver.GetClipboard(ClipboardParams{
		Platform: state.platform,
		DeviceID: state.deviceID,
		UDID:     state.udid,
		Serial:   state.serial,
	})
	if driverErr != nil {
		return nil, NewApiError(502, "CLIPBOARD_FAILED", driverErr.Message, map[string]any{"platform": state.platform})
	}
	return map[string]any{
		"ok":        true,
		"sessionId": id,
		"text":      text,
	}, nil
}

func (s *SessionManager) SetClipboard(id, text string, actor ...string) (map[string]any, *ApiError) {
	actorName := "agent"
	if len(actor) > 0 && actor[0] != "" {
		actorName = actor[0]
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
	driverErr := s.driver.SetClipboard(ClipboardParams{
		Platform: state.platform,
		DeviceID: state.deviceID,
		UDID:     state.udid,
		Serial:   state.serial,
		Text:     text,
	})
	durationMs := nowMillis() - startedAt
	status := "ok"
	errText := ""
	if driverErr != nil {
		status = "failed"
		errText = driverErr.Message
	}
	_, _ = s.RecordActivity(id, RecordActivityDraft{
		Kind:       "clipboard",
		Command:    "clipboard",
		Args:       fmt.Sprintf("%d chars", len(text)),
		Detail:     fmt.Sprintf("clipboard set (%d chars)", len(text)),
		Status:     status,
		DurationMs: int64Pointer(durationMs),
		Error:      errText,
		Actor:      actorName,
	})
	if driverErr != nil {
		return nil, NewApiError(502, "CLIPBOARD_FAILED", driverErr.Message, map[string]any{"platform": state.platform})
	}
	return map[string]any{
		"ok":        true,
		"sessionId": id,
	}, nil
}
