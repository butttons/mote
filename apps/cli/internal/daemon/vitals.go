package daemon

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// VitalsMetadata describes the measurement scope and CPU unit semantics for a
// session's vitals readings so callers can interpret iOS app-scoped vs Android
// emulator-scoped numbers unambiguously.
type VitalsMetadata struct {
	Scope    string `json:"scope,omitempty"`
	CPUNote  string `json:"cpuNote,omitempty"`
	CPUCores int    `json:"cpuCores,omitempty"`
}

func vitalsMetadataForPlatform(platform string) VitalsMetadata {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "ios":
		return VitalsMetadata{
			Scope:    "app",
			CPUNote:  "% of one core for the foreground app process (may exceed 100% across multiple cores); memBytes is physical footprint when available, else RSS",
			CPUCores: runtime.NumCPU(),
		}
	case "android":
		return VitalsMetadata{
			Scope:    "emulator",
			CPUNote:  "summed % across emulator/QEMU processes (may exceed 100% on multi-core hosts); memBytes is total emulator footprint/RSS, not a single app",
			CPUCores: runtime.NumCPU(),
		}
	default:
		return VitalsMetadata{}
	}
}

// VitalsSample is one CPU/memory reading for a session's simulator or emulator.
type VitalsSample struct {
	T            int64   `json:"t"`
	CPU          float64 `json:"cpu"`      // percent of one core, summed over the device's processes
	MemBytes     int64   `json:"memBytes"` // memory of the measured process(es)
	SimMemBytes  int64   `json:"simMemBytes,omitempty"`  // whole-simulator phys_footprint (iOS)
	SimProcesses int     `json:"simProcesses,omitempty"` // process count under launchd_sim (iOS)
	// App names the iOS app the reading belongs to (bundle id, or "SpringBoard" on the home screen).
	App string `json:"app,omitempty"`
}

const (
	vitalsMaxSamples = 120
	vitalsMinGapMs   = 1500
)

type psProc struct {
	pid, ppid int
	cpu       float64
	rssKB     int64
	cpuSec    float64 // cumulative CPU time; deltas give the instantaneous rate (ps %cpu is a lifetime average)
	command   string
}

// parsePsTime reads ps's cumulative CPU time: `M:SS.ss`, `H:MM:SS.ss` or `D-HH:MM:SS`.
func parsePsTime(raw string) (float64, bool) {
	days := 0.0
	if i := strings.Index(raw, "-"); i > 0 {
		d, err := strconv.ParseFloat(raw[:i], 64)
		if err != nil {
			return 0, false
		}
		days, raw = d, raw[i+1:]
	}
	parts := strings.Split(raw, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	total := 0.0
	for _, part := range parts {
		v, err := strconv.ParseFloat(part, 64)
		if err != nil {
			return 0, false
		}
		total = total*60 + v
	}
	return total + days*86400, true
}

// parsePs reads `ps -axo pid=,ppid=,pcpu=,rss=,time=,command=` output (time is optional).
func parsePs(out string) []psProc {
	var procs []psProc
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		pid, e1 := strconv.Atoi(fields[0])
		ppid, e2 := strconv.Atoi(fields[1])
		cpu, e3 := strconv.ParseFloat(fields[2], 64)
		rss, e4 := strconv.ParseInt(fields[3], 10, 64)
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
			continue
		}
		proc := psProc{pid: pid, ppid: ppid, cpu: cpu, rssKB: rss, command: strings.Join(fields[4:], " ")}
		if sec, ok := parsePsTime(fields[4]); ok && len(fields) >= 6 {
			proc.cpuSec = sec
			proc.command = strings.Join(fields[5:], " ")
		}
		procs = append(procs, proc)
	}
	return procs
}

// deviceUsage sums CPU and RSS over the process tree that belongs to one device.
// iOS: the tree under that simulator's launchd_sim. Android: the emulator
// process started with `-port <console port>` (serial emulator-5554 → 5554).
func deviceUsage(procs []psProc, platform, udid, serial string) (cpu float64, memBytes int64, pids []int, ok bool) {
	var rootPids []int
	for _, p := range procs {
		switch platform {
		case "ios":
			if udid != "" && strings.Contains(p.command, "launchd_sim") && strings.Contains(p.command, udid) {
				rootPids = append(rootPids, p.pid)
			}
		case "android":
			port := strings.TrimPrefix(serial, "emulator-")
			if port != "" && port != serial && (strings.Contains(p.command, "qemu-system") || strings.Contains(p.command, "emulator")) &&
				strings.Contains(p.command, "-port "+port) {
				rootPids = append(rootPids, p.pid)
			}
		}
	}
	if len(rootPids) == 0 {
		return 0, 0, nil, false
	}
	children := map[int][]int{}
	byPid := map[int]psProc{}
	for _, p := range procs {
		children[p.ppid] = append(children[p.ppid], p.pid)
		byPid[p.pid] = p
	}
	seen := map[int]bool{}
	var walk func(pid int)
	walk = func(pid int) {
		if seen[pid] {
			return
		}
		seen[pid] = true
		pids = append(pids, pid)
		if p, exists := byPid[pid]; exists {
			cpu += p.cpu
			memBytes += p.rssKB * 1024
		}
		for _, c := range children[pid] {
			walk(c)
		}
	}
	for _, pid := range rootPids {
		walk(pid)
	}
	return cpu, memBytes, pids, true
}

// footprintBytes asks macOS for the processes' physical footprint, which (unlike
// summed RSS) doesn't count shared pages once per process. It is CPU-heavy for a
// simulator's few hundred processes, so callers cache it.
func footprintBytes(pids []int) (int64, bool) {
	return footprintBytesWithin(pids, 0)
}

// footprintBytesWithin is footprintBytes bounded by `limit` (0 = unbounded).
func footprintBytesWithin(pids []int, limit time.Duration) (int64, bool) {
	if len(pids) == 0 {
		return 0, false
	}
	file, err := os.CreateTemp("", "mote-footprint-*.json")
	if err != nil {
		return 0, false
	}
	path := file.Name()
	_ = file.Close()
	defer os.Remove(path)
	args := []string{"-f", "bytes", "-j", path}
	for _, pid := range pids {
		args = append(args, "-p", strconv.Itoa(pid))
	}
	ctx := context.Background()
	if limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	_ = exec.CommandContext(ctx, "footprint", args...).Run() // exits non-zero when some pids vanished; the JSON still lists the rest
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	var doc struct {
		Total int64 `json:"total footprint"`
	}
	if json.Unmarshal(raw, &doc) != nil || doc.Total <= 0 {
		return 0, false
	}
	return doc.Total, true
}

type vitalsStore struct {
	mu         sync.Mutex
	history    map[string][]VitalsSample
	memBytes   map[string]int64 // last physical footprint per session
	memAtMs    map[string]int64
	memRunning map[string]bool
	cpuMarks   map[string]cpuMark
}

type cpuMark struct {
	sec  float64
	atMs int64
}

var sessionVitals = &vitalsStore{
	history:    map[string][]VitalsSample{},
	memBytes:   map[string]int64{},
	memAtMs:    map[string]int64{},
	memRunning: map[string]bool{},
	cpuMarks:   map[string]cpuMark{},
}

const vitalsMemRefreshMs = 10_000

// memoryFor returns the cached footprint, refreshing it in the background when
// stale; the first reading falls back to summed RSS.
// Caller holds sessionVitals.mu.
func (v *vitalsStore) memoryFor(id string, pids []int, fallback int64, now int64) int64 {
	cached, have := v.memBytes[id]
	if len(pids) == 1 {
		// One process (the iPhone app on screen): `footprint` takes ~0.15s, so read it fresh every
		// sample (a cached value lags badly while an app is launching) instead of compressed RSS.
		if bytes, ok := footprintBytesWithin(pids, 1500*time.Millisecond); ok {
			v.memBytes[id], v.memAtMs[id] = bytes, now
			return bytes
		}
		if have {
			return cached
		}
	}
	stale := !have || now-v.memAtMs[id] >= vitalsMemRefreshMs
	if stale && !v.memRunning[id] {
		v.memRunning[id] = true
		go func() {
			bytes, ok := footprintBytes(pids)
			v.mu.Lock()
			defer v.mu.Unlock()
			v.memRunning[id] = false
			v.memAtMs[id] = time.Now().UnixMilli()
			if ok {
				v.memBytes[id] = bytes
			}
		}()
	}
	if !have {
		// `footprint` can take many seconds on a busy host; use summed RSS until it lands so the
		// first reading (and a recording's first samples) aren't blocked on it.
		return fallback
	}
	return cached
}

// SessionVitals returns the recent CPU/memory history for a session, taking a
// fresh sample when the latest one is stale. History builds while a viewer polls.
func (s *SessionManager) SessionVitals(id string) ([]VitalsSample, *ApiError) {
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, NewApiError(404, "SESSION_NOT_FOUND", "Session not found.", nil)
	}
	status, platform, udid, serial := record.state.status, record.state.platform, record.state.udid, record.state.serial
	s.mu.Unlock()
	if status != "running" && status != "idle" {
		sessionVitals.mu.Lock()
		samples := append([]VitalsSample{}, sessionVitals.history[id]...)
		// Keep the (capped) history so an ended session's graphs survive reloads; only drop
		// the per-sample sampler state.
		if status == "stopped" {
			delete(sessionVitals.memBytes, id)
			delete(sessionVitals.memAtMs, id)
		}
		sessionVitals.mu.Unlock()
		return samples, nil
	}
	sessionVitals.mu.Lock()
	defer sessionVitals.mu.Unlock()
	hist := sessionVitals.history[id]
	now := time.Now().UnixMilli()
	if len(hist) == 0 || now-hist[len(hist)-1].T >= vitalsMinGapMs {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,pcpu=,rss=,time=,command=").Output()
		cancel()
		if err == nil {
			procs := parsePs(string(out))
			if cpu, rss, pids, ok := deviceUsage(procs, platform, udid, serial); ok {
				app := ""
				simProcesses := 0
				var simMem int64
				if platform == "ios" {
					simProcesses = len(pids)
					simMem = sessionVitals.memoryFor(id+"|__sim__", pids, rss, now)
					// Measure the app on the iPhone's screen, not the whole simulator (mostly Mac-side work).
					pid, label, found := iosForegroundProcess(procs, pids)
					if !found {
						// Nothing measurable on the phone yet; skip rather than report the Mac.
						return append([]VitalsSample{}, hist...), nil
					}
					pids, app = []int{pid}, label
					for _, p := range procs {
						if p.pid == pid {
							rss = p.rssKB * 1024
							break
						}
					}
				}
				key := id + "|" + app
				if !sessionVitals.hasCPUMark(key) {
					// First reading of this app: ps's %cpu is a decayed lifetime figure that reads
					// several hundred percent right after launch. Take a short baseline instead.
					sessionVitals.cpuMarks[key] = cpuMark{sec: sumCpuSec(procs, pids), atMs: now}
					time.Sleep(300 * time.Millisecond)
					now = time.Now().UnixMilli()
					if out2, err2 := exec.Command("ps", "-axo", "pid=,ppid=,pcpu=,rss=,time=,command=").Output(); err2 == nil {
						procs = parsePs(string(out2))
					}
				}
				cpu = sessionVitals.cpuPercent(key, sumCpuSec(procs, pids), cpu, now)
				mem := sessionVitals.memoryFor(key, pids, rss, now)
				hist = append(hist, VitalsSample{T: now, CPU: cpu, MemBytes: mem, SimMemBytes: simMem, SimProcesses: simProcesses, App: app})
				if len(hist) > vitalsMaxSamples {
					hist = hist[len(hist)-vitalsMaxSamples:]
				}
				sessionVitals.history[id] = hist
			}
		}
	}
	return append([]VitalsSample{}, hist...), nil
}

var iosAppExecRegex = regexp.MustCompile(`/([^/ ]+)\.app/([^/ ]+)(?: |$)`)

// iosInfrastructureApps are always-running system apps that are never "the app on screen".
var iosInfrastructureApps = []string{"InputUI", "PosterBoard", "Spotlight", "SpringBoard", "WidgetRenderer", "ClockPoster", "Camera Shortcuts"}

// iosForegroundProcess finds the process of the app on the simulated iPhone's screen: the most
// recently launched app process in the device's tree (extensions and system UI excluded), or
// SpringBoard when no app is running. It only reads `ps` output so it never blocks on the device.
func iosForegroundProcess(procs []psProc, treePids []int) (pid int, label string, ok bool) {
	inTree := map[int]bool{}
	for _, p := range treePids {
		inTree[p] = true
	}
	bestPid, bestLabel := 0, ""
	springBoard := 0
	for _, p := range procs {
		if !inTree[p.pid] {
			continue
		}
		if strings.Contains(p.command, "/SpringBoard.app/SpringBoard") {
			springBoard = p.pid
			continue
		}
		if strings.Contains(p.command, ".appex") || strings.Contains(p.command, "/PlugIns/") || strings.Contains(p.command, "/Extensions/") {
			continue
		}
		isUserApp := strings.Contains(p.command, "/Containers/Bundle/Application/")
		isSystemApp := strings.Contains(p.command, "/RuntimeRoot/Applications/")
		if !isUserApp && !isSystemApp {
			continue
		}
		m := iosAppExecRegex.FindStringSubmatch(p.command)
		if m == nil {
			continue
		}
		skip := false
		for _, infra := range iosInfrastructureApps {
			if strings.HasPrefix(m[1], infra) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		if p.pid > bestPid {
			bestPid, bestLabel = p.pid, m[1]
		}
	}
	if bestPid != 0 {
		return bestPid, bestLabel, true
	}
	if springBoard != 0 {
		return springBoard, "SpringBoard", true
	}
	return 0, "", false
}

func sumCpuSec(procs []psProc, pids []int) float64 {
	want := map[int]bool{}
	for _, p := range pids {
		want[p] = true
	}
	total := 0.0
	for _, p := range procs {
		if want[p.pid] {
			total += p.cpuSec
		}
	}
	return total
}

// cpuPercent turns cumulative CPU seconds into a rate (100 = one core) over the time since the
// previous reading of the same key. The first reading falls back to ps's lifetime average.
// Caller holds sessionVitals.mu.
func (v *vitalsStore) hasCPUMark(key string) bool {
	_, ok := v.cpuMarks[key]
	return ok
}

func (v *vitalsStore) cpuPercent(key string, cpuSec, fallback float64, now int64) float64 {
	prev, had := v.cpuMarks[key]
	v.cpuMarks[key] = cpuMark{sec: cpuSec, atMs: now}
	if !had || now <= prev.atMs || cpuSec < prev.sec {
		return fallback
	}
	pct := (cpuSec - prev.sec) / (float64(now-prev.atMs) / 1000) * 100
	if pct < 0 {
		return 0
	}
	return pct
}
