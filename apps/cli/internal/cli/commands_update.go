package cli

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	defaultUpdateReleasesAPIURL = "https://api.github.com/repos/butttons/mote/releases"
	maxExtractedBinaryBytes     = 512 << 20 // 512 MiB safety cap
)

var (
	updateExecutablePath = os.Executable
	updateEvalSymlinks   = filepath.EvalSymlinks
	updateCurrentOS      = func() string { return runtime.GOOS }
	updateCurrentArch    = func() string { return runtime.GOARCH }
	updateHTTPClient     = &http.Client{}
)

type githubRelease struct {
	TagName string               `json:"tag_name"`
	Name    string               `json:"name"`
	HTMLURL string               `json:"html_url"`
	Assets  []githubReleaseAsset `json:"assets"`
}

type githubReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

type updateResult struct {
	Current         string `json:"current"`
	Latest          string `json:"latest,omitempty"`
	UpToDate        bool   `json:"upToDate"`
	UpdateAvailable bool   `json:"updateAvailable"`
	Updated         bool   `json:"updated"`
	CheckedOnly     bool   `json:"checkedOnly,omitempty"`
	Homebrew        bool   `json:"homebrew,omitempty"`
	Asset           string `json:"asset,omitempty"`
	Executable      string `json:"executable,omitempty"`
	Checksum        string `json:"checksum,omitempty"`
	Suggestion      string `json:"suggestion,omitempty"`
	Message         string `json:"message,omitempty"`
}

func isUpdateCommand(cmd string) bool {
	switch cmd {
	case "update", "upgrade", "self-update":
		return true
	default:
		return false
	}
}

func runUpdate(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	wantJSON := args.boolFlag("json")
	checkOnly := args.boolFlag("check")
	force := args.boolFlag("force")

	if raw, ok := args.Flags["version"]; ok {
		if _, isBool := raw.(bool); isBool {
			return fail(stderr, "--version requires a value (e.g. --version v0.3.0)")
		}
	}
	requestedVersion, hasVersion := args.stringFlag("version")
	if hasVersion {
		requestedVersion = strings.TrimSpace(requestedVersion)
		if requestedVersion == "" {
			return fail(stderr, "--version requires a non-empty value (e.g. --version v0.3.0)")
		}
	}

	current := normalizeVersion(cliVersion)

	execPath, execErr := updateExecutablePath()
	resolvedPath := execPath
	if execErr == nil && execPath != "" {
		if evaluated, err := updateEvalSymlinks(execPath); err == nil && evaluated != "" {
			resolvedPath = evaluated
		}
	}

	homebrew := execErr == nil && isHomebrewInstall(execPath, resolvedPath)
	if homebrew && !checkOnly && !force {
		msg := fmt.Sprintf("mote appears to be installed via Homebrew (%s). Run \"brew upgrade mote\" to update, or pass --force to replace in place.", resolvedPath)
		if wantJSON {
			client.PrintMarshaledJSON(stdout, updateResult{
				Current:    current,
				Homebrew:   true,
				Executable: resolvedPath,
				Suggestion: "brew upgrade mote",
				Message:    msg,
			})
		} else {
			fmt.Fprintln(stderr, msg)
		}
		return client.ExitError
	}

	releaseURL := buildUpdateReleaseURL(getenv("MOTE_UPDATE_API_URL"), requestedVersion)
	release, err := fetchGitHubRelease(releaseURL, getenv)
	if err != nil {
		return fail(stderr, "failed to check for updates: %v", err)
	}

	latestTag := strings.TrimSpace(release.TagName)
	if latestTag == "" {
		return fail(stderr, "release metadata did not include a tag_name")
	}
	latest := normalizeVersion(latestTag)

	cmp, ok := compareSemver(current, latest)
	var upToDate bool
	if hasVersion {
		if ok {
			upToDate = cmp == 0
		} else {
			upToDate = strings.EqualFold(current, latest)
		}
	} else {
		if ok {
			upToDate = cmp >= 0
		} else {
			upToDate = strings.EqualFold(current, latest)
		}
	}

	if upToDate && !force {
		res := updateResult{
			Current:         current,
			Latest:          latest,
			UpToDate:        true,
			UpdateAvailable: false,
			Updated:         false,
			CheckedOnly:     checkOnly,
			Homebrew:        homebrew,
			Message:         fmt.Sprintf("mote is already up to date (v%s).", current),
		}
		if wantJSON {
			client.PrintMarshaledJSON(stdout, res)
		} else {
			fmt.Fprintln(stdout, res.Message)
		}
		return client.ExitOK
	}

	if checkOnly {
		suggestion := "mote update"
		if homebrew {
			suggestion = "brew upgrade mote"
		}
		res := updateResult{
			Current:         current,
			Latest:          latest,
			UpToDate:        false,
			UpdateAvailable: true,
			Updated:         false,
			CheckedOnly:     true,
			Homebrew:        homebrew,
			Suggestion:      suggestion,
			Message:         fmt.Sprintf("Update available: v%s -> v%s. Run %q to update.", current, latest, suggestion),
		}
		if wantJSON {
			client.PrintMarshaledJSON(stdout, res)
		} else {
			fmt.Fprintf(stdout, "Update available: v%s -> v%s\nRun %q to update.\n", current, latest, suggestion)
		}
		return client.ExitOK
	}

	if execErr != nil || strings.TrimSpace(resolvedPath) == "" {
		return fail(stderr, "could not locate current mote executable: %v", execErr)
	}

	goos := updateCurrentOS()
	goarch := updateCurrentArch()
	asset, err := selectReleaseAsset(release.Assets, goos, goarch)
	if err != nil {
		return fail(stderr, "%v", err)
	}

	var expectedChecksum string
	if checksumAsset, found := findChecksumsAsset(release.Assets); found {
		checksumBody, err := fetchURLBytes(checksumAsset.BrowserDownloadURL, 30*time.Second, getenv)
		if err != nil {
			return fail(stderr, "failed to download %s: %v", checksumAsset.Name, err)
		}
		expected, ok := lookupChecksum(string(checksumBody), asset.Name)
		if !ok {
			return fail(stderr, "checksum for %s not found in %s", asset.Name, checksumAsset.Name)
		}
		expectedChecksum = expected
	}

	actualChecksum, err := downloadAndReplaceBinary(asset, resolvedPath, goos, expectedChecksum, getenv)
	if err != nil {
		return fail(stderr, "update failed: %v", err)
	}

	res := updateResult{
		Current:         current,
		Latest:          latest,
		UpToDate:        false,
		UpdateAvailable: !upToDate,
		Updated:         true,
		Homebrew:        homebrew,
		Asset:           asset.Name,
		Executable:      resolvedPath,
		Checksum:        actualChecksum,
		Message:         fmt.Sprintf("Updated mote v%s -> v%s (%s)", current, latest, resolvedPath),
	}
	if wantJSON {
		client.PrintMarshaledJSON(stdout, res)
	} else {
		fmt.Fprintln(stdout, res.Message)
	}
	return client.ExitOK
}

func normalizeVersion(raw string) string {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimPrefix(trimmed, "v")
	trimmed = strings.TrimPrefix(trimmed, "V")
	return trimmed
}

func normalizeTag(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "v") || strings.HasPrefix(trimmed, "V") {
		return "v" + trimmed[1:]
	}
	return "v" + trimmed
}

func buildUpdateReleaseURL(apiURLOverride, requestedVersion string) string {
	override := strings.TrimRight(strings.TrimSpace(apiURLOverride), "/")
	if requestedVersion == "" {
		if override == "" {
			return defaultUpdateReleasesAPIURL + "/latest"
		}
		if strings.HasSuffix(override, "/releases") {
			return override + "/latest"
		}
		return override
	}
	tag := url.PathEscape(normalizeTag(requestedVersion))
	if override == "" {
		return defaultUpdateReleasesAPIURL + "/tags/" + tag
	}
	if strings.HasSuffix(override, "/latest") {
		return strings.TrimSuffix(override, "/latest") + "/tags/" + tag
	}
	return override + "/tags/" + tag
}

func isHomebrewInstall(paths ...string) bool {
	for _, raw := range paths {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		slashed := filepath.ToSlash(raw)
		if strings.Contains(slashed, "/opt/homebrew/Cellar/") ||
			strings.Contains(slashed, "/usr/local/Cellar/") ||
			strings.Contains(slashed, "/.linuxbrew/Cellar/") ||
			strings.Contains(slashed, "/opt/homebrew/opt/") ||
			strings.Contains(slashed, "/usr/local/opt/") {
			return true
		}
	}
	return false
}

type semver struct {
	major      int
	minor      int
	patch      int
	prerelease []string
}

func parseSemver(raw string) (semver, bool) {
	v := normalizeVersion(raw)
	if v == "" {
		return semver{}, false
	}
	if plus := strings.IndexByte(v, '+'); plus != -1 {
		v = v[:plus]
	}
	var prerelease []string
	if dash := strings.IndexByte(v, '-'); dash != -1 {
		pre := v[dash+1:]
		if pre == "" {
			return semver{}, false
		}
		prerelease = strings.Split(pre, ".")
		v = v[:dash]
	}
	parts := strings.Split(v, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return semver{}, false
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil || major < 0 {
		return semver{}, false
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil || minor < 0 {
		return semver{}, false
	}
	patch := 0
	if len(parts) == 3 {
		patch, err = strconv.Atoi(parts[2])
		if err != nil || patch < 0 {
			return semver{}, false
		}
	}
	return semver{
		major:      major,
		minor:      minor,
		patch:      patch,
		prerelease: prerelease,
	}, true
}

func compareSemver(aRaw, bRaw string) (int, bool) {
	a, okA := parseSemver(aRaw)
	b, okB := parseSemver(bRaw)
	if !okA || !okB {
		return 0, false
	}
	if a.major != b.major {
		if a.major < b.major {
			return -1, true
		}
		return 1, true
	}
	if a.minor != b.minor {
		if a.minor < b.minor {
			return -1, true
		}
		return 1, true
	}
	if a.patch != b.patch {
		if a.patch < b.patch {
			return -1, true
		}
		return 1, true
	}
	if len(a.prerelease) == 0 && len(b.prerelease) == 0 {
		return 0, true
	}
	if len(a.prerelease) == 0 {
		return 1, true
	}
	if len(b.prerelease) == 0 {
		return -1, true
	}
	limit := len(a.prerelease)
	if len(b.prerelease) < limit {
		limit = len(b.prerelease)
	}
	for i := 0; i < limit; i++ {
		if a.prerelease[i] == b.prerelease[i] {
			continue
		}
		aNum, aErr := strconv.Atoi(a.prerelease[i])
		bNum, bErr := strconv.Atoi(b.prerelease[i])
		switch {
		case aErr == nil && bErr == nil:
			if aNum < bNum {
				return -1, true
			}
			return 1, true
		case aErr == nil && bErr != nil:
			return -1, true
		case aErr != nil && bErr == nil:
			return 1, true
		default:
			if a.prerelease[i] < b.prerelease[i] {
				return -1, true
			}
			return 1, true
		}
	}
	if len(a.prerelease) < len(b.prerelease) {
		return -1, true
	}
	if len(a.prerelease) > len(b.prerelease) {
		return 1, true
	}
	return 0, true
}

func isGitHubAPIHost(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	return strings.EqualFold(parsed.Hostname(), "api.github.com")
}

func githubAuthToken(getenv func(string) string) string {
	if getenv == nil {
		return ""
	}
	for _, key := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
		if token := strings.TrimSpace(getenv(key)); token != "" {
			return token
		}
	}
	return ""
}

func fetchGitHubRelease(rawURL string, getenv func(string) string) (githubRelease, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return githubRelease{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "mote/"+cliVersion)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if isGitHubAPIHost(rawURL) {
		if token := githubAuthToken(getenv); token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
	}

	resp, err := updateHTTPClient.Do(req)
	if err != nil {
		return githubRelease{}, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return githubRelease{}, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return githubRelease{}, fmt.Errorf("HTTP 404: no published release found at %s (no release may be published yet, or set GITHUB_TOKEN if the repository is private)", rawURL)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var ghErr struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(body, &ghErr)
		if ghErr.Message != "" {
			return githubRelease{}, fmt.Errorf("HTTP %d: %s", resp.StatusCode, ghErr.Message)
		}
		return githubRelease{}, fmt.Errorf("HTTP %s", client.StatusError(resp.StatusCode))
	}

	var release githubRelease
	if err := json.Unmarshal(body, &release); err != nil {
		return githubRelease{}, fmt.Errorf("invalid release JSON: %w", err)
	}
	return release, nil
}

func fetchURLBytes(rawURL string, timeout time.Duration, getenv func(string) string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "mote/"+cliVersion)
	if isGitHubAPIHost(rawURL) {
		if token := githubAuthToken(getenv); token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
	}

	resp, err := updateHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %s", client.StatusError(resp.StatusCode))
	}
	return body, nil
}

func findChecksumsAsset(assets []githubReleaseAsset) (githubReleaseAsset, bool) {
	preferred := []string{"checksums.txt", "sha256sums.txt", "checksums.sha256"}
	for _, want := range preferred {
		for _, asset := range assets {
			if strings.EqualFold(asset.Name, want) && asset.BrowserDownloadURL != "" {
				return asset, true
			}
		}
	}
	return githubReleaseAsset{}, false
}

func lookupChecksum(content, assetName string) (string, bool) {
	targetBase := filepath.Base(assetName)
	for _, rawLine := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum := strings.ToLower(strings.TrimSpace(fields[0]))
		name := strings.TrimPrefix(fields[1], "*")
		name = strings.TrimPrefix(name, "./")
		if len(sum) != 64 {
			continue
		}
		if _, err := hex.DecodeString(sum); err != nil {
			continue
		}
		if name == assetName || filepath.Base(name) == targetBase {
			return sum, true
		}
	}
	return "", false
}

func selectReleaseAsset(assets []githubReleaseAsset, goos, goarch string) (githubReleaseAsset, error) {
	// Exact matches first (matching .github/workflows/release.yml: mote-<os>-<arch>.tar.gz)
	exactNames := []string{
		fmt.Sprintf("mote-%s-%s.tar.gz", goos, goarch),
		fmt.Sprintf("mote-%s-%s.tgz", goos, goarch),
		fmt.Sprintf("mote-%s-%s.zip", goos, goarch),
		fmt.Sprintf("mote-%s-%s", goos, goarch),
		fmt.Sprintf("mote_%s_%s.tar.gz", goos, goarch),
		fmt.Sprintf("mote_%s_%s.tgz", goos, goarch),
		fmt.Sprintf("mote_%s_%s.zip", goos, goarch),
		fmt.Sprintf("mote_%s_%s", goos, goarch),
	}
	if goos == "windows" {
		exactNames = append(exactNames,
			fmt.Sprintf("mote-%s-%s.exe", goos, goarch),
			fmt.Sprintf("mote_%s_%s.exe", goos, goarch),
		)
	}
	for _, want := range exactNames {
		for _, asset := range assets {
			if strings.EqualFold(asset.Name, want) && asset.BrowserDownloadURL != "" {
				return asset, nil
			}
		}
	}

	// Fallback: match OS + arch tokens (supporting versioned names and aliases)
	osTokens := osMatchTokens(goos)
	archTokens := archMatchTokens(goarch)
	bestScore := -1
	var best githubReleaseAsset
	for _, asset := range assets {
		if asset.BrowserDownloadURL == "" || isNonBinaryAsset(asset.Name) {
			continue
		}
		tokens := splitAssetTokens(asset.Name)
		if !hasAnyToken(tokens, osTokens) || !hasAnyToken(tokens, archTokens) {
			continue
		}
		score := assetFormatScore(asset.Name)
		if score > bestScore {
			bestScore = score
			best = asset
		}
	}
	if bestScore >= 0 {
		return best, nil
	}
	return githubReleaseAsset{}, fmt.Errorf("no release asset found for %s/%s", goos, goarch)
}

func osMatchTokens(goos string) []string {
	switch goos {
	case "darwin":
		return []string{"darwin", "macos", "osx"}
	case "linux":
		return []string{"linux"}
	case "windows":
		return []string{"windows", "win"}
	default:
		return []string{strings.ToLower(goos)}
	}
}

func archMatchTokens(goarch string) []string {
	switch goarch {
	case "amd64":
		return []string{"amd64", "x86_64", "x64"}
	case "arm64":
		return []string{"arm64", "aarch64"}
	default:
		return []string{strings.ToLower(goarch)}
	}
}

func isNonBinaryAsset(name string) bool {
	lower := strings.ToLower(name)
	for _, suffix := range []string{".txt", ".sha256", ".sha512", ".sig", ".asc", ".json", ".sbom", ".pem", ".pub"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

func splitAssetTokens(name string) []string {
	lower := strings.ToLower(name)
	return strings.FieldsFunc(lower, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	})
}

func hasAnyToken(tokens, want []string) bool {
	for _, token := range tokens {
		for _, w := range want {
			if token == w {
				return true
			}
		}
	}
	return false
}

func assetFormatScore(name string) int {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return 3
	case strings.HasSuffix(lower, ".zip"):
		return 2
	default:
		return 1
	}
}

func downloadAndReplaceBinary(asset githubReleaseAsset, targetPath, goos, expectedChecksum string, getenv func(string) string) (string, error) {
	targetDir := filepath.Dir(targetPath)

	downloadFile, err := os.CreateTemp(targetDir, ".mote-update-*")
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return "", fmt.Errorf("permission denied writing to %s (try running with sudo or reinstalling to a user-writable directory): %w", targetDir, err)
		}
		return "", err
	}
	downloadPath := downloadFile.Name()
	keepDownload := false
	defer func() {
		if !keepDownload {
			_ = os.Remove(downloadPath)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.BrowserDownloadURL, nil)
	if err != nil {
		_ = downloadFile.Close()
		return "", err
	}
	req.Header.Set("User-Agent", "mote/"+cliVersion)
	if isGitHubAPIHost(asset.BrowserDownloadURL) {
		if token := githubAuthToken(getenv); token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
	}

	resp, err := updateHTTPClient.Do(req)
	if err != nil {
		_ = downloadFile.Close()
		return "", fmt.Errorf("downloading %s: %w", asset.Name, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = downloadFile.Close()
		return "", fmt.Errorf("downloading %s: HTTP %s", asset.Name, client.StatusError(resp.StatusCode))
	}

	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(downloadFile, hasher), io.LimitReader(resp.Body, maxExtractedBinaryBytes))
	if closeErr := downloadFile.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	if err != nil {
		return "", fmt.Errorf("writing %s: %w", asset.Name, err)
	}
	if written == 0 {
		return "", fmt.Errorf("downloaded asset %s is empty", asset.Name)
	}

	actualChecksum := hex.EncodeToString(hasher.Sum(nil))
	if expectedChecksum != "" && !strings.EqualFold(actualChecksum, expectedChecksum) {
		return "", fmt.Errorf("checksum mismatch for %s: expected %s, got %s", asset.Name, expectedChecksum, actualChecksum)
	}

	lowerName := strings.ToLower(asset.Name)
	binaryPath := downloadPath
	isArchive := strings.HasSuffix(lowerName, ".tar.gz") || strings.HasSuffix(lowerName, ".tgz") || strings.HasSuffix(lowerName, ".zip")
	keepBinary := false
	if isArchive {
		var extractErr error
		if strings.HasSuffix(lowerName, ".zip") {
			binaryPath, extractErr = extractBinaryFromZip(downloadPath, targetDir, goos)
		} else {
			binaryPath, extractErr = extractBinaryFromTarGz(downloadPath, targetDir, goos)
		}
		if extractErr != nil {
			return "", extractErr
		}
		defer func() {
			if !keepBinary {
				_ = os.Remove(binaryPath)
			}
		}()
	}

	if err := os.Chmod(binaryPath, 0o755); err != nil {
		return "", fmt.Errorf("chmod new binary: %w", err)
	}
	if err := os.Rename(binaryPath, targetPath); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return "", fmt.Errorf("permission denied replacing %s: %w", targetPath, err)
		}
		return "", fmt.Errorf("replacing %s: %w", targetPath, err)
	}
	if isArchive {
		keepBinary = true
	} else {
		keepDownload = true
	}
	return actualChecksum, nil
}

func isMoteBinaryName(entryName, goos string) bool {
	cleaned := filepath.ToSlash(strings.TrimPrefix(entryName, "./"))
	if strings.HasPrefix(cleaned, "__MACOSX/") {
		return false
	}
	base := filepath.Base(cleaned)
	if strings.HasPrefix(base, "._") {
		return false
	}
	if goos == "windows" {
		return strings.EqualFold(base, "mote.exe") || strings.EqualFold(base, "mote")
	}
	return base == "mote"
}

func extractBinaryFromTarGz(archivePath, targetDir, goos string) (string, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	gzr, err := gzip.NewReader(f)
	if err != nil {
		return "", fmt.Errorf("invalid gzip archive: %w", err)
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("invalid tar archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		if !isMoteBinaryName(hdr.Name, goos) {
			continue
		}
		out, err := os.CreateTemp(targetDir, ".mote-bin-*")
		if err != nil {
			return "", err
		}
		outPath := out.Name()
		n, copyErr := io.Copy(out, io.LimitReader(tr, maxExtractedBinaryBytes))
		closeErr := out.Close()
		if copyErr != nil {
			_ = os.Remove(outPath)
			return "", fmt.Errorf("extracting %s: %w", hdr.Name, copyErr)
		}
		if closeErr != nil {
			_ = os.Remove(outPath)
			return "", closeErr
		}
		if n == 0 {
			_ = os.Remove(outPath)
			return "", fmt.Errorf("extracted binary %s is empty", hdr.Name)
		}
		return outPath, nil
	}
	return "", fmt.Errorf("mote binary not found in archive %s", filepath.Base(archivePath))
}

func extractBinaryFromZip(archivePath, targetDir, goos string) (string, error) {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return "", fmt.Errorf("invalid zip archive: %w", err)
	}
	defer zr.Close()

	for _, entry := range zr.File {
		if entry.FileInfo().IsDir() {
			continue
		}
		if !isMoteBinaryName(entry.Name, goos) {
			continue
		}
		rc, err := entry.Open()
		if err != nil {
			return "", err
		}
		out, err := os.CreateTemp(targetDir, ".mote-bin-*")
		if err != nil {
			_ = rc.Close()
			return "", err
		}
		outPath := out.Name()
		n, copyErr := io.Copy(out, io.LimitReader(rc, maxExtractedBinaryBytes))
		rcErr := rc.Close()
		closeErr := out.Close()
		if copyErr != nil {
			_ = os.Remove(outPath)
			return "", fmt.Errorf("extracting %s: %w", entry.Name, copyErr)
		}
		if rcErr != nil {
			_ = os.Remove(outPath)
			return "", rcErr
		}
		if closeErr != nil {
			_ = os.Remove(outPath)
			return "", closeErr
		}
		if n == 0 {
			_ = os.Remove(outPath)
			return "", fmt.Errorf("extracted binary %s is empty", entry.Name)
		}
		return outPath, nil
	}
	return "", fmt.Errorf("mote binary not found in archive %s", filepath.Base(archivePath))
}
