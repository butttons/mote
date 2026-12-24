package cli

import (
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"math"
	"strconv"
	"strings"
)

func runDevice(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args.Positionals) > 0 {
		sub := strings.ToLower(strings.TrimSpace(args.Positionals[0]))
		subArgs := withPositionals(args, args.Positionals[1:])
		switch sub {
		case "clipboard":
			return runClipboard(subArgs, getenv, stdout, stderr)
		case "location":
			return runLocation(subArgs, getenv, stdout, stderr)
		case "lock":
			return runLock(subArgs, getenv, stdout, stderr)
		case "unlock":
			return runUnlock(subArgs, getenv, stdout, stderr)
		case "appearance":
			return runAppearance(subArgs, getenv, stdout, stderr)
		case "biometric":
			return runBiometric(subArgs, getenv, stdout, stderr)
		case "clear-data":
			return runClearData(subArgs, getenv, stdout, stderr)
		case "push":
			return runPush(subArgs, getenv, stdout, stderr)
		case "container":
			return runContainer(subArgs, getenv, stdout, stderr)
		case "prefs":
			return runPrefs(subArgs, getenv, stdout, stderr)
		case "get":
			return runDeviceGet(subArgs, getenv, stdout, stderr)
		case "shake":
			return runDeviceShake(subArgs, getenv, stdout, stderr)
		case "rotate":
			return runDeviceRotate(subArgs, getenv, stdout, stderr)
		case "display-info":
			return runDeviceDisplayInfo(subArgs, getenv, stdout, stderr)
		case "posture":
			return runDevicePosture(subArgs, getenv, stdout, stderr)
		case "status-bar":
			return runDeviceStatusBar(subArgs, getenv, stdout, stderr)
		}
	}
	return runDeviceOverrides(args, getenv, stdout, stderr)
}

func runDeviceGet(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit, rest := splitOptionalActionSession(args.Positionals, getenv)
	if len(rest) > 0 {
		return fail(stderr, "Usage: mote device get [sessionId] [--json]")
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "GET", sessionID, "/device", nil, 30_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	return outputSimpleActionResponse(raw, outputFormat, string(raw), sessionID, stdout)
}

func runDeviceShake(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit, rest := splitOptionalActionSession(args.Positionals, getenv)
	if len(rest) > 0 {
		return fail(stderr, "Usage: mote device shake [sessionId] [--json]")
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "POST", sessionID, "/shake", map[string]any{}, 30_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	return outputSimpleActionResponse(raw, outputFormat, fmt.Sprintf("Simulated shake on session %s.", sessionID), sessionID, stdout)
}

func runDeviceRotate(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit, rest := splitOptionalActionSession(args.Positionals, getenv)
	if len(rest) > 1 {
		return fail(stderr, "Usage: mote device rotate [sessionId] [portrait|portraitUpsideDown|landscapeLeft|landscapeRight|left|right] [--json]")
	}
	target := ""
	if len(rest) == 1 {
		target = strings.TrimSpace(rest[0])
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	body := map[string]any{}
	if target != "" {
		body["orientation"] = target
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "POST", sessionID, "/rotate", body, 30_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	msg := fmt.Sprintf("Rotated session %s.", sessionID)
	if target != "" {
		msg = fmt.Sprintf("Rotated session %s to %s.", sessionID, target)
	}
	return outputSimpleActionResponse(raw, outputFormat, msg, sessionID, stdout)
}

func runDeviceDisplayInfo(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit, rest := splitOptionalActionSession(args.Positionals, getenv)
	if len(rest) > 0 {
		return fail(stderr, "Usage: mote device display-info [sessionId] [--json]")
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "GET", sessionID, "/display-info", nil, 30_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	return outputSimpleActionResponse(raw, outputFormat, string(raw), sessionID, stdout)
}

func runDeviceStatusBar(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit, rest := splitOptionalActionSession(args.Positionals, getenv)
	if len(rest) == 0 {
		return fail(stderr, "Usage: mote device status-bar [sessionId] list|clear|override [--time <str>] [--data-network <type>] [--wifi-mode <mode>] [--wifi-bars <0..3>] [--cellular-mode <mode>] [--cellular-bars <0..4>] [--operator <name>] [--battery-state <state>] [--battery-level <0..100>] [--json]")
	}
	action := strings.ToLower(strings.TrimSpace(rest[0]))
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	switch action {
	case "list":
		_, raw, err := client.RequestOnHosts(hosts, "GET", sessionID, "/status-bar", nil, 30_000)
		if err != nil {
			return client.FailError(stderr, err)
		}
		return outputSimpleActionResponse(raw, outputFormat, string(raw), sessionID, stdout)
	case "clear":
		_, raw, err := client.RequestOnHosts(hosts, "DELETE", sessionID, "/status-bar", nil, 30_000)
		if err != nil {
			return client.FailError(stderr, err)
		}
		return outputSimpleActionResponse(raw, outputFormat, fmt.Sprintf("Cleared status bar overrides on session %s.", sessionID), sessionID, stdout)
	case "override":
		payload := map[string]any{"action": "override"}
		setFlag := func(flag, key string) {
			if v, ok := args.stringFlag(flag); ok && strings.TrimSpace(v) != "" {
				payload[key] = strings.TrimSpace(v)
			}
		}
		setFlag("time", "time")
		setFlag("data-network", "dataNetwork")
		setFlag("wifi-mode", "wifiMode")
		setFlag("wifi-bars", "wifiBars")
		setFlag("cellular-mode", "cellularMode")
		setFlag("cellular-bars", "cellularBars")
		setFlag("operator", "operatorName")
		setFlag("operator-name", "operatorName")
		setFlag("battery-state", "batteryState")
		setFlag("battery-level", "batteryLevel")
		if len(payload) == 1 {
			return fail(stderr, "status-bar override requires at least one flag (for example --time 9:41 --battery-level 100 --wifi-bars 3).")
		}
		_, raw, err := client.RequestOnHosts(hosts, "POST", sessionID, "/status-bar", payload, 30_000)
		if err != nil {
			return client.FailError(stderr, err)
		}
		return outputSimpleActionResponse(raw, outputFormat, fmt.Sprintf("Updated status bar on session %s.", sessionID), sessionID, stdout)
	default:
		return fail(stderr, "status-bar action must be list, clear, or override.")
	}
}

func runDeviceOverrides(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit, rest := splitOptionalActionSession(args.Positionals, getenv)
	if len(rest) > 0 {
		return fail(stderr, "Usage: mote device [sessionId] [--appearance light|dark] [--text-size <size>] [--increase-contrast on|off] [--reduce-motion on|off] [--location <lat,lon>|clear] [--json]")
	}
	payload := map[string]any{}

	if raw, ok := args.stringFlag("appearance"); ok {
		mode := strings.ToLower(strings.TrimSpace(raw))
		if mode != "light" && mode != "dark" {
			return fail(stderr, "--appearance must be light or dark.")
		}
		payload["appearance"] = mode
	}
	if raw, ok := args.stringFlag("text-size"); ok {
		size := strings.TrimSpace(raw)
		if size == "" {
			return fail(stderr, "--text-size must not be empty.")
		}
		if err := validateTextSize(size); err != nil {
			return fail(stderr, "%v", err)
		}
		payload["textSize"] = size
	}
	if raw, ok := args.stringFlag("increase-contrast"); ok {
		value := strings.ToLower(strings.TrimSpace(raw))
		if value != "on" && value != "off" {
			return fail(stderr, "--increase-contrast must be on or off.")
		}
		payload["increaseContrast"] = value
	}
	if raw, ok := args.stringFlag("reduce-motion"); ok {
		value := strings.ToLower(strings.TrimSpace(raw))
		if value != "on" && value != "off" {
			return fail(stderr, "--reduce-motion must be on or off.")
		}
		payload["reduceMotion"] = value
	}
	if raw, ok := args.stringFlag("larger-a11y-sizes"); ok {
		value := strings.ToLower(strings.TrimSpace(raw))
		if value != "on" && value != "off" {
			return fail(stderr, "--larger-a11y-sizes must be on or off.")
		}
		payload["largerA11ySizes"] = value
	}
	if raw, ok := args.stringFlag("reduce-transparency"); ok {
		value := strings.ToLower(strings.TrimSpace(raw))
		if value != "on" && value != "off" {
			return fail(stderr, "--reduce-transparency must be on or off.")
		}
		payload["reduceTransparency"] = value
	}
	if raw, ok := args.stringFlag("show-borders"); ok {
		value := strings.ToLower(strings.TrimSpace(raw))
		if value != "on" && value != "off" {
			return fail(stderr, "--show-borders must be on or off.")
		}
		payload["showBorders"] = value
	}
	if raw, ok := args.stringFlag("color-filter"); ok {
		value := strings.ToLower(strings.TrimSpace(raw))
		if value == "none" || value == "disabled" {
			value = "off"
		}
		switch value {
		case "off", "grayscale", "deuteranopia", "protanopia", "tritanopia":
			payload["colorFilter"] = value
		default:
			return fail(stderr, "--color-filter must be off, grayscale, deuteranopia, protanopia, or tritanopia.")
		}
	}
	if raw, ok := args.stringFlag("voiceover"); ok {
		value := strings.ToLower(strings.TrimSpace(raw))
		if value != "on" && value != "off" {
			return fail(stderr, "--voiceover must be on or off.")
		}
		payload["voiceOver"] = value
	}
	if raw, ok := args.stringFlag("liquid-glass"); ok {
		v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1 {
			return fail(stderr, "--liquid-glass must be a number between 0 and 1.")
		}
		payload["liquidGlass"] = strings.TrimSpace(raw)
	}
	if raw, ok := args.stringFlag("orientation"); ok {
		value := strings.TrimSpace(raw)
		if value == "" {
			return fail(stderr, "--orientation must not be empty.")
		}
		payload["orientation"] = value
	}
	if raw, ok := args.stringFlag("location"); ok {
		value := strings.TrimSpace(raw)
		if strings.EqualFold(value, "clear") {
			payload["location"] = "clear"
		} else {
			normalized, err := normalizeDeviceLocation(value)
			if err != nil {
				return fail(stderr, "%v", err)
			}
			payload["location"] = normalized
		}
	}
	if raw, ok := args.stringFlag("posture"); ok {
		value := strings.ToLower(strings.TrimSpace(raw))
		if value == "" {
			return fail(stderr, "--posture must not be empty.")
		}
		payload["posture"] = value
	}
	if raw, ok := args.stringFlag("hinge-angle"); ok {
		v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 180 {
			return fail(stderr, "--hinge-angle must be a number between 0 and 180.")
		}
		payload["hingeAngle"] = strings.TrimSpace(raw)
	}
	if len(payload) == 0 {
		return fail(stderr, "Pass at least one of --appearance, --text-size, --larger-a11y-sizes, --increase-contrast, --reduce-motion, --reduce-transparency, --show-borders, --color-filter, --voiceover, --liquid-glass, --orientation, --location, --posture, or --hinge-angle.")
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "POST", sessionID, "/device", payload, 30_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	return outputSimpleActionResponse(raw, outputFormat, fmt.Sprintf("Updated device overrides on session %s.", sessionID), sessionID, stdout)
}

func runDevicePosture(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args.Positionals) < 1 || len(args.Positionals) > 2 {
		return fail(stderr, "Usage: mote device posture [sessionId] <closed|half-open|partially-open|open|0..180> [--json]")
	}
	var explicit, rawValue string
	if len(args.Positionals) == 1 {
		rawValue = strings.TrimSpace(args.Positionals[0])
	} else {
		explicit = strings.TrimSpace(args.Positionals[0])
		rawValue = strings.TrimSpace(args.Positionals[1])
	}
	if rawValue == "" {
		return fail(stderr, "Usage: mote device posture [sessionId] <closed|half-open|partially-open|open|0..180> [--json]")
	}
	payload := map[string]any{}
	if v, err := strconv.ParseFloat(rawValue, 64); err == nil {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 180 {
			return fail(stderr, "Hinge angle must be between 0 and 180.")
		}
		payload["hingeAngle"] = rawValue
	} else {
		lower := strings.ToLower(rawValue)
		switch lower {
		case "closed", "folded", "half", "half-open", "half_open", "partially-open", "partially_open", "partial", "open", "open-flat", "open_flat", "flat", "unfolded":
			payload["posture"] = lower
		default:
			return fail(stderr, "Posture must be closed, half-open (partially-open), open, or an angle between 0 and 180.")
		}
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "POST", sessionID, "/device", payload, 30_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	return outputSimpleActionResponse(raw, outputFormat, fmt.Sprintf("Updated posture on session %s.", sessionID), sessionID, stdout)
}

func validateTextSize(raw string) error {
	value := strings.ToLower(camelToKebab(strings.TrimSpace(raw)))
	switch value {
	case "xs", "s", "m", "l", "xl", "xxl", "xxxl",
		"ax-m", "ax-l", "ax-xl", "ax-xxl", "ax-xxxl",
		"extra-small", "small", "medium", "large", "extra-large", "extra-extra-large", "extra-extra-extra-large",
		"accessibility-medium", "accessibility-large", "accessibility-extra-large",
		"accessibility-extra-extra-large", "accessibility-extra-extra-extra-large":
		return nil
	}
	f, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
		return fmt.Errorf("--text-size must be xs..xxxl, ax-m..ax-xxxl, a full category name, or a positive number.")
	}
	return nil
}

func normalizeDeviceLocation(raw string) (string, error) {
	parts := strings.Split(raw, ",")
	if len(parts) != 2 {
		return "", fmt.Errorf("--location must be <lat,lon> or clear.")
	}
	lat, latErr := parseFiniteNumber(parts[0])
	lng, lngErr := parseFiniteNumber(parts[1])
	if !latErr || !lngErr || lat < -90 || lat > 90 || lng < -180 || lng > 180 {
		return "", fmt.Errorf("--location latitude must be in [-90,90] and longitude in [-180,180].")
	}
	return formatNumber(lat) + "," + formatNumber(lng), nil
}

// camelToKebab turns "extraLarge" into "extra-large" (the form the viewer sends).
func camelToKebab(s string) string {
	var b strings.Builder
	for i, r := range s {
		if r >= 'A' && r <= 'Z' && i > 0 {
			b.WriteByte('-')
		}
		b.WriteRune(r)
	}
	return b.String()
}
