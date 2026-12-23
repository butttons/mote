package cli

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
	"strings"
	"sync"
	"time"

	"github.com/butttons/mote/apps/cli/internal/client"
)

const hotReloadWSGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// devHotReloadWSClient maintains a persistent masked WebSocket connection to
// /api/sessions/:id/hot-reload/ws so Wave 1 binary .dylib patches and Wave 2
// JSON literal patches incur zero per-edit TLS/HTTP handshake overhead.
type devHotReloadWSClient struct {
	host      client.Host
	sessionID string

	mu     sync.Mutex
	conn   net.Conn
	br     *bufio.Reader
	closed bool
	stopCh chan struct{}
}

func newDevHotReloadWSClient(host client.Host, sessionID string) *devHotReloadWSClient {
	c := &devHotReloadWSClient{
		host:      host,
		sessionID: sessionID,
		stopCh:    make(chan struct{}),
	}
	go c.keepAliveLoop()
	return c
}

func (c *devHotReloadWSClient) Preconnect() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.conn != nil {
		return
	}
	_ = c.dialLocked(5 * time.Second)
}

func (c *devHotReloadWSClient) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	close(c.stopCh)
	if c.conn != nil {
		_ = c.conn.Close()
		c.conn = nil
		c.br = nil
	}
	c.mu.Unlock()
}

func (c *devHotReloadWSClient) keepAliveLoop() {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-c.stopCh:
			return
		case <-ticker.C:
			c.mu.Lock()
			if c.closed {
				c.mu.Unlock()
				return
			}
			if c.conn != nil {
				if err := writeMaskedWSFrame(c.conn, client.WSOpcodePing, []byte("k"), 5*time.Second); err != nil {
					_ = c.conn.Close()
					c.conn = nil
					c.br = nil
				}
			}
			c.mu.Unlock()
		}
	}
}

func (c *devHotReloadWSClient) dialLocked(timeout time.Duration) error {
	rawBase := strings.TrimRight(strings.TrimSpace(c.host.URL), "/")
	u, err := url.Parse(rawBase)
	if err != nil || u.Host == "" {
		return fmt.Errorf("invalid host URL %q", c.host.URL)
	}
	isTLS := strings.EqualFold(u.Scheme, "https") || strings.EqualFold(u.Scheme, "wss")
	addr := u.Host
	if u.Port() == "" {
		if isTLS {
			addr = net.JoinHostPort(u.Hostname(), "443")
		} else {
			addr = net.JoinHostPort(u.Hostname(), "80")
		}
	}

	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 15 * time.Second}
	tcpConn, err := dialer.Dial("tcp", addr)
	if err != nil {
		return err
	}
	if tc, ok := tcpConn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(15 * time.Second)
	}
	var rawConn net.Conn = tcpConn
	if isTLS {
		tlsCfg := &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12}
		tlsConn := tls.Client(tcpConn, tlsCfg)
		hsCtx, cancel := context.WithTimeout(context.Background(), timeout)
		hsErr := tlsConn.HandshakeContext(hsCtx)
		cancel()
		if hsErr != nil {
			_ = tcpConn.Close()
			return hsErr
		}
		rawConn = tlsConn
	}

	var keyBytes [16]byte
	if _, err := rand.Read(keyBytes[:]); err != nil {
		_ = rawConn.Close()
		return err
	}
	secKey := base64.StdEncoding.EncodeToString(keyBytes[:])

	wsPath := strings.TrimRight(u.EscapedPath(), "/") + "/api/sessions/" + url.PathEscape(c.sessionID) + "/hot-reload/ws"
	var reqBuf strings.Builder
	fmt.Fprintf(&reqBuf, "GET %s HTTP/1.1\r\n", wsPath)
	fmt.Fprintf(&reqBuf, "Host: %s\r\n", u.Host)
	reqBuf.WriteString("Upgrade: websocket\r\n")
	reqBuf.WriteString("Connection: Upgrade\r\n")
	fmt.Fprintf(&reqBuf, "Sec-WebSocket-Key: %s\r\n", secKey)
	reqBuf.WriteString("Sec-WebSocket-Version: 13\r\n")
	if tok := strings.TrimSpace(c.host.Token); tok != "" {
		fmt.Fprintf(&reqBuf, "Authorization: Bearer %s\r\n", tok)
	}
	reqBuf.WriteString("\r\n")

	_ = rawConn.SetDeadline(time.Now().Add(timeout))
	if _, err := io.WriteString(rawConn, reqBuf.String()); err != nil {
		_ = rawConn.Close()
		return err
	}

	br := bufio.NewReaderSize(rawConn, 32*1024)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		_ = rawConn.Close()
		return err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		_ = rawConn.Close()
		return &client.WSUpgradeError{Status: resp.StatusCode}
	}
	expectedSum := sha1.Sum([]byte(secKey + hotReloadWSGUID))
	expectedAccept := base64.StdEncoding.EncodeToString(expectedSum[:])
	if strings.TrimSpace(resp.Header.Get("Sec-WebSocket-Accept")) != expectedAccept {
		_ = rawConn.Close()
		return errors.New("invalid Sec-WebSocket-Accept header")
	}

	_ = rawConn.SetDeadline(time.Time{})
	c.conn = rawConn
	c.br = br
	return nil
}

func (c *devHotReloadWSClient) roundTrip(opcode byte, framePayload []byte, timeout time.Duration) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, errors.New("hot-reload websocket closed")
	}

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if c.conn == nil {
			if err := c.dialLocked(timeout); err != nil {
				return nil, err
			}
		}
		if err := writeMaskedWSFrame(c.conn, opcode, framePayload, timeout); err != nil {
			_ = c.conn.Close()
			c.conn = nil
			c.br = nil
			lastErr = err
			continue
		}
		reply, err := readServerWSReply(c.conn, c.br, timeout)
		if err != nil {
			_ = c.conn.Close()
			c.conn = nil
			c.br = nil
			lastErr = err
			continue
		}
		return parseHotReloadWSReply(reply)
	}
	return nil, lastErr
}

func (c *devHotReloadWSClient) SendDylib(res *hotPatchResult, useGzip bool, timeout time.Duration) ([]byte, error) {
	encoding := "raw"
	payload := res.rawBytes
	if useGzip && len(res.gzipBytes) > 0 && len(res.gzipBytes) < len(res.rawBytes) {
		encoding = "gzip"
		payload = res.gzipBytes
	}
	hdrJSON, _ := json.Marshal(map[string]string{
		"type":     "dylib",
		"filename": res.filename,
		"encoding": encoding,
	})
	frame := make([]byte, 0, len(hdrJSON)+1+len(payload))
	frame = append(frame, hdrJSON...)
	frame = append(frame, '\n')
	frame = append(frame, payload...)
	return c.roundTrip(client.WSOpcodeBinary, frame, timeout)
}

func (c *devHotReloadWSClient) SendLiteralPatch(fileKey string, symbols []string, replacements []swiftLiteralReplacement, timeout time.Duration) ([]byte, error) {
	reqJSON, err := json.Marshal(map[string]any{
		"type":         "strpatch",
		"fileKey":      fileKey,
		"symbols":      symbols,
		"replacements": replacements,
	})
	if err != nil {
		return nil, err
	}
	return c.roundTrip(client.WSOpcodeText, reqJSON, timeout)
}

func parseHotReloadWSReply(raw []byte) ([]byte, error) {
	var envelope struct {
		OK     bool   `json:"ok"`
		Status int    `json:"status"`
		Code   string `json:"code"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil && !envelope.OK && (envelope.Error != "" || envelope.Code != "") {
		status := envelope.Status
		if status == 0 {
			status = 500
		}
		return nil, &client.APIRequestError{
			Status:  status,
			Code:    envelope.Code,
			Message: envelope.Error,
		}
	}
	return raw, nil
}

func writeMaskedWSFrame(conn net.Conn, opcode byte, payload []byte, timeout time.Duration) error {
	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	length := len(payload)
	buf := make([]byte, 0, 14+length)
	buf = append(buf, 0x80|(opcode&0x0f))
	switch {
	case length < 126:
		buf = append(buf, 0x80|byte(length))
	case length <= 0xffff:
		buf = append(buf, 0x80|126, byte(length>>8), byte(length))
	default:
		buf = append(buf, 0x80|127)
		var l8 [8]byte
		binary.BigEndian.PutUint64(l8[:], uint64(length))
		buf = append(buf, l8[:]...)
	}
	buf = append(buf, mask[:]...)
	start := len(buf)
	buf = append(buf, payload...)
	for i := 0; i < length; i++ {
		buf[start+i] ^= mask[i&3]
	}
	_ = conn.SetWriteDeadline(time.Now().Add(timeout))
	_, err := conn.Write(buf)
	return err
}

func readServerWSReply(conn net.Conn, br *bufio.Reader, timeout time.Duration) ([]byte, error) {
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	var fragBuf bytes.Buffer
	var inFrag bool
	for {
		var h [2]byte
		if _, err := io.ReadFull(br, h[:]); err != nil {
			return nil, err
		}
		fin := h[0]&0x80 != 0
		opcode := h[0] & 0x0f
		masked := h[1]&0x80 != 0
		length := int(h[1] & 0x7f)
		switch length {
		case 126:
			var l2 [2]byte
			if _, err := io.ReadFull(br, l2[:]); err != nil {
				return nil, err
			}
			length = int(binary.BigEndian.Uint16(l2[:]))
		case 127:
			var l8 [8]byte
			if _, err := io.ReadFull(br, l8[:]); err != nil {
				return nil, err
			}
			u := binary.BigEndian.Uint64(l8[:])
			if u > 64*1024*1024 {
				return nil, errors.New("ws frame exceeds max size")
			}
			length = int(u)
		}
		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(br, mask[:]); err != nil {
				return nil, err
			}
		}
		data := make([]byte, length)
		if length > 0 {
			if _, err := io.ReadFull(br, data); err != nil {
				return nil, err
			}
			if masked {
				for i := range data {
					data[i] ^= mask[i&3]
				}
			}
		}
		switch opcode {
		case client.WSOpcodePing:
			_ = writeMaskedWSFrame(conn, client.WSOpcodePong, data, timeout)
		case client.WSOpcodePong:
			continue
		case client.WSOpcodeClose:
			return nil, io.EOF
		case client.WSOpcodeText, client.WSOpcodeBinary:
			if fin && !inFrag {
				return data, nil
			}
			inFrag = true
			fragBuf.Write(data)
			if fin {
				return fragBuf.Bytes(), nil
			}
		case client.WSOpcodeContinuation:
			if !inFrag {
				return nil, errors.New("unexpected ws continuation")
			}
			fragBuf.Write(data)
			if fin {
				return fragBuf.Bytes(), nil
			}
		}
	}
}
