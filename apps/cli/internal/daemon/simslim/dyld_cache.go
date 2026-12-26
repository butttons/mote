// Adapted from simslim (https://github.com/interlap/simslim),
// Copyright (c) 2026 Interlap, MIT License.

package simslim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// hostDyldCacheDirs are where CoreSimulator builds the caches of runtimes
// that do not ship one, in a folder per macOS build. A var so tests can move them.
var hostDyldCacheDirs = func() []string {
	dirs := []string{"/Library/Developer/CoreSimulator/Caches/dyld"}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, "Library/Developer/CoreSimulator/Caches/dyld"))
	}
	return dirs
}()

const dyldCachePrefix = "dyld_sim_shared_cache_"

// RuntimeDyldStatus reports the dyld shared cache status for one runtime.
type RuntimeDyldStatus struct {
	RuntimeID     string `json:"runtimeId"`
	Name          string `json:"name"`
	Missing       bool   `json:"missing"`
	UpdateCommand string `json:"updateCommand,omitempty"`
}

// MissingDyldCache reports whether the runtime has no dyld shared cache on
// this Mac, neither inside the runtime nor built by CoreSimulator.
func MissingDyldCache(ctx context.Context, runtimeID string) (bool, error) {
	out, err := exec.CommandContext(ctx, "xcrun", "simctl", "list", "runtimes", "-j").Output()
	if err != nil {
		return false, listError(err)
	}
	images, err := parseRuntimeImages(out, runtimeID)
	if err != nil {
		return false, err
	}
	host, err := exec.CommandContext(ctx, "sw_vers", "-buildVersion").Output()
	if err != nil {
		return false, fmt.Errorf("read the macOS build: %w", err)
	}
	return dyldCacheMissing(images, runtimeID, strings.TrimSpace(string(host)))
}

// CheckAllRuntimesDyldCache checks every available iOS simulator runtime on this
// Mac in a single `simctl list runtimes -j` + `sw_vers -buildVersion` pass.
func CheckAllRuntimesDyldCache(ctx context.Context) ([]RuntimeDyldStatus, error) {
	out, err := exec.CommandContext(ctx, "xcrun", "simctl", "list", "runtimes", "-j").Output()
	if err != nil {
		return nil, listError(err)
	}
	host, err := exec.CommandContext(ctx, "sw_vers", "-buildVersion").Output()
	if err != nil {
		return nil, fmt.Errorf("read the macOS build: %w", err)
	}
	return checkRuntimesDyldCacheFromJSON(out, strings.TrimSpace(string(host)))
}

func checkRuntimesDyldCacheFromJSON(out []byte, hostBuild string) ([]RuntimeDyldStatus, error) {
	var parsed struct {
		Runtimes []struct {
			Identifier   string `json:"identifier"`
			Name         string `json:"name"`
			RuntimeRoot  string `json:"runtimeRoot"`
			BuildVersion string `json:"buildversion"`
			IsAvailable  bool   `json:"isAvailable"`
		} `json:"runtimes"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return nil, fmt.Errorf("parse simctl list runtimes: %w", err)
	}
	byID := map[string][]runtimeImage{}
	names := map[string]string{}
	for _, r := range parsed.Runtimes {
		if !r.IsAvailable || r.Identifier == "" || r.RuntimeRoot == "" || r.BuildVersion == "" {
			continue
		}
		if !strings.Contains(r.Identifier, ".iOS-") {
			continue
		}
		byID[r.Identifier] = append(byID[r.Identifier], runtimeImage{root: r.RuntimeRoot, build: r.BuildVersion})
		if r.Name != "" {
			names[r.Identifier] = r.Name
		}
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	statuses := make([]RuntimeDyldStatus, 0, len(ids))
	for _, id := range ids {
		missing, _ := dyldCacheMissing(byID[id], id, hostBuild)
		name := names[id]
		if name == "" {
			name = RuntimeDisplayName(id)
		}
		st := RuntimeDyldStatus{
			RuntimeID: id,
			Name:      name,
			Missing:   missing,
		}
		if missing {
			st.UpdateCommand = DyldCacheUpdateCommand(id)
		}
		statuses = append(statuses, st)
	}
	return statuses, nil
}

type runtimeImage struct {
	root, build string
}

func dyldCacheMissing(images []runtimeImage, runtimeID, hostBuild string) (bool, error) {
	if hostBuild == "" {
		return false, errors.New("no macOS build")
	}
	hostFolder := false
	for _, base := range hostDyldCacheDirs {
		if info, err := os.Stat(filepath.Join(base, hostBuild)); err == nil && info.IsDir() {
			hostFolder = true
		}
	}
	for _, img := range images {
		if _, err := os.Stat(img.root); err != nil {
			return false, fmt.Errorf("read the runtime: %w", err)
		}
		dirs := []string{filepath.Join(img.root, "System/Library/Caches/com.apple.dyld")}
		for _, base := range hostDyldCacheDirs {
			dirs = append(dirs, filepath.Join(base, hostBuild, runtimeID+"."+img.build))
		}
		for _, dir := range dirs {
			found, err := hasDyldCache(dir)
			if err != nil {
				return false, err
			}
			if found {
				return false, nil
			}
		}
	}
	if !hostFolder {
		return false, fmt.Errorf("no dyld cache folder for macOS build %s", hostBuild)
	}
	return true, nil
}

func hasDyldCache(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read %s: %w", dir, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), dyldCachePrefix) {
			return true, nil
		}
	}
	return false, nil
}

// DyldCacheUpdateCommand is the runnable command that builds a runtime's
// missing dyld shared cache.
func DyldCacheUpdateCommand(runtimeID string) string {
	return "xcrun simctl runtime dyld_shared_cache update " + runtimeID
}

// RuntimeDisplayName names a runtime id for people, such as "iOS 27.2" for
// com.apple.CoreSimulator.SimRuntime.iOS-27-2, or returns the id as it is.
func RuntimeDisplayName(runtimeID string) string {
	platform, version := parseRuntime(runtimeID)
	if platform == "" {
		return runtimeID
	}
	return platform + " " + version
}

func parseRuntimeImages(out []byte, runtimeID string) ([]runtimeImage, error) {
	var parsed struct {
		Runtimes []struct {
			Identifier   string `json:"identifier"`
			RuntimeRoot  string `json:"runtimeRoot"`
			BuildVersion string `json:"buildversion"`
			IsAvailable  bool   `json:"isAvailable"`
		} `json:"runtimes"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return nil, fmt.Errorf("parse simctl list runtimes: %w", err)
	}
	var available, other []runtimeImage
	for _, r := range parsed.Runtimes {
		if r.Identifier != runtimeID || r.RuntimeRoot == "" || r.BuildVersion == "" {
			continue
		}
		img := runtimeImage{root: r.RuntimeRoot, build: r.BuildVersion}
		if r.IsAvailable {
			available = append(available, img)
		} else {
			other = append(other, img)
		}
	}
	if len(available) > 0 {
		return available, nil
	}
	if len(other) > 0 {
		return other, nil
	}
	return nil, fmt.Errorf("runtime %s has no runtimeRoot or build", runtimeID)
}
