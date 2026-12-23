package mcp

import (
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"net/http"
	"net/url"
	"strings"
)

// mcpForwardTool describes an MCP tool that is a thin pass-through to one
// daemon session endpoint. Adding a capability here is all that is needed to
// expose it over MCP; register it in parity.go too.
type mcpForwardTool struct {
	name        string
	title       string
	description string
	required    []string
	props       map[string]any
	// build maps validated arguments to the HTTP call.
	build func(raw map[string]any) (method, suffix string, body any, timeoutMs int, err error)
}

func mcpStr(raw map[string]any, key string) string {
	v, _ := raw[key].(string)
	return strings.TrimSpace(v)
}

func mcpSessionProps(extra map[string]any) map[string]any {
	props := mcpSessionBaseProps("Session id.")
	for k, v := range extra {
		props[k] = v
	}
	return props
}

func mcpForwardTools() []mcpForwardTool {
	appProp := mcpPropNonEmptyString("Bundle id (iOS) or package id (Android).")
	return []mcpForwardTool{
		{
			name: "session_clipboard", title: "Read or write the device clipboard",
			description: `action "get" reads the clipboard; action "set" writes "text".`,
			required:    []string{"sessionId", "action"},
			props: mcpSessionProps(map[string]any{
				"action": mcpPropEnum("get or set.", "get", "set"),
				"text":   mcpPropString("Text to write when action is set."),
			}),
			build: func(raw map[string]any) (string, string, any, int, error) {
				if mcpStr(raw, "action") == "set" {
					text, ok := raw["text"].(string)
					if !ok {
						return "", "", nil, 0, mcpInvalid(`"text" is required when action is set`)
					}
					return http.MethodPost, "/clipboard", map[string]any{"text": text}, 30_000, nil
				}
				return http.MethodGet, "/clipboard", nil, 30_000, nil
			},
		},
		{
			name: "session_biometric", title: "Simulate biometric match or failure",
			description: `Simulate a Face ID / Touch ID / fingerprint "match" or "fail".`,
			required:    []string{"sessionId", "action"},
			props:       mcpSessionProps(map[string]any{"action": mcpPropEnum("match or fail.", "match", "fail")}),
			build: func(raw map[string]any) (string, string, any, int, error) {
				return http.MethodPost, "/biometric", map[string]any{"action": mcpStr(raw, "action")}, 60_000, nil
			},
		},
		{
			name: "session_push", title: "Send a push notification (iOS)",
			description: "Deliver an APNs-style JSON payload to an app on an iOS simulator.",
			required:    []string{"sessionId", "bundleId", "payload"},
			props: mcpSessionProps(map[string]any{
				"bundleId": appProp,
				"payload":  map[string]any{"type": "object", "description": "APNs payload, e.g. {\"aps\":{\"alert\":\"Hi\"}}."},
			}),
			build: func(raw map[string]any) (string, string, any, int, error) {
				return http.MethodPost, "/push", map[string]any{"bundleId": mcpStr(raw, "bundleId"), "payload": raw["payload"]}, 60_000, nil
			},
		},
		{
			name: "session_clear_data", title: "Clear an app's data",
			description: "Erase an installed app's data container without uninstalling it.",
			required:    []string{"sessionId", "app"},
			props:       mcpSessionProps(map[string]any{"app": appProp}),
			build: func(raw map[string]any) (string, string, any, int, error) {
				return http.MethodPost, "/clear-data", map[string]any{"app": mcpStr(raw, "app")}, 60_000, nil
			},
		},
		{
			name: "session_state", title: "Save or restore app state",
			description: "Save an app's data container as a named snapshot, or restore one into this session. Scope is app data only (no Keychain or system permissions).",
			required:    []string{"sessionId", "action", "name", "app"},
			props: mcpSessionProps(map[string]any{
				"action": mcpPropEnum("save or restore.", "save", "restore"),
				"name":   mcpPropNonEmptyString("State name (letters, numbers, . _ -)."),
				"app":    appProp,
				"launch": mcpPropBool("Launch the app after restoring."),
			}),
			build: func(raw map[string]any) (string, string, any, int, error) {
				body := map[string]any{"name": mcpStr(raw, "name"), "app": mcpStr(raw, "app")}
				if l, ok := raw["launch"].(bool); ok && l {
					body["launch"] = true
				}
				return http.MethodPost, "/state/" + mcpStr(raw, "action"), body, 300_000, nil
			},
		},
		{
			name: "session_pinch", title: "Pinch to zoom (iOS)",
			description: "Two-finger pinch centred on a ref or normalized point. scale > 1 zooms in, < 1 zooms out.",
			required:    []string{"sessionId"},
			props: mcpSessionProps(map[string]any{
				"ref":        mcpPropString("Element ref (for example @e3) to centre the pinch on."),
				"x":          mcpPropNumberMinMax("Normalized x (0-1) when no ref is given; default 0.5.", 0, 1),
				"y":          mcpPropNumberMinMax("Normalized y (0-1) when no ref is given; default 0.5.", 0, 1),
				"scale":      mcpPropNumberExclusiveMin("Zoom factor (default 2).", 0),
				"durationMs": mcpPropNumberExclusiveMin("Gesture duration (default 400).", 0),
			}),
			build: func(raw map[string]any) (string, string, any, int, error) {
				body := map[string]any{}
				for _, k := range []string{"x", "y", "scale", "durationMs"} {
					if v, ok := raw[k].(float64); ok {
						body[k] = v
					}
				}
				if r := mcpStr(raw, "ref"); r != "" {
					body["ref"] = r
				}
				return http.MethodPost, "/pinch", body, 30_000, nil
			},
		},
		{
			name: "session_edge_swipe", title: "Swipe in from a screen edge (iOS)",
			description: "Edge gesture: left = back, bottom = home, top = Notification Center, right = Control Center/side.",
			required:    []string{"sessionId", "edge"},
			props: mcpSessionProps(map[string]any{
				"edge":       mcpPropEnum("Which edge to start from.", "left", "right", "top", "bottom"),
				"durationMs": mcpPropNumberExclusiveMin("Gesture duration (default 400).", 0),
			}),
			build: func(raw map[string]any) (string, string, any, int, error) {
				body := map[string]any{"edge": mcpStr(raw, "edge")}
				if v, ok := raw["durationMs"].(float64); ok {
					body["durationMs"] = v
				}
				return http.MethodPost, "/edge-swipe", body, 30_000, nil
			},
		},
		{
			name: "session_dismiss_alert", title: "Dismiss a blocking system alert",
			description: "Dismiss an ATT, permission, notification, or Open-in prompt that is covering the app.",
			required:    []string{"sessionId"},
			props:       mcpSessionProps(nil),
			build: func(raw map[string]any) (string, string, any, int, error) {
				return http.MethodPost, "/dismiss-alert", map[string]any{}, 60_000, nil
			},
		},
		{
			name: "session_apps", title: "List installed apps",
			description: "List user apps installed on the session's device.",
			required:    []string{"sessionId"},
			props:       mcpSessionProps(nil),
			build: func(raw map[string]any) (string, string, any, int, error) {
				return http.MethodGet, "/apps", nil, 30_000, nil
			},
		},
		{
			name: "session_vitals", title: "Read session vitals",
			description: "Per-session CPU and memory samples.",
			required:    []string{"sessionId"},
			props:       mcpSessionProps(nil),
			build: func(raw map[string]any) (string, string, any, int, error) {
				return http.MethodGet, "/vitals", nil, 30_000, nil
			},
		},
		{
			name: "session_container", title: "Browse an app's data container",
			description: "List files in an app's data container (Android needs a debuggable build).",
			required:    []string{"sessionId", "app"},
			props: mcpSessionProps(map[string]any{
				"app":  appProp,
				"path": mcpPropString("Relative path inside the container."),
			}),
			build: func(raw map[string]any) (string, string, any, int, error) {
				q := url.Values{"app": {mcpStr(raw, "app")}}
				if p := mcpStr(raw, "path"); p != "" {
					q.Set("path", p)
				}
				return http.MethodGet, "/container?" + q.Encode(), nil, 30_000, nil
			},
		},
		{
			name: "session_prefs", title: "Get, set or delete app preferences",
			description: "Read, write or delete a key in an app's UserDefaults (iOS) or SharedPreferences (Android).",
			required:    []string{"sessionId", "action", "app", "key"},
			props: mcpSessionProps(map[string]any{
				"action": mcpPropEnum("get, set or delete.", "get", "set", "delete"),
				"app":    appProp,
				"key":    mcpPropNonEmptyString("Preference key."),
				"value":  mcpPropString("Value when action is set."),
				"type":   mcpPropString("Optional value type (string, int, bool, float...)."),
				"file":   mcpPropString("Optional preferences file/suite name."),
			}),
			build: func(raw map[string]any) (string, string, any, int, error) {
				q := url.Values{"app": {mcpStr(raw, "app")}, "key": {mcpStr(raw, "key")}}
				if f := mcpStr(raw, "file"); f != "" {
					q.Set("file", f)
				}
				switch mcpStr(raw, "action") {
				case "set":
					body := map[string]any{"app": mcpStr(raw, "app"), "key": mcpStr(raw, "key"), "value": raw["value"]}
					if t := mcpStr(raw, "type"); t != "" {
						body["type"] = t
					}
					if f := mcpStr(raw, "file"); f != "" {
						body["file"] = f
					}
					return http.MethodPut, "/prefs", body, 30_000, nil
				case "delete":
					return http.MethodDelete, "/prefs?" + q.Encode(), nil, 30_000, nil
				}
				return http.MethodGet, "/prefs?" + q.Encode(), nil, 30_000, nil
			},
		},
		{
			name: "session_web", title: "Inspect the active web view",
			description: `action "eval" runs "expression" in the page; "console" and "network" return recent entries.`,
			required:    []string{"sessionId", "action"},
			props: mcpSessionProps(map[string]any{
				"action":     mcpPropEnum("eval, console or network.", "eval", "console", "network"),
				"expression": mcpPropString("JavaScript expression when action is eval."),
			}),
			build: func(raw map[string]any) (string, string, any, int, error) {
				action := mcpStr(raw, "action")
				if action == "eval" {
					if mcpStr(raw, "expression") == "" {
						return "", "", nil, 0, mcpInvalid(`"expression" is required when action is eval`)
					}
					return http.MethodPost, "/web/eval", map[string]any{"expression": mcpStr(raw, "expression")}, 30_000, nil
				}
				return http.MethodGet, "/web/" + action, nil, 15_000, nil
			},
		},
	}
}

// mcpHostForwardTools are host-scoped (no sessionId) pass-throughs.
func mcpHostPrune(s *mcpServer, raw map[string]any) (any, error) {
	hosts := client.LoadHosts(s.client.getenv)
	if h := mcpStr(raw, "host"); h != "" {
		selected, err := client.SelectHostByFlag(hosts, h, s.client.getenv)
		if err != nil {
			return nil, err
		}
		hosts = selected
	}
	if len(hosts) != 1 {
		return nil, mcpInvalid(`"host" is required when several hosts are configured; prune is destructive`)
	}
	body := map[string]any{}
	for _, k := range []string{"dryRun", "all", "builds", "native", "states", "recordings", "artifacts", "tmp", "orphans"} {
		if v, ok := raw[k].(bool); ok && v {
			body[k] = true
		}
	}
	if v := mcpStr(raw, "olderThan"); v != "" {
		body["olderThan"] = v
	}
	return s.client.requestJSON(http.MethodPost, strings.TrimRight(hosts[0].URL, "/")+"/api/prune", body, 300_000, hosts[0].Token)
}

func mcpSelectSingleHost(s *mcpServer, raw map[string]any, toolName string) (client.Host, error) {
	hosts := client.LoadHosts(s.client.getenv)
	if h := mcpStr(raw, "host"); h != "" {
		selected, err := client.SelectHostByFlag(hosts, h, s.client.getenv)
		if err != nil {
			return client.Host{}, err
		}
		hosts = selected
	}
	if len(hosts) != 1 {
		return client.Host{}, mcpInvalid(`"host" is required when several hosts are configured for %s`, toolName)
	}
	return hosts[0], nil
}

func mcpHostTemplates(s *mcpServer, raw map[string]any) (any, error) {
	host, err := mcpSelectSingleHost(s, raw, "host_templates")
	if err != nil {
		return nil, err
	}
	return s.client.requestJSON(http.MethodGet, strings.TrimRight(host.URL, "/")+"/api/templates", nil, 30_000, host.Token)
}

func mcpTemplatePromote(s *mcpServer, raw map[string]any) (any, error) {
	host, err := mcpSelectSingleHost(s, raw, "host_template_promote")
	if err != nil {
		return nil, err
	}
	sessionID := mcpStr(raw, "sessionId")
	if sessionID == "" {
		return nil, mcpInvalid(`"sessionId" is required`)
	}
	body := map[string]any{"sessionId": sessionID}
	if v, ok := raw["recyclePool"].(bool); ok {
		body["recyclePool"] = v
	}
	return s.client.requestJSON(http.MethodPost, strings.TrimRight(host.URL, "/")+"/api/templates/promote", body, 120_000, host.Token)
}

func mcpTemplateReset(s *mcpServer, raw map[string]any) (any, error) {
	host, err := mcpSelectSingleHost(s, raw, "host_template_reset")
	if err != nil {
		return nil, err
	}
	device := mcpStr(raw, "device")
	if device == "" {
		return nil, mcpInvalid(`"device" is required`)
	}
	body := map[string]any{"device": device}
	if rt := mcpStr(raw, "runtime"); rt != "" {
		body["runtime"] = rt
	}
	if v, ok := raw["recyclePool"].(bool); ok {
		body["recyclePool"] = v
	}
	return s.client.requestJSON(http.MethodPost, strings.TrimRight(host.URL, "/")+"/api/templates/reset", body, 120_000, host.Token)
}

func mcpWarmPoolRecycle(s *mcpServer, raw map[string]any) (any, error) {
	host, err := mcpSelectSingleHost(s, raw, "host_pool_recycle")
	if err != nil {
		return nil, err
	}
	body := map[string]any{}
	if device := mcpStr(raw, "device"); device != "" {
		body["device"] = device
	}
	if rt := mcpStr(raw, "runtime"); rt != "" {
		body["runtime"] = rt
	}
	return s.client.requestJSON(http.MethodPost, strings.TrimRight(host.URL, "/")+"/api/warm-pool/recycle", body, 120_000, host.Token)
}

func mcpFindForwardTool(name string) (mcpForwardTool, bool) {
	for _, t := range mcpForwardTools() {
		if t.name == name {
			return t, true
		}
	}
	return mcpForwardTool{}, false
}

func (s *mcpServer) toolForward(tool mcpForwardTool, raw map[string]any) (any, error) {
	sessionID, hostURL, err := mcpParseBaseSession(raw)
	if err != nil {
		return nil, err
	}
	method, suffix, body, timeout, err := tool.build(raw)
	if err != nil {
		return nil, err
	}
	host, value, err := mcpAttemptOnHosts(s.client, hostURL, func(host client.Host) (any, error) {
		return s.client.requestJSON(method, mcpSessionURL(host, sessionID, suffix), body, timeout, host.Token)
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", tool.name, err)
	}
	if obj, ok := asObject(value); ok {
		obj["hostUrl"] = host.URL
		return obj, nil
	}
	return map[string]any{"hostUrl": host.URL, "result": value}, nil
}
