package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCollectHostVitalsAndParseMemoryPressure(t *testing.T) {
	vitals := CollectHostVitals(t.TempDir())
	if vitals.DiskTotalBytes <= 0 {
		t.Fatalf("expected positive DiskTotalBytes, got %d", vitals.DiskTotalBytes)
	}
	if vitals.DiskFreeBytes < 0 || vitals.DiskFreeBytes > vitals.DiskTotalBytes {
		t.Fatalf("unexpected DiskFreeBytes=%d (total=%d)", vitals.DiskFreeBytes, vitals.DiskTotalBytes)
	}
	if got := parseMemoryPressureOutput("System-wide memory free percentage: 5%\n"); got != "critical" {
		t.Fatalf("expected critical, got %q", got)
	}
	if got := parseMemoryPressureOutput("System-wide memory free percentage: 20%\n"); got != "warn" {
		t.Fatalf("expected warn, got %q", got)
	}
	if got := parseMemoryPressureOutput("System-wide memory free percentage: 65%\n"); got != "normal" {
		t.Fatalf("expected normal, got %q", got)
	}
	if got := parseMemoryPressureOutput("The system has reached critical memory pressure"); got != "critical" {
		t.Fatalf("expected critical keyword match, got %q", got)
	}
}

func TestAdmissionGuardRejectsLowDiskAndCriticalMemory(t *testing.T) {
	cfg := LoadConfig(nil)
	cfg.MinFreeDiskBytes = 15 * BytesPerGB
	runner := newFakeRunner()
	driver := NewDeviceDriver(cfg, runner)
	hub := NewEventHub()
	lowDisk := HostVitals{DiskFreeBytes: 5 * BytesPerGB, DiskTotalBytes: 100 * BytesPerGB, MemoryPressure: "normal"}
	manager := NewSessionManager(SessionManagerOptions{
		Config:        cfg,
		Driver:        driver,
		Hub:           hub,
		CollectVitals: func() HostVitals { return lowDisk },
	})

	health := manager.Health()
	if health.Vitals == nil || health.Vitals.DiskFreeBytes != 5*BytesPerGB {
		t.Fatalf("expected vitals in health response, got %+v", health.Vitals)
	}

	_, err := manager.CreateSession(map[string]any{"platform": "ios", "name": "low-disk"})
	if err == nil || err.Status != 503 || err.Code != "host_low_disk" {
		t.Fatalf("expected 503 host_low_disk, got %+v", err)
	}

	critMem := HostVitals{DiskFreeBytes: 50 * BytesPerGB, DiskTotalBytes: 100 * BytesPerGB, MemoryPressure: "critical"}
	manager.collectVitals = func() HostVitals { return critMem }
	_, err = manager.CreateSession(map[string]any{"platform": "ios", "name": "crit-mem"})
	if err == nil || err.Status != 503 || err.Code != "host_memory_pressure" {
		t.Fatalf("expected 503 host_memory_pressure, got %+v", err)
	}
}

func TestPruneBuildCache(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	makeEntry := func(name string, size int, mod time.Time) string {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		f := filepath.Join(p, "app.bin")
		if err := os.WriteFile(f, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(f, mod, mod)
		_ = os.Chtimes(p, mod, mod)
		return p
	}

	old := makeEntry("old", 100, now.Add(-10*24*time.Hour))
	mid := makeEntry("mid", 200, now.Add(-2*time.Hour))
	newest := makeEntry("new", 200, now.Add(-1*time.Hour))

	freed, removed := PruneBuildCache(dir, 250, 7*24*time.Hour)
	if removed != 2 || freed != 300 {
		t.Fatalf("expected removed=2 freed=300, got removed=%d freed=%d", removed, freed)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("expected old entry removed")
	}
	if _, err := os.Stat(mid); !os.IsNotExist(err) {
		t.Fatalf("expected mid entry evicted by LRU")
	}
	if _, err := os.Stat(newest); err != nil {
		t.Fatalf("expected newest entry kept, err=%v", err)
	}
}

type stubSimctlRunner struct {
	fakeRunner
	onDelete func(udid string)
	devices  string
}

func (r *stubSimctlRunner) Run(cmd string, args []string, opts CommandOptions) (CommandOutput, error) {
	if cmd == "xcrun" && len(args) >= 4 && args[0] == "simctl" && args[1] == "list" {
		return CommandOutput{ExitCode: 0, Stdout: []byte(r.devices), StdoutText: r.devices}, nil
	}
	if cmd == "xcrun" && len(args) == 3 && args[0] == "simctl" && args[1] == "delete" {
		if r.onDelete != nil {
			r.onDelete(args[2])
		}
		return CommandOutput{ExitCode: 0}, nil
	}
	return r.fakeRunner.Run(cmd, args, opts)
}

func TestReapOrphanedClones(t *testing.T) {
	var deleted []string
	runner := &stubSimctlRunner{
		fakeRunner: *newFakeRunner(),
		devices: `{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-18-0":[
			{"udid":"ACTIVE-1","name":"mote-active"},
			{"udid":"WARM-1","name":"mote-warm"},
			{"udid":"ORPHAN-1","name":"mote-orphan"},
			{"udid":"TEMPLATE-1","name":"iPhone 16 Pro"}
		]}}`,
		onDelete: func(udid string) { deleted = append(deleted, udid) },
	}
	cfg := LoadConfig(nil)
	driver := NewDeviceDriver(cfg, runner)
	hub := NewEventHub()
	wp := NewWarmPoolManager(cfg, driver, hub, func() int { return 0 })
	wp.mu.Lock()
	wp.ready = append(wp.ready, warmEntry{udid: "WARM-1"})
	wp.mu.Unlock()
	manager := NewSessionManager(SessionManagerOptions{Config: cfg, Driver: driver, Hub: hub, WarmPool: wp})
	manager.records["s1"] = &sessionRecord{state: sessionState{id: "s1", status: "running", udid: "ACTIVE-1"}}

	reaped := manager.ReapOrphanedClones(context.Background())
	if reaped != 1 || len(deleted) != 1 || deleted[0] != "ORPHAN-1" {
		t.Fatalf("expected only ORPHAN-1 reaped, got reaped=%d deleted=%v", reaped, deleted)
	}
}

func TestRecoverAndRestartEndpoints(t *testing.T) {
	cfg := LoadConfig(nil)
	cfg.Port = 0
	cfg.AuthToken = "secret"
	cfg.BuildCacheDir = t.TempDir()
	runner := newFakeRunner()
	driver := NewDeviceDriver(cfg, runner)
	hub := NewEventHub()
	manager := NewSessionManager(SessionManagerOptions{
		Config:        cfg,
		Driver:        driver,
		Hub:           hub,
		CollectVitals: func() HostVitals { return HostVitals{DiskFreeBytes: 50 * BytesPerGB, DiskTotalBytes: 100 * BytesPerGB, MemoryPressure: "normal"} },
	})
	var restarted atomic.Bool
	restartedCh := make(chan struct{}, 1)
	srv, err := StartDaemonServer(ServerOptions{
		Config:  cfg,
		Manager: manager,
		Hub:     hub,
		Runner:  runner,
		OnRestart: func() {
			restarted.Store(true)
			restartedCh <- struct{}{}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// POST /api/host/recover
	req, _ := http.NewRequest("POST", srv.URL+"/api/host/recover", bytes.NewBufferString(`{"force":true,"pruneBuildCache":true}`))
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("expected 200 from recover, got %d", resp.StatusCode)
	}
	var recoverRes HostRecoverResult
	if err := json.NewDecoder(resp.Body).Decode(&recoverRes); err != nil {
		t.Fatal(err)
	}
	if !recoverRes.OK {
		t.Fatalf("expected ok=true, got %+v", recoverRes)
	}

	// POST /api/host/restart
	req2, _ := http.NewRequest("POST", srv.URL+"/api/host/restart", strings.NewReader(`{}`))
	req2.Header.Set("Authorization", "Bearer secret")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != 200 {
		t.Fatalf("expected 200 from restart, got %d", resp2.StatusCode)
	}
	select {
	case <-restartedCh:
		if !restarted.Load() {
			t.Fatal("expected OnRestart hook to run")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OnRestart hook")
	}
}
