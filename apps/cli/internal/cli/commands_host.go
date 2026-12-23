package cli

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const defaultViewURL = client.DefaultViewURL

type storedMoteConfig struct {
	Port      int    `json:"port,omitempty"`
	PublicURL string `json:"publicUrl,omitempty"`
}

func authTokenPathFor(configDir string) string {
	return filepath.Join(configDir, "auth-token")
}

func configFilePath(configDir string) string {
	return filepath.Join(configDir, "config.json")
}

func ensureAuthToken(configDir string) (string, string, bool, error) {
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return "", "", false, err
	}
	tokenPath := authTokenPathFor(configDir)
	if data, err := os.ReadFile(tokenPath); err == nil {
		existing := strings.TrimSpace(string(data))
		if existing != "" {
			_ = os.Chmod(tokenPath, 0o600)
			return existing, tokenPath, false, nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", false, err
	}
	token := hex.EncodeToString(buf)
	if err := os.WriteFile(tokenPath, []byte(token+"\n"), 0o600); err != nil {
		return "", "", false, err
	}
	_ = os.Chmod(tokenPath, 0o600)
	return token, tokenPath, true, nil
}

func writeStoredConfig(configDir string, config storedMoteConfig) (string, error) {
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return "", err
	}
	payload := struct {
		Port      int    `json:"port"`
		PublicURL string `json:"publicUrl,omitempty"`
	}{
		Port:      config.Port,
		PublicURL: config.PublicURL,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", err
	}
	path := configFilePath(configDir)
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

func ensureStoredConfig(configDir string, defaultPort int) (string, bool, error) {
	path := configFilePath(configDir)
	if _, err := os.Stat(path); err == nil {
		return path, false, nil
	}
	written, err := writeStoredConfig(configDir, storedMoteConfig{Port: defaultPort})
	return written, true, err
}

func normalizePublicURL(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return ""
	}
	parsed, err := client.ParseURL(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return ""
	}
	return trimmed
}

type pairingPayload struct {
	URL   string `json:"url"`
	Token string `json:"token,omitempty"`
	Name  string `json:"name,omitempty"`
}

func encodePairPayload(payload pairingPayload) string {
	data, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(data)
}

func buildPairingURL(viewerBase string, payload pairingPayload) string {
	trimmed := strings.TrimRight(strings.TrimSpace(viewerBase), "/")
	if trimmed == "" {
		trimmed = defaultViewURL
	}
	base := trimmed
	if base != defaultViewURL && !strings.HasSuffix(base, "/app") {
		base = base + "/app"
	}
	return base + "#pair=" + encodePairPayload(payload)
}

var (
	ansiEscapePattern        = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	cloudflaredTunnelPattern = regexp.MustCompile(`(?i)https://[a-z0-9-]+\.trycloudflare\.com`)
	ngrokTunnelPattern       = regexp.MustCompile(`(?i)https://[a-z0-9.-]+\.ngrok(?:-free)?\.(?:app|io|dev)`)
	tailscaleTunnelPattern   = regexp.MustCompile(`(?i)https://[a-z0-9.-]+\.ts\.net(?::\d+)?`)
	tailscaleAppBinary       = "/Applications/Tailscale.app/Contents/MacOS/Tailscale"
)

func parseCloudflaredTunnelURL(text string) string {
	cleaned := ansiEscapePattern.ReplaceAllString(text, "")
	return cloudflaredTunnelPattern.FindString(cleaned)
}

func parseTailscaleTunnelURL(text string) string {
	cleaned := ansiEscapePattern.ReplaceAllString(text, "")
	return tailscaleTunnelPattern.FindString(cleaned)
}

func findTailscaleExecutable(getenv func(string) string) string {
	if bin := findExecutable("tailscale", getenv); bin != "" {
		return bin
	}
	if tailscaleAppBinary != "" && isExecutableFile(tailscaleAppBinary) {
		return tailscaleAppBinary
	}
	return ""
}

func tunnelCommandArgs(provider string, port int) []string {
	switch provider {
	case "cloudflared":
		return []string{"tunnel", "--url", fmt.Sprintf("http://127.0.0.1:%d", port)}
	case "ngrok":
		return []string{"http", strconv.Itoa(port), "--log", "stdout", "--log-format", "json"}
	case "tailscale":
		return []string{"serve", "--yes", fmt.Sprintf("http://127.0.0.1:%d", port)}
	case "tailscale-funnel":
		return []string{"funnel", "--yes", fmt.Sprintf("http://127.0.0.1:%d", port)}
	default:
		return nil
	}
}

func tunnelProviderLabel(provider string) string {
	switch provider {
	case "cloudflared":
		return "Cloudflare quick"
	case "ngrok":
		return "ngrok"
	case "tailscale":
		return "Tailscale Serve"
	case "tailscale-funnel":
		return "Tailscale Funnel"
	default:
		return provider
	}
}

func parseNgrokTunnelURL(line string) string {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return ""
	}
	var parsed struct {
		URL string `json:"url"`
	}
	if json.Unmarshal([]byte(trimmed), &parsed) == nil && strings.HasPrefix(parsed.URL, "https://") {
		return parsed.URL
	}
	return ngrokTunnelPattern.FindString(line)
}

func writeHostsFile(getenv func(string) string, hosts []client.Host) error {
	dir := client.ConfigDirFor(getenv)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	entries := make([]client.Host, 0, len(hosts))
	for _, host := range hosts {
		entries = append(entries, client.Host{
			Name:  strings.TrimSpace(host.Name),
			URL:   host.URL,
			Token: strings.TrimSpace(host.Token),
		})
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	path := client.HostsFileFor(getenv)
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

var xmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func selfExecutablePath() string {
	executable, err := os.Executable()
	if err != nil || executable == "" {
		return "mote"
	}
	if resolved, resolveErr := filepath.EvalSymlinks(executable); resolveErr == nil {
		return resolved
	}
	return executable
}

func installLaunchAgent(configDir string, port int, getenv func(string) string) (string, string, string, error) {
	daemonBinary := selfExecutablePath()
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return "", "", "", err
	}
	scriptPath := filepath.Join(configDir, "start-daemon.sh")
	tokenPath := authTokenPathFor(configDir)
	pathValue := filepath.Dir(daemonBinary) + ":/opt/homebrew/bin:/usr/local/bin"
	script := strings.Join([]string{
		"#!/bin/sh",
		"set -eu",
		"export PATH=" + shellQuote(pathValue) + ":\"$PATH\"",
		"if [ -z \"${MOTE_AUTH_TOKEN:-}\" ] && [ -f " + shellQuote(tokenPath) + " ]; then",
		"  MOTE_AUTH_TOKEN=\"$(cat " + shellQuote(tokenPath) + ")\"",
		"  export MOTE_AUTH_TOKEN",
		"fi",
		fmt.Sprintf("export MOTE_PORT=\"${MOTE_PORT:-%d}\"", port),
		"exec " + shellQuote(daemonBinary) + " daemon",
		"",
	}, "\n")
	if err := os.WriteFile(scriptPath, []byte(script), 0o700); err != nil {
		return "", "", "", err
	}
	_ = os.Chmod(scriptPath, 0o700)
	home := client.HomeDir(getenv)
	plistPath := filepath.Join(home, "Library", "LaunchAgents", "com.mote.daemon.plist")
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		return "", "", "", err
	}
	logPath := filepath.Join(configDir, "daemon.log")
	errPath := filepath.Join(configDir, "daemon.err.log")
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>com.mote.daemon</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>MOTE_PORT</key>
    <string>%d</string>
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>ThrottleInterval</key>
  <integer>5</integer>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`, xmlEscaper.Replace(scriptPath), port, xmlEscaper.Replace(logPath), xmlEscaper.Replace(errPath))
	if err := os.WriteFile(plistPath, []byte(plist), 0o644); err != nil {
		return "", "", "", err
	}
	bootstrap := fmt.Sprintf(`launchctl bootstrap "gui/$(id -u)" %s`, plistPath)
	return plistPath, scriptPath, bootstrap, nil
}

func defaultHostName() string {
	hostname, _ := os.Hostname()
	if strings.TrimSpace(hostname) == "" {
		return "mote"
	}
	return strings.TrimSpace(hostname)
}

func resolveHostViewerBase(getenv func(string) string, stored storedMoteConfig) string {
	viewerBase := strings.TrimSpace(getenv("MOTE_VIEW_URL"))
	if stored.PublicURL != "" {
		viewerBase = stored.PublicURL + "/app"
	}
	if viewerBase == "" {
		viewerBase = defaultViewURL
	}
	return viewerBase
}

func hostAddSnippet(origin, name string) string {
	trimmedOrigin := strings.TrimRight(strings.TrimSpace(origin), "/")
	trimmedName := strings.TrimSpace(name)
	if trimmedName == "" {
		trimmedName = client.HostNameFromURL(trimmedOrigin)
	}
	return fmt.Sprintf(`mote host add %s --name %s --token "$MOTE_AUTH_TOKEN"`, trimmedOrigin, trimmedName)
}

func isLoopbackHostURL(raw string) bool {
	return client.IsLoopbackHostURL(raw)
}

func shouldPrintCloudflaredLine(line string, verbose bool) bool {
	if verbose {
		return true
	}
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return false
	}
	upper := strings.ToUpper(trimmed)
	if strings.Contains(upper, " ERR ") || strings.Contains(upper, " WRN ") || strings.Contains(upper, " FTL ") {
		return true
	}
	lower := strings.ToLower(trimmed)
	return strings.Contains(lower, "error") || strings.Contains(lower, "failed") || strings.Contains(lower, "unable to")
}

func shouldPrintTailscaleLine(line string, verbose bool) bool {
	if verbose {
		return true
	}
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	return strings.Contains(lower, "login.tailscale.com") ||
		strings.Contains(lower, "error") ||
		strings.Contains(lower, "failed") ||
		strings.Contains(lower, "unable to") ||
		strings.Contains(lower, "not enabled") ||
		strings.Contains(lower, "needslogin") ||
		strings.Contains(lower, "logged out") ||
		strings.Contains(lower, "permission denied") ||
		strings.Contains(lower, "access denied") ||
		strings.Contains(lower, "warning")
}

func parseTailscaleError(line string) string {
	cleaned := strings.TrimSpace(ansiEscapePattern.ReplaceAllString(line, ""))
	if cleaned == "" {
		return ""
	}
	lower := strings.ToLower(cleaned)
	if strings.Contains(lower, "login.tailscale.com") {
		return shorten("Tailscale requires enabling Serve/Funnel in your tailnet: "+cleaned, 240)
	}
	if strings.Contains(lower, "error") ||
		strings.Contains(lower, "failed") ||
		strings.Contains(lower, "unable to") ||
		strings.Contains(lower, "not enabled") ||
		strings.Contains(lower, "needslogin") ||
		strings.Contains(lower, "logged out") ||
		strings.Contains(lower, "permission denied") ||
		strings.Contains(lower, "access denied") {
		return shorten(cleaned, 240)
	}
	return ""
}

func parseNgrokError(line string) string {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return ""
	}
	var parsed struct {
		Lvl string `json:"lvl"`
		Msg string `json:"msg"`
		Err string `json:"err"`
	}
	if json.Unmarshal([]byte(trimmed), &parsed) == nil && (parsed.Lvl != "" || parsed.Err != "" || parsed.Msg != "") {
		lvl := strings.ToLower(strings.TrimSpace(parsed.Lvl))
		errText := strings.TrimSpace(parsed.Err)
		msgText := strings.TrimSpace(parsed.Msg)
		if errText != "" || lvl == "eror" || lvl == "error" || lvl == "crit" || lvl == "fatal" {
			if errText != "" && msgText != "" && !strings.Contains(errText, msgText) {
				return shorten(msgText+": "+errText, 240)
			}
			if errText != "" {
				return shorten(errText, 240)
			}
			return shorten(msgText, 240)
		}
		return ""
	}
	if strings.Contains(trimmed, "ERR_NGROK_") || strings.HasPrefix(strings.ToUpper(trimmed), "ERROR:") {
		return shorten(trimmed, 240)
	}
	return ""
}

// tunnelHealthTimeout and probeTunnelHealth are overridden in tests.
var (
	tunnelHealthTimeout = 30 * time.Second
	probeTunnelHealth   = waitForTunnelHealth
)

func waitForTunnelHealth(origin, token string, timeout time.Duration) bool {
	if timeout <= 0 {
		return false
	}
	healthURL := strings.TrimRight(origin, "/") + "/api/health"
	deadline := time.Now().Add(timeout)
	for {
		if _, err := client.RequestJSON("GET", healthURL, nil, 3000, token); err == nil {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(1 * time.Second)
	}
}

func runHostInit(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	port := 6080
	if rawPort, ok := args.stringFlag("port"); ok {
		parsed, err := strconv.Atoi(strings.TrimSpace(rawPort))
		if err != nil || parsed <= 0 || parsed > 65535 {
			return fail(stderr, "--port must be an integer between 1 and 65535.")
		}
		port = parsed
	}
	configDir := client.ConfigDirFor(getenv)
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return fail(stderr, "%v", err)
	}

	token, tokenPath, tokenCreated, err := ensureAuthToken(configDir)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	if tokenCreated {
		fmt.Fprintf(stdout, "Token: generated (chmod 600) · %s\n", tokenPath)
	} else {
		fmt.Fprintf(stdout, "Token: loaded (chmod 600) · %s\n", tokenPath)
	}

	existing := readStoredConfig(configDir)
	publicURL := ""
	if rawURL, ok := args.stringFlag("url"); ok && strings.TrimSpace(rawURL) != "" {
		publicURL = normalizePublicURL(rawURL)
		if publicURL == "" {
			return fail(stderr, "--url must be a valid http:// or https:// URL.")
		}
	} else {
		publicURL = existing.PublicURL
	}

	configPath, err := writeStoredConfig(configDir, storedMoteConfig{Port: port, PublicURL: publicURL})
	if err != nil {
		return fail(stderr, "%v", err)
	}
	fmt.Fprintf(stdout, "Config: %s\n", configPath)

	if args.boolFlag("install-launchd") {
		if os.Getenv("GOOS") == "" && osName() != "darwin" {
			fmt.Fprintln(stdout, "LaunchAgent: skipped (macOS only)")
		} else {
			plistPath, _, bootstrap, launchErr := installLaunchAgent(configDir, port, getenv)
			if launchErr != nil {
				return fail(stderr, "%v", launchErr)
			}
			fmt.Fprintf(stdout, "LaunchAgent: %s\n", plistPath)
			fmt.Fprintf(stdout, "  %s\n", bootstrap)
		}
	}

	if publicURL == "" {
		fmt.Fprintln(stdout, "")
		fmt.Fprintf(stdout, "Viewer: http://localhost:%d/app (local access skips the token)\n", port)
		fmt.Fprintln(stdout, "")
		fmt.Fprintf(stdout, "Start the host: mote host start --port %d\n", port)
		fmt.Fprintf(stdout, "Share remotely: mote host start --port %d --tunnel\n", port)
		fmt.Fprintln(stdout, "Pairing info:   mote host pair --url https://sim.example.com")
		return 0
	}

	hostname := defaultHostName()
	viewerBase := resolveHostViewerBase(getenv, storedMoteConfig{Port: port, PublicURL: publicURL})
	pairingURL := buildPairingURL(viewerBase, pairingPayload{URL: publicURL, Token: token, Name: hostname})
	fmt.Fprintln(stdout, "")
	fmt.Fprintln(stdout, "Pairing URL:")
	fmt.Fprintf(stdout, "  %s\n", pairingURL)
	fmt.Fprintln(stdout, "CLI / MCP (colleagues):")
	fmt.Fprintf(stdout, "  %s\n", hostAddSnippet(publicURL, hostname))
	fmt.Fprintln(stdout, "")
	fmt.Fprintf(stdout, "Start the host: mote host start --port %d\n", port)
	return 0
}

func runHostPair(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	configDir := client.ConfigDirFor(getenv)
	tokenPath := authTokenPathFor(configDir)
	token := strings.TrimSpace(getenv("MOTE_AUTH_TOKEN"))
	if token == "" {
		token = client.ReadLocalAuthToken(getenv)
	}
	if token == "" {
		return fail(stderr, "no auth token found at %s. Run `mote host init` first.", tokenPath)
	}

	stored := readStoredConfig(configDir)
	port := stored.Port
	if port <= 0 {
		port = 6080
	}
	hostURL := ""
	explicitURL := false
	if rawURL, ok := args.stringFlag("url"); ok && strings.TrimSpace(rawURL) != "" {
		hostURL = normalizePublicURL(rawURL)
		if hostURL == "" {
			return fail(stderr, "--url must be a valid http:// or https:// URL.")
		}
		explicitURL = true
	} else if stored.PublicURL != "" {
		hostURL = stored.PublicURL
	} else {
		hostURL = fmt.Sprintf("http://127.0.0.1:%d", port)
	}

	name := defaultHostName()
	if rawName, ok := args.stringFlag("name"); ok && strings.TrimSpace(rawName) != "" {
		name = strings.TrimSpace(rawName)
	}
	showToken := args.boolFlag("show-token")
	isLocal := isLoopbackHostURL(hostURL) && !explicitURL && stored.PublicURL == ""
	viewerURL := fmt.Sprintf("http://localhost:%d/app", port)
	pairingURL := ""
	cliCommand := hostAddSnippet(hostURL, name)
	if !isLocal {
		viewerBase := resolveHostViewerBase(getenv, storedMoteConfig{Port: port, PublicURL: stored.PublicURL})
		pairingURL = buildPairingURL(viewerBase, pairingPayload{URL: hostURL, Token: token, Name: name})
		viewerURL = viewerBase
	}

	if args.boolFlag("json") {
		payload := map[string]any{
			"url":        hostURL,
			"viewerUrl":  viewerURL,
			"name":       name,
			"tokenPath":  tokenPath,
			"cliCommand": cliCommand,
		}
		if pairingURL != "" {
			payload["pairingUrl"] = pairingURL
		}
		if showToken {
			payload["token"] = token
		}
		client.PrintMarshaledJSON(stdout, payload)
		return 0
	}

	if isLocal {
		fmt.Fprintf(stdout, "Viewer:     %s (local access skips the token)\n", viewerURL)
		fmt.Fprintf(stdout, "Token file: %s (chmod 600)\n", tokenPath)
		fmt.Fprintln(stdout, "")
		fmt.Fprintln(stdout, "For remote sharing, pass your tunnel URL or run a tunnel:")
		fmt.Fprintf(stdout, "  mote host start --port %d --tunnel\n", port)
		fmt.Fprintln(stdout, "  mote host pair --url https://sim.example.com")
		if showToken {
			fmt.Fprintf(stdout, "\nToken:\n  %s\n", token)
		}
		return 0
	}

	fmt.Fprintf(stdout, "Host:       %s\n", hostURL)
	fmt.Fprintf(stdout, "Name:       %s\n", name)
	fmt.Fprintf(stdout, "Token file: %s (chmod 600)\n", tokenPath)
	fmt.Fprintln(stdout, "")
	fmt.Fprintln(stdout, "Pairing URL:")
	fmt.Fprintf(stdout, "  %s\n", pairingURL)
	fmt.Fprintln(stdout, "CLI / MCP (colleagues):")
	fmt.Fprintf(stdout, "  %s\n", cliCommand)
	if showToken {
		fmt.Fprintf(stdout, "\nToken:\n  %s\n", token)
	}
	return 0
}

func osName() string {
	if info, err := os.Stat("/System/Library/CoreServices/SystemVersion.plist"); err == nil && !info.IsDir() {
		return "darwin"
	}
	return "linux"
}

func runHostAdd(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args.Positionals) == 0 || strings.TrimSpace(args.Positionals[0]) == "" {
		return fail(stderr, "host URL is required. Usage: mote host add <url> [--token <token>] [--name <name>]")
	}
	urlValue := client.NormalizeHostURL(args.Positionals[0])
	if !client.IsValidHostURL(urlValue) {
		return fail(stderr, `Invalid host URL "%s". Use an http:// or https:// URL.`, args.Positionals[0])
	}
	existing := client.ReadHostsFile(getenv)
	index := -1
	for i, host := range existing {
		if host.URL == urlValue {
			index = i
			break
		}
	}
	previous := client.Host{}
	if index != -1 {
		previous = existing[index]
	}
	name := previous.Name
	if rawName, ok := args.stringFlag("name"); ok {
		name = strings.TrimSpace(rawName)
	}
	if name == "" {
		name = client.HostNameFromURL(urlValue)
	}
	token := previous.Token
	if rawToken, ok := args.stringFlag("token"); ok {
		token = strings.TrimSpace(rawToken)
	}
	entry := client.Host{Name: name, URL: urlValue, Token: token}
	added := index == -1
	var hosts []client.Host
	if added {
		hosts = append(existing, entry)
	} else {
		hosts = make([]client.Host, len(existing))
		copy(hosts, existing)
		hosts[index] = entry
	}
	if err := writeHostsFile(getenv, hosts); err != nil {
		return fail(stderr, "%v", err)
	}
	action := "Updated"
	if added {
		action = "Added"
	}
	fmt.Fprintf(stdout, "%s host %s · %s (%d configured)\n", action, entry.Name, entry.URL, len(hosts))
	return 0
}

func runHostList(getenv func(string) string, stdout, stderr io.Writer) int {
	hosts := client.LoadHosts(getenv)
	fileHosts := client.ReadHostsFile(getenv)
	if len(hosts) == 1 && len(fileHosts) == 0 {
		host := hosts[0]
		tokenLabel := "token:none"
		if host.Token != "" {
			tokenLabel = "token:set"
		}
		fmt.Fprintf(stdout, "%s  %s  %s  (default)\n", host.Name, host.URL, tokenLabel)
		return 0
	}
	rows := make([][3]string, 0, len(hosts))
	widths := [3]int{len("NAME"), len("URL"), len("TOKEN")}
	for _, host := range hosts {
		tokenLabel := "-"
		if host.Token != "" {
			tokenLabel = "set"
		}
		row := [3]string{host.Name, host.URL, tokenLabel}
		for i, cell := range row {
			if len(cell) > widths[i] {
				widths[i] = len(cell)
			}
		}
		rows = append(rows, row)
	}
	formatRow := func(row [3]string) string {
		cells := make([]string, 3)
		for i, cell := range row {
			if pad := widths[i] - len(cell); pad > 0 {
				cell += strings.Repeat(" ", pad)
			}
			cells[i] = cell
		}
		return strings.TrimRight(strings.Join(cells, "  "), " ")
	}
	fmt.Fprintln(stdout, formatRow([3]string{"NAME", "URL", "TOKEN"}))
	for _, row := range rows {
		fmt.Fprintln(stdout, formatRow(row))
	}
	return 0
}

func walkUpForFile(startDir, relative string) string {
	if strings.TrimSpace(startDir) == "" {
		return ""
	}
	current, err := filepath.Abs(startDir)
	if err != nil {
		return ""
	}
	for {
		candidate := filepath.Join(current, relative)
		if info, statErr := os.Stat(candidate); statErr == nil && info.Mode().IsRegular() {
			return candidate
		}
		parent := filepath.Dir(current)
		if parent == current {
			return ""
		}
		current = parent
	}
}

func parseTunnelMode(args ParsedArgs) (string, bool) {
	value, exists := args.Flags["tunnel"]
	if !exists {
		return "off", true
	}
	if flagBool, ok := value.(bool); ok && flagBool {
		return "auto", true
	}
	normalized := strings.ToLower(strings.TrimSpace(fmt.Sprint(value)))
	if normalized == "" || normalized == "auto" || normalized == "true" {
		return "auto", true
	}
	if normalized == "cloudflared" || normalized == "ngrok" || normalized == "tailscale" || normalized == "tailscale-funnel" {
		return normalized, true
	}
	return "", false
}

func runHostStart(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	tunnelMode, ok := parseTunnelMode(args)
	if !ok {
		return fail(stderr, "--tunnel must be cloudflared, ngrok, tailscale, or tailscale-funnel (or omit the value for auto).")
	}
	configDir := client.ConfigDirFor(getenv)
	stored := readStoredConfig(configDir)

	port := 6080
	if rawPort, ok := args.stringFlag("port"); ok {
		if parsed, err := strconv.Atoi(strings.TrimSpace(rawPort)); err == nil && parsed > 0 && parsed <= 65535 {
			port = parsed
		}
	} else if envPort := strings.TrimSpace(getenv("MOTE_PORT")); envPort != "" {
		if parsed, err := strconv.Atoi(envPort); err == nil && parsed > 0 && parsed <= 65535 {
			port = parsed
		}
	} else if stored.Port > 0 {
		port = stored.Port
	}

	configPath, created, err := ensureStoredConfig(configDir, port)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	if created {
		fmt.Fprintf(stdout, "[mote] wrote default config at %s\n", configPath)
	}

	overrides := map[string]string{"MOTE_PORT": strconv.Itoa(port)}
	if host, ok := args.stringFlag("host"); ok && strings.TrimSpace(host) != "" {
		overrides["MOTE_HOST"] = strings.TrimSpace(host)
	}
	token := strings.TrimSpace(getenv("MOTE_AUTH_TOKEN"))
	if token == "" {
		token = client.ReadLocalAuthToken(getenv)
	}
	if token == "" {
		ensuredToken, tokenPath, tokenCreated, tokenErr := ensureAuthToken(configDir)
		if tokenErr != nil {
			return fail(stderr, "%v", tokenErr)
		}
		token = ensuredToken
		if tokenCreated {
			fmt.Fprintf(stdout, "[mote] generated auth token at %s\n", tokenPath)
		}
	}
	if token != "" {
		overrides["MOTE_AUTH_TOKEN"] = token
	}

	var tunnelProvider, tunnelBinary string
	switch tunnelMode {
	case "cloudflared":
		tunnelBinary = findExecutable("cloudflared", getenv)
		if tunnelBinary == "" {
			fmt.Fprintln(stderr, "[mote] --tunnel cloudflared requires `cloudflared` (brew install cloudflared); starting without a tunnel.")
		} else {
			tunnelProvider = "cloudflared"
		}
	case "ngrok":
		tunnelBinary = findExecutable("ngrok", getenv)
		if tunnelBinary == "" {
			fmt.Fprintln(stderr, "[mote] --tunnel ngrok requires `ngrok` (https://ngrok.com/download); starting without a tunnel.")
		} else {
			tunnelProvider = "ngrok"
		}
	case "tailscale", "tailscale-funnel":
		tunnelBinary = findTailscaleExecutable(getenv)
		if tunnelBinary == "" {
			fmt.Fprintf(stderr, "[mote] --tunnel %s requires `tailscale` (brew install tailscale); starting without a tunnel.\n", tunnelMode)
		} else {
			tunnelProvider = tunnelMode
		}
	case "auto":
		if cloudflared := findExecutable("cloudflared", getenv); cloudflared != "" {
			tunnelProvider = "cloudflared"
			tunnelBinary = cloudflared
		} else if ngrok := findExecutable("ngrok", getenv); ngrok != "" {
			tunnelProvider = "ngrok"
			tunnelBinary = ngrok
		} else if tailscale := findTailscaleExecutable(getenv); tailscale != "" {
			tunnelProvider = "tailscale"
			tunnelBinary = tailscale
		} else {
			fmt.Fprintln(stderr, "[mote] --tunnel requires `cloudflared`, `ngrok`, or `tailscale`; starting without a tunnel.")
		}
	}

	daemonArgs := []string{"daemon"}
	daemonCmd := exec.Command(selfExecutablePath(), daemonArgs...)
	daemonCmd.Env = mergedEnv(getenv, overrides)
	daemonCmd.Stdout = stdout
	daemonCmd.Stderr = stderr
	daemonCmd.Stdin = os.Stdin
	if err := daemonCmd.Start(); err != nil {
		return fail(stderr, "failed to start daemon: %v", err)
	}

	var tunnelCmd *exec.Cmd
	if tunnelProvider != "" {
		tunnelArgs := tunnelCommandArgs(tunnelProvider, port)
		tunnelCmd = exec.Command(tunnelBinary, tunnelArgs...)
		tunnelCmd.Env = mergedEnv(getenv, nil)
		tunnelStdout, stdoutErr := tunnelCmd.StdoutPipe()
		tunnelStderr, stderrErr := tunnelCmd.StderrPipe()
		if stdoutErr == nil && stderrErr == nil && tunnelCmd.Start() == nil {
			verboseTunnel := getenv("MOTE_VERBOSE") == "1" || getenv("MOTE_DEBUG") == "1"
			var announceOnce sync.Once
			var announcedMu sync.Mutex
			announced := false
			var errMu sync.Mutex
			lastTunnelErr := ""
			setLastErr := func(msg string) {
				msg = strings.TrimSpace(msg)
				if msg == "" {
					return
				}
				errMu.Lock()
				already := lastTunnelErr == msg
				lastTunnelErr = msg
				errMu.Unlock()
				if !already {
					fmt.Fprintf(stderr, "[mote] %s tunnel error: %s\n", tunnelProvider, msg)
				}
			}
			getLastErr := func() string {
				errMu.Lock()
				defer errMu.Unlock()
				return lastTunnelErr
			}
			tokenPath := authTokenPathFor(configDir)
			announce := func(url string) {
				announceOnce.Do(func() {
					announcedMu.Lock()
					announced = true
					announcedMu.Unlock()
					origin := strings.TrimRight(url, "/")
					viewerBase := resolveHostViewerBase(getenv, stored)
					hostname := defaultHostName()
					pairingURL := buildPairingURL(viewerBase, pairingPayload{URL: origin, Token: token, Name: hostname})
					providerLabel := tunnelProviderLabel(tunnelProvider)
					fmt.Fprintf(stdout, "\n[mote] %s tunnel URL: %s (waiting for DNS & edge...)\n", providerLabel, origin)
					if probeTunnelHealth(origin, token, tunnelHealthTimeout) {
						fmt.Fprintf(stdout, "[mote] %s tunnel ready: %s\n", providerLabel, origin)
					} else {
						fmt.Fprintf(stdout, "[mote] %s tunnel announced, not yet reachable after %s (DNS may still be propagating): %s\n",
							providerLabel, tunnelHealthTimeout.Round(time.Second), origin)
					}
					fmt.Fprintln(stdout, "Pairing URL:")
					fmt.Fprintf(stdout, "  %s\n", pairingURL)
					fmt.Fprintln(stdout, "CLI / MCP (colleagues):")
					fmt.Fprintf(stdout, "  %s\n", hostAddSnippet(origin, hostname))
					fmt.Fprintf(stdout, "Token file: %s (chmod 600)\n\n", tokenPath)
				})
			}
			scanCloudflared := func(reader io.Reader) {
				buffered := ""
				scanner := bufio.NewScanner(reader)
				for scanner.Scan() {
					line := scanner.Text()
					if shouldPrintCloudflaredLine(line, verboseTunnel) {
						fmt.Fprintln(stderr, line)
					}
					buffered += line + "\n"
					if len(buffered) > 8192 {
						buffered = buffered[len(buffered)-8192:]
					}
					if url := parseCloudflaredTunnelURL(buffered); url != "" {
						go announce(url)
					}
				}
			}
			scanNgrok := func(reader io.Reader) {
				scanner := bufio.NewScanner(reader)
				for scanner.Scan() {
					line := scanner.Text()
					if url := parseNgrokTunnelURL(line); url != "" {
						go announce(url)
						continue
					}
					if msg := parseNgrokError(line); msg != "" {
						setLastErr(msg)
					}
				}
			}
			scanTailscale := func(reader io.Reader) {
				scanner := bufio.NewScanner(reader)
				for scanner.Scan() {
					line := scanner.Text()
					if url := parseTailscaleTunnelURL(line); url != "" {
						if verboseTunnel {
							fmt.Fprintln(stderr, line)
						}
						go announce(url)
						continue
					}
					if msg := parseTailscaleError(line); msg != "" {
						setLastErr(msg)
					} else if shouldPrintTailscaleLine(line, verboseTunnel) {
						fmt.Fprintln(stderr, line)
					}
				}
			}
			switch tunnelProvider {
			case "cloudflared":
				go scanCloudflared(tunnelStdout)
				go scanCloudflared(tunnelStderr)
			case "tailscale", "tailscale-funnel":
				go scanTailscale(tunnelStdout)
				go scanTailscale(tunnelStderr)
			default:
				go scanNgrok(tunnelStdout)
				go func() {
					scanner := bufio.NewScanner(tunnelStderr)
					for scanner.Scan() {
						line := scanner.Text()
						if msg := parseNgrokError(line); msg != "" {
							setLastErr(msg)
						} else if strings.TrimSpace(line) != "" {
							fmt.Fprintln(stderr, line)
						}
					}
				}()
			}
			go func() {
				waitErr := tunnelCmd.Wait()
				announcedMu.Lock()
				wasAnnounced := announced
				announcedMu.Unlock()
				if !wasAnnounced && waitErr != nil {
					detail := getLastErr()
					if detail != "" {
						fmt.Fprintf(stderr, "[mote] %s tunnel failed before opening a URL (%v): %s\n", tunnelProvider, waitErr, detail)
					} else {
						fmt.Fprintf(stderr, "[mote] %s tunnel failed before opening a URL (%v)\n", tunnelProvider, waitErr)
					}
					fmt.Fprintf(stderr, "[mote] local daemon is still running at http://localhost:%d/app\n", port)
				}
			}()
		} else {
			_ = tunnelCmd
		}
	}

	stopTunnel := func() {
		if tunnelCmd != nil && tunnelCmd.Process != nil {
			_ = tunnelCmd.Process.Signal(syscall.SIGTERM)
		}
	}

	done := make(chan error, 1)
	go func() { done <- daemonCmd.Wait() }()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)

	for {
		select {
		case <-signals:
			stopTunnel()
			if daemonCmd.Process != nil {
				_ = daemonCmd.Process.Signal(syscall.SIGTERM)
			}
		case waitErr := <-done:
			stopTunnel()
			if waitErr == nil {
				return 0
			}
			if exitErr, ok := waitErr.(*exec.ExitError); ok {
				code := exitErr.ExitCode()
				if code < 0 {
					return 0
				}
				return code
			}
			return fail(stderr, "failed to start daemon: %v", waitErr)
		}
	}
}

func runHostRecover(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	hosts := client.LoadHosts(getenv)
	if len(hosts) == 0 {
		return fail(stderr, "no host configured")
	}
	host := hosts[0]
	payload := map[string]any{
		"force":           args.Flags["force"] == true,
		"resetSimService": args.Flags["reset-sim-service"] == true,
		"pruneBuildCache": true,
	}
	raw, err := client.RequestJSON("POST", strings.TrimRight(host.URL, "/")+"/api/host/recover", payload, 60000, host.Token)
	if err != nil {
		return fail(stderr, "host recover failed: %v", err)
	}
	if args.Flags["json"] == true {
		fmt.Fprintln(stdout, string(raw))
		return 0
	}
	var result map[string]any
	_ = json.Unmarshal(raw, &result)
	fmt.Fprintf(stdout, "Host recovered: stopped=%v reaped=%v reapedQemu=%v freedCacheBytes=%v simServiceReset=%v\n",
		result["stoppedSessions"], result["reapedClones"], result["reapedQemuProcesses"], result["freedCacheBytes"], result["simServiceReset"])
	return 0
}

func runHostRestart(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	hosts := client.LoadHosts(getenv)
	if len(hosts) == 0 {
		return fail(stderr, "no host configured")
	}
	host := hosts[0]
	raw, err := client.RequestJSON("POST", strings.TrimRight(host.URL, "/")+"/api/host/restart", map[string]any{}, 30000, host.Token)
	if err != nil {
		return fail(stderr, "host restart failed: %v", err)
	}
	if args.Flags["json"] == true {
		fmt.Fprintln(stdout, string(raw))
		return 0
	}
	fmt.Fprintln(stdout, "Host restart requested.")
	return 0
}
