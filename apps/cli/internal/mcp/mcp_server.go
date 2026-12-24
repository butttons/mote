package mcp

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"net/http"
	"net/url"
	"strings"
)

var mcpServerVersion = "0.1.1"

const (
	mcpLatestProtocolVersion = "2025-11-25"
	mcpServerName            = "mote"
	mcpMaxMessageBytes       = 10 * 1024 * 1024
	mcpInvalidParamsCode     = -32602
	mcpMethodNotFoundCode    = -32601
	mcpParseErrorCode        = -32700
)

var mcpSupportedProtocolVersions = []string{
	mcpLatestProtocolVersion,
	"2025-06-18",
	"2025-03-26",
	"2024-11-05",
	"2024-10-07",
}

// mcpHTTPError carries the same status/code metadata used for multi-host fallback decisions.
type mcpHTTPError struct {
	status  int
	code    string
	message string
	url     string
}

func (e *mcpHTTPError) Error() string { return e.message }

// moteClient is the pure-Go MCP tool client. It mirrors the host resolution and
// transport behavior of the CLI while reusing its persistent WebSocket RPC transport.
type moteClient struct {
	getenv    func(string) string
	wsEnabled bool
}

func newMoteClient(getenv func(string) string, wsEnabled bool) *moteClient {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	return &moteClient{getenv: getenv, wsEnabled: wsEnabled}
}

func parseMCPJSONBody(raw []byte) any {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var value any
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return nil
	}
	return value
}

func mcpErrorFromResponse(rawURL string, res *client.APIResponse) error {
	message := client.StatusError(res.Status)
	code := ""
	if payload, ok := parseMCPJSONBody(res.Body).(map[string]any); ok {
		if value, exists := payload["error"]; exists {
			switch typed := value.(type) {
			case string:
				message = typed
			case nil:
				message = "null"
			default:
				message = fmt.Sprint(typed)
			}
		}
		if value, ok := payload["code"].(string); ok {
			code = value
		}
	}
	return &mcpHTTPError{status: res.Status, code: code, message: message, url: rawURL}
}

func (c *moteClient) requestJSON(method, rawURL string, body any, timeoutMs int, token string) (any, error) {
	var payload []byte
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		payload = encoded
	}
	res, err := client.DoHTTPWithWS(method, rawURL, payload, timeoutMs, token, true, c.wsEnabled)
	if err != nil {
		return nil, &mcpHTTPError{status: 0, code: "UNREACHABLE", message: err.Error(), url: rawURL}
	}
	if res.Status < 200 || res.Status >= 300 {
		return nil, mcpErrorFromResponse(rawURL, res)
	}
	return parseMCPJSONBody(res.Body), nil
}

func (c *moteClient) requestBytes(rawURL string, timeoutMs int, token string) ([]byte, error) {
	res, err := client.DoHTTPWithWS(http.MethodGet, rawURL, nil, timeoutMs, token, false, c.wsEnabled)
	if err != nil {
		return nil, &mcpHTTPError{status: 0, code: "UNREACHABLE", message: err.Error(), url: rawURL}
	}
	if res.Status < 200 || res.Status >= 300 {
		return nil, mcpErrorFromResponse(rawURL, res)
	}
	return res.Body, nil
}

func mcpIsMissingSessionError(err error) bool {
	var httpErr *mcpHTTPError
	if errors.As(err, &httpErr) {
		return httpErr.status == 404 || httpErr.code == "SESSION_NOT_FOUND"
	}
	return false
}

func mcpIsUnreachableError(err error) bool {
	var httpErr *mcpHTTPError
	if errors.As(err, &httpErr) {
		return httpErr.status == 0 || httpErr.code == "UNREACHABLE"
	}
	return false
}

func mcpIsSessionNotFoundError(err error) bool {
	var httpErr *mcpHTTPError
	return errors.As(err, &httpErr) && httpErr.status == 404 && httpErr.code == "SESSION_NOT_FOUND"
}

func mcpShouldStopHostFallback(err error) bool {
	var httpErr *mcpHTTPError
	if !errors.As(err, &httpErr) {
		return false
	}
	if httpErr.status == 0 || httpErr.code == "UNREACHABLE" {
		return false
	}
	return !mcpIsSessionNotFoundError(httpErr)
}

func mcpPickFailure(errs []error) error {
	if len(errs) == 0 {
		return errors.New("No mote hosts configured.")
	}
	for _, err := range errs {
		if !mcpIsMissingSessionError(err) && !mcpIsUnreachableError(err) {
			return err
		}
	}
	return errs[len(errs)-1]
}

func (c *moteClient) resolveExplicitHost(configured []client.Host, rawURL string) (client.Host, error) {
	normalized := client.NormalizeHostURL(rawURL)
	if !client.IsValidHostURL(normalized) {
		return client.Host{}, fmt.Errorf("Invalid host URL %q. Use an http:// or https:// URL.", rawURL)
	}
	for _, host := range configured {
		if host.URL == normalized {
			return host, nil
		}
	}
	token := strings.TrimSpace(c.getenv("MOTE_AUTH_TOKEN"))
	if token == "" {
		token = client.ReadLocalAuthToken(c.getenv)
	}
	return client.Host{Name: client.HostNameFromURL(normalized), URL: normalized, Token: token}, nil
}

func mcpAttemptOnHosts[T any](
	mc *moteClient,
	hostURL string,
	operation func(client.Host) (T, error),
) (client.Host, T, error) {
	var zero T
	hosts := client.LoadHosts(mc.getenv)
	if strings.TrimSpace(hostURL) != "" {
		host, err := mc.resolveExplicitHost(hosts, hostURL)
		if err != nil {
			return client.Host{}, zero, err
		}
		value, err := operation(host)
		if err != nil {
			return client.Host{}, zero, err
		}
		return host, value, nil
	}
	if len(hosts) == 0 {
		return client.Host{}, zero, errors.New("No mote hosts configured.")
	}
	failures := make([]error, 0, len(hosts))
	for _, host := range hosts {
		value, err := operation(host)
		if err == nil {
			return host, value, nil
		}
		failures = append(failures, err)
		// A host that answered with anything other than 404 SESSION_NOT_FOUND
		// owns the session; don't mask its semantic error (e.g. selector
		// suggestions or WAIT_TIMEOUT) by probing remaining hosts.
		if mcpShouldStopHostFallback(err) {
			return client.Host{}, zero, err
		}
	}
	return client.Host{}, zero, mcpPickFailure(failures)
}

// mcpEncodeURIComponent matches JavaScript's encodeURIComponent, which the
// Node MCP server uses for path segments and view URLs.
func mcpEncodeURIComponent(value string) string {
	const safe = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.!~*'()"
	var builder strings.Builder
	for index := 0; index < len(value); index++ {
		ch := value[index]
		if strings.IndexByte(safe, ch) >= 0 {
			builder.WriteByte(ch)
			continue
		}
		builder.WriteString(fmt.Sprintf("%%%02X", ch))
	}
	return builder.String()
}

func mcpResolveURLReference(hostURL, reference string) (string, error) {
	base, err := url.Parse(strings.TrimRight(hostURL, "/") + "/")
	if err != nil {
		return "", err
	}
	ref, err := url.Parse(reference)
	if err != nil {
		return "", err
	}
	return base.ResolveReference(ref).String(), nil
}

func asObject(value any) (map[string]any, bool) {
	object, ok := value.(map[string]any)
	return object, ok
}

func asArray(value any) ([]any, bool) {
	array, ok := value.([]any)
	return array, ok
}

func asString(value any) (string, bool) {
	text, ok := value.(string)
	return text, ok
}

func asNumber(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		parsed, err := typed.Float64()
		return parsed, err == nil
	default:
		return 0, false
	}
}

func numberOr(value any, fallback float64) float64 {
	if parsed, ok := asNumber(value); ok {
		return parsed
	}
	return fallback
}

func mcpSpreadResult(hostURL string, value any) map[string]any {
	result := map[string]any{"hostUrl": hostURL}
	if object, ok := asObject(value); ok {
		for key, item := range object {
			result[key] = item
		}
	}
	return result
}

type mcpContent struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

type mcpToolResult struct {
	Content []mcpContent `json:"content"`
	IsError bool         `json:"isError,omitempty"`
}

func mcpPrettyJSON(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return "null"
	}
	return strings.TrimSuffix(buffer.String(), "\n")
}

func mcpTextResult(text string) mcpToolResult {
	return mcpToolResult{Content: []mcpContent{{Type: "text", Text: text}}}
}

func mcpJSONResult(value any) mcpToolResult {
	return mcpTextResult(mcpPrettyJSON(value))
}

func mcpToolErrorResult(text string) mcpToolResult {
	return mcpToolResult{
		Content: []mcpContent{{Type: "text", Text: text}},
		IsError: true,
	}
}

func mcpImageResult(base64Data, mimeType string) mcpContent {
	return mcpContent{Type: "image", Data: base64Data, MimeType: mimeType}
}

func mcpBase64Encode(data []byte) string {
	return base64.StdEncoding.EncodeToString(data)
}

type mcpServer struct {
	client        *moteClient
	toolDefs      []mcpToolDefinition
	toolIndex     map[string]int
	promptDefs    []mcpPromptDefinition
	promptIndex   map[string]int
	resourceDefs  []mcpResourceDefinition
	resourceIndex map[string]int
}

func newMoteMCPServer(client *moteClient) *mcpServer {
	defs := mcpToolDefinitions()
	index := make(map[string]int, len(defs))
	for position, def := range defs {
		index[def.Name] = position
	}
	promptDefs := mcpPromptDefinitions()
	promptIndex := make(map[string]int, len(promptDefs))
	for position, def := range promptDefs {
		promptIndex[def.Name] = position
	}
	resourceDefs := mcpResourceDefinitions()
	resourceIndex := make(map[string]int, len(resourceDefs))
	for position, def := range resourceDefs {
		resourceIndex[def.URI] = position
	}
	return &mcpServer{
		client:        client,
		toolDefs:      defs,
		toolIndex:     index,
		promptDefs:    promptDefs,
		promptIndex:   promptIndex,
		resourceDefs:  resourceDefs,
		resourceIndex: resourceIndex,
	}
}

type mcpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpJSONRPCSuccess struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result"`
}

type mcpJSONRPCErrorResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   mcpRPCError     `json:"error"`
}

func mcpMarshalSuccess(id json.RawMessage, result any) ([]byte, error) {
	return json.Marshal(mcpJSONRPCSuccess{JSONRPC: "2.0", ID: id, Result: result})
}

func mcpMarshalError(id json.RawMessage, code int, message string) ([]byte, error) {
	return json.Marshal(mcpJSONRPCErrorResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   mcpRPCError{Code: code, Message: message},
	})
}

func (s *mcpServer) handleMessage(line []byte) ([]byte, bool) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return nil, false
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		encoded, _ := mcpMarshalError(json.RawMessage("null"), mcpParseErrorCode, "Parse error")
		return encoded, true
	}
	id, hasID := envelope["id"]
	methodRaw, hasMethod := envelope["method"]
	if !hasMethod {
		if !hasID {
			return nil, false
		}
		encoded, _ := mcpMarshalError(id, mcpInvalidParamsCode, "Invalid Request")
		return encoded, true
	}
	var method string
	if err := json.Unmarshal(methodRaw, &method); err != nil {
		if !hasID {
			return nil, false
		}
		encoded, _ := mcpMarshalError(id, mcpInvalidParamsCode, "Invalid Request")
		return encoded, true
	}
	// JSON-RPC notifications (such as notifications/initialized) never get a reply.
	if !hasID {
		return nil, false
	}

	switch method {
	case "initialize":
		result := s.handleInitialize(envelope["params"])
		encoded, _ := mcpMarshalSuccess(id, result)
		return encoded, true
	case "ping":
		encoded, _ := mcpMarshalSuccess(id, map[string]any{})
		return encoded, true
	case "tools/list":
		encoded, _ := mcpMarshalSuccess(id, map[string]any{"tools": s.toolDefs})
		return encoded, true
	case "tools/call":
		return s.handleToolsCall(id, envelope["params"])
	case "prompts/list":
		encoded, _ := mcpMarshalSuccess(id, map[string]any{"prompts": s.promptDefs})
		return encoded, true
	case "prompts/get":
		return s.handlePromptsGet(id, envelope["params"])
	case "resources/list":
		encoded, _ := mcpMarshalSuccess(id, map[string]any{"resources": s.resourceDefs})
		return encoded, true
	case "resources/read":
		return s.handleResourcesRead(id, envelope["params"])
	default:
		encoded, _ := mcpMarshalError(id, mcpMethodNotFoundCode, "Method not found")
		return encoded, true
	}
}

func (s *mcpServer) handleInitialize(paramsRaw json.RawMessage) any {
	protocolVersion := ""
	if len(bytes.TrimSpace(paramsRaw)) > 0 {
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if err := json.Unmarshal(paramsRaw, &params); err == nil {
			protocolVersion = params.ProtocolVersion
		}
	}
	selected := mcpLatestProtocolVersion
	for _, supported := range mcpSupportedProtocolVersions {
		if protocolVersion == supported {
			selected = protocolVersion
			break
		}
	}
	return map[string]any{
		"protocolVersion": selected,
		"capabilities": map[string]any{
			"tools":     map[string]any{"listChanged": true},
			"prompts":   map[string]any{},
			"resources": map[string]any{},
		},
		"serverInfo": map[string]any{
			"name":    mcpServerName,
			"version": mcpServerVersion,
		},
		"instructions": mcpPromptsInstructions,
	}
}

func (s *mcpServer) handleToolsCall(id json.RawMessage, paramsRaw json.RawMessage) ([]byte, bool) {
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
	args := map[string]any{}
	if trimmed := bytes.TrimSpace(params.Arguments); len(trimmed) > 0 && string(trimmed) != "null" {
		if err := json.Unmarshal(trimmed, &args); err != nil {
			encoded, _ := mcpMarshalError(id, mcpInvalidParamsCode, "Invalid params")
			return encoded, true
		}
	}
	result := s.callTool(params.Name, args)
	encoded, err := mcpMarshalSuccess(id, result)
	if err != nil {
		encoded, _ = mcpMarshalError(id, -32603, "Internal error")
	}
	return encoded, true
}

func (s *mcpServer) callTool(name string, args map[string]any) mcpToolResult {
	if _, ok := s.toolIndex[name]; !ok {
		return mcpToolErrorResult(fmt.Sprintf("MCP error %d: Tool %s not found", mcpInvalidParamsCode, name))
	}
	if args == nil {
		args = map[string]any{}
	}
	result, err := s.executeTool(name, args)
	if err != nil {
		var validation *mcpValidationError
		if errors.As(err, &validation) {
			return mcpToolErrorResult(fmt.Sprintf(
				"MCP error %d: Input validation error: Invalid arguments for tool %s: %s",
				mcpInvalidParamsCode, name, validation.message,
			))
		}
		return mcpToolErrorResult("Error: " + err.Error())
	}
	return result
}

func serveMCPStdio(server *mcpServer, stdin io.Reader, stdout io.Writer) error {
	scanner := bufio.NewScanner(stdin)
	scanner.Buffer(make([]byte, 64*1024), mcpMaxMessageBytes)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		response, send := server.handleMessage(line)
		if !send {
			continue
		}
		response = append(response, '\n')
		if _, err := stdout.Write(response); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return nil
}
