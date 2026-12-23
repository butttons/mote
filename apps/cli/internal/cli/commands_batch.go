package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"math"
	"os"
	"strings"
)

const batchUsage = "Usage: mote batch [sessionId] [<actions-json> | --file <path> | --json-actions <json> | --stdin] [--continue-on-error] [--no-snapshot-on-error] [--json] [--format toon|json|human]"

var stdinReader io.Reader = os.Stdin

func parseBatchEnvelope(data []byte) ([]any, *bool, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, nil, fmt.Errorf("batch actions must be valid JSON: unexpected end of input")
	}
	var parsed any
	if err := json.Unmarshal(trimmed, &parsed); err != nil {
		return nil, nil, fmt.Errorf("batch actions must be valid JSON: %v", err)
	}
	switch value := parsed.(type) {
	case []any:
		if len(value) == 0 {
			return nil, nil, fmt.Errorf("batch actions array cannot be empty.")
		}
		return value, nil, nil
	case map[string]any:
		actionsValue, ok := value["actions"]
		if !ok {
			return nil, nil, fmt.Errorf(`batch JSON must be an array of actions or an object with an "actions" array.`)
		}
		actions, ok := actionsValue.([]any)
		if !ok {
			return nil, nil, fmt.Errorf(`batch JSON must be an array of actions or an object with an "actions" array.`)
		}
		if len(actions) == 0 {
			return nil, nil, fmt.Errorf("batch actions array cannot be empty.")
		}
		var stopOnError *bool
		if rawStop, ok := value["stopOnError"]; ok {
			if stop, ok := rawStop.(bool); ok {
				stopOnError = &stop
			}
		}
		return actions, stopOnError, nil
	default:
		return nil, nil, fmt.Errorf(`batch JSON must be an array of actions or an object with an "actions" array.`)
	}
}

func actionString(raw map[string]any, keys ...string) (string, bool) {
	for _, key := range keys {
		if value, ok := raw[key].(string); ok {
			return value, true
		}
	}
	return "", false
}

func actionNumber(raw map[string]any, keys ...string) (float64, bool) {
	for _, key := range keys {
		if value, ok := raw[key].(float64); ok && !math.IsNaN(value) && !math.IsInf(value, 0) {
			return value, true
		}
	}
	return 0, false
}

func copyIfPresent(dst, src map[string]any, keys ...string) {
	for _, key := range keys {
		if value, ok := src[key]; ok {
			dst[key] = value
		}
	}
}

func normalizeBatchAction(raw map[string]any) (string, string, any, string, error) {
	kind, hasType := actionString(raw, "type", "_tag")
	if hasType {
		label := kind
		if label == "" {
			label = "input"
		}
		return "POST", "/input", raw, label, nil
	}

	command, ok := actionString(raw, "command", "action")
	if !ok || strings.TrimSpace(command) == "" {
		return "", "", nil, "", fmt.Errorf("action must include \"type\", \"_tag\", or \"command\"")
	}
	cmd := strings.ToLower(strings.TrimSpace(command))
	settleValue, hasSettle := raw["settle"]

	switch cmd {
	case "tap", "press", "click":
		payload := map[string]any{}
		if ref, ok := actionString(raw, "ref"); ok && ref != "" {
			payload["type"] = "tap"
			payload["ref"] = ref
		} else if selector, ok := actionString(raw, "selector", "target"); ok && selector != "" {
			if strings.HasPrefix(selector, "@") {
				payload["type"] = "tap"
				payload["ref"] = selector
			} else {
				payload["type"] = "tap"
				payload["selector"] = selector
			}
		} else if x, okx := actionNumber(raw, "x"); okx {
			if y, oky := actionNumber(raw, "y"); oky {
				if x >= 0 && x <= 1 && y >= 0 && y <= 1 {
					payload["_tag"] = "tap"
				} else {
					payload["type"] = "tap"
				}
				payload["x"] = x
				payload["y"] = y
			} else {
				return "", "", nil, "", fmt.Errorf("tap action requires both x and y")
			}
		} else {
			return "", "", nil, "", fmt.Errorf("tap action requires ref, selector, or x/y")
		}
		if hasSettle {
			payload["settle"] = settleValue
		}
		return "POST", "/input", payload, cmd, nil
	case "fill":
		payload := map[string]any{"type": "fill"}
		if ref, ok := actionString(raw, "ref"); ok && ref != "" {
			payload["ref"] = ref
		} else if selector, ok := actionString(raw, "selector", "target"); ok && selector != "" {
			payload["selector"] = selector
		} else {
			return "", "", nil, "", fmt.Errorf("fill action requires ref or selector")
		}
		text, ok := actionString(raw, "text")
		if !ok {
			return "", "", nil, "", fmt.Errorf("fill action requires text")
		}
		payload["text"] = text
		if hasSettle {
			payload["settle"] = settleValue
		}
		return "POST", "/input", payload, cmd, nil
	case "type", "text":
		text, ok := actionString(raw, "text", "value")
		if !ok {
			return "", "", nil, "", fmt.Errorf("type action requires text")
		}
		payload := map[string]any{"_tag": "text", "text": text}
		if hasSettle {
			payload["settle"] = settleValue
		}
		return "POST", "/input", payload, cmd, nil
	case "scroll":
		direction, ok := actionString(raw, "direction")
		if !ok || direction == "" {
			return "", "", nil, "", fmt.Errorf("scroll action requires direction")
		}
		payload := map[string]any{"type": "scroll", "direction": strings.ToLower(strings.TrimSpace(direction))}
		if amount, ok := actionNumber(raw, "amount"); ok {
			payload["amount"] = amount
		}
		if hasSettle {
			payload["settle"] = settleValue
		}
		return "POST", "/input", payload, cmd, nil
	case "swipe":
		x1, ok1 := actionNumber(raw, "x1")
		y1, ok2 := actionNumber(raw, "y1")
		x2, ok3 := actionNumber(raw, "x2")
		y2, ok4 := actionNumber(raw, "y2")
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return "", "", nil, "", fmt.Errorf("swipe action requires x1, y1, x2, y2")
		}
		normalized := x1 >= 0 && x1 <= 1 && y1 >= 0 && y1 <= 1 && x2 >= 0 && x2 <= 1 && y2 >= 0 && y2 <= 1
		payload := map[string]any{"x1": x1, "y1": y1, "x2": x2, "y2": y2}
		if normalized {
			payload["_tag"] = "swipe"
		} else {
			payload["type"] = "swipe"
		}
		if duration, ok := actionNumber(raw, "durationMs"); ok {
			payload["durationMs"] = duration
		}
		if hasSettle {
			payload["settle"] = settleValue
		}
		return "POST", "/input", payload, cmd, nil
	case "longpress":
		payload := map[string]any{"type": "longpress"}
		if ref, ok := actionString(raw, "ref"); ok && ref != "" {
			payload["ref"] = ref
		} else if selector, ok := actionString(raw, "selector", "target"); ok && selector != "" {
			if strings.HasPrefix(selector, "@") {
				payload["ref"] = selector
			} else {
				payload["selector"] = selector
			}
		} else if x, okx := actionNumber(raw, "x"); okx {
			if y, oky := actionNumber(raw, "y"); oky {
				payload["x"] = x
				payload["y"] = y
			} else {
				return "", "", nil, "", fmt.Errorf("longpress action requires both x and y")
			}
		} else {
			return "", "", nil, "", fmt.Errorf("longpress action requires ref, selector, or x/y")
		}
		if duration, ok := actionNumber(raw, "durationMs"); ok {
			payload["durationMs"] = duration
		}
		if hasSettle {
			payload["settle"] = settleValue
		}
		return "POST", "/input", payload, cmd, nil
	case "back", "home":
		payload := map[string]any{"_tag": "button", "button": cmd}
		if hasSettle {
			payload["settle"] = settleValue
		}
		return "POST", "/input", payload, cmd, nil
	case "open":
		payload := map[string]any{}
		if app, ok := actionString(raw, "app", "url", "target"); ok {
			payload["app"] = app
		} else {
			return "", "", nil, "", fmt.Errorf("open action requires app")
		}
		copyIfPresent(payload, raw, "autoDismissAlerts")
		return "POST", "/open", payload, cmd, nil
	case "wait":
		payload := map[string]any{}
		copyIfPresent(payload, raw, "text", "absent", "selector", "timeoutMs", "exact", "idle")
		if _, ok := payload["timeoutMs"]; !ok {
			copyIfPresent(payload, raw, "ms")
			if ms, ok := payload["ms"]; ok {
				payload["timeoutMs"] = ms
				delete(payload, "ms")
			}
		}
		return "POST", "/wait", payload, cmd, nil
	case "find":
		payload := map[string]any{}
		copyIfPresent(payload, raw, "selector", "text", "existsOnly", "exact")
		return "POST", "/find", payload, cmd, nil
	case "snapshot":
		return "GET", "/snapshot", nil, cmd, nil
	case "diff":
		return "GET", "/diff", nil, cmd, nil
	default:
		return "", "", nil, "", fmt.Errorf("unknown batch action command %q", command)
	}
}

func batchStepFromAction(raw any) (batchStep, error) {
	object, ok := raw.(map[string]any)
	if !ok {
		return batchStep{}, fmt.Errorf("Each batch action must be a JSON object.")
	}
	if kind, hasKind := actionString(object, "type", "_tag"); hasKind {
		lowered := strings.ToLower(strings.TrimSpace(kind))
		if lowered == "" {
			return batchStep{}, fmt.Errorf("Unsupported batch action type \"(missing)\".")
		}
		switch lowered {
		case "tap", "fill", "scroll", "longpress", "swipe", "text", "type", "key", "button":
			return batchStep{method: "POST", suffix: "/input", payload: object, label: lowered}, nil
		case "back", "home":
			return batchStep{method: "POST", suffix: "/input", payload: map[string]any{"_tag": "button", "button": lowered}, label: lowered}, nil
		case "wait":
			payload := map[string]any{}
			copyIfPresent(payload, object, "text", "absent", "selector", "timeoutMs", "exact", "idle")
			if _, ok := payload["timeoutMs"]; !ok {
				if ms, ok := object["ms"]; ok {
					payload["timeoutMs"] = ms
				}
			}
			return batchStep{method: "POST", suffix: "/wait", payload: payload, label: lowered}, nil
		case "find":
			payload := map[string]any{}
			copyIfPresent(payload, object, "selector", "text", "existsOnly", "exact")
			return batchStep{method: "POST", suffix: "/find", payload: payload, label: lowered}, nil
		case "diff":
			return batchStep{method: "GET", suffix: "/diff", label: lowered}, nil
		case "snapshot":
			return batchStep{method: "GET", suffix: "/snapshot", label: lowered}, nil
		case "open":
			payload := map[string]any{}
			copyIfPresent(payload, object, "app", "autoDismissAlerts")
			return batchStep{method: "POST", suffix: "/open", payload: payload, label: lowered}, nil
		case "screenshot":
			return batchStep{method: "POST", suffix: "/screenshot", payload: map[string]any{}, label: lowered}, nil
		default:
			return batchStep{}, fmt.Errorf("Unsupported batch action type \"%s\".", lowered)
		}
	}
	method, suffix, payload, label, err := normalizeBatchAction(object)
	if err != nil {
		return batchStep{}, err
	}
	return batchStep{method: method, suffix: suffix, payload: payload, label: label}, nil
}

type batchStep struct {
	method  string
	suffix  string
	payload any
	label   string
}

func batchTimeout(suffix string, payload any) int {
	timeout := 30_000
	object, ok := payload.(map[string]any)
	if !ok {
		return timeout
	}
	if suffix == "/wait" {
		if value, ok := object["timeoutMs"].(float64); ok && value > 0 {
			if candidate := int(math.Round(value)) + 10_000; candidate > timeout {
				timeout = candidate
			}
		}
	}
	if suffix == "/input" {
		if value, ok := object["durationMs"].(float64); ok && value > 0 {
			if candidate := int(math.Round(value)) + 15_000; candidate > timeout {
				timeout = candidate
			}
		}
	}
	return timeout
}

func outputBatchResponse(raw []byte, actionCount int, outputFormat string, stdout, stderr io.Writer) int {
	var response client.BatchResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		return fail(stderr, "invalid batch response: %v", err)
	}
	switch outputFormat {
	case formatJSON:
		client.PrintJSON(stdout, raw)
	case formatToon:
		fmt.Fprintln(stdout, formatBatchToon(response, actionCount))
	default:
		okCount := 0
		for _, step := range response.Results {
			ms := ""
			if step.ElapsedMs != nil {
				ms = fmt.Sprintf(" (%dms)", int(math.Round(*step.ElapsedMs)))
			}
			stepType := step.Type
			if stepType == "" {
				stepType = "action"
			}
			if step.OK {
				okCount++
				fmt.Fprintf(stdout, "[%d] %s ok%s\n", step.Index, stepType, ms)
			} else {
				errText := step.Error
				if errText == "" {
					errText = "error"
				}
				fmt.Fprintf(stdout, "[%d] %s failed%s: %s\n", step.Index, stepType, ms, errText)
			}
		}
		totalMs := ""
		if response.ElapsedMs != nil {
			totalMs = fmt.Sprintf(" (%dms)", int(math.Round(*response.ElapsedMs)))
		}
		fmt.Fprintf(stdout, "%d/%d ok%s\n", okCount, actionCount, totalMs)
		if response.ErrorSnapshot != nil {
			fmt.Fprintf(stdout, "Error snapshot: %s\n", response.ErrorSnapshot.Summary)
			for _, el := range response.ErrorSnapshot.Elements {
				fmt.Fprintln(stdout, "  "+formatBriefElement(el))
			}
		}
	}
	if response.OK {
		return 0
	}
	return 1
}

func runBatch(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	pos := args.Positionals
	explicit, actionPos := splitOptionalActionSession(pos, getenv)
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, true))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	filePath, hasFile := args.stringFlag("file")
	inlineFlagJSON, hasInlineFlag := args.stringFlagAny("json-actions", "jsonActions")
	var positionalArg string
	hasPositional := len(actionPos) >= 1
	if hasPositional {
		positionalArg = actionPos[0]
	}
	wantsStdin := args.boolFlag("stdin") || (hasPositional && positionalArg == "-")

	if hasFile && hasInlineFlag {
		return fail(stderr, "provide either --file <path> or --json-actions <json>, not both.")
	}

	var rawJSON string
	switch {
	case hasFile:
		data, err := os.ReadFile(filePath)
		if err != nil {
			return fail(stderr, "failed to read batch actions: %v", err)
		}
		rawJSON = string(data)
	case hasInlineFlag:
		rawJSON = inlineFlagJSON
	case hasPositional && positionalArg != "-":
		rawJSON = positionalArg
	case wantsStdin:
		data, err := io.ReadAll(stdinReader)
		if err != nil {
			return fail(stderr, "failed to read batch actions: %v", err)
		}
		rawJSON = string(data)
	default:
		return fail(stderr, "provide batch actions as inline JSON, --file <path>, --json-actions <json>, or --stdin.")
	}

	actions, stopOnError, err := parseBatchEnvelope([]byte(rawJSON))
	if err != nil {
		return fail(stderr, "%v", err)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	if args.boolFlag("continue-on-error") {
		value := false
		stopOnError = &value
	} else if stopFlag, ok := args.stringFlag("stop-on-error"); ok {
		switch strings.ToLower(strings.TrimSpace(stopFlag)) {
		case "false", "0":
			value := false
			stopOnError = &value
		case "true", "1":
			value := true
			stopOnError = &value
		}
	}

	extraTimeoutMs := 0
	for _, item := range actions {
		record, ok := item.(map[string]any)
		if !ok {
			continue
		}
		typeValue, _ := record["type"].(string)
		switch typeValue {
		case "wait":
			waitMs := 10000.0
			if value, ok := record["timeoutMs"].(float64); ok {
				waitMs = value
			} else if value, ok := record["ms"].(float64); ok {
				waitMs = value
			}
			extraTimeoutMs += int(math.Round(waitMs))
		case "longpress":
			duration := 800.0
			if value, ok := record["durationMs"].(float64); ok {
				duration = value
			}
			extraTimeoutMs += int(math.Round(duration))
		default:
			extraTimeoutMs += 1000
		}
	}
	requestTimeoutMs := extraTimeoutMs + 15_000
	if requestTimeoutMs < 30_000 {
		requestTimeoutMs = 30_000
	}
	if requestTimeoutMs > 300_000 {
		requestTimeoutMs = 300_000
	}

	payload := map[string]any{"actions": actions}
	if stopOnError != nil {
		payload["stopOnError"] = *stopOnError
	}
	if args.boolFlag("no-snapshot-on-error") {
		payload["snapshotOnError"] = false
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	var lastErr error
	for _, host := range hosts {
		_, raw, err := client.RequestJSONWithStatus("POST", client.SessionURL(host, sessionID, "/batch"), payload, requestTimeoutMs, host.Token)
		if err == nil {
			return outputBatchResponse(raw, len(actions), outputFormat, stdout, stderr)
		}
		lastErr = err
	}
	return client.FailError(stderr, lastErr)
}
