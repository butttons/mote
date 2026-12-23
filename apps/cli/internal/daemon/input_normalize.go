package daemon

import (
	"fmt"
	"math"
	"strings"
	"unicode/utf8"
)

type normalizedInput struct {
	Input    InputRequest
	Kind     string
	Command  string
	Args     string
	Detail   string
	Geometry *InteractionGeometry
}

func numberValue(v any) (float64, bool) {
	f, ok := v.(float64)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func directionBetween(x1, y1, x2, y2 float64) string {
	dx := x2 - x1
	dy := y2 - y1
	if math.Abs(dx) >= math.Abs(dy) {
		if dx < 0 {
			return "left"
		}
		return "right"
	}
	if dy < 0 {
		return "up"
	}
	return "down"
}

func normalizeScreenDims(width, height int, platform, deviceName string) (float64, float64) {
	if platform != "ios" {
		return float64(width), float64(height)
	}
	scale := 3.0
	if strings.Contains(strings.ToLower(deviceName), "ipad") {
		scale = 2.0
	}
	return float64(width) / scale, float64(height) / scale
}

func invalidInput(message string) (*normalizedInput, *ApiError) {
	return nil, NewApiError(400, "INVALID_INPUT", message, nil)
}

func parseButtonInput(button any) (*normalizedInput, *ApiError) {
	value, ok := button.(string)
	if !ok || (value != "home" && value != "back" && value != "rotate" && value != "app_switcher" && value != "lock" && value != "unlock") {
		return invalidInput(`button must be "home", "back", "rotate", "app_switcher", "lock", or "unlock".`)
	}
	return &normalizedInput{
		Input:    InputRequest{Type: "button", Button: value},
		Kind:     "press",
		Command:  "button",
		Args:     value,
		Detail:   "button " + value,
		Geometry: &InteractionGeometry{Kind: "button", Label: value},
	}, nil
}

func parseTextInput(textRaw any, explicitRedact bool) (*normalizedInput, *ApiError) {
	text, ok := textRaw.(string)
	if !ok {
		return invalidInput(`text requires string "text".`)
	}
	redact := shouldRedactInput(text, explicitRedact, "", "", "", "")
	preview := formatInputPreview(text, redact)
	geomText := text
	if redact {
		geomText = RedactedMask
	}
	return &normalizedInput{
		Input:    InputRequest{Type: "text", Text: text},
		Kind:     "type",
		Command:  "type",
		Detail:   fmt.Sprintf(`type "%s"`, preview),
		Geometry: &InteractionGeometry{Kind: "type", Text: geomText},
	}, nil
}

func parseKeyInput(keyRaw, modifiersRaw any) (*normalizedInput, *ApiError) {
	keyString, ok := keyRaw.(string)
	if !ok || strings.TrimSpace(keyString) == "" {
		return invalidInput(`key requires a non-empty string "key".`)
	}
	modifiers := []string{}
	if rawList, ok := modifiersRaw.([]any); ok {
		for _, item := range rawList {
			if s, ok := item.(string); ok {
				modifiers = append(modifiers, s)
			}
		}
	}
	key := strings.TrimSpace(keyString)
	suffix := ""
	if len(modifiers) > 0 {
		suffix = " (" + strings.Join(modifiers, "+") + ")"
	}
	input := InputRequest{Type: "key", Key: key}
	if len(modifiers) > 0 {
		input.Modifiers = modifiers
	}
	return &normalizedInput{
		Input:    input,
		Kind:     "press",
		Command:  "press",
		Args:     "key" + suffix,
		Detail:   "key " + key + suffix,
		Geometry: &InteractionGeometry{Kind: "button", Label: "key " + key + suffix},
	}, nil
}

func pickBodyValue(body map[string]any, keys ...string) (any, bool) {
	for _, key := range keys {
		if v, exists := body[key]; exists && v != nil {
			return v, true
		}
	}
	return nil, false
}

// NormalizeInput validates and normalizes legacy and web UI input payloads.
func NormalizeInput(raw any, screenWidth, screenHeight int, platform, deviceName string) (*normalizedInput, *ApiError) {
	body, ok := raw.(map[string]any)
	if !ok {
		return invalidInput(`Request body must be a JSON object with a "_tag" or "type" field.`)
	}
	dimsW, dimsH := normalizeScreenDims(screenWidth, screenHeight, platform, deviceName)
	if tagRaw, exists := body["_tag"]; exists {
		if tag, ok := tagRaw.(string); ok {
			switch tag {
			case "tap":
				xRaw, _ := body["x"]
				yRaw, _ := body["y"]
				x, okX := numberValue(xRaw)
				y, okY := numberValue(yRaw)
				if !okX || !okY {
					return invalidInput(`tap requires numeric "x" and "y".`)
				}
				if x < 0 || x > 1 || y < 0 || y > 1 {
					return invalidInput(`tap requires normalized 0..1 "x" and "y".`)
				}
				absX := int(math.Round(x * dimsW))
				absY := int(math.Round(y * dimsH))
				return &normalizedInput{
					Input:    InputRequest{Type: "tap", X: float64(absX), Y: float64(absY)},
					Kind:     "tap",
					Command:  "tap",
					Args:     fmt.Sprintf("%d, %d", absX, absY),
					Detail:   fmt.Sprintf("tap %d, %d", absX, absY),
					Geometry: &InteractionGeometry{Kind: "tap", X: floatPointer(clamp01(x)), Y: floatPointer(clamp01(y))},
				}, nil
			case "button":
				return parseButtonInput(body["button"])
			case "swipe":
				x1Raw, _ := pickBodyValue(body, "x1", "fromX")
				y1Raw, _ := pickBodyValue(body, "y1", "fromY")
				x2Raw, _ := pickBodyValue(body, "x2", "toX")
				y2Raw, _ := pickBodyValue(body, "y2", "toY")
				x1, ok1 := numberValue(x1Raw)
				y1, ok2 := numberValue(y1Raw)
				x2, ok3 := numberValue(x2Raw)
				y2, ok4 := numberValue(y2Raw)
				if !ok1 || !ok2 || !ok3 || !ok4 {
					return invalidInput(`swipe requires numeric "x1", "y1", "x2", "y2" (or fromX/fromY/toX/toY).`)
				}
				if x1 < 0 || x1 > 1 || y1 < 0 || y1 > 1 || x2 < 0 || x2 > 1 || y2 < 0 || y2 > 1 {
					return invalidInput(`swipe requires normalized 0..1 coordinates.`)
				}
				absX1 := int(math.Round(x1 * dimsW))
				absY1 := int(math.Round(y1 * dimsH))
				absX2 := int(math.Round(x2 * dimsW))
				absY2 := int(math.Round(y2 * dimsH))
				var durationMs *int
				if durRaw, exists := pickBodyValue(body, "durationMs", "duration"); exists {
					if dur, ok := numberValue(durRaw); ok {
						value := int(math.Max(0, math.Round(dur)))
						durationMs = &value
					}
				}
				input := InputRequest{Type: "swipe", X1: float64(absX1), Y1: float64(absY1), X2: float64(absX2), Y2: float64(absY2), DurationMs: durationMs}
				geom := &InteractionGeometry{
					Kind:      "swipe",
					X:         floatPointer(clamp01(x1)),
					Y:         floatPointer(clamp01(y1)),
					X2:        floatPointer(clamp01(x2)),
					Y2:        floatPointer(clamp01(y2)),
					Direction: directionBetween(x1, y1, x2, y2),
				}
				if durationMs != nil {
					geom.DurationMs = int64Pointer(int64(*durationMs))
				}
				return &normalizedInput{
					Input:    input,
					Kind:     "swipe",
					Command:  "swipe",
					Args:     fmt.Sprintf("%d, %d → %d, %d", absX1, absY1, absX2, absY2),
					Detail:   fmt.Sprintf("swipe %d,%d -> %d,%d", absX1, absY1, absX2, absY2),
					Geometry: geom,
				}, nil
			case "text":
				return parseTextInput(body["text"], explicitRedactFlag(body))
			case "key":
				return parseKeyInput(body["key"], body["modifiers"])
			default:
				return invalidInput(`Input "_tag" must be one of "tap", "button", "swipe", "text", "key".`)
			}
		}
	}
	typeRaw, exists := body["type"]
	typeString, ok := typeRaw.(string)
	if exists && ok {
		switch typeString {
		case "tap":
			xRaw, _ := body["x"]
			yRaw, _ := body["y"]
			x, okX := numberValue(xRaw)
			y, okY := numberValue(yRaw)
			if !okX || !okY {
				return invalidInput(`tap requires numeric "x" and "y".`)
			}
			// Normalize physical pixels to logical points when caller passes iOS pixel coordinates.
			logX, logY := x, y
			if platform == "ios" && dimsW > 0 && dimsH > 0 && screenWidth > 0 && screenHeight > 0 {
				if x > dimsW || y > dimsH {
					scaleX := float64(screenWidth) / dimsW
					scaleY := float64(screenHeight) / dimsH
					logX = math.Round(x / scaleX)
					logY = math.Round(y / scaleY)
				}
			}
			geom := &InteractionGeometry{Kind: "tap", X: floatPointer(clamp01(logX / dimsW)), Y: floatPointer(clamp01(logY / dimsH))}
			return &normalizedInput{
				Input:    InputRequest{Type: "tap", X: logX, Y: logY},
				Kind:     "tap",
				Command:  "tap",
				Args:     fmt.Sprintf("%s, %s", formatGoNumber(logX), formatGoNumber(logY)),
				Detail:   fmt.Sprintf("tap %s, %s", formatGoNumber(logX), formatGoNumber(logY)),
				Geometry: geom,
			}, nil
		case "button":
			return parseButtonInput(body["button"])
		case "swipe":
			x1Raw, _ := pickBodyValue(body, "x1", "fromX")
			y1Raw, _ := pickBodyValue(body, "y1", "fromY")
			x2Raw, _ := pickBodyValue(body, "x2", "toX")
			y2Raw, _ := pickBodyValue(body, "y2", "toY")
			x1, ok1 := numberValue(x1Raw)
			y1, ok2 := numberValue(y1Raw)
			x2, ok3 := numberValue(x2Raw)
			y2, ok4 := numberValue(y2Raw)
			if !ok1 || !ok2 || !ok3 || !ok4 {
				return invalidInput(`swipe requires numeric "x1", "y1", "x2", "y2" (or fromX/fromY/toX/toY).`)
			}
			var durationMs *int
			if durRaw, exists := pickBodyValue(body, "durationMs", "duration"); exists {
				if dur, ok := numberValue(durRaw); ok {
					value := int(math.Max(0, math.Round(dur)))
					durationMs = &value
				}
			}
			logX1, logY1, logX2, logY2 := x1, y1, x2, y2
			if platform == "ios" && dimsW > 0 && dimsH > 0 && screenWidth > 0 && screenHeight > 0 {
				if x1 > dimsW || y1 > dimsH || x2 > dimsW || y2 > dimsH {
					scaleX := float64(screenWidth) / dimsW
					scaleY := float64(screenHeight) / dimsH
					logX1 = math.Round(x1 / scaleX)
					logY1 = math.Round(y1 / scaleY)
					logX2 = math.Round(x2 / scaleX)
					logY2 = math.Round(y2 / scaleY)
				}
			}
			geom := &InteractionGeometry{
				Kind:      "swipe",
				X:         floatPointer(clamp01(logX1 / dimsW)),
				Y:         floatPointer(clamp01(logY1 / dimsH)),
				X2:        floatPointer(clamp01(logX2 / dimsW)),
				Y2:        floatPointer(clamp01(logY2 / dimsH)),
				Direction: directionBetween(clamp01(logX1/dimsW), clamp01(logY1/dimsH), clamp01(logX2/dimsW), clamp01(logY2/dimsH)),
			}
			if durationMs != nil {
				geom.DurationMs = int64Pointer(int64(*durationMs))
			}
			return &normalizedInput{
				Input:    InputRequest{Type: "swipe", X1: logX1, Y1: logY1, X2: logX2, Y2: logY2, DurationMs: durationMs},
				Kind:     "swipe",
				Command:  "swipe",
				Args:     fmt.Sprintf("%s, %s → %s, %s", formatGoNumber(logX1), formatGoNumber(logY1), formatGoNumber(logX2), formatGoNumber(logY2)),
				Detail:   fmt.Sprintf("swipe %s,%s -> %s,%s", formatGoNumber(logX1), formatGoNumber(logY1), formatGoNumber(logX2), formatGoNumber(logY2)),
				Geometry: geom,
			}, nil
		case "text":
			return parseTextInput(body["text"], explicitRedactFlag(body))
		case "key":
			return parseKeyInput(body["key"], body["modifiers"])
		}
	}
	return invalidInput(`Input "_tag"/"type" must be one of "tap", "button", "swipe", "text", "key".`)
}

var _ = utf8.RuneCountInString
