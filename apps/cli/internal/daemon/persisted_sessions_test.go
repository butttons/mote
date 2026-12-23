package daemon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type persistFakeDevice struct {
	UDID  string `json:"udid"`
	Name  string `json:"name"`
	State string `json:"state"`
}

type persistFakeRunner struct {
	mu          sync.Mutex
	devices     map[string]persistFakeDevice
	nextCloneID int
	deleted     []string
	booted      []string
	shutdown    []string
}

func newPersistFakeRunner() *persistFakeRunner {
	return &persistFakeRunner{
		devices: map[string]persistFakeDevice{
			"11111111-1111-1111-1111-111111111111": {
				UDID:  "11111111-1111-1111-1111-111111111111",
				Name:  "iPhone 17 Pro",
				State: "Shutdown",
			},
		},
	}
}

func (r *persistFakeRunner) Run(command string, args []string, _ CommandOptions) (CommandOutput, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if command == "xcrun" && len(args) >= 2 && args[0] == "simctl" {
		switch args[1] {
		case "list":
			if len(args) >= 3 && args[2] == "runtimes" {
				out := `{"runtimes":[{"identifier":"com.apple.CoreSimulator.SimRuntime.iOS-26-4","name":"iOS 26.4","version":"26.4","isAvailable":true}]}`
				return CommandOutput{Stdout: []byte(out), StdoutText: out}, nil
			}
			if len(args) >= 3 && args[2] == "devicetypes" {
				out := `{"devicetypes":[{"identifier":"com.apple.CoreSimulator.SimDeviceType.iPhone-17-Pro","name":"iPhone 17 Pro"}]}`
				return CommandOutput{Stdout: []byte(out), StdoutText: out}, nil
			}
			list := make([]map[string]any, 0, len(r.devices))
			for _, d := range r.devices {
				list = append(list, map[string]any{
					"udid":        d.UDID,
					"name":        d.Name,
					"state":       d.State,
					"isAvailable": true,
				})
			}
			payload, _ := json.Marshal(map[string]any{
				"devices": map[string]any{
					"com.apple.CoreSimulator.SimRuntime.iOS-26-4": list,
				},
			})
			return CommandOutput{Stdout: payload, StdoutText: string(payload)}, nil
		case "clone":
			r.nextCloneID++
			cloneName := args[3]
			udid := fmt.Sprintf("22222222-2222-2222-2222-%012d", r.nextCloneID)
			r.devices[udid] = persistFakeDevice{UDID: udid, Name: cloneName, State: "Shutdown"}
			return CommandOutput{Stdout: []byte(udid + "\n"), StdoutText: udid + "\n"}, nil
		case "boot":
			udid := args[2]
			d, ok := r.devices[udid]
			if !ok {
				return CommandOutput{ExitCode: 1, Stderr: []byte("Invalid device")}, nil
			}
			d.State = "Booted"
			r.devices[udid] = d
			r.booted = append(r.booted, udid)
			return CommandOutput{}, nil
		case "shutdown":
			udid := args[2]
			if d, ok := r.devices[udid]; ok {
				d.State = "Shutdown"
				r.devices[udid] = d
			}
			r.shutdown = append(r.shutdown, udid)
			return CommandOutput{}, nil
		case "delete":
			udid := args[2]
			delete(r.devices, udid)
			r.deleted = append(r.deleted, udid)
			return CommandOutput{}, nil
		}
	}
	return CommandOutput{}, nil
}

func (r *persistFakeRunner) SpawnDetached(_ string, _ []string, _ CommandOptions) (int, error) {
	return 100, nil
}
func (r *persistFakeRunner) Which(cmd string) string {
	if cmd == "xcrun" {
		return "/usr/bin/xcrun"
	}
	return ""
}
func (r *persistFakeRunner) Kill(_ int, _ string) bool { return true }

func newPersistTestEnv(t *testing.T, stateDir string, runner *persistFakeRunner) *SessionManager {
	t.Helper()
	cfg := &Config{
		Port:                  0,
		Host:                  "127.0.0.1",
		MaxSessions:           4,
		DefaultIdleTimeoutSec: 1800,
		StateDir:              stateDir,
		RecordingsDir:         t.TempDir(),
		ArtifactsDir:          t.TempDir(),
		BuildCacheDir:         t.TempDir(),
		MinFreeDiskBytes:      0,
		RecordingResolution:   DefaultRecordingResolution,
		RecordingFps:          DefaultRecordingFps,
	}
	driver := NewDeviceDriver(cfg, runner)
	hub := NewEventHub()
	mgr := NewSessionManager(SessionManagerOptions{
		Config: cfg,
		Driver: driver,
		Hub:    hub,
		CollectVitals: func() HostVitals {
			return HostVitals{DiskFreeBytes: 100 * BytesPerGB, MemoryPressure: "normal"}
		},
	})
	return mgr
}

func TestPersistSessionLifecycleAndProtection(t *testing.T) {
	stateDir := t.TempDir()
	runner := newPersistFakeRunner()
	mgr := newPersistTestEnv(t, stateDir, runner)

	// Validation: persist requires non-empty name.
	if _, err := mgr.CreateSession(map[string]any{"platform": "ios", "persist": true}); err == nil || err.Status != http.StatusBadRequest {
		t.Fatalf("expected 400 when name missing, got %#v", err)
	}
	// Capability flag advertised.
	if !mgr.Health().Capabilities.PersistSessions {
		t.Fatal("expected capabilities.persistSessions = true")
	}

	// 1. Create persisted iOS session.
	first, apiErr := mgr.CreateSession(map[string]any{"platform": "ios", "name": "login-qa", "persist": true})
	if apiErr != nil {
		t.Fatalf("CreateSession first failed: %v", apiErr.Message)
	}
	if !first.Persist || first.Resumed {
		t.Fatalf("first session persist=%v resumed=%v, want true/false", first.Persist, first.Resumed)
	}
	firstUDID := first.Device.UDID
	if firstUDID == "" {
		t.Fatal("first session missing UDID")
	}

	// 2. Stop keeps clone (shutdown only, NO delete).
	if _, err := mgr.StopSession(first.ID); err != nil {
		t.Fatalf("StopSession failed: %v", err.Message)
	}
	mgr.teardownWg.Wait()
	runner.mu.Lock()
	deletedAfterStop := append([]string{}, runner.deleted...)
	runner.mu.Unlock()
	if len(deletedAfterStop) != 0 {
		t.Fatalf("persisted clone must not be deleted on stop, deleted=%v", deletedAfterStop)
	}

	// 3. OrphanedCloneCandidates / prune must protect the persisted clone.
	if orphans := mgr.OrphanedCloneCandidates(); len(orphans) != 0 {
		t.Fatalf("persisted clone should be protected from orphan reap, got %#v", orphans)
	}

	// 4. Simulate daemon restart: new SessionManager loads persisted-sessions.json.
	mgr2 := newPersistTestEnv(t, stateDir, runner)
	if orphans := mgr2.OrphanedCloneCandidates(); len(orphans) != 0 {
		t.Fatalf("persisted clone should remain protected after restart, got %#v", orphans)
	}

	// 5. Resume session with same platform + name + persist=true.
	second, apiErr := mgr2.CreateSession(map[string]any{"platform": "ios", "name": "login-qa", "persist": true})
	if apiErr != nil {
		t.Fatalf("CreateSession second failed: %v", apiErr.Message)
	}
	if !second.Persist || !second.Resumed || second.Device.UDID != firstUDID {
		t.Fatalf("second session = %#v, want persist=true resumed=true udid=%s", second, firstUDID)
	}

	// 6. ForgetSession stops AND deletes the persisted clone.
	if _, err := mgr2.ForgetSession(second.ID); err != nil {
		t.Fatalf("ForgetSession failed: %v", err.Message)
	}
	mgr2.teardownWg.Wait()
	runner.mu.Lock()
	deletedAfterForget := append([]string{}, runner.deleted...)
	runner.mu.Unlock()
	if len(deletedAfterForget) != 1 || deletedAfterForget[0] != firstUDID {
		t.Fatalf("ForgetSession should delete %s, deleted=%v", firstUDID, deletedAfterForget)
	}

	// 7. PATCH UpdateSession toggles persist on/off.
	third, apiErr := mgr2.CreateSession(map[string]any{"platform": "ios", "name": "toggle-me"})
	if apiErr != nil {
		t.Fatalf("CreateSession third failed: %v", apiErr.Message)
	}
	if third.Persist {
		t.Fatal("third session should default to persist=false")
	}
	updated, apiErr := mgr2.UpdateSession(third.ID, map[string]any{"persist": true})
	if apiErr != nil || !updated.Persist {
		t.Fatalf("UpdateSession persist=true got %#v err=%#v", updated, apiErr)
	}
	updated, apiErr = mgr2.UpdateSession(third.ID, map[string]any{"persist": false})
	if apiErr != nil || updated.Persist {
		t.Fatalf("UpdateSession persist=false got %#v err=%#v", updated, apiErr)
	}
	// Clean up.
	_, _ = mgr2.StopSession(third.ID)
	mgr2.teardownWg.Wait()

	// 8. Externally deleted persisted clone drops stale record and falls back to cloning fresh.
	fourth, apiErr := mgr2.CreateSession(map[string]any{"platform": "ios", "name": "stale-test", "persist": true})
	if apiErr != nil {
		t.Fatalf("CreateSession fourth failed: %v", apiErr.Message)
	}
	staleUDID := fourth.Device.UDID
	_, _ = mgr2.StopSession(fourth.ID)
	mgr2.teardownWg.Wait()
	runner.mu.Lock()
	delete(runner.devices, staleUDID)
	runner.mu.Unlock()
	fifth, apiErr := mgr2.CreateSession(map[string]any{"platform": "ios", "name": "stale-test", "persist": true})
	if apiErr != nil {
		t.Fatalf("CreateSession fifth failed: %v", apiErr.Message)
	}
	if fifth.Resumed || fifth.Device.UDID == staleUDID || !strings.HasPrefix(fifth.Device.UDID, "22222222-") {
		t.Fatalf("expected fresh clone after external delete, got %#v (stale=%s)", fifth, staleUDID)
	}
	_, _ = mgr2.ForgetSession(fifth.ID)
	mgr2.teardownWg.Wait()
}

type androidPersistFakeRunner struct {
	mu        sync.Mutex
	avds      []string
	spawnArgs [][]string
	killed    []string
}

func (r *androidPersistFakeRunner) Run(command string, args []string, _ CommandOptions) (CommandOutput, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if strings.HasSuffix(command, "emulator") && len(args) == 1 && args[0] == "-list-avds" {
		out := strings.Join(r.avds, "\n") + "\n"
		return CommandOutput{Stdout: []byte(out), StdoutText: out}, nil
	}
	if strings.HasSuffix(command, "adb") {
		if len(args) >= 3 && args[2] == "get-state" {
			return CommandOutput{Stdout: []byte("device\n"), StdoutText: "device\n"}, nil
		}
		if len(args) >= 5 && args[2] == "shell" && args[3] == "getprop" && args[4] == "sys.boot_completed" {
			return CommandOutput{Stdout: []byte("1\n"), StdoutText: "1\n"}, nil
		}
		if len(args) >= 4 && args[2] == "emu" && args[3] == "kill" {
			r.killed = append(r.killed, args[1])
			return CommandOutput{}, nil
		}
	}
	return CommandOutput{}, nil
}

func (r *androidPersistFakeRunner) SpawnDetached(_ string, args []string, _ CommandOptions) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := append([]string{}, args...)
	r.spawnArgs = append(r.spawnArgs, cp)
	return 200, nil
}

func (r *androidPersistFakeRunner) Which(cmd string) string {
	switch {
	case cmd == "adb" || strings.HasSuffix(cmd, "/adb"):
		return "/sdk/platform-tools/adb"
	case cmd == "emulator" || strings.HasSuffix(cmd, "/emulator"):
		return "/sdk/emulator/emulator"
	default:
		return ""
	}
}

func (r *androidPersistFakeRunner) Kill(_ int, _ string) bool { return true }

func TestAndroidPersistSessionLifecycle(t *testing.T) {
	avdDir := t.TempDir()
	prevAvdDir := androidAvdDir
	androidAvdDir = avdDir
	t.Cleanup(func() { androidAvdDir = prevAvdDir })

	// Create template AVD with config.ini, a stale .lock file, and a snapshots/ dir.
	templateDir := filepath.Join(avdDir, "Pixel_8.avd")
	if err := os.MkdirAll(filepath.Join(templateDir, "snapshots", "default_boot"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(templateDir, "config.ini"), []byte("AvdId=Pixel_8\navd.ini.displayname=Pixel 8\nhw.lcd.width=1080\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(templateDir, "multiinstance.lock"), []byte("1234"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(templateDir, "userdata-qemu.img"), []byte("img"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(avdDir, "Pixel_8.ini"), []byte("avd.ini.encoding=UTF-8\npath="+templateDir+"\npath.rel=avd/Pixel_8.avd\ntarget=android-34\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	stateDir := t.TempDir()
	runner := &androidPersistFakeRunner{avds: []string{"Pixel_8", "mote-persist-abcdef123456"}}
	cfg := &Config{
		Port:                  0,
		Host:                  "127.0.0.1",
		MaxSessions:           4,
		DefaultIdleTimeoutSec: 1800,
		AndroidPortStart:      5554,
		StateDir:              stateDir,
		RecordingsDir:         t.TempDir(),
		ArtifactsDir:          t.TempDir(),
		BuildCacheDir:         t.TempDir(),
		RecordingResolution:   DefaultRecordingResolution,
		RecordingFps:          DefaultRecordingFps,
	}
	pollMs := 5
	timeoutMs := 200
	driver := NewDeviceDriver(cfg, runner, DeviceDriverOptions{
		AndroidReadyTimeoutMs: &timeoutMs,
		AndroidReadyPollMs:    &pollMs,
	})
	mgr := NewSessionManager(SessionManagerOptions{
		Config: cfg,
		Driver: driver,
		Hub:    NewEventHub(),
		CollectVitals: func() HostVitals {
			return HostVitals{DiskFreeBytes: 100 * BytesPerGB, MemoryPressure: "normal"}
		},
	})

	// 1. Device listing filters out mote-persist-* AVDs.
	templates, apiErr := mgr.ListTemplates()
	if apiErr != nil {
		t.Fatalf("ListTemplates failed: %v", apiErr.Message)
	}
	if len(templates) != 1 || templates[0].Name != "Pixel_8" {
		t.Fatalf("expected only Pixel_8 in templates, got %#v", templates)
	}

	// 2. Non-persisted Android session rejects PATCH persist=true.
	ephemeral, apiErr := mgr.CreateSession(map[string]any{"platform": "android", "name": "ephemeral"})
	if apiErr != nil {
		t.Fatalf("CreateSession ephemeral failed: %v", apiErr.Message)
	}
	if _, err := mgr.UpdateSession(ephemeral.ID, map[string]any{"persist": true}); err == nil || err.Status != http.StatusBadRequest || err.Code != "INVALID_REQUEST" {
		t.Fatalf("expected 400 INVALID_REQUEST on PATCH persist=true for non-persisted android session, got %#v", err)
	}
	_, _ = mgr.StopSession(ephemeral.ID)
	mgr.teardownWg.Wait()

	// 3. Create persisted Android session.
	expectedClone := androidPersistedAvdName("qa-android")
	first, apiErr := mgr.CreateSession(map[string]any{"platform": "android", "name": "qa-android", "persist": true})
	if apiErr != nil {
		t.Fatalf("CreateSession android persist failed: %v", apiErr.Message)
	}
	if !first.Persist || first.Resumed {
		t.Fatalf("first session persist=%v resumed=%v, want true/false", first.Persist, first.Resumed)
	}

	cloneDir := filepath.Join(avdDir, expectedClone+".avd")
	cloneIni := filepath.Join(avdDir, expectedClone+".ini")
	if _, err := os.Stat(cloneDir); err != nil {
		t.Fatalf("expected clone dir %s to exist: %v", cloneDir, err)
	}
	if _, err := os.Stat(filepath.Join(cloneDir, "multiinstance.lock")); !os.IsNotExist(err) {
		t.Fatal("expected .lock file to be skipped in clone")
	}
	if _, err := os.Stat(filepath.Join(cloneDir, "snapshots")); !os.IsNotExist(err) {
		t.Fatal("expected snapshots/ dir to be skipped in clone")
	}
	iniBytes, err := os.ReadFile(cloneIni)
	if err != nil {
		t.Fatalf("expected clone ini %s to exist: %v", cloneIni, err)
	}
	if !strings.Contains(string(iniBytes), "path="+cloneDir) || !strings.Contains(string(iniBytes), "path.rel=avd/"+expectedClone+".avd") {
		t.Fatalf("unexpected clone ini contents: %s", string(iniBytes))
	}
	cfgBytes, err := os.ReadFile(filepath.Join(cloneDir, "config.ini"))
	if err != nil {
		t.Fatalf("expected clone config.ini to exist: %v", err)
	}
	if !strings.Contains(string(cfgBytes), "AvdId="+expectedClone) || !strings.Contains(string(cfgBytes), "avd.ini.displayname="+expectedClone) {
		t.Fatalf("unexpected clone config.ini contents: %s", string(cfgBytes))
	}

	// Verify emulator args for persist mode omit -read-only and -no-snapshot-save so
	// userdata/qcow2 and quickboot snapshots persist cleanly across stop/resume.
	runner.mu.Lock()
	lastArgs := runner.spawnArgs[len(runner.spawnArgs)-1]
	runner.mu.Unlock()
	joined := strings.Join(lastArgs, " ")
	if strings.Contains(joined, "-read-only") || strings.Contains(joined, "-no-snapshot-save") {
		t.Fatalf("persisted android boot must omit -read-only and -no-snapshot-save, got %v", lastArgs)
	}
	if !strings.Contains(joined, "-avd "+expectedClone) {
		t.Fatalf("unexpected persisted android boot args: %v", lastArgs)
	}

	// 4. Stop keeps the cloned AVD on disk.
	if _, err := mgr.StopSession(first.ID); err != nil {
		t.Fatalf("StopSession failed: %v", err.Message)
	}
	mgr.teardownWg.Wait()
	if _, err := os.Stat(cloneDir); err != nil {
		t.Fatalf("persisted android AVD must be kept after stop: %v", err)
	}

	// 5. Simulate daemon restart and resume with the same name.
	mgr2 := NewSessionManager(SessionManagerOptions{
		Config: cfg,
		Driver: driver,
		Hub:    NewEventHub(),
		CollectVitals: func() HostVitals {
			return HostVitals{DiskFreeBytes: 100 * BytesPerGB, MemoryPressure: "normal"}
		},
	})
	second, apiErr := mgr2.CreateSession(map[string]any{"platform": "android", "name": "qa-android", "persist": true})
	if apiErr != nil {
		t.Fatalf("CreateSession resume android failed: %v", apiErr.Message)
	}
	if !second.Persist || !second.Resumed {
		t.Fatalf("second session persist=%v resumed=%v, want true/true", second.Persist, second.Resumed)
	}

	// 6. ForgetSession stops and deletes the cloned AVD.
	if _, err := mgr2.ForgetSession(second.ID); err != nil {
		t.Fatalf("ForgetSession failed: %v", err.Message)
	}
	mgr2.teardownWg.Wait()
	if _, err := os.Stat(cloneDir); !os.IsNotExist(err) {
		t.Fatalf("expected clone dir %s to be deleted after forget", cloneDir)
	}
	if _, err := os.Stat(cloneIni); !os.IsNotExist(err) {
		t.Fatalf("expected clone ini %s to be deleted after forget", cloneIni)
	}
}
