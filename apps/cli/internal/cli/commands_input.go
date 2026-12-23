package cli

import (
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"math"
	"strings"
)

func postSessionInput(args ParsedArgs, getenv func(string) string, sessionID string, payload map[string]any, outputFormat string, successLine string, timeoutMs int, stdout, stderr io.Writer) int {
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "POST", sessionID, "/input", payload, timeoutMs)
	if err != nil {
		return client.FailError(stderr, err)
	}
	switch outputFormat {
	case formatJSON:
		client.PrintJSON(stdout, raw)
		return 0
	case formatToon:
		if toon := formatInputResponseToon(raw); toon != "" {
			fmt.Fprintln(stdout, toon)
		} else {
			fmt.Fprintln(stdout, successLine)
		}
		return 0
	}
	fmt.Fprintln(stdout, successLine)
	var record map[string]json.RawMessage
	if err := json.Unmarshal(raw, &record); err == nil {
		if warnRaw, ok := record["warning"]; ok {
			var warnMsg string
			if err := json.Unmarshal(warnRaw, &warnMsg); err == nil && strings.TrimSpace(warnMsg) != "" {
				fmt.Fprintf(stderr, "warning: %s\n", warnMsg)
			}
		}
		if wantsSettle, _ := payload["settle"].(bool); wantsSettle {
			if diffRaw, ok := record["diff"]; ok {
				var diff client.Diff
				if err := json.Unmarshal(diffRaw, &diff); err != nil {
					diff = client.Diff{}
				}
				fmt.Fprintln(stdout, formatDiff(&diff))
			}
		}
	}
	return 0
}

func applySettleFlags(args ParsedArgs, payload map[string]any) {
	if args.boolFlag("settle") {
		payload["settle"] = true
	}
	if raw, ok := args.stringFlag("settle-timeout"); ok && strings.TrimSpace(raw) != "" {
		if ms, ok := parseFiniteNumber(strings.TrimSpace(raw)); ok && ms > 0 {
			payload["settleTimeoutMs"] = int(math.Round(ms))
		}
	}
}

func runTap(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	pos := args.Positionals
	if len(pos) == 0 {
		return fail(stderr, "Usage: mote tap [sessionId] <@ref | selector | x y> [--settle] [--json]")
	}
	explicit, rest := splitOptionalActionSession(pos, getenv)
	if len(rest) == 0 {
		return fail(stderr, "Usage: mote tap [sessionId] <@ref | selector | x y> [--settle] [--json]")
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	first := rest[0]
	hasSecond := len(rest) >= 2
	second := ""
	if hasSecond {
		second = rest[1]
	}
	tail := []string{}
	if len(rest) > 2 {
		tail = rest[2:]
	}

	var payload map[string]any
	var description string

	if hasSecond && len(tail) == 0 && isNumericToken(first) && isNumericToken(second) {
		x, _ := parseFiniteNumber(first)
		y, _ := parseFiniteNumber(second)
		normalized := x >= 0 && x <= 1 && y >= 0 && y <= 1
		if normalized {
			payload = map[string]any{"_tag": "tap", "x": x, "y": y}
		} else {
			payload = map[string]any{"type": "tap", "x": x, "y": y}
		}
		description = fmt.Sprintf("(%s, %s)", formatNumber(x), formatNumber(y))
	} else if strings.HasPrefix(first, "@") && !hasSecond {
		payload = map[string]any{"type": "tap", "ref": first}
		description = first
	} else {
		selectorParts := []string{first}
		if hasSecond {
			selectorParts = append(selectorParts, second)
		}
		selectorParts = append(selectorParts, tail...)
		selector := strings.Join(selectorParts, " ")
		payload = map[string]any{"type": "tap", "selector": selector}
		description = selector
	}
	applySettleFlags(args, payload)

	return postSessionInput(
		args,
		getenv,
		sessionID,
		payload,
		outputFormat,
		fmt.Sprintf("Tapped %s on session %s.", description, sessionID),
		30_000,
		stdout,
		stderr,
	)
}

func runLongPress(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	pos := args.Positionals
	if len(pos) == 0 {
		return fail(stderr, "Usage: mote longpress [sessionId] <@ref | selector | x y> [durationMs] [--settle] [--json]")
	}
	explicit, rest := splitOptionalActionSession(pos, getenv)
	if len(rest) == 0 {
		return fail(stderr, "Usage: mote longpress [sessionId] <@ref | selector | x y> [durationMs] [--settle] [--json]")
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	payload := map[string]any{"type": "longpress"}
	var durationMs *int
	var description string

	if len(rest) >= 2 && isNumericToken(rest[0]) && isNumericToken(rest[1]) {
		if len(rest) > 3 {
			return fail(stderr, "Usage: mote longpress [sessionId] <x> <y> [durationMs] [--settle] [--json]")
		}
		x, _ := parseFiniteNumber(rest[0])
		y, _ := parseFiniteNumber(rest[1])
		payload["x"] = x
		payload["y"] = y
		description = fmt.Sprintf("(%s, %s)", formatNumber(x), formatNumber(y))
		if len(rest) == 3 {
			parsed, ok := parseFiniteNumber(rest[2])
			if !ok || parsed <= 0 {
				return fail(stderr, "durationMs must be a positive number.")
			}
			duration := int(math.Round(parsed))
			durationMs = &duration
		}
	} else if len(rest) == 1 && isNumericToken(rest[0]) {
		return fail(stderr, "coordinate longpress requires both x and y.")
	} else {
		targetParts := rest
		if len(rest) >= 2 && isNumericToken(rest[len(rest)-1]) {
			parsed, _ := parseFiniteNumber(rest[len(rest)-1])
			if parsed <= 0 {
				return fail(stderr, "durationMs must be a positive number.")
			}
			duration := int(math.Round(parsed))
			durationMs = &duration
			targetParts = rest[:len(rest)-1]
		}
		target := strings.Join(targetParts, " ")
		if strings.HasPrefix(target, "@") && len(targetParts) == 1 {
			payload["ref"] = target
		} else {
			payload["selector"] = target
		}
		description = target
	}

	if durationMs != nil {
		payload["durationMs"] = *durationMs
	}
	applySettleFlags(args, payload)

	successLine := fmt.Sprintf("Long-pressed %s", description)
	if durationMs != nil {
		successLine += fmt.Sprintf(" (%dms)", *durationMs)
	}
	successLine += fmt.Sprintf(" on session %s.", sessionID)

	durationForTimeout := 800
	if durationMs != nil {
		durationForTimeout = *durationMs
	}
	timeoutMs := 30_000
	if candidate := durationForTimeout + 15_000; candidate > timeoutMs {
		timeoutMs = candidate
	}

	return postSessionInput(args, getenv, sessionID, payload, outputFormat, successLine, timeoutMs, stdout, stderr)
}

func runScroll(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	pos := args.Positionals
	if len(pos) == 0 {
		return fail(stderr, "Usage: mote scroll [sessionId] <up|down|left|right|top|bottom|refresh> [amount] [--settle] [--json]")
	}
	explicit, rest := splitOptionalActionSession(pos, getenv)
	if len(rest) == 0 || rest[0] == "" {
		return fail(stderr, "Usage: mote scroll [sessionId] <up|down|left|right|top|bottom|refresh> [amount] [--settle] [--json]")
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	rawDirection := rest[0]
	direction := strings.ToLower(strings.TrimSpace(rawDirection))
	switch direction {
	case "up", "down", "left", "right", "top", "bottom", "refresh":
	default:
		return fail(stderr, "direction must be one of up, down, left, right, top, bottom, refresh (got \"%s\")", rawDirection)
	}
	payload := map[string]any{"type": "scroll", "direction": direction}
	if len(rest) >= 2 {
		amount, ok := parseFiniteNumber(rest[1])
		if !ok || amount < 0.1 || amount > 1.0 {
			return fail(stderr, "amount must be a number between 0.1 and 1.0.")
		}
		payload["amount"] = amount
	}
	if args.boolFlag("settle") {
		payload["settle"] = true
	}
	if raw, ok := args.stringFlag("settle-timeout"); ok && strings.TrimSpace(raw) != "" {
		if ms, ok := parseFiniteNumber(strings.TrimSpace(raw)); ok && ms > 0 {
			payload["settleTimeoutMs"] = int(math.Round(ms))
		}
	}
	return postSessionInput(
		args,
		getenv,
		sessionID,
		payload,
		outputFormat,
		fmt.Sprintf("Scrolled %s on session %s.", direction, sessionID),
		30_000,
		stdout,
		stderr,
	)
}

func runSwipe(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	pos := args.Positionals
	if len(pos) == 0 {
		return fail(stderr, "Usage: mote swipe [sessionId] <x1> <y1> <x2> <y2> [durationMs] [--settle] [--json]")
	}
	explicit, rest := splitOptionalActionSession(pos, getenv)
	if len(rest) < 4 {
		return fail(stderr, "Usage: mote swipe [sessionId] <x1> <y1> <x2> <y2> [durationMs] [--settle] [--json]")
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	x1, ok1 := parseFiniteNumber(rest[0])
	y1, ok2 := parseFiniteNumber(rest[1])
	x2, ok3 := parseFiniteNumber(rest[2])
	y2, ok4 := parseFiniteNumber(rest[3])
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return fail(stderr, "x1, y1, x2, y2 must be valid numbers.")
	}
	var durationMs *int
	if len(rest) >= 5 {
		parsed, ok := parseFiniteNumber(rest[4])
		if !ok || parsed < 0 {
			return fail(stderr, "durationMs must be a non-negative number.")
		}
		duration := int(math.Round(parsed))
		durationMs = &duration
	}
	normalized := x1 >= 0 && x1 <= 1 && y1 >= 0 && y1 <= 1 && x2 >= 0 && x2 <= 1 && y2 >= 0 && y2 <= 1
	var payload map[string]any
	if normalized {
		payload = map[string]any{"_tag": "swipe", "x1": x1, "y1": y1, "x2": x2, "y2": y2}
	} else {
		payload = map[string]any{"type": "swipe", "x1": x1, "y1": y1, "x2": x2, "y2": y2}
	}
	if durationMs != nil {
		payload["durationMs"] = *durationMs
	}
	applySettleFlags(args, payload)
	return postSessionInput(
		args,
		getenv,
		sessionID,
		payload,
		outputFormat,
		fmt.Sprintf("Swiped (%s, %s) -> (%s, %s) on session %s.",
			formatNumber(x1), formatNumber(y1), formatNumber(x2), formatNumber(y2), sessionID),
		30_000,
		stdout,
		stderr,
	)
}

func runFill(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	pos := args.Positionals
	if len(pos) == 0 {
		return fail(stderr, "Usage: mote fill [sessionId] <@ref | selector> <text> [--settle] [--json]")
	}
	explicit, rest := splitOptionalActionSession(pos, getenv)
	if len(rest) < 2 || rest[0] == "" {
		return fail(stderr, "Usage: mote fill [sessionId] <@ref | selector> <text> [--settle] [--json]")
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	target := rest[0]
	text := strings.Join(rest[1:], " ")
	payload := map[string]any{"type": "fill", "text": text}
	if strings.HasPrefix(target, "@") {
		payload["ref"] = target
	} else {
		payload["selector"] = target
	}
	if args.boolFlag("secret") || args.boolFlag("redact") {
		payload["redact"] = true
		payload["secret"] = true
	}
	applySettleFlags(args, payload)
	return postSessionInput(
		args,
		getenv,
		sessionID,
		payload,
		outputFormat,
		fmt.Sprintf("Filled %s on session %s.", target, sessionID),
		30_000,
		stdout,
		stderr,
	)
}

func runType(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	pos := args.Positionals
	if len(pos) == 0 {
		return fail(stderr, "Usage: mote type [sessionId] <text> [--settle] [--json]")
	}
	explicit, rest := splitOptionalActionSession(pos, getenv)
	if len(rest) == 0 {
		return fail(stderr, "Usage: mote type [sessionId] <text> [--settle] [--json]")
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	text := strings.Join(rest, " ")
	payload := map[string]any{"_tag": "text", "text": text}
	if args.boolFlag("secret") || args.boolFlag("redact") {
		payload["redact"] = true
		payload["secret"] = true
	}
	applySettleFlags(args, payload)
	return postSessionInput(
		args,
		getenv,
		sessionID,
		payload,
		outputFormat,
		fmt.Sprintf("Typed text on session %s.", sessionID),
		30_000,
		stdout,
		stderr,
	)
}

func runDeviceButton(button string, args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit := ""
	if len(args.Positionals) > 0 {
		if args.Positionals[0] == "" {
			return fail(stderr, "session id is required. Usage: mote %s [sessionId] [--settle] [--json]", button)
		}
		explicit = args.Positionals[0]
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	payload := map[string]any{"_tag": "button", "button": button}
	if args.boolFlag("settle") {
		payload["settle"] = true
	}
	return postSessionInput(
		args,
		getenv,
		sessionID,
		payload,
		outputFormat,
		fmt.Sprintf("Pressed %s on session %s.", button, sessionID),
		30_000,
		stdout,
		stderr,
	)
}

func runLock(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	return runDeviceButton("lock", args, getenv, stdout, stderr)
}

func runUnlock(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	return runDeviceButton("unlock", args, getenv, stdout, stderr)
}
