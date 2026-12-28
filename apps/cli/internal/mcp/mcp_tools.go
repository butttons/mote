package mcp

import (
	"encoding/binary"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
)

type mcpToolExecution struct {
	TaskSupport string `json:"taskSupport"`
}

type mcpToolDefinition struct {
	Name        string           `json:"name"`
	Title       string           `json:"title,omitempty"`
	Description string           `json:"description,omitempty"`
	InputSchema map[string]any   `json:"inputSchema"`
	Execution   mcpToolExecution `json:"execution"`
}

func mcpToolDefinitions() []mcpToolDefinition {
	schemas := mcpBuildToolSchemas()
	entry := func(name, title, description string) mcpToolDefinition {
		return mcpToolDefinition{
			Name:        name,
			Title:       title,
			Description: description,
			InputSchema: schemas[name],
			Execution:   mcpToolExecution{TaskSupport: "forbidden"},
		}
	}
	defs := []mcpToolDefinition{
		entry("session_status", "Simulator host status",
			"Query all configured mote hosts in parallel and return hosts, available devices, and active sessions."),
		entry("session_lease", "Lease a simulator",
			"Lease an iOS Simulator or Android Emulator session on the least-loaded healthy mote host for the requested platform."),
		entry("session_stop", "Stop a simulator session",
			"Stop a leased simulator session. Searches configured mote hosts when hostUrl is omitted."),
		entry("session_screenshot", "Capture a simulator screenshot",
			"Capture a PNG screenshot of a leased session, returning MCP image content plus url, width, and height metadata."),
		entry("session_input", "Send simulator input",
			"Send tap, swipe, text, key, or button input to a leased simulator session."),
		entry("session_snapshot", "Inspect simulator accessibility tree",
			"Capture the live accessibility tree of a leased session with @e1..@eN element refs, roles, labels, values, and frames (zero runner required)."),
		entry("session_open", "Open an app or URL in a simulator session",
			"Launch an app by bundle/package ID or open a deep-link URL in a leased simulator session."),
		entry("session_tap", "Tap a simulator session",
			`Tap a leased simulator session by element ref (e.g. "@e3"), selector (e.g. "label=Wi-Fi"), or normalized screen coordinates (x and y in 0..1). Pass settle=true to capture the post-action diff.`),
		entry("session_fill", "Fill an input field in a simulator session",
			`Tap an element by ref (e.g. "@e2") or selector (e.g. "id=email") and type text into it using native input. Pass settle=true to capture the post-action diff.`),
		entry("session_scroll", "Scroll a simulator session",
			"Scroll a leased simulator session in a semantic direction (up, down, left, right, top, bottom, or refresh) with optional amount (0.1..1.0) and settle=true."),
		entry("session_longpress", "Long-press an element or coordinate in a simulator session",
			`Press and hold an element ref (e.g. "@e3"), selector (e.g. "label=Message"), or normalized coordinates (x, y) for durationMs (default 800ms). Pass settle=true to capture the post-action diff.`),
		entry("session_wait", "Wait for a UI condition in a simulator session",
			"Poll native accessibility snapshots until text appears, text disappears (absent), or a selector matches, or until timeoutMs elapses."),
		entry("session_find", "Find accessibility elements in a simulator session",
			`Query the live accessibility tree by selector (e.g. "role=AXButton label=Continue", "id=submit") or text, optionally returning only existence/count via existsOnly=true.`),
		entry("session_diff", "Diff accessibility snapshots in a simulator session",
			"Capture a fresh accessibility snapshot and compare it against the previous cached snapshot, returning added, removed, and changed elements."),
		entry("session_swipe", "Swipe a simulator session",
			"Swipe a leased simulator session between normalized coordinates (x1, y1 to x2, y2 in 0..1)."),
		entry("session_type", "Type into a simulator session",
			"Type text into the focused field of a leased simulator session."),
		entry("session_button", "Press a simulator session button",
			"Press home, back, rotate, or app_switcher on a leased simulator session."),
		entry("session_logs", "Read simulator session logs",
			"Fetch recent device logs for a leased simulator session."),
		entry("session_activity", "Read simulator session activity",
			`Fetch session activity entries filtered by actor ("human" or "agent") and optional limit.`),
		entry("session_batch", "Run a batch of simulator actions in one round trip",
			`Execute an ordered sequence of input, wait, and snapshot actions (e.g. tap @e1 -> wait text "Email" -> fill @e2 "..." -> tap @e3) in a single HTTP round trip.`),
		entry("session_device", "Read or configure simulator device settings",
			"When called with no override fields, reads live iOS device settings (appearance, textSize, largerA11ySizes, increaseContrast, reduceMotion, reduceTransparency, showBorders, colorFilter, voiceOver, liquidGlass, orientation). When called with override fields, applies them live."),
		entry("session_rotate", "Rotate a simulator session",
			"Rotate an iOS simulator to portrait, portraitUpsideDown, landscapeLeft, landscapeRight, left, or right (or omit orientation to toggle)."),
		entry("session_shake", "Shake a simulator session",
			"Simulate a device shake gesture on an iOS simulator session."),
		entry("session_status_bar", "Override, list, or clear simulator status bar",
			"Control the iOS simulator status bar (time, battery level/state, wifi/cellular bars, data network, operator name) or list/clear overrides."),
	}
	boolProp := func(d string) map[string]any { return mcpPropBool(d) }
	defs = append(defs, mcpToolDefinition{
		Name:        "session_state",
		Title:       "Save, restore, list, or delete app state snapshots",
		Description: `Save or restore an app's data container as a named snapshot (requires sessionId, name, app), or list/delete saved states on the host (action "list" or "delete"). Scope is app data only (no Keychain or system permissions).`,
		InputSchema: mcpObjectSchema([]string{"action"}, map[string]any{
			"action":    mcpPropEnum("save, restore, list, or delete.", "save", "restore", "list", "delete"),
			"sessionId": mcpPropString("Session id (required for save and restore)."),
			"hostUrl":   mcpPropString("Optional host URL override."),
			"host":      mcpPropString("Optional host name or URL for list/delete when several hosts are configured."),
			"name":      mcpPropString("State name (required for save, restore, and delete)."),
			"app":       mcpPropString("Bundle id (iOS) or package id (Android); required for save and restore."),
			"launch":    mcpPropBool("Launch the app after restoring."),
		}),
		Execution: mcpToolExecution{TaskSupport: "forbidden"},
	})
	defs = append(defs, mcpToolDefinition{
		Name:        "host_prune",
		Title:       "Reclaim host disk space",
		Description: "Prune stale temp files, expired artifacts/recordings, orphaned mote-* simulator clones and build-cache staging dirs. Opt in to builds/native/states with olderThan or all. Use dryRun first.",
		InputSchema: mcpObjectSchema(nil, map[string]any{
			"host":       mcpPropString("Host name or URL (required with several hosts)."),
			"dryRun":     boolProp("Report only; delete nothing."),
			"olderThan":  mcpPropString(`Age threshold such as "7d" or "24h".`),
			"all":        boolProp("Also remove all unused cached builds, states and native helpers."),
			"builds":     boolProp("Prune cached builds."),
			"native":     boolProp("Prune stale compiled native helpers."),
			"states":     boolProp("Prune saved app states."),
			"recordings": boolProp("Prune expired recordings."),
			"artifacts":  boolProp("Prune expired artifacts."),
			"tmp":        boolProp("Prune stale temp files."),
			"orphans":    boolProp("Delete orphaned mote-* simulator clones."),
		}),
		Execution: mcpToolExecution{TaskSupport: "forbidden"},
	})
	defs = append(defs, mcpToolDefinition{
		Name:        "host_templates",
		Title:       "List device templates and golden template status",
		Description: "List device templates along with golden template (mote-template-*) status, warm/booting counts, and installed user apps.",
		InputSchema: mcpObjectSchema(nil, map[string]any{
			"host": mcpPropString("Host name or URL (required with several hosts)."),
		}),
		Execution: mcpToolExecution{TaskSupport: "forbidden"},
	})
	defs = append(defs, mcpToolDefinition{
		Name:        "host_template_promote",
		Title:       "Promote an iOS session to golden template",
		Description: "Shut down an active iOS clone session, atomically swap it into mote-template-<device>-<runtime>, remove the session without deleting its UDID, and recycle the warm pool.",
		InputSchema: mcpObjectSchema([]string{"sessionId"}, map[string]any{
			"host":        mcpPropString("Host name or URL (required with several hosts)."),
			"sessionId":   mcpPropNonEmptyString("Active iOS clone session ID to promote."),
			"recyclePool": boolProp("Recycle the warm pool for this template after promoting (default true)."),
		}),
		Execution: mcpToolExecution{TaskSupport: "forbidden"},
	})
	defs = append(defs, mcpToolDefinition{
		Name:        "host_template_reset",
		Title:       "Delete an iOS golden template",
		Description: "Delete the golden template (mote-template-<device>-<runtime>) for an iOS device and optionally recycle its warm pool.",
		InputSchema: mcpObjectSchema([]string{"device"}, map[string]any{
			"host":        mcpPropString("Host name or URL (required with several hosts)."),
			"device":      mcpPropNonEmptyString("Device name, ID, or UDID."),
			"runtime":     mcpPropString("Optional runtime filter (e.g. 26.4)."),
			"recyclePool": boolProp("Recycle the warm pool for this template after resetting (default true)."),
		}),
		Execution: mcpToolExecution{TaskSupport: "forbidden"},
	})
	defs = append(defs, mcpToolDefinition{
		Name:        "host_pool_recycle",
		Title:       "Recycle warm simulator pool clones",
		Description: "Drain ready warm clones and cancel in-flight warm boots for a specific device (or all devices if omitted), then trigger fresh replenishment.",
		InputSchema: mcpObjectSchema(nil, map[string]any{
			"host":    mcpPropString("Host name or URL (required with several hosts)."),
			"device":  mcpPropString("Optional device name, ID, or UDID to recycle."),
			"runtime": mcpPropString("Optional runtime filter (e.g. 26.4)."),
		}),
		Execution: mcpToolExecution{TaskSupport: "forbidden"},
	})
	for _, tool := range mcpForwardTools() {
		defs = append(defs, mcpToolDefinition{
			Name:        tool.name,
			Title:       tool.title,
			Description: tool.description,
			InputSchema: mcpObjectSchema(tool.required, tool.props),
			Execution:   mcpToolExecution{TaskSupport: "forbidden"},
		})
	}
	return defs
}

type mcpValidationError struct {
	message string
}

func (e *mcpValidationError) Error() string { return e.message }

func mcpInvalid(format string, args ...any) error {
	return &mcpValidationError{message: fmt.Sprintf(format, args...)}
}

type mcpNumberRule struct {
	min          *float64
	max          *float64
	exclusiveMin *float64
	integer      bool
}

func mcpNumberBound(value float64) *float64 {
	return &value
}

func mcpReceivedDescription(value any, present bool) string {
	if !present {
		return "undefined"
	}
	if value == nil {
		return "null"
	}
	switch value.(type) {
	case string:
		return "string"
	case bool:
		return "boolean"
	case float64, float32, int, int64:
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return fmt.Sprintf("%T", value)
	}
}

func mcpCheckNumber(value any, path string, rule mcpNumberRule) (float64, error) {
	number, ok := asNumber(value)
	if !ok {
		return 0, mcpInvalid("Invalid input: expected number, received %s at %s", mcpReceivedDescription(value, true), path)
	}
	if math.IsNaN(number) || math.IsInf(number, 0) {
		return 0, mcpInvalid("Invalid input: expected finite number at %s", path)
	}
	if rule.integer && math.Trunc(number) != number {
		return 0, mcpInvalid("Invalid input: expected integer, received %s at %s", client.FormatNumber(number), path)
	}
	if rule.min != nil && number < *rule.min {
		return 0, mcpInvalid("Invalid input: expected number to be >= %s at %s", client.FormatNumber(*rule.min), path)
	}
	if rule.max != nil && number > *rule.max {
		return 0, mcpInvalid("Invalid input: expected number to be <= %s at %s", client.FormatNumber(*rule.max), path)
	}
	if rule.exclusiveMin != nil && number <= *rule.exclusiveMin {
		return 0, mcpInvalid("Invalid input: expected number to be > %s at %s", client.FormatNumber(*rule.exclusiveMin), path)
	}
	return number, nil
}

func mcpRequireString(raw map[string]any, key, path string, minLen int) (string, error) {
	value, ok := raw[key]
	if !ok {
		return "", mcpInvalid("Invalid input: expected string, received undefined at %s", path)
	}
	text, ok := value.(string)
	if !ok {
		return "", mcpInvalid("Invalid input: expected string, received %s at %s", mcpReceivedDescription(value, true), path)
	}
	if len(text) < minLen {
		return "", mcpInvalid("Invalid input: string must contain at least %d character(s) at %s", minLen, path)
	}
	return text, nil
}

func mcpRequireEnum(raw map[string]any, key, path string, values ...string) (string, error) {
	text, err := mcpRequireString(raw, key, path, 0)
	if err != nil {
		return "", err
	}
	for _, value := range values {
		if text == value {
			return text, nil
		}
	}
	return "", mcpInvalid("Invalid option: expected one of %s at %s", strings.Join(values, "|"), path)
}

func mcpOptionalStringPtr(raw map[string]any, key, path string, minLen int) (*string, error) {
	value, ok := raw[key]
	if !ok {
		return nil, nil
	}
	text, ok := value.(string)
	if !ok {
		return nil, mcpInvalid("Invalid input: expected string, received %s at %s", mcpReceivedDescription(value, true), path)
	}
	if len(text) < minLen {
		return nil, mcpInvalid("Invalid input: string must contain at least %d character(s) at %s", minLen, path)
	}
	return &text, nil
}

func mcpOptionalStringValue(raw map[string]any, key, path string, minLen int) (string, error) {
	value, err := mcpOptionalStringPtr(raw, key, path, minLen)
	if err != nil || value == nil {
		return "", err
	}
	return *value, nil
}

func mcpOptionalEnumPtr(raw map[string]any, key, path string, values ...string) (*string, error) {
	text, err := mcpOptionalStringPtr(raw, key, path, 0)
	if err != nil || text == nil {
		return text, err
	}
	for _, value := range values {
		if *text == value {
			return text, nil
		}
	}
	return nil, mcpInvalid("Invalid option: expected one of %s at %s", strings.Join(values, "|"), path)
}

func mcpOptionalBoolPtr(raw map[string]any, key, path string) (*bool, error) {
	value, ok := raw[key]
	if !ok {
		return nil, nil
	}
	boolean, ok := value.(bool)
	if !ok {
		return nil, mcpInvalid("Invalid input: expected boolean, received %s at %s", mcpReceivedDescription(value, true), path)
	}
	return &boolean, nil
}

func mcpRequireBool(raw map[string]any, key, path string) (bool, error) {
	value, ok := raw[key]
	if !ok {
		return false, mcpInvalid("Invalid input: expected boolean, received undefined at %s", path)
	}
	boolean, ok := value.(bool)
	if !ok {
		return false, mcpInvalid("Invalid input: expected boolean, received %s at %s", mcpReceivedDescription(value, true), path)
	}
	return boolean, nil
}

func mcpOptionalNumberPtr(raw map[string]any, key, path string, rule mcpNumberRule) (*float64, error) {
	value, ok := raw[key]
	if !ok {
		return nil, nil
	}
	number, err := mcpCheckNumber(value, path, rule)
	if err != nil {
		return nil, err
	}
	return &number, nil
}

func mcpRequireNumber(raw map[string]any, key, path string, rule mcpNumberRule) (float64, error) {
	value, ok := raw[key]
	if !ok {
		return 0, mcpInvalid("Invalid input: expected number, received undefined at %s", path)
	}
	return mcpCheckNumber(value, path, rule)
}

func mcpRequireObject(raw map[string]any, key, path string) (map[string]any, error) {
	value, ok := raw[key]
	if !ok {
		return nil, mcpInvalid("Invalid input: expected object, received undefined at %s", path)
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, mcpInvalid("Invalid input: expected object, received %s at %s", mcpReceivedDescription(value, true), path)
	}
	return object, nil
}

func mcpRequireArray(raw map[string]any, key, path string) ([]any, error) {
	value, ok := raw[key]
	if !ok {
		return nil, mcpInvalid("Invalid input: expected array, received undefined at %s", path)
	}
	array, ok := value.([]any)
	if !ok {
		return nil, mcpInvalid("Invalid input: expected array, received %s at %s", mcpReceivedDescription(value, true), path)
	}
	return array, nil
}

func mcpSetOptionalString(target, raw map[string]any, key, path string, minLen int) error {
	value, err := mcpOptionalStringPtr(raw, key, path, minLen)
	if err != nil {
		return err
	}
	if value != nil {
		target[key] = *value
	}
	return nil
}

func mcpSetOptionalBool(target, raw map[string]any, key, path string) error {
	value, err := mcpOptionalBoolPtr(raw, key, path)
	if err != nil {
		return err
	}
	if value != nil {
		target[key] = *value
	}
	return nil
}

func mcpSetOptionalNumber(target, raw map[string]any, key, path string, rule mcpNumberRule) error {
	value, err := mcpOptionalNumberPtr(raw, key, path, rule)
	if err != nil {
		return err
	}
	if value != nil {
		target[key] = *value
	}
	return nil
}

func mcpOptionalStringArray(raw map[string]any, key, path string) ([]string, bool, error) {
	value, ok := raw[key]
	if !ok {
		return nil, false, nil
	}
	array, ok := value.([]any)
	if !ok {
		return nil, false, mcpInvalid("Invalid input: expected array, received %s at %s", mcpReceivedDescription(value, true), path)
	}
	result := make([]string, len(array))
	for index, item := range array {
		text, ok := item.(string)
		if !ok {
			return nil, false, mcpInvalid("Invalid input: expected string, received %s at %s.%d", mcpReceivedDescription(item, true), path, index)
		}
		result[index] = text
	}
	return result, true, nil
}

func mcpParseBaseSession(raw map[string]any) (sessionID, hostURL string, err error) {
	sessionID, err = mcpRequireString(raw, "sessionId", "sessionId", 1)
	if err != nil {
		return "", "", err
	}
	hostURL, err = mcpOptionalStringValue(raw, "hostUrl", "hostUrl", 0)
	if err != nil {
		return "", "", err
	}
	return sessionID, hostURL, nil
}

func mcpSessionURL(host client.Host, sessionID, suffix string) string {
	return strings.TrimRight(host.URL, "/") + "/api/sessions/" + mcpEncodeURIComponent(sessionID) + suffix
}

func (s *mcpServer) executeTool(name string, raw map[string]any) (mcpToolResult, error) {
	switch name {
	case "session_status":
		value, err := s.toolSimStatus()
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_lease":
		value, err := s.toolSimLease(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_stop":
		value, err := s.toolSimStop(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_screenshot":
		return s.toolSimScreenshot(raw)
	case "session_input":
		value, err := s.toolSimInput(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_snapshot":
		value, err := s.toolSessionSnapshot(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_open":
		value, err := s.toolSessionOpen(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_tap":
		value, err := s.toolSessionTap(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_fill":
		value, err := s.toolSessionFill(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_scroll":
		value, err := s.toolSessionScroll(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_longpress":
		value, err := s.toolSessionLongpress(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_wait":
		value, err := s.toolSessionWait(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_find":
		value, err := s.toolSessionFind(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_diff":
		value, err := s.toolSessionDiff(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_swipe":
		value, err := s.toolSessionSwipe(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_type":
		value, err := s.toolSessionType(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_button":
		value, err := s.toolSessionButton(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_logs":
		value, err := s.toolSessionLogs(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_activity":
		value, err := s.toolSessionActivity(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_batch":
		value, err := s.toolSessionBatch(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_device":
		value, err := s.toolSessionDevice(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_rotate":
		value, err := s.toolSessionRotate(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_shake":
		value, err := s.toolSessionShake(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_status_bar":
		value, err := s.toolSessionStatusBar(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "session_state":
		value, err := s.toolSessionState(raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "host_prune":
		value, err := mcpHostPrune(s, raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "host_templates":
		value, err := mcpHostTemplates(s, raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "host_template_promote":
		value, err := mcpTemplatePromote(s, raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "host_template_reset":
		value, err := mcpTemplateReset(s, raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	case "host_pool_recycle":
		value, err := mcpWarmPoolRecycle(s, raw)
		if err != nil {
			return mcpToolResult{}, err
		}
		return mcpJSONResult(value), nil
	default:
		if tool, ok := mcpFindForwardTool(name); ok {
			value, err := s.toolForward(tool, raw)
			if err != nil {
				return mcpToolResult{}, err
			}
			return mcpJSONResult(value), nil
		}
		return mcpToolResult{}, fmt.Errorf("unknown tool %s", name)
	}
}

// ---------------------------------------------------------------------------
// session_status

type mcpHostStatus struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	OK       bool   `json:"ok"`
	Error    string `json:"error,omitempty"`
	Health   any    `json:"health,omitempty"`
	Devices  any    `json:"devices,omitempty"`
	Sessions any    `json:"sessions,omitempty"`
}

func (s *mcpServer) fetchMCPHostStatus(host client.Host, timeoutMs int) mcpHostStatus {
	type fetchResult struct {
		value any
		err   error
	}
	var raw [3]fetchResult
	var wg sync.WaitGroup
	paths := [3]string{"/api/health", "/api/devices", "/api/sessions"}
	for index := 0; index < 3; index++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			raw[index].value, raw[index].err = s.client.requestJSON(
				http.MethodGet,
				strings.TrimRight(host.URL, "/")+paths[index],
				nil,
				timeoutMs,
				host.Token,
			)
		}(index)
	}
	wg.Wait()
	for _, item := range raw {
		if item.err != nil {
			return mcpHostStatus{Name: host.Name, URL: host.URL, OK: false, Error: item.err.Error()}
		}
	}
	sessionsValue, ok := asArray(raw[2].value)
	if !ok {
		return mcpHostStatus{Name: host.Name, URL: host.URL, OK: false, Error: "Invalid sessions response"}
	}
	sessions := make([]any, 0, len(sessionsValue))
	for _, item := range sessionsValue {
		if object, ok := asObject(item); ok {
			if status, ok := asString(object["status"]); ok && status == "stopped" {
				continue
			}
		}
		sessions = append(sessions, item)
	}
	return mcpHostStatus{
		Name:     host.Name,
		URL:      host.URL,
		OK:       true,
		Health:   raw[0].value,
		Devices:  raw[1].value,
		Sessions: sessions,
	}
}

func (s *mcpServer) toolSimStatus() (any, error) {
	hosts := client.LoadHosts(s.client.getenv)
	results := make([]mcpHostStatus, len(hosts))
	var wg sync.WaitGroup
	for index, host := range hosts {
		wg.Add(1)
		go func(index int, host client.Host) {
			defer wg.Done()
			results[index] = s.fetchMCPHostStatus(host, 5000)
		}(index, host)
	}
	wg.Wait()
	return map[string]any{"hosts": results}, nil
}

// ---------------------------------------------------------------------------
// session_lease

type mcpSimLeaseArgs struct {
	Platform           string
	Device             string
	HasDevice          bool
	Name               *string
	IdleTimeoutMinutes *float64
	Record             *bool
	Persist            *bool
	Agent              string
	GitCommit          string
	GitBranch          string
	URL                string
	Runtime            string
	Host               string
}

func mcpParseSimLeaseArgs(raw map[string]any) (mcpSimLeaseArgs, error) {
	var args mcpSimLeaseArgs
	platform, err := mcpRequireEnum(raw, "platform", "platform", "ios", "android")
	if err != nil {
		return args, err
	}
	args.Platform = platform
	device, err := mcpOptionalStringPtr(raw, "device", "device", 0)
	if err != nil {
		return args, err
	}
	if device != nil {
		args.Device = *device
		args.HasDevice = true
	}
	args.Name, err = mcpOptionalStringPtr(raw, "name", "name", 0)
	if err != nil {
		return args, err
	}
	args.IdleTimeoutMinutes, err = mcpOptionalNumberPtr(raw, "idleTimeoutMinutes", "idleTimeoutMinutes", mcpNumberRule{exclusiveMin: mcpNumberBound(0)})
	if err != nil {
		return args, err
	}
	args.Record, err = mcpOptionalBoolPtr(raw, "record", "record")
	if err != nil {
		return args, err
	}
	args.Persist, err = mcpOptionalBoolPtr(raw, "persist", "persist")
	if err != nil {
		return args, err
	}
	if args.Agent, err = mcpOptionalStringValue(raw, "agent", "agent", 0); err != nil {
		return args, err
	}
	if args.GitCommit, err = mcpOptionalStringValue(raw, "gitCommit", "gitCommit", 0); err != nil {
		return args, err
	}
	if args.GitBranch, err = mcpOptionalStringValue(raw, "gitBranch", "gitBranch", 0); err != nil {
		return args, err
	}
	if args.URL, err = mcpOptionalStringValue(raw, "url", "url", 0); err != nil {
		return args, err
	}
	if args.Runtime, err = mcpOptionalStringValue(raw, "runtime", "runtime", 0); err != nil {
		return args, err
	}
	if args.Host, err = mcpOptionalStringValue(raw, "host", "host", 0); err != nil {
		return args, err
	}
	return args, nil
}

type mcpProbeResult struct {
	host    client.Host
	ok      bool
	health  map[string]any
	devices []any
	err     error
}

func (s *mcpServer) probeMCPHosts(hosts []client.Host, timeoutMs int) []mcpProbeResult {
	results := make([]mcpProbeResult, len(hosts))
	var wg sync.WaitGroup
	for index, host := range hosts {
		wg.Add(1)
		go func(index int, host client.Host) {
			defer wg.Done()
			healthValue, err := s.client.requestJSON(
				http.MethodGet,
				strings.TrimRight(host.URL, "/")+"/api/health",
				nil,
				timeoutMs,
				host.Token,
			)
			if err != nil {
				results[index] = mcpProbeResult{host: host, ok: false, err: err}
				return
			}
			health, _ := asObject(healthValue)
			if health == nil {
				health = map[string]any{}
			}
			devices := []any{}
			if devicesValue, err := s.client.requestJSON(
				http.MethodGet,
				strings.TrimRight(host.URL, "/")+"/api/devices",
				nil,
				timeoutMs,
				host.Token,
			); err == nil {
				if parsed, ok := asArray(devicesValue); ok {
					devices = parsed
				}
			}
			results[index] = mcpProbeResult{host: host, ok: true, health: health, devices: devices}
		}(index, host)
	}
	wg.Wait()
	return results
}

func mcpSelectBestHost(probes []mcpProbeResult, platform string) *mcpProbeResult {
	type candidate struct {
		index       int
		utilization float64
		warm        float64
	}
	candidates := []candidate{}
	for index, probe := range probes {
		if !probe.ok {
			continue
		}
		if status, ok := asString(probe.health["status"]); ok && status == "offline" {
			continue
		}
		maxSessions := numberOr(probe.health["maxSessions"], 0)
		activeSessions := numberOr(probe.health["activeSessions"], 0)
		if maxSessions <= 0 || activeSessions >= maxSessions {
			continue
		}
		hasPlatform := false
		warm := 0.0
		for _, device := range probe.devices {
			object, ok := asObject(device)
			if !ok {
				continue
			}
			if devicePlatform, ok := asString(object["platform"]); !ok || devicePlatform != platform {
				continue
			}
			hasPlatform = true
			warm += numberOr(object["warm"], 0)
		}
		if !hasPlatform {
			continue
		}
		candidates = append(candidates, candidate{
			index:       index,
			utilization: activeSessions / maxSessions,
			warm:        warm,
		})
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.Slice(candidates, func(i, j int) bool {
		left, right := candidates[i], candidates[j]
		if left.utilization != right.utilization {
			return left.utilization < right.utilization
		}
		if left.warm != right.warm {
			return left.warm > right.warm
		}
		return left.index < right.index
	})
	return &probes[candidates[0].index]
}

func (s *mcpServer) toolSimLease(raw map[string]any) (any, error) {
	args, err := mcpParseSimLeaseArgs(raw)
	if err != nil {
		return nil, err
	}
	hosts := client.LoadHosts(s.client.getenv)
	if args.Host != "" {
		selected, hostErr := client.SelectHostByFlag(hosts, args.Host, s.client.getenv)
		if hostErr != nil {
			return nil, hostErr
		}
		hosts = selected
	}
	var host client.Host
	if len(hosts) == 1 {
		host = hosts[0]
	} else {
		probes := s.probeMCPHosts(hosts, 3000)
		selection := mcpSelectBestHost(probes, args.Platform)
		if selection == nil {
			details := make([]string, 0, len(probes))
			for _, probe := range probes {
				if probe.ok {
					status := "unknown"
					if value, exists := probe.health["status"]; exists && value != nil {
						if text, ok := value.(string); ok {
							status = text
						} else {
							status = fmt.Sprint(value)
						}
					}
					active := numberOr(probe.health["activeSessions"], 0)
					maxSessions := numberOr(probe.health["maxSessions"], 0)
					details = append(details, fmt.Sprintf(
						"%s (%s): %s, %s/%s active",
						probe.host.Name, probe.host.URL, status,
						client.FormatNumber(active), client.FormatNumber(maxSessions),
					))
				} else {
					details = append(details, fmt.Sprintf("%s (%s): %v", probe.host.Name, probe.host.URL, probe.err))
				}
			}
			message := fmt.Sprintf("No healthy host with a free %s slot.", args.Platform)
			if len(details) > 0 {
				message += " " + strings.Join(details, "; ")
			}
			return nil, fmt.Errorf("%s", message)
		}
		host = selection.host
	}

	body := map[string]any{
		"platform":   args.Platform,
		"templateId": args.Device,
		"name":       nil,
	}
	if runtime := strings.TrimSpace(args.Runtime); runtime != "" {
		body["runtime"] = runtime
	}
	if args.Name != nil {
		body["name"] = *args.Name
	}
	if args.IdleTimeoutMinutes != nil {
		body["idleTimeoutSec"] = int(math.Round(*args.IdleTimeoutMinutes * 60))
	}
	if args.Record != nil {
		body["record"] = *args.Record
	}
	if args.Persist != nil {
		body["persist"] = *args.Persist
	}
	if agent := strings.TrimSpace(args.Agent); agent != "" {
		body["agent"] = agent
	}
	if commit := strings.TrimSpace(args.GitCommit); commit != "" {
		body["gitCommit"] = commit
	}
	if branch := strings.TrimSpace(args.GitBranch); branch != "" {
		body["gitBranch"] = branch
	}
	if value := strings.TrimSpace(args.URL); value != "" {
		body["url"] = value
	}

	response, err := s.client.requestJSON(
		http.MethodPost,
		strings.TrimRight(host.URL, "/")+"/api/sessions",
		body,
		120_000,
		host.Token,
	)
	if err != nil {
		return nil, err
	}
	session, _ := asObject(response)
	sessionID := ""
	if session != nil {
		sessionID, _ = asString(session["id"])
	}
	if session != nil && sessionID == "" {
		if nested, ok := asObject(session["session"]); ok {
			if nestedID, ok := asString(nested["id"]); ok && nestedID != "" {
				session = nested
				sessionID = nestedID
			}
		}
	}
	var device any
	if session != nil {
		if value, exists := session["device"]; exists && value != nil {
			device = value
		}
	}
	if device == nil {
		templateID := ""
		name := args.Platform
		if args.HasDevice {
			templateID = args.Device
			name = args.Device
		}
		device = map[string]any{
			"templateId": templateID,
			"name":       name,
			"runtime":    "",
		}
	}
	explicitViewURL := mcpExplicitViewURL(session)
	viewURL := mcpSessionViewURL(s.client.getenv, host.URL, sessionID, explicitViewURL)
	result := map[string]any{
		"hostUrl":   host.URL,
		"sessionId": sessionID,
		"device":    device,
		"viewUrl":   viewURL,
	}
	if session != nil {
		if persist, ok := session["persist"].(bool); ok && persist {
			result["persist"] = true
		}
		if resumed, ok := session["resumed"].(bool); ok && resumed {
			result["resumed"] = true
		}
	}
	return result, nil
}

// ---------------------------------------------------------------------------
// session_stop / session_screenshot / session_input

func (s *mcpServer) toolSimStop(raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	forget, err := mcpOptionalBoolPtr(raw, "forget", "forget")
	if err != nil {
		return nil, err
	}
	forgetEnabled := forget != nil && *forget
	host, value, err := mcpAttemptOnHosts(s.client, hostURL, func(host client.Host) (any, error) {
		if forgetEnabled {
			return s.client.requestJSON(
				http.MethodDelete,
				mcpSessionURL(host, sessionID, "?forget=true"),
				nil,
				30_000,
				host.Token,
			)
		}
		return s.client.requestJSON(
			http.MethodPost,
			mcpSessionURL(host, sessionID, "/stop"),
			map[string]any{},
			30_000,
			host.Token,
		)
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"hostUrl":   host.URL,
		"sessionId": sessionID,
		"session":   value,
	}, nil
}

type mcpScreenshotMetadata struct {
	URL    string  `json:"url"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

func mcpPNGDimensions(data []byte) (float64, float64, bool) {
	if len(data) < 24 {
		return 0, 0, false
	}
	signature := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}
	for index, expected := range signature {
		if data[index] != expected {
			return 0, 0, false
		}
	}
	width := binary.BigEndian.Uint32(data[16:20])
	height := binary.BigEndian.Uint32(data[20:24])
	if width == 0 || height == 0 {
		return 0, 0, false
	}
	return float64(width), float64(height), true
}

func (s *mcpServer) toolSimScreenshot(raw map[string]any) (mcpToolResult, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return mcpToolResult{}, err
	}
	shotBody := map[string]any{}
	mimeType := "image/png"
	if w, ok := raw["window"].(bool); ok && w {
		shotBody["window"] = true
	}
	if f := strings.ToLower(mcpStr(raw, "format")); f == "jpeg" || f == "jpg" {
		shotBody["format"] = "jpeg"
		mimeType = "image/jpeg"
		if q, ok := raw["quality"].(float64); ok && q >= 1 && q <= 100 {
			shotBody["quality"] = q
		}
	}
	type capturedScreenshot struct {
		url    string
		width  float64
		height float64
		bytes  []byte
	}
	_, captured, err := mcpAttemptOnHosts(s.client, hostURL, func(host client.Host) (capturedScreenshot, error) {
		value, err := s.client.requestJSON(
			http.MethodPost,
			mcpSessionURL(host, sessionID, "/screenshot"),
			shotBody,
			60_000,
			host.Token,
		)
		if err != nil {
			return capturedScreenshot{}, err
		}
		screenshot, _ := asObject(value)
		artifactURL := ""
		if screenshot != nil {
			if rawURL, ok := asString(screenshot["url"]); ok && rawURL != "" {
				if resolved, resolveErr := mcpResolveURLReference(host.URL, rawURL); resolveErr == nil {
					artifactURL = resolved
				}
			}
		}
		if artifactURL == "" && screenshot != nil {
			if name, ok := asString(screenshot["name"]); ok && name != "" {
				artifactURL = strings.TrimRight(host.URL, "/") + "/api/artifacts/" + mcpEncodeURIComponent(name)
			}
		}
		if artifactURL == "" {
			return capturedScreenshot{}, fmt.Errorf("Screenshot response did not include an artifact URL.")
		}
		data, err := s.client.requestBytes(artifactURL, 60_000, host.Token)
		if err != nil {
			return capturedScreenshot{}, err
		}
		fallbackWidth, fallbackHeight, hasFallback := mcpPNGDimensions(data)
		width := float64(0)
		height := float64(0)
		if screenshot != nil {
			if value, ok := asNumber(screenshot["width"]); ok {
				width = value
			} else if hasFallback {
				width = fallbackWidth
			}
			if value, ok := asNumber(screenshot["height"]); ok {
				height = value
			} else if hasFallback {
				height = fallbackHeight
			}
		} else if hasFallback {
			width = fallbackWidth
			height = fallbackHeight
		}
		return capturedScreenshot{url: artifactURL, width: width, height: height, bytes: data}, nil
	})
	if err != nil {
		return mcpToolResult{}, err
	}
	metadata := mcpScreenshotMetadata{URL: captured.url, Width: captured.width, Height: captured.height}
	return mcpToolResult{
		Content: []mcpContent{
			mcpImageResult(mcpBase64Encode(captured.bytes), mimeType),
			{Type: "text", Text: mcpPrettyJSON(metadata)},
		},
	}, nil
}

func mcpParseSimInputPayload(raw map[string]any, path string) (map[string]any, error) {
	tag, err := mcpRequireString(raw, "_tag", path+"._tag", 0)
	if err != nil {
		return nil, err
	}
	clean := map[string]any{"_tag": tag}
	switch tag {
	case "tap":
		x, err := mcpRequireNumber(raw, "x", path+".x", mcpNumberRule{})
		if err != nil {
			return nil, err
		}
		y, err := mcpRequireNumber(raw, "y", path+".y", mcpNumberRule{})
		if err != nil {
			return nil, err
		}
		clean["x"] = x
		clean["y"] = y
	case "swipe":
		values := map[string]float64{}
		for _, key := range []string{"x1", "y1", "x2", "y2"} {
			number, err := mcpRequireNumber(raw, key, path+"."+key, mcpNumberRule{})
			if err != nil {
				return nil, err
			}
			values[key] = number
		}
		for _, key := range []string{"x1", "y1", "x2", "y2"} {
			clean[key] = values[key]
		}
		duration, err := mcpOptionalNumberPtr(raw, "durationMs", path+".durationMs", mcpNumberRule{min: mcpNumberBound(0)})
		if err != nil {
			return nil, err
		}
		if duration != nil {
			clean["durationMs"] = *duration
		}
	case "text":
		text, err := mcpRequireString(raw, "text", path+".text", 0)
		if err != nil {
			return nil, err
		}
		clean["text"] = text
	case "key":
		key, err := mcpRequireString(raw, "key", path+".key", 1)
		if err != nil {
			return nil, err
		}
		clean["key"] = key
	case "button":
		button, err := mcpRequireEnum(raw, "button", path+".button", "home", "back", "rotate", "app_switcher")
		if err != nil {
			return nil, err
		}
		clean["button"] = button
	default:
		return nil, mcpInvalid(`Invalid discriminator value. Expected "tap"|"swipe"|"text"|"key"|"button" at %s._tag`, path)
	}
	return clean, nil
}

func (s *mcpServer) sendSessionInputRaw(sessionID, hostURL string, payload map[string]any, timeoutMs int) (map[string]any, error) {
	host, value, err := mcpAttemptOnHosts(s.client, hostURL, func(host client.Host) (any, error) {
		return s.client.requestJSON(
			http.MethodPost,
			mcpSessionURL(host, sessionID, "/input"),
			payload,
			timeoutMs,
			host.Token,
		)
	})
	if err != nil {
		return nil, err
	}
	return mcpSpreadResult(host.URL, value), nil
}

func (s *mcpServer) toolSimInput(raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	inputRaw, err := mcpRequireObject(raw, "input", "input")
	if err != nil {
		return nil, err
	}
	payload, err := mcpParseSimInputPayload(inputRaw, "input")
	if err != nil {
		return nil, err
	}
	return s.sendSessionInputRaw(sessionID, hostURL, payload, 30_000)
}

// ---------------------------------------------------------------------------
// session_snapshot / session_open / session_diff

func (s *mcpServer) toolSessionSnapshot(raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	for _, key := range []string{"role", "textContains", "id"} {
		if v := mcpStr(raw, key); v != "" {
			q.Set(key, v)
		}
	}
	if n, ok := raw["maxNodes"].(float64); ok && n > 0 {
		q.Set("maxNodes", strconv.Itoa(int(n)))
	}
	if b, ok := raw["inViewport"].(bool); ok && b {
		q.Set("inViewport", "true")
	}
	snapshotSuffix := "/snapshot"
	if len(q) > 0 {
		snapshotSuffix += "?" + q.Encode()
	}
	host, value, err := mcpAttemptOnHosts(s.client, hostURL, func(host client.Host) (any, error) {
		return s.client.requestJSON(http.MethodGet, mcpSessionURL(host, sessionID, snapshotSuffix), nil, 30_000, host.Token)
	})
	if err != nil {
		return nil, err
	}
	object, _ := asObject(value)
	elapsed := numberOr(nil, 0)
	elements := []any{}
	if object != nil {
		elapsed = numberOr(object["elapsedMs"], 0)
		if parsed, ok := asArray(object["elements"]); ok {
			elements = parsed
		}
	}
	out := map[string]any{
		"hostUrl":   host.URL,
		"ok":        true,
		"elapsedMs": elapsed,
		"elements":  elements,
	}
	if object != nil {
		for _, k := range []string{"truncated", "totalElements", "matched"} {
			if v, ok := object[k]; ok {
				out[k] = v
			}
		}
	}
	return out, nil
}

func (s *mcpServer) toolSessionOpen(raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	app, err := mcpRequireString(raw, "app", "app", 1)
	if err != nil {
		return nil, err
	}
	host, value, err := mcpAttemptOnHosts(s.client, hostURL, func(host client.Host) (any, error) {
		return s.client.requestJSON(
			http.MethodPost,
			mcpSessionURL(host, sessionID, "/open"),
			map[string]any{"app": app},
			30_000,
			host.Token,
		)
	})
	if err != nil {
		return nil, err
	}
	return mcpSpreadResult(host.URL, value), nil
}

func (s *mcpServer) toolSessionDiff(raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	host, value, err := mcpAttemptOnHosts(s.client, hostURL, func(host client.Host) (any, error) {
		return s.client.requestJSON(http.MethodGet, mcpSessionURL(host, sessionID, "/diff"), nil, 30_000, host.Token)
	})
	if err != nil {
		return nil, err
	}
	object, _ := asObject(value)
	hadPrevious := false
	elapsed := 0.0
	var diff any
	elements := []any{}
	if object != nil {
		if parsed, ok := object["hadPrevious"].(bool); ok {
			hadPrevious = parsed
		}
		elapsed = numberOr(object["elapsedMs"], 0)
		if value, exists := object["diff"]; exists && value != nil {
			diff = value
		}
		if parsed, ok := asArray(object["elements"]); ok {
			elements = parsed
		}
	}
	if diff == nil {
		diff = map[string]any{
			"added":   []any{},
			"removed": []any{},
			"changed": []any{},
		}
	}
	return map[string]any{
		"hostUrl":     host.URL,
		"ok":          true,
		"hadPrevious": hadPrevious,
		"elapsedMs":   elapsed,
		"diff":        diff,
		"elements":    elements,
	}, nil
}

// ---------------------------------------------------------------------------
// session_tap / fill / scroll / longpress / swipe / type / button

func (s *mcpServer) toolSessionTap(raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	ref, err := mcpOptionalStringPtr(raw, "ref", "ref", 1)
	if err != nil {
		return nil, err
	}
	selector, err := mcpOptionalStringPtr(raw, "selector", "selector", 1)
	if err != nil {
		return nil, err
	}
	x, err := mcpOptionalNumberPtr(raw, "x", "x", mcpNumberRule{min: mcpNumberBound(0), max: mcpNumberBound(1)})
	if err != nil {
		return nil, err
	}
	y, err := mcpOptionalNumberPtr(raw, "y", "y", mcpNumberRule{min: mcpNumberBound(0), max: mcpNumberBound(1)})
	if err != nil {
		return nil, err
	}
	settle, err := mcpOptionalBoolPtr(raw, "settle", "settle")
	if err != nil {
		return nil, err
	}
	if ref == nil && selector == nil && (x == nil || y == nil) {
		return nil, mcpInvalid(`Invalid input: Provide "ref", "selector", or both "x" and "y".`)
	}
	payload := map[string]any{}
	includeSettle := settle != nil && *settle
	if selector != nil {
		payload["type"] = "tap"
		payload["selector"] = *selector
		if includeSettle {
			payload["settle"] = true
		}
	} else if ref != nil {
		payload["type"] = "tap"
		payload["ref"] = *ref
		if includeSettle {
			payload["settle"] = true
		}
	} else if x != nil && y != nil {
		payload["_tag"] = "tap"
		payload["x"] = *x
		payload["y"] = *y
		if includeSettle {
			payload["settle"] = true
		}
	} else {
		return nil, fmt.Errorf(`session_tap requires "ref", "selector", or both "x" and "y".`)
	}
	return s.sendSessionInputRaw(sessionID, hostURL, payload, 30_000)
}

func (s *mcpServer) toolSessionFill(raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	ref, err := mcpOptionalStringPtr(raw, "ref", "ref", 1)
	if err != nil {
		return nil, err
	}
	selector, err := mcpOptionalStringPtr(raw, "selector", "selector", 1)
	if err != nil {
		return nil, err
	}
	text, err := mcpRequireString(raw, "text", "text", 0)
	if err != nil {
		return nil, err
	}
	settle, err := mcpOptionalBoolPtr(raw, "settle", "settle")
	if err != nil {
		return nil, err
	}
	if selector == nil && ref == nil {
		return nil, mcpInvalid(`Invalid input: Provide either "ref" or "selector".`)
	}
	payload := map[string]any{"type": "fill", "text": text}
	if selector != nil {
		payload["selector"] = *selector
	} else {
		payload["ref"] = *ref
	}
	if settle != nil && *settle {
		payload["settle"] = true
	}
	return s.sendSessionInputRaw(sessionID, hostURL, payload, 30_000)
}

func (s *mcpServer) toolSessionScroll(raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	direction, err := mcpRequireEnum(raw, "direction", "direction", "up", "down", "left", "right", "top", "bottom", "refresh")
	if err != nil {
		return nil, err
	}
	amount, err := mcpOptionalNumberPtr(raw, "amount", "amount", mcpNumberRule{min: mcpNumberBound(0.1), max: mcpNumberBound(1)})
	if err != nil {
		return nil, err
	}
	settle, err := mcpOptionalBoolPtr(raw, "settle", "settle")
	if err != nil {
		return nil, err
	}
	payload := map[string]any{"type": "scroll", "direction": direction}
	if amount != nil {
		payload["amount"] = *amount
	}
	if settle != nil && *settle {
		payload["settle"] = true
	}
	return s.sendSessionInputRaw(sessionID, hostURL, payload, 30_000)
}

func (s *mcpServer) toolSessionLongpress(raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	ref, err := mcpOptionalStringPtr(raw, "ref", "ref", 1)
	if err != nil {
		return nil, err
	}
	selector, err := mcpOptionalStringPtr(raw, "selector", "selector", 1)
	if err != nil {
		return nil, err
	}
	x, err := mcpOptionalNumberPtr(raw, "x", "x", mcpNumberRule{min: mcpNumberBound(0), max: mcpNumberBound(1)})
	if err != nil {
		return nil, err
	}
	y, err := mcpOptionalNumberPtr(raw, "y", "y", mcpNumberRule{min: mcpNumberBound(0), max: mcpNumberBound(1)})
	if err != nil {
		return nil, err
	}
	durationMs, err := mcpOptionalNumberPtr(raw, "durationMs", "durationMs", mcpNumberRule{exclusiveMin: mcpNumberBound(0)})
	if err != nil {
		return nil, err
	}
	settle, err := mcpOptionalBoolPtr(raw, "settle", "settle")
	if err != nil {
		return nil, err
	}
	if ref == nil && selector == nil && (x == nil || y == nil) {
		return nil, mcpInvalid(`Invalid input: Provide "ref", "selector", or both "x" and "y".`)
	}
	payload := map[string]any{"type": "longpress"}
	if selector != nil {
		payload["selector"] = *selector
	} else if ref != nil {
		payload["ref"] = *ref
	} else if x != nil && y != nil {
		payload["x"] = *x
		payload["y"] = *y
	} else {
		return nil, fmt.Errorf(`session_longpress requires "ref", "selector", or both "x" and "y".`)
	}
	if durationMs != nil {
		payload["durationMs"] = *durationMs
	}
	if settle != nil && *settle {
		payload["settle"] = true
	}
	timeoutMs := 30_000
	if durationMs != nil {
		if candidate := int(math.Max(30_000, *durationMs+15_000)); candidate > timeoutMs {
			timeoutMs = candidate
		}
	} else if candidate := 800 + 15_000; candidate > timeoutMs {
		timeoutMs = candidate
	}
	return s.sendSessionInputRaw(sessionID, hostURL, payload, timeoutMs)
}

func (s *mcpServer) toolSessionSwipe(raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	coordinates := map[string]float64{}
	for _, key := range []string{"x1", "y1", "x2", "y2"} {
		value, err := mcpRequireNumber(raw, key, key, mcpNumberRule{min: mcpNumberBound(0), max: mcpNumberBound(1)})
		if err != nil {
			return nil, err
		}
		coordinates[key] = value
	}
	durationMs, err := mcpOptionalNumberPtr(raw, "durationMs", "durationMs", mcpNumberRule{min: mcpNumberBound(0)})
	if err != nil {
		return nil, err
	}
	settle, err := mcpOptionalBoolPtr(raw, "settle", "settle")
	if err != nil {
		return nil, err
	}
	payload := map[string]any{
		"_tag": "swipe",
		"x1":   coordinates["x1"],
		"y1":   coordinates["y1"],
		"x2":   coordinates["x2"],
		"y2":   coordinates["y2"],
	}
	if durationMs != nil {
		payload["durationMs"] = *durationMs
	}
	if settle != nil && *settle {
		payload["settle"] = true
	}
	return s.sendSessionInputRaw(sessionID, hostURL, payload, 30_000)
}

func (s *mcpServer) toolSessionType(raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	text, err := mcpRequireString(raw, "text", "text", 0)
	if err != nil {
		return nil, err
	}
	return s.sendSessionInputRaw(sessionID, hostURL, map[string]any{"_tag": "text", "text": text}, 30_000)
}

func (s *mcpServer) toolSessionButton(raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	button, err := mcpRequireEnum(raw, "button", "button", "home", "back", "rotate", "app_switcher")
	if err != nil {
		return nil, err
	}
	settle, err := mcpOptionalBoolPtr(raw, "settle", "settle")
	if err != nil {
		return nil, err
	}
	payload := map[string]any{"_tag": "button", "button": button}
	if settle != nil && *settle {
		payload["settle"] = true
	}
	return s.sendSessionInputRaw(sessionID, hostURL, payload, 30_000)
}

// ---------------------------------------------------------------------------
// session_wait / session_find

func (s *mcpServer) toolSessionWait(raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	text, err := mcpOptionalStringPtr(raw, "text", "text", 1)
	if err != nil {
		return nil, err
	}
	absent, err := mcpOptionalStringPtr(raw, "absent", "absent", 1)
	if err != nil {
		return nil, err
	}
	selector, err := mcpOptionalStringPtr(raw, "selector", "selector", 1)
	if err != nil {
		return nil, err
	}
	timeoutMs, err := mcpOptionalNumberPtr(raw, "timeoutMs", "timeoutMs", mcpNumberRule{exclusiveMin: mcpNumberBound(0)})
	if err != nil {
		return nil, err
	}
	exact, err := mcpOptionalBoolPtr(raw, "exact", "exact")
	if err != nil {
		return nil, err
	}
	idle, err := mcpOptionalBoolPtr(raw, "idle", "idle")
	if err != nil {
		return nil, err
	}
	idleRequested := idle != nil && *idle
	if text == nil && absent == nil && selector == nil && !idleRequested {
		return nil, mcpInvalid(`Invalid input: Provide at least one of "text", "absent", "selector", or "idle": true.`)
	}
	payload := map[string]any{}
	if text != nil {
		payload["text"] = *text
	}
	if absent != nil {
		payload["absent"] = *absent
	}
	if selector != nil {
		payload["selector"] = *selector
	}
	if timeoutMs != nil {
		payload["timeoutMs"] = *timeoutMs
	}
	if exact != nil && *exact {
		payload["exact"] = true
	}
	if idleRequested {
		payload["idle"] = true
	}
	effectiveTimeout := 10_000.0
	if timeoutMs != nil {
		effectiveTimeout = *timeoutMs
	}
	requestTimeout := int(math.Max(30_000, effectiveTimeout+10_000))
	host, value, err := mcpAttemptOnHosts(s.client, hostURL, func(host client.Host) (any, error) {
		return s.client.requestJSON(
			http.MethodPost,
			mcpSessionURL(host, sessionID, "/wait"),
			payload,
			requestTimeout,
			host.Token,
		)
	})
	if err != nil {
		return nil, err
	}
	object, _ := asObject(value)
	matched := true
	elapsed := 0.0
	elements := []any{}
	if object != nil {
		if rawMatched, exists := object["matched"]; exists && rawMatched != nil {
			if parsed, ok := rawMatched.(bool); ok {
				matched = parsed
			}
		}
		elapsed = numberOr(object["elapsedMs"], 0)
		if parsed, ok := asArray(object["elements"]); ok {
			elements = parsed
		}
	}
	result := map[string]any{
		"hostUrl":   host.URL,
		"ok":        true,
		"matched":   matched,
		"elapsedMs": elapsed,
		"elements":  elements,
	}
	if object != nil {
		if element, exists := object["element"]; exists {
			result["element"] = element
		}
		if idleValue, exists := object["idle"]; exists {
			result["idle"] = idleValue
		}
	}
	return result, nil
}

func (s *mcpServer) toolSessionFind(raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	selector, err := mcpOptionalStringPtr(raw, "selector", "selector", 1)
	if err != nil {
		return nil, err
	}
	text, err := mcpOptionalStringPtr(raw, "text", "text", 1)
	if err != nil {
		return nil, err
	}
	existsOnly, err := mcpOptionalBoolPtr(raw, "existsOnly", "existsOnly")
	if err != nil {
		return nil, err
	}
	exact, err := mcpOptionalBoolPtr(raw, "exact", "exact")
	if err != nil {
		return nil, err
	}
	if selector == nil && text == nil {
		return nil, mcpInvalid(`Invalid input: Provide either "selector" or "text".`)
	}
	payload := map[string]any{}
	if selector != nil {
		payload["selector"] = *selector
	}
	if text != nil {
		payload["text"] = *text
	}
	if existsOnly != nil && *existsOnly {
		payload["existsOnly"] = true
	}
	if exact != nil && *exact {
		payload["exact"] = true
	}
	host, value, err := mcpAttemptOnHosts(s.client, hostURL, func(host client.Host) (any, error) {
		return s.client.requestJSON(
			http.MethodPost,
			mcpSessionURL(host, sessionID, "/find"),
			payload,
			30_000,
			host.Token,
		)
	})
	if err != nil {
		return nil, err
	}
	object, _ := asObject(value)
	exists := false
	count := 0.0
	elapsed := 0.0
	if object != nil {
		if parsed, ok := object["exists"].(bool); ok && parsed {
			exists = true
		}
		count = numberOr(object["count"], 0)
		elapsed = numberOr(object["elapsedMs"], 0)
	}
	result := map[string]any{
		"hostUrl":   host.URL,
		"ok":        true,
		"exists":    exists,
		"count":     count,
		"elapsedMs": elapsed,
	}
	if object != nil {
		if elements, ok := asArray(object["elements"]); ok {
			result["elements"] = elements
		}
	}
	return result, nil
}

// ---------------------------------------------------------------------------
// session_logs / session_activity

func (s *mcpServer) toolSessionLogs(raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	linesValue, err := mcpOptionalNumberPtr(raw, "lines", "lines", mcpNumberRule{min: mcpNumberBound(1), max: mcpNumberBound(500), integer: true})
	if err != nil {
		return nil, err
	}
	lines := 200
	if linesValue != nil {
		lines = int(*linesValue)
	}
	host, value, err := mcpAttemptOnHosts(s.client, hostURL, func(host client.Host) (any, error) {
		return s.client.requestJSON(
			http.MethodGet,
			mcpSessionURL(host, sessionID, "/logs?lines="+strconv.Itoa(lines)),
			nil,
			30_000,
			host.Token,
		)
	})
	if err != nil {
		return nil, err
	}
	object, _ := asObject(value)
	lineItems := []any{}
	updatedAt := 0.0
	if object != nil {
		if parsed, ok := asArray(object["lines"]); ok {
			lineItems = parsed
		}
		updatedAt = numberOr(object["updatedAt"], 0)
	}
	return map[string]any{
		"hostUrl":   host.URL,
		"lines":     lineItems,
		"updatedAt": updatedAt,
	}, nil
}

func (s *mcpServer) toolSessionActivity(raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	limitValue, err := mcpOptionalNumberPtr(raw, "limit", "limit", mcpNumberRule{min: mcpNumberBound(1), max: mcpNumberBound(500), integer: true})
	if err != nil {
		return nil, err
	}
	actor, err := mcpOptionalEnumPtr(raw, "actor", "actor", "human", "agent")
	if err != nil {
		return nil, err
	}
	queryParts := []string{}
	if limitValue != nil {
		queryParts = append(queryParts, "limit="+strconv.Itoa(int(*limitValue)))
	}
	if actor != nil {
		queryParts = append(queryParts, "actor="+mcpEncodeURIComponent(*actor))
	}
	suffix := "/activity"
	if len(queryParts) > 0 {
		suffix += "?" + strings.Join(queryParts, "&")
	}
	host, value, err := mcpAttemptOnHosts(s.client, hostURL, func(host client.Host) (any, error) {
		return s.client.requestJSON(http.MethodGet, mcpSessionURL(host, sessionID, suffix), nil, 30_000, host.Token)
	})
	if err != nil {
		return nil, err
	}
	resolvedSessionID := sessionID
	activity := []any{}
	if array, ok := asArray(value); ok {
		activity = array
	} else if object, ok := asObject(value); ok {
		if parsed, ok := asArray(object["activity"]); ok {
			activity = parsed
		}
		if parsed, ok := asString(object["sessionId"]); ok && parsed != "" {
			resolvedSessionID = parsed
		}
	}
	return map[string]any{
		"hostUrl":   host.URL,
		"sessionId": resolvedSessionID,
		"activity":  activity,
	}, nil
}

// ---------------------------------------------------------------------------
// session_batch

func mcpParseBatchAction(raw map[string]any, path string) (map[string]any, error) {
	actionType, err := mcpRequireString(raw, "type", path+".type", 0)
	if err != nil {
		return nil, err
	}
	clean := map[string]any{"type": actionType}
	number01 := mcpNumberRule{min: mcpNumberBound(0), max: mcpNumberBound(1)}
	switch actionType {
	case "tap":
		if err := mcpSetOptionalString(clean, raw, "ref", path+".ref", 1); err != nil {
			return nil, err
		}
		if err := mcpSetOptionalString(clean, raw, "selector", path+".selector", 1); err != nil {
			return nil, err
		}
		if err := mcpSetOptionalNumber(clean, raw, "x", path+".x", number01); err != nil {
			return nil, err
		}
		if err := mcpSetOptionalNumber(clean, raw, "y", path+".y", number01); err != nil {
			return nil, err
		}
		if err := mcpSetOptionalBool(clean, raw, "settle", path+".settle"); err != nil {
			return nil, err
		}
	case "fill":
		if err := mcpSetOptionalString(clean, raw, "ref", path+".ref", 1); err != nil {
			return nil, err
		}
		if err := mcpSetOptionalString(clean, raw, "selector", path+".selector", 1); err != nil {
			return nil, err
		}
		text, err := mcpRequireString(raw, "text", path+".text", 0)
		if err != nil {
			return nil, err
		}
		clean["text"] = text
		if err := mcpSetOptionalBool(clean, raw, "settle", path+".settle"); err != nil {
			return nil, err
		}
	case "scroll":
		direction, err := mcpRequireEnum(raw, "direction", path+".direction", "up", "down", "left", "right", "top", "bottom", "refresh")
		if err != nil {
			return nil, err
		}
		clean["direction"] = direction
		if err := mcpSetOptionalNumber(clean, raw, "amount", path+".amount", mcpNumberRule{min: mcpNumberBound(0.1), max: mcpNumberBound(1)}); err != nil {
			return nil, err
		}
		if err := mcpSetOptionalBool(clean, raw, "settle", path+".settle"); err != nil {
			return nil, err
		}
	case "longpress":
		if err := mcpSetOptionalString(clean, raw, "ref", path+".ref", 1); err != nil {
			return nil, err
		}
		if err := mcpSetOptionalString(clean, raw, "selector", path+".selector", 1); err != nil {
			return nil, err
		}
		if err := mcpSetOptionalNumber(clean, raw, "x", path+".x", number01); err != nil {
			return nil, err
		}
		if err := mcpSetOptionalNumber(clean, raw, "y", path+".y", number01); err != nil {
			return nil, err
		}
		if err := mcpSetOptionalNumber(clean, raw, "durationMs", path+".durationMs", mcpNumberRule{exclusiveMin: mcpNumberBound(0)}); err != nil {
			return nil, err
		}
		if err := mcpSetOptionalBool(clean, raw, "settle", path+".settle"); err != nil {
			return nil, err
		}
	case "swipe":
		for _, key := range []string{"x1", "y1", "x2", "y2"} {
			value, err := mcpRequireNumber(raw, key, path+"."+key, number01)
			if err != nil {
				return nil, err
			}
			clean[key] = value
		}
		if err := mcpSetOptionalNumber(clean, raw, "durationMs", path+".durationMs", mcpNumberRule{min: mcpNumberBound(0)}); err != nil {
			return nil, err
		}
		if err := mcpSetOptionalBool(clean, raw, "settle", path+".settle"); err != nil {
			return nil, err
		}
	case "text", "type":
		text, err := mcpRequireString(raw, "text", path+".text", 0)
		if err != nil {
			return nil, err
		}
		clean["text"] = text
		if err := mcpSetOptionalBool(clean, raw, "settle", path+".settle"); err != nil {
			return nil, err
		}
	case "key":
		key, err := mcpRequireString(raw, "key", path+".key", 1)
		if err != nil {
			return nil, err
		}
		clean["key"] = key
		if modifiers, present, err := mcpOptionalStringArray(raw, "modifiers", path+".modifiers"); err != nil {
			return nil, err
		} else if present {
			clean["modifiers"] = modifiers
		}
		if err := mcpSetOptionalBool(clean, raw, "settle", path+".settle"); err != nil {
			return nil, err
		}
	case "button":
		button, err := mcpRequireEnum(raw, "button", path+".button", "home", "back", "rotate", "app_switcher")
		if err != nil {
			return nil, err
		}
		clean["button"] = button
		if err := mcpSetOptionalBool(clean, raw, "settle", path+".settle"); err != nil {
			return nil, err
		}
	case "wait":
		if err := mcpSetOptionalString(clean, raw, "text", path+".text", 1); err != nil {
			return nil, err
		}
		if err := mcpSetOptionalString(clean, raw, "absent", path+".absent", 1); err != nil {
			return nil, err
		}
		if err := mcpSetOptionalString(clean, raw, "selector", path+".selector", 1); err != nil {
			return nil, err
		}
		if err := mcpSetOptionalNumber(clean, raw, "timeoutMs", path+".timeoutMs", mcpNumberRule{exclusiveMin: mcpNumberBound(0)}); err != nil {
			return nil, err
		}
		if err := mcpSetOptionalBool(clean, raw, "exact", path+".exact"); err != nil {
			return nil, err
		}
		if err := mcpSetOptionalBool(clean, raw, "idle", path+".idle"); err != nil {
			return nil, err
		}
		if err := mcpSetOptionalNumber(clean, raw, "ms", path+".ms", mcpNumberRule{exclusiveMin: mcpNumberBound(0)}); err != nil {
			return nil, err
		}
	case "snapshot":
		if err := mcpSetOptionalBool(clean, raw, "includeAppState", path+".includeAppState"); err != nil {
			return nil, err
		}
	case "find":
		if err := mcpSetOptionalString(clean, raw, "selector", path+".selector", 1); err != nil {
			return nil, err
		}
		if err := mcpSetOptionalString(clean, raw, "text", path+".text", 1); err != nil {
			return nil, err
		}
		if err := mcpSetOptionalBool(clean, raw, "existsOnly", path+".existsOnly"); err != nil {
			return nil, err
		}
		if err := mcpSetOptionalBool(clean, raw, "exact", path+".exact"); err != nil {
			return nil, err
		}
	case "diff", "screenshot":
		// No extra fields.
	case "open":
		app, err := mcpRequireString(raw, "app", path+".app", 1)
		if err != nil {
			return nil, err
		}
		clean["app"] = app
		if err := mcpSetOptionalBool(clean, raw, "autoDismissAlerts", path+".autoDismissAlerts"); err != nil {
			return nil, err
		}
	default:
		return nil, mcpInvalid("Invalid discriminator value at %s.type", path)
	}
	return clean, nil
}

func (s *mcpServer) toolSessionBatch(raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	actionValues, err := mcpRequireArray(raw, "actions", "actions")
	if err != nil {
		return nil, err
	}
	if len(actionValues) < 1 {
		return nil, mcpInvalid("Invalid input: array must contain at least 1 element(s) at actions")
	}
	if len(actionValues) > 100 {
		return nil, mcpInvalid("Invalid input: array must contain at most 100 element(s) at actions")
	}
	actions := make([]map[string]any, len(actionValues))
	for index, item := range actionValues {
		object, ok := asObject(item)
		if !ok {
			return nil, mcpInvalid("Invalid input: expected object, received %s at actions[%d]", mcpReceivedDescription(item, true), index)
		}
		parsed, err := mcpParseBatchAction(object, fmt.Sprintf("actions[%d]", index))
		if err != nil {
			return nil, err
		}
		actions[index] = parsed
	}
	stopOnError, err := mcpOptionalBoolPtr(raw, "stopOnError", "stopOnError")
	if err != nil {
		return nil, err
	}
	body := map[string]any{"actions": actions}
	if stopOnError != nil {
		body["stopOnError"] = *stopOnError
	}
	extraTimeoutMs := 0.0
	for _, action := range actions {
		switch action["type"] {
		case "wait":
			if value, ok := asNumber(action["timeoutMs"]); ok {
				extraTimeoutMs += value
			} else if value, ok := asNumber(action["ms"]); ok {
				extraTimeoutMs += value
			} else {
				extraTimeoutMs += 10_000
			}
		case "longpress":
			if value, ok := asNumber(action["durationMs"]); ok {
				extraTimeoutMs += value
			} else {
				extraTimeoutMs += 800
			}
		default:
			extraTimeoutMs += 1_000
		}
	}
	requestTimeout := int(math.Min(300_000, math.Max(30_000, extraTimeoutMs+15_000)))
	host, value, err := mcpAttemptOnHosts(s.client, hostURL, func(host client.Host) (any, error) {
		return s.client.requestJSON(
			http.MethodPost,
			mcpSessionURL(host, sessionID, "/batch"),
			body,
			requestTimeout,
			host.Token,
		)
	})
	if err != nil {
		return nil, err
	}
	object, _ := asObject(value)
	ok := false
	results := []any{}
	elapsed := 0.0
	var stoppedAt *float64
	if object != nil {
		if parsed, isBool := object["ok"].(bool); isBool {
			ok = parsed
		}
		if parsed, isArray := asArray(object["results"]); isArray {
			results = parsed
		}
		elapsed = numberOr(object["elapsedMs"], 0)
		if parsed, isNumber := asNumber(object["stoppedAt"]); isNumber {
			value := parsed
			stoppedAt = &value
		}
	}
	result := map[string]any{
		"hostUrl":   host.URL,
		"ok":        ok,
		"results":   results,
		"elapsedMs": elapsed,
	}
	if stoppedAt != nil {
		result["stoppedAt"] = *stoppedAt
	}
	return result, nil
}

func (s *mcpServer) toolSessionDevice(raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	body := map[string]any{}
	for _, key := range []string{
		"appearance", "textSize", "largerA11ySizes", "increaseContrast",
		"reduceMotion", "reduceTransparency", "showBorders", "colorFilter",
		"voiceOver", "orientation", "location", "posture",
	} {
		if v, ok := raw[key].(string); ok && strings.TrimSpace(v) != "" {
			body[key] = strings.TrimSpace(v)
		}
	}
	if lg, ok := raw["liquidGlass"]; ok && lg != nil {
		body["liquidGlass"] = lg
	}
	if ha, ok := raw["hingeAngle"]; ok && ha != nil {
		body["hingeAngle"] = ha
	}
	method := http.MethodGet
	var payload any
	if len(body) > 0 {
		method = http.MethodPost
		payload = body
	}
	host, value, err := mcpAttemptOnHosts(s.client, hostURL, func(host client.Host) (any, error) {
		return s.client.requestJSON(method, mcpSessionURL(host, sessionID, "/device"), payload, 30_000, host.Token)
	})
	if err != nil {
		return nil, err
	}
	if obj, ok := asObject(value); ok {
		obj["hostUrl"] = host.URL
		return obj, nil
	}
	return map[string]any{"hostUrl": host.URL, "result": value}, nil
}

func (s *mcpServer) toolSessionRotate(raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	body := map[string]any{}
	if o, ok := raw["orientation"].(string); ok && strings.TrimSpace(o) != "" {
		body["orientation"] = strings.TrimSpace(o)
	}
	host, value, err := mcpAttemptOnHosts(s.client, hostURL, func(host client.Host) (any, error) {
		return s.client.requestJSON(http.MethodPost, mcpSessionURL(host, sessionID, "/rotate"), body, 30_000, host.Token)
	})
	if err != nil {
		return nil, err
	}
	if obj, ok := asObject(value); ok {
		obj["hostUrl"] = host.URL
		return obj, nil
	}
	return map[string]any{"hostUrl": host.URL, "result": value}, nil
}

func (s *mcpServer) toolSessionShake(raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	host, value, err := mcpAttemptOnHosts(s.client, hostURL, func(host client.Host) (any, error) {
		return s.client.requestJSON(http.MethodPost, mcpSessionURL(host, sessionID, "/shake"), map[string]any{}, 30_000, host.Token)
	})
	if err != nil {
		return nil, err
	}
	if obj, ok := asObject(value); ok {
		obj["hostUrl"] = host.URL
		return obj, nil
	}
	return map[string]any{"hostUrl": host.URL, "result": value}, nil
}

func (s *mcpServer) toolSessionStatusBar(raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	action, err := mcpRequireEnum(raw, "action", "action", "list", "clear", "override")
	if err != nil {
		return nil, err
	}
	method := http.MethodPost
	var payload any
	switch action {
	case "list":
		method = http.MethodGet
	case "clear":
		method = http.MethodDelete
	default:
		body := map[string]any{"action": "override"}
		for _, key := range []string{
			"time", "dataNetwork", "wifiMode", "wifiBars",
			"cellularMode", "cellularBars", "operatorName",
			"batteryState", "batteryLevel",
		} {
			if v, ok := raw[key].(string); ok && strings.TrimSpace(v) != "" {
				body[key] = strings.TrimSpace(v)
			}
		}
		payload = body
	}
	host, value, err := mcpAttemptOnHosts(s.client, hostURL, func(host client.Host) (any, error) {
		return s.client.requestJSON(method, mcpSessionURL(host, sessionID, "/status-bar"), payload, 30_000, host.Token)
	})
	if err != nil {
		return nil, err
	}
	if obj, ok := asObject(value); ok {
		obj["hostUrl"] = host.URL
		return obj, nil
	}
	return map[string]any{"hostUrl": host.URL, "result": value}, nil
}

func (s *mcpServer) toolSessionState(raw map[string]any) (any, error) {
	action, err := mcpRequireEnum(raw, "action", "action", "save", "restore", "list", "delete")
	if err != nil {
		return nil, err
	}
	switch action {
	case "list":
		hostArg := mcpStr(raw, "host")
		if hostArg == "" {
			hostArg = mcpStr(raw, "hostUrl")
		}
		host, err := mcpSelectSingleHost(s, map[string]any{"host": hostArg}, "session_state")
		if err != nil {
			return nil, err
		}
		value, err := s.client.requestJSON(http.MethodGet, strings.TrimRight(host.URL, "/")+"/api/state", nil, 30_000, host.Token)
		if err != nil {
			return nil, err
		}
		if obj, ok := asObject(value); ok {
			obj["hostUrl"] = host.URL
			return obj, nil
		}
		return map[string]any{"hostUrl": host.URL, "result": value}, nil
	case "delete":
		name, err := mcpRequireString(raw, "name", "name", 1)
		if err != nil {
			return nil, err
		}
		hostArg := mcpStr(raw, "host")
		if hostArg == "" {
			hostArg = mcpStr(raw, "hostUrl")
		}
		host, err := mcpSelectSingleHost(s, map[string]any{"host": hostArg}, "session_state")
		if err != nil {
			return nil, err
		}
		value, err := s.client.requestJSON(
			http.MethodDelete,
			strings.TrimRight(host.URL, "/")+"/api/state/"+mcpEncodeURIComponent(strings.TrimSpace(name)),
			nil,
			30_000,
			host.Token,
		)
		if err != nil {
			return nil, err
		}
		if obj, ok := asObject(value); ok {
			obj["hostUrl"] = host.URL
			return obj, nil
		}
		return map[string]any{"hostUrl": host.URL, "result": value}, nil
	default:
		sessionID, hostURL, err := mcpParseBaseSession(raw)
		if err != nil {
			return nil, err
		}
		name, err := mcpRequireString(raw, "name", "name", 1)
		if err != nil {
			return nil, err
		}
		app, err := mcpRequireString(raw, "app", "app", 1)
		if err != nil {
			return nil, err
		}
		body := map[string]any{"name": strings.TrimSpace(name), "app": strings.TrimSpace(app)}
		if l, ok := raw["launch"].(bool); ok && l {
			body["launch"] = true
		}
		host, value, err := mcpAttemptOnHosts(s.client, hostURL, func(host client.Host) (any, error) {
			return s.client.requestJSON(http.MethodPost, mcpSessionURL(host, sessionID, "/state/"+action), body, 300_000, host.Token)
		})
		if err != nil {
			return nil, fmt.Errorf("session_state: %w", err)
		}
		if obj, ok := asObject(value); ok {
			obj["hostUrl"] = host.URL
			return obj, nil
		}
		return map[string]any{"hostUrl": host.URL, "result": value}, nil
	}
}
