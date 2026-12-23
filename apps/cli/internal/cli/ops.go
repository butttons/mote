package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/butttons/mote/apps/cli/internal/client"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func isExecutableFile(candidate string) bool {
	info, err := os.Stat(candidate)
	if err != nil || info.IsDir() {
		return false
	}
	return info.Mode()&0o111 != 0
}

func findExecutable(command string, getenv func(string) string) string {
	if command == "" {
		return ""
	}
	if strings.ContainsRune(command, os.PathSeparator) || strings.Contains(command, "/") {
		abs, err := filepath.Abs(command)
		if err == nil && isExecutableFile(abs) {
			return abs
		}
		return ""
	}
	pathValue := strings.TrimSpace(getenv("PATH"))
	if pathValue == "" {
		pathValue = os.Getenv("PATH")
	}
	for _, dir := range filepath.SplitList(pathValue) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, command)
		if isExecutableFile(candidate) {
			return candidate
		}
	}
	return ""
}

func findAndroidExecutable(command string, getenv func(string) string) string {
	if direct := findExecutable(command, getenv); direct != "" {
		return direct
	}
	home := client.HomeDir(getenv)
	subdir := "platform-tools"
	if command == "emulator" {
		subdir = "emulator"
	}
	roots := []string{
		strings.TrimSpace(getenv("ANDROID_HOME")),
		strings.TrimSpace(getenv("ANDROID_SDK_ROOT")),
		filepath.Join(home, "Library", "Android", "sdk"),
		filepath.Join(home, "Android", "Sdk"),
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		candidate := filepath.Join(root, subdir, command)
		if isExecutableFile(candidate) {
			return candidate
		}
	}
	return ""
}

type commandResult struct {
	stdout   string
	stderr   string
	exitCode int
	timedOut bool
	notFound bool
	err      error
}

func runExternal(getenv func(string) string, timeout time.Duration, file string, args ...string) commandResult {
	return runExternalInDir(getenv, timeout, "", file, args...)
}

func runExternalInDir(getenv func(string) string, timeout time.Duration, dir, file string, args ...string) commandResult {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, file, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = mergedEnv(getenv, nil)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	result := commandResult{
		stdout: stdout.String(),
		stderr: stderr.String(),
		err:    err,
	}
	if ctx.Err() == context.DeadlineExceeded {
		result.timedOut = true
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			result.exitCode = exitErr.ExitCode()
		} else {
			result.exitCode = -1
			if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
				result.notFound = true
			}
		}
	}
	return result
}

func mergedEnv(getenv func(string) string, overrides map[string]string) []string {
	values := map[string]string{}
	order := []string{}
	set := func(key, value string) {
		if _, exists := values[key]; !exists {
			order = append(order, key)
		}
		values[key] = value
	}
	for _, entry := range os.Environ() {
		if idx := strings.IndexByte(entry, '='); idx > 0 {
			set(entry[:idx], entry[idx+1:])
		}
	}
	for _, key := range []string{"HOME", "PATH", "MOTE_CONFIG_DIR", "MOTE_URL", "MOTE_HOSTS", "MOTE_AUTH_TOKEN", "MOTE_VIEW_URL"} {
		if value := getenv(key); value != "" {
			set(key, value)
		}
	}
	for key, value := range overrides {
		set(key, value)
	}
	env := make([]string, 0, len(order))
	seen := map[string]bool{}
	for _, key := range order {
		if seen[key] {
			continue
		}
		seen[key] = true
		env = append(env, key+"="+values[key])
	}
	for key, value := range overrides {
		if !seen[key] {
			env = append(env, key+"="+value)
		}
	}
	return env
}

func firstLine(text string) string {
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func shorten(value string, max int) string {
	if max <= 0 || len(value) <= max {
		return value
	}
	if max == 1 {
		return "…"
	}
	return value[:max-1] + "…"
}

func describeCommandFailure(result commandResult, fallback string) string {
	if result.timedOut {
		return "timed out"
	}
	if result.notFound {
		return "not found"
	}
	detail := firstLine(result.stderr)
	if detail == "" {
		detail = firstLine(result.stdout)
	}
	if detail != "" {
		return shorten(detail, 140)
	}
	if result.exitCode > 0 {
		return fallback + " (exit " + itoa(result.exitCode) + ")"
	}
	if result.err != nil {
		return shorten(result.err.Error(), 140)
	}
	return fallback
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	var digits [20]byte
	pos := len(digits)
	for value > 0 {
		pos--
		digits[pos] = byte('0' + value%10)
		value /= 10
	}
	if negative {
		pos--
		digits[pos] = '-'
	}
	return string(digits[pos:])
}

func readStoredConfig(configDir string) storedMoteConfig {
	data, err := os.ReadFile(configFilePath(configDir))
	if err != nil {
		return storedMoteConfig{}
	}
	var raw struct {
		Port      *float64 `json:"port"`
		PublicURL string   `json:"publicUrl"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return storedMoteConfig{}
	}
	config := storedMoteConfig{}
	if raw.Port != nil && *raw.Port > 0 {
		config.Port = int(*raw.Port)
	}
	if trimmed := strings.TrimSpace(raw.PublicURL); trimmed != "" {
		config.PublicURL = strings.TrimRight(trimmed, "/")
	}
	return config
}
