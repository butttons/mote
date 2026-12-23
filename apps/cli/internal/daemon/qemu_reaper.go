package daemon

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// qemuReapGracePeriod is the wait between SIGTERM and SIGKILL when reaping
// orphaned mote QEMU / Android emulator processes. Overridden in unit tests.
var qemuReapGracePeriod = 2 * time.Second

// qemuProcInfo represents a parsed QEMU / Android emulator process from `ps`.
type qemuProcInfo struct {
	pid     int
	ppid    int
	avd     string
	port    string
	command string
}

// isAndroidEmulatorExecutable returns true when cmd's executable basename is a
// QEMU binary or Android emulator binary. Checking only the first token avoids
// matching shells, grep, or log tailers whose arguments merely mention the name.
func isAndroidEmulatorExecutable(command string) bool {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return false
	}
	base := filepath.Base(fields[0])
	return strings.HasPrefix(base, "qemu-system") || base == "emulator" || base == "emulator-headless"
}

// extractEmulatorFlag extracts the value of a CLI flag such as "-avd" or "-port"
// from a tokenized command line, supporting both "-flag val" and "-flag=val".
func extractEmulatorFlag(fields []string, flag string) string {
	prefix := flag + "="
	for i := 0; i < len(fields); i++ {
		if fields[i] == flag && i+1 < len(fields) {
			return strings.TrimSpace(fields[i+1])
		}
		if strings.HasPrefix(fields[i], prefix) {
			return strings.TrimSpace(strings.TrimPrefix(fields[i], prefix))
		}
	}
	return ""
}

// parseQEMUProcesses extracts QEMU / Android emulator processes from raw `ps` output.
func parseQEMUProcesses(psOutput string) []qemuProcInfo {
	procs := parsePs(psOutput)
	out := make([]qemuProcInfo, 0)
	for _, p := range procs {
		if !isAndroidEmulatorExecutable(p.command) {
			continue
		}
		fields := strings.Fields(p.command)
		out = append(out, qemuProcInfo{
			pid:     p.pid,
			ppid:    p.ppid,
			avd:     extractEmulatorFlag(fields, "-avd"),
			port:    extractEmulatorFlag(fields, "-port"),
			command: p.command,
		})
	}
	return out
}

// isMoteOwnedQEMUProcess returns true only when a QEMU/emulator process belongs
// to mote: either its `-avd` starts with "mote-" or its `-port` matches a port
// known to have been spawned by this daemon. Unrelated user emulators and
// non-mote QEMU VMs always return false.
func isMoteOwnedQEMUProcess(proc qemuProcInfo, motePorts map[string]bool) bool {
	if strings.HasPrefix(proc.avd, "mote-") {
		return true
	}
	if proc.port != "" && motePorts[proc.port] {
		return true
	}
	return false
}

// findOrphanedQEMUProcesses filters `ps` output for mote-owned QEMU/emulator
// processes that are not associated with any active AVD or active console port.
func findOrphanedQEMUProcesses(psOutput string, activeAVDs, activePorts, motePorts map[string]bool) []qemuProcInfo {
	candidates := make([]qemuProcInfo, 0)
	for _, proc := range parseQEMUProcesses(psOutput) {
		if !isMoteOwnedQEMUProcess(proc, motePorts) {
			continue
		}
		if proc.avd != "" && activeAVDs[proc.avd] {
			continue
		}
		if proc.port != "" && activePorts[proc.port] {
			continue
		}
		candidates = append(candidates, proc)
	}
	return candidates
}

// reapQEMUProcessesWithRunner lists running processes via `ps`, terminates any
// orphaned mote-owned QEMU/emulator processes with SIGTERM, waits briefly, and
// escalates to SIGKILL for any PIDs still alive.
func reapQEMUProcessesWithRunner(ctx context.Context, runner CommandRunner, activeAVDs, activePorts, motePorts map[string]bool) (int, map[int]bool, error) {
	if runner == nil {
		return 0, nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	psArgs := []string{"-axo", "pid=,ppid=,pcpu=,rss=,time=,command="}
	res, err := runner.Run("ps", psArgs, CommandOptions{TimeoutMs: 5000, AllowFailure: true})
	if err != nil {
		return 0, nil, err
	}
	if res.ExitCode != 0 || strings.TrimSpace(res.StdoutText) == "" {
		return 0, nil, nil
	}
	orphans := findOrphanedQEMUProcesses(res.StdoutText, activeAVDs, activePorts, motePorts)
	if len(orphans) == 0 {
		return 0, nil, nil
	}

	signalled := make(map[int]bool, len(orphans))
	reaped := 0
	for _, proc := range orphans {
		if ctx.Err() != nil {
			return reaped, signalled, ctx.Err()
		}
		if proc.pid <= 0 {
			continue
		}
		if runner.Kill(proc.pid, "SIGTERM") {
			signalled[proc.pid] = true
			reaped++
		}
	}
	if len(signalled) == 0 {
		return 0, signalled, nil
	}

	// Wait briefly for graceful exit before escalating to SIGKILL.
	if qemuReapGracePeriod > 0 {
		timer := time.NewTimer(qemuReapGracePeriod)
		select {
		case <-ctx.Done():
			timer.Stop()
			return reaped, signalled, ctx.Err()
		case <-timer.C:
		}
	}

	checkRes, checkErr := runner.Run("ps", psArgs, CommandOptions{TimeoutMs: 5000, AllowFailure: true})
	if checkErr != nil || checkRes.ExitCode != 0 || strings.TrimSpace(checkRes.StdoutText) == "" {
		return reaped, signalled, nil
	}
	for _, proc := range parsePs(checkRes.StdoutText) {
		if signalled[proc.pid] {
			runner.Kill(proc.pid, "SIGKILL")
		}
	}
	return reaped, signalled, nil
}

// ReapOrphanedQEMUProcesses reaps orphaned mote-owned QEMU / Android emulator
// processes using the driver's CommandRunner. Processes matching activeAVDs or
// activePorts are never killed.
func (d *DeviceDriver) ReapOrphanedQEMUProcesses(ctx context.Context, activeAVDs, activePorts map[string]bool) (int, error) {
	if d == nil {
		return 0, nil
	}
	reaped, _, err := reapQEMUProcessesWithRunner(ctx, d.runner, activeAVDs, activePorts, nil)
	return reaped, err
}

// ReapAllMoteQEMUProcesses terminates all mote-owned QEMU / Android emulator
// processes on daemon shutdown, including any console ports tracked by this
// driver instance (which covers non-persist `-read-only` emulators).
func (d *DeviceDriver) ReapAllMoteQEMUProcesses(ctx context.Context) (int, error) {
	if d == nil {
		return 0, nil
	}
	motePorts := map[string]bool{}
	var trackedPIDs []int
	d.mu.Lock()
	for port := range d.usedPorts {
		motePorts[strconv.Itoa(port)] = true
	}
	for serial, pid := range d.androidPids {
		if strings.HasPrefix(serial, "emulator-") {
			port := strings.TrimPrefix(serial, "emulator-")
			if port != "" {
				motePorts[port] = true
			}
		}
		if pid > 0 {
			trackedPIDs = append(trackedPIDs, pid)
		}
	}
	d.mu.Unlock()

	reaped, signalled, err := reapQEMUProcessesWithRunner(ctx, d.runner, nil, nil, motePorts)
	// Also ensure any tracked PIDs that did not show up by AVD/port in `ps` get SIGTERM.
	for _, pid := range trackedPIDs {
		if signalled[pid] {
			continue
		}
		if d.runner != nil && d.runner.Kill(pid, "SIGTERM") {
			reaped++
		}
	}
	return reaped, err
}

// knownActiveAndroid returns AVD names and console ports belonging to active
// (non-stopped) sessions or warm-pool devices so the orphan reaper skips them.
func (s *SessionManager) knownActiveAndroid() (activeAVDs, activePorts map[string]bool) {
	activeAVDs = map[string]bool{}
	activePorts = map[string]bool{}
	addSerial := func(value string) {
		if strings.HasPrefix(value, "emulator-") {
			port := strings.TrimPrefix(value, "emulator-")
			if port != "" {
				activePorts[port] = true
			}
		}
	}
	s.mu.Lock()
	for _, record := range s.records {
		if record.state.status == "stopped" {
			continue
		}
		if record.state.cloneName != "" {
			activeAVDs[record.state.cloneName] = true
		}
		addSerial(record.state.serial)
		addSerial(record.state.udid)
		addSerial(record.state.deviceID)
	}
	for id := range s.tearingDown {
		addSerial(id)
	}
	s.mu.Unlock()
	if s.warmPool != nil {
		for udid := range s.warmPool.ActiveUDIDs() {
			addSerial(udid)
		}
	}
	return activeAVDs, activePorts
}

// ReapOrphanedQEMUProcesses reaps orphaned mote-owned QEMU / Android emulator
// processes not owned by any active session or warm-pool device.
func (s *SessionManager) ReapOrphanedQEMUProcesses(ctx context.Context) int {
	if s == nil || s.driver == nil {
		return 0
	}
	activeAVDs, activePorts := s.knownActiveAndroid()
	reaped, _ := s.driver.ReapOrphanedQEMUProcesses(ctx, activeAVDs, activePorts)
	return reaped
}
