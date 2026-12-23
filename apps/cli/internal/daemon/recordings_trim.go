package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ClipRange defines an [FromSec, ToSec) trim window in seconds relative to a recording's start.
type ClipRange struct {
	FromSec float64
	ToSec   float64
}

// DurationSec returns the length of the trimmed clip window in seconds.
func (c ClipRange) DurationSec() float64 {
	d := c.ToSec - c.FromSec
	if d < 0 {
		return 0
	}
	return roundToMillis(d)
}

func roundToMillis(sec float64) float64 {
	return math.Round(sec*1000) / 1000
}

// ResolveClipRange validates optional fromSec/toSec bounds against totalDurationSec.
// Returns (nil, nil) when neither bound is provided (meaning full clip, untouched).
// When totalDurationSec > 0:
//   - rejects from < 0
//   - rejects from >= totalDurationSec
//   - clamps to > totalDurationSec down to totalDurationSec
//   - rejects to <= from
func ResolveClipRange(fromSec, toSec *float64, totalDurationSec float64) (*ClipRange, *ApiError) {
	if fromSec == nil && toSec == nil {
		return nil, nil
	}

	from := 0.0
	if fromSec != nil {
		if !isFinite(*fromSec) {
			return nil, NewApiError(400, "INVALID_CLIP_RANGE", `"fromSec" must be a finite number.`, nil)
		}
		if *fromSec < 0 {
			return nil, NewApiError(400, "INVALID_CLIP_RANGE", `"fromSec" must be >= 0.`, nil)
		}
		from = *fromSec
	}

	if totalDurationSec > 0 && isFinite(totalDurationSec) && from >= totalDurationSec {
		return nil, NewApiError(400, "INVALID_CLIP_RANGE", fmt.Sprintf(`"fromSec" (%.2fs) must be less than recording duration (%.2fs).`, from, totalDurationSec), nil)
	}

	to := totalDurationSec
	if toSec != nil {
		if !isFinite(*toSec) {
			return nil, NewApiError(400, "INVALID_CLIP_RANGE", `"toSec" must be a finite number.`, nil)
		}
		if *toSec <= 0 {
			return nil, NewApiError(400, "INVALID_CLIP_RANGE", `"toSec" must be greater than 0.`, nil)
		}
		to = *toSec
		if totalDurationSec > 0 && isFinite(totalDurationSec) && to > totalDurationSec {
			to = totalDurationSec
		}
	}

	if to <= 0 {
		return nil, NewApiError(400, "INVALID_CLIP_RANGE", `Could not determine recording end time; specify "toSec".`, nil)
	}
	if to <= from {
		return nil, NewApiError(400, "INVALID_CLIP_RANGE", fmt.Sprintf(`"toSec" (%.2fs) must be greater than "fromSec" (%.2fs).`, to, from), nil)
	}

	return &ClipRange{
		FromSec: roundToMillis(from),
		ToSec:   roundToMillis(to),
	}, nil
}

// ResolveFfprobeCommand finds ffprobe next to MOTE_FFMPEG_PATH or in PATH.
func ResolveFfprobeCommand() string {
	if explicit := strings.TrimSpace(os.Getenv("MOTE_FFMPEG_PATH")); explicit != "" {
		candidate := filepath.Join(filepath.Dir(explicit), "ffprobe")
		if isExecutableFile(candidate) {
			return candidate
		}
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, "ffprobe")
		if isExecutableFile(candidate) {
			return "ffprobe"
		}
	}
	return ""
}

// probeRecordingDurationSec returns the media duration via ffprobe, or 0 if unavailable.
func probeRecordingDurationSec(videoPath string) float64 {
	ffprobe := ResolveFfprobeCommand()
	if ffprobe == "" {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffprobe,
		"-v", "error",
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1",
		videoPath,
	)
	out, err := cmd.Output()
	if err != nil {
		return 0
	}
	dur, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil || !isFinite(dur) || dur <= 0 {
		return 0
	}
	return dur
}

// BuildRecordingTrimArgs builds ffmpeg arguments for accurate, web-playable H.264 trimming.
func BuildRecordingTrimArgs(inputPath, outputPath string, fromSec, durationSec float64) []string {
	return []string{
		"-hide_banner",
		"-loglevel", "error",
		"-y",
		"-fflags", "+discardcorrupt",
		"-ss", fmt.Sprintf("%.3f", fromSec),
		"-i", inputPath,
		"-t", fmt.Sprintf("%.3f", durationSec),
		"-fps_mode", "cfr",
		"-r", "30",
		"-c:v", "libx264",
		"-preset", "veryfast",
		"-crf", "23",
		"-pix_fmt", "yuv420p",
		"-an",
		"-avoid_negative_ts", "make_zero",
		"-movflags", "+faststart",
		outputPath,
	}
}

// BuildRecordingTrimVideoToolboxArgs builds hardware-accelerated macOS ffmpeg trim arguments.
func BuildRecordingTrimVideoToolboxArgs(inputPath, outputPath string, fromSec, durationSec float64, bitrate string) []string {
	if bitrate == "" {
		bitrate = "2500k"
	}
	return []string{
		"-hide_banner",
		"-loglevel", "error",
		"-y",
		"-fflags", "+discardcorrupt",
		"-ss", fmt.Sprintf("%.3f", fromSec),
		"-i", inputPath,
		"-t", fmt.Sprintf("%.3f", durationSec),
		"-fps_mode", "cfr",
		"-r", "30",
		"-c:v", "h264_videotoolbox",
		"-b:v", bitrate,
		"-pix_fmt", "yuv420p",
		"-an",
		"-avoid_negative_ts", "make_zero",
		"-movflags", "+faststart",
		outputPath,
	}
}

func trimRecordingVideoForOS(inputPath, outputPath string, clip ClipRange, resolution RecordingResolution, goos string) *ApiError {
	ffmpeg := ResolveFfmpegCommand()
	if ffmpeg == "" {
		return NewApiError(500, "FFMPEG_NOT_FOUND", "ffmpeg is required to trim recording video but was not found.", nil)
	}
	durationSec := clip.DurationSec()
	tmpPath := fmt.Sprintf("%s.%d.%s.tmp.mp4", outputPath, os.Getpid(), randomHex(4))
	bitrate := recordingHardwareBitrates[resolution]
	if goos == "darwin" {
		if _, ok := runFfmpegTranscodeAttempt(ffmpeg, BuildRecordingTrimVideoToolboxArgs(inputPath, tmpPath, clip.FromSec, durationSec, bitrate), tmpPath); ok {
			if err := os.Rename(tmpPath, outputPath); err != nil {
				_ = os.Remove(tmpPath)
				return NewApiError(500, "VIDEO_TRIM_FAILED", "Failed to save trimmed video: "+err.Error(), nil)
			}
			return nil
		}
	}
	if errMsg, ok := runFfmpegTranscodeAttempt(ffmpeg, BuildRecordingTrimArgs(inputPath, tmpPath, clip.FromSec, durationSec), tmpPath); !ok {
		return NewApiError(500, "VIDEO_TRIM_FAILED", strings.Replace(errMsg, "Failed to transcode recording video:", "Failed to trim recording video:", 1), nil)
	}
	if err := os.Rename(tmpPath, outputPath); err != nil {
		_ = os.Remove(tmpPath)
		return NewApiError(500, "VIDEO_TRIM_FAILED", "Failed to save trimmed video: "+err.Error(), nil)
	}
	return nil
}

// TrimMarkersJSON filters markers to [clip.FromSec, clip.ToSec) and rebases each
// marker's "t" (in seconds) relative to clip.FromSec while preserving all other fields.
func TrimMarkersJSON(data []byte, clip ClipRange) ([]byte, []json.RawMessage, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return []byte("[]"), []json.RawMessage{}, nil
	}
	var rawEntries []map[string]any
	if err := json.Unmarshal(trimmed, &rawEntries); err != nil {
		return nil, nil, err
	}
	kept := make([]json.RawMessage, 0, len(rawEntries))
	for _, item := range rawEntries {
		t, ok := item["t"].(float64)
		if !ok || !isFinite(t) {
			continue
		}
		if t < clip.FromSec || t >= clip.ToSec {
			continue
		}
		rebased := roundToMillis(t - clip.FromSec)
		if rebased < 0 {
			rebased = 0
		}
		item["t"] = rebased
		encoded, err := json.Marshal(item)
		if err != nil {
			return nil, nil, err
		}
		kept = append(kept, json.RawMessage(encoded))
	}
	out, err := json.Marshal(kept)
	if err != nil {
		return nil, nil, err
	}
	return out, kept, nil
}

// TrimVitalsJSON filters vitals samples (whose "t" is in ms) to [fromMs, toMs)
// and rebases each sample's "t" relative to fromMs.
func TrimVitalsJSON(data []byte, clip ClipRange) ([]byte, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return []byte("[]"), nil
	}
	var samples []VitalsSample
	if err := json.Unmarshal(trimmed, &samples); err != nil {
		return nil, err
	}
	fromMs := int64(math.Round(clip.FromSec * 1000))
	toMs := int64(math.Round(clip.ToSec * 1000))
	kept := make([]VitalsSample, 0, len(samples))
	for _, s := range samples {
		if s.T < fromMs || s.T >= toMs {
			continue
		}
		rebased := s
		rebased.T = s.T - fromMs
		if rebased.T < 0 {
			rebased.T = 0
		}
		kept = append(kept, rebased)
	}
	return json.Marshal(kept)
}

// TrimLogsNDJSON filters NDJSON log lines whose "ts" (RFC3339/ISO8601) falls within
// [recordedAt+fromSec, recordedAt+toSec) and rebases each line's "ts" back by fromSec.
func TrimLogsNDJSON(data []byte, recordedAtISO string, clip ClipRange) ([]byte, error) {
	origin, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(recordedAtISO))
	if err != nil {
		return nil, fmt.Errorf("invalid recording recordedAt timestamp %q: %w", recordedAtISO, err)
	}
	fromOffset := time.Duration(math.Round(clip.FromSec*1000)) * time.Millisecond
	toOffset := time.Duration(math.Round(clip.ToSec*1000)) * time.Millisecond
	winStart := origin.Add(fromOffset)
	winEnd := origin.Add(toOffset)

	var out bytes.Buffer
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var entry map[string]any
		if json.Unmarshal(line, &entry) != nil {
			continue
		}
		tsRaw, ok := entry["ts"].(string)
		if !ok || strings.TrimSpace(tsRaw) == "" {
			continue
		}
		ts, parseErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(tsRaw))
		if parseErr != nil {
			continue
		}
		if ts.Before(winStart) || !ts.Before(winEnd) {
			continue
		}
		entry["ts"] = isoTimeFromMillis(ts.Add(-fromOffset).UnixMilli())
		encoded, marshalErr := json.Marshal(entry)
		if marshalErr != nil {
			return nil, marshalErr
		}
		out.Write(encoded)
		out.WriteByte('\n')
	}
	if scanErr := scanner.Err(); scanErr != nil {
		return nil, scanErr
	}
	return out.Bytes(), nil
}
