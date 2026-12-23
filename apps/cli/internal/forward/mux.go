package forward

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	DefaultMaxStreams           = 64
	DefaultChunkSize            = 32 * 1024
	DefaultStreamWindow         = 512 * 1024
	DefaultMaxStreamBufferBytes = 1 << 20 // 1 MiB hard cap per stream
	DefaultIdleStreamTimeout    = 5 * time.Minute
	DefaultPingInterval         = 25 * time.Second
	DefaultPongTimeout          = 75 * time.Second
)

var (
	ErrMuxClosed   = errors.New("forward mux is closed")
	ErrMaxStreams  = errors.New("maximum concurrent streams reached")
	ErrStreamReset = errors.New("stream reset")
)

// MuxConfig configures a bidirectional stream multiplexer over binary frames.
type MuxConfig struct {
	// Send writes one encoded binary frame to the peer (e.g. WebSocket binary message).
	Send func([]byte) error
	// OnOpen is invoked (in a background goroutine) when the peer sends OPEN.
	// Typically used by the CLI side to dial 127.0.0.1:<localPort>.
	OnOpen func(streamID uint32, remotePort uint16) (net.Conn, error)
	// OnClose is optional and invoked once when the mux closes (e.g. pong timeout).
	OnClose func()

	MaxStreams           int
	ChunkSize            int
	StreamWindow         int
	MaxStreamBufferBytes int
	IdleTimeout          time.Duration
	ReapInterval         time.Duration
	PingInterval         time.Duration
	PongTimeout          time.Duration
}

type closeWriter interface {
	CloseWrite() error
}

type muxStream struct {
	id  uint32
	mux *Mux

	lastActivity atomic.Int64 // unix nanos

	mu           sync.Mutex
	conn         net.Conn
	inbound      [][]byte
	inboundBytes int
	inboundCond  *sync.Cond
	sendWindow   int
	sendCond     *sync.Cond
	remoteEOF    bool
	localEOF     bool
	writeClosed  bool
	closed       bool
	started      bool
}

func newMuxStream(id uint32, mux *Mux, initialWindow int) *muxStream {
	s := &muxStream{
		id:         id,
		mux:        mux,
		sendWindow: initialWindow,
	}
	s.inboundCond = sync.NewCond(&s.mu)
	s.sendCond = sync.NewCond(&s.mu)
	s.touch()
	return s
}

func (s *muxStream) touch() {
	s.lastActivity.Store(time.Now().UnixNano())
}

func (s *muxStream) lastActive() time.Time {
	return time.Unix(0, s.lastActivity.Load())
}

func (s *muxStream) enqueueData(data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.remoteEOF {
		return ErrStreamReset
	}
	if s.inboundBytes+len(data) > s.mux.cfg.MaxStreamBufferBytes {
		return ErrMaxStreams
	}
	s.inbound = append(s.inbound, data)
	s.inboundBytes += len(data)
	s.touch()
	s.inboundCond.Signal()
	return nil
}

func (s *muxStream) markRemoteEOF() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.remoteEOF = true
	s.touch()
	s.inboundCond.Broadcast()
	return s.localEOF && s.writeClosed
}

func (s *muxStream) addSendWindow(delta uint32) {
	s.mu.Lock()
	s.sendWindow += int(delta)
	s.touch()
	s.sendCond.Broadcast()
	s.mu.Unlock()
}

func (s *muxStream) reserveSendWindow(want int) (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.sendWindow <= 0 && !s.closed && !s.localEOF {
		s.sendCond.Wait()
	}
	if s.closed || s.localEOF {
		return 0, false
	}
	n := want
	if n > s.sendWindow {
		n = s.sendWindow
	}
	s.sendWindow -= n
	return n, true
}

func (s *muxStream) attachConn(conn net.Conn) bool {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = conn.Close()
		return false
	}
	s.conn = conn
	s.started = true
	s.touch()
	s.mu.Unlock()
	go s.pumpMuxToConn(conn)
	go s.pumpConnToMux(conn)
	return true
}

func (s *muxStream) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	conn := s.conn
	s.inbound = nil
	s.inboundBytes = 0
	s.inboundCond.Broadcast()
	s.sendCond.Broadcast()
	s.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

func (s *muxStream) pumpMuxToConn(conn net.Conn) {
	unacked := 0
	threshold := s.mux.cfg.StreamWindow / 2
	if threshold < 1 {
		threshold = 1
	}

	flushCredits := func(force bool) {
		if unacked == 0 {
			return
		}
		if !force && unacked < threshold {
			return
		}
		delta := uint32(unacked)
		unacked = 0
		if frame, err := EncodeWindow(s.id, delta); err == nil {
			_ = s.mux.sendFrame(frame)
		}
	}

	for {
		s.mu.Lock()
		for len(s.inbound) == 0 && !s.remoteEOF && !s.closed {
			s.inboundCond.Wait()
		}
		if s.closed {
			s.mu.Unlock()
			return
		}
		if len(s.inbound) == 0 && s.remoteEOF {
			s.writeClosed = true
			bothDone := s.localEOF
			s.mu.Unlock()
			flushCredits(true)
			if cw, ok := conn.(closeWriter); ok {
				_ = cw.CloseWrite()
			} else if bothDone {
				_ = conn.Close()
			}
			if bothDone {
				s.mux.removeAndClose(s.id)
			}
			return
		}
		chunk := s.inbound[0]
		s.inbound[0] = nil
		s.inbound = s.inbound[1:]
		s.inboundBytes -= len(chunk)
		more := len(s.inbound) > 0
		s.mu.Unlock()

		if len(chunk) > 0 {
			if _, err := conn.Write(chunk); err != nil {
				s.mux.resetStream(s.id, CloseReset)
				return
			}
			s.touch()
			unacked += len(chunk)
			flushCredits(!more)
		}
	}
}

func (s *muxStream) pumpConnToMux(conn net.Conn) {
	buf := make([]byte, s.mux.cfg.ChunkSize)
	for {
		n, err := conn.Read(buf)
		if n > 0 {
			s.touch()
			offset := 0
			for offset < n {
				allowed, ok := s.reserveSendWindow(n - offset)
				if !ok {
					return
				}
				frame, encErr := EncodeData(s.id, buf[offset:offset+allowed])
				if encErr != nil {
					s.mux.resetStream(s.id, CloseProtocolError)
					return
				}
				if sendErr := s.mux.sendFrame(frame); sendErr != nil {
					s.mux.Close()
					return
				}
				offset += allowed
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				s.mu.Lock()
				if s.closed {
					s.mu.Unlock()
					return
				}
				s.localEOF = true
				bothDone := s.remoteEOF && s.writeClosed
				s.mu.Unlock()
				if frame, encErr := EncodeClose(s.id, CloseEOF); encErr == nil {
					_ = s.mux.sendFrame(frame)
				}
				if bothDone {
					s.mux.removeAndClose(s.id)
				}
				return
			}
			s.mux.resetStream(s.id, CloseReset)
			return
		}
	}
}

// Mux multiplexes concurrent net.Conn streams over a single framed binary channel.
type Mux struct {
	cfg MuxConfig

	sendMu sync.Mutex

	mu        sync.Mutex
	streams   map[uint32]*muxStream
	closed    bool
	started   bool
	closeOnce sync.Once
	done      chan struct{}

	nextID   atomic.Uint32
	lastPong atomic.Int64
}

// NewMux constructs a new Mux with sensible defaults for unset fields.
func NewMux(cfg MuxConfig) *Mux {
	if cfg.MaxStreams <= 0 {
		cfg.MaxStreams = DefaultMaxStreams
	}
	if cfg.ChunkSize <= 0 {
		cfg.ChunkSize = DefaultChunkSize
	}
	if cfg.ChunkSize > MaxFramePayload {
		cfg.ChunkSize = MaxFramePayload
	}
	if cfg.StreamWindow <= 0 {
		cfg.StreamWindow = DefaultStreamWindow
	}
	if cfg.MaxStreamBufferBytes <= 0 {
		cfg.MaxStreamBufferBytes = DefaultMaxStreamBufferBytes
	}
	if cfg.MaxStreamBufferBytes < cfg.StreamWindow {
		cfg.MaxStreamBufferBytes = cfg.StreamWindow
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = DefaultIdleStreamTimeout
	}
	if cfg.ReapInterval <= 0 {
		cfg.ReapInterval = cfg.IdleTimeout / 2
		if cfg.ReapInterval > 30*time.Second {
			cfg.ReapInterval = 30 * time.Second
		}
		if cfg.ReapInterval < 20*time.Millisecond {
			cfg.ReapInterval = 20 * time.Millisecond
		}
	}
	if cfg.PingInterval <= 0 {
		cfg.PingInterval = DefaultPingInterval
	}
	if cfg.PongTimeout <= 0 {
		cfg.PongTimeout = DefaultPongTimeout
	}
	m := &Mux{
		cfg:     cfg,
		streams: make(map[uint32]*muxStream),
		done:    make(chan struct{}),
	}
	m.lastPong.Store(time.Now().UnixNano())
	return m
}

// Start launches the background idle-stream reaper and keepalive ping loop.
func (m *Mux) Start() {
	m.mu.Lock()
	if m.closed || m.started {
		m.mu.Unlock()
		return
	}
	m.started = true
	m.mu.Unlock()
	go m.reapLoop()
	go m.keepaliveLoop()
}

// Done is closed when the mux terminates.
func (m *Mux) Done() <-chan struct{} {
	return m.done
}

// ActiveStreams returns the number of currently tracked streams.
func (m *Mux) ActiveStreams() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.streams)
}

func (m *Mux) sendFrame(frame []byte) error {
	if m.cfg.Send == nil {
		return ErrMuxClosed
	}
	m.sendMu.Lock()
	defer m.sendMu.Unlock()
	select {
	case <-m.done:
		return ErrMuxClosed
	default:
	}
	return m.cfg.Send(frame)
}

// AcceptConn registers an accepted daemon-side TCP connection, sends OPEN to
// the peer, and starts bidirectional proxying.
func (m *Mux) AcceptConn(conn net.Conn, remotePort uint16) error {
	if conn == nil {
		return errors.New("nil connection")
	}
	id := m.nextID.Add(1)
	if id == 0 {
		id = m.nextID.Add(1)
	}
	s := newMuxStream(id, m, m.cfg.StreamWindow)

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = conn.Close()
		return ErrMuxClosed
	}
	if len(m.streams) >= m.cfg.MaxStreams {
		m.mu.Unlock()
		_ = conn.Close()
		return ErrMaxStreams
	}
	m.streams[id] = s
	m.mu.Unlock()

	openFrame, err := EncodeOpen(id, remotePort)
	if err != nil {
		m.removeAndClose(id)
		_ = conn.Close()
		return err
	}
	if err := m.sendFrame(openFrame); err != nil {
		m.removeAndClose(id)
		_ = conn.Close()
		return err
	}
	s.attachConn(conn)
	return nil
}

// HandleFrame decodes and dispatches one binary frame received from the peer.
func (m *Mux) HandleFrame(raw []byte) error {
	frame, err := DecodeFrame(raw)
	if err != nil {
		return err
	}
	return m.dispatchFrame(frame)
}

func (m *Mux) dispatchFrame(frame Frame) error {
	switch frame.Type {
	case FramePing:
		m.lastPong.Store(time.Now().UnixNano())
		if pong, err := EncodePong(frame.Data); err == nil {
			_ = m.sendFrame(pong)
		}
		return nil

	case FramePong:
		m.lastPong.Store(time.Now().UnixNano())
		return nil

	case FrameOpen:
		if m.cfg.OnOpen == nil {
			if closeFrame, err := EncodeClose(frame.StreamID, CloseConnectFailed); err == nil {
				_ = m.sendFrame(closeFrame)
			}
			return nil
		}
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return ErrMuxClosed
		}
		if _, exists := m.streams[frame.StreamID]; exists {
			m.mu.Unlock()
			return fmt.Errorf("%w: duplicate stream id %d", ErrInvalidStream, frame.StreamID)
		}
		if len(m.streams) >= m.cfg.MaxStreams {
			m.mu.Unlock()
			if closeFrame, err := EncodeClose(frame.StreamID, CloseLimitReached); err == nil {
				_ = m.sendFrame(closeFrame)
			}
			return nil
		}
		// Register synchronously before dialing so early DATA frames are buffered.
		s := newMuxStream(frame.StreamID, m, m.cfg.StreamWindow)
		m.streams[frame.StreamID] = s
		m.mu.Unlock()

		go func() {
			conn, err := m.cfg.OnOpen(frame.StreamID, frame.RemotePort)
			if err != nil || conn == nil {
				m.resetStream(frame.StreamID, CloseConnectFailed)
				return
			}
			s.attachConn(conn)
		}()
		return nil

	case FrameData:
		m.mu.Lock()
		s := m.streams[frame.StreamID]
		m.mu.Unlock()
		if s == nil {
			return nil
		}
		if err := s.enqueueData(frame.Data); err != nil {
			if errors.Is(err, ErrMaxStreams) {
				m.resetStream(frame.StreamID, CloseLimitReached)
			}
		}
		return nil

	case FrameWindow:
		m.mu.Lock()
		s := m.streams[frame.StreamID]
		m.mu.Unlock()
		if s != nil {
			s.addSendWindow(frame.Window)
		}
		return nil

	case FrameClose:
		if frame.Reason == CloseEOF {
			m.mu.Lock()
			s := m.streams[frame.StreamID]
			m.mu.Unlock()
			if s != nil {
				if s.markRemoteEOF() {
					m.removeAndClose(frame.StreamID)
				}
			}
			return nil
		}
		m.removeAndClose(frame.StreamID)
		return nil

	default:
		return fmt.Errorf("%w: %s", ErrUnknownType, frame.Type)
	}
}

func (m *Mux) resetStream(id uint32, reason CloseReason) {
	removed := m.removeAndClose(id)
	if removed {
		if frame, err := EncodeClose(id, reason); err == nil {
			_ = m.sendFrame(frame)
		}
	}
}

func (m *Mux) removeAndClose(id uint32) bool {
	m.mu.Lock()
	s, ok := m.streams[id]
	if ok {
		delete(m.streams, id)
	}
	m.mu.Unlock()
	if ok {
		s.close()
	}
	return ok
}

// Close tears down all active streams and stops background goroutines.
func (m *Mux) Close() {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		streams := make([]*muxStream, 0, len(m.streams))
		for id, s := range m.streams {
			streams = append(streams, s)
			delete(m.streams, id)
		}
		m.mu.Unlock()
		close(m.done)
		for _, s := range streams {
			s.close()
		}
		if m.cfg.OnClose != nil {
			m.cfg.OnClose()
		}
	})
}

func (m *Mux) reapLoop() {
	ticker := time.NewTicker(m.cfg.ReapInterval)
	defer ticker.Stop()
	for {
		select {
		case <-m.done:
			return
		case now := <-ticker.C:
			cutoff := now.Add(-m.cfg.IdleTimeout)
			var expired []uint32
			m.mu.Lock()
			for id, s := range m.streams {
				if s.lastActive().Before(cutoff) {
					expired = append(expired, id)
				}
			}
			m.mu.Unlock()
			for _, id := range expired {
				m.resetStream(id, CloseIdleTimeout)
			}
		}
	}
}

func (m *Mux) keepaliveLoop() {
	ticker := time.NewTicker(m.cfg.PingInterval)
	defer ticker.Stop()
	var payload [8]byte
	for {
		select {
		case <-m.done:
			return
		case now := <-ticker.C:
			if m.cfg.PongTimeout > 0 {
				last := time.Unix(0, m.lastPong.Load())
				if now.Sub(last) > m.cfg.PongTimeout {
					m.Close()
					return
				}
			}
			binary.BigEndian.PutUint64(payload[:], uint64(now.UnixNano()))
			if frame, err := EncodePing(payload[:]); err == nil {
				if err := m.sendFrame(frame); err != nil {
					m.Close()
					return
				}
			}
		}
	}
}
