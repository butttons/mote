package cli

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHostInitLocalOnlyOmitsPairHash(t *testing.T) {
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"PATH": "/usr/bin:/bin"})

	code, stdout, stderr := runCLI(t, []string{"host", "init", "--port", "6095"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("host init code=%d stderr=%q stdout=%s", code, stderr, stdout)
	}
	if strings.Contains(stdout, "#pair=") {
		t.Fatalf("local-only host init must not emit #pair= URL:\n%s", stdout)
	}
	if !strings.Contains(stdout, "http://localhost:6095/app") {
		t.Fatalf("local-only host init should print local viewer URL:\n%s", stdout)
	}
	if !strings.Contains(stdout, "mote host pair --url") {
		t.Fatalf("local-only host init should mention mote host pair:\n%s", stdout)
	}
}

func TestHostPairRemoteAndLocalAndRedactedJSON(t *testing.T) {
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"PATH": "/usr/bin:/bin"})

	// Init local-only first.
	if code, _, stderr := runCLI(t, []string{"host", "init", "--port", "6088"}, getenv); code != 0 {
		t.Fatalf("host init failed: %d %s", code, stderr)
	}
	tokenBytes, err := os.ReadFile(filepath.Join(home, ".config", "mote", "auth-token"))
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSpace(string(tokenBytes))

	// Local pair omits #pair= and never prints raw token.
	code, stdout, stderr := runCLI(t, []string{"host", "pair"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("local host pair code=%d stderr=%q stdout=%s", code, stderr, stdout)
	}
	if strings.Contains(stdout, "#pair=") || strings.Contains(stdout, token) {
		t.Fatalf("local host pair leaked pairing link or token:\n%s", stdout)
	}
	if !strings.Contains(stdout, "http://localhost:6088/app") {
		t.Fatalf("local host pair missing viewer URL:\n%s", stdout)
	}

	// Remote pair emits pairing URL and safe CLI snippet without raw token in snippet.
	code, stdout, stderr = runCLI(t, []string{"host", "pair", "--url", "https://sim.example.com", "--name", "studio"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("remote host pair code=%d stderr=%q stdout=%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "https://mote.now/app#pair=") {
		t.Fatalf("remote host pair missing pairing URL:\n%s", stdout)
	}
	if !strings.Contains(stdout, `mote host add https://sim.example.com --name studio --token "$MOTE_AUTH_TOKEN"`) {
		t.Fatalf("remote host pair missing safe CLI snippet:\n%s", stdout)
	}
	for _, line := range strings.Split(stdout, "\n") {
		if strings.Contains(line, "#pair=") {
			enc := strings.TrimSpace(line)[strings.Index(strings.TrimSpace(line), "#pair=")+len("#pair="):]
			decoded, decErr := base64.RawURLEncoding.DecodeString(enc)
			if decErr != nil {
				t.Fatalf("decode pair payload: %v", decErr)
			}
			var payload map[string]any
			if err := json.Unmarshal(decoded, &payload); err != nil {
				t.Fatal(err)
			}
			if payload["url"] != "https://sim.example.com" || payload["token"] != token || payload["name"] != "studio" {
				t.Fatalf("pair payload = %#v", payload)
			}
		}
	}

	// JSON omits raw token field unless --show-token is passed.
	code, stdout, stderr = runCLI(t, []string{"host", "pair", "--url", "https://sim.example.com", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("host pair --json code=%d stderr=%q stdout=%s", code, stderr, stdout)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(stdout), &obj); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, stdout)
	}
	if _, hasToken := obj["token"]; hasToken {
		t.Fatalf("host pair --json must not include raw token without --show-token: %#v", obj)
	}
	if obj["cliCommand"] != `mote host add https://sim.example.com --name `+defaultHostName()+` --token "$MOTE_AUTH_TOKEN"` {
		t.Fatalf("unexpected cliCommand: %#v", obj["cliCommand"])
	}

	code, stdout, stderr = runCLI(t, []string{"host", "pair", "--url", "https://sim.example.com", "--show-token", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("host pair --show-token --json code=%d stderr=%q stdout=%s", code, stderr, stdout)
	}
	if err := json.Unmarshal([]byte(stdout), &obj); err != nil {
		t.Fatal(err)
	}
	if obj["token"] != token {
		t.Fatalf("expected token with --show-token, got %#v", obj["token"])
	}
}

func TestCloudflaredFilterAndNgrokErrorParsing(t *testing.T) {
	infLine := `2026-12-21T10:03:12Z INF Registered tunnel connection connIndex=0 protocol=quic`
	if shouldPrintCloudflaredLine(infLine, false) {
		t.Fatalf("routine INF line should be filtered: %s", infLine)
	}
	if !shouldPrintCloudflaredLine(infLine, true) {
		t.Fatalf("verbose mode should print INF line")
	}
	errLine := `2026-12-21T10:03:12Z ERR failed to connect to edge`
	if !shouldPrintCloudflaredLine(errLine, false) {
		t.Fatalf("ERR line should be printed")
	}
	wrnLine := `2026-12-21T10:03:12Z WRN Cannot determine default configuration path`
	if !shouldPrintCloudflaredLine(wrnLine, false) {
		t.Fatalf("WRN line should be printed")
	}

	ngrokErrJSON := `{"t":"2026-12-21T10:00:00Z","lvl":"eror","msg":"session closed","err":"authentication failed: ERR_NGROK_123 verify your email"}`
	got := parseNgrokError(ngrokErrJSON)
	if !strings.Contains(got, "ERR_NGROK_123") || !strings.Contains(got, "session closed") {
		t.Fatalf("parseNgrokError = %q", got)
	}
	ngrokInfoJSON := `{"t":"2026-12-21T10:00:00Z","lvl":"info","msg":"started tunnel","url":"https://abc.ngrok-free.app"}`
	if parseNgrokError(ngrokInfoJSON) != "" {
		t.Fatalf("info line should not parse as error")
	}
}

func TestTailscaleTunnelModeArgsAndParsing(t *testing.T) {
	// parseTunnelMode accepts all four providers, auto, omitted, and rejects unknowns.
	modeCases := []struct {
		flags  map[string]any
		want   string
		wantOK bool
	}{
		{map[string]any{}, "off", true},
		{map[string]any{"tunnel": true}, "auto", true},
		{map[string]any{"tunnel": "auto"}, "auto", true},
		{map[string]any{"tunnel": "cloudflared"}, "cloudflared", true},
		{map[string]any{"tunnel": "ngrok"}, "ngrok", true},
		{map[string]any{"tunnel": "tailscale"}, "tailscale", true},
		{map[string]any{"tunnel": "TAILSCALE-FUNNEL"}, "tailscale-funnel", true},
		{map[string]any{"tunnel": "invalid"}, "", false},
	}
	for _, tc := range modeCases {
		got, ok := parseTunnelMode(ParsedArgs{Flags: tc.flags})
		if got != tc.want || ok != tc.wantOK {
			t.Fatalf("parseTunnelMode(%v) = (%q, %v), want (%q, %v)", tc.flags, got, ok, tc.want, tc.wantOK)
		}
	}

	// Verify command args and labels.
	if args := strings.Join(tunnelCommandArgs("tailscale", 6080), " "); args != "serve --yes http://127.0.0.1:6080" {
		t.Fatalf("tailscale args = %q", args)
	}
	if args := strings.Join(tunnelCommandArgs("tailscale-funnel", 6081), " "); args != "funnel --yes http://127.0.0.1:6081" {
		t.Fatalf("tailscale-funnel args = %q", args)
	}
	if got := tunnelProviderLabel("tailscale"); got != "Tailscale Serve" {
		t.Fatalf("tailscale label = %q", got)
	}
	if got := tunnelProviderLabel("tailscale-funnel"); got != "Tailscale Funnel" {
		t.Fatalf("tailscale-funnel label = %q", got)
	}

	// URL parsing handles foreground serve/funnel lines, custom ports, and ignores approval/doc URLs.
	urlCases := []struct {
		line string
		want string
	}{
		{"Available within your tailnet: https://mac-mini.tail1234.ts.net/", "https://mac-mini.tail1234.ts.net"},
		{"Available on the internet: https://mac-mini.tail1234.ts.net:8443/", "https://mac-mini.tail1234.ts.net:8443"},
		{"\x1b[32mhttps://studio.example.ts.net\x1b[0m", "https://studio.example.ts.net"},
		{"To enable Serve, visit https://login.tailscale.com/f/serve?node=abc123", ""},
		{"See https://tailscale.com/kb/1247/funnel-serve-use-cases", ""},
		{"Press Ctrl+C to exit.", ""},
	}
	for _, tc := range urlCases {
		if got := parseTailscaleTunnelURL(tc.line); got != tc.want {
			t.Fatalf("parseTailscaleTunnelURL(%q) = %q, want %q", tc.line, got, tc.want)
		}
	}

	// Error & log filtering.
	if shouldPrintTailscaleLine("Press Ctrl+C to exit.", false) {
		t.Fatalf("routine foreground line should be filtered")
	}
	if !shouldPrintTailscaleLine("Press Ctrl+C to exit.", true) {
		t.Fatalf("verbose mode should print routine lines")
	}
	approvalLine := "To enable Serve, visit: https://login.tailscale.com/f/serve?node=n123"
	if !shouldPrintTailscaleLine(approvalLine, false) {
		t.Fatalf("approval link should always be printed")
	}
	if got := parseTailscaleError(approvalLine); !strings.Contains(got, "login.tailscale.com") {
		t.Fatalf("parseTailscaleError(approval) = %q", got)
	}
	if got := parseTailscaleError("Failed to connect to local Tailscale daemon"); !strings.Contains(got, "Failed to connect") {
		t.Fatalf("parseTailscaleError(daemon) = %q", got)
	}
	if parseTailscaleError("|-- / proxy http://127.0.0.1:6080") != "" {
		t.Fatalf("proxy route line should not parse as error")
	}
}

func TestHostStartRejectsInvalidTunnelMode(t *testing.T) {
	home := t.TempDir()
	getenv := testGetenv(home, map[string]string{"PATH": "/usr/bin:/bin"})
	code, _, stderr := runCLI(t, []string{"host", "start", "--tunnel", "bogus"}, getenv)
	if code == 0 || !strings.Contains(stderr, "tailscale-funnel") {
		t.Fatalf("expected invalid tunnel error mentioning tailscale-funnel, code=%d stderr=%q", code, stderr)
	}
}

func TestFindTailscaleExecutableFallback(t *testing.T) {
	home := t.TempDir()
	fakeApp := filepath.Join(home, "Tailscale")
	if err := os.WriteFile(fakeApp, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := tailscaleAppBinary
	tailscaleAppBinary = fakeApp
	t.Cleanup(func() { tailscaleAppBinary = old })

	getenv := testGetenv(home, map[string]string{"PATH": "/nonexistent"})
	if got := findTailscaleExecutable(getenv); got != fakeApp {
		t.Fatalf("findTailscaleExecutable fallback = %q, want %q", got, fakeApp)
	}
}

func TestDeriveGitHubURL(t *testing.T) {
	cases := []struct {
		remote string
		commit string
		branch string
		want   string
	}{
		{"git@github.com:butttons/mote.git", "027e12b", "feat/radar-stat-share-cards", "https://github.com/butttons/mote/commit/027e12b"},
		{"ssh://git@github.com/butttons/mote.git", "", "main", "https://github.com/butttons/mote/tree/main"},
		{"https://github.com/butttons/mote.git", "abc1234", "", "https://github.com/butttons/mote/commit/abc1234"},
		{"https://github.com/butttons/mote", "", "feat/share", "https://github.com/butttons/mote/tree/feat/share"},
		{"https://gitlab.com/org/repo.git", "abc1234", "main", ""},
		{"https://github.com/butttons/mote.git", "", "", ""},
	}
	for _, tc := range cases {
		if got := deriveGitHubURL(tc.remote, tc.commit, tc.branch); got != tc.want {
			t.Fatalf("deriveGitHubURL(%q, %q, %q) = %q, want %q", tc.remote, tc.commit, tc.branch, got, tc.want)
		}
	}
}

func TestDoctorOptionalChecksDoNotFailReport(t *testing.T) {
	home := t.TempDir()
	configDir := filepath.Join(home, ".config", "mote")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "config.json"), []byte(`{"port":6080}`), 0o600); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(home, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldScreen, oldAccessibility := screenRecordingProbe, accessibilityProbe
	oldTailscaleApp := tailscaleAppBinary
	screenRecordingProbe = func(func(string) string) (bool, string, string) { return false, "not granted", "" }
	accessibilityProbe = func(func(string) string) (bool, string, string) { return false, "not granted", "" }
	tailscaleAppBinary = ""
	t.Cleanup(func() {
		screenRecordingProbe = oldScreen
		accessibilityProbe = oldAccessibility
		tailscaleAppBinary = oldTailscaleApp
	})
	scripts := map[string]string{
		"xcrun":  "#!/bin/sh\necho '== Runtimes =='\necho 'iOS 26.4 (26.4 - 23E123) - com.apple.CoreSimulator.SimRuntime.iOS-26-4'\n",
		"adb":    "#!/bin/sh\necho 'Android Debug Bridge version 1.0.41'\n",
		"ffmpeg": "#!/bin/sh\necho 'ffmpeg version 8.0.1 Copyright (c) 2000-2025'\n",
		"swiftc": "#!/bin/sh\necho 'Swift version 6.0'\n",
		"clang":  "#!/bin/sh\necho 'Apple clang version 17.0.0'\n",
	}
	for name, content := range scripts {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	daemon := newMockDaemon(t)
	getenv := testGetenv(home, map[string]string{
		"MOTE_URL": daemon.server.URL,
		"PATH":     binDir + ":/usr/bin:/bin",
	})
	code, stdout, stderr := runCLI(t, []string{"doctor", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("doctor code=%d stderr=%q stdout=%s", code, stderr, stdout)
	}
	var report doctorReport
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("invalid doctor json: %v\n%s", err, stdout)
	}
	if !report.OK {
		t.Fatalf("missing cloudflared/ngrok/tailscale/screen-recording/accessibility must not fail local doctor report: %#v", report)
	}
	if len(report.Missing) != 5 {
		t.Fatalf("expected 5 optional missing checks, got %v", report.Missing)
	}
	for _, check := range report.Checks {
		if check.ID == "cloudflared" || check.ID == "ngrok" || check.ID == "tailscale" || check.ID == "screen-recording" || check.ID == "accessibility" {
			if check.Required || check.OK {
				t.Fatalf("check %s should be optional and failed, got %+v", check.ID, check)
			}
		}
	}
}
