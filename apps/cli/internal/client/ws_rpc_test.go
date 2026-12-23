package client

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type testWSRPCOptions struct {
	token         string
	rejectUpgrade bool
	delay         time.Duration
}

type testWSRPCServer struct {
	server *httptest.Server
	opts   testWSRPCOptions

	mu           sync.Mutex
	upgrades     int
	connections  int
	active       int
	auth         []string
	httpRequests []string
	conns        map[net.Conn]struct{}
}

func newTestWSRPCServer(t *testing.T, opts testWSRPCOptions) *testWSRPCServer {
	t.Helper()
	s := &testWSRPCServer{
		opts:  opts,
		conns: make(map[net.Conn]struct{}),
	}
	s.server = httptest.NewServer(http.HandlerFunc(s.handleHTTP))
	t.Cleanup(func() {
		s.dropConnections()
		s.server.Close()
	})
	return s
}

func (s *testWSRPCServer) URL() string { return s.server.URL }

func (s *testWSRPCServer) handleHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		s.mu.Lock()
		s.upgrades++
		reject := s.opts.rejectUpgrade || r.URL.Path != "/api/ws/rpc"
		expectedToken := s.opts.token
		s.mu.Unlock()
		if reject {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if expectedToken != "" && r.Header.Get("Authorization") != "Bearer "+expectedToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "hijack unsupported", http.StatusInternalServerError)
			return
		}
		key := r.Header.Get("Sec-WebSocket-Key")
		conn, rw, err := hijacker.Hijack()
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", WSAcceptKey(key))
		if err := rw.Flush(); err != nil {
			_ = conn.Close()
			return
		}
		s.mu.Lock()
		s.connections++
		s.active++
		s.auth = append(s.auth, r.Header.Get("Authorization"))
		s.conns[conn] = struct{}{}
		s.mu.Unlock()
		go s.serveConn(conn, rw.Reader)
		return
	}
	s.mu.Lock()
	s.httpRequests = append(s.httpRequests, r.Method+" "+r.URL.Path)
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"via":    "http",
		"method": r.Method,
		"path":   r.URL.Path,
	})
}

func (s *testWSRPCServer) serveConn(conn net.Conn, reader *bufio.Reader) {
	var writeMu sync.Mutex
	defer func() {
		_ = conn.Close()
		s.mu.Lock()
		delete(s.conns, conn)
		s.active--
		s.mu.Unlock()
	}()
	for {
		fin, opcode, payload, err := ReadWSFrame(reader)
		if err != nil {
			return
		}
		switch opcode {
		case WSOpcodePing:
			writeMu.Lock()
			_ = WriteWSFrame(conn, WSOpcodePong, payload, false)
			writeMu.Unlock()
		case WSOpcodeClose:
			writeMu.Lock()
			_ = WriteWSFrame(conn, WSOpcodeClose, nil, false)
			writeMu.Unlock()
			return
		case WSOpcodeText:
			if !fin {
				continue
			}
			var request struct {
				ID     string          `json:"id"`
				Method string          `json:"method"`
				Path   string          `json:"path"`
				Body   json.RawMessage `json:"body"`
			}
			if err := json.Unmarshal(payload, &request); err != nil {
				continue
			}
			go func(request struct {
				ID     string          `json:"id"`
				Method string          `json:"method"`
				Path   string          `json:"path"`
				Body   json.RawMessage `json:"body"`
			}) {
				if s.opts.delay > 0 && request.Path == "/api/slow" {
					time.Sleep(s.opts.delay)
				}
				status := http.StatusOK
				var body any
				contentType := "application/json; charset=utf-8"
				encoding := ""
				switch request.Path {
				case "/api/error":
					status = http.StatusNotFound
					body = map[string]any{"error": "Session missing", "code": "SESSION_NOT_FOUND"}
				case "/api/binary":
					contentType = "image/png"
					encoding = "base64"
					body = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
				default:
					if request.Method == http.MethodPost {
						status = http.StatusCreated
					}
					var decodedBody any
					if len(request.Body) > 0 {
						_ = json.Unmarshal(request.Body, &decodedBody)
					}
					body = map[string]any{
						"method": request.Method,
						"path":   request.Path,
						"body":   decodedBody,
					}
				}
				reply := map[string]any{
					"id":          request.ID,
					"status":      status,
					"body":        body,
					"contentType": contentType,
					"elapsedMs":   1,
				}
				if encoding != "" {
					reply["encoding"] = encoding
				}
				encoded, err := json.Marshal(reply)
				if err != nil {
					return
				}
				writeMu.Lock()
				defer writeMu.Unlock()
				_ = WriteWSFrame(conn, WSOpcodeText, encoded, false)
			}(request)
		}
	}
}

func (s *testWSRPCServer) dropConnections() {
	s.mu.Lock()
	conns := make([]net.Conn, 0, len(s.conns))
	for conn := range s.conns {
		conns = append(conns, conn)
	}
	s.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
}

func (s *testWSRPCServer) stats() (upgrades, connections, active int, auth, httpRequests []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.upgrades, s.connections, s.active, append([]string(nil), s.auth...), append([]string(nil), s.httpRequests...)
}

func waitForCondition(t *testing.T, predicate func() bool, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !predicate() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for condition")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestWSRPCConnectMultiplexAndErrors(t *testing.T) {
	CloseWSRPCClients()
	t.Cleanup(CloseWSRPCClients)
	srv := newTestWSRPCServer(t, testWSRPCOptions{token: "secret-token", delay: 30 * time.Millisecond})

	health, err := wsRPCRequest("GET", srv.URL()+"/api/health", nil, 5000, "secret-token")
	if err != nil {
		t.Fatalf("health RPC error: %v", err)
	}
	if health.Status != 200 {
		t.Fatalf("health status = %d", health.Status)
	}
	var healthBody map[string]any
	if err := json.Unmarshal(health.Body, &healthBody); err != nil {
		t.Fatalf("health body: %v (%s)", err, health.Body)
	}
	if healthBody["path"] != "/api/health" {
		t.Fatalf("health body = %#v", healthBody)
	}

	type callResult struct {
		res *APIResponse
		err error
	}
	paths := []struct {
		method string
		path   string
		body   any
	}{
		{"GET", "/api/slow", nil},
		{"POST", "/api/sessions", map[string]any{"name": "ws-run"}},
		{"GET", "/api/devices", nil},
		{"PATCH", "/api/config", map[string]any{"recordByDefault": true}},
	}
	results := make([]callResult, len(paths))
	var wg sync.WaitGroup
	for index, item := range paths {
		wg.Add(1)
		go func(index int, method, path string, body any) {
			defer wg.Done()
			res, err := wsRPCRequest(method, srv.URL()+path, body, 5000, "secret-token")
			results[index] = callResult{res: res, err: err}
		}(index, item.method, item.path, item.body)
	}
	wg.Wait()
	for index, item := range paths {
		if results[index].err != nil {
			t.Fatalf("request %s %s error: %v", item.method, item.path, results[index].err)
		}
		expectedStatus := 200
		if item.method == "POST" {
			expectedStatus = 201
		}
		if results[index].res.Status != expectedStatus {
			t.Fatalf("%s %s status = %d", item.method, item.path, results[index].res.Status)
		}
		var body map[string]any
		if err := json.Unmarshal(results[index].res.Body, &body); err != nil {
			t.Fatalf("%s %s body: %v", item.method, item.path, err)
		}
		if body["method"] != item.method || body["path"] != item.path {
			t.Fatalf("%s %s unexpected body = %#v", item.method, item.path, body)
		}
		if item.path == "/api/sessions" {
			forwarded, _ := body["body"].(map[string]any)
			if forwarded["name"] != "ws-run" {
				t.Fatalf("forwarded body = %#v", body["body"])
			}
		}
	}

	upgrades, connections, _, auth, httpRequests := srv.stats()
	if upgrades != 1 || connections != 1 {
		t.Fatalf("expected 1 upgrade and 1 connection, got %d / %d", upgrades, connections)
	}
	if len(httpRequests) != 0 {
		t.Fatalf("expected no HTTP fallback requests, got %#v", httpRequests)
	}
	if len(auth) != 1 || auth[0] != "Bearer secret-token" {
		t.Fatalf("auth = %#v", auth)
	}

	missing, err := wsRPCRequest("GET", srv.URL()+"/api/error", nil, 5000, "secret-token")
	if err != nil {
		t.Fatalf("error RPC transport error: %v", err)
	}
	if missing.Status != 404 {
		t.Fatalf("error status = %d", missing.Status)
	}
	if err := ErrorFromResponse(missing); err == nil || err.Error() != "Session missing" {
		t.Fatalf("errorFromResponse = %v", err)
	}

	binary, err := wsRPCRequest("GET", srv.URL()+"/api/binary", nil, 5000, "secret-token")
	if err != nil {
		t.Fatalf("binary RPC error: %v", err)
	}
	if binary.Status != 200 || binary.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("binary response = %d %q", binary.Status, binary.Header.Get("Content-Type"))
	}
	if !bytes.HasPrefix(binary.Body, []byte{0x89, 0x50, 0x4e, 0x47}) {
		t.Fatalf("binary body prefix = % x", binary.Body[:minInt(len(binary.Body), 8)])
	}
}

func TestWSRPCReconnectsAfterDrop(t *testing.T) {
	CloseWSRPCClients()
	t.Cleanup(CloseWSRPCClients)
	srv := newTestWSRPCServer(t, testWSRPCOptions{})

	if _, err := wsRPCRequest("GET", srv.URL()+"/api/health", nil, 5000, ""); err != nil {
		t.Fatalf("initial request: %v", err)
	}
	_, connections, _, _, _ := srv.stats()
	if connections != 1 {
		t.Fatalf("connections = %d", connections)
	}
	client := wsRPCClientFor(srv.URL(), "")
	srv.dropConnections()
	waitForCondition(t, func() bool {
		client.mu.Lock()
		defer client.mu.Unlock()
		return client.conn == nil
	}, 2*time.Second)

	res, err := wsRPCRequest("GET", srv.URL()+"/api/health", nil, 5000, "")
	if err != nil {
		t.Fatalf("request after drop: %v", err)
	}
	if res.Status != 200 {
		t.Fatalf("status after drop = %d", res.Status)
	}
	upgrades, connections, _, _, httpRequests := srv.stats()
	if connections != 2 || upgrades != 2 {
		t.Fatalf("expected reconnect, got connections=%d upgrades=%d", connections, upgrades)
	}
	if len(httpRequests) != 0 {
		t.Fatalf("unexpected HTTP fallback requests: %#v", httpRequests)
	}
}

func TestWSRPCHTTPFallbackAndJSONHelpers(t *testing.T) {
	CloseWSRPCClients()
	t.Cleanup(CloseWSRPCClients)
	t.Setenv("MOTE_WS_RPC", "1")
	t.Setenv("MOTE_MCP_NO_WS", "")
	srv := newTestWSRPCServer(t, testWSRPCOptions{rejectUpgrade: true})

	raw, err := RequestJSON("GET", srv.URL()+"/api/health", nil, 5000, "secret-token")
	if err != nil {
		t.Fatalf("fallback request error: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("fallback JSON: %v (%s)", err, raw)
	}
	if payload["via"] != "http" || payload["path"] != "/api/health" {
		t.Fatalf("fallback payload = %#v", payload)
	}
	upgrades, connections, _, _, httpRequests := srv.stats()
	if upgrades != 1 || connections != 0 || len(httpRequests) != 1 {
		t.Fatalf("fallback stats: upgrades=%d connections=%d http=%#v", upgrades, connections, httpRequests)
	}

	if _, err := RequestJSON("POST", srv.URL()+"/api/sessions", map[string]any{"name": "http-run"}, 5000, "secret-token"); err != nil {
		t.Fatalf("second fallback request error: %v", err)
	}
	upgrades, connections, _, _, httpRequests = srv.stats()
	if upgrades != 1 || connections != 0 || len(httpRequests) != 2 {
		t.Fatalf("second fallback stats: upgrades=%d connections=%d http=%#v", upgrades, connections, httpRequests)
	}
}

func TestWSRPCJSONHelperUsesWebSocketWhenEnabled(t *testing.T) {
	CloseWSRPCClients()
	t.Cleanup(CloseWSRPCClients)
	t.Setenv("MOTE_WS_RPC", "1")
	t.Setenv("MOTE_MCP_NO_WS", "")
	srv := newTestWSRPCServer(t, testWSRPCOptions{token: "secret-token"})

	raw, err := RequestJSON("POST", srv.URL()+"/api/sessions", map[string]any{"name": "ws-helper"}, 5000, "secret-token")
	if err != nil {
		t.Fatalf("requestJSON over WS error: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("payload JSON: %v (%s)", err, raw)
	}
	if payload["method"] != "POST" || payload["path"] != "/api/sessions" {
		t.Fatalf("payload = %#v", payload)
	}
	_, connections, _, _, httpRequests := srv.stats()
	if connections != 1 || len(httpRequests) != 0 {
		t.Fatalf("expected WS only, connections=%d http=%#v", connections, httpRequests)
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
