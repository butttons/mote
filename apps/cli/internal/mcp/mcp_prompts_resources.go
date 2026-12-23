package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"net/http"
	"strings"
	"sync"
)

const (
	mcpResourceNotFoundCode = -32002
	mcpResourceReadErrCode  = -32000
	mcpPromptsInstructions  = "Use mote MCP tools to lease, inspect, and drive iOS Simulator and Android Emulator sessions. Read mote://guide for workflows and selector guidance, mote://hosts for configured hosts, mote://devices for available templates, and mote://sessions for active sessions with view URLs. Always call session_stop when finished with a leased session."
)

type mcpPromptArgument struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required"`
}

type mcpPromptDefinition struct {
	Name        string              `json:"name"`
	Title       string              `json:"title,omitempty"`
	Description string              `json:"description,omitempty"`
	Arguments   []mcpPromptArgument `json:"arguments,omitempty"`
}

type mcpPromptMessageContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type mcpPromptMessage struct {
	Role    string                  `json:"role"`
	Content mcpPromptMessageContent `json:"content"`
}

type mcpPromptResult struct {
	Description string             `json:"description,omitempty"`
	Messages    []mcpPromptMessage `json:"messages"`
}

type mcpResourceDefinition struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	MimeType    string `json:"mimeType,omitempty"`
}

type mcpResourceContents struct {
	URI      string `json:"uri"`
	MimeType string `json:"mimeType,omitempty"`
	Text     string `json:"text"`
}

type mcpResourceReadResult struct {
	Contents []mcpResourceContents `json:"contents"`
}

func mcpPromptDefinitions() []mcpPromptDefinition {
	return []mcpPromptDefinition{
		{
			Name:        "qa_app",
			Title:       "QA an app on a simulator",
			Description: "Lease a simulator, launch an app, inspect the accessibility tree, run a test flow with settle/wait assertions, capture evidence, and stop the session.",
			Arguments: []mcpPromptArgument{
				{Name: "app", Description: "Bundle ID (iOS), package ID (Android), or deep-link URL to test.", Required: true},
				{Name: "flow", Description: "User flow or verification scenario to execute.", Required: true},
				{Name: "platform", Description: "Target platform: ios or android (default: ios).", Required: false},
				{Name: "device", Description: "Optional device template name, ID, or UDID.", Required: false},
				{Name: "record", Description: "Set to true to record a video replay (default: false).", Required: false},
			},
		},
		{
			Name:        "inspect_screen",
			Title:       "Inspect and debug the current screen",
			Description: "Inspect an active simulator session using accessibility snapshot, screenshot, logs, and recent activity, then suggest selectors or next steps.",
			Arguments: []mcpPromptArgument{
				{Name: "sessionId", Description: "Active mote session ID.", Required: true},
				{Name: "hostUrl", Description: "Optional mote host URL owning the session.", Required: false},
				{Name: "focus", Description: "Optional screen, control, or issue to focus on.", Required: false},
			},
		},
		{
			Name:        "expo_simulator_workflow",
			Title:       "Run an Expo / React Native app on a simulator",
			Description: "Bootstrap and test an Expo / React Native app using mote.json, EAS preview-simulator builds or live Metro dev client, and native mote controls.",
			Arguments: []mcpPromptArgument{
				{Name: "bundleId", Description: "iOS bundle ID or Android package ID of the Expo app.", Required: true},
				{Name: "repoPath", Description: "Optional path to the Expo repository containing mote.json.", Required: false},
				{Name: "platform", Description: "Target platform: ios or android (default: ios).", Required: false},
				{Name: "mode", Description: "Build mode: preview (standalone preview-simulator) or dev (development-simulator with Metro).", Required: false},
				{Name: "scheme", Description: "App URL scheme for dev-client deep links (used when mode is dev).", Required: false},
				{Name: "metroUrl", Description: "Metro tunnel URL to connect the dev client to (used when mode is dev).", Required: false},
			},
		},
		{
			Name:        "ios_xcode_build_install",
			Title:       "Build, install, and launch a raw Swift / Xcode app",
			Description: "Build an iOS Simulator app with xcodebuild matched to the host runtime, upload the .app.tar.gz to a mote session, launch it, and verify.",
			Arguments: []mcpPromptArgument{
				{Name: "scheme", Description: "Xcode scheme to build.", Required: true},
				{Name: "bundleId", Description: "iOS bundle identifier of the built app.", Required: true},
				{Name: "appName", Description: "Built .app name without extension (defaults to scheme).", Required: false},
				{Name: "deploymentTarget", Description: "Optional IPHONEOS_DEPLOYMENT_TARGET override to match the host iOS runtime (for example 26.0).", Required: false},
				{Name: "sessionId", Description: "Existing mote session ID (omit to lease a new iOS session).", Required: false},
			},
		},
	}
}

func mcpResourceDefinitions() []mcpResourceDefinition {
	return []mcpResourceDefinition{
		{
			URI:         "mote://guide",
			Name:        "guide",
			Title:       "Mote MCP Agent Guide",
			Description: "Concise instructions for using mote MCP tools, selectors, alerts, HITL activity, and multi-host resources.",
			MimeType:    "text/markdown",
		},
		{
			URI:         "mote://hosts",
			Name:        "hosts",
			Title:       "Configured Mote Hosts",
			Description: "Configured mote hosts with live reachability and health metadata (never exposes auth tokens).",
			MimeType:    "application/json",
		},
		{
			URI:         "mote://status",
			Name:        "status",
			Title:       "Host Health, Devices, and Sessions",
			Description: "Combined live status across all configured mote hosts (health, capabilities, devices, and active sessions).",
			MimeType:    "application/json",
		},
		{
			URI:         "mote://devices",
			Name:        "devices",
			Title:       "Available Simulator Devices",
			Description: "Live simulator and emulator templates reported by configured mote hosts.",
			MimeType:    "application/json",
		},
		{
			URI:         "mote://sessions",
			Name:        "sessions",
			Title:       "Active Simulator Sessions",
			Description: "Currently active (non-stopped) sessions across configured mote hosts with viewer URLs.",
			MimeType:    "application/json",
		},
	}
}

const mcpGuideMarkdown = `# Mote MCP Agent Guide

mote provides native, runner-free control for iOS Simulator and Android Emulator sessions over MCP.

## Core UI Loop
1. Check hosts and templates with ` + "`session_status`" + ` (or read ` + "`mote://hosts`" + ` / ` + "`mote://devices`" + `).
2. Lease a fresh isolated clone with ` + "`session_lease`" + ` (` + "`platform`" + `, unique ` + "`name`" + `, optional ` + "`device`" + `, ` + "`runtime`" + `, ` + "`record`" + `, ` + "`persist`" + `). On iOS, ` + "`persist: true`" + ` keeps the clone on ` + "`session_stop`" + ` and resumes it on the next lease with the same ` + "`name`" + ` (pass ` + "`forget: true`" + ` to ` + "`session_stop`" + ` to delete it).
3. Launch your app with ` + "`session_open`" + ` (bundle ID on iOS, package ID on Android, or deep-link URL).
4. Inspect with ` + "`session_snapshot`" + ` to get ` + "`@e1..@eN`" + ` element refs, roles, labels, values, and frames.
5. Interact using refs or semantic selectors (` + "`label=...`" + `, ` + "`id=...`" + `, ` + "`role=...`" + `) via ` + "`session_tap`" + `, ` + "`session_fill`" + `, ` + "`session_scroll`" + `, ` + "`session_longpress`" + `, or ` + "`session_batch`" + `. Pass ` + "`settle: true`" + ` to get a post-action diff instead of issuing an extra snapshot.
6. Wait/assert transitions with ` + "`session_wait`" + ` and ` + "`session_find`" + `.
7. Capture evidence with ` + "`session_screenshot`" + ` and ` + "`session_logs`" + ` when debugging or reporting results.
8. Always call ` + "`session_stop`" + ` when done (on success, failure, or abort), unless a human is actively collaborating on the session.

## Selectors & Refs
- Prefer ` + "`@ref`" + `s from the latest snapshot or semantic selectors (` + "`label=Continue`" + `, ` + "`id=email`" + `, ` + "`role=AXButton`" + `) over normalized coordinates.
- Refs become stale after UI mutations; re-read from the ` + "`settle: true`" + ` diff or take a fresh ` + "`session_snapshot`" + `.
- When a tree is large, filter ` + "`session_snapshot`" + ` with ` + "`role`" + `, ` + "`textContains`" + `, ` + "`identifier`" + `, ` + "`maxNodes`" + `, or ` + "`inViewport`" + `.

## Permissions, ATT & Blocking Alerts
- Apple excludes App Tracking Transparency (ATT) from ` + "`xcrun simctl privacy grant all`" + `, so \"Ask App Not to Track\" may still appear after pre-granting.
- When a SpringBoard alert covers the frontmost app and the accessibility tree appears empty, iOS snapshots fall back to Vision OCR so alert buttons remain visible and tappable.
- Call ` + "`session_dismiss_alert`" + ` first; if needed, use ` + "`session_find`" + ` + ` + "`session_tap`" + ` in priority order: ` + "`Ask App Not to Track`" + ` -> ` + "`Allow While Using App`" + ` / ` + "`While using the app`" + ` -> ` + "`Allow`" + ` -> ` + "`Continue`" + `.

## Human-in-the-Loop (HITL)
- Every action is actor-tagged (` + "`human`" + `, ` + "`agent`" + `, or ` + "`system`" + `).
- Before resuming work on a shared session, call ` + "`session_activity`" + ` with ` + "`actor: \"human\"`" + ` and take a fresh ` + "`session_snapshot`" + `.
- Do not stop a session that a human is actively using without confirming.

## Expo / React Native Deep Links
- For standalone builds, use ` + "`easProfile: \"preview-simulator\"`" + ` in ` + "`mote.json`" + ` and bootstrap via CLI ` + "`mote ensure <sessionId>`" + ` (MCP ` + "`session_open`" + ` launches already-installed apps).
- For live Metro dev clients, open ` + "`exp+<scheme>://expo-development-client/?url=<encoded-tunnel>`" + ` (never use legacy ` + "`?__expo_url=`" + `).

## Resources & Error Codes
- ` + "`mote://guide`" + ` — this static guide (` + "`text/markdown`" + `).
- ` + "`mote://hosts`" + ` — configured hosts with live reachability (no tokens exposed).
- ` + "`mote://status`" + ` — combined host health, capabilities, devices, and active sessions.
- ` + "`mote://devices`" + ` — live device templates across configured hosts.
- ` + "`mote://sessions`" + ` — active sessions with viewer URLs.
- Protocol errors: ` + "`-32602`" + ` for invalid params, unknown prompts, or missing required prompt arguments; ` + "`-32002`" + ` for unknown resource URIs; ` + "`-32000`" + ` for upstream host read failures.

- ` + "`session_open`" + ` accepts ` + "`forceStop: true`" + ` on Android (` + "`am force-stop`" + ` before launch).
- ` + "`session_logs`" + ` supports filtering by ` + "`app`" + `, ` + "`tag`" + `, and ` + "`grep`" + ` (CLI ` + "`mote logs`" + ` prints plain text by default).
- ` + "`session_vitals`" + ` includes ` + "`scope`" + ` (` + "`\"app\"`" + ` on iOS, ` + "`\"emulator\"`" + ` on Android), ` + "`cpuNote`" + `, and ` + "`cpuCores`" + `.
- CLI-only utilities: ` + "`mote forward [sessionId] <port...>`" + ` (zero-LAN reverse TCP tunnel over WSS) and ` + "`mote share <recordingId> --from <ts> --to <ts>`" + ` (trimmed replay upload with rebased markers/vitals/logs).

## Security
- Never print, echo, log, or embed auth tokens in prompts, logs, or URLs.
`

func (s *mcpServer) handlePromptsGet(id json.RawMessage, paramsRaw json.RawMessage) ([]byte, bool) {
	if len(bytes.TrimSpace(paramsRaw)) == 0 {
		encoded, _ := mcpMarshalError(id, mcpInvalidParamsCode, "Invalid params")
		return encoded, true
	}
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(paramsRaw, &params); err != nil {
		encoded, _ := mcpMarshalError(id, mcpInvalidParamsCode, "Invalid params")
		return encoded, true
	}
	name := strings.TrimSpace(params.Name)
	if name == "" {
		encoded, _ := mcpMarshalError(id, mcpInvalidParamsCode, "Invalid params: prompt name is required")
		return encoded, true
	}
	args := map[string]string{}
	if trimmed := bytes.TrimSpace(params.Arguments); len(trimmed) > 0 && string(trimmed) != "null" {
		var rawArgs map[string]any
		if err := json.Unmarshal(trimmed, &rawArgs); err != nil {
			encoded, _ := mcpMarshalError(id, mcpInvalidParamsCode, "Invalid params: arguments must be an object")
			return encoded, true
		}
		for key, value := range rawArgs {
			text, ok := value.(string)
			if !ok {
				encoded, _ := mcpMarshalError(id, mcpInvalidParamsCode, fmt.Sprintf("Invalid params: argument %q must be a string", key))
				return encoded, true
			}
			args[key] = text
		}
	}
	result, err := s.renderPrompt(name, args)
	if err != nil {
		encoded, _ := mcpMarshalError(id, mcpInvalidParamsCode, err.Error())
		return encoded, true
	}
	encoded, err := mcpMarshalSuccess(id, result)
	if err != nil {
		encoded, _ = mcpMarshalError(id, -32603, "Internal error")
	}
	return encoded, true
}

func (s *mcpServer) renderPrompt(name string, args map[string]string) (mcpPromptResult, error) {
	idx, ok := s.promptIndex[name]
	if !ok {
		return mcpPromptResult{}, fmt.Errorf("Unknown prompt: %s", name)
	}
	def := s.promptDefs[idx]
	missing := []string{}
	for _, arg := range def.Arguments {
		if arg.Required && strings.TrimSpace(args[arg.Name]) == "" {
			missing = append(missing, arg.Name)
		}
	}
	if len(missing) > 0 {
		return mcpPromptResult{}, fmt.Errorf("Missing required argument(s) for prompt %q: %s", name, strings.Join(missing, ", "))
	}

	val := func(key, fallback string) string {
		if trimmed := strings.TrimSpace(args[key]); trimmed != "" {
			return trimmed
		}
		return fallback
	}

	var text string
	switch name {
	case "qa_app":
		app := val("app", "")
		flow := val("flow", "")
		platform := strings.ToLower(val("platform", "ios"))
		device := val("device", "")
		record := strings.EqualFold(val("record", "false"), "true")

		leaseLine := fmt.Sprintf(`2. Call `+"`session_lease`"+` with `+"`platform: %q`"+` and a fresh unique `+"`name`"+` (for example `+"`qa-<short-slug>`"+`)`, platform)
		if device != "" {
			leaseLine += fmt.Sprintf(`, `+"`device: %q`"+``, device)
		}
		if record {
			leaseLine += `, ` + "`record: true`"
		}
		leaseLine += ". Record the returned `sessionId`, `hostUrl`, and `viewUrl`."

		text = fmt.Sprintf(
			"Run a QA verification flow on a mote simulator and always clean up the session.\n\n"+
				"Target app: `%s`\n"+
				"Platform: `%s`\n"+
				"Flow to verify:\n%s\n\n"+
				"Steps:\n"+
				"1. Read `mote://devices` or call `session_status` to confirm a healthy host has capacity for `%s`.\n"+
				"%s\n"+
				"3. Call `session_open` with `app: %q` (if running from an Expo repo with `mote.json` and the app is not installed yet, run `mote ensure <sessionId>` from the repo CLI first).\n"+
				"4. If a system or ATT alert blocks the app (note: Apple excludes ATT from `simctl privacy grant all`), call `session_dismiss_alert`, or `session_find` + `session_tap` (`Ask App Not to Track` -> `Allow While Using App` -> `Allow` -> `Continue`).\n"+
				"5. Call `session_snapshot`, then execute the flow using `session_tap`, `session_fill`, `session_scroll`, or `session_batch` with `settle: true`. Prefer `@ref`s and semantic selectors (`label=...`, `id=...`, `role=...`) over raw coordinates, and never reuse stale refs after a mutation.\n"+
				"6. Use `session_wait` and `session_find` to verify transitions and expected UI state.\n"+
				"7. On any failure or unexpected screen, capture `session_screenshot` and `session_logs` (plus `session_activity` if a human interacted).\n"+
				"8. Always call `session_stop` with the `sessionId` when finished (success, failure, or abort). Report pass/fail per step, key logs/screenshots, and the `viewUrl` if recorded.",
			app, platform, flow, platform, leaseLine, app,
		)

	case "inspect_screen":
		sessionID := val("sessionId", "")
		hostURL := val("hostUrl", "")
		focus := val("focus", "")
		hostClause := ""
		if hostURL != "" {
			hostClause = fmt.Sprintf(`, hostUrl: %q`, hostURL)
		}
		focusLine := ""
		if focus != "" {
			focusLine = fmt.Sprintf("Focus: %s\n\n", focus)
		}
		text = fmt.Sprintf(
			"Inspect and debug the active mote simulator session `%s` without making unexpected mutations.\n\n"+
				"%s"+
				"Steps:\n"+
				"1. Call `session_snapshot` (`sessionId: %q`%s) to read the live accessibility tree (`@e1..@eN`, `foregroundApp`, roles, labels, values).\n"+
				"2. Call `session_screenshot` (`sessionId: %q`%s) to inspect the rendered UI visually.\n"+
				"3. Call `session_logs` (`sessionId: %q`%s, `lines: 100`) to look for crashes, JS errors, or network failures.\n"+
				"4. Call `session_activity` (`sessionId: %q`%s, `limit: 20`) to see recent `human`/`agent` actions before touching the device.\n"+
				"5. If the tree looks empty or blocked by a SpringBoard/ATT/permission alert, check OCR output from `session_snapshot` and suggest or run `session_dismiss_alert` (priority: `Ask App Not to Track` -> `Allow While Using App` -> `Allow` -> `Continue`).\n"+
				"6. If debugging a WebView screen, also check `session_web` (`action: \"console\"` / `\"network\"`).\n\n"+
				"Summarize:\n"+
				"- What screen/state is currently shown and which app is in the foreground.\n"+
				"- Any visible errors, warnings, or blocking alerts from logs/screenshot.\n"+
				"- Concrete next selectors (`@ref`, `label=...`, `id=...`, `role=...`) and recommended actions.",
			sessionID, focusLine,
			sessionID, hostClause,
			sessionID, hostClause,
			sessionID, hostClause,
			sessionID, hostClause,
		)

	case "expo_simulator_workflow":
		bundleID := val("bundleId", "")
		repoPath := val("repoPath", "<repo-root>")
		platform := strings.ToLower(val("platform", "ios"))
		mode := strings.ToLower(val("mode", "preview"))
		scheme := val("scheme", "<scheme>")
		metroURL := val("metroUrl", "<encoded-metro-tunnel-url>")

		var launchSection string
		if mode == "dev" || mode == "development" {
			launchSection = fmt.Sprintf(
				"3. For live Metro (`development-simulator`), connect using the dev-client deep link:\n"+
					"   `session_open` with `app: \"exp+%s://expo-development-client/?url=%s\"`\n"+
					"   (URL-encode the tunnel URL; never use legacy `?__expo_url=`).\n"+
					"4. Dismiss the Expo Dev Client welcome `Continue` dialog (and any ATT prompt) via `session_dismiss_alert`.",
				scheme, metroURL,
			)
		} else {
			launchSection = fmt.Sprintf(
				"3. From `%s`, run `mote ensure <sessionId>` (reads `mote.json`, resolves the latest finished `preview-simulator` EAS build, caches it under `~/.cache/mote/builds/`, installs if missing, launches `%s`, pre-grants permissions, and auto-dismisses alerts).\n"+
					"   If already installed, skip `mote ensure` and call `session_open` with `app: %q`.\n"+
					"4. Note: Apple excludes ATT from `simctl privacy grant all`, so call `session_dismiss_alert` if a tracking prompt still appears.",
				repoPath, bundleID, bundleID,
			)
		}

		text = fmt.Sprintf(
			"Bootstrap and test the Expo / React Native app `%s` on a mote `%s` simulator.\n\n"+
				"Mode: `%s`\n"+
				"Repository: `%s`\n\n"+
				"Expected `mote.json` at repo root:\n"+
				"```json\n"+
				"{\n"+
				"  \"ios\": { \"bundleId\": \"%s\", \"easProfile\": \"preview-simulator\" },\n"+
				"  \"android\": { \"packageId\": \"%s\", \"easProfile\": \"preview-simulator\" },\n"+
				"  \"autoDismissAlerts\": true,\n"+
				"  \"grantPermissions\": true\n"+
				"}\n"+
				"```\n\n"+
				"Steps:\n"+
				"1. Read `mote://hosts` or call `session_status` to confirm a healthy `%s` host.\n"+
				"2. Call `session_lease` with `platform: %q` and a fresh unique `name`.\n"+
				"%s\n"+
				"5. Inspect with `session_snapshot`, drive interactions using `@ref`/selectors with `settle: true`, and verify with `session_wait`/`session_find`.\n"+
				"6. Capture `session_logs` (and `session_screenshot` on failure), then always call `session_stop` when finished.",
			bundleID, platform, mode, repoPath, bundleID, bundleID, platform, platform, launchSection,
		)

	case "ios_xcode_build_install":
		scheme := val("scheme", "")
		bundleID := val("bundleId", "")
		appName := val("appName", scheme)
		deploymentTarget := val("deploymentTarget", "")
		sessionID := val("sessionId", "")

		buildPrefix := ""
		if deploymentTarget != "" {
			buildPrefix = fmt.Sprintf("IPHONEOS_DEPLOYMENT_TARGET=%s ", deploymentTarget)
		}
		derivedPath := fmt.Sprintf("/tmp/%s-derived", strings.ToLower(appName))
		tarPath := fmt.Sprintf("/tmp/%s.app.tar.gz", appName)

		sessionStep := "2. Call `session_lease` (`platform: \"ios\"`, fresh unique `name`) to obtain `sessionId` and `hostUrl`."
		if sessionID != "" {
			sessionStep = fmt.Sprintf("2. Use existing session `%s` (confirm its `hostUrl` via `mote://sessions` if needed).", sessionID)
		}

		text = fmt.Sprintf(
			"Build, upload, launch, and verify the raw Swift / Xcode iOS app `%s` (`%s`) on a mote simulator.\n\n"+
				"Steps:\n"+
				"1. Check the host iOS runtime version via `mote://devices` or `session_status`. If the project deployment target is newer than the host runtime, pass `IPHONEOS_DEPLOYMENT_TARGET=<host-major.minor>` to `xcodebuild`.\n"+
				"%s\n"+
				"3. Build for the iOS Simulator:\n"+
				"   ```bash\n"+
				"   %sxcodebuild -scheme %q -sdk iphonesimulator \\\n"+
				"     -destination 'generic/platform=iOS Simulator' \\\n"+
				"     -configuration Debug -derivedDataPath %s build\n"+
				"   ```\n"+
				"4. Archive the `.app` bundle:\n"+
				"   ```bash\n"+
				"   tar -czf %s -C %s/Build/Products/Debug-iphonesimulator %s.app\n"+
				"   ```\n"+
				"5. Upload to the session without printing or logging `MOTE_AUTH_TOKEN`:\n"+
				"   ```bash\n"+
				"   curl -fsS -X POST \"<hostUrl>/api/sessions/<sessionId>/install\" \\\n"+
				"     -H \"Authorization: Bearer $MOTE_AUTH_TOKEN\" \\\n"+
				"     -H \"Content-Type: application/octet-stream\" \\\n"+
				"     -H \"X-Filename: %s.app.tar.gz\" \\\n"+
				"     --data-binary @%s\n"+
				"   ```\n"+
				"   (If using `mote.json`, omit `easProfile` so `mote ensure` only launches.)\n"+
				"6. Call `session_open` with `app: %q`, then verify with `session_snapshot` (`foregroundApp` should equal `%s` and `@e1..@eN` refs should appear).\n"+
				"7. Handle any ATT/permission alert via `session_dismiss_alert`, and always call `session_stop` when finished.",
			scheme, bundleID, sessionStep, buildPrefix, scheme, derivedPath,
			tarPath, derivedPath, appName, appName, tarPath, bundleID, bundleID,
		)
	}

	return mcpPromptResult{
		Description: def.Description,
		Messages: []mcpPromptMessage{
			{
				Role: "user",
				Content: mcpPromptMessageContent{
					Type: "text",
					Text: text,
				},
			},
		},
	}, nil
}

func (s *mcpServer) handleResourcesRead(id json.RawMessage, paramsRaw json.RawMessage) ([]byte, bool) {
	if len(bytes.TrimSpace(paramsRaw)) == 0 {
		encoded, _ := mcpMarshalError(id, mcpInvalidParamsCode, "Invalid params")
		return encoded, true
	}
	var params struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(paramsRaw, &params); err != nil {
		encoded, _ := mcpMarshalError(id, mcpInvalidParamsCode, "Invalid params")
		return encoded, true
	}
	uri := strings.TrimSpace(params.URI)
	if uri == "" {
		encoded, _ := mcpMarshalError(id, mcpInvalidParamsCode, "Invalid params: uri is required")
		return encoded, true
	}
	if _, ok := s.resourceIndex[uri]; !ok {
		encoded, _ := mcpMarshalError(id, mcpResourceNotFoundCode, fmt.Sprintf("Resource not found: %s", uri))
		return encoded, true
	}
	result, err := s.readResource(uri)
	if err != nil {
		encoded, _ := mcpMarshalError(id, mcpResourceReadErrCode, fmt.Sprintf("Failed to read resource %s: %s", uri, err.Error()))
		return encoded, true
	}
	encoded, err := mcpMarshalSuccess(id, result)
	if err != nil {
		encoded, _ = mcpMarshalError(id, -32603, "Internal error")
	}
	return encoded, true
}

func mcpRedactToken(message, token string) string {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" || message == "" {
		return message
	}
	return strings.ReplaceAll(message, trimmed, "[REDACTED]")
}

func mcpSessionViewURL(getenv func(string) string, hostURL, sessionID, explicit string) string {
	if explicit != "" {
		return explicit
	}
	base := client.ViewerBaseURL(hostURL, getenv)
	return base + "/" + client.ViewerDomain(hostURL) + "/sessions/" + mcpEncodeURIComponent(sessionID)
}

func mcpExplicitViewURL(session map[string]any) string {
	if session == nil {
		return ""
	}
	for _, key := range []string{"viewerUrl", "viewUrl"} {
		if explicit, ok := asString(session[key]); ok && strings.TrimSpace(explicit) != "" {
			return strings.TrimSpace(explicit)
		}
	}
	return ""
}

func (s *mcpServer) readResource(uri string) (mcpResourceReadResult, error) {
	switch uri {
	case "mote://guide":
		return mcpResourceReadResult{
			Contents: []mcpResourceContents{{
				URI:      uri,
				MimeType: "text/markdown",
				Text:     mcpGuideMarkdown,
			}},
		}, nil

	case "mote://hosts":
		return s.readHostsResource(uri)

	case "mote://status":
		return s.readStatusResource(uri)

	case "mote://devices":
		return s.readDevicesResource(uri)

	case "mote://sessions":
		return s.readSessionsResource(uri)

	default:
		return mcpResourceReadResult{}, fmt.Errorf("unknown resource %s", uri)
	}
}

func (s *mcpServer) readHostsResource(uri string) (mcpResourceReadResult, error) {
	hosts := client.LoadHosts(s.client.getenv)
	type hostInfo struct {
		Name            string `json:"name"`
		URL             string `json:"url"`
		TokenConfigured bool   `json:"tokenConfigured"`
		Status          string `json:"status"`
		Version         string `json:"version,omitempty"`
		APIVersion      any    `json:"apiVersion,omitempty"`
		ActiveSessions  any    `json:"activeSessions,omitempty"`
		MaxSessions     any    `json:"maxSessions,omitempty"`
		Capabilities    any    `json:"capabilities,omitempty"`
		Error           string `json:"error,omitempty"`
	}
	results := make([]hostInfo, len(hosts))
	var wg sync.WaitGroup
	for index, host := range hosts {
		wg.Add(1)
		go func(index int, host client.Host) {
			defer wg.Done()
			info := hostInfo{
				Name:            host.Name,
				URL:             host.URL,
				TokenConfigured: strings.TrimSpace(host.Token) != "",
				Status:          "unreachable",
			}
			raw, err := s.client.requestJSON(
				http.MethodGet,
				strings.TrimRight(host.URL, "/")+"/api/health",
				nil,
				2000,
				host.Token,
			)
			if err != nil {
				info.Error = mcpRedactToken(err.Error(), host.Token)
				results[index] = info
				return
			}
			if obj, ok := asObject(raw); ok {
				if status, ok := asString(obj["status"]); ok && status != "" {
					info.Status = status
				} else {
					info.Status = "online"
				}
				if version, ok := asString(obj["version"]); ok {
					info.Version = version
				}
				if apiVersion, exists := obj["apiVersion"]; exists {
					info.APIVersion = apiVersion
				}
				if active, exists := obj["activeSessions"]; exists {
					info.ActiveSessions = active
				}
				if max, exists := obj["maxSessions"]; exists {
					info.MaxSessions = max
				}
				if caps, exists := obj["capabilities"]; exists {
					info.Capabilities = caps
				}
			} else {
				info.Status = "online"
			}
			results[index] = info
		}(index, host)
	}
	wg.Wait()
	return mcpResourceReadResult{
		Contents: []mcpResourceContents{{
			URI:      uri,
			MimeType: "application/json",
			Text:     mcpPrettyJSON(map[string]any{"hosts": results}),
		}},
	}, nil
}

func (s *mcpServer) readStatusResource(uri string) (mcpResourceReadResult, error) {
	hosts := client.LoadHosts(s.client.getenv)
	if len(hosts) == 0 {
		return mcpResourceReadResult{}, fmt.Errorf("no mote hosts configured")
	}
	results := make([]mcpHostStatus, len(hosts))
	var wg sync.WaitGroup
	for index, host := range hosts {
		wg.Add(1)
		go func(index int, host client.Host) {
			defer wg.Done()
			status := s.fetchMCPHostStatus(host, 5000)
			if status.Error != "" {
				status.Error = mcpRedactToken(status.Error, host.Token)
			}
			results[index] = status
		}(index, host)
	}
	wg.Wait()
	okCount := 0
	var lastErr string
	for _, r := range results {
		if r.OK {
			okCount++
		} else if r.Error != "" {
			lastErr = r.Error
		}
	}
	if okCount == 0 {
		if lastErr == "" {
			lastErr = "all configured mote hosts are unreachable"
		}
		return mcpResourceReadResult{}, fmt.Errorf("%s", lastErr)
	}
	return mcpResourceReadResult{
		Contents: []mcpResourceContents{{
			URI:      uri,
			MimeType: "application/json",
			Text:     mcpPrettyJSON(map[string]any{"hosts": results}),
		}},
	}, nil
}

func (s *mcpServer) readDevicesResource(uri string) (mcpResourceReadResult, error) {
	hosts := client.LoadHosts(s.client.getenv)
	if len(hosts) == 0 {
		return mcpResourceReadResult{}, fmt.Errorf("no mote hosts configured")
	}
	type hostDevices struct {
		Name    string `json:"name"`
		URL     string `json:"url"`
		OK      bool   `json:"ok"`
		Error   string `json:"error,omitempty"`
		Devices any    `json:"devices,omitempty"`
	}
	results := make([]hostDevices, len(hosts))
	var wg sync.WaitGroup
	for index, host := range hosts {
		wg.Add(1)
		go func(index int, host client.Host) {
			defer wg.Done()
			raw, err := s.client.requestJSON(
				http.MethodGet,
				strings.TrimRight(host.URL, "/")+"/api/devices",
				nil,
				5000,
				host.Token,
			)
			if err != nil {
				results[index] = hostDevices{
					Name:  host.Name,
					URL:   host.URL,
					OK:    false,
					Error: mcpRedactToken(err.Error(), host.Token),
				}
				return
			}
			results[index] = hostDevices{
				Name:    host.Name,
				URL:     host.URL,
				OK:      true,
				Devices: raw,
			}
		}(index, host)
	}
	wg.Wait()
	okCount := 0
	var lastErr string
	for _, r := range results {
		if r.OK {
			okCount++
		} else if r.Error != "" {
			lastErr = r.Error
		}
	}
	if okCount == 0 {
		if lastErr == "" {
			lastErr = "all configured mote hosts are unreachable"
		}
		return mcpResourceReadResult{}, fmt.Errorf("%s", lastErr)
	}
	return mcpResourceReadResult{
		Contents: []mcpResourceContents{{
			URI:      uri,
			MimeType: "application/json",
			Text:     mcpPrettyJSON(map[string]any{"hosts": results}),
		}},
	}, nil
}

func (s *mcpServer) readSessionsResource(uri string) (mcpResourceReadResult, error) {
	hosts := client.LoadHosts(s.client.getenv)
	if len(hosts) == 0 {
		return mcpResourceReadResult{}, fmt.Errorf("no mote hosts configured")
	}
	type hostSessions struct {
		Name     string `json:"name"`
		URL      string `json:"url"`
		OK       bool   `json:"ok"`
		Error    string `json:"error,omitempty"`
		Sessions []any  `json:"sessions,omitempty"`
	}
	results := make([]hostSessions, len(hosts))
	var wg sync.WaitGroup
	for index, host := range hosts {
		wg.Add(1)
		go func(index int, host client.Host) {
			defer wg.Done()
			raw, err := s.client.requestJSON(
				http.MethodGet,
				strings.TrimRight(host.URL, "/")+"/api/sessions",
				nil,
				5000,
				host.Token,
			)
			if err != nil {
				results[index] = hostSessions{
					Name:  host.Name,
					URL:   host.URL,
					OK:    false,
					Error: mcpRedactToken(err.Error(), host.Token),
				}
				return
			}
			list, ok := asArray(raw)
			if !ok {
				results[index] = hostSessions{
					Name:  host.Name,
					URL:   host.URL,
					OK:    false,
					Error: "Invalid sessions response",
				}
				return
			}
			active := make([]any, 0, len(list))
			for _, item := range list {
				obj, ok := asObject(item)
				if !ok {
					active = append(active, item)
					continue
				}
				if status, ok := asString(obj["status"]); ok && status == "stopped" {
					continue
				}
				copied := make(map[string]any, len(obj)+1)
				for k, v := range obj {
					copied[k] = v
				}
				sessionID, _ := asString(copied["id"])
				explicitViewURL := mcpExplicitViewURL(copied)
				if sessionID != "" || explicitViewURL != "" {
					copied["viewUrl"] = mcpSessionViewURL(s.client.getenv, host.URL, sessionID, explicitViewURL)
				}
				active = append(active, copied)
			}
			results[index] = hostSessions{
				Name:     host.Name,
				URL:      host.URL,
				OK:       true,
				Sessions: active,
			}
		}(index, host)
	}
	wg.Wait()
	okCount := 0
	var lastErr string
	for _, r := range results {
		if r.OK {
			okCount++
		} else if r.Error != "" {
			lastErr = r.Error
		}
	}
	if okCount == 0 {
		if lastErr == "" {
			lastErr = "all configured mote hosts are unreachable"
		}
		return mcpResourceReadResult{}, fmt.Errorf("%s", lastErr)
	}
	return mcpResourceReadResult{
		Contents: []mcpResourceContents{{
			URI:      uri,
			MimeType: "application/json",
			Text:     mcpPrettyJSON(map[string]any{"hosts": results}),
		}},
	}, nil
}
