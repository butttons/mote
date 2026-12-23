package daemon

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	maxContainerFileBytes = 5 * 1024 * 1024
)

var appIDRegex = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,254}$`)

// ContainerEntry describes a single file or directory inside an app container.
type ContainerEntry struct {
	Name    string `json:"name"`
	IsDir   bool   `json:"isDir"`
	Size    int64  `json:"size"`
	ModTime string `json:"modTime"`
}

// AppContainerParams is the driver-level request for app container operations.
type AppContainerParams struct {
	Platform string
	DeviceID string
	UDID     string
	Serial   string
	App      string
	RelPath  string
}

func isValidAppID(app string) bool {
	return appIDRegex.MatchString(strings.TrimSpace(app))
}

// safeRelPath validates and normalizes a relative POSIX path inside an app container.
// Empty string or "." maps to "" (the container root).
func safeRelPath(rel string) (string, error) {
	if strings.ContainsRune(rel, 0) {
		return "", fmt.Errorf("path contains NUL byte")
	}
	if strings.Contains(rel, "\\") {
		return "", fmt.Errorf("path must not contain backslashes")
	}
	trimmed := strings.TrimSpace(rel)
	if trimmed == "" || trimmed == "." {
		return "", nil
	}
	if strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "~") {
		return "", fmt.Errorf("path must be relative")
	}
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == ".." {
			return "", fmt.Errorf("path must not contain '..'")
		}
	}
	cleaned := path.Clean(trimmed)
	if cleaned == "." {
		return "", nil
	}
	if strings.HasPrefix(cleaned, "/") || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("path escapes container root")
	}
	return cleaned, nil
}

func (d *DeviceDriver) resolveAppDataRoot(platform, udid, serial, app string) (string, *DeviceError) {
	app = strings.TrimSpace(app)
	if !isValidAppID(app) {
		return "", deviceErrorCode(fmt.Sprintf("Invalid app identifier %q.", app), "INVALID_REQUEST", "")
	}
	switch platform {
	case "ios":
		out, err := d.run("xcrun", []string{"simctl", "get_app_container", udid, app, "data"}, 10000, false)
		if err != nil {
			return "", deviceErrorCode(fmt.Sprintf("Failed to resolve data container for %q on iOS simulator: %s", app, err.Message), "APP_NOT_INSTALLED", err.Stderr)
		}
		container := lastNonEmptyLine(out.StdoutText)
		if container == "" {
			return "", deviceErrorCode(fmt.Sprintf("Data container for %q on iOS simulator was empty.", app), "APP_NOT_INSTALLED", "")
		}
		return container, nil
	case "android":
		adbBin, err := d.findAndroidBinary("adb")
		if err != nil {
			return "", deviceErrorCode(fmt.Sprintf("Android adb not found: %s", err.Message), "ANDROID_NOT_DEBUGGABLE", "")
		}
		if _, runErr := d.run(adbBin, []string{"-s", serial, "shell", "run-as", app, "true"}, 10000, false); runErr != nil {
			return "", deviceErrorCode(
				fmt.Sprintf("Cannot access data container for %q on Android emulator: %s. Requires a debuggable build (run-as).", app, runErr.Message),
				"ANDROID_NOT_DEBUGGABLE",
				runErr.Stderr,
			)
		}
		return "/data/data/" + app, nil
	default:
		return "", deviceErrorCode(fmt.Sprintf("App container access is not supported on platform %q.", platform), "CONTAINER_UNSUPPORTED", "")
	}
}

func resolveIOSSafeTarget(root, rel string, forWrite bool) (string, error) {
	cleanRel, err := safeRelPath(rel)
	if err != nil {
		return "", err
	}
	evalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("failed to resolve container root: %w", err)
	}
	target := filepath.Join(evalRoot, filepath.FromSlash(cleanRel))
	if forWrite {
		if info, lstatErr := os.Lstat(target); lstatErr == nil && info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("refusing to write through symlink")
		}
		parent := filepath.Dir(target)
		evalParent, evalErr := filepath.EvalSymlinks(parent)
		if evalErr == nil {
			if evalParent != evalRoot && !strings.HasPrefix(evalParent, evalRoot+string(os.PathSeparator)) {
				return "", fmt.Errorf("path escapes container root via symlink")
			}
			target = filepath.Join(evalParent, filepath.Base(target))
		}
		return target, nil
	}
	evalTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", err
	}
	if evalTarget != evalRoot && !strings.HasPrefix(evalTarget, evalRoot+string(os.PathSeparator)) {
		return "", fmt.Errorf("path escapes container root via symlink")
	}
	return evalTarget, nil
}

func (d *DeviceDriver) checkAndroidSafePath(adbBin, serial, app, root, cleanRel string) *DeviceError {
	if cleanRel == "" {
		return nil
	}
	fullPath := root + "/" + cleanRel
	out, err := d.run(adbBin, []string{"-s", serial, "shell", "run-as", app, "readlink", "-f", "--", fullPath}, 10000, true)
	if err != nil || strings.TrimSpace(out.StdoutText) == "" {
		return nil
	}
	resolved := lastNonEmptyLine(out.StdoutText)
	prefix1 := "/data/data/" + app
	prefix2 := "/data/user/0/" + app
	inRoot := resolved == prefix1 || strings.HasPrefix(resolved, prefix1+"/") ||
		resolved == prefix2 || strings.HasPrefix(resolved, prefix2+"/")
	if !inRoot {
		return deviceErrorCode("Path escapes container root via symlink.", "INVALID_PATH", resolved)
	}
	return nil
}

func parseAndroidLsOutput(output string) []ContainerEntry {
	entries := []ContainerEntry{}
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" || strings.HasPrefix(line, "total ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 7 {
			continue
		}
		perms := fields[0]
		isDir := strings.HasPrefix(perms, "d")
		size, _ := strconv.ParseInt(fields[4], 10, 64)
		modTime := fields[5]
		if ts, err := strconv.ParseInt(modTime, 10, 64); err == nil {
			modTime = time.Unix(ts, 0).UTC().Format(time.RFC3339)
		}
		name := fields[len(fields)-1]
		// Handle symlink notation: name -> target
		if len(fields) >= 9 && fields[len(fields)-2] == "->" {
			name = fields[len(fields)-3]
		}
		if name == "." || name == ".." || name == "" {
			continue
		}
		entries = append(entries, ContainerEntry{
			Name:    name,
			IsDir:   isDir,
			Size:    size,
			ModTime: modTime,
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name < entries[j].Name
	})
	return entries
}

func (d *DeviceDriver) ListAppContainer(params AppContainerParams) ([]ContainerEntry, *DeviceError) {
	cleanRel, err := safeRelPath(params.RelPath)
	if err != nil {
		return nil, deviceErrorCode(err.Error(), "INVALID_PATH", "")
	}
	udid, serial := params.UDID, params.Serial
	if udid == "" {
		udid = params.DeviceID
	}
	if serial == "" {
		serial = params.DeviceID
	}
	root, rootErr := d.resolveAppDataRoot(params.Platform, udid, serial, params.App)
	if rootErr != nil {
		return nil, rootErr
	}
	if params.Platform == "ios" {
		target, err := resolveIOSSafeTarget(root, cleanRel, false)
		if err != nil {
			return nil, deviceErrorCode(err.Error(), "INVALID_PATH", "")
		}
		dirEntries, readErr := os.ReadDir(target)
		if readErr != nil {
			return nil, deviceErrorCode(fmt.Sprintf("Failed to list container directory: %v", readErr), "CONTAINER_READ_FAILED", "")
		}
		out := make([]ContainerEntry, 0, len(dirEntries))
		for _, entry := range dirEntries {
			info, infoErr := entry.Info()
			if infoErr != nil {
				continue
			}
			out = append(out, ContainerEntry{
				Name:    entry.Name(),
				IsDir:   entry.IsDir(),
				Size:    info.Size(),
				ModTime: info.ModTime().UTC().Format(time.RFC3339),
			})
		}
		sort.Slice(out, func(i, j int) bool {
			return out[i].Name < out[j].Name
		})
		return out, nil
	}
	adbBin, findErr := d.findAndroidBinary("adb")
	if findErr != nil {
		return nil, deviceErrorCode(findErr.Message, "ANDROID_NOT_DEBUGGABLE", "")
	}
	if symErr := d.checkAndroidSafePath(adbBin, serial, params.App, root, cleanRel); symErr != nil {
		return nil, symErr
	}
	target := "."
	if cleanRel != "" {
		target = cleanRel
	}
	res, runErr := d.run(adbBin, []string{"-s", serial, "shell", "run-as", params.App, "ls", "-lA", "--time-style=+%s", "--", target}, 15000, false)
	if runErr != nil {
		return nil, deviceErrorCode(fmt.Sprintf("Failed to list container directory: %s", runErr.Message), "CONTAINER_READ_FAILED", runErr.Stderr)
	}
	return parseAndroidLsOutput(res.StdoutText), nil
}

func (d *DeviceDriver) ReadAppContainerFile(params AppContainerParams) ([]byte, bool, *DeviceError) {
	cleanRel, err := safeRelPath(params.RelPath)
	if err != nil || cleanRel == "" {
		msg := "A relative file path is required."
		if err != nil {
			msg = err.Error()
		}
		return nil, false, deviceErrorCode(msg, "INVALID_PATH", "")
	}
	udid, serial := params.UDID, params.Serial
	if udid == "" {
		udid = params.DeviceID
	}
	if serial == "" {
		serial = params.DeviceID
	}
	root, rootErr := d.resolveAppDataRoot(params.Platform, udid, serial, params.App)
	if rootErr != nil {
		return nil, false, rootErr
	}
	if params.Platform == "ios" {
		target, err := resolveIOSSafeTarget(root, cleanRel, false)
		if err != nil {
			return nil, false, deviceErrorCode(err.Error(), "INVALID_PATH", "")
		}
		info, statErr := os.Stat(target)
		if statErr != nil {
			return nil, false, deviceErrorCode(fmt.Sprintf("Failed to read file: %v", statErr), "CONTAINER_READ_FAILED", "")
		}
		if info.IsDir() {
			return nil, false, deviceErrorCode("Path is a directory, not a file.", "INVALID_PATH", "")
		}
		truncated := info.Size() > maxContainerFileBytes
		f, openErr := os.Open(target)
		if openErr != nil {
			return nil, false, deviceErrorCode(fmt.Sprintf("Failed to open file: %v", openErr), "CONTAINER_READ_FAILED", "")
		}
		defer f.Close()
		buf := make([]byte, maxContainerFileBytes)
		n, readErr := f.Read(buf)
		if readErr != nil && n == 0 {
			return nil, false, deviceErrorCode(fmt.Sprintf("Failed to read file: %v", readErr), "CONTAINER_READ_FAILED", "")
		}
		return buf[:n], truncated, nil
	}
	adbBin, findErr := d.findAndroidBinary("adb")
	if findErr != nil {
		return nil, false, deviceErrorCode(findErr.Message, "ANDROID_NOT_DEBUGGABLE", "")
	}
	if symErr := d.checkAndroidSafePath(adbBin, serial, params.App, root, cleanRel); symErr != nil {
		return nil, false, symErr
	}
	res, runErr := d.run(adbBin, []string{"-s", serial, "exec-out", "run-as", params.App, "head", "-c", strconv.Itoa(maxContainerFileBytes + 1), "--", cleanRel}, 30000, false)
	if runErr != nil {
		return nil, false, deviceErrorCode(fmt.Sprintf("Failed to read file: %s", runErr.Message), "CONTAINER_READ_FAILED", runErr.Stderr)
	}
	data := res.Stdout
	truncated := false
	if len(data) > maxContainerFileBytes {
		data = data[:maxContainerFileBytes]
		truncated = true
	}
	return data, truncated, nil
}

func (d *DeviceDriver) WriteAppContainerFile(params AppContainerParams, data []byte) *DeviceError {
	cleanRel, err := safeRelPath(params.RelPath)
	if err != nil || cleanRel == "" {
		msg := "A relative file path is required."
		if err != nil {
			msg = err.Error()
		}
		return deviceErrorCode(msg, "INVALID_PATH", "")
	}
	if len(data) > maxContainerFileBytes {
		return deviceErrorCode(fmt.Sprintf("File exceeds maximum allowed size of %d bytes.", maxContainerFileBytes), "PAYLOAD_TOO_LARGE", "")
	}
	udid, serial := params.UDID, params.Serial
	if udid == "" {
		udid = params.DeviceID
	}
	if serial == "" {
		serial = params.DeviceID
	}
	root, rootErr := d.resolveAppDataRoot(params.Platform, udid, serial, params.App)
	if rootErr != nil {
		return rootErr
	}
	if params.Platform == "ios" {
		target, err := resolveIOSSafeTarget(root, cleanRel, true)
		if err != nil {
			return deviceErrorCode(err.Error(), "INVALID_PATH", "")
		}
		if mkErr := os.MkdirAll(filepath.Dir(target), 0o755); mkErr != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to create parent directory: %v", mkErr), "CONTAINER_WRITE_FAILED", "")
		}
		tmp := target + ".mote-tmp-" + randomHex(4)
		if writeErr := os.WriteFile(tmp, data, 0o644); writeErr != nil {
			_ = os.Remove(tmp)
			return deviceErrorCode(fmt.Sprintf("Failed to write file: %v", writeErr), "CONTAINER_WRITE_FAILED", "")
		}
		if renameErr := os.Rename(tmp, target); renameErr != nil {
			_ = os.Remove(tmp)
			return deviceErrorCode(fmt.Sprintf("Failed to commit file: %v", renameErr), "CONTAINER_WRITE_FAILED", "")
		}
		return nil
	}
	adbBin, findErr := d.findAndroidBinary("adb")
	if findErr != nil {
		return deviceErrorCode(findErr.Message, "ANDROID_NOT_DEBUGGABLE", "")
	}
	if symErr := d.checkAndroidSafePath(adbBin, serial, params.App, root, cleanRel); symErr != nil {
		return symErr
	}
	parent := path.Dir(cleanRel)
	if parent != "." && parent != "" {
		_, _ = d.run(adbBin, []string{"-s", serial, "shell", "run-as", params.App, "mkdir", "-p", "--", parent}, 10000, true)
	}
	inputRunner, ok := d.runner.(interface {
		RunWithInput(string, []string, []byte, CommandOptions) (CommandOutput, error)
	})
	if !ok {
		return deviceErrorCode("Command runner does not support stdin writes for Android container files.", "CONTAINER_WRITE_FAILED", "")
	}
	_, runErr := inputRunner.RunWithInput(adbBin, []string{
		"-s", serial, "shell", "run-as", params.App, "sh", "-c", `cat > "$1"`, "sh", cleanRel,
	}, data, CommandOptions{TimeoutMs: 30000})
	if runErr != nil {
		stderr := ""
		if cmdErr, ok := runErr.(*CommandError); ok {
			stderr = cmdErr.Stderr
		}
		return deviceErrorCode(fmt.Sprintf("Failed to write file on Android: %s", runErr.Error()), "CONTAINER_WRITE_FAILED", stderr)
	}
	return nil
}

func (s *SessionManager) resolveRunningSession(id string) (sessionState, *ApiError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record := s.records[id]
	if record == nil {
		return sessionState{}, notFoundSession(id)
	}
	if record.state.status != "running" && record.state.status != "idle" {
		return sessionState{}, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", id, record.state.status), nil)
	}
	return record.state, nil
}

func deviceErrToAPI(err *DeviceError) *ApiError {
	status := 502
	switch err.Code {
	case "INVALID_REQUEST", "INVALID_PATH":
		status = 400
	case "ANDROID_NOT_DEBUGGABLE":
		status = 403
	case "APP_NOT_INSTALLED", "PREFS_NOT_FOUND":
		status = 404
	case "PAYLOAD_TOO_LARGE":
		status = 413
	case "PREFS_UNSUPPORTED_TYPE":
		status = 422
	}
	return NewApiError(status, err.Code, err.Message, map[string]any{"stderr": err.Stderr})
}

func (s *SessionManager) ListAppContainer(id, app, relPath string) (map[string]any, *ApiError) {
	state, apiErr := s.resolveRunningSession(id)
	if apiErr != nil {
		return nil, apiErr
	}
	entries, driverErr := s.driver.ListAppContainer(AppContainerParams{
		Platform: state.platform,
		DeviceID: state.deviceID,
		UDID:     state.udid,
		Serial:   state.serial,
		App:      app,
		RelPath:  relPath,
	})
	if driverErr != nil {
		return nil, deviceErrToAPI(driverErr)
	}
	return map[string]any{
		"ok":        true,
		"sessionId": id,
		"app":       strings.TrimSpace(app),
		"path":      relPath,
		"entries":   entries,
	}, nil
}

func (s *SessionManager) ReadAppContainerFile(id, app, relPath string) ([]byte, bool, *ApiError) {
	state, apiErr := s.resolveRunningSession(id)
	if apiErr != nil {
		return nil, false, apiErr
	}
	data, truncated, driverErr := s.driver.ReadAppContainerFile(AppContainerParams{
		Platform: state.platform,
		DeviceID: state.deviceID,
		UDID:     state.udid,
		Serial:   state.serial,
		App:      app,
		RelPath:  relPath,
	})
	if driverErr != nil {
		return nil, false, deviceErrToAPI(driverErr)
	}
	return data, truncated, nil
}

func (s *SessionManager) WriteAppContainerFile(id, app, relPath string, data []byte, actor ...string) (map[string]any, *ApiError) {
	actorName := "agent"
	if len(actor) > 0 && actor[0] != "" {
		actorName = actor[0]
	}
	state, apiErr := s.resolveRunningSession(id)
	if apiErr != nil {
		return nil, apiErr
	}
	startedAt := nowMillis()
	driverErr := s.driver.WriteAppContainerFile(AppContainerParams{
		Platform: state.platform,
		DeviceID: state.deviceID,
		UDID:     state.udid,
		Serial:   state.serial,
		App:      app,
		RelPath:  relPath,
	}, data)
	durationMs := nowMillis() - startedAt
	status := "ok"
	errText := ""
	if driverErr != nil {
		status = "failed"
		errText = driverErr.Message
	}
	_, _ = s.RecordActivity(id, RecordActivityDraft{
		Kind:       "device",
		Command:    "container.write",
		Args:       relPath,
		Detail:     fmt.Sprintf("container write %s (%s, %d bytes)", relPath, app, len(data)),
		Status:     status,
		DurationMs: int64Pointer(durationMs),
		Error:      errText,
		Actor:      actorName,
	})
	if driverErr != nil {
		return nil, deviceErrToAPI(driverErr)
	}
	return map[string]any{
		"ok":        true,
		"sessionId": id,
		"app":       strings.TrimSpace(app),
		"path":      relPath,
		"sizeBytes": len(data),
	}, nil
}
