package daemon

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"time"
)

type cdpTarget struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	Title                string `json:"title"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

// EvalWebJS evaluates JavaScript in the active web view of a running session.
func (s *SessionManager) EvalWebJS(ctx context.Context, id, expression string) (*WebEvalResult, *ApiError) {
	if strings.TrimSpace(expression) == "" {
		return nil, NewApiError(400, "INVALID_REQUEST", `"expression" must be a non-empty string.`, nil)
	}
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	if record.state.status != "running" && record.state.status != "idle" {
		status := record.state.status
		s.mu.Unlock()
		return nil, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", id, status), nil)
	}
	state := record.state
	s.mu.Unlock()

	var (
		res *WebEvalResult
		err error
	)
	switch state.platform {
	case "ios":
		target := state.udid
		if target == "" {
			target = state.deviceID
		}
		res, err = EvalIosWebJS(ctx, target, expression)
	case "android":
		target := state.serial
		if target == "" {
			target = state.deviceID
		}
		res, err = EvalAndroidWebJS(ctx, target, expression)
	default:
		return nil, NewApiError(400, "UNSUPPORTED_PLATFORM", fmt.Sprintf("web eval is not supported on platform %q", state.platform), nil)
	}
	if err != nil {
		return nil, NewApiError(502, "WEB_EVAL_FAILED", err.Error(), nil)
	}
	return res, nil
}

// EvalAndroidWebJS evaluates a JavaScript expression in the active Chrome tab
// on an Android emulator/device via adb forward + Chrome DevTools Protocol.
func EvalAndroidWebJS(ctx context.Context, serial, expression string) (*WebEvalResult, error) {
	if serial == "" {
		return nil, errors.New("android cdp: empty serial")
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}

	fwdCmd := exec.CommandContext(ctx, "adb", "-s", serial, "forward", "tcp:0", "localabstract:chrome_devtools_remote")
	out, err := fwdCmd.Output()
	if err != nil {
		return nil, fmt.Errorf("adb forward chrome_devtools_remote: %w", err)
	}
	port := strings.TrimSpace(string(out))
	if port == "" {
		return nil, errors.New("adb forward returned empty port")
	}
	defer func() {
		rmCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = exec.CommandContext(rmCtx, "adb", "-s", serial, "forward", "--remove", "tcp:"+port).Run()
	}()

	return evalAndroidWebJSFromEndpoint(ctx, "http://127.0.0.1:"+port, expression)
}

func evalAndroidWebJSFromEndpoint(ctx context.Context, httpBase, expression string) (*WebEvalResult, error) {
	jsonURL := strings.TrimRight(httpBase, "/") + "/json"
	client := &http.Client{Timeout: 5 * time.Second}
	var resp *http.Response
	var err error
	const maxAttempts = 5 // 1 initial attempt + up to 4 retries
	for attempt := 0; attempt < maxAttempts; attempt++ {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, jsonURL, nil)
		if reqErr != nil {
			return nil, reqErr
		}
		resp, err = client.Do(req)
		if err == nil {
			break
		}
		if attempt == maxAttempts-1 || ctx.Err() != nil {
			return nil, fmt.Errorf("cdp /json: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("cdp /json: %w", err)
		case <-time.After(200 * time.Millisecond):
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("cdp /json: unexpected status %d", resp.StatusCode)
	}

	var targets []cdpTarget
	if err := json.NewDecoder(resp.Body).Decode(&targets); err != nil {
		return nil, fmt.Errorf("cdp /json decode: %w", err)
	}
	wsURL := ""
	for _, t := range targets {
		if t.Type == "page" && strings.TrimSpace(t.WebSocketDebuggerURL) != "" {
			wsURL = t.WebSocketDebuggerURL
			break
		}
	}
	if wsURL == "" {
		return nil, errors.New("cdp: no page target with webSocketDebuggerUrl found")
	}

	conn, br, err := dialWebSocket(ctx, wsURL)
	if err != nil {
		return nil, fmt.Errorf("cdp ws dial: %w", err)
	}
	defer conn.Close()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	payload, err := json.Marshal(map[string]any{
		"id":     1,
		"method": "Runtime.evaluate",
		"params": map[string]any{
			"expression":    expression,
			"returnByValue": true,
			"awaitPromise":  true,
		},
	})
	if err != nil {
		return nil, err
	}
	if err := writeWSClientFrame(conn, 0x1, payload); err != nil {
		return nil, fmt.Errorf("cdp ws write: %w", err)
	}

	for {
		opcode, data, err := readWSServerFrame(br)
		if err != nil {
			return nil, fmt.Errorf("cdp ws read: %w", err)
		}
		switch opcode {
		case 0x8: // close
			return nil, errors.New("cdp ws closed before response")
		case 0x9: // ping -> pong
			_ = writeWSClientFrame(conn, 0xA, data)
			continue
		case 0x1, 0x2: // text / binary
			var rpc map[string]any
			if err := json.Unmarshal(data, &rpc); err != nil {
				continue
			}
			if idNum, ok := rpc["id"].(float64); !ok || int(idNum) != 1 {
				continue
			}
			return parseWebEvalRPC(rpc), nil
		}
	}
}

// ---------------------------------------------------------------------------
// Minimal pure-Go stdlib RFC 6455 WebSocket client

func dialWebSocket(ctx context.Context, rawURL string) (net.Conn, *bufio.Reader, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, nil, err
	}
	host := u.Host
	if u.Port() == "" {
		if u.Scheme == "wss" {
			host += ":443"
		} else {
			host += ":80"
		}
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	var keyBytes [16]byte
	if _, err := rand.Read(keyBytes[:]); err != nil {
		conn.Close()
		return nil, nil, err
	}
	wsKey := base64.StdEncoding.EncodeToString(keyBytes[:])

	path := u.RequestURI()
	if path == "" {
		path = "/"
	}
	handshake := fmt.Sprintf(
		"GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		path, u.Host, wsKey,
	)
	if _, err := io.WriteString(conn, handshake); err != nil {
		conn.Close()
		return nil, nil, err
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		conn.Close()
		return nil, nil, fmt.Errorf("ws upgrade failed: HTTP %d", resp.StatusCode)
	}
	sum := sha1.Sum([]byte(wsKey + wsGUID))
	expectedAccept := base64.StdEncoding.EncodeToString(sum[:])
	if resp.Header.Get("Sec-WebSocket-Accept") != expectedAccept {
		conn.Close()
		return nil, nil, errors.New("ws upgrade failed: invalid Sec-WebSocket-Accept")
	}
	return conn, br, nil
}

func writeWSClientFrame(w io.Writer, opcode byte, payload []byte) error {
	var hdr [14]byte
	hdr[0] = 0x80 | (opcode & 0x0f) // FIN=1
	n := len(payload)
	idx := 2
	switch {
	case n < 126:
		hdr[1] = 0x80 | byte(n) // MASK=1
	case n <= 0xffff:
		hdr[1] = 0x80 | 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		idx = 4
	default:
		hdr[1] = 0x80 | 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		idx = 10
	}
	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	copy(hdr[idx:idx+4], mask[:])
	idx += 4

	masked := make([]byte, n)
	for i := 0; i < n; i++ {
		masked[i] = payload[i] ^ mask[i&3]
	}
	if _, err := w.Write(hdr[:idx]); err != nil {
		return err
	}
	_, err := w.Write(masked)
	return err
}

func readWSServerFrame(r *bufio.Reader) (byte, []byte, error) {
	var fullPayload []byte
	var msgOpcode byte
	for {
		var hdr [2]byte
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return 0, nil, err
		}
		fin := (hdr[0] & 0x80) != 0
		opcode := hdr[0] & 0x0f
		masked := (hdr[1] & 0x80) != 0
		length := int64(hdr[1] & 0x7f)
		switch length {
		case 126:
			var ext [2]byte
			if _, err := io.ReadFull(r, ext[:]); err != nil {
				return 0, nil, err
			}
			length = int64(binary.BigEndian.Uint16(ext[:]))
		case 127:
			var ext [8]byte
			if _, err := io.ReadFull(r, ext[:]); err != nil {
				return 0, nil, err
			}
			length = int64(binary.BigEndian.Uint64(ext[:]))
		}
		if length < 0 || length > maxPlistFrameSize {
			return 0, nil, fmt.Errorf("ws frame too large: %d", length)
		}
		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(r, mask[:]); err != nil {
				return 0, nil, err
			}
		}
		chunk := make([]byte, length)
		if _, err := io.ReadFull(r, chunk); err != nil {
			return 0, nil, err
		}
		if masked {
			for i := range chunk {
				chunk[i] ^= mask[i&3]
			}
		}
		if opcode >= 0x8 { // control frames can be interleaved
			return opcode, chunk, nil
		}
		if opcode != 0 {
			msgOpcode = opcode
		}
		fullPayload = append(fullPayload, chunk...)
		if fin {
			return msgOpcode, fullPayload, nil
		}
	}
}
