package daemon

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
)

var stateNameRegex = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// AppStateSnapshot describes a saved app data archive on disk.
type AppStateSnapshot struct {
	Name      string `json:"name"`
	SizeBytes int64  `json:"sizeBytes"`
	UpdatedAt string `json:"updatedAt"`
}

// AppStateParams is the driver-level request for saving or restoring app data.
type AppStateParams struct {
	Platform string
	DeviceID string
	UDID     string
	Serial   string
	App      string
	FilePath string
	Launch   bool
}

func IsSafeStateName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	return stateNameRegex.MatchString(name)
}

func StateSnapshotPath(stateDir, name string) string {
	return filepath.Join(stateDir, name+".tar.gz")
}

func stateDirForConfig(config *Config) string {
	if config != nil && strings.TrimSpace(config.StateDir) != "" {
		return config.StateDir
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".mote", "states")
	}
	return filepath.Join(".mote", "states")
}

func ListAppStateSnapshots(stateDir string) []AppStateSnapshot {
	snapshots := []AppStateSnapshot{}
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		return snapshots
	}
	for _, entry := range entries {
		filename := entry.Name()
		if !strings.HasSuffix(filename, ".tar.gz") {
			continue
		}
		name := strings.TrimSuffix(filename, ".tar.gz")
		if !IsSafeStateName(name) {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			continue
		}
		fullPath := filepath.Join(stateDir, filename)
		if info.IsDir() {
			childEntries, readErr := os.ReadDir(fullPath)
			if readErr != nil || len(childEntries) == 0 {
				continue
			}
		}
		snapshots = append(snapshots, AppStateSnapshot{
			Name:      name,
			SizeBytes: stateSnapshotSize(info, fullPath),
			UpdatedAt: info.ModTime().UTC().Format(time.RFC3339),
		})
	}
	sort.Slice(snapshots, func(i, j int) bool {
		return snapshots[i].Name < snapshots[j].Name
	})
	return snapshots
}

func deleteAppStateFile(stateDir, name string) (bool, error) {
	path := StateSnapshotPath(stateDir, name)
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if err := os.RemoveAll(path); err != nil {
		return false, err
	}
	return true, nil
}

func (s *SessionManager) ListAppStates() []AppStateSnapshot {
	return ListAppStateSnapshots(stateDirForConfig(s.config))
}

func (s *SessionManager) DeleteAppState(name string) *ApiError {
	name = strings.TrimSpace(name)
	if !IsSafeStateName(name) {
		return NewApiError(400, "INVALID_STATE_NAME", `"name" must use letters, numbers, ".", "_" or "-" and cannot contain path separators.`, nil)
	}
	stateDir := stateDirForConfig(s.config)
	deleted, err := deleteAppStateFile(stateDir, name)
	if err != nil {
		return NewApiError(500, "STATE_DELETE_FAILED", fmt.Sprintf("Failed to delete app state %q: %v", name, err), nil)
	}
	if !deleted {
		return NewApiError(404, "STATE_NOT_FOUND", fmt.Sprintf("App state %q not found.", name), nil)
	}
	return nil
}

func (s *SessionManager) SaveAppState(id, name, app string, launch bool, actor ...string) (map[string]any, *ApiError) {
	actorName := "agent"
	if len(actor) > 0 && actor[0] != "" {
		actorName = actor[0]
	}
	name = strings.TrimSpace(name)
	app = strings.TrimSpace(app)
	if !IsSafeStateName(name) {
		return nil, NewApiError(400, "INVALID_STATE_NAME", `"name" must use letters, numbers, ".", "_" or "-" and cannot contain path separators.`, nil)
	}
	if app == "" {
		return nil, NewApiError(400, "INVALID_REQUEST", `"app" must be a non-empty string.`, nil)
	}
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	if record.state.status != "running" && record.state.status != "idle" {
		status := record.state.status
		s.mu.Unlock()
		return nil, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", id, status), nil)
	}
	state := record.state
	s.mu.Unlock()

	stateDir := stateDirForConfig(s.config)
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, NewApiError(500, "STATE_SAVE_FAILED", "Failed to create app state directory: "+err.Error(), nil)
	}
	tmpPath := filepath.Join(stateDir, fmt.Sprintf(".%s-%d-%s.tmp", name, os.Getpid(), randomHex(4)))
	finalPath := StateSnapshotPath(stateDir, name)
	startedAt := nowMillis()
	driverErr := s.driver.SaveAppState(AppStateParams{
		Platform: state.platform,
		DeviceID: state.deviceID,
		UDID:     state.udid,
		Serial:   state.serial,
		App:      app,
		FilePath: tmpPath,
		Launch:   launch,
	})
	durationMs := nowMillis() - startedAt
	status := "ok"
	errText := ""
	if driverErr != nil {
		status = "failed"
		errText = driverErr.Message
		_ = os.RemoveAll(tmpPath)
		_, _ = s.RecordActivity(id, RecordActivityDraft{
			Kind:       "device",
			Command:    "state.save",
			Args:       name,
			Detail:     "state save " + name + " (" + app + ")",
			Status:     status,
			DurationMs: int64Pointer(durationMs),
			Error:      errText,
			Actor:      actorName,
		})
		return nil, NewApiError(502, "STATE_SAVE_FAILED", driverErr.Message, map[string]any{"name": name, "app": app, "stderr": driverErr.Stderr})
	}
	info, statErr := os.Stat(tmpPath)
	if statErr != nil || stateSnapshotSize(info, tmpPath) == 0 {
		_ = os.RemoveAll(tmpPath)
		message := "App state archive was not created."
		if statErr == nil {
			message = "App state archive is empty."
		}
		_, _ = s.RecordActivity(id, RecordActivityDraft{
			Kind:       "device",
			Command:    "state.save",
			Args:       name,
			Detail:     "state save " + name + " (" + app + ")",
			Status:     "failed",
			DurationMs: int64Pointer(durationMs),
			Error:      message,
			Actor:      actorName,
		})
		return nil, NewApiError(502, "STATE_SAVE_FAILED", message, map[string]any{"name": name, "app": app})
	}
	if _, err := os.Lstat(finalPath); err == nil {
		_ = os.RemoveAll(finalPath)
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.RemoveAll(tmpPath)
		return nil, NewApiError(500, "STATE_SAVE_FAILED", "Failed to store app state archive: "+err.Error(), nil)
	}
	updatedAt := info.ModTime().UTC().Format(time.RFC3339)
	_, _ = s.RecordActivity(id, RecordActivityDraft{
		Kind:       "device",
		Command:    "state.save",
		Args:       name,
		Detail:     "state save " + name + " (" + app + ")",
		Status:     "ok",
		DurationMs: int64Pointer(durationMs),
		Actor:      actorName,
	})
	return map[string]any{
		"ok":        true,
		"sessionId": id,
		"name":      name,
		"app":       app,
		"platform":  state.platform,
		"sizeBytes": stateSnapshotSize(info, finalPath),
		"updatedAt": updatedAt,
		"launched":  launch,
	}, nil
}

func (s *SessionManager) RestoreAppState(id, name, app string, launch bool, actor ...string) (map[string]any, *ApiError) {
	actorName := "agent"
	if len(actor) > 0 && actor[0] != "" {
		actorName = actor[0]
	}
	name = strings.TrimSpace(name)
	app = strings.TrimSpace(app)
	if !IsSafeStateName(name) {
		return nil, NewApiError(400, "INVALID_STATE_NAME", `"name" must use letters, numbers, ".", "_" or "-" and cannot contain path separators.`, nil)
	}
	if app == "" {
		return nil, NewApiError(400, "INVALID_REQUEST", `"app" must be a non-empty string.`, nil)
	}
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	if record.state.status != "running" && record.state.status != "idle" {
		status := record.state.status
		s.mu.Unlock()
		return nil, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", id, status), nil)
	}
	state := record.state
	s.mu.Unlock()

	snapshotPath := StateSnapshotPath(stateDirForConfig(s.config), name)
	info, statErr := os.Stat(snapshotPath)
	if statErr != nil {
		return nil, NewApiError(404, "STATE_NOT_FOUND", fmt.Sprintf("App state %q not found.", name), nil)
	}
	startedAt := nowMillis()
	driverErr := s.driver.RestoreAppState(AppStateParams{
		Platform: state.platform,
		DeviceID: state.deviceID,
		UDID:     state.udid,
		Serial:   state.serial,
		App:      app,
		FilePath: snapshotPath,
		Launch:   launch,
	})
	durationMs := nowMillis() - startedAt
	if driverErr != nil {
		_, _ = s.RecordActivity(id, RecordActivityDraft{
			Kind:       "device",
			Command:    "state.restore",
			Args:       name,
			Detail:     "state restore " + name + " (" + app + ")",
			Status:     "failed",
			DurationMs: int64Pointer(durationMs),
			Error:      driverErr.Message,
			Actor:      actorName,
		})
		return nil, NewApiError(502, "STATE_RESTORE_FAILED", driverErr.Message, map[string]any{"name": name, "app": app, "stderr": driverErr.Stderr})
	}
	_, _ = s.RecordActivity(id, RecordActivityDraft{
		Kind:       "device",
		Command:    "state.restore",
		Args:       name,
		Detail:     "state restore " + name + " (" + app + ")",
		Status:     "ok",
		DurationMs: int64Pointer(durationMs),
		Actor:      actorName,
	})
	return map[string]any{
		"ok":        true,
		"sessionId": id,
		"name":      name,
		"app":       app,
		"platform":  state.platform,
		"sizeBytes": stateSnapshotSize(info, snapshotPath),
		"launched":  launch,
	}, nil
}

func (d *DeviceDriver) SaveAppState(params AppStateParams) *DeviceError {
	app := strings.TrimSpace(params.App)
	if app == "" {
		return deviceErrorCode("App identifier is required.", "INVALID_REQUEST", "")
	}
	if strings.TrimSpace(params.FilePath) == "" {
		return deviceErrorCode("State archive path is required.", "STATE_SAVE_FAILED", "")
	}
	if params.Platform == "ios" {
		udid := params.UDID
		if udid == "" {
			udid = params.DeviceID
		}
		_, _ = d.run("xcrun", []string{"simctl", "terminate", udid, app}, 10000, true)
		out, err := d.run("xcrun", []string{"simctl", "get_app_container", udid, app, "data"}, 10000, false)
		if err != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to save app state for %q on iOS simulator: %s", app, err.Message), "STATE_SAVE_FAILED", err.Stderr)
		}
		container := lastNonEmptyLine(out.StdoutText)
		if container == "" {
			return deviceErrorCode(fmt.Sprintf("Failed to save app state for %q on iOS simulator: app data container was empty.", app), "STATE_SAVE_FAILED", "")
		}
		saved := false
		if d.cloneDirectoryWithCP(container, params.FilePath) {
			saved = true
		}
		if !saved {
			_ = os.RemoveAll(params.FilePath)
			if err := archiveDirectoryToTarGz(container, params.FilePath); err != nil {
				return deviceErrorCode(fmt.Sprintf("Failed to archive app data for %q on iOS simulator: %v", app, err), "STATE_SAVE_FAILED", "")
			}
		}
		if params.Launch {
			if launchErr := d.launchStateApp(params.Platform, udid, "", app); launchErr != nil {
				return launchErr
			}
		}
		return nil
	}
	if params.Platform == "android" {
		adbBin, err := d.findAndroidBinary("adb")
		if err != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to save app state for %q on Android emulator: %s", app, err.Message), "STATE_SAVE_FAILED", "")
		}
		serial := params.Serial
		if serial == "" {
			serial = params.DeviceID
		}
		if _, runErr := d.run(adbBin, []string{"-s", serial, "shell", "am", "force-stop", app}, 30000, false); runErr != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to force-stop %q on Android emulator: %s", app, runErr.Message), "STATE_SAVE_FAILED", runErr.Stderr)
		}
		out, runErr := d.run(adbBin, []string{
			"-s", serial, "exec-out", "run-as", app, "tar", "-cz", "-C", "/data/data/" + app, ".",
		}, 300000, false)
		if runErr != nil {
			detail := runErr.Message
			if strings.TrimSpace(runErr.Stderr) != "" {
				detail += ": " + strings.TrimSpace(runErr.Stderr)
			}
			return deviceErrorCode(fmt.Sprintf("Failed to save app state for %q on Android emulator: %s. Android app state snapshots require a debuggable build (run-as).", app, detail), "STATE_SAVE_FAILED", runErr.Stderr)
		}
		if len(out.Stdout) == 0 {
			detail := strings.TrimSpace(out.StderrText)
			if detail == "" {
				detail = strings.TrimSpace(out.StdoutText)
			}
			if detail == "" {
				detail = "run-as returned no data"
			}
			return deviceErrorCode(fmt.Sprintf("Failed to save app state for %q on Android emulator: %s. Android app state snapshots require a debuggable build (run-as).", app, detail), "STATE_SAVE_FAILED", out.StderrText)
		}
		if err := os.WriteFile(params.FilePath, out.Stdout, 0o600); err != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to save app state archive: %v", err), "STATE_SAVE_FAILED", "")
		}
		if params.Launch {
			if launchErr := d.launchStateApp(params.Platform, "", serial, app); launchErr != nil {
				return launchErr
			}
		}
		return nil
	}
	return deviceErrorCode(fmt.Sprintf("App state snapshots are not supported on platform %q.", params.Platform), "STATE_SAVE_FAILED", "")
}

func (d *DeviceDriver) RestoreAppState(params AppStateParams) *DeviceError {
	app := strings.TrimSpace(params.App)
	if app == "" {
		return deviceErrorCode("App identifier is required.", "INVALID_REQUEST", "")
	}
	if params.Platform == "ios" {
		udid := params.UDID
		if udid == "" {
			udid = params.DeviceID
		}
		_, _ = d.run("xcrun", []string{"simctl", "terminate", udid, app}, 10000, true)
		out, err := d.run("xcrun", []string{"simctl", "get_app_container", udid, app, "data"}, 10000, false)
		if err != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to restore app state for %q on iOS simulator: %s", app, err.Message), "STATE_RESTORE_FAILED", err.Stderr)
		}
		container := lastNonEmptyLine(out.StdoutText)
		if container == "" {
			return deviceErrorCode(fmt.Sprintf("Failed to restore app state for %q on iOS simulator: app data container was empty.", app), "STATE_RESTORE_FAILED", "")
		}
		snapshotInfo, snapshotErr := os.Stat(params.FilePath)
		if snapshotErr != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to read app state snapshot for %q: %v", app, snapshotErr), "STATE_RESTORE_FAILED", "")
		}
		if err := clearDirectoryContents(container); err != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to prepare app data container for %q: %v", app, err), "STATE_RESTORE_FAILED", "")
		}
		restored := false
		if snapshotInfo.IsDir() {
			if d.cloneDirectoryContentsWithCP(params.FilePath, container) {
				restored = true
			}
			if !restored {
				tmpArchive := filepath.Join(os.TempDir(), "mote-state-"+randomHex(6)+".tar.gz")
				archiveErr := archiveDirectoryToTarGz(params.FilePath, tmpArchive)
				if archiveErr == nil {
					_ = clearDirectoryContents(container)
					archiveErr = extractTarGzToDir(tmpArchive, container)
				}
				_ = os.RemoveAll(tmpArchive)
				if archiveErr != nil {
					return deviceErrorCode(fmt.Sprintf("Failed to restore app state for %q on iOS simulator: %v", app, archiveErr), "STATE_RESTORE_FAILED", "")
				}
				restored = true
			}
		}
		if !restored {
			if err := extractTarGzToDir(params.FilePath, container); err != nil {
				return deviceErrorCode(fmt.Sprintf("Failed to extract app state for %q on iOS simulator: %v", app, err), "STATE_RESTORE_FAILED", "")
			}
		}
		if params.Launch {
			if launchErr := d.launchStateApp(params.Platform, udid, "", app); launchErr != nil {
				return launchErr
			}
		}
		return nil
	}
	if params.Platform == "android" {
		adbBin, err := d.findAndroidBinary("adb")
		if err != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to restore app state for %q on Android emulator: %s", app, err.Message), "STATE_RESTORE_FAILED", "")
		}
		serial := params.Serial
		if serial == "" {
			serial = params.DeviceID
		}
		if _, runErr := d.run(adbBin, []string{"-s", serial, "shell", "am", "force-stop", app}, 30000, false); runErr != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to force-stop %q on Android emulator: %s", app, runErr.Message), "STATE_RESTORE_FAILED", runErr.Stderr)
		}
		archive, readErr := os.ReadFile(params.FilePath)
		if readErr != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to read app state archive: %v", readErr), "STATE_RESTORE_FAILED", "")
		}
		if inputRunner, ok := d.runner.(interface {
			RunWithInput(string, []string, []byte, CommandOptions) (CommandOutput, error)
		}); ok {
			_, runErr := inputRunner.RunWithInput(adbBin, []string{
				"-s", serial, "shell", "run-as", app, "tar", "-xzf", "-", "-C", "/data/data/" + app,
			}, archive, CommandOptions{TimeoutMs: 300000})
			if runErr != nil {
				stderr := ""
				if cmdErr, ok := runErr.(*CommandError); ok {
					stderr = cmdErr.Stderr
				}
				return deviceErrorCode(fmt.Sprintf("Failed to restore app state for %q on Android emulator: %s. Android app state snapshots require a debuggable build (run-as).", app, runErr.Error()), "STATE_RESTORE_FAILED", stderr)
			}
		} else {
			remotePath := "/data/local/tmp/mote-state-" + randomHex(6) + ".tar.gz"
			if _, pushErr := d.run(adbBin, []string{"-s", serial, "push", params.FilePath, remotePath}, 120000, false); pushErr != nil {
				return deviceErrorCode(fmt.Sprintf("Failed to push app state archive for %q: %s", app, pushErr.Message), "STATE_RESTORE_FAILED", pushErr.Stderr)
			}
			_, runErr := d.run(adbBin, []string{
				"-s", serial, "shell", "run-as", app, "tar", "-xzf", remotePath, "-C", "/data/data/" + app,
			}, 300000, false)
			_, _ = d.run(adbBin, []string{"-s", serial, "shell", "rm", "-f", remotePath}, 10000, true)
			if runErr != nil {
				detail := runErr.Message
				if strings.TrimSpace(runErr.Stderr) != "" {
					detail += ": " + strings.TrimSpace(runErr.Stderr)
				}
				return deviceErrorCode(fmt.Sprintf("Failed to restore app state for %q on Android emulator: %s. Android app state snapshots require a debuggable build (run-as).", app, detail), "STATE_RESTORE_FAILED", runErr.Stderr)
			}
		}
		if params.Launch {
			if launchErr := d.launchStateApp(params.Platform, "", serial, app); launchErr != nil {
				return launchErr
			}
		}
		return nil
	}
	return deviceErrorCode(fmt.Sprintf("App state snapshots are not supported on platform %q.", params.Platform), "STATE_RESTORE_FAILED", "")
}

func (d *DeviceDriver) launchStateApp(platform, udid, serial, app string) *DeviceError {
	if platform == "ios" {
		if _, err := d.run("xcrun", []string{"simctl", "launch", udid, app}, 30000, false); err != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to relaunch %q on iOS simulator: %s", app, err.Message), "STATE_LAUNCH_FAILED", err.Stderr)
		}
		return nil
	}
	adbBin, findErr := d.findAndroidBinary("adb")
	if findErr != nil {
		return deviceErrorCode(fmt.Sprintf("Failed to relaunch %q on Android emulator: %s", app, findErr.Message), "STATE_LAUNCH_FAILED", "")
	}
	if _, err := d.run(adbBin, []string{
		"-s", serial, "shell", "monkey", "-p", app, "-c", "android.intent.category.LAUNCHER", "1",
	}, 30000, false); err != nil {
		return deviceErrorCode(fmt.Sprintf("Failed to relaunch %q on Android emulator: %s", app, err.Message), "STATE_LAUNCH_FAILED", err.Stderr)
	}
	return nil
}

func lastNonEmptyLine(text string) string {
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(strings.TrimSuffix(lines[i], "\r"))
		if line != "" {
			return line
		}
	}
	return ""
}

func stateSnapshotSize(info os.FileInfo, path string) int64 {
	if info == nil {
		return 0
	}
	if !info.IsDir() {
		return info.Size()
	}
	var total int64
	_ = filepath.Walk(path, func(_ string, current os.FileInfo, err error) error {
		if err == nil && current != nil && current.Mode().IsRegular() {
			total += current.Size()
		}
		return nil
	})
	if total > 0 {
		return total
	}
	if info.Size() > 0 {
		return info.Size()
	}
	return 1
}

func directoryTopLevelNames(dir string) ([]string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names, true
}

func sameDirectoryTopLevelEntries(srcDir, destDir string) bool {
	srcNames, ok := directoryTopLevelNames(srcDir)
	if !ok {
		return false
	}
	destNames, ok := directoryTopLevelNames(destDir)
	if !ok {
		return false
	}
	if len(srcNames) != len(destNames) {
		return false
	}
	for i := range srcNames {
		if srcNames[i] != destNames[i] {
			return false
		}
	}
	return true
}

func (d *DeviceDriver) cloneDirectoryWithCP(srcDir, destPath string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	_ = os.RemoveAll(destPath)
	if _, err := d.run("cp", []string{"-c", "-R", srcDir, destPath}, 120000, false); err != nil {
		_ = os.RemoveAll(destPath)
		return false
	}
	info, err := os.Stat(destPath)
	if err != nil || !info.IsDir() {
		_ = os.RemoveAll(destPath)
		return false
	}
	return true
}

func (d *DeviceDriver) cloneDirectoryContentsWithCP(srcDir, destDir string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return false
	}
	srcArg := strings.TrimRight(srcDir, string(os.PathSeparator)) + "/."
	destArg := strings.TrimRight(destDir, string(os.PathSeparator)) + "/"
	if _, err := d.run("cp", []string{"-c", "-R", srcArg, destArg}, 120000, false); err != nil {
		return false
	}
	return sameDirectoryTopLevelEntries(srcDir, destDir)
}

func archiveDirectoryToTarGz(srcDir, destPath string) error {
	info, err := os.Stat(srcDir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", srcDir)
	}
	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(out)
	tw := tar.NewWriter(gz)
	closeAll := func() {
		_ = tw.Close()
		_ = gz.Close()
		_ = out.Close()
	}
	walkErr := filepath.Walk(srcDir, func(current string, currentInfo os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcDir, current)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		link := ""
		if currentInfo.Mode()&os.ModeSymlink != 0 {
			link, err = os.Readlink(current)
			if err != nil {
				return err
			}
		}
		header, err := tar.FileInfoHeader(currentInfo, link)
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(rel)
		if currentInfo.IsDir() {
			header.Name += "/"
		}
		if err := tw.WriteHeader(header); err != nil {
			return err
		}
		if currentInfo.Mode().IsRegular() {
			file, err := os.Open(current)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(tw, file)
			closeErr := file.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		}
		return nil
	})
	if walkErr != nil {
		closeAll()
		_ = os.Remove(destPath)
		return walkErr
	}
	if err := tw.Close(); err != nil {
		_ = gz.Close()
		_ = out.Close()
		_ = os.Remove(destPath)
		return err
	}
	if err := gz.Close(); err != nil {
		_ = out.Close()
		_ = os.Remove(destPath)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(destPath)
		return err
	}
	return nil
}

func extractTarGzToDir(archivePath, destDir string) error {
	file, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer gz.Close()
	tw := tar.NewReader(gz)
	root, err := filepath.Abs(destDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	for {
		header, err := tw.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(filepath.FromSlash(header.Name))
		if name == "." || name == "" {
			continue
		}
		if filepath.IsAbs(name) || strings.HasPrefix(name, ".."+string(os.PathSeparator)) || name == ".." {
			return fmt.Errorf("archive path escapes destination: %q", header.Name)
		}
		target := filepath.Join(root, name)
		rel, err := filepath.Rel(root, target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return fmt.Errorf("archive path escapes destination: %q", header.Name)
		}
		mode := os.FileMode(header.Mode) & 0o777
		switch header.Typeflag {
		case tar.TypeDir:
			if mode == 0 {
				mode = 0o755
			}
			if err := os.MkdirAll(target, mode); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if mode == 0 {
				mode = 0o644
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(out, tw)
			closeErr := out.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
			_ = os.Chmod(target, mode)
		case tar.TypeSymlink:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			_ = os.Remove(target)
			if err := os.Symlink(header.Linkname, target); err != nil {
				return err
			}
		}
	}
	return nil
}

func clearDirectoryContents(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}
