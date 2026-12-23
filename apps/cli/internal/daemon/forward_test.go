package daemon

import (
	"bufio"
	"bytes"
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
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/butttons/mote/apps/cli/internal/forward"
)

type mockAdbReverser struct {
	mu      sync.Mutex
	adds    []string
	removes []string
	failOn  int
}

func (m *mockAdbReverser) Reverse(serial string, remotePort int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failOn == remotePort {
		return errors.New("mock adb reverse failure")
	}
	m.adds = append(m.adds, fmt.Sprintf("%s:%d", serial, remotePort))
	return nil
}

func (m *mockAdbReverser) RemoveReverse(serial string, remotePort int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.removes = append(m.removes, fmt.Sprintf("%s:%d", serial, remotePort))
	return nil
}

func (m *mockAdbReverser) snapshot() (adds, removes []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.adds...), append([]string(nil), m.removes...)
}

type rawWSClient struct {
	conn net.Conn
	br   *bufio.Reader
	mu   sync.Mutex
}

func dialRawForwardWS(t *testing.T, serverURL, sessionID, token string) (*rawWSClient, int, []byte) {
	t.Helper()
	u, err := url.Parse(serverURL)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.DialTimeout("tcp", u.Host, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var keyBytes [16]byte
	_, _ = rand.Read(keyBytes[:])
	key := base64.StdEncoding.EncodeToString(keyBytes[:])
	path := "/api/sessions/" + url.PathEscape(sessionID) + "/forward"
	var req strings.Builder
	req.WriteString("GET " + path + " HTTP/1.1\r\n")
	req.WriteString("Host: " + u.Host + "\r\n")
	req.WriteString("Upgrade: websocket\r\nConnection: Upgrade\r\n")
	req.WriteString("Sec-WebSocket-Key: " + key + "\r\n")
	req.WriteString("Sec-WebSocket-Version: 13\r\n")
	if token != "" {
		req.WriteString("Authorization: Bearer " + token + "\r\n")
	}
	req.WriteString("\r\n")
	if _, err := io.WriteString(conn, req.String()); err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	httpReq, _ := http.NewRequest("GET", "http://localhost"+path, nil)
	resp, err := http.ReadResponse(br, httpReq)
	if err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		_ = conn.Close()
		return nil, resp.StatusCode, body
	}
	sum := sha1.Sum([]byte(key + wsGUID))
	want := base64.StdEncoding.EncodeToString(sum[:])
	if got := resp.Header.Get("Sec-WebSocket-Accept"); got != want {
		_ = conn.Close()
		t.Fatalf("bad Sec-WebSocket-Accept: got %q want %q", got, want)
	}
	return &rawWSClient{conn: conn, br: br}, 101, nil
}

func (c *rawWSClient) writeFrame(opcode byte, payload []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	header := make([]byte, 0, 14)
	header = append(header, 0x80|(opcode&0x0f))
	l := len(payload)
	switch {
	case l <= 125:
		header = append(header, 0x80|byte(l))
	case l <= 0xffff:
		header = append(header, 0x80|126, byte(l>>8), byte(l))
	default:
		header = append(header, 0x80|127)
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(l))
		header = append(header, ext[:]...)
	}
	header = append(header, mask[:]...)
	if _, err := c.conn.Write(header); err != nil {
		return err
	}
	if l > 0 {
		masked := make([]byte, l)
		for i := range payload {
			masked[i] = payload[i] ^ mask[i%4]
		}
		if _, err := c.conn.Write(masked); err != nil {
			return err
		}
	}
	return nil
}

func (c *rawWSClient) readFrame(timeout time.Duration) (byte, []byte, error) {
	_ = c.conn.SetReadDeadline(time.Now().Add(timeout))
	var first [2]byte
	if _, err := io.ReadFull(c.br, first[:]); err != nil {
		return 0, nil, err
	}
	opcode := first[0] & 0x0f
	masked := first[1]&0x80 != 0
	length := int(first[1] & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return 0, nil, err
		}
		length = int(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return 0, nil, err
		}
		length = int(binary.BigEndian.Uint64(ext[:]))
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(c.br, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	payload := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(c.br, payload); err != nil {
			return 0, nil, err
		}
		if masked {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}
	}
	return opcode, payload, nil
}

func (c *rawWSClient) close() {
	_ = c.conn.Close()
}

func newForwardTestServer(t *testing.T, authToken string, forwardEnabled bool, reverser AdbReverser) (*DaemonServerHandle, *httptest.Server, *SessionManager) {
	t.Helper()
	config := LoadConfig(func(string) string { return "" })
	config.Host = "127.0.0.1"
	config.Port = 0
	config.AuthToken = authToken
	config.LocalTrust = false
	config.ForwardEnabled = forwardEnabled
	config.ConfigDir = t.TempDir()
	config.ArtifactsDir = t.TempDir()
	config.RecordingsDir = t.TempDir()
	config.BuildCacheDir = t.TempDir()
	config.IdleReaperIntervalMs = 600000

	fake := newFakeRunner()
	driver := NewDeviceDriver(config, fake, DeviceDriverOptions{
		NativeIosScreenshot:   testBoolPtr(false),
		AndroidReadyTimeoutMs: testIntPtr(1000),
		AndroidReadyPollMs:    testIntPtr(5),
	})
	hub := NewEventHub()
	manager := NewSessionManager(SessionManagerOptions{
		Config:   config,
		Driver:   driver,
		Hub:      hub,
		Hostname: "forward-test",
	})
	handle, err := StartDaemonServer(ServerOptions{
		Config:      config,
		Manager:     manager,
		Hub:         hub,
		Runner:      fake,
		AdbReverser: reverser,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = handle.Close() })

	ts := httptest.NewServer(http.HandlerFunc(handle.daemon.handleHTTP))
	t.Cleanup(ts.Close)
	return handle, ts, manager
}

func seedRunningSession(manager *SessionManager, id, platform, udid string) {
	now := nowMillis()
	manager.mu.Lock()
	defer manager.mu.Unlock()
	manager.records[id] = &sessionRecord{
		state: sessionState{
			id:               id,
			name:             "test-" + platform,
			platform:         platform,
			status:           "running",
			createdAtMs:      now,
			startedAtMs:      now,
			lastActivityAtMs: now,
			udid:             udid,
			screenWidth:      1179,
			screenHeight:     2556,
		},
	}
}

func TestForwardEndToEndLoopbackAndConcurrency(t *testing.T) {
	largeBody := bytes.Repeat([]byte("mote-forward-stream-"), 25600) // ~500 KiB
	localHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/echo":
			body, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write(body)
		case "/large":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(largeBody)
		default:
			_, _ = w.Write([]byte("ok:" + r.URL.Path))
		}
	}))
	defer localHTTP.Close()
	localPort := localHTTP.Listener.Addr().(*net.TCPAddr).Port

	const token = "test-secret-token"
	_, ts, manager := newForwardTestServer(t, token, true, nil)
	seedRunningSession(manager, "sess_fwd1", "ios", "IOS-UDID-1")

	// Unauthorized request rejected.
	if _, status, _ := dialRawForwardWS(t, ts.URL, "sess_fwd1", "wrong"); status != 401 {
		t.Fatalf("expected 401 for bad token, got %d", status)
	}
	// Missing session returns 404.
	if _, status, _ := dialRawForwardWS(t, ts.URL, "sess_missing", token); status != 404 {
		t.Fatalf("expected 404 for missing session, got %d", status)
	}

	ws, status, body := dialRawForwardWS(t, ts.URL, "sess_fwd1", token)
	if status != 101 {
		t.Fatalf("expected 101, got %d: %s", status, string(body))
	}
	defer ws.close()

	initPayload, _ := json.Marshal(forward.InitRequest{
		Type:  forward.MsgTypeInit,
		Ports: []forward.PortMapping{{LocalPort: localPort, RemotePort: 0}},
	})
	if err := ws.writeFrame(wsOpcodeText, initPayload); err != nil {
		t.Fatal(err)
	}
	op, payload, err := ws.readFrame(3 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if op != wsOpcodeText {
		t.Fatalf("expected text ready frame, got opcode %d", op)
	}
	var ready forward.ReadyResponse
	if err := json.Unmarshal(payload, &ready); err != nil {
		t.Fatal(err)
	}
	if ready.Type != forward.MsgTypeReady || len(ready.Mappings) != 1 || !ready.Mappings[0].AutoPicked {
		t.Fatalf("unexpected ready response: %+v", ready)
	}
	remotePort := ready.Mappings[0].RemotePort
	if remotePort <= 0 {
		t.Fatalf("expected ephemeral remotePort > 0, got %d", remotePort)
	}

	mux := forward.NewMux(forward.MuxConfig{
		Send: func(frame []byte) error {
			return ws.writeFrame(wsOpcodeBinary, frame)
		},
		OnOpen: func(streamID uint32, port uint16) (net.Conn, error) {
			return net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(localPort)), 2*time.Second)
		},
	})
	mux.Start()
	defer mux.Close()
	go func() {
		for {
			frameOp, framePayload, err := ws.readFrame(10 * time.Second)
			if err != nil {
				return
			}
			if frameOp == wsOpcodeBinary {
				_ = mux.HandleFrame(framePayload)
			}
		}
	}()

	httpClient := &http.Client{Timeout: 5 * time.Second}
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", remotePort)

	// 1. Concurrent POST echo requests.
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			msg := fmt.Sprintf("hello-from-device-%d", idx)
			resp, err := httpClient.Post(baseURL+"/echo", "text/plain", strings.NewReader(msg))
			if err != nil {
				t.Errorf("req %d failed: %v", idx, err)
				return
			}
			got, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if string(got) != msg {
				t.Errorf("req %d got %q, want %q", idx, string(got), msg)
			}
		}(i)
	}
	wg.Wait()

	// 2. Large streaming GET response exercising flow-control window credits.
	resp, err := httpClient.Get(baseURL + "/large")
	if err != nil {
		t.Fatalf("large GET failed: %v", err)
	}
	gotLarge, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("large body read failed: %v", err)
	}
	if !bytes.Equal(gotLarge, largeBody) {
		t.Fatalf("large body mismatch: got %d bytes, want %d", len(gotLarge), len(largeBody))
	}

	// 3. Disconnect tears down host listener.
	ws.close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", remotePort), 100*time.Millisecond)
		if err != nil {
			return
		}
		_ = c.Close()
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("expected remote port %d to close after WS disconnect", remotePort)
}

func TestForwardPortInUseAndAutoPortAndDisabledAndLimits(t *testing.T) {
	// Occupy a local port to trigger PORT_IN_USE.
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	busyPort := occupied.Addr().(*net.TCPAddr).Port

	_, ts, manager := newForwardTestServer(t, "", true, nil)
	seedRunningSession(manager, "sess_ports", "ios", "IOS-UDID-2")

	// 1. PORT_IN_USE without autoPort.
	ws1, status, _ := dialRawForwardWS(t, ts.URL, "sess_ports", "")
	if status != 101 {
		t.Fatalf("expected 101, got %d", status)
	}
	initBusy, _ := json.Marshal(forward.InitRequest{
		Type:  forward.MsgTypeInit,
		Ports: []forward.PortMapping{{LocalPort: busyPort, RemotePort: busyPort}},
	})
	_ = ws1.writeFrame(wsOpcodeText, initBusy)
	_, payload, err := ws1.readFrame(3 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var errResp forward.ErrorResponse
	if err := json.Unmarshal(payload, &errResp); err != nil {
		t.Fatal(err)
	}
	if errResp.Code != forward.ErrCodePortInUse || errResp.Port != busyPort {
		t.Fatalf("expected PORT_IN_USE on port %d, got %+v", busyPort, errResp)
	}
	ws1.close()

	// 2. AutoPort falls back to ephemeral port cleanly.
	ws2, status, _ := dialRawForwardWS(t, ts.URL, "sess_ports", "")
	if status != 101 {
		t.Fatalf("expected 101, got %d", status)
	}
	initAuto, _ := json.Marshal(forward.InitRequest{
		Type:     forward.MsgTypeInit,
		Ports:    []forward.PortMapping{{LocalPort: busyPort, RemotePort: busyPort}},
		AutoPort: true,
	})
	_ = ws2.writeFrame(wsOpcodeText, initAuto)
	_, payload, err = ws2.readFrame(3 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var ready forward.ReadyResponse
	if err := json.Unmarshal(payload, &ready); err != nil {
		t.Fatal(err)
	}
	if ready.Type != forward.MsgTypeReady || !ready.Mappings[0].AutoPicked || ready.Mappings[0].RemotePort == busyPort {
		t.Fatalf("expected auto-picked fallback port != %d, got %+v", busyPort, ready)
	}
	ws2.close()

	// 3. Too many ports returns LIMIT_EXCEEDED.
	ws3, _, _ := dialRawForwardWS(t, ts.URL, "sess_ports", "")
	var tooMany []forward.PortMapping
	for i := 1; i <= DefaultMaxForwardPortsPerSession+1; i++ {
		tooMany = append(tooMany, forward.PortMapping{LocalPort: 4000 + i, RemotePort: 0})
	}
	initMany, _ := json.Marshal(forward.InitRequest{Type: forward.MsgTypeInit, Ports: tooMany})
	_ = ws3.writeFrame(wsOpcodeText, initMany)
	_, payload, err = ws3.readFrame(3 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	errResp = forward.ErrorResponse{}
	_ = json.Unmarshal(payload, &errResp)
	if errResp.Code != forward.ErrCodeLimitExceeded {
		t.Fatalf("expected LIMIT_EXCEEDED, got %+v", errResp)
	}
	ws3.close()

	// 4. forwardEnabled: false returns HTTP 403 FORWARD_DISABLED and health reflects false.
	_, tsOff, managerOff := newForwardTestServer(t, "", false, nil)
	seedRunningSession(managerOff, "sess_off", "ios", "IOS-UDID-3")
	if h := managerOff.Health(); h.Capabilities.Forward {
		t.Fatal("expected capabilities.forward=false when forwardEnabled=false")
	}
	_, status, body := dialRawForwardWS(t, tsOff.URL, "sess_off", "")
	if status != 403 || !strings.Contains(string(body), forward.ErrCodeForwardDisabled) {
		t.Fatalf("expected 403 FORWARD_DISABLED, got %d: %s", status, string(body))
	}
}

func TestForwardAndroidAdbReverseAndSessionStopTeardown(t *testing.T) {
	reverser := &mockAdbReverser{}
	_, ts, manager := newForwardTestServer(t, "", true, reverser)
	seedRunningSession(manager, "sess_android_fwd", "android", "emulator-5554")

	ws, status, _ := dialRawForwardWS(t, ts.URL, "sess_android_fwd", "")
	if status != 101 {
		t.Fatalf("expected 101, got %d", status)
	}
	defer ws.close()

	initPayload, _ := json.Marshal(forward.InitRequest{
		Type:  forward.MsgTypeInit,
		Ports: []forward.PortMapping{{LocalPort: 8081, RemotePort: 0}},
	})
	if err := ws.writeFrame(wsOpcodeText, initPayload); err != nil {
		t.Fatal(err)
	}
	_, payload, err := ws.readFrame(3 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var ready forward.ReadyResponse
	if err := json.Unmarshal(payload, &ready); err != nil {
		t.Fatal(err)
	}
	if ready.Platform != "android" || len(ready.Mappings) != 1 {
		t.Fatalf("unexpected android ready response: %+v", ready)
	}
	remotePort := ready.Mappings[0].RemotePort
	wantEntry := fmt.Sprintf("emulator-5554:%d", remotePort)

	adds, removes := reverser.snapshot()
	if len(adds) != 1 || adds[0] != wantEntry || len(removes) != 0 {
		t.Fatalf("expected adb reverse add [%s] and no removes, got adds=%v removes=%v", wantEntry, adds, removes)
	}

	// Stopping the session via SessionManager must tear down listener + adb reverse entry.
	if _, apiErr := manager.StopSession("sess_android_fwd", StopSessionOptions{EndedBy: "test"}); apiErr != nil {
		t.Fatalf("StopSession failed: %v", apiErr)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, removes = reverser.snapshot()
		if len(removes) == 1 && removes[0] == wantEntry {
			c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", remotePort), 100*time.Millisecond)
			if err != nil {
				return
			}
			_ = c.Close()
		}
		time.Sleep(25 * time.Millisecond)
	}
	_, removes = reverser.snapshot()
	t.Fatalf("expected adb reverse remove [%s] and closed port %d on session stop, got removes=%v", wantEntry, remotePort, removes)
}

func TestForwardConfigPatchPersistence(t *testing.T) {
	configDir := t.TempDir()
	config := LoadConfig(func(key string) string {
		if key == "MOTE_CONFIG_DIR" {
			return configDir
		}
		return ""
	})
	if !config.ForwardEnabled {
		t.Fatal("expected ForwardEnabled default true")
	}
	next, apiErr := ValidateHostConfigPatch(config, map[string]any{"forwardEnabled": false})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	if next.ForwardEnabled {
		t.Fatal("expected patched ForwardEnabled=false")
	}
	if err := WritePersistedHostSettings(configDir, next); err != nil {
		t.Fatal(err)
	}
	reloaded := LoadConfig(func(key string) string {
		if key == "MOTE_CONFIG_DIR" {
			return configDir
		}
		return ""
	})
	ApplyPersistedHostSettings(reloaded)
	if reloaded.ForwardEnabled {
		t.Fatal("expected persisted ForwardEnabled=false after reload")
	}
	// Invalid type rejected.
	if _, apiErr := ValidateHostConfigPatch(config, map[string]any{"forwardEnabled": "no"}); apiErr == nil {
		t.Fatal("expected 400 for non-boolean forwardEnabled")
	}
}
