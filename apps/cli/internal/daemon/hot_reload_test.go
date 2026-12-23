package daemon

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func buildTestTarGz(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	for name, content := range entries {
		hdr := &tar.Header{
			Name: name,
			Mode: 0o644,
			Size: int64(len(content)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header %q: %v", name, err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatalf("write tar body %q: %v", name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

func TestExtractTarGzOverlay(t *testing.T) {
	t.Run("updates single file and preserves untouched files", func(t *testing.T) {
		root := t.TempDir()
		appDir := filepath.Join(root, "MyApp.app")
		if err := os.MkdirAll(appDir, 0o755); err != nil {
			t.Fatal(err)
		}
		keepPath := filepath.Join(appDir, "Info.plist")
		if err := os.WriteFile(keepPath, []byte("original-plist"), 0o644); err != nil {
			t.Fatal(err)
		}
		dylibPath := filepath.Join(appDir, "MyApp.debug.dylib")
		if err := os.WriteFile(dylibPath, []byte("old-dylib"), 0o644); err != nil {
			t.Fatal(err)
		}

		archive := buildTestTarGz(t, map[string]string{
			"MyApp.app/MyApp.debug.dylib": "new-dylib",
		})
		archivePath := filepath.Join(root, "delta.tar.gz")
		if err := os.WriteFile(archivePath, archive, 0o644); err != nil {
			t.Fatal(err)
		}

		if err := extractTarGzOverlay(archivePath, root); err != nil {
			t.Fatalf("extractTarGzOverlay failed: %v", err)
		}

		gotDylib, err := os.ReadFile(dylibPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(gotDylib) != "new-dylib" {
			t.Fatalf("expected updated dylib, got %q", string(gotDylib))
		}
		gotKeep, err := os.ReadFile(keepPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(gotKeep) != "original-plist" {
			t.Fatalf("expected untouched Info.plist, got %q", string(gotKeep))
		}
	})

	t.Run("rejects parent directory traversal", func(t *testing.T) {
		root := t.TempDir()
		archive := buildTestTarGz(t, map[string]string{
			"../evil.txt": "pwned",
		})
		archivePath := filepath.Join(root, "evil.tar.gz")
		if err := os.WriteFile(archivePath, archive, 0o644); err != nil {
			t.Fatal(err)
		}
		err := extractTarGzOverlay(archivePath, root)
		if err == nil || !strings.Contains(err.Error(), "traversal") {
			t.Fatalf("expected path traversal error, got: %v", err)
		}
	})

	t.Run("rejects absolute path", func(t *testing.T) {
		root := t.TempDir()
		archive := buildTestTarGz(t, map[string]string{
			"/tmp/evil.txt": "pwned",
		})
		archivePath := filepath.Join(root, "abs.tar.gz")
		if err := os.WriteFile(archivePath, archive, 0o644); err != nil {
			t.Fatal(err)
		}
		err := extractTarGzOverlay(archivePath, root)
		if err == nil || !strings.Contains(err.Error(), "traversal") {
			t.Fatalf("expected path traversal error, got: %v", err)
		}
	})
}

func createTestIosSession(t *testing.T, env *testServerEnv, name string) string {
	t.Helper()
	status, created := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform":       "ios",
		"templateId":     "iPhone 17 Pro",
		"name":           name,
		"idleTimeoutSec": 600,
	})
	if status != 201 {
		t.Fatalf("create session = %d %#v", status, created)
	}
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("missing session id in %#v", created)
	}
	return id
}

func TestHotReloadEndpoint(t *testing.T) {
	env := setupTestEnv(t)
	sessionID := createTestIosSession(t, env, "hot-reload-test")

	t.Run("returns 400 HOT_RELOAD_NOT_ENABLED when port is 0", func(t *testing.T) {
		req, err := http.NewRequest("POST", env.server.URL+"/api/sessions/"+sessionID+"/hot-reload", bytes.NewReader([]byte("fake-dylib")))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 400 {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("expected 400, got %d: %s", resp.StatusCode, string(body))
		}
		var payload map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if code, _ := payload["code"].(string); code != "HOT_RELOAD_NOT_ENABLED" {
			t.Fatalf("expected HOT_RELOAD_NOT_ENABLED, got %+v", payload)
		}
	})

	t.Run("sends LOAD command to mock listener and returns JSON result", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		port := ln.Addr().(*net.TCPAddr).Port

		receivedCmd := make(chan string, 1)
		go func() {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			line, _ := bufio.NewReader(conn).ReadString('\n')
			receivedCmd <- strings.TrimSpace(line)
			_, _ = io.WriteString(conn, `{"ok":true,"reboundCount":7,"dlopenMs":20.5,"rebindMs":1.7,"redrawMs":0.8,"totalMs":23.0,"pid":12345}`+"\n")
		}()

		patchDir := t.TempDir()
		env.manager.mu.Lock()
		env.manager.records[sessionID].state.hotReloadPort = port
		env.manager.records[sessionID].state.hotReloadDir = patchDir
		env.manager.mu.Unlock()

		patchBytes := []byte("fake-mach-o-dylib-content")
		req, err := http.NewRequest("POST", env.server.URL+"/api/sessions/"+sessionID+"/hot-reload", bytes.NewReader(patchBytes))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("expected 200, got %d: %s", resp.StatusCode, string(body))
		}
		var result HotReloadResult
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			t.Fatal(err)
		}
		if !result.OK || result.SessionID != sessionID || result.ReboundCount != 7 || result.PID != 12345 {
			t.Fatalf("unexpected result: %+v", result)
		}
		expectedPath := filepath.Join(patchDir, "patch_1.dylib")
		if result.PatchPath != expectedPath {
			t.Fatalf("expected patchPath %q, got %q", expectedPath, result.PatchPath)
		}
		cmd := <-receivedCmd
		if cmd != "LOAD "+expectedPath+" auto" {
			t.Fatalf("expected command %q, got %q", "LOAD "+expectedPath+" auto", cmd)
		}
		written, err := os.ReadFile(expectedPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(written) != string(patchBytes) {
			t.Fatalf("patch file mismatch: got %q", string(written))
		}
	})

	t.Run("returns 500 HOT_RELOAD_FAILED when agent reports error", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		port := ln.Addr().(*net.TCPAddr).Port

		go func() {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = bufio.NewReader(conn).ReadString('\n')
			_, _ = io.WriteString(conn, `{"ok":false,"error":"dlopen failed"}`+"\n")
		}()

		env.manager.mu.Lock()
		env.manager.records[sessionID].state.hotReloadPort = port
		env.manager.records[sessionID].state.hotReloadDir = t.TempDir()
		env.manager.mu.Unlock()

		req, err := http.NewRequest("POST", env.server.URL+"/api/sessions/"+sessionID+"/hot-reload", bytes.NewReader([]byte("bad")))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 500 {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("expected 500, got %d: %s", resp.StatusCode, string(body))
		}
		var payload map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if code, _ := payload["code"].(string); code != "HOT_RELOAD_FAILED" {
			t.Fatalf("expected HOT_RELOAD_FAILED, got %+v", payload)
		}
	})
}

func TestInstallDeltaEndpoint(t *testing.T) {
	env := setupTestEnv(t)
	sessionID := createTestIosSession(t, env, "delta-install-test")

	t.Run("returns 409 DELTA_NO_BASE when no base app exists", func(t *testing.T) {
		delta := buildTestTarGz(t, map[string]string{
			"MyApp.app/MyApp.debug.dylib": "updated",
		})
		req, err := http.NewRequest("POST", env.server.URL+"/api/sessions/"+sessionID+"/install?delta=true", bytes.NewReader(delta))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("X-Filename", "delta.tar.gz")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 409 {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("expected 409, got %d: %s", resp.StatusCode, string(body))
		}
		var payload map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if code, _ := payload["code"].(string); code != "DELTA_NO_BASE" {
			t.Fatalf("expected DELTA_NO_BASE, got %+v", payload)
		}
	})

	t.Run("overlays cached base app and installs", func(t *testing.T) {
		baseRoot, err := os.MkdirTemp("", "mote-app-base-")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(baseRoot)

		appDir := filepath.Join(baseRoot, "MyApp.app")
		if err := os.MkdirAll(appDir, 0o755); err != nil {
			t.Fatal(err)
		}
		plist := `<?xml version="1.0"?><plist><dict><key>CFBundleIdentifier</key><string>com.example.myapp</string></dict></plist>`
		if err := os.WriteFile(filepath.Join(appDir, "Info.plist"), []byte(plist), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(appDir, "MyApp.debug.dylib"), []byte("old-dylib"), 0o644); err != nil {
			t.Fatal(err)
		}
		env.manager.SetSessionLastApp(sessionID, appDir, "com.example.myapp")

		delta := buildTestTarGz(t, map[string]string{
			"MyApp.app/MyApp.debug.dylib": "new-dylib",
		})
		req, err := http.NewRequest("POST", env.server.URL+"/api/sessions/"+sessionID+"/install?delta=true&grantPermissions=false", bytes.NewReader(delta))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("X-Filename", "delta.tar.gz")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("expected 200, got %d: %s", resp.StatusCode, string(body))
		}
		var result InstallAppResult
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			t.Fatal(err)
		}
		if !result.OK || result.BundleID != "com.example.myapp" {
			t.Fatalf("unexpected result: %+v", result)
		}
		gotDylib, err := os.ReadFile(filepath.Join(appDir, "MyApp.debug.dylib"))
		if err != nil {
			t.Fatal(err)
		}
		if string(gotDylib) != "new-dylib" {
			t.Fatalf("expected new-dylib, got %q", string(gotDylib))
		}
		gotPlist, err := os.ReadFile(filepath.Join(appDir, "Info.plist"))
		if err != nil {
			t.Fatal(err)
		}
		if string(gotPlist) != plist {
			t.Fatalf("expected untouched Info.plist, got %q", string(gotPlist))
		}
	})
}

func TestStopSessionCleansUpHotReloadDirs(t *testing.T) {
	env := setupTestEnv(t)
	sessionID := createTestIosSession(t, env, "cleanup-hot-reload")

	hotDir, err := os.MkdirTemp("", "mote-hot-reload-")
	if err != nil {
		t.Fatal(err)
	}
	baseRoot, err := os.MkdirTemp("", "mote-app-base-")
	if err != nil {
		t.Fatal(err)
	}
	appDir := filepath.Join(baseRoot, "MyApp.app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}

	env.manager.mu.Lock()
	rec := env.manager.records[sessionID]
	rec.state.hotReloadDir = hotDir
	rec.state.hotReloadPort = 45678
	rec.state.lastAppDir = appDir
	rec.state.lastAppBundleID = "com.example.myapp"
	env.manager.mu.Unlock()

	if _, apiErr := env.manager.StopSession(sessionID); apiErr != nil {
		t.Fatalf("StopSession failed: %v", apiErr)
	}
	if _, err := os.Stat(hotDir); !os.IsNotExist(err) {
		t.Fatalf("expected hotReloadDir %q to be removed, stat err=%v", hotDir, err)
	}
	if _, err := os.Stat(baseRoot); !os.IsNotExist(err) {
		t.Fatalf("expected lastAppDir parent %q to be removed, stat err=%v", baseRoot, err)
	}
}

func TestHotReloadPersistentConnGzipLiteralAndWebSocket(t *testing.T) {
	env := setupTestEnv(t)
	sessionID := createTestIosSession(t, env, "ws-and-literal-hot-reload")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	var acceptCount atomic.Int32
	received := make(chan string, 16)
	go func() {
		for {
			conn, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			acceptCount.Add(1)
			go func(c net.Conn) {
				defer c.Close()
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					line := strings.TrimSpace(sc.Text())
					if line == "" {
						continue
					}
					received <- line
					if strings.HasPrefix(line, "STRPATCH ") {
						_, _ = io.WriteString(c, `{"ok":true,"reboundCount":2,"dlopenMs":0,"rebindMs":0.1,"redrawMs":1.4,"totalMs":1.5,"pid":999}`+"\n")
					} else {
						_, _ = io.WriteString(c, `{"ok":true,"reboundCount":13,"dlopenMs":4.2,"rebindMs":0.08,"redrawMs":1.9,"totalMs":6.2,"pid":999}`+"\n")
					}
				}
			}(conn)
		}
	}()

	patchDir := t.TempDir()
	env.manager.mu.Lock()
	env.manager.records[sessionID].state.hotReloadPort = port
	env.manager.records[sessionID].state.hotReloadDir = patchDir
	env.manager.mu.Unlock()
	defer closePooledHotReloadConn(port)

	// 1. Gzip-compressed POST /hot-reload
	var gzBuf bytes.Buffer
	gzw, _ := gzip.NewWriterLevel(&gzBuf, gzip.BestSpeed)
	_, _ = gzw.Write([]byte("gzipped-dylib-payload-v1"))
	_ = gzw.Close()

	req, err := http.NewRequest("POST", env.server.URL+"/api/sessions/"+sessionID+"/hot-reload", bytes.NewReader(gzBuf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("X-Filename", "patch_gz.dylib")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("gzip POST = %d: %s", resp.StatusCode, string(b))
	}
	diskData, err := os.ReadFile(filepath.Join(patchDir, "patch_gz.dylib"))
	if err != nil {
		t.Fatal(err)
	}
	if string(diskData) != "gzipped-dylib-payload-v1" {
		t.Fatalf("decompressed patch mismatch: %q", string(diskData))
	}
	if cmd := <-received; !strings.HasPrefix(cmd, "LOAD ") {
		t.Fatalf("expected LOAD cmd, got %q", cmd)
	}

	// 2. Persistent WebSocket /api/sessions/:id/hot-reload/ws (both STRPATCH text frame & gzipped binary dylib frame)
	u, err := url.Parse(env.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	wsConn, err := net.DialTimeout("tcp", u.Host, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer wsConn.Close()

	var keyBytes [16]byte
	_, _ = rand.Read(keyBytes[:])
	secKey := base64.StdEncoding.EncodeToString(keyBytes[:])
	upgradeReq := "GET /api/sessions/" + sessionID + "/hot-reload/ws HTTP/1.1\r\n" +
		"Host: " + u.Host + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + secKey + "\r\n" +
		"Sec-WebSocket-Version: 13\r\n\r\n"
	if _, err := io.WriteString(wsConn, upgradeReq); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(wsConn)
	upResp, err := http.ReadResponse(br, &http.Request{Method: "GET"})
	if err != nil {
		t.Fatal(err)
	}
	if upResp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("expected 101 Switching Protocols, got %d", upResp.StatusCode)
	}

	writeClientFrame := func(opcode byte, payload []byte) {
		t.Helper()
		mask := [4]byte{0x12, 0x34, 0x56, 0x78}
		var frame bytes.Buffer
		frame.WriteByte(0x80 | opcode)
		if len(payload) < 126 {
			frame.WriteByte(0x80 | byte(len(payload)))
		} else {
			frame.WriteByte(0x80 | 126)
			var l2 [2]byte
			binary.BigEndian.PutUint16(l2[:], uint16(len(payload)))
			frame.Write(l2[:])
		}
		frame.Write(mask[:])
		masked := make([]byte, len(payload))
		for i := range payload {
			masked[i] = payload[i] ^ mask[i&3]
		}
		frame.Write(masked)
		if _, err := wsConn.Write(frame.Bytes()); err != nil {
			t.Fatal(err)
		}
	}
	readServerFrame := func() []byte {
		t.Helper()
		var hdr [2]byte
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			t.Fatal(err)
		}
		ln := int(hdr[1] & 0x7f)
		if ln == 126 {
			var l2 [2]byte
			if _, err := io.ReadFull(br, l2[:]); err != nil {
				t.Fatal(err)
			}
			ln = int(binary.BigEndian.Uint16(l2[:]))
		}
		buf := make([]byte, ln)
		if _, err := io.ReadFull(br, buf); err != nil {
			t.Fatal(err)
		}
		return buf
	}

	// 2a. Wave 2 STRPATCH text frame over WS
	litFrame := `{"type":"strpatch","fileKey":"/src/OnboardingFlow.swift","symbols":["_$s4stow14OnboardingFlowV4bodyQrvg"],"replacements":[{"old":"Stoww","new":"Stow WS"}]}`
	writeClientFrame(wsOpcodeText, []byte(litFrame))
	litReplyBytes := readServerFrame()
	var litRes HotReloadResult
	if err := json.Unmarshal(litReplyBytes, &litRes); err != nil {
		t.Fatalf("unmarshal literal WS reply: %v (%s)", err, string(litReplyBytes))
	}
	if !litRes.OK || litRes.FastPath != "literal" || litRes.ReboundCount != 2 {
		t.Fatalf("unexpected literal WS result: %+v", litRes)
	}
	if cmd := <-received; !strings.HasPrefix(cmd, "STRPATCH ") {
		t.Fatalf("expected STRPATCH cmd, got %q", cmd)
	}

	// 2b. Wave 1 gzipped binary dylib frame over WS
	var binFrame bytes.Buffer
	binFrame.WriteString(`{"type":"dylib","filename":"patch_ws.dylib","encoding":"gzip"}` + "\n")
	binFrame.Write(gzBuf.Bytes())
	writeClientFrame(wsOpcodeBinary, binFrame.Bytes())
	binReplyBytes := readServerFrame()
	var binRes HotReloadResult
	if err := json.Unmarshal(binReplyBytes, &binRes); err != nil {
		t.Fatalf("unmarshal binary WS reply: %v (%s)", err, string(binReplyBytes))
	}
	if !binRes.OK || binRes.ReboundCount != 13 {
		t.Fatalf("unexpected binary WS result: %+v", binRes)
	}
	if cmd := <-received; !strings.HasPrefix(cmd, "LOAD ") {
		t.Fatalf("expected LOAD cmd, got %q", cmd)
	}

	// Verify all 3 commands (HTTP POST + WS STRPATCH + WS LOAD) reused the single pooled TCP connection!
	if gotAccepts := acceptCount.Load(); gotAccepts != 1 {
		t.Fatalf("expected 1 persistent agent TCP connection, got %d accepts", gotAccepts)
	}
}
