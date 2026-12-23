package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// Constants and mappings

const (
	HIDLeftCtrl     = 0xe0
	HIDLeftShift    = 0xe1
	HIDLeftAlt      = 0xe2
	HIDLeftGUI      = 0xe3
	HIDKeyA         = 0x04
	HIDKeyV         = 0x19
	HIDKeyBackspace = 0x2a

	IOSDirectASCIIMaxLen = 12
	MaxWsTextLength      = 16384
)

type HIDStroke struct {
	Code  int
	Shift bool
}

var shiftedASCII = map[rune]int{
	'!': 0x1e, '@': 0x1f, '#': 0x20, '$': 0x21, '%': 0x22, '^': 0x23, '&': 0x24, '*': 0x25,
	'(': 0x26, ')': 0x27, '_': 0x2d, '+': 0x2e, '{': 0x2f, '}': 0x30, '|': 0x31, ':': 0x33,
	'"': 0x34, '~': 0x35, '<': 0x36, '>': 0x37, '?': 0x38,
}

var unshiftedASCII = map[rune]int{
	' ': 0x2c, '-': 0x2d, '=': 0x2e, '[': 0x2f, ']': 0x30, '\\': 0x31, ';': 0x33,
	'\'': 0x34, '`': 0x35, ',': 0x36, '.': 0x37, '/': 0x38,
}

func AsciiCharToHid(ch rune) (HIDStroke, bool) {
	if ch >= 'a' && ch <= 'z' {
		return HIDStroke{Code: 0x04 + int(ch-'a')}, true
	}
	if ch >= 'A' && ch <= 'Z' {
		return HIDStroke{Code: 0x04 + int(ch-'A'), Shift: true}, true
	}
	if ch >= '1' && ch <= '9' {
		return HIDStroke{Code: 0x1e + int(ch-'1')}, true
	}
	if ch == '0' {
		return HIDStroke{Code: 0x27}, true
	}
	if code, ok := unshiftedASCII[ch]; ok {
		return HIDStroke{Code: code}, true
	}
	if code, ok := shiftedASCII[ch]; ok {
		return HIDStroke{Code: code, Shift: true}, true
	}
	return HIDStroke{}, false
}

var hidToAndroidKeycode = map[int]string{
	0x28: "KEYCODE_ENTER",
	0x29: "KEYCODE_ESCAPE",
	0x2a: "KEYCODE_DEL",
	0x2b: "KEYCODE_TAB",
	0x2c: "KEYCODE_SPACE",
	0x4a: "KEYCODE_MOVE_HOME",
	0x4b: "KEYCODE_PAGE_UP",
	0x4c: "KEYCODE_FORWARD_DEL",
	0x4d: "KEYCODE_MOVE_END",
	0x4e: "KEYCODE_PAGE_DOWN",
	0x4f: "KEYCODE_DPAD_RIGHT",
	0x50: "KEYCODE_DPAD_LEFT",
	0x51: "KEYCODE_DPAD_DOWN",
	0x52: "KEYCODE_DPAD_UP",
}

func HidCodeToAndroidKeycode(code int) string {
	if mapped, ok := hidToAndroidKeycode[code]; ok {
		return mapped
	}
	if code >= 0x04 && code <= 0x1d {
		return "KEYCODE_" + string(rune('A'+(code-0x04)))
	}
	if code >= 0x1e && code <= 0x26 {
		return "KEYCODE_" + string(rune('1'+(code-0x1e)))
	}
	if code == 0x27 {
		return "KEYCODE_0"
	}
	return strconv.Itoa(code)
}

var hidToKeyName = map[int]string{
	0x28: "enter",
	0x29: "escape",
	0x2a: "backspace",
	0x2b: "tab",
	0x2c: "space",
	0x4c: "forwarddelete",
	0x4f: "right",
	0x50: "left",
	0x51: "down",
	0x52: "up",
}

func HidCodeToKeyName(code int) string {
	if name, ok := hidToKeyName[code]; ok {
		return name
	}
	return strconv.Itoa(code)
}

var keyNameToHID = map[string]int{
	"enter": 0x28, "return": 0x28,
	"escape": 0x29, "esc": 0x29,
	"backspace": HIDKeyBackspace, "delete": HIDKeyBackspace,
	"tab":   0x2b,
	"space": 0x2c, "spacebar": 0x2c,
	"movehome":      0x4a,
	"pageup":        0x4b,
	"forwarddelete": 0x4c,
	"end":           0x4d, "moveend": 0x4d,
	"pagedown": 0x4e,
	"right":    0x4f, "arrowright": 0x4f, "dpadright": 0x4f,
	"left": 0x50, "arrowleft": 0x50, "dpadleft": 0x50,
	"down": 0x51, "arrowdown": 0x51, "dpaddown": 0x51,
	"up": 0x52, "arrowup": 0x52, "dpadup": 0x52,
}

var modifierNameToHID = map[string]int{
	"ctrl": HIDLeftCtrl, "control": HIDLeftCtrl,
	"shift": HIDLeftShift,
	"alt":   HIDLeftAlt, "option": HIDLeftAlt,
	"cmd": HIDLeftGUI, "command": HIDLeftGUI, "meta": HIDLeftGUI, "gui": HIDLeftGUI, "super": HIDLeftGUI,
}

var modifierNameToAndroid = map[string]string{
	"ctrl": "KEYCODE_CTRL_LEFT", "control": "KEYCODE_CTRL_LEFT",
	"shift": "KEYCODE_SHIFT_LEFT",
	"alt":   "KEYCODE_ALT_LEFT", "option": "KEYCODE_ALT_LEFT",
	"cmd": "KEYCODE_META_LEFT", "command": "KEYCODE_META_LEFT", "meta": "KEYCODE_META_LEFT",
	"gui": "KEYCODE_META_LEFT", "super": "KEYCODE_META_LEFT",
}

func resolveKeyNameToHID(key string) (HIDStroke, bool) {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return HIDStroke{}, false
	}
	normalized := strings.Map(func(r rune) rune {
		if r == ' ' || r == '_' || r == '-' {
			return -1
		}
		return r
	}, strings.ToLower(trimmed))
	if code, ok := keyNameToHID[normalized]; ok {
		return HIDStroke{Code: code}, true
	}
	runes := []rune(trimmed)
	if len(runes) == 1 {
		return AsciiCharToHid(runes[0])
	}
	if n, err := strconv.Atoi(trimmed); err == nil && n >= 0 && n <= 0xffff {
		return HIDStroke{Code: n}, true
	}
	return HIDStroke{}, false
}

func escapeAdbShellInputText(text string) string {
	spaced := strings.ReplaceAll(text, " ", "%s")
	spaced = strings.ReplaceAll(spaced, "\r\n", "%s")
	spaced = strings.ReplaceAll(spaced, "\n", "%s")
	spaced = strings.ReplaceAll(spaced, "\r", "%s")
	return "'" + strings.ReplaceAll(spaced, "'", `'\''`) + "'"
}

func textMarkerLabel(text string) string {
	var b strings.Builder
	for _, r := range text {
		if r == '\r' || r == '\n' || r == '\t' {
			b.WriteRune(' ')
		} else {
			b.WriteRune(r)
		}
	}
	compact := b.String()
	runes := []rune(compact)
	if len(runes) > 26 {
		return "type \"" + string(runes[:25]) + "…\""
	}
	return "type \"" + compact + "\""
}

// ---------------------------------------------------------------------------
// WS input message parsing

type WsInputMessage struct {
	Type     string
	Phase    string
	X        float64
	Y        float64
	Edge     int
	X2       float64
	Y2       float64
	DX       float64
	DY       float64
	Name     string
	Code     int
	KeyPhase string
	Text     string
}

type WsInputHandler func(target VideoSessionTarget, message WsInputMessage)

func ParseWsInputMessage(raw []byte) (*WsInputMessage, bool) {
	var parsed any
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&parsed); err != nil {
		return nil, false
	}
	record, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	typ, _ := record["type"].(string)
	numberValue := func(v any) (float64, bool) {
		n, ok := v.(json.Number)
		if !ok {
			return 0, false
		}
		f, err := n.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	}
	switch typ {
	case "pointer":
		phase, _ := record["phase"].(string)
		if phase != "down" && phase != "move" && phase != "up" {
			return nil, false
		}
		x, okX := numberValue(record["x"])
		y, okY := numberValue(record["y"])
		if !okX || !okY {
			return nil, false
		}
		edge := 0
		if rawEdge, hasEdge := record["edge"]; hasEdge {
			e, okE := numberValue(rawEdge)
			if !okE || math.Trunc(e) != e || e < 0 || e > 4 {
				return nil, false
			}
			edge = int(e)
		}
		return &WsInputMessage{Type: "pointer", Phase: phase, X: clamp01(x), Y: clamp01(y), Edge: edge}, true
	case "multitouch":
		phase, _ := record["phase"].(string)
		if phase != "down" && phase != "move" && phase != "up" {
			return nil, false
		}
		x1, okX1 := numberValue(record["x1"])
		y1, okY1 := numberValue(record["y1"])
		x2, okX2 := numberValue(record["x2"])
		y2, okY2 := numberValue(record["y2"])
		if !okX1 || !okY1 || !okX2 || !okY2 {
			return nil, false
		}
		return &WsInputMessage{
			Type:  "multitouch",
			Phase: phase,
			X:     clamp01(x1),
			Y:     clamp01(y1),
			X2:    clamp01(x2),
			Y2:    clamp01(y2),
		}, true
	case "scroll":
		dx, okDX := numberValue(record["dx"])
		dy, okDY := numberValue(record["dy"])
		if !okDX || !okDY || (dx == 0 && dy == 0) {
			return nil, false
		}
		ax := 0.5
		ay := 0.5
		if rawX, ok := record["x"]; ok {
			if v, okV := numberValue(rawX); okV {
				ax = clamp01(v)
			}
		}
		if rawY, ok := record["y"]; ok {
			if v, okV := numberValue(rawY); okV {
				ay = clamp01(v)
			}
		}
		clampDelta := func(v float64) float64 {
			if v < -2 {
				return -2
			}
			if v > 2 {
				return 2
			}
			return v
		}
		return &WsInputMessage{
			Type: "scroll",
			DX:   clampDelta(dx),
			DY:   clampDelta(dy),
			X:    ax,
			Y:    ay,
		}, true
	case "button":
		name, _ := record["name"].(string)
		if name != "home" && name != "back" && name != "app_switcher" {
			return nil, false
		}
		return &WsInputMessage{Type: "button", Name: name}, true
	case "key":
		n, ok := numberValue(record["code"])
		if !ok || math.Trunc(n) != n || n < 0 || n > 0xffff {
			return nil, false
		}
		phase, hasPhase := record["phase"]
		keyPhase := ""
		if hasPhase {
			s, ok := phase.(string)
			if !ok || (s != "down" && s != "up") {
				return nil, false
			}
			keyPhase = s
		}
		return &WsInputMessage{Type: "key", Code: int(n), KeyPhase: keyPhase}, true
	case "text":
		text, ok := record["text"].(string)
		if !ok || len(text) == 0 || utf8.RuneCountInString(text) > MaxWsTextLength {
			return nil, false
		}
		return &WsInputMessage{Type: "text", Text: text}, true
	}
	return nil, false
}

// ---------------------------------------------------------------------------
// IosHidChannel

type IosHidCommand struct {
	Type     string
	Phase    string
	X        float64
	Y        float64
	Edge     int
	X2       float64
	Y2       float64
	DX       float64
	DY       float64
	Name     string
	Code     int
	KeyPhase string
	NoReply  bool
}

func (c IosHidCommand) JSON() []byte {
	payload := map[string]any{"type": c.Type}
	if c.NoReply {
		payload["noreply"] = true
	}
	switch c.Type {
	case "touch":
		payload["phase"] = c.Phase
		payload["x"] = c.X
		payload["y"] = c.Y
		if c.Edge > 0 {
			payload["edge"] = c.Edge
		}
	case "multitouch":
		payload["phase"] = c.Phase
		payload["x1"] = c.X
		payload["y1"] = c.Y
		payload["x2"] = c.X2
		payload["y2"] = c.Y2
	case "scroll":
		payload["dx"] = c.DX
		payload["dy"] = c.DY
		payload["x"] = c.X
		payload["y"] = c.Y
	case "button":
		payload["name"] = c.Name
	case "key":
		payload["code"] = c.Code
		if c.KeyPhase != "" {
			payload["phase"] = c.KeyPhase
		}
	}
	data, _ := json.Marshal(payload)
	return data
}

type IosHidExecutor interface {
	IsAlive() bool
	SendTouch(phase string, x, y float64) bool
	SendButton(name string) bool
	SendKey(code int, phase string) bool
	Close()
}

// IosHidStreamExecutor is an optional fast-path interface implemented by
// IosHidChannel for fire-and-forget live interactive touch, multi-touch, edge
// gestures, and scroll events.
type IosHidStreamExecutor interface {
	SendTouchEdge(phase string, x, y float64, edge int) bool
	SendMultiTouch(phase string, x1, y1, x2, y2 float64) bool
	SendScroll(dx, dy, x, y float64) bool
}

type hidQueueItem struct {
	command IosHidCommand
	resCh   chan bool
}

type hidInFlight struct {
	item  *hidQueueItem
	timer *time.Timer
}

type IosHidChannel struct {
	udid       string
	helperBin  string
	helperArgs []string

	mu        sync.Mutex
	proc      *managedProcess
	stdin     io.WriteCloser
	started   bool
	ready     bool
	closed    bool
	dead      bool
	readyCh   chan struct{}
	readyOnce sync.Once
	stdoutBuf string
	queue     []*hidQueueItem
	inFlight  *hidInFlight
}

const (
	iosHidReadyTimeoutMs = 4000
	iosHidCmdTimeoutMs   = 3000
	iosPbcopyTimeoutMs   = 5000
	adbShellCmdTimeoutMs = 8000
)

func NewIosHidChannel(udid, helperBin string) *IosHidChannel {
	return NewIosHidChannelWithArgs(udid, helperBin, []string{udid})
}

func NewIosHidChannelWithArgs(udid, helperBin string, args []string) *IosHidChannel {
	if len(args) == 0 {
		args = []string{udid}
	}
	return &IosHidChannel{
		udid:       udid,
		helperBin:  helperBin,
		helperArgs: append([]string{}, args...),
		readyCh:    make(chan struct{}),
	}
}

func (c *IosHidChannel) IsAlive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.closed && !c.dead
}

func (c *IosHidChannel) closeReadyLocked() {
	c.readyOnce.Do(func() {
		if c.readyCh != nil {
			close(c.readyCh)
		}
	})
}

func (c *IosHidChannel) failAllPendingLocked() {
	if c.inFlight != nil {
		if c.inFlight.timer != nil {
			c.inFlight.timer.Stop()
		}
		item := c.inFlight.item
		c.inFlight = nil
		item.resCh <- false
	}
	for _, item := range c.queue {
		item.resCh <- false
	}
	c.queue = nil
}

func (c *IosHidChannel) markDead() {
	c.mu.Lock()
	if c.dead || c.closed {
		c.mu.Unlock()
		return
	}
	c.dead = true
	c.ready = false
	c.failAllPendingLocked()
	proc := c.proc
	c.proc = nil
	c.stdin = nil
	c.closeReadyLocked()
	c.mu.Unlock()
	if proc != nil {
		proc.Terminate()
	}
}

func (c *IosHidChannel) ensureStarted() bool {
	c.mu.Lock()
	if c.closed || c.dead {
		c.mu.Unlock()
		return false
	}
	if c.ready && c.proc != nil && !c.proc.Exited() {
		c.mu.Unlock()
		return true
	}
	if c.started {
		ch := c.readyCh
		c.mu.Unlock()
		timer := time.NewTimer(time.Duration(iosHidReadyTimeoutMs) * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ch:
		case <-timer.C:
			return false
		}
		c.mu.Lock()
		ok := c.ready && !c.dead && !c.closed
		c.mu.Unlock()
		return ok
	}
	c.started = true
	cmd := exec.Command(c.helperBin, c.helperArgs...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		c.dead = true
		c.closeReadyLocked()
		c.mu.Unlock()
		return false
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		c.dead = true
		c.closeReadyLocked()
		c.mu.Unlock()
		return false
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		c.dead = true
		c.closeReadyLocked()
		c.mu.Unlock()
		return false
	}
	proc, err := startManagedProcess(cmd)
	if err != nil {
		c.dead = true
		c.closeReadyLocked()
		c.mu.Unlock()
		return false
	}
	c.proc = proc
	c.stdin = stdin
	ch := c.readyCh
	c.mu.Unlock()

	go c.readStdout(stdout)
	go c.readStderr(stderr)
	go func() {
		<-proc.Done()
		c.mu.Lock()
		current := c.proc == proc
		c.mu.Unlock()
		if current {
			c.markDead()
		}
	}()
	timer := time.NewTimer(time.Duration(iosHidReadyTimeoutMs) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
	}
	c.mu.Lock()
	ok := c.ready && !c.dead && !c.closed
	if !ok && !c.dead && !c.closed {
		c.dead = true
		c.failAllPendingLocked()
		c.closeReadyLocked()
		proc := c.proc
		c.proc = nil
		c.stdin = nil
		c.mu.Unlock()
		if proc != nil {
			proc.Terminate()
		}
		return false
	}
	c.mu.Unlock()
	return ok
}

func (c *IosHidChannel) readStderr(reader io.Reader) {
	buf := make([]byte, 4096)
	var acc strings.Builder
	for {
		n, err := reader.Read(buf)
		if n > 0 {
			acc.Write(buf[:n])
			if strings.Contains(acc.String(), "ready") {
				c.mu.Lock()
				if !c.ready && !c.dead && !c.closed {
					c.ready = true
					c.closeReadyLocked()
				}
				c.mu.Unlock()
			}
		}
		if err != nil {
			return
		}
	}
}

func (c *IosHidChannel) readStdout(reader io.Reader) {
	br := bufio.NewReader(reader)
	for {
		line, err := br.ReadString('\n')
		if len(strings.TrimSpace(line)) > 0 {
			c.handleResponseLine(strings.TrimSpace(line))
		}
		if err != nil {
			return
		}
	}
}

func (c *IosHidChannel) handleResponseLine(line string) {
	c.mu.Lock()
	active := c.inFlight
	if active == nil {
		c.mu.Unlock()
		return
	}
	if active.timer != nil {
		active.timer.Stop()
	}
	c.inFlight = nil
	c.mu.Unlock()
	ok := false
	var parsed struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal([]byte(line), &parsed); err == nil {
		ok = parsed.OK
	}
	active.item.resCh <- ok
	c.mu.Lock()
	c.drainLocked()
	c.mu.Unlock()
}

func (c *IosHidChannel) drainLocked() {
	if c.closed || c.dead || !c.ready || c.inFlight != nil || len(c.queue) == 0 {
		return
	}
	next := c.queue[0]
	c.queue = c.queue[1:]
	if c.stdin == nil {
		next.resCh <- false
		go c.markDead()
		return
	}
	for {
		proc := c.proc
		if proc == nil || proc.Exited() {
			next.resCh <- false
			go c.markDead()
			return
		}
		active := &hidInFlight{item: next}
		c.inFlight = active
		active.timer = time.AfterFunc(time.Duration(iosHidCmdTimeoutMs)*time.Millisecond, func() {
			c.mu.Lock()
			if c.inFlight == active {
				c.inFlight = nil
				c.mu.Unlock()
				next.resCh <- false
				c.markDead()
				return
			}
			c.mu.Unlock()
		})
		data := append(next.command.JSON(), '\n')
		if _, err := c.stdin.Write(data); err != nil {
			if active.timer != nil {
				active.timer.Stop()
			}
			if c.inFlight == active {
				c.inFlight = nil
			}
			next.resCh <- false
			c.mu.Unlock()
			c.markDead()
			return
		}
		return
	}
}

func (c *IosHidChannel) enqueue(command IosHidCommand) bool {
	c.mu.Lock()
	if c.closed || c.dead {
		c.mu.Unlock()
		return false
	}
	resCh := make(chan bool, 1)
	// Coalesce consecutive queued moves in place.
	if command.Type == "touch" && command.Phase == "move" && len(c.queue) > 0 {
		tail := c.queue[len(c.queue)-1]
		if tail.command.Type == "touch" && tail.command.Phase == "move" {
			tail.resCh <- true
			tail.command = command
			tail.resCh = resCh
			c.mu.Unlock()
			go func() {
				if !c.ensureStarted() {
					c.mu.Lock()
					c.failAllPendingLocked()
					c.mu.Unlock()
					return
				}
				c.mu.Lock()
				c.drainLocked()
				c.mu.Unlock()
			}()
			return <-resCh
		}
	}
	item := &hidQueueItem{command: command, resCh: resCh}
	c.queue = append(c.queue, item)
	c.mu.Unlock()
	if !c.ensureStarted() {
		c.mu.Lock()
		c.failAllPendingLocked()
		c.mu.Unlock()
		return <-resCh
	}
	c.mu.Lock()
	c.drainLocked()
	c.mu.Unlock()
	return <-resCh
}

func (c *IosHidChannel) sendNoReply(command IosHidCommand) bool {
	if !c.ensureStarted() {
		return false
	}
	command.NoReply = true
	data := append(command.JSON(), '\n')
	c.mu.Lock()
	if c.closed || c.dead || c.stdin == nil {
		c.mu.Unlock()
		return false
	}
	_, err := c.stdin.Write(data)
	c.mu.Unlock()
	if err != nil {
		c.markDead()
		return false
	}
	return true
}

func (c *IosHidChannel) SendTouch(phase string, x, y float64) bool {
	return c.enqueue(IosHidCommand{Type: "touch", Phase: phase, X: clamp01(x), Y: clamp01(y)})
}

func (c *IosHidChannel) SendTouchEdge(phase string, x, y float64, edge int) bool {
	if edge < 0 || edge > 4 {
		edge = 0
	}
	return c.sendNoReply(IosHidCommand{Type: "touch", Phase: phase, X: clamp01(x), Y: clamp01(y), Edge: edge})
}

func (c *IosHidChannel) SendMultiTouch(phase string, x1, y1, x2, y2 float64) bool {
	return c.sendNoReply(IosHidCommand{
		Type:  "multitouch",
		Phase: phase,
		X:     clamp01(x1),
		Y:     clamp01(y1),
		X2:    clamp01(x2),
		Y2:    clamp01(y2),
	})
}

func (c *IosHidChannel) SendScroll(dx, dy, x, y float64) bool {
	return c.sendNoReply(IosHidCommand{
		Type: "scroll",
		DX:   dx,
		DY:   dy,
		X:    clamp01(x),
		Y:    clamp01(y),
	})
}

func (c *IosHidChannel) SendButton(name string) bool {
	return c.enqueue(IosHidCommand{Type: "button", Name: name})
}

func (c *IosHidChannel) SendKey(code int, phase string) bool {
	return c.enqueue(IosHidCommand{Type: "key", Code: code, KeyPhase: phase})
}

func (c *IosHidChannel) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.ready = false
	c.failAllPendingLocked()
	proc := c.proc
	stdin := c.stdin
	c.proc = nil
	c.stdin = nil
	c.closeReadyLocked()
	c.mu.Unlock()
	if stdin != nil {
		_ = stdin.Close()
	}
	if proc != nil {
		proc.Terminate()
	}
}

// ---------------------------------------------------------------------------
// AndroidShellChannel

type AndroidShellExecutor interface {
	IsAlive() bool
	Exec(command string, timeoutMs int) bool
	Close()
}

type adbQueueItem struct {
	command string
	resCh   chan bool
}

type adbInFlight struct {
	item   *adbQueueItem
	marker string
	timer  *time.Timer
}

type AndroidShellChannel struct {
	bin  string
	args []string

	mu        sync.Mutex
	proc      *managedProcess
	stdin     io.WriteCloser
	closed    bool
	dead      bool
	seq       int
	stdoutBuf string
	queue     []*adbQueueItem
	inFlight  *adbInFlight
}

func NewAndroidShellChannel(bin string, args []string) *AndroidShellChannel {
	return &AndroidShellChannel{bin: bin, args: append([]string{}, args...)}
}

func AndroidShellChannelForDevice(adbBin, serial string) *AndroidShellChannel {
	return NewAndroidShellChannel(adbBin, []string{"-s", serial, "shell"})
}

func (c *AndroidShellChannel) IsAlive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.closed && !c.dead
}

func (c *AndroidShellChannel) failAllPendingLocked() {
	if c.inFlight != nil {
		if c.inFlight.timer != nil {
			c.inFlight.timer.Stop()
		}
		item := c.inFlight.item
		c.inFlight = nil
		item.resCh <- false
	}
	for _, item := range c.queue {
		item.resCh <- false
	}
	c.queue = nil
}

func (c *AndroidShellChannel) markDead() {
	c.mu.Lock()
	if c.dead || c.closed {
		c.mu.Unlock()
		return
	}
	c.dead = true
	c.failAllPendingLocked()
	proc := c.proc
	c.proc = nil
	c.stdin = nil
	c.mu.Unlock()
	if proc != nil {
		proc.Terminate()
	}
}

func (c *AndroidShellChannel) ensureSpawned() {
	c.mu.Lock()
	if c.closed || c.dead || c.proc != nil {
		c.mu.Unlock()
		return
	}
	cmd := exec.Command(c.bin, c.args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		c.dead = true
		c.mu.Unlock()
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		c.dead = true
		c.mu.Unlock()
		return
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		c.dead = true
		c.mu.Unlock()
		return
	}
	proc, err := startManagedProcess(cmd)
	if err != nil {
		c.dead = true
		c.mu.Unlock()
		return
	}
	c.proc = proc
	c.stdin = stdin
	c.mu.Unlock()
	go c.readStdout(stdout)
	go c.readStderr(stderr)
	go func() {
		<-proc.Done()
		c.mu.Lock()
		current := c.proc == proc
		c.mu.Unlock()
		if current {
			c.markDead()
		}
	}()
}

func (c *AndroidShellChannel) readStderr(reader io.Reader) {
	_, _ = io.Copy(io.Discard, reader)
}

func (c *AndroidShellChannel) readStdout(reader io.Reader) {
	br := bufio.NewReader(reader)
	for {
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			line = strings.TrimSuffix(line, "\n")
			line = strings.TrimSuffix(line, "\r")
			c.handleOutputLine(line)
		}
		if err != nil {
			return
		}
	}
}

func (c *AndroidShellChannel) handleOutputLine(line string) {
	c.mu.Lock()
	active := c.inFlight
	if active == nil {
		c.mu.Unlock()
		return
	}
	idx := strings.Index(line, active.marker)
	if idx == -1 {
		c.mu.Unlock()
		return
	}
	tail := strings.TrimSpace(line[idx+len(active.marker):])
	code, err := strconv.Atoi(tail)
	ok := err == nil && code == 0
	if active.timer != nil {
		active.timer.Stop()
	}
	c.inFlight = nil
	c.mu.Unlock()
	active.item.resCh <- ok
	c.mu.Lock()
	c.drainLocked()
	c.mu.Unlock()
}

func (c *AndroidShellChannel) drainLocked() {
	if c.closed || c.dead || c.inFlight != nil {
		return
	}
	if c.proc == nil {
		c.mu.Unlock()
		c.ensureSpawned()
		c.mu.Lock()
	}
	if len(c.queue) == 0 {
		return
	}
	next := c.queue[0]
	c.queue = c.queue[1:]
	if c.stdin == nil {
		next.resCh <- false
		go c.markDead()
		return
	}
	c.seq++
	marker := fmt.Sprintf("__MOTE_ADB_%d__", c.seq)
	active := &adbInFlight{item: next, marker: marker}
	c.inFlight = active
	active.timer = time.AfterFunc(8*time.Second, func() {
		c.mu.Lock()
		if c.inFlight == active {
			c.inFlight = nil
			c.mu.Unlock()
			next.resCh <- false
			c.markDead()
			return
		}
		c.mu.Unlock()
	})
	if _, err := c.stdin.Write([]byte(fmt.Sprintf("%s; echo %s $?\n", next.command, marker))); err != nil {
		if active.timer != nil {
			active.timer.Stop()
		}
		if c.inFlight == active {
			c.inFlight = nil
		}
		next.resCh <- false
		c.mu.Unlock()
		c.markDead()
		return
	}
}

func (c *AndroidShellChannel) Exec(command string, timeoutMs int) bool {
	if timeoutMs <= 0 {
		timeoutMs = adbShellCmdTimeoutMs
	}
	c.mu.Lock()
	if c.closed || c.dead {
		c.mu.Unlock()
		return false
	}
	resCh := make(chan bool, 1)
	item := &adbQueueItem{command: command, resCh: resCh}
	c.queue = append(c.queue, item)
	c.mu.Unlock()
	c.ensureSpawned()
	c.mu.Lock()
	// Custom timeout uses the provided timeoutMs.
	c.drainLocked()
	if c.inFlight != nil && c.inFlight.item == item && c.inFlight.timer != nil {
		c.inFlight.timer.Stop()
		active := c.inFlight
		active.timer = time.AfterFunc(time.Duration(timeoutMs)*time.Millisecond, func() {
			c.mu.Lock()
			if c.inFlight == active {
				c.inFlight = nil
				c.mu.Unlock()
				item.resCh <- false
				c.markDead()
				return
			}
			c.mu.Unlock()
		})
	}
	c.mu.Unlock()
	return <-resCh
}

func (c *AndroidShellChannel) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.failAllPendingLocked()
	proc := c.proc
	stdin := c.stdin
	c.proc = nil
	c.stdin = nil
	c.mu.Unlock()
	if stdin != nil {
		_ = stdin.Close()
	}
	if proc != nil {
		proc.Terminate()
	}
}

// ---------------------------------------------------------------------------
// NativeInputHub

type SessionController interface {
	RecordActivity(id string, draft RecordActivityDraft) (*ActivityEntry, *ApiError)
	SendInput(id string, raw any, actor ...string) (*SendInputResult, *ApiError)
}

type NativeInputHubOptions struct {
	Config                  *Config
	Manager                 SessionController
	CreateIosChannel        func(udid string) IosHidExecutor
	CreateAndroidChannel    func(serial string) AndroidShellExecutor
	AndroidAutomationDriver AndroidAutomationDriver
	IosPersistentDriver     *IosPersistentDriver
	PbcopyIos               func(udid, text string) bool
	LaunchIosHome           func(udid string) bool
	IosOrientation          func(target InputSessionTarget) string
	FillFocusDelayMs        *int
	GestureTimeScale        *float64
}

type InputSessionTarget struct {
	SessionID   string
	Platform    string
	UDID        string
	Serial      string
	Width       int
	Height      int
	ClientID    string
	ClientLabel string
}

type activePointerGesture struct {
	startX      float64
	startY      float64
	orientation string
	startedAt   int64
	maxDistance float64
	usedNative  bool
}

type NormalizedSwipeStep struct {
	X1           float64
	Y1           float64
	X2           float64
	Y2           float64
	DurationMs   int
	PauseAfterMs int
}

var ScrollDirections = []string{"up", "down", "left", "right", "top", "bottom", "refresh"}

func IsScrollDirection(value string) bool {
	for _, dir := range ScrollDirections {
		if dir == value {
			return true
		}
	}
	return false
}

func ComputeScrollSwipes(direction string, rawAmount ...float64) []NormalizedSwipeStep {
	amount := 0.6
	if len(rawAmount) > 0 && isFinite(rawAmount[0]) {
		amount = math.Min(1, math.Max(0.1, rawAmount[0]))
	}
	span := 0.7 * amount
	half := span / 2
	switch direction {
	case "down":
		return []NormalizedSwipeStep{{X1: 0.5, Y1: clamp01(0.5 + half), X2: 0.5, Y2: clamp01(0.5 - half), DurationMs: 260}}
	case "up":
		return []NormalizedSwipeStep{{X1: 0.5, Y1: clamp01(0.5 - half), X2: 0.5, Y2: clamp01(0.5 + half), DurationMs: 260}}
	case "right":
		return []NormalizedSwipeStep{{X1: clamp01(0.5 + half), Y1: 0.5, X2: clamp01(0.5 - half), Y2: 0.5, DurationMs: 260}}
	case "left":
		return []NormalizedSwipeStep{{X1: clamp01(0.5 - half), Y1: 0.5, X2: clamp01(0.5 + half), Y2: 0.5, DurationMs: 260}}
	case "refresh":
		return []NormalizedSwipeStep{{X1: 0.5, Y1: 0.22, X2: 0.5, Y2: clamp01(0.22 + 0.62*amount), DurationMs: 420}}
	case "top":
		flicks := int(math.Max(1, math.Min(3, math.Round(3*amount))))
		out := make([]NormalizedSwipeStep, 0, flicks)
		for i := 0; i < flicks; i++ {
			step := NormalizedSwipeStep{X1: 0.5, Y1: 0.2, X2: 0.5, Y2: 0.85, DurationMs: 150}
			if i < flicks-1 {
				step.PauseAfterMs = 60
			}
			out = append(out, step)
		}
		return out
	case "bottom":
		flicks := int(math.Max(1, math.Min(3, math.Round(3*amount))))
		out := make([]NormalizedSwipeStep, 0, flicks)
		for i := 0; i < flicks; i++ {
			step := NormalizedSwipeStep{X1: 0.5, Y1: 0.85, X2: 0.5, Y2: 0.2, DurationMs: 150}
			if i < flicks-1 {
				step.PauseAfterMs = 60
			}
			out = append(out, step)
		}
		return out
	}
	return []NormalizedSwipeStep{}
}

type NativeInputHub struct {
	mu                      sync.Mutex
	iosChannels             map[string]IosHidExecutor
	androidChannels         map[string]AndroidShellExecutor
	activePointers          map[string]*activePointerGesture
	keyTextChains           map[string]chan struct{}
	pointerChains           map[string]chan struct{}
	iosUDIDs                map[string]string
	config                  *Config
	manager                 SessionController
	createIosChannel        func(udid string) IosHidExecutor
	createAndroidChannel    func(serial string) AndroidShellExecutor
	androidAutomationDriver AndroidAutomationDriver
	iosPersistentDriver     *IosPersistentDriver
	pbcopyIos               func(udid, text string) bool
	launchIosHome           func(udid string) bool
	iosOrientation          func(target InputSessionTarget) string
	fillFocusDelayMs        int
	gestureTimeScale        float64
}

// SetIosOrientation configures the callback returning the current iOS device
// orientation ("portrait", "portraitUpsideDown", "landscapeLeft", or
// "landscapeRight") so normalized UI coordinates are mapped into IndigoHID's
// portrait hardware digitizer space.
func (h *NativeInputHub) SetIosOrientation(fn func(target InputSessionTarget) string) {
	h.mu.Lock()
	h.iosOrientation = fn
	h.mu.Unlock()
}

func (h *NativeInputHub) currentIosOrientation(target InputSessionTarget) string {
	if target.Platform != "ios" {
		return "portrait"
	}
	h.mu.Lock()
	fn := h.iosOrientation
	h.mu.Unlock()
	if fn == nil {
		return "portrait"
	}
	if orient := strings.TrimSpace(fn(target)); orient != "" {
		return orient
	}
	return "portrait"
}

// iosPortraitCoords maps normalized UI coordinates (0..1, 0..1) in the given
// device orientation into iOS Simulator's portrait hardware digitizer space.
// Verified empirically on iOS 27.2 iPhone 17:
//   - portrait:           (x, y)
//   - portraitUpsideDown: (1 - x, 1 - y)
//   - landscapeLeft:      (1 - y, x)
//   - landscapeRight:     (y, 1 - x)
func iosPortraitCoords(orientation string, nx, ny float64) (float64, float64) {
	x, y := clamp01(nx), clamp01(ny)
	switch strings.TrimSpace(orientation) {
	case "landscapeLeft":
		return clamp01(1 - y), clamp01(x)
	case "landscapeRight":
		return clamp01(y), clamp01(1 - x)
	case "portraitUpsideDown":
		return clamp01(1 - x), clamp01(1 - y)
	default:
		return x, y
	}
}

// iosPortraitDelta rotates a scroll delta vector (dx, dy) from UI orientation
// space into iOS Simulator's portrait hardware digitizer space.
func iosPortraitDelta(orientation string, dx, dy float64) (float64, float64) {
	switch strings.TrimSpace(orientation) {
	case "landscapeLeft":
		return -dy, dx
	case "landscapeRight":
		return dy, -dx
	case "portraitUpsideDown":
		return -dx, -dy
	default:
		return dx, dy
	}
}

func NewNativeInputHub(options NativeInputHubOptions) *NativeInputHub {
	hub := &NativeInputHub{
		iosChannels:             map[string]IosHidExecutor{},
		androidChannels:         map[string]AndroidShellExecutor{},
		activePointers:          map[string]*activePointerGesture{},
		keyTextChains:           map[string]chan struct{}{},
		pointerChains:           map[string]chan struct{}{},
		iosUDIDs:                map[string]string{},
		config:                  options.Config,
		manager:                 options.Manager,
		androidAutomationDriver: options.AndroidAutomationDriver,
		iosPersistentDriver:     options.IosPersistentDriver,
		launchIosHome:           options.LaunchIosHome,
		iosOrientation:          options.IosOrientation,
		fillFocusDelayMs:        100,
		gestureTimeScale:        1,
	}
	if options.FillFocusDelayMs != nil {
		hub.fillFocusDelayMs = *options.FillFocusDelayMs
	}
	if options.GestureTimeScale != nil {
		hub.gestureTimeScale = *options.GestureTimeScale
	}
	if options.LaunchIosHome == nil {
		hub.launchIosHome = launchIosSpringboard
	}
	if options.CreateIosChannel != nil {
		hub.createIosChannel = options.CreateIosChannel
	} else {
		hub.createIosChannel = func(udid string) IosHidExecutor {
			bin := EnsureIosHidHelper()
			if bin == "" {
				return nil
			}
			return NewIosHidChannel(udid, bin)
		}
	}
	if options.CreateAndroidChannel != nil {
		hub.createAndroidChannel = options.CreateAndroidChannel
	} else {
		hub.createAndroidChannel = func(serial string) AndroidShellExecutor {
			sdkPaths := []string{}
			if hub.config != nil {
				sdkPaths = hub.config.AndroidSdkPaths
			}
			adb := findAdbBinarySync(sdkPaths)
			if adb == "" {
				return nil
			}
			return AndroidShellChannelForDevice(adb, serial)
		}
	}
	if options.PbcopyIos != nil {
		hub.pbcopyIos = options.PbcopyIos
	} else {
		hub.pbcopyIos = pbcopyToIosSimulator
	}
	return hub
}

func pbcopyToIosSimulator(udid, text string) bool {
	/* Xcode 27+ routes simulator pasteboard through CoreDevice, and legacy
	 * `simctl pbcopy` exits 0 without updating it. Prefer devicectl there and
	 * fall back to simctl on older Xcode installs. */
	if runPbcopyCommand("xcrun", []string{"devicectl", "device", "pasteboard", "copy", "-d", udid}, text) {
		return true
	}
	return runPbcopyCommand("xcrun", []string{"simctl", "pbcopy", udid}, text)
}

func launchIosSpringboard(udid string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "xcrun", "simctl", "launch", udid, "com.apple.springboard").Run(); err != nil {
		return false
	}
	/* simctl launch returns before SpringBoard finishes foregrounding. */
	time.Sleep(750 * time.Millisecond)
	return true
}

func utf8LocaleEnv() map[string]string {
	return map[string]string{
		"LANG":   "en_US.UTF-8",
		"LC_ALL": "en_US.UTF-8",
	}
}

func runPbcopyCommand(name string, args []string, text string) bool {
	cmd := exec.Command(name, args...)
	// launchd daemons inherit no LANG/LC_ALL, causing `xcrun simctl pbcopy` to
	// decode UTF-8 bytes as MacRoman (e.g. "Café" -> "Caf√©").
	cmd.Env = mergeEnv(os.Environ(), utf8LocaleEnv())
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return false
	}
	if err := cmd.Start(); err != nil {
		return false
	}
	done := make(chan error, 1)
	go func() {
		_, _ = stdin.Write([]byte(text))
		_ = stdin.Close()
		done <- cmd.Wait()
	}()
	select {
	case err := <-done:
		return err == nil
	case <-time.After(time.Duration(iosPbcopyTimeoutMs) * time.Millisecond):
		_ = cmd.Process.Kill()
		return false
	}
}

func sleepDuration(ms int) {
	if ms > 0 {
		time.Sleep(time.Duration(ms) * time.Millisecond)
	}
}

func (h *NativeInputHub) getIosChannel(target InputSessionTarget) IosHidExecutor {
	if target.Platform != "ios" || target.UDID == "" {
		return nil
	}
	h.mu.Lock()
	if h.iosUDIDs == nil {
		h.iosUDIDs = map[string]string{}
	}
	h.iosUDIDs[target.SessionID] = target.UDID
	existing := h.iosChannels[target.SessionID]
	if existing != nil && existing.IsAlive() {
		h.mu.Unlock()
		return existing
	}
	if existing != nil {
		delete(h.iosChannels, target.SessionID)
		existing.Close()
	}
	factory := h.createIosChannel
	h.mu.Unlock()
	created := factory(target.UDID)
	if created == nil {
		return nil
	}
	h.mu.Lock()
	h.iosChannels[target.SessionID] = created
	h.mu.Unlock()
	return created
}

func (h *NativeInputHub) getAndroidChannel(target InputSessionTarget) AndroidShellExecutor {
	if target.Platform != "android" {
		return nil
	}
	serial := target.Serial
	if serial == "" {
		serial = target.UDID
	}
	if serial == "" {
		return nil
	}
	h.mu.Lock()
	existing := h.androidChannels[target.SessionID]
	if existing != nil && existing.IsAlive() {
		h.mu.Unlock()
		return existing
	}
	if existing != nil {
		delete(h.androidChannels, target.SessionID)
		existing.Close()
	}
	factory := h.createAndroidChannel
	h.mu.Unlock()
	created := factory(serial)
	if created == nil {
		return nil
	}
	h.mu.Lock()
	h.androidChannels[target.SessionID] = created
	h.mu.Unlock()
	return created
}

func (h *NativeInputHub) SetAndroidAutomationDriver(driver AndroidAutomationDriver) {
	h.mu.Lock()
	h.androidAutomationDriver = driver
	h.mu.Unlock()
}

func (h *NativeInputHub) SetIosPersistentDriver(driver *IosPersistentDriver) {
	h.mu.Lock()
	h.iosPersistentDriver = driver
	h.mu.Unlock()
}

func (h *NativeInputHub) iosPersistentForTarget(target InputSessionTarget) (*IosPersistentDriver, string) {
	if target.Platform != "ios" || target.UDID == "" {
		return nil, ""
	}
	h.mu.Lock()
	if h.iosUDIDs == nil {
		h.iosUDIDs = map[string]string{}
	}
	h.iosUDIDs[target.SessionID] = target.UDID
	driver := h.iosPersistentDriver
	h.mu.Unlock()
	return driver, target.UDID
}

func (h *NativeInputHub) androidAutomationForTarget(target InputSessionTarget) (AndroidAutomationDriver, string) {
	if target.Platform != "android" {
		return nil, ""
	}
	serial := target.Serial
	if serial == "" {
		serial = target.UDID
	}
	h.mu.Lock()
	driver := h.androidAutomationDriver
	h.mu.Unlock()
	if driver == nil || serial == "" {
		return nil, ""
	}
	return driver, serial
}

func (h *NativeInputHub) TapNormalized(target InputSessionTarget, x, y float64) bool {
	nx, ny := clamp01(x), clamp01(y)
	if target.Platform == "ios" {
		px, py := iosPortraitCoords(h.currentIosOrientation(target), nx, ny)
		if driver, udid := h.iosPersistentForTarget(target); driver != nil {
			if err := driver.Tap(context.Background(), udid, px, py); err == nil {
				return true
			}
		}
		channel := h.getIosChannel(target)
		if channel == nil {
			return false
		}
		if !channel.SendTouch("down", px, py) {
			return false
		}
		return channel.SendTouch("up", px, py)
	}
	px := int(math.Round(nx * float64(target.Width)))
	py := int(math.Round(ny * float64(target.Height)))
	if driver, serial := h.androidAutomationForTarget(target); driver != nil {
		if err := driver.Tap(serial, float64(px), float64(py)); err == nil {
			return true
		}
	}
	channel := h.getAndroidChannel(target)
	if channel == nil {
		return false
	}
	return channel.Exec(fmt.Sprintf("input tap %d %d", px, py), 0)
}

func (h *NativeInputHub) LongPressNormalized(target InputSessionTarget, x, y float64, durationMs ...int) bool {
	nx, ny := clamp01(x), clamp01(y)
	holdMs := 800
	if len(durationMs) > 0 {
		holdMs = durationMs[0]
	}
	holdMs = int(math.Max(50, math.Min(30000, math.Round(float64(holdMs)))))
	if target.Platform == "ios" {
		channel := h.getIosChannel(target)
		if channel == nil {
			return false
		}
		px, py := iosPortraitCoords(h.currentIosOrientation(target), nx, ny)
		if !channel.SendTouch("down", px, py) {
			return false
		}
		sleepDuration(int(math.Round(float64(holdMs) * h.gestureTimeScale)))
		return channel.SendTouch("up", px, py)
	}
	channel := h.getAndroidChannel(target)
	if channel == nil {
		return false
	}
	px := int(math.Round(nx * float64(target.Width)))
	py := int(math.Round(ny * float64(target.Height)))
	timeout := adbShellCmdTimeoutMs
	if holdMs+5000 > timeout {
		timeout = holdMs + 5000
	}
	return channel.Exec(fmt.Sprintf("input swipe %d %d %d %d %d", px, py, px, py, holdMs), timeout)
}

func (h *NativeInputHub) SwipeNormalized(target InputSessionTarget, x1, y1, x2, y2 float64, durationMs ...int) bool {
	nx1, ny1, nx2, ny2 := clamp01(x1), clamp01(y1), clamp01(x2), clamp01(y2)
	dur := 260
	if len(durationMs) > 0 {
		dur = durationMs[0]
	}
	dur = int(math.Max(50, math.Min(5000, math.Round(float64(dur)))))
	if target.Platform == "ios" {
		orient := h.currentIosOrientation(target)
		px1, py1 := iosPortraitCoords(orient, nx1, ny1)
		px2, py2 := iosPortraitCoords(orient, nx2, ny2)
		if driver, udid := h.iosPersistentForTarget(target); driver != nil {
			if err := driver.Swipe(context.Background(), udid, px1, py1, px2, py2, dur); err == nil {
				return true
			}
		}
		channel := h.getIosChannel(target)
		if channel == nil {
			return false
		}
		if !channel.SendTouch("down", px1, py1) {
			return false
		}
		steps := int(math.Max(4, math.Min(18, math.Round(float64(dur)/18))))
		stepDelay := int(math.Round((float64(dur) / float64(steps)) * h.gestureTimeScale))
		for i := 1; i <= steps; i++ {
			t := float64(i) / float64(steps)
			mx := nx1 + (nx2-nx1)*t
			my := ny1 + (ny2-ny1)*t
			pmx, pmy := iosPortraitCoords(orient, mx, my)
			sleepDuration(stepDelay)
			if !channel.SendTouch("move", pmx, pmy) {
				return false
			}
		}
		return channel.SendTouch("up", px2, py2)
	}
	px1 := int(math.Round(nx1 * float64(target.Width)))
	py1 := int(math.Round(ny1 * float64(target.Height)))
	px2 := int(math.Round(nx2 * float64(target.Width)))
	py2 := int(math.Round(ny2 * float64(target.Height)))
	if driver, serial := h.androidAutomationForTarget(target); driver != nil {
		if err := driver.Swipe(serial, float64(px1), float64(py1), float64(px2), float64(py2), dur); err == nil {
			return true
		}
	}
	channel := h.getAndroidChannel(target)
	if channel == nil {
		return false
	}
	timeout := adbShellCmdTimeoutMs
	if dur+5000 > timeout {
		timeout = dur + 5000
	}
	return channel.Exec(fmt.Sprintf("input swipe %d %d %d %d %d", px1, py1, px2, py2, dur), timeout)
}

func (h *NativeInputHub) ScrollNormalized(target InputSessionTarget, direction string, amount ...float64) bool {
	swipes := ComputeScrollSwipes(direction, amount...)
	for _, swipe := range swipes {
		if !h.SwipeNormalized(target, swipe.X1, swipe.Y1, swipe.X2, swipe.Y2, swipe.DurationMs) {
			return false
		}
		if swipe.PauseAfterMs > 0 {
			sleepDuration(int(math.Round(float64(swipe.PauseAfterMs) * h.gestureTimeScale)))
		}
	}
	return true
}

func buildIosASCIIKeyEvents(text string) ([]IosKeyEvent, bool) {
	events := make([]IosKeyEvent, 0, len(text)*3)
	for _, ch := range text {
		mapped, ok := AsciiCharToHid(ch)
		if !ok {
			return nil, false
		}
		if mapped.Shift {
			events = append(events,
				IosKeyEvent{Code: HIDLeftShift, Phase: "down"},
				IosKeyEvent{Code: mapped.Code},
				IosKeyEvent{Code: HIDLeftShift, Phase: "up"},
			)
		} else {
			events = append(events, IosKeyEvent{Code: mapped.Code})
		}
	}
	return events, true
}

func (h *NativeInputHub) sendIosASCII(channel IosHidExecutor, text string) bool {
	strokes := make([]HIDStroke, 0, len(text))
	for _, ch := range text {
		mapped, ok := AsciiCharToHid(ch)
		if !ok {
			return false
		}
		strokes = append(strokes, mapped)
	}
	for _, stroke := range strokes {
		if stroke.Shift {
			if !channel.SendKey(HIDLeftShift, "down") {
				return false
			}
			ok := channel.SendKey(stroke.Code, "")
			upOk := channel.SendKey(HIDLeftShift, "up")
			if !ok || !upOk {
				return false
			}
		} else if !channel.SendKey(stroke.Code, "") {
			return false
		}
	}
	return true
}

func (h *NativeInputHub) sendIosPaste(channel IosHidExecutor, udid, text string) bool {
	if !h.pbcopyIos(udid, text) {
		return false
	}
	if !channel.SendKey(HIDLeftGUI, "down") {
		return false
	}
	pasteOk := channel.SendKey(HIDKeyV, "")
	upOk := channel.SendKey(HIDLeftGUI, "up")
	return pasteOk && upOk
}

func canDirectType(text string) bool {
	/* Every printable US-ASCII character can be injected as a hardware key
	 * sequence on iOS. Avoid pasting ASCII: on modern iOS Cmd+V triggers the
	 * cross-app paste authorization prompt. */
	for _, ch := range text {
		if _, ok := AsciiCharToHid(ch); !ok {
			return false
		}
	}
	return true
}

func (h *NativeInputHub) TypeText(target InputSessionTarget, text string) bool {
	if text == "" {
		return true
	}
	if target.Platform == "ios" && target.UDID != "" {
		if canDirectType(text) {
			if driver, udid := h.iosPersistentForTarget(target); driver != nil {
				if events, ok := buildIosASCIIKeyEvents(text); ok {
					if err := driver.SendKeys(context.Background(), udid, events); err == nil {
						return true
					}
				}
			}
			channel := h.getIosChannel(target)
			if channel == nil {
				return false
			}
			return h.sendIosASCII(channel, text)
		}
		if driver, udid := h.iosPersistentForTarget(target); driver != nil {
			if h.pbcopyIos(udid, text) {
				if err := driver.SendKeys(context.Background(), udid, []IosKeyEvent{
					{Code: HIDLeftGUI, Phase: "down"},
					{Code: HIDKeyV},
					{Code: HIDLeftGUI, Phase: "up"},
				}); err == nil {
					return true
				}
			}
		}
		channel := h.getIosChannel(target)
		if channel == nil {
			return false
		}
		return h.sendIosPaste(channel, target.UDID, text)
	}
	if target.Platform == "android" {
		if driver, serial := h.androidAutomationForTarget(target); driver != nil {
			if err := driver.Text(serial, text); err == nil {
				return true
			}
		}
		channel := h.getAndroidChannel(target)
		if channel == nil {
			return false
		}
		return channel.Exec("input text "+escapeAdbShellInputText(text), 0)
	}
	return false
}

func (h *NativeInputHub) SendButton(target InputSessionTarget, name string) bool {
	if target.Platform == "ios" {
		if name == "back" {
			return h.SwipeNormalized(target, 0.02, 0.5, 0.8, 0.5, 220)
		}
		if name == "unlock" {
			return h.SwipeNormalized(target, 0.5, 0.95, 0.5, 0.1, 250)
		}
		if driver, udid := h.iosPersistentForTarget(target); driver != nil {
			if err := driver.Button(context.Background(), udid, name); err == nil {
				return true
			}
		}
		channel := h.getIosChannel(target)
		if channel != nil && channel.SendButton(name) {
			return true
		}
		if name == "home" && target.UDID != "" && h.launchIosHome != nil {
			return h.launchIosHome(target.UDID)
		}
		return false
	}
	if target.Platform == "android" {
		if name == "unlock" {
			channel := h.getAndroidChannel(target)
			if channel == nil {
				return false
			}
			return channel.Exec("input keyevent KEYCODE_WAKEUP && wm dismiss-keyguard && input keyevent KEYCODE_MENU", 0)
		}
		if driver, serial := h.androidAutomationForTarget(target); driver != nil {
			if buttonDriver, ok := driver.(AndroidButtonDriver); ok {
				if err := buttonDriver.Button(serial, name); err == nil {
					return true
				}
			}
		}
		channel := h.getAndroidChannel(target)
		if channel == nil {
			return false
		}
		keycode := "187"
		switch name {
		case "home":
			keycode = "KEYCODE_HOME"
		case "back":
			keycode = "KEYCODE_BACK"
		case "lock":
			keycode = "KEYCODE_POWER"
		}
		return channel.Exec("input keyevent "+keycode, 0)
	}
	return false
}

func (h *NativeInputHub) SendKey(target InputSessionTarget, key string, modifiers ...string) bool {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return false
	}
	normalized := strings.Map(func(r rune) rune {
		if r == ' ' || r == '_' || r == '-' {
			return -1
		}
		return r
	}, strings.ToLower(trimmed))
	mods := modifiers
	if len(mods) == 0 {
		switch normalized {
		case "home", "homebutton":
			return h.SendButton(target, "home")
		case "back", "backbutton":
			return h.SendButton(target, "back")
		case "lock", "power":
			return h.SendButton(target, "lock")
		case "appswitcher":
			return h.SendButton(target, "app_switcher")
		}
	}
	resolved, hasResolved := resolveKeyNameToHID(trimmed)
	if target.Platform == "ios" {
		if !hasResolved {
			return false
		}
		hidMods := []int{}
		seen := map[int]bool{}
		for _, mod := range mods {
			code, ok := modifierNameToHID[strings.ToLower(strings.TrimSpace(mod))]
			if ok && !seen[code] {
				seen[code] = true
				hidMods = append(hidMods, code)
			}
		}
		if resolved.Shift && !seen[HIDLeftShift] {
			hidMods = append(hidMods, HIDLeftShift)
		}
		if driver, udid := h.iosPersistentForTarget(target); driver != nil {
			events := make([]IosKeyEvent, 0, len(hidMods)*2+1)
			for _, modCode := range hidMods {
				events = append(events, IosKeyEvent{Code: modCode, Phase: "down"})
			}
			events = append(events, IosKeyEvent{Code: resolved.Code})
			for i := len(hidMods) - 1; i >= 0; i-- {
				events = append(events, IosKeyEvent{Code: hidMods[i], Phase: "up"})
			}
			if err := driver.SendKeys(context.Background(), udid, events); err == nil {
				return true
			}
		}
		channel := h.getIosChannel(target)
		if channel == nil {
			return false
		}
		pressed := []int{}
		for _, modCode := range hidMods {
			if !channel.SendKey(modCode, "down") {
				for i := len(pressed) - 1; i >= 0; i-- {
					channel.SendKey(pressed[i], "up")
				}
				return false
			}
			pressed = append(pressed, modCode)
		}
		keyOk := channel.SendKey(resolved.Code, "")
		allUpOk := true
		for i := len(pressed) - 1; i >= 0; i-- {
			if !channel.SendKey(pressed[i], "up") {
				allUpOk = false
			}
		}
		return keyOk && allUpOk
	}
	if target.Platform == "android" {
		channel := h.getAndroidChannel(target)
		if channel == nil {
			return false
		}
		keycode := trimmed
		if hasResolved {
			keycode = HidCodeToAndroidKeycode(resolved.Code)
		}
		androidMods := []string{}
		seen := map[string]bool{}
		for _, mod := range mods {
			mapped, ok := modifierNameToAndroid[strings.ToLower(strings.TrimSpace(mod))]
			if ok && !seen[mapped] {
				seen[mapped] = true
				androidMods = append(androidMods, mapped)
			}
		}
		if len(androidMods) > 0 {
			return channel.Exec("input keycombination "+strings.Join(androidMods, " ")+" "+keycode, 0)
		}
		return channel.Exec("input keyevent "+keycode, 0)
	}
	return false
}

func (h *NativeInputHub) clearFocusedField(target InputSessionTarget) bool {
	if target.Platform == "ios" {
		if driver, udid := h.iosPersistentForTarget(target); driver != nil {
			if err := driver.SendKeys(context.Background(), udid, []IosKeyEvent{
				{Code: HIDLeftGUI, Phase: "down"},
				{Code: HIDKeyA},
				{Code: HIDLeftGUI, Phase: "up"},
				{Code: HIDKeyBackspace},
			}); err == nil {
				return true
			}
		}
		channel := h.getIosChannel(target)
		if channel == nil {
			return false
		}
		if !channel.SendKey(HIDLeftGUI, "down") {
			return false
		}
		selectOk := channel.SendKey(HIDKeyA, "")
		upOk := channel.SendKey(HIDLeftGUI, "up")
		if !selectOk || !upOk {
			return false
		}
		return channel.SendKey(HIDKeyBackspace, "")
	}
	if target.Platform == "android" {
		if driver, serial := h.androidAutomationForTarget(target); driver != nil {
			if clearDriver, ok := driver.(AndroidClearDriver); ok {
				if err := clearDriver.Clear(serial); err == nil {
					return true
				}
			}
		}
		channel := h.getAndroidChannel(target)
		if channel == nil {
			return false
		}
		if !channel.Exec("input keycombination KEYCODE_CTRL_LEFT KEYCODE_A", 0) {
			return false
		}
		return channel.Exec("input keyevent KEYCODE_DEL", 0)
	}
	return false
}

func (h *NativeInputHub) FillFocusedNormalized(target InputSessionTarget, text string) bool {
	return h.FillFocusedNormalizedWithClear(target, text, true)
}

// FillFocusedNormalizedWithClear fills the focused field, optionally clearing
// existing text first. Skipping the clear sequence avoids dismissing empty
// SwiftUI composers (e.g. Reminders) with Cmd+A + Backspace.
// FillFocusedNormalizedAtWithClear sets text on the focused field, optionally
// passing normalized tap coordinates so Android can wait until the newly tapped
// field holds input focus before calling ACTION_SET_TEXT.
func (h *NativeInputHub) FillFocusedNormalizedAtWithClear(target InputSessionTarget, x, y float64, text string, clear bool) bool {
	if target.Platform == "android" {
		if driver, serial := h.androidAutomationForTarget(target); driver != nil {
			if setTextAtDriver, ok := driver.(AndroidSetTextAtDriver); ok {
				px := float64(int(math.Round(clamp01(x) * float64(target.Width))))
				py := float64(int(math.Round(clamp01(y) * float64(target.Height))))
				if err := setTextAtDriver.SetTextAt(serial, text, clear, px, py); err == nil {
					return true
				}
			}
		}
	}
	return h.FillFocusedNormalizedWithClear(target, text, clear)
}

func (h *NativeInputHub) FillFocusedNormalizedWithClear(target InputSessionTarget, text string, clear bool) bool {
	if target.Platform == "android" {
		if driver, serial := h.androidAutomationForTarget(target); driver != nil {
			if setTextDriver, ok := driver.(AndroidSetTextDriver); ok {
				if err := setTextDriver.SetText(serial, text, clear); err == nil {
					return true
				}
			}
		}
	}
	if clear {
		if !h.clearFocusedField(target) {
			if driver, _ := h.androidAutomationForTarget(target); driver == nil {
				return false
			}
		}
	}
	if text == "" {
		return true
	}
	return h.TypeText(target, text)
}

func (h *NativeInputHub) FillNormalized(target InputSessionTarget, x, y float64, text string) bool {
	if !h.TapNormalized(target, x, y) {
		return false
	}
	sleepDuration(h.fillFocusDelayMs)
	return h.FillFocusedNormalized(target, text)
}

func pointerDirection(x1, y1, x2, y2 float64) string {
	dx := x2 - x1
	dy := y2 - y1
	if math.Abs(dx) >= math.Abs(dy) {
		if dx < 0 {
			return "left"
		}
		return "right"
	}
	if dy < 0 {
		return "up"
	}
	return "down"
}

const (
	swipeMinDistanceFrac = 0.015
	swipeMinDurationMs   = 120
	swipeMaxDurationMs   = 1500
)

func (h *NativeInputHub) enqueueKeyText(sessionID string, task func()) {
	h.mu.Lock()
	prev, ok := h.keyTextChains[sessionID]
	next := make(chan struct{})
	if ok && prev != nil {
		go func(prevCh chan struct{}, nextCh chan struct{}) {
			<-prevCh
			task()
			close(nextCh)
		}(prev, next)
	} else {
		go func(nextCh chan struct{}) {
			task()
			close(nextCh)
		}(next)
	}
	h.keyTextChains[sessionID] = next
	h.mu.Unlock()
	go func() {
		<-next
		h.mu.Lock()
		if h.keyTextChains[sessionID] == next {
			delete(h.keyTextChains, sessionID)
		}
		h.mu.Unlock()
	}()
}

func (h *NativeInputHub) recordHumanActivity(target InputSessionTarget, draft RecordActivityDraft) {
	if h.manager == nil {
		return
	}
	draft.Actor = "human"
	draft.ActorLabel = target.ClientLabel
	draft.ActorID = target.ClientID
	_, _ = h.manager.RecordActivity(target.SessionID, draft)
}

func (h *NativeInputHub) enqueuePointer(sessionID string, task func()) {
	h.mu.Lock()
	prev, ok := h.pointerChains[sessionID]
	next := make(chan struct{})
	if ok && prev != nil {
		go func(prevCh chan struct{}, nextCh chan struct{}) {
			<-prevCh
			task()
			close(nextCh)
		}(prev, next)
	} else {
		go func(nextCh chan struct{}) {
			task()
			close(nextCh)
		}(next)
	}
	h.pointerChains[sessionID] = next
	h.mu.Unlock()
	go func() {
		<-next
		h.mu.Lock()
		if h.pointerChains[sessionID] == next {
			delete(h.pointerChains, sessionID)
		}
		h.mu.Unlock()
	}()
}

func (h *NativeInputHub) HandleWsInput(target InputSessionTarget, message WsInputMessage) {
	if message.Type == "pointer" {
		h.enqueuePointer(target.SessionID, func() { h.handlePointer(target, message.Phase, message.X, message.Y, message.Edge) })
		return
	}
	if message.Type == "multitouch" {
		h.enqueuePointer(target.SessionID, func() { h.handleMultiTouch(target, message.Phase, message.X, message.Y, message.X2, message.Y2) })
		return
	}
	if message.Type == "scroll" {
		h.enqueuePointer(target.SessionID, func() { h.handleScroll(target, message.DX, message.DY, message.X, message.Y) })
		return
	}
	if message.Type == "button" {
		go h.handleButton(target, message.Name)
		return
	}
	if message.Type == "key" {
		h.enqueueKeyText(target.SessionID, func() { h.handleKey(target, message.Code, message.KeyPhase) })
		return
	}
	if message.Type == "text" {
		h.enqueueKeyText(target.SessionID, func() { h.handleText(target, message.Text) })
	}
}

func sendIosChannelTouch(channel IosHidExecutor, phase string, x, y float64, edge int) bool {
	if channel == nil {
		return false
	}
	if stream, ok := channel.(IosHidStreamExecutor); ok {
		return stream.SendTouchEdge(phase, x, y, edge)
	}
	return channel.SendTouch(phase, x, y)
}

func (h *NativeInputHub) handleMultiTouch(target InputSessionTarget, phase string, x1, y1, x2, y2 float64) {
	if target.Platform != "ios" {
		return
	}
	channel := h.getIosChannel(target)
	if channel == nil || !channel.IsAlive() {
		return
	}
	if stream, ok := channel.(IosHidStreamExecutor); ok {
		orient := h.currentIosOrientation(target)
		px1, py1 := iosPortraitCoords(orient, x1, y1)
		px2, py2 := iosPortraitCoords(orient, x2, y2)
		stream.SendMultiTouch(phase, px1, py1, px2, py2)
	}
}

func (h *NativeInputHub) handleScroll(target InputSessionTarget, dx, dy, ax, ay float64) {
	if target.Platform == "ios" {
		channel := h.getIosChannel(target)
		if channel == nil || !channel.IsAlive() {
			return
		}
		if stream, ok := channel.(IosHidStreamExecutor); ok {
			orient := h.currentIosOrientation(target)
			pax, pay := iosPortraitCoords(orient, ax, ay)
			pdx, pdy := iosPortraitDelta(orient, dx, dy)
			stream.SendScroll(pdx, pdy, pax, pay)
		}
		return
	}
	// Android: translate wheel delta into a short anchored swipe.
	channel := h.getAndroidChannel(target)
	if channel == nil || target.Width <= 0 || target.Height <= 0 {
		return
	}
	startX := clamp01(ax)
	startY := clamp01(ay)
	endX := clamp01(startX - dx)
	endY := clamp01(startY - dy)
	x1 := int(math.Round(startX * float64(target.Width)))
	y1 := int(math.Round(startY * float64(target.Height)))
	x2 := int(math.Round(endX * float64(target.Width)))
	y2 := int(math.Round(endY * float64(target.Height)))
	if x1 == x2 && y1 == y2 {
		return
	}
	channel.Exec(fmt.Sprintf("input swipe %d %d %d %d 90", x1, y1, x2, y2), 0)
}

func (h *NativeInputHub) handlePointer(target InputSessionTarget, phase string, x, y float64, edge int) {
	if target.Platform == "ios" {
		if phase == "down" {
			orient := h.currentIosOrientation(target)
			px, py := iosPortraitCoords(orient, x, y)
			channel := h.getIosChannel(target)
			ok := sendIosChannelTouch(channel, "down", px, py, edge)
			h.mu.Lock()
			h.activePointers[target.SessionID] = &activePointerGesture{
				startX:      x,
				startY:      y,
				orientation: orient,
				startedAt:   time.Now().UnixMilli(),
				maxDistance: 0,
				usedNative:  ok,
			}
			h.mu.Unlock()
			return
		}
		h.mu.Lock()
		gesture := h.activePointers[target.SessionID]
		h.mu.Unlock()
		orient := ""
		if gesture != nil {
			orient = gesture.orientation
		} else {
			orient = h.currentIosOrientation(target)
		}
		px, py := iosPortraitCoords(orient, x, y)
		if phase == "move" {
			if gesture != nil {
				gesture.maxDistance = math.Max(gesture.maxDistance, math.Hypot(x-gesture.startX, y-gesture.startY))
				if gesture.usedNative {
					h.mu.Lock()
					channel := h.iosChannels[target.SessionID]
					h.mu.Unlock()
					if channel != nil && channel.IsAlive() {
						sendIosChannelTouch(channel, "move", px, py, edge)
					}
				}
			} else {
				channel := h.getIosChannel(target)
				if channel != nil && channel.IsAlive() {
					sendIosChannelTouch(channel, "move", px, py, edge)
				}
			}
			return
		}
		// up
		h.mu.Lock()
		delete(h.activePointers, target.SessionID)
		h.mu.Unlock()
		if gesture != nil && gesture.usedNative {
			h.mu.Lock()
			channel := h.iosChannels[target.SessionID]
			h.mu.Unlock()
			if channel != nil && channel.IsAlive() {
				if sendIosChannelTouch(channel, "up", px, py, edge) {
					startX := gesture.startX
					startY := gesture.startY
					maxDist := math.Max(gesture.maxDistance, math.Hypot(x-startX, y-startY))
					px1 := int(math.Round(startX * float64(target.Width)))
					py1 := int(math.Round(startY * float64(target.Height)))
					if maxDist < swipeMinDistanceFrac {
						h.recordHumanActivity(target, RecordActivityDraft{
							Kind:     "tap",
							Command:  "tap",
							Args:     fmt.Sprintf("%d, %d", px1, py1),
							Detail:   fmt.Sprintf("tap %d, %d", px1, py1),
							Status:   "ok",
							At:       int64Pointer(gesture.startedAt),
							Geometry: &InteractionGeometry{Kind: "tap", X: floatPointer(startX), Y: floatPointer(startY)},
						})
					} else {
						elapsed := time.Now().UnixMilli() - gesture.startedAt
						durationMs := int64(math.Min(swipeMaxDurationMs, math.Max(swipeMinDurationMs, float64(elapsed))))
						h.recordHumanActivity(target, RecordActivityDraft{
							Kind:       "swipe",
							Command:    "swipe",
							Detail:     fmt.Sprintf("swipe %d,%d -> %d,%d", px1, py1, int(math.Round(x*float64(target.Width))), int(math.Round(y*float64(target.Height)))),
							Status:     "ok",
							DurationMs: int64Pointer(durationMs),
							At:         int64Pointer(gesture.startedAt),
							Geometry: &InteractionGeometry{
								Kind:       "swipe",
								X:          floatPointer(startX),
								Y:          floatPointer(startY),
								X2:         floatPointer(x),
								Y2:         floatPointer(y),
								Direction:  pointerDirection(startX, startY, x, y),
								DurationMs: int64Pointer(durationMs),
							},
						})
					}
					return
				}
			}
		}
		if target.Platform == "ios" {
			return
		}
		h.fallbackGesture(target, gesture, x, y)
		return
	}

	// Android — prefer real-time MotionEvent streaming via persistent MoteDriver
	// when available (live drag responsiveness instead of waiting for pointerup).
	driver, serial := h.androidAutomationForTarget(target)
	touchDriver, hasLiveTouch := driver.(AndroidTouchDriver)
	if phase == "down" {
		startedAt := time.Now().UnixMilli()
		usedNative := false
		if hasLiveTouch && target.Width > 0 && target.Height > 0 {
			px := math.Round(clamp01(x) * float64(target.Width))
			py := math.Round(clamp01(y) * float64(target.Height))
			if err := touchDriver.Touch(serial, "down", px, py); err == nil {
				usedNative = true
			}
		}
		h.mu.Lock()
		h.activePointers[target.SessionID] = &activePointerGesture{
			startX:     x,
			startY:     y,
			startedAt:  startedAt,
			usedNative: usedNative,
		}
		h.mu.Unlock()
		return
	}
	h.mu.Lock()
	gesture := h.activePointers[target.SessionID]
	h.mu.Unlock()
	if phase == "move" {
		if gesture != nil {
			gesture.maxDistance = math.Max(gesture.maxDistance, math.Hypot(x-gesture.startX, y-gesture.startY))
			if gesture.usedNative && hasLiveTouch && target.Width > 0 && target.Height > 0 {
				px := math.Round(clamp01(x) * float64(target.Width))
				py := math.Round(clamp01(y) * float64(target.Height))
				if err := touchDriver.Touch(serial, "move", px, py); err != nil {
					gesture.usedNative = false
				}
			}
		}
		return
	}
	h.mu.Lock()
	delete(h.activePointers, target.SessionID)
	h.mu.Unlock()
	startX := x
	startY := y
	startedAt := time.Now().UnixMilli()
	maxDist := math.Hypot(x-startX, y-startY)
	if gesture != nil {
		startX = gesture.startX
		startY = gesture.startY
		if gesture.startedAt > 0 {
			startedAt = gesture.startedAt
		}
		maxDist = math.Max(gesture.maxDistance, math.Hypot(x-startX, y-startY))
	}
	isSwipe := maxDist >= swipeMinDistanceFrac
	if gesture != nil && gesture.usedNative && hasLiveTouch && target.Width > 0 && target.Height > 0 {
		px := math.Round(clamp01(x) * float64(target.Width))
		py := math.Round(clamp01(y) * float64(target.Height))
		if err := touchDriver.Touch(serial, "up", px, py); err == nil {
			px1 := int(math.Round(startX * float64(target.Width)))
			py1 := int(math.Round(startY * float64(target.Height)))
			if !isSwipe {
				h.recordHumanActivity(target, RecordActivityDraft{
					Kind:     "tap",
					Command:  "tap",
					Detail:   fmt.Sprintf("tap %d, %d", px1, py1),
					Status:   "ok",
					At:       int64Pointer(startedAt),
					Geometry: &InteractionGeometry{Kind: "tap", X: floatPointer(startX), Y: floatPointer(startY)},
				})
			} else {
				x2 := int(math.Round(x * float64(target.Width)))
				y2 := int(math.Round(y * float64(target.Height)))
				elapsed := time.Now().UnixMilli() - startedAt
				durationMs := int64(math.Min(swipeMaxDurationMs, math.Max(swipeMinDurationMs, float64(elapsed))))
				h.recordHumanActivity(target, RecordActivityDraft{
					Kind:       "swipe",
					Command:    "swipe",
					Detail:     fmt.Sprintf("swipe %d,%d -> %d,%d", px1, py1, x2, y2),
					Status:     "ok",
					DurationMs: int64Pointer(durationMs),
					At:         int64Pointer(startedAt),
					Geometry: &InteractionGeometry{
						Kind:       "swipe",
						X:          floatPointer(startX),
						Y:          floatPointer(startY),
						X2:         floatPointer(x),
						Y2:         floatPointer(y),
						Direction:  pointerDirection(startX, startY, x, y),
						DurationMs: int64Pointer(durationMs),
					},
				})
			}
			return
		}
	}
	channel := h.getAndroidChannel(target)
	if channel != nil {
		var ok bool
		if !isSwipe {
			px := int(math.Round(startX * float64(target.Width)))
			py := int(math.Round(startY * float64(target.Height)))
			ok = channel.Exec(fmt.Sprintf("input tap %d %d", px, py), 0)
			if ok {
				h.recordHumanActivity(target, RecordActivityDraft{
					Kind:     "tap",
					Command:  "tap",
					Detail:   fmt.Sprintf("tap %d, %d", px, py),
					Status:   "ok",
					At:       int64Pointer(startedAt),
					Geometry: &InteractionGeometry{Kind: "tap", X: floatPointer(startX), Y: floatPointer(startY)},
				})
				return
			}
		} else {
			x1 := int(math.Round(startX * float64(target.Width)))
			y1 := int(math.Round(startY * float64(target.Height)))
			x2 := int(math.Round(x * float64(target.Width)))
			y2 := int(math.Round(y * float64(target.Height)))
			elapsed := int64(swipeMinDurationMs)
			if gesture != nil {
				elapsed = time.Now().UnixMilli() - gesture.startedAt
			}
			durationMs := int64(math.Min(swipeMaxDurationMs, math.Max(swipeMinDurationMs, float64(elapsed))))
			ok = channel.Exec(fmt.Sprintf("input swipe %d %d %d %d %d", x1, y1, x2, y2, durationMs), 0)
			if ok {
				h.recordHumanActivity(target, RecordActivityDraft{
					Kind:       "swipe",
					Command:    "swipe",
					Detail:     fmt.Sprintf("swipe %d,%d -> %d,%d", x1, y1, x2, y2),
					Status:     "ok",
					DurationMs: int64Pointer(durationMs),
					At:         int64Pointer(startedAt),
					Geometry: &InteractionGeometry{
						Kind:       "swipe",
						X:          floatPointer(startX),
						Y:          floatPointer(startY),
						X2:         floatPointer(x),
						Y2:         floatPointer(y),
						Direction:  pointerDirection(startX, startY, x, y),
						DurationMs: int64Pointer(durationMs),
					},
				})
				return
			}
		}
	}
	h.fallbackGesture(target, gesture, x, y)
}

func (h *NativeInputHub) handleButton(target InputSessionTarget, name string) {
	if h.SendButton(target, name) {
		h.recordHumanActivity(target, RecordActivityDraft{
			Kind:     "press",
			Command:  "button",
			Args:     name,
			Detail:   "button " + name,
			Status:   "ok",
			Geometry: &InteractionGeometry{Kind: "button", Label: name},
		})
		return
	}
	if target.Platform == "ios" || h.manager == nil {
		return
	}
	_, _ = h.manager.SendInput(target.SessionID, map[string]any{"_tag": "button", "button": name}, "human", target.ClientLabel, target.ClientID)
}

func (h *NativeInputHub) handleKey(target InputSessionTarget, code int, phase string) {
	if target.Platform == "ios" {
		channel := h.getIosChannel(target)
		if channel != nil {
			if channel.SendKey(code, phase) {
				if phase != "up" {
					keyName := HidCodeToKeyName(code)
					h.recordHumanActivity(target, RecordActivityDraft{
						Kind:     "press",
						Command:  "press",
						Args:     "key " + keyName,
						Detail:   "key " + keyName,
						Status:   "ok",
						Geometry: &InteractionGeometry{Kind: "button", Label: "key " + keyName},
					})
				}
				return
			}
		}
	} else if target.Platform == "android" {
		if phase == "up" {
			return
		}
		channel := h.getAndroidChannel(target)
		if channel != nil {
			keycode := HidCodeToAndroidKeycode(code)
			if channel.Exec("input keyevent "+keycode, 0) {
				keyName := HidCodeToKeyName(code)
				h.recordHumanActivity(target, RecordActivityDraft{
					Kind:     "press",
					Command:  "press",
					Args:     "key " + keyName,
					Detail:   "key " + keyName,
					Status:   "ok",
					Geometry: &InteractionGeometry{Kind: "button", Label: "key " + keyName},
				})
				return
			}
		}
	}
	if phase == "up" || target.Platform == "ios" || h.manager == nil {
		return
	}
	_, _ = h.manager.SendInput(target.SessionID, map[string]any{"_tag": "key", "key": HidCodeToKeyName(code)}, "human", target.ClientLabel, target.ClientID)
}

func (h *NativeInputHub) handleText(target InputSessionTarget, text string) {
	if target.Platform == "ios" && target.UDID != "" {
		channel := h.getIosChannel(target)
		if channel != nil {
			ok := false
			if canDirectType(text) {
				ok = h.sendIosASCII(channel, text)
			} else {
				ok = h.sendIosPaste(channel, target.UDID, text)
			}
			if ok {
				h.recordHumanActivity(target, RecordActivityDraft{
					Kind:     "type",
					Command:  "type",
					Detail:   textMarkerLabel(text),
					Status:   "ok",
					Geometry: &InteractionGeometry{Kind: "type", Text: text},
				})
				return
			}
		}
	} else if target.Platform == "android" {
		channel := h.getAndroidChannel(target)
		if channel != nil {
			if channel.Exec("input text "+escapeAdbShellInputText(text), 0) {
				h.recordHumanActivity(target, RecordActivityDraft{
					Kind:     "type",
					Command:  "type",
					Detail:   textMarkerLabel(text),
					Status:   "ok",
					Geometry: &InteractionGeometry{Kind: "type", Text: text},
				})
				return
			}
		}
	}
	if target.Platform == "ios" || h.manager == nil {
		return
	}
	_, _ = h.manager.SendInput(target.SessionID, map[string]any{"_tag": "text", "text": text}, "human", target.ClientLabel, target.ClientID)
}

func (h *NativeInputHub) fallbackGesture(target InputSessionTarget, gesture *activePointerGesture, endX, endY float64) {
	startX := endX
	startY := endY
	maxDist := 0.0
	startedAt := time.Now().UnixMilli()
	if gesture != nil {
		startX = gesture.startX
		startY = gesture.startY
		maxDist = gesture.maxDistance
		startedAt = gesture.startedAt
	}
	maxDist = math.Max(maxDist, math.Hypot(endX-startX, endY-startY))
	var payload map[string]any
	if maxDist < swipeMinDistanceFrac {
		payload = map[string]any{"_tag": "tap", "x": startX, "y": startY}
	} else {
		duration := int64(math.Min(swipeMaxDurationMs, math.Max(swipeMinDurationMs, float64(time.Now().UnixMilli()-startedAt))))
		payload = map[string]any{"_tag": "swipe", "x1": startX, "y1": startY, "x2": endX, "y2": endY, "durationMs": duration}
	}
	if h.manager != nil {
		_, _ = h.manager.SendInput(target.SessionID, payload, "human", target.ClientLabel, target.ClientID)
	}
}

// ResetIosChannel drops the session's HID helper (and persistent driver) so the
// next input respawns them against the current simulator userspace.
func (h *NativeInputHub) ResetIosChannel(sessionID string) {
	h.mu.Lock()
	ch := h.iosChannels[sessionID]
	delete(h.iosChannels, sessionID)
	udid := h.iosUDIDs[sessionID]
	driver := h.iosPersistentDriver
	h.mu.Unlock()
	if ch != nil {
		ch.Close()
	}
	if driver != nil && udid != "" {
		driver.CloseUDID(udid)
	}
}

func (h *NativeInputHub) StopSession(sessionID string) {
	h.mu.Lock()
	delete(h.activePointers, sessionID)
	delete(h.keyTextChains, sessionID)
	delete(h.pointerChains, sessionID)
	iosChannel := h.iosChannels[sessionID]
	delete(h.iosChannels, sessionID)
	iosUDID := h.iosUDIDs[sessionID]
	delete(h.iosUDIDs, sessionID)
	iosPersistentDriver := h.iosPersistentDriver
	androidChannel := h.androidChannels[sessionID]
	delete(h.androidChannels, sessionID)
	h.mu.Unlock()
	if iosChannel != nil {
		iosChannel.Close()
	}
	if androidChannel != nil {
		androidChannel.Close()
	}
	if iosPersistentDriver != nil && iosUDID != "" {
		iosPersistentDriver.CloseUDID(iosUDID)
	}
}

func (h *NativeInputHub) CloseAll() {
	h.mu.Lock()
	iosChannels := make([]IosHidExecutor, 0, len(h.iosChannels))
	for _, ch := range h.iosChannels {
		iosChannels = append(iosChannels, ch)
	}
	androidChannels := make([]AndroidShellExecutor, 0, len(h.androidChannels))
	for _, ch := range h.androidChannels {
		androidChannels = append(androidChannels, ch)
	}
	iosPersistentDriver := h.iosPersistentDriver
	h.iosChannels = map[string]IosHidExecutor{}
	h.androidChannels = map[string]AndroidShellExecutor{}
	h.activePointers = map[string]*activePointerGesture{}
	h.keyTextChains = map[string]chan struct{}{}
	h.pointerChains = map[string]chan struct{}{}
	h.iosUDIDs = map[string]string{}
	h.mu.Unlock()
	for _, ch := range iosChannels {
		ch.Close()
	}
	for _, ch := range androidChannels {
		ch.Close()
	}
	if iosPersistentDriver != nil {
		iosPersistentDriver.Close()
	}
}

func floatPointer(v float64) *float64 { return &v }
func int64Pointer(v int64) *int64     { return &v }

var _ = filepath.Separator
var _ syscall.Signal
var _ = os.Getpid

// iosEdgeCodes maps an edge name to the IndigoHID edge value that makes the
// system treat the touch as an edge gesture (home indicator, back swipe,
// Notification/Control Center).
var iosEdgeCodes = map[string]int{"top": 1, "left": 2, "bottom": 3, "right": 4}

// PinchNormalized performs a two-finger pinch centred on (cx, cy). scale > 1
// zooms in (fingers spread apart), scale < 1 zooms out. iOS only.
func (h *NativeInputHub) PinchNormalized(target InputSessionTarget, cx, cy, scale float64, durationMs int) bool {
	if target.Platform != "ios" || scale <= 0 {
		return false
	}
	channel := h.getIosChannel(target)
	if channel == nil || !channel.IsAlive() {
		return false
	}
	stream, ok := channel.(IosHidStreamExecutor)
	if !ok {
		return false
	}
	cx, cy = clamp01(cx), clamp01(cy)
	start := 0.12
	if scale < 1 {
		start = 0.36
	}
	end := math.Min(0.46, math.Max(0.04, start*scale))
	dur := int(math.Max(150, math.Min(3000, float64(durationMs))))
	steps := 12
	orient := h.currentIosOrientation(target)
	fingers := func(sep float64) (float64, float64, float64, float64) {
		x1, y1 := iosPortraitCoords(orient, clamp01(cx-sep/2), cy)
		x2, y2 := iosPortraitCoords(orient, clamp01(cx+sep/2), cy)
		return x1, y1, x2, y2
	}
	x1, y1, x2, y2 := fingers(start)
	if !stream.SendMultiTouch("down", x1, y1, x2, y2) {
		return false
	}
	delay := int(math.Round(float64(dur) / float64(steps) * h.gestureTimeScale))
	for i := 1; i <= steps; i++ {
		sleepDuration(delay)
		x1, y1, x2, y2 = fingers(start + (end-start)*float64(i)/float64(steps))
		stream.SendMultiTouch("move", x1, y1, x2, y2)
	}
	return stream.SendMultiTouch("up", x1, y1, x2, y2)
}

// EdgeSwipeNormalized drags from a screen edge toward the centre so the system
// recognises it as an edge gesture. iOS only.
func (h *NativeInputHub) EdgeSwipeNormalized(target InputSessionTarget, edge string, durationMs int) bool {
	if target.Platform != "ios" {
		return false
	}
	code, ok := iosEdgeCodes[strings.ToLower(strings.TrimSpace(edge))]
	if !ok {
		return false
	}
	channel := h.getIosChannel(target)
	if channel == nil || !channel.IsAlive() {
		return false
	}
	stream, ok := channel.(IosHidStreamExecutor)
	if !ok {
		return false
	}
	var sx, sy, ex, ey float64
	switch strings.ToLower(strings.TrimSpace(edge)) {
	case "left":
		sx, sy, ex, ey = 0.0, 0.5, 0.6, 0.5
	case "right":
		sx, sy, ex, ey = 1.0, 0.5, 0.4, 0.5
	case "top":
		sx, sy, ex, ey = 0.5, 0.0, 0.5, 0.6
	default: // bottom
		sx, sy, ex, ey = 0.5, 1.0, 0.5, 0.4
	}
	dur := int(math.Max(120, math.Min(3000, float64(durationMs))))
	steps := 10
	orient := h.currentIosOrientation(target)
	pt := func(x, y float64) (float64, float64) { return iosPortraitCoords(orient, x, y) }
	px, py := pt(sx, sy)
	if !stream.SendTouchEdge("down", px, py, code) {
		return false
	}
	delay := int(math.Round(float64(dur) / float64(steps) * h.gestureTimeScale))
	for i := 1; i <= steps; i++ {
		sleepDuration(delay)
		t := float64(i) / float64(steps)
		mx, my := pt(sx+(ex-sx)*t, sy+(ey-sy)*t)
		stream.SendTouchEdge("move", mx, my, code)
	}
	mx, my := pt(ex, ey)
	return stream.SendTouchEdge("up", mx, my, code)
}
