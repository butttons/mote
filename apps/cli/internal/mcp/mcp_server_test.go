package mcp

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

var mcpTestPNGBytes, _ = base64.StdEncoding.DecodeString(
	"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=",
)

type mcpTestResponse struct {
	Status      int
	Body        any
	ContentType string
	Binary      []byte
}

type mcpTestRequest struct {
	Via    string
	Method string
	Path   string
	Body   any
	Auth   string
}

type mcpTestDaemon struct {
	server  *httptest.Server
	handler func(mcpTestRequest) mcpTestResponse

	mu             sync.Mutex
	requests       []mcpTestRequest
	wsConnections  int
	upgradeAttempt int
	conns          map[net.Conn]struct{}
}

func newMCPTestDaemon(t *testing.T, handler func(mcpTestRequest) mcpTestResponse) *mcpTestDaemon {
	t.Helper()
	daemon := &mcpTestDaemon{
		handler: handler,
		conns:   make(map[net.Conn]struct{}),
	}
	daemon.server = httptest.NewServer(http.HandlerFunc(daemon.handleHTTP))
	t.Cleanup(daemon.close)
	return daemon
}

func (d *mcpTestDaemon) URL() string { return d.server.URL }

func (d *mcpTestDaemon) close() {
	d.mu.Lock()
	conns := make([]net.Conn, 0, len(d.conns))
	for conn := range d.conns {
		conns = append(conns, conn)
	}
	d.conns = make(map[net.Conn]struct{})
	d.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
	d.server.Close()
}

func (d *mcpTestDaemon) record(request mcpTestRequest) {
	d.mu.Lock()
	d.requests = append(d.requests, request)
	d.mu.Unlock()
}

func (d *mcpTestDaemon) recorded() []mcpTestRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	copied := make([]mcpTestRequest, len(d.requests))
	copy(copied, d.requests)
	return copied
}

func (d *mcpTestDaemon) wsStats() (connections, upgrades int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.wsConnections, d.upgradeAttempt
}

func (d *mcpTestDaemon) clearRequests() {
	d.mu.Lock()
	d.requests = nil
	d.mu.Unlock()
}

func (d *mcpTestDaemon) handleHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		d.mu.Lock()
		d.upgradeAttempt++
		d.mu.Unlock()
		if r.URL.Path != "/api/ws/rpc" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "hijack unsupported", http.StatusInternalServerError)
			return
		}
		key := r.Header.Get("Sec-WebSocket-Key")
		conn, rw, err := hijacker.Hijack()
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(
			rw,
			"HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n",
			client.WSAcceptKey(key),
		)
		if err := rw.Flush(); err != nil {
			_ = conn.Close()
			return
		}
		d.mu.Lock()
		d.wsConnections++
		d.conns[conn] = struct{}{}
		d.mu.Unlock()
		go d.serveWSConn(conn, rw.Reader, r.Header.Get("Authorization"))
		return
	}

	bodyBytes, _ := io.ReadAll(r.Body)
	var body any
	if len(bytes.TrimSpace(bodyBytes)) > 0 {
		_ = json.Unmarshal(bodyBytes, &body)
	}
	request := mcpTestRequest{
		Via:    "http",
		Method: r.Method,
		Path:   r.URL.RequestURI(),
		Body:   body,
		Auth:   r.Header.Get("Authorization"),
	}
	d.record(request)
	writeMCPTestHTTPResponse(w, d.handler(request))
}

func writeMCPTestHTTPResponse(w http.ResponseWriter, response mcpTestResponse) {
	status := response.Status
	if status == 0 {
		status = http.StatusOK
	}
	if response.Binary != nil {
		contentType := response.ContentType
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = w.Write(response.Binary)
		return
	}
	if response.Body != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(response.Body)
		return
	}
	w.WriteHeader(status)
}

func (d *mcpTestDaemon) serveWSConn(conn net.Conn, reader *bufio.Reader, auth string) {
	defer func() {
		_ = conn.Close()
		d.mu.Lock()
		delete(d.conns, conn)
		d.mu.Unlock()
	}()
	for {
		fin, opcode, payload, err := client.ReadWSFrame(reader)
		if err != nil {
			return
		}
		switch opcode {
		case client.WSOpcodePing:
			_ = client.WriteWSFrame(conn, client.WSOpcodePong, payload, false)
		case client.WSOpcodeClose:
			_ = client.WriteWSFrame(conn, client.WSOpcodeClose, nil, false)
			return
		case client.WSOpcodeText:
			if !fin {
				continue
			}
			var message struct {
				ID     string          `json:"id"`
				Method string          `json:"method"`
				Path   string          `json:"path"`
				Body   json.RawMessage `json:"body"`
			}
			if err := json.Unmarshal(payload, &message); err != nil {
				continue
			}
			var body any
			if trimmed := bytes.TrimSpace(message.Body); len(trimmed) > 0 && string(trimmed) != "null" {
				_ = json.Unmarshal(trimmed, &body)
			}
			request := mcpTestRequest{
				Via:    "ws",
				Method: strings.ToUpper(message.Method),
				Path:   message.Path,
				Body:   body,
				Auth:   auth,
			}
			d.record(request)
			response := d.handler(request)
			status := response.Status
			if status == 0 {
				status = http.StatusOK
			}
			reply := map[string]any{
				"id":          message.ID,
				"status":      status,
				"body":        response.Body,
				"contentType": "application/json; charset=utf-8",
				"elapsedMs":   1,
			}
			if response.Binary != nil {
				reply["body"] = base64.StdEncoding.EncodeToString(response.Binary)
				reply["contentType"] = response.ContentType
				reply["encoding"] = "base64"
			}
			encoded, err := json.Marshal(reply)
			if err != nil {
				continue
			}
			if err := client.WriteWSFrame(conn, client.WSOpcodeText, encoded, false); err != nil {
				return
			}
		}
	}
}

func mcpTestJSON(status int, body any) mcpTestResponse {
	return mcpTestResponse{Status: status, Body: body}
}

func mcpTestSessionNotFound(sessionID string) mcpTestResponse {
	return mcpTestJSON(http.StatusNotFound, map[string]any{
		"error": fmt.Sprintf("Session %s not found.", sessionID),
		"code":  "SESSION_NOT_FOUND",
	})
}

func mcpTestDefaultHandler(request mcpTestRequest) mcpTestResponse {
	parsedURL, _ := url.Parse(request.Path)
	path := parsedURL.Path
	body, _ := request.Body.(map[string]any)

	switch {
	case request.Method == http.MethodGet && path == "/api/health":
		return mcpTestJSON(http.StatusOK, map[string]any{
			"host":           "mock",
			"status":         "online",
			"version":        "0.1.0",
			"activeSessions": 0,
			"maxSessions":    4,
		})
	case request.Method == http.MethodGet && path == "/api/devices":
		return mcpTestJSON(http.StatusOK, []any{
			map[string]any{
				"id":         "iphone-17-pro",
				"platform":   "ios",
				"name":       "iPhone 17 Pro",
				"runtime":    "iOS 26.4",
				"resolution": "1206×2622",
				"warm":       2,
				"booting":    0,
				"bootEtaSec": nil,
			},
		})
	case request.Method == http.MethodGet && path == "/api/sessions":
		return mcpTestJSON(http.StatusOK, []any{
			map[string]any{"id": "sess_live", "status": "running", "platform": "ios"},
			map[string]any{"id": "sess_done", "status": "stopped", "platform": "ios"},
		})
	case request.Method == http.MethodPost && path == "/api/sessions":
		return mcpTestJSON(http.StatusCreated, map[string]any{
			"id":       "sess_leased",
			"name":     body["name"],
			"platform": body["platform"],
			"status":   "booting",
			"device": map[string]any{
				"templateId": "iphone-17-pro",
				"name":       "iPhone 17 Pro",
				"runtime":    "iOS 26.4",
				"udid":       "UDID-1",
			},
			"foregroundApp":     "com.example.app",
			"installedUserApps": []string{"com.example.app"},
		})
	case request.Method == http.MethodPost && path == "/api/sessions/sess_1/stop":
		return mcpTestJSON(http.StatusOK, map[string]any{
			"id":       "sess_1",
			"status":   "stopped",
			"platform": "ios",
		})
	case request.Method == http.MethodPost && path == "/api/sessions/sess_1/screenshot":
		return mcpTestJSON(http.StatusOK, map[string]any{
			"id":        "shot_1",
			"sessionId": "sess_1",
			"name":      "shot-art.png",
			"at":        1_700_000_000_000,
			"width":     1179,
			"height":    2556,
			"url":       "/api/artifacts/shot-art.png",
		})
	case request.Method == http.MethodGet && path == "/api/artifacts/shot-art.png":
		return mcpTestResponse{
			Status:      http.StatusOK,
			ContentType: "image/png",
			Binary:      mcpTestPNGBytes,
		}
	case request.Method == http.MethodPost && path == "/api/sessions/sess_1/input":
		return mcpTestJSON(http.StatusOK, map[string]any{
			"ok":        true,
			"sessionId": "sess_1",
			"event":     map[string]any{"id": "evt_input"},
			"diff": map[string]any{
				"added":   []any{},
				"removed": []any{},
				"changed": []any{},
			},
			"elements": []any{},
		})
	case request.Method == http.MethodGet && path == "/api/sessions/sess_1/snapshot":
		return mcpTestJSON(http.StatusOK, map[string]any{
			"ok":        true,
			"elapsedMs": 14.2,
			"elements": []any{
				map[string]any{
					"ref": "@e1", "role": "AXApplication", "label": "Settings", "value": "",
					"frame": map[string]any{"x": 0, "y": 0, "w": 402, "h": 874}, "enabled": true,
				},
				map[string]any{
					"ref": "@e2", "role": "AXButton", "label": "Wi-Fi", "value": "On",
					"frame": map[string]any{"x": 20, "y": 120, "w": 360, "h": 44}, "enabled": true,
				},
			},
		})
	case request.Method == http.MethodPost && path == "/api/sessions/sess_1/open":
		return mcpTestJSON(http.StatusOK, map[string]any{
			"ok":        true,
			"sessionId": "sess_1",
			"app":       body["app"],
		})
	case request.Method == http.MethodPost && path == "/api/sessions/sess_1/wait":
		return mcpTestJSON(http.StatusOK, map[string]any{
			"ok":        true,
			"matched":   true,
			"elapsedMs": 120,
			"elements":  []any{},
			"element": map[string]any{
				"ref": "@e2", "role": "AXButton", "label": "Done", "value": "",
				"frame": map[string]any{"x": 10, "y": 10, "w": 100, "h": 40}, "enabled": true,
			},
		})
	case request.Method == http.MethodPost && path == "/api/sessions/sess_1/find":
		response := map[string]any{
			"ok":        true,
			"exists":    true,
			"count":     1,
			"elapsedMs": 15,
		}
		if existsOnly, _ := body["existsOnly"].(bool); !existsOnly {
			response["elements"] = []any{
				map[string]any{
					"ref": "@e2", "role": "AXButton", "label": "Wi-Fi", "value": "On",
					"frame": map[string]any{"x": 20, "y": 120, "w": 360, "h": 44}, "enabled": true,
				},
			}
		}
		return mcpTestJSON(http.StatusOK, response)
	case request.Method == http.MethodGet && path == "/api/sessions/sess_1/diff":
		return mcpTestJSON(http.StatusOK, map[string]any{
			"ok":          true,
			"hadPrevious": true,
			"elapsedMs":   9,
			"diff": map[string]any{
				"added": []any{
					map[string]any{
						"ref": "@e3", "role": "AXStaticText", "label": "Connected", "value": "",
						"frame": map[string]any{"x": 20, "y": 300, "w": 150, "h": 24}, "enabled": true,
					},
				},
				"removed": []any{},
				"changed": []any{},
			},
			"elements": []any{},
		})
	case request.Method == http.MethodGet && path == "/api/sessions/sess_1/logs":
		return mcpTestJSON(http.StatusOK, map[string]any{
			"lines":     []string{"booted", "ready"},
			"updatedAt": 1_700_000_000_000,
		})
	case request.Method == http.MethodGet && path == "/api/sessions/sess_1/activity":
		entries := []any{
			map[string]any{
				"id": "evt_human", "sessionId": "sess_1", "at": 1_700_000_000_000,
				"kind": "tap", "command": "tap", "detail": "tap 540, 1968",
				"status": "ok", "durationMs": nil, "actor": "human",
				"geometry": map[string]any{"kind": "tap", "x": 0.5, "y": 0.82},
			},
			map[string]any{
				"id": "evt_agent", "sessionId": "sess_1", "at": 1_700_000_001_000,
				"kind": "tap", "command": "tap", "ref": "@e4",
				"detail": "tap @e4 (402, 437)", "status": "ok", "durationMs": 12,
				"actor": "agent",
				"geometry": map[string]any{
					"kind": "tap", "ref": "@e4", "label": "Continue", "x": 0.5, "y": 0.25,
				},
			},
		}
		if actor := parsedURL.Query().Get("actor"); actor != "" {
			filtered := []any{}
			for _, item := range entries {
				if object, ok := item.(map[string]any); ok && object["actor"] == actor {
					filtered = append(filtered, item)
				}
			}
			entries = filtered
		}
		return mcpTestJSON(http.StatusOK, map[string]any{
			"sessionId": "sess_1",
			"activity":  entries,
		})
	case request.Method == http.MethodPost && path == "/api/sessions/sess_1/batch":
		return mcpTestJSON(http.StatusOK, map[string]any{
			"ok":        true,
			"elapsedMs": 42,
			"results": []any{
				map[string]any{"index": 0, "type": "tap", "ok": true, "elapsedMs": 6},
				map[string]any{"index": 1, "type": "wait", "ok": true, "elapsedMs": 24, "matched": true, "elements": []any{}},
			},
		})
	case strings.Contains(path, "/api/sessions/sess_missing/"):
		return mcpTestSessionNotFound("sess_missing")
	default:
		return mcpTestJSON(http.StatusNotFound, map[string]any{"error": "not found"})
	}
}

type mcpTestContent struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
}

type mcpTestToolResult struct {
	Content []mcpTestContent `json:"content"`
	IsError bool             `json:"isError"`
}

type mcpPipeClient struct {
	t           *testing.T
	stdinWriter *io.PipeWriter
	stdoutRead  *bufio.Reader
	stdoutReadP *io.PipeReader
	stderr      *bytes.Buffer
	done        chan int
	nextID      int
	closeOnce   sync.Once
}

func mcpTestGetenv(home string, values map[string]string) func(string) string {
	env := map[string]string{"HOME": home}
	for key, value := range values {
		env[key] = value
	}
	return func(key string) string { return env[key] }
}

func startMCPPipeClient(t *testing.T, noWS bool, env map[string]string) *mcpPipeClient {
	t.Helper()
	stdinReader, stdinWriter := io.Pipe()
	stdoutReader, stdoutWriter := io.Pipe()
	stderr := &bytes.Buffer{}
	done := make(chan int, 1)
	getenv := mcpTestGetenv(t.TempDir(), env)
	go func() {
		code := Run(noWS, getenv, stdinReader, stdoutWriter, stderr)
		_ = stdoutWriter.Close()
		done <- code
	}()
	client := &mcpPipeClient{
		t:           t,
		stdinWriter: stdinWriter,
		stdoutRead:  bufio.NewReader(stdoutReader),
		stdoutReadP: stdoutReader,
		stderr:      stderr,
		done:        done,
	}
	t.Cleanup(client.Close)
	return client
}

func (c *mcpPipeClient) Close() {
	c.closeOnce.Do(func() {
		_ = c.stdinWriter.Close()
		select {
		case code := <-c.done:
			if code != 0 {
				c.t.Errorf("mcp exited with code %d, stderr=%s", code, c.stderr.String())
			}
		case <-time.After(5 * time.Second):
			c.t.Errorf("timed out waiting for mcp to exit, stderr=%s", c.stderr.String())
		}
		_ = c.stdoutReadP.Close()
	})
}

func (c *mcpPipeClient) writeLine(payload map[string]any) {
	c.t.Helper()
	encoded, err := json.Marshal(payload)
	if err != nil {
		c.t.Fatalf("marshal request: %v", err)
	}
	encoded = append(encoded, '\n')
	if _, err := c.stdinWriter.Write(encoded); err != nil {
		c.t.Fatalf("write request: %v", err)
	}
}

func (c *mcpPipeClient) readLine() []byte {
	c.t.Helper()
	type readResult struct {
		line []byte
		err  error
	}
	ch := make(chan readResult, 1)
	go func() {
		line, err := c.stdoutRead.ReadBytes('\n')
		ch <- readResult{line: line, err: err}
	}()
	select {
	case result := <-ch:
		if result.err != nil {
			c.t.Fatalf("read stdout: %v (stderr=%s)", result.err, c.stderr.String())
		}
		return result.line
	case <-time.After(5 * time.Second):
		c.t.Fatalf("timed out waiting for MCP response (stderr=%s)", c.stderr.String())
		return nil
	}
}

func (c *mcpPipeClient) notify(method string, params any) {
	c.t.Helper()
	payload := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		payload["params"] = params
	}
	c.writeLine(payload)
}

func (c *mcpPipeClient) request(method string, params any) map[string]any {
	c.t.Helper()
	c.nextID++
	id := c.nextID
	payload := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		payload["params"] = params
	}
	c.writeLine(payload)
	line := c.readLine()
	var response map[string]any
	if err := json.Unmarshal(line, &response); err != nil {
		c.t.Fatalf("invalid JSON-RPC response %q: %v", string(line), err)
	}
	if response["jsonrpc"] != "2.0" {
		c.t.Fatalf("response jsonrpc = %v", response["jsonrpc"])
	}
	if gotID, ok := asNumber(response["id"]); !ok || int(gotID) != id {
		c.t.Fatalf("response id = %v, want %d", response["id"], id)
	}
	return response
}

func connectMCPPipeClient(t *testing.T, noWS bool, env map[string]string) *mcpPipeClient {
	t.Helper()
	client := startMCPPipeClient(t, noWS, env)
	response := client.request("initialize", map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "mcp-test", "version": "0.1.0"},
	})
	result, ok := asObject(response["result"])
	if !ok {
		t.Fatalf("initialize result = %#v", response)
	}
	if result["protocolVersion"] != "2024-11-05" {
		t.Fatalf("protocolVersion = %v", result["protocolVersion"])
	}
	serverInfo, _ := asObject(result["serverInfo"])
	if serverInfo["name"] != "mote" || serverInfo["version"] != mcpServerVersion {
		t.Fatalf("serverInfo = %#v", serverInfo)
	}
	capabilities, _ := asObject(result["capabilities"])
	toolsCapability, _ := asObject(capabilities["tools"])
	if toolsCapability["listChanged"] != true {
		t.Fatalf("capabilities = %#v", capabilities)
	}
	client.notify("notifications/initialized", nil)
	return client
}

func (c *mcpPipeClient) callTool(name string, args map[string]any) mcpTestToolResult {
	c.t.Helper()
	response := c.request("tools/call", map[string]any{"name": name, "arguments": args})
	return decodeMCPToolResult(c.t, response["result"])
}

func decodeMCPToolResult(t *testing.T, raw any) mcpTestToolResult {
	t.Helper()
	data, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("marshal tool result: %v", err)
	}
	var result mcpTestToolResult
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatalf("decode tool result: %v", err)
	}
	return result
}

func toolText(t *testing.T, result mcpTestToolResult) string {
	t.Helper()
	if result.IsError {
		if len(result.Content) > 0 {
			t.Fatalf("tool returned error: %s", result.Content[0].Text)
		}
		t.Fatal("tool returned error with no content")
	}
	if len(result.Content) == 0 || result.Content[0].Type != "text" {
		t.Fatalf("tool result content = %#v", result.Content)
	}
	return result.Content[0].Text
}

func toolJSON(t *testing.T, result mcpTestToolResult) map[string]any {
	t.Helper()
	text := toolText(t, result)
	var decoded map[string]any
	if err := json.Unmarshal([]byte(text), &decoded); err != nil {
		t.Fatalf("tool text is not JSON: %v\n%s", err, text)
	}
	return decoded
}

func mcpTestEnv(hosts ...string) map[string]string {
	return map[string]string{
		"MOTE_HOSTS":      strings.Join(hosts, ","),
		"MOTE_AUTH_TOKEN": "test-token",
		"PATH":            "/usr/bin:/bin",
	}
}

func TestMCPInitializeToolsListAndValidation(t *testing.T) {
	daemon := newMCPTestDaemon(t, mcpTestDefaultHandler)
	client := connectMCPPipeClient(t, false, mcpTestEnv(daemon.URL()))

	ping := client.request("ping", nil)
	if result, ok := asObject(ping["result"]); !ok || len(result) != 0 {
		t.Fatalf("ping result = %#v", ping["result"])
	}

	listed := client.request("tools/list", nil)
	listResult, ok := asObject(listed["result"])
	if !ok {
		t.Fatalf("tools/list result = %#v", listed)
	}
	tools, ok := asArray(listResult["tools"])
	if !ok || len(tools) != len(mcpToolDefinitions()) || len(tools) < 24 {
		t.Fatalf("tools/list returned %d tools", len(tools))
	}
	expectedNames := []string{
		"session_status", "session_lease", "session_stop", "session_screenshot", "session_input",
		"session_snapshot", "session_open", "session_tap", "session_fill", "session_scroll",
		"session_longpress", "session_wait", "session_find", "session_diff", "session_swipe",
		"session_type", "session_button", "session_logs", "session_activity", "session_batch",
		"session_device", "session_rotate", "session_shake", "session_status_bar",
	}
	for _, rawTool := range tools {
		tool, ok := asObject(rawTool)
		if !ok {
			t.Fatalf("tools/list entry = %#v", rawTool)
		}
		name, _ := asString(tool["name"])
		if !strings.HasPrefix(name, "session_") && !strings.HasPrefix(name, "host_") {
			t.Fatalf("tools/list exposed non-normalized tool name %q (must start with session_ or host_)", name)
		}
	}
	for index, expected := range expectedNames {
		tool, ok := asObject(tools[index])
		if !ok || tool["name"] != expected {
			t.Fatalf("tools[%d] = %#v, want %s", index, tools[index], expected)
		}
		if title, _ := asString(tool["title"]); title == "" {
			t.Fatalf("%s missing title", expected)
		}
		if description, _ := asString(tool["description"]); description == "" {
			t.Fatalf("%s missing description", expected)
		}
		schema, ok := asObject(tool["inputSchema"])
		if !ok || schema["type"] != "object" {
			t.Fatalf("%s inputSchema = %#v", expected, tool["inputSchema"])
		}
		execution, ok := asObject(tool["execution"])
		if !ok || execution["taskSupport"] != "forbidden" {
			t.Fatalf("%s execution = %#v", expected, tool["execution"])
		}
	}

	unknownMethod := client.request("does/not/exist", nil)
	errorPayload, ok := asObject(unknownMethod["error"])
	if !ok || int(numberOr(errorPayload["code"], 0)) != mcpMethodNotFoundCode {
		t.Fatalf("unknown method error = %#v", unknownMethod)
	}

	invalidInput := client.callTool("session_input", map[string]any{
		"sessionId": "sess_1",
		"input":     map[string]any{"_tag": "tap", "x": 0.5},
	})
	if !invalidInput.IsError || len(invalidInput.Content) == 0 ||
		!strings.Contains(invalidInput.Content[0].Text, "Input validation error") ||
		!strings.Contains(invalidInput.Content[0].Text, "session_input") {
		t.Fatalf("invalid session_input result = %#v", invalidInput)
	}

	unknownTool := client.callTool("not_a_tool", map[string]any{})
	if !unknownTool.IsError || len(unknownTool.Content) == 0 ||
		!strings.Contains(unknownTool.Content[0].Text, "Tool not_a_tool not found") {
		t.Fatalf("unknown tool result = %#v", unknownTool)
	}

	for _, invalid := range []struct {
		name string
		args map[string]any
	}{
		{"session_tap", map[string]any{"sessionId": "sess_1"}},
		{"session_find", map[string]any{"sessionId": "sess_1"}},
		{"session_batch", map[string]any{"sessionId": "sess_1", "actions": []any{}}},
		{"session_button", map[string]any{"sessionId": "sess_1", "button": "invalid_button"}},
		{"session_logs", map[string]any{"sessionId": "sess_1", "lines": 0}},
	} {
		result := client.callTool(invalid.name, invalid.args)
		if !result.IsError {
			t.Fatalf("%s should have validation error, got %#v", invalid.name, result)
		}
	}

	if requests := daemon.recorded(); len(requests) != 0 {
		t.Fatalf("protocol/validation tests made daemon requests: %#v", requests)
	}
}

func TestMCPAllToolsOverWebSocket(t *testing.T) {
	client.CloseWSRPCClients()
	t.Cleanup(client.CloseWSRPCClients)
	daemon := newMCPTestDaemon(t, mcpTestDefaultHandler)
	client := connectMCPPipeClient(t, false, mcpTestEnv(daemon.URL()))

	// session_status
	status := toolJSON(t, client.callTool("session_status", map[string]any{}))
	hosts, ok := asArray(status["hosts"])
	if !ok || len(hosts) != 1 {
		t.Fatalf("session_status hosts = %#v", status)
	}
	host, _ := asObject(hosts[0])
	if host["url"] != daemon.URL() || host["ok"] != true {
		t.Fatalf("session_status host = %#v", host)
	}
	sessions, _ := asArray(host["sessions"])
	if len(sessions) != 1 {
		t.Fatalf("session_status should filter stopped sessions, got %#v", host["sessions"])
	}
	devices, _ := asArray(host["devices"])
	if len(devices) != 1 {
		t.Fatalf("session_status devices = %#v", host["devices"])
	}

	// session_lease
	lease := toolJSON(t, client.callTool("session_lease", map[string]any{
		"platform":           "ios",
		"device":             "iphone-17-pro",
		"name":               "pr-123",
		"idleTimeoutMinutes": 30,
		"record":             true,
		"agent":              "claude-code",
		"gitCommit":          "abc123",
		"gitBranch":          "feat/mcp-go",
		"url":                "myapp://home",
	}))
	if lease["hostUrl"] != daemon.URL() || lease["sessionId"] != "sess_leased" ||
		lease["viewUrl"] != daemon.URL()+"/app/"+strings.TrimPrefix(daemon.URL(), "http://")+"/sessions/sess_leased" {
		t.Fatalf("session_lease = %#v", lease)
	}
	leaseDevice, _ := asObject(lease["device"])
	if leaseDevice["templateId"] != "iphone-17-pro" {
		t.Fatalf("session_lease device = %#v", lease["device"])
	}
	leaseRequests := daemon.recorded()
	var leaseBody map[string]any
	for _, request := range leaseRequests {
		if request.Method == http.MethodPost && request.Path == "/api/sessions" {
			leaseBody, _ = asObject(request.Body)
		}
	}
	if leaseBody == nil ||
		leaseBody["platform"] != "ios" ||
		leaseBody["templateId"] != "iphone-17-pro" ||
		leaseBody["name"] != "pr-123" ||
		numberOr(leaseBody["idleTimeoutSec"], 0) != 1800 ||
		leaseBody["record"] != true ||
		leaseBody["agent"] != "claude-code" ||
		leaseBody["gitCommit"] != "abc123" ||
		leaseBody["gitBranch"] != "feat/mcp-go" ||
		leaseBody["url"] != "myapp://home" {
		t.Fatalf("session_lease request body = %#v", leaseBody)
	}

	// session_stop
	stop := toolJSON(t, client.callTool("session_stop", map[string]any{
		"sessionId": "sess_1",
		"hostUrl":   daemon.URL(),
	}))
	stoppedSession, _ := asObject(stop["session"])
	if stop["hostUrl"] != daemon.URL() || stop["sessionId"] != "sess_1" || stoppedSession["status"] != "stopped" {
		t.Fatalf("session_stop = %#v", stop)
	}

	// session_screenshot
	screenshot := client.callTool("session_screenshot", map[string]any{"sessionId": "sess_1"})
	if screenshot.IsError || len(screenshot.Content) != 2 {
		t.Fatalf("session_screenshot = %#v", screenshot)
	}
	if screenshot.Content[0].Type != "image" ||
		screenshot.Content[0].MimeType != "image/png" ||
		screenshot.Content[0].Data != base64.StdEncoding.EncodeToString(mcpTestPNGBytes) {
		t.Fatalf("session_screenshot image content = %#v", screenshot.Content[0])
	}
	if screenshot.Content[1].Type != "text" {
		t.Fatalf("session_screenshot metadata content = %#v", screenshot.Content[1])
	}
	var metadata map[string]any
	if err := json.Unmarshal([]byte(screenshot.Content[1].Text), &metadata); err != nil {
		t.Fatalf("screenshot metadata JSON: %v\n%s", err, screenshot.Content[1].Text)
	}
	if metadata["url"] != daemon.URL()+"/api/artifacts/shot-art.png" ||
		numberOr(metadata["width"], 0) != 1179 ||
		numberOr(metadata["height"], 0) != 2556 {
		t.Fatalf("screenshot metadata = %#v", metadata)
	}

	// session_input
	inputResult := toolJSON(t, client.callTool("session_input", map[string]any{
		"sessionId": "sess_1",
		"input":     map[string]any{"_tag": "tap", "x": 0.5, "y": 0.25},
	}))
	event, _ := asObject(inputResult["event"])
	if inputResult["hostUrl"] != daemon.URL() || inputResult["ok"] != true || event["id"] != "evt_input" {
		t.Fatalf("session_input = %#v", inputResult)
	}

	// session_snapshot
	snapshot := toolJSON(t, client.callTool("session_snapshot", map[string]any{"sessionId": "sess_1"}))
	if snapshot["hostUrl"] != daemon.URL() || snapshot["ok"] != true ||
		numberOr(snapshot["elapsedMs"], 0) != 14.2 {
		t.Fatalf("session_snapshot = %#v", snapshot)
	}
	elements, _ := asArray(snapshot["elements"])
	if len(elements) != 2 {
		t.Fatalf("session_snapshot elements = %#v", snapshot["elements"])
	}

	// session_open
	opened := toolJSON(t, client.callTool("session_open", map[string]any{
		"sessionId": "sess_1",
		"app":       "com.apple.Preferences",
	}))
	if opened["hostUrl"] != daemon.URL() || opened["ok"] != true || opened["app"] != "com.apple.Preferences" {
		t.Fatalf("session_open = %#v", opened)
	}

	// session_tap (selector + settle, and ref)
	tap := toolJSON(t, client.callTool("session_tap", map[string]any{
		"sessionId": "sess_1",
		"selector":  "label=Wi-Fi",
		"settle":    true,
	}))
	if tap["hostUrl"] != daemon.URL() || tap["ok"] != true {
		t.Fatalf("session_tap = %#v", tap)
	}
	tapRef := toolJSON(t, client.callTool("session_tap", map[string]any{
		"sessionId": "sess_1",
		"ref":       "@e3",
	}))
	if tapRef["hostUrl"] != daemon.URL() {
		t.Fatalf("session_tap ref = %#v", tapRef)
	}

	// session_fill
	fill := toolJSON(t, client.callTool("session_fill", map[string]any{
		"sessionId": "sess_1",
		"selector":  "id=email",
		"text":      "alice@example.com",
		"settle":    true,
	}))
	if fill["hostUrl"] != daemon.URL() || fill["ok"] != true {
		t.Fatalf("session_fill = %#v", fill)
	}

	// session_scroll
	scroll := toolJSON(t, client.callTool("session_scroll", map[string]any{
		"sessionId": "sess_1",
		"direction": "down",
		"amount":    0.7,
		"settle":    true,
	}))
	if scroll["hostUrl"] != daemon.URL() || scroll["ok"] != true {
		t.Fatalf("session_scroll = %#v", scroll)
	}

	// session_longpress
	longpress := toolJSON(t, client.callTool("session_longpress", map[string]any{
		"sessionId":  "sess_1",
		"selector":   "label=Message",
		"durationMs": 900,
		"settle":     true,
	}))
	if longpress["hostUrl"] != daemon.URL() || longpress["ok"] != true {
		t.Fatalf("session_longpress = %#v", longpress)
	}

	// session_swipe
	swipe := toolJSON(t, client.callTool("session_swipe", map[string]any{
		"sessionId":  "sess_1",
		"x1":         0.1,
		"y1":         0.2,
		"x2":         0.8,
		"y2":         0.9,
		"durationMs": 250,
		"settle":     true,
	}))
	if swipe["hostUrl"] != daemon.URL() || swipe["ok"] != true {
		t.Fatalf("session_swipe = %#v", swipe)
	}

	// session_type
	typed := toolJSON(t, client.callTool("session_type", map[string]any{
		"sessionId": "sess_1",
		"text":      "hello world",
	}))
	if typed["hostUrl"] != daemon.URL() || typed["ok"] != true {
		t.Fatalf("session_type = %#v", typed)
	}

	// session_button
	button := toolJSON(t, client.callTool("session_button", map[string]any{
		"sessionId": "sess_1",
		"button":    "app_switcher",
		"settle":    true,
	}))
	if button["hostUrl"] != daemon.URL() || button["ok"] != true {
		t.Fatalf("session_button = %#v", button)
	}

	// session_wait
	wait := toolJSON(t, client.callTool("session_wait", map[string]any{
		"sessionId": "sess_1",
		"text":      "Done",
		"timeoutMs": 3000,
	}))
	waitElement, _ := asObject(wait["element"])
	if wait["hostUrl"] != daemon.URL() || wait["ok"] != true || wait["matched"] != true ||
		numberOr(wait["elapsedMs"], 0) != 120 || waitElement["ref"] != "@e2" {
		t.Fatalf("session_wait = %#v", wait)
	}

	// session_find
	find := toolJSON(t, client.callTool("session_find", map[string]any{
		"sessionId": "sess_1",
		"selector":  "label=Wi-Fi",
	}))
	if find["hostUrl"] != daemon.URL() || find["exists"] != true ||
		numberOr(find["count"], 0) != 1 || numberOr(find["elapsedMs"], 0) != 15 {
		t.Fatalf("session_find = %#v", find)
	}
	if elements, ok := asArray(find["elements"]); !ok || len(elements) != 1 {
		t.Fatalf("session_find elements = %#v", find["elements"])
	}
	findExists := toolJSON(t, client.callTool("session_find", map[string]any{
		"sessionId":  "sess_1",
		"text":       "Wi-Fi",
		"existsOnly": true,
	}))
	if _, hasElements := findExists["elements"]; hasElements {
		t.Fatalf("session_find existsOnly should omit elements: %#v", findExists)
	}

	// session_diff
	diff := toolJSON(t, client.callTool("session_diff", map[string]any{"sessionId": "sess_1"}))
	if diff["hostUrl"] != daemon.URL() || diff["ok"] != true || diff["hadPrevious"] != true {
		t.Fatalf("session_diff = %#v", diff)
	}
	diffPayload, _ := asObject(diff["diff"])
	if added, ok := asArray(diffPayload["added"]); !ok || len(added) != 1 {
		t.Fatalf("session_diff diff = %#v", diff["diff"])
	}

	// session_logs
	logs := toolJSON(t, client.callTool("session_logs", map[string]any{
		"sessionId": "sess_1",
		"lines":     50,
	}))
	lines, _ := asArray(logs["lines"])
	if logs["hostUrl"] != daemon.URL() || len(lines) != 2 ||
		numberOr(logs["updatedAt"], 0) != 1_700_000_000_000 {
		t.Fatalf("session_logs = %#v", logs)
	}

	// session_activity
	activity := toolJSON(t, client.callTool("session_activity", map[string]any{
		"sessionId": "sess_1",
		"limit":     2,
		"actor":     "human",
	}))
	activityEntries, _ := asArray(activity["activity"])
	if activity["hostUrl"] != daemon.URL() || activity["sessionId"] != "sess_1" || len(activityEntries) != 1 {
		t.Fatalf("session_activity = %#v", activity)
	}

	// session_batch
	batch := toolJSON(t, client.callTool("session_batch", map[string]any{
		"sessionId":   "sess_1",
		"stopOnError": false,
		"actions": []any{
			map[string]any{"type": "tap", "ref": "@e1"},
			map[string]any{"type": "wait", "text": "Email", "timeoutMs": 4000},
			map[string]any{"type": "snapshot"},
		},
	}))
	batchResults, _ := asArray(batch["results"])
	if batch["hostUrl"] != daemon.URL() || batch["ok"] != true ||
		numberOr(batch["elapsedMs"], 0) != 42 || len(batchResults) != 2 {
		t.Fatalf("session_batch = %#v", batch)
	}

	// Verify daemon-side payloads and transport behavior.
	requests := daemon.recorded()
	if len(requests) == 0 {
		t.Fatal("no daemon requests recorded")
	}
	for _, request := range requests {
		if request.Auth != "Bearer test-token" {
			t.Fatalf("request %s %s auth = %q", request.Method, request.Path, request.Auth)
		}
		if request.Via != "ws" {
			t.Fatalf("request %s %s used %s instead of ws", request.Method, request.Path, request.Via)
		}
	}
	wsConnections, upgrades := daemon.wsStats()
	if wsConnections != 1 || upgrades != 1 {
		t.Fatalf("expected one persistent WS connection, got connections=%d upgrades=%d", wsConnections, upgrades)
	}

	findInputBodies := func(path string) []map[string]any {
		bodies := []map[string]any{}
		for _, request := range requests {
			if request.Path == path && request.Method == http.MethodPost {
				if body, ok := asObject(request.Body); ok {
					bodies = append(bodies, body)
				}
			}
		}
		return bodies
	}

	inputBodies := findInputBodies("/api/sessions/sess_1/input")
	if len(inputBodies) != 9 {
		t.Fatalf("expected 9 input requests, got %d: %#v", len(inputBodies), inputBodies)
	}
	expectedInputBodies := []map[string]any{
		{"_tag": "tap", "x": 0.5, "y": 0.25},
		{"type": "tap", "selector": "label=Wi-Fi", "settle": true},
		{"type": "tap", "ref": "@e3"},
		{"type": "fill", "selector": "id=email", "text": "alice@example.com", "settle": true},
		{"type": "scroll", "direction": "down", "amount": 0.7, "settle": true},
		{"type": "longpress", "selector": "label=Message", "durationMs": 900, "settle": true},
		{"_tag": "swipe", "x1": 0.1, "y1": 0.2, "x2": 0.8, "y2": 0.9, "durationMs": 250, "settle": true},
		{"_tag": "text", "text": "hello world"},
		{"_tag": "button", "button": "app_switcher", "settle": true},
	}
	for index, expected := range expectedInputBodies {
		if mcpPrettyJSON(inputBodies[index]) != mcpPrettyJSON(expected) {
			t.Fatalf("input body %d = %s, want %s", index, mcpPrettyJSON(inputBodies[index]), mcpPrettyJSON(expected))
		}
	}

	logsRequests := []mcpTestRequest{}
	activityRequests := []mcpTestRequest{}
	for _, request := range requests {
		if strings.HasPrefix(request.Path, "/api/sessions/sess_1/logs") {
			logsRequests = append(logsRequests, request)
		}
		if strings.HasPrefix(request.Path, "/api/sessions/sess_1/activity") {
			activityRequests = append(activityRequests, request)
		}
	}
	if len(logsRequests) != 1 || logsRequests[0].Path != "/api/sessions/sess_1/logs?lines=50" {
		t.Fatalf("logs requests = %#v", logsRequests)
	}
	if len(activityRequests) != 1 || activityRequests[0].Path != "/api/sessions/sess_1/activity?limit=2&actor=human" {
		t.Fatalf("activity requests = %#v", activityRequests)
	}

	batchBodies := findInputBodies("/api/sessions/sess_1/batch")
	if len(batchBodies) != 1 {
		t.Fatalf("batch requests = %#v", batchBodies)
	}
	batchBody := batchBodies[0]
	if batchBody["stopOnError"] != false {
		t.Fatalf("batch stopOnError = %#v", batchBody["stopOnError"])
	}
	actions, _ := asArray(batchBody["actions"])
	if len(actions) != 3 {
		t.Fatalf("batch actions = %#v", batchBody["actions"])
	}
	firstAction, _ := asObject(actions[0])
	secondAction, _ := asObject(actions[1])
	thirdAction, _ := asObject(actions[2])
	if firstAction["type"] != "tap" || firstAction["ref"] != "@e1" ||
		secondAction["type"] != "wait" || numberOr(secondAction["timeoutMs"], 0) != 4000 ||
		thirdAction["type"] != "snapshot" {
		t.Fatalf("batch actions = %#v", actions)
	}
}

func TestMCPNoWSFlagUsesHTTPTransport(t *testing.T) {
	client.CloseWSRPCClients()
	t.Cleanup(client.CloseWSRPCClients)
	daemon := newMCPTestDaemon(t, mcpTestDefaultHandler)
	client := connectMCPPipeClient(t, true, mcpTestEnv(daemon.URL()))

	status := toolJSON(t, client.callTool("session_status", map[string]any{}))
	hosts, _ := asArray(status["hosts"])
	if len(hosts) != 1 {
		t.Fatalf("session_status over HTTP = %#v", status)
	}
	snapshot := toolJSON(t, client.callTool("session_snapshot", map[string]any{"sessionId": "sess_1"}))
	elements, _ := asArray(snapshot["elements"])
	if len(elements) != 2 {
		t.Fatalf("session_snapshot over HTTP = %#v", snapshot)
	}

	connections, upgrades := daemon.wsStats()
	if connections != 0 || upgrades != 0 {
		t.Fatalf("--no-ws must not attempt WebSocket, got connections=%d upgrades=%d", connections, upgrades)
	}
	requests := daemon.recorded()
	if len(requests) == 0 {
		t.Fatal("expected HTTP requests")
	}
	for _, request := range requests {
		if request.Via != "http" {
			t.Fatalf("request %s %s via %s, want http", request.Method, request.Path, request.Via)
		}
	}
}

func TestMCPMultiHostFallbackAndExplicitHost(t *testing.T) {
	client.CloseWSRPCClients()
	t.Cleanup(client.CloseWSRPCClients)
	failing := newMCPTestDaemon(t, func(request mcpTestRequest) mcpTestResponse {
		return mcpTestSessionNotFound("sess_1")
	})
	healthy := newMCPTestDaemon(t, mcpTestDefaultHandler)
	client := connectMCPPipeClient(t, false, mcpTestEnv(failing.URL(), healthy.URL()))

	snapshot := toolJSON(t, client.callTool("session_snapshot", map[string]any{"sessionId": "sess_1"}))
	if snapshot["hostUrl"] != healthy.URL() {
		t.Fatalf("session_snapshot should fall back to healthy host, got %#v", snapshot)
	}
	if len(failing.recorded()) != 1 || len(healthy.recorded()) != 1 {
		t.Fatalf("fallback requests: failing=%d healthy=%d", len(failing.recorded()), len(healthy.recorded()))
	}
	for _, request := range failing.recorded() {
		if request.Auth != "Bearer test-token" {
			t.Fatalf("failing host auth = %q", request.Auth)
		}
	}
	for _, request := range healthy.recorded() {
		if request.Auth != "Bearer test-token" {
			t.Fatalf("healthy host auth = %q", request.Auth)
		}
	}

	explicit := client.callTool("session_snapshot", map[string]any{
		"sessionId": "sess_1",
		"hostUrl":   failing.URL(),
	})
	if !explicit.IsError || len(explicit.Content) == 0 ||
		!strings.Contains(explicit.Content[0].Text, "Session sess_1 not found.") {
		t.Fatalf("explicit host error = %#v", explicit)
	}
	if len(healthy.recorded()) != 1 {
		t.Fatalf("explicit host must not fall back, healthy requests=%d", len(healthy.recorded()))
	}

	explicitHealthy := toolJSON(t, client.callTool("session_snapshot", map[string]any{
		"sessionId": "sess_1",
		"hostUrl":   healthy.URL() + "/",
	}))
	if explicitHealthy["hostUrl"] != healthy.URL() {
		t.Fatalf("explicit healthy host = %#v", explicitHealthy)
	}
}

func TestMCPLeaseSelectsLeastLoadedHost(t *testing.T) {
	client.CloseWSRPCClients()
	t.Cleanup(client.CloseWSRPCClients)
	makeHost := func(name string, active int) *mcpTestDaemon {
		return newMCPTestDaemon(t, func(request mcpTestRequest) mcpTestResponse {
			parsedURL, _ := url.Parse(request.Path)
			switch {
			case request.Method == http.MethodGet && parsedURL.Path == "/api/health":
				return mcpTestJSON(http.StatusOK, map[string]any{
					"host": name, "status": "online", "activeSessions": active, "maxSessions": 4,
				})
			case request.Method == http.MethodGet && parsedURL.Path == "/api/devices":
				return mcpTestJSON(http.StatusOK, []any{
					map[string]any{"id": "iphone-17-pro", "platform": "ios", "name": "iPhone 17 Pro", "warm": 0},
				})
			case request.Method == http.MethodPost && parsedURL.Path == "/api/sessions":
				return mcpTestJSON(http.StatusCreated, map[string]any{
					"id":       "sess_leased",
					"platform": "ios",
					"status":   "booting",
					"device": map[string]any{
						"templateId": "iphone-17-pro",
						"name":       "iPhone 17 Pro",
						"runtime":    "iOS 26.4",
					},
				})
			default:
				return mcpTestJSON(http.StatusNotFound, map[string]any{"error": "not found"})
			}
		})
	}

	busy := makeHost("busy", 3)
	idle := makeHost("idle", 1)
	client := connectMCPPipeClient(t, false, mcpTestEnv(busy.URL(), idle.URL()))
	lease := toolJSON(t, client.callTool("session_lease", map[string]any{"platform": "ios"}))
	if lease["hostUrl"] != idle.URL() {
		t.Fatalf("session_lease should pick idle host %s, got %#v", idle.URL(), lease)
	}
	for _, request := range busy.recorded() {
		if request.Method == http.MethodPost {
			t.Fatalf("busy host should not receive lease POST: %#v", request)
		}
	}
	hasLease := false
	for _, request := range idle.recorded() {
		if request.Method == http.MethodPost && request.Path == "/api/sessions" {
			hasLease = true
		}
	}
	if !hasLease {
		t.Fatalf("idle host did not receive lease POST: %#v", idle.recorded())
	}
}

func TestMCPToolsListPrefixesAndRejectsLegacyNames(t *testing.T) {
	client.CloseWSRPCClients()
	t.Cleanup(client.CloseWSRPCClients)
	daemon := newMCPTestDaemon(t, mcpTestDefaultHandler)
	c := connectMCPPipeClient(t, false, mcpTestEnv(daemon.URL()))

	listed := c.request("tools/list", nil)
	listResult, _ := asObject(listed["result"])
	tools, _ := asArray(listResult["tools"])
	listedNames := map[string]bool{}
	for _, rawTool := range tools {
		tool, _ := asObject(rawTool)
		name, _ := asString(tool["name"])
		if !strings.HasPrefix(name, "session_") && !strings.HasPrefix(name, "host_") {
			t.Fatalf("tools/list returned non-normalized tool %q", name)
		}
		listedNames[name] = true
	}

	legacyNames := []string{
		"sim_status",
		"sim_lease",
		"sim_stop",
		"sim_screenshot",
		"sim_input",
		"template_promote",
		"template_reset",
		"warm_pool_recycle",
	}
	for _, legacy := range legacyNames {
		if listedNames[legacy] {
			t.Fatalf("tools/list must not expose legacy name %q", legacy)
		}
		res := c.callTool(legacy, map[string]any{})
		if !res.IsError || len(res.Content) == 0 || !strings.Contains(res.Content[0].Text, "not found") {
			t.Fatalf("legacy name %q should be rejected as not found, got %#v", legacy, res)
		}
	}
}
