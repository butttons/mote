package forward

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// FrameType identifies the binary tunnel frame carried inside a WebSocket binary message.
type FrameType uint8

const (
	FrameOpen   FrameType = 0x01
	FrameData   FrameType = 0x02
	FrameClose  FrameType = 0x03
	FramePing   FrameType = 0x05
	FramePong   FrameType = 0x06
	FrameWindow FrameType = 0x07
)

func (t FrameType) String() string {
	switch t {
	case FrameOpen:
		return "OPEN"
	case FrameData:
		return "DATA"
	case FrameClose:
		return "CLOSE"
	case FramePing:
		return "PING"
	case FramePong:
		return "PONG"
	case FrameWindow:
		return "WINDOW"
	default:
		return fmt.Sprintf("UNKNOWN(0x%02x)", uint8(t))
	}
}

// CloseReason classifies a stream CLOSE frame.
// CloseEOF performs a graceful half-close (write-side EOF); all other reasons
// immediately tear down both directions of the stream.
type CloseReason uint8

const (
	CloseEOF           CloseReason = 0
	CloseReset         CloseReason = 1
	CloseConnectFailed CloseReason = 2
	CloseIdleTimeout   CloseReason = 3
	CloseLimitReached  CloseReason = 4
	CloseShutdown      CloseReason = 5
	CloseProtocolError CloseReason = 6
)

func (r CloseReason) String() string {
	switch r {
	case CloseEOF:
		return "eof"
	case CloseReset:
		return "reset"
	case CloseConnectFailed:
		return "connect_failed"
	case CloseIdleTimeout:
		return "idle_timeout"
	case CloseLimitReached:
		return "limit_reached"
	case CloseShutdown:
		return "shutdown"
	case CloseProtocolError:
		return "protocol_error"
	default:
		return fmt.Sprintf("reason(%d)", uint8(r))
	}
}

const (
	// FrameHeaderSize is 1 byte type + 4 bytes big-endian stream ID.
	FrameHeaderSize = 5

	// MaxFramePayload caps the decoded payload size of a DATA frame (1 MiB).
	MaxFramePayload = 1 << 20

	// MaxPingPayload matches RFC 6455 control-frame limits.
	MaxPingPayload = 125

	// Control message types carried over WebSocket text frames.
	MsgTypeInit  = "forward.init"
	MsgTypeReady = "forward.ready"
	MsgTypeError = "forward.error"

	// Error codes returned in ErrorResponse / HTTP error responses.
	ErrCodePortInUse        = "PORT_IN_USE"
	ErrCodeForwardDisabled  = "FORWARD_DISABLED"
	ErrCodeLimitExceeded    = "LIMIT_EXCEEDED"
	ErrCodeInvalidRequest   = "INVALID_REQUEST"
	ErrCodeAdbReverseFailed = "ADB_REVERSE_FAILED"
)

var (
	ErrFrameTooShort = errors.New("forward frame too short")
	ErrUnknownType   = errors.New("unknown forward frame type")
	ErrInvalidStream = errors.New("invalid stream id")
	ErrBadPayload    = errors.New("invalid forward frame payload")
)

// Frame is a decoded binary frame.
type Frame struct {
	Type       FrameType
	StreamID   uint32
	RemotePort uint16      // set for FrameOpen
	Data       []byte      // set for FrameData, FramePing, FramePong
	Reason     CloseReason // set for FrameClose
	Window     uint32      // set for FrameWindow
}

// InitRequest is sent by the CLI as the first WebSocket text message.
type InitRequest struct {
	Type     string        `json:"type"`
	Ports    []PortMapping `json:"ports"`
	AutoPort bool          `json:"autoPort,omitempty"`
}

// ReadyMapping describes a bound daemon-side loopback port.
type ReadyMapping struct {
	LocalPort  int    `json:"localPort"`
	RemotePort int    `json:"remotePort"`
	Addr       string `json:"addr"`
	AutoPicked bool   `json:"autoPicked,omitempty"`
}

// ReadyResponse is sent by the daemon once all listeners (and adb reverse
// entries on Android) are bound and ready to accept connections.
type ReadyResponse struct {
	Type     string         `json:"type"`
	Platform string         `json:"platform,omitempty"`
	Mappings []ReadyMapping `json:"mappings"`
}

// ErrorResponse is sent by the daemon as a WebSocket text message on error.
type ErrorResponse struct {
	Type    string `json:"type"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Port    int    `json:"port,omitempty"`
}

// EncodeOpen encodes an OPEN(streamID, remotePort) frame.
func EncodeOpen(streamID uint32, remotePort uint16) ([]byte, error) {
	if streamID == 0 {
		return nil, ErrInvalidStream
	}
	if remotePort == 0 {
		return nil, fmt.Errorf("%w: remote port must be non-zero", ErrBadPayload)
	}
	buf := make([]byte, FrameHeaderSize+2)
	buf[0] = byte(FrameOpen)
	binary.BigEndian.PutUint32(buf[1:5], streamID)
	binary.BigEndian.PutUint16(buf[5:7], remotePort)
	return buf, nil
}

// EncodeData encodes a DATA(streamID, payload) frame.
func EncodeData(streamID uint32, payload []byte) ([]byte, error) {
	if streamID == 0 {
		return nil, ErrInvalidStream
	}
	if len(payload) > MaxFramePayload {
		return nil, fmt.Errorf("%w: payload %d exceeds max %d", ErrBadPayload, len(payload), MaxFramePayload)
	}
	buf := make([]byte, FrameHeaderSize+len(payload))
	buf[0] = byte(FrameData)
	binary.BigEndian.PutUint32(buf[1:5], streamID)
	copy(buf[FrameHeaderSize:], payload)
	return buf, nil
}

// EncodeClose encodes a CLOSE(streamID, reason) frame.
func EncodeClose(streamID uint32, reason CloseReason) ([]byte, error) {
	if streamID == 0 {
		return nil, ErrInvalidStream
	}
	buf := make([]byte, FrameHeaderSize+1)
	buf[0] = byte(FrameClose)
	binary.BigEndian.PutUint32(buf[1:5], streamID)
	buf[5] = byte(reason)
	return buf, nil
}

// EncodePing encodes a PING frame with optional opaque payload.
func EncodePing(payload []byte) ([]byte, error) {
	if len(payload) > MaxPingPayload {
		return nil, fmt.Errorf("%w: ping payload %d exceeds max %d", ErrBadPayload, len(payload), MaxPingPayload)
	}
	buf := make([]byte, FrameHeaderSize+len(payload))
	buf[0] = byte(FramePing)
	copy(buf[FrameHeaderSize:], payload)
	return buf, nil
}

// EncodePong encodes a PONG frame echoing the ping payload.
func EncodePong(payload []byte) ([]byte, error) {
	if len(payload) > MaxPingPayload {
		return nil, fmt.Errorf("%w: pong payload %d exceeds max %d", ErrBadPayload, len(payload), MaxPingPayload)
	}
	buf := make([]byte, FrameHeaderSize+len(payload))
	buf[0] = byte(FramePong)
	copy(buf[FrameHeaderSize:], payload)
	return buf, nil
}

// EncodeWindow encodes a WINDOW(streamID, delta) flow-control credit frame.
func EncodeWindow(streamID, delta uint32) ([]byte, error) {
	if streamID == 0 {
		return nil, ErrInvalidStream
	}
	if delta == 0 {
		return nil, fmt.Errorf("%w: window delta must be positive", ErrBadPayload)
	}
	buf := make([]byte, FrameHeaderSize+4)
	buf[0] = byte(FrameWindow)
	binary.BigEndian.PutUint32(buf[1:5], streamID)
	binary.BigEndian.PutUint32(buf[5:9], delta)
	return buf, nil
}

// DecodeFrame validates and decodes a single binary frame.
func DecodeFrame(raw []byte) (Frame, error) {
	if len(raw) < FrameHeaderSize {
		return Frame{}, fmt.Errorf("%w: got %d bytes", ErrFrameTooShort, len(raw))
	}
	ft := FrameType(raw[0])
	streamID := binary.BigEndian.Uint32(raw[1:5])
	payload := raw[FrameHeaderSize:]

	switch ft {
	case FrameOpen:
		if streamID == 0 {
			return Frame{}, ErrInvalidStream
		}
		if len(payload) != 2 {
			return Frame{}, fmt.Errorf("%w: OPEN payload must be 2 bytes, got %d", ErrBadPayload, len(payload))
		}
		port := binary.BigEndian.Uint16(payload)
		if port == 0 {
			return Frame{}, fmt.Errorf("%w: OPEN remote port must be non-zero", ErrBadPayload)
		}
		return Frame{Type: ft, StreamID: streamID, RemotePort: port}, nil

	case FrameData:
		if streamID == 0 {
			return Frame{}, ErrInvalidStream
		}
		if len(payload) > MaxFramePayload {
			return Frame{}, fmt.Errorf("%w: DATA payload %d exceeds max %d", ErrBadPayload, len(payload), MaxFramePayload)
		}
		data := make([]byte, len(payload))
		copy(data, payload)
		return Frame{Type: ft, StreamID: streamID, Data: data}, nil

	case FrameClose:
		if streamID == 0 {
			return Frame{}, ErrInvalidStream
		}
		if len(payload) != 1 {
			return Frame{}, fmt.Errorf("%w: CLOSE payload must be 1 byte, got %d", ErrBadPayload, len(payload))
		}
		return Frame{Type: ft, StreamID: streamID, Reason: CloseReason(payload[0])}, nil

	case FramePing, FramePong:
		if streamID != 0 {
			return Frame{}, fmt.Errorf("%w: %s must have stream id 0", ErrInvalidStream, ft)
		}
		if len(payload) > MaxPingPayload {
			return Frame{}, fmt.Errorf("%w: %s payload %d exceeds max %d", ErrBadPayload, ft, len(payload), MaxPingPayload)
		}
		var data []byte
		if len(payload) > 0 {
			data = make([]byte, len(payload))
			copy(data, payload)
		}
		return Frame{Type: ft, Data: data}, nil

	case FrameWindow:
		if streamID == 0 {
			return Frame{}, ErrInvalidStream
		}
		if len(payload) != 4 {
			return Frame{}, fmt.Errorf("%w: WINDOW payload must be 4 bytes, got %d", ErrBadPayload, len(payload))
		}
		delta := binary.BigEndian.Uint32(payload)
		if delta == 0 {
			return Frame{}, fmt.Errorf("%w: WINDOW delta must be positive", ErrBadPayload)
		}
		return Frame{Type: ft, StreamID: streamID, Window: delta}, nil

	default:
		return Frame{}, fmt.Errorf("%w: 0x%02x", ErrUnknownType, raw[0])
	}
}
