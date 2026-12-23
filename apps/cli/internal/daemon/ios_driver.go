package daemon

import (
	"bufio"
	"bytes"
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
	"time"
)

const (
	iosDriverReadyTimeout      = 6 * time.Second
	iosDriverPingTimeout       = 2 * time.Second
	iosDriverDumpTimeout       = 15 * time.Second
	iosDriverInputTimeout      = 5 * time.Second
	iosDriverScreenshotTimeout = 10 * time.Second
	iosDriverQuitTimeout       = 500 * time.Millisecond
)

// IosPersistentDriverOptions configures a persistent ios-driver client.
// Zero values use production defaults (compiled embedded helper and timeouts).
type IosPersistentDriverOptions struct {
	HelperPath        string
	ResolveHelper     func() string
	ReadyTimeout      time.Duration
	PingTimeout       time.Duration
	DumpTimeout       time.Duration
	InputTimeout      time.Duration
	ScreenshotTimeout time.Duration
	QuitTimeout       time.Duration
}

// IosPersistentDriver manages one long-lived native ios-driver process per
// booted iOS simulator UDID.
type IosPersistentDriver struct {
	helperPath        string
	resolveHelper     func() string
	readyTimeout      time.Duration
	pingTimeout       time.Duration
	dumpTimeout       time.Duration
	inputTimeout      time.Duration
	screenshotTimeout time.Duration
	quitTimeout       time.Duration

	mu      sync.Mutex
	clients map[string]*iosDriverClient
}

type iosDriverResponse struct {
	ID            json.RawMessage   `json:"id"`
	OK            *bool             `json:"ok"`
	Error         string            `json:"error"`
	ElapsedMs     *float64          `json:"elapsedMs"`
	Elements      []json.RawMessage `json:"elements"`
	RootPid       int               `json:"rootPid,omitempty"`
	IsSpringBoard bool              `json:"isSpringBoard,omitempty"`
	Out           string            `json:"out"`
}

type iosDriverClient struct {
	udid  string
	owner *IosPersistentDriver

	mu      sync.Mutex
	proc    *managedProcess
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	reader  *bufio.Reader
	stderr  *lockedBuffer
	nextID  uint64
	retired bool
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// NewIosPersistentDriver creates a persistent iOS driver client.
func NewIosPersistentDriver(options ...IosPersistentDriverOptions) *IosPersistentDriver {
	opts := IosPersistentDriverOptions{}
	if len(options) > 0 {
		opts = options[0]
	}
	return &IosPersistentDriver{
		helperPath:        opts.HelperPath,
		resolveHelper:     opts.ResolveHelper,
		readyTimeout:      durationOrDefault(opts.ReadyTimeout, iosDriverReadyTimeout),
		pingTimeout:       durationOrDefault(opts.PingTimeout, iosDriverPingTimeout),
		dumpTimeout:       durationOrDefault(opts.DumpTimeout, iosDriverDumpTimeout),
		inputTimeout:      durationOrDefault(opts.InputTimeout, iosDriverInputTimeout),
		screenshotTimeout: durationOrDefault(opts.ScreenshotTimeout, iosDriverScreenshotTimeout),
		quitTimeout:       durationOrDefault(opts.QuitTimeout, iosDriverQuitTimeout),
		clients:           map[string]*iosDriverClient{},
	}
}

func durationOrDefault(value, fallback time.Duration) time.Duration {
	if value > 0 {
		return value
	}
	return fallback
}

func (d *IosPersistentDriver) readyTimeoutOrDefault() time.Duration {
	if d == nil {
		return iosDriverReadyTimeout
	}
	return durationOrDefault(d.readyTimeout, iosDriverReadyTimeout)
}

func (d *IosPersistentDriver) pingTimeoutOrDefault() time.Duration {
	if d == nil {
		return iosDriverPingTimeout
	}
	return durationOrDefault(d.pingTimeout, iosDriverPingTimeout)
}

func (d *IosPersistentDriver) dumpTimeoutOrDefault() time.Duration {
	if d == nil {
		return iosDriverDumpTimeout
	}
	return durationOrDefault(d.dumpTimeout, iosDriverDumpTimeout)
}

func (d *IosPersistentDriver) inputTimeoutOrDefault() time.Duration {
	if d == nil {
		return iosDriverInputTimeout
	}
	return durationOrDefault(d.inputTimeout, iosDriverInputTimeout)
}

func (d *IosPersistentDriver) screenshotTimeoutOrDefault() time.Duration {
	if d == nil {
		return iosDriverScreenshotTimeout
	}
	return durationOrDefault(d.screenshotTimeout, iosDriverScreenshotTimeout)
}

func (d *IosPersistentDriver) quitTimeoutOrDefault() time.Duration {
	if d == nil {
		return iosDriverQuitTimeout
	}
	return durationOrDefault(d.quitTimeout, iosDriverQuitTimeout)
}

func (d *IosPersistentDriver) resolveHelperPath() string {
	if d == nil {
		return ""
	}
	if d.helperPath != "" {
		return d.helperPath
	}
	if d.resolveHelper != nil {
		return d.resolveHelper()
	}
	return EnsureIosDriverHelper()
}

func (d *IosPersistentDriver) clientFor(udid string) *iosDriverClient {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.clients == nil {
		d.clients = map[string]*iosDriverClient{}
	}
	if existing := d.clients[udid]; existing != nil {
		return existing
	}
	client := &iosDriverClient{udid: udid, owner: d}
	d.clients[udid] = client
	return client
}

func (d *IosPersistentDriver) removeClient(udid string, client *iosDriverClient) {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.clients != nil && d.clients[udid] == client {
		delete(d.clients, udid)
	}
	d.mu.Unlock()
}

// Ping checks that the persistent process for udid is responsive.
func (d *IosPersistentDriver) Ping(ctx context.Context, udid string) error {
	_, err := d.request(ctx, udid, "ping", nil, d.pingTimeoutOrDefault())
	return err
}

// Warm eagerly starts the persistent ios-driver process for udid and waits
// until it emits its ready signal so the first real command has zero startup latency.
func (d *IosPersistentDriver) Warm(ctx context.Context, udid string) error {
	if d == nil {
		return nil
	}
	udid = strings.TrimSpace(udid)
	if udid == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	client := d.clientFor(udid)
	if client == nil {
		return nil
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if client.retired {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return client.ensureStartedLocked(ctx)
}

// Dump captures the iOS accessibility tree using the persistent driver.
func (d *IosPersistentDriver) Dump(ctx context.Context, udid string) (*AxSnapshotResult, error) {
	resp, err := d.request(ctx, udid, "dump", nil, d.dumpTimeoutOrDefault())
	if err != nil {
		return nil, err
	}
	elapsed := 0.0
	if resp.ElapsedMs != nil {
		elapsed = *resp.ElapsedMs
	}
	elements := normalizeElements(resp.Elements)
	if elements == nil {
		elements = []AxElement{}
	}
	return &AxSnapshotResult{
		OK:            true,
		ElapsedMs:     elapsed,
		Elements:      elements,
		RootPid:       resp.RootPid,
		IsSpringBoard: resp.IsSpringBoard,
	}, nil
}

// ProbeOverlay runs a fast AXP HitTest (requestType=6) probe to detect whether
// SpringBoard is visually covering the frontmost app and return its alert elements.
func (d *IosPersistentDriver) ProbeOverlay(ctx context.Context, udid string) (*AxSnapshotResult, error) {
	resp, err := d.request(ctx, udid, "overlay", nil, d.pingTimeoutOrDefault()*2)
	if err != nil {
		return nil, err
	}
	elapsed := 0.0
	if resp.ElapsedMs != nil {
		elapsed = *resp.ElapsedMs
	}
	elements := normalizeElements(resp.Elements)
	if elements == nil {
		elements = []AxElement{}
	}
	return &AxSnapshotResult{
		OK:            true,
		ElapsedMs:     elapsed,
		Elements:      elements,
		RootPid:       resp.RootPid,
		IsSpringBoard: resp.IsSpringBoard,
	}, nil
}

// Tap injects a native touch tap through the persistent driver.
func (d *IosPersistentDriver) Tap(ctx context.Context, udid string, x, y float64) error {
	if math.IsNaN(x) || math.IsInf(x, 0) || math.IsNaN(y) || math.IsInf(y, 0) {
		return fmt.Errorf("ios-driver tap requires finite coordinates")
	}
	_, err := d.request(ctx, udid, "tap", map[string]any{"x": x, "y": y}, d.inputTimeoutOrDefault())
	return err
}

// IosKeyEvent describes one HID keyboard event for ios-driver's pipelined
// "keys" command. Empty Phase presses and releases the key.
type IosKeyEvent struct {
	Code  int    `json:"code"`
	Phase string `json:"phase,omitempty"`
}

// Button injects a native hardware button press (home, lock, app_switcher)
// through the persistent driver, avoiding a cold ios-hid-input helper spawn.
func (d *IosPersistentDriver) Button(ctx context.Context, udid, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("ios-driver button requires a button name")
	}
	_, err := d.request(ctx, udid, "button", map[string]any{"name": name}, d.inputTimeoutOrDefault())
	return err
}

// SendKeys injects a batch of HID keyboard events in one pipelined RPC
// through the persistent driver (single completion barrier at the end).
func (d *IosPersistentDriver) SendKeys(ctx context.Context, udid string, events []IosKeyEvent) error {
	if len(events) == 0 {
		return nil
	}
	timeout := d.inputTimeoutOrDefault()
	// Give very long strings proportional time without tripping the default 5s cap.
	if extra := time.Duration(len(events)*20) * time.Millisecond; extra > 0 {
		timeout += extra
	}
	_, err := d.request(ctx, udid, "keys", map[string]any{"events": events}, timeout)
	return err
}

// SendKey injects a single HID keyboard event through the persistent driver.
func (d *IosPersistentDriver) SendKey(ctx context.Context, udid string, code int, phase string) error {
	return d.SendKeys(ctx, udid, []IosKeyEvent{{Code: code, Phase: phase}})
}

// Swipe injects a native touch swipe through the persistent driver.
func (d *IosPersistentDriver) Swipe(ctx context.Context, udid string, x1, y1, x2, y2 float64, durationMs int) error {
	for _, value := range []float64{x1, y1, x2, y2} {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return fmt.Errorf("ios-driver swipe requires finite coordinates")
		}
	}
	if durationMs < 0 {
		durationMs = 0
	}
	_, err := d.request(ctx, udid, "swipe", map[string]any{
		"x1": x1, "y1": y1, "x2": x2, "y2": y2, "durationMs": durationMs,
	}, d.inputTimeoutOrDefault())
	return err
}

// Screenshot captures the simulator framebuffer as PNG bytes using the
// persistent driver.
func (d *IosPersistentDriver) Screenshot(ctx context.Context, udid string) ([]byte, error) {
	udid = strings.TrimSpace(udid)
	if udid == "" {
		return nil, fmt.Errorf("ios-driver screenshot requires a simulator UDID")
	}
	tmpFile := filepath.Join(os.TempDir(), "mote-ios-driver-"+randomHex(6)+".png")
	defer os.Remove(tmpFile)
	if _, err := d.request(ctx, udid, "screenshot", map[string]any{"out": tmpFile}, d.screenshotTimeoutOrDefault()); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(tmpFile)
	if err != nil {
		return nil, fmt.Errorf("read ios-driver screenshot: %w", err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("ios-driver screenshot was empty")
	}
	return data, nil
}

func (d *IosPersistentDriver) request(ctx context.Context, udid, cmd string, fields map[string]any, timeout time.Duration) (*iosDriverResponse, error) {
	if d == nil {
		return nil, fmt.Errorf("iOS persistent driver is unavailable")
	}
	udid = strings.TrimSpace(udid)
	if udid == "" {
		return nil, fmt.Errorf("iOS persistent driver requires a simulator UDID")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	client := d.clientFor(udid)
	if client == nil {
		return nil, fmt.Errorf("iOS persistent driver is unavailable")
	}
	return client.roundTrip(ctx, cmd, fields, timeout)
}

// CloseUDID gracefully stops the persistent process for one simulator UDID.
func (d *IosPersistentDriver) CloseUDID(udid string) {
	if d == nil {
		return
	}
	udid = strings.TrimSpace(udid)
	if udid == "" {
		return
	}
	d.mu.Lock()
	var client *iosDriverClient
	if d.clients != nil {
		client = d.clients[udid]
		delete(d.clients, udid)
	}
	d.mu.Unlock()
	if client != nil {
		client.shutdown()
	}
}

// Close gracefully stops every persistent ios-driver process.
func (d *IosPersistentDriver) Close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	clients := make([]*iosDriverClient, 0, len(d.clients))
	for _, client := range d.clients {
		clients = append(clients, client)
	}
	d.clients = map[string]*iosDriverClient{}
	d.mu.Unlock()
	for _, client := range clients {
		client.shutdown()
	}
}

func (c *iosDriverClient) roundTrip(ctx context.Context, cmd string, fields map[string]any, timeout time.Duration) (*iosDriverResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.retired {
		return nil, fmt.Errorf("ios-driver client for %s is closed", c.udid)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := c.ensureStartedLocked(ctx); err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = iosDriverInputTimeout
	}
	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}

	c.nextID++
	id := c.nextID
	payload := make(map[string]any, len(fields)+2)
	for key, value := range fields {
		payload[key] = value
	}
	payload["id"] = id
	payload["cmd"] = cmd
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode ios-driver %s request: %w", cmd, err)
	}
	if err := c.writeLineLocked(ctx, deadline, append(encoded, '\n')); err != nil {
		return nil, c.failLocked(fmt.Sprintf("ios-driver %s request failed for %s: %v", cmd, c.udid, err))
	}
	for {
		line, err := c.readLineLocked(ctx, deadline)
		if err != nil {
			return nil, c.failLocked(fmt.Sprintf("ios-driver %s failed for %s: %v", cmd, c.udid, err))
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		var resp iosDriverResponse
		if err := json.Unmarshal([]byte(trimmed), &resp); err != nil {
			return nil, c.failLocked(fmt.Sprintf("ios-driver %s returned invalid JSON for %s: %v", cmd, c.udid, err))
		}
		if !iosDriverIDMatches(resp.ID, id) {
			continue
		}
		if resp.OK == nil || !*resp.OK {
			message := strings.TrimSpace(resp.Error)
			if message == "" {
				message = fmt.Sprintf("ios-driver %s failed", cmd)
			}
			return nil, fmt.Errorf("%s", message)
		}
		return &resp, nil
	}
}

func (c *iosDriverClient) ensureStartedLocked(ctx context.Context) error {
	if c.proc != nil && !c.proc.Exited() && c.stdin != nil && c.reader != nil {
		return nil
	}
	c.stopProcessLocked()

	helperPath := c.owner.resolveHelperPath()
	if helperPath == "" {
		return c.failLocked(fmt.Sprintf("ios-driver helper is unavailable for %s", c.udid))
	}
	cmd := exec.Command(helperPath, c.udid)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return c.failLocked(fmt.Sprintf("create ios-driver stdin for %s: %v", c.udid, err))
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return c.failLocked(fmt.Sprintf("create ios-driver stdout for %s: %v", c.udid, err))
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return c.failLocked(fmt.Sprintf("create ios-driver stderr for %s: %v", c.udid, err))
	}
	proc, err := startManagedProcess(cmd)
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stderrPipe.Close()
		return c.failLocked(fmt.Sprintf("start ios-driver for %s: %v", c.udid, err))
	}
	c.proc = proc
	c.stdin = stdin
	c.stdout = stdout
	c.reader = bufio.NewReaderSize(stdout, 64*1024)
	c.stderr = &lockedBuffer{}
	stderrBuf := c.stderr
	go func() {
		_, _ = io.Copy(stderrBuf, stderrPipe)
	}()
	go func() {
		<-proc.Done()
		c.onProcessExit(proc)
	}()

	deadline := time.Now().Add(c.owner.readyTimeoutOrDefault())
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	for {
		line, err := c.readLineLocked(ctx, deadline)
		if err != nil {
			stderr := strings.TrimSpace(c.stderr.String())
			if stderr != "" {
				stderr = ": " + stderr
			}
			return c.failLocked(fmt.Sprintf("ios-driver failed to become ready for %s: %v%s", c.udid, err, stderr))
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		var ready struct {
			Ready *bool  `json:"ready"`
			UDID  string `json:"udid"`
			OK    *bool  `json:"ok"`
			Error string `json:"error"`
		}
		if err := json.Unmarshal([]byte(trimmed), &ready); err != nil {
			return c.failLocked(fmt.Sprintf("ios-driver returned invalid startup JSON for %s: %v", c.udid, err))
		}
		if ready.Ready != nil && *ready.Ready {
			if ready.UDID != "" && ready.UDID != c.udid {
				return c.failLocked(fmt.Sprintf("ios-driver ready UDID mismatch: got %s want %s", ready.UDID, c.udid))
			}
			return nil
		}
		if ready.OK != nil && !*ready.OK {
			message := strings.TrimSpace(ready.Error)
			if message == "" {
				message = "ios-driver startup failed"
			}
			return c.failLocked(message)
		}
	}
}

func (c *iosDriverClient) writeLineLocked(ctx context.Context, deadline time.Time, data []byte) error {
	if c.stdin == nil {
		return fmt.Errorf("stdin is not writable")
	}
	errCh := make(chan error, 1)
	writer := c.stdin
	go func() {
		_, err := writer.Write(data)
		errCh <- err
	}()
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case err := <-errCh:
		if err != nil {
			return err
		}
		return nil
	case <-timer.C:
		return fmt.Errorf("write timed out")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *iosDriverClient) readLineLocked(ctx context.Context, deadline time.Time) (string, error) {
	if c.reader == nil {
		return "", fmt.Errorf("stdout is not readable")
	}
	type lineResult struct {
		line string
		err  error
	}
	resultCh := make(chan lineResult, 1)
	reader := c.reader
	go func() {
		line, err := reader.ReadString('\n')
		resultCh <- lineResult{line: line, err: err}
	}()
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case result := <-resultCh:
		if result.err != nil {
			if strings.TrimSpace(result.line) != "" {
				return result.line, nil
			}
			return "", result.err
		}
		return result.line, nil
	case <-timer.C:
		return "", fmt.Errorf("read timed out")
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (c *iosDriverClient) onProcessExit(proc *managedProcess) {
	c.mu.Lock()
	current := c.proc == proc
	if current {
		c.proc = nil
		if c.stdin != nil {
			_ = c.stdin.Close()
			c.stdin = nil
		}
		if c.stdout != nil {
			_ = c.stdout.Close()
			c.stdout = nil
		}
		c.reader = nil
	}
	c.mu.Unlock()
	if current {
		c.owner.removeClient(c.udid, c)
	}
}

func (c *iosDriverClient) failLocked(message string) error {
	c.retired = true
	c.owner.removeClient(c.udid, c)
	c.stopProcessLocked()
	return fmt.Errorf("%s", message)
}

func (c *iosDriverClient) stopProcessLocked() {
	proc := c.proc
	stdin := c.stdin
	stdout := c.stdout
	c.proc = nil
	c.stdin = nil
	c.stdout = nil
	c.reader = nil
	if stdin != nil {
		_ = stdin.Close()
	}
	if stdout != nil {
		_ = stdout.Close()
	}
	if proc != nil && !proc.Exited() {
		proc.Terminate()
	}
}

func (c *iosDriverClient) shutdown() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.retired = true
	c.quitLocked()
}

func (c *iosDriverClient) quitLocked() {
	proc := c.proc
	stdin := c.stdin
	stdout := c.stdout
	if proc != nil && !proc.Exited() && stdin != nil && c.reader != nil {
		c.nextID++
		id := c.nextID
		payload := map[string]any{"id": id, "cmd": "quit"}
		if encoded, err := json.Marshal(payload); err == nil {
			deadline := time.Now().Add(c.owner.quitTimeoutOrDefault())
			if err := c.writeLineLocked(context.Background(), deadline, append(encoded, '\n')); err == nil {
				for {
					line, readErr := c.readLineLocked(context.Background(), deadline)
					if readErr != nil {
						break
					}
					var resp iosDriverResponse
					if json.Unmarshal([]byte(strings.TrimSpace(line)), &resp) != nil {
						break
					}
					if iosDriverIDMatches(resp.ID, id) {
						break
					}
				}
			}
		}
	}
	if stdin != nil {
		_ = stdin.Close()
	}
	c.proc = nil
	c.stdin = nil
	c.stdout = nil
	c.reader = nil
	if proc != nil && !proc.Exited() {
		wait := c.owner.quitTimeoutOrDefault()
		timer := time.NewTimer(wait)
		select {
		case <-proc.Done():
			timer.Stop()
		case <-timer.C:
			proc.Terminate()
			killTimer := time.NewTimer(500 * time.Millisecond)
			select {
			case <-proc.Done():
				killTimer.Stop()
			case <-killTimer.C:
				proc.Kill()
				select {
				case <-proc.Done():
				case <-time.After(250 * time.Millisecond):
				}
			}
		}
	}
	if stdout != nil {
		_ = stdout.Close()
	}
}

func iosDriverIDMatches(raw json.RawMessage, id uint64) bool {
	if len(raw) == 0 {
		return false
	}
	expected := strconv.FormatUint(id, 10)
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == expected {
		return true
	}
	var textID string
	if json.Unmarshal(raw, &textID) == nil && textID == expected {
		return true
	}
	return false
}
