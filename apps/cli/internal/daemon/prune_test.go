package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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

type pruneFakeRunner struct {
	psOut      string
	psExitCode int
	iosUDIDs   []string
	iosOK      bool
	spawnErr   error
}

func (r *pruneFakeRunner) Run(command string, args []string, _ CommandOptions) (CommandOutput, error) {
	if command == "ps" {
		return CommandOutput{ExitCode: r.psExitCode, Stdout: []byte(r.psOut), StdoutText: r.psOut}, nil
	}
	if command == "xcrun" && len(args) >= 3 && args[0] == "simctl" && args[1] == "list" && args[2] == "devices" {
		if !r.iosOK {
			return CommandOutput{ExitCode: 1, Stderr: []byte("simctl unavailable")}, nil
		}
		devs := make([]map[string]any, 0, len(r.iosUDIDs))
		for _, u := range r.iosUDIDs {
			devs = append(devs, map[string]any{"udid": u, "name": "iPhone 17 Pro"})
		}
		b, _ := json.Marshal(map[string]any{"devices": map[string]any{"iOS-26": devs}})
		return CommandOutput{Stdout: b, StdoutText: string(b)}, nil
	}
	return CommandOutput{}, nil
}

func (r *pruneFakeRunner) SpawnDetached(_ string, _ []string, _ CommandOptions) (int, error) {
	if r.spawnErr != nil {
		return 0, r.spawnErr
	}
	return 0, nil
}

func (r *pruneFakeRunner) Kill(_ int, _ string) bool { return true }

func (r *pruneFakeRunner) Which(_ string) string { return "" }

func writeFakeAVD(t *testing.T, avdDir, name string, payload []byte) {
	t.Helper()
	d := filepath.Join(avdDir, name+".avd")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if payload != nil {
		if err := os.WriteFile(filepath.Join(d, "userdata.img"), payload, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(avdDir, name+".ini"), []byte("path="+d+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPruneOrphanedAndroidAVDsAndStalePersisted(t *testing.T) {
	avdDir := t.TempDir()
	prev := androidAvdDir
	androidAvdDir = avdDir
	t.Cleanup(func() { androidAvdDir = prev })

	stateDir := t.TempDir()
	cfg := &Config{StateDir: stateDir}

	// Base AVD (never touched).
	writeFakeAVD(t, avdDir, "Pixel_8_API_36", []byte("base-avd"))
	// Full orphan AVD + ini.
	writeFakeAVD(t, avdDir, "mote-persist-orphan000001", []byte("0123456789"))
	// Empty stub dir (no ini).
	emptyStub := filepath.Join(avdDir, "mote-persist-empty0000002.avd")
	if err := os.MkdirAll(emptyStub, 0o755); err != nil {
		t.Fatal(err)
	}
	// Referenced persisted AVD (must be kept).
	writeFakeAVD(t, avdDir, "mote-persist-keep00000003", []byte("kept"))
	// Active session AVD (must be kept).
	writeFakeAVD(t, avdDir, "mote-persist-active000004", []byte("active"))
	// Tearing-down AVD (must be kept).
	writeFakeAVD(t, avdDir, "mote-persist-teardown0005", []byte("tearing"))
	// Running in qemu per `ps` (must be kept).
	writeFakeAVD(t, avdDir, "mote-persist-running00006", []byte("running"))

	psOut := "123 1 10.0 4096 0:10.00 /sdk/emulator/qemu-system-aarch64 -avd mote-persist-running00006 -port 5556\n"
	runner := &pruneFakeRunner{
		psOut:    psOut,
		iosUDIDs: []string{"VALID-IOS-UDID"},
		iosOK:    true,
	}
	m := &SessionManager{
		config: cfg,
		driver: &DeviceDriver{config: cfg, runner: runner},
		records: map[string]*sessionRecord{
			"s1": {state: sessionState{id: "s1", platform: "android", status: "running", cloneName: "mote-persist-active000004"}},
		},
		tearingDown: map[string]bool{
			"mote-persist-teardown0005": true,
		},
		persistedSessions: map[string]PersistedSession{
			persistedSessionKey("android", "keep"):        {Name: "keep", Platform: "android", UDID: "mote-persist-keep00000003", CloneName: "mote-persist-keep00000003"},
			persistedSessionKey("android", "gone-avd"):    {Name: "gone-avd", Platform: "android", UDID: "mote-persist-missing99999", CloneName: "mote-persist-missing99999"},
			persistedSessionKey("ios", "valid-ios"):       {Name: "valid-ios", Platform: "ios", UDID: "VALID-IOS-UDID"},
			persistedSessionKey("ios", "stale-ios-entry"): {Name: "stale-ios-entry", Platform: "ios", UDID: "MISSING-IOS-UDID"},
		},
	}

	// If `ps` fails, Android orphan discovery must fail safe and return nil.
	runner.psExitCode = 1
	if got := m.OrphanedAndroidAVDCandidates(); got != nil {
		t.Fatalf("expected nil candidates when ps fails, got %#v", got)
	}
	runner.psExitCode = 0

	// Dry-run reports the 2 orphaned AVDs (with non-zero bytes) and 2 stale persisted entries, deletes nothing.
	dryRep, err := m.RunPrune(context.Background(), PruneRequest{DryRun: true, Orphans: true})
	if err != nil {
		t.Fatal(err)
	}
	var orphanRow, persistedRow PruneCategoryReport
	for _, c := range dryRep.Categories {
		switch c.Category {
		case "orphans":
			orphanRow = c
		case "persisted":
			persistedRow = c
		}
	}
	if orphanRow.Files != 2 || orphanRow.Bytes <= 0 {
		t.Fatalf("unexpected dry-run orphans row: %#v", orphanRow)
	}
	if persistedRow.Files != 2 {
		t.Fatalf("unexpected dry-run persisted row: %#v", persistedRow)
	}
	if _, err := os.Stat(filepath.Join(avdDir, "mote-persist-orphan000001.avd")); err != nil {
		t.Fatal("dry-run must not delete orphan AVD")
	}

	// Real run removes only the 2 orphans and 2 stale persisted entries.
	rep, err := m.RunPrune(context.Background(), PruneRequest{Orphans: true})
	if err != nil {
		t.Fatal(err)
	}
	orphanRow, persistedRow = PruneCategoryReport{}, PruneCategoryReport{}
	for _, c := range rep.Categories {
		switch c.Category {
		case "orphans":
			orphanRow = c
		case "persisted":
			persistedRow = c
		}
	}
	if orphanRow.Removed != 2 || orphanRow.Skipped != 0 {
		t.Fatalf("unexpected real orphans row: %#v", orphanRow)
	}
	if persistedRow.Removed != 2 || persistedRow.Skipped != 0 {
		t.Fatalf("unexpected real persisted row: %#v", persistedRow)
	}
	for _, removed := range []string{
		"mote-persist-orphan000001.avd",
		"mote-persist-orphan000001.ini",
		"mote-persist-empty0000002.avd",
	} {
		if _, err := os.Stat(filepath.Join(avdDir, removed)); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be deleted", removed)
		}
	}
	for _, kept := range []string{
		"Pixel_8_API_36.avd",
		"Pixel_8_API_36.ini",
		"mote-persist-keep00000003.avd",
		"mote-persist-active000004.avd",
		"mote-persist-teardown0005.avd",
		"mote-persist-running00006.avd",
	} {
		if _, err := os.Stat(filepath.Join(avdDir, kept)); err != nil {
			t.Fatalf("expected %s to be kept: %v", kept, err)
		}
	}
	if _, ok := m.lookupPersistedSession("android", "keep"); !ok {
		t.Fatal("expected valid android persisted entry to remain")
	}
	if _, ok := m.lookupPersistedSession("ios", "valid-ios"); !ok {
		t.Fatal("expected valid ios persisted entry to remain")
	}
	if _, ok := m.lookupPersistedSession("android", "gone-avd"); ok {
		t.Fatal("expected stale android persisted entry to be removed")
	}
	if _, ok := m.lookupPersistedSession("ios", "stale-ios-entry"); ok {
		t.Fatal("expected stale ios persisted entry to be removed")
	}
}

func TestCreateAndroidDeviceCleansUpCloneOnBootFailure(t *testing.T) {
	avdDir := t.TempDir()
	prev := androidAvdDir
	androidAvdDir = avdDir
	t.Cleanup(func() { androidAvdDir = prev })

	prevAttempts, prevDelay := androidDeleteAvdMaxAttempts, androidDeleteAvdRetryDelay
	androidDeleteAvdMaxAttempts = 2
	androidDeleteAvdRetryDelay = time.Millisecond
	t.Cleanup(func() {
		androidDeleteAvdMaxAttempts = prevAttempts
		androidDeleteAvdRetryDelay = prevDelay
	})

	writeFakeAVD(t, avdDir, "Pixel_8", []byte("img"))

	cfg := &Config{AndroidPortStart: 5554}
	runner := &pruneFakeRunner{spawnErr: &CommandError{Message: "emulator crashed", Stderr: "boom"}}
	d := NewDeviceDriver(cfg, runner, DeviceDriverOptions{})
	// Ensure emulator binary lookup succeeds by pointing ANDROID_HOME at a temp dir with emulator binary.
	sdkDir := t.TempDir()
	emuBin := filepath.Join(sdkDir, "emulator", "emulator")
	if err := os.MkdirAll(filepath.Dir(emuBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(emuBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANDROID_HOME", sdkDir)

	_, err := d.createAndroidDevice(CreateDeviceParams{
		Platform:    "android",
		Template:    DriverTemplate{ID: "Pixel_8", Name: "Pixel_8", AVD: "Pixel_8"},
		SessionName: "boot-fail-test",
		Persist:     true,
	})
	if err == nil {
		t.Fatal("expected boot failure error")
	}
	entries, readErr := os.ReadDir(avdDir)
	if readErr != nil {
		t.Fatal(readErr)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "mote-persist-") {
			t.Fatalf("expected failed clone %s to be cleaned up", e.Name())
		}
	}
}
