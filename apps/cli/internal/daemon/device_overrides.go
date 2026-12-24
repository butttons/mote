package daemon

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

type DeviceOverrides struct {
	Appearance         string
	TextSize           string
	LargerA11ySizes    string
	IncreaseContrast   string
	ReduceMotion       string
	ReduceTransparency string
	ShowBorders        string
	ColorFilter        string
	VoiceOver          string
	LiquidGlass        string
	Orientation        string
	Location           string
	Posture            string
	HingeAngle         string
}

func (o DeviceOverrides) empty() bool {
	return strings.TrimSpace(o.Appearance) == "" &&
		strings.TrimSpace(o.TextSize) == "" &&
		strings.TrimSpace(o.LargerA11ySizes) == "" &&
		strings.TrimSpace(o.IncreaseContrast) == "" &&
		strings.TrimSpace(o.ReduceMotion) == "" &&
		strings.TrimSpace(o.ReduceTransparency) == "" &&
		strings.TrimSpace(o.ShowBorders) == "" &&
		strings.TrimSpace(o.ColorFilter) == "" &&
		strings.TrimSpace(o.VoiceOver) == "" &&
		strings.TrimSpace(o.LiquidGlass) == "" &&
		strings.TrimSpace(o.Orientation) == "" &&
		strings.TrimSpace(o.Location) == "" &&
		strings.TrimSpace(o.Posture) == "" &&
		strings.TrimSpace(o.HingeAngle) == ""
}

type DeviceOverridesParams struct {
	SessionID  string
	Platform   string
	DeviceID   string
	DeviceName string
	UDID       string
	Serial     string
	DeviceOverrides
}

func parseOnOff(name, raw string) (bool, *DeviceError) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "on":
		return true, nil
	case "off":
		return false, nil
	default:
		return false, deviceErrorCode(fmt.Sprintf("%s must be \"on\" or \"off\".", name), "INVALID_REQUEST", "")
	}
}

var iosTextSizeNames = map[string]string{
	"xs":      "extra-small",
	"s":       "small",
	"m":       "medium",
	"l":       "large",
	"xl":      "extra-large",
	"xxl":     "extra-extra-large",
	"xxxl":    "extra-extra-extra-large",
	"ax-m":    "accessibility-medium",
	"ax-l":    "accessibility-large",
	"ax-xl":   "accessibility-extra-large",
	"ax-xxl":  "accessibility-extra-extra-large",
	"ax-xxxl": "accessibility-extra-extra-extra-large",
}

var androidTextSizeScales = map[string]string{
	"xs":      "0.8",
	"s":       "0.9",
	"m":       "1.0",
	"l":       "1.1",
	"xl":      "1.25",
	"xxl":     "1.4",
	"xxxl":    "1.6",
	"ax-m":    "1.5",
	"ax-l":    "1.7",
	"ax-xl":   "1.85",
	"ax-xxl":  "2.0",
	"ax-xxxl": "2.2",
}

var iosTextSizeFullNames = map[string]bool{
	"extra-small":                           true,
	"small":                                 true,
	"medium":                                true,
	"large":                                 true,
	"extra-large":                           true,
	"extra-extra-large":                     true,
	"extra-extra-extra-large":               true,
	"accessibility-medium":                  true,
	"accessibility-large":                   true,
	"accessibility-extra-large":             true,
	"accessibility-extra-extra-large":       true,
	"accessibility-extra-extra-extra-large": true,
}

var validColorFilters = map[string]bool{
	"off":          true,
	"grayscale":    true,
	"deuteranopia": true,
	"protanopia":   true,
	"tritanopia":   true,
}

func parseColorFilter(raw string) (string, *DeviceError) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "none" || v == "disabled" {
		v = "off"
	}
	if !validColorFilters[v] {
		return "", deviceErrorCode(`colorFilter must be one of off, grayscale, deuteranopia, protanopia, or tritanopia.`, "INVALID_REQUEST", "")
	}
	return v, nil
}

func parseLiquidGlassOpacity(raw string) (string, *DeviceError) {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1 {
		return "", deviceErrorCode(`liquidGlass must be a number between 0 and 1.`, "INVALID_REQUEST", "")
	}
	return strconv.FormatFloat(v, 'f', -1, 64), nil
}

func resolveIosTextSize(raw string) (string, *DeviceError) {
	value := kebabCase(strings.TrimSpace(raw))
	if name, ok := iosTextSizeNames[value]; ok {
		return name, nil
	}
	if iosTextSizeFullNames[value] {
		return value, nil
	}
	f, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
		return "", deviceErrorCode(`textSize must be one of xs, s, m, l, xl, xxl, xxxl, or a positive number.`, "INVALID_REQUEST", "")
	}
	return value, nil
}

func resolveAndroidTextSize(raw string) (string, *DeviceError) {
	value := strings.ToLower(strings.TrimSpace(raw))
	if scale, ok := androidTextSizeScales[value]; ok {
		return scale, nil
	}
	f, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
		return "", deviceErrorCode(`textSize must be one of xs, s, m, l, xl, xxl, xxxl, or a positive number.`, "INVALID_REQUEST", "")
	}
	return strconv.FormatFloat(f, 'f', -1, 64), nil
}

func parseLocationOverride(raw string) (bool, string, *DeviceError) {
	value := strings.TrimSpace(raw)
	if strings.EqualFold(value, "clear") {
		return true, "", nil
	}
	parts := strings.Split(value, ",")
	if len(parts) != 2 {
		return false, "", deviceErrorCode(`location must be "lat,lon" or "clear".`, "INVALID_REQUEST", "")
	}
	lat, latErr := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	lng, lngErr := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if latErr != nil || lngErr != nil || math.IsNaN(lat) || math.IsNaN(lng) || math.IsInf(lat, 0) || math.IsInf(lng, 0) ||
		lat < -90 || lat > 90 || lng < -180 || lng > 180 {
		return false, "", deviceErrorCode(`latitude must be in [-90,90] and longitude in [-180,180].`, "INVALID_REQUEST", "")
	}
	return false, strings.TrimSpace(formatGoNumber(lat)) + "," + strings.TrimSpace(formatGoNumber(lng)), nil
}

func (d *DeviceDriver) ApplyDeviceOverrides(params DeviceOverridesParams) *DeviceError {
	if params.empty() {
		return deviceErrorCode(`At least one device override is required (appearance, textSize, increaseContrast, reduceMotion, or location).`, "INVALID_REQUEST", "")
	}
	var udid, serial, adbBin string
	if params.Platform == "ios" {
		udid = params.UDID
		if udid == "" {
			udid = params.DeviceID
		}
	} else if params.Platform == "android" {
		serial = params.Serial
		if serial == "" {
			serial = params.DeviceID
		}
		var err *DeviceError
		adbBin, err = d.findAndroidBinary("adb")
		if err != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to apply device overrides on Android emulator: %s", err.Message), "DEVICE_OVERRIDE_FAILED", "")
		}
	} else {
		return deviceErrorCode(fmt.Sprintf("Device overrides are not supported on platform %q.", params.Platform), "DEVICE_OVERRIDE_FAILED", "")
	}

	fail := func(what string, err *DeviceError) *DeviceError {
		label := "iOS simulator"
		if params.Platform == "android" {
			label = "Android emulator"
		}
		return deviceErrorCode(fmt.Sprintf("Failed to set %s on %s: %s", what, label, err.Message), "DEVICE_OVERRIDE_FAILED", err.Stderr)
	}

	if raw := strings.TrimSpace(params.Appearance); raw != "" {
		mode := strings.ToLower(raw)
		if mode != "dark" && mode != "light" {
			return deviceErrorCode(`appearance must be "dark" or "light".`, "INVALID_REQUEST", "")
		}
		if params.Platform == "ios" {
			if _, err := d.run("xcrun", []string{"simctl", "ui", udid, "appearance", mode}, 15000, false); err != nil {
				return fail("appearance", err)
			}
		} else {
			night := "no"
			if mode == "dark" {
				night = "yes"
			}
			if _, err := d.run(adbBin, []string{"-s", serial, "shell", "cmd", "uimode", "night", night}, 15000, false); err != nil {
				return fail("appearance", err)
			}
		}
	}

	if raw := strings.TrimSpace(params.TextSize); raw != "" {
		if params.Platform == "ios" {
			size, parseErr := resolveIosTextSize(raw)
			if parseErr != nil {
				return parseErr
			}
			if _, err := d.run("xcrun", []string{"simctl", "ui", udid, "content_size", size}, 15000, false); err != nil {
				return fail("text size", err)
			}
		} else {
			scale, parseErr := resolveAndroidTextSize(raw)
			if parseErr != nil {
				return parseErr
			}
			if _, err := d.run(adbBin, []string{"-s", serial, "shell", "settings", "put", "system", "font_scale", scale}, 15000, false); err != nil {
				return fail("text size", err)
			}
		}
	}

	if raw := strings.TrimSpace(params.IncreaseContrast); raw != "" {
		on, parseErr := parseOnOff("increaseContrast", raw)
		if parseErr != nil {
			return parseErr
		}
		if params.Platform == "ios" {
			mode := "disabled"
			if on {
				mode = "enabled"
			}
			if _, err := d.run("xcrun", []string{"simctl", "ui", udid, "increase_contrast", mode}, 15000, false); err != nil {
				return fail("increase contrast", err)
			}
		} else {
			value := "0"
			if on {
				value = "1"
			}
			if _, err := d.run(adbBin, []string{"-s", serial, "shell", "settings", "put", "secure", "high_text_contrast_enabled", value}, 15000, false); err != nil {
				return fail("increase contrast", err)
			}
		}
	}

	if raw := strings.TrimSpace(params.ReduceMotion); raw != "" {
		on, parseErr := parseOnOff("reduceMotion", raw)
		if parseErr != nil {
			return parseErr
		}
		if params.Platform == "ios" {
			mode := "off"
			if on {
				mode = "on"
			}
			// Prefer live CoreDevice control (iOS 27+); fall back to defaults write on older runtimes.
			if _, dcErr := d.runDeviceControl(udid, "set-reduce-motion", mode); dcErr != nil {
				value := "false"
				if on {
					value = "true"
				}
				if _, err := d.run("xcrun", []string{"simctl", "spawn", udid, "defaults", "write", "com.apple.Accessibility", "ReduceMotionEnabled", "-bool", value}, 15000, false); err != nil {
					return fail("reduce motion", err)
				}
			}
		} else {
			value := "1"
			if on {
				value = "0"
			}
			if _, err := d.run(adbBin, []string{"-s", serial, "shell", "settings", "put", "global", "animator_duration_scale", value}, 15000, false); err != nil {
				return fail("reduce motion", err)
			}
		}
	}

	if raw := strings.TrimSpace(params.LargerA11ySizes); raw != "" {
		on, parseErr := parseOnOff("largerA11ySizes", raw)
		if parseErr != nil {
			return parseErr
		}
		if params.Platform != "ios" {
			return deviceErrorCode("largerA11ySizes is only supported on iOS simulators.", "DEVICE_OVERRIDE_FAILED", "")
		}
		mode := "off"
		if on {
			mode = "on"
		}
		if _, err := d.runDeviceControl(udid, "set-larger-a11y-sizes", mode); err != nil {
			return fail("larger accessibility sizes", err)
		}
	}

	if raw := strings.TrimSpace(params.ReduceTransparency); raw != "" {
		on, parseErr := parseOnOff("reduceTransparency", raw)
		if parseErr != nil {
			return parseErr
		}
		if params.Platform != "ios" {
			return deviceErrorCode("reduceTransparency is only supported on iOS simulators.", "DEVICE_OVERRIDE_FAILED", "")
		}
		mode := "off"
		if on {
			mode = "on"
		}
		if _, err := d.runDeviceControl(udid, "set-reduce-transparency", mode); err != nil {
			return fail("reduce transparency", err)
		}
	}

	if raw := strings.TrimSpace(params.ShowBorders); raw != "" {
		on, parseErr := parseOnOff("showBorders", raw)
		if parseErr != nil {
			return parseErr
		}
		if params.Platform != "ios" {
			return deviceErrorCode("showBorders is only supported on iOS simulators.", "DEVICE_OVERRIDE_FAILED", "")
		}
		mode := "off"
		if on {
			mode = "on"
		}
		if _, err := d.runDeviceControl(udid, "set-show-borders", mode); err != nil {
			return fail("show borders", err)
		}
	}

	if raw := strings.TrimSpace(params.ColorFilter); raw != "" {
		filter, parseErr := parseColorFilter(raw)
		if parseErr != nil {
			return parseErr
		}
		if params.Platform != "ios" {
			return deviceErrorCode("colorFilter is only supported on iOS simulators.", "DEVICE_OVERRIDE_FAILED", "")
		}
		if _, err := d.runDeviceControl(udid, "set-color-filter", filter); err != nil {
			return fail("color filter", err)
		}
	}

	if raw := strings.TrimSpace(params.VoiceOver); raw != "" {
		on, parseErr := parseOnOff("voiceOver", raw)
		if parseErr != nil {
			return parseErr
		}
		if params.Platform != "ios" {
			return deviceErrorCode("voiceOver is only supported on iOS simulators.", "DEVICE_OVERRIDE_FAILED", "")
		}
		mode := "off"
		if on {
			mode = "on"
		}
		if _, err := d.runDeviceControl(udid, "set-voiceover", mode); err != nil {
			return fail("voiceOver", err)
		}
	}

	if raw := strings.TrimSpace(params.LiquidGlass); raw != "" {
		opacity, parseErr := parseLiquidGlassOpacity(raw)
		if parseErr != nil {
			return parseErr
		}
		if params.Platform != "ios" {
			return deviceErrorCode("liquidGlass is only supported on iOS simulators.", "DEVICE_OVERRIDE_FAILED", "")
		}
		if _, err := d.runDeviceControl(udid, "set-liquid-glass", opacity); err != nil {
			return fail("liquid glass", err)
		}
	}

	if raw := strings.TrimSpace(params.Orientation); raw != "" {
		if params.Platform != "ios" {
			return deviceErrorCode("explicit orientation is only supported on iOS simulators (use rotate button on Android).", "DEVICE_OVERRIDE_FAILED", "")
		}
		if _, err := d.RotateIosExplicit(params.SessionID, udid, raw); err != nil {
			if err.Code == "INVALID_REQUEST" {
				return err
			}
			return fail("orientation", err)
		}
	}

	if raw := strings.TrimSpace(params.Location); raw != "" {
		clear, coords, parseErr := parseLocationOverride(raw)
		if parseErr != nil {
			return parseErr
		}
		if params.Platform == "ios" {
			args := []string{"simctl", "location", udid, "set", coords}
			if clear {
				args = []string{"simctl", "location", udid, "clear"}
			}
			if _, err := d.run("xcrun", args, 15000, false); err != nil {
				return fail("location", err)
			}
		} else {
			if clear {
				return deviceErrorCode("Clearing simulated location is only supported on iOS simulators.", "DEVICE_OVERRIDE_FAILED", "")
			}
			parts := strings.Split(coords, ",")
			if _, err := d.run(adbBin, []string{"-s", serial, "emu", "geo", "fix", parts[1], parts[0]}, 15000, false); err != nil {
				return fail("location", err)
			}
		}
	}

	if rawPosture, rawAngle := strings.TrimSpace(params.Posture), strings.TrimSpace(params.HingeAngle); rawPosture != "" || rawAngle != "" {
		if params.Platform != "ios" {
			return deviceErrorCode("Foldable posture/hingeAngle overrides are only supported on iOS foldable simulators.", "INVALID_REQUEST", "")
		}
		if params.DeviceName != "" && !IsFoldableIosDevice(params.DeviceName) {
			return deviceErrorCode(fmt.Sprintf("Device %q does not support foldable posture/hinge controls.", params.DeviceName), "INVALID_REQUEST", "")
		}
		var angle float64
		var ok bool
		if rawAngle != "" {
			angle, ok = ParseDuoPostureAngle(rawAngle)
			if !ok {
				return deviceErrorCode("hingeAngle must be a number between 0 and 180.", "INVALID_REQUEST", "")
			}
		} else {
			angle, ok = ParseDuoPostureAngle(rawPosture)
			if !ok {
				return deviceErrorCode(`posture must be "closed", "partially-open" ("half-open"), "open", or an angle in [0,180].`, "INVALID_REQUEST", "")
			}
		}
		info, err := d.SetHingeAngle(udid, angle)
		if err != nil {
			return err
		}
		if info != nil && info.DisplayID > 0 {
			_ = d.SetIosDisplayID(udid, info.DisplayID)
		}
	}

	return nil
}

func (s *SessionManager) ApplyDeviceOverrides(id string, overrides DeviceOverrides, actor ...string) (map[string]any, *ApiError) {
	actorName := "agent"
	if len(actor) > 0 && actor[0] != "" {
		actorName = actor[0]
	}
	if overrides.empty() {
		return nil, NewApiError(400, "INVALID_REQUEST", "At least one device override is required.", nil)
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
	driverErr := s.driver.ApplyDeviceOverrides(DeviceOverridesParams{
		SessionID:       id,
		Platform:        state.platform,
		DeviceID:        state.deviceID,
		DeviceName:      state.templateName,
		UDID:            state.udid,
		Serial:          state.serial,
		DeviceOverrides: overrides,
	})
	duration := nowMillis() - startedAt
	status := "ok"
	errText := ""
	if driverErr != nil {
		status = "failed"
		errText = driverErr.Message
	}
	parts := []string{}
	argsParts := []string{}
	if v := strings.TrimSpace(overrides.Appearance); v != "" {
		parts = append(parts, "appearance")
		argsParts = append(argsParts, "appearance="+strings.ToLower(v))
	}
	if v := strings.TrimSpace(overrides.TextSize); v != "" {
		parts = append(parts, "textSize")
		argsParts = append(argsParts, "textSize="+v)
	}
	if v := strings.TrimSpace(overrides.LargerA11ySizes); v != "" {
		parts = append(parts, "largerA11ySizes")
		argsParts = append(argsParts, "largerA11ySizes="+strings.ToLower(v))
	}
	if v := strings.TrimSpace(overrides.IncreaseContrast); v != "" {
		parts = append(parts, "increaseContrast")
		argsParts = append(argsParts, "increaseContrast="+strings.ToLower(v))
	}
	if v := strings.TrimSpace(overrides.ReduceMotion); v != "" {
		parts = append(parts, "reduceMotion")
		argsParts = append(argsParts, "reduceMotion="+strings.ToLower(v))
	}
	if v := strings.TrimSpace(overrides.ReduceTransparency); v != "" {
		parts = append(parts, "reduceTransparency")
		argsParts = append(argsParts, "reduceTransparency="+strings.ToLower(v))
	}
	if v := strings.TrimSpace(overrides.ShowBorders); v != "" {
		parts = append(parts, "showBorders")
		argsParts = append(argsParts, "showBorders="+strings.ToLower(v))
	}
	if v := strings.TrimSpace(overrides.ColorFilter); v != "" {
		parts = append(parts, "colorFilter")
		argsParts = append(argsParts, "colorFilter="+strings.ToLower(v))
	}
	if v := strings.TrimSpace(overrides.VoiceOver); v != "" {
		parts = append(parts, "voiceOver")
		argsParts = append(argsParts, "voiceOver="+strings.ToLower(v))
	}
	if v := strings.TrimSpace(overrides.LiquidGlass); v != "" {
		parts = append(parts, "liquidGlass")
		argsParts = append(argsParts, "liquidGlass="+v)
	}
	if v := strings.TrimSpace(overrides.Orientation); v != "" {
		parts = append(parts, "orientation")
		argsParts = append(argsParts, "orientation="+v)
	}
	if v := strings.TrimSpace(overrides.Location); v != "" {
		parts = append(parts, "location")
		argsParts = append(argsParts, "location="+v)
	}
	if v := strings.TrimSpace(overrides.Posture); v != "" {
		parts = append(parts, "posture")
		argsParts = append(argsParts, "posture="+strings.ToLower(v))
	}
	if v := strings.TrimSpace(overrides.HingeAngle); v != "" {
		parts = append(parts, "hingeAngle")
		argsParts = append(argsParts, "hingeAngle="+v)
	}
	argsLabel := strings.Join(argsParts, ", ")
	_, _ = s.RecordActivity(id, RecordActivityDraft{
		Kind:       "device",
		Command:    "device",
		Args:       argsLabel,
		Detail:     "device " + argsLabel,
		Status:     status,
		DurationMs: int64Pointer(duration),
		Error:      errText,
		Actor:      actorName,
	})
	if driverErr != nil {
		if driverErr.Code == "INVALID_REQUEST" {
			return nil, NewApiError(400, "INVALID_REQUEST", driverErr.Message, nil)
		}
		if iosOrientationServiceMissing(driverErr.Message) {
			return nil, NewApiError(422, "DEVICE_OVERRIDE_UNSUPPORTED", "This setting isn't available on this iOS runtime (it needs iOS 27 or newer).", nil)
		}
		return nil, NewApiError(502, "DEVICE_OVERRIDE_FAILED", driverErr.Message, nil)
	}
	result := map[string]any{
		"ok":        true,
		"sessionId": id,
		"platform":  state.platform,
		"overrides": parts,
	}
	if v := strings.TrimSpace(overrides.Appearance); v != "" {
		result["appearance"] = strings.ToLower(v)
	}
	if v := strings.TrimSpace(overrides.TextSize); v != "" {
		result["textSize"] = v
	}
	if v := strings.TrimSpace(overrides.LargerA11ySizes); v != "" {
		result["largerA11ySizes"] = strings.ToLower(v)
	}
	if v := strings.TrimSpace(overrides.IncreaseContrast); v != "" {
		result["increaseContrast"] = strings.ToLower(v)
	}
	if v := strings.TrimSpace(overrides.ReduceMotion); v != "" {
		result["reduceMotion"] = strings.ToLower(v)
	}
	if v := strings.TrimSpace(overrides.ReduceTransparency); v != "" {
		result["reduceTransparency"] = strings.ToLower(v)
	}
	if v := strings.TrimSpace(overrides.ShowBorders); v != "" {
		result["showBorders"] = strings.ToLower(v)
	}
	if v := strings.TrimSpace(overrides.ColorFilter); v != "" {
		result["colorFilter"] = strings.ToLower(v)
	}
	if v := strings.TrimSpace(overrides.VoiceOver); v != "" {
		result["voiceOver"] = strings.ToLower(v)
	}
	if v := strings.TrimSpace(overrides.LiquidGlass); v != "" {
		result["liquidGlass"] = v
	}
	if v := strings.TrimSpace(overrides.Orientation); v != "" {
		result["orientation"] = v
	}
	if v := strings.TrimSpace(overrides.Location); v != "" {
		result["location"] = v
	}
	if rawPosture, rawAngle := strings.TrimSpace(overrides.Posture), strings.TrimSpace(overrides.HingeAngle); rawPosture != "" || rawAngle != "" {
		angleRaw := rawAngle
		if angleRaw == "" {
			angleRaw = rawPosture
		}
		angle, _ := ParseDuoPostureAngle(angleRaw)
		posture := DuoPostureForAngle(angle)
		expectedDisplayID := iPhoneDuoSpec.OuterDisplayID
		if angle >= iPhoneDuoSpec.DisplaySwapAngle {
			expectedDisplayID = iPhoneDuoSpec.InnerDisplayID
		}
		activeDisplay, activeDisplayID := "", 0
		width, height := state.screenWidth, state.screenHeight
		if info, err := s.driver.FetchActiveIosDisplay(state.udid, expectedDisplayID); err == nil && info != nil {
			activeDisplay = info.Name
			activeDisplayID = info.DisplayID
			if info.Width > 0 && info.Height > 0 {
				width = info.Width
				height = info.Height
			}
			_ = s.driver.SetIosDisplayID(state.udid, info.DisplayID)
		}
		s.mu.Lock()
		var public Session
		hasPublic := false
		if rec := s.records[id]; rec != nil {
			rec.state.foldable = true
			rec.state.posture = posture
			rec.state.hingeAngle = angle
			rec.state.hasHinge = true
			if activeDisplay != "" {
				rec.state.activeDisplay = activeDisplay
			}
			if activeDisplayID > 0 {
				rec.state.activeDisplayID = activeDisplayID
			}
			if rec.state.outerResolution == "" {
				rec.state.outerResolution = iPhoneDuoSpec.OuterResolution
			}
			if rec.state.innerResolution == "" {
				rec.state.innerResolution = iPhoneDuoSpec.InnerResolution
			}
			if width > 0 && height > 0 {
				rec.state.screenWidth = width
				rec.state.screenHeight = height
			}
			public = s.toPublicSessionLocked(rec)
			hasPublic = true
		}
		s.mu.Unlock()
		if hasPublic {
			s.publish(HostEvent{Type: "session.updated", Session: &public})
		}
		result["posture"] = posture
		result["hingeAngle"] = angle
		if activeDisplay != "" {
			result["activeDisplay"] = activeDisplay
		}
		if activeDisplayID > 0 {
			result["displayId"] = activeDisplayID
		}
		if width > 0 && height > 0 {
			result["resolution"] = fmt.Sprintf("%d×%d", width, height)
		}
		result["outerResolution"] = iPhoneDuoSpec.OuterResolution
		result["innerResolution"] = iPhoneDuoSpec.InnerResolution
	}
	return result, nil
}

// StatusBarParams describes an iOS simctl status_bar operation.
type StatusBarParams struct {
	Action       string // list | clear | override
	Time         string
	DataNetwork  string
	WiFiMode     string
	WiFiBars     string
	CellularMode string
	CellularBars string
	OperatorName string
	BatteryState string
	BatteryLevel string
}

func (s *SessionManager) requireRunningSession(id string) (sessionState, *ApiError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record := s.records[id]
	if record == nil {
		return sessionState{}, notFoundSession(id)
	}
	if record.state.status != "running" && record.state.status != "idle" {
		return sessionState{}, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", id, record.state.status), nil)
	}
	return record.state, nil
}

func (d *DeviceDriver) GetDeviceSettings(platform, udid, deviceID string) (map[string]any, *DeviceError) {
	if platform != "ios" {
		return nil, deviceErrorCode(fmt.Sprintf("Reading live device settings is only supported on iOS simulators (got %q).", platform), "DEVICE_SETTINGS_FAILED", "")
	}
	target := udid
	if target == "" {
		target = deviceID
	}
	payload, err := d.runDeviceControl(target, "get-device-settings")
	if err == nil {
		if settings, ok := payload["settings"].(map[string]any); ok {
			return settings, nil
		}
		return map[string]any{}, nil
	}
	// Fallback to simctl ui on older runtimes without CoreDevice settings daemons.
	settings := map[string]any{}
	if out, rErr := d.run("xcrun", []string{"simctl", "ui", target, "appearance"}, 10000, true); rErr == nil && out.ExitCode == 0 {
		if v := strings.TrimSpace(out.StdoutText); v != "" && v != "unknown" && v != "unsupported" {
			settings["appearance"] = v
		}
	}
	if out, rErr := d.run("xcrun", []string{"simctl", "ui", target, "content_size"}, 10000, true); rErr == nil && out.ExitCode == 0 {
		if v := strings.TrimSpace(out.StdoutText); v != "" && v != "unknown" && v != "unsupported" {
			settings["textSize"] = v
		}
	}
	if out, rErr := d.run("xcrun", []string{"simctl", "ui", target, "increase_contrast"}, 10000, true); rErr == nil && out.ExitCode == 0 {
		v := strings.TrimSpace(out.StdoutText)
		if v == "enabled" {
			settings["increaseContrast"] = true
		} else if v == "disabled" {
			settings["increaseContrast"] = false
		}
	}
	if len(settings) == 0 {
		return nil, err
	}
	return settings, nil
}

func (s *SessionManager) GetDeviceSettings(id string) (map[string]any, *ApiError) {
	state, apiErr := s.requireRunningSession(id)
	if apiErr != nil {
		return nil, apiErr
	}
	settings, err := s.driver.GetDeviceSettings(state.platform, state.udid, state.deviceID)
	if err != nil {
		return nil, NewApiError(502, "DEVICE_SETTINGS_FAILED", err.Message, nil)
	}
	if state.foldable || IsFoldableIosDevice(state.templateName) {
		settings["foldable"] = true
		if state.posture != "" {
			settings["posture"] = state.posture
		}
		if state.hasHinge {
			settings["hingeAngle"] = state.hingeAngle
		}
		if state.activeDisplay != "" {
			settings["activeDisplay"] = state.activeDisplay
		}
		if state.activeDisplayID > 0 {
			settings["displayId"] = state.activeDisplayID
		}
		if state.outerResolution != "" {
			settings["outerResolution"] = state.outerResolution
		} else {
			settings["outerResolution"] = iPhoneDuoSpec.OuterResolution
		}
		if state.innerResolution != "" {
			settings["innerResolution"] = state.innerResolution
		} else {
			settings["innerResolution"] = iPhoneDuoSpec.InnerResolution
		}
	}
	return map[string]any{
		"ok":        true,
		"sessionId": id,
		"platform":  state.platform,
		"settings":  settings,
	}, nil
}

func (d *DeviceDriver) Shake(platform, udid, deviceID string) *DeviceError {
	if platform != "ios" {
		return deviceErrorCode(fmt.Sprintf("Shake is only supported on iOS simulators (got %q).", platform), "SHAKE_FAILED", "")
	}
	target := udid
	if target == "" {
		target = deviceID
	}
	if _, err := d.runDeviceControl(target, "shake"); err == nil {
		return nil
	}
	if _, err := d.run("xcrun", []string{"simctl", "spawn", target, "notifyutil", "-p", "com.apple.UIKit.SimulatorShake"}, 10000, false); err != nil {
		return deviceErrorCode("Failed to simulate shake: "+err.Message, "SHAKE_FAILED", err.Stderr)
	}
	return nil
}

func (s *SessionManager) Shake(id string, actor ...string) (map[string]any, *ApiError) {
	actorName := "agent"
	if len(actor) > 0 && actor[0] != "" {
		actorName = actor[0]
	}
	state, apiErr := s.requireRunningSession(id)
	if apiErr != nil {
		return nil, apiErr
	}
	startedAt := nowMillis()
	driverErr := s.driver.Shake(state.platform, state.udid, state.deviceID)
	duration := nowMillis() - startedAt
	status := "ok"
	errText := ""
	if driverErr != nil {
		status = "failed"
		errText = driverErr.Message
	}
	_, _ = s.RecordActivity(id, RecordActivityDraft{
		Kind:       "device",
		Command:    "shake",
		Detail:     "shake",
		Status:     status,
		DurationMs: int64Pointer(duration),
		Error:      errText,
		Actor:      actorName,
	})
	if driverErr != nil {
		return nil, NewApiError(502, "SHAKE_FAILED", driverErr.Message, nil)
	}
	return map[string]any{
		"ok":        true,
		"sessionId": id,
		"platform":  state.platform,
	}, nil
}

func (s *SessionManager) Rotate(id, target string, actor ...string) (map[string]any, *ApiError) {
	actorName := "agent"
	if len(actor) > 0 && actor[0] != "" {
		actorName = actor[0]
	}
	state, apiErr := s.requireRunningSession(id)
	if apiErr != nil {
		return nil, apiErr
	}
	startedAt := nowMillis()
	var orientation string
	var driverErr *DeviceError
	if state.platform == "ios" {
		udid := state.udid
		if udid == "" {
			udid = state.deviceID
		}
		orientation, driverErr = s.driver.RotateIosExplicit(id, udid, target)
	} else {
		driverErr = s.driver.rotateDevice(SendInputParams{
			SessionID: id,
			Platform:  state.platform,
			DeviceID:  state.deviceID,
			UDID:      state.udid,
			Serial:    state.serial,
		})
	}
	duration := nowMillis() - startedAt
	status := "ok"
	errText := ""
	if driverErr != nil {
		status = "failed"
		errText = driverErr.Message
	}
	detail := "rotate"
	if strings.TrimSpace(target) != "" {
		detail = "rotate " + strings.TrimSpace(target)
	}
	_, _ = s.RecordActivity(id, RecordActivityDraft{
		Kind:       "press",
		Command:    "rotate",
		Args:       strings.TrimSpace(target),
		Detail:     detail,
		Status:     status,
		DurationMs: int64Pointer(duration),
		Error:      errText,
		Actor:      actorName,
	})
	if driverErr != nil {
		if driverErr.Code == "INVALID_REQUEST" {
			return nil, NewApiError(400, "INVALID_REQUEST", driverErr.Message, nil)
		}
		return nil, NewApiError(502, "INPUT_FAILED", driverErr.Message, nil)
	}
	result := map[string]any{
		"ok":        true,
		"sessionId": id,
		"platform":  state.platform,
	}
	if orientation != "" {
		result["orientation"] = orientation
	}
	return result, nil
}

func (s *SessionManager) DisplayInfo(id string) (map[string]any, *ApiError) {
	state, apiErr := s.requireRunningSession(id)
	if apiErr != nil {
		return nil, apiErr
	}
	if state.platform != "ios" {
		return nil, NewApiError(400, "UNSUPPORTED_PLATFORM", "display-info is only supported on iOS simulators.", nil)
	}
	udid := state.udid
	if udid == "" {
		udid = state.deviceID
	}
	payload, err := s.driver.runDeviceControl(udid, "display-info")
	if err != nil {
		return nil, NewApiError(502, "DISPLAY_INFO_FAILED", err.Message, nil)
	}
	return map[string]any{
		"ok":          true,
		"sessionId":   id,
		"platform":    state.platform,
		"displayInfo": payload["displayInfo"],
	}, nil
}

func (s *SessionManager) StatusBar(id string, params StatusBarParams, actor ...string) (map[string]any, *ApiError) {
	actorName := "agent"
	if len(actor) > 0 && actor[0] != "" {
		actorName = actor[0]
	}
	state, apiErr := s.requireRunningSession(id)
	if apiErr != nil {
		return nil, apiErr
	}
	if state.platform != "ios" {
		return nil, NewApiError(400, "UNSUPPORTED_PLATFORM", "status-bar overrides are only supported on iOS simulators.", nil)
	}
	udid := state.udid
	if udid == "" {
		udid = state.deviceID
	}
	action := strings.ToLower(strings.TrimSpace(params.Action))
	if action == "" {
		action = "override"
	}
	var args []string
	switch action {
	case "list":
		args = []string{"simctl", "status_bar", udid, "list"}
	case "clear":
		args = []string{"simctl", "status_bar", udid, "clear"}
	case "override":
		args = []string{"simctl", "status_bar", udid, "override"}
		flagCount := 0
		addFlag := func(flag, val string) {
			if v := strings.TrimSpace(val); v != "" {
				args = append(args, flag, v)
				flagCount++
			}
		}
		addFlag("--time", params.Time)
		addFlag("--dataNetwork", params.DataNetwork)
		addFlag("--wifiMode", params.WiFiMode)
		addFlag("--wifiBars", params.WiFiBars)
		addFlag("--cellularMode", params.CellularMode)
		addFlag("--cellularBars", params.CellularBars)
		addFlag("--operatorName", params.OperatorName)
		addFlag("--batteryState", params.BatteryState)
		addFlag("--batteryLevel", params.BatteryLevel)
		if flagCount == 0 {
			return nil, NewApiError(400, "INVALID_REQUEST", "status-bar override requires at least one field (time, dataNetwork, wifiMode, wifiBars, cellularMode, cellularBars, operatorName, batteryState, batteryLevel).", nil)
		}
	default:
		return nil, NewApiError(400, "INVALID_REQUEST", `status-bar action must be "list", "clear", or "override".`, nil)
	}
	startedAt := nowMillis()
	out, err := s.driver.run("xcrun", args, 15000, false)
	duration := nowMillis() - startedAt
	if action != "list" {
		status := "ok"
		errText := ""
		if err != nil {
			status = "failed"
			errText = err.Message
		}
		_, _ = s.RecordActivity(id, RecordActivityDraft{
			Kind:       "device",
			Command:    "status-bar",
			Args:       action,
			Detail:     "status-bar " + action,
			Status:     status,
			DurationMs: int64Pointer(duration),
			Error:      errText,
			Actor:      actorName,
		})
	}
	if err != nil {
		return nil, NewApiError(502, "STATUS_BAR_FAILED", err.Message, nil)
	}
	return map[string]any{
		"ok":        true,
		"sessionId": id,
		"action":    action,
		"output":    strings.TrimSpace(out.StdoutText),
	}, nil
}

// kebabCase turns "extraLarge" into "extra-large" and lowercases the rest.
func kebabCase(s string) string {
	var b strings.Builder
	for i, r := range s {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('-')
			}
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return strings.ToLower(b.String())
}
