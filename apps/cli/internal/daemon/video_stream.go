package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type VideoCodec string

const (
	VideoCodecH264 VideoCodec = "h264"
	VideoCodecJPEG VideoCodec = "jpeg"
)

type VideoQuality string

const (
	VideoQualityOriginal VideoQuality = "original"
	VideoQuality1080p    VideoQuality = "1080p"
	VideoQuality720p     VideoQuality = "720p"
	VideoQuality540p     VideoQuality = "540p"
)

type videoQualityProfile struct {
	iosMaxDim      int
	iosMaxBitrate  int
	iosMinBitrate  int
	iosBppMillis   int
	androidMaxDim  int
	androidBitrate string
}

var videoQualityProfiles = map[VideoQuality]videoQualityProfile{
	VideoQualityOriginal: {iosMaxDim: 0, iosMaxBitrate: 8_000_000, iosMinBitrate: 3_000_000, iosBppMillis: 70, androidMaxDim: 0, androidBitrate: "6000000"},
	VideoQuality1080p:    {iosMaxDim: 1440, iosMaxBitrate: 3_000_000, iosMinBitrate: 1_200_000, iosBppMillis: 40, androidMaxDim: 1440, androidBitrate: "2500000"},
	VideoQuality720p:     {iosMaxDim: 1024, iosMaxBitrate: 2_000_000, iosMinBitrate: 800_000, iosBppMillis: 35, androidMaxDim: 1024, androidBitrate: "1500000"},
	VideoQuality540p:     {iosMaxDim: 720, iosMaxBitrate: 1_000_000, iosMinBitrate: 500_000, iosBppMillis: 30, androidMaxDim: 720, androidBitrate: "800000"},
}

// computeAndroidScreenrecordSize returns 16-aligned aspect-preserving dimensions
// capped at maxDim on the long edge (or native dimensions when maxDim <= 0).
func computeAndroidScreenrecordSize(width, height, maxDim int) (int, int, string) {
	if width <= 0 || height <= 0 {
		return width, height, ""
	}
	if maxDim <= 0 || (width <= maxDim && height <= maxDim) {
		return width, height, ""
	}
	var w, h int
	if width >= height {
		scale := float64(maxDim) / float64(width)
		w = (int(math.Round(float64(width)*scale)) / 16) * 16
		h = (int(math.Round(float64(height)*scale)) / 16) * 16
	} else {
		scale := float64(maxDim) / float64(height)
		w = (int(math.Round(float64(width)*scale)) / 16) * 16
		h = (int(math.Round(float64(height)*scale)) / 16) * 16
	}
	if w < 16 {
		w = 16
	}
	if h < 16 {
		h = 16
	}
	return w, h, fmt.Sprintf("%dx%d", w, h)
}

func NormalizeVideoQuality(raw string) (VideoQuality, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(VideoQualityOriginal):
		return VideoQualityOriginal, true
	case string(VideoQuality1080p):
		return VideoQuality1080p, true
	case string(VideoQuality720p):
		return VideoQuality720p, true
	case string(VideoQuality540p):
		return VideoQuality540p, true
	default:
		return "", false
	}
}

func ParseVideoQualityRequest(raw []byte) (VideoQuality, bool) {
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", false
	}
	record, ok := parsed.(map[string]any)
	if !ok {
		return "", false
	}
	if typ, _ := record["type"].(string); typ != "quality" {
		return "", false
	}
	q, _ := record["quality"].(string)
	return NormalizeVideoQuality(q)
}

type VideoQualityController interface {
	SetQuality(quality VideoQuality)
}

type VideoRecordingAwareQualityController interface {
	SetQualityForRecording(quality VideoQuality, recording bool)
}

type VideoConfigMessage struct {
	Type   string     `json:"type"`
	Codec  VideoCodec `json:"codec"`
	Width  int        `json:"width"`
	Height int        `json:"height"`
}

type VideoPongMessage struct {
	Type string  `json:"type"`
	T    float64 `json:"t"`
}

func ParseVideoPing(raw []byte) (float64, bool) {
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return 0, false
	}
	record, ok := parsed.(map[string]any)
	if !ok {
		return 0, false
	}
	if typ, _ := record["type"].(string); typ != "ping" {
		return 0, false
	}
	t, ok := record["t"].(float64)
	if !ok || math.IsNaN(t) || math.IsInf(t, 0) {
		return 0, false
	}
	return t, true
}

func ParseVideoKeyframeRequest(raw []byte) bool {
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return false
	}
	record, ok := parsed.(map[string]any)
	if !ok {
		return false
	}
	typ, _ := record["type"].(string)
	return typ == "keyframe"
}

type VideoSessionTarget struct {
	SessionID string
	Platform  string
	UDID      string
	Serial    string
	Width     int
	Height    int
	DisplayID int
	// ClientID / ClientLabel identify the viewer that opened the socket (from ?clientId=&clientLabel=).
	ClientID    string
	ClientLabel string
}

type VideoSourceCallbacks struct {
	OnConfig         func(config VideoConfigMessage)
	OnH264AccessUnit func(unit H264AccessUnit)
	OnJpegFrame      func(frame []byte)
	OnFatalError     func(reason string)
}

type VideoSourceHandle interface {
	RequestKeyframe()
	Stop()
}

type VideoSourceFactory func(target VideoSessionTarget, callbacks VideoSourceCallbacks) VideoSourceHandle

type FrameCapturer interface {
	CaptureFrame(id string) ([]byte, *ApiError)
}

const (
	androidScreenrecordTimeLimitSec = 180
	androidScreenrecordRestartMs    = 170000
	androidScreenrecordBitrate      = "2500000"
	androidPipeIdleFlushMs          = 18
	androidKeyframeRotateCooldownMs = 1500
	DefaultWSBackpressureBytes      = 256 * 1024
	keyframeRequestCooldownMs       = 500
	maxGOPReplayFrames              = 120
	maxGOPReplayBytes               = 4 * 1024 * 1024
	iosHelperFPS                    = "60"
	iosHelperBitrate                = "0"
)

type noopVideoSource struct{}

func (*noopVideoSource) RequestKeyframe() {}
func (*noopVideoSource) Stop()            {}

func startJpegFallbackSource(target VideoSessionTarget, callbacks VideoSourceCallbacks, capturer FrameCapturer, manager any) VideoSourceHandle {
	stopped := atomic.Bool{}
	callbacks.OnConfig(VideoConfigMessage{Type: "config", Codec: VideoCodecJPEG, Width: target.Width, Height: target.Height})
	stopCh := make(chan struct{})
	var activeMu sync.Mutex
	var activeCancel func()
	go func() {
		for {
			if stopped.Load() {
				return
			}
			var frame []byte
			if target.Platform == "ios" && target.UDID != "" {
				frame = captureIosJpegFrame(target.UDID, stopCh, &activeMu, &activeCancel)
			}
			if len(frame) == 0 && !stopped.Load() && capturer != nil {
				if captured, apiErr := capturer.CaptureFrame(target.SessionID); apiErr == nil {
					frame = captured
				}
			}
			if stopped.Load() {
				return
			}
			if len(frame) > 0 {
				callbacks.OnJpegFrame(frame)
			}
			timer := time.NewTimer(16 * time.Millisecond)
			select {
			case <-stopCh:
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
	return &functionVideoSource{stop: func() {
		if stopped.Swap(true) {
			return
		}
		close(stopCh)
		activeMu.Lock()
		if activeCancel != nil {
			activeCancel()
		}
		activeMu.Unlock()
	}}
}

func captureIosJpegFrame(udid string, stopCh chan struct{}, activeMu *sync.Mutex, activeCancel *func()) []byte {
	tmpFile := filepath.Join(os.TempDir(), "mote-vframe-"+randomHex(5)+".jpg")
	defer os.Remove(tmpFile)
	cmd := exec.Command("xcrun", "simctl", "io", udid, "screenshot", "--type=jpeg", "--mask=ignored", tmpFile)
	if err := cmd.Start(); err != nil {
		return nil
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return nil
		}
	case <-stopCh:
		_ = cmd.Process.Kill()
		return nil
	}
	data, err := os.ReadFile(tmpFile)
	if err != nil {
		return nil
	}
	return data
}

type functionVideoSource struct {
	requestKeyframe        func()
	setQuality             func(VideoQuality)
	setQualityForRecording func(VideoQuality, bool)
	stop                   func()
}

func (s *functionVideoSource) RequestKeyframe() {
	if s.requestKeyframe != nil {
		s.requestKeyframe()
	}
}
func (s *functionVideoSource) SetQuality(quality VideoQuality) {
	if s.setQuality != nil {
		s.setQuality(quality)
	}
}
func (s *functionVideoSource) SetQualityForRecording(quality VideoQuality, recording bool) {
	if s.setQualityForRecording != nil {
		s.setQualityForRecording(quality, recording)
		return
	}
	if s.setQuality != nil {
		s.setQuality(quality)
	}
}
func (s *functionVideoSource) Stop() {
	if s.stop != nil {
		s.stop()
	}
}

func startAndroidH264Source(target VideoSessionTarget, callbacks VideoSourceCallbacks, config *Config, capturer FrameCapturer) VideoSourceHandle {
	sdkPaths := []string{}
	if config != nil {
		sdkPaths = config.AndroidSdkPaths
	}
	adbBin := findAdbBinarySync(sdkPaths)
	serial := target.Serial
	if serial == "" {
		serial = target.UDID
	}
	if adbBin == "" || serial == "" {
		return startJpegFallbackSource(target, callbacks, capturer, nil)
	}
	var mu sync.Mutex
	stopped := false
	var proc *managedProcess
	var restartTimer *time.Timer
	var retryTimer *time.Timer
	var idleFlushTimer *time.Timer
	var fallback VideoSourceHandle
	quickFailures := 0
	hasProducedFrame := false
	var lastKeyframeRotateMs int64
	var activeProc *managedProcess
	var rotatingPtr *bool
	parser := NewAnnexBParser()
	bitrate := strings.TrimSpace(os.Getenv("MOTE_ANDROID_VIDEO_BITRATE"))
	if bitrate == "" {
		bitrate = androidScreenrecordBitrate
	}
	maxDim := videoQualityProfiles[VideoQuality1080p].androidMaxDim
	encW, encH, sizeArg := computeAndroidScreenrecordSize(target.Width, target.Height, maxDim)
	if encW <= 0 || encH <= 0 {
		encW, encH = target.Width, target.Height
	}

	callbacks.OnConfig(VideoConfigMessage{Type: "config", Codec: VideoCodecH264, Width: encW, Height: encH})

	clearTimer := func(t **time.Timer) {
		if *t != nil {
			(*t).Stop()
			*t = nil
		}
	}
	emitUnits := func(units []H264AccessUnit) {
		for _, unit := range units {
			mu.Lock()
			if stopped {
				mu.Unlock()
				return
			}
			hasProducedFrame = true
			quickFailures = 0
			mu.Unlock()
			callbacks.OnH264AccessUnit(unit)
		}
	}
	var spawnRecorder func()
	spawnRecorder = func() {
		mu.Lock()
		if stopped {
			mu.Unlock()
			return
		}
		clearTimer(&restartTimer)
		clearTimer(&retryTimer)
		clearTimer(&idleFlushTimer)
		currentBitrate := bitrate
		currentSizeArg := sizeArg
		mu.Unlock()
		parser.Reset()
		startedAt := time.Now()
		srArgs := []string{"-s", serial, "exec-out", "screenrecord"}
		if currentSizeArg != "" {
			srArgs = append(srArgs, "--size", currentSizeArg)
		}
		srArgs = append(srArgs,
			"--output-format=h264",
			"--bit-rate="+currentBitrate,
			"--time-limit=180",
			"-",
		)
		cmd := exec.Command(adbBin, srArgs...)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			mu.Lock()
			if !stopped && !hasProducedFrame && fallback == nil {
				fallback = startJpegFallbackSource(target, callbacks, capturer, nil)
			}
			mu.Unlock()
			return
		}
		stderr, _ := cmd.StderrPipe()
		newProc, err := startManagedProcess(cmd)
		if err != nil {
			mu.Lock()
			if !stopped && !hasProducedFrame && fallback == nil {
				fallback = startJpegFallbackSource(target, callbacks, capturer, nil)
			}
			mu.Unlock()
			return
		}
		mu.Lock()
		proc = newProc
		if stopped {
			mu.Unlock()
			newProc.Terminate()
			return
		}
		rotating := false
		activeProc = newProc
		rotatingPtr = &rotating
		restartTimer = time.AfterFunc(androidScreenrecordRestartMs*time.Millisecond, func() {
			mu.Lock()
			if stopped || proc != newProc {
				mu.Unlock()
				return
			}
			rotating = true
			mu.Unlock()
			newProc.Terminate()
		})
		mu.Unlock()
		go func() { _, _ = io.Copy(io.Discard, stderr) }()
		go func() {
			buf := make([]byte, 64*1024)
			for {
				n, readErr := stdout.Read(buf)
				if n > 0 {
					chunk := append([]byte{}, buf[:n]...)
					mu.Lock()
					active := !stopped && proc == newProc
					clearTimer(&idleFlushTimer)
					mu.Unlock()
					if active {
						emitUnits(parser.Push(chunk))
						if parser.HasPendingData() {
							mu.Lock()
							if !stopped && proc == newProc {
								idleFlushTimer = time.AfterFunc(androidPipeIdleFlushMs*time.Millisecond, func() {
									mu.Lock()
									activeNow := !stopped && proc == newProc
									mu.Unlock()
									if activeNow {
										emitUnits(parser.FlushIdle())
									}
								})
							}
							mu.Unlock()
						}
					}
				}
				if readErr != nil {
					return
				}
			}
		}()
		go func() {
			<-newProc.Done()
			mu.Lock()
			clearTimer(&idleFlushTimer)
			clearTimer(&restartTimer)
			if stopped || proc != newProc {
				mu.Unlock()
				return
			}
			mu.Unlock()
			emitUnits(parser.Flush())
			mu.Lock()
			proc = nil
			if rotating {
				mu.Unlock()
				spawnRecorder()
				return
			}
			ranMs := time.Since(startedAt).Milliseconds()
			if ranMs < 1500 && !hasProducedFrame {
				quickFailures++
				if quickFailures >= 2 {
					if fallback == nil {
						fallback = startJpegFallbackSource(target, callbacks, capturer, nil)
					}
					mu.Unlock()
					return
				}
			}
			retryTimer = time.AfterFunc(300*time.Millisecond, spawnRecorder)
			mu.Unlock()
		}()
	}
	spawnRecorder()
	return &functionVideoSource{
		requestKeyframe: func() {
			mu.Lock()
			if stopped || activeProc == nil || activeProc != proc || activeProc.Exited() {
				mu.Unlock()
				return
			}
			nowMs := time.Now().UnixMilli()
			if nowMs-lastKeyframeRotateMs < androidKeyframeRotateCooldownMs {
				mu.Unlock()
				return
			}
			lastKeyframeRotateMs = nowMs
			if rotatingPtr != nil {
				*rotatingPtr = true
			}
			p := activeProc
			mu.Unlock()
			p.Terminate()
		},
		setQualityForRecording: func(quality VideoQuality, recording bool) {
			// Avoid restarting screenrecord mid-recording (preserves a single SPS/resolution in the MP4).
			if recording {
				return
			}
			profile, ok := videoQualityProfiles[quality]
			if !ok {
				return
			}
			nextW, nextH, nextSizeArg := computeAndroidScreenrecordSize(target.Width, target.Height, profile.androidMaxDim)
			mu.Lock()
			if stopped || (bitrate == profile.androidBitrate && sizeArg == nextSizeArg) {
				mu.Unlock()
				return
			}
			bitrate = profile.androidBitrate
			sizeArg = nextSizeArg
			maxDim = profile.androidMaxDim
			sizeChanged := nextW > 0 && nextH > 0 && (nextW != encW || nextH != encH)
			if sizeChanged {
				encW, encH = nextW, nextH
			}
			p := activeProc
			if p != nil && p == proc && !p.Exited() && rotatingPtr != nil {
				*rotatingPtr = true
				mu.Unlock()
				if sizeChanged {
					callbacks.OnConfig(VideoConfigMessage{Type: "config", Codec: VideoCodecH264, Width: nextW, Height: nextH})
				}
				p.Terminate()
				return
			}
			mu.Unlock()
			if sizeChanged {
				callbacks.OnConfig(VideoConfigMessage{Type: "config", Codec: VideoCodecH264, Width: nextW, Height: nextH})
			}
		},
		setQuality: func(quality VideoQuality) {
			profile, ok := videoQualityProfiles[quality]
			if !ok {
				return
			}
			nextW, nextH, nextSizeArg := computeAndroidScreenrecordSize(target.Width, target.Height, profile.androidMaxDim)
			mu.Lock()
			if stopped || (bitrate == profile.androidBitrate && sizeArg == nextSizeArg) {
				mu.Unlock()
				return
			}
			bitrate = profile.androidBitrate
			sizeArg = nextSizeArg
			maxDim = profile.androidMaxDim
			sizeChanged := nextW > 0 && nextH > 0 && (nextW != encW || nextH != encH)
			if sizeChanged {
				encW, encH = nextW, nextH
			}
			p := activeProc
			if p != nil && p == proc && !p.Exited() && rotatingPtr != nil {
				*rotatingPtr = true
				mu.Unlock()
				if sizeChanged {
					callbacks.OnConfig(VideoConfigMessage{Type: "config", Codec: VideoCodecH264, Width: nextW, Height: nextH})
				}
				p.Terminate()
				return
			}
			mu.Unlock()
			if sizeChanged {
				callbacks.OnConfig(VideoConfigMessage{Type: "config", Codec: VideoCodecH264, Width: nextW, Height: nextH})
			}
		},
		stop: func() {
			mu.Lock()
			if stopped {
				mu.Unlock()
				return
			}
			stopped = true
			clearTimer(&restartTimer)
			clearTimer(&retryTimer)
			clearTimer(&idleFlushTimer)
			p := proc
			proc = nil
			activeProc = nil
			rotatingPtr = nil
			activeFallback := fallback
			mu.Unlock()
			if p != nil {
				p.Terminate()
			}
			if activeFallback != nil {
				activeFallback.Stop()
			}
		},
	}
}

var iosReadyDimsRegex = regexp.MustCompile(`ready\s+(\d+)x(\d+)`)

func startIosH264Source(target VideoSessionTarget, callbacks VideoSourceCallbacks, capturer FrameCapturer) VideoSourceHandle {
	helperBin := EnsureIosVideoHelper()
	udid := target.UDID
	if helperBin == "" || udid == "" {
		return startJpegFallbackSource(target, callbacks, capturer, nil)
	}
	var mu sync.Mutex
	stopped := false
	var proc *managedProcess
	var fallback VideoSourceHandle
	hasProducedFrame := false
	helperReady := false
	currentWidth := target.Width
	currentHeight := target.Height
	parser := NewAnnexBParser()

	callbacks.OnConfig(VideoConfigMessage{Type: "config", Codec: VideoCodecH264, Width: currentWidth, Height: currentHeight})

	args := []string{udid, "--fps", iosHelperFPS, "--bitrate", iosHelperBitrate}
	if target.DisplayID > 0 {
		args = append(args, "--screen-id", strconv.Itoa(target.DisplayID))
	}
	if rot := DuoDisplayRotationCW(target.DisplayID); rot > 0 {
		args = append(args, "--rotate", strconv.Itoa(rot))
	}
	cmd := exec.Command(helperBin, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return startJpegFallbackSource(target, callbacks, capturer, nil)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return startJpegFallbackSource(target, callbacks, capturer, nil)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		return startJpegFallbackSource(target, callbacks, capturer, nil)
	}
	newProc, err := startManagedProcess(cmd)
	if err != nil {
		_ = stdin.Close()
		return startJpegFallbackSource(target, callbacks, capturer, nil)
	}
	proc = newProc
	var currentQuality VideoQuality = VideoQuality1080p

	handleFailure := func() {
		mu.Lock()
		defer mu.Unlock()
		if stopped {
			return
		}
		if !hasProducedFrame && fallback == nil {
			fallback = startJpegFallbackSource(target, callbacks, capturer, nil)
		} else if hasProducedFrame && callbacks.OnFatalError != nil {
			callbacks.OnFatalError("iOS video stream exited")
		}
	}

	go func() {
		buf := make([]byte, 4096)
		for {
			n, readErr := stderr.Read(buf)
			if n > 0 {
				if match := iosReadyDimsRegex.FindStringSubmatch(string(buf[:n])); match != nil {
					w := atoiSafe(match[1])
					h := atoiSafe(match[2])
					mu.Lock()
					if !stopped {
						helperReady = true
						if w > 0 && h > 0 && (w != currentWidth || h != currentHeight) {
							currentWidth = w
							currentHeight = h
							mu.Unlock()
							callbacks.OnConfig(VideoConfigMessage{Type: "config", Codec: VideoCodecH264, Width: w, Height: h})
							goto nextRead
						}
					}
					mu.Unlock()
				}
			}
		nextRead:
			if readErr != nil {
				return
			}
		}
	}()
	go func() {
		buf := make([]byte, 64*1024)
		for {
			n, readErr := stdout.Read(buf)
			if n > 0 {
				mu.Lock()
				active := !stopped && proc == newProc
				mu.Unlock()
				if active {
					units := parser.Push(append([]byte{}, buf[:n]...))
					for _, unit := range units {
						mu.Lock()
						hasProducedFrame = true
						mu.Unlock()
						callbacks.OnH264AccessUnit(unit)
					}
				}
			}
			if readErr != nil {
				return
			}
		}
	}()
	go func() {
		<-newProc.Done()
		mu.Lock()
		if proc == newProc {
			proc = nil
		}
		wasStopped := stopped
		mu.Unlock()
		if wasStopped {
			return
		}
		units := parser.Flush()
		for _, unit := range units {
			mu.Lock()
			hasProducedFrame = true
			mu.Unlock()
			callbacks.OnH264AccessUnit(unit)
		}
		handleFailure()
	}()

	return &functionVideoSource{
		requestKeyframe: func() {
			mu.Lock()
			ready := helperReady
			p := proc
			mu.Unlock()
			if ready && p != nil && !p.Exited() {
				_ = p.Signal(syscall.SIGUSR1)
			}
		},
		setQualityForRecording: func(quality VideoQuality, recording bool) {
			profile, ok := videoQualityProfiles[quality]
			if !ok {
				return
			}
			mu.Lock()
			if stopped || proc == nil || proc.Exited() || currentQuality == quality {
				mu.Unlock()
				return
			}
			currentQuality = quality
			pipe := stdin
			mu.Unlock()
			if pipe != nil {
				var line string
				if recording {
					// Keep resolution/SPS locked while recording; adapt bitrate only.
					line = fmt.Sprintf("bitrate %d %d %d\n", profile.iosMaxBitrate, profile.iosMinBitrate, profile.iosBppMillis)
				} else {
					line = fmt.Sprintf("quality %d %d %d %d\n", profile.iosMaxDim, profile.iosMaxBitrate, profile.iosMinBitrate, profile.iosBppMillis)
				}
				_, _ = io.WriteString(pipe, line)
			}
		},
		setQuality: func(quality VideoQuality) {
			profile, ok := videoQualityProfiles[quality]
			if !ok {
				return
			}
			mu.Lock()
			if stopped || proc == nil || proc.Exited() || currentQuality == quality {
				mu.Unlock()
				return
			}
			currentQuality = quality
			pipe := stdin
			mu.Unlock()
			if pipe != nil {
				line := fmt.Sprintf("quality %d %d %d %d\n", profile.iosMaxDim, profile.iosMaxBitrate, profile.iosMinBitrate, profile.iosBppMillis)
				_, _ = io.WriteString(pipe, line)
			}
		},
		stop: func() {
			mu.Lock()
			if stopped {
				mu.Unlock()
				return
			}
			stopped = true
			p := proc
			proc = nil
			pipe := stdin
			stdin = nil
			activeFallback := fallback
			fallback = nil
			mu.Unlock()
			if pipe != nil {
				_ = pipe.Close()
			}
			if p != nil {
				p.Terminate()
			}
			if activeFallback != nil {
				activeFallback.Stop()
			}
		},
	}
}

func atoiSafe(raw string) int {
	n := 0
	for _, ch := range raw {
		if ch < '0' || ch > '9' {
			return 0
		}
		n = n*10 + int(ch-'0')
	}
	return n
}

func CreateDefaultVideoSourceFactory(config *Config, capturer FrameCapturer) VideoSourceFactory {
	return func(target VideoSessionTarget, callbacks VideoSourceCallbacks) VideoSourceHandle {
		if target.Platform == "android" {
			return startAndroidH264Source(target, callbacks, config, capturer)
		}
		return startIosH264Source(target, callbacks, capturer)
	}
}

// ---------------------------------------------------------------------------
// VideoStreamHub

type videoViewerClient struct {
	sender           WSSender
	configSent       bool
	awaitingKeyframe bool
	backpressured    bool
}

type videoRecorder struct {
	sink               func([]byte)
	waitingForKeyframe bool
}

type SessionVideoBroadcaster struct {
	sessionID        string
	target           VideoSessionTarget
	onEmpty          func()
	onWsInput        WsInputHandler
	maxBufferedBytes int64

	mu              sync.Mutex
	clients         map[*videoViewerClient]bool
	recorders       map[*videoRecorder]bool
	source          VideoSourceHandle
	config          *VideoConfigMessage
	gopFrames       [][]byte
	gopBytes        int
	gopOverflowed   bool
	lastJpegFrame   []byte
	lastKeyframeReq int64
	closed          bool
	factory         VideoSourceFactory
	callbacks       VideoSourceCallbacks
}

func newSessionVideoBroadcaster(sessionID string, target VideoSessionTarget, factory VideoSourceFactory, onEmpty func(), onWsInput WsInputHandler, maxBuffered int64) *SessionVideoBroadcaster {
	if maxBuffered <= 0 {
		maxBuffered = DefaultWSBackpressureBytes
	}
	b := &SessionVideoBroadcaster{
		sessionID:        sessionID,
		target:           target,
		onEmpty:          onEmpty,
		onWsInput:        onWsInput,
		maxBufferedBytes: maxBuffered,
		clients:          map[*videoViewerClient]bool{},
		recorders:        map[*videoRecorder]bool{},
	}
	callbacks := VideoSourceCallbacks{
		OnConfig:         b.handleConfig,
		OnH264AccessUnit: b.handleH264AccessUnit,
		OnJpegFrame:      b.handleJpegFrame,
		OnFatalError:     func(string) { b.CloseAll(1011, "video capture stopped") },
	}
	b.factory = factory
	b.callbacks = callbacks
	b.source = factory(target, callbacks)
	if b.source == nil {
		b.source = &noopVideoSource{}
	}
	return b
}

// RestartSource replaces the capture source in place (viewers and recorders stay
// attached); the new source starts with a keyframe so decoders resync.
func (b *SessionVideoBroadcaster) RestartSource() {
	b.mu.Lock()
	if b.closed || b.factory == nil {
		b.mu.Unlock()
		return
	}
	target := b.target
	old := b.source
	b.source = &noopVideoSource{}
	b.gopFrames = nil
	b.gopBytes = 0
	b.gopOverflowed = false
	for client := range b.clients {
		client.awaitingKeyframe = true
	}
	for rec := range b.recorders {
		rec.waitingForKeyframe = true
	}
	b.mu.Unlock()
	if old != nil {
		old.Stop()
	}
	next := b.factory(target, b.callbacks)
	if next == nil {
		next = &noopVideoSource{}
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		next.Stop()
		return
	}
	b.source = next
	b.mu.Unlock()
}

func (b *SessionVideoBroadcaster) RestartSourceWithTarget(target VideoSessionTarget) {
	b.mu.Lock()
	if !b.closed {
		b.target = target
	}
	b.mu.Unlock()
	b.RestartSource()
}

func (h *VideoStreamHub) RestartSource(sessionID string) {
	h.mu.Lock()
	b := h.sessions[sessionID]
	h.mu.Unlock()
	if b != nil {
		b.RestartSource()
	}
}

func (h *VideoStreamHub) RestartSourceWithTarget(sessionID string, target VideoSessionTarget) {
	h.mu.Lock()
	b := h.sessions[sessionID]
	h.mu.Unlock()
	if b != nil {
		b.RestartSourceWithTarget(target)
	}
}

func (b *SessionVideoBroadcaster) ViewerCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.clients)
}

func (b *SessionVideoBroadcaster) RecorderCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.recorders)
}

func (b *SessionVideoBroadcaster) sendConfigLocked(client *videoViewerClient, config VideoConfigMessage) {
	if !client.sender.IsOpen() {
		return
	}
	data, _ := marshalJSON(config)
	if client.sender.SendText(string(data)) {
		client.configSent = true
	}
}

func (b *SessionVideoBroadcaster) maybeRequestKeyframeLocked() {
	now := time.Now().UnixMilli()
	if now-b.lastKeyframeReq < keyframeRequestCooldownMs {
		return
	}
	b.lastKeyframeReq = now
	if b.source != nil {
		b.source.RequestKeyframe()
	}
}

func (b *SessionVideoBroadcaster) handleConfig(next VideoConfigMessage) {
	if next.Type == "" {
		next.Type = "config"
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	msg := VideoConfigMessage{Type: "config", Codec: next.Codec, Width: next.Width, Height: next.Height}
	b.config = &msg
	b.gopFrames = nil
	b.gopBytes = 0
	b.gopOverflowed = false
	b.lastJpegFrame = nil
	for client := range b.clients {
		b.sendConfigLocked(client, msg)
		if msg.Codec == VideoCodecH264 {
			client.awaitingKeyframe = true
			client.backpressured = false
		}
	}
	for recorder := range b.recorders {
		recorder.waitingForKeyframe = msg.Codec == VideoCodecH264
	}
}

func (b *SessionVideoBroadcaster) handleH264AccessUnit(unit H264AccessUnit) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	packet := EncodeH264Frame(unit.Data, unit.Keyframe)
	if unit.Keyframe {
		b.gopFrames = [][]byte{packet}
		b.gopBytes = len(packet)
		b.gopOverflowed = false
	} else if len(b.gopFrames) > 0 && !b.gopOverflowed {
		if len(b.gopFrames) < maxGOPReplayFrames && b.gopBytes+len(packet) <= maxGOPReplayBytes {
			b.gopFrames = append(b.gopFrames, packet)
			b.gopBytes += len(packet)
		} else {
			b.gopOverflowed = true
		}
	}
	for client := range b.clients {
		if !client.sender.IsOpen() {
			continue
		}
		if !client.configSent && b.config != nil {
			b.sendConfigLocked(client, *b.config)
		}
		if client.sender.BufferedAmount() > b.maxBufferedBytes {
			if !client.awaitingKeyframe {
				client.awaitingKeyframe = true
				client.backpressured = true
				b.maybeRequestKeyframeLocked()
			} else {
				client.backpressured = true
			}
			continue
		}
		if client.awaitingKeyframe {
			if !unit.Keyframe {
				if client.backpressured {
					b.maybeRequestKeyframeLocked()
				}
				continue
			}
			client.awaitingKeyframe = false
			client.backpressured = false
		}
		client.sender.SendBinary(packet)
	}
	for recorder := range b.recorders {
		if recorder.waitingForKeyframe {
			if !unit.Keyframe {
				continue
			}
			recorder.waitingForKeyframe = false
		}
		if recorder.sink != nil {
			dataCopy := append([]byte{}, unit.Data...)
			func() {
				defer func() { _ = recover() }()
				recorder.sink(dataCopy)
			}()
		}
	}
}

func (b *SessionVideoBroadcaster) handleJpegFrame(frame []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.lastJpegFrame = append([]byte{}, frame...)
	for client := range b.clients {
		if !client.sender.IsOpen() {
			continue
		}
		if !client.configSent && b.config != nil {
			b.sendConfigLocked(client, *b.config)
		}
		if client.sender.BufferedAmount() > b.maxBufferedBytes {
			continue
		}
		client.sender.SendBinary(frame)
	}
}

func (b *SessionVideoBroadcaster) AddClient(sender WSSender) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		sender.Close(1011, "stream closed")
		return
	}
	client := &videoViewerClient{sender: sender, awaitingKeyframe: true}
	b.clients[client] = true
	if b.config != nil {
		b.sendConfigLocked(client, *b.config)
		if b.config.Codec == VideoCodecH264 {
			if len(b.gopFrames) > 0 && !b.gopOverflowed {
				replayedAll := true
				for _, packet := range b.gopFrames {
					if sender.BufferedAmount() > b.maxBufferedBytes {
						replayedAll = false
						client.backpressured = true
						b.maybeRequestKeyframeLocked()
						break
					}
					sender.SendBinary(packet)
				}
				client.awaitingKeyframe = !replayedAll
			} else if len(b.clients) > 1 || len(b.recorders) > 0 || b.gopOverflowed {
				b.maybeRequestKeyframeLocked()
			}
		} else if b.config.Codec == VideoCodecJPEG && len(b.lastJpegFrame) > 0 && sender.BufferedAmount() <= b.maxBufferedBytes {
			sender.SendBinary(b.lastJpegFrame)
		}
	}
	b.mu.Unlock()
	sender.OnClose(func() { b.removeClient(sender) })
}

func (b *SessionVideoBroadcaster) removeClient(sender WSSender) {
	b.mu.Lock()
	for client := range b.clients {
		if client.sender == sender {
			delete(b.clients, client)
			break
		}
	}
	shouldShutdown := len(b.clients) == 0 && len(b.recorders) == 0 && !b.closed
	if shouldShutdown {
		b.closed = true
	}
	source := b.source
	if shouldShutdown {
		b.source = nil
	}
	b.mu.Unlock()
	if shouldShutdown {
		if source != nil {
			source.Stop()
		}
		if b.onEmpty != nil {
			b.onEmpty()
		}
	}
}

func (b *SessionVideoBroadcaster) AddRecorder(sink func([]byte)) func() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return func() {}
	}
	recorder := &videoRecorder{sink: sink, waitingForKeyframe: true}
	b.recorders[recorder] = true
	if b.config != nil && b.config.Codec == VideoCodecH264 {
		if len(b.gopFrames) > 0 && !b.gopOverflowed {
			for _, packet := range b.gopFrames {
				if len(packet) > 1 {
					func() {
						defer func() { _ = recover() }()
						sink(append([]byte{}, packet[1:]...))
					}()
				}
			}
			recorder.waitingForKeyframe = false
		} else {
			b.maybeRequestKeyframeLocked()
		}
	}
	b.mu.Unlock()
	removed := false
	return func() {
		b.mu.Lock()
		if removed {
			b.mu.Unlock()
			return
		}
		removed = true
		if !b.recorders[recorder] {
			b.mu.Unlock()
			return
		}
		delete(b.recorders, recorder)
		shouldShutdown := len(b.clients) == 0 && len(b.recorders) == 0 && !b.closed
		if shouldShutdown {
			b.closed = true
		}
		source := b.source
		if shouldShutdown {
			b.source = nil
		}
		b.mu.Unlock()
		if shouldShutdown {
			if source != nil {
				source.Stop()
			}
			if b.onEmpty != nil {
				b.onEmpty()
			}
		}
	}
}

func (b *SessionVideoBroadcaster) CloseAll(code int, reason string) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	source := b.source
	b.source = nil
	clients := make([]WSSender, 0, len(b.clients))
	for client := range b.clients {
		clients = append(clients, client.sender)
	}
	b.clients = map[*videoViewerClient]bool{}
	b.recorders = map[*videoRecorder]bool{}
	b.mu.Unlock()
	if source != nil {
		source.Stop()
	}
	for _, sender := range clients {
		sender.Close(code, reason)
	}
}

func (b *SessionVideoBroadcaster) RequestKeyframe() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.maybeRequestKeyframeLocked()
}

func (b *SessionVideoBroadcaster) SetQuality(quality VideoQuality) {
	b.mu.Lock()
	if b.closed || b.source == nil {
		b.mu.Unlock()
		return
	}
	recording := len(b.recorders) > 0
	recAware, isRecAware := b.source.(VideoRecordingAwareQualityController)
	ctrl, ok := b.source.(VideoQualityController)
	b.mu.Unlock()
	if isRecAware {
		recAware.SetQualityForRecording(quality, recording)
		return
	}
	if ok {
		ctrl.SetQuality(quality)
	}
}

func (b *SessionVideoBroadcaster) BroadcastInteraction(event InteractionEvent) int {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return 0
	}
	clients := make([]WSSender, 0, len(b.clients))
	for client := range b.clients {
		clients = append(clients, client.sender)
	}
	b.mu.Unlock()
	if event.Type == "" {
		event.Type = "interaction"
	}
	if event.Ts == 0 {
		event.Ts = time.Now().UnixMilli()
	}
	data, _ := marshalJSON(event)
	payload := string(data)
	sent := 0
	for _, sender := range clients {
		if !sender.IsOpen() {
			continue
		}
		if sender.SendText(payload) {
			sent++
		}
	}
	return sent
}

type VideoStreamHub struct {
	mu          sync.Mutex
	sessions    map[string]*SessionVideoBroadcaster
	factory     VideoSourceFactory
	onWsInput   WsInputHandler
	maxBuffered int64
}

func NewVideoStreamHub(factory VideoSourceFactory, onWsInput WsInputHandler) *VideoStreamHub {
	return &VideoStreamHub{
		sessions:    map[string]*SessionVideoBroadcaster{},
		factory:     factory,
		onWsInput:   onWsInput,
		maxBuffered: DefaultWSBackpressureBytes,
	}
}

func (h *VideoStreamHub) ensureBroadcaster(target VideoSessionTarget) *SessionVideoBroadcaster {
	h.mu.Lock()
	if existing := h.sessions[target.SessionID]; existing != nil {
		h.mu.Unlock()
		return existing
	}
	var broadcaster *SessionVideoBroadcaster
	broadcaster = newSessionVideoBroadcaster(
		target.SessionID,
		target,
		h.factory,
		func() {
			h.mu.Lock()
			if h.sessions[target.SessionID] == broadcaster {
				delete(h.sessions, target.SessionID)
			}
			h.mu.Unlock()
		},
		h.onWsInput,
		h.maxBuffered,
	)
	h.sessions[target.SessionID] = broadcaster
	h.mu.Unlock()
	return broadcaster
}

func (h *VideoStreamHub) AddClient(target VideoSessionTarget, sender WSSender) {
	b := h.ensureBroadcaster(target)
	b.AddClient(sender)
}

func (h *VideoStreamHub) AddRecorder(target VideoSessionTarget, sink func([]byte)) func() {
	b := h.ensureBroadcaster(target)
	return b.AddRecorder(sink)
}

func (h *VideoStreamHub) RequestKeyframe(sessionID string) {
	h.mu.Lock()
	b := h.sessions[sessionID]
	h.mu.Unlock()
	if b != nil {
		b.RequestKeyframe()
	}
}

func (h *VideoStreamHub) SetQuality(sessionID string, quality VideoQuality) {
	h.mu.Lock()
	b := h.sessions[sessionID]
	h.mu.Unlock()
	if b != nil {
		b.SetQuality(quality)
	}
}

func (h *VideoStreamHub) BroadcastInteraction(sessionID string, event InteractionEvent) int {
	h.mu.Lock()
	b := h.sessions[sessionID]
	h.mu.Unlock()
	if b == nil {
		return 0
	}
	return b.BroadcastInteraction(event)
}

func (h *VideoStreamHub) StopSession(sessionID string) {
	h.mu.Lock()
	b := h.sessions[sessionID]
	delete(h.sessions, sessionID)
	h.mu.Unlock()
	if b != nil {
		b.CloseAll(1000, "session stopped")
	}
}

func (h *VideoStreamHub) CloseAll() {
	h.mu.Lock()
	broadcasters := make([]*SessionVideoBroadcaster, 0, len(h.sessions))
	for _, b := range h.sessions {
		broadcasters = append(broadcasters, b)
	}
	h.sessions = map[string]*SessionVideoBroadcaster{}
	h.mu.Unlock()
	for _, b := range broadcasters {
		b.CloseAll(1001, "server shutting down")
	}
}

func (h *VideoStreamHub) ActiveStreamCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.sessions)
}

func (h *VideoStreamHub) ViewerCount(sessionID string) int {
	h.mu.Lock()
	b := h.sessions[sessionID]
	h.mu.Unlock()
	if b == nil {
		return 0
	}
	return b.ViewerCount()
}

func (h *VideoStreamHub) RecorderCount(sessionID string) int {
	h.mu.Lock()
	b := h.sessions[sessionID]
	h.mu.Unlock()
	if b == nil {
		return 0
	}
	return b.RecorderCount()
}

var _ = errors.New
var _ = strings.TrimSpace
var _ = filepath.Base
