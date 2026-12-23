package daemon

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	MaxHotReloadPatchBytes int64 = 64 * 1024 * 1024 // 64 MiB
	hotReloadSourceName          = "native/ios-hot-reload.m"
	hotReloadDialTimeout         = 5 * time.Second
)

var (
	iosHotReloadDylibMu sync.Mutex
	// Test hook to override hot-reload dylib compilation/path.
	ensureIosHotReloadDylibOverride func(cacheDir string) (string, error)

	hotReloadAgentConnsMu sync.Mutex
	hotReloadAgentConns   = map[int]*pooledHotReloadConn{}
)

type pooledHotReloadConn struct {
	mu     sync.Mutex
	conn   net.Conn
	reader *bufio.Reader
}

func closePooledHotReloadConn(port int) {
	if port <= 0 {
		return
	}
	hotReloadAgentConnsMu.Lock()
	pc := hotReloadAgentConns[port]
	delete(hotReloadAgentConns, port)
	hotReloadAgentConnsMu.Unlock()
	if pc != nil {
		pc.mu.Lock()
		if pc.conn != nil {
			_ = pc.conn.Close()
			pc.conn = nil
			pc.reader = nil
		}
		pc.mu.Unlock()
	}
}

func getOrCreateHotReloadConnSlot(port int) *pooledHotReloadConn {
	hotReloadAgentConnsMu.Lock()
	defer hotReloadAgentConnsMu.Unlock()
	pc := hotReloadAgentConns[port]
	if pc == nil {
		pc = &pooledHotReloadConn{}
		hotReloadAgentConns[port] = pc
	}
	return pc
}

// HotReloadResult is the JSON payload returned by POST /api/sessions/:id/hot-reload
// and /api/sessions/:id/hot-reload/ws.
type HotReloadResult struct {
	OK           bool    `json:"ok"`
	SessionID    string  `json:"sessionId"`
	PatchPath    string  `json:"patchPath,omitempty"`
	FastPath     string  `json:"fastPath,omitempty"`
	RolledBack   bool    `json:"rolledBack,omitempty"`
	ReboundCount int     `json:"reboundCount"`
	DlopenMs     float64 `json:"dlopenMs"`
	RebindMs     float64 `json:"rebindMs"`
	RedrawMs     float64 `json:"redrawMs"`
	TotalMs      float64 `json:"totalMs"`
	PID          int     `json:"pid"`
}

type hotReloadAgentResponse struct {
	OK           bool    `json:"ok"`
	Error        string  `json:"error,omitempty"`
	RolledBack   bool    `json:"rolledBack,omitempty"`
	ReboundCount int     `json:"reboundCount"`
	DlopenMs     float64 `json:"dlopenMs"`
	RebindMs     float64 `json:"rebindMs"`
	RedrawMs     float64 `json:"redrawMs"`
	TotalMs      float64 `json:"totalMs"`
	PID          int     `json:"pid"`
}

type HotReloadLiteralReplacement struct {
	Old string `json:"old"`
	New string `json:"new"`
}

type HotReloadLiteralRequest struct {
	FileKey      string                        `json:"fileKey"`
	Symbols      []string                      `json:"symbols"`
	Replacements []HotReloadLiteralReplacement `json:"replacements"`
}

// ensureIosHotReloadDylib compiles native/ios-hot-reload.m for the iOS Simulator
// (arm64-apple-ios17.0-simulator), ad-hoc signs it, and caches the result by content sha256.
func ensureIosHotReloadDylib(cacheDir string) (string, error) {
	if ensureIosHotReloadDylibOverride != nil {
		return ensureIosHotReloadDylibOverride(cacheDir)
	}
	if runtime.GOOS != "darwin" {
		return "", errors.New("iOS hot reload dylib compilation is only supported on macOS")
	}
	iosHotReloadDylibMu.Lock()
	defer iosHotReloadDylibMu.Unlock()

	source, err := nativeSources.ReadFile(hotReloadSourceName)
	if err != nil {
		return "", fmt.Errorf("read embedded %s: %w", hotReloadSourceName, err)
	}
	sum := sha256.Sum256(source)
	hash := hex.EncodeToString(sum[:])

	if strings.TrimSpace(cacheDir) == "" {
		cacheDir = nativeHelperCacheDirOverride
	}
	if strings.TrimSpace(cacheDir) == "" {
		if home, homeErr := os.UserHomeDir(); homeErr == nil && strings.TrimSpace(home) != "" {
			cacheDir = filepath.Join(home, ".cache", "mote", "native")
		} else {
			cacheDir = os.TempDir()
		}
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", fmt.Errorf("create hot reload cache dir: %w", err)
	}

	outPath := filepath.Join(cacheDir, "mote-ios-hot-reload-"+hash+".dylib")
	if info, statErr := os.Stat(outPath); statErr == nil && info.Mode().IsRegular() && info.Size() > 0 {
		return outPath, nil
	}

	srcPath := filepath.Join(cacheDir, "mote-ios-hot-reload-"+hash+".m")
	if err := os.WriteFile(srcPath, source, 0o600); err != nil {
		return "", fmt.Errorf("write hot reload source: %w", err)
	}

	tmpOut := fmt.Sprintf("%s.%d.%s", outPath, os.Getpid(), randomHex(3))
	defer os.Remove(tmpOut)

	compileCmd := exec.Command(
		"xcrun", "--sdk", "iphonesimulator", "clang",
		"-target", "arm64-apple-ios17.0-simulator",
		"-O2", "-dynamiclib", "-fobjc-arc",
		"-framework", "Foundation",
		"-framework", "UIKit",
		"-framework", "QuartzCore",
		"-Wl,-U,_AGGraphCreate",
		"-Wl,-U,_AGGraphCreateShared",
		"-Wl,-U,_AGGraphInvalidate",
		"-o", tmpOut,
		srcPath,
	)
	if out, err := compileCmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("compile ios-hot-reload.dylib failed: %w: %s", err, strings.TrimSpace(string(out)))
	}

	signCmd := exec.Command("codesign", "-s", "-", "--force", tmpOut)
	if out, err := signCmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("codesign ios-hot-reload.dylib failed: %w: %s", err, strings.TrimSpace(string(out)))
	}

	if err := os.Rename(tmpOut, outPath); err != nil {
		if info, statErr := os.Stat(outPath); statErr == nil && info.Mode().IsRegular() && info.Size() > 0 {
			return outPath, nil
		}
		return "", fmt.Errorf("move ios-hot-reload.dylib into cache: %w", err)
	}
	return outPath, nil
}

// allocateHotReloadPort binds an ephemeral localhost TCP port and returns the port number.
func allocateHotReloadPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok || addr.Port <= 0 {
		return 0, errors.New("failed to determine allocated TCP port")
	}
	return addr.Port, nil
}

func dialHotReloadAgent(addr string, timeout time.Duration) (net.Conn, error) {
	// Cold app launches on iOS 26/27 Simulator can take ~1.5-2.5s after `simctl launch`
	// returns before dyld finishes loading frameworks and runs mote_hot_reload_init().
	deadline := time.Now().Add(3500 * time.Millisecond)
	if rem := time.Now().Add(timeout); rem.Before(deadline) {
		deadline = rem
	}
	for {
		conn, err := net.DialTimeout("tcp", addr, timeout)
		if err == nil {
			if tc, ok := conn.(*net.TCPConn); ok {
				_ = tc.SetNoDelay(true)
				_ = tc.SetKeepAlive(true)
			}
			return conn, nil
		}
		if !strings.Contains(err.Error(), "connection refused") || time.Now().After(deadline) {
			return nil, err
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// waitHotReloadAgentReady waits briefly after `simctl launch` for the injected
// ios-hot-reload.dylib server to bind its localhost TCP port and warms the
// persistent pooled socket so Edit #1 incurs zero cold-boot wait.
func waitHotReloadAgentReady(port int, maxWait time.Duration) {
	if port <= 0 || maxWait <= 0 {
		return
	}
	deadline := time.Now().Add(maxWait)
	for time.Now().Before(deadline) {
		rem := time.Until(deadline)
		if rem > 500*time.Millisecond {
			rem = 500 * time.Millisecond
		}
		if _, apiErr := sendHotReloadRawLine(port, "PING\n", rem); apiErr == nil {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func sendHotReloadCommand(port int, patchPath, token string, timeout time.Duration) (hotReloadAgentResponse, *ApiError) {
	cmdLine := fmt.Sprintf("LOAD %s auto\n", patchPath)
	if token != "" {
		cmdLine = fmt.Sprintf("LOAD %s auto %s\n", patchPath, token)
	}
	return sendHotReloadRawLine(port, cmdLine, timeout)
}

func sendHotReloadRawLine(port int, cmdLine string, timeout time.Duration) (hotReloadAgentResponse, *ApiError) {
	if port <= 0 {
		return hotReloadAgentResponse{}, NewApiError(400, "HOT_RELOAD_NOT_ENABLED", "Hot reload is not enabled for this session. Launch the app with hotReload: true first.", nil)
	}
	if timeout <= 0 {
		timeout = hotReloadDialTimeout
	}
	if !strings.HasSuffix(cmdLine, "\n") {
		cmdLine += "\n"
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)

	slot := getOrCreateHotReloadConnSlot(port)
	slot.mu.Lock()
	defer slot.mu.Unlock()

	var line string
	var ioErr error
	for attempt := 0; attempt < 2; attempt++ {
		if slot.conn == nil {
			conn, dialErr := dialHotReloadAgent(addr, timeout)
			if dialErr != nil {
				return hotReloadAgentResponse{}, NewApiError(500, "HOT_RELOAD_FAILED", fmt.Sprintf("Failed to connect to hot reload agent at %s: %v", addr, dialErr), nil)
			}
			slot.conn = conn
			slot.reader = bufio.NewReader(conn)
		}

		_ = slot.conn.SetDeadline(time.Now().Add(timeout))
		if _, wErr := io.WriteString(slot.conn, cmdLine); wErr != nil {
			_ = slot.conn.Close()
			slot.conn = nil
			slot.reader = nil
			ioErr = fmt.Errorf("Failed to send LOAD command: %v", wErr)
			continue
		}

		readLine, rErr := slot.reader.ReadString('\n')
		trimmed := strings.TrimSpace(readLine)
		if (rErr != nil && !errors.Is(rErr, io.EOF)) || (errors.Is(rErr, io.EOF) && trimmed == "") {
			_ = slot.conn.Close()
			slot.conn = nil
			slot.reader = nil
			if rErr != nil {
				ioErr = fmt.Errorf("Failed to read hot reload response: %v", rErr)
			} else {
				ioErr = errors.New("Hot reload agent returned an empty response.")
			}
			if attempt == 0 {
				continue
			}
			break
		}
		if errors.Is(rErr, io.EOF) {
			_ = slot.conn.Close()
			slot.conn = nil
			slot.reader = nil
		}
		line = trimmed
		ioErr = nil
		break
	}

	if ioErr != nil {
		return hotReloadAgentResponse{}, NewApiError(500, "HOT_RELOAD_FAILED", ioErr.Error(), nil)
	}
	if line == "" {
		return hotReloadAgentResponse{}, NewApiError(500, "HOT_RELOAD_FAILED", "Hot reload agent returned an empty response.", nil)
	}
	var resp hotReloadAgentResponse
	if err := json.Unmarshal([]byte(line), &resp); err != nil {
		return hotReloadAgentResponse{}, NewApiError(500, "HOT_RELOAD_FAILED", fmt.Sprintf("Invalid JSON from hot reload agent: %v", err), nil)
	}
	if !resp.OK {
		msg := resp.Error
		if msg == "" {
			msg = "hot reload failed"
		}
		return resp, NewApiError(500, "HOT_RELOAD_FAILED", msg, nil)
	}
	return resp, nil
}

// extractTarGzOverlay safely extracts a .tar.gz overlay on top of destDir,
// preventing any path traversal outside destDir.
func extractTarGzOverlay(archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open overlay archive: %w", err)
	}
	defer f.Close()

	gzr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("open gzip overlay: %w", err)
	}
	defer gzr.Close()

	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return fmt.Errorf("resolve dest dir: %w", err)
	}
	absDest = filepath.Clean(absDest)
	destPrefix := absDest + string(os.PathSeparator)

	tr := tar.NewReader(gzr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read tar entry: %w", err)
		}

		rawName := strings.ReplaceAll(hdr.Name, "\\", "/")
		if strings.HasPrefix(rawName, "/") {
			return fmt.Errorf("path traversal rejected (absolute path): %q", hdr.Name)
		}
		cleanRel := filepath.Clean(rawName)
		if cleanRel == "." {
			continue
		}
		if cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(os.PathSeparator)) {
			return fmt.Errorf("path traversal rejected: %q", hdr.Name)
		}
		targetPath := filepath.Clean(filepath.Join(absDest, cleanRel))
		if !strings.HasPrefix(targetPath, destPrefix) {
			return fmt.Errorf("path traversal rejected: %q", hdr.Name)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			mode := os.FileMode(hdr.Mode) & 0o777
			if mode == 0 {
				mode = 0o755
			}
			if err := os.MkdirAll(targetPath, mode); err != nil {
				return fmt.Errorf("mkdir %q: %w", cleanRel, err)
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
				return fmt.Errorf("mkdir parent for %q: %w", cleanRel, err)
			}
			// Remove existing entry so overwriting a symlink or read-only file succeeds.
			_ = os.Remove(targetPath)
			mode := os.FileMode(hdr.Mode) & 0o777
			if mode == 0 {
				mode = 0o644
			}
			out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return fmt.Errorf("create %q: %w", cleanRel, err)
			}
			if _, err := io.Copy(out, tr); err != nil {
				_ = out.Close()
				return fmt.Errorf("write %q: %w", cleanRel, err)
			}
			if err := out.Close(); err != nil {
				return fmt.Errorf("close %q: %w", cleanRel, err)
			}
		case tar.TypeSymlink:
			linkTarget := strings.ReplaceAll(hdr.Linkname, "\\", "/")
			if filepath.IsAbs(linkTarget) || strings.HasPrefix(linkTarget, "/") {
				return fmt.Errorf("symlink traversal rejected (absolute target): %q -> %q", hdr.Name, hdr.Linkname)
			}
			resolvedTarget := filepath.Clean(filepath.Join(filepath.Dir(targetPath), linkTarget))
			if resolvedTarget != absDest && !strings.HasPrefix(resolvedTarget, destPrefix) {
				return fmt.Errorf("symlink traversal rejected: %q -> %q", hdr.Name, hdr.Linkname)
			}
			if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
				return fmt.Errorf("mkdir parent for symlink %q: %w", cleanRel, err)
			}
			_ = os.Remove(targetPath)
			if err := os.Symlink(hdr.Linkname, targetPath); err != nil {
				return fmt.Errorf("symlink %q: %w", cleanRel, err)
			}
		}
	}
	return nil
}

// copyDirRecursive copies a directory tree preserving regular files, directories, modes, and symlinks.
func copyDirRecursive(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(target, dst)
	}
	if !info.IsDir() {
		if err := copyFile(src, dst); err != nil {
			return err
		}
		return os.Chmod(dst, info.Mode()&0o777)
	}
	if err := os.MkdirAll(dst, info.Mode()&0o777); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := copyDirRecursive(filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func cleanupHotReloadSessionDirs(hotReloadDir, lastAppDir string) {
	if hotReloadDir != "" {
		_ = os.RemoveAll(hotReloadDir)
	}
	cleanupLastAppDir(lastAppDir)
}

func cleanupLastAppDir(lastAppDir string) {
	if lastAppDir == "" {
		return
	}
	parent := filepath.Dir(lastAppDir)
	if strings.HasPrefix(filepath.Base(parent), "mote-app-base-") {
		_ = os.RemoveAll(parent)
		return
	}
	_ = os.RemoveAll(lastAppDir)
}

func (s *SessionManager) PrepareHotReloadLaunch(id string) (string, int, *ApiError) {
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return "", 0, notFoundSession(id)
	}
	if record.state.platform != "ios" {
		s.mu.Unlock()
		return "", 0, NewApiError(400, "HOT_RELOAD_UNSUPPORTED", "Hot reload is only supported for iOS Simulator sessions.", nil)
	}
	existingPort := record.state.hotReloadPort
	existingDir := record.state.hotReloadDir
	s.mu.Unlock()

	dylibPath, err := ensureIosHotReloadDylib("")
	if err != nil {
		return "", 0, NewApiError(500, "HOT_RELOAD_BUILD_FAILED", fmt.Sprintf("Failed to prepare ios-hot-reload.dylib: %v", err), nil)
	}

	// Always allocate a fresh ephemeral port on each app launch so a newly
	// respawned process never races with kernel socket teardown of the prior PID.
	if existingPort > 0 {
		closePooledHotReloadConn(existingPort)
	}
	port, err := allocateHotReloadPort()
	if err != nil {
		return "", 0, NewApiError(500, "HOT_RELOAD_FAILED", fmt.Sprintf("Failed to allocate hot reload port: %v", err), nil)
	}
	dir := existingDir
	if dir == "" {
		dir, err = os.MkdirTemp("", "mote-hot-reload-")
		if err != nil {
			return "", 0, NewApiError(500, "INTERNAL_ERROR", fmt.Sprintf("Failed to create hot reload patch dir: %v", err), nil)
		}
	}

	s.mu.Lock()
	if rec := s.records[id]; rec != nil {
		rec.state.hotReloadPort = port
		rec.state.hotReloadDir = dir
	}
	s.mu.Unlock()

	return dylibPath, port, nil
}

func (s *SessionManager) SetSessionLastApp(id, appDir, bundleID string) {
	var oldDir string
	s.mu.Lock()
	if rec := s.records[id]; rec != nil {
		if rec.state.lastAppDir != "" && rec.state.lastAppDir != appDir {
			oldDir = rec.state.lastAppDir
		}
		rec.state.lastAppDir = appDir
		if bundleID != "" {
			rec.state.lastAppBundleID = bundleID
		}
	}
	s.mu.Unlock()
	if oldDir != "" {
		cleanupLastAppDir(oldDir)
	}
}

func (s *SessionManager) GetSessionLastApp(id string) (string, string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.records[id]
	if rec == nil || rec.state.lastAppDir == "" {
		return "", "", false
	}
	return rec.state.lastAppDir, rec.state.lastAppBundleID, true
}

func (s *SessionManager) HotReload(id string, patchData []byte, rawFilename string) (*HotReloadResult, *ApiError) {
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	if record.state.status != "running" && record.state.status != "idle" {
		status := record.state.status
		s.mu.Unlock()
		return nil, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", id, status), nil)
	}
	if record.state.platform != "ios" {
		s.mu.Unlock()
		return nil, NewApiError(400, "HOT_RELOAD_UNSUPPORTED", "Hot reload is only supported for iOS Simulator sessions.", nil)
	}
	port := record.state.hotReloadPort
	if port <= 0 {
		s.mu.Unlock()
		return nil, NewApiError(400, "HOT_RELOAD_NOT_ENABLED", "Hot reload is not enabled for this session. Launch the app with hotReload: true first.", nil)
	}
	dir := record.state.hotReloadDir
	if dir == "" {
		var err error
		dir, err = os.MkdirTemp("", "mote-hot-reload-")
		if err != nil {
			s.mu.Unlock()
			return nil, NewApiError(500, "INTERNAL_ERROR", err.Error(), nil)
		}
		record.state.hotReloadDir = dir
	}
	record.state.hotReloadPatchSeq++
	seq := record.state.hotReloadPatchSeq
	s.mu.Unlock()

	filename := strings.TrimSpace(rawFilename)
	if filename != "" {
		filename = SanitizeFilename(filename, "ios")
	}
	if filename == "" {
		filename = fmt.Sprintf("patch_%d.dylib", seq)
	}
	patchPath := filepath.Join(dir, filename)
	if err := os.WriteFile(patchPath, patchData, 0o755); err != nil {
		return nil, NewApiError(500, "INTERNAL_ERROR", fmt.Sprintf("Failed to write patch dylib: %v", err), nil)
	}

	resp, apiErr := sendHotReloadCommand(port, patchPath, "", hotReloadDialTimeout)
	if apiErr != nil {
		return nil, apiErr
	}

	return &HotReloadResult{
		OK:           true,
		SessionID:    id,
		PatchPath:    patchPath,
		ReboundCount: resp.ReboundCount,
		DlopenMs:     resp.DlopenMs,
		RebindMs:     resp.RebindMs,
		RedrawMs:     resp.RedrawMs,
		TotalMs:      resp.TotalMs,
		PID:          resp.PID,
	}, nil
}

func (s *daemonServer) handleHotReload(w http.ResponseWriter, r *http.Request, sessionID string) {
	if r.Body == nil {
		writeAPIError(w, NewApiError(400, "EMPTY_PATCH", "Patch dylib body is empty.", nil), s.cors)
		return
	}
	if strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		var litReq HotReloadLiteralRequest
		dec := json.NewDecoder(io.LimitReader(r.Body, 4*1024*1024))
		if err := dec.Decode(&litReq); err != nil {
			writeAPIError(w, NewApiError(400, "INVALID_REQUEST", fmt.Sprintf("Invalid literal patch JSON: %v", err), nil), s.cors)
			return
		}
		res, apiErr := s.manager.HotReloadLiteral(sessionID, litReq)
		if apiErr != nil {
			writeAPIError(w, apiErr, s.cors)
			return
		}
		writeJSONResponse(w, 200, res, s.cors)
		return
	}
	var bodyReader io.Reader = r.Body
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Content-Encoding")), "gzip") {
		gzr, gzErr := gzip.NewReader(r.Body)
		if gzErr != nil {
			writeAPIError(w, NewApiError(400, "INVALID_REQUEST", fmt.Sprintf("Invalid gzip patch body: %v", gzErr), nil), s.cors)
			return
		}
		defer gzr.Close()
		bodyReader = gzr
	}
	data, err := io.ReadAll(io.LimitReader(bodyReader, MaxHotReloadPatchBytes+1))
	if err != nil {
		writeAPIError(w, NewApiError(400, "INVALID_REQUEST", fmt.Sprintf("Failed to read patch body: %v", err), nil), s.cors)
		return
	}
	if int64(len(data)) > MaxHotReloadPatchBytes {
		writeAPIError(w, NewApiError(413, "PAYLOAD_TOO_LARGE", fmt.Sprintf("Patch dylib exceeds maximum size (%d bytes).", MaxHotReloadPatchBytes), nil), s.cors)
		return
	}
	if len(data) == 0 {
		writeAPIError(w, NewApiError(400, "EMPTY_PATCH", "Patch dylib body is empty.", nil), s.cors)
		return
	}
	result, apiErr := s.manager.HotReload(sessionID, data, r.Header.Get("X-Filename"))
	if apiErr != nil {
		writeAPIError(w, apiErr, s.cors)
		return
	}
	writeJSONResponse(w, 200, result, s.cors)
}

func (s *SessionManager) HotReloadLiteral(id string, req HotReloadLiteralRequest) (*HotReloadResult, *ApiError) {
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	if record.state.status != "running" && record.state.status != "idle" {
		status := record.state.status
		s.mu.Unlock()
		return nil, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", id, status), nil)
	}
	if record.state.platform != "ios" {
		s.mu.Unlock()
		return nil, NewApiError(400, "HOT_RELOAD_UNSUPPORTED", "Hot reload is only supported for iOS Simulator sessions.", nil)
	}
	port := record.state.hotReloadPort
	s.mu.Unlock()

	if port <= 0 {
		return nil, NewApiError(400, "HOT_RELOAD_NOT_ENABLED", "Hot reload is not enabled for this session. Launch the app with hotReload: true first.", nil)
	}
	if strings.TrimSpace(req.FileKey) == "" {
		return nil, NewApiError(400, "INVALID_REQUEST", "fileKey is required for literal hot reload.", nil)
	}
	encoded, err := json.Marshal(req)
	if err != nil {
		return nil, NewApiError(400, "INVALID_REQUEST", fmt.Sprintf("Failed to encode literal patch: %v", err), nil)
	}
	resp, apiErr := sendHotReloadRawLine(port, "STRPATCH "+string(encoded)+"\n", hotReloadDialTimeout)
	if apiErr != nil {
		return nil, apiErr
	}
	return &HotReloadResult{
		OK:           true,
		SessionID:    id,
		FastPath:     "literal",
		ReboundCount: resp.ReboundCount,
		DlopenMs:     resp.DlopenMs,
		RebindMs:     resp.RebindMs,
		RedrawMs:     resp.RedrawMs,
		TotalMs:      resp.TotalMs,
		PID:          resp.PID,
	}, nil
}

type hotReloadWSHeader struct {
	Type         string                        `json:"type"`
	Filename     string                        `json:"filename,omitempty"`
	Encoding     string                        `json:"encoding,omitempty"`
	FileKey      string                        `json:"fileKey,omitempty"`
	Symbols      []string                      `json:"symbols,omitempty"`
	Replacements []HotReloadLiteralReplacement `json:"replacements,omitempty"`
}

func (s *daemonServer) handleHotReloadWS(w http.ResponseWriter, r *http.Request, sessionID string) {
	session, err := s.manager.GetSession(sessionID)
	if err != nil {
		writeAPIError(w, err, s.cors)
		return
	}
	if session.Platform != "ios" {
		writeAPIError(w, NewApiError(400, "HOT_RELOAD_UNSUPPORTED", "Hot reload is only supported for iOS Simulator sessions.", nil), s.cors)
		return
	}

	ws, upErr := upgradeWebSocket(w, r)
	if upErr != nil {
		return
	}
	defer ws.closeConn()

	writeWSReply := func(payload any) error {
		encoded, mErr := json.Marshal(payload)
		if mErr != nil {
			return mErr
		}
		return ws.writeFrame(wsOpcodeText, encoded)
	}
	writeWSError := func(apiErr *ApiError) error {
		return writeWSReply(map[string]any{
			"ok":     false,
			"status": apiErr.Status,
			"code":   apiErr.Code,
			"error":  apiErr.Message,
		})
	}

	for {
		opcode, msg, readErr := ws.readMessage()
		if readErr != nil {
			return
		}
		switch opcode {
		case wsOpcodeText:
			var hdr hotReloadWSHeader
			if uErr := json.Unmarshal(msg, &hdr); uErr != nil {
				_ = writeWSError(NewApiError(400, "INVALID_REQUEST", fmt.Sprintf("Invalid JSON frame: %v", uErr), nil))
				continue
			}
			switch strings.ToLower(strings.TrimSpace(hdr.Type)) {
			case "ping":
				_ = writeWSReply(map[string]any{"ok": true, "type": "pong"})
			case "strpatch", "literal":
				res, apiErr := s.manager.HotReloadLiteral(sessionID, HotReloadLiteralRequest{
					FileKey:      hdr.FileKey,
					Symbols:      hdr.Symbols,
					Replacements: hdr.Replacements,
				})
				if apiErr != nil {
					_ = writeWSError(apiErr)
					continue
				}
				_ = writeWSReply(res)
			default:
				_ = writeWSError(NewApiError(400, "INVALID_REQUEST", fmt.Sprintf("Unsupported hot-reload text frame type %q.", hdr.Type), nil))
			}

		case wsOpcodeBinary:
			// Binary frame format: "<single-line-json-header>\n<raw-or-gzipped-dylib-bytes>"
			nlIdx := bytes.IndexByte(msg, '\n')
			if nlIdx <= 0 {
				_ = writeWSError(NewApiError(400, "INVALID_REQUEST", "Binary hot-reload frame missing JSON header newline.", nil))
				continue
			}
			var hdr hotReloadWSHeader
			if uErr := json.Unmarshal(msg[:nlIdx], &hdr); uErr != nil {
				_ = writeWSError(NewApiError(400, "INVALID_REQUEST", fmt.Sprintf("Invalid binary frame header: %v", uErr), nil))
				continue
			}
			bodyBytes := msg[nlIdx+1:]
			if strings.EqualFold(strings.TrimSpace(hdr.Encoding), "gzip") {
				gzr, gzErr := gzip.NewReader(bytes.NewReader(bodyBytes))
				if gzErr != nil {
					_ = writeWSError(NewApiError(400, "INVALID_REQUEST", fmt.Sprintf("Invalid gzip dylib payload: %v", gzErr), nil))
					continue
				}
				decompressed, dErr := io.ReadAll(io.LimitReader(gzr, MaxHotReloadPatchBytes+1))
				_ = gzr.Close()
				if dErr != nil {
					_ = writeWSError(NewApiError(400, "INVALID_REQUEST", fmt.Sprintf("Failed to decompress dylib payload: %v", dErr), nil))
					continue
				}
				bodyBytes = decompressed
			}
			if int64(len(bodyBytes)) > MaxHotReloadPatchBytes {
				_ = writeWSError(NewApiError(413, "PAYLOAD_TOO_LARGE", "Patch dylib exceeds maximum size.", nil))
				continue
			}
			if len(bodyBytes) == 0 {
				_ = writeWSError(NewApiError(400, "EMPTY_PATCH", "Patch dylib body is empty.", nil))
				continue
			}
			res, apiErr := s.manager.HotReload(sessionID, bodyBytes, hdr.Filename)
			if apiErr != nil {
				_ = writeWSError(apiErr)
				continue
			}
			_ = writeWSReply(res)
		}
	}
}
