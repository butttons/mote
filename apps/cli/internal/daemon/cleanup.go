package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"
)

type CleanupRecordingsOptions struct {
	ArtifactsDir       string
	RecordingsDir      string
	RetentionDays      int
	VideoRetentionDays int
	NowMs              int64
	RecordingStorage   RecordingStorageConfig
}

type CleanupRecordingsResult struct {
	Removed []string
	Failed  int
}

// CleanupExpiredRecordings removes artifacts older than retentionDays and
// expired recording directories (meta.expiresAt wins over dir mtime).
func CleanupExpiredRecordings(options CleanupRecordingsOptions) CleanupRecordingsResult {
	result := CleanupRecordingsResult{Removed: []string{}, Failed: 0}
	nowMs := options.NowMs
	if nowMs == 0 {
		nowMs = time.Now().UnixMilli()
	}
	if options.RecordingsDir != "" && options.RecordingStorage.IsConfigured() {
		cleanupOffloadedRecordingMedia(options.RecordingsDir, options.RecordingStorage, nowMs)
	}
	if options.RecordingsDir != "" && options.VideoRetentionDays > 0 {
		PruneRecordingVideos(options.RecordingsDir, options.RecordingStorage, options.VideoRetentionDays, nowMs)
	}
	if options.RetentionDays <= 0 {
		return result
	}
	cutoffMs := nowMs - int64(options.RetentionDays)*24*60*60*1000

	if options.ArtifactsDir != "" {
		entries, err := os.ReadDir(options.ArtifactsDir)
		if err == nil {
			for _, entry := range entries {
				if entry.IsDir() {
					continue
				}
				filePath := filepath.Join(options.ArtifactsDir, entry.Name())
				info, err := entry.Info()
				if err != nil {
					result.Failed++
					continue
				}
				if info.ModTime().UnixMilli() >= cutoffMs {
					continue
				}
				if err := os.Remove(filePath); err != nil {
					result.Failed++
					continue
				}
				result.Removed = append(result.Removed, entry.Name())
			}
		}
	}

	rootSet := map[string]bool{}
	roots := []string{}
	addRoot := func(root string) {
		if root == "" {
			return
		}
		abs, err := filepath.Abs(root)
		if err != nil {
			abs = filepath.Clean(root)
		}
		if !rootSet[abs] {
			rootSet[abs] = true
			roots = append(roots, abs)
		}
	}
	if options.RecordingsDir != "" {
		addRoot(options.RecordingsDir)
	}
	if options.ArtifactsDir != "" {
		addRoot(filepath.Join(options.ArtifactsDir, "recordings"))
	}

	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			dirPath := filepath.Join(root, entry.Name())
			if shouldRemoveRecordingDir(dirPath, nowMs, cutoffMs) {
				if err := os.RemoveAll(dirPath); err != nil {
					result.Failed++
					continue
				}
				result.Removed = append(result.Removed, entry.Name())
			}
		}
	}
	return result
}

func shouldRemoveRecordingDir(dirPath string, nowMs, cutoffMs int64) bool {
	data, err := os.ReadFile(filepath.Join(dirPath, "meta.json"))
	if err == nil {
		var meta map[string]any
		if json.Unmarshal(data, &meta) == nil {
			if raw, exists := meta["expiresAt"]; exists {
				if raw == nil {
					return false // keep forever
				}
				if s, ok := raw.(string); ok {
					if parsed, err := time.Parse(time.RFC3339Nano, s); err == nil {
						return parsed.UnixMilli() <= nowMs
					}
				}
			}
		}
	}
	info, err := os.Stat(dirPath)
	if err != nil {
		return false
	}
	return info.ModTime().UnixMilli() < cutoffMs
}

type buildCacheEntry struct {
	path    string
	size    int64
	modTime time.Time
}

func dirOrFileSize(path string) int64 {
	var total int64
	_ = filepath.Walk(path, func(_ string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		total += info.Size()
		return nil
	})
	return total
}

// PruneBuildCache removes entries in cacheDir older than maxAge and then
// evicts oldest entries by mtime until total size is at or below maxBytes.
func PruneBuildCache(cacheDir string, maxBytes int64, maxAge time.Duration) (int64, int) {
	if cacheDir == "" {
		return 0, 0
	}
	dirEntries, err := os.ReadDir(cacheDir)
	if err != nil {
		return 0, 0
	}
	entries := make([]buildCacheEntry, 0, len(dirEntries))
	var totalSize int64
	for _, entry := range dirEntries {
		path := filepath.Join(cacheDir, entry.Name())
		info, err := entry.Info()
		if err != nil {
			continue
		}
		size := dirOrFileSize(path)
		totalSize += size
		entries = append(entries, buildCacheEntry{
			path:    path,
			size:    size,
			modTime: info.ModTime(),
		})
	}
	var freedBytes int64
	var removed int
	remaining := make([]buildCacheEntry, 0, len(entries))
	cutoff := time.Now().Add(-maxAge)
	for _, e := range entries {
		if maxAge > 0 && e.modTime.Before(cutoff) {
			if err := os.RemoveAll(e.path); err == nil {
				freedBytes += e.size
				totalSize -= e.size
				removed++
				continue
			}
		}
		remaining = append(remaining, e)
	}
	if maxBytes > 0 && totalSize > maxBytes {
		sort.Slice(remaining, func(i, j int) bool {
			return remaining[i].modTime.Before(remaining[j].modTime)
		})
		for _, e := range remaining {
			if totalSize <= maxBytes {
				break
			}
			if err := os.RemoveAll(e.path); err == nil {
				freedBytes += e.size
				totalSize -= e.size
				removed++
			}
		}
	}
	return freedBytes, removed
}
