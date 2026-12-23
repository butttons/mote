package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"net"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/butttons/mote/apps/cli/internal/forward"
)

type forwardReadyEvent struct {
	Event     string                 `json:"event"`
	SessionID string                 `json:"sessionId"`
	Host      string                 `json:"host,omitempty"`
	Platform  string                 `json:"platform,omitempty"`
	Mappings  []forward.ReadyMapping `json:"mappings"`
	ExpoURL   string                 `json:"expoUrl,omitempty"`
}

func buildExpoDevClientURL(scheme string, remotePort int) string {
	s := strings.TrimSuffix(strings.TrimSpace(scheme), "://")
	target := fmt.Sprintf("http://127.0.0.1:%d", remotePort)
	return fmt.Sprintf("%s://expo-development-client/?url=%s", s, url.QueryEscape(target))
}

func resolveForwardSession(explicit string, hosts []client.Host, getenv func(string) string) (string, client.Host, error) {
	id := strings.TrimSpace(explicit)
	if id == "" {
		id = strings.TrimSpace(getenv("MOTE_SESSION"))
	}
	if id != "" {
		host, _, err := client.RequestOnHosts(hosts, "GET", id, "", nil, 20_000)
		if err != nil {
			return "", client.Host{}, err
		}
		return id, host, nil
	}
	type foundSession struct {
		host    client.Host
		session client.Session
	}
	var active []foundSession
	var lastErr error
	reachable := 0
	for _, host := range hosts {
		raw, err := client.RequestJSON("GET", strings.TrimRight(host.URL, "/")+"/api/sessions", nil, 20_000, host.Token)
		if err != nil {
			lastErr = err
			continue
		}
		var sessions []client.Session
		if err := json.Unmarshal(raw, &sessions); err != nil {
			lastErr = fmt.Errorf("invalid sessions response from %s: %v", host.URL, err)
			continue
		}
		reachable++
		for _, session := range sessions {
			if session.Status == "running" || session.Status == "idle" {
				active = append(active, foundSession{host: host, session: session})
			}
		}
	}
	if reachable == 0 {
		if lastErr != nil {
			return "", client.Host{}, lastErr
		}
		return "", client.Host{}, fmt.Errorf("No active sessions found and no hosts are reachable.")
	}
	if len(active) == 1 {
		return active[0].session.ID, active[0].host, nil
	}
	if len(active) == 0 {
		return "", client.Host{}, fmt.Errorf(`No active sessions found. Lease one with "mote lease --platform ios" or pass <sessionId> / set MOTE_SESSION.`)
	}
	labels := make([]string, 0, len(active))
	for _, item := range active {
		label := item.session.ID
		if item.session.Name != nil && strings.TrimSpace(*item.session.Name) != "" {
			label += " (" + strings.TrimSpace(*item.session.Name) + ")"
		}
		labels = append(labels, label)
	}
	return "", client.Host{}, fmt.Errorf("Multiple active sessions found: %s. Pass <sessionId> or set MOTE_SESSION.", strings.Join(labels, ", "))
}

func runForward(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runForwardWithContext(ctx, args, getenv, stdout, stderr)
}

func runForwardWithContext(ctx context.Context, args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	outputFormat, formatErr := resolveOutputFormat(args, formatHuman)
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	autoPort := args.truthyFlag("auto-port")
	expoScheme, hasExpoURL := args.stringFlag("print-expo-url")
	if hasExpoURL && strings.TrimSpace(expoScheme) == "" {
		return fail(stderr, "--print-expo-url requires a URL scheme (e.g. exp+myapp).")
	}
	explicitSession, portArgs := splitOptionalActionSession(args.Positionals, getenv)
	if len(portArgs) == 0 {
		return fail(stderr, "at least one port mapping is required. Usage: mote forward [sessionId] <port...> [--host <name|url>] [--auto-port] [--json]")
	}
	specs, err := forward.ParsePortSpecs(portArgs, autoPort)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	hosts, err := selectHosts(args, getenv)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	sessionID, host, resolveErr := resolveForwardSession(explicitSession, hosts, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}

	u, err := url.Parse(host.URL)
	if err != nil {
		return fail(stderr, "invalid host URL %q: %v", host.URL, err)
	}
	wsPath := strings.TrimRight(u.EscapedPath(), "/") + "/api/sessions/" + url.PathEscape(sessionID) + "/forward"
	conn, reader, err := client.DialWSPath(host.URL, wsPath, host.Token, 10*time.Second)
	if err != nil {
		var upgradeErr *client.WSUpgradeError
		if errors.As(err, &upgradeErr) {
			if upgradeErr.Status == 401 || upgradeErr.Status == 403 {
				fmt.Fprintf(stderr, "Error: %s\n", upgradeErr.Error())
				return client.ExitUnreachable
			}
			return fail(stderr, "%s", upgradeErr.Error())
		}
		return client.FailError(stderr, &client.UnreachableError{Message: fmt.Sprintf("cannot reach mote daemon at %s: %v", host.URL, err)})
	}
	var writeMu sync.Mutex
	var closeOnce sync.Once
	closeWS := func() {
		closeOnce.Do(func() {
			writeMu.Lock()
			_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			_ = client.WriteWSFrame(conn, client.WSOpcodeClose, []byte{0x03, 0xe8}, true)
			writeMu.Unlock()
			_ = conn.Close()
		})
	}
	defer closeWS()

	writeFrame := func(opcode byte, payload []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		err := client.WriteWSFrame(conn, opcode, payload, true)
		_ = conn.SetWriteDeadline(time.Time{})
		return err
	}

	initBytes, err := json.Marshal(forward.InitRequest{
		Type:     forward.MsgTypeInit,
		Ports:    specs,
		AutoPort: autoPort,
	})
	if err != nil {
		return fail(stderr, "failed to encode forward request: %v", err)
	}
	if err := writeFrame(client.WSOpcodeText, initBytes); err != nil {
		return client.FailError(stderr, &client.UnreachableError{Message: fmt.Sprintf("failed to send forward request: %v", err)})
	}

	// Read forward.ready or forward.error handshake reply.
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	var ready forward.ReadyResponse
	var frag bytes.Buffer
	var fragOp byte
	for {
		fin, op, payload, readErr := client.ReadWSFrame(reader)
		if readErr != nil {
			return client.FailError(stderr, &client.UnreachableError{Message: fmt.Sprintf("forward handshake failed: %v", readErr)})
		}
		switch op {
		case client.WSOpcodePing:
			_ = writeFrame(client.WSOpcodePong, payload)
			continue
		case client.WSOpcodePong:
			continue
		case client.WSOpcodeClose:
			return fail(stderr, "forward tunnel closed by host before becoming ready")
		case client.WSOpcodeText:
			if !fin {
				fragOp = op
				frag.Reset()
				frag.Write(payload)
				continue
			}
		case client.WSOpcodeContinuation:
			if fragOp == 0 {
				return fail(stderr, "unexpected continuation frame during forward handshake")
			}
			frag.Write(payload)
			if !fin {
				continue
			}
			payload = append([]byte(nil), frag.Bytes()...)
			fragOp = 0
		default:
			continue
		}
		var header struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(payload, &header) != nil {
			return fail(stderr, "invalid forward handshake message from host")
		}
		if header.Type == forward.MsgTypeError {
			var errResp forward.ErrorResponse
			_ = json.Unmarshal(payload, &errResp)
			if errResp.Code == forward.ErrCodeForwardDisabled {
				fmt.Fprintf(stderr, "Error: %s (%s)\n", errResp.Message, errResp.Code)
				return client.ExitUnreachable
			}
			if errResp.Code != "" {
				return fail(stderr, "%s (%s)", errResp.Message, errResp.Code)
			}
			return fail(stderr, "%s", errResp.Message)
		}
		if header.Type == forward.MsgTypeReady {
			if err := json.Unmarshal(payload, &ready); err != nil {
				return fail(stderr, "invalid forward.ready payload: %v", err)
			}
			break
		}
	}
	_ = conn.SetReadDeadline(time.Time{})

	// Map bound remote port -> developer local port for OPEN handling.
	remoteToLocal := make(map[uint16]int, len(ready.Mappings))
	for _, m := range ready.Mappings {
		remoteToLocal[uint16(m.RemotePort)] = m.LocalPort
	}

	mux := forward.NewMux(forward.MuxConfig{
		Send: func(frame []byte) error {
			return writeFrame(client.WSOpcodeBinary, frame)
		},
		PingInterval: forward.DefaultPingInterval,
		OnOpen: func(streamID uint32, remotePort uint16) (net.Conn, error) {
			localPort, ok := remoteToLocal[remotePort]
			if !ok {
				return nil, fmt.Errorf("unmapped remote port %d", remotePort)
			}
			dialer := &net.Dialer{Timeout: 5 * time.Second}
			return dialer.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(localPort)))
		},
		OnClose: func() {
			closeWS()
		},
	})
	defer mux.Close()
	mux.Start()

	// Emit startup mappings immediately.
	expoURL := ""
	if hasExpoURL && len(ready.Mappings) > 0 {
		expoURL = buildExpoDevClientURL(expoScheme, ready.Mappings[0].RemotePort)
	}
	if outputFormat == formatJSON {
		ev := forwardReadyEvent{
			Event:     "ready",
			SessionID: sessionID,
			Host:      host.URL,
			Platform:  ready.Platform,
			Mappings:  ready.Mappings,
			ExpoURL:   expoURL,
		}
		line, _ := json.Marshal(ev)
		fmt.Fprintln(stdout, string(line))
	} else {
		for _, m := range ready.Mappings {
			suffix := ""
			if m.AutoPicked {
				suffix = " (auto-picked)"
			}
			fmt.Fprintf(stdout, "127.0.0.1:%d <- device 127.0.0.1:%d%s\n", m.LocalPort, m.RemotePort, suffix)
		}
		if expoURL != "" {
			fmt.Fprintf(stdout, "Expo URL: %s\n", expoURL)
		}
	}
	if flusher, ok := stdout.(interface{ Flush() error }); ok {
		_ = flusher.Flush()
	}

	// Cancel watcher closes WS on SIGINT / SIGTERM / context cancel.
	watchDone := make(chan struct{})
	defer close(watchDone)
	go func() {
		select {
		case <-ctx.Done():
			mux.Close()
			closeWS()
		case <-watchDone:
		}
	}()

	// Read loop for incoming binary mux frames (and occasional control/error text frames).
	frag.Reset()
	fragOp = 0
	for {
		fin, op, payload, readErr := client.ReadWSFrame(reader)
		if readErr != nil {
			if ctx.Err() != nil {
				return client.ExitOK
			}
			return client.ExitOK
		}
		switch op {
		case client.WSOpcodePing:
			_ = writeFrame(client.WSOpcodePong, payload)
		case client.WSOpcodePong:
		case client.WSOpcodeClose:
			return client.ExitOK
		case client.WSOpcodeBinary, client.WSOpcodeText:
			if !fin {
				fragOp = op
				frag.Reset()
				frag.Write(payload)
				continue
			}
			if op == client.WSOpcodeText {
				var errResp forward.ErrorResponse
				if json.Unmarshal(payload, &errResp) == nil && errResp.Type == forward.MsgTypeError {
					if ctx.Err() != nil {
						return client.ExitOK
					}
					return fail(stderr, "%s (%s)", errResp.Message, errResp.Code)
				}
				continue
			}
			if err := mux.HandleFrame(payload); err != nil {
				if ctx.Err() != nil {
					return client.ExitOK
				}
				return fail(stderr, "forward protocol error: %v", err)
			}
		case client.WSOpcodeContinuation:
			if fragOp == 0 {
				return fail(stderr, "unexpected continuation frame")
			}
			frag.Write(payload)
			if fin {
				data := append([]byte(nil), frag.Bytes()...)
				opcode := fragOp
				fragOp = 0
				frag.Reset()
				if opcode == client.WSOpcodeBinary {
					if err := mux.HandleFrame(data); err != nil {
						if ctx.Err() != nil {
							return client.ExitOK
						}
						return fail(stderr, "forward protocol error: %v", err)
					}
				}
			}
		}
	}
}
