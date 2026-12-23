package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const MaxAppArtifactBytes int64 = 1024 * 1024 * 1024 // 1 GiB

const (
	downloadTimeoutMs       = 30 * 60_000
	extractTimeoutMs        = 120_000
	installTimeoutMs        = 180_000
	grantPermissionsTimeout = 15_000
	launchTimeoutMs         = 30_000
	cacheMetaFile           = "meta.json"
)

var AndroidDefaultRuntimePermissions = []string{
	"android.permission.POST_NOTIFICATIONS",
	"android.permission.ACCESS_FINE_LOCATION",
	"android.permission.ACCESS_COARSE_LOCATION",
	"android.permission.CAMERA",
	"android.permission.RECORD_AUDIO",
	"android.permission.READ_MEDIA_IMAGES",
	"android.permission.READ_MEDIA_VIDEO",
	"android.permission.READ_EXTERNAL_STORAGE",
	"android.permission.WRITE_EXTERNAL_STORAGE",
}

type InstallAppFromFileOptions struct {
	Platform         string
	UDID             string
	Serial           string
	FilePath         string
	Filename         string
	Launch           bool
	GrantPermissions *bool
	HotReloadDylib   string
	HotReloadPort    int
	KeepAppDir       bool
	OnAppDirKept     func(appDir, bundleID string)
	Runner           CommandRunner
	AdbBin           string
	OnProgress       InstallProgressFunc
}

type InstallAppFromUrlOptions struct {
	Platform         string
	UDID             string
	Serial           string
	URL              string
	Launch           bool
	GrantPermissions *bool
	CacheDir         string
	Runner           CommandRunner
	AdbBin           string
	HTTPClient       *http.Client
	MaxBytes         int64
	OnProgress       InstallProgressFunc
	CheckInstalled   func(artifactPath string) (bundleID string, permissionsGranted bool, hit bool)
	RecordInstalled  func(artifactPath, bundleID string, permissionsGranted bool)
}

type cachedBuildMeta struct {
	URL             string `json:"url"`
	Platform        string `json:"platform"`
	ArtifactRelPath string `json:"artifactRelPath"`
	BundleID        string `json:"bundleId,omitempty"`
	CachedAt        string `json:"cachedAt"`
}

type resolvedCachedBuild struct {
	ArtifactPath string
	BundleID     string
}

type downloadResult struct {
	FilePath   string
	Filename   string
	Size       int64
	TotalBytes int64
}

func DefaultBuildCacheDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "."
	}
	return filepath.Join(home, ".cache", "mote", "builds")
}

func BuildCacheHashForURL(rawURL string) string {
	sum := sha256.Sum256([]byte(rawURL))
	return hex.EncodeToString(sum[:])
}

func BuildCacheEntryDir(cacheDir, rawURL string) string {
	return filepath.Join(cacheDir, BuildCacheHashForURL(rawURL))
}

var filenameCleanRegex = regexp.MustCompile(`[^A-Za-z0-9._-]`)

func SanitizeFilename(raw, platform string) string {
	fallback := "app.tar.gz"
	if platform == "android" {
		fallback = "app.apk"
	}
	if strings.TrimSpace(raw) == "" {
		return fallback
	}
	normalized := strings.ReplaceAll(raw, "\\", "/")
	base := filepath.Base(normalized)
	cleaned := filenameCleanRegex.ReplaceAllString(base, "_")
	cleaned = strings.TrimLeft(cleaned, ".")
	if cleaned == "" {
		return fallback
	}
	return cleaned
}

var contentDispositionUTF8Regex = regexp.MustCompile(`(?i)filename\*=UTF-8''([^;\r\n]+)`)
var contentDispositionQuotedRegex = regexp.MustCompile(`(?i)filename="([^"]+)"`)
var contentDispositionBareRegex = regexp.MustCompile(`(?i)filename=([^;\s]+)`)

func filenameFromContentDisposition(header string) string {
	if header == "" {
		return ""
	}
	if match := contentDispositionUTF8Regex.FindStringSubmatch(header); match != nil {
		if decoded, err := url.QueryUnescape(strings.TrimSpace(match[1])); err == nil {
			return decoded
		}
		return strings.TrimSpace(match[1])
	}
	if match := contentDispositionQuotedRegex.FindStringSubmatch(header); match != nil {
		return strings.TrimSpace(match[1])
	}
	if match := contentDispositionBareRegex.FindStringSubmatch(header); match != nil {
		return strings.TrimSpace(match[1])
	}
	return ""
}

func filenameFromURL(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	parts := strings.Split(parsed.Path, "/")
	for i := len(parts) - 1; i >= 0; i-- {
		if parts[i] == "" {
			continue
		}
		if decoded, err := url.PathUnescape(parts[i]); err == nil {
			return decoded
		}
		return parts[i]
	}
	return ""
}

var plistBundleIDRegex = regexp.MustCompile(`(?is)<key>\s*CFBundleIdentifier\s*</key>\s*<string>\s*([^<]+?)\s*</string>`)
var aaptPackageRegex = regexp.MustCompile(`(?i)package:\s+name='([^']+)'`)
var packageNameLineRegex = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z0-9_]+)+$`)

func ParsePlistBundleID(xml string) string {
	match := plistBundleIDRegex.FindStringSubmatch(xml)
	if match == nil {
		return ""
	}
	value := strings.TrimSpace(match[1])
	return value
}

func ParseAaptPackageName(output string) string {
	if match := aaptPackageRegex.FindStringSubmatch(output); match != nil {
		if value := strings.TrimSpace(match[1]); value != "" {
			return value
		}
	}
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if packageNameLineRegex.MatchString(line) {
			return line
		}
	}
	return ""
}

func parsePackageList(output string) map[string]bool {
	set := map[string]bool{}
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if strings.HasPrefix(line, "package:") {
			pkg := strings.TrimSpace(strings.TrimPrefix(line, "package:"))
			if pkg != "" {
				set[pkg] = true
			}
		}
	}
	return set
}

func FindExtractedApp(rootDir, ext string) string {
	lowerExt := strings.ToLower(ext)
	queue := []string{rootDir}
	for len(queue) > 0 {
		dir := queue[0]
		queue = queue[1:]
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		nextDirs := []string{}
		for _, entry := range entries {
			name := entry.Name()
			if name == "__MACOSX" || strings.HasPrefix(name, "._") {
				continue
			}
			fullPath := filepath.Join(dir, name)
			matchesExt := strings.HasSuffix(strings.ToLower(name), lowerExt)
			if ext == ".app" {
				if entry.IsDir() && matchesExt {
					return fullPath
				}
				if entry.IsDir() {
					nextDirs = append(nextDirs, fullPath)
				}
			} else {
				if !entry.IsDir() && matchesExt {
					return fullPath
				}
				if entry.IsDir() {
					nextDirs = append(nextDirs, fullPath)
				}
			}
		}
		queue = append(queue, nextDirs...)
	}
	return ""
}

func detectArchiveKind(filename string, magic []byte) string {
	lower := strings.ToLower(filename)
	if strings.HasSuffix(lower, ".apk") {
		return "apk"
	}
	if strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz") || strings.HasSuffix(lower, ".tar") {
		return "tar"
	}
	if strings.HasSuffix(lower, ".zip") {
		return "zip"
	}
	if len(magic) >= 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		return "tar"
	}
	if len(magic) >= 4 && magic[0] == 0x50 && magic[1] == 0x4b && magic[2] == 0x03 && magic[3] == 0x04 {
		return "zip"
	}
	return "unknown"
}

func readMagicBytes(path string) []byte {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	buf := make([]byte, 8)
	n, _ := file.Read(buf)
	if n <= 0 {
		return nil
	}
	return buf[:n]
}

func runnerOrDefault(runner CommandRunner) CommandRunner {
	if runner == nil {
		return NewExecCommandRunner()
	}
	return runner
}

func downloadUrlToFile(rawURL, destDir, platform string, options InstallAppFromUrlOptions) (downloadResult, *ApiError) {
	if _, err := validateHTTPURL(rawURL); err != nil {
		return downloadResult{}, NewApiError(400, "INVALID_URL", "Install URL must be a valid HTTP or HTTPS URL.", nil)
	}
	maxBytes := options.MaxBytes
	if maxBytes <= 0 {
		maxBytes = MaxAppArtifactBytes
	}
	client := options.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: time.Duration(downloadTimeoutMs) * time.Millisecond}
	}
	resp, err := client.Get(rawURL)
	if err != nil {
		return downloadResult{}, NewApiError(502, "DOWNLOAD_FAILED", fmt.Sprintf("Failed to download app from URL: %v", err), nil)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return downloadResult{}, NewApiError(502, "DOWNLOAD_FAILED", fmt.Sprintf("Failed to download app from URL (HTTP %d).", resp.StatusCode), nil)
	}
	if resp.ContentLength > maxBytes {
		return downloadResult{}, NewApiError(413, "PAYLOAD_TOO_LARGE", fmt.Sprintf("App artifact exceeds maximum size (%d bytes).", maxBytes), nil)
	}
	totalBytes := int64(0)
	if resp.ContentLength > 0 {
		totalBytes = resp.ContentLength
	}
	emitInstallProgress(options.OnProgress, "downloading", 0, totalBytes)
	inferred := filenameFromContentDisposition(resp.Header.Get("Content-Disposition"))
	if inferred == "" {
		finalURL := rawURL
		if resp.Request != nil && resp.Request.URL != nil {
			finalURL = resp.Request.URL.String()
		}
		inferred = filenameFromURL(finalURL)
	}
	filename := SanitizeFilename(inferred, platform)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return downloadResult{}, NewApiError(500, "INTERNAL_ERROR", err.Error(), nil)
	}
	filePath := filepath.Join(destDir, filename)
	out, err := os.Create(filePath)
	if err != nil {
		return downloadResult{}, NewApiError(500, "INTERNAL_ERROR", err.Error(), nil)
	}
	progressOut := &installProgressWriter{w: out, onProgress: options.OnProgress, totalBytes: totalBytes}
	written, copyErr := io.Copy(progressOut, io.LimitReader(resp.Body, maxBytes+1))
	emitInstallProgress(options.OnProgress, "downloading", written, totalBytes)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(filePath)
		return downloadResult{}, NewApiError(502, "DOWNLOAD_FAILED", fmt.Sprintf("Failed while downloading app artifact: %v", copyErr), nil)
	}
	if closeErr != nil {
		_ = os.Remove(filePath)
		return downloadResult{}, NewApiError(500, "INTERNAL_ERROR", closeErr.Error(), nil)
	}
	if written > maxBytes {
		_ = os.Remove(filePath)
		return downloadResult{}, NewApiError(413, "PAYLOAD_TOO_LARGE", fmt.Sprintf("App artifact exceeds maximum size (%d bytes).", maxBytes), nil)
	}
	if written == 0 {
		_ = os.Remove(filePath)
		return downloadResult{}, NewApiError(400, "EMPTY_ARTIFACT", "Downloaded app artifact is empty.", nil)
	}
	return downloadResult{FilePath: filePath, Filename: filename, Size: written, TotalBytes: totalBytes}, nil
}

type installProgressWriter struct {
	w          io.Writer
	onProgress InstallProgressFunc
	written    int64
	totalBytes int64
}

func (p *installProgressWriter) Write(buf []byte) (int, error) {
	n, err := p.w.Write(buf)
	if n > 0 {
		p.written += int64(n)
		emitInstallProgress(p.onProgress, "downloading", p.written, p.totalBytes)
	}
	return n, err
}

func emitInstallProgress(onProgress InstallProgressFunc, stage string, progressBytes, totalBytes int64) {
	if onProgress != nil {
		onProgress(stage, progressBytes, totalBytes)
	}
}

func runRunnerCommand(runner CommandRunner, command string, args []string, timeoutMs int) CommandOutput {
	runner = runnerOrDefault(runner)
	out, err := runner.Run(command, args, CommandOptions{TimeoutMs: timeoutMs, AllowFailure: true})
	if err != nil {
		return CommandOutput{ExitCode: -1, StderrText: err.Error()}
	}
	return out
}

func readIosBundleID(appPath string, runner CommandRunner) string {
	plistPath := filepath.Join(appPath, "Info.plist")
	data, err := os.ReadFile(plistPath)
	if err != nil {
		return ""
	}
	if parsed := ParsePlistBundleID(string(data)); parsed != "" {
		return parsed
	}
	runner = runnerOrDefault(runner)
	plutil := runner.Which("plutil")
	if plutil == "" {
		return ""
	}
	out, err := runner.Run(plutil, []string{"-extract", "CFBundleIdentifier", "raw", "-o", "-", plistPath}, CommandOptions{TimeoutMs: 10000, AllowFailure: true})
	if err != nil || out.ExitCode != 0 {
		return ""
	}
	return strings.TrimSpace(out.StdoutText)
}

func readAndroidPackageName(apkPath string, runner CommandRunner) string {
	runner = runnerOrDefault(runner)
	if aapt2 := runner.Which("aapt2"); aapt2 != "" {
		out, err := runner.Run(aapt2, []string{"dump", "packagename", apkPath}, CommandOptions{TimeoutMs: 15000, AllowFailure: true})
		if err == nil && out.ExitCode == 0 {
			if parsed := ParseAaptPackageName(out.StdoutText); parsed != "" {
				return parsed
			}
		}
	}
	if aapt := runner.Which("aapt"); aapt != "" {
		out, err := runner.Run(aapt, []string{"dump", "badging", apkPath}, CommandOptions{TimeoutMs: 15000, AllowFailure: true})
		if err == nil && out.ExitCode == 0 {
			if parsed := ParseAaptPackageName(out.StdoutText); parsed != "" {
				return parsed
			}
		}
	}
	return ""
}

func extractArchive(archivePath, kind, extractDir string, runner CommandRunner) *ApiError {
	if err := os.MkdirAll(extractDir, 0o755); err != nil {
		return NewApiError(500, "INTERNAL_ERROR", err.Error(), nil)
	}
	if kind == "tar" {
		out := runRunnerCommand(runner, "tar", []string{"-xf", archivePath, "-C", extractDir}, extractTimeoutMs)
		if out.ExitCode != 0 {
			detail := out.StderrText
			if detail == "" {
				detail = fmt.Sprintf("exit %d", out.ExitCode)
			}
			return NewApiError(400, "INVALID_APP_ARCHIVE", "Failed to extract tar archive: "+detail, nil)
		}
		return nil
	}
	out := runRunnerCommand(runner, "unzip", []string{"-q", "-o", archivePath, "-d", extractDir}, extractTimeoutMs)
	if out.ExitCode != 0 {
		detail := out.StderrText
		if detail == "" {
			detail = fmt.Sprintf("exit %d", out.ExitCode)
		}
		return NewApiError(400, "INVALID_APP_ARCHIVE", "Failed to extract zip archive: "+detail, nil)
	}
	return nil
}

type preparedArtifact struct {
	ArtifactPath string
	BundleID     string
}

func prepareArtifactInDir(platform, filePath, filename, destDir string, copyDirectApk bool, runner CommandRunner) (preparedArtifact, *ApiError) {
	magic := readMagicBytes(filePath)
	kind := detectArchiveKind(filename, magic)
	if platform == "ios" {
		if kind != "tar" && kind != "zip" {
			return preparedArtifact{}, NewApiError(400, "INVALID_APP_ARCHIVE", fmt.Sprintf(`Unsupported iOS app format "%s". Expected a .tar.gz, .tgz, or .zip archive containing a .app bundle.`, filename), nil)
		}
		extractDir := filepath.Join(destDir, "extracted")
		if apiErr := extractArchive(filePath, kind, extractDir, runner); apiErr != nil {
			return preparedArtifact{}, apiErr
		}
		appPath := FindExtractedApp(extractDir, ".app")
		if appPath == "" {
			return preparedArtifact{}, NewApiError(400, "INVALID_APP_ARCHIVE", "Archive does not contain a .app bundle.", nil)
		}
		bundleID := readIosBundleID(appPath, runner)
		return preparedArtifact{ArtifactPath: appPath, BundleID: bundleID}, nil
	}
	apkPath := ""
	if kind == "apk" {
		if copyDirectApk {
			if err := os.MkdirAll(destDir, 0o755); err != nil {
				return preparedArtifact{}, NewApiError(500, "INTERNAL_ERROR", err.Error(), nil)
			}
			target := filepath.Join(destDir, filename)
			if err := copyFile(filePath, target); err != nil {
				return preparedArtifact{}, NewApiError(500, "INTERNAL_ERROR", err.Error(), nil)
			}
			apkPath = target
		} else {
			apkPath = filePath
		}
	} else if kind == "zip" || kind == "tar" {
		extractDir := filepath.Join(destDir, "extracted")
		if apiErr := extractArchive(filePath, kind, extractDir, runner); apiErr != nil {
			return preparedArtifact{}, apiErr
		}
		apkPath = FindExtractedApp(extractDir, ".apk")
		if apkPath == "" && kind == "zip" {
			manifest := filepath.Join(extractDir, "AndroidManifest.xml")
			if isRegularFile(manifest) {
				if copyDirectApk {
					if err := os.MkdirAll(destDir, 0o755); err != nil {
						return preparedArtifact{}, NewApiError(500, "INTERNAL_ERROR", err.Error(), nil)
					}
					apkName := filename
					if !strings.HasSuffix(strings.ToLower(apkName), ".apk") {
						apkName = apkName + ".apk"
					}
					target := filepath.Join(destDir, apkName)
					if err := copyFile(filePath, target); err != nil {
						return preparedArtifact{}, NewApiError(500, "INTERNAL_ERROR", err.Error(), nil)
					}
					apkPath = target
				} else {
					apkPath = filePath
				}
			}
		}
	}
	if apkPath == "" {
		return preparedArtifact{}, NewApiError(400, "INVALID_APP_ARCHIVE", fmt.Sprintf(`Unsupported Android app format "%s". Expected an .apk file or archive containing an .apk.`, filename), nil)
	}
	bundleID := readAndroidPackageName(apkPath, runner)
	return preparedArtifact{ArtifactPath: apkPath, BundleID: bundleID}, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func GrantAppPermissions(platform, udid, serial, bundleID string, runner CommandRunner, adbBin string) {
	if bundleID == "" {
		return
	}
	runner = runnerOrDefault(runner)
	if platform == "ios" {
		if udid == "" {
			return
		}
		_, _ = runner.Run("xcrun", []string{"simctl", "privacy", udid, "grant", "all", bundleID}, CommandOptions{TimeoutMs: grantPermissionsTimeout, AllowFailure: true})
		return
	}
	if serial == "" {
		return
	}
	if adbBin == "" {
		adbBin = "adb"
	}
	for _, permission := range AndroidDefaultRuntimePermissions {
		_, _ = runner.Run(adbBin, []string{"-s", serial, "shell", "pm", "grant", bundleID, permission}, CommandOptions{TimeoutMs: grantPermissionsTimeout, AllowFailure: true})
	}
}

func parseAndroidResolvedActivity(output string) string {
	lines := strings.Split(output, "\n")
	last := ""
	for _, raw := range lines {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line != "" && strings.Contains(line, "/") {
			last = line
		}
	}
	return last
}

func resolveAndroidLauncherComponent(runner CommandRunner, adbBin, serial, packageName string, timeoutMs int) string {
	if timeoutMs <= 0 {
		timeoutMs = 15000
	}
	out := runRunnerCommand(runner, adbBin, []string{"-s", serial, "shell", "cmd", "package", "resolve-activity", "--brief", packageName}, timeoutMs)
	if out.ExitCode != 0 {
		return ""
	}
	return parseAndroidResolvedActivity(out.StdoutText)
}

func launchAndroidPackage(runner CommandRunner, adbBin, serial, packageName string) *ApiError {
	component := resolveAndroidLauncherComponent(runner, adbBin, serial, packageName, launchTimeoutMs)
	var args []string
	if component != "" {
		args = []string{"-s", serial, "shell", "am", "start", "-n", component}
	} else {
		args = []string{"-s", serial, "shell", "monkey", "-p", packageName, "-c", "android.intent.category.LAUNCHER", "1"}
	}
	out := runRunnerCommand(runner, adbBin, args, launchTimeoutMs)
	if out.ExitCode != 0 {
		detail := out.StderrText
		if detail == "" {
			detail = fmt.Sprintf("exit %d", out.ExitCode)
		}
		return NewApiError(500, "LAUNCH_FAILED", fmt.Sprintf("App installed (%s), but launch failed: %s", packageName, detail), nil)
	}
	return nil
}

func installPreparedArtifact(options struct {
	Platform         string
	UDID             string
	Serial           string
	ArtifactPath     string
	KnownBundleID    string
	Launch           bool
	GrantPermissions bool
	HotReloadDylib   string
	HotReloadPort    int
	Runner           CommandRunner
	AdbBin           string
}) (InstallAppResult, *ApiError) {
	runner := runnerOrDefault(options.Runner)
	if options.Platform == "ios" {
		if options.UDID == "" {
			return InstallAppResult{}, NewApiError(409, "DEVICE_NOT_READY", "iOS simulator UDID is not ready.", nil)
		}
		bundleID := options.KnownBundleID
		if bundleID == "" {
			bundleID = readIosBundleID(options.ArtifactPath, runner)
		}
		out := runRunnerCommand(runner, "xcrun", []string{"simctl", "install", options.UDID, options.ArtifactPath}, installTimeoutMs)
		if out.ExitCode != 0 {
			detail := out.StderrText
			if detail == "" {
				detail = fmt.Sprintf("exit %d", out.ExitCode)
			}
			return InstallAppResult{}, NewApiError(500, "INSTALL_FAILED", "simctl install failed: "+detail, nil)
		}
		if options.GrantPermissions && bundleID != "" {
			GrantAppPermissions("ios", options.UDID, "", bundleID, runner, "")
		}
		if options.Launch && bundleID != "" {
			launchArgs := []string{"simctl", "launch", options.UDID, bundleID}
			launchOpts := CommandOptions{TimeoutMs: launchTimeoutMs, AllowFailure: true}
			if options.HotReloadDylib != "" && options.HotReloadPort > 0 {
				launchArgs = []string{"simctl", "launch", "--terminate-running-process", options.UDID, bundleID}
				launchOpts.Env = map[string]string{
					"SIMCTL_CHILD_DYLD_INSERT_LIBRARIES": options.HotReloadDylib,
					"SIMCTL_CHILD_MOTE_HOT_RELOAD_PORT":  strconv.Itoa(options.HotReloadPort),
				}
			}
			launchOut, err := runner.Run("xcrun", launchArgs, launchOpts)
			if err != nil {
				launchOut = CommandOutput{ExitCode: -1, StderrText: err.Error()}
			}
			if launchOut.ExitCode != 0 {
				detail := launchOut.StderrText
				if detail == "" {
					detail = fmt.Sprintf("exit %d", launchOut.ExitCode)
				}
				return InstallAppResult{}, NewApiError(500, "LAUNCH_FAILED", fmt.Sprintf("App installed (%s), but launch failed: %s", bundleID, detail), nil)
			}
			if options.HotReloadDylib != "" && options.HotReloadPort > 0 {
				if _, isRealExec := runner.(*ExecCommandRunner); isRealExec {
					waitHotReloadAgentReady(options.HotReloadPort, 4*time.Second)
				}
			}
		}
		return InstallAppResult{OK: true, BundleID: bundleID}, nil
	}
	if options.Serial == "" {
		return InstallAppResult{}, NewApiError(409, "DEVICE_NOT_READY", "Android emulator serial is not ready.", nil)
	}
	adbBin := options.AdbBin
	if adbBin == "" {
		adbBin = "adb"
	}
	bundleID := options.KnownBundleID
	if bundleID == "" {
		bundleID = readAndroidPackageName(options.ArtifactPath, runner)
	}
	var beforePackages map[string]bool
	if bundleID == "" {
		before := runRunnerCommand(runner, adbBin, []string{"-s", options.Serial, "shell", "pm", "list", "packages", "-3"}, 15000)
		if before.ExitCode == 0 {
			beforePackages = parsePackageList(before.StdoutText)
		}
	}
	installOut := runRunnerCommand(runner, adbBin, []string{"-s", options.Serial, "install", "-r", options.ArtifactPath}, installTimeoutMs)
	if installOut.ExitCode != 0 {
		detail := installOut.StderrText
		if detail == "" {
			detail = installOut.StdoutText
		}
		if detail == "" {
			detail = fmt.Sprintf("exit %d", installOut.ExitCode)
		}
		return InstallAppResult{}, NewApiError(500, "INSTALL_FAILED", "adb install failed: "+detail, nil)
	}
	if bundleID == "" && beforePackages != nil {
		after := runRunnerCommand(runner, adbBin, []string{"-s", options.Serial, "shell", "pm", "list", "packages", "-3"}, 15000)
		if after.ExitCode == 0 {
			afterPackages := parsePackageList(after.StdoutText)
			keys := make([]string, 0, len(afterPackages))
			for pkg := range afterPackages {
				if !beforePackages[pkg] {
					keys = append(keys, pkg)
				}
			}
			sort.Strings(keys)
			if len(keys) > 0 {
				bundleID = keys[0]
			}
		}
	}
	if options.GrantPermissions && bundleID != "" {
		GrantAppPermissions("android", "", options.Serial, bundleID, runner, adbBin)
	}
	if options.Launch && bundleID != "" {
		if apiErr := launchAndroidPackage(runner, adbBin, options.Serial, bundleID); apiErr != nil {
			return InstallAppResult{}, apiErr
		}
	}
	return InstallAppResult{OK: true, BundleID: bundleID}, nil
}

func InstallAppFromFile(options InstallAppFromFileOptions) (InstallAppResult, *ApiError) {
	emitInstallProgress(options.OnProgress, "extracting", 0, 0)
	filename := SanitizeFilename(options.Filename, options.Platform)
	if options.Filename == "" {
		filename = SanitizeFilename(filepath.Base(options.FilePath), options.Platform)
	}
	info, err := os.Stat(options.FilePath)
	if err != nil {
		return InstallAppResult{}, NewApiError(400, "EMPTY_ARTIFACT", "App artifact file does not exist.", nil)
	}
	isDirectIosApp := options.Platform == "ios" && info.IsDir() && strings.HasSuffix(strings.ToLower(options.FilePath), ".app")
	if !isDirectIosApp && (!info.Mode().IsRegular() || info.Size() == 0) {
		return InstallAppResult{}, NewApiError(400, "EMPTY_ARTIFACT", "App artifact file is empty.", nil)
	}
	workDir, err := os.MkdirTemp("", "mote-install-work-")
	if err != nil {
		return InstallAppResult{}, NewApiError(500, "INTERNAL_ERROR", err.Error(), nil)
	}
	defer os.RemoveAll(workDir)
	if options.Platform == "ios" && options.UDID == "" {
		return InstallAppResult{}, NewApiError(409, "DEVICE_NOT_READY", "iOS simulator UDID is not ready.", nil)
	}
	if options.Platform == "android" && options.Serial == "" {
		return InstallAppResult{}, NewApiError(409, "DEVICE_NOT_READY", "Android emulator serial is not ready.", nil)
	}
	runner := runnerOrDefault(options.Runner)
	var prepared preparedArtifact
	if isDirectIosApp {
		prepared = preparedArtifact{
			ArtifactPath: options.FilePath,
			BundleID:     readIosBundleID(options.FilePath, runner),
		}
	} else {
		var apiErr *ApiError
		prepared, apiErr = prepareArtifactInDir(options.Platform, options.FilePath, filename, workDir, false, runner)
		if apiErr != nil {
			return InstallAppResult{}, apiErr
		}
	}
	emitInstallProgress(options.OnProgress, "installing", 0, 0)
	grant := true
	if options.GrantPermissions != nil {
		grant = *options.GrantPermissions
	}
	result, installErr := installPreparedArtifact(struct {
		Platform         string
		UDID             string
		Serial           string
		ArtifactPath     string
		KnownBundleID    string
		Launch           bool
		GrantPermissions bool
		HotReloadDylib   string
		HotReloadPort    int
		Runner           CommandRunner
		AdbBin           string
	}{
		Platform:         options.Platform,
		UDID:             options.UDID,
		Serial:           options.Serial,
		ArtifactPath:     prepared.ArtifactPath,
		KnownBundleID:    prepared.BundleID,
		Launch:           options.Launch,
		GrantPermissions: grant,
		HotReloadDylib:   options.HotReloadDylib,
		HotReloadPort:    options.HotReloadPort,
		Runner:           runner,
		AdbBin:           options.AdbBin,
	})
	if installErr != nil {
		return InstallAppResult{}, installErr
	}
	if options.Platform == "ios" && options.KeepAppDir && options.OnAppDirKept != nil && prepared.ArtifactPath != "" {
		baseRoot, mkErr := os.MkdirTemp("", "mote-app-base-")
		if mkErr == nil {
			keptPath := filepath.Join(baseRoot, filepath.Base(prepared.ArtifactPath))
			if isDirectIosApp {
				if cpErr := copyDirRecursive(prepared.ArtifactPath, keptPath); cpErr == nil {
					options.OnAppDirKept(keptPath, result.BundleID)
				} else {
					_ = os.RemoveAll(baseRoot)
				}
			} else if mvErr := os.Rename(prepared.ArtifactPath, keptPath); mvErr == nil {
				options.OnAppDirKept(keptPath, result.BundleID)
			} else if cpErr := copyDirRecursive(prepared.ArtifactPath, keptPath); cpErr == nil {
				options.OnAppDirKept(keptPath, result.BundleID)
			} else {
				_ = os.RemoveAll(baseRoot)
			}
		}
	}
	return result, nil
}

var cachePopulationMu sync.Mutex
var inFlightCachePopulations = map[string]*cachePopulationFlight{}

type cachePopulationFlight struct {
	done   chan struct{}
	result resolvedCachedBuild
	err    *ApiError
}

func readCachedBuild(entryDir, platform string) (resolvedCachedBuild, bool) {
	data, err := os.ReadFile(filepath.Join(entryDir, cacheMetaFile))
	if err != nil {
		return resolvedCachedBuild{}, false
	}
	var meta cachedBuildMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return resolvedCachedBuild{}, false
	}
	if meta.Platform != platform || meta.ArtifactRelPath == "" {
		return resolvedCachedBuild{}, false
	}
	resolvedEntry, err := filepath.Abs(entryDir)
	if err != nil {
		return resolvedCachedBuild{}, false
	}
	artifactPath := filepath.Clean(filepath.Join(resolvedEntry, meta.ArtifactRelPath))
	if !strings.HasPrefix(artifactPath, resolvedEntry+string(os.PathSeparator)) {
		return resolvedCachedBuild{}, false
	}
	info, err := os.Stat(artifactPath)
	if err != nil {
		return resolvedCachedBuild{}, false
	}
	if platform == "ios" {
		if !info.IsDir() {
			return resolvedCachedBuild{}, false
		}
	} else if !info.Mode().IsRegular() || info.Size() == 0 {
		return resolvedCachedBuild{}, false
	}
	return resolvedCachedBuild{ArtifactPath: artifactPath, BundleID: strings.TrimSpace(meta.BundleID)}, true
}

func ensureCachedUrlBuild(options InstallAppFromUrlOptions) (resolvedCachedBuild, *ApiError) {
	cacheDir := options.CacheDir
	if cacheDir == "" {
		cacheDir = DefaultBuildCacheDir()
	}
	hash := BuildCacheHashForURL(options.URL)
	entryDir := filepath.Join(cacheDir, hash)
	absCache, _ := filepath.Abs(cacheDir)
	lockKey := absCache + ":" + hash + ":" + options.Platform

	cachePopulationMu.Lock()
	if flight, ok := inFlightCachePopulations[lockKey]; ok {
		cachePopulationMu.Unlock()
		<-flight.done
		if flight.err != nil {
			return resolvedCachedBuild{}, flight.err
		}
		return flight.result, nil
	}
	if existing, ok := readCachedBuild(entryDir, options.Platform); ok {
		cachePopulationMu.Unlock()
		return existing, nil
	}
	flight := &cachePopulationFlight{done: make(chan struct{})}
	inFlightCachePopulations[lockKey] = flight
	cachePopulationMu.Unlock()

	var result resolvedCachedBuild
	var apiErr *ApiError
	func() {
		defer func() {
			flight.result = result
			flight.err = apiErr
			cachePopulationMu.Lock()
			delete(inFlightCachePopulations, lockKey)
			cachePopulationMu.Unlock()
			close(flight.done)
		}()
		if rechecked, ok := readCachedBuild(entryDir, options.Platform); ok {
			result = rechecked
			return
		}
		if err := os.MkdirAll(cacheDir, 0o755); err != nil {
			apiErr = NewApiError(500, "INTERNAL_ERROR", err.Error(), nil)
			return
		}
		downloadDir, err := os.MkdirTemp("", "mote-install-dl-")
		if err != nil {
			apiErr = NewApiError(500, "INTERNAL_ERROR", err.Error(), nil)
			return
		}
		defer os.RemoveAll(downloadDir)
		stagingDir := filepath.Join(cacheDir, fmt.Sprintf(".tmp-%s-%s", hash[:12], randomHex(4)))
		if err := os.MkdirAll(stagingDir, 0o755); err != nil {
			apiErr = NewApiError(500, "INTERNAL_ERROR", err.Error(), nil)
			return
		}
		cleanupStaging := true
		defer func() {
			if cleanupStaging {
				_ = os.RemoveAll(stagingDir)
			}
		}()
		downloaded, downloadErr := downloadUrlToFile(options.URL, downloadDir, options.Platform, options)
		if downloadErr != nil {
			apiErr = downloadErr
			return
		}
		emitInstallProgress(options.OnProgress, "extracting", downloaded.Size, downloaded.TotalBytes)
		runner := runnerOrDefault(options.Runner)
		prepared, prepErr := prepareArtifactInDir(options.Platform, downloaded.FilePath, downloaded.Filename, stagingDir, true, runner)
		if prepErr != nil {
			apiErr = prepErr
			return
		}
		rel, err := filepath.Rel(stagingDir, prepared.ArtifactPath)
		if err != nil {
			apiErr = NewApiError(500, "INSTALL_FAILED", err.Error(), nil)
			return
		}
		meta := cachedBuildMeta{
			URL:             options.URL,
			Platform:        options.Platform,
			ArtifactRelPath: rel,
			BundleID:        prepared.BundleID,
			CachedAt:        time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		}
		metaData, _ := marshalJSONIndent(meta)
		if err := os.WriteFile(filepath.Join(stagingDir, cacheMetaFile), append(metaData, '\n'), 0o644); err != nil {
			apiErr = NewApiError(500, "INTERNAL_ERROR", err.Error(), nil)
			return
		}
		if err := os.Rename(stagingDir, entryDir); err != nil {
			if raced, ok := readCachedBuild(entryDir, options.Platform); ok {
				_ = os.RemoveAll(stagingDir)
				cleanupStaging = false
				result = raced
				return
			}
			_ = os.RemoveAll(entryDir)
			if err := os.Rename(stagingDir, entryDir); err != nil {
				apiErr = NewApiError(500, "INSTALL_FAILED", err.Error(), nil)
				return
			}
		}
		cleanupStaging = false
		result = resolvedCachedBuild{
			ArtifactPath: filepath.Join(entryDir, rel),
			BundleID:     prepared.BundleID,
		}
	}()
	if apiErr != nil {
		return resolvedCachedBuild{}, apiErr
	}
	return result, nil
}

func InstallAppFromUrl(options InstallAppFromUrlOptions) (InstallAppResult, *ApiError) {
	if _, err := validateHTTPURL(options.URL); err != nil {
		return InstallAppResult{}, NewApiError(400, "INVALID_URL", "Install URL must be a valid HTTP or HTTPS URL.", nil)
	}
	if options.Platform == "ios" && options.UDID == "" {
		return InstallAppResult{}, NewApiError(409, "DEVICE_NOT_READY", "iOS simulator UDID is not ready.", nil)
	}
	if options.Platform == "android" && options.Serial == "" {
		return InstallAppResult{}, NewApiError(409, "DEVICE_NOT_READY", "Android emulator serial is not ready.", nil)
	}
	var progressBytes, totalBytes int64
	upstream := options.OnProgress
	options.OnProgress = func(stage string, downloadedBytes, downloadTotal int64) {
		if downloadedBytes > 0 {
			progressBytes = downloadedBytes
		}
		if downloadTotal > 0 {
			totalBytes = downloadTotal
		}
		emitInstallProgress(upstream, stage, progressBytes, totalBytes)
	}
	emitInstallProgress(options.OnProgress, "downloading", 0, 0)
	cached, apiErr := ensureCachedUrlBuild(options)
	if apiErr != nil {
		return InstallAppResult{}, apiErr
	}
	emitInstallProgress(options.OnProgress, "installing", progressBytes, totalBytes)
	grant := true
	if options.GrantPermissions != nil {
		grant = *options.GrantPermissions
	}
	runner := runnerOrDefault(options.Runner)
	if options.CheckInstalled != nil {
		if cachedBundleID, permsGranted, hit := options.CheckInstalled(cached.ArtifactPath); hit {
			bundleID := cachedBundleID
			if bundleID == "" {
				bundleID = cached.BundleID
			}
			if grant && !permsGranted && bundleID != "" {
				GrantAppPermissions(options.Platform, options.UDID, options.Serial, bundleID, runner, options.AdbBin)
				if options.RecordInstalled != nil {
					options.RecordInstalled(cached.ArtifactPath, bundleID, true)
				}
			}
			if options.Launch && bundleID != "" {
				if apiErr := launchInstalledApp(options.Platform, options.UDID, options.Serial, bundleID, runner, options.AdbBin); apiErr != nil {
					return InstallAppResult{}, apiErr
				}
			}
			return InstallAppResult{OK: true, BundleID: bundleID, Cached: true}, nil
		}
	}
	result, installErr := installPreparedArtifact(struct {
		Platform         string
		UDID             string
		Serial           string
		ArtifactPath     string
		KnownBundleID    string
		Launch           bool
		GrantPermissions bool
		HotReloadDylib   string
		HotReloadPort    int
		Runner           CommandRunner
		AdbBin           string
	}{
		Platform:         options.Platform,
		UDID:             options.UDID,
		Serial:           options.Serial,
		ArtifactPath:     cached.ArtifactPath,
		KnownBundleID:    cached.BundleID,
		Launch:           options.Launch,
		GrantPermissions: grant,
		Runner:           runner,
		AdbBin:           options.AdbBin,
	})
	if installErr != nil {
		return InstallAppResult{}, installErr
	}
	if options.RecordInstalled != nil {
		options.RecordInstalled(cached.ArtifactPath, result.BundleID, grant)
	}
	return result, nil
}

func launchInstalledApp(platform, udid, serial, bundleID string, runner CommandRunner, adbBin string) *ApiError {
	if bundleID == "" {
		return nil
	}
	runner = runnerOrDefault(runner)
	if platform == "ios" {
		launchOut := runRunnerCommand(runner, "xcrun", []string{"simctl", "launch", udid, bundleID}, launchTimeoutMs)
		if launchOut.ExitCode != 0 {
			detail := launchOut.StderrText
			if detail == "" {
				detail = fmt.Sprintf("exit %d", launchOut.ExitCode)
			}
			return NewApiError(500, "LAUNCH_FAILED", fmt.Sprintf("App installed (%s), but launch failed: %s", bundleID, detail), nil)
		}
		return nil
	}
	if adbBin == "" {
		adbBin = "adb"
	}
	return launchAndroidPackage(runner, adbBin, serial, bundleID)
}

var _ = strconv.Itoa
