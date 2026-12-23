package daemon

import (
	"context"
	"encoding/json"
	"runtime"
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

// OrphanedCloneCandidates lists `mote-*` simulators that no active session or
// warm-pool entry owns. Shutdown golden templates (`mote-template-*`) are
// user-curated base devices and are never candidates.
func (s *SessionManager) OrphanedCloneCandidates() []OrphanedCloneDevice {
	if s.driver == nil || s.driver.runner == nil {
		return nil
	}
	res, err := s.driver.runner.Run("xcrun", []string{"simctl", "list", "devices", "-j"}, CommandOptions{TimeoutMs: 10000, AllowFailure: true})
	if err != nil || res.ExitCode != 0 || strings.TrimSpace(string(res.Stdout)) == "" {
		return nil
	}
	var payload struct {
		Devices map[string][]struct {
			UDID string `json:"udid"`
			Name string `json:"name"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(res.Stdout, &payload); err != nil {
		return nil
	}
	known := s.knownActiveUDIDs()
	out := []OrphanedCloneDevice{}
	for _, list := range payload.Devices {
		for _, dev := range list {
			if !strings.HasPrefix(dev.Name, "mote-") || dev.UDID == "" || strings.HasPrefix(dev.Name, "mote-template-") {
				continue
			}
			if known[dev.UDID] {
				continue
			}
			out = append(out, OrphanedCloneDevice{UDID: dev.UDID, Name: dev.Name})
		}
	}
	return out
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
