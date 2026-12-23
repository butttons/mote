package daemon

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

type killRecord struct {
	pid    int
	signal string
}

type stubQEMURunner struct {
	fakeRunner
	mu       sync.Mutex
	psCalls  int
	psOutput func(call int) string
	kills    []killRecord
}

func (r *stubQEMURunner) Run(cmd string, args []string, opts CommandOptions) (CommandOutput, error) {
	if cmd == "ps" {
		r.mu.Lock()
		call := r.psCalls
		r.psCalls++
		fn := r.psOutput
		r.mu.Unlock()
		out := ""
		if fn != nil {
			out = fn(call)
		}
		return CommandOutput{ExitCode: 0, Stdout: []byte(out), StdoutText: out}, nil
	}
	if cmd == "xcrun" && len(args) >= 4 && args[0] == "simctl" && args[1] == "list" {
		body := `{"devices":{}}`
		return CommandOutput{ExitCode: 0, Stdout: []byte(body), StdoutText: body}, nil
	}
	return r.fakeRunner.Run(cmd, args, opts)
}

func (r *stubQEMURunner) Kill(pid int, signal string) bool {
	r.mu.Lock()
	r.kills = append(r.kills, killRecord{pid: pid, signal: signal})
	r.mu.Unlock()
	return true
}

func (r *stubQEMURunner) snapshotKills() []killRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]killRecord, len(r.kills))
	copy(out, r.kills)
	return out
}

func (r *stubQEMURunner) psCallCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.psCalls
}

func TestParseQEMUProcessesAndSafety(t *testing.T) {
	ps := strings.Join([]string{
		"101 1 5.0 1024 0:01.00 /Users/dev/Library/Android/sdk/emulator/qemu/darwin-aarch64/qemu-system-aarch64 -avd Pixel_8_API_35 -port 5554",
		"102 1 2.0 2048 0:02.00 qemu-system-x86_64 -m 4096 -hda vm.qcow2",
		"103 1 1.0 512 0:00.50 /bin/bash -c echo qemu-system-aarch64 -avd mote-fake-shell",
		"104 1 0.1 128 0:00.01 grep mote-persist-",
		"105 1 10.0 4096 0:10.00 /Users/dev/Library/Android/sdk/emulator/qemu/darwin-aarch64/qemu-system-aarch64 -avd mote-persist-active -port 5556",
		"106 1 8.0 4096 0:08.00 /Users/dev/Library/Android/sdk/emulator/emulator -avd=mote-persist-orphan -port=5558 -no-window",
		"107 1 3.0 1024 0:03.00 /Users/dev/Library/Android/sdk/emulator/emulator-headless -avd mote-orphan-2 -port 5560",
	}, "\n")

	parsed := parseQEMUProcesses(ps)
	if len(parsed) != 5 {
		t.Fatalf("expected 5 QEMU/emulator procs (excluding bash/grep), got %d: %+v", len(parsed), parsed)
	}

	orphans := findOrphanedQEMUProcesses(ps, map[string]bool{"mote-persist-active": true}, map[string]bool{}, nil)
	if len(orphans) != 2 {
		t.Fatalf("expected 2 orphaned mote procs, got %d: %+v", len(orphans), orphans)
	}
	if orphans[0].pid != 106 || orphans[0].avd != "mote-persist-orphan" || orphans[0].port != "5558" {
		t.Fatalf("unexpected first orphan: %+v", orphans[0])
	}
	if orphans[1].pid != 107 || orphans[1].avd != "mote-orphan-2" || orphans[1].port != "5560" {
		t.Fatalf("unexpected second orphan: %+v", orphans[1])
	}
}

func TestReapOrphanedQEMUProcessesEscalatesToSIGKILL(t *testing.T) {
	origGrace := qemuReapGracePeriod
	qemuReapGracePeriod = 5 * time.Millisecond
	t.Cleanup(func() { qemuReapGracePeriod = origGrace })

	initialPS := strings.Join([]string{
		"101 1 5.0 1024 0:01.00 /sdk/emulator/qemu-system-aarch64 -avd Pixel_8_API_35 -port 5552",
		"102 1 2.0 2048 0:02.00 qemu-system-x86_64 -m 4096",
		"103 1 4.0 1024 0:03.00 /sdk/emulator/qemu-system-aarch64 -avd mote-persist-active -port 5554",
		"104 1 4.0 1024 0:03.00 /sdk/emulator/qemu-system-aarch64 -avd mote-persist-byport -port 5556",
		"105 1 4.0 1024 0:03.00 /sdk/emulator/qemu-system-aarch64 -avd mote-persist-graceful -port 5558",
		"106 1 4.0 1024 0:03.00 /sdk/emulator/qemu-system-aarch64 -avd mote-orphan-stuck -port 5560",
	}, "\n")
	afterTermPS := strings.Join([]string{
		"101 1 5.0 1024 0:01.00 /sdk/emulator/qemu-system-aarch64 -avd Pixel_8_API_35 -port 5552",
		"102 1 2.0 2048 0:02.00 qemu-system-x86_64 -m 4096",
		"103 1 4.0 1024 0:03.00 /sdk/emulator/qemu-system-aarch64 -avd mote-persist-active -port 5554",
		"104 1 4.0 1024 0:03.00 /sdk/emulator/qemu-system-aarch64 -avd mote-persist-byport -port 5556",
		// 105 exited gracefully after SIGTERM; 106 is still alive.
		"106 1 4.0 1024 0:03.00 /sdk/emulator/qemu-system-aarch64 -avd mote-orphan-stuck -port 5560",
	}, "\n")

	runner := &stubQEMURunner{
		fakeRunner: *newFakeRunner(),
		psOutput: func(call int) string {
			if call == 0 {
				return initialPS
			}
			return afterTermPS
		},
	}
	driver := NewDeviceDriver(LoadConfig(nil), runner)

	reaped, err := driver.ReapOrphanedQEMUProcesses(
		context.Background(),
		map[string]bool{"mote-persist-active": true},
		map[string]bool{"5556": true},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if reaped != 2 {
		t.Fatalf("expected 2 reaped processes, got %d", reaped)
	}

	kills := runner.snapshotKills()
	want := []killRecord{
		{pid: 105, signal: "SIGTERM"},
		{pid: 106, signal: "SIGTERM"},
		{pid: 106, signal: "SIGKILL"},
	}
	if len(kills) != len(want) {
		t.Fatalf("expected kills %+v, got %+v", want, kills)
	}
	for i := range want {
		if kills[i] != want[i] {
			t.Fatalf("kill[%d]: expected %+v, got %+v", i, want[i], kills[i])
		}
	}
}

func TestRecoverHostReapsOrphanedQEMUProcesses(t *testing.T) {
	origGrace := qemuReapGracePeriod
	qemuReapGracePeriod = 5 * time.Millisecond
	t.Cleanup(func() { qemuReapGracePeriod = origGrace })

	ps := strings.Join([]string{
		"201 1 1.0 1024 0:01.00 /sdk/emulator/qemu-system-aarch64 -avd Pixel_8_API_35 -port 5550",
		"202 1 1.0 1024 0:01.00 /sdk/emulator/qemu-system-aarch64 -avd mote-persist-active -port 5554",
		"203 1 1.0 1024 0:01.00 /sdk/emulator/qemu-system-aarch64 -avd mote-persist-orphan -port 5556",
		"204 1 1.0 1024 0:01.00 /sdk/emulator/qemu-system-aarch64 -avd Pixel_8_API_36 -read-only -port 5558",
	}, "\n")

	runner := &stubQEMURunner{
		fakeRunner: *newFakeRunner(),
		psOutput: func(call int) string {
			if call == 0 {
				return ps
			}
			return ""
		},
	}
	cfg := LoadConfig(nil)
	cfg.BuildCacheDir = t.TempDir()
	driver := NewDeviceDriver(cfg, runner)
	driver.mu.Lock()
	driver.usedPorts[5558] = true
	driver.mu.Unlock()

	hub := NewEventHub()
	mgr := NewSessionManager(SessionManagerOptions{Config: cfg, Driver: driver, Hub: hub})
	mgr.records["s1"] = &sessionRecord{state: sessionState{
		id:        "s1",
		platform:  "android",
		status:    "running",
		serial:    "emulator-5554",
		cloneName: "mote-persist-active",
	}}

	// Non-force recover: only orphaned mote-* AVD (pid 203) is reaped.
	res := mgr.RecoverHost(context.Background(), HostRecoverRequest{Force: false})
	if res.ReapedQemuProcesses != 1 {
		t.Fatalf("expected non-force recover to reap 1 qemu process, got %d", res.ReapedQemuProcesses)
	}
	kills := runner.snapshotKills()
	if len(kills) != 1 || kills[0].pid != 203 || kills[0].signal != "SIGTERM" {
		t.Fatalf("expected only pid 203 SIGTERM on non-force recover, got %+v", kills)
	}

	// Reset runner and test force recover: stops session and reaps all mote-owned processes (202, 203, 204), never 201.
	runner.mu.Lock()
	runner.kills = nil
	runner.psCalls = 0
	runner.mu.Unlock()
	driver.mu.Lock()
	driver.usedPorts[5558] = true
	driver.mu.Unlock()

	forceRes := mgr.RecoverHost(context.Background(), HostRecoverRequest{Force: true})
	if forceRes.ReapedQemuProcesses != 3 {
		t.Fatalf("expected force recover to reap 3 qemu processes, got %d", forceRes.ReapedQemuProcesses)
	}
	for _, k := range runner.snapshotKills() {
		if k.pid == 201 {
			t.Fatalf("force recover MUST NOT kill unrelated user emulator pid 201: %+v", runner.snapshotKills())
		}
	}
}

func TestDaemonStartupAndShutdownReapQEMUProcesses(t *testing.T) {
	origGrace := qemuReapGracePeriod
	qemuReapGracePeriod = 5 * time.Millisecond
	t.Cleanup(func() { qemuReapGracePeriod = origGrace })

	startupPS := strings.Join([]string{
		"301 1 1.0 1024 0:01.00 /sdk/emulator/qemu-system-aarch64 -avd Pixel_8_API_35 -port 5550",
		"302 1 1.0 1024 0:01.00 /sdk/emulator/qemu-system-aarch64 -avd mote-crashed-prev -port 5554",
	}, "\n")
	shutdownPS := strings.Join([]string{
		"301 1 1.0 1024 0:01.00 /sdk/emulator/qemu-system-aarch64 -avd Pixel_8_API_35 -port 5550",
		"303 1 1.0 1024 0:01.00 /sdk/emulator/qemu-system-aarch64 -avd Pixel_8_API_36 -read-only -port 5556",
	}, "\n")

	var mu sync.Mutex
	phase := "startup"
	runner := &stubQEMURunner{
		fakeRunner: *newFakeRunner(),
		psOutput: func(call int) string {
			mu.Lock()
			p := phase
			mu.Unlock()
			if p == "startup" && call == 0 {
				return startupPS
			}
			if p == "shutdown" && call == 0 {
				return shutdownPS
			}
			return ""
		},
	}
	cfg := LoadConfig(nil)
	cfg.Port = 0
	cfg.AuthToken = "secret"
	driver := NewDeviceDriver(cfg, runner)
	hub := NewEventHub()
	mgr := NewSessionManager(SessionManagerOptions{Config: cfg, Driver: driver, Hub: hub})

	srv, err := StartDaemonServer(ServerOptions{
		Config:  cfg,
		Manager: mgr,
		Hub:     hub,
		Runner:  runner,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Wait for async startup reaper to run and signal pid 302.
	deadline := time.Now().Add(2 * time.Second)
	for {
		kills := runner.snapshotKills()
		found302 := false
		for _, k := range kills {
			if k.pid == 301 {
				t.Fatalf("startup reaper MUST NOT kill user emulator pid 301")
			}
			if k.pid == 302 && k.signal == "SIGTERM" {
				found302 = true
			}
		}
		if found302 && runner.psCallCount() >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for startup reaper to signal pid 302; psCalls=%d kills=%+v", runner.psCallCount(), kills)
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Switch phase to shutdown and register a daemon-tracked port (5556).
	mu.Lock()
	phase = "shutdown"
	mu.Unlock()
	runner.mu.Lock()
	runner.kills = nil
	runner.psCalls = 0
	runner.mu.Unlock()
	driver.mu.Lock()
	driver.usedPorts[5556] = true
	driver.androidPids["emulator-5556"] = 303
	driver.mu.Unlock()

	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}

	shutdownKills := runner.snapshotKills()
	if len(shutdownKills) != 1 || shutdownKills[0].pid != 303 || shutdownKills[0].signal != "SIGTERM" {
		t.Fatalf("expected shutdown reaper to send single SIGTERM to pid 303, got %+v", shutdownKills)
	}
}
