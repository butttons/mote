package daemon

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// PruneRequest selects what `mote prune` may remove. With no category set the
// safe defaults run: stale temp files, expired artifacts/recordings, orphaned
// mote clones and stale build-cache staging dirs. builds/native/states are
// opt-in because users can still want them.
type PruneRequest struct {
	DryRun     bool   `json:"dryRun,omitempty"`
	OlderThan  string `json:"olderThan,omitempty"` // e.g. "7d", "24h"
	All        bool   `json:"all,omitempty"`
	Builds     bool   `json:"builds,omitempty"`
	Native     bool   `json:"native,omitempty"`
	States     bool   `json:"states,omitempty"`
	Recordings bool   `json:"recordings,omitempty"`
	Artifacts  bool   `json:"artifacts,omitempty"`
	Tmp        bool   `json:"tmp,omitempty"`
	Orphans    bool   `json:"orphans,omitempty"`
}

type PruneCategoryReport struct {
	Category string   `json:"category"`
	Files    int      `json:"files"`
	Bytes    int64    `json:"bytes"`
	Removed  int      `json:"removed"`
	Skipped  int      `json:"skipped"`
	Errors   []string `json:"errors,omitempty"`
	Note     string   `json:"note,omitempty"`
}

type PruneReport struct {
	DryRun     bool                  `json:"dryRun"`
	Categories []PruneCategoryReport `json:"categories"`
	TotalBytes int64                 `json:"totalBytes"`
	TotalFiles int                   `json:"totalFiles"`
}

// ParsePruneDuration accepts Go durations plus a "d" (days) suffix.
func ParsePruneDuration(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if raw == "" {
		return 0, nil
	}
	if strings.HasSuffix(raw, "d") {
		num := strings.TrimSpace(strings.TrimSuffix(raw, "d"))
		days, err := strconv.ParseFloat(num, 64)
		if err != nil || math.IsNaN(days) || math.IsInf(days, 0) || days < 0 {
			return 0, NewApiError(400, "INVALID_REQUEST", `olderThan must look like "7d" or "24h".`, nil)
		}
		ns := days * 24 * float64(time.Hour)
		if math.IsNaN(ns) || math.IsInf(ns, 0) || ns >= float64(math.MaxInt64) {
			return 0, NewApiError(400, "INVALID_REQUEST", `olderThan duration is out of range.`, nil)
		}
		return time.Duration(ns), nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		return 0, NewApiError(400, "INVALID_REQUEST", `olderThan must look like "7d" or "24h".`, nil)
	}
	return d, nil
}

var tmpPruneGlobs = []string{"mote-window-*.png", "mote-frame-*.png", "mote-shot-*.png", "mote-ios-driver-*.png", "mote-state-*.tar.gz"}
var nativeCacheHashRegex = regexp.MustCompile(`^([0-9a-f]{64})(\.[a-z]+)?$`)

const stalePrunePath = time.Hour

// removeOrCount deletes path (unless dryRun) and records it in rep.
func removeOrCount(rep *PruneCategoryReport, path string, size int64, dryRun bool) {
	rep.Files++
	rep.Bytes += size
	if dryRun {
		return
	}
	if err := os.RemoveAll(path); err != nil {
		rep.Skipped++
		rep.Errors = append(rep.Errors, err.Error())
		return
	}
	rep.Removed++
}

// RunPrune executes the request against this host's managed locations only.
func (s *SessionManager) RunPrune(ctx context.Context, req PruneRequest) (PruneReport, error) {
	olderThan, err := ParsePruneDuration(req.OlderThan)
	if err != nil {
		return PruneReport{}, err
	}
	explicit := req.Builds || req.Native || req.States || req.Recordings || req.Artifacts || req.Tmp || req.Orphans
	defaults := !explicit && !req.All
	want := func(flag bool) bool { return flag || req.All || defaults }
	report := PruneReport{DryRun: req.DryRun, Categories: []PruneCategoryReport{}}
	add := func(r PruneCategoryReport) {
		report.Categories = append(report.Categories, r)
		report.TotalBytes += r.Bytes
		report.TotalFiles += r.Files
	}
	now := time.Now()
	cfg := s.config

	if want(req.Tmp) {
		rep := PruneCategoryReport{Category: "tmp"}
		for _, g := range tmpPruneGlobs {
			matches, _ := filepath.Glob(filepath.Join(os.TempDir(), g))
			for _, m := range matches {
				info, statErr := os.Stat(m)
				if statErr != nil || now.Sub(info.ModTime()) < stalePrunePath {
					continue
				}
				removeOrCount(&rep, m, info.Size(), req.DryRun)
			}
		}
		add(rep)
	}

	if want(req.Builds) && cfg != nil && cfg.BuildCacheDir != "" {
		rep := PruneCategoryReport{Category: "builds"}
		threshold := olderThan
		explicitBuilds := req.Builds || req.All
		entries, _ := os.ReadDir(cfg.BuildCacheDir)
		for _, e := range entries {
			path := filepath.Join(cfg.BuildCacheDir, e.Name())
			info, statErr := e.Info()
			if statErr != nil {
				continue
			}
			age := now.Sub(info.ModTime())
			stagingDir := strings.HasPrefix(e.Name(), ".tmp-")
			// A directory touched in the last hour may be an in-flight download.
			if age < stalePrunePath {
				rep.Skipped++
				continue
			}
			if !stagingDir {
				if !explicitBuilds {
					continue
				}
				if !req.All && threshold > 0 && age < threshold {
					continue
				}
			}
			removeOrCount(&rep, path, dirOrFileSize(path), req.DryRun)
		}
		add(rep)
	}

	if want(req.Native) && (req.Native || req.All) {
		rep := PruneCategoryReport{Category: "native"}
		dir := filepath.Join(userHomeOrTmp(), ".cache", "mote", "native")
		current := map[string]bool{}
		for _, spec := range allHelperSpecs() {
			if h := spec.currentHash(); h != "" {
				current[h] = true
			}
		}
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			m := nativeCacheHashRegex.FindStringSubmatch(e.Name())
			if m == nil || current[m[1]] {
				continue
			}
			path := filepath.Join(dir, e.Name())
			info, statErr := e.Info()
			if statErr != nil {
				continue
			}
			if olderThan > 0 && now.Sub(info.ModTime()) < olderThan {
				continue
			}
			removeOrCount(&rep, path, dirOrFileSize(path), req.DryRun)
		}
		add(rep)
	}

	if want(req.States) && (req.States || req.All) && cfg != nil {
		rep := PruneCategoryReport{Category: "states"}
		dir := stateDirForConfig(cfg)
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".tar.gz") {
				continue
			}
			info, statErr := e.Info()
			if statErr != nil {
				continue
			}
			if !req.All && (olderThan == 0 || now.Sub(info.ModTime()) < olderThan) {
				continue
			}
			removeOrCount(&rep, filepath.Join(dir, e.Name()), info.Size(), req.DryRun)
		}
		add(rep)
	}

	if want(req.Artifacts) && cfg != nil && cfg.ArtifactsDir != "" && cfg.RecordingRetentionDays > 0 {
		rep := PruneCategoryReport{Category: "artifacts"}
		cutoff := now.Add(-time.Duration(cfg.RecordingRetentionDays) * 24 * time.Hour)
		entries, _ := os.ReadDir(cfg.ArtifactsDir)
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			info, statErr := e.Info()
			if statErr != nil || info.ModTime().After(cutoff) {
				continue
			}
			removeOrCount(&rep, filepath.Join(cfg.ArtifactsDir, e.Name()), info.Size(), req.DryRun)
		}
		add(rep)
	}

	if want(req.Recordings) && cfg != nil {
		rep := PruneCategoryReport{Category: "recordings"}
		if req.DryRun {
			rep.Note = "expired recordings are removed per recordingRetentionDays on a real run"
		} else {
			res := CleanupExpiredRecordings(CleanupRecordingsOptions{
				ArtifactsDir: "", RecordingsDir: cfg.RecordingsDir,
				RetentionDays: cfg.RecordingRetentionDays, VideoRetentionDays: cfg.VideoRetentionDays,
				RecordingStorage: cfg.RecordingStorage,
			})
			rep.Files = len(res.Removed)
			rep.Removed = len(res.Removed)
			rep.Skipped = res.Failed
		}
		add(rep)
	}

	if want(req.Orphans) {
		rep := PruneCategoryReport{Category: "orphans"}
		iosUDIDs, iosOrphans, iosOK := s.listIosDeviceUDIDs()
		for _, dev := range iosOrphans {
			rep.Files++
			if req.DryRun {
				continue
			}
			res, runErr := s.driver.runner.Run("xcrun", []string{"simctl", "delete", dev.UDID}, CommandOptions{TimeoutMs: 10000, AllowFailure: true})
			if runErr != nil || res.ExitCode != 0 {
				rep.Skipped++
				continue
			}
			rep.Removed++
		}
		for _, avd := range s.OrphanedAndroidAVDCandidates() {
			rep.Files++
			rep.Bytes += avd.SizeBytes
			if req.DryRun {
				continue
			}
			var removeErr error
			if avd.INIPath != "" {
				if err := os.Remove(avd.INIPath); err != nil && !os.IsNotExist(err) {
					removeErr = err
				}
			}
			if avd.AVDPath != "" {
				if err := os.RemoveAll(avd.AVDPath); err != nil {
					removeErr = err
				}
			}
			if removeErr != nil {
				rep.Skipped++
				rep.Errors = append(rep.Errors, removeErr.Error())
				continue
			}
			rep.Removed++
		}
		add(rep)

		if stale := s.StalePersistedSessions(iosUDIDs, iosOK); len(stale) > 0 {
			prep := PruneCategoryReport{Category: "persisted", Files: len(stale)}
			if !req.DryRun {
				for _, entry := range stale {
					if _, removed := s.removePersistedSession(entry.Platform, entry.Name); removed {
						prep.Removed++
					} else {
						prep.Skipped++
					}
				}
			}
			add(prep)
		}
	}

	sort.SliceStable(report.Categories, func(i, j int) bool { return report.Categories[i].Category < report.Categories[j].Category })
	return report, nil
}

func userHomeOrTmp() string {
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return home
	}
	return os.TempDir()
}
