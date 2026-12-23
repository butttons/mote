package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	webInspectorBufferCap   = 200
	webInspectorDefaultLim  = 100
	webInspectorMaxTextSize = 8 * 1024
)

// WebConsoleEntry is a normalized console log entry from iOS webinspectord or Android CDP.
type WebConsoleEntry struct {
	TS    int64  `json:"ts"`
	Level string `json:"level"`
	Text  string `json:"text"`
	URL   string `json:"url,omitempty"`
	Line  int    `json:"line,omitempty"`
}

// WebNetworkEntry is a normalized network request/response entry from iOS webinspectord or Android CDP.
type WebNetworkEntry struct {
	TS         int64  `json:"ts"`
	RequestID  string `json:"requestId"`
	Method     string `json:"method"`
	URL        string `json:"url"`
	Status     int    `json:"status,omitempty"`
	MimeType   string `json:"mimeType,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
}

type webInspectorStream struct {
	mu      sync.Mutex
	console []WebConsoleEntry
	network []WebNetworkEntry
	cancel  context.CancelFunc
	started bool
	done    chan struct{}
}

func newWebInspectorStream() *webInspectorStream {
	return &webInspectorStream{
		done: make(chan struct{}),
	}
}

func truncateInspectorText(s string) string {
	if len(s) > webInspectorMaxTextSize {
		return s[:webInspectorMaxTextSize]
	}
	return s
}

func (st *webInspectorStream) recordConsole(entry WebConsoleEntry) {
	entry.Text = truncateInspectorText(entry.Text)
	if entry.Level == "" {
		entry.Level = "log"
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.console) >= webInspectorBufferCap {
		copy(st.console, st.console[1:])
		st.console[len(st.console)-1] = entry
		return
	}
	st.console = append(st.console, entry)
}

func (st *webInspectorStream) recordNetworkRequest(requestID, method, rawURL string, ts int64) {
	entry := WebNetworkEntry{
		TS:        ts,
		RequestID: requestID,
		Method:    method,
		URL:       rawURL,
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.network) >= webInspectorBufferCap {
		copy(st.network, st.network[1:])
		st.network[len(st.network)-1] = entry
		return
	}
	st.network = append(st.network, entry)
}

func (st *webInspectorStream) recordNetworkResponse(requestID string, status int, mimeType string, ts int64) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for i := len(st.network) - 1; i >= 0; i-- {
		if st.network[i].RequestID == requestID && requestID != "" {
			st.network[i].Status = status
			st.network[i].MimeType = mimeType
			if ts >= st.network[i].TS && st.network[i].TS > 0 {
				st.network[i].DurationMs = ts - st.network[i].TS
			}
			return
		}
	}
	entry := WebNetworkEntry{
		TS:        ts,
		RequestID: requestID,
		Status:    status,
		MimeType:  mimeType,
	}
	if len(st.network) >= webInspectorBufferCap {
		copy(st.network, st.network[1:])
		st.network[len(st.network)-1] = entry
		return
	}
	st.network = append(st.network, entry)
}

func clampInspectorLimit(limit int) int {
	if limit <= 0 {
		return webInspectorDefaultLim
	}
	if limit > webInspectorBufferCap {
		return webInspectorBufferCap
	}
	return limit
}

func (st *webInspectorStream) consoleEntries(limit int) []WebConsoleEntry {
	limit = clampInspectorLimit(limit)
	st.mu.Lock()
	defer st.mu.Unlock()
	n := len(st.console)
	if n == 0 {
		return []WebConsoleEntry{}
	}
	start := 0
	if n > limit {
		start = n - limit
	}
	out := make([]WebConsoleEntry, n-start)
	copy(out, st.console[start:])
	return out
}

func (st *webInspectorStream) networkEntries(limit int) []WebNetworkEntry {
	limit = clampInspectorLimit(limit)
	st.mu.Lock()
	defer st.mu.Unlock()
	n := len(st.network)
	if n == 0 {
		return []WebNetworkEntry{}
	}
	start := 0
	if n > limit {
		start = n - limit
	}
	out := make([]WebNetworkEntry, n-start)
	copy(out, st.network[start:])
	return out
}

type webInspectorHub struct {
	mu           sync.Mutex
	streams      map[string]*webInspectorStream
	startIOS     func(ctx context.Context, udid string, stream *webInspectorStream) error
	startAndroid func(ctx context.Context, serial string, stream *webInspectorStream) error
}

func newWebInspectorHub() *webInspectorHub {
	return &webInspectorHub{
		streams:      make(map[string]*webInspectorStream),
		startIOS:     runIosWebInspectorStream,
		startAndroid: runAndroidCDPStream,
	}
}

// EnsureStarted lazily opens a dedicated long-lived inspector stream for sessionID.
func (h *webInspectorHub) EnsureStarted(sessionID, platform, target string) *webInspectorStream {
	h.mu.Lock()
	if st, ok := h.streams[sessionID]; ok {
		h.mu.Unlock()
		return st
	}
	st := newWebInspectorStream()
	ctx, cancel := context.WithCancel(context.Background())
	st.cancel = cancel
	st.started = true
	h.streams[sessionID] = st
	h.mu.Unlock()

	go func() {
		defer close(st.done)
		switch platform {
		case "ios":
			if h.startIOS != nil {
				_ = h.startIOS(ctx, target, st)
			}
		case "android":
			if h.startAndroid != nil {
				_ = h.startAndroid(ctx, target, st)
			}
		}
	}()
	return st
}

// Console returns up to limit buffered console entries for sessionID, starting the stream lazily.
func (h *webInspectorHub) Console(sessionID, platform, target string, limit int) []WebConsoleEntry {
	st := h.EnsureStarted(sessionID, platform, target)
	return st.consoleEntries(limit)
}

// Network returns up to limit buffered network entries for sessionID, starting the stream lazily.
func (h *webInspectorHub) Network(sessionID, platform, target string, limit int) []WebNetworkEntry {
	st := h.EnsureStarted(sessionID, platform, target)
	return st.networkEntries(limit)
}

// StopSession cancels and removes any active inspector stream for sessionID.
func (h *webInspectorHub) StopSession(sessionID string) {
	h.mu.Lock()
	st := h.streams[sessionID]
	delete(h.streams, sessionID)
	h.mu.Unlock()
	if st != nil && st.cancel != nil {
		st.cancel()
	}
}

// ---------------------------------------------------------------------------
// Event ingestion helpers (iOS webinspectord & Android CDP)

func ingestIosInspectorRPC(st *webInspectorStream, rpc map[string]any, nowMs int64) {
	method, _ := rpc["method"].(string)
	params, _ := rpc["params"].(map[string]any)
	switch method {
	case "Console.messageAdded":
		msg, _ := params["message"].(map[string]any)
		if msg == nil {
			return
		}
		level, _ := msg["level"].(string)
		text, _ := msg["text"].(string)
		rawURL, _ := msg["url"].(string)
		line := intFromAny(msg["line"], 0)
		st.recordConsole(WebConsoleEntry{
			TS:    nowMs,
			Level: level,
			Text:  text,
			URL:   rawURL,
			Line:  line,
		})
	case "Network.requestWillBeSent":
		reqID, _ := params["requestId"].(string)
		req, _ := params["request"].(map[string]any)
		reqMethod, _ := req["method"].(string)
		reqURL, _ := req["url"].(string)
		st.recordNetworkRequest(reqID, reqMethod, reqURL, nowMs)
	case "Network.responseReceived":
		reqID, _ := params["requestId"].(string)
		resp, _ := params["response"].(map[string]any)
		status := intFromAny(resp["status"], 0)
		mimeType, _ := resp["mimeType"].(string)
		st.recordNetworkResponse(reqID, status, mimeType, nowMs)
	}
}

func formatCDPArg(arg map[string]any) string {
	if v, ok := arg["value"]; ok && v != nil {
		switch x := v.(type) {
		case string:
			return x
		default:
			if b, err := json.Marshal(x); err == nil {
				return string(b)
			}
			return fmt.Sprint(x)
		}
	}
	if desc, _ := arg["description"].(string); desc != "" {
		return desc
	}
	if t, _ := arg["type"].(string); t != "" {
		return t
	}
	return ""
}

func ingestAndroidCDPEvent(st *webInspectorStream, rpc map[string]any, nowMs int64) {
	method, _ := rpc["method"].(string)
	params, _ := rpc["params"].(map[string]any)
	switch method {
	case "Runtime.consoleAPICalled":
		level, _ := params["type"].(string)
		args, _ := params["args"].([]any)
		parts := make([]string, 0, len(args))
		for _, raw := range args {
			if m, ok := raw.(map[string]any); ok {
				if s := formatCDPArg(m); s != "" {
					parts = append(parts, s)
				}
			}
		}
		var rawURL string
		var line int
		if stack, ok := params["stackTrace"].(map[string]any); ok {
			if frames, ok := stack["callFrames"].([]any); ok && len(frames) > 0 {
				if f0, ok := frames[0].(map[string]any); ok {
					rawURL, _ = f0["url"].(string)
					line = intFromAny(f0["lineNumber"], 0)
				}
			}
		}
		st.recordConsole(WebConsoleEntry{
			TS:    nowMs,
			Level: level,
			Text:  strings.Join(parts, " "),
			URL:   rawURL,
			Line:  line,
		})
	case "Log.entryAdded":
		entry, _ := params["entry"].(map[string]any)
		if entry == nil {
			return
		}
		level, _ := entry["level"].(string)
		text, _ := entry["text"].(string)
		rawURL, _ := entry["url"].(string)
		line := intFromAny(entry["lineNumber"], 0)
		st.recordConsole(WebConsoleEntry{
			TS:    nowMs,
			Level: level,
			Text:  text,
			URL:   rawURL,
			Line:  line,
		})
	case "Network.requestWillBeSent":
		reqID, _ := params["requestId"].(string)
		req, _ := params["request"].(map[string]any)
		reqMethod, _ := req["method"].(string)
		reqURL, _ := req["url"].(string)
		st.recordNetworkRequest(reqID, reqMethod, reqURL, nowMs)
	case "Network.responseReceived":
		reqID, _ := params["requestId"].(string)
		resp, _ := params["response"].(map[string]any)
		status := intFromAny(resp["status"], 0)
		mimeType, _ := resp["mimeType"].(string)
		st.recordNetworkResponse(reqID, status, mimeType, nowMs)
	}
}

// ---------------------------------------------------------------------------
// Long-lived iOS webinspectord stream

func runIosWebInspectorStream(ctx context.Context, udid string, st *webInspectorStream) error {
	if udid == "" {
		return errors.New("webinspectord: empty udid")
	}
	resolveCtx, cancelResolve := context.WithTimeout(ctx, 5*time.Second)
	socketPath, err := resolveRwiSocketPath(resolveCtx, udid)
	cancelResolve()
	if err != nil {
		return err
	}
	return runIosWebInspectorStreamFromSocket(ctx, socketPath, "", st)
}

func runIosWebInspectorStreamFromSocket(ctx context.Context, socketPath, foregroundBundleID string, st *webInspectorStream) error {
	dialer := net.Dialer{Timeout: 2 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return err
	}
	defer conn.Close()

	stopClose := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-stopClose:
		}
	}()
	defer close(stopClose)

	connID := newWebInspectorUUID()
	if err := writePlistFrame(conn, map[string]any{
		"__selector": "_rpc_reportIdentifier:",
		"__argument": map[string]any{"WIRConnectionIdentifierKey": connID},
	}); err != nil {
		return err
	}

	var appID string
	for appID == "" {
		msg, err := readPlistFrame(conn)
		if err != nil {
			return err
		}
		sel, _ := msg["__selector"].(string)
		arg, _ := msg["__argument"].(map[string]any)
		switch sel {
		case "_rpc_reportConnectedApplicationList:":
			if apps, ok := arg["WIRApplicationDictionaryKey"].(map[string]any); ok {
				appID = pickAppID(apps, foregroundBundleID)
			}
		case "_rpc_applicationConnected:":
			if id, ok := arg["WIRApplicationIdentifierKey"].(string); ok && id != "" {
				bundleID, _ := arg["WIRApplicationBundleIdentifierKey"].(string)
				if foregroundBundleID == "" || bundleID == foregroundBundleID || bundleID == "com.apple.mobilesafari" || asBoolActive(arg["WIRIsApplicationActiveKey"]) {
					appID = id
				}
			}
		}
	}

	if err := writePlistFrame(conn, map[string]any{
		"__selector": "_rpc_forwardGetListing:",
		"__argument": map[string]any{
			"WIRConnectionIdentifierKey":  connID,
			"WIRApplicationIdentifierKey": appID,
		},
	}); err != nil {
		return err
	}

	var pageID any
	for pageID == nil {
		msg, err := readPlistFrame(conn)
		if err != nil {
			return err
		}
		sel, _ := msg["__selector"].(string)
		if sel != "_rpc_applicationSentListing:" {
			continue
		}
		arg, _ := msg["__argument"].(map[string]any)
		if listedApp, _ := arg["WIRApplicationIdentifierKey"].(string); listedApp != appID {
			continue
		}
		listing, _ := arg["WIRListingKey"].(map[string]any)
		if id, ok := pickPageID(listing); ok {
			pageID = id
		} else {
			return errors.New("webinspectord: no web page found in listing")
		}
	}

	senderID := newWebInspectorUUID()
	if err := writePlistFrame(conn, map[string]any{
		"__selector": "_rpc_forwardSocketSetup:",
		"__argument": map[string]any{
			"WIRConnectionIdentifierKey":  connID,
			"WIRApplicationIdentifierKey": appID,
			"WIRPageIdentifierKey":        pageID,
			"WIRSenderKey":                senderID,
			"WIRAutomaticallyPause":       false,
		},
	}); err != nil {
		return err
	}

	sendSocketData := func(data []byte) error {
		return writePlistFrame(conn, map[string]any{
			"__selector": "_rpc_forwardSocketData:",
			"__argument": map[string]any{
				"WIRConnectionIdentifierKey":  connID,
				"WIRApplicationIdentifierKey": appID,
				"WIRPageIdentifierKey":        pageID,
				"WIRSenderKey":                senderID,
				"WIRSocketDataKey":            data,
			},
		})
	}

	consoleEnable, _ := json.Marshal(map[string]any{"id": 1, "method": "Console.enable"})
	networkEnable, _ := json.Marshal(map[string]any{"id": 2, "method": "Network.enable"})
	_ = sendSocketData(consoleEnable)
	_ = sendSocketData(networkEnable)

	enabledTargets := map[string]bool{}
	nextOuterID := 10

	for {
		msg, err := readPlistFrame(conn)
		if err != nil {
			return err
		}
		sel, _ := msg["__selector"].(string)
		if sel != "_rpc_applicationSentData:" {
			continue
		}
		arg, _ := msg["__argument"].(map[string]any)
		rawData, _ := arg["WIRMessageDataKey"].([]byte)
		if len(rawData) == 0 {
			continue
		}
		var rpc map[string]any
		if err := json.Unmarshal(rawData, &rpc); err != nil {
			continue
		}

		method, _ := rpc["method"].(string)
		if method == "Target.targetCreated" {
			params, _ := rpc["params"].(map[string]any)
			tinfo, _ := params["targetInfo"].(map[string]any)
			targetID, _ := tinfo["targetId"].(string)
			targetType, _ := tinfo["type"].(string)
			if targetID != "" && !enabledTargets[targetID] && (targetType == "" || targetType == "page") {
				enabledTargets[targetID] = true
				for _, inner := range [][]byte{consoleEnable, networkEnable} {
					nextOuterID++
					wrapped, _ := json.Marshal(map[string]any{
						"id":     nextOuterID,
						"method": "Target.sendMessageToTarget",
						"params": map[string]any{
							"targetId": targetID,
							"message":  string(inner),
						},
					})
					_ = sendSocketData(wrapped)
				}
			}
			continue
		}

		if method == "Target.dispatchMessageFromTarget" {
			params, _ := rpc["params"].(map[string]any)
			inner, _ := params["message"].(string)
			if inner == "" {
				continue
			}
			var innerRPC map[string]any
			if err := json.Unmarshal([]byte(inner), &innerRPC); err != nil {
				continue
			}
			ingestIosInspectorRPC(st, innerRPC, time.Now().UnixMilli())
			continue
		}

		ingestIosInspectorRPC(st, rpc, time.Now().UnixMilli())
	}
}

// ---------------------------------------------------------------------------
// Long-lived Android CDP stream

func runAndroidCDPStream(ctx context.Context, serial string, st *webInspectorStream) error {
	if serial == "" {
		return errors.New("android cdp: empty serial")
	}
	fwdCtx, cancelFwd := context.WithTimeout(ctx, 5*time.Second)
	out, err := exec.CommandContext(fwdCtx, "adb", "-s", serial, "forward", "tcp:0", "localabstract:chrome_devtools_remote").Output()
	cancelFwd()
	if err != nil {
		return fmt.Errorf("adb forward chrome_devtools_remote: %w", err)
	}
	port := strings.TrimSpace(string(out))
	if port == "" {
		return errors.New("adb forward returned empty port")
	}
	defer func() {
		rmCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = exec.CommandContext(rmCtx, "adb", "-s", serial, "forward", "--remove", "tcp:"+port).Run()
	}()

	return runAndroidCDPStreamFromEndpoint(ctx, "http://127.0.0.1:"+port, st)
}

func runAndroidCDPStreamFromEndpoint(ctx context.Context, httpBase string, st *webInspectorStream) error {
	reqCtx, cancelReq := context.WithTimeout(ctx, 5*time.Second)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, strings.TrimRight(httpBase, "/")+"/json", nil)
	if err != nil {
		cancelReq()
		return err
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	cancelReq()
	if err != nil {
		return fmt.Errorf("cdp /json: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("cdp /json: unexpected status %d", resp.StatusCode)
	}

	var targets []cdpTarget
	if err := json.NewDecoder(resp.Body).Decode(&targets); err != nil {
		return fmt.Errorf("cdp /json decode: %w", err)
	}
	wsURL := ""
	for _, t := range targets {
		if t.Type == "page" && strings.TrimSpace(t.WebSocketDebuggerURL) != "" {
			wsURL = t.WebSocketDebuggerURL
			break
		}
	}
	if wsURL == "" {
		return errors.New("cdp: no page target with webSocketDebuggerUrl found")
	}

	dialCtx, cancelDial := context.WithTimeout(ctx, 5*time.Second)
	conn, br, err := dialWebSocket(dialCtx, wsURL)
	cancelDial()
	if err != nil {
		return fmt.Errorf("cdp ws dial: %w", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Time{})

	stopClose := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-stopClose:
		}
	}()
	defer close(stopClose)

	for i, method := range []string{"Runtime.enable", "Log.enable", "Network.enable"} {
		payload, _ := json.Marshal(map[string]any{"id": i + 1, "method": method})
		if err := writeWSClientFrame(conn, 0x1, payload); err != nil {
			return fmt.Errorf("cdp %s: %w", method, err)
		}
	}

	for {
		opcode, data, err := readWSServerFrame(br)
		if err != nil {
			return err
		}
		switch opcode {
		case 0x8:
			return errors.New("cdp ws closed")
		case 0x9:
			_ = writeWSClientFrame(conn, 0xA, data)
		case 0x1, 0x2:
			var rpc map[string]any
			if err := json.Unmarshal(data, &rpc); err != nil {
				continue
			}
			ingestAndroidCDPEvent(st, rpc, time.Now().UnixMilli())
		}
	}
}
