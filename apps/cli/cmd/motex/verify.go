package main

import (
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func runVerifyBundleCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("verify-bundle", flag.ContinueOnError)
	fs.SetOutput(stderr)
	binPath := fs.String("bin", "", "Path to built mote binary (default: apps/cli/bin/mote)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: motex verify-bundle [flags]")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Starts a built mote binary in a temporary HOME on a free port and verifies:")
		fmt.Fprintln(stderr, "  - /app/localhost/sessions returns 200")
		fmt.Fprintln(stderr, "  - /app HTML contains <div id=\"app\"")
		fmt.Fprintln(stderr, "  - local /api/health returns 200 without a token")
		fmt.Fprintln(stderr, "  - public Host (sim.example.com) returns 401 on /api/health and 404 on /app")
		fmt.Fprintln(stderr, "  - cross-site Origin returns 401 on /api/health")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Flags:")
		fs.PrintDefaults()
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Examples:")
		fmt.Fprintln(stderr, "  motex verify-bundle")
		fmt.Fprintln(stderr, "  motex verify-bundle --bin /tmp/mote")
	}

	if hasHelpArg(args) {
		fs.Usage()
		return exitOK
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "motex verify-bundle: unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		fs.Usage()
		return exitUsage
	}

	target := *binPath
	if target == "" {
		root, err := findRepoRoot("")
		if err != nil {
			fmt.Fprintln(stderr, formatCmdError("verify-bundle", err))
			return exitFail
		}
		target = filepath.Join(root, "apps", "cli", "bin", "mote")
	} else {
		abs, err := filepath.Abs(target)
		if err != nil {
			fmt.Fprintln(stderr, formatCmdError("verify-bundle", err))
			return exitFail
		}
		target = abs
	}

	if !fileExists(target) {
		fmt.Fprintf(stderr, "verify-bundle: binary not found: %s\n", target)
		return exitFail
	}

	if err := verifyBundle(target, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "verify-bundle: %v\n", err)
		return exitFail
	}
	fmt.Fprintln(stdout, "verify-bundle: ok")
	return exitOK
}

func freeTCPPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return 0, fmt.Errorf("unexpected listener address type %T", ln.Addr())
	}
	return addr.Port, nil
}

func verifyBundle(bin string, _ io.Writer, stderr io.Writer) error {
	port, err := freeTCPPort()
	if err != nil {
		return fmt.Errorf("allocate free port: %w", err)
	}

	home, err := os.MkdirTemp("", "motex-verify-*")
	if err != nil {
		return fmt.Errorf("create temp home: %w", err)
	}
	logPath := filepath.Join(home, "daemon.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		_ = os.RemoveAll(home)
		return fmt.Errorf("create daemon log: %w", err)
	}

	cmd := exec.Command(bin, "daemon", "--port", fmt.Sprintf("%d", port))
	cmd.Env = append(os.Environ(),
		"HOME="+home,
		"MOTE_WARM_POOL_SIZE=0",
		"MOTE_MIN_FREE_DISK_GB=0",
	)
	cmd.Stdout = logFile
	cmd.Stderr = logFile

	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		_ = os.RemoveAll(home)
		return fmt.Errorf("start daemon: %w", err)
	}

	cleanup := func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
		_ = logFile.Close()
		_ = os.RemoveAll(home)
	}
	defer cleanup()

	dumpLog := func() {
		_ = logFile.Sync()
		if data, err := os.ReadFile(logPath); err == nil && len(data) > 0 {
			_, _ = stderr.Write(data)
		}
	}

	client := &http.Client{Timeout: 2 * time.Second}
	base := fmt.Sprintf("http://localhost:%d", port)

	ready := false
	for i := 0; i < 40; i++ {
		resp, err := client.Get(base + "/api/health")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	if !ready {
		dumpLog()
		return fmt.Errorf("daemon did not become healthy on %s/api/health", base)
	}

	type check struct {
		url      string
		host     string
		origin   string
		wantCode int
		wantBody string
		msg      string
	}
	checks := []check{
		{
			url:      base + "/app/localhost/sessions",
			wantCode: http.StatusOK,
			msg:      "viewer not served on localhost (binary built without the bundled viewer?)",
		},
		{
			url:      base + "/app",
			wantCode: http.StatusOK,
			wantBody: `<div id="app"`,
			msg:      "/app did not return the viewer",
		},
		{
			url:      base + "/api/health",
			wantCode: http.StatusOK,
			msg:      "local /api/health should skip the token",
		},
		{
			url:      base + "/api/health",
			host:     "sim.example.com",
			wantCode: http.StatusUnauthorized,
			msg:      "public Host must require the token",
		},
		{
			url:      base + "/app",
			host:     "sim.example.com",
			wantCode: http.StatusNotFound,
			msg:      "public Host must not serve the viewer",
		},
		{
			url:      base + "/api/health",
			origin:   "https://evil.example",
			wantCode: http.StatusUnauthorized,
			msg:      "cross-site Origin must require the token",
		},
	}

	for _, c := range checks {
		req, err := http.NewRequest(http.MethodGet, c.url, nil)
		if err != nil {
			dumpLog()
			return err
		}
		if c.host != "" {
			req.Host = c.host
		}
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		resp, err := client.Do(req)
		if err != nil {
			dumpLog()
			return fmt.Errorf("%s: %w", c.msg, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if resp.StatusCode != c.wantCode {
			dumpLog()
			return fmt.Errorf("%s (got %d, want %d)", c.msg, resp.StatusCode, c.wantCode)
		}
		if c.wantBody != "" && !strings.Contains(string(body), c.wantBody) {
			dumpLog()
			return fmt.Errorf("%s (body missing %q)", c.msg, c.wantBody)
		}
	}

	return nil
}
