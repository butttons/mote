package daemon

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const (
	androidDownloadsDir      = "/sdcard/Download"
	iosDownloadsSubdir       = "data/Media/Downloads"
	iosFileProviderGroupID   = "group.com.apple.FileProvider.LocalStorage"
	iosFileProviderDirName   = "File Provider Storage"
	iosContainerMetadataFile = ".com.apple.mobile_container_manager.metadata.plist"
)

// resolveIOSFilesDir returns the iOS Simulator "On My iPhone" Local File Provider
// storage directory when the simulator has a group.com.apple.FileProvider.LocalStorage
// AppGroup container (visible to the Files app and UIDocumentPickerViewController),
// falling back to data/Media/Downloads otherwise.
func resolveIOSFilesDir(devicesDir, udid string) string {
	appGroupsDir := filepath.Join(devicesDir, udid, "data", "Containers", "Shared", "AppGroup")
	entries, err := os.ReadDir(appGroupsDir)
	if err == nil {
		marker := []byte(iosFileProviderGroupID)
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			groupDir := filepath.Join(appGroupsDir, entry.Name())
			meta, readErr := os.ReadFile(filepath.Join(groupDir, iosContainerMetadataFile))
			if readErr == nil && bytes.Contains(meta, marker) {
				return filepath.Join(groupDir, iosFileProviderDirName)
			}
		}
	}
	return filepath.Join(devicesDir, udid, filepath.FromSlash(iosDownloadsSubdir))
}

// iosCoreSimulatorDevicesDir can be overridden by tests.
var iosCoreSimulatorDevicesDir = ""

func getIOSCoreSimulatorDevicesDir() (string, error) {
	if iosCoreSimulatorDevicesDir != "" {
		return iosCoreSimulatorDevicesDir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "Developer", "CoreSimulator", "Devices"), nil
}

// sanitizePushFilename returns a safe single-segment filename for pushing into a simulator Downloads folder.
func sanitizePushFilename(raw string) (string, error) {
	normalized := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if normalized == "" {
		return "", fmt.Errorf("filename is required")
	}
	base := filepath.Base(normalized)
	cleaned := filenameCleanRegex.ReplaceAllString(base, "_")
	cleaned = strings.TrimLeft(cleaned, ".")
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "", fmt.Errorf("invalid filename %q", raw)
	}
	return cleaned, nil
}

// PushFileParams describes a file push into a simulator's shared/Downloads directory.
type PushFileParams struct {
	Platform  string
	DeviceID  string
	UDID      string
	Serial    string
	LocalPath string
	Filename  string
	SizeBytes int64
}

// PushFileResult is returned after pushing a file to a simulator.
type PushFileResult struct {
	OK         bool   `json:"ok"`
	SessionID  string `json:"sessionId,omitempty"`
	Platform   string `json:"platform"`
	Filename   string `json:"filename"`
	RemotePath string `json:"remotePath"`
	SizeBytes  int64  `json:"sizeBytes"`
}

func (d *DeviceDriver) PushFile(params PushFileParams) (PushFileResult, *DeviceError) {
	filename, err := sanitizePushFilename(params.Filename)
	if err != nil {
		return PushFileResult{}, deviceErrorCode(err.Error(), "INVALID_REQUEST", "")
	}
	if strings.TrimSpace(params.LocalPath) == "" {
		return PushFileResult{}, deviceErrorCode("local file path is required.", "INVALID_REQUEST", "")
	}
	sizeBytes := params.SizeBytes
	if info, statErr := os.Stat(params.LocalPath); statErr == nil && info.Mode().IsRegular() {
		sizeBytes = info.Size()
	}

	switch params.Platform {
	case "android":
		adbBin, findErr := d.findAndroidBinary("adb")
		if findErr != nil {
			return PushFileResult{}, deviceErrorCode(findErr.Message, "FILE_PUSH_FAILED", "")
		}
		serial := params.Serial
		if serial == "" {
			serial = params.DeviceID
		}
		remotePath := androidDownloadsDir + "/" + filename
		_, _ = d.run(adbBin, []string{"-s", serial, "shell", "mkdir", "-p", androidDownloadsDir}, 15000, true)
		if _, pushErr := d.run(adbBin, []string{"-s", serial, "push", params.LocalPath, remotePath}, 120000, false); pushErr != nil {
			return PushFileResult{}, deviceErrorCode(fmt.Sprintf("Failed to push file to Android emulator: %s", pushErr.Message), "FILE_PUSH_FAILED", pushErr.Stderr)
		}
		// Best-effort media scan so Files/Downloads/Gallery notice the new file right away.
		_, _ = d.run(adbBin, []string{"-s", serial, "shell", "am", "broadcast", "-a", "android.intent.action.MEDIA_SCANNER_SCAN_FILE", "-d", "file://" + remotePath}, 10000, true)
		return PushFileResult{
			OK:         true,
			Platform:   "android",
			Filename:   filename,
			RemotePath: remotePath,
			SizeBytes:  sizeBytes,
		}, nil

	case "ios":
		udid := params.UDID
		if udid == "" {
			udid = params.DeviceID
		}
		if strings.TrimSpace(udid) == "" || strings.ContainsAny(udid, `/\`) || strings.Contains(udid, "..") {
			return PushFileResult{}, deviceErrorCode("Invalid iOS simulator UDID.", "INVALID_REQUEST", "")
		}
		devicesDir, dirErr := getIOSCoreSimulatorDevicesDir()
		if dirErr != nil {
			return PushFileResult{}, deviceErrorCode(fmt.Sprintf("Failed to resolve CoreSimulator directory: %v", dirErr), "FILE_PUSH_FAILED", "")
		}
		downloadsDir := resolveIOSFilesDir(devicesDir, udid)
		if mkErr := os.MkdirAll(downloadsDir, 0o755); mkErr != nil {
			return PushFileResult{}, deviceErrorCode(fmt.Sprintf("Failed to create simulator files directory: %v", mkErr), "FILE_PUSH_FAILED", "")
		}
		destPath := filepath.Join(downloadsDir, filename)
		if copyErr := copyFileAtomic(params.LocalPath, destPath, 0o644); copyErr != nil {
			return PushFileResult{}, deviceErrorCode(fmt.Sprintf("Failed to copy file into iOS simulator files directory: %v", copyErr), "FILE_PUSH_FAILED", "")
		}
		return PushFileResult{
			OK:         true,
			Platform:   "ios",
			Filename:   filename,
			RemotePath: destPath,
			SizeBytes:  sizeBytes,
		}, nil

	default:
		return PushFileResult{}, deviceErrorCode(fmt.Sprintf("File push is not supported on platform %q.", params.Platform), "FILE_PUSH_UNSUPPORTED", "")
	}
}

func copyFileAtomic(srcPath, dstPath string, perm os.FileMode) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()
	tmp := fmt.Sprintf("%s.mote-tmp-%d-%s", dstPath, os.Getpid(), randomHex(4))
	dst, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dstPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (s *SessionManager) PushFile(id, localPath, filename string, sizeBytes int64, actor ...string) (*PushFileResult, *ApiError) {
	actorName := "agent"
	if len(actor) > 0 && actor[0] != "" {
		actorName = actor[0]
	}
	state, apiErr := s.resolveRunningSession(id)
	if apiErr != nil {
		return nil, apiErr
	}
	startedAt := nowMillis()
	result, driverErr := s.driver.PushFile(PushFileParams{
		Platform:  state.platform,
		DeviceID:  state.deviceID,
		UDID:      state.udid,
		Serial:    state.serial,
		LocalPath: localPath,
		Filename:  filename,
		SizeBytes: sizeBytes,
	})
	durationMs := nowMillis() - startedAt
	status := "ok"
	errText := ""
	label := strings.TrimSpace(filename)
	if driverErr != nil {
		status = "failed"
		errText = driverErr.Message
	} else {
		label = result.Filename
	}
	_, _ = s.RecordActivity(id, RecordActivityDraft{
		Kind:       "device",
		Command:    "file.push",
		Args:       label,
		Detail:     fmt.Sprintf("file push %s (%d bytes)", label, sizeBytes),
		Status:     status,
		DurationMs: int64Pointer(durationMs),
		Error:      errText,
		Actor:      actorName,
	})
	if driverErr != nil {
		code := driverErr.Code
		httpStatus := 502
		if code == "INVALID_REQUEST" {
			httpStatus = 400
		} else if code == "FILE_PUSH_UNSUPPORTED" {
			httpStatus = 501
		}
		return nil, NewApiError(httpStatus, code, driverErr.Message, map[string]any{"filename": filename, "stderr": driverErr.Stderr})
	}
	result.SessionID = id
	return &result, nil
}

func (s *daemonServer) handleFilePush(w http.ResponseWriter, r *http.Request, sessionID string) {
	if _, err := s.manager.resolveRunningSession(sessionID); err != nil {
		writeAPIError(w, err, s.cors)
		return
	}
	rawFilename := strings.TrimSpace(r.Header.Get("X-Filename"))
	if rawFilename == "" {
		rawFilename = strings.TrimSpace(r.URL.Query().Get("filename"))
	}
	filename, fnErr := sanitizePushFilename(rawFilename)
	if fnErr != nil {
		writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `Provide a valid filename via X-Filename header or ?filename= query parameter.`, nil), s.cors)
		return
	}
	uploadDir, dirErr := os.MkdirTemp("", "mote-file-")
	if dirErr != nil {
		writeAPIError(w, NewApiError(500, "INTERNAL_ERROR", dirErr.Error(), nil), s.cors)
		return
	}
	defer os.RemoveAll(uploadDir)
	destPath := filepath.Join(uploadDir, filename)
	bytesRead, readErr := readBinaryBodyToFile(r, destPath, MaxAppArtifactBytes)
	if readErr != nil {
		writeAPIError(w, readErr, s.cors)
		return
	}
	result, apiErr := s.manager.PushFile(sessionID, destPath, filename, bytesRead)
	if apiErr != nil {
		writeAPIError(w, apiErr, s.cors)
		return
	}
	writeJSONResponse(w, 200, result, s.cors)
}
