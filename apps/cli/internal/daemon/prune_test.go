package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRunPruneBuildsAndStatesRespectAgeAndDryRun(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	builds := filepath.Join(dir, "builds")
	states := filepath.Join(dir, "states")
	for _, d := range []string{filepath.Join(builds, "old"), filepath.Join(builds, "fresh"), filepath.Join(builds, ".tmp-stale")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(d, "f"), []byte("12345"), 0o644)
	}
	os.MkdirAll(states, 0o755)
	_ = os.WriteFile(filepath.Join(states, "a.tar.gz"), []byte("xx"), 0o644)
	old := time.Now().Add(-10 * 24 * time.Hour)
	for _, p := range []string{"old", ".tmp-stale"} {
		_ = os.Chtimes(filepath.Join(builds, p), old, old)
	}
	_ = os.Chtimes(filepath.Join(states, "a.tar.gz"), old, old)

	cfg := &Config{BuildCacheDir: builds, StateDir: states}
	m := &SessionManager{config: cfg}

	// Default run only removes the stale staging dir; keeps cached builds.
	rep, err := m.RunPrune(context.Background(), PruneRequest{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, e := os.Stat(filepath.Join(builds, ".tmp-stale")); e != nil {
		t.Fatal("dry run must not delete")
	}
	_ = rep
	if _, err := m.RunPrune(context.Background(), PruneRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, e := os.Stat(filepath.Join(builds, ".tmp-stale")); e == nil {
		t.Fatal("stale staging dir should be removed by default prune")
	}
	if _, e := os.Stat(filepath.Join(builds, "old")); e != nil {
		t.Fatal("default prune must keep cached builds")
	}

	// --builds --older-than 7d removes the old build only (fresh is protected).
	if _, err := m.RunPrune(context.Background(), PruneRequest{Builds: true, OlderThan: "7d"}); err != nil {
		t.Fatal(err)
	}
	if _, e := os.Stat(filepath.Join(builds, "old")); e == nil {
		t.Fatal("old build should be removed")
	}
	if _, e := os.Stat(filepath.Join(builds, "fresh")); e != nil {
		t.Fatal("fresh build must be kept")
	}

	// States need an explicit flag plus age.
	if _, err := m.RunPrune(context.Background(), PruneRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, e := os.Stat(filepath.Join(states, "a.tar.gz")); e != nil {
		t.Fatal("states must not be pruned by default")
	}
	if _, err := m.RunPrune(context.Background(), PruneRequest{States: true, OlderThan: "7d"}); err != nil {
		t.Fatal(err)
	}
	if _, e := os.Stat(filepath.Join(states, "a.tar.gz")); e == nil {
		t.Fatal("old state should be removed with --states --older-than")
	}
}

func TestParsePruneDuration(t *testing.T) {
	if d, err := ParsePruneDuration("7d"); err != nil || d != 7*24*time.Hour {
		t.Fatalf("7d = %v %v", d, err)
	}
	if _, err := ParsePruneDuration("bogus"); err == nil {
		t.Fatal("bogus must error")
	}
}
