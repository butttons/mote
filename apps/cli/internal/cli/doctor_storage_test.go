package cli

import (
	"context"
	"errors"
	"github.com/butttons/mote/apps/cli/internal/client"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/butttons/mote/apps/cli/internal/daemon"
)

func writeStorageConfig(t *testing.T) (func(string) string, string) {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, ".config", "mote")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := `{"recordingStorage":{"type":"s3","endpoint":"https://s3.example.com","bucket":"recs","accessKeyId":"k","secretAccessKey":"s"}}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	getenv := func(k string) string {
		if k == "HOME" {
			return home
		}
		return ""
	}
	return getenv, client.ConfigDirFor(getenv)
}

func TestCheckRecordingStorageNotConfigured(t *testing.T) {
	home := t.TempDir()
	getenv := func(k string) string {
		if k == "HOME" {
			return home
		}
		return ""
	}
	check := checkRecordingStorage(getenv, client.ConfigDirFor(getenv))
	if !check.OK || check.Required {
		t.Fatalf("unconfigured storage should be an optional pass, got %+v", check)
	}
}

func TestCheckRecordingStorageProbeResult(t *testing.T) {
	getenv, dir := writeStorageConfig(t)
	orig := probeRecordingStorage
	defer func() { probeRecordingStorage = orig }()

	probeRecordingStorage = func(context.Context, daemon.RecordingStorageConfig) error {
		return errors.New("s3 PUT: HTTP 403: AccessDenied")
	}
	check := checkRecordingStorage(getenv, dir)
	if check.OK || !check.Required || !strings.Contains(check.Detail, "403") || check.Hint == "" {
		t.Fatalf("403 probe should fail the required check with a hint, got %+v", check)
	}

	probeRecordingStorage = func(context.Context, daemon.RecordingStorageConfig) error { return nil }
	if check := checkRecordingStorage(getenv, dir); !check.OK {
		t.Fatalf("successful probe should pass, got %+v", check)
	}
}
