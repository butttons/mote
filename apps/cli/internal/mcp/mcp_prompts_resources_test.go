package mcp

import (
	"encoding/json"
	"github.com/butttons/mote/apps/cli/internal/client"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func connectMCPClientV20251125(t *testing.T, noWS bool, env map[string]string) (*mcpPipeClient, map[string]any) {
	t.Helper()
	client := startMCPPipeClient(t, noWS, env)
	response := client.request("initialize", map[string]any{
		"protocolVersion": mcpLatestProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "mcp-test-2025", "version": "1.0.0"},
	})
	result, ok := asObject(response["result"])
	if !ok {
		t.Fatalf("initialize result = %#v", response)
	}
	client.notify("notifications/initialized", nil)
	return client, result
}

func TestMCPInitializeCapabilitiesAndInstructions(t *testing.T) {
	daemon := newMCPTestDaemon(t, mcpTestDefaultHandler)
	_, result := connectMCPClientV20251125(t, false, mcpTestEnv(daemon.URL()))

	if result["protocolVersion"] != "2025-11-25" {
		t.Fatalf("protocolVersion = %v, want 2025-11-25", result["protocolVersion"])
	}
	caps, ok := asObject(result["capabilities"])
	if !ok {
		t.Fatalf("capabilities = %#v", result["capabilities"])
	}
	toolsCap, ok := asObject(caps["tools"])
	if !ok || toolsCap["listChanged"] != true {
		t.Fatalf("tools capability = %#v", caps["tools"])
	}
	if _, ok := asObject(caps["prompts"]); !ok {
		t.Fatalf("prompts capability missing or wrong type: %#v", caps["prompts"])
	}
	if _, ok := asObject(caps["resources"]); !ok {
		t.Fatalf("resources capability missing or wrong type: %#v", caps["resources"])
	}
	instructions, _ := asString(result["instructions"])
	if instructions == "" || !strings.Contains(instructions, "mote://guide") {
		t.Fatalf("instructions = %q", instructions)
	}
	if reqs := daemon.recorded(); len(reqs) != 0 {
		t.Fatalf("initialize should not call daemon, got %#v", reqs)
	}
}

func TestMCPPromptsListAndGet(t *testing.T) {
	daemon := newMCPTestDaemon(t, mcpTestDefaultHandler)
	client, _ := connectMCPClientV20251125(t, false, mcpTestEnv(daemon.URL()))

	listResp := client.request("prompts/list", nil)
	listResult, ok := asObject(listResp["result"])
	if !ok {
		t.Fatalf("prompts/list result = %#v", listResp)
	}
	prompts, ok := asArray(listResult["prompts"])
	if !ok || len(prompts) != 4 {
		t.Fatalf("prompts/list returned %d prompts: %#v", len(prompts), listResult["prompts"])
	}
	seen := map[string]bool{}
	for _, rawPrompt := range prompts {
		prompt, ok := asObject(rawPrompt)
		if !ok {
			t.Fatalf("prompt entry not object: %#v", rawPrompt)
		}
		name, _ := asString(prompt["name"])
		title, _ := asString(prompt["title"])
		desc, _ := asString(prompt["description"])
		if name == "" || title == "" || desc == "" {
			t.Fatalf("prompt missing metadata: %#v", prompt)
		}
		seen[name] = true
		args, ok := asArray(prompt["arguments"])
		if !ok || len(args) == 0 {
			t.Fatalf("prompt %s missing arguments: %#v", name, prompt["arguments"])
		}
		for _, rawArg := range args {
			arg, ok := asObject(rawArg)
			if !ok {
				t.Fatalf("prompt %s arg not object: %#v", name, rawArg)
			}
			argName, _ := asString(arg["name"])
			argDesc, _ := asString(arg["description"])
			_, hasReq := arg["required"].(bool)
			if argName == "" || argDesc == "" || !hasReq {
				t.Fatalf("prompt %s invalid arg schema: %#v", name, arg)
			}
		}
	}
	for _, expected := range []string{"qa_app", "inspect_screen", "expo_simulator_workflow", "ios_xcode_build_install"} {
		if !seen[expected] {
			t.Fatalf("missing expected prompt %s", expected)
		}
	}

	// Valid qa_app prompt with required and optional args.
	qaResp := client.request("prompts/get", map[string]any{
		"name": "qa_app",
		"arguments": map[string]any{
			"app":      "com.example.shop",
			"flow":     "Sign in and add an item to cart",
			"platform": "ios",
			"device":   "iphone-17-pro",
			"record":   "true",
		},
	})
	qaText := extractPromptText(t, qaResp)
	for _, needle := range []string{
		"com.example.shop",
		"Sign in and add an item to cart",
		`platform: "ios"`,
		`device: "iphone-17-pro"`,
		"`record: true`",
		"session_stop",
		"session_dismiss_alert",
	} {
		if !strings.Contains(qaText, needle) {
			t.Fatalf("qa_app missing %q in:\n%s", needle, qaText)
		}
	}

	// Valid inspect_screen prompt.
	inspectResp := client.request("prompts/get", map[string]any{
		"name": "inspect_screen",
		"arguments": map[string]any{
			"sessionId": "sess_42",
			"hostUrl":   "http://127.0.0.1:6080",
			"focus":     "checkout button disabled",
		},
	})
	inspectText := extractPromptText(t, inspectResp)
	for _, needle := range []string{"sess_42", "http://127.0.0.1:6080", "checkout button disabled", "session_snapshot", "session_screenshot", "session_logs", "session_activity"} {
		if !strings.Contains(inspectText, needle) {
			t.Fatalf("inspect_screen missing %q in:\n%s", needle, inspectText)
		}
	}

	// expo_simulator_workflow in dev mode.
	expoDevResp := client.request("prompts/get", map[string]any{
		"name": "expo_simulator_workflow",
		"arguments": map[string]any{
			"bundleId": "com.example.expo",
			"mode":     "dev",
			"scheme":   "myexpo",
			"metroUrl": "https%3A%2F%2Fmetro.example.com",
		},
	})
	expoDevText := extractPromptText(t, expoDevResp)
	for _, needle := range []string{
		"com.example.expo",
		"exp+myexpo://expo-development-client/?url=https%3A%2F%2Fmetro.example.com",
		"?__expo_url=",
	} {
		if !strings.Contains(expoDevText, needle) {
			t.Fatalf("expo_simulator_workflow (dev) missing %q in:\n%s", needle, expoDevText)
		}
	}

	// expo_simulator_workflow in preview mode (default).
	expoPreviewResp := client.request("prompts/get", map[string]any{
		"name": "expo_simulator_workflow",
		"arguments": map[string]any{
			"bundleId": "com.example.expo",
			"repoPath": "/work/my-expo",
		},
	})
	expoPreviewText := extractPromptText(t, expoPreviewResp)
	if !strings.Contains(expoPreviewText, "/work/my-expo") || !strings.Contains(expoPreviewText, "mote ensure") {
		t.Fatalf("expo_simulator_workflow (preview) = \n%s", expoPreviewText)
	}

	// ios_xcode_build_install prompt.
	xcodeResp := client.request("prompts/get", map[string]any{
		"name": "ios_xcode_build_install",
		"arguments": map[string]any{
			"scheme":           "DemoApp",
			"bundleId":         "app.demo.ios",
			"deploymentTarget": "26.0",
			"sessionId":        "sess_9",
		},
	})
	xcodeText := extractPromptText(t, xcodeResp)
	for _, needle := range []string{
		"IPHONEOS_DEPLOYMENT_TARGET=26.0",
		`-scheme "DemoApp"`,
		"DemoApp.app.tar.gz",
		"sess_9",
		"app.demo.ios",
	} {
		if !strings.Contains(xcodeText, needle) {
			t.Fatalf("ios_xcode_build_install missing %q in:\n%s", needle, xcodeText)
		}
	}

	// Error cases: missing required arg, whitespace required arg, unknown prompt, bad params.
	for _, tc := range []struct {
		name     string
		params   any
		wantCode int
		wantSub  string
	}{
		{
			name:     "missing required args",
			params:   map[string]any{"name": "qa_app", "arguments": map[string]any{"app": "com.example.app"}},
			wantCode: mcpInvalidParamsCode,
			wantSub:  "flow",
		},
		{
			name:     "blank required arg",
			params:   map[string]any{"name": "inspect_screen", "arguments": map[string]any{"sessionId": "   "}},
			wantCode: mcpInvalidParamsCode,
			wantSub:  "sessionId",
		},
		{
			name:     "no arguments object for prompt with required args",
			params:   map[string]any{"name": "qa_app"},
			wantCode: mcpInvalidParamsCode,
			wantSub:  "app, flow",
		},
		{
			name:     "unknown prompt",
			params:   map[string]any{"name": "does_not_exist"},
			wantCode: mcpInvalidParamsCode,
			wantSub:  "Unknown prompt",
		},
		{
			name:     "empty params",
			params:   nil,
			wantCode: mcpInvalidParamsCode,
			wantSub:  "Invalid params",
		},
		{
			name:     "non-string argument",
			params:   map[string]any{"name": "qa_app", "arguments": map[string]any{"app": 123, "flow": "ok"}},
			wantCode: mcpInvalidParamsCode,
			wantSub:  "must be a string",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := client.request("prompts/get", tc.params)
			errObj, ok := asObject(resp["error"])
			if !ok {
				t.Fatalf("expected error response, got %#v", resp)
			}
			if got := int(numberOr(errObj["code"], 0)); got != tc.wantCode {
				t.Fatalf("error code = %d, want %d (msg=%v)", got, tc.wantCode, errObj["message"])
			}
			if msg, _ := asString(errObj["message"]); !strings.Contains(msg, tc.wantSub) {
				t.Fatalf("error message = %q, want substring %q", msg, tc.wantSub)
			}
		})
	}

	if reqs := daemon.recorded(); len(reqs) != 0 {
		t.Fatalf("prompts/list and prompts/get must not call daemon, got %#v", reqs)
	}
}

func extractPromptText(t *testing.T, resp map[string]any) string {
	t.Helper()
	result, ok := asObject(resp["result"])
	if !ok {
		t.Fatalf("prompts/get result = %#v", resp)
	}
	if desc, _ := asString(result["description"]); desc == "" {
		t.Fatalf("prompts/get missing description: %#v", result)
	}
	messages, ok := asArray(result["messages"])
	if !ok || len(messages) != 1 {
		t.Fatalf("prompts/get messages = %#v", result["messages"])
	}
	msg, ok := asObject(messages[0])
	if !ok || msg["role"] != "user" {
		t.Fatalf("prompts/get message = %#v", messages[0])
	}
	content, ok := asObject(msg["content"])
	if !ok || content["type"] != "text" {
		t.Fatalf("prompts/get content = %#v", msg["content"])
	}
	text, _ := asString(content["text"])
	return text
}

func TestMCPResourcesListAndRead(t *testing.T) {
	client.CloseWSRPCClients()
	t.Cleanup(client.CloseWSRPCClients)

	secret := "super-secret-token-xyz"
	daemon := newMCPTestDaemon(t, func(req mcpTestRequest) mcpTestResponse {
		parsedURL, _ := url.Parse(req.Path)
		switch {
		case req.Method == http.MethodGet && parsedURL.Path == "/api/health":
			return mcpTestJSON(http.StatusOK, map[string]any{
				"host":           "mock",
				"status":         "online",
				"version":        "0.1.0",
				"apiVersion":     1,
				"activeSessions": 1,
				"maxSessions":    4,
				"capabilities":   map[string]any{"snapshot": true, "recordings": true},
			})
		default:
			return mcpTestDefaultHandler(req)
		}
	})
	env := map[string]string{
		"MOTE_HOSTS":      daemon.URL(),
		"MOTE_AUTH_TOKEN": secret,
		"PATH":            "/usr/bin:/bin",
	}
	client, _ := connectMCPClientV20251125(t, false, env)

	// resources/list must be static (no network calls).
	listResp := client.request("resources/list", nil)
	listResult, ok := asObject(listResp["result"])
	if !ok {
		t.Fatalf("resources/list result = %#v", listResp)
	}
	resources, ok := asArray(listResult["resources"])
	if !ok || len(resources) != 5 {
		t.Fatalf("resources/list returned %d resources: %#v", len(resources), listResult["resources"])
	}
	seenURIs := map[string]bool{}
	for _, raw := range resources {
		res, ok := asObject(raw)
		if !ok {
			t.Fatalf("resource entry not object: %#v", raw)
		}
		uri, _ := asString(res["uri"])
		name, _ := asString(res["name"])
		desc, _ := asString(res["description"])
		mime, _ := asString(res["mimeType"])
		if uri == "" || name == "" || desc == "" || mime == "" {
			t.Fatalf("resource missing fields: %#v", res)
		}
		seenURIs[uri] = true
	}
	for _, expected := range []string{"mote://guide", "mote://hosts", "mote://status", "mote://devices", "mote://sessions"} {
		if !seenURIs[expected] {
			t.Fatalf("missing resource %s", expected)
		}
	}
	if reqs := daemon.recorded(); len(reqs) != 0 {
		t.Fatalf("resources/list must not call daemon, got %#v", reqs)
	}

	// Static guide resource makes no network call.
	guideContent := readResourceContent(t, client, "mote://guide")
	if guideContent["mimeType"] != "text/markdown" {
		t.Fatalf("mote://guide mimeType = %#v", guideContent["mimeType"])
	}
	guideText, _ := asString(guideContent["text"])
	for _, needle := range []string{"session_lease", "session_snapshot", "session_stop", "Ask App Not to Track", "-32002"} {
		if !strings.Contains(guideText, needle) {
			t.Fatalf("mote://guide missing %q", needle)
		}
	}
	if reqs := daemon.recorded(); len(reqs) != 0 {
		t.Fatalf("mote://guide must not call daemon, got %#v", reqs)
	}

	// Live mote://hosts resource never leaks auth token.
	hostsContent := readResourceContent(t, client, "mote://hosts")
	if hostsContent["mimeType"] != "application/json" {
		t.Fatalf("mote://hosts mimeType = %#v", hostsContent["mimeType"])
	}
	hostsText, _ := asString(hostsContent["text"])
	if strings.Contains(hostsText, secret) {
		t.Fatalf("mote://hosts leaked auth token! text=%s", hostsText)
	}
	var hostsPayload map[string]any
	if err := json.Unmarshal([]byte(hostsText), &hostsPayload); err != nil {
		t.Fatalf("mote://hosts invalid JSON: %v", err)
	}
	hostsList, _ := asArray(hostsPayload["hosts"])
	if len(hostsList) != 1 {
		t.Fatalf("mote://hosts = %#v", hostsPayload)
	}
	hostEntry, _ := asObject(hostsList[0])
	if hostEntry["url"] != daemon.URL() || hostEntry["tokenConfigured"] != true ||
		hostEntry["status"] != "online" || hostEntry["version"] != "0.1.0" ||
		numberOr(hostEntry["apiVersion"], 0) != 1 {
		t.Fatalf("mote://hosts entry = %#v", hostEntry)
	}

	// Live mote://status resource.
	statusPayload := readResourceJSON(t, client, "mote://status")
	statusHosts, _ := asArray(statusPayload["hosts"])
	if len(statusHosts) != 1 {
		t.Fatalf("mote://status = %#v", statusPayload)
	}
	statusEntry, _ := asObject(statusHosts[0])
	if statusEntry["ok"] != true {
		t.Fatalf("mote://status entry = %#v", statusEntry)
	}
	statusSessions, _ := asArray(statusEntry["sessions"])
	if len(statusSessions) != 1 {
		t.Fatalf("mote://status should filter stopped sessions: %#v", statusEntry["sessions"])
	}

	// Live mote://devices resource.
	devicesPayload := readResourceJSON(t, client, "mote://devices")
	deviceHosts, _ := asArray(devicesPayload["hosts"])
	if len(deviceHosts) != 1 {
		t.Fatalf("mote://devices = %#v", devicesPayload)
	}
	deviceEntry, _ := asObject(deviceHosts[0])
	devicesList, _ := asArray(deviceEntry["devices"])
	if deviceEntry["ok"] != true || len(devicesList) != 1 {
		t.Fatalf("mote://devices entry = %#v", deviceEntry)
	}

	// Live mote://sessions resource filters stopped and attaches viewUrl.
	sessionsPayload := readResourceJSON(t, client, "mote://sessions")
	sessionHosts, _ := asArray(sessionsPayload["hosts"])
	if len(sessionHosts) != 1 {
		t.Fatalf("mote://sessions = %#v", sessionsPayload)
	}
	sessionHostEntry, _ := asObject(sessionHosts[0])
	activeSessions, _ := asArray(sessionHostEntry["sessions"])
	if sessionHostEntry["ok"] != true || len(activeSessions) != 1 {
		t.Fatalf("mote://sessions entry = %#v", sessionHostEntry)
	}
	activeSession, _ := asObject(activeSessions[0])
	wantViewURL := daemon.URL() + "/app/" + strings.TrimPrefix(daemon.URL(), "http://") + "/sessions/sess_live"
	if activeSession["id"] != "sess_live" || activeSession["viewUrl"] != wantViewURL {
		t.Fatalf("mote://sessions active = %#v, want viewUrl %q", activeSession, wantViewURL)
	}

	// Error cases: unknown URI (-32002), empty/missing params (-32602).
	unknownResp := client.request("resources/read", map[string]any{"uri": "mote://does-not-exist"})
	unknownErr, ok := asObject(unknownResp["error"])
	if !ok || int(numberOr(unknownErr["code"], 0)) != mcpResourceNotFoundCode {
		t.Fatalf("unknown URI error = %#v", unknownResp)
	}
	missingResp := client.request("resources/read", nil)
	missingErr, ok := asObject(missingResp["error"])
	if !ok || int(numberOr(missingErr["code"], 0)) != mcpInvalidParamsCode {
		t.Fatalf("missing URI params error = %#v", missingResp)
	}
	emptyURIResp := client.request("resources/read", map[string]any{"uri": "  "})
	emptyURIErr, ok := asObject(emptyURIResp["error"])
	if !ok || int(numberOr(emptyURIErr["code"], 0)) != mcpInvalidParamsCode {
		t.Fatalf("empty URI error = %#v", emptyURIResp)
	}
}

func TestMCPResourcesFailureAndPartialHostHandling(t *testing.T) {
	client.CloseWSRPCClients()
	t.Cleanup(client.CloseWSRPCClients)

	secret := "secret-value-never-leak"
	failing := newMCPTestDaemon(t, func(req mcpTestRequest) mcpTestResponse {
		return mcpTestJSON(http.StatusInternalServerError, map[string]any{
			"error": "upstream boom using " + secret,
		})
	})

	// All hosts failing: mote://devices, mote://sessions, mote://status return -32000 with redacted error.
	allFailEnv := map[string]string{
		"MOTE_HOSTS":      failing.URL(),
		"MOTE_AUTH_TOKEN": secret,
		"PATH":            "/usr/bin:/bin",
	}
	clientFail, _ := connectMCPClientV20251125(t, false, allFailEnv)
	for _, uri := range []string{"mote://status", "mote://devices", "mote://sessions"} {
		resp := clientFail.request("resources/read", map[string]any{"uri": uri})
		errObj, ok := asObject(resp["error"])
		if !ok || int(numberOr(errObj["code"], 0)) != mcpResourceReadErrCode {
			t.Fatalf("%s expected error code %d, got %#v", uri, mcpResourceReadErrCode, resp)
		}
		msg, _ := asString(errObj["message"])
		if strings.Contains(msg, secret) {
			t.Fatalf("%s leaked token in error message: %q", uri, msg)
		}
		if !strings.Contains(msg, "[REDACTED]") {
			t.Fatalf("%s expected redacted marker in error message: %q", uri, msg)
		}
	}

	// mote://hosts succeeds even when all hosts are unreachable, with status=unreachable and redacted error.
	hostsPayload := readResourceJSON(t, clientFail, "mote://hosts")
	hosts, _ := asArray(hostsPayload["hosts"])
	entry, _ := asObject(hosts[0])
	if entry["status"] != "unreachable" || entry["tokenConfigured"] != true {
		t.Fatalf("mote://hosts unreachable entry = %#v", entry)
	}
	if errMsg, _ := asString(entry["error"]); strings.Contains(errMsg, secret) || !strings.Contains(errMsg, "[REDACTED]") {
		t.Fatalf("mote://hosts error not redacted: %q", errMsg)
	}

	// Partial failure across two hosts: healthy host succeeds, failing host marked ok=false.
	healthy := newMCPTestDaemon(t, mcpTestDefaultHandler)
	mixedEnv := map[string]string{
		"MOTE_HOSTS":      strings.Join([]string{failing.URL(), healthy.URL()}, ","),
		"MOTE_AUTH_TOKEN": secret,
		"PATH":            "/usr/bin:/bin",
	}
	clientMixed, _ := connectMCPClientV20251125(t, false, mixedEnv)
	mixedSessions := readResourceJSON(t, clientMixed, "mote://sessions")
	mixedHosts, _ := asArray(mixedSessions["hosts"])
	if len(mixedHosts) != 2 {
		t.Fatalf("mixed mote://sessions = %#v", mixedSessions)
	}
	first, _ := asObject(mixedHosts[0])
	second, _ := asObject(mixedHosts[1])
	if first["ok"] != false || second["ok"] != true {
		t.Fatalf("mixed mote://sessions host states: first=%#v second=%#v", first, second)
	}
	if errMsg, _ := asString(first["error"]); strings.Contains(errMsg, secret) {
		t.Fatalf("mixed mote://sessions leaked secret: %q", errMsg)
	}
}

func readResourceContent(t *testing.T, client *mcpPipeClient, uri string) map[string]any {
	t.Helper()
	resp := client.request("resources/read", map[string]any{"uri": uri})
	result, ok := asObject(resp["result"])
	if !ok {
		t.Fatalf("resources/read %s result = %#v", uri, resp)
	}
	contents, ok := asArray(result["contents"])
	if !ok || len(contents) != 1 {
		t.Fatalf("resources/read %s contents = %#v", uri, result["contents"])
	}
	item, ok := asObject(contents[0])
	if !ok || item["uri"] != uri {
		t.Fatalf("resources/read %s item = %#v", uri, contents[0])
	}
	return item
}

func readResourceJSON(t *testing.T, client *mcpPipeClient, uri string) map[string]any {
	t.Helper()
	item := readResourceContent(t, client, uri)
	if item["mimeType"] != "application/json" {
		t.Fatalf("%s mimeType = %#v", uri, item["mimeType"])
	}
	text, _ := asString(item["text"])
	var decoded map[string]any
	if err := json.Unmarshal([]byte(text), &decoded); err != nil {
		t.Fatalf("%s invalid JSON: %v\n%s", uri, err, text)
	}
	return decoded
}
