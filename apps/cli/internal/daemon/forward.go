package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/butttons/mote/apps/cli/internal/forward"
)

const (
	// DefaultMaxForwardPortsPerSession limits how many remote ports a single tunnel can bind.
	DefaultMaxForwardPortsPerSession = 8
	// DefaultMaxForwardStreamsPerTunnel limits concurrent proxied TCP connections per tunnel.
	DefaultMaxForwardStreamsPerTunnel = forward.DefaultMaxStreams
	forwardHandshakeTimeout           = 10 * time.Second
)

// AdbReverser manages `adb -s <serial> reverse` entries for Android sessions.
// Injected via ServerOptions.AdbReverser in tests so no emulator is required.
type AdbReverser interface {
	Reverse(serial string, remotePort int) error
	RemoveReverse(serial string, remotePort int) error
}

type execAdbReverser struct {
	config *Config
	runner CommandRunner
}

func (a *execAdbReverser) Reverse(serial string, remotePort int) error {
	if strings.TrimSpace(serial) == "" {
		return errors.New("android device serial is empty")
	}
	adbBin := resolveAdbBinary(a.runner, a.config)
	if adbBin == "" {
		return errors.New("adb binary not found")
	}
	spec := "tcp:" + strconv.Itoa(remotePort)
	_, err := a.runner.Run(adbBin, []string{"-s", serial, "reverse", spec, spec}, CommandOptions{
		TimeoutMs: 10000,
	})
	return err
}

func (a *execAdbReverser) RemoveReverse(serial string, remotePort int) error {
	if strings.TrimSpace(serial) == "" {
		return nil
	}
	adbBin := resolveAdbBinary(a.runner, a.config)
	if adbBin == "" {
		return nil
	}
	spec := "tcp:" + strconv.Itoa(remotePort)
	_, err := a.runner.Run(adbBin, []string{"-s", serial, "reverse", "--remove", spec}, CommandOptions{
		TimeoutMs:    10000,
		AllowFailure: true,
	})
	return err
}

type forwardHub struct {
	config   *Config
	reverser AdbReverser

	maxPorts   int
	maxStreams int
	idleTime   time.Duration
	pingEvery  time.Duration

	mu      sync.Mutex
	tunnels map[string]map[*forwardTunnel]bool
}

func newForwardHub(config *Config, runner CommandRunner, reverser AdbReverser) *forwardHub {
	if reverser == nil {
		if runner == nil {
			runner = NewExecCommandRunner()
		}
		reverser = &execAdbReverser{config: config, runner: runner}
	}
	return &forwardHub{
		config:     config,
		reverser:   reverser,
		maxPorts:   DefaultMaxForwardPortsPerSession,
		maxStreams: DefaultMaxForwardStreamsPerTunnel,
		idleTime:   forward.DefaultIdleStreamTimeout,
		pingEvery:  forward.DefaultPingInterval,
		tunnels:    make(map[string]map[*forwardTunnel]bool),
	}
}

func (h *forwardHub) register(sessionID string, t *forwardTunnel) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.tunnels[sessionID] == nil {
		h.tunnels[sessionID] = make(map[*forwardTunnel]bool)
	}
	h.tunnels[sessionID][t] = true
}

func (h *forwardHub) unregister(sessionID string, t *forwardTunnel) {
	h.mu.Lock()
	defer h.mu.Unlock()
	set := h.tunnels[sessionID]
	if set == nil {
		return
	}
	delete(set, t)
	if len(set) == 0 {
		delete(h.tunnels, sessionID)
	}
}

func (h *forwardHub) StopSession(sessionID string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	set := h.tunnels[sessionID]
	delete(h.tunnels, sessionID)
	tunnels := make([]*forwardTunnel, 0, len(set))
	for t := range set {
		tunnels = append(tunnels, t)
	}
	h.mu.Unlock()
	for _, t := range tunnels {
		t.Close()
	}
}

func (h *forwardHub) CloseAll() {
	if h == nil {
		return
	}
	h.mu.Lock()
	var tunnels []*forwardTunnel
	for sessionID, set := range h.tunnels {
		for t := range set {
			tunnels = append(tunnels, t)
		}
		delete(h.tunnels, sessionID)
	}
	h.mu.Unlock()
	for _, t := range tunnels {
		t.Close()
	}
}

type forwardTunnel struct {
	sessionID string
	platform  string
	serial    string
	hub       *forwardHub
	conn      *wsConn
	mux       *forward.Mux
	listeners []net.Listener
	reversed  []int
	closeOnce sync.Once
	done      chan struct{}
}

func (t *forwardTunnel) Close() {
	t.closeOnce.Do(func() {
		close(t.done)
		if t.hub != nil {
			t.hub.unregister(t.sessionID, t)
		}
		if t.mux != nil {
			t.mux.Close()
		}
		for _, ln := range t.listeners {
			_ = ln.Close()
		}
		if t.platform == "android" && t.hub != nil && t.hub.reverser != nil {
			for _, port := range t.reversed {
				_ = t.hub.reverser.RemoveReverse(t.serial, port)
			}
		}
		if t.conn != nil {
			_ = t.conn.writeFrame(wsOpcodeClose, encodeWSClosePayload(1000, "tunnel closed"))
			t.conn.closeConn()
		}
	})
}

func isAddrInUse(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE)
}

func sendForwardError(conn *wsConn, code, message string, port int) {
	payload, err := json.Marshal(forward.ErrorResponse{
		Type:    forward.MsgTypeError,
		Code:    code,
		Message: message,
		Port:    port,
	})
	if err == nil {
		_ = conn.writeFrame(wsOpcodeText, payload)
	}
}

func (s *daemonServer) handleForwardWS(w http.ResponseWriter, r *http.Request, sessionID string) {
	if !s.config.ForwardEnabled {
		writeAPIError(w, NewApiError(403, forward.ErrCodeForwardDisabled, "Port forwarding is disabled on this host.", nil), s.cors)
		return
	}
	session, apiErr := s.manager.GetSession(sessionID)
	if apiErr != nil {
		writeAPIError(w, apiErr, s.cors)
		return
	}
	if session.Status != "running" && session.Status != "idle" {
		writeAPIError(w, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", sessionID, session.Status), nil), s.cors)
		return
	}
	conn, err := upgradeWebSocket(w, r)
	if err != nil {
		return
	}
	defer conn.closeConn()

	// Read initial forward.init control frame.
	_ = conn.conn.SetReadDeadline(time.Now().Add(forwardHandshakeTimeout))
	opcode, payload, err := conn.readMessage()
	_ = conn.conn.SetReadDeadline(time.Time{})
	if err != nil {
		return
	}
	if opcode != wsOpcodeText {
		sendForwardError(conn, forward.ErrCodeInvalidRequest, "First frame must be a JSON forward.init text message.", 0)
		return
	}
	var initReq forward.InitRequest
	if err := json.Unmarshal(payload, &initReq); err != nil || initReq.Type != forward.MsgTypeInit {
		sendForwardError(conn, forward.ErrCodeInvalidRequest, "Expected valid forward.init JSON message.", 0)
		return
	}
	if err := forward.ValidatePortMappings(initReq.Ports, s.forwardHub.maxPorts); err != nil {
		code := forward.ErrCodeInvalidRequest
		if strings.Contains(err.Error(), "too many ports") {
			code = forward.ErrCodeLimitExceeded
		}
		sendForwardError(conn, code, err.Error(), 0)
		return
	}

	// Bind loopback-only listeners (127.0.0.1) for each requested mapping.
	listeners := make([]net.Listener, 0, len(initReq.Ports))
	mappings := make([]forward.ReadyMapping, 0, len(initReq.Ports))
	cleanupListeners := func() {
		for _, ln := range listeners {
			_ = ln.Close()
		}
	}
	for _, spec := range initReq.Ports {
		addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(spec.RemotePort))
		ln, listenErr := net.Listen("tcp", addr)
		autoPicked := false
		if listenErr != nil {
			if isAddrInUse(listenErr) && initReq.AutoPort {
				ln, listenErr = net.Listen("tcp", "127.0.0.1:0")
				autoPicked = true
			} else if isAddrInUse(listenErr) {
				cleanupListeners()
				sendForwardError(conn, forward.ErrCodePortInUse, fmt.Sprintf("Host loopback port %d is already in use.", spec.RemotePort), spec.RemotePort)
				_ = conn.writeFrame(wsOpcodeClose, encodeWSClosePayload(4009, forward.ErrCodePortInUse))
				return
			}
			if listenErr != nil {
				cleanupListeners()
				sendForwardError(conn, forward.ErrCodePortInUse, fmt.Sprintf("Failed to bind 127.0.0.1:%d: %v", spec.RemotePort, listenErr), spec.RemotePort)
				return
			}
		}
		boundPort := ln.Addr().(*net.TCPAddr).Port
		listeners = append(listeners, ln)
		mappings = append(mappings, forward.ReadyMapping{
			LocalPort:  spec.LocalPort,
			RemotePort: boundPort,
			Addr:       net.JoinHostPort("127.0.0.1", strconv.Itoa(boundPort)),
			AutoPicked: autoPicked || spec.RemotePort == 0,
		})
	}

	// On Android, mirror each bound loopback port into the emulator via `adb reverse`.
	var reversed []int
	serial := session.Device.UDID
	if session.Platform == "android" {
		for _, m := range mappings {
			if revErr := s.forwardHub.reverser.Reverse(serial, m.RemotePort); revErr != nil {
				for _, prev := range reversed {
					_ = s.forwardHub.reverser.RemoveReverse(serial, prev)
				}
				cleanupListeners()
				sendForwardError(conn, forward.ErrCodeAdbReverseFailed, fmt.Sprintf("adb reverse tcp:%d failed: %v", m.RemotePort, revErr), m.RemotePort)
				return
			}
			reversed = append(reversed, m.RemotePort)
		}
	}

	tunnel := &forwardTunnel{
		sessionID: sessionID,
		platform:  session.Platform,
		serial:    serial,
		hub:       s.forwardHub,
		conn:      conn,
		listeners: listeners,
		reversed:  reversed,
		done:      make(chan struct{}),
	}
	tunnel.mux = forward.NewMux(forward.MuxConfig{
		Send: func(frame []byte) error {
			return conn.writeFrame(wsOpcodeBinary, frame)
		},
		MaxStreams:   s.forwardHub.maxStreams,
		IdleTimeout:  s.forwardHub.idleTime,
		PingInterval: s.forwardHub.pingEvery,
		OnClose: func() {
			go tunnel.Close()
		},
	})

	// Register before re-checking status so a concurrent StopSession cannot miss teardown.
	s.forwardHub.register(sessionID, tunnel)
	defer tunnel.Close()

	if current, checkErr := s.manager.GetSession(sessionID); checkErr != nil || (current.Status != "running" && current.Status != "idle") {
		return
	}

	readyPayload, err := json.Marshal(forward.ReadyResponse{
		Type:     forward.MsgTypeReady,
		Platform: session.Platform,
		Mappings: mappings,
	})
	if err != nil {
		return
	}
	if err := conn.writeFrame(wsOpcodeText, readyPayload); err != nil {
		return
	}

	tunnel.mux.Start()

	// Start accept loops for every bound loopback listener.
	for i, ln := range listeners {
		remotePort := uint16(mappings[i].RemotePort)
		go func(l net.Listener, port uint16) {
			for {
				tcpConn, acceptErr := l.Accept()
				if acceptErr != nil {
					return
				}
				if err := tunnel.mux.AcceptConn(tcpConn, port); err != nil {
					_ = tcpConn.Close()
				}
			}
		}(ln, remotePort)
	}

	// Read loop: dispatch incoming binary frames to the mux until disconnect or teardown.
	for {
		op, msg, readErr := conn.readMessage()
		if readErr != nil {
			return
		}
		if op != wsOpcodeBinary {
			continue
		}
		if err := tunnel.mux.HandleFrame(msg); err != nil {
			sendForwardError(conn, forward.ErrCodeInvalidRequest, err.Error(), 0)
			return
		}
	}
}
