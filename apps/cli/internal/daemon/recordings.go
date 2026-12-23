package daemon

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	RecordingVideoFile         = "video.mp4"
	RecordingThumbFile         = "thumb.png"
	RecordingMarkersFile       = "markers.json"
	RecordingLogsFile          = "logs.ndjson"
	RecordingMetaFile          = "meta.json"
	DefaultMaxLogBytes         = int64(5 * 1024 * 1024)
	FFMPEGFinalizeTimeoutMs    = 30000
	FFMPEG_FINALIZE_TIMEOUT_MS = FFMPEGFinalizeTimeoutMs
)

var recordingIDRegex = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func IsSafeRecordingID(id string) bool {
	return id != "" && id != "." && id != ".." && recordingIDRegex.MatchString(id)
}

func RecordingDirFor(recordingsDir, id string) string {
	return filepath.Join(recordingsDir, id)
}

func RecordingFilePath(recordingsDir, id, filename string) string {
	return filepath.Join(recordingsDir, id, filename)
}

func ParseRecordingVideoRes(raw string) (RecordingResolution, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "original":
		return ResolutionOriginal, true
	case "540p":
		return Resolution540p, true
	case "720p":
		return Resolution720p, true
	case "1080p":
		return Resolution1080p, true
	}
	return "", false
}

func RecordingTranscodedVideoFile(res RecordingResolution) string {
	return fmt.Sprintf("video-%s.mp4", res)
}

type videoTranscodeFlight struct {
	done chan struct{}
	err  *ApiError
}

func BuildRecordingTranscodeArgs(inputPath, outputPath string, resolution RecordingResolution) []string {
	height := recordingResolutionHeights[resolution]
	return []string{
		"-hide_banner",
		"-loglevel", "error",
		"-y",
		"-fflags", "+discardcorrupt",
		"-i", inputPath,
		"-vf", fmt.Sprintf("scale=-2:%d", height),
		"-fps_mode", "cfr",
		"-r", "30",
		"-c:v", "libx264",
		"-preset", "veryfast",
		"-crf", "23",
		"-pix_fmt", "yuv420p",
		"-an",
		"-movflags", "+faststart",
		outputPath,
	}
}

// BuildRecordingTranscodeVideoToolboxArgs builds hardware-accelerated macOS
// ffmpeg transcode arguments using h264_videotoolbox.
func BuildRecordingTranscodeVideoToolboxArgs(inputPath, outputPath string, resolution RecordingResolution) []string {
	height := recordingResolutionHeights[resolution]
	bitrate := recordingHardwareBitrates[resolution]
	if bitrate == "" {
		bitrate = "1500k"
	}
	return []string{
		"-hide_banner",
		"-loglevel", "error",
		"-y",
		"-fflags", "+discardcorrupt",
		"-i", inputPath,
		"-vf", fmt.Sprintf("scale=-2:%d", height),
		"-fps_mode", "cfr",
		"-r", "30",
		"-c:v", "h264_videotoolbox",
		"-b:v", bitrate,
		"-pix_fmt", "yuv420p",
		"-an",
		"-movflags", "+faststart",
		outputPath,
	}
}

func runFfmpegTranscodeAttempt(ffmpeg string, args []string, tmpPath string) (string, bool) {
	cmd := exec.Command(ffmpeg, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		_ = os.Remove(tmpPath)
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		if len(detail) > 500 {
			detail = detail[len(detail)-500:]
		}
		return "Failed to transcode recording video: " + detail, false
	}
	info, err := os.Stat(tmpPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		_ = os.Remove(tmpPath)
		return "ffmpeg did not produce a transcoded video.", false
	}
	return "", true
}

func transcodeRecordingVideoForOS(inputPath, outputPath string, resolution RecordingResolution, goos string) *ApiError {
	ffmpeg := ResolveFfmpegCommand()
	if ffmpeg == "" {
		return NewApiError(500, "FFMPEG_NOT_FOUND", "ffmpeg is required to transcode recording video but was not found.", nil)
	}
	tmpPath := fmt.Sprintf("%s.%d.%s.tmp.mp4", outputPath, os.Getpid(), randomHex(4))
	if goos == "darwin" {
		if _, ok := runFfmpegTranscodeAttempt(ffmpeg, BuildRecordingTranscodeVideoToolboxArgs(inputPath, tmpPath, resolution), tmpPath); ok {
			if err := os.Rename(tmpPath, outputPath); err != nil {
				_ = os.Remove(tmpPath)
				return NewApiError(500, "VIDEO_TRANSCODE_FAILED", "Failed to cache transcoded video: "+err.Error(), nil)
			}
			return nil
		}
	}
	if errMsg, ok := runFfmpegTranscodeAttempt(ffmpeg, BuildRecordingTranscodeArgs(inputPath, tmpPath, resolution), tmpPath); !ok {
		return NewApiError(500, "VIDEO_TRANSCODE_FAILED", errMsg, nil)
	}
	if err := os.Rename(tmpPath, outputPath); err != nil {
		_ = os.Remove(tmpPath)
		return NewApiError(500, "VIDEO_TRANSCODE_FAILED", "Failed to cache transcoded video: "+err.Error(), nil)
	}
	return nil
}

func transcodeRecordingVideo(inputPath, outputPath string, resolution RecordingResolution) *ApiError {
	return transcodeRecordingVideoForOS(inputPath, outputPath, resolution, runtime.GOOS)
}

func ResolveFfmpegCommand() string {
	if explicit := strings.TrimSpace(os.Getenv("MOTE_FFMPEG_PATH")); explicit != "" {
		if isExecutableFile(explicit) {
			return explicit
		}
		return ""
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, "ffmpeg")
		if isExecutableFile(candidate) {
			return "ffmpeg"
		}
	}
	return ""
}

func ResolveSipsCommand() string {
	if explicit := strings.TrimSpace(os.Getenv("MOTE_SIPS_PATH")); explicit != "" {
		if isExecutableFile(explicit) {
			return explicit
		}
		return ""
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, "sips")
		if isExecutableFile(candidate) {
			return "sips"
		}
	}
	if isExecutableFile("/usr/bin/sips") {
		return "sips"
	}
	return ""
}

func recordingExpiresAt(recordedAtMs int64, retentionDays int) *string {
	if retentionDays <= 0 {
		return nil
	}
	expires := time.UnixMilli(recordedAtMs + int64(retentionDays)*24*60*60*1000).UTC().Format("2006-01-02T15:04:05.000Z")
	return &expires
}

func isoTimeFromMillis(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}

func ReadRecordingMeta(recordingsDir, id string) *RecordingMeta {
	if !IsSafeRecordingID(id) {
		return nil
	}
	data, err := os.ReadFile(RecordingFilePath(recordingsDir, id, RecordingMetaFile))
	if err != nil {
		return nil
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil
	}
	meta := &RecordingMeta{ID: id, SessionID: id, Platform: "ios", StorageState: "local"}
	if v, ok := raw["id"].(string); ok && v != "" {
		meta.ID = v
	}
	if v, ok := raw["sessionId"].(string); ok && v != "" {
		meta.SessionID = v
	}
	if v, ok := raw["name"].(string); ok {
		meta.Name = v
	}
	if v, ok := raw["platform"].(string); ok && v == "android" {
		meta.Platform = "android"
	}
	if v, ok := raw["device"].(string); ok {
		meta.Device = v
	}
	if v, ok := raw["runLabel"].(string); ok {
		meta.RunLabel = v
	}
	if v, ok := raw["agent"].(string); ok {
		meta.Agent = v
	}
	if v, ok := raw["gitCommit"].(string); ok {
		meta.GitCommit = v
	}
	if v, ok := raw["gitBranch"].(string); ok {
		meta.GitBranch = v
	}
	if v, ok := raw["url"].(string); ok {
		meta.URL = v
	}
	if v, ok := raw["recordedAt"].(string); ok && v != "" {
		meta.RecordedAt = v
	} else {
		meta.RecordedAt = time.Unix(0, 0).UTC().Format("2006-01-02T15:04:05.000Z")
	}
	if v, ok := raw["durationSec"].(float64); ok && isFinite(v) {
		meta.DurationSec = v
	}
	if v, exists := raw["expiresAt"]; exists && v != nil {
		if s, ok := v.(string); ok {
			meta.ExpiresAt = &s
		}
	}
	if v, ok := raw["markerCount"].(float64); ok && isFinite(v) {
		meta.MarkerCount = int(v)
	}
	if v, ok := raw["hasVideo"].(bool); ok {
		meta.HasVideo = v
	}
	if v, ok := raw["hasThumbnail"].(bool); ok {
		meta.HasThumbnail = v
	}
	if v, ok := raw["videoError"].(string); ok && v != "" {
		meta.VideoError = v
	}
	if v, ok := raw["videoDeletedAt"].(string); ok && v != "" {
		meta.VideoDeletedAt = v
	}
	if v, ok := raw["storageState"].(string); ok && v != "" {
		meta.StorageState = v
	}
	if v, ok := raw["storageError"].(string); ok {
		meta.StorageError = v
	}
	if v, ok := raw["uploadError"].(string); ok && v != "" {
		meta.UploadError = v
	} else if meta.StorageError != "" {
		meta.UploadError = meta.StorageError
	}
	if storageRaw, ok := raw["storage"].(map[string]any); ok {
		storage := &RecordingStorageMeta{}
		if v, ok := storageRaw["provider"].(string); ok {
			storage.Provider = v
		}
		if v, ok := storageRaw["bucket"].(string); ok {
			storage.Bucket = v
		}
		if v, ok := storageRaw["prefix"].(string); ok {
			storage.Prefix = v
		}
		if v, ok := storageRaw["uploadedAt"].(string); ok {
			storage.UploadedAt = v
		}
		if list, ok := stringSliceValue(storageRaw["files"]); ok {
			storage.Files = list
		}
		meta.Storage = storage
	}
	return meta
}

func ReadRecordingMarkers(recordingsDir, id string) []RecordingMarker {
	if !IsSafeRecordingID(id) {
		return []RecordingMarker{}
	}
	data, err := os.ReadFile(RecordingFilePath(recordingsDir, id, RecordingMarkersFile))
	if err != nil {
		return []RecordingMarker{}
	}
	return parseRecordingMarkers(data)
}

// ReadRecordingMarkersOffloaded reads markers locally, falling back to object
// storage once the local copy was removed after an upload.
func ReadRecordingMarkersOffloaded(ctx context.Context, recordingsDir string, storage RecordingStorageConfig, meta *RecordingMeta, id string) []RecordingMarker {
	if local := ReadRecordingMarkers(recordingsDir, id); len(local) > 0 || meta == nil {
		return local
	}
	data, err := readShareRecordingFile(ctx, ShareRecordingOptions{RecordingsDir: recordingsDir, ID: id, Storage: storage}, meta, RecordingMarkersFile)
	if err != nil {
		return []RecordingMarker{}
	}
	return parseRecordingMarkers(data)
}

func parseRecordingMarkers(data []byte) []RecordingMarker {
	var raw []map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return []RecordingMarker{}
	}
	markers := []RecordingMarker{}
	for _, item := range raw {
		t, okT := item["t"].(float64)
		kind, okKind := item["kind"].(string)
		label, okLabel := item["label"].(string)
		okValue, okOK := item["ok"].(bool)
		if !okT || !isFinite(t) || !okKind || !okLabel || !okOK {
			continue
		}
		marker := RecordingMarker{T: t, Kind: kind, Label: label, OK: okValue}
		if v, ok := item["durationMs"].(float64); ok && isFinite(v) && v >= 0 {
			d := int64(math.Round(v))
			marker.DurationMs = &d
		}
		if v, ok := item["error"].(string); ok {
			marker.Error = v
		}
		if v, ok := item["artifact"].(string); ok {
			marker.Artifact = v
		}
		if v, ok := item["actor"].(string); ok && (v == "human" || v == "agent" || v == "system") {
			marker.Actor = v
		}
		if g, ok := item["geometry"].(map[string]any); ok {
			if geom := parseGeometryMap(g); geom != nil {
				marker.Geometry = geom
			}
		}
		markers = append(markers, marker)
	}
	return markers
}

func parseGeometryMap(raw map[string]any) *InteractionGeometry {
	kind, _ := raw["kind"].(string)
	switch kind {
	case "tap", "longpress", "fill", "type", "swipe", "scroll", "button", "open":
	default:
		return nil
	}
	geom := &InteractionGeometry{Kind: kind}
	if v, ok := raw["x"].(float64); ok && isFinite(v) {
		geom.X = floatPointer(v)
	}
	if v, ok := raw["y"].(float64); ok && isFinite(v) {
		geom.Y = floatPointer(v)
	}
	if v, ok := raw["x2"].(float64); ok && isFinite(v) {
		geom.X2 = floatPointer(v)
	}
	if v, ok := raw["y2"].(float64); ok && isFinite(v) {
		geom.Y2 = floatPointer(v)
	}
	if rect, ok := raw["rect"].(map[string]any); ok {
		x, okX := rect["x"].(float64)
		y, okY := rect["y"].(float64)
		w, okW := rect["w"].(float64)
		h, okH := rect["h"].(float64)
		if okX && okY && okW && okH && isFinite(x) && isFinite(y) && isFinite(w) && isFinite(h) {
			geom.Rect = &NormalizedRect{X: x, Y: y, W: w, H: h}
		}
	}
	if v, ok := raw["ref"].(string); ok {
		geom.Ref = v
	}
	if v, ok := raw["label"].(string); ok {
		geom.Label = v
	}
	if v, ok := raw["text"].(string); ok {
		geom.Text = v
	}
	if v, ok := raw["direction"].(string); ok {
		geom.Direction = v
	}
	if v, ok := raw["durationMs"].(float64); ok && isFinite(v) {
		geom.DurationMs = int64Pointer(int64(math.Round(v)))
	}
	return geom
}

func enrichRecordingCounts(recordingsDir string, meta *RecordingMeta) {
	if meta == nil || !IsSafeRecordingID(meta.ID) {
		return
	}
	if meta.ActionCount == nil || meta.ErrorCount == nil {
		markersPath := RecordingFilePath(recordingsDir, meta.ID, RecordingMarkersFile)
		if data, err := os.ReadFile(markersPath); err == nil {
			var markers []RecordingMarker
			if json.Unmarshal(data, &markers) == nil {
				ac := len(markers)
				ec := 0
				for _, m := range markers {
					if !m.OK || strings.TrimSpace(m.Error) != "" {
						ec++
					}
				}
				meta.ActionCount = &ac
				meta.ErrorCount = &ec
			}
		} else if meta.MarkerCount > 0 && meta.ActionCount == nil {
			ac := meta.MarkerCount
			meta.ActionCount = &ac
		}
	}
	if meta.CrashCount == nil {
		crashesPath := RecordingFilePath(recordingsDir, meta.ID, RecordingCrashReportsFile)
		if data, err := os.ReadFile(crashesPath); err == nil {
			var crashes []CrashReport
			if json.Unmarshal(data, &crashes) == nil {
				cc := len(crashes)
				meta.CrashCount = &cc
			}
		}
	}
}

func ListRecordings(recordingsDir string) []RecordingMeta {
	entries, err := os.ReadDir(recordingsDir)
	if err != nil {
		return []RecordingMeta{}
	}
	out := []RecordingMeta{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		meta := ReadRecordingMeta(recordingsDir, entry.Name())
		if meta != nil {
			enrichRecordingCounts(recordingsDir, meta)
			out = append(out, *meta)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		li, _ := time.Parse(time.RFC3339Nano, out[i].RecordedAt)
		lj, _ := time.Parse(time.RFC3339Nano, out[j].RecordedAt)
		liMs := li.UnixMilli()
		ljMs := lj.UnixMilli()
		if liMs == 0 && out[i].RecordedAt == time.Unix(0, 0).UTC().Format("2006-01-02T15:04:05.000Z") {
			liMs = 0
		}
		if ljMs == 0 && out[j].RecordedAt == time.Unix(0, 0).UTC().Format("2006-01-02T15:04:05.000Z") {
			ljMs = 0
		}
		if ljMs != liMs {
			return liMs > ljMs
		}
		return out[i].ID > out[j].ID
	})
	return out
}

func DeleteRecordingDirectory(recordingsDir, id string) bool {
	if !IsSafeRecordingID(id) {
		return false
	}
	dir := RecordingDirFor(recordingsDir, id)
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	if err := os.RemoveAll(dir); err != nil {
		return false
	}
	return true
}

func isRecordingVideoFile(name string) bool {
	return strings.HasPrefix(name, "video") && strings.HasSuffix(name, ".mp4")
}

// DeleteRecordingVideo removes all local and remote video*.mp4 files for a
// recording while preserving meta.json, thumb.png, markers.json, and
// logs.ndjson. It sets hasVideo=false and videoDeletedAt=now in meta.json.
func DeleteRecordingVideo(recordingsDir string, storage RecordingStorageConfig, id string, nowMs int64) (int64, bool, error) {
	if !IsSafeRecordingID(id) {
		return 0, false, nil
	}
	meta := ReadRecordingMeta(recordingsDir, id)
	if meta == nil {
		return 0, false, nil
	}
	if nowMs == 0 {
		nowMs = time.Now().UnixMilli()
	}
	dir := RecordingDirFor(recordingsDir, id)
	var freedBytes int64
	if entries, err := os.ReadDir(dir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if !isRecordingVideoFile(name) {
				continue
			}
			filePath := filepath.Join(dir, name)
			if size, ok := recordingFileSize(filePath); ok {
				if rmErr := os.Remove(filePath); rmErr == nil {
					freedBytes += size
				}
			}
		}
	}
	deleteRecordingVideoStorageObjects(recordingsDir, storage, meta, id)
	deletedAt := isoTimeFromMillis(nowMs)
	err := updateRecordingMetaRaw(recordingsDir, id, func(raw map[string]any) {
		raw["hasVideo"] = false
		raw["videoDeletedAt"] = deletedAt
		if storageRaw, ok := raw["storage"].(map[string]any); ok {
			if files, ok := stringSliceValue(storageRaw["files"]); ok {
				kept := make([]string, 0, len(files))
				for _, f := range files {
					if !isRecordingVideoFile(f) {
						kept = append(kept, f)
					}
				}
				storageRaw["files"] = kept
			}
		}
	})
	return freedBytes, true, err
}

// PruneRecordingVideos deletes video*.mp4 files for recordings older than
// olderThanDays (0 = all recordings that still have video) while keeping
// metadata, thumbnails, markers, and logs.
func PruneRecordingVideos(recordingsDir string, storage RecordingStorageConfig, olderThanDays int, nowMs int64) (int, int64) {
	if recordingsDir == "" {
		return 0, 0
	}
	if nowMs == 0 {
		nowMs = time.Now().UnixMilli()
	}
	var cutoffMs int64
	if olderThanDays > 0 {
		cutoffMs = nowMs - int64(olderThanDays)*24*60*60*1000
	}
	prunedCount := 0
	var freedBytes int64
	for _, meta := range ListRecordings(recordingsDir) {
		if !meta.HasVideo {
			continue
		}
		if olderThanDays > 0 {
			recordedAt, err := time.Parse(time.RFC3339Nano, meta.RecordedAt)
			if err != nil {
				continue
			}
			if recordedAt.UnixMilli() >= cutoffMs {
				continue
			}
		}
		freed, found, err := DeleteRecordingVideo(recordingsDir, storage, meta.ID, nowMs)
		if !found || err != nil {
			continue
		}
		prunedCount++
		freedBytes += freed
	}
	return prunedCount, freedBytes
}

type RecordingStorageStats struct {
	VideoBytes    int64 `json:"videoBytes"`
	MetadataBytes int64 `json:"metadataBytes"`
	VideoCount    int   `json:"videoCount"`
	TotalCount    int   `json:"totalCount"`
}

// GetRecordingStorageStats sums local video and metadata disk usage and counts
// across all recordings in recordingsDir.
func GetRecordingStorageStats(recordingsDir string) RecordingStorageStats {
	stats := RecordingStorageStats{}
	if recordingsDir == "" {
		return stats
	}
	entries, err := os.ReadDir(recordingsDir)
	if err != nil {
		return stats
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := entry.Name()
		meta := ReadRecordingMeta(recordingsDir, id)
		if meta == nil {
			continue
		}
		stats.TotalCount++
		if meta.HasVideo {
			stats.VideoCount++
		}
		dir := RecordingDirFor(recordingsDir, id)
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, file := range files {
			if file.IsDir() {
				continue
			}
			size, ok := recordingFileSize(filepath.Join(dir, file.Name()))
			if !ok {
				continue
			}
			if isRecordingVideoFile(file.Name()) {
				stats.VideoBytes += size
			} else {
				stats.MetadataBytes += size
			}
		}
	}
	return stats
}

func recordingFileSize(path string) (int64, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0, false
	}
	return info.Size(), true
}

var recordingResolutionHeights = map[RecordingResolution]int{
	Resolution540p:  540,
	Resolution720p:  720,
	Resolution1080p: 1080,
}

var recordingHardwareBitrates = map[RecordingResolution]string{
	Resolution540p:     "800k",
	Resolution720p:     "1500k",
	Resolution1080p:    "2500k",
	ResolutionOriginal: "3500k",
}

// BuildRecordingFfmpegArgs builds the ffmpeg argv for a recording's resolution/fps.
func BuildRecordingFfmpegArgs(outputPath string, resolution RecordingResolution, fps RecordingFps, platform string) []string {
	inputArgs := []string{
		"-y",
		"-use_wallclock_as_timestamps", "1",
		"-f", "h264",
		"-i", "pipe:0",
	}
	if resolution == ResolutionOriginal && fps == Fps60 {
		return append(append([]string{}, inputArgs...), "-c:v", "copy", "-bsf:v", "filter_units=remove_types=9", "-video_track_timescale", "90000", "-movflags", "+faststart", outputPath)
	}
	args := append([]string{}, inputArgs...)
	if platform == "darwin" {
		bitrate := recordingHardwareBitrates[resolution]
		if bitrate == "" {
			bitrate = "3500k"
		}
		args = append(args, "-c:v", "h264_videotoolbox", "-b:v", bitrate)
	} else {
		args = append(args, "-c:v", "libx264", "-preset", "veryfast", "-crf", "24")
	}
	if resolution != ResolutionOriginal {
		height := recordingResolutionHeights[resolution]
		if height == 0 {
			height = 720
		}
		args = append(args, "-vf", fmt.Sprintf("scale=-2:%d", height))
	}
	args = append(args, "-r", fmt.Sprintf("%d", int(fps)), "-movflags", "+faststart", outputPath)
	return args
}

type RecordingMarkerDraft struct {
	Kind       string
	Label      string
	OK         bool
	DurationMs *int64
	Error      string
	Artifact   string
	Geometry   *InteractionGeometry
	Actor      string
	At         *int64
}

type StartActiveRecordingOptions struct {
	RecordingsDir       string
	ID                  string
	SessionID           string
	Name                string
	Platform            string
	Device              string
	RunLabel            string
	Agent               string
	GitCommit           string
	GitBranch           string
	URL                 string
	RetentionDays       int
	NowMs               *int64
	FfmpegCommand       *string
	RecordingResolution RecordingResolution
	RecordingFps        RecordingFps
	Storage             RecordingStorageConfig
}

type ActiveRecording struct {
	ID           string
	SessionID    string
	Dir          string
	RecordedAtMs int64
	Platform     string
	Device       string

	mu             sync.Mutex
	name           string
	runLabel       string
	agent          string
	gitCommit      string
	gitBranch      string
	url            string
	recordingsDir  string
	ffmpegCommand  string
	resolution     RecordingResolution
	fps            RecordingFps
	retentionDays  int
	storage        RecordingStorageConfig
	markers        []RecordingMarker
	vitals         []VitalsSample
	vitalsDone     chan struct{}
	logsFile       *os.File
	logsBytes      int64
	maxLogBytes    int64
	logsTruncated  bool
	firstFrameAtMs *int64
	hasThumbnail   bool
	hasVideo       bool
	videoError     string
	finalized      bool
	finalMeta      *RecordingMeta
	ffmpegProc     *managedProcess
	ffmpegStdin    io.WriteCloser
	ffmpegFailed   bool
	warnedFfmpeg   bool
	nowFn          func() int64
}

func defaultNowMs() int64 { return time.Now().UnixMilli() }

func NewActiveRecording(options StartActiveRecordingOptions) *ActiveRecording {
	now := defaultNowMs
	recordedAt := now()
	if options.NowMs != nil {
		recordedAt = *options.NowMs
	}
	ffmpegCmd := ""
	if options.FfmpegCommand != nil {
		ffmpegCmd = *options.FfmpegCommand
	} else {
		ffmpegCmd = ResolveFfmpegCommand()
	}
	resolution := options.RecordingResolution
	if resolution == "" {
		resolution = DefaultRecordingResolution
	}
	fps := options.RecordingFps
	if fps == 0 {
		fps = DefaultRecordingFps
	}
	return &ActiveRecording{
		ID:            options.ID,
		SessionID:     options.SessionID,
		Dir:           RecordingDirFor(options.RecordingsDir, options.ID),
		RecordedAtMs:  recordedAt,
		Platform:      options.Platform,
		Device:        options.Device,
		name:          options.Name,
		runLabel:      options.RunLabel,
		agent:         options.Agent,
		gitCommit:     options.GitCommit,
		gitBranch:     options.GitBranch,
		url:           options.URL,
		recordingsDir: options.RecordingsDir,
		ffmpegCommand: ffmpegCmd,
		resolution:    resolution,
		fps:           fps,
		retentionDays: options.RetentionDays,
		storage:       options.Storage,
		maxLogBytes:   resolveMaxLogBytes(),
		markers:       []RecordingMarker{},
		nowFn:         now,
	}
}

func StartActiveRecording(options StartActiveRecordingOptions) (*ActiveRecording, error) {
	recording := NewActiveRecording(options)
	if err := recording.Initialize(); err != nil {
		return nil, err
	}
	return recording, nil
}

func (r *ActiveRecording) nowMs() int64 {
	if r.nowFn != nil {
		return r.nowFn()
	}
	return time.Now().UnixMilli()
}

func (r *ActiveRecording) currentDurationSecLocked() float64 {
	origin := r.RecordedAtMs
	if r.firstFrameAtMs != nil {
		origin = *r.firstFrameAtMs
	}
	value := float64(r.nowMs()-origin) / 1000.0
	if value < 0 {
		return 0
	}
	return value
}

func (r *ActiveRecording) warnFfmpeg(message string) {
	if r.warnedFfmpeg {
		return
	}
	r.warnedFfmpeg = true
	fmt.Fprintf(os.Stderr, "[mote] %s\n", message)
}

func (r *ActiveRecording) buildMetaLocked(durationSec float64) RecordingMeta {
	meta := RecordingMeta{
		ID:           r.ID,
		SessionID:    r.SessionID,
		Name:         r.name,
		RunLabel:     r.runLabel,
		Platform:     r.Platform,
		Device:       r.Device,
		Agent:        r.agent,
		GitCommit:    r.gitCommit,
		GitBranch:    r.gitBranch,
		URL:          r.url,
		RecordedAt:   isoTimeFromMillis(r.RecordedAtMs),
		DurationSec:  durationSec,
		ExpiresAt:    recordingExpiresAt(r.RecordedAtMs, r.retentionDays),
		MarkerCount:  len(r.markers),
		HasVideo:     r.hasVideo,
		HasThumbnail: r.hasThumbnail,
		VideoError:   r.videoError,
		StorageState: "local",
	}
	return meta
}

func (r *ActiveRecording) writeMetaLocked(durationSec float64) error {
	meta := r.buildMetaLocked(durationSec)
	data, err := marshalJSONIndent(meta)
	if err != nil {
		return err
	}
	return os.WriteFile(RecordingFilePath(r.recordingsDir, r.ID, RecordingMetaFile), append(data, '\n'), 0o644)
}

func (r *ActiveRecording) writeMarkersLocked() error {
	if r.markers == nil {
		r.markers = []RecordingMarker{}
	}
	data, err := marshalJSONIndent(r.markers)
	if err != nil {
		return err
	}
	return os.WriteFile(RecordingFilePath(r.recordingsDir, r.ID, RecordingMarkersFile), append(data, '\n'), 0o644)
}

func (r *ActiveRecording) Initialize() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := os.MkdirAll(r.Dir, 0o755); err != nil {
		return err
	}
	if err := r.writeMarkersLocked(); err != nil {
		return err
	}
	logsFile, err := os.OpenFile(RecordingFilePath(r.recordingsDir, r.ID, RecordingLogsFile), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	r.logsFile = logsFile
	if err := r.writeMetaLocked(0); err != nil {
		return err
	}
	if r.ffmpegCommand == "" {
		r.warnFfmpeg(fmt.Sprintf("ffmpeg not found; video recording disabled for session %s (markers and thumbnail will still be saved)", r.SessionID))
	}
	return nil
}

func (r *ActiveRecording) UpdateName(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.finalized || name == r.name {
		return
	}
	r.name = name
	_ = r.writeMetaLocked(r.currentDurationSecLocked())
}

func (r *ActiveRecording) SetThumbnail(png []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.finalized {
		return nil
	}
	if err := os.WriteFile(RecordingFilePath(r.recordingsDir, r.ID, RecordingThumbFile), png, 0o644); err != nil {
		return err
	}
	r.hasThumbnail = true
	return r.writeMetaLocked(r.currentDurationSecLocked())
}

func resolveMaxLogBytes() int64 {
	raw := strings.TrimSpace(os.Getenv("MOTE_MAX_LOG_BYTES"))
	if raw == "" {
		return DefaultMaxLogBytes
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		return DefaultMaxLogBytes
	}
	return v
}

func formatLogCapLimit(limit int64) string {
	const mb = 1024 * 1024
	if limit%mb == 0 {
		return fmt.Sprintf("%d MB", limit/mb)
	}
	return fmt.Sprintf("%d bytes", limit)
}

func (r *ActiveRecording) AppendLog(entry DeviceLogEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.finalized || r.logsTruncated {
		return
	}
	if r.logsFile == nil {
		file, err := os.OpenFile(RecordingFilePath(r.recordingsDir, r.ID, RecordingLogsFile), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return
		}
		r.logsFile = file
	}
	data, err := marshalJSON(entry)
	if err != nil {
		return
	}
	line := append(data, '\n')
	if r.maxLogBytes > 0 && r.logsBytes+int64(len(line)) > r.maxLogBytes {
		r.logsTruncated = true
		notice := DeviceLogEntry{
			Ts:      isoTimeFromMillis(r.nowMs()),
			Level:   "warn",
			Tag:     "mote",
			Message: fmt.Sprintf("[mote] log capture truncated at %s limit", formatLogCapLimit(r.maxLogBytes)),
		}
		if noticeData, err := marshalJSON(notice); err == nil {
			noticeLine := append(noticeData, '\n')
			n, _ := r.logsFile.Write(noticeLine)
			r.logsBytes += int64(n)
		}
		return
	}
	n, _ := r.logsFile.Write(line)
	r.logsBytes += int64(n)
}

func (r *ActiveRecording) AddMarker(draft RecordingMarkerDraft) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.finalized {
		return
	}
	origin := r.RecordedAtMs
	if r.firstFrameAtMs != nil {
		origin = *r.firstFrameAtMs
	}
	atMs := r.nowMs()
	if draft.At != nil {
		atMs = *draft.At
	}
	var t float64
	if atMs-origin > 0 {
		t = math.Round(float64(atMs-origin)) / 1000.0
	}
	var durationMs *int64
	if draft.DurationMs != nil {
		d := *draft.DurationMs
		durationMs = &d
	}
	marker := RecordingMarker{
		T:          t,
		Kind:       draft.Kind,
		Label:      draft.Label,
		OK:         draft.OK,
		DurationMs: durationMs,
		Error:      draft.Error,
		Artifact:   draft.Artifact,
		Geometry:   draft.Geometry,
		Actor:      draft.Actor,
	}
	r.markers = append(r.markers, marker)
	_ = r.writeMarkersLocked()
	_ = r.writeMetaLocked(r.currentDurationSecLocked())
}

var annexBAudNAL = []byte{0x00, 0x00, 0x00, 0x01, 0x09, 0xF0}

// appendAnnexBAudIfMissing ensures every raw Annex-B access unit piped into
// ffmpeg ends with an Access Unit Delimiter so ffmpeg's h264 parser closes the
// packet immediately at the frame's wallclock arrival time (crucial for VFR
// Android screenrecord streams).
func appendAnnexBAudIfMissing(data []byte) []byte {
	if len(data) >= len(annexBAudNAL) && bytes.Equal(data[len(data)-len(annexBAudNAL):], annexBAudNAL) {
		return data
	}
	out := make([]byte, len(data)+len(annexBAudNAL))
	copy(out, data)
	copy(out[len(data):], annexBAudNAL)
	return out
}

func (r *ActiveRecording) PushVideo(data []byte) {
	if len(data) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.finalized || r.ffmpegFailed || r.ffmpegCommand == "" {
		return
	}
	if r.ffmpegProc == nil || r.ffmpegProc.Exited() {
		r.startFfmpegLocked()
	}
	if r.ffmpegProc == nil || r.ffmpegStdin == nil {
		return
	}
	if _, err := r.ffmpegStdin.Write(appendAnnexBAudIfMissing(data)); err != nil {
		r.ffmpegFailed = true
		return
	}
	if r.firstFrameAtMs == nil {
		now := r.nowMs()
		r.firstFrameAtMs = &now
		offsetSec := float64(now-r.RecordedAtMs) / 1000.0
		for i := range r.markers {
			value := r.markers[i].T - offsetSec
			if value < 0 {
				value = 0
			}
			r.markers[i].T = value
		}
		_ = r.writeMarkersLocked()
	}
}

func (r *ActiveRecording) startFfmpegLocked() {
	if r.ffmpegCommand == "" {
		return
	}
	args := BuildRecordingFfmpegArgs(
		RecordingFilePath(r.recordingsDir, r.ID, RecordingVideoFile),
		r.resolution,
		r.fps,
		runtime.GOOS,
	)
	cmd := exec.Command(r.ffmpegCommand, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		r.ffmpegFailed = true
		r.videoError = fmt.Sprintf("ffmpeg stdin pipe failed: %v", err)
		r.warnFfmpeg(fmt.Sprintf("ffmpeg failed for session %s: %v", r.SessionID, err))
		return
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		r.ffmpegFailed = true
		r.videoError = fmt.Sprintf("ffmpeg stderr pipe failed: %v", err)
		r.warnFfmpeg(fmt.Sprintf("ffmpeg failed for session %s: %v", r.SessionID, err))
		return
	}
	proc, err := startManagedProcess(cmd)
	if err != nil {
		r.ffmpegFailed = true
		r.videoError = fmt.Sprintf("ffmpeg failed to start: %v", err)
		r.warnFfmpeg(fmt.Sprintf("ffmpeg failed for session %s: %v", r.SessionID, err))
		return
	}
	go func() { _, _ = io.Copy(io.Discard, stderr) }()
	r.ffmpegProc = proc
	r.ffmpegStdin = stdin
}

func (r *ActiveRecording) stopFfmpegLocked() {
	proc := r.ffmpegProc
	stdin := r.ffmpegStdin
	r.ffmpegProc = nil
	r.ffmpegStdin = nil
	if proc == nil {
		return
	}
	if stdin != nil {
		_ = stdin.Close()
	}
	select {
	case <-proc.Done():
	case <-time.After(time.Duration(FFMPEGFinalizeTimeoutMs) * time.Millisecond):
		proc.Kill()
		select {
		case <-proc.Done():
		case <-time.After(2 * time.Second):
		}
	}
}

func (r *ActiveRecording) Finalize(options ...FinalizeRecordingOptions) (*RecordingMeta, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.finalized && r.finalMeta != nil {
		meta := *r.finalMeta
		return &meta, nil
	}
	r.finalized = true
	if len(options) > 0 {
		if options[0].Name != "" {
			r.name = options[0].Name
		}
		if options[0].RetentionDays != nil {
			r.retentionDays = *options[0].RetentionDays
		}
	}
	r.stopFfmpegLocked()
	if r.vitalsDone != nil {
		close(r.vitalsDone)
		r.vitalsDone = nil
	}
	if r.logsFile != nil {
		_ = r.logsFile.Close()
		r.logsFile = nil
	}
	videoPath := RecordingFilePath(r.recordingsDir, r.ID, RecordingVideoFile)
	if size, ok := recordingFileSize(videoPath); ok {
		if size > 0 {
			r.hasVideo = true
			r.videoError = ""
		} else {
			_ = os.Remove(videoPath)
			r.hasVideo = false
			if r.videoError == "" {
				r.videoError = "recorded video file was empty (0 bytes)"
			}
		}
	} else {
		r.hasVideo = false
		if r.videoError == "" {
			if r.ffmpegCommand == "" {
				r.videoError = "ffmpeg binary not available"
			} else if r.ffmpegFailed {
				r.videoError = "ffmpeg failed during recording"
			} else if r.firstFrameAtMs == nil {
				r.videoError = "no video frames were captured"
			} else {
				r.videoError = "video.mp4 missing after ffmpeg finalization"
			}
		}
	}
	if size, ok := recordingFileSize(RecordingFilePath(r.recordingsDir, r.ID, RecordingThumbFile)); ok && size > 0 {
		r.hasThumbnail = true
	} else {
		r.hasThumbnail = false
	}
	origin := r.RecordedAtMs
	if r.firstFrameAtMs != nil {
		origin = *r.firstFrameAtMs
	}
	durationSec := float64(r.nowMs()-origin) / 1000.0
	if durationSec < 0 {
		durationSec = 0
	}
	// The start-time screenshot is only a placeholder (usually the home screen); replace it with the best in-session frame.
	if r.hasVideo && r.ffmpegCommand != "" {
		if thumb, err := selectSmartRecordingThumbnail(r.ffmpegCommand, videoPath, durationSec, r.markers); err == nil && len(thumb) > 0 {
			if writeErr := os.WriteFile(RecordingFilePath(r.recordingsDir, r.ID, RecordingThumbFile), thumb, 0o644); writeErr == nil {
				r.hasThumbnail = true
			}
		}
	}
	r.writeVitalsLocked(origin)
	_ = r.writeMarkersLocked()
	meta := r.buildMetaLocked(durationSec)
	data, err := marshalJSONIndent(meta)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(RecordingFilePath(r.recordingsDir, r.ID, RecordingMetaFile), append(data, '\n'), 0o644); err != nil {
		return nil, err
	}
	r.finalMeta = &meta
	if r.storage.IsConfigured() {
		enqueueRecordingUploadTask(r.recordingsDir, r.storage, r.ID)
	}
	metaCopy := meta
	return &metaCopy, nil
}

type FinalizeRecordingOptions struct {
	Name          string
	RetentionDays *int
}

const maxCloudShareArtifacts = 50

type CloudShareResult struct {
	OK             bool     `json:"ok"`
	ID             string   `json:"id"`
	URL            string   `json:"url"`
	ExpiresAt      string   `json:"expiresAt,omitempty"`
	Qualities      []string `json:"qualities"`
	DurationSec    float64  `json:"durationSec,omitempty"`
	TrimmedFromSec *float64 `json:"trimmedFromSec,omitempty"`
	TrimmedToSec   *float64 `json:"trimmedToSec,omitempty"`
}

type ShareRecordingOptions struct {
	RecordingsDir string
	ArtifactsDir  string
	CloudURL      string
	CloudToken    string
	ID            string
	Meta          *RecordingMeta
	// Storage lets sharing fall back to offloaded (S3/R2) media and supplies
	// the quality variants to upload alongside the original.
	Storage RecordingStorageConfig
	// Optional clip-range trim bounds in seconds (inclusive start, exclusive end).
	FromSec *float64
	ToSec   *float64
}

// Swapped in unit tests to verify trim orchestration without running ffmpeg.
var (
	recordingVideoTrimmer = func(inputPath, outputPath string, clip ClipRange, resolution RecordingResolution) *ApiError {
		return trimRecordingVideoForOS(inputPath, outputPath, clip, resolution, runtime.GOOS)
	}
	recordingThumbExtractor = extractVideoThumbnailFrame
	recordingFfmpegResolver = ResolveFfmpegCommand
)

// readShareRecordingFile reads a recording file locally, falling back to the
// configured object storage when local media was offloaded.
func readShareRecordingFile(ctx context.Context, options ShareRecordingOptions, meta *RecordingMeta, name string) ([]byte, error) {
	data, err := os.ReadFile(RecordingFilePath(options.RecordingsDir, options.ID, name))
	if err == nil || !os.IsNotExist(err) {
		return data, err
	}
	if !options.Storage.IsConfigured() || meta == nil || meta.Storage == nil {
		return nil, err
	}
	found := false
	for _, file := range meta.Storage.Files {
		if file == name {
			found = true
			break
		}
	}
	if !found {
		return nil, err
	}
	signed, signErr := presignRecordingStorageObject(options.Storage, meta, options.ID, name, 10*time.Minute)
	if signErr != nil {
		return nil, signErr
	}
	req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, signed, nil)
	if reqErr != nil {
		return nil, reqErr
	}
	resp, getErr := (&http.Client{Timeout: 120 * time.Second}).Do(req)
	if getErr != nil {
		return nil, getErr
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("storage GET %s: HTTP %d", name, resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

func shareArtifactFilename(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if idx := strings.IndexAny(trimmed, "?#"); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	trimmed = strings.TrimRight(trimmed, "/\\")
	if idx := strings.LastIndexAny(trimmed, "/\\"); idx >= 0 {
		trimmed = trimmed[idx+1:]
	}
	if decoded, err := url.PathUnescape(trimmed); err == nil {
		trimmed = decoded
	}
	trimmed = strings.TrimSpace(trimmed)
	if trimmed == "" || trimmed == "." || trimmed == ".." || strings.ContainsAny(trimmed, "/\\\x00") {
		return ""
	}
	return trimmed
}

func cloudImageContentType(filename string, data []byte) string {
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	}
	switch http.DetectContentType(data) {
	case "image/png", "image/jpeg", "image/webp":
		return http.DetectContentType(data)
	}
	return ""
}

func resolveRecordingShareArtifact(recordingsDir, artifactsDir, id, filename string) string {
	if filename == "" {
		return ""
	}
	candidates := []string{}
	if strings.TrimSpace(artifactsDir) != "" {
		candidates = append(candidates, filepath.Join(artifactsDir, filename))
	}
	if strings.TrimSpace(recordingsDir) != "" {
		dir := RecordingDirFor(recordingsDir, id)
		candidates = append(candidates, filepath.Join(dir, filename))
		candidates = append(candidates, filepath.Join(dir, "artifacts", filename))
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate
		}
	}
	return ""
}

func writeMultipartFile(mw *multipart.Writer, field, filename, contentType string, data []byte) error {
	escape := strings.NewReplacer("\\", "\\\\", "\"", "\\\"")
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, escape.Replace(field), escape.Replace(filename)))
	header.Set("Content-Type", contentType)
	part, err := mw.CreatePart(header)
	if err != nil {
		return err
	}
	_, err = part.Write(data)
	return err
}

type shareVideoVariant struct {
	quality RecordingResolution
	data    []byte
}

func buildRecordingShareForm(options ShareRecordingOptions, video []byte, variants []shareVideoVariant, thumb []byte, thumbType string, artifacts []struct {
	filename    string
	contentType string
	data        []byte
}, markersRaw []byte, metadata []byte) (*bytes.Buffer, string, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := writeMultipartFile(mw, "video", "video.mp4", "video/mp4", video); err != nil {
		return nil, "", err
	}
	for _, variant := range variants {
		field := "video_" + string(variant.quality)
		if err := writeMultipartFile(mw, field, RecordingTranscodedVideoFile(variant.quality), "video/mp4", variant.data); err != nil {
			return nil, "", err
		}
	}
	if err := mw.WriteField("markers", string(markersRaw)); err != nil {
		return nil, "", err
	}
	if err := mw.WriteField("metadata", string(metadata)); err != nil {
		return nil, "", err
	}
	if len(thumb) > 0 {
		if thumbType == "" {
			thumbType = "image/png"
		}
		if err := writeMultipartFile(mw, "thumb", "thumb.jpg", thumbType, thumb); err != nil {
			return nil, "", err
		}
	}
	for _, artifact := range artifacts {
		if err := writeMultipartFile(mw, "artifact", artifact.filename, artifact.contentType, artifact.data); err != nil {
			return nil, "", err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, "", err
	}
	return &buf, mw.FormDataContentType(), nil
}

func ShareRecordingToCloud(ctx context.Context, options ShareRecordingOptions) (*CloudShareResult, *ApiError) {
	cloudURL := strings.TrimRight(strings.TrimSpace(options.CloudURL), "/")
	cloudToken := strings.TrimSpace(options.CloudToken)
	if cloudURL == "" || cloudToken == "" {
		return nil, NewApiError(400, "CLOUD_NOT_CONFIGURED", "Mote Cloud is not configured. Set cloudUrl and cloudToken (or MOTE_CLOUD_URL / MOTE_CLOUD_TOKEN).", nil)
	}
	id := strings.TrimSpace(options.ID)
	if !IsSafeRecordingID(id) {
		return nil, NewApiError(404, "RECORDING_NOT_FOUND", fmt.Sprintf("Recording %s not found.", id), nil)
	}
	meta := options.Meta
	if meta == nil {
		meta = ReadRecordingMeta(options.RecordingsDir, id)
	}
	if meta == nil {
		return nil, NewApiError(404, "RECORDING_NOT_FOUND", fmt.Sprintf("Recording %s not found.", id), nil)
	}

	options.ID = id
	wantTrim := options.FromSec != nil || options.ToSec != nil
	var clip *ClipRange
	if wantTrim && meta.DurationSec > 0 {
		var clipErr *ApiError
		clip, clipErr = ResolveClipRange(options.FromSec, options.ToSec, meta.DurationSec)
		if clipErr != nil {
			return nil, clipErr
		}
	}

	video, err := readShareRecordingFile(ctx, options, meta, RecordingVideoFile)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, NewApiError(404, "RECORDING_VIDEO_NOT_FOUND", "Recording video not found.", nil)
		}
		return nil, NewApiError(500, "CLOUD_SHARE_FAILED", "Failed to read recording video: "+err.Error(), nil)
	}
	if len(video) == 0 {
		return nil, NewApiError(400, "RECORDING_VIDEO_EMPTY", "Recording video is empty.", nil)
	}

	var trimDir string
	if wantTrim {
		var mkErr error
		trimDir, mkErr = os.MkdirTemp("", "mote-share-trim-*")
		if mkErr != nil {
			return nil, NewApiError(500, "CLOUD_SHARE_FAILED", "Failed to create trim temp directory: "+mkErr.Error(), nil)
		}
		defer os.RemoveAll(trimDir)

		srcVideoPath := filepath.Join(trimDir, "source.mp4")
		if writeErr := os.WriteFile(srcVideoPath, video, 0o600); writeErr != nil {
			return nil, NewApiError(500, "CLOUD_SHARE_FAILED", "Failed to stage recording video for trimming: "+writeErr.Error(), nil)
		}
		if clip == nil {
			totalDuration := meta.DurationSec
			if totalDuration <= 0 {
				totalDuration = probeRecordingDurationSec(srcVideoPath)
			}
			var clipErr *ApiError
			clip, clipErr = ResolveClipRange(options.FromSec, options.ToSec, totalDuration)
			if clipErr != nil {
				return nil, clipErr
			}
		}
		trimmedVideoPath := filepath.Join(trimDir, RecordingVideoFile)
		if trimErr := recordingVideoTrimmer(srcVideoPath, trimmedVideoPath, *clip, ResolutionOriginal); trimErr != nil {
			return nil, trimErr
		}
		trimmedVideo, readErr := os.ReadFile(trimmedVideoPath)
		if readErr != nil || len(trimmedVideo) == 0 {
			return nil, NewApiError(500, "VIDEO_TRIM_FAILED", "Failed to read trimmed recording video.", nil)
		}
		video = trimmedVideo
	}

	variants := []shareVideoVariant{}
	if wantTrim {
		for _, res := range options.Storage.UploadVariants {
			if res == ResolutionOriginal {
				continue
			}
			data, readErr := readShareRecordingFile(ctx, options, meta, RecordingTranscodedVideoFile(res))
			if readErr != nil || len(data) == 0 {
				continue
			}
			srcVariantPath := filepath.Join(trimDir, "source-"+RecordingTranscodedVideoFile(res))
			outVariantPath := filepath.Join(trimDir, RecordingTranscodedVideoFile(res))
			if os.WriteFile(srcVariantPath, data, 0o600) != nil {
				continue
			}
			if trimErr := recordingVideoTrimmer(srcVariantPath, outVariantPath, *clip, res); trimErr != nil {
				fmt.Fprintf(os.Stderr, "[mote] failed to trim %s variant for %s: %s\n", res, id, trimErr.Message)
				continue
			}
			if trimmedData, err := os.ReadFile(outVariantPath); err == nil && len(trimmedData) > 0 {
				variants = append(variants, shareVideoVariant{quality: res, data: trimmedData})
			}
		}
	} else {
		// Make any missing quality variants (only possible while the original is
		// local), then collect whichever exist locally or in storage.
		prepareRecordingUploadVariants(RecordingDirFor(options.RecordingsDir, id), options.Storage.UploadVariants)
		for _, res := range options.Storage.UploadVariants {
			data, readErr := readShareRecordingFile(ctx, options, meta, RecordingTranscodedVideoFile(res))
			if readErr == nil && len(data) > 0 {
				variants = append(variants, shareVideoVariant{quality: res, data: data})
			}
		}
	}

	markersRaw := []byte("[]")
	markerEntries := []json.RawMessage{}
	markerCount := 0
	if data, readErr := readShareRecordingFile(ctx, options, meta, RecordingMarkersFile); readErr == nil {
		if trimmed := bytes.TrimSpace(data); len(trimmed) > 0 {
			if wantTrim {
				rebasedRaw, kept, trimErr := TrimMarkersJSON(trimmed, *clip)
				if trimErr != nil {
					return nil, NewApiError(500, "RECORDING_MARKERS_INVALID", "Recording markers are not a valid JSON array.", nil)
				}
				markersRaw = rebasedRaw
				markerEntries = kept
				markerCount = len(kept)
				_ = os.WriteFile(filepath.Join(trimDir, RecordingMarkersFile), markersRaw, 0o600)
			} else {
				if err := json.Unmarshal(trimmed, &markerEntries); err != nil {
					return nil, NewApiError(500, "RECORDING_MARKERS_INVALID", "Recording markers are not a valid JSON array.", nil)
				}
				markersRaw = trimmed
				markerCount = len(markerEntries)
			}
		}
	} else if !os.IsNotExist(readErr) {
		return nil, NewApiError(500, "CLOUD_SHARE_FAILED", "Failed to read recording markers: "+readErr.Error(), nil)
	}

	if wantTrim {
		// Filter & rebase vitals.json and logs.ndjson into the temp dir if present.
		if vitalsData, readErr := readShareRecordingFile(ctx, options, meta, RecordingVitalsFile); readErr == nil && len(bytes.TrimSpace(vitalsData)) > 0 {
			if trimmedVitals, trimErr := TrimVitalsJSON(vitalsData, *clip); trimErr == nil {
				_ = os.WriteFile(filepath.Join(trimDir, RecordingVitalsFile), trimmedVitals, 0o600)
			}
		}
		if logsData, readErr := readShareRecordingFile(ctx, options, meta, RecordingLogsFile); readErr == nil && len(bytes.TrimSpace(logsData)) > 0 {
			if trimmedLogs, trimErr := TrimLogsNDJSON(logsData, meta.RecordedAt, *clip); trimErr == nil {
				_ = os.WriteFile(filepath.Join(trimDir, RecordingLogsFile), trimmedLogs, 0o600)
			}
		}
	}

	var thumb []byte
	thumbType := ""
	if wantTrim {
		thumbOffset := math.Min(0.5, clip.DurationSec()*0.5)
		if ffmpeg := recordingFfmpegResolver(); ffmpeg != "" {
			if extracted, extractErr := recordingThumbExtractor(ffmpeg, filepath.Join(trimDir, RecordingVideoFile), thumbOffset); extractErr == nil && len(extracted) > 0 {
				thumb = extracted
				thumbType = "image/png"
				_ = os.WriteFile(filepath.Join(trimDir, RecordingThumbFile), thumb, 0o600)
			}
		}
	}
	if len(thumb) == 0 {
		for _, name := range []string{RecordingThumbFile, "thumb.jpg", "thumb.jpeg"} {
			data, readErr := readShareRecordingFile(ctx, options, meta, name)
			if readErr == nil && len(data) > 0 {
				thumb = data
				thumbType = cloudImageContentType(name, data)
				break
			}
		}
	}

	artifacts := []struct {
		filename    string
		contentType string
		data        []byte
	}{}
	seenArtifacts := map[string]bool{}
	for _, entry := range markerEntries {
		if len(artifacts) >= maxCloudShareArtifacts {
			break
		}
		var marker struct {
			Artifact string `json:"artifact"`
		}
		if json.Unmarshal(entry, &marker) != nil {
			continue
		}
		filename := shareArtifactFilename(marker.Artifact)
		if filename == "" || seenArtifacts[filename] {
			continue
		}
		path := resolveRecordingShareArtifact(options.RecordingsDir, options.ArtifactsDir, id, filename)
		if path == "" {
			continue
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil || len(data) == 0 {
			continue
		}
		contentType := cloudImageContentType(filename, data)
		if contentType == "" {
			continue
		}
		seenArtifacts[filename] = true
		artifacts = append(artifacts, struct {
			filename    string
			contentType string
			data        []byte
		}{filename: filename, contentType: contentType, data: data})
	}

	name := strings.TrimSpace(meta.Name)
	if name == "" {
		name = id
	}
	platform := strings.TrimSpace(meta.Platform)
	if platform == "" {
		platform = "ios"
	}
	sessionID := strings.TrimSpace(meta.SessionID)
	if sessionID == "" {
		sessionID = id
	}
	durationSec := meta.DurationSec
	if clip != nil {
		durationSec = clip.DurationSec()
	}
	metadataPayload := map[string]any{
		"name":        name,
		"platform":    platform,
		"device":      meta.Device,
		"agent":       meta.Agent,
		"durationSec": durationSec,
		"markerCount": markerCount,
		"sessionId":   sessionID,
		"visibility":  "unlisted",
	}
	if clip != nil {
		metadataPayload["trimmedFromSec"] = clip.FromSec
		metadataPayload["trimmedToSec"] = clip.ToSec
	}
	metadata, err := json.Marshal(metadataPayload)
	if err != nil {
		return nil, NewApiError(500, "CLOUD_SHARE_FAILED", "Failed to encode replay metadata: "+err.Error(), nil)
	}
	body, contentType, err := buildRecordingShareForm(options, video, variants, thumb, thumbType, artifacts, markersRaw, metadata)
	if err != nil {
		return nil, NewApiError(500, "CLOUD_SHARE_FAILED", "Failed to encode replay upload: "+err.Error(), nil)
	}

	uploadURL := cloudURL + "/api/replays"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadURL, bytes.NewReader(body.Bytes()))
	if err != nil {
		return nil, NewApiError(400, "INVALID_CLOUD_URL", "Invalid Mote Cloud URL: "+err.Error(), nil)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+cloudToken)
	req.ContentLength = int64(body.Len())
	client := newCloudHTTPClient(120 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return nil, NewApiError(502, "CLOUD_UPLOAD_FAILED", "Could not reach Mote Cloud: "+err.Error(), nil)
	}
	defer resp.Body.Close()
	responseBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message := strings.TrimSpace(string(responseBody))
		var payload struct {
			Error   any    `json:"error"`
			Message string `json:"message"`
		}
		if json.Unmarshal(responseBody, &payload) == nil {
			if payload.Message != "" {
				message = payload.Message
			} else if payload.Error != nil {
				message = fmt.Sprint(payload.Error)
			}
		}
		if message == "" {
			message = http.StatusText(resp.StatusCode)
		}
		return nil, NewApiError(502, "CLOUD_UPLOAD_FAILED", fmt.Sprintf("Mote Cloud upload failed (HTTP %d): %s", resp.StatusCode, message), map[string]any{"status": resp.StatusCode})
	}
	var payload struct {
		ID        string `json:"id"`
		ShareURL  string `json:"shareUrl"`
		ExpiresAt string `json:"expiresAt"`
	}
	if err := json.Unmarshal(responseBody, &payload); err != nil {
		return nil, NewApiError(502, "CLOUD_UPLOAD_FAILED", "Mote Cloud returned an invalid JSON response.", nil)
	}
	resultID := strings.TrimSpace(payload.ID)
	if resultID == "" {
		return nil, NewApiError(502, "CLOUD_UPLOAD_FAILED", "Mote Cloud response did not include a replay id.", nil)
	}
	resultURL := strings.TrimSpace(payload.ShareURL)
	if resultURL == "" {
		return nil, NewApiError(502, "CLOUD_UPLOAD_FAILED", "Mote Cloud response did not include a share URL.", nil)
	}
	qualities := []string{}
	for _, variant := range variants {
		qualities = append(qualities, string(variant.quality))
	}
	result := &CloudShareResult{
		OK:        true,
		ID:        resultID,
		URL:       resultURL,
		ExpiresAt: strings.TrimSpace(payload.ExpiresAt),
		Qualities: qualities,
	}
	if clip != nil {
		from := clip.FromSec
		to := clip.ToSec
		result.DurationSec = clip.DurationSec()
		result.TrimmedFromSec = &from
		result.TrimmedToSec = &to
	}
	return result, nil
}

// newCloudHTTPClient returns an HTTP client for Mote Cloud requests. On macOS,
// loading /etc/ssl/cert.pem explicitly avoids Go's SecPolicyCreateSSL platform
// verifier bug ("SecPolicyCreateSSL error: 0") on newer macOS releases while
// keeping full TLS certificate verification enabled.
func newCloudHTTPClient(timeout time.Duration) *http.Client {
	if runtime.GOOS == "darwin" {
		if pemBytes, err := os.ReadFile("/etc/ssl/cert.pem"); err == nil && len(pemBytes) > 0 {
			pool := x509.NewCertPool()
			if pool.AppendCertsFromPEM(pemBytes) {
				if base, ok := http.DefaultTransport.(*http.Transport); ok {
					transport := base.Clone()
					if transport.TLSClientConfig == nil {
						transport.TLSClientConfig = &tls.Config{}
					} else {
						transport.TLSClientConfig = transport.TLSClientConfig.Clone()
					}
					transport.TLSClientConfig.RootCAs = pool
					return &http.Client{Timeout: timeout, Transport: transport}
				}
			}
		}
	}
	return &http.Client{Timeout: timeout}
}

// DeleteCloudReplay removes a shared replay (video, variants, artifacts, row) from Mote Cloud.
func DeleteCloudReplay(ctx context.Context, cloudURL, cloudToken, replayID string) *ApiError {
	if replayID == "" {
		return NewApiError(400, "INVALID_REQUEST", `"replayId" is required.`, nil)
	}
	endpoint := strings.TrimRight(strings.TrimSpace(cloudURL), "/") + "/api/replays/" + url.PathEscape(replayID)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return NewApiError(400, "INVALID_CLOUD_URL", "Invalid Mote Cloud URL: "+err.Error(), nil)
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(cloudToken))
	resp, err := newCloudHTTPClient(30 * time.Second).Do(req)
	if err != nil {
		return NewApiError(502, "CLOUD_DELETE_FAILED", "Could not reach Mote Cloud: "+err.Error(), nil)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return NewApiError(502, "CLOUD_DELETE_FAILED", fmt.Sprintf("Mote Cloud delete failed (HTTP %d).", resp.StatusCode), map[string]any{"status": resp.StatusCode})
	}
	return nil
}

const (
	maxThumbnailCandidates  = 5
	thumbnailMinGapSec      = 0.25
	thumbnailEarlyStopScore = 65.0
)

func isThumbnailInteractionMarker(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "tap", "fill", "scroll", "swipe", "screenshot", "snapshot":
		return true
	default:
		return false
	}
}

func clampFloat(v, minVal, maxVal float64) float64 {
	if v < minVal {
		return minVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}

// selectThumbnailCandidateTimestamps returns up to 5 deduplicated candidate
// timestamps (in seconds) within [0, max(0, durationSec-0.2)].
// It prefers timestamps near real UI interaction markers after boot and fills
// remaining slots with evenly spaced fallback timestamps (25%, 50%, 75%).
func selectThumbnailCandidateTimestamps(durationSec float64, markers []RecordingMarker) []float64 {
	if durationSec <= 0 || math.IsNaN(durationSec) || math.IsInf(durationSec, 0) {
		return []float64{0}
	}
	maxT := math.Max(0, durationSec-0.2)
	candidates := make([]float64, 0, maxThumbnailCandidates)
	addCandidate := func(t float64) {
		if len(candidates) >= maxThumbnailCandidates {
			return
		}
		if math.IsNaN(t) || math.IsInf(t, 0) {
			return
		}
		clamped := math.Round(clampFloat(t, 0, maxT)*1000) / 1000
		for _, existing := range candidates {
			if math.Abs(existing-clamped) < thumbnailMinGapSec {
				return
			}
		}
		candidates = append(candidates, clamped)
	}

	minBootT := 0.0
	if durationSec > 2.0 {
		minBootT = 0.5
	}

	for _, m := range markers {
		if len(candidates) >= maxThumbnailCandidates {
			break
		}
		if !isThumbnailInteractionMarker(m.Kind) || m.T < minBootT {
			continue
		}
		// Sample slightly after the interaction marker so the resulting UI state is visible.
		addCandidate(m.T + 0.2)
	}

	for _, frac := range []float64{0.25, 0.5, 0.75} {
		if len(candidates) >= maxThumbnailCandidates {
			break
		}
		addCandidate(durationSec * frac)
	}

	if len(candidates) == 0 {
		candidates = append(candidates, clampFloat(durationSec*0.5, 0, maxT))
	}
	return candidates
}

// scoreThumbnailImage computes a visual richness score for a decoded frame.
// Higher scores indicate varied, colorful, high-contrast UI content.
// Blank or flat frames (near-black, near-white, or very low variance) are
// strongly penalized.
func scoreThumbnailImage(img image.Image) float64 {
	if img == nil {
		return 0
	}
	bounds := img.Bounds()
	w := bounds.Dx()
	h := bounds.Dy()
	if w <= 0 || h <= 0 {
		return 0
	}

	step := 4

	var count float64
	var sumLuma, sumLumaSq float64
	var sumChroma float64
	var sumEdge float64
	var edgeCount float64

	for y := bounds.Min.Y; y < bounds.Max.Y; y += step {
		var prevLuma float64
		hasPrev := false
		for x := bounds.Min.X; x < bounds.Max.X; x += step {
			cr, cg, cb, _ := img.At(x, y).RGBA()
			r := float64(cr >> 8)
			g := float64(cg >> 8)
			b := float64(cb >> 8)

			luma := 0.299*r + 0.587*g + 0.114*b
			sumLuma += luma
			sumLumaSq += luma * luma
			count++

			maxC := math.Max(r, math.Max(g, b))
			minC := math.Min(r, math.Min(g, b))
			sumChroma += maxC - minC

			if hasPrev {
				sumEdge += math.Abs(luma - prevLuma)
				edgeCount++
			}
			prevLuma = luma
			hasPrev = true
		}
	}

	if count == 0 {
		return 0
	}
	mean := sumLuma / count
	variance := (sumLumaSq / count) - (mean * mean)
	if variance < 0 {
		variance = 0
	}
	stddev := math.Sqrt(variance)
	avgChroma := sumChroma / count
	avgEdge := 0.0
	if edgeCount > 0 {
		avgEdge = sumEdge / edgeCount
	}

	score := stddev*1.5 + avgChroma*0.8 + avgEdge*1.2

	// Strongly penalize blank or flat frames.
	if mean < 14 || mean > 242 {
		score *= 0.05
	}
	if stddev < 8 {
		score *= 0.1
	}
	return score
}

func extractVideoThumbnailFrame(ffmpegCmd, videoPath string, t float64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	args := []string{
		"-hide_banner",
		"-loglevel", "error",
		"-ss", fmt.Sprintf("%.3f", t),
		"-i", videoPath,
		"-frames:v", "1",
		"-f", "image2pipe",
		"-vcodec", "png",
		"pipe:1",
	}
	cmd := exec.CommandContext(ctx, ffmpegCmd, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg thumbnail extraction failed at %.3fs: %w (%s)", t, err, strings.TrimSpace(stderr.String()))
	}
	if stdout.Len() == 0 {
		return nil, fmt.Errorf("ffmpeg produced empty thumbnail at %.3fs", t)
	}
	return stdout.Bytes(), nil
}

func selectBestThumbnailCandidate(candidates []float64, extract func(t float64) ([]byte, error)) ([]byte, float64, error) {
	var bestBytes []byte
	bestScore := -1.0
	var lastErr error

	for i, t := range candidates {
		data, err := extract(t)
		if err != nil {
			lastErr = err
			continue
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			lastErr = err
			continue
		}
		score := scoreThumbnailImage(img)
		if bestBytes == nil || score > bestScore {
			bestBytes = data
			bestScore = score
		}
		if i == 0 && bestScore >= thumbnailEarlyStopScore {
			return bestBytes, bestScore, nil
		}
	}

	if bestBytes == nil {
		if lastErr != nil {
			return nil, 0, lastErr
		}
		return nil, 0, fmt.Errorf("no thumbnail candidates produced a frame")
	}
	return bestBytes, bestScore, nil
}

func selectSmartRecordingThumbnail(ffmpegCmd, videoPath string, durationSec float64, markers []RecordingMarker) ([]byte, error) {
	candidates := selectThumbnailCandidateTimestamps(durationSec, markers)
	data, _, err := selectBestThumbnailCandidate(candidates, func(t float64) ([]byte, error) {
		return extractVideoThumbnailFrame(ffmpegCmd, videoPath, t)
	})
	return data, err
}
