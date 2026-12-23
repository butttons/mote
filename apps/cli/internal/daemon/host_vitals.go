package daemon

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	BytesPerGB = int64(1024 * 1024 * 1024)

	DefaultMinFreeDiskGB       = 15
	DefaultRecordDisableDiskGB = 25
	DefaultBuildCacheMaxGB     = 5
	DefaultBuildCacheMaxAge    = 7 * 24 * time.Hour
)

// HostVitals reports lightweight host disk and memory health metrics.
type HostVitals struct {
	DiskFreeBytes  int64  `json:"diskFreeBytes"`
	DiskTotalBytes int64  `json:"diskTotalBytes"`
	MemoryPressure string `json:"memoryPressure,omitempty"`
}

func existingStatPath(dir string) string {
	path := strings.TrimSpace(dir)
	if path == "" {
		return "."
	}
	abs, err := filepath.Abs(path)
	if err == nil {
		path = abs
	}
	for {
		if _, err := os.Stat(path); err == nil {
			return path
		}
		parent := filepath.Dir(path)
		if parent == path {
			return "."
		}
		path = parent
	}
}

// CollectHostVitals gathers disk space and (on darwin) memory pressure metrics.
// It uses short timeouts so it never blocks health checks or session creation.
func CollectHostVitals(recordingsDir string) HostVitals {
	vitals := HostVitals{}
	var fs syscall.Statfs_t
	target := existingStatPath(recordingsDir)
	if err := syscall.Statfs(target, &fs); err == nil {
		bsize := int64(fs.Bsize)
		if bsize > 0 {
			vitals.DiskFreeBytes = int64(fs.Bavail) * bsize
			vitals.DiskTotalBytes = int64(fs.Blocks) * bsize
		}
	}
	if runtime.GOOS == "darwin" {
		vitals.MemoryPressure = collectDarwinMemoryPressure()
	} else {
		vitals.MemoryPressure = "normal"
	}
	return vitals
}

func collectDarwinMemoryPressure() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "memory_pressure", "-Q").Output()
	if err != nil {
		return ""
	}
	return parseMemoryPressureOutput(string(out))
}

func parseMemoryPressureOutput(raw string) string {
	lower := strings.ToLower(raw)
	if strings.Contains(lower, "critical") {
		return "critical"
	}
	if strings.Contains(lower, "warn") {
		return "warn"
	}
	for _, line := range strings.Split(lower, "\n") {
		if strings.Contains(line, "free percentage") {
			if idx := strings.Index(line, ":"); idx >= 0 {
				numStr := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(line[idx+1:]), "%"))
				if pct, err := strconv.Atoi(numStr); err == nil {
					if pct <= 10 {
						return "critical"
					}
					if pct <= 25 {
						return "warn"
					}
					return "normal"
				}
			}
		}
	}
	return "normal"
}
