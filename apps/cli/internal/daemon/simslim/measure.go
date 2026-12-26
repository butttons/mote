// Adapted from simslim (https://github.com/interlap/simslim),
// Copyright (c) 2026 Interlap, MIT License.

package simslim

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Measurement is a simulator's real memory cost.
type Measurement struct {
	Processes           int     `json:"processes"`
	Bytes               int64   `json:"bytes"` // summed phys_footprint (compressed + dirty)
	CPU                 float64 `json:"cpu"`   // summed %cpu across the tree
	SharedCacheUnshared bool    `json:"sharedCacheUnshared,omitempty"`
	DyldCacheMissing    bool    `json:"dyldCacheMissing,omitempty"`
	RuntimeID           string  `json:"runtimeId,omitempty"`
}

// sharedCacheUnsharedThreshold is the dirty __DATA_CONST footprint on the
// simulator's sharingd above which the host is not sharing the dyld shared
// cache across simulator processes (~850 KB healthy vs ~88 MB on affected
// macOS 27.2.x hosts).
const sharedCacheUnsharedThreshold = 16 << 20

// Process is one process in a simulator's launchd tree.
type Process struct {
	PID     int     `json:"pid"`
	Command string  `json:"command"`
	Bytes   int64   `json:"bytes"`
	CPU     float64 `json:"cpu"`
}

// Measure sums the phys_footprint of every process in the device's launchd_sim tree.
func Measure(ctx context.Context, udid string) (Measurement, error) {
	root, err := simLaunchdPID(ctx, udid)
	if err != nil {
		return Measurement{}, err
	}
	snap, err := processSnapshot(ctx)
	if err != nil {
		return Measurement{}, err
	}
	footprint, err := footprintByPID(ctx)
	if err != nil {
		return Measurement{}, err
	}
	m := measureTree(root, snap, footprint)
	m.SharedCacheUnshared = probeSharedCacheUnshared(ctx, root, snap)
	if d, err := FindDevice(ctx, udid, ""); err == nil {
		m.RuntimeID = d.RuntimeID
		m.DyldCacheMissing, _ = MissingDyldCache(ctx, d.RuntimeID)
	}
	return m, nil
}

// MeasureFast sums phys_footprint and process count without running
// `simctl list devices` or `footprint -p` (suitable for periodic vitals polling).
func MeasureFast(ctx context.Context, udid string) (Measurement, error) {
	root, err := simLaunchdPID(ctx, udid)
	if err != nil {
		return Measurement{}, err
	}
	snap, err := processSnapshot(ctx)
	if err != nil {
		return Measurement{}, err
	}
	footprint, err := footprintByPID(ctx)
	if err != nil {
		return Measurement{}, err
	}
	return measureTree(root, snap, footprint), nil
}

// MeasureProcesses returns every process in the device's launchd tree sorted
// by memory descending.
func MeasureProcesses(ctx context.Context, udid string) ([]Process, error) {
	root, err := simLaunchdPID(ctx, udid)
	if err != nil {
		return nil, err
	}
	snap, err := processSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	footprint, err := footprintByPID(ctx)
	if err != nil {
		return nil, err
	}
	procs := make([]Process, 0)
	for pid := range treePIDs(root, snap.children) {
		procs = append(procs, Process{PID: pid, Command: snap.comm[pid], Bytes: footprint[pid], CPU: snap.cpu[pid]})
	}
	sort.Slice(procs, func(i, j int) bool {
		if procs[i].Bytes != procs[j].Bytes {
			return procs[i].Bytes > procs[j].Bytes
		}
		return procs[i].PID < procs[j].PID
	})
	return procs, nil
}

// MeasureMany takes one process and footprint snapshot for every requested
// simulator.
func MeasureMany(ctx context.Context, udids []string) (map[string]Measurement, map[string]string) {
	measurements := make(map[string]Measurement, len(udids))
	errorsByUDID := make(map[string]string)
	roots := make(map[string]int, len(udids))
	for _, udid := range udids {
		root, err := simLaunchdPID(ctx, udid)
		if err != nil {
			errorsByUDID[udid] = err.Error()
			continue
		}
		roots[udid] = root
	}
	if len(roots) == 0 {
		return measurements, errorsByUDID
	}
	snap, err := processSnapshot(ctx)
	if err != nil {
		for udid := range roots {
			errorsByUDID[udid] = err.Error()
		}
		return measurements, errorsByUDID
	}
	footprint, err := footprintByPID(ctx)
	if err != nil {
		for udid := range roots {
			errorsByUDID[udid] = err.Error()
		}
		return measurements, errorsByUDID
	}
	for udid, root := range roots {
		measurements[udid] = measureTree(root, snap, footprint)
	}
	return measurements, errorsByUDID
}

// ProbeAnyBootedSharedCacheUnshared checks whether any currently booted
// simulator on this host exhibits the unshared dyld shared cache bug
// (e.g. macOS 27.2.x where sharingd __DATA_CONST dirty > 16 MB).
// Returns (checked, unshared, dirtyBytes).
func ProbeAnyBootedSharedCacheUnshared(ctx context.Context) (checked bool, unshared bool, dirtyBytes int64) {
	snap, err := processSnapshot(ctx)
	if err != nil {
		return false, false, 0
	}
	// Find any booted simulator's launchd_sim via pgrep.
	out, err := exec.CommandContext(ctx, "pgrep", "-f", "/data/var/run/launchd_bootstrap").Output()
	if err != nil {
		return false, false, 0
	}
	for _, field := range strings.Fields(string(out)) {
		root, err := strconv.Atoi(field)
		if err != nil || root <= 0 {
			continue
		}
		pid := findSharingdPID(root, snap)
		if pid == 0 {
			continue
		}
		fpOut, err := exec.CommandContext(ctx, "footprint", "-p", strconv.Itoa(pid)).Output()
		if err != nil {
			continue
		}
		if dirty, ok := ParseFootprintDataConstDirty(string(fpOut)); ok {
			return true, dirty > sharedCacheUnsharedThreshold, dirty
		}
	}
	return false, false, 0
}

func treePIDs(root int, children map[int][]int) map[int]bool {
	seen := map[int]bool{}
	stack := []int{root}
	for len(stack) > 0 {
		pid := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[pid] {
			continue
		}
		seen[pid] = true
		stack = append(stack, children[pid]...)
	}
	return seen
}

func measureTree(root int, snap psSnapshot, footprint map[int]int64) Measurement {
	var m Measurement
	for pid := range treePIDs(root, snap.children) {
		m.Processes++
		m.Bytes += footprint[pid]
		m.CPU += snap.cpu[pid]
	}
	return m
}

func simLaunchdPID(ctx context.Context, udid string) (int, error) {
	out, err := exec.CommandContext(ctx, "pgrep", "-f", udid+"/data/var/run/launchd_bootstrap").Output()
	if err != nil {
		return 0, fmt.Errorf("simulator %s does not appear to be booted", udid)
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return 0, fmt.Errorf("simulator %s does not appear to be booted", udid)
	}
	return strconv.Atoi(fields[0])
}

type psSnapshot struct {
	children map[int][]int
	cpu      map[int]float64
	comm     map[int]string
}

func processSnapshot(ctx context.Context) (psSnapshot, error) {
	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid,ppid,%cpu,comm").Output()
	if err != nil {
		return psSnapshot{}, err
	}
	return parsePS(string(out)), nil
}

func parsePS(out string) psSnapshot {
	snap := psSnapshot{children: map[int][]int{}, cpu: map[int]float64{}, comm: map[int]string{}}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		if err1 != nil || err2 != nil {
			continue
		}
		snap.children[ppid] = append(snap.children[ppid], pid)
		if cpu, err := strconv.ParseFloat(f[2], 64); err == nil {
			snap.cpu[pid] = cpu
		}
		snap.comm[pid] = commName(strings.Join(f[3:], " "))
	}
	return snap
}

func commName(path string) string {
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[i+1:]
	}
	return path
}

var topMemLine = regexp.MustCompile(`^\s*(\d+)\s+([0-9.]+[KMGB+]?)`)

func footprintByPID(ctx context.Context) (map[int]int64, error) {
	out, err := exec.CommandContext(ctx, "top", "-l", "1", "-stats", "pid,mem").Output()
	if err != nil {
		return nil, err
	}
	mem := map[int]int64{}
	for _, line := range strings.Split(string(out), "\n") {
		g := topMemLine.FindStringSubmatch(line)
		if g == nil {
			continue
		}
		pid, _ := strconv.Atoi(g[1])
		mem[pid] = parseBytes(g[2])
	}
	return mem, nil
}

func parseBytes(s string) int64 {
	s = strings.TrimSuffix(strings.TrimSpace(s), "+")
	if s == "" {
		return 0
	}
	mult := int64(1)
	switch s[len(s)-1] {
	case 'K':
		mult, s = 1<<10, s[:len(s)-1]
	case 'M':
		mult, s = 1<<20, s[:len(s)-1]
	case 'G':
		mult, s = 1<<30, s[:len(s)-1]
	case 'B':
		s = s[:len(s)-1]
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return int64(v * float64(mult))
}

func findSharingdPID(root int, snap psSnapshot) int {
	pid := 0
	for p := range treePIDs(root, snap.children) {
		if snap.comm[p] == "sharingd" && (pid == 0 || p < pid) {
			pid = p
		}
	}
	return pid
}

func probeSharedCacheUnshared(ctx context.Context, root int, snap psSnapshot) bool {
	pid := findSharingdPID(root, snap)
	if pid == 0 {
		return false
	}
	out, err := exec.CommandContext(ctx, "footprint", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return false
	}
	dirty, ok := ParseFootprintDataConstDirty(string(out))
	return ok && dirty > sharedCacheUnsharedThreshold
}

// ParseFootprintDataConstDirty extracts the Dirty byte count of the
// __DATA_CONST row from `footprint -p <pid>` output.
func ParseFootprintDataConstDirty(out string) (int64, bool) {
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 || f[len(f)-1] != "__DATA_CONST" {
			continue
		}
		raw := f[0]
		if f[1] == "B" || f[1] == "KB" || f[1] == "MB" || f[1] == "GB" {
			raw += strings.TrimSuffix(f[1], "B")
		} else {
			raw = strings.TrimSuffix(raw, "B")
		}
		return parseBytes(raw), true
	}
	return 0, false
}
