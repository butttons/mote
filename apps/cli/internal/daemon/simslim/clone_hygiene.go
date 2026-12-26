// Adapted from simslim (https://github.com/interlap/simslim),
// Copyright (c) 2026 Interlap, MIT License.

package simslim

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// DefaultDeviceDataPath returns CoreSimulator's standard data directory for a
// simulator UDID under ~/Library/Developer/CoreSimulator/Devices/<UDID>/data.
func DefaultDeviceDataPath(udid string) string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, "Library", "Developer", "CoreSimulator", "Devices", udid, "data")
}

// SanitizeClonedDevice cleans copied transient caches/registries and rebases
// symlinks and plists that point back to sourceUDID on a freshly cloned,
// shutdown iOS simulator. Installed apps, app data, and settings are preserved.
func SanitizeClonedDevice(sourceUDID, cloneUDID, sourceDataDir, cloneDataDir string) error {
	sourceUDID = strings.TrimSpace(sourceUDID)
	cloneUDID = strings.TrimSpace(cloneUDID)
	if sourceUDID == "" || cloneUDID == "" || sourceUDID == cloneUDID {
		return fmt.Errorf("clone source and destination UDIDs must be distinct")
	}
	if sourceDataDir == "" {
		sourceDataDir = DefaultDeviceDataPath(sourceUDID)
	}
	if cloneDataDir == "" {
		cloneDataDir = DefaultDeviceDataPath(cloneUDID)
	}
	if sourceDataDir == "" || cloneDataDir == "" {
		return fmt.Errorf("could not resolve simulator data directories")
	}
	home, _ := os.UserHomeDir()
	logsRoot := filepath.Join(home, "Library", "Logs", "CoreSimulator")
	paths := cloneFilesystem{
		sourceUDID:            sourceUDID,
		cloneUDID:             cloneUDID,
		sourceDeviceDirectory: filepath.Dir(sourceDataDir),
		cloneDeviceDirectory:  filepath.Dir(cloneDataDir),
		sourceDataDirectory:   sourceDataDir,
		cloneDataDirectory:    cloneDataDir,
		sourceLogDirectory:    filepath.Join(logsRoot, sourceUDID),
		cloneLogDirectory:     filepath.Join(logsRoot, cloneUDID),
	}
	return sanitizeClonedDeviceAt(paths)
}

type cloneFilesystem struct {
	sourceUDID            string
	cloneUDID             string
	sourceDeviceDirectory string
	cloneDeviceDirectory  string
	sourceDataDirectory   string
	cloneDataDirectory    string
	sourceLogDirectory    string
	cloneLogDirectory     string
}

func sanitizeClonedDeviceAt(paths cloneFilesystem) error {
	if info, err := os.Lstat(paths.cloneDataDirectory); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("clone data directory invalid: %s", paths.cloneDataDirectory)
	}
	if err := resetClonedLaunchServicesAt(paths.cloneDataDirectory); err != nil {
		return err
	}
	if err := resetClonedFrontBoardAt(paths.cloneDataDirectory); err != nil {
		return err
	}
	if err := resetClonedGeneratedPathStateAt(paths.cloneDataDirectory); err != nil {
		return err
	}
	for _, directory := range []string{
		filepath.Join(paths.cloneDataDirectory, "Library", "Caches"),
		filepath.Join(paths.cloneDataDirectory, "tmp"),
	} {
		if err := clearDirectoryContents(paths.cloneDataDirectory, directory); err != nil {
			return fmt.Errorf("reset cloned transient state: %w", err)
		}
	}
	if err := rebaseClonePropertyLists(paths); err != nil {
		return err
	}
	return rebaseCloneSymlinks(paths)
}

func isClonedTransientDirectory(paths cloneFilesystem, path string, entry os.DirEntry) bool {
	return entry.IsDir() && path == filepath.Join(paths.cloneDataDirectory, "tmp")
}

func requireDescendant(root, target string) error {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(target))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("path %s escapes root %s", target, root)
	}
	return nil
}

func clearDirectoryContents(root, dir string) error {
	if err := requireDescendant(root, dir); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		target := filepath.Join(dir, entry.Name())
		if err := requireDescendant(dir, target); err != nil {
			return err
		}
		_ = os.RemoveAll(target)
	}
	return nil
}

func resetClonedLaunchServicesAt(dataDirectory string) error {
	lsdDirectory := filepath.Join(dataDirectory, "var", "db", "lsd")
	info, err := os.Lstat(lsdDirectory)
	if os.IsNotExist(err) || err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	entries, err := os.ReadDir(lsdDirectory)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "com.apple.LaunchServices-") || !strings.Contains(name, ".csstore") {
			continue
		}
		target := filepath.Join(lsdDirectory, name)
		if tInfo, err := os.Lstat(target); err == nil && tInfo.Mode().IsRegular() && tInfo.Mode()&os.ModeSymlink == 0 {
			_ = os.Remove(target)
		}
	}
	return nil
}

func resetClonedFrontBoardAt(dataDirectory string) error {
	frontBoardDirectory := filepath.Join(dataDirectory, "Library", "FrontBoard")
	info, err := os.Lstat(frontBoardDirectory)
	if os.IsNotExist(err) || err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	for _, name := range []string{"applicationState.db", "applicationState.db-shm", "applicationState.db-wal"} {
		target := filepath.Join(frontBoardDirectory, name)
		if tInfo, err := os.Lstat(target); err == nil && tInfo.Mode().IsRegular() && tInfo.Mode()&os.ModeSymlink == 0 {
			_ = os.Remove(target)
		}
	}
	return nil
}

func resetClonedGeneratedPathStateAt(dataDirectory string) error {
	directories := []string{
		filepath.Join(dataDirectory, "Library", "AppleMediaServices", "Engagement", "internal", "database"),
		filepath.Join(dataDirectory, "Library", "Spotlight"),
		filepath.Join(dataDirectory, "Library", "chronod", "replicator"),
		filepath.Join(dataDirectory, "Library", "com.apple.nsurlsessiond"),
		filepath.Join(dataDirectory, "private", "var", "MobileAsset", "AssetsV2", "locks"),
		filepath.Join(dataDirectory, "private", "var", "MobileAsset", "AssetsV2", "persisted"),
		filepath.Join(dataDirectory, "private", "var", "db", "assetsubscriptiond", "history"),
		filepath.Join(dataDirectory, "var", "db", "diagnostics", "Persist"),
		filepath.Join(dataDirectory, "var", "db", "diagnostics", "Special"),
	}
	if replicators, err := filepath.Glob(filepath.Join(dataDirectory, "Containers", "Shared", "AppGroup", "*", "replicatord")); err == nil {
		directories = append(directories, replicators...)
	}
	for _, directory := range directories {
		_ = clearDirectoryContents(dataDirectory, directory)
	}
	return nil
}

func rebaseClonePropertyLists(paths cloneFilesystem) error {
	if len(paths.sourceUDID) != len(paths.cloneUDID) {
		return nil
	}
	source := []byte(paths.sourceUDID)
	clone := []byte(paths.cloneUDID)
	return filepath.WalkDir(paths.cloneDeviceDirectory, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if isClonedTransientDirectory(paths, path, entry) {
			return filepath.SkipDir
		}
		if !entry.Type().IsRegular() || !strings.EqualFold(filepath.Ext(path), ".plist") {
			return nil
		}
		contents, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(contents, source) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		contents = bytes.ReplaceAll(contents, source, clone)
		return replaceRegularFile(path, contents, info.Mode())
	})
}

func replaceRegularFile(path string, contents []byte, mode os.FileMode) error {
	temporary, err := os.CreateTemp(filepath.Dir(path), ".mote-rebase-")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer func() { _ = os.Remove(temporaryPath) }()
	if err := temporary.Chmod(mode.Perm()); err != nil {
		_ = temporary.Close()
		return err
	}
	if _, err := temporary.Write(contents); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryPath, path)
}

func rebaseCloneSymlinks(paths cloneFilesystem) error {
	return filepath.WalkDir(paths.cloneDeviceDirectory, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if isClonedTransientDirectory(paths, path, entry) {
			return filepath.SkipDir
		}
		if entry.Type()&os.ModeSymlink == 0 {
			return nil
		}
		target, err := os.Readlink(path)
		if err != nil {
			return nil
		}
		resolvedTarget := target
		if !filepath.IsAbs(resolvedTarget) {
			resolvedTarget = filepath.Join(filepath.Dir(path), resolvedTarget)
		}
		resolvedTarget = filepath.Clean(resolvedTarget)

		mappedTarget, mapped := rebasePath(resolvedTarget, paths.sourceDeviceDirectory, paths.cloneDeviceDirectory)
		if !mapped {
			mappedTarget, mapped = rebasePath(resolvedTarget, paths.sourceLogDirectory, paths.cloneLogDirectory)
		}
		if !mapped {
			return nil
		}
		newTarget := mappedTarget
		if !filepath.IsAbs(target) {
			if rel, err := filepath.Rel(filepath.Dir(path), mappedTarget); err == nil {
				newTarget = rel
			}
		}
		return replaceSymlink(path, newTarget)
	})
}

func rebasePath(path, sourceRoot, cloneRoot string) (string, bool) {
	relative, err := filepath.Rel(filepath.Clean(sourceRoot), filepath.Clean(path))
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", false
	}
	if relative == "." {
		return filepath.Clean(cloneRoot), true
	}
	return filepath.Join(cloneRoot, relative), true
}

func replaceSymlink(path, target string) error {
	temporary, err := os.CreateTemp(filepath.Dir(path), ".mote-relink-")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	_ = temporary.Close()
	_ = os.Remove(temporaryPath)
	if err := os.Symlink(target, temporaryPath); err != nil {
		return err
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		_ = os.Remove(temporaryPath)
		return err
	}
	return nil
}
