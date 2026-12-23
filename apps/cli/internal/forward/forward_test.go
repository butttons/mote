package forward

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestParsePortSpec(t *testing.T) {
	cases := []struct {
		raw      string
		autoPort bool
		want     PortMapping
		wantErr  bool
	}{
		{"8081", false, PortMapping{LocalPort: 8081, RemotePort: 8081}, false},
		{"3000:3001", false, PortMapping{LocalPort: 3000, RemotePort: 3001}, false},
		{" 8081 : 9090 ", false, PortMapping{LocalPort: 8081, RemotePort: 9090}, false},
		{"8081:0", false, PortMapping{LocalPort: 8081, RemotePort: 0}, false},
		{"8081:0", true, PortMapping{LocalPort: 8081, RemotePort: 0}, false},
		{"1:65535", false, PortMapping{LocalPort: 1, RemotePort: 65535}, false},
		{"", false, PortMapping{}, true},
		{"0", false, PortMapping{}, true},
		{"0:8081", false, PortMapping{}, true},
		{"65536", false, PortMapping{}, true},
		{"8081:65536", false, PortMapping{}, true},
		{"-1", false, PortMapping{}, true},
		{"abc", false, PortMapping{}, true},
		{"1:2:3", false, PortMapping{}, true},
		{":8081", false, PortMapping{}, true},
		{"8081:", false, PortMapping{}, true},
	}
	for _, tc := range cases {
		got, err := ParsePortSpec(tc.raw, tc.autoPort)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParsePortSpec(%q, %v) succeeded (%+v), want error", tc.raw, tc.autoPort, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParsePortSpec(%q, %v) unexpected error: %v", tc.raw, tc.autoPort, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParsePortSpec(%q, %v) = %+v, want %+v", tc.raw, tc.autoPort, got, tc.want)
		}
	}
}

func TestParsePortSpecsDuplicatesAndEmpty(t *testing.T) {
	if _, err := ParsePortSpecs(nil, false); err == nil {
		t.Fatal("expected error for empty specs")
	}
	if _, err := ParsePortSpecs([]string{"8081", "3000:8081"}, false); err == nil {
		t.Fatal("expected error for duplicate remote port")
	}
	// Multiple ephemeral (:0) remote ports are allowed.
	specs, err := ParsePortSpecs([]string{"8081:0", "3000:0"}, true)
	if err != nil {
		t.Fatalf("unexpected error for multiple :0 specs: %v", err)
	}
	if len(specs) != 2 {
		t.Fatalf("got %d specs, want 2", len(specs))
	}
}

func TestCodecRoundTrip(t *testing.T) {
	// OPEN
	raw, err := EncodeOpen(42, 8081)
	if err != nil {
		t.Fatal(err)
	}
	f, err := DecodeFrame(raw)
	if err != nil {
		t.Fatal(err)
	}
	if f.Type != FrameOpen || f.StreamID != 42 || f.RemotePort != 8081 {
		t.Fatalf("unexpected OPEN frame: %+v", f)
	}

	// DATA
	payload := []byte("hello forward tunnel")
	raw, err = EncodeData(7, payload)
	if err != nil {
		t.Fatal(err)
	}
	f, err = DecodeFrame(raw)
	if err != nil {
		t.Fatal(err)
	}
	if f.Type != FrameData || f.StreamID != 7 || !bytes.Equal(f.Data, payload) {
		t.Fatalf("unexpected DATA frame: %+v", f)
	}

	// CLOSE
	raw, err = EncodeClose(99, CloseIdleTimeout)
	if err != nil {
		t.Fatal(err)
	}
	f, err = DecodeFrame(raw)
	if err != nil {
		t.Fatal(err)
	}
	if f.Type != FrameClose || f.StreamID != 99 || f.Reason != CloseIdleTimeout {
		t.Fatalf("unexpected CLOSE frame: %+v", f)
	}

	// PING / PONG
	pingPayload := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	raw, err = EncodePing(pingPayload)
	if err != nil {
		t.Fatal(err)
	}
	f, err = DecodeFrame(raw)
	if err != nil {
		t.Fatal(err)
	}
	if f.Type != FramePing || f.StreamID != 0 || !bytes.Equal(f.Data, pingPayload) {
		t.Fatalf("unexpected PING frame: %+v", f)
	}
	raw, err = EncodePong(pingPayload)
	if err != nil {
		t.Fatal(err)
	}
	f, err = DecodeFrame(raw)
	if err != nil {
		t.Fatal(err)
	}
	if f.Type != FramePong || f.StreamID != 0 || !bytes.Equal(f.Data, pingPayload) {
		t.Fatalf("unexpected PONG frame: %+v", f)
	}

	// WINDOW
	raw, err = EncodeWindow(12, 65536)
	if err != nil {
		t.Fatal(err)
	}
	f, err = DecodeFrame(raw)
	if err != nil {
		t.Fatal(err)
	}
	if f.Type != FrameWindow || f.StreamID != 12 || f.Window != 65536 {
		t.Fatalf("unexpected WINDOW frame: %+v", f)
	}
}

func TestCodecMalformedFrames(t *testing.T) {
	badFrames := []struct {
		name string
		raw  []byte
	}{
		{"empty", nil},
		{"short", []byte{0x01, 0x00, 0x00}},
		{"unknown type", []byte{0x99, 0x00, 0x00, 0x00, 0x01}},
		{"open stream 0", []byte{byte(FrameOpen), 0, 0, 0, 0, 0x1f, 0x91}},
		{"open wrong len", []byte{byte(FrameOpen), 0, 0, 0, 1, 0x1f}},
		{"open port 0", []byte{byte(FrameOpen), 0, 0, 0, 1, 0, 0}},
		{"data stream 0", []byte{byte(FrameData), 0, 0, 0, 0, 'a'}},
		{"close stream 0", []byte{byte(FrameClose), 0, 0, 0, 0, 0}},
		{"close wrong len", []byte{byte(FrameClose), 0, 0, 0, 1}},
		{"ping nonzero stream", []byte{byte(FramePing), 0, 0, 0, 1}},
		{"pong nonzero stream", []byte{byte(FramePong), 0, 0, 0, 1}},
		{"window stream 0", []byte{byte(FrameWindow), 0, 0, 0, 0, 0, 0, 0, 1}},
		{"window delta 0", []byte{byte(FrameWindow), 0, 0, 0, 1, 0, 0, 0, 0}},
		{"window wrong len", []byte{byte(FrameWindow), 0, 0, 0, 1, 0, 1}},
	}
	for _, tc := range badFrames {
		if _, err := DecodeFrame(tc.raw); err == nil {
			t.Errorf("%s: expected decode error, got nil", tc.name)
		}
	}
	if _, err := EncodeOpen(0, 8081); !errors.Is(err, ErrInvalidStream) {
		t.Errorf("EncodeOpen(0): got %v, want ErrInvalidStream", err)
	}
	if _, err := EncodeOpen(1, 0); err == nil {
		t.Error("EncodeOpen port 0: expected error")
	}
	if _, err := EncodeData(0, []byte("x")); !errors.Is(err, ErrInvalidStream) {
		t.Errorf("EncodeData(0): got %v, want ErrInvalidStream", err)
	}
	if _, err := EncodeData(1, make([]byte, MaxFramePayload+1)); err == nil {
		t.Error("EncodeData oversize: expected error")
	}
	if _, err := EncodePing(make([]byte, MaxPingPayload+1)); err == nil {
		t.Error("EncodePing oversize: expected error")
	}
}

func makeConnectedMuxPair(t *testing.T, serverCfg, clientCfg MuxConfig) (*Mux, *Mux) {
	t.Helper()
	var server, client *Mux
	serverToClient := make(chan []byte, 256)
	clientToServer := make(chan []byte, 256)
	done := make(chan struct{})
	var closeOnce sync.Once
	stop := func() { closeOnce.Do(func() { close(done) }) }
	t.Cleanup(stop)

	serverCfg.Send = func(frame []byte) error {
		cp := append([]byte(nil), frame...)
		select {
		case serverToClient <- cp:
			return nil
		case <-done:
			return ErrMuxClosed
		}
	}
	clientCfg.Send = func(frame []byte) error {
		cp := append([]byte(nil), frame...)
		select {
		case clientToServer <- cp:
			return nil
		case <-done:
			return ErrMuxClosed
		}
	}

	server = NewMux(serverCfg)
	client = NewMux(clientCfg)
	t.Cleanup(func() {
		stop()
		server.Close()
		client.Close()
	})

	go func() {
		for {
			select {
			case frame := <-serverToClient:
				if err := client.HandleFrame(frame); err != nil {
					t.Errorf("client.HandleFrame error: %v", err)
				}
			case <-done:
				return
			}
		}
	}()
	go func() {
		for {
			select {
			case frame := <-clientToServer:
				if err := server.HandleFrame(frame); err != nil {
					t.Errorf("server.HandleFrame error: %v", err)
				}
			case <-done:
				return
			}
		}
	}()
	server.Start()
	client.Start()
	return server, client
}

func TestMuxConcurrentLargeBidirectionalTransfer(t *testing.T) {
	// Echo TCP server with proper half-close handling.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	go func() {
		for {
			conn, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(conn)
		}
	}()

	server, _ := makeConnectedMuxPair(t,
		MuxConfig{
			StreamWindow: 64 * 1024,
			ChunkSize:    16 * 1024,
			PingInterval: time.Second,
		},
		MuxConfig{
			StreamWindow: 64 * 1024,
			ChunkSize:    16 * 1024,
			PingInterval: time.Second,
			OnOpen: func(streamID uint32, remotePort uint16) (net.Conn, error) {
				return net.DialTimeout("tcp", echoLn.Addr().String(), 2*time.Second)
			},
		},
	)

	devLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer devLn.Close()
	go func() {
		for {
			conn, err := devLn.Accept()
			if err != nil {
				return
			}
			if err := server.AcceptConn(conn, 8081); err != nil {
				_ = conn.Close()
			}
		}
	}()

	const numClients = 8
	const payloadSize = 256 * 1024 // 4x StreamWindow to exercise flow control
	var wg sync.WaitGroup
	wg.Add(numClients)
	for i := 0; i < numClients; i++ {
		go func(idx int) {
			defer wg.Done()
			payload := make([]byte, payloadSize)
			if _, err := rand.Read(payload); err != nil {
				t.Errorf("client %d rand: %v", idx, err)
				return
			}
			conn, err := net.DialTimeout("tcp", devLn.Addr().String(), 2*time.Second)
			if err != nil {
				t.Errorf("client %d dial: %v", idx, err)
				return
			}
			defer conn.Close()

			errCh := make(chan error, 1)
			go func() {
				_, werr := conn.Write(payload)
				if cw, ok := conn.(closeWriter); ok {
					_ = cw.CloseWrite()
				}
				errCh <- werr
			}()
			got, rerr := io.ReadAll(conn)
			if werr := <-errCh; werr != nil {
				t.Errorf("client %d write: %v", idx, werr)
				return
			}
			if rerr != nil {
				t.Errorf("client %d read: %v", idx, rerr)
				return
			}
			if !bytes.Equal(got, payload) {
				t.Errorf("client %d echo mismatch: got %d bytes, want %d", idx, len(got), len(payload))
			}
		}(i)
	}
	wg.Wait()
}

func TestMuxLimitsAndIdleReaping(t *testing.T) {
	// Test max streams limit.
	m := NewMux(MuxConfig{
		Send:         func([]byte) error { return nil },
		MaxStreams:   2,
		IdleTimeout:  120 * time.Millisecond,
		ReapInterval: 20 * time.Millisecond,
		PingInterval: time.Hour,
	})
	m.Start()
	defer m.Close()

	c1a, c1b := net.Pipe()
	c2a, c2b := net.Pipe()
	c3a, c3b := net.Pipe()
	defer c1b.Close()
	defer c2b.Close()
	defer c3b.Close()

	if err := m.AcceptConn(c1a, 8081); err != nil {
		t.Fatalf("stream 1 failed: %v", err)
	}
	if err := m.AcceptConn(c2a, 8081); err != nil {
		t.Fatalf("stream 2 failed: %v", err)
	}
	if err := m.AcceptConn(c3a, 8081); !errors.Is(err, ErrMaxStreams) {
		t.Fatalf("stream 3 got %v, want ErrMaxStreams", err)
	}
	if got := m.ActiveStreams(); got != 2 {
		t.Fatalf("active streams = %d, want 2", got)
	}

	// Wait for idle reaper to clean up both streams.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if m.ActiveStreams() == 0 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("expected idle streams to be reaped, still active: %d", m.ActiveStreams())
}

func TestMuxKeepalivePingPong(t *testing.T) {
	var pongs atomic.Int32
	var receivedPing atomic.Int32

	sMux := NewMux(MuxConfig{
		PingInterval: 25 * time.Millisecond,
		PongTimeout:  2 * time.Second,
	})
	cMux := NewMux(MuxConfig{
		PingInterval: time.Hour,
		PongTimeout:  2 * time.Second,
	})
	sMux.cfg.Send = func(frame []byte) error {
		f, _ := DecodeFrame(frame)
		if f.Type == FramePing {
			receivedPing.Add(1)
		}
		return cMux.HandleFrame(frame)
	}
	cMux.cfg.Send = func(frame []byte) error {
		f, _ := DecodeFrame(frame)
		if f.Type == FramePong {
			pongs.Add(1)
		}
		return sMux.HandleFrame(frame)
	}
	sMux.Start()
	cMux.Start()
	defer sMux.Close()
	defer cMux.Close()

	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if receivedPing.Load() >= 2 && pongs.Load() >= 2 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected >=2 pings and pongs, got pings=%d pongs=%d", receivedPing.Load(), pongs.Load())
}

func TestMuxBufferOverflowResetsSingleStream(t *testing.T) {
	var closedReason atomic.Int32
	closedReason.Store(-1)
	m := NewMux(MuxConfig{
		Send: func(raw []byte) error {
			if f, err := DecodeFrame(raw); err == nil && f.Type == FrameClose {
				closedReason.Store(int32(f.Reason))
			}
			return nil
		},
		StreamWindow:         1024,
		MaxStreamBufferBytes: 1024,
		PingInterval:         time.Hour,
		OnOpen: func(streamID uint32, remotePort uint16) (net.Conn, error) {
			// Block until test finishes so inbound buffer fills up.
			c1, c2 := net.Pipe()
			go func() {
				<-time.After(2 * time.Second)
				_ = c2.Close()
			}()
			return c1, nil
		},
	})
	defer m.Close()

	openFrame, _ := EncodeOpen(1, 8081)
	if err := m.HandleFrame(openFrame); err != nil {
		t.Fatal(err)
	}
	// Push more than MaxStreamBufferBytes without draining.
	dataFrame, _ := EncodeData(1, make([]byte, 2048))
	if err := m.HandleFrame(dataFrame); err != nil {
		t.Fatal(err)
	}
	if got := CloseReason(closedReason.Load()); got != CloseLimitReached {
		t.Fatalf("expected CloseLimitReached, got %v", got)
	}
	if got := m.ActiveStreams(); got != 0 {
		t.Fatalf("expected stream removed after overflow, active=%d", got)
	}
}
