package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// HostRecoverRequest configures POST /api/host/recover.
type HostRecoverRequest struct {
	Force           bool  `json:"force"`
	ResetSimService bool  `json:"resetSimService"`
	PruneBuildCache *bool `json:"pruneBuildCache,omitempty"`
}

// HostRecoverResult summarizes actions taken by POST /api/host/recover.
type HostRecoverResult struct {
	OK                  bool  `json:"ok"`
	StoppedSessions     int   `json:"stoppedSessions"`
	ReapedClones        int   `json:"reapedClones"`
	ReapedQemuProcesses int   `json:"reapedQemuProcesses"`
	FreedCacheBytes     int64 `json:"freedCacheBytes"`
	SimServiceReset     bool  `json:"simServiceReset"`
}

func (s *SessionManager) hostVitals() HostVitals {
	if s.collectVitals != nil {
		return s.collectVitals()
	}
	dir := ""
	if s.config != nil {
		dir = s.config.RecordingsDir
	}
	return CollectHostVitals(dir)
}

func (s *SessionManager) knownActiveUDIDs() map[string]bool {
	known := map[string]bool{}
	s.mu.Lock()
	for _, record := range s.records {
		if record.state.status != "stopped" {
			if record.state.udid != "" {
				known[record.state.udid] = true
			}
			if record.state.deviceID != "" {
				known[record.state.deviceID] = true
			}
		}
	}
	for udid := range s.tearingDown {
		known[udid] = true
	}
	s.mu.Unlock()
	for udid := range s.warmPool.ActiveUDIDs() {
		known[udid] = true
	}
	for udid := range s.persistedUDIDs() {
		known[udid] = true
	}
	return known
}

// ReapOrphanedClones lists iOS simulator devices via `xcrun simctl list devices -j`,
// finds any `mote-*` clone whose UDID is not in active sessions or the warm pool,
// and deletes it.
func (s *SessionManager) ReapOrphanedClones(ctx context.Context) int {
	if ctx == nil {
		ctx = context.Background()
	}
	reaped := 0
	for _, dev := range s.OrphanedCloneCandidates() {
		if ctx.Err() != nil {
			return reaped
		}
		delRes, delErr := s.driver.runner.Run("xcrun", []string{"simctl", "delete", dev.UDID}, CommandOptions{TimeoutMs: 10000, AllowFailure: true})
		if delErr == nil && delRes.ExitCode == 0 {
			reaped++
		}
	}
	return reaped
}

// OrphanedCloneDevice is a leaked mote-owned simulator clone.
type OrphanedCloneDevice struct {
	UDID string
	Name string
}

// OrphanedAndroidAVD is an unreferenced, non-running `mote-persist-*` AVD clone
// (or leftover empty stub dir / dangling `.ini`) in the Android AVD directory.
type OrphanedAndroidAVD struct {
	Name      string
	AVDPath   string
	INIPath   string
	SizeBytes int64
	EmptyStub bool
}

// listIosDeviceUDIDs runs `xcrun simctl list devices -j` once and returns the
// set of all existing iOS simulator UDIDs, any orphaned `mote-*` clones, and
// whether discovery succeeded.
func (s *SessionManager) listIosDeviceUDIDs() (map[string]bool, []OrphanedCloneDevice, bool) {
	if s == nil || s.driver == nil || s.driver.runner == nil {
		return nil, nil, false
	}
	res, err := s.driver.runner.Run("xcrun", []string{"simctl", "list", "devices", "-j"}, CommandOptions{TimeoutMs: 10000, AllowFailure: true})
	if err != nil || res.ExitCode != 0 || strings.TrimSpace(string(res.Stdout)) == "" {
		return nil, nil, false
	}
	var payload struct {
		Devices map[string][]struct {
			UDID string `json:"udid"`
			Name string `json:"name"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(res.Stdout, &payload); err != nil {
		return nil, nil, false
	}
	known := s.knownActiveUDIDs()
	allUDIDs := map[string]bool{}
	orphans := []OrphanedCloneDevice{}
	for _, list := range payload.Devices {
		for _, dev := range list {
			if dev.UDID != "" {
				allUDIDs[dev.UDID] = true
			}
			if !strings.HasPrefix(dev.Name, "mote-") || dev.UDID == "" || strings.HasPrefix(dev.Name, "mote-template-") {
				continue
			}
			if known[dev.UDID] {
				continue
			}
			orphans = append(orphans, OrphanedCloneDevice{UDID: dev.UDID, Name: dev.Name})
		}
	}
	return allUDIDs, orphans, true
}

// OrphanedCloneCandidates lists `mote-*` simulators that no active session or
// warm-pool entry owns. Shutdown golden templates (`mote-template-*`) are
// user-curated base devices and are never candidates.
func (s *SessionManager) OrphanedCloneCandidates() []OrphanedCloneDevice {
	_, orphans, ok := s.listIosDeviceUDIDs()
	if !ok {
		return nil
	}
	return orphans
}

// protectedAndroidAVDs returns the set of Android AVD names that must never be
// pruned: active sessions, sessions currently tearing down, persisted session
// references, and any running QEMU/emulator process discovered via `ps`.
// Returns ok=false if running emulator inspection fails so callers fail safe.
func (s *SessionManager) protectedAndroidAVDs() (map[string]bool, bool) {
	protected := map[string]bool{}
	s.mu.Lock()
	for _, record := range s.records {
		if record.state.status != "stopped" && record.state.cloneName != "" {
			protected[record.state.cloneName] = true
		}
	}
	for id := range s.tearingDown {
		if strings.HasPrefix(id, "mote-persist-") {
			protected[id] = true
		}
	}
	for _, entry := range s.persistedSessions {
		if entry.Platform != "android" {
			continue
		}
		if entry.CloneName != "" {
			protected[entry.CloneName] = true
		}
		if entry.UDID != "" {
			protected[entry.UDID] = true
		}
	}
	s.mu.Unlock()

	if s.driver != nil && s.driver.runner != nil {
		res, err := s.driver.runner.Run("ps", []string{"-axo", "pid=,ppid=,pcpu=,rss=,time=,command="}, CommandOptions{TimeoutMs: 5000, AllowFailure: true})
		if err != nil || res.ExitCode != 0 {
			return nil, false
		}
		for _, proc := range parseQEMUProcesses(res.StdoutText) {
			if proc.avd != "" {
				protected[proc.avd] = true
			}
		}
	}
	return protected, true
}

// OrphanedAndroidAVDCandidates lists unreferenced, non-running `mote-persist-*`
// AVD clones (and empty stub `.avd` dirs / dangling `.ini` files). Non-mote
// base AVDs (such as `Pixel_8_API_36`) are never candidates.
func (s *SessionManager) OrphanedAndroidAVDCandidates() []OrphanedAndroidAVD {
	protected, ok := s.protectedAndroidAVDs()
	if !ok {
		return nil
	}
	avdDir := getAndroidAvdDir()
	entries, err := os.ReadDir(avdDir)
	if err != nil {
		return nil
	}
	names := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "mote-persist-") {
			continue
		}
		switch {
		case strings.HasSuffix(name, ".avd"):
			base := strings.TrimSuffix(name, ".avd")
			if base != "" {
				names[base] = true
			}
		case strings.HasSuffix(name, ".ini"):
			base := strings.TrimSuffix(name, ".ini")
			if base != "" {
				names[base] = true
			}
		}
	}
	out := make([]OrphanedAndroidAVD, 0, len(names))
	for base := range names {
		if protected[base] {
			continue
		}
		avdPath := filepath.Join(avdDir, base+".avd")
		iniPath := filepath.Join(avdDir, base+".ini")
		var size int64
		hasAVD := false
		hasINI := false
		emptyAVD := false
		if info, statErr := os.Stat(avdPath); statErr == nil {
			hasAVD = true
			if info.IsDir() {
				sub, readErr := os.ReadDir(avdPath)
				if readErr == nil && len(sub) == 0 {
					emptyAVD = true
				}
			}
			size += dirOrFileSize(avdPath)
		} else {
			avdPath = ""
		}
		if info, statErr := os.Stat(iniPath); statErr == nil {
			hasINI = true
			size += info.Size()
		} else {
			iniPath = ""
		}
		if !hasAVD && !hasINI {
			continue
		}
		out = append(out, OrphanedAndroidAVD{
			Name:      base,
			AVDPath:   avdPath,
			INIPath:   iniPath,
			SizeBytes: size,
			EmptyStub: hasAVD && emptyAVD && !hasINI,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// StalePersistedSessions returns entries in persisted-sessions.json whose
// underlying simulator UDID or Android AVD no longer exists on disk and is not
// referenced by any active or tearing-down session.
func (s *SessionManager) StalePersistedSessions(iosUDIDs map[string]bool, iosOK bool) []PersistedSession {
	active := map[string]bool{}
	s.mu.Lock()
	for _, record := range s.records {
		if record.state.status == "stopped" {
			continue
		}
		if record.state.udid != "" {
			active[record.state.udid] = true
		}
		if record.state.deviceID != "" {
			active[record.state.deviceID] = true
		}
		if record.state.cloneName != "" {
			active[record.state.cloneName] = true
		}
	}
	for id := range s.tearingDown {
		active[id] = true
	}
	entries := make([]PersistedSession, 0, len(s.persistedSessions))
	for _, entry := range s.persistedSessions {
		entries = append(entries, entry)
	}
	s.mu.Unlock()

	avdDir := getAndroidAvdDir()
	var stale []PersistedSession
	for _, entry := range entries {
		switch entry.Platform {
		case "ios":
			if !iosOK || entry.UDID == "" || active[entry.UDID] {
				continue
			}
			if !iosUDIDs[entry.UDID] {
				stale = append(stale, entry)
			}
		case "android":
			clone := entry.CloneName
			if clone == "" {
				clone = entry.UDID
			}
			if clone == "" || active[clone] || active[entry.UDID] {
				continue
			}
			_, avdErr := os.Stat(filepath.Join(avdDir, clone+".avd"))
			_, iniErr := os.Stat(filepath.Join(avdDir, clone+".ini"))
			if os.IsNotExist(avdErr) && os.IsNotExist(iniErr) {
				stale = append(stale, entry)
			}
		}
	}
	sort.Slice(stale, func(i, j int) bool {
		if stale[i].Platform != stale[j].Platform {
			return stale[i].Platform < stale[j].Platform
		}
		return stale[i].Name < stale[j].Name
	})
	return stale
}

// DrainActiveSessions stops all non-stopped sessions cleanly.
func (s *SessionManager) DrainActiveSessions(endedBy string) int {
	s.mu.Lock()
	var ids []string
	for id, record := range s.records {
		if record.state.status != "stopped" {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	stopped := 0
	for _, id := range ids {
		if _, err := s.StopSession(id, StopSessionOptions{EndedBy: endedBy}); err == nil {
			stopped++
		}
	}
	return stopped
}

// RecoverHost performs non-destructive or forced recovery on the daemon host.
func (s *SessionManager) RecoverHost(ctx context.Context, req HostRecoverRequest) HostRecoverResult {
	result := HostRecoverResult{OK: true}
	s.mu.Lock()
	var toStop []string
	for id, record := range s.records {
		if record.state.status == "stopped" {
			continue
		}
		if req.Force || record.state.status == "error" || record.state.status == "stuck" {
			toStop = append(toStop, id)
		}
	}
	s.mu.Unlock()
	for _, id := range toStop {
		if _, err := s.StopSession(id, StopSessionOptions{EndedBy: "recover"}); err == nil {
			result.StoppedSessions++
		}
	}
	result.ReapedClones = s.ReapOrphanedClones(ctx)
	if req.Force && s.driver != nil {
		if reaped, err := s.driver.ReapAllMoteQEMUProcesses(ctx); err == nil {
			result.ReapedQemuProcesses = reaped
		}
	} else {
		result.ReapedQemuProcesses = s.ReapOrphanedQEMUProcesses(ctx)
	}
	shouldPrune := req.PruneBuildCache == nil || *req.PruneBuildCache
	if shouldPrune && s.config != nil && s.config.BuildCacheDir != "" {
		maxBytes := s.config.BuildCacheMaxBytes
		if maxBytes <= 0 {
			maxBytes = int64(DefaultBuildCacheMaxGB) * BytesPerGB
		}
		freed, _ := PruneBuildCache(s.config.BuildCacheDir, maxBytes, DefaultBuildCacheMaxAge)
		result.FreedCacheBytes = freed
	}
	if req.ResetSimService && runtime.GOOS == "darwin" && s.driver != nil && s.driver.runner != nil {
		_, _ = s.driver.runner.Run("xcrun", []string{"simctl", "shutdown", "all"}, CommandOptions{TimeoutMs: 15000, AllowFailure: true})
		_, _ = s.driver.runner.Run("killall", []string{"-9", "com.apple.CoreSimulator.CoreSimulatorService"}, CommandOptions{TimeoutMs: 5000, AllowFailure: true})
		result.SimServiceReset = true
	}
	return result
}
