package daemon

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed native/android-driver/mote-android-driver.dex
var androidDriverDex []byte

const (
	androidDriverRemoteDex         = "/data/local/tmp/mote-android-driver.dex"
	androidDriverRemoteDexSHA256   = "/data/local/tmp/mote-android-driver.dex.sha256"
	androidDriverRemoteLog         = "/data/local/tmp/mote-android-driver.log"
	androidDriverHealthTimeout     = 6000 * time.Millisecond
	androidDriverPollInterval      = 25 * time.Millisecond
	androidDriverDumpTimeout       = 3000 * time.Millisecond
	androidDriverInputTimeout      = 15000 * time.Millisecond
	androidDriverScreenshotTimeout = 15000 * time.Millisecond
)

var (
	androidDriverDexSHA256Once sync.Once
	androidDriverDexSHA256Hex  string
)

// androidDriverDexSHA256 returns the SHA-256 hex digest of the embedded DEX, computed once.
func androidDriverDexSHA256() string {
	androidDriverDexSHA256Once.Do(func() {
		sum := sha256.Sum256(androidDriverDex)
		androidDriverDexSHA256Hex = hex.EncodeToString(sum[:])
	})
	return androidDriverDexSHA256Hex
}

// AndroidAccessibilityDriver fetches the accessibility tree from a persistent
// on-device app_process driver.
type AndroidAccessibilityDriver interface {
	Dump(serial string) (string, error)
	CloseSerial(serial string)
	Close()
}

// AndroidAutomationDriver extends the accessibility bridge with native input
// injection and screenshot capture through UiAutomation.
type AndroidAutomationDriver interface {
	AndroidAccessibilityDriver
	Tap(serial string, x, y float64) error
	Swipe(serial string, x1, y1, x2, y2 float64, durationMs int) error
	Text(serial string, text string) error
	Screenshot(serial string) ([]byte, error)
}

// AndroidTouchDriver streams real-time ACTION_DOWN / ACTION_MOVE / ACTION_UP
// MotionEvents through the persistent on-device MoteDriver.
type AndroidTouchDriver interface {
	Touch(serial, phase string, x, y float64) error
}

// AndroidClearDriver clears the focused editable field via UiAutomation key
// events (Ctrl+A, Del) instead of spawning two adb shell input subprocesses.
type AndroidClearDriver interface {
	Clear(serial string) error
}

// AndroidButtonDriver presses hardware buttons (home, back, app_switcher, lock)
// via UiAutomation key events instead of spawning adb shell input subprocesses.
type AndroidButtonDriver interface {
	Button(serial, name string) error
}

// AndroidSetTextDriver sets text on the focused editable field atomically via
// AccessibilityNodeInfo.ACTION_SET_TEXT (falling back to key events when needed).
type AndroidSetTextDriver interface {
	SetText(serial, text string, clear bool) error
}

// AndroidSetTextAtDriver extends AndroidSetTextDriver with target pixel
// coordinates so the driver can wait until the newly tapped field actually
// holds input focus before calling ACTION_SET_TEXT.
type AndroidSetTextAtDriver interface {
	SetTextAt(serial, text string, clear bool, x, y float64) error
}
type androidDriverClient struct {
	serial string
	adbBin string
	port   int
	pid    int
}

// AndroidUiAutomationDriver lazily pushes the embedded DEX, starts the
// on-device MoteDriver via app_process, forwards a local TCP port, and keeps
// one client per Android serial.
type AndroidUiAutomationDriver struct {
	config *Config
	runner CommandRunner

	mu      sync.Mutex
	clients map[string]*androidDriverClient
}

func NewAndroidUiAutomationDriver(config *Config, runner CommandRunner) *AndroidUiAutomationDriver {
	if runner == nil {
		runner = NewExecCommandRunner()
	}
	return &AndroidUiAutomationDriver{
		config:  config,
		runner:  runner,
		clients: map[string]*androidDriverClient{},
	}
}

// Warm eagerly pushes the DEX and starts MoteDriver on serial if not already running.
func (d *AndroidUiAutomationDriver) Warm(serial string) error {
	if d == nil || strings.TrimSpace(serial) == "" {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if client := d.clients[serial]; client != nil {
		return nil
	}
	client, err := d.startClientLocked(serial)
	if err != nil {
		return err
	}
	d.clients[serial] = client
	return nil
}

func (d *AndroidUiAutomationDriver) Dump(serial string) (string, error) {
	if strings.TrimSpace(serial) == "" {
		return "", fmt.Errorf("android driver requires a device serial.")
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	if client := d.clients[serial]; client != nil {
		raw, err := d.fetch(client, "/dump")
		if err == nil {
			return raw, nil
		}
		d.stopClientLocked(serial, client)
	}

	client, err := d.startClientLocked(serial)
	if err != nil {
		return "", err
	}
	d.clients[serial] = client
	raw, err := d.fetch(client, "/dump")
	if err != nil {
		d.stopClientLocked(serial, client)
		return "", err
	}
	return raw, nil
}

func (d *AndroidUiAutomationDriver) withAutomationClient(serial string, fn func(*androidDriverClient) error) error {
	if strings.TrimSpace(serial) == "" {
		return fmt.Errorf("android driver requires a device serial.")
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	if client := d.clients[serial]; client != nil {
		if err := fn(client); err == nil {
			return nil
		} else {
			d.stopClientLocked(serial, client)
		}
	}
	client, err := d.startClientLocked(serial)
	if err != nil {
		return err
	}
	d.clients[serial] = client
	if err := fn(client); err != nil {
		d.stopClientLocked(serial, client)
		return err
	}
	return nil
}

func (d *AndroidUiAutomationDriver) Touch(serial, phase string, x, y float64) error {
	if math.IsNaN(x) || math.IsInf(x, 0) || math.IsNaN(y) || math.IsInf(y, 0) {
		return fmt.Errorf("android driver touch requires finite coordinates.")
	}
	return d.withAutomationClient(serial, func(client *androidDriverClient) error {
		return d.postDriverJSON(client, "/touch", map[string]any{"phase": phase, "x": x, "y": y})
	})
}

func (d *AndroidUiAutomationDriver) Tap(serial string, x, y float64) error {
	if math.IsNaN(x) || math.IsInf(x, 0) || math.IsNaN(y) || math.IsInf(y, 0) {
		return fmt.Errorf("android driver tap requires finite coordinates.")
	}
	return d.withAutomationClient(serial, func(client *androidDriverClient) error {
		return d.postDriverJSON(client, "/tap", map[string]any{"x": x, "y": y})
	})
}

func (d *AndroidUiAutomationDriver) Swipe(serial string, x1, y1, x2, y2 float64, durationMs int) error {
	for _, value := range []float64{x1, y1, x2, y2} {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return fmt.Errorf("android driver swipe requires finite coordinates.")
		}
	}
	if durationMs < 0 {
		durationMs = 0
	}
	return d.withAutomationClient(serial, func(client *androidDriverClient) error {
		return d.postDriverJSON(client, "/swipe", map[string]any{
			"x1": x1, "y1": y1, "x2": x2, "y2": y2, "durationMs": durationMs,
		})
	})
}

func (d *AndroidUiAutomationDriver) Text(serial string, text string) error {
	return d.withAutomationClient(serial, func(client *androidDriverClient) error {
		return d.postDriverJSON(client, "/text", map[string]any{"text": text})
	})
}

func (d *AndroidUiAutomationDriver) Clear(serial string) error {
	return d.withAutomationClient(serial, func(client *androidDriverClient) error {
		return d.postDriverJSON(client, "/clear", map[string]any{})
	})
}

func (d *AndroidUiAutomationDriver) Button(serial, name string) error {
	return d.withAutomationClient(serial, func(client *androidDriverClient) error {
		return d.postDriverJSON(client, "/button", map[string]any{"name": name})
	})
}

func (d *AndroidUiAutomationDriver) SetText(serial, text string, clear bool) error {
	return d.withAutomationClient(serial, func(client *androidDriverClient) error {
		return d.postDriverJSON(client, "/set-text", map[string]any{"text": text, "clear": clear})
	})
}

func (d *AndroidUiAutomationDriver) SetTextAt(serial, text string, clear bool, x, y float64) error {
	return d.withAutomationClient(serial, func(client *androidDriverClient) error {
		return d.postDriverJSON(client, "/set-text", map[string]any{"text": text, "clear": clear, "x": x, "y": y})
	})
}

func (d *AndroidUiAutomationDriver) Screenshot(serial string) ([]byte, error) {
	var data []byte
	err := d.withAutomationClient(serial, func(client *androidDriverClient) error {
		var requestErr error
		data, requestErr = d.fetchDriverBytes(client, "/screenshot")
		return requestErr
	})
	if err != nil {
		return nil, err
	}
	return data, nil
}
func (d *AndroidUiAutomationDriver) CloseSerial(serial string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if client := d.clients[serial]; client != nil {
		d.stopClientLocked(serial, client)
	}
}

func (d *AndroidUiAutomationDriver) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for serial, client := range d.clients {
		d.stopClientLocked(serial, client)
	}
}

func (d *AndroidUiAutomationDriver) stopClientLocked(serial string, client *androidDriverClient) {
	delete(d.clients, serial)
	if client == nil {
		return
	}
	_, _ = d.runner.Run(client.adbBin, []string{
		"-s", client.serial, "forward", "--remove", fmt.Sprintf("tcp:%d", client.port),
	}, CommandOptions{TimeoutMs: 3000, AllowFailure: true})
	if client.pid > 0 {
		_, _ = d.runner.Run(client.adbBin, []string{
			"-s", client.serial, "shell", fmt.Sprintf("kill -9 %d 2>/dev/null || true", client.pid),
		}, CommandOptions{TimeoutMs: 3000, AllowFailure: true})
	}
	_, _ = d.runner.Run(client.adbBin, []string{
		"-s", client.serial, "shell", androidDriverCleanupScript,
	}, CommandOptions{TimeoutMs: 3000, AllowFailure: true})
}

const androidDriverCleanupScript = `for p in /proc/[0-9]*; do pid=${p#/proc/}; [ "$pid" = "$$" ] && continue; cmd=$(tr '\000' ' ' < "$p/cmdline" 2>/dev/null) || continue; case "$cmd" in *MoteDriver*|*mote-android-driver*) kill -9 "$pid" 2>/dev/null || true ;; esac; done; true`

func pushAndroidDriverDex(runner CommandRunner, adbBin, serial string) error {
	wantHash := androidDriverDexSHA256()
	checkCmd := fmt.Sprintf("[ -f %s ] && cat %s 2>/dev/null || true", androidDriverRemoteDex, androidDriverRemoteDexSHA256)
	if out, err := runner.Run(adbBin, []string{
		"-s", serial, "shell", checkCmd,
	}, CommandOptions{TimeoutMs: 5000, AllowFailure: true}); err == nil && out.ExitCode == 0 {
		if strings.TrimSpace(out.StdoutText) == wantHash {
			return nil
		}
	}

	dexPath, err := androidDriverDexPath()
	if err != nil {
		return fmt.Errorf("prepare Android accessibility driver dex: %w", err)
	}
	if _, err := runner.Run(adbBin, []string{
		"-s", serial, "push", dexPath, androidDriverRemoteDex,
	}, CommandOptions{TimeoutMs: 15000}); err != nil {
		return fmt.Errorf("push Android accessibility driver dex: %w", err)
	}
	writeHashCmd := fmt.Sprintf("printf '%%s\\n' %s > %s", wantHash, androidDriverRemoteDexSHA256)
	_, _ = runner.Run(adbBin, []string{
		"-s", serial, "shell", writeHashCmd,
	}, CommandOptions{TimeoutMs: 5000, AllowFailure: true})
	return nil
}

func parseAndroidDriverPID(output string) int {
	for _, field := range strings.Fields(output) {
		if pid, err := strconv.Atoi(field); err == nil && pid > 0 {
			return pid
		}
	}
	return 0
}

func (d *AndroidUiAutomationDriver) startClientLocked(serial string) (*androidDriverClient, error) {
	adbBin := resolveAdbBinary(d.runner, d.config)
	if adbBin == "" {
		return nil, fmt.Errorf("adb not found for Android accessibility driver.")
	}

	// Emulators are started fresh (-read-only) per session, so the dex must be
	// pushed on every driver start rather than cached by serial in daemon memory.
	if err := pushAndroidDriverDex(d.runner, adbBin, serial); err != nil {
		return nil, err
	}

	// UiAutomation permits one active connection per device; clear stale MoteDriver processes.
	_, _ = d.runner.Run(adbBin, []string{
		"-s", serial, "shell", androidDriverCleanupScript,
	}, CommandOptions{TimeoutMs: 3000, AllowFailure: true})
	time.Sleep(30 * time.Millisecond)

	port, err := freeLocalPort()
	if err != nil {
		return nil, fmt.Errorf("pick Android accessibility driver port: %w", err)
	}
	client := &androidDriverClient{serial: serial, adbBin: adbBin, port: port}

	startCmd := fmt.Sprintf(
		"trap '' HUP; CLASSPATH=%s app_process / MoteDriver %d > %s 2>&1 < /dev/null & echo $!",
		androidDriverRemoteDex, port, androidDriverRemoteLog,
	)
	started, err := d.runner.Run(adbBin, []string{
		"-s", serial, "shell", startCmd,
	}, CommandOptions{TimeoutMs: 15000})
	if err != nil {
		return nil, fmt.Errorf("start Android accessibility driver: %w", err)
	}
	client.pid = parseAndroidDriverPID(started.StdoutText)
	if _, err := d.runner.Run(adbBin, []string{
		"-s", serial, "forward", fmt.Sprintf("tcp:%d", port), fmt.Sprintf("tcp:%d", port),
	}, CommandOptions{TimeoutMs: 10000}); err != nil {
		d.stopClientLocked(serial, client)
		return nil, fmt.Errorf("forward Android accessibility driver port: %w", err)
	}
	if err := waitForAndroidDriverHealth(client); err != nil {
		d.stopClientLocked(serial, client)
		return nil, err
	}
	return client, nil
}

var sharedAndroidDriverTransport = &http.Transport{
	Proxy:               nil,
	MaxIdleConnsPerHost: 4,
	IdleConnTimeout:     30 * time.Second,
}

func androidDriverHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:   timeout,
		Transport: sharedAndroidDriverTransport,
	}
}

func waitForAndroidDriverHealth(client *androidDriverClient) error {
	deadline := time.Now().Add(androidDriverHealthTimeout)
	httpClient := androidDriverHTTPClient(600 * time.Millisecond)
	url := fmt.Sprintf("http://127.0.0.1:%d/health", client.port)
	var lastErr error
	for {
		resp, err := httpClient.Get(url)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			lastErr = fmt.Errorf("health returned HTTP %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			if lastErr != nil {
				return fmt.Errorf("Android accessibility driver did not become healthy: %v", lastErr)
			}
			return fmt.Errorf("Android accessibility driver did not become healthy.")
		}
		time.Sleep(androidDriverPollInterval)
	}
}

func (d *AndroidUiAutomationDriver) fetch(client *androidDriverClient, path string) (string, error) {
	httpClient := androidDriverHTTPClient(androidDriverDumpTimeout)
	url := fmt.Sprintf("http://127.0.0.1:%d%s", client.port, path)
	resp, err := httpClient.Get(url)
	if err != nil {
		return "", fmt.Errorf("Android accessibility driver request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Android accessibility driver returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", fmt.Errorf("Android accessibility driver read failed: %w", err)
	}
	return string(body), nil
}

func (d *AndroidUiAutomationDriver) postDriverJSON(client *androidDriverClient, path string, payload any) error {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode Android driver %s request: %w", path, err)
	}
	requestURL := fmt.Sprintf("http://127.0.0.1:%d%s", client.port, path)
	req, err := http.NewRequest(http.MethodPost, requestURL, bytes.NewReader(encoded))
	if err != nil {
		return fmt.Errorf("create Android driver %s request: %w", path, err)
	}
	req.Header.Set("Content-Type", "application/json")
	httpClient := androidDriverHTTPClient(androidDriverInputTimeout)
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("Android automation driver %s request failed: %w", path, err)
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if readErr != nil {
		return fmt.Errorf("Android automation driver %s read failed: %w", path, readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Android automation driver %s returned HTTP %d: %s", path, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	trimmedBody := bytes.TrimSpace(body)
	if len(trimmedBody) > 0 {
		var parsed struct {
			OK    *bool  `json:"ok"`
			Error string `json:"error"`
		}
		if unmarshalErr := json.Unmarshal(trimmedBody, &parsed); unmarshalErr != nil {
			return fmt.Errorf("Android automation driver %s returned invalid JSON: %w", path, unmarshalErr)
		}
		if parsed.OK != nil && !*parsed.OK {
			return fmt.Errorf("Android automation driver %s failed: %s", path, parsed.Error)
		}
		if parsed.OK == nil && strings.TrimSpace(parsed.Error) != "" {
			return fmt.Errorf("Android automation driver %s failed: %s", path, parsed.Error)
		}
	}
	return nil
}

func (d *AndroidUiAutomationDriver) fetchDriverBytes(client *androidDriverClient, path string) ([]byte, error) {
	requestURL := fmt.Sprintf("http://127.0.0.1:%d%s", client.port, path)
	httpClient := androidDriverHTTPClient(androidDriverScreenshotTimeout)
	resp, err := httpClient.Get(requestURL)
	if err != nil {
		return nil, fmt.Errorf("Android automation driver %s request failed: %w", path, err)
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if readErr != nil {
		return nil, fmt.Errorf("Android automation driver %s read failed: %w", path, readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Android automation driver %s returned HTTP %d: %s", path, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if len(body) == 0 {
		return nil, fmt.Errorf("Android automation driver %s returned an empty response.", path)
	}
	return body, nil
}
func resolveAdbBinary(runner CommandRunner, config *Config) string {
	if runner != nil {
		if found := runner.Which("adb"); found != "" {
			return found
		}
	}
	if config != nil {
		for _, sdkPath := range config.AndroidSdkPaths {
			candidate := filepath.Join(sdkPath, "platform-tools", "adb")
			if runner != nil {
				if found := runner.Which(candidate); found != "" {
					return found
				}
			}
		}
	}
	if runner == nil {
		runner = NewExecCommandRunner()
	}
	if found := runner.Which("adb"); found != "" {
		return found
	}
	return ""
}

func freeLocalPort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer listener.Close()
	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok || addr.Port <= 0 {
		return 0, fmt.Errorf("failed to allocate a local port.")
	}
	return addr.Port, nil
}

func androidDriverDexPath() (string, error) {
	hashSum := sha256.Sum256(androidDriverDex)
	name := "mote-android-driver-" + hex.EncodeToString(hashSum[:8]) + ".dex"
	cacheDir := nativeHelperCacheDirOverride
	if cacheDir == "" {
		if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
			cacheDir = filepath.Join(home, ".cache", "mote", "native")
		} else {
			cacheDir = os.TempDir()
		}
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		cacheDir = os.TempDir()
		if mkErr := os.MkdirAll(cacheDir, 0o755); mkErr != nil {
			return "", mkErr
		}
	}
	path := filepath.Join(cacheDir, name)
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	tmp := fmt.Sprintf("%s.%d.%s", path, os.Getpid(), randomHex(3))
	if err := os.WriteFile(tmp, androidDriverDex, 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		if _, statErr := os.Stat(path); statErr != nil {
			return "", err
		}
	}
	return path, nil
}

// ---------------------------------------------------------------------------
// Android driver JSON -> AxElement mapping

type androidDriverNode struct {
	Text        string `json:"text"`
	ContentDesc string `json:"contentDesc"`
	ResourceID  string `json:"resourceId"`
	ClassName   string `json:"className"`
	Bounds      string `json:"bounds"`
	Clickable   bool   `json:"clickable"`
	Enabled     *bool  `json:"enabled"`
	Focused     bool   `json:"focused"`
	Scrollable  bool   `json:"scrollable"`
	Checkable   bool   `json:"checkable"`
	Checked     bool   `json:"checked"`
	ShowingHint bool   `json:"showingHint"`
}

var androidEditableRoleRegex = regexp.MustCompile(`(?i)EditText|AutoCompleteTextView|SearchView`)

// ParseAndroidDriverJSON parses the JSON array returned by MoteDriver /dump
// into Mote's AxElement snapshot representation.
func ParseAndroidDriverJSON(raw string) ([]AxElement, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("empty Android driver dump")
	}
	if !strings.HasPrefix(trimmed, "[") {
		return nil, fmt.Errorf("Android driver dump was not a JSON array")
	}
	var nodes []androidDriverNode
	if err := json.Unmarshal([]byte(trimmed), &nodes); err != nil {
		return nil, fmt.Errorf("invalid Android driver JSON: %w", err)
	}
	return AndroidDriverNodesToAxElements(nodes), nil
}

func AndroidDriverNodesToAxElements(nodes []androidDriverNode) []AxElement {
	elements := make([]AxElement, 0, len(nodes))
	for _, node := range nodes {
		role := androidRoleFromClass(node.ClassName)
		contentDesc := strings.TrimSpace(node.ContentDesc)
		text := node.Text
		resourceID := strings.TrimSpace(node.ResourceID)
		isEditable := androidEditableRoleRegex.MatchString(role)
		label := contentDesc
		if label == "" {
			label = text
		}
		value := ""
		if isEditable {
			if !node.ShowingHint {
				value = text
			}
		} else if contentDesc != "" && text != "" && text != contentDesc {
			value = text
		}
		enabled := true
		if node.Enabled != nil {
			enabled = *node.Enabled
		}
		elements = append(elements, AxElement{
			Ref:        fmt.Sprintf("@e%d", len(elements)+1),
			Role:       role,
			Label:      label,
			Value:      value,
			Frame:      parseAndroidBounds(node.Bounds),
			Enabled:    enabled,
			Identifier: resourceID,
			Selected:   node.Checkable && node.Checked,
			Clickable:  node.Clickable,
			Focused:    node.Focused,
			Scrollable: node.Scrollable,
			Checkable:  node.Checkable,
		})
	}
	return elements
}

var _ AndroidAutomationDriver = (*AndroidUiAutomationDriver)(nil)
