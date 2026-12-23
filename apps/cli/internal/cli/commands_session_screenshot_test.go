package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScreenshotShortOutFlagAndUnexpectedArgs(t *testing.T) {
	pngBytes := []byte("\x89PNG\r\n\x1a\nfake")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/sessions/sess_1/screenshot":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"url":  "/api/artifacts/shot.png",
				"name": "sess_1-server.png",
			})
		case "/api/artifacts/shot.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	getenv := testGetenv(t.TempDir(), map[string]string{"MOTE_URL": srv.URL})

	t.Run("-o alias writes to requested path", func(t *testing.T) {
		outPath := filepath.Join(t.TempDir(), "nested", "capture.png")
		code, stdout, stderr := runCLI(t, []string{"screenshot", "sess_1", "-o", outPath, "--json"}, getenv)
		if code != 0 || stderr != "" {
			t.Fatalf("expected success, got code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		got, err := os.ReadFile(outPath)
		if err != nil {
			t.Fatalf("expected screenshot at %s: %v", outPath, err)
		}
		if string(got) != string(pngBytes) {
			t.Fatalf("unexpected screenshot bytes: %q", got)
		}
	})

	t.Run("-o=path alias writes to requested path", func(t *testing.T) {
		outPath := filepath.Join(t.TempDir(), "eq.png")
		code, _, stderr := runCLI(t, []string{"screenshot", "sess_1", "-o=" + outPath}, getenv)
		if code != 0 || stderr != "" {
			t.Fatalf("expected success, got code=%d stderr=%q", code, stderr)
		}
		if _, err := os.Stat(outPath); err != nil {
			t.Fatalf("expected screenshot at %s: %v", outPath, err)
		}
	})

	t.Run("-o without value fails loudly", func(t *testing.T) {
		code, _, stderr := runCLI(t, []string{"screenshot", "sess_1", "-o"}, getenv)
		if code == 0 || !strings.Contains(stderr, "--out (-o) requires a file path") {
			t.Fatalf("expected error for missing -o value, got code=%d stderr=%q", code, stderr)
		}
	})

	t.Run("unknown short flag fails loudly instead of silently saving to CWD", func(t *testing.T) {
		code, _, stderr := runCLI(t, []string{"screenshot", "sess_1", "-x", "foo.png"}, getenv)
		if code == 0 || !strings.Contains(stderr, "unexpected argument(s)") {
			t.Fatalf("expected error for unknown flag args, got code=%d stderr=%q", code, stderr)
		}
	})
}
