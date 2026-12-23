package client

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	WSOpcodeContinuation byte = 0x0
	WSOpcodeText         byte = 0x1
	WSOpcodeBinary       byte = 0x2
	WSOpcodeClose        byte = 0x8
	WSOpcodePing         byte = 0x9
	WSOpcodePong         byte = 0xA

	wsMaxMessageBytes = 32 << 20
	wsMaxHandshake    = 5 * time.Second
	wsBackoffInitial  = 250 * time.Millisecond
	wsBackoffMax      = 5 * time.Second
	wsWebSocketGUID   = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
)

type wsRPCUnavailableError struct {
	message string
}

func (e *wsRPCUnavailableError) Error() string { return e.message }

type WSUpgradeError struct {
	Status  int
	code    string
	message string
}

func (e *WSUpgradeError) Error() string {
	if e.message != "" {
		return e.message
	}
	return fmt.Sprintf("WebSocket upgrade failed with HTTP %d", e.Status)
}

type wsRPCReply struct {
	ID          json.RawMessage `json:"id"`
	Status      int             `json:"status"`
	Body        json.RawMessage `json:"body"`
	ContentType string          `json:"contentType"`
	Encoding    string          `json:"encoding"`
	ElapsedMs   int64           `json:"elapsedMs"`
}

func (r *wsRPCReply) idString() string {
	trimmed := strings.TrimSpace(string(r.ID))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var text string
	if err := json.Unmarshal(r.ID, &text); err == nil {
		return text
	}
	return strings.Trim(trimmed, `"`)
}

func (r *wsRPCReply) toAPIResponse() (*APIResponse, error) {
	header := make(http.Header)
	if strings.TrimSpace(r.ContentType) != "" {
		header.Set("Content-Type", r.ContentType)
	}
	rawBody := bytes.TrimSpace(r.Body)
	var body []byte
	if len(rawBody) > 0 {
		if r.Encoding == "base64" {
			var encoded string
			if err := json.Unmarshal(rawBody, &encoded); err != nil {
				return nil, fmt.Errorf("invalid base64 RPC body: %w", err)
			}
			decoded, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				return nil, fmt.Errorf("invalid base64 RPC body: %w", err)
			}
			body = decoded
		} else {
			body = append([]byte(nil), rawBody...)
		}
	}
	return &APIResponse{Status: r.Status, Body: body, Header: header}, nil
}

type wsCallResult struct {
	reply *wsRPCReply
	err   error
}

type wsConn struct {
	client    *wsRPCClient
	conn      net.Conn
	reader    *bufio.Reader
	writeMu   sync.Mutex
	pendingMu sync.Mutex
	pending   map[string]chan wsCallResult
	closeOnce sync.Once
	closed    chan struct{}
}

func newWSConn(client *wsRPCClient, conn net.Conn, reader *bufio.Reader) *wsConn {
	return &wsConn{
		client:  client,
		conn:    conn,
		reader:  reader,
		pending: make(map[string]chan wsCallResult),
		closed:  make(chan struct{}),
	}
}

func (c *wsConn) isClosed() bool {
	select {
	case <-c.closed:
		return true
	default:
		return false
	}
}

func (c *wsConn) addPending(id string, ch chan wsCallResult) {
	c.pendingMu.Lock()
	c.pending[id] = ch
	c.pendingMu.Unlock()
}

func (c *wsConn) removePending(id string) {
	c.pendingMu.Lock()
	delete(c.pending, id)
	c.pendingMu.Unlock()
}

func (c *wsConn) writeFrame(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	err := WriteWSFrame(c.conn, opcode, payload, true)
	_ = c.conn.SetWriteDeadline(time.Time{})
	return err
}

func (c *wsConn) handleMessage(payload []byte) {
	var reply wsRPCReply
	if err := json.Unmarshal(payload, &reply); err != nil {
		return
	}
	id := reply.idString()
	if id == "" {
		return
	}
	c.pendingMu.Lock()
	ch, ok := c.pending[id]
	if ok {
		delete(c.pending, id)
	}
	c.pendingMu.Unlock()
	if !ok {
		return
	}
	select {
	case ch <- wsCallResult{reply: &reply}:
	default:
	}
}

func (c *wsConn) fail(err error) {
	if err == nil {
		err = errors.New("WebSocket RPC connection closed")
	}
	c.closeOnce.Do(func() {
		close(c.closed)
		_ = c.conn.Close()
		c.pendingMu.Lock()
		pending := c.pending
		c.pending = make(map[string]chan wsCallResult)
		c.pendingMu.Unlock()
		for _, ch := range pending {
			select {
			case ch <- wsCallResult{err: err}:
			default:
			}
		}
		if c.client != nil {
			c.client.detach(c)
		}
	})
}

func (c *wsConn) readLoop() {
	var fragmented bytes.Buffer
	for {
		fin, opcode, payload, err := ReadWSFrame(c.reader)
		if err != nil {
			c.fail(err)
			return
		}
		switch opcode {
		case WSOpcodePing:
			_ = c.writeFrame(WSOpcodePong, payload)
		case WSOpcodePong:
			// Keepalive reply; nothing to do.
		case WSOpcodeClose:
			_ = c.writeFrame(WSOpcodeClose, nil)
			c.fail(errors.New("WebSocket RPC closed by server"))
			return
		case WSOpcodeText, WSOpcodeBinary:
			if !fin {
				fragmented.Reset()
				fragmented.Write(payload)
				continue
			}
			c.handleMessage(payload)
		case WSOpcodeContinuation:
			fragmented.Write(payload)
			if fin {
				data := append([]byte(nil), fragmented.Bytes()...)
				fragmented.Reset()
				c.handleMessage(data)
			}
		}
	}
}

type wsRPCClient struct {
	baseURL      string
	token        string
	mu           sync.Mutex
	conn         *wsConn
	disabled     bool
	closed       bool
	backoff      time.Duration
	backoffUntil time.Time
	nextID       uint64
}

func newWSRPCClient(baseURL, token string) *wsRPCClient {
	return &wsRPCClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   strings.TrimSpace(token),
		backoff: wsBackoffInitial,
	}
}

func (c *wsRPCClient) scheduleBackoffLocked() {
	if c.backoff <= 0 {
		c.backoff = wsBackoffInitial
	}
	c.backoffUntil = time.Now().Add(c.backoff)
	next := c.backoff * 2
	if next > wsBackoffMax {
		next = wsBackoffMax
	}
	c.backoff = next
}

func (c *wsRPCClient) detach(conn *wsConn) {
	c.mu.Lock()
	if c.conn == conn {
		c.conn = nil
	}
	c.mu.Unlock()
}

func (c *wsRPCClient) ensureConn(timeout time.Duration) (*wsConn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, &wsRPCUnavailableError{message: "WebSocket RPC client is closed"}
	}
	if c.conn != nil && !c.conn.isClosed() {
		return c.conn, nil
	}
	if c.disabled {
		return nil, &wsRPCUnavailableError{message: "WebSocket RPC is not supported by this host"}
	}
	if time.Now().Before(c.backoffUntil) {
		return nil, &wsRPCUnavailableError{message: "WebSocket RPC is reconnecting"}
	}
	handshakeTimeout := timeout
	if handshakeTimeout <= 0 || handshakeTimeout > wsMaxHandshake {
		handshakeTimeout = wsMaxHandshake
	}
	conn, reader, err := dialWSRPC(c.baseURL, c.token, handshakeTimeout)
	if err != nil {
		var upgradeErr *WSUpgradeError
		if errors.As(err, &upgradeErr) {
			switch upgradeErr.Status {
			case 400, 401, 403, 404, 405, 426:
				c.disabled = true
			default:
				c.scheduleBackoffLocked()
			}
		} else {
			c.scheduleBackoffLocked()
		}
		return nil, &wsRPCUnavailableError{message: err.Error()}
	}
	wsConn := newWSConn(c, conn, reader)
	c.conn = wsConn
	c.backoff = wsBackoffInitial
	c.backoffUntil = time.Time{}
	go wsConn.readLoop()
	return wsConn, nil
}

func (c *wsRPCClient) request(method, path string, body json.RawMessage, timeoutMs int) (*APIResponse, error) {
	if timeoutMs <= 0 {
		timeoutMs = 30_000
	}
	timeout := time.Duration(timeoutMs) * time.Millisecond
	conn, err := c.ensureConn(timeout)
	if err != nil {
		return nil, err
	}
	id := strconv.FormatUint(atomic.AddUint64(&c.nextID, 1), 10)
	payload := struct {
		ID     string          `json:"id"`
		Method string          `json:"method"`
		Path   string          `json:"path"`
		Body   json.RawMessage `json:"body,omitempty"`
	}{ID: id, Method: strings.ToUpper(method), Path: path, Body: body}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	resultCh := make(chan wsCallResult, 1)
	conn.addPending(id, resultCh)
	if err := conn.writeFrame(WSOpcodeText, encoded); err != nil {
		conn.removePending(id)
		conn.fail(err)
		return nil, &wsRPCUnavailableError{message: err.Error()}
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case result := <-resultCh:
		if result.err != nil {
			return nil, &wsRPCUnavailableError{message: result.err.Error()}
		}
		return result.reply.toAPIResponse()
	case <-timer.C:
		conn.removePending(id)
		return nil, &wsRPCUnavailableError{message: "WebSocket RPC request timed out"}
	}
}

func (c *wsRPCClient) close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	conn := c.conn
	c.conn = nil
	c.mu.Unlock()
	if conn != nil {
		conn.fail(errors.New("WebSocket RPC client closed"))
	}
}

type wsRPCClientEntry struct {
	token  string
	client *wsRPCClient
}

var wsRPCPool = struct {
	mu      sync.Mutex
	clients map[string]*wsRPCClientEntry
}{clients: make(map[string]*wsRPCClientEntry)}

func wsRPCClientFor(baseURL, token string) *wsRPCClient {
	trimmedToken := strings.TrimSpace(token)
	wsRPCPool.mu.Lock()
	defer wsRPCPool.mu.Unlock()
	if existing, ok := wsRPCPool.clients[baseURL]; ok && existing.token == trimmedToken {
		return existing.client
	}
	if existing, ok := wsRPCPool.clients[baseURL]; ok {
		existing.client.close()
	}
	client := newWSRPCClient(baseURL, trimmedToken)
	wsRPCPool.clients[baseURL] = &wsRPCClientEntry{token: trimmedToken, client: client}
	return client
}

func CloseWSRPCClients() {
	wsRPCPool.mu.Lock()
	entries := make([]*wsRPCClientEntry, 0, len(wsRPCPool.clients))
	for _, entry := range wsRPCPool.clients {
		entries = append(entries, entry)
	}
	wsRPCPool.clients = make(map[string]*wsRPCClientEntry)
	wsRPCPool.mu.Unlock()
	for _, entry := range entries {
		entry.client.close()
	}
}

func wsRPCEnabledFromEnv() bool {
	if noWS := strings.ToLower(strings.TrimSpace(os.Getenv("MOTE_MCP_NO_WS"))); noWS == "1" || noWS == "true" || noWS == "yes" {
		return false
	}
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("MOTE_WS_RPC")))
	return mode == "1" || mode == "true" || mode == "on" || mode == "yes"
}

func splitHostURLForRPC(rawURL string) (string, string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", "", fmt.Errorf("invalid host URL %q", rawURL)
	}
	escapedPath := u.EscapedPath()
	basePath := ""
	path := "/"
	if index := strings.Index(escapedPath, "/api/"); index >= 0 {
		basePath = strings.TrimRight(escapedPath[:index], "/")
		path = escapedPath[index:]
	} else {
		basePath = strings.TrimRight(escapedPath, "/")
		path = "/"
	}
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	baseURL := u.Scheme + "://" + u.Host + basePath
	return baseURL, path, nil
}

func wsRPCRequest(method, rawURL string, body any, timeoutMs int, token string) (*APIResponse, error) {
	var rawBody json.RawMessage
	if body != nil {
		switch value := body.(type) {
		case json.RawMessage:
			rawBody = value
		case []byte:
			if json.Valid(value) {
				rawBody = value
			} else {
				return nil, fmt.Errorf("WebSocket RPC body must be valid JSON")
			}
		default:
			encoded, err := json.Marshal(body)
			if err != nil {
				return nil, err
			}
			rawBody = encoded
		}
	}
	baseURL, path, err := splitHostURLForRPC(rawURL)
	if err != nil {
		return nil, err
	}
	client := wsRPCClientFor(baseURL, token)
	return client.request(method, path, rawBody, timeoutMs)
}

func dialWSRPC(baseURL, token string, timeout time.Duration) (net.Conn, *bufio.Reader, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, nil, err
	}
	path := strings.TrimRight(u.EscapedPath(), "/") + "/api/ws/rpc"
	return DialWSPath(baseURL, path, token, timeout)
}

func DialWSPath(baseURL, wsPath, token string, timeout time.Duration) (net.Conn, *bufio.Reader, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, nil, err
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http":
		scheme = "ws"
	case "https":
		scheme = "wss"
	}
	if scheme != "ws" && scheme != "wss" {
		return nil, nil, fmt.Errorf("unsupported WebSocket scheme %q", u.Scheme)
	}
	host := u.Host
	if host == "" {
		return nil, nil, errors.New("WebSocket host is empty")
	}
	port := u.Port()
	if port == "" {
		if scheme == "wss" {
			port = "443"
		} else {
			port = "80"
		}
	}
	address := net.JoinHostPort(u.Hostname(), port)
	path := wsPath

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	var conn net.Conn
	if scheme == "wss" {
		tlsDialer := &tls.Dialer{
			NetDialer: dialer,
			Config: &tls.Config{
				ServerName: u.Hostname(),
				MinVersion: tls.VersionTLS12,
			},
		}
		conn, err = tlsDialer.DialContext(ctx, "tcp", address)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() {
		_ = conn.Close()
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		cleanup()
		return nil, nil, err
	}
	key := base64.StdEncoding.EncodeToString(keyBytes)
	cleanToken := strings.NewReplacer("\r", "", "\n", "").Replace(strings.TrimSpace(token))
	var request strings.Builder
	request.WriteString("GET ")
	request.WriteString(path)
	request.WriteString(" HTTP/1.1\r\n")
	request.WriteString("Host: ")
	request.WriteString(host)
	request.WriteString("\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: ")
	request.WriteString(key)
	request.WriteString("\r\nSec-WebSocket-Version: 13\r\nUser-Agent: mote-cli\r\n")
	if cleanToken != "" {
		request.WriteString("Authorization: Bearer ")
		request.WriteString(cleanToken)
		request.WriteString("\r\n")
	}
	request.WriteString("\r\n")
	if _, err := io.WriteString(conn, request.String()); err != nil {
		cleanup()
		return nil, nil, err
	}

	reader := bufio.NewReader(conn)
	httpReq, _ := http.NewRequest(http.MethodGet, "http://localhost"+path, nil)
	resp, err := http.ReadResponse(reader, httpReq)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		status := resp.StatusCode
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		cleanup()
		upgradeErr := &WSUpgradeError{Status: status}
		var parsed struct {
			Error   string `json:"error"`
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		if json.Unmarshal(body, &parsed) == nil {
			upgradeErr.code = strings.TrimSpace(parsed.Code)
			if strings.TrimSpace(parsed.Message) != "" {
				upgradeErr.message = strings.TrimSpace(parsed.Message)
			} else if strings.TrimSpace(parsed.Error) != "" {
				upgradeErr.message = strings.TrimSpace(parsed.Error)
			}
		}
		return nil, nil, upgradeErr
	}
	expectedAccept := WSAcceptKey(key)
	if resp.Header.Get("Sec-WebSocket-Accept") != expectedAccept {
		_ = resp.Body.Close()
		cleanup()
		return nil, nil, errors.New("WebSocket RPC handshake returned an invalid Sec-WebSocket-Accept header")
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, reader, nil
}

func WSAcceptKey(key string) string {
	sum := sha1.Sum([]byte(key + wsWebSocketGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func WriteWSFrame(w io.Writer, opcode byte, payload []byte, masked bool) error {
	var header [14]byte
	header[0] = 0x80 | (opcode & 0x0f)
	offset := 2
	length := len(payload)
	maskBit := byte(0)
	if masked {
		maskBit = 0x80
	}
	switch {
	case length <= 125:
		header[1] = maskBit | byte(length)
	case length <= 0xffff:
		header[1] = maskBit | 126
		binary.BigEndian.PutUint16(header[2:4], uint16(length))
		offset = 4
	default:
		header[1] = maskBit | 127
		binary.BigEndian.PutUint64(header[2:10], uint64(length))
		offset = 10
	}
	if masked {
		var mask [4]byte
		if _, err := rand.Read(mask[:]); err != nil {
			return err
		}
		copy(header[offset:offset+4], mask[:])
		offset += 4
		headerCopy := append([]byte(nil), header[:offset]...)
		if _, err := w.Write(headerCopy); err != nil {
			return err
		}
		maskedPayload := make([]byte, length)
		for index := range payload {
			maskedPayload[index] = payload[index] ^ mask[index%4]
		}
		_, err := w.Write(maskedPayload)
		return err
	}
	headerCopy := append([]byte(nil), header[:offset]...)
	if _, err := w.Write(headerCopy); err != nil {
		return err
	}
	if length > 0 {
		_, err := w.Write(payload)
		return err
	}
	return nil
}

func ReadWSFrame(reader *bufio.Reader) (bool, byte, []byte, error) {
	var header [2]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return false, 0, nil, err
	}
	fin := header[0]&0x80 != 0
	opcode := header[0] & 0x0f
	masked := header[1]&0x80 != 0
	length := uint64(header[1] & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(reader, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(reader, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	if length > wsMaxMessageBytes {
		return false, 0, nil, fmt.Errorf("WebSocket frame too large: %d bytes", length)
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(reader, mask[:]); err != nil {
			return false, 0, nil, err
		}
	}
	payload := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(reader, payload); err != nil {
			return false, 0, nil, err
		}
	}
	if masked {
		for index := range payload {
			payload[index] ^= mask[index%4]
		}
	}
	return fin, opcode, payload, nil
}
