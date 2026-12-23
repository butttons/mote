package cli

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func makeTarGzArchive(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	for name, data := range files {
		hdr := &tar.Header{
			Name: name,
			Mode: 0o755,
			Size: int64(len(data)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header: %v", err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatalf("write tar body: %v", err)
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

func makeZipArchive(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create zip entry: %v", err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatalf("write zip entry: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func envMap(values map[string]string) func(string) string {
	return func(key string) string {
		if values == nil {
			return ""
		}
		return values[key]
	}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func withUpdateTestHooks(t *testing.T, version, execPath, resolvedPath, goos, goarch string) {
	t.Helper()
	origVersion := cliVersion
	origExec := updateExecutablePath
	origEval := updateEvalSymlinks
	origOS := updateCurrentOS
	origArch := updateCurrentArch
	origClient := updateHTTPClient

	cliVersion = version
	updateExecutablePath = func() (string, error) { return execPath, nil }
	updateEvalSymlinks = func(path string) (string, error) {
		if resolvedPath != "" {
			return resolvedPath, nil
		}
		return filepath.EvalSymlinks(path)
	}
	updateCurrentOS = func() string { return goos }
	updateCurrentArch = func() string { return goarch }
	updateHTTPClient = &http.Client{}

	t.Cleanup(func() {
		cliVersion = origVersion
		updateExecutablePath = origExec
		updateEvalSymlinks = origEval
		updateCurrentOS = origOS
		updateCurrentArch = origArch
		updateHTTPClient = origClient
	})
}

func TestUpdateAlreadyUpToDate(t *testing.T) {
	tmpDir := t.TempDir()
	binPath := filepath.Join(tmpDir, "mote")
	if err := os.WriteFile(binPath, []byte("current-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	withUpdateTestHooks(t, "0.2.0", binPath, binPath, "darwin", "arm64")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(githubRelease{
			TagName: "v0.2.0",
			Assets:  []githubReleaseAsset{},
		})
	}))
	defer srv.Close()

	getenv := envMap(map[string]string{
		"MOTE_UPDATE_API_URL": srv.URL + "/repos/butttons/mote/releases/latest",
	})

	// JSON output
	code, stdout, stderr := runCLI(t, []string{"update", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("expected exit 0, got code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	var got updateResult
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("invalid json output: %v\n%s", err, stdout)
	}
	if got.Current != "0.2.0" || got.Latest != "0.2.0" || !got.UpToDate || got.Updated {
		t.Fatalf("unexpected up-to-date result: %+v", got)
	}

	// Human output + newer local version (0.3.0 vs latest 0.2.0)
	cliVersion = "0.3.0"
	code, stdout, stderr = runCLI(t, []string{"update"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("expected exit 0, got code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "already up to date") {
		t.Fatalf("expected up-to-date message, got %q", stdout)
	}
}

func TestUpdateCheckFlagDoesNotModifyBinary(t *testing.T) {
	tmpDir := t.TempDir()
	binPath := filepath.Join(tmpDir, "mote")
	origContent := []byte("original-binary-v0.2.0")
	if err := os.WriteFile(binPath, origContent, 0o755); err != nil {
		t.Fatal(err)
	}
	withUpdateTestHooks(t, "0.2.0", binPath, binPath, "darwin", "arm64")

	downloadCalled := false
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/download/mote-darwin-arm64.tar.gz" {
			downloadCalled = true
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(githubRelease{
			TagName: "v0.3.0",
			Assets: []githubReleaseAsset{
				{Name: "mote-darwin-arm64.tar.gz", BrowserDownloadURL: srv.URL + "/download/mote-darwin-arm64.tar.gz"},
			},
		})
	}))
	defer srv.Close()

	getenv := envMap(map[string]string{
		"MOTE_UPDATE_API_URL": srv.URL + "/repos/butttons/mote/releases/latest",
	})

	code, stdout, stderr := runCLI(t, []string{"update", "--check", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("expected exit 0, got code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if downloadCalled {
		t.Fatalf("--check must not download release asset")
	}

	var got updateResult
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, stdout)
	}
	if got.Current != "0.2.0" || got.Latest != "0.3.0" || got.UpToDate || !got.UpdateAvailable || got.Updated || !got.CheckedOnly {
		t.Fatalf("unexpected --check result: %+v", got)
	}

	after, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, origContent) {
		t.Fatalf("--check modified binary: got %q", after)
	}
}

func TestUpdateTarGzDownloadChecksumAndAtomicReplace(t *testing.T) {
	tmpDir := t.TempDir()
	binPath := filepath.Join(tmpDir, "mote")
	if err := os.WriteFile(binPath, []byte("old-binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	withUpdateTestHooks(t, "0.2.0", binPath, binPath, "darwin", "arm64")

	newBinContent := []byte("#!/bin/sh\necho mote-v0.3.0\n")
	archiveBytes := makeTarGzArchive(t, map[string][]byte{
		"mote": newBinContent,
	})
	archiveSHA := sha256Hex(archiveBytes)
	checksumsTxt := fmt.Sprintf("%s  mote-darwin-arm64.tar.gz\n", archiveSHA)

	var requestedPath string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/butttons/mote/releases/latest":
			requestedPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v0.3.0",
				Assets: []githubReleaseAsset{
					{Name: "mote-linux-amd64.tar.gz", BrowserDownloadURL: srv.URL + "/assets/mote-linux-amd64.tar.gz"},
					{Name: "mote-darwin-arm64.tar.gz", BrowserDownloadURL: srv.URL + "/assets/mote-darwin-arm64.tar.gz"},
					{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/assets/checksums.txt"},
				},
			})
		case "/assets/mote-darwin-arm64.tar.gz":
			_, _ = w.Write(archiveBytes)
		case "/assets/checksums.txt":
			_, _ = w.Write([]byte(checksumsTxt))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	getenv := envMap(map[string]string{
		"MOTE_UPDATE_API_URL": srv.URL + "/repos/butttons/mote/releases/latest",
	})

	code, stdout, stderr := runCLI(t, []string{"update", "--json"}, getenv)
	if code != 0 || stderr != "" {
		t.Fatalf("expected exit 0, got code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if requestedPath != "/repos/butttons/mote/releases/latest" {
		t.Fatalf("unexpected api path: %q", requestedPath)
	}

	var got updateResult
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, stdout)
	}
	if !got.Updated || got.Current != "0.2.0" || got.Latest != "0.3.0" || got.Asset != "mote-darwin-arm64.tar.gz" || got.Checksum != archiveSHA {
		t.Fatalf("unexpected update result: %+v", got)
	}

	replaced, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(replaced, newBinContent) {
		t.Fatalf("binary content mismatch: got %q want %q", replaced, newBinContent)
	}
	info, err := os.Stat(binPath)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o755 {
		t.Fatalf("expected binary mode 0755, got %o", info.Mode().Perm())
	}

	// Ensure no temporary files remain in the executable directory.
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "mote" {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("expected only 'mote' in target dir, got %v", names)
	}
}

func TestUpdateRawBinaryAndZipAndVersionFlag(t *testing.T) {
	t.Run("raw binary with --version and alias upgrade", func(t *testing.T) {
		tmpDir := t.TempDir()
		binPath := filepath.Join(tmpDir, "mote")
		if err := os.WriteFile(binPath, []byte("old-binary"), 0o755); err != nil {
			t.Fatal(err)
		}
		withUpdateTestHooks(t, "0.2.0", binPath, binPath, "linux", "amd64")

		rawBin := []byte("raw-linux-amd64-binary-v0.4.0")
		checksumsTxt := fmt.Sprintf("%s *mote-linux-amd64\n", sha256Hex(rawBin))

		var requestedTagPath string
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/repos/butttons/mote/releases/tags/v0.4.0":
				requestedTagPath = r.URL.Path
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(githubRelease{
					TagName: "v0.4.0",
					Assets: []githubReleaseAsset{
						{Name: "mote-linux-amd64", BrowserDownloadURL: srv.URL + "/assets/mote-linux-amd64"},
						{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/assets/checksums.txt"},
					},
				})
			case "/assets/mote-linux-amd64":
				_, _ = w.Write(rawBin)
			case "/assets/checksums.txt":
				_, _ = w.Write([]byte(checksumsTxt))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		getenv := envMap(map[string]string{
			"MOTE_UPDATE_API_URL": srv.URL + "/repos/butttons/mote/releases/latest",
		})

		code, stdout, stderr := runCLI(t, []string{"upgrade", "--version", "0.4.0"}, getenv)
		if code != 0 || stderr != "" {
			t.Fatalf("expected exit 0, got code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		if requestedTagPath != "/repos/butttons/mote/releases/tags/v0.4.0" {
			t.Fatalf("unexpected tag path: %q", requestedTagPath)
		}
		replaced, err := os.ReadFile(binPath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(replaced, rawBin) {
			t.Fatalf("expected raw binary replacement, got %q", replaced)
		}
	})

	t.Run("zip archive with self-update alias", func(t *testing.T) {
		tmpDir := t.TempDir()
		binPath := filepath.Join(tmpDir, "mote")
		if err := os.WriteFile(binPath, []byte("old-binary"), 0o755); err != nil {
			t.Fatal(err)
		}
		withUpdateTestHooks(t, "0.2.0", binPath, binPath, "darwin", "amd64")

		wantBin := []byte("zip-extracted-mote-binary")
		zipBytes := makeZipArchive(t, map[string][]byte{
			"mote-darwin-amd64/mote": wantBin,
		})

		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/releases/latest":
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(githubRelease{
					TagName: "v0.5.0",
					Assets: []githubReleaseAsset{
						{Name: "mote-darwin-amd64.zip", BrowserDownloadURL: srv.URL + "/assets/mote-darwin-amd64.zip"},
					},
				})
			case "/assets/mote-darwin-amd64.zip":
				_, _ = w.Write(zipBytes)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		getenv := envMap(map[string]string{
			"MOTE_UPDATE_API_URL": srv.URL + "/releases",
		})

		code, stdout, stderr := runCLI(t, []string{"self-update"}, getenv)
		if code != 0 || stderr != "" {
			t.Fatalf("expected exit 0, got code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		if !strings.Contains(stdout, "v0.2.0 -> v0.5.0") {
			t.Fatalf("unexpected stdout: %q", stdout)
		}
		replaced, err := os.ReadFile(binPath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(replaced, wantBin) {
			t.Fatalf("expected zip-extracted binary, got %q", replaced)
		}
	})
}

func TestUpdateChecksumMismatchRejected(t *testing.T) {
	tmpDir := t.TempDir()
	binPath := filepath.Join(tmpDir, "mote")
	origContent := []byte("original-trusted-binary")
	if err := os.WriteFile(binPath, origContent, 0o755); err != nil {
		t.Fatal(err)
	}
	withUpdateTestHooks(t, "0.2.0", binPath, binPath, "linux", "arm64")

	archiveBytes := makeTarGzArchive(t, map[string][]byte{
		"mote": []byte("tampered-binary"),
	})
	badChecksum := strings.Repeat("0", 64)
	checksumsTxt := fmt.Sprintf("%s  mote-linux-arm64.tar.gz\n", badChecksum)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v0.3.0",
				Assets: []githubReleaseAsset{
					{Name: "mote-linux-arm64.tar.gz", BrowserDownloadURL: srv.URL + "/assets/mote-linux-arm64.tar.gz"},
					{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/assets/checksums.txt"},
				},
			})
		case "/assets/mote-linux-arm64.tar.gz":
			_, _ = w.Write(archiveBytes)
		case "/assets/checksums.txt":
			_, _ = w.Write([]byte(checksumsTxt))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	getenv := envMap(map[string]string{
		"MOTE_UPDATE_API_URL": srv.URL + "/releases/latest",
	})

	code, _, stderr := runCLI(t, []string{"update"}, getenv)
	if code == 0 {
		t.Fatalf("expected non-zero exit on checksum mismatch")
	}
	if !strings.Contains(stderr, "checksum mismatch") {
		t.Fatalf("expected checksum mismatch error, got %q", stderr)
	}

	// Original binary must remain completely untouched.
	after, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, origContent) {
		t.Fatalf("binary was modified despite checksum mismatch: got %q", after)
	}

	// Temp files must be cleaned up.
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "mote" {
		t.Fatalf("expected temp files cleaned up, found %d entries", len(entries))
	}
}

func TestUpdateHomebrewInstallDetection(t *testing.T) {
	t.Run("detects /opt/homebrew/Cellar and suggests brew upgrade mote", func(t *testing.T) {
		execPath := "/opt/homebrew/bin/mote"
		resolved := "/opt/homebrew/Cellar/mote/0.2.0/bin/mote"
		withUpdateTestHooks(t, "0.2.0", execPath, resolved, "darwin", "arm64")

		apiCalled := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			apiCalled = true
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		getenv := envMap(map[string]string{
			"MOTE_UPDATE_API_URL": srv.URL + "/releases/latest",
		})

		code, stdout, stderr := runCLI(t, []string{"update"}, getenv)
		if code == 0 {
			t.Fatalf("expected non-zero exit when refusing Homebrew self-update without --force")
		}
		if apiCalled {
			t.Fatalf("expected Homebrew detection before API request")
		}
		if !strings.Contains(stderr, "brew upgrade mote") {
			t.Fatalf("expected brew upgrade mote suggestion in stderr, got stdout=%q stderr=%q", stdout, stderr)
		}

		// JSON output for Homebrew detection
		code, stdout, stderr = runCLI(t, []string{"update", "--json"}, getenv)
		if code == 0 {
			t.Fatalf("expected non-zero exit on --json Homebrew refusal")
		}
		var got updateResult
		if err := json.Unmarshal([]byte(stdout), &got); err != nil {
			t.Fatalf("invalid json: %v\n%s (stderr=%q)", err, stdout, stderr)
		}
		if !got.Homebrew || got.Suggestion != "brew upgrade mote" || got.Updated {
			t.Fatalf("unexpected Homebrew json result: %+v", got)
		}
	})

	t.Run("detects /usr/local/Cellar and allows --check", func(t *testing.T) {
		execPath := "/usr/local/bin/mote"
		resolved := "/usr/local/Cellar/mote/0.2.0/bin/mote"
		withUpdateTestHooks(t, "0.2.0", execPath, resolved, "darwin", "amd64")

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(githubRelease{TagName: "v0.3.0"})
		}))
		defer srv.Close()

		getenv := envMap(map[string]string{
			"MOTE_UPDATE_API_URL": srv.URL + "/releases/latest",
		})

		code, stdout, stderr := runCLI(t, []string{"update", "--check"}, getenv)
		if code != 0 || stderr != "" {
			t.Fatalf("expected --check to succeed on Homebrew install, got code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		if !strings.Contains(stdout, "brew upgrade mote") {
			t.Fatalf("expected brew upgrade mote hint in --check output, got %q", stdout)
		}
	})

	t.Run("--force overrides Homebrew detection", func(t *testing.T) {
		cellarDir := filepath.Join(t.TempDir(), "opt", "homebrew", "Cellar", "mote", "0.2.0", "bin")
		if err := os.MkdirAll(cellarDir, 0o755); err != nil {
			t.Fatal(err)
		}
		binPath := filepath.Join(cellarDir, "mote")
		if err := os.WriteFile(binPath, []byte("old-brew-bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		withUpdateTestHooks(t, "0.2.0", binPath, binPath, "darwin", "arm64")

		wantBin := []byte("forced-new-bin")
		archiveBytes := makeTarGzArchive(t, map[string][]byte{"mote": wantBin})

		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/releases/latest":
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(githubRelease{
					TagName: "v0.3.0",
					Assets: []githubReleaseAsset{
						{Name: "mote-darwin-arm64.tar.gz", BrowserDownloadURL: srv.URL + "/assets/mote-darwin-arm64.tar.gz"},
					},
				})
			case "/assets/mote-darwin-arm64.tar.gz":
				_, _ = w.Write(archiveBytes)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		getenv := envMap(map[string]string{
			"MOTE_UPDATE_API_URL": srv.URL + "/releases/latest",
		})

		code, _, stderr := runCLI(t, []string{"update", "--force"}, getenv)
		if code != 0 || stderr != "" {
			t.Fatalf("expected --force to override Homebrew detection, got code=%d stderr=%q", code, stderr)
		}
		got, err := os.ReadFile(binPath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, wantBin) {
			t.Fatalf("expected binary replaced with --force, got %q", got)
		}
	})
}

func TestCompareSemverAndHelpWiring(t *testing.T) {
	cases := []struct {
		a, b string
		want int
		ok   bool
	}{
		{"0.2.0", "v0.2.0", 0, true},
		{"0.2.0", "v0.2.1", -1, true},
		{"0.10.0", "0.2.0", 1, true},
		{"1.0.0-rc.1", "1.0.0", -1, true},
		{"1.0.0-alpha.2", "1.0.0-alpha.10", -1, true},
		{"0.2.0+build.5", "0.2.0", 0, true},
		{"dev", "0.2.0", 0, false},
	}
	for _, tc := range cases {
		got, ok := compareSemver(tc.a, tc.b)
		if ok != tc.ok || got != tc.want {
			t.Errorf("compareSemver(%q, %q) = (%d, %v), want (%d, %v)", tc.a, tc.b, got, ok, tc.want, tc.ok)
		}
	}

	// Ensure --version still works standalone while update --help shows update usage.
	code, stdout, stderr := runCLI(t, []string{"--version"}, envMap(nil))
	if code != 0 || stderr != "" || strings.TrimSpace(stdout) != cliVersion {
		t.Fatalf("--version failed: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, []string{"update", "--help"}, envMap(nil))
	if code != 0 || stderr != "" || !strings.Contains(stdout, "mote update [--check]") {
		t.Fatalf("update --help failed: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, []string{"--help"}, envMap(nil))
	if code != 0 || stderr != "" || !strings.Contains(stdout, "mote update|upgrade|self-update") {
		t.Fatalf("--help missing update command: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestUpdateCheck404GivesHelpfulMessage(t *testing.T) {
	withUpdateTestHooks(t, "0.1.0", "/usr/local/bin/mote", "/usr/local/bin/mote", "darwin", "arm64")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Not Found"}`))
	}))
	defer srv.Close()

	getenv := envMap(map[string]string{
		"MOTE_UPDATE_API_URL": srv.URL + "/releases/latest",
	})

	code, _, stderr := runCLI(t, []string{"update", "--check"}, getenv)
	if code == 0 {
		t.Fatalf("expected non-zero exit on 404")
	}
	if !strings.Contains(stderr, "no published release found") || !strings.Contains(stderr, "GITHUB_TOKEN") {
		t.Fatalf("expected helpful 404 error message, got stderr=%q", stderr)
	}
}
