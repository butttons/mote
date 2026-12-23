package daemon

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
)

const (
	NALTypeNonIDR = 1
	NALTypeIDR    = 5
	NALTypeSEI    = 6
	NALTypeSPS    = 7
	NALTypePPS    = 8
	NALTypeAUD    = 9
)

var StartCode4 = []byte{0x00, 0x00, 0x00, 0x01}

type StartCodeMatch struct {
	Index  int
	Length int
}

func FindStartCode(buffer []byte, from int) *StartCodeMatch {
	limit := len(buffer) - 3
	if from < 0 {
		from = 0
	}
	for i := from; i <= limit; i++ {
		if buffer[i] != 0x00 || buffer[i+1] != 0x00 {
			continue
		}
		if buffer[i+2] == 0x01 {
			if i > from && buffer[i-1] == 0x00 {
				return &StartCodeMatch{Index: i - 1, Length: 4}
			}
			return &StartCodeMatch{Index: i, Length: 3}
		}
		if i+3 < len(buffer) && buffer[i+2] == 0x00 && buffer[i+3] == 0x01 {
			return &StartCodeMatch{Index: i, Length: 4}
		}
	}
	return nil
}

func ParseNalType(nalPayload []byte) int {
	if len(nalPayload) == 0 {
		return -1
	}
	return int(nalPayload[0] & 0x1f)
}

func ExtractCodecStringFromSPS(spsPayload []byte) string {
	if len(spsPayload) < 4 || ParseNalType(spsPayload) != NALTypeSPS {
		return ""
	}
	return fmt.Sprintf("avc1.%02X%02X%02X", spsPayload[1], spsPayload[2], spsPayload[3])
}

type H264AccessUnit struct {
	Keyframe bool
	Data     []byte
	SPS      []byte
	PPS      []byte
}

func EncodeH264Frame(payload []byte, keyframe bool) []byte {
	frame := make([]byte, 1+len(payload))
	if keyframe {
		frame[0] = 1
	}
	copy(frame[1:], payload)
	return frame
}

func withStartCode(payload []byte) []byte {
	out := make([]byte, 0, 4+len(payload))
	out = append(out, StartCode4...)
	out = append(out, payload...)
	return out
}

type AnnexBParser struct {
	mu              sync.Mutex
	buffer          []byte
	pendingVcl      [][]byte
	pendingKeyframe bool
	cachedSps       []byte
	cachedPps       []byte
}

func NewAnnexBParser() *AnnexBParser {
	return &AnnexBParser{}
}

func (p *AnnexBParser) SPS() []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]byte{}, p.cachedSps...)
}
func (p *AnnexBParser) PPS() []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]byte{}, p.cachedPps...)
}
func (p *AnnexBParser) HasPendingData() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.buffer) > 0 || len(p.pendingVcl) > 0
}

func (p *AnnexBParser) Reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.buffer = nil
	p.pendingVcl = nil
	p.pendingKeyframe = false
}

func (p *AnnexBParser) Push(chunk []byte) []H264AccessUnit {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := []H264AccessUnit{}
	if len(chunk) == 0 {
		return out
	}
	p.buffer = append(p.buffer, chunk...)
	first := FindStartCode(p.buffer, 0)
	if first == nil {
		if len(p.buffer) > 3 {
			tail := make([]byte, 3)
			copy(tail, p.buffer[len(p.buffer)-3:])
			p.buffer = tail
		}
		return out
	}
	if first.Index > 0 {
		p.buffer = append([]byte{}, p.buffer[first.Index:]...)
		first = &StartCodeMatch{Index: 0, Length: first.Length}
	}
	for first != nil {
		nalStart := first.Index + first.Length
		next := FindStartCode(p.buffer, nalStart)
		if next == nil {
			if first.Index > 0 {
				p.buffer = append([]byte{}, p.buffer[first.Index:]...)
			}
			if len(p.pendingVcl) > 0 && len(p.buffer) > first.Length {
				trailingType := int(p.buffer[first.Length] & 0x1f)
				if trailingType == NALTypeAUD || trailingType == NALTypeSPS || trailingType == NALTypePPS {
					p.emitPending(&out)
				}
			}
			break
		}
		nalPayload := p.buffer[nalStart:next.Index]
		if len(nalPayload) > 0 {
			copied := make([]byte, len(nalPayload))
			copy(copied, nalPayload)
			p.handleNal(copied, &out)
		}
		first = next
	}
	return out
}

func (p *AnnexBParser) Flush() []H264AccessUnit {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := []H264AccessUnit{}
	if len(p.buffer) > 0 {
		start := FindStartCode(p.buffer, 0)
		if start != nil {
			nalPayload := p.buffer[start.Index+start.Length:]
			if len(nalPayload) > 0 {
				copied := append([]byte{}, nalPayload...)
				p.handleNal(copied, &out)
			}
		}
		p.buffer = nil
	}
	p.emitPending(&out)
	return out
}

func (p *AnnexBParser) FlushIdle() []H264AccessUnit {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := []H264AccessUnit{}
	if len(p.buffer) > 0 {
		start := FindStartCode(p.buffer, 0)
		if start != nil && start.Index == 0 {
			nalPayload := p.buffer[start.Length:]
			nalType := ParseNalType(nalPayload)
			if len(nalPayload) > 0 && (nalType == NALTypeIDR || nalType == NALTypeNonIDR) {
				copied := append([]byte{}, nalPayload...)
				p.buffer = nil
				p.handleNal(copied, &out)
			}
		}
	}
	p.emitPending(&out)
	return out
}

func (p *AnnexBParser) handleNal(nalPayload []byte, out *[]H264AccessUnit) {
	nalType := ParseNalType(nalPayload)
	switch nalType {
	case NALTypeSPS:
		p.emitPending(out)
		p.cachedSps = append([]byte{}, nalPayload...)
	case NALTypePPS:
		p.emitPending(out)
		p.cachedPps = append([]byte{}, nalPayload...)
	case NALTypeAUD, NALTypeSEI:
		p.emitPending(out)
	case NALTypeIDR:
		if len(p.pendingVcl) > 0 && !p.pendingKeyframe {
			p.emitPending(out)
		}
		p.pendingKeyframe = true
		p.pendingVcl = append(p.pendingVcl, append([]byte{}, nalPayload...))
	case NALTypeNonIDR:
		isNewPicture := len(nalPayload) >= 2 && (nalPayload[1]&0x80) != 0
		if len(p.pendingVcl) > 0 && (p.pendingKeyframe || isNewPicture) {
			p.emitPending(out)
		}
		p.pendingKeyframe = false
		p.pendingVcl = append(p.pendingVcl, append([]byte{}, nalPayload...))
	}
}

func (p *AnnexBParser) emitPending(out *[]H264AccessUnit) {
	if len(p.pendingVcl) == 0 {
		return
	}
	parts := [][]byte{}
	if p.pendingKeyframe {
		if len(p.cachedSps) > 0 {
			parts = append(parts, withStartCode(p.cachedSps))
		}
		if len(p.cachedPps) > 0 {
			parts = append(parts, withStartCode(p.cachedPps))
		}
	}
	for _, vcl := range p.pendingVcl {
		parts = append(parts, withStartCode(vcl))
	}
	data := bytes.Join(parts, nil)
	*out = append(*out, H264AccessUnit{
		Keyframe: p.pendingKeyframe,
		Data:     data,
		SPS:      append([]byte{}, p.cachedSps...),
		PPS:      append([]byte{}, p.cachedPps...),
	})
	p.pendingVcl = nil
	p.pendingKeyframe = false
}

var (
	_ = strings.ToLower
	_ = hex.EncodeToString
)
