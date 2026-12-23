package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunInstallAppBundleAutoArchivesAndPreservesMetadata(t *testing.T) {
	tmpDir := t.TempDir()
	appDir := filepath.Join(tmpDir, "DemoApp.app")
	if err := os.MkdirAll(filepath.Join(appDir, "Frameworks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "Info.plist"), []byte("<plist/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	execPath := filepath.Join(appDir, "DemoApp")
	if err := os.WriteFile(execPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(appDir, "Frameworks", "Current")
	if err := os.Symlink("A", linkPath); err != nil {
		t.Fatal(err)
	}

	var gotPath, gotQuery, gotContentType, gotFilename, gotAuth string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotContentType = r.Header.Get("Content-Type")
		gotFilename = r.Header.Get("X-Filename")
		gotAuth = r.Header.Get("Authorization")
		var err error
		gotBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":       true,
			"bundleId": "com.example.demo",
		})
	}))
	defer srv.Close()

	getenv := func(k string) string {
		switch k {
		case "MOTE_CONFIG_DIR":
			return tmpDir
		case "MOTE_HOSTS":
			return srv.URL
		case "MOTE_URL":
			return srv.URL
		case "MOTE_AUTH_TOKEN":
			return "secret-token"
		default:
			return ""
		}
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{"install", "sess_123", appDir, "--json"}, getenv, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d; stderr=%s", code, stderr.String())
	}
	if gotPath != "/api/sessions/sess_123/install" {
		t.Errorf("path = %q, want /api/sessions/sess_123/install", gotPath)
	}
	if gotQuery != "" {
		t.Errorf("query = %q, want empty", gotQuery)
	}
	if gotContentType != "application/octet-stream" {
		t.Errorf("Content-Type = %q, want application/octet-stream", gotContentType)
	}
	if gotFilename != "DemoApp.app.tar.gz" {
		t.Errorf("X-Filename = %q, want DemoApp.app.tar.gz", gotFilename)
	}
	if gotAuth != "Bearer secret-token" {
		t.Errorf("Authorization = %q, want Bearer secret-token", gotAuth)
	}

	// Verify tar.gz preserves directory root, executable bit, and symlink.
	gzr, err := gzip.NewReader(bytes.NewReader(gotBody))
	if err != nil {
		t.Fatalf("open gzip: %v", err)
	}
	defer gzr.Close()
	tr := tar.NewReader(gzr)
	sawPlist := false
	sawExec := false
	sawSymlink := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read tar: %v", err)
		}
		switch hdr.Name {
		case "DemoApp.app/Info.plist":
			sawPlist = true
		case "DemoApp.app/DemoApp":
			sawExec = true
			if hdr.Mode&0o111 == 0 {
				t.Errorf("DemoApp binary lost executable bit: mode=%o", hdr.Mode)
			}
		case "DemoApp.app/Frameworks/Current":
			sawSymlink = true
			if hdr.Typeflag != tar.TypeSymlink || hdr.Linkname != "A" {
				t.Errorf("symlink mismatch: type=%v linkname=%q", hdr.Typeflag, hdr.Linkname)
			}
		}
	}
	if !sawPlist || !sawExec || !sawSymlink {
		t.Fatalf("missing archive entries: plist=%v exec=%v symlink=%v", sawPlist, sawExec, sawSymlink)
	}

	if !strings.Contains(stdout.String(), `"bundleId": "com.example.demo"`) && !strings.Contains(stdout.String(), `"bundleId":"com.example.demo"`) {
		t.Errorf("unexpected stdout JSON: %s", stdout.String())
	}
}

func TestRunInstallAPKAndLaunch(t *testing.T) {
	tmpDir := t.TempDir()
	apkPath := filepath.Join(tmpDir, "app-debug.apk")
	payload := []byte("PK-fake-apk-bytes")
	if err := os.WriteFile(apkPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	var gotQuery, gotFilename string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		gotFilename = r.Header.Get("X-Filename")
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":       true,
			"bundleId": "com.example.android",
		})
	}))
	defer srv.Close()

	getenv := func(k string) string {
		switch k {
		case "MOTE_CONFIG_DIR":
			return tmpDir
		case "MOTE_HOSTS":
			return srv.URL
		case "MOTE_URL":
			return srv.URL
		default:
			return ""
		}
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{"install", "sess_android", apkPath, "--launch", "--format", "human"}, getenv, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d; stderr=%s", code, stderr.String())
	}
	if gotQuery != "launch=true" {
		t.Errorf("query = %q, want launch=true", gotQuery)
	}
	if gotFilename != "app-debug.apk" {
		t.Errorf("X-Filename = %q, want app-debug.apk", gotFilename)
	}
	if !bytes.Equal(gotBody, payload) {
		t.Errorf("uploaded bytes mismatch")
	}
	if !strings.Contains(stdout.String(), "Installed app-debug.apk (com.example.android) and launched on session sess_android.") {
		t.Errorf("unexpected human output: %q", stdout.String())
	}
}

func TestRunInstallTarGzDirectUploadWithAutoSession(t *testing.T) {
	tmpDir := t.TempDir()
	tarPath := filepath.Join(tmpDir, "MyApp.app.tar.gz")
	payload := []byte("fake-targz-bytes")
	if err := os.WriteFile(tarPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	var gotPath, gotFilename string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/sessions" && r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": "sess_auto", "status": "running", "platform": "ios"},
			})
			return
		}
		gotPath = r.URL.Path
		gotFilename = r.Header.Get("X-Filename")
		_, _ = io.ReadAll(r.Body)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "bundleId": "com.example.myapp"})
	}))
	defer srv.Close()

	getenv := func(k string) string {
		switch k {
		case "MOTE_CONFIG_DIR":
			return tmpDir
		case "MOTE_HOSTS":
			return srv.URL
		case "MOTE_URL":
			return srv.URL
		default:
			return ""
		}
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{"install", tarPath}, getenv, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d; stderr=%s", code, stderr.String())
	}
	if gotPath != "/api/sessions/sess_auto/install" {
		t.Errorf("path = %q, want /api/sessions/sess_auto/install", gotPath)
	}
	if gotFilename != "MyApp.app.tar.gz" {
		t.Errorf("X-Filename = %q, want MyApp.app.tar.gz", gotFilename)
	}
}

func TestRunInstallInvalidPaths(t *testing.T) {
	tmpDir := t.TempDir()
	plainDir := filepath.Join(tmpDir, "not-an-app")
	if err := os.MkdirAll(plainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	badFile := filepath.Join(tmpDir, "notes.txt")
	if err := os.WriteFile(badFile, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	getenv := func(string) string { return "" }

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{
			name: "missing path",
			args: []string{"install", "sess_1", filepath.Join(tmpDir, "does-not-exist.apk")},
			want: "failed to access",
		},
		{
			name: "non-app directory",
			args: []string{"install", "sess_1", plainDir},
			want: "not a .app bundle",
		},
		{
			name: "unsupported file extension",
			args: []string{"install", "sess_1", badFile},
			want: "unsupported app artifact",
		},
		{
			name: "no args",
			args: []string{"install"},
			want: "Usage: mote install",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(tc.args, getenv, &stdout, &stderr)
			if code == 0 {
				t.Fatalf("expected non-zero exit for %s", tc.name)
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Errorf("stderr = %q, want substring %q", stderr.String(), tc.want)
			}
		})
	}
}
