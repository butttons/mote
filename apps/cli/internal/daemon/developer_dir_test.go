package daemon

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestSanitizeDeveloperDirKeepsValidDir(t *testing.T) {
	valid := t.TempDir()
	unsetCalled := false
	var warn bytes.Buffer
	SanitizeDeveloperDir(
		func(string) string { return valid },
		func(string) error { unsetCalled = true; return nil },
		&warn,
	)
	if unsetCalled {
		t.Fatalf("expected valid DEVELOPER_DIR to be kept")
	}
	if warn.Len() != 0 {
		t.Fatalf("expected no warning for valid DEVELOPER_DIR, got %q", warn.String())
	}
}

func TestSanitizeDeveloperDirWarnsAndClearsMissingDir(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "deleted-Xcode.app", "Contents", "Developer")
	calls := 0
	var warn bytes.Buffer
	SanitizeDeveloperDir(
		func(string) string { return missing },
		func(string) error { calls++; return nil },
		&warn,
	)
	if calls != 1 {
		t.Fatalf("unset calls = %d; want 1", calls)
	}
	got := warn.String()
	if !strings.Contains(got, "DEVELOPER_DIR") || !strings.Contains(got, missing) || !strings.Contains(got, "warning") {
		t.Fatalf("warning missing details: %q", got)
	}
}

func TestSanitizeDeveloperDirLeavesEmptyUntouched(t *testing.T) {
	unsetCalled := false
	var warn bytes.Buffer
	SanitizeDeveloperDir(
		func(string) string { return "" },
		func(string) error { unsetCalled = true; return nil },
		&warn,
	)
	if unsetCalled {
		t.Fatalf("expected empty DEVELOPER_DIR to be left untouched")
	}
	if warn.Len() != 0 {
		t.Fatalf("expected no warning for empty DEVELOPER_DIR, got %q", warn.String())
	}
}

func TestSanitizeDeveloperDirLogsUnsetFailure(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone")
	var warn bytes.Buffer
	SanitizeDeveloperDir(
		func(string) string { return missing },
		func(string) error { return errors.New("unset failed") },
		&warn,
	)
	if !strings.Contains(warn.String(), "unset failed") {
		t.Fatalf("expected unset failure in warning, got %q", warn.String())
	}
}
