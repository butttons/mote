// Package telemetry implements Mote's privacy-first, opt-out usage and crash
// telemetry client. It sends only the anonymous schema accepted by
// apps/telemetry and silently drops all network/config errors.
package telemetry

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	// DefaultEndpoint is the public Mote telemetry collector.
	DefaultEndpoint = "https://t.mote.now/v1/events"

	noticeText     = "Mote collects anonymous usage & crash telemetry. Opt out: DO_NOT_TRACK=1 or 'mote telemetry off'."
	requestTimeout = 250 * time.Millisecond
	maxStackChars  = 2048
)

var (
	configMu sync.Mutex

	// Matches absolute paths (Unix, Windows drive, or home-relative "~/")
	// embedded in a stack trace. Group 1 is the leading boundary character,
	// group 2 is the path token.
	stackPathPattern = regexp.MustCompile(`(^|[\s(=,])((?:[A-Za-z]:[\\/]|/|~/)[^\s()]+)`)
)

type configDoc map[string]any

type eventPayload struct {
	InstallID  string `json:"install_id"`
	Event      string `json:"event"`
	Cmd        string `json:"cmd,omitempty"`
	Platform   string `json:"platform,omitempty"`
	OS         string `json:"os"`
	Arch       string `json:"arch"`
	Version    string `json:"version"`
	OK         *bool  `json:"ok,omitempty"`
	CI         *bool  `json:"ci,omitempty"`
	DurationMS *int64 `json:"duration_ms,omitempty"`
	ErrorKind  string `json:"error_kind,omitempty"`
	Stack      string `json:"stack,omitempty"`
}

// TrackCommand records a CLI command invocation. It is fire-and-forget: it
// never returns an error and never blocks waiting for the network.
func TrackCommand(cmd, platform, version string, ok bool, durationMs int64) {
	getenv := os.Getenv
	installID, enabled := prepareTracking(getenv)
	if !enabled {
		return
	}
	ci := isCI(getenv)
	endpoint := endpointURL(getenv)
	okVal, durVal, ciVal := ok, durationMs, ci
	payload := eventPayload{
		InstallID:  installID,
		Event:      "cmd",
		Cmd:        strings.TrimSpace(cmd),
		Platform:   strings.TrimSpace(platform),
		OS:         runtime.GOOS,
		Arch:       runtime.GOARCH,
		Version:    version,
		OK:         &okVal,
		CI:         &ciVal,
		DurationMS: &durVal,
	}
	go func() {
		defer func() { _ = recover() }()
		sendEvent(endpoint, payload)
	}()
}

// TrackCrash records a top-level CLI panic. The panic value itself is never
// sent; only its kind and a scrubbed, truncated stack trace are included.
func TrackCrash(cmd, version string, panicVal any, stack []byte) {
	getenv := os.Getenv
	installID, enabled := prepareTracking(getenv)
	if !enabled {
		return
	}
	ci := isCI(getenv)
	ciVal := ci
	payload := eventPayload{
		InstallID: installID,
		Event:     "crash",
		Cmd:       strings.TrimSpace(cmd),
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
		Version:   version,
		CI:        &ciVal,
		ErrorKind: panicKind(panicVal),
		Stack:     scrubStack(string(stack), homeDirFor(getenv)),
	}
	sendEvent(endpointURL(getenv), payload)
}

// Status reports the effective telemetry state for the supplied environment
// lookup and the reason when disabled.
func Status(getenv func(string) string) (enabled bool, reason string) {
	if getenv == nil {
		getenv = os.Getenv
	}
	configMu.Lock()
	defer configMu.Unlock()
	if reason := disabledByEnv(getenv); reason != "" {
		return false, reason
	}
	doc := readConfig(configPathFor(getenv))
	if configTelemetryDisabled(doc) {
		return false, "config"
	}
	return true, ""
}

// SetEnabled persists the telemetry preference in ~/.mote/config.json.
func SetEnabled(getenv func(string) string, enabled bool) error {
	if getenv == nil {
		getenv = os.Getenv
	}
	configMu.Lock()
	defer configMu.Unlock()
	path := configPathFor(getenv)
	doc := readConfig(path)
	doc["telemetry"] = enabled
	return writeConfig(path, doc)
}

func prepareTracking(getenv func(string) string) (installID string, ok bool) {
	if disabledByEnv(getenv) != "" {
		return "", false
	}

	configMu.Lock()
	defer configMu.Unlock()

	path := configPathFor(getenv)
	doc := readConfig(path)
	if configTelemetryDisabled(doc) {
		return "", false
	}

	dirty := false
	installID, _ = doc["installId"].(string)
	installID = strings.TrimSpace(installID)
	if installID == "" {
		id, err := newUUIDv4()
		if err != nil {
			return "", false
		}
		installID = id
		doc["installId"] = installID
		dirty = true
	}

	shown, _ := doc["telemetryNoticeShown"].(bool)
	if !shown {
		fmt.Fprintln(os.Stderr, noticeText)
		doc["telemetryNoticeShown"] = true
		dirty = true
	}

	if dirty {
		// Best-effort persistence; telemetry problems must never fail the CLI.
		_ = writeConfig(path, doc)
	}
	return installID, true
}

func disabledByEnv(getenv func(string) string) string {
	// Per consoledonottrack.com, DO_NOT_TRACK disables telemetry when set to
	// anything other than "" or "0".
	if v := getenv("DO_NOT_TRACK"); v != "" && v != "0" {
		return "DO_NOT_TRACK"
	}
	if v := strings.TrimSpace(getenv("MOTE_NO_TELEMETRY")); v == "1" || strings.EqualFold(v, "true") {
		return "MOTE_NO_TELEMETRY"
	}
	return ""
}

func isCI(getenv func(string) string) bool {
	for _, key := range []string{"CI", "GITHUB_ACTIONS", "BUILDKITE", "GITLAB_CI"} {
		if strings.TrimSpace(getenv(key)) != "" {
			return true
		}
	}
	return false
}

func endpointURL(getenv func(string) string) string {
	if endpoint := strings.TrimSpace(getenv("MOTE_TELEMETRY_URL")); endpoint != "" {
		return endpoint
	}
	return DefaultEndpoint
}

func homeDirFor(getenv func(string) string) string {
	if getenv != nil {
		if home := strings.TrimSpace(getenv("HOME")); home != "" {
			return home
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return ""
}

func configPathFor(getenv func(string) string) string {
	home := homeDirFor(getenv)
	if home == "" {
		home = "."
	}
	return filepath.Join(home, ".mote", "config.json")
}

func readConfig(path string) configDoc {
	data, err := os.ReadFile(path)
	if err != nil {
		return configDoc{}
	}
	var doc configDoc
	if err := json.Unmarshal(data, &doc); err != nil || doc == nil {
		return configDoc{}
	}
	return doc
}

func configTelemetryDisabled(doc configDoc) bool {
	value, ok := doc["telemetry"]
	if !ok {
		return false
	}
	enabled, ok := value.(bool)
	return ok && !enabled
}

func writeConfig(path string, doc configDoc) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	_ = os.Chmod(path, 0o600)
	return nil
}

func newUUIDv4() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	hexed := hex.EncodeToString(raw[:])
	return hexed[0:8] + "-" + hexed[8:12] + "-" + hexed[12:16] + "-" + hexed[16:20] + "-" + hexed[20:32], nil
}

func sendEvent(endpoint string, payload eventPayload) {
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if payload.Version != "" {
		req.Header.Set("User-Agent", "mote-cli/"+payload.Version)
	}
	client := &http.Client{Timeout: requestTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
}

func panicKind(panicVal any) string {
	if panicVal == nil {
		return "nil"
	}
	if _, ok := panicVal.(error); ok {
		return "error"
	}
	typeOf := reflect.TypeOf(panicVal)
	if typeOf == nil {
		return "unknown"
	}
	return typeOf.Kind().String()
}

func scrubStack(raw, home string) string {
	if raw == "" {
		return ""
	}
	stack := strings.ReplaceAll(raw, "\r\n", "\n")
	if home != "" {
		trimmed := strings.TrimRight(home, "/\\")
		if trimmed != "" && trimmed != "/" && trimmed != "." {
			stack = strings.ReplaceAll(stack, home, "~")
			slashed := filepath.ToSlash(trimmed)
			stack = strings.ReplaceAll(stack, trimmed, "~")
			if slashed != trimmed {
				stack = strings.ReplaceAll(stack, slashed, "~")
			}
		}
	}
	stack = shortenStackPaths(stack)
	return truncateUTF8(stack, maxStackChars)
}

func shortenStackPaths(stack string) string {
	matches := stackPathPattern.FindAllStringSubmatchIndex(stack, -1)
	if len(matches) == 0 {
		return stack
	}
	var b strings.Builder
	last := 0
	for _, match := range matches {
		tokenStart, tokenEnd := match[4], match[5]
		b.WriteString(stack[last:tokenStart])
		b.WriteString(shortenPathToken(stack[tokenStart:tokenEnd]))
		last = tokenEnd
	}
	b.WriteString(stack[last:])
	return b.String()
}

func shortenPathToken(token string) string {
	normalized := strings.ReplaceAll(token, "\\", "/")
	if idx := strings.Index(normalized, "apps/cli/"); idx >= 0 {
		return normalized[idx:]
	}
	if idx := strings.LastIndex(normalized, "/"); idx >= 0 && idx+1 < len(normalized) {
		return normalized[idx+1:]
	}
	return normalized
}

func truncateUTF8(value string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(value) <= maxBytes {
		return value
	}
	value = value[:maxBytes]
	for len(value) > 0 && !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}
