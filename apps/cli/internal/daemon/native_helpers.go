package daemon

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

//go:embed native/*.m native/ios-window-capture.swift
var nativeSources embed.FS

type helperSpec struct {
	sourceName string
	prefix     string
	compiler   string
	flags      []string
	mu         sync.Mutex
	cached     string
	resolved   bool
}

var (
	iosAxHelperSpec = &helperSpec{
		sourceName: "native/ios-ax-tree.m",
		prefix:     "mote-ios-ax-tree",
		flags: []string{
			"-O2", "-fobjc-arc",
			"-framework", "Foundation",
			"-framework", "CoreGraphics",
		},
	}
	iosHidHelperSpec = &helperSpec{
		sourceName: "native/ios-hid-input.m",
		prefix:     "mote-ios-hid-input",
		flags: []string{
			"-O2", "-fobjc-arc",
			"-framework", "Foundation",
			"-framework", "CoreGraphics",
		},
	}
	iosDeviceControlHelperSpec = &helperSpec{
		sourceName: "native/ios-device-control.m",
		prefix:     "mote-ios-device-control",
		flags: []string{
			"-O2", "-fobjc-arc",
			"-framework", "Foundation",
			"-framework", "IOKit",
		},
	}
	iosOcrHelperSpec = &helperSpec{
		sourceName: "native/ios-ocr.m",
		prefix:     "mote-ios-ocr",
		flags: []string{
			"-O2", "-fobjc-arc",
			"-framework", "Foundation",
			"-framework", "Vision",
			"-framework", "ImageIO",
		},
	}
	iosScreenshotHelperSpec = &helperSpec{
		sourceName: "native/ios-screenshot.m",
		prefix:     "mote-ios-screenshot",
		flags: []string{
			"-O3", "-fobjc-arc",
			"-framework", "Foundation",
			"-framework", "CoreGraphics",
			"-framework", "ImageIO",
			"-framework", "IOSurface",
			"-framework", "CoreImage",
			"-lz",
		},
	}
	iosFrameCaptureHelperSpec = &helperSpec{
		sourceName: "native/ios-frame-capture.m",
		prefix:     "mote-ios-frame-capture",
		flags: []string{
			"-O2", "-fobjc-arc",
			"-framework", "Foundation",
			"-framework", "CoreGraphics",
			"-framework", "ImageIO",
			"-framework", "IOSurface",
		},
	}
	iosDriverHelperSpec = &helperSpec{
		sourceName: "native/ios-driver.m",
		prefix:     "mote-ios-driver",
		flags: []string{
			"-O2", "-fobjc-arc",
			"-framework", "Foundation",
			"-framework", "CoreGraphics",
			"-framework", "ImageIO",
			"-framework", "IOSurface",
		},
	}
	iosVideoHelperSpec = &helperSpec{
		sourceName: "native/ios-video-stream.m",
		prefix:     "mote-ios-video-stream",
		flags: []string{
			"-O2", "-fobjc-arc",
			"-framework", "Foundation",
			"-framework", "CoreGraphics",
			"-framework", "IOSurface",
			"-framework", "CoreVideo",
			"-framework", "CoreMedia",
			"-framework", "VideoToolbox",
		},
	}
	iosWindowCaptureHelperSpec = &helperSpec{
		sourceName: "native/ios-window-capture.swift",
		prefix:     "mote-ios-window-capture",
		compiler:   "swiftc",
		flags: []string{
			"-O",
			"-framework", "ScreenCaptureKit",
			"-framework", "CoreGraphics",
			"-framework", "ImageIO",
			"-framework", "Foundation",
		},
	}
)

// Test hooks (overridable from package tests).
var (
	nativeHelperCacheDirOverride string
	nativeHelperCompilerOverride string
)

// allHelperSpecs lists every embedded helper so the cache pruner can tell which
// compiled binaries are still current.
func allHelperSpecs() []*helperSpec {
	return []*helperSpec{
		iosAxHelperSpec, iosHidHelperSpec, iosDeviceControlHelperSpec, iosOcrHelperSpec,
		iosScreenshotHelperSpec, iosFrameCaptureHelperSpec, iosDriverHelperSpec,
		iosVideoHelperSpec, iosWindowCaptureHelperSpec,
	}
}

// currentHash returns the cache key (sha256 of the embedded source) for s.
func (s *helperSpec) currentHash() string {
	source, err := nativeSources.ReadFile(s.sourceName)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(source)
	return hex.EncodeToString(sum[:])
}

func (s *helperSpec) ensure() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.resolved {
		return s.cached
	}
	s.resolved = true
	source, err := nativeSources.ReadFile(s.sourceName)
	if err != nil {
		s.cached = ""
		return ""
	}
	hashSum := sha256.Sum256(source)
	hash := hex.EncodeToString(hashSum[:])
	cacheDir := nativeHelperCacheDirOverride
	if cacheDir == "" {
		if home, homeErr := os.UserHomeDir(); homeErr == nil && strings.TrimSpace(home) != "" {
			cacheDir = filepath.Join(home, ".cache", "mote", "native")
		} else {
			cacheDir = os.TempDir()
		}
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		cacheDir = os.TempDir()
		_ = os.MkdirAll(cacheDir, 0o755)
	}
	binPath := filepath.Join(cacheDir, hash)
	if isExecutableFile(binPath) {
		s.cached = binPath
		return binPath
	}
	sourceExt := filepath.Ext(s.sourceName)
	if sourceExt == "" {
		sourceExt = ".m"
	}
	sourcePath := filepath.Join(cacheDir, hash+sourceExt)
	if err := os.WriteFile(sourcePath, source, 0o600); err != nil {
		s.cached = ""
		return ""
	}
	compiler := nativeHelperCompilerOverride
	if compiler == "" {
		compiler = s.compiler
	}
	if compiler == "" {
		compiler = "clang"
	}
	tmpBin := fmt.Sprintf("%s.%d.%s", binPath, os.Getpid(), randomHex(3))
	args := append(append([]string{}, s.flags...), sourcePath, "-o", tmpBin)
	cmd := exec.Command(compiler, args...)
	if out, err := cmd.CombinedOutput(); err != nil || !isExecutableFile(tmpBin) {
		_ = os.Remove(tmpBin)
		msg := strings.TrimSpace(string(out))
		if len(msg) > 600 {
			msg = msg[:600] + "..."
		}
		if msg != "" {
			fmt.Fprintf(os.Stderr, "[mote] failed to compile native helper %s (%s): %v: %s\n", s.sourceName, compiler, err, msg)
		} else {
			fmt.Fprintf(os.Stderr, "[mote] failed to compile native helper %s (%s): %v\n", s.sourceName, compiler, err)
		}
		s.cached = ""
		return ""
	}
	if err := os.Rename(tmpBin, binPath); err != nil {
		if !isExecutableFile(binPath) {
			s.cached = ""
			return ""
		}
		_ = os.Remove(tmpBin)
	}
	s.cached = binPath
	return binPath
}

// EnsureIosAxHelper compiles and caches native/ios-ax-tree.m on macOS.
func EnsureIosAxHelper() string { return iosAxHelperSpec.ensure() }

// EnsureIosHidHelper compiles and caches native/ios-hid-input.m on macOS.
func EnsureIosHidHelper() string { return iosHidHelperSpec.ensure() }

// EnsureIosDeviceControlHelper compiles and caches native/ios-device-control.m on macOS.
func EnsureIosDeviceControlHelper() string { return iosDeviceControlHelperSpec.ensure() }

// EnsureIosOcrHelper compiles and caches native/ios-ocr.m on macOS.
func EnsureIosOcrHelper() string { return iosOcrHelperSpec.ensure() }

// EnsureIosScreenshotHelper compiles and caches native/ios-screenshot.m on macOS.
func EnsureIosScreenshotHelper() string { return iosScreenshotHelperSpec.ensure() }

// EnsureIosFrameCaptureHelper compiles and caches native/ios-frame-capture.m on macOS.
func EnsureIosFrameCaptureHelper() string { return iosFrameCaptureHelperSpec.ensure() }

// EnsureIosDriverHelper compiles and caches native/ios-driver.m on macOS.
func EnsureIosDriverHelper() string { return iosDriverHelperSpec.ensure() }

// EnsureIosVideoHelper compiles and caches native/ios-video-stream.m on macOS.
func EnsureIosVideoHelper() string { return iosVideoHelperSpec.ensure() }

// EnsureIosWindowCaptureHelper compiles and caches native/ios-window-capture.swift on macOS.
func EnsureIosWindowCaptureHelper() string { return iosWindowCaptureHelperSpec.ensure() }

var precompileNativeHelpersFn = PrecompileNativeHelpers

// PrecompileNativeHelpers compiles and caches all native macOS helpers in parallel
// so the first user command does not pay clang/swiftc compilation latency.
// It is a no-op on non-darwin platforms.
func PrecompileNativeHelpers() {
	precompileNativeHelpersForOS(
		runtime.GOOS,
		EnsureIosDriverHelper,
		EnsureIosFrameCaptureHelper,
		EnsureIosScreenshotHelper,
		EnsureIosVideoHelper,
		EnsureIosAxHelper,
		EnsureIosHidHelper,
		EnsureIosDeviceControlHelper,
		EnsureIosWindowCaptureHelper,
	)
}

func precompileNativeHelpersForOS(goos string, helpers ...func() string) {
	if goos != "darwin" || len(helpers) == 0 {
		return
	}
	var wg sync.WaitGroup
	for _, ensure := range helpers {
		if ensure == nil {
			continue
		}
		wg.Add(1)
		go func(fn func() string) {
			defer wg.Done()
			_ = fn()
		}(ensure)
	}
	wg.Wait()
}

// managedProcess wraps an exec.Cmd with clean SIGTERM -> SIGKILL teardown.
// It deliberately tracks OS-level exit rather than child.killed flags so a
// prior SIGUSR1 (keyframe request) never suppresses the follow-up SIGKILL.
type managedProcess struct {
	cmd    *exec.Cmd
	done   chan struct{}
	exited atomic.Bool
}

func startManagedProcess(cmd *exec.Cmd) (*managedProcess, error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &managedProcess{cmd: cmd, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		p.exited.Store(true)
		close(p.done)
	}()
	return p, nil
}

func (p *managedProcess) Exited() bool {
	return p == nil || p.exited.Load()
}

func (p *managedProcess) Done() <-chan struct{} {
	if p == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return p.done
}

func (p *managedProcess) Signal(sig syscall.Signal) bool {
	if p == nil || p.cmd == nil || p.cmd.Process == nil || p.Exited() {
		return false
	}
	if err := p.cmd.Process.Signal(sig); err != nil {
		return false
	}
	return true
}

// Terminate sends SIGTERM, then SIGKILL after 1 second if still running.
func (p *managedProcess) Terminate() {
	if p == nil || p.Exited() {
		return
	}
	_ = p.Signal(syscall.SIGTERM)
	go func() {
		timer := time.NewTimer(time.Second)
		defer timer.Stop()
		select {
		case <-p.done:
		case <-timer.C:
			if !p.Exited() {
				_ = p.Signal(syscall.SIGKILL)
			}
		}
	}()
}

func (p *managedProcess) Kill() {
	if p == nil || p.Exited() {
		return
	}
	_ = p.Signal(syscall.SIGKILL)
}

func stopAllProcesses(processes ...*managedProcess) {
	for _, p := range processes {
		if p != nil {
			p.Terminate()
		}
	}
}

func envHasValue(key, value string) bool {
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, key+"=") {
			return entry == key+"="+value
		}
	}
	return false
}
