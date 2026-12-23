package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSafeRelPath(t *testing.T) {
	valid := map[string]string{
		"":                   "",
		".":                  "",
		"Documents":          "Documents",
		"Documents/db.sql":   "Documents/db.sql",
		"a/./b/c.txt":        "a/b/c.txt",
		"  Library/Caches  ": "Library/Caches",
	}
	for input, want := range valid {
		got, err := safeRelPath(input)
		if err != nil {
			t.Errorf("safeRelPath(%q) unexpected error: %v", input, err)
			continue
		}
		if got != want {
			t.Errorf("safeRelPath(%q) = %q, want %q", input, got, want)
		}
	}

	invalid := []string{
		"..",
		"../secret",
		"a/../../b",
		"/etc/passwd",
		"~/secret",
		`a\b`,
		"bad\x00path",
	}
	for _, input := range invalid {
		if _, err := safeRelPath(input); err == nil {
			t.Errorf("safeRelPath(%q) expected error, got nil", input)
		}
	}
}

func TestIsValidAppIDAndPrefsFile(t *testing.T) {
	if !isValidAppID("com.example.app-1_test") {
		t.Fatal("expected valid app id")
	}
	for _, bad := range []string{"", "--help", "../foo", "a/b"} {
		if isValidAppID(bad) {
			t.Errorf("isValidAppID(%q) = true, want false", bad)
		}
	}
	if !isValidPrefsFileName("com.example.app_preferences") {
		t.Fatal("expected valid prefs file name")
	}
	for _, bad := range []string{"", "../a", "a/b", "a\\b"} {
		if isValidPrefsFileName(bad) {
			t.Errorf("isValidPrefsFileName(%q) = true, want false", bad)
		}
	}
}

func TestResolveIOSSafeTargetRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(root, "escape.txt")
	if err := os.Symlink(outsideFile, linkPath); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveIOSSafeTarget(root, "escape.txt", false); err == nil {
		t.Fatal("expected read symlink escape to fail")
	}
	if _, err := resolveIOSSafeTarget(root, "escape.txt", true); err == nil {
		t.Fatal("expected write through symlink to fail")
	}
	insideFile := filepath.Join(root, "ok.txt")
	if err := os.WriteFile(insideFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveIOSSafeTarget(root, "ok.txt", false); err != nil {
		t.Fatalf("expected valid inside file to succeed: %v", err)
	}
}

func TestParseAndroidLsOutput(t *testing.T) {
	raw := `total 12
drwxrwx--x 2 u0_a123 u0_a123 4096 1700000000 .
drwxrwx--x 5 u0_a123 u0_a123 4096 1700000000 ..
drwxrwx--x 2 u0_a123 u0_a123 4096 1700000001 shared_prefs
-rw-rw---- 1 u0_a123 u0_a123   42 1700000002 config.json
`
	entries := parseAndroidLsOutput(raw)
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2", len(entries))
	}
	if entries[0].Name != "config.json" || entries[0].IsDir || entries[0].Size != 42 {
		t.Errorf("unexpected first entry: %+v", entries[0])
	}
	if entries[1].Name != "shared_prefs" || !entries[1].IsDir {
		t.Errorf("unexpected second entry: %+v", entries[1])
	}
}

func TestAndroidSharedPrefsXMLRoundTrip(t *testing.T) {
	sample := []byte(`<?xml version='1.0' encoding='utf-8' standalone='yes' ?>
<map>
    <string name="user">alice</string>
    <int name="count" value="7" />
    <boolean name="onboarded" value="true" />
    <float name="ratio" value="1.5" />
</map>`)
	entries, err := parseAndroidSharedPrefsXML(sample)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 {
		t.Fatalf("got %d entries, want 4", len(entries))
	}
	entries, err = mutatePrefEntries(entries, "count", "9", "int", false)
	if err != nil {
		t.Fatal(err)
	}
	entries, err = mutatePrefEntries(entries, "user", "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	encoded := encodeAndroidSharedPrefsXML(entries)
	reparsed, err := parseAndroidSharedPrefsXML(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(reparsed) != 3 {
		t.Fatalf("got %d reparsed entries, want 3", len(reparsed))
	}
	if reparsed[0].Key != "count" || reparsed[0].Value != int64(9) {
		t.Errorf("unexpected count entry: %+v", reparsed[0])
	}
}

func TestInferPrefType(t *testing.T) {
	cases := map[string]string{
		"true":  "bool",
		"FALSE": "bool",
		"42":    "int",
		"3.14":  "float",
		"hello": "string",
	}
	for in, want := range cases {
		if got := inferPrefType(in); got != want {
			t.Errorf("inferPrefType(%q) = %q, want %q", in, got, want)
		}
	}
}
