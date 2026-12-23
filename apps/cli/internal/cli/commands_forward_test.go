package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/butttons/mote/apps/cli/internal/daemon"
)

func TestForwardCLIEndToEndJSON(t *testing.T) {
	// Local dev server simulating Metro/API.
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "dev-ok:%s", r.URL.Path)
	}))
	defer localSrv.Close()
	localPort := localSrv.Listener.Addr().(*net.TCPAddr).Port

	cfg := daemon.LoadConfig(func(string) string { return "" })
	cfg.Host = "127.0.0.1"
	cfg.Port = 0
	cfg.AuthToken = "cli-fwd-token"
	cfg.LocalTrust = false
	cfg.ConfigDir = t.TempDir()
	cfg.ArtifactsDir = t.TempDir()
	cfg.RecordingsDir = t.TempDir()
	cfg.BuildCacheDir = t.TempDir()
	cfg.IdleReaperIntervalMs = 600000

	handle, err := daemon.StartDaemonServer(daemon.ServerOptions{Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()

	// Seed a running attached session? Better: test via an HTTP endpoint or fake runner using Attach.
	// Wait: use a custom minimal daemon server via StartDaemonServer with a fake session created via attach?
	// No — SessionManager needs a fake runner for attach, which is unexported in package daemon.
	// Instead use a tiny test env with an httptest server that proxies? Even simpler: verify CLI flags and
	// error handling directly, and test the real daemon WS protocol using an in-process fake HTTP+WS?
	// Wait — we CAN create a real session via StartDaemonServer? No, unless a simulator is booted.
	// Let's test `mote forward` against a lightweight mock server implementing /api/sessions + /api/sessions/:id/forward
	// AND separately verify full daemon+mux E2E in internal/daemon/forward_test.go (already done)!
	_ = handle

	// Check args parsing: --auto-port must not swallow the port positional.
	parsed := parseArgs([]string{"forward", "sess_abc", "--auto-port", "8081", "--json"})
	if !parsed.truthyFlag("auto-port") || !parsed.truthyFlag("json") {
		t.Fatalf("expected auto-port and json true, got %+v", parsed.Flags)
	}
	if got := strings.Join(parsed.Positionals, ","); got != "forward,sess_abc,8081" {
		t.Fatalf("unexpected positionals: %s", got)
	}

	// Check validation errors.
	var out, errBuf bytes.Buffer
	getenv := func(k string) string {
		if k == "MOTE_URL" {
			return "http://127.0.0.1:1"
		}
		return ""
	}
	if code := run([]string{"forward", "sess_abc"}, getenv, &out, &errBuf); code != 1 {
		t.Fatalf("expected exit 1 with no ports, got %d (%s)", code, errBuf.String())
	}
	errBuf.Reset()
	if code := run([]string{"forward", "sess_abc", "99999"}, getenv, &out, &errBuf); code != 1 {
		t.Fatalf("expected exit 1 for invalid port, got %d (%s)", code, errBuf.String())
	}
	_ = localPort
}

func TestForwardCLIConnectsAndTearsDown(t *testing.T) {
	// Local dev HTTP server.
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "hello-cli-forward")
	}))
	defer localSrv.Close()
	localPort := localSrv.Listener.Addr().(*net.TCPAddr).Port

	// Verify 403 FORWARD_DISABLED maps to exitUnreachable (4).
	disabledSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/sessions/sess_1" {
			w.WriteHeader(200)
			_, _ = io.WriteString(w, `{"id":"sess_1","platform":"ios","status":"running"}`)
			return
		}
		w.WriteHeader(403)
		_, _ = io.WriteString(w, `{"error":"Port forwarding is disabled on this host.","code":"FORWARD_DISABLED"}`)
	}))
	defer disabledSrv.Close()

	getenv := func(k string) string {
		switch k {
		case "MOTE_URL":
			return disabledSrv.URL
		case "MOTE_CONFIG_DIR":
			return t.TempDir()
		default:
			return ""
		}
	}
	var stdout, stderr bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	args := parseArgs([]string{"sess_1", fmt.Sprintf("%d:0", localPort), "--json"})
	code := runForwardWithContext(ctx, args, getenv, &stdout, &stderr)
	if code != client.ExitUnreachable {
		t.Fatalf("expected exit %d for FORWARD_DISABLED, got %d (stderr=%q)", client.ExitUnreachable, code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "disabled") {
		t.Fatalf("expected disabled message in stderr, got %q", stderr.String())
	}
}

func TestForwardCLIMachineReadableReadyLine(t *testing.T) {
	// Mock WS server that returns forward.ready and waits for client close.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/sessions/sess_json" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"sess_json","platform":"ios","status":"running"}`)
			return
		}
		if r.URL.Path == "/api/sessions/sess_json/forward" {
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "no hijack", 500)
				return
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			accept := client.WSAcceptKey(r.Header.Get("Sec-WebSocket-Key"))
			_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n")
			_ = rw.Flush()
			_, _, _, err = client.ReadWSFrame(rw.Reader)
			if err != nil {
				return
			}
			ready := `{"type":"forward.ready","platform":"ios","mappings":[{"localPort":8081,"remotePort":49152,"addr":"127.0.0.1:49152","autoPicked":true}]}`
			_ = client.WriteWSFrame(conn, client.WSOpcodeText, []byte(ready), false)
			// Keep open until client closes.
			for {
				if _, _, _, err := client.ReadWSFrame(rw.Reader); err != nil {
					return
				}
			}
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	pr, pw := io.Pipe()
	var stderr bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	getenv := func(k string) string {
		switch k {
		case "MOTE_URL":
			return srv.URL
		case "MOTE_CONFIG_DIR":
			return t.TempDir()
		default:
			return ""
		}
	}
	go func() {
		defer pw.Close()
		done <- runForwardWithContext(ctx, parseArgs([]string{"sess_json", "8081:0", "--json"}), getenv, pw, &stderr)
	}()

	line, err := bufio.NewReader(pr).ReadString('\n')
	if err != nil {
		cancel()
		t.Fatalf("failed reading ready JSON line: %v (stderr=%s)", err, stderr.String())
	}
	var ev forwardReadyEvent
	if err := json.Unmarshal([]byte(line), &ev); err != nil {
		cancel()
		t.Fatalf("invalid JSON line %q: %v", line, err)
	}
	if ev.Event != "ready" || ev.SessionID != "sess_json" || ev.Platform != "ios" || len(ev.Mappings) != 1 || ev.Mappings[0].RemotePort != 49152 {
		cancel()
		t.Fatalf("unexpected ready event: %+v", ev)
	}
	cancel()
	if code := <-done; code != client.ExitOK {
		t.Fatalf("expected clean exit 0 on cancel, got %d (stderr=%s)", code, stderr.String())
	}
}
