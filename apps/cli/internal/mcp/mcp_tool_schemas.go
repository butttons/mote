package mcp

// JSON Schema builders for the embedded pure-Go MCP server tool contracts.

const mcpJSONSchemaDraft = "http://json-schema.org/draft-07/schema#"

func mcpObjectSchema(required []string, properties map[string]any) map[string]any {
	schema := map[string]any{
		"type":       "object",
		"properties": properties,
		"$schema":    mcpJSONSchemaDraft,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func mcpSchemaObject(required []string, properties map[string]any) map[string]any {
	schema := map[string]any{
		"type":       "object",
		"properties": properties,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func mcpPropString(description string) map[string]any {
	prop := map[string]any{"type": "string"}
	if description != "" {
		prop["description"] = description
	}
	return prop
}

func mcpPropNonEmptyString(description string) map[string]any {
	prop := mcpPropString(description)
	prop["minLength"] = 1
	return prop
}

func mcpPropNumber(description string) map[string]any {
	prop := map[string]any{"type": "number"}
	if description != "" {
		prop["description"] = description
	}
	return prop
}

func mcpPropNumberMin(description string, min float64) map[string]any {
	prop := mcpPropNumber(description)
	prop["minimum"] = min
	return prop
}

func mcpPropNumberMinMax(description string, min, max float64) map[string]any {
	prop := mcpPropNumberMin(description, min)
	prop["maximum"] = max
	return prop
}

func mcpPropNumberExclusiveMin(description string, min float64) map[string]any {
	prop := mcpPropNumber(description)
	prop["exclusiveMinimum"] = min
	return prop
}

func mcpPropIntegerMinMax(description string, min, max int) map[string]any {
	prop := map[string]any{
		"type":    "integer",
		"minimum": min,
		"maximum": max,
	}
	if description != "" {
		prop["description"] = description
	}
	return prop
}

func mcpPropBool(description string) map[string]any {
	prop := map[string]any{"type": "boolean"}
	if description != "" {
		prop["description"] = description
	}
	return prop
}

func mcpPropEnum(description string, values ...string) map[string]any {
	prop := map[string]any{
		"type": "string",
		"enum": values,
	}
	if description != "" {
		prop["description"] = description
	}
	return prop
}

func mcpPropStringArray() map[string]any {
	return map[string]any{
		"type":  "array",
		"items": map[string]any{"type": "string"},
	}
}

func mcpConstString(value string) map[string]any {
	return map[string]any{"type": "string", "const": value}
}

func mcpSimInputPayloadSchema() map[string]any {
	return map[string]any{
		"oneOf": []any{
			mcpSchemaObject([]string{"_tag", "x", "y"}, map[string]any{
				"_tag": mcpConstString("tap"),
				"x":    mcpPropNumber("Normalized horizontal coordinate (0..1)."),
				"y":    mcpPropNumber("Normalized vertical coordinate (0..1)."),
			}),
			mcpSchemaObject([]string{"_tag", "x1", "y1", "x2", "y2"}, map[string]any{
				"_tag":       mcpConstString("swipe"),
				"x1":         mcpPropNumber("Normalized start x (0..1)."),
				"y1":         mcpPropNumber("Normalized start y (0..1)."),
				"x2":         mcpPropNumber("Normalized end x (0..1)."),
				"y2":         mcpPropNumber("Normalized end y (0..1)."),
				"durationMs": mcpPropNumberMin("Optional swipe duration in milliseconds.", 0),
			}),
			mcpSchemaObject([]string{"_tag", "text"}, map[string]any{
				"_tag": mcpConstString("text"),
				"text": mcpPropString("Text to type."),
			}),
			mcpSchemaObject([]string{"_tag", "key"}, map[string]any{
				"_tag": mcpConstString("key"),
				"key":  mcpPropNonEmptyString("Key name to press."),
			}),
			mcpSchemaObject([]string{"_tag", "button"}, map[string]any{
				"_tag":   mcpConstString("button"),
				"button": mcpPropEnum("Hardware/control button.", "home", "back", "rotate", "app_switcher"),
			}),
		},
	}
}

func mcpBatchActionSchemas() []any {
	return []any{
		mcpSchemaObject([]string{"type"}, map[string]any{
			"type":     mcpConstString("tap"),
			"ref":      mcpPropNonEmptyString(`Element ref (e.g. "@e1").`),
			"selector": mcpPropNonEmptyString(`Element selector (e.g. "label=Continue").`),
			"x":        mcpPropNumberMinMax("Normalized horizontal coordinate (0..1).", 0, 1),
			"y":        mcpPropNumberMinMax("Normalized vertical coordinate (0..1).", 0, 1),
			"settle":   mcpPropBool("Settle and return post-action diff."),
		}),
		mcpSchemaObject([]string{"type", "text"}, map[string]any{
			"type":     mcpConstString("fill"),
			"ref":      mcpPropNonEmptyString(`Element ref (e.g. "@e2").`),
			"selector": mcpPropNonEmptyString(`Element selector (e.g. "id=email").`),
			"text":     mcpPropString("Text to enter into the element."),
			"settle":   mcpPropBool("Settle and return post-action diff."),
		}),
		mcpSchemaObject([]string{"type", "direction"}, map[string]any{
			"type":      mcpConstString("scroll"),
			"direction": mcpPropEnum("", "up", "down", "left", "right", "top", "bottom", "refresh"),
			"amount":    mcpPropNumberMinMax("", 0.1, 1),
			"settle":    mcpPropBool(""),
		}),
		mcpSchemaObject([]string{"type"}, map[string]any{
			"type":       mcpConstString("longpress"),
			"ref":        mcpPropNonEmptyString(""),
			"selector":   mcpPropNonEmptyString(""),
			"x":          mcpPropNumberMinMax("", 0, 1),
			"y":          mcpPropNumberMinMax("", 0, 1),
			"durationMs": mcpPropNumberExclusiveMin("", 0),
			"settle":     mcpPropBool(""),
		}),
		mcpSchemaObject([]string{"type", "x1", "y1", "x2", "y2"}, map[string]any{
			"type":       mcpConstString("swipe"),
			"x1":         mcpPropNumberMinMax("", 0, 1),
			"y1":         mcpPropNumberMinMax("", 0, 1),
			"x2":         mcpPropNumberMinMax("", 0, 1),
			"y2":         mcpPropNumberMinMax("", 0, 1),
			"durationMs": mcpPropNumberMin("", 0),
			"settle":     mcpPropBool(""),
		}),
		mcpSchemaObject([]string{"type", "text"}, map[string]any{
			"type":   mcpConstString("text"),
			"text":   mcpPropString(""),
			"settle": mcpPropBool(""),
		}),
		mcpSchemaObject([]string{"type", "text"}, map[string]any{
			"type":   mcpConstString("type"),
			"text":   mcpPropString(""),
			"settle": mcpPropBool(""),
		}),
		mcpSchemaObject([]string{"type", "key"}, map[string]any{
			"type":      mcpConstString("key"),
			"key":       mcpPropNonEmptyString(""),
			"modifiers": mcpPropStringArray(),
			"settle":    mcpPropBool(""),
		}),
		mcpSchemaObject([]string{"type", "button"}, map[string]any{
			"type":   mcpConstString("button"),
			"button": mcpPropEnum("", "home", "back", "rotate", "app_switcher"),
			"settle": mcpPropBool(""),
		}),
		mcpSchemaObject([]string{"type"}, map[string]any{
			"type":      mcpConstString("wait"),
			"text":      mcpPropNonEmptyString("Wait until an element containing this text appears."),
			"absent":    mcpPropNonEmptyString("Wait until no element containing this text is present."),
			"selector":  mcpPropNonEmptyString("Wait until an element matching this selector appears."),
			"timeoutMs": mcpPropNumberExclusiveMin("Optional timeout in milliseconds (default 10000).", 0),
			"exact":     mcpPropBool(""),
			"idle":      mcpPropBool("Wait until the accessibility tree is idle (~300ms stable)."),
			"ms":        mcpPropNumberExclusiveMin("Optional fixed delay in milliseconds when no condition is supplied.", 0),
		}),
		mcpSchemaObject([]string{"type"}, map[string]any{
			"type":            mcpConstString("snapshot"),
			"includeAppState": mcpPropBool("Also inspect foregroundApp and installedUserApps (slower)."),
		}),
		mcpSchemaObject([]string{"type"}, map[string]any{
			"type":       mcpConstString("find"),
			"selector":   mcpPropNonEmptyString(""),
			"text":       mcpPropNonEmptyString(""),
			"existsOnly": mcpPropBool(""),
			"exact":      mcpPropBool(""),
		}),
		mcpSchemaObject([]string{"type"}, map[string]any{
			"type": mcpConstString("diff"),
		}),
		mcpSchemaObject([]string{"type", "app"}, map[string]any{
			"type":              mcpConstString("open"),
			"app":               mcpPropNonEmptyString(""),
			"autoDismissAlerts": mcpPropBool(""),
		}),
		mcpSchemaObject([]string{"type"}, map[string]any{
			"type": mcpConstString("screenshot"),
		}),
	}
}

func mcpHostURLProp() map[string]any {
	return mcpPropString("Optional host base URL; searches configured hosts when omitted.")
}

func mcpSessionBaseProps(sessionDescription string) map[string]any {
	return map[string]any{
		"sessionId": mcpPropNonEmptyString(sessionDescription),
		"hostUrl":   mcpHostURLProp(),
	}
}

func mcpBuildToolSchemas() map[string]map[string]any {
	simStatusProps := map[string]any{}

	simLeaseProps := map[string]any{
		"platform":           mcpPropEnum("Simulator platform to lease.", "ios", "android"),
		"device":             mcpPropString("Optional device template id, name, or UDID."),
		"name":               mcpPropString("Optional session name (for example a PR number)."),
		"idleTimeoutMinutes": mcpPropNumberExclusiveMin("Optional idle timeout in minutes before the session auto-stops.", 0),
		"record":             mcpPropBool("Record the session to an MP4 artifact."),
		"persist":            mcpPropBool("iOS and Android: keep the simulator/AVD clone on stop and resume it on the next lease with the same name; --forget deletes it."),
		"agent":              mcpPropString("Agent name/attribution for the session (for example claude-code)."),
		"gitCommit":          mcpPropString("Git commit SHA associated with the session."),
		"gitBranch":          mcpPropString("Git branch associated with the session."),
		"url":                mcpPropString("App URL or deep link associated with the session."),
		"runtime":            mcpPropString("Optional runtime filter (for example 26.4) to disambiguate devices with the same name."),
		"host":               mcpPropString("Optional host name or URL; omit to pick the least-loaded host."),
	}

	simStopProps := mcpSessionBaseProps("Session id to stop.")
	simStopProps["forget"] = mcpPropBool("Also delete any persisted simulator clone saved under this session name.")
	simScreenshotProps := mcpSessionBaseProps("Session id to capture.")
	simScreenshotProps["format"] = mcpPropEnum("Image format (default png).", "png", "jpeg")
	simScreenshotProps["quality"] = mcpPropNumberMinMax("JPEG quality 1-100 (default 85).", 1, 100)
	simScreenshotProps["window"] = mcpPropBool("iOS only: capture the full Simulator window.")

	simInputProps := mcpSessionBaseProps("Session id to receive input.")
	simInputProps["input"] = mcpSimInputPayloadSchema()

	sessionSnapshotProps := mcpSessionBaseProps("Session id to inspect.")
	sessionSnapshotProps["role"] = mcpPropString("Only elements whose role contains this (for example button).")
	sessionSnapshotProps["textContains"] = mcpPropString("Only elements whose label/value/hint contains this text.")
	sessionSnapshotProps["id"] = mcpPropString("Only elements with this accessibility identifier.")
	sessionSnapshotProps["maxNodes"] = mcpPropNumberExclusiveMin("Return at most this many matching elements.", 0)
	sessionSnapshotProps["inViewport"] = mcpPropBool("Only elements visible on screen.")

	sessionOpenProps := mcpSessionBaseProps("Session id to drive.")
	sessionOpenProps["app"] = mcpPropNonEmptyString("Bundle/package id (e.g. com.apple.Preferences) or deep-link URL (e.g. myapp://home).")

	settleDescription := "When true, captures a pre-action snapshot and settles afterward, returning diff and elements."

	sessionTapProps := mcpSessionBaseProps("Session id to drive.")
	sessionTapProps["ref"] = mcpPropNonEmptyString(`Element ref from session_snapshot (e.g. "@e3").`)
	sessionTapProps["selector"] = mcpPropNonEmptyString(`Element selector (e.g. "label=Wi-Fi", "id=submit", "role=AXButton enabled=true").`)
	sessionTapProps["x"] = mcpPropNumberMinMax("Normalized horizontal coordinate (0..1).", 0, 1)
	sessionTapProps["y"] = mcpPropNumberMinMax("Normalized vertical coordinate (0..1).", 0, 1)
	sessionTapProps["settle"] = mcpPropBool(settleDescription)

	sessionFillProps := mcpSessionBaseProps("Session id to drive.")
	sessionFillProps["ref"] = mcpPropNonEmptyString(`Element ref from session_snapshot (e.g. "@e2").`)
	sessionFillProps["selector"] = mcpPropNonEmptyString(`Element selector (e.g. "id=email", "role=AXTextField label=Search").`)
	sessionFillProps["text"] = mcpPropString("Text to enter into the element.")
	sessionFillProps["settle"] = mcpPropBool(settleDescription)

	sessionScrollProps := mcpSessionBaseProps("Session id to drive.")
	sessionScrollProps["direction"] = mcpPropEnum("Semantic scroll direction.", "up", "down", "left", "right", "top", "bottom", "refresh")
	sessionScrollProps["amount"] = mcpPropNumberMinMax("Optional scroll distance multiplier (0.1..1.0, default 0.6).", 0.1, 1)
	sessionScrollProps["settle"] = mcpPropBool(settleDescription)

	sessionLongpressProps := mcpSessionBaseProps("Session id to drive.")
	sessionLongpressProps["ref"] = mcpPropNonEmptyString(`Element ref from session_snapshot (e.g. "@e3").`)
	sessionLongpressProps["selector"] = mcpPropNonEmptyString(`Element selector (e.g. "label=Message", "id=card_1").`)
	sessionLongpressProps["x"] = mcpPropNumberMinMax("Normalized horizontal coordinate (0..1).", 0, 1)
	sessionLongpressProps["y"] = mcpPropNumberMinMax("Normalized vertical coordinate (0..1).", 0, 1)
	sessionLongpressProps["durationMs"] = mcpPropNumberExclusiveMin("Optional press hold duration in milliseconds (default 800).", 0)
	sessionLongpressProps["settle"] = mcpPropBool(settleDescription)

	sessionWaitProps := mcpSessionBaseProps("Session id to wait on.")
	sessionWaitProps["text"] = mcpPropNonEmptyString("Wait until an element containing this text appears.")
	sessionWaitProps["absent"] = mcpPropNonEmptyString("Wait until no element containing this text is present.")
	sessionWaitProps["selector"] = mcpPropNonEmptyString(`Wait until an element matching this selector appears (e.g. "id=home_tab", "role=AXButton label=Done").`)
	sessionWaitProps["timeoutMs"] = mcpPropNumberExclusiveMin("Optional timeout in milliseconds (default 10000).", 0)
	sessionWaitProps["exact"] = mcpPropBool("Require exact text/attribute matching.")
	sessionWaitProps["idle"] = mcpPropBool("Wait until the accessibility tree is idle (~300ms stable).")

	sessionFindProps := mcpSessionBaseProps("Session id to query.")
	sessionFindProps["selector"] = mcpPropNonEmptyString(`Element selector (e.g. "role=AXButton label=Continue", "id=submit").`)
	sessionFindProps["text"] = mcpPropNonEmptyString("Substring/text to search in element labels and values.")
	sessionFindProps["existsOnly"] = mcpPropBool("When true, returns only { ok, exists, count, elapsedMs } without element payloads.")
	sessionFindProps["exact"] = mcpPropBool("Require exact text/attribute matching.")

	sessionDiffProps := mcpSessionBaseProps("Session id to diff against its previous cached snapshot.")

	sessionSwipeProps := mcpSessionBaseProps("Session id to drive.")
	sessionSwipeProps["x1"] = mcpPropNumberMinMax("Normalized start x (0..1).", 0, 1)
	sessionSwipeProps["y1"] = mcpPropNumberMinMax("Normalized start y (0..1).", 0, 1)
	sessionSwipeProps["x2"] = mcpPropNumberMinMax("Normalized end x (0..1).", 0, 1)
	sessionSwipeProps["y2"] = mcpPropNumberMinMax("Normalized end y (0..1).", 0, 1)
	sessionSwipeProps["durationMs"] = mcpPropNumberMin("Optional swipe duration in milliseconds.", 0)
	sessionSwipeProps["settle"] = mcpPropBool(settleDescription)

	sessionTypeProps := mcpSessionBaseProps("Session id to drive.")
	sessionTypeProps["text"] = mcpPropString("Text to type into the focused field.")

	sessionButtonProps := mcpSessionBaseProps("Session id to drive.")
	sessionButtonProps["button"] = mcpPropEnum("Device button to press.", "home", "back", "rotate", "app_switcher")
	sessionButtonProps["settle"] = mcpPropBool(settleDescription)

	sessionLogsProps := mcpSessionBaseProps("Session id to read logs from.")
	sessionLogsProps["lines"] = mcpPropIntegerMinMax("Number of recent log lines to fetch (1..500, default 200).", 1, 500)

	sessionActivityProps := mcpSessionBaseProps("Session id to read activity from.")
	sessionActivityProps["limit"] = mcpPropIntegerMinMax("Maximum number of most-recent activity entries to return (1..500).", 1, 500)
	sessionActivityProps["actor"] = mcpPropEnum(`Filter activity by actor ("human" for the web UI, "agent" for API/CLI/MCP control).`, "human", "agent")

	sessionBatchProps := mcpSessionBaseProps("Session id to drive.")
	sessionBatchProps["actions"] = map[string]any{
		"minItems":    1,
		"maxItems":    100,
		"type":        "array",
		"items":       map[string]any{"oneOf": mcpBatchActionSchemas()},
		"description": "Ordered list of input, wait, and snapshot actions to execute in one round trip.",
	}
	sessionBatchProps["stopOnError"] = mcpPropBool("Stop executing remaining actions on the first failure (default true).")

	sessionDeviceProps := mcpSessionBaseProps("Session id to read or configure.")
	sessionDeviceProps["appearance"] = mcpPropEnum("UI appearance style.", "light", "dark")
	sessionDeviceProps["textSize"] = mcpPropNonEmptyString("Dynamic Type size (xs..xxxl, ax-m..ax-xxxl, or full category name).")
	sessionDeviceProps["largerA11ySizes"] = mcpPropEnum("Enable larger accessibility text sizes (iOS).", "on", "off")
	sessionDeviceProps["increaseContrast"] = mcpPropEnum("Enable Increase Contrast.", "on", "off")
	sessionDeviceProps["reduceMotion"] = mcpPropEnum("Enable Reduce Motion (live on iOS 27+).", "on", "off")
	sessionDeviceProps["reduceTransparency"] = mcpPropEnum("Enable Reduce Transparency (iOS).", "on", "off")
	sessionDeviceProps["showBorders"] = mcpPropEnum("Enable Show Borders (iOS).", "on", "off")
	sessionDeviceProps["colorFilter"] = mcpPropEnum("Display color filter (iOS).", "off", "grayscale", "deuteranopia", "protanopia", "tritanopia")
	sessionDeviceProps["voiceOver"] = mcpPropEnum("Enable VoiceOver (iOS).", "on", "off")
	sessionDeviceProps["liquidGlass"] = mcpPropNumberMinMax("Liquid Glass opacity between 0 and 1 (iOS 26/27+).", 0, 1)
	sessionDeviceProps["orientation"] = mcpPropEnum("Device orientation (iOS).", "portrait", "portraitUpsideDown", "landscapeLeft", "landscapeRight", "left", "right")
	sessionDeviceProps["location"] = mcpPropNonEmptyString(`Simulated GPS location as "lat,lon" or "clear".`)
	sessionDeviceProps["posture"] = mcpPropEnum("Foldable hinge posture (iPhone Duo, iOS 27+).", "closed", "partially-open", "open")
	sessionDeviceProps["hingeAngle"] = mcpPropNumberMinMax("Foldable hinge angle in degrees between 0 and 180 (iPhone Duo, iOS 27+).", 0, 180)

	sessionRotateProps := mcpSessionBaseProps("Session id to rotate.")
	sessionRotateProps["orientation"] = mcpPropEnum("Target orientation or direction (omit to toggle portrait/landscape).", "portrait", "portraitUpsideDown", "landscapeLeft", "landscapeRight", "left", "right")

	sessionShakeProps := mcpSessionBaseProps("Session id to shake.")

	sessionStatusBarProps := mcpSessionBaseProps("Session id whose status bar to manage (iOS).")
	sessionStatusBarProps["action"] = mcpPropEnum("Status bar operation.", "list", "clear", "override")
	sessionStatusBarProps["time"] = mcpPropNonEmptyString("Override time string (for example \"9:41\").")
	sessionStatusBarProps["dataNetwork"] = mcpPropNonEmptyString("Data network type (e.g. wifi, 5g, lte, 4g, 3g, hide).")
	sessionStatusBarProps["wifiMode"] = mcpPropNonEmptyString("Wi-Fi mode (searching, failed, active).")
	sessionStatusBarProps["wifiBars"] = mcpPropNonEmptyString("Wi-Fi bars (0..3).")
	sessionStatusBarProps["cellularMode"] = mcpPropNonEmptyString("Cellular mode (notSupported, searching, failed, active).")
	sessionStatusBarProps["cellularBars"] = mcpPropNonEmptyString("Cellular bars (0..4).")
	sessionStatusBarProps["operatorName"] = mcpPropNonEmptyString("Carrier / operator display name.")
	sessionStatusBarProps["batteryState"] = mcpPropNonEmptyString("Battery state (charging, charged, discharging).")
	sessionStatusBarProps["batteryLevel"] = mcpPropNonEmptyString("Battery level (0..100).")

	return map[string]map[string]any{
		"session_status":     mcpObjectSchema(nil, simStatusProps),
		"session_lease":      mcpObjectSchema([]string{"platform"}, simLeaseProps),
		"session_stop":       mcpObjectSchema([]string{"sessionId"}, simStopProps),
		"session_screenshot": mcpObjectSchema([]string{"sessionId"}, simScreenshotProps),
		"session_input":      mcpObjectSchema([]string{"sessionId", "input"}, simInputProps),
		"session_snapshot":   mcpObjectSchema([]string{"sessionId"}, sessionSnapshotProps),
		"session_open":       mcpObjectSchema([]string{"sessionId", "app"}, sessionOpenProps),
		"session_tap":        mcpObjectSchema([]string{"sessionId"}, sessionTapProps),
		"session_fill":       mcpObjectSchema([]string{"sessionId", "text"}, sessionFillProps),
		"session_scroll":     mcpObjectSchema([]string{"sessionId", "direction"}, sessionScrollProps),
		"session_longpress":  mcpObjectSchema([]string{"sessionId"}, sessionLongpressProps),
		"session_wait":       mcpObjectSchema([]string{"sessionId"}, sessionWaitProps),
		"session_find":       mcpObjectSchema([]string{"sessionId"}, sessionFindProps),
		"session_diff":       mcpObjectSchema([]string{"sessionId"}, sessionDiffProps),
		"session_swipe":      mcpObjectSchema([]string{"sessionId", "x1", "y1", "x2", "y2"}, sessionSwipeProps),
		"session_type":       mcpObjectSchema([]string{"sessionId", "text"}, sessionTypeProps),
		"session_button":     mcpObjectSchema([]string{"sessionId", "button"}, sessionButtonProps),
		"session_logs":       mcpObjectSchema([]string{"sessionId"}, sessionLogsProps),
		"session_activity":   mcpObjectSchema([]string{"sessionId"}, sessionActivityProps),
		"session_batch":      mcpObjectSchema([]string{"sessionId", "actions"}, sessionBatchProps),
		"session_device":     mcpObjectSchema([]string{"sessionId"}, sessionDeviceProps),
		"session_rotate":     mcpObjectSchema([]string{"sessionId"}, sessionRotateProps),
		"session_shake":      mcpObjectSchema([]string{"sessionId"}, sessionShakeProps),
		"session_status_bar": mcpObjectSchema([]string{"sessionId", "action"}, sessionStatusBarProps),
	}
}
