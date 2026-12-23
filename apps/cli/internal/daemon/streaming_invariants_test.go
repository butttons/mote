package daemon

import (
	"bufio"
	"net"
	"sync"
	"testing"
	"time"
)

func TestStreamingLatencyInvariants(t *testing.T) {
	if DefaultWSBackpressureBytes > 256*1024 {
		t.Fatalf("DefaultWSBackpressureBytes = %d exceeds 256 KiB budget", DefaultWSBackpressureBytes)
	}
	if androidPipeIdleFlushMs > 20 {
		t.Fatalf("androidPipeIdleFlushMs = %d exceeds 20ms budget", androidPipeIdleFlushMs)
	}
	if videoQualityProfiles[VideoQuality1080p].iosMaxBitrate > 3_500_000 {
		t.Fatalf("1080p iosMaxBitrate = %d exceeds 3.5 Mbps budget", videoQualityProfiles[VideoQuality1080p].iosMaxBitrate)
	}
	if videoQualityProfiles[VideoQuality720p].androidMaxDim == 0 || videoQualityProfiles[VideoQuality540p].androidMaxDim == 0 {
		t.Fatalf("Android 720p/540p profiles must set androidMaxDim for screenrecord --size downscaling")
	}
	copyArgs := BuildRecordingFfmpegArgs("/tmp/out.mp4", ResolutionOriginal, Fps60, "darwin")
	foundAudStrip := false
	for i := 0; i+1 < len(copyArgs); i++ {
		if copyArgs[i] == "-bsf:v" && copyArgs[i+1] == "filter_units=remove_types=9" {
			foundAudStrip = true
			break
		}
	}
	if !foundAudStrip {
		t.Fatalf("expected copy recording args to strip trailing AUD NAL via -bsf:v filter_units=remove_types=9, got %#v", copyArgs)
	}
}

func TestWSClientTextPreemptsQueuedBinaryFrames(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()

	wc := &wsConn{conn: serverConn}
	c := &wsClient{conn: wc, writeDone: make(chan struct{})}
	c.cond = sync.NewCond(&c.mu)
	// Do not start writeLoop until both queues are populated to deterministically verify ordering.
	c.enqueue(wsOpcodeBinary, []byte{0, 1, 2, 3})
	c.enqueue(wsOpcodeBinary, []byte{0, 4, 5, 6})
	c.enqueuePriority(wsOpcodeText, []byte(`{"type":"pong","t":1}`))

	if len(c.ctrlQueue) != 1 || len(c.queue) != 2 {
		t.Fatalf("expected 1 ctrl + 2 binary queued, got %d + %d", len(c.ctrlQueue), len(c.queue))
	}

	go c.writeLoop()
	_ = clientConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	reader := &wsConn{conn: clientConn, br: bufio.NewReader(clientConn)}
	op1, payload1, err := reader.readMessage()
	if err != nil {
		t.Fatalf("read first frame: %v", err)
	}
	if op1 != wsOpcodeText || string(payload1) != `{"type":"pong","t":1}` {
		t.Fatalf("expected priority text frame first, got opcode=%d payload=%q", op1, string(payload1))
	}
	op2, _, err := reader.readMessage()
	if err != nil || op2 != wsOpcodeBinary {
		t.Fatalf("expected binary frame second, got opcode=%d err=%v", op2, err)
	}
	c.Terminate()
	<-c.writeDone
}
