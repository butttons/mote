package daemon

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var prefsFileNameRegex = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// PrefEntry represents a single app preference key-value pair.
type PrefEntry struct {
	Key   string `json:"key"`
	Type  string `json:"type"`
	Value any    `json:"value"`
}

// AppPrefsParams is the driver-level request for app preference operations.
type AppPrefsParams struct {
	Platform string
	DeviceID string
	UDID     string
	Serial   string
	App      string
	File     string
	Key      string
}

func isValidPrefsFileName(name string) bool {
	return prefsFileNameRegex.MatchString(name)
}

func inferPrefType(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if lower == "true" || lower == "false" {
		return "bool"
	}
	if _, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return "int"
	}
	if _, err := strconv.ParseFloat(raw, 64); err == nil {
		return "float"
	}
	return "string"
}

func parseAndroidSharedPrefsXML(data []byte) ([]PrefEntry, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	entries := []PrefEntry{}
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		var name, valAttr string
		for _, attr := range se.Attr {
			switch attr.Name.Local {
			case "name":
				name = attr.Value
			case "value":
				valAttr = attr.Value
			}
		}
		if name == "" {
			continue
		}
		switch se.Name.Local {
		case "string":
			var text string
			if err := dec.DecodeElement(&text, &se); err != nil {
				return nil, err
			}
			entries = append(entries, PrefEntry{Key: name, Type: "string", Value: text})
		case "int", "long":
			v, _ := strconv.ParseInt(valAttr, 10, 64)
			entries = append(entries, PrefEntry{Key: name, Type: "int", Value: v})
		case "float":
			v, _ := strconv.ParseFloat(valAttr, 64)
			entries = append(entries, PrefEntry{Key: name, Type: "float", Value: v})
		case "boolean":
			entries = append(entries, PrefEntry{Key: name, Type: "bool", Value: valAttr == "true"})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Key < entries[j].Key
	})
	return entries, nil
}

func encodeAndroidSharedPrefsXML(entries []PrefEntry) []byte {
	var buf bytes.Buffer
	buf.WriteString("<?xml version='1.0' encoding='utf-8' standalone='yes' ?>\n<map>\n")
	for _, e := range entries {
		switch e.Type {
		case "int":
			buf.WriteString(fmt.Sprintf("    <int name=%q value=%q />\n", e.Key, fmt.Sprintf("%v", e.Value)))
		case "float":
			buf.WriteString(fmt.Sprintf("    <float name=%q value=%q />\n", e.Key, fmt.Sprintf("%v", e.Value)))
		case "bool":
			buf.WriteString(fmt.Sprintf("    <boolean name=%q value=%q />\n", e.Key, fmt.Sprintf("%v", e.Value)))
		default:
			var esc bytes.Buffer
			_ = xml.EscapeText(&esc, []byte(fmt.Sprintf("%v", e.Value)))
			buf.WriteString(fmt.Sprintf("    <string name=%q>%s</string>\n", e.Key, esc.String()))
		}
	}
	buf.WriteString("</map>\n")
	return buf.Bytes()
}

func mutatePrefEntries(entries []PrefEntry, key, value, prefType string, deleteKey bool) ([]PrefEntry, error) {
	out := make([]PrefEntry, 0, len(entries)+1)
	for _, e := range entries {
		if e.Key == key {
			continue
		}
		out = append(out, e)
	}
	if !deleteKey {
		var typedVal any
		switch prefType {
		case "string":
			typedVal = value
		case "int":
			v, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid int value %q", value)
			}
			typedVal = v
		case "float":
			v, err := strconv.ParseFloat(value, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid float value %q", value)
			}
			typedVal = v
		case "bool":
			lower := strings.ToLower(strings.TrimSpace(value))
			if lower != "true" && lower != "false" {
				return nil, fmt.Errorf("invalid bool value %q", value)
			}
			typedVal = lower == "true"
		default:
			return nil, fmt.Errorf("unsupported preference type %q", prefType)
		}
		out = append(out, PrefEntry{Key: key, Type: prefType, Value: typedVal})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Key < out[j].Key
	})
	return out, nil
}

func valueType(v any) string {
	switch v.(type) {
	case bool:
		return "bool"
	case float64:
		f := v.(float64)
		if f == float64(int64(f)) {
			return "int"
		}
		return "float"
	case string:
		return "string"
	default:
		return "string"
	}
}

func (d *DeviceDriver) GetAppPrefs(params AppPrefsParams) ([]PrefEntry, *DeviceError) {
	udid, serial := params.UDID, params.Serial
	if udid == "" {
		udid = params.DeviceID
	}
	if serial == "" {
		serial = params.DeviceID
	}
	domain := strings.TrimSpace(params.File)
	if domain != "" && !isValidPrefsFileName(domain) {
		return nil, deviceErrorCode("Invalid prefs file name.", "INVALID_PATH", "")
	}
	if params.Platform == "ios" {
		if domain == "" {
			domain = params.App
		}
		exportOut, err := d.run("xcrun", []string{"simctl", "spawn", udid, "defaults", "export", domain, "-"}, 10000, false)
		if err != nil {
			return nil, deviceErrorCode(fmt.Sprintf("Preferences not found for %q: %s", domain, err.Message), "PREFS_NOT_FOUND", err.Stderr)
		}
		inputRunner, ok := d.runner.(interface {
			RunWithInput(string, []string, []byte, CommandOptions) (CommandOutput, error)
		})
		if !ok {
			return nil, deviceErrorCode("Command runner does not support stdin conversion for iOS preferences.", "PREFS_READ_FAILED", "")
		}
		out, plutilErr := inputRunner.RunWithInput("plutil", []string{"-convert", "json", "-o", "-", "-"}, exportOut.Stdout, CommandOptions{TimeoutMs: 10000})
		if plutilErr != nil {
			stderr := ""
			if cmdErr, ok := plutilErr.(*CommandError); ok {
				stderr = cmdErr.Stderr
			}
			return nil, deviceErrorCode(fmt.Sprintf("Failed to convert preferences for %q to JSON: %s", domain, plutilErr.Error()), "PREFS_READ_FAILED", stderr)
		}
		raw := map[string]any{}
		if jsonErr := json.Unmarshal(out.Stdout, &raw); jsonErr != nil {
			return nil, deviceErrorCode(fmt.Sprintf("Failed to parse preferences JSON: %v", jsonErr), "PREFS_READ_FAILED", "")
		}
		entries := make([]PrefEntry, 0, len(raw))
		for k, v := range raw {
			if params.Key != "" && k != params.Key {
				continue
			}
			entries = append(entries, PrefEntry{Key: k, Type: valueType(v), Value: v})
		}
		sort.Slice(entries, func(i, j int) bool {
			return entries[i].Key < entries[j].Key
		})
		if params.Key != "" && len(entries) == 0 {
			return nil, deviceErrorCode(fmt.Sprintf("Preference key %q not found.", params.Key), "PREFS_NOT_FOUND", "")
		}
		return entries, nil
	}
	// Android
	if _, rootErr := d.resolveAppDataRoot(params.Platform, udid, serial, params.App); rootErr != nil {
		return nil, rootErr
	}
	adbBin, findErr := d.findAndroidBinary("adb")
	if findErr != nil {
		return nil, deviceErrorCode(findErr.Message, "ANDROID_NOT_DEBUGGABLE", "")
	}
	if domain == "" {
		domain = params.App + "_preferences"
	}
	relFile := "shared_prefs/" + domain + ".xml"
	res, runErr := d.run(adbBin, []string{"-s", serial, "exec-out", "run-as", params.App, "cat", relFile}, 10000, false)
	if runErr != nil {
		return nil, deviceErrorCode(fmt.Sprintf("Preferences file %q not found: %s", relFile, runErr.Message), "PREFS_NOT_FOUND", runErr.Stderr)
	}
	entries, parseErr := parseAndroidSharedPrefsXML(res.Stdout)
	if parseErr != nil {
		return nil, deviceErrorCode(fmt.Sprintf("Failed to parse Android SharedPreferences XML: %v", parseErr), "PREFS_READ_FAILED", "")
	}
	if params.Key != "" {
		for _, e := range entries {
			if e.Key == params.Key {
				return []PrefEntry{e}, nil
			}
		}
		return nil, deviceErrorCode(fmt.Sprintf("Preference key %q not found.", params.Key), "PREFS_NOT_FOUND", "")
	}
	return entries, nil
}

func (d *DeviceDriver) SetAppPref(params AppPrefsParams, key, value, prefType string) *DeviceError {
	if strings.TrimSpace(key) == "" {
		return deviceErrorCode("Preference key is required.", "INVALID_REQUEST", "")
	}
	if prefType == "" {
		prefType = inferPrefType(value)
	}
	var iosFlag string
	switch prefType {
	case "string":
		iosFlag = "-string"
	case "int":
		iosFlag = "-int"
	case "bool":
		iosFlag = "-bool"
	case "float":
		iosFlag = "-float"
	default:
		return deviceErrorCode(fmt.Sprintf("Unsupported preference type %q.", prefType), "PREFS_UNSUPPORTED_TYPE", "")
	}
	udid, serial := params.UDID, params.Serial
	if udid == "" {
		udid = params.DeviceID
	}
	if serial == "" {
		serial = params.DeviceID
	}
	domain := strings.TrimSpace(params.File)
	if domain != "" && !isValidPrefsFileName(domain) {
		return deviceErrorCode("Invalid prefs file name.", "INVALID_PATH", "")
	}
	if params.Platform == "ios" {
		if domain == "" {
			domain = params.App
		}
		_, err := d.run("xcrun", []string{"simctl", "spawn", udid, "defaults", "write", domain, key, iosFlag, value}, 10000, false)
		if err != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to write preference %q: %s", key, err.Message), "PREFS_WRITE_FAILED", err.Stderr)
		}
		return nil
	}
	// Android
	if _, rootErr := d.resolveAppDataRoot(params.Platform, udid, serial, params.App); rootErr != nil {
		return rootErr
	}
	adbBin, findErr := d.findAndroidBinary("adb")
	if findErr != nil {
		return deviceErrorCode(findErr.Message, "ANDROID_NOT_DEBUGGABLE", "")
	}
	if domain == "" {
		domain = params.App + "_preferences"
	}
	relFile := "shared_prefs/" + domain + ".xml"
	var entries []PrefEntry
	if res, runErr := d.run(adbBin, []string{"-s", serial, "exec-out", "run-as", params.App, "cat", relFile}, 10000, true); runErr == nil && len(res.Stdout) > 0 {
		entries, _ = parseAndroidSharedPrefsXML(res.Stdout)
	}
	updated, mutErr := mutatePrefEntries(entries, key, value, prefType, false)
	if mutErr != nil {
		return deviceErrorCode(mutErr.Error(), "PREFS_UNSUPPORTED_TYPE", "")
	}
	xmlBytes := encodeAndroidSharedPrefsXML(updated)
	inputRunner, ok := d.runner.(interface {
		RunWithInput(string, []string, []byte, CommandOptions) (CommandOutput, error)
	})
	if !ok {
		return deviceErrorCode("Command runner does not support stdin writes for Android SharedPreferences.", "PREFS_WRITE_FAILED", "")
	}
	_, runErr := inputRunner.RunWithInput(adbBin, []string{
		"-s", serial, "shell", "run-as", params.App, "sh", "-c", `mkdir -p shared_prefs && cat > "$1"`, "sh", relFile,
	}, xmlBytes, CommandOptions{TimeoutMs: 15000})
	if runErr != nil {
		stderr := ""
		if cmdErr, ok := runErr.(*CommandError); ok {
			stderr = cmdErr.Stderr
		}
		return deviceErrorCode(fmt.Sprintf("Failed to write Android SharedPreferences: %s", runErr.Error()), "PREFS_WRITE_FAILED", stderr)
	}
	return nil
}

func (d *DeviceDriver) DeleteAppPref(params AppPrefsParams, key string) *DeviceError {
	if strings.TrimSpace(key) == "" {
		return deviceErrorCode("Preference key is required.", "INVALID_REQUEST", "")
	}
	udid, serial := params.UDID, params.Serial
	if udid == "" {
		udid = params.DeviceID
	}
	if serial == "" {
		serial = params.DeviceID
	}
	domain := strings.TrimSpace(params.File)
	if domain != "" && !isValidPrefsFileName(domain) {
		return deviceErrorCode("Invalid prefs file name.", "INVALID_PATH", "")
	}
	if params.Platform == "ios" {
		if domain == "" {
			domain = params.App
		}
		_, err := d.run("xcrun", []string{"simctl", "spawn", udid, "defaults", "delete", domain, key}, 10000, false)
		if err != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to delete preference %q: %s", key, err.Message), "PREFS_DELETE_FAILED", err.Stderr)
		}
		return nil
	}
	// Android
	if _, rootErr := d.resolveAppDataRoot(params.Platform, udid, serial, params.App); rootErr != nil {
		return rootErr
	}
	adbBin, findErr := d.findAndroidBinary("adb")
	if findErr != nil {
		return deviceErrorCode(findErr.Message, "ANDROID_NOT_DEBUGGABLE", "")
	}
	if domain == "" {
		domain = params.App + "_preferences"
	}
	relFile := "shared_prefs/" + domain + ".xml"
	res, runErr := d.run(adbBin, []string{"-s", serial, "exec-out", "run-as", params.App, "cat", relFile}, 10000, false)
	if runErr != nil {
		return deviceErrorCode(fmt.Sprintf("Preferences file %q not found: %s", relFile, runErr.Message), "PREFS_NOT_FOUND", runErr.Stderr)
	}
	entries, parseErr := parseAndroidSharedPrefsXML(res.Stdout)
	if parseErr != nil {
		return deviceErrorCode(fmt.Sprintf("Failed to parse Android SharedPreferences XML: %v", parseErr), "PREFS_DELETE_FAILED", "")
	}
	updated, _ := mutatePrefEntries(entries, key, "", "", true)
	xmlBytes := encodeAndroidSharedPrefsXML(updated)
	inputRunner, ok := d.runner.(interface {
		RunWithInput(string, []string, []byte, CommandOptions) (CommandOutput, error)
	})
	if !ok {
		return deviceErrorCode("Command runner does not support stdin writes for Android SharedPreferences.", "PREFS_DELETE_FAILED", "")
	}
	_, inputErr := inputRunner.RunWithInput(adbBin, []string{
		"-s", serial, "shell", "run-as", params.App, "sh", "-c", `cat > "$1"`, "sh", relFile,
	}, xmlBytes, CommandOptions{TimeoutMs: 15000})
	if inputErr != nil {
		stderr := ""
		if cmdErr, ok := inputErr.(*CommandError); ok {
			stderr = cmdErr.Stderr
		}
		return deviceErrorCode(fmt.Sprintf("Failed to update Android SharedPreferences: %s", inputErr.Error()), "PREFS_DELETE_FAILED", stderr)
	}
	return nil
}

func (s *SessionManager) GetAppPrefs(id, app, key, file string) (map[string]any, *ApiError) {
	state, apiErr := s.resolveRunningSession(id)
	if apiErr != nil {
		return nil, apiErr
	}
	entries, driverErr := s.driver.GetAppPrefs(AppPrefsParams{
		Platform: state.platform,
		DeviceID: state.deviceID,
		UDID:     state.udid,
		Serial:   state.serial,
		App:      app,
		File:     file,
		Key:      key,
	})
	if driverErr != nil {
		return nil, deviceErrToAPI(driverErr)
	}
	return map[string]any{
		"ok":        true,
		"sessionId": id,
		"app":       strings.TrimSpace(app),
		"entries":   entries,
	}, nil
}

func (s *SessionManager) SetAppPref(id, app, key, value, prefType, file string, actor ...string) (map[string]any, *ApiError) {
	actorName := "agent"
	if len(actor) > 0 && actor[0] != "" {
		actorName = actor[0]
	}
	state, apiErr := s.resolveRunningSession(id)
	if apiErr != nil {
		return nil, apiErr
	}
	if prefType == "" {
		prefType = inferPrefType(value)
	}
	startedAt := nowMillis()
	driverErr := s.driver.SetAppPref(AppPrefsParams{
		Platform: state.platform,
		DeviceID: state.deviceID,
		UDID:     state.udid,
		Serial:   state.serial,
		App:      app,
		File:     file,
	}, key, value, prefType)
	durationMs := nowMillis() - startedAt
	status := "ok"
	errText := ""
	if driverErr != nil {
		status = "failed"
		errText = driverErr.Message
	}
	_, _ = s.RecordActivity(id, RecordActivityDraft{
		Kind:       "device",
		Command:    "prefs.set",
		Args:       key,
		Detail:     fmt.Sprintf("prefs set %s (%s)", key, app),
		Status:     status,
		DurationMs: int64Pointer(durationMs),
		Error:      errText,
		Actor:      actorName,
	})
	if driverErr != nil {
		return nil, deviceErrToAPI(driverErr)
	}
	return map[string]any{
		"ok":        true,
		"sessionId": id,
		"app":       strings.TrimSpace(app),
		"key":       key,
		"type":      prefType,
	}, nil
}

func (s *SessionManager) DeleteAppPref(id, app, key, file string, actor ...string) (map[string]any, *ApiError) {
	actorName := "agent"
	if len(actor) > 0 && actor[0] != "" {
		actorName = actor[0]
	}
	state, apiErr := s.resolveRunningSession(id)
	if apiErr != nil {
		return nil, apiErr
	}
	startedAt := nowMillis()
	driverErr := s.driver.DeleteAppPref(AppPrefsParams{
		Platform: state.platform,
		DeviceID: state.deviceID,
		UDID:     state.udid,
		Serial:   state.serial,
		App:      app,
		File:     file,
	}, key)
	durationMs := nowMillis() - startedAt
	status := "ok"
	errText := ""
	if driverErr != nil {
		status = "failed"
		errText = driverErr.Message
	}
	_, _ = s.RecordActivity(id, RecordActivityDraft{
		Kind:       "device",
		Command:    "prefs.delete",
		Args:       key,
		Detail:     fmt.Sprintf("prefs delete %s (%s)", key, app),
		Status:     status,
		DurationMs: int64Pointer(durationMs),
		Error:      errText,
		Actor:      actorName,
	})
	if driverErr != nil {
		return nil, deviceErrToAPI(driverErr)
	}
	return map[string]any{
		"ok":        true,
		"sessionId": id,
		"app":       strings.TrimSpace(app),
		"key":       key,
	}, nil
}
