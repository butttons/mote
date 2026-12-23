package daemon

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStateHelperValidationAndListing(t *testing.T) {
	validNames := []string{"checkpoint", "a", "A1._-", strings.Repeat("a", 128)}
	for _, name := range validNames {
		if !IsSafeStateName(name) {
			t.Fatalf("IsSafeStateName(%q) = false, want true", name)
		}
	}
	invalidNames := []string{"", ".", "..", ".hidden", "-dash", "a/b", `a\b`, "with space", "name:colon", strings.Repeat("a", 129)}
	for _, name := range invalidNames {
		if IsSafeStateName(name) {
			t.Fatalf("IsSafeStateName(%q) = true, want false", name)
		}
	}
	if got := StateSnapshotPath("/tmp/states", "demo"); got != filepath.Join("/tmp/states", "demo.tar.gz") {
		t.Fatalf("StateSnapshotPath = %q", got)
	}

	dir := t.TempDir()
	if got := ListAppStateSnapshots(filepath.Join(dir, "missing")); len(got) != 0 {
		t.Fatalf("missing dir snapshots = %#v", got)
	}
	if err := os.MkdirAll(filepath.Join(dir, "folder.tar.gz"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"b.tar.gz":        "bb",
		"a.tar.gz":        "a",
		"bad name.tar.gz": "ignored",
		".hidden.tar.gz":  "ignored",
		"note.txt":        "ignored",
	}
	oldTime := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
	}
	snapshots := ListAppStateSnapshots(dir)
	if len(snapshots) != 2 {
		t.Fatalf("snapshots = %#v, want 2", snapshots)
	}
	if snapshots[0].Name != "a" || snapshots[0].SizeBytes != 1 || snapshots[0].UpdatedAt != "2026-12-18T10:00:00Z" {
		t.Fatalf("snapshots[0] = %#v", snapshots[0])
	}
	if snapshots[1].Name != "b" || snapshots[1].SizeBytes != 2 {
		t.Fatalf("snapshots[1] = %#v", snapshots[1])
	}

	if deleted, err := deleteAppStateFile(dir, "a"); err != nil || !deleted {
		t.Fatalf("delete existing = %v, %v", deleted, err)
	}
	if deleted, err := deleteAppStateFile(dir, "a"); err != nil || deleted {
		t.Fatalf("delete missing = %v, %v", deleted, err)
	}
}

func TestStateArchiveDirectoryRoundTrip(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "Documents", "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "state.txt"), []byte("original-state"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "Documents", "nested", "db.json"), []byte(`{"ok":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "snapshot.tar.gz")
	if err := archiveDirectoryToTarGz(src, archive); err != nil {
		t.Fatalf("archiveDirectoryToTarGz: %v", err)
	}
	if info, err := os.Stat(archive); err != nil || info.Size() == 0 {
		t.Fatalf("archive stat = %v, %v", info, err)
	}

	dst := t.TempDir()
	if err := extractTarGzToDir(archive, dst); err != nil {
		t.Fatalf("extractTarGzToDir: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dst, "state.txt"))
	if err != nil || string(data) != "original-state" {
		t.Fatalf("restored state.txt = %q, %v", data, err)
	}
	data, err = os.ReadFile(filepath.Join(dst, "Documents", "nested", "db.json"))
	if err != nil || string(data) != `{"ok":true}` {
		t.Fatalf("restored nested db.json = %q, %v", data, err)
	}
}

func TestExtractTarGzRejectsEscapingPaths(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "evil.tar.gz")
	file, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(file)
	tw := tar.NewWriter(gz)
	body := []byte("escape")
	header := &tar.Header{Name: "../escape.txt", Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}
	if err := tw.WriteHeader(header); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := extractTarGzToDir(archive, t.TempDir()); err == nil || !strings.Contains(err.Error(), "escapes destination") {
		t.Fatalf("extract traversal error = %v", err)
	}
}

type stateNoInputRunner struct {
	inner *fakeRunner
}

func (r *stateNoInputRunner) Run(command string, args []string, options CommandOptions) (CommandOutput, error) {
	return r.inner.Run(command, args, options)
}
func (r *stateNoInputRunner) SpawnDetached(command string, args []string, options CommandOptions) (int, error) {
	return r.inner.SpawnDetached(command, args, options)
}
func (r *stateNoInputRunner) Which(command string) string { return r.inner.Which(command) }
func (r *stateNoInputRunner) Kill(pid int, signal string) bool {
	return r.inner.Kill(pid, signal)
}

func TestRestoreAppStateAndroidFallbackPushPath(t *testing.T) {
	inner := newFakeRunner()
	runner := &stateNoInputRunner{inner: inner}
	driver := NewDeviceDriver(nil, runner)
	archivePath := filepath.Join(t.TempDir(), "android-state.tar.gz")
	if err := os.WriteFile(archivePath, []byte("android-archive-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if driverErr := driver.RestoreAppState(AppStateParams{
		Platform: "android",
		Serial:   "emulator-5554",
		App:      "com.example.app",
		FilePath: archivePath,
	}); driverErr != nil {
		t.Fatalf("RestoreAppState fallback error: %v", driverErr)
	}
	if !inner.hasCall("adb", "-s", "emulator-5554", "push", archivePath) {
		t.Fatalf("missing adb push: %#v", inner.snapshotCalls())
	}
	if !inner.hasCall("adb", "-s", "emulator-5554", "shell", "run-as", "com.example.app", "tar", "-xzf") {
		t.Fatalf("missing remote tar extract: %#v", inner.snapshotCalls())
	}
	if !inner.hasCall("adb", "-s", "emulator-5554", "shell", "rm", "-f") {
		t.Fatalf("missing remote cleanup: %#v", inner.snapshotCalls())
	}
}

func TestStateAPIBridgeIOSAndAndroid(t *testing.T) {
	env := setupTestEnv(t, testServerOptions{
		configure: func(config *Config, fake *fakeRunner) {
			config.StateDir = filepath.Join(config.ConfigDir, "states")
		},
	})

	// iOS save/restore/list/delete round trip.
	status, created := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "ios", "templateId": "iPhone 17 Pro", "name": "state-ios", "record": false,
	})
	if status != 201 {
		t.Fatalf("create ios session = %d %#v", status, created)
	}
	iosID := created["id"].(string)
	udid := createdUDID(env, iosID)
	container := t.TempDir()
	if err := os.WriteFile(filepath.Join(container, "state.txt"), []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	env.fake.setIosDataContainer(udid, "com.example.app", container)

	status, saved := env.requestJSON("POST", "/api/sessions/"+iosID+"/state/save", map[string]any{
		"name": "checkpoint", "app": "com.example.app",
	})
	if status != 200 || saved["ok"] != true || saved["name"] != "checkpoint" || saved["app"] != "com.example.app" ||
		saved["platform"] != "ios" || saved["launched"] != false || saved["updatedAt"] == "" {
		t.Fatalf("iOS state save = %d %#v", status, saved)
	}
	sizeBytes, _ := saved["sizeBytes"].(float64)
	if sizeBytes <= 0 {
		t.Fatalf("iOS state save sizeBytes = %#v", saved["sizeBytes"])
	}
	snapshotPath := filepath.Join(env.config.StateDir, "checkpoint.tar.gz")
	if info, err := os.Stat(snapshotPath); err != nil || info.Size() == 0 {
		t.Fatalf("saved snapshot missing: %v", err)
	}

	if err := os.WriteFile(filepath.Join(container, "state.txt"), []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(container, "extra.txt"), []byte("extra"), 0o600); err != nil {
		t.Fatal(err)
	}
	status, restored := env.requestJSON("POST", "/api/sessions/"+iosID+"/state/restore", map[string]any{
		"name": "checkpoint", "app": "com.example.app", "launch": true,
	})
	if status != 200 || restored["ok"] != true || restored["name"] != "checkpoint" || restored["launched"] != true {
		t.Fatalf("iOS state restore = %d %#v", status, restored)
	}
	data, err := os.ReadFile(filepath.Join(container, "state.txt"))
	if err != nil || string(data) != "original" {
		t.Fatalf("restored state.txt = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(container, "extra.txt")); !os.IsNotExist(err) {
		t.Fatalf("restore should clear extra files, stat err=%v", err)
	}
	if !env.fake.hasCall("xcrun", "simctl", "launch", udid, "com.example.app") {
		t.Fatalf("missing iOS relaunch after restore: %#v", env.fake.snapshotCalls())
	}

	status, listed := env.requestJSON("GET", "/api/state", nil)
	if status != 200 {
		t.Fatalf("GET /api/state = %d %#v", status, listed)
	}
	states, _ := listed["states"].([]any)
	if len(states) != 1 {
		t.Fatalf("GET /api/state states = %#v", listed["states"])
	}
	first, _ := states[0].(map[string]any)
	if first["name"] != "checkpoint" || first["updatedAt"] == "" {
		t.Fatalf("listed snapshot = %#v", first)
	}

	activity, activityErr := env.manager.Activity(iosID)
	if activityErr != nil {
		t.Fatalf("activity error: %v", activityErr)
	}
	seenSave, seenRestore := false, false
	for _, entry := range activity {
		if entry.Command == "state.save" && entry.Status == "ok" {
			seenSave = true
		}
		if entry.Command == "state.restore" && entry.Status == "ok" {
			seenRestore = true
		}
	}
	if !seenSave || !seenRestore {
		t.Fatalf("activity save=%v restore=%v entries=%#v", seenSave, seenRestore, activity)
	}

	// Validation and error paths.
	status, badName := env.requestJSON("POST", "/api/sessions/"+iosID+"/state/save", map[string]any{
		"name": "../evil", "app": "com.example.app",
	})
	if status != 400 || badName["code"] != "INVALID_STATE_NAME" {
		t.Fatalf("invalid state name = %d %#v", status, badName)
	}
	status, badLaunch := env.requestJSON("POST", "/api/sessions/"+iosID+"/state/save", map[string]any{
		"name": "checkpoint", "app": "com.example.app", "launch": "yes",
	})
	if status != 400 || badLaunch["code"] != "INVALID_REQUEST" {
		t.Fatalf("invalid launch type = %d %#v", status, badLaunch)
	}
	status, methodErr := env.requestJSON("GET", "/api/sessions/"+iosID+"/state/save", nil)
	if status != 405 || methodErr["code"] != "METHOD_NOT_ALLOWED" {
		t.Fatalf("GET state save = %d %#v", status, methodErr)
	}
	status, notFound := env.requestJSON("POST", "/api/sessions/"+iosID+"/state/restore", map[string]any{
		"name": "missing", "app": "com.example.app",
	})
	if status != 404 || notFound["code"] != "STATE_NOT_FOUND" {
		t.Fatalf("restore missing state = %d %#v", status, notFound)
	}
	status, missingSession := env.requestJSON("POST", "/api/sessions/sess_missing/state/save", map[string]any{
		"name": "checkpoint", "app": "com.example.app",
	})
	if status != 404 || missingSession["code"] != "SESSION_NOT_FOUND" {
		t.Fatalf("save missing session = %d %#v", status, missingSession)
	}

	// Android save/restore round trip via run-as stdin.
	status, androidCreated := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "android", "templateId": "Pixel_8_API_36", "name": "state-android", "record": false,
	})
	if status != 201 {
		t.Fatalf("create android session = %d %#v", status, androidCreated)
	}
	androidID := androidCreated["id"].(string)
	androidSession, sessionErr := env.manager.GetSession(androidID)
	if sessionErr != nil {
		t.Fatalf("get android session: %v", sessionErr)
	}
	androidSerial := androidSession.Device.UDID
	archiveBytes := []byte("fake-android-tar-gz")
	env.fake.setAndroidStateArchive(androidSerial, "com.example.app", archiveBytes)

	status, androidSaved := env.requestJSON("POST", "/api/sessions/"+androidID+"/state/save", map[string]any{
		"name": "android-state", "app": "com.example.app",
	})
	if status != 200 || androidSaved["ok"] != true || androidSaved["platform"] != "android" {
		t.Fatalf("android state save = %d %#v", status, androidSaved)
	}
	written, err := os.ReadFile(filepath.Join(env.config.StateDir, "android-state.tar.gz"))
	if err != nil || !bytes.Equal(written, archiveBytes) {
		t.Fatalf("android saved snapshot = %q, %v", written, err)
	}
	status, androidRestored := env.requestJSON("POST", "/api/sessions/"+androidID+"/state/restore", map[string]any{
		"name": "android-state", "app": "com.example.app", "launch": true,
	})
	if status != 200 || androidRestored["ok"] != true || androidRestored["launched"] != true {
		t.Fatalf("android state restore = %d %#v", status, androidRestored)
	}
	inputs := env.fake.snapshotRunWithInputs()
	if len(inputs) == 0 || !bytes.Equal(inputs[len(inputs)-1], archiveBytes) {
		t.Fatalf("android restore stdin inputs = %#v", inputs)
	}
	if !env.fake.hasCall("adb", "-s", androidSerial, "shell", "run-as", "com.example.app", "tar", "-xzf", "-", "-C", "/data/data/com.example.app") {
		t.Fatalf("missing android restore command: %#v", env.fake.snapshotCalls())
	}
	if !env.fake.hasCall("adb", "-s", androidSerial, "shell", "monkey", "-p", "com.example.app", "-c", "android.intent.category.LAUNCHER", "1") {
		t.Fatalf("missing android relaunch: %#v", env.fake.snapshotCalls())
	}
	status, saveFailed := env.requestJSON("POST", "/api/sessions/"+androidID+"/state/save", map[string]any{
		"name": "non-debuggable", "app": "com.example.missing",
	})
	if status != 502 || saveFailed["code"] != "STATE_SAVE_FAILED" {
		t.Fatalf("android save failure = %d %#v", status, saveFailed)
	}
	status, saveFailedResp := env.requestJSON("GET", "/api/sessions/"+androidID+"/state/restore", nil)
	if status != 405 || saveFailedResp["code"] != "METHOD_NOT_ALLOWED" {
		t.Fatalf("GET state restore = %d %#v", status, saveFailedResp)
	}

	// Delete endpoints.
	status, deleted := env.requestJSON("DELETE", "/api/state/checkpoint", nil)
	if status != 200 || deleted["ok"] != true || deleted["name"] != "checkpoint" {
		t.Fatalf("DELETE /api/state/checkpoint = %d %#v", status, deleted)
	}
	if _, err := os.Stat(snapshotPath); !os.IsNotExist(err) {
		t.Fatalf("snapshot still exists after delete: %v", err)
	}
	status, deleteMissing := env.requestJSON("DELETE", "/api/state/checkpoint", nil)
	if status != 404 || deleteMissing["code"] != "STATE_NOT_FOUND" {
		t.Fatalf("DELETE missing state = %d %#v", status, deleteMissing)
	}
	status, badNameDelete := env.requestJSON("DELETE", "/api/state/bad%2Fname", nil)
	if status != 400 || badNameDelete["code"] != "INVALID_STATE_NAME" {
		t.Fatalf("DELETE invalid state name = %d %#v", status, badNameDelete)
	}
	status, listMethodErr := env.requestJSON("POST", "/api/state", map[string]any{})
	if status != 405 || listMethodErr["code"] != "METHOD_NOT_ALLOWED" {
		t.Fatalf("POST /api/state = %d %#v", status, listMethodErr)
	}

	// Stopped sessions reject state operations.
	if _, stopErr := env.manager.StopSession(iosID); stopErr != nil {
		t.Fatalf("stop ios session: %v", stopErr)
	}
	status, stopped := env.requestJSON("POST", "/api/sessions/"+iosID+"/state/save", map[string]any{
		"name": "after-stop", "app": "com.example.app",
	})
	if status != 409 || stopped["code"] != "SESSION_NOT_RUNNING" {
		t.Fatalf("save after stop = %d %#v", status, stopped)
	}
}
