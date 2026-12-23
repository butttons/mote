package daemon

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	wsOpcodeContinuation byte = 0x0
	wsOpcodeText         byte = 0x1
	wsOpcodeBinary       byte = 0x2
	wsOpcodeClose        byte = 0x8
	wsOpcodePing         byte = 0x9
	wsOpcodePong         byte = 0xA

	wsMaxMessageBytes = 32 << 20
	wsGUID            = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
)

// WSSender is the interface used by the video/log hubs.
type WSSender interface {
	SendText(text string) bool
	SendBinary(data []byte) bool
	BufferedAmount() int64
	IsOpen() bool
	Close(code int, reason string)
	OnClose(fn func())
}

type wsConn struct {
	conn    net.Conn
	br      *bufio.Reader
	writeMu sync.Mutex
	closed  atomic.Bool
}

func wsAcceptKey(key string) string {
	sum := sha1.Sum([]byte(strings.TrimSpace(key) + wsGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func upgradeWebSocket(w http.ResponseWriter, r *http.Request) (*wsConn, error) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return nil, errors.New("missing Upgrade: websocket header")
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		return nil, errors.New("websocket hijack unsupported")
	}
	conn, rw, err := hijacker.Hijack()
	if err != nil {
		return nil, err
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	response := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + wsAcceptKey(key) + "\r\n\r\n"
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := rw.WriteString(response); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := rw.Flush(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	_ = conn.SetWriteDeadline(time.Time{})
	return &wsConn{conn: conn, br: rw.Reader}, nil
}

func (c *wsConn) closeConn() {
	if c.closed.Swap(true) {
		return
	}
	_ = c.conn.Close()
}

func (c *wsConn) writeFrame(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() {
		return io.ErrClosedPipe
	}
	length := len(payload)
	frame := make([]byte, 0, 10+length)
	frame = append(frame, 0x80|(opcode&0x0f))
	switch {
	case length < 126:
		frame = append(frame, byte(length))
	case length <= 0xffff:
		frame = append(frame, 126, byte(length>>8), byte(length))
	default:
		frame = append(frame, 127)
		var lenBuf [8]byte
		binary.BigEndian.PutUint64(lenBuf[:], uint64(length))
		frame = append(frame, lenBuf[:]...)
	}
	if length > 0 {
		frame = append(frame, payload...)
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := c.conn.Write(frame)
	return err
}

func (c *wsConn) readFrame() (bool, byte, []byte, error) {
	var first [2]byte
	if _, err := io.ReadFull(c.br, first[:]); err != nil {
		return false, 0, nil, err
	}
	fin := first[0]&0x80 != 0
	opcode := first[0] & 0x0f
	masked := first[1]&0x80 != 0
	length := int(first[1] & 0x7f)
	switch length {
	case 126:
		var buf [2]byte
		if _, err := io.ReadFull(c.br, buf[:]); err != nil {
			return false, 0, nil, err
		}
		length = int(binary.BigEndian.Uint16(buf[:]))
	case 127:
		var buf [8]byte
		if _, err := io.ReadFull(c.br, buf[:]); err != nil {
			return false, 0, nil, err
		}
		u := binary.BigEndian.Uint64(buf[:])
		if u > wsMaxMessageBytes {
			return false, 0, nil, errors.New("websocket frame too large")
		}
		length = int(u)
	}
	if length < 0 || length > wsMaxMessageBytes {
		return false, 0, nil, errors.New("websocket frame too large")
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(c.br, mask[:]); err != nil {
			return false, 0, nil, err
		}
	}
	payload := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(c.br, payload); err != nil {
			return false, 0, nil, err
		}
		if masked {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}
	}
	return fin, opcode, payload, nil
}

func encodeWSClosePayload(code int, reason string) []byte {
	payload := make([]byte, 2+len(reason))
	binary.BigEndian.PutUint16(payload[:2], uint16(code))
	copy(payload[2:], reason)
	return payload
}

// readMessage reads one complete text/binary message, answering control frames
// in place. It returns opcode 0 with errClose when the peer closes.
var errWSClose = errors.New("websocket closed")

func (c *wsConn) readMessage() (byte, []byte, error) {
	var fragmentedOpcode byte
	var buffer []byte
	for {
		fin, opcode, payload, err := c.readFrame()
		if err != nil {
			return 0, nil, err
		}
		switch opcode {
		case wsOpcodePing:
			_ = c.writeFrame(wsOpcodePong, payload)
			continue
		case wsOpcodePong:
			continue
		case wsOpcodeClose:
			_ = c.writeFrame(wsOpcodeClose, payload)
			return 0, nil, errWSClose
		case wsOpcodeText, wsOpcodeBinary:
			if fin {
				return opcode, payload, nil
			}
			fragmentedOpcode = opcode
			buffer = append([]byte{}, payload...)
		case wsOpcodeContinuation:
			if fragmentedOpcode == 0 {
				return 0, nil, errors.New("unexpected continuation frame")
			}
			if len(buffer)+len(payload) > wsMaxMessageBytes {
				return 0, nil, errors.New("websocket message too large")
			}
			buffer = append(buffer, payload...)
			if fin {
				opcode := fragmentedOpcode
				data := buffer
				return opcode, data, nil
			}
		default:
			// Unknown opcode; ignore.
		}
	}
}

type wsOutMessage struct {
	opcode  byte
	payload []byte
}

type wsClient struct {
	conn *wsConn

	mu         sync.Mutex
	cond       *sync.Cond
	ctrlQueue  []wsOutMessage
	queue      []wsOutMessage
	queued     int64
	closing    bool
	closed     bool
	closeOnce  sync.Once
	onClose    []func()
	writeDone  chan struct{}
}

func newWSClient(conn *wsConn) *wsClient {
	client := &wsClient{conn: conn, writeDone: make(chan struct{})}
	client.cond = sync.NewCond(&client.mu)
	go client.writeLoop()
	return client
}

func (c *wsClient) writeLoop() {
	defer close(c.writeDone)
	defer c.conn.closeConn()
	for {
		c.mu.Lock()
		for len(c.ctrlQueue) == 0 && len(c.queue) == 0 && !c.closing && !c.closed {
			c.cond.Wait()
		}
		if len(c.ctrlQueue) == 0 && len(c.queue) == 0 && (c.closing || c.closed) {
			c.mu.Unlock()
			break
		}
		var msg wsOutMessage
		if len(c.ctrlQueue) > 0 {
			msg = c.ctrlQueue[0]
			c.ctrlQueue = c.ctrlQueue[1:]
		} else {
			msg = c.queue[0]
			c.queue = c.queue[1:]
		}
		c.mu.Unlock()
		err := c.conn.writeFrame(msg.opcode, msg.payload)
		c.mu.Lock()
		c.queued -= int64(len(msg.payload))
		if c.queued < 0 {
			c.queued = 0
		}
		if msg.opcode == wsOpcodeClose {
			c.closed = true
		}
		if err != nil {
			c.closed = true
		}
		c.cond.Broadcast()
		c.mu.Unlock()
		if err != nil || msg.opcode == wsOpcodeClose {
			break
		}
	}
	c.mu.Lock()
	c.closed = true
	callbacks := append([]func(){}, c.onClose...)
	c.onClose = nil
	c.mu.Unlock()
	c.conn.closeConn()
	for _, fn := range callbacks {
		func() {
			defer func() { _ = recover() }()
			fn()
		}()
	}
}

func (c *wsClient) enqueuePriority(opcode byte, payload []byte) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.closing {
		return false
	}
	copyPayload := append([]byte{}, payload...)
	c.ctrlQueue = append(c.ctrlQueue, wsOutMessage{opcode: opcode, payload: copyPayload})
	c.queued += int64(len(copyPayload))
	c.cond.Signal()
	return true
}

func (c *wsClient) enqueue(opcode byte, payload []byte) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.closing {
		return false
	}
	copyPayload := append([]byte{}, payload...)
	c.queue = append(c.queue, wsOutMessage{opcode: opcode, payload: copyPayload})
	c.queued += int64(len(copyPayload))
	c.cond.Signal()
	return true
}

func (c *wsClient) SendText(text string) bool {
	return c.enqueuePriority(wsOpcodeText, []byte(text))
}

func (c *wsClient) SendBinary(data []byte) bool {
	return c.enqueue(wsOpcodeBinary, data)
}

func (c *wsClient) BufferedAmount() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.queued
}

func (c *wsClient) IsOpen() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.closed && !c.closing
}

func (c *wsClient) OnClose(fn func()) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		fn()
		return
	}
	c.onClose = append(c.onClose, fn)
	c.mu.Unlock()
}

func (c *wsClient) Close(code int, reason string) {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return
		}
		c.closing = true
		payload := encodeWSClosePayload(code, reason)
		c.queue = append(c.queue, wsOutMessage{opcode: wsOpcodeClose, payload: payload})
		c.queued += int64(len(payload))
		c.cond.Broadcast()
		c.mu.Unlock()
	})
}

func (c *wsClient) Terminate() {
	c.mu.Lock()
	c.closed = true
	c.closing = true
	c.cond.Broadcast()
	c.mu.Unlock()
	c.conn.closeConn()
}

func (c *wsClient) SendPong(payload []byte) {
	_ = c.conn.writeFrame(wsOpcodePong, payload)
}

var _ = fmt.Sprintf
