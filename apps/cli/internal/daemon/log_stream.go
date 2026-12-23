package daemon

import (
	"bufio"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type LogSessionTarget struct {
	SessionID string
	Platform  string
	UDID      string
	Serial    string
}

type LogSourceCallbacks struct {
	OnEntry      func(entry DeviceLogEntry)
	OnFatalError func(reason string)
}

type LogSourceHandle interface {
	Stop()
}

type LogSourceFactory func(target LogSessionTarget, callbacks LogSourceCallbacks) LogSourceHandle

var iosCompactLogRegex = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}(?:\.\d+)?)\s+([A-Za-z]{1,2})\s+([^\[]+?)\[[^\]]*\]\s*(.*)$`)
var iosHeaderRegex = regexp.MustCompile(`(?i)^Timestamp\s+Ty\s+Process`)
var androidTimeLogRegex = regexp.MustCompile(`^(\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}(?:\.\d+)?)\s+([VDIWEFA])/([^(:` + "\r\n" + `]+?)(?:\(\s*\d+\))?:\s*(.*)$`)
var androidThreadTimeLogRegex = regexp.MustCompile(`^(\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}(?:\.\d+)?)\s+\d+\s+\d+\s+([VDIWEFA])\s+([^:\r\n]+?):\s*(.*)$`)
var androidBannerRegex = regexp.MustCompile(`(?i)^-{3,}\s+beginning of\s+`)
var logErrorWordRegex = regexp.MustCompile(`(?i)\b(?:ERROR|FATAL)\b`)
var logWarnWordRegex = regexp.MustCompile(`(?i)\bWARN(?:ING)?\b`)

func defaultLogFallbackTs() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

func mapIosTypeToLevel(ty, message string) string {
	switch strings.ToUpper(strings.TrimSpace(ty)) {
	case "E", "F", "ER", "FT":
		return "error"
	case "W", "WR":
		return "warn"
	case "DB", "D":
		return "debug"
	}
	if logErrorWordRegex.MatchString(message) {
		return "error"
	}
	if logWarnWordRegex.MatchString(message) {
		return "warn"
	}
	return "info"
}

func ParseIosCompactLogLine(raw string, fallbackTs ...func() string) *DeviceLogEntry {
	line := strings.TrimRight(strings.TrimSuffix(raw, "\r"), " \t")
	if strings.TrimSpace(line) == "" {
		return nil
	}
	if strings.HasPrefix(line, "Filtering the log data") || iosHeaderRegex.MatchString(line) {
		return nil
	}
	if match := iosCompactLogRegex.FindStringSubmatch(line); match != nil {
		message := strings.TrimSpace(match[4])
		return &DeviceLogEntry{
			Ts:      match[1],
			Level:   mapIosTypeToLevel(match[2], message),
			Tag:     strings.TrimSpace(match[3]),
			Message: message,
		}
	}
	ts := defaultLogFallbackTs()
	if len(fallbackTs) > 0 && fallbackTs[0] != nil {
		ts = fallbackTs[0]()
	}
	return &DeviceLogEntry{
		Ts:      ts,
		Level:   mapIosTypeToLevel("I", line),
		Tag:     "ios",
		Message: line,
	}
}

func mapAndroidLevel(code string) string {
	switch strings.ToUpper(code) {
	case "E", "F", "A":
		return "error"
	case "W":
		return "warn"
	case "D", "V":
		return "debug"
	}
	return "info"
}

func ParseAndroidLogcatLine(raw string, fallbackTs ...func() string) *DeviceLogEntry {
	line := strings.TrimRight(strings.TrimSuffix(raw, "\r"), " \t")
	if strings.TrimSpace(line) == "" {
		return nil
	}
	if androidBannerRegex.MatchString(line) {
		return nil
	}
	if match := androidTimeLogRegex.FindStringSubmatch(line); match != nil {
		return &DeviceLogEntry{
			Ts:      match[1],
			Level:   mapAndroidLevel(match[2]),
			Tag:     strings.TrimSpace(match[3]),
			Message: match[4],
		}
	}
	if match := androidThreadTimeLogRegex.FindStringSubmatch(line); match != nil {
		return &DeviceLogEntry{
			Ts:      match[1],
			Level:   mapAndroidLevel(match[2]),
			Tag:     strings.TrimSpace(match[3]),
			Message: match[4],
		}
	}
	ts := defaultLogFallbackTs()
	if len(fallbackTs) > 0 && fallbackTs[0] != nil {
		ts = fallbackTs[0]()
	}
	level := "info"
	if logErrorWordRegex.MatchString(line) {
		level = "error"
	} else if logWarnWordRegex.MatchString(line) {
		level = "warn"
	}
	return &DeviceLogEntry{Ts: ts, Level: level, Tag: "android", Message: line}
}

func ParseDeviceLogLine(platform, raw string) *DeviceLogEntry {
	if platform == "ios" {
		return ParseIosCompactLogLine(raw)
	}
	return ParseAndroidLogcatLine(raw)
}

func CreateDefaultLogSourceFactory(config *Config) LogSourceFactory {
	return func(target LogSessionTarget, callbacks LogSourceCallbacks) LogSourceHandle {
		var stopped atomic.Bool
		var command string
		var args []string
		if target.Platform == "ios" {
			if target.UDID == "" {
				if callbacks.OnFatalError != nil {
					callbacks.OnFatalError("Missing iOS simulator UDID for log streaming.")
				}
				return &noopLogSource{}
			}
			command = "xcrun"
			args = []string{"simctl", "spawn", target.UDID, "log", "stream", "--style", "compact", "--level", "info"}
		} else {
			sdkPaths := []string{}
			if config != nil {
				sdkPaths = config.AndroidSdkPaths
			}
			adbBin := findAdbBinarySync(sdkPaths)
			if adbBin == "" {
				if callbacks.OnFatalError != nil {
					callbacks.OnFatalError("adb binary not found for Android log streaming.")
				}
				return &noopLogSource{}
			}
			if target.Serial == "" {
				if callbacks.OnFatalError != nil {
					callbacks.OnFatalError("Missing Android emulator serial for log streaming.")
				}
				return &noopLogSource{}
			}
			command = adbBin
			args = []string{"-s", target.Serial, "logcat", "-v", "time"}
		}
		cmd := exec.Command(command, args...)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			if callbacks.OnFatalError != nil {
				callbacks.OnFatalError(err.Error())
			}
			return &noopLogSource{}
		}
		stderr, err := cmd.StderrPipe()
		if err != nil {
			if callbacks.OnFatalError != nil {
				callbacks.OnFatalError(err.Error())
			}
			return &noopLogSource{}
		}
		proc, err := startManagedProcess(cmd)
		if err != nil {
			if callbacks.OnFatalError != nil {
				callbacks.OnFatalError(err.Error())
			}
			return &noopLogSource{}
		}
		go func() {
			reader := bufio.NewReader(stdout)
			remainder := ""
			flushLine := func(line string) {
				if stopped.Load() {
					return
				}
				entry := ParseDeviceLogLine(target.Platform, line)
				if entry != nil && callbacks.OnEntry != nil {
					callbacks.OnEntry(*entry)
				}
			}
			for {
				chunk, err := reader.ReadString('\n')
				if len(chunk) > 0 {
					combined := remainder + chunk
					parts := strings.Split(combined, "\n")
					remainder = parts[len(parts)-1]
					for _, part := range parts[:len(parts)-1] {
						flushLine(part)
					}
				}
				if err != nil {
					if remainder != "" {
						flushLine(remainder)
					}
					return
				}
			}
		}()
		go func() {
			<-proc.Done()
			if stopped.Load() {
				return
			}
			stopped.Store(true)
			if callbacks.OnFatalError != nil {
				callbacks.OnFatalError("Log process exited")
			}
		}()
		go func() { _, _ = io.Copy(io.Discard, stderr) }()
		return &processLogSource{proc: proc, stopped: &stopped}
	}
}

type noopLogSource struct{}

func (*noopLogSource) Stop() {}

type processLogSource struct {
	proc    *managedProcess
	stopped *atomic.Bool
}

func (s *processLogSource) Stop() {
	if s.stopped.Swap(true) {
		return
	}
	if s.proc != nil {
		s.proc.Terminate()
	}
}

type LogSessionRoom struct {
	target  LogSessionTarget
	clients map[WSSender]bool
	replay  []string
	source  LogSourceHandle
	closed  bool
}

const maxLogReplayEntries = 100

type LogStreamHub struct {
	mu      sync.Mutex
	rooms   map[string]*LogSessionRoom
	factory LogSourceFactory
}

func NewLogStreamHub(factory LogSourceFactory) *LogStreamHub {
	return &LogStreamHub{rooms: map[string]*LogSessionRoom{}, factory: factory}
}

func (h *LogStreamHub) AddClient(target LogSessionTarget, client WSSender) {
	h.mu.Lock()
	room := h.rooms[target.SessionID]
	createdRoom := false
	if room == nil {
		room = &LogSessionRoom{
			target:  target,
			clients: map[WSSender]bool{},
		}
		h.rooms[target.SessionID] = room
		createdRoom = true
	}
	room.clients[client] = true
	replay := append([]string{}, room.replay...)
	h.mu.Unlock()

	if len(replay) > 0 && client.IsOpen() {
		for _, payload := range replay {
			if !client.IsOpen() || client.BufferedAmount() > wsBackpressureBytes {
				break
			}
			client.SendText(payload)
		}
	}
	client.OnClose(func() {
		h.removeClient(target.SessionID, client)
	})
	if createdRoom {
		sessionID := target.SessionID
		source := h.factory(target, LogSourceCallbacks{
			OnEntry: func(entry DeviceLogEntry) {
				payloadBytes, _ := marshalJSON(entry)
				payload := string(payloadBytes)
				h.mu.Lock()
				current := h.rooms[sessionID]
				if current == nil || current.closed {
					h.mu.Unlock()
					return
				}
				current.replay = append(current.replay, payload)
				if len(current.replay) > maxLogReplayEntries {
					current.replay = current.replay[len(current.replay)-maxLogReplayEntries:]
				}
				clients := make([]WSSender, 0, len(current.clients))
				for c := range current.clients {
					clients = append(clients, c)
				}
				h.mu.Unlock()
				for _, c := range clients {
					if !c.IsOpen() || c.BufferedAmount() > wsBackpressureBytes {
						continue
					}
					if !c.SendText(payload) {
						h.removeClient(sessionID, c)
					}
				}
			},
			OnFatalError: func(reason string) {
				if len(reason) > 120 {
					reason = reason[:120]
				}
				h.closeRoom(sessionID, 1011, reason)
			},
		})
		h.mu.Lock()
		current := h.rooms[sessionID]
		if current == nil || current.closed {
			h.mu.Unlock()
			if source != nil {
				source.Stop()
			}
			return
		}
		current.source = source
		h.mu.Unlock()
	}
}

func (h *LogStreamHub) removeClient(sessionID string, client WSSender) {
	h.mu.Lock()
	room := h.rooms[sessionID]
	if room == nil {
		h.mu.Unlock()
		return
	}
	delete(room.clients, client)
	empty := len(room.clients) == 0
	h.mu.Unlock()
	if empty {
		h.closeRoom(sessionID, 1000, "no subscribers")
	}
}

func (h *LogStreamHub) closeRoom(sessionID string, code int, reason string) {
	h.mu.Lock()
	room := h.rooms[sessionID]
	if room == nil || room.closed {
		h.mu.Unlock()
		return
	}
	room.closed = true
	delete(h.rooms, sessionID)
	source := room.source
	room.source = nil
	clients := make([]WSSender, 0, len(room.clients))
	for c := range room.clients {
		clients = append(clients, c)
	}
	room.clients = map[WSSender]bool{}
	h.mu.Unlock()
	if source != nil {
		func() {
			defer func() { _ = recover() }()
			source.Stop()
		}()
	}
	for _, c := range clients {
		c.Close(code, reason)
	}
}

func (h *LogStreamHub) StopSession(sessionID string) {
	h.closeRoom(sessionID, 1000, "session stopped")
}

func (h *LogStreamHub) CloseAll() {
	h.mu.Lock()
	ids := make([]string, 0, len(h.rooms))
	for id := range h.rooms {
		ids = append(ids, id)
	}
	h.mu.Unlock()
	for _, id := range ids {
		h.closeRoom(id, 1001, "server shutting down")
	}
}

func (h *LogStreamHub) ActiveSessionCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.rooms)
}

func (h *LogStreamHub) SubscriberCount(sessionID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	room := h.rooms[sessionID]
	if room == nil {
		return 0
	}
	return len(room.clients)
}

const wsBackpressureBytes = 256 * 1024
