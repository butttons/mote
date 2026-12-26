package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/butttons/mote/apps/cli/internal/daemon"
	"github.com/butttons/mote/apps/cli/internal/daemon/simslim"
	"github.com/butttons/mote/apps/cli/internal/telemetry"
)

var (
	iosRuntimeVersionPattern = regexp.MustCompile(`^iOS\s+([\d.]+)\s*\(`)
	iosDeviceSectionPattern  = regexp.MustCompile(`^--\s*iOS\s+([\d.]+)\s*--$`)
	toolVersionPattern       = regexp.MustCompile(`\bv?(\d+\.\d+(?:\.\d+)?(?:[-+][0-9A-Za-z.-]+)?)`)
)

var (
	screenRecordingProbe = probeScreenRecordingPermission
	accessibilityProbe   = probeAccessibilityPermission
	openSettingsPane     = openSystemSettingsPane
	doctorGOOS           = runtime.GOOS
)

func doctorInstallHint(goos, tool string) string {
	switch tool {
	case "cloudflared":
		if goos == "darwin" {
			return "Optional for remote access: brew install cloudflared"
		}
		return "Optional for remote access: install cloudflared (https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/)"
	case "ngrok":
		if goos == "darwin" {
			return "Optional for remote access: brew install ngrok"
		}
		return "Optional for remote access: install ngrok (https://ngrok.com/download)"
	case "tailscale":
		if goos == "darwin" {
			return "Optional for remote access: brew install tailscale"
		}
		return "Optional for remote access: install tailscale (https://tailscale.com/download/linux)"
	case "adb":
		if goos == "darwin" {
			return "Install Android platform tools and set ANDROID_HOME (brew install --cask android-platform-tools)"
		}
		return "Install Android platform tools (e.g. sudo apt install android-tools-adb) or configure a remote Mac host with `mote host add`"
	case "ffmpeg":
		if goos == "darwin" {
			return "brew install ffmpeg"
		}
		return "Install ffmpeg (e.g. sudo apt install ffmpeg)"
	default:
		return ""
	}
}

func isLocalHostURL(rawURL string) bool {
	u := strings.ToLower(strings.TrimSpace(rawURL))
	return strings.HasPrefix(u, "http://127.0.0.1") ||
		strings.HasPrefix(u, "https://127.0.0.1") ||
		strings.HasPrefix(u, "http://localhost") ||
		strings.HasPrefix(u, "https://localhost") ||
		strings.HasPrefix(u, "http://[::1]") ||
		strings.HasPrefix(u, "https://[::1]")
}

func firstRemoteHost(getenv func(string) string) (client.Host, bool) {
	for _, h := range client.LoadHosts(getenv) {
		if strings.TrimSpace(h.URL) != "" && !isLocalHostURL(h.URL) {
			return h, true
		}
	}
	return client.Host{}, false
}

func isRemoteClientDoctorMode(args ParsedArgs, getenv func(string) string, configDir string) bool {
	if args.truthyFlag("client") {
		return true
	}
	if _, err := os.Stat(configFilePath(configDir)); err == nil {
		return false
	}
	_, hasRemote := firstRemoteHost(getenv)
	return hasRemote
}

type doctorCheck struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Required bool   `json:"required"`
	OK       bool   `json:"ok"`
	Detail   string `json:"detail"`
	Path     string `json:"path,omitempty"`
	Version  string `json:"version,omitempty"`
	Hint     string `json:"hint,omitempty"`
}

type doctorSummary struct {
	Passed int `json:"passed"`
	Failed int `json:"failed"`
	Total  int `json:"total"`
}

type doctorReport struct {
	OK           bool          `json:"ok"`
	Checks       []doctorCheck `json:"checks"`
	Missing      []string      `json:"missing"`
	InstallHints []string      `json:"installHints"`
	Summary      doctorSummary `json:"summary"`
}

type iosSimulatorAvailability struct {
	OK      bool
	Detail  string
	Version string
}

func parseIosSimulatorAvailability(output string) iosSimulatorAvailability {
	seen := map[string]bool{}
	versions := []string{}
	normalized := strings.ReplaceAll(output, "\r\n", "\n")
	for _, rawLine := range strings.Split(normalized, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.Contains(strings.ToLower(line), "(unavailable)") {
			continue
		}
		var version string
		if match := iosRuntimeVersionPattern.FindStringSubmatch(line); match != nil {
			version = match[1]
		} else if match := iosDeviceSectionPattern.FindStringSubmatch(line); match != nil {
			version = match[1]
		}
		if version != "" && !seen[version] {
			seen[version] = true
			versions = append(versions, version)
		}
	}
	if len(versions) == 0 {
		return iosSimulatorAvailability{OK: false, Detail: "no iOS simulator runtime found"}
	}
	detail := ""
	if len(versions) == 1 {
		detail = fmt.Sprintf("iOS %s runtime available", versions[0])
	} else {
		detail = fmt.Sprintf("iOS %s runtimes available", strings.Join(versions, ", "))
	}
	return iosSimulatorAvailability{OK: true, Detail: detail, Version: strings.Join(versions, ", ")}
}

func extractVersion(line string) string {
	match := toolVersionPattern.FindStringSubmatch(line)
	if match == nil {
		return ""
	}
	return match[0]
}

func checkXcrunSimctl(getenv func(string) string, remoteClient bool) doctorCheck {
	base := doctorCheck{
		ID:       "xcrun-simctl",
		Name:     "xcrun simctl",
		Required: !remoteClient,
		Hint:     "Install Xcode, then add an iOS Simulator runtime in Xcode › Settings › Components",
	}
	if doctorGOOS != "darwin" {
		base.Required = false
		base.OK = true
		base.Detail = "skipped (macOS only)"
		return base
	}
	if remoteClient {
		base.Required = false
		base.OK = true
		base.Detail = "skipped (remote client)"
		return base
	}
	xcrun := findExecutable("xcrun", getenv)
	if xcrun == "" {
		base.Detail = "not installed"
		return base
	}
	base.Path = xcrun
	result := runExternal(getenv, 8*time.Second, xcrun, "simctl", "list")
	if result.err != nil || result.exitCode != 0 {
		base.Detail = describeCommandFailure(result, "xcrun simctl list failed")
		return base
	}
	availability := parseIosSimulatorAvailability(result.stdout)
	if !availability.OK {
		base.Detail = availability.Detail
		return base
	}
	base.OK = true
	base.Detail = availability.Detail
	base.Version = availability.Version
	return base
}

func checkTool(getenv func(string) string, id, name, binary string, args []string, hint string) doctorCheck {
	base := doctorCheck{
		ID:       id,
		Name:     name,
		Required: true,
		Hint:     hint,
	}
	if binary == "" {
		base.Detail = "not installed"
		return base
	}
	base.Path = binary
	result := runExternal(getenv, 4*time.Second, binary, args...)
	if result.err != nil || result.exitCode != 0 {
		base.Detail = describeCommandFailure(result, fmt.Sprintf("%s %s failed", name, strings.Join(args, " ")))
		return base
	}
	line := firstLine(result.stdout)
	if line == "" {
		line = firstLine(result.stderr)
	}
	base.OK = true
	if line != "" {
		base.Detail = shorten(line, 140)
		base.Version = extractVersion(line)
	} else {
		base.Detail = name + " available"
	}
	return base
}

func checkMacTool(getenv func(string) string, id, name, binary string, args []string, hint string, remoteClient bool) doctorCheck {
	if doctorGOOS != "darwin" {
		return doctorCheck{ID: id, Name: name, Required: false, OK: true, Detail: "skipped (macOS only)"}
	}
	if remoteClient {
		return doctorCheck{ID: id, Name: name, Required: false, OK: true, Detail: "skipped (remote client)"}
	}
	return checkTool(getenv, id, name, binary, args, hint)
}

const (
	screenRecordingPaneURL = "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture"
	accessibilityPaneURL   = "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"
)

const permissionProbeSource = `#import <Foundation/Foundation.h>
#import <ApplicationServices/ApplicationServices.h>
#import <CoreGraphics/CoreGraphics.h>
#include <string.h>

int main(int argc, char **argv) {
    if (argc > 1 && strcmp(argv[1], "accessibility") == 0) {
        return (AXIsProcessTrusted() || CGPreflightPostEventAccess()) ? 0 : 3;
    }
    return CGPreflightScreenCaptureAccess() ? 0 : 3;
}
`

func ensurePermissionProbe(getenv func(string) string) (string, string) {
	cacheDir := filepath.Join(client.HomeDir(getenv), ".cache", "mote", "doctor")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", "unavailable (could not create permission probe cache dir)"
	}
	binPath := filepath.Join(cacheDir, "permission-probe-v1")
	if isExecutableFile(binPath) {
		return binPath, ""
	}
	clangBin := findExecutable("clang", getenv)
	if clangBin == "" {
		return "", "unavailable (clang not found for permission probe)"
	}
	sourcePath := filepath.Join(cacheDir, "permission-probe-v1.m")
	if err := os.WriteFile(sourcePath, []byte(permissionProbeSource), 0o600); err != nil {
		return "", "unavailable (could not write permission probe source)"
	}
	tmpPath := fmt.Sprintf("%s.%d.tmp", binPath, os.Getpid())
	result := runExternal(getenv, 20*time.Second, clangBin,
		"-O0", "-fobjc-arc",
		"-framework", "ApplicationServices",
		"-framework", "CoreGraphics",
		sourcePath, "-o", tmpPath)
	if result.err != nil || result.exitCode != 0 || !isExecutableFile(tmpPath) {
		_ = os.Remove(tmpPath)
		return "", "unavailable (" + describeCommandFailure(result, "permission probe compile failed") + ")"
	}
	if err := os.Rename(tmpPath, binPath); err != nil {
		_ = os.Remove(tmpPath)
		if !isExecutableFile(binPath) {
			return "", "unavailable (" + shorten(err.Error(), 80) + ")"
		}
	}
	return binPath, ""
}

func runPermissionProbe(getenv func(string) string, mode string) (bool, string, string) {
	probe, detail := ensurePermissionProbe(getenv)
	if probe == "" {
		return false, detail, ""
	}
	result := runExternal(getenv, 5*time.Second, probe, mode)
	if result.timedOut {
		return false, "permission probe timed out", probe
	}
	if result.err != nil || result.exitCode != 0 {
		if result.exitCode == 3 {
			return false, "not granted", probe
		}
		return false, "check failed (" + describeCommandFailure(result, "permission probe failed") + ")", probe
	}
	return true, "granted", probe
}

func probeScreenRecordingPermission(getenv func(string) string) (bool, string, string) {
	if doctorGOOS != "darwin" {
		return true, "skipped (macOS only)", ""
	}
	if helper := findExecutable("ios-window-capture", getenv); helper != "" {
		result := runExternal(getenv, 5*time.Second, helper, "--list")
		if result.timedOut {
			return false, "ios-window-capture --list timed out", helper
		}
		if result.err == nil && result.exitCode == 0 {
			return true, "granted (ios-window-capture --list)", helper
		}
		output := strings.ToLower(result.stderr + "\n" + result.stdout)
		if result.exitCode == 3 || strings.Contains(output, "permission") || strings.Contains(output, "cgpreflightscreencaptureaccess") {
			return false, "not granted (ios-window-capture --list exit " + itoa(result.exitCode) + ")", helper
		}
		return false, "check failed (" + describeCommandFailure(result, "ios-window-capture --list failed") + ")", helper
	}
	ok, detail, path := runPermissionProbe(getenv, "screen")
	return ok, detail, path
}

func probeAccessibilityPermission(getenv func(string) string) (bool, string, string) {
	if doctorGOOS != "darwin" {
		return true, "skipped (macOS only)", ""
	}
	return runPermissionProbe(getenv, "accessibility")
}

func checkScreenRecordingPermission(getenv func(string) string) doctorCheck {
	ok, detail, path := screenRecordingProbe(getenv)
	return doctorCheck{
		ID:       "screen-recording",
		Name:     "Screen Recording",
		Required: false,
		OK:       ok,
		Detail:   detail,
		Path:     path,
		Hint:     "Optional: grant Screen Recording to your terminal in System Settings › Privacy & Security › Screen Recording (needed for screenshot --window)",
	}
}

func checkAccessibilityPermission(getenv func(string) string) doctorCheck {
	ok, detail, path := accessibilityProbe(getenv)
	return doctorCheck{
		ID:       "accessibility",
		Name:     "Accessibility",
		Required: false,
		OK:       ok,
		Detail:   detail,
		Path:     path,
		Hint:     "Optional: grant Accessibility to your terminal in System Settings › Privacy & Security › Accessibility (needed for --long-press)",
	}
}

func openSystemSettingsPane(getenv func(string) string, paneURL string) error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	openBin := findExecutable("open", getenv)
	if openBin == "" && isExecutableFile("/usr/bin/open") {
		openBin = "/usr/bin/open"
	}
	if openBin == "" {
		return fmt.Errorf("open command not found")
	}
	result := runExternal(getenv, 5*time.Second, openBin, paneURL)
	if result.timedOut {
		return fmt.Errorf("open timed out")
	}
	if result.err != nil || result.exitCode != 0 {
		return fmt.Errorf("%s", describeCommandFailure(result, "open failed"))
	}
	return nil
}

func applyDoctorFixes(report doctorReport, getenv func(string) string) doctorReport {
	for index := range report.Checks {
		check := &report.Checks[index]
		if check.OK {
			continue
		}
		paneURL := ""
		switch check.ID {
		case "screen-recording":
			paneURL = screenRecordingPaneURL
		case "accessibility":
			paneURL = accessibilityPaneURL
		default:
			continue
		}
		if runtime.GOOS != "darwin" {
			continue
		}
		if err := openSettingsPane(getenv, paneURL); err != nil {
			check.Detail = strings.TrimSpace(check.Detail + " · could not open System Settings: " + err.Error())
		} else {
			check.Detail = strings.TrimSpace(check.Detail + " · opened System Settings")
		}
	}
	return report
}

func checkAuthTokenFile(configDir string) (string, bool, string) {
	tokenPath := filepath.Join(configDir, "auth-token")
	info, err := os.Stat(tokenPath)
	if err != nil {
		return "", false, "not found"
	}
	data, err := os.ReadFile(tokenPath)
	if err != nil {
		return "", false, "unreadable"
	}
	if strings.TrimSpace(string(data)) == "" {
		return "", false, "empty"
	}
	return strings.TrimSpace(string(data)), true, fmt.Sprintf("chmod %03o", info.Mode().Perm())
}

func checkConfigFile(configDir string, remoteClient bool) doctorCheck {
	configPath := configFilePath(configDir)
	hint := "mote host init"
	if doctorGOOS != "darwin" {
		hint = "mote host add <url> --name <name> --token <token> (remote Mac host) or mote host init (local Android host)"
	}
	base := doctorCheck{
		ID:       "config",
		Name:     "config.json",
		Required: !remoteClient,
		Path:     configPath,
		Hint:     hint,
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			if remoteClient {
				base.OK = true
				base.Detail = "skipped (remote client)"
				return base
			}
			base.Detail = "not found"
		} else {
			base.Detail = fmt.Sprintf("unreadable (%s)", shorten(err.Error(), 140))
		}
		return base
	}
	var parsed any
	if err := json.Unmarshal(data, &parsed); err != nil {
		base.Detail = "invalid JSON"
		return base
	}
	record, ok := parsed.(map[string]any)
	if !ok {
		base.Detail = "invalid JSON (expected an object)"
		return base
	}
	parts := []string{}
	if port, ok := record["port"].(float64); ok && port > 0 {
		parts = append(parts, fmt.Sprintf("port %s", formatNumber(port)))
	}
	if publicURL, ok := record["publicUrl"].(string); ok && strings.TrimSpace(publicURL) != "" {
		parts = append(parts, "publicUrl "+strings.TrimSpace(publicURL))
	}
	base.OK = true
	if len(parts) > 0 {
		base.Detail = "present (" + strings.Join(parts, ", ") + ")"
	} else {
		base.Detail = "present"
	}
	return base
}

func checkHosts(getenv func(string) string) doctorCheck {
	hosts := client.LoadHosts(getenv)
	base := doctorCheck{
		ID:       "hosts",
		Name:     "hosts",
		Required: true,
		Hint:     "Set MOTE_HOSTS, configure ~/.config/mote/hosts.json with `mote host add`, or set MOTE_URL",
	}
	if len(hosts) == 0 {
		base.Detail = "none configured"
		return base
	}
	labels := make([]string, 0, len(hosts))
	for _, host := range hosts {
		name := strings.TrimSpace(host.Name)
		if name == "" {
			name = client.HostNameFromURL(host.URL)
		}
		label := name
		if host.URL != "" && host.URL != name {
			label = name + " (" + host.URL + ")"
		}
		labels = append(labels, label)
	}
	base.OK = true
	if len(labels) == 1 {
		base.Detail = shorten("1 configured: "+labels[0], 200)
	} else {
		base.Detail = shorten(fmt.Sprintf("%d configured: %s", len(labels), strings.Join(labels, ", ")), 200)
	}
	return base
}

func checkTelemetry(getenv func(string) string) doctorCheck {
	enabled, reason := telemetry.Status(getenv)
	detail := "enabled"
	if !enabled {
		detail = "disabled"
		if reason != "" {
			detail += " (" + reason + ")"
		}
	}
	return doctorCheck{
		ID:       "telemetry",
		Name:     "telemetry",
		Required: false,
		OK:       true,
		Detail:   detail,
	}
}

func checkDaemon(getenv func(string) string, configDir string, remoteClient bool) doctorCheck {
	baseURL := strings.TrimSpace(getenv("MOTE_URL"))
	token := client.EnvToken(getenv)
	if baseURL == "" && remoteClient {
		if remote, ok := firstRemoteHost(getenv); ok {
			baseURL = strings.TrimSpace(remote.URL)
			if token == "" {
				token = strings.TrimSpace(remote.Token)
			}
		}
	}
	if baseURL == "" {
		baseURL = client.DefaultHostURL
	}
	baseURL = strings.TrimRight(baseURL, "/")
	healthURL := baseURL + "/api/health"
	if token == "" {
		_, _, _ = checkAuthTokenFile(configDir)
		token = client.ReadLocalAuthToken(getenv)
	}
	hint := "mote host start"
	if remoteClient {
		hint = "Ensure the remote mote host is running and reachable, or update it with `mote host add`"
	} else if doctorGOOS != "darwin" {
		hint = "mote host add <url> --name <name> --token <token> (remote Mac host) or mote host start (local host)"
	}
	base := doctorCheck{
		ID:       "daemon",
		Name:     "daemon",
		Required: true,
		Path:     healthURL,
		Hint:     hint,
	}
	raw, err := client.RequestJSON("GET", healthURL, nil, 1500, token)
	if err != nil {
		base.Detail = fmt.Sprintf("unreachable (%s)", shorten(err.Error(), 140))
		return base
	}
	var health client.Health
	if err := json.Unmarshal(raw, &health); err != nil {
		base.Detail = "unreachable (health response was not JSON)"
		return base
	}
	status := health.Status
	if status == "" {
		status = "online"
	}
	parts := []string{status}
	if health.ActiveSessions != nil && health.MaxSessions != nil {
		parts = append(parts, fmt.Sprintf("%s/%s sessions", formatNumber(*health.ActiveSessions), formatNumber(*health.MaxSessions)))
	} else if health.ActiveSessions != nil {
		parts = append(parts, fmt.Sprintf("%s active", formatNumber(*health.ActiveSessions)))
	}
	if version := strings.TrimSpace(health.Version); version != "" {
		parts = append(parts, "v"+version)
	}
	base.OK = true
	base.Version = strings.TrimSpace(health.Version)
	base.Detail = strings.Join(parts, " · ") + " — " + healthURL
	return base
}

// probeRecordingStorage is swapped in tests to avoid real network calls.
var probeRecordingStorage = daemon.ProbeRecordingStorage

func checkRecordingStorage(getenv func(string) string, configDir string) doctorCheck {
	base := doctorCheck{ID: "storage", Name: "recording storage", Required: false, OK: true}
	cfg := daemon.LoadRecordingStorageConfig(getenv, configDir)
	if !cfg.IsConfigured() {
		base.Detail = "not configured (recordings stay local)"
		return base
	}
	base.Required = true
	target := cfg.Bucket
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := probeRecordingStorage(ctx, cfg); err != nil {
		base.OK = false
		base.Detail = fmt.Sprintf("test upload to %s failed: %s", target, shorten(err.Error(), 200))
		base.Hint = "Give the storage access key Object Read & Write on the bucket, then update recordingStorage in config.json"
		return base
	}
	base.Detail = "test upload to " + target + " ok"
	return base
}

// probeIosDyldCache and probeSharedCacheUnshared are swapped in tests.
var (
	probeIosDyldCache        = simslim.CheckAllRuntimesDyldCache
	probeSharedCacheUnshared = simslim.ProbeAnyBootedSharedCacheUnshared
)

func checkIosDyldCache(remoteClient bool) doctorCheck {
	base := doctorCheck{
		ID:       "ios-dyld-cache",
		Name:     "iOS dyld shared cache",
		Required: false,
		OK:       true,
	}
	if doctorGOOS != "darwin" {
		base.Detail = "skipped (macOS only)"
		return base
	}
	if remoteClient {
		base.Detail = "skipped (remote client)"
		return base
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	statuses, err := probeIosDyldCache(ctx)
	if err != nil {
		base.Detail = "unavailable (" + shorten(err.Error(), 120) + ")"
		return base
	}
	if len(statuses) == 0 {
		base.Detail = "no iOS runtimes installed"
		return base
	}
	var missingNames []string
	var fixCmds []string
	for _, st := range statuses {
		if st.Missing {
			missingNames = append(missingNames, st.Name)
			if st.UpdateCommand != "" {
				fixCmds = append(fixCmds, st.UpdateCommand)
			}
		}
	}
	if len(missingNames) > 0 {
		base.OK = false
		base.Detail = fmt.Sprintf("missing dyld shared cache for %s (adds ~8–9 GB RAM per booted simulator)", strings.Join(missingNames, ", "))
		base.Hint = strings.Join(fixCmds, " && ")
		return base
	}
	checked, unshared, dirtyBytes := probeSharedCacheUnshared(ctx)
	if checked && unshared {
		base.OK = false
		base.Detail = fmt.Sprintf("dyld shared cache present for %d runtime(s), but host is not sharing __DATA_CONST across simulator processes (sharingd dirty %.1f MB; known macOS 27.2.x issue)", len(statuses), float64(dirtyBytes)/(1024*1024))
		base.Hint = "Update macOS (e.g. macOS 27.3+) to restore cross-process dyld cache sharing"
		return base
	}
	base.Detail = fmt.Sprintf("present for %d iOS runtime(s)", len(statuses))
	return base
}

func collectDoctorReport(getenv func(string) string, remoteClient bool) doctorReport {
	configDir := client.ConfigDirFor(getenv)
	adbBin := findAndroidExecutable("adb", getenv)
	cloudflaredBin := findExecutable("cloudflared", getenv)
	ngrokBin := findExecutable("ngrok", getenv)
	tailscaleBin := findTailscaleExecutable(getenv)
	ffmpegBin := findExecutable("ffmpeg", getenv)
	swiftcBin := findExecutable("swiftc", getenv)
	clangBin := findExecutable("clang", getenv)

	cloudflaredCheck := checkTool(getenv, "cloudflared", "cloudflared", cloudflaredBin, []string{"--version"}, doctorInstallHint(doctorGOOS, "cloudflared"))
	cloudflaredCheck.Required = false
	ngrokCheck := checkTool(getenv, "ngrok", "ngrok", ngrokBin, []string{"version"}, doctorInstallHint(doctorGOOS, "ngrok"))
	ngrokCheck.Required = false
	tailscaleCheck := checkTool(getenv, "tailscale", "tailscale", tailscaleBin, []string{"version"}, doctorInstallHint(doctorGOOS, "tailscale"))
	tailscaleCheck.Required = false

	adbCheck := checkTool(getenv, "adb", "adb", adbBin, []string{"version"}, doctorInstallHint(doctorGOOS, "adb"))
	if adbCheck.OK {
		adbCheck.Detail = strings.TrimSpace(adbCheck.Detail + " — note: QEMU NAT blocks LAN/Tailscale; use `mote forward <sessionId> <ports...>` for zero-LAN reverse tunneling")
	} else if remoteClient {
		adbCheck.Required = false
		adbCheck.OK = true
		adbCheck.Detail = "skipped (remote client)"
	}

	ffmpegCheck := checkTool(getenv, "ffmpeg", "ffmpeg", ffmpegBin, []string{"-version"}, doctorInstallHint(doctorGOOS, "ffmpeg"))
	if !ffmpegCheck.OK && remoteClient {
		ffmpegCheck.Required = false
		ffmpegCheck.OK = true
		ffmpegCheck.Detail = "skipped (remote client)"
	}

	checks := []doctorCheck{
		checkXcrunSimctl(getenv, remoteClient),
		checkIosDyldCache(remoteClient),
		adbCheck,
		ffmpegCheck,
		checkMacTool(getenv, "swiftc", "swiftc", swiftcBin, []string{"--version"}, "xcode-select --install", remoteClient),
		checkMacTool(getenv, "clang", "clang", clangBin, []string{"--version"}, "xcode-select --install", remoteClient),
		cloudflaredCheck,
		ngrokCheck,
		tailscaleCheck,
		checkScreenRecordingPermission(getenv),
		checkAccessibilityPermission(getenv),
		checkConfigFile(configDir, remoteClient),
		checkHosts(getenv),
		checkDaemon(getenv, configDir, remoteClient),
		checkRecordingStorage(getenv, configDir),
		checkTelemetry(getenv),
	}

	missing := []string{}
	hintSet := map[string]bool{}
	installHints := []string{}
	passed := 0
	allOK := true
	for _, check := range checks {
		if check.OK {
			passed++
			continue
		}
		missing = append(missing, check.ID)
		if check.Required {
			allOK = false
			if check.Hint != "" && !hintSet[check.Hint] {
				hintSet[check.Hint] = true
				installHints = append(installHints, check.Hint)
			}
		}
	}
	return doctorReport{
		OK:           allOK,
		Checks:       checks,
		Missing:      missing,
		InstallHints: installHints,
		Summary: doctorSummary{
			Passed: passed,
			Failed: len(checks) - passed,
			Total:  len(checks),
		},
	}
}

func formatDoctorChecklist(report doctorReport) string {
	lines := []string{"mote doctor", ""}
	width := 0
	for _, check := range report.Checks {
		if len(check.Name) > width {
			width = len(check.Name)
		}
	}
	for _, check := range report.Checks {
		mark := "✗"
		if check.OK {
			mark = "✓"
		}
		pad := width - len(check.Name)
		if pad < 0 {
			pad = 0
		}
		hint := ""
		if !check.OK && check.Hint != "" {
			hint = " — " + check.Hint
		}
		lines = append(lines, fmt.Sprintf("  %s %s%s  %s%s", mark, check.Name, strings.Repeat(" ", pad), check.Detail, hint))
	}
	if len(report.InstallHints) > 0 {
		lines = append(lines, "")
		if report.OK {
			lines = append(lines, "Optional installs:")
		} else {
			lines = append(lines, "Next steps:")
		}
		for _, hint := range report.InstallHints {
			lines = append(lines, "  "+hint)
		}
	}
	lines = append(lines, "")
	if report.OK {
		lines = append(lines, "All host prerequisites passed.")
	} else {
		suffix := "s"
		if report.Summary.Failed == 1 {
			suffix = ""
		}
		lines = append(lines, fmt.Sprintf("%d check%s need attention.", report.Summary.Failed, suffix))
	}
	return strings.Join(lines, "\n")
}

func runDoctor(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	remoteClient := isRemoteClientDoctorMode(args, getenv, client.ConfigDirFor(getenv))
	report := collectDoctorReport(getenv, remoteClient)
	if args.truthyFlag("fix") {
		report = applyDoctorFixes(report, getenv)
	}
	switch outputFormat {
	case formatJSON:
		client.PrintMarshaledJSON(stdout, report)
	case formatToon:
		printJSONLine(stdout, formatDoctorToon(report))
	default:
		printJSONLine(stdout, formatDoctorChecklist(report))
	}
	if report.OK {
		return 0
	}
	return 1
}

func printJSONLine(w io.Writer, text string) {
	fmt.Fprintln(w, text)
}
