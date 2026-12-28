package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/butttons/mote/apps/cli/internal/client"
)

func TestFindRepoRoot(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	root, err := findRepoRoot(cwd)
	if err != nil {
		t.Fatalf("findRepoRoot(%q): %v", cwd, err)
	}
	if !fileExists(filepath.Join(root, "apps", "cli", "go.mod")) {
		t.Fatalf("expected apps/cli/go.mod under %q", root)
	}
	if !fileExists(filepath.Join(root, "apps", "web", "package.json")) {
		t.Fatalf("expected apps/web/package.json under %q", root)
	}

	// Deep subdirectory resolves to the same root.
	nested := filepath.Join(root, "apps", "cli", "cmd", "motex")
	got, err := findRepoRoot(nested)
	if err != nil {
		t.Fatalf("findRepoRoot(%q): %v", nested, err)
	}
	if got != root {
		t.Fatalf("got %q, want %q", got, root)
	}

	// Outside any mote repo should return an error.
	tmp := t.TempDir()
	if _, err := findRepoRoot(tmp); err == nil {
		t.Fatalf("expected error for temp dir %q", tmp)
	}
}

func TestHelpAndUnknownCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--help"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("run(--help) = %d, want %d; stderr=%s", code, exitOK, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{"dev", "build", "verify-bundle", "test", "fuzz", "release", "deploy", "conformance", "bench"} {
		if !strings.Contains(out, want) {
			t.Errorf("root help missing command %q:\n%s", want, out)
		}
	}

	// Subcommand help.
	subcmds := []string{"dev", "build", "verify-bundle", "test", "fuzz", "release", "deploy", "conformance", "bench"}
	for _, cmd := range subcmds {
		stdout.Reset()
		stderr.Reset()
		code := run([]string{cmd, "--help"}, &stdout, &stderr)
		if code != exitOK {
			t.Errorf("run(%s --help) = %d, want %d", cmd, code, exitOK)
		}
		if stdout.Len()+stderr.Len() == 0 {
			t.Errorf("run(%s --help) produced no output", cmd)
		}
	}

	// Unknown command returns exitUsage (2).
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"does-not-exist"}, &stdout, &stderr); code != exitUsage {
		t.Fatalf("run(does-not-exist) = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr.String(), "unknown command") {
		t.Errorf("expected unknown command message, got: %s", stderr.String())
	}
}

func TestReleaseCheckAgainstRepo(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"release", "check"}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("release check failed (code %d): stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "check-release-sync: ok (v") {
		t.Fatalf("unexpected output: %q", stdout.String())
	}
}

func TestReleaseNotesAgainstRepo(t *testing.T) {
	// Branch names in GITHUB_REF_NAME (like "main" on CI pushes) must not be
	// mistaken for release tags.
	t.Setenv("GITHUB_REF_NAME", "main")
	t.Setenv("VERSION", "")

	var stdout, stderr bytes.Buffer
	code := run([]string{"release", "notes"}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("release notes failed (code %d): stderr=%s", code, stderr.String())
	}
	out := stdout.String()
	if !strings.HasPrefix(out, "## mote v") {
		t.Fatalf("expected markdown header, got:\n%s", out)
	}
	if !strings.Contains(out, "\n- ") {
		t.Fatalf("expected bullet highlights, got:\n%s", out)
	}

	// Non-existent version fails with exitFail.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"release", "notes", "99.99.99"}, &stdout, &stderr); code != exitFail {
		t.Fatalf("release notes 99.99.99 = %d, want %d", code, exitFail)
	}
}

func TestSyncViewerAssets(t *testing.T) {
	tmp := t.TempDir()
	dist := filepath.Join(tmp, "dist")
	assets := filepath.Join(tmp, "assets")

	if err := os.MkdirAll(filepath.Join(dist, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(assets, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assets, ".gitkeep"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assets, "stale.js"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dist, "index.html"), []byte("<div id=\"app\"></div>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dist, "assets", "app.js"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dist, "assets", "app.js.map"), []byte("map"), 0o644); err != nil {
		t.Fatal(err)
	}

	total, err := syncViewerAssets(dist, assets)
	if err != nil {
		t.Fatalf("syncViewerAssets: %v", err)
	}
	if total <= 0 {
		t.Fatalf("expected positive byte count, got %d", total)
	}
	if !fileExists(filepath.Join(assets, ".gitkeep")) {
		t.Error(".gitkeep was deleted")
	}
	if fileExists(filepath.Join(assets, "stale.js")) {
		t.Error("stale.js was not removed")
	}
	if !fileExists(filepath.Join(assets, "index.html")) {
		t.Error("index.html missing")
	}
	if !fileExists(filepath.Join(assets, "assets", "app.js")) {
		t.Error("assets/app.js missing")
	}
	if fileExists(filepath.Join(assets, "assets", "app.js.map")) {
		t.Error("assets/app.js.map should have been skipped")
	}
}

func TestBuildWebOnlyFlags(t *testing.T) {
	var stdout, stderr bytes.Buffer
	// --web-only and --skip-web are mutually exclusive.
	code := run([]string{"build", "--web-only", "--skip-web"}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("build --web-only --skip-web = %d, want %d; stderr=%s", code, exitUsage, stderr.String())
	}
	if !strings.Contains(stderr.String(), "cannot be used together") {
		t.Errorf("expected mutual exclusion message, got: %s", stderr.String())
	}

	// --web-only should appear in build --help.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"build", "--help"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("build --help = %d, want %d", code, exitOK)
	}
	if !strings.Contains(stderr.String()+stdout.String(), "--web-only") {
		t.Errorf("build --help missing --web-only:\n%s%s", stdout.String(), stderr.String())
	}
}

func TestConformanceCheckParity(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"conformance", "--check-parity"}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("conformance --check-parity = %d, want %d; stdout=%s stderr=%s", code, exitOK, stdout.String(), stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "PASS: 100%") {
		t.Errorf("expected PASS: 100%% in output:\n%s", out)
	}
	if !strings.Contains(out, "38/38 (100%)") {
		t.Errorf("expected 38/38 (100%%) in output:\n%s", out)
	}

	// JSON mode.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"conformance", "--check-parity", "--json"}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("conformance --check-parity --json = %d, want %d; stderr=%s", code, exitOK, stderr.String())
	}
	var summary confParitySummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatalf("invalid JSON from --check-parity --json: %v\n%s", err, stdout.String())
	}
	if !summary.OK {
		t.Errorf("expected summary.OK = true, missing=%v", summary.Missing)
	}
	if summary.CoveredCliCommands != 38 || summary.RegistryCliCommands != 45 {
		t.Errorf("got %d/%d covered CLI commands, want 38/45", summary.CoveredCliCommands, summary.RegistryCliCommands)
	}
	if len(summary.Missing) != 0 {
		t.Errorf("expected 0 missing commands, got %v", summary.Missing)
	}
	if len(summary.NoCliEntries) == 0 {
		t.Errorf("expected at least 1 no-CLI gap entry (raw input)")
	}
}

func TestConformanceInvalidFlags(t *testing.T) {
	cases := [][]string{
		{"conformance", "--platform", "windows"},
		{"conformance", "--suite", "nope"},
		{"conformance", "--fuzz", "-1"},
	}
	for _, args := range cases {
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != exitUsage {
			t.Errorf("run(%v) = %d, want %d; stderr=%s", args, code, exitUsage, stderr.String())
		}
	}
}

func TestConformanceParallelFlagParsing(t *testing.T) {
	// Default is true.
	var opts confOptions
	var stderr bytes.Buffer
	fs := newConfFlagSet(&opts, &stderr)
	if err := fs.Parse(nil); err != nil {
		t.Fatalf("parse default flags: %v", err)
	}
	if !opts.parallel {
		t.Errorf("expected default --parallel to be true")
	}

	// Explicit --parallel=false disables concurrency.
	opts = confOptions{}
	stderr.Reset()
	fs = newConfFlagSet(&opts, &stderr)
	if err := fs.Parse([]string{"--parallel=false"}); err != nil {
		t.Fatalf("parse --parallel=false: %v", err)
	}
	if opts.parallel {
		t.Errorf("expected --parallel=false to set parallel=false")
	}

	// Explicit --parallel=true keeps concurrency enabled.
	opts = confOptions{}
	stderr.Reset()
	fs = newConfFlagSet(&opts, &stderr)
	if err := fs.Parse([]string{"--parallel=true"}); err != nil {
		t.Fatalf("parse --parallel=true: %v", err)
	}
	if !opts.parallel {
		t.Errorf("expected --parallel=true to set parallel=true")
	}

	// Help text advertises --parallel.
	var stdout bytes.Buffer
	stderr.Reset()
	if code := run([]string{"conformance", "--help"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("conformance --help = %d, want %d", code, exitOK)
	}
	if !strings.Contains(stderr.String()+stdout.String(), "--parallel") {
		t.Errorf("conformance --help missing --parallel flag:\n%s%s", stdout.String(), stderr.String())
	}
}

func TestConformanceLanePartitioning(t *testing.T) {
	wantLaneB := map[string]bool{
		"lifecycle.lease_persist":    true,
		"lifecycle.state":            true,
		"lifecycle.recordings_share": true,
	}

	assertCoverage := func(t *testing.T, suite string, fuzz int, parallel bool, laneA, laneB []confIndexedCase) {
		t.Helper()
		var expected []string
		for _, spec := range conformanceCases {
			if confSuiteSelected(spec, suite, fuzz) {
				expected = append(expected, spec.id)
			}
		}
		seen := make(map[string]int, len(expected))
		byIndex := make([]string, len(expected))
		for _, item := range append(append([]confIndexedCase(nil), laneA...), laneB...) {
			if item.index < 0 || item.index >= len(expected) {
				t.Fatalf("index %d out of range [0, %d)", item.index, len(expected))
			}
			if byIndex[item.index] != "" {
				t.Fatalf("duplicate index %d for %s and %s", item.index, byIndex[item.index], item.spec.id)
			}
			byIndex[item.index] = item.spec.id
			seen[item.spec.id]++
		}
		if len(laneA)+len(laneB) != len(expected) {
			t.Fatalf("got %d partitioned cases, want %d", len(laneA)+len(laneB), len(expected))
		}
		for i, id := range expected {
			if seen[id] != 1 {
				t.Errorf("case %s seen %d times, want 1", id, seen[id])
			}
			if byIndex[i] != id {
				t.Errorf("index %d = %s, want %s", i, byIndex[i], id)
			}
		}
	}

	t.Run("all_parallel_splits_isolated_lifecycle", func(t *testing.T) {
		laneA, laneB := partitionConfCases(conformanceCases, "all", 0, true)
		assertCoverage(t, "all", 0, true, laneA, laneB)
		if len(laneB) != len(wantLaneB) {
			t.Fatalf("laneB len = %d, want %d", len(laneB), len(wantLaneB))
		}
		for _, item := range laneB {
			if !wantLaneB[item.spec.id] {
				t.Errorf("unexpected case in laneB: %s", item.spec.id)
			}
		}
		for _, item := range laneA {
			if wantLaneB[item.spec.id] {
				t.Errorf("isolated lifecycle case should not be in laneA: %s", item.spec.id)
			}
		}
		// Ensure non-isolated lifecycle cases stayed in laneA.
		laneASet := make(map[string]bool, len(laneA))
		for _, item := range laneA {
			laneASet[item.spec.id] = true
		}
		for _, id := range []string{"lifecycle.status", "lifecycle.ensure", "lifecycle.file", "lifecycle.forward", "lifecycle.prune"} {
			if !laneASet[id] {
				t.Errorf("expected non-isolated lifecycle case %s in laneA", id)
			}
		}
	})

	t.Run("all_with_fuzz_keeps_fuzz_in_laneA", func(t *testing.T) {
		laneA, laneB := partitionConfCases(conformanceCases, "all", 10, true)
		assertCoverage(t, "all", 10, true, laneA, laneB)
		foundFuzz := false
		for _, item := range laneA {
			if item.spec.id == "fuzz.random" {
				foundFuzz = true
			}
		}
		if !foundFuzz {
			t.Errorf("expected fuzz.random in laneA")
		}
		if len(laneB) != len(wantLaneB) {
			t.Errorf("laneB len = %d, want %d", len(laneB), len(wantLaneB))
		}
	})

	t.Run("lifecycle_with_fuzz_splits_lanes", func(t *testing.T) {
		laneA, laneB := partitionConfCases(conformanceCases, "lifecycle", 5, true)
		assertCoverage(t, "lifecycle", 5, true, laneA, laneB)
		if len(laneB) != len(wantLaneB) {
			t.Errorf("laneB len = %d, want %d", len(laneB), len(wantLaneB))
		}
	})

	t.Run("single_suite_stays_in_laneA", func(t *testing.T) {
		for _, suite := range []string{"input", "inspect", "device", "lifecycle", "fuzz"} {
			laneA, laneB := partitionConfCases(conformanceCases, suite, 0, true)
			assertCoverage(t, suite, 0, true, laneA, laneB)
			if len(laneB) != 0 {
				t.Errorf("suite %s: expected empty laneB, got %d items", suite, len(laneB))
			}
		}
	})

	t.Run("parallel_false_puts_all_in_laneA", func(t *testing.T) {
		laneA, laneB := partitionConfCases(conformanceCases, "all", 0, false)
		assertCoverage(t, "all", 0, false, laneA, laneB)
		if len(laneB) != 0 {
			t.Fatalf("expected empty laneB when parallel=false, got %d", len(laneB))
		}
	})
}

func TestConformanceDeterministicOrdering(t *testing.T) {
	laneA, laneB := partitionConfCases(conformanceCases, "all", 0, true)
	var expected []string
	for _, spec := range conformanceCases {
		if confSuiteSelected(spec, "all", 0) {
			expected = append(expected, spec.id)
		}
	}

	var doneA, doneB atomic.Int32
	rows := runConfLanes(
		context.Background(),
		laneA,
		laneB,
		true,
		func(item confIndexedCase, isLaneB bool) confCaseRow {
			// Force Lane A and Lane B to interleave in opposite order.
			if isLaneB {
				time.Sleep(1 * time.Millisecond)
			} else if item.index%5 == 0 {
				time.Sleep(2 * time.Millisecond)
			}
			return confCaseRow{ID: item.spec.id, Suite: item.spec.suite, Status: "pass"}
		},
		func(isLaneB bool) {
			if isLaneB {
				doneB.Add(1)
			} else {
				doneA.Add(1)
			}
		},
	)

	if doneA.Load() != 1 || doneB.Load() != 1 {
		t.Fatalf("expected both lane cleanup callbacks to fire once, got A=%d B=%d", doneA.Load(), doneB.Load())
	}
	if len(rows) != len(expected) {
		t.Fatalf("got %d rows, want %d", len(rows), len(expected))
	}
	for i, wantID := range expected {
		if rows[i].ID != wantID {
			t.Fatalf("row[%d] = %s, want %s", i, rows[i].ID, wantID)
		}
	}
}

func TestResolveConfMoteBinRelative(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "apps", "cli", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(binDir, "mote")
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Simulate ./motex running with cwd = root/apps/cli.
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	if err := os.Chdir(filepath.Join(root, "apps", "cli")); err != nil {
		t.Fatal(err)
	}

	// Repo-root-relative path resolves against root when missing from apps/cli cwd.
	got := resolveConfMoteBin(root, "./apps/cli/bin/mote")
	want := filepath.Join(root, "apps", "cli", "bin", "mote")
	if got != want {
		t.Errorf("resolveConfMoteBin(root, ./apps/cli/bin/mote) = %q, want %q", got, want)
	}

	// Existing cwd-relative path is returned as-is.
	if got := resolveConfMoteBin(root, "./bin/mote"); got != "./bin/mote" {
		t.Errorf("resolveConfMoteBin(root, ./bin/mote) = %q, want %q", got, "./bin/mote")
	}

	// Absolute path is returned as-is.
	if got := resolveConfMoteBin(root, binPath); got != binPath {
		t.Errorf("resolveConfMoteBin(root, %q) = %q, want %q", binPath, got, binPath)
	}
}

func TestConfIsEmptyOrPlaceholder(t *testing.T) {
	cases := []struct {
		val     string
		initial string
		want    bool
	}{
		{"", "", true},
		{"Search or enter website", "", true},
		{"search or enter website", "", true},
		{"  SEARCH OR ENTER WEBSITE  ", "", true},
		{"Search Google", "Search Google", true},
		{"example.com", "", false},
		{"Café 123 — O'Brien & Co.", "Search Google", false},
	}
	for _, tc := range cases {
		if got := confIsEmptyOrPlaceholder(tc.val, tc.initial); got != tc.want {
			t.Errorf("confIsEmptyOrPlaceholder(%q, %q) = %v, want %v", tc.val, tc.initial, got, tc.want)
		}
	}
}

func TestDevHelpAndArgs(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"dev", "--help"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("dev --help = %d, want %d", code, exitOK)
	}
	helpOut := stdout.String() + stderr.String()
	for _, want := range []string{"--host", "--port", "127.0.0.1", "5173"} {
		if !strings.Contains(helpOut, want) {
			t.Errorf("dev --help missing %q:\n%s", want, helpOut)
		}
	}

	got := devWebArgs("127.0.0.1", 5173)
	want := []string{"--filter", "@mote/web", "dev", "--", "--host", "127.0.0.1", "--port", "5173"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("devWebArgs = %v, want %v", got, want)
	}

	// Validation errors.
	for _, args := range [][]string{
		{"dev", "--port", "0"},
		{"dev", "--port", "70000"},
		{"dev", "--host", "   "},
		{"dev", "extra"},
	} {
		stdout.Reset()
		stderr.Reset()
		if code := run(args, &stdout, &stderr); code != exitUsage {
			t.Errorf("run(%v) = %d, want %d; stderr=%s", args, code, exitUsage, stderr.String())
		}
	}
}

func TestDeployWorkerHelpAndProfileArgs(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"deploy", "--help"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("deploy --help = %d, want %d", code, exitOK)
	}
	rootDeployHelp := stdout.String() + stderr.String()
	for _, want := range []string{"web", "telemetry", "cloud", "host"} {
		if !strings.Contains(rootDeployHelp, want) {
			t.Errorf("deploy --help missing %q:\n%s", want, rootDeployHelp)
		}
	}

	for _, sub := range []string{"web", "telemetry", "cloud"} {
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"deploy", sub, "--help"}, &stdout, &stderr); code != exitOK {
			t.Fatalf("deploy %s --help = %d, want %d", sub, code, exitOK)
		}
		helpOut := stdout.String() + stderr.String()
		if strings.Contains(helpOut, "--profile personal") {
			t.Errorf("deploy %s --help must not hardcode '--profile personal':\n%s", sub, helpOut)
		}
		if sub != "web" {
			for _, want := range []string{"--profile", "MOTE_CF_PROFILE", "cf deploy"} {
				if !strings.Contains(helpOut, want) {
					t.Errorf("deploy %s --help missing %q:\n%s", sub, want, helpOut)
				}
			}
		}
	}

	// Unexpected arguments return exitUsage.
	for _, args := range [][]string{
		{"deploy", "telemetry", "extra"},
		{"deploy", "cloud", "extra"},
		{"deploy", "host"},
	} {
		stdout.Reset()
		stderr.Reset()
		if code := run(args, &stdout, &stderr); code != exitUsage {
			t.Errorf("run(%v) = %d, want %d", args, code, exitUsage)
		}
	}

	// Profile resolution & cf deploy arg building.
	t.Setenv("MOTE_CF_PROFILE", "")
	if got := resolveCFProfile(""); got != "" {
		t.Errorf("resolveCFProfile('') = %q, want empty", got)
	}
	if got := cfDeployArgs(resolveCFProfile("")); strings.Join(got, " ") != "deploy" {
		t.Errorf("cfDeployArgs(empty) = %v, want [deploy]", got)
	}

	t.Setenv("MOTE_CF_PROFILE", "staging")
	if got := resolveCFProfile(""); got != "staging" {
		t.Errorf("resolveCFProfile('') with env = %q, want staging", got)
	}
	if got := resolveCFProfile("prod"); got != "prod" {
		t.Errorf("resolveCFProfile('prod') with env = %q, want prod", got)
	}
	if got := cfDeployArgs("staging"); strings.Join(got, " ") != "deploy --profile staging" {
		t.Errorf("cfDeployArgs(staging) = %v, want [deploy --profile staging]", got)
	}
	if got := cfDeployArgs("prod", "./dist"); strings.Join(got, " ") != "deploy ./dist --profile prod" {
		t.Errorf("cfDeployArgs(prod, ./dist) = %v, want [deploy ./dist --profile prod]", got)
	}
}

func TestTestHelpIncludesAllFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"test", "--help"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("test --help = %d, want %d", code, exitOK)
	}
	helpOut := stdout.String() + stderr.String()
	for _, want := range []string{"--web", "--all", "telemetry", "cloud"} {
		if !strings.Contains(helpOut, want) {
			t.Errorf("test --help missing %q:\n%s", want, helpOut)
		}
	}
}

func TestConfVideoInteractionStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/sessions/sess_1/video" {
			http.NotFound(w, r)
			return
		}
		key := r.Header.Get("Sec-WebSocket-Key")
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("response writer does not support hijacking")
			return
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString(
			"HTTP/1.1 101 Switching Protocols\r\n" +
				"Upgrade: websocket\r\n" +
				"Connection: Upgrade\r\n" +
				"Sec-WebSocket-Accept: " + client.WSAcceptKey(key) + "\r\n\r\n",
		)
		_ = rw.Flush()

		// Send binary H.264-like noise, unrelated text, and another interaction first.
		_ = client.WriteWSFrame(conn, client.WSOpcodeBinary, []byte{0x00, 0x00, 0x00, 0x01, 0x67}, false)
		_ = client.WriteWSFrame(conn, client.WSOpcodeText, []byte(`{"type":"config","width":390}`), false)
		_ = client.WriteWSFrame(conn, client.WSOpcodeText, []byte(`{"type":"interaction","action":"tap","geometry":{"kind":"tap"}}`), false)
		// Send matching snapshot & screenshot interaction events without geometry.
		_ = client.WriteWSFrame(conn, client.WSOpcodeText, []byte(`{"type":"interaction","action":"snapshot","summary":"snapshot (4 elements)"}`), false)
		_ = client.WriteWSFrame(conn, client.WSOpcodeText, []byte(`{"type":"interaction","action":"screenshot","geometry":null}`), false)
		// Send a bad event that includes geometry to verify it is rejected.
		_ = client.WriteWSFrame(conn, client.WSOpcodeText, []byte(`{"type":"interaction","action":"bad","geometry":{"kind":"tap"}}`), false)
		time.Sleep(100 * time.Millisecond)
	}))
	defer srv.Close()

	stream, err := confOpenVideoInteractionStream(srv.URL, "sess_1", 2*time.Second)
	if err != nil {
		t.Fatalf("confOpenVideoInteractionStream: %v", err)
	}
	defer stream.close()

	if _, err := confWaitForInteraction(stream, "snapshot", 2*time.Second); err != nil {
		t.Fatalf("wait snapshot: %v", err)
	}
	if _, err := confWaitForInteraction(stream, "screenshot", 2*time.Second); err != nil {
		t.Fatalf("wait screenshot: %v", err)
	}
	if _, err := confWaitForInteraction(stream, "bad", 2*time.Second); err == nil {
		t.Fatalf("expected error for interaction event with geometry")
	}
}
