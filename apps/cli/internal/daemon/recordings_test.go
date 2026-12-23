package daemon

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func seedTestRecording(t *testing.T, recordingsDir string, meta RecordingMeta, markers []RecordingMarker, video []byte, thumb []byte) {
	t.Helper()
	dir := filepath.Join(recordingsDir, meta.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	metaData, _ := json.MarshalIndent(meta, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, RecordingMetaFile), metaData, 0o644); err != nil {
		t.Fatal(err)
	}
	markerData, _ := json.MarshalIndent(markers, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, RecordingMarkersFile), markerData, 0o644); err != nil {
		t.Fatal(err)
	}
	if video != nil {
		if err := os.WriteFile(filepath.Join(dir, RecordingVideoFile), video, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if thumb != nil {
		if err := os.WriteFile(filepath.Join(dir, RecordingThumbFile), thumb, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBuildRecordingFfmpegArgs(t *testing.T) {
	copyArgs := BuildRecordingFfmpegArgs("/tmp/out.mp4", ResolutionOriginal, Fps60, "linux")
	wantCopy := []string{
		"-y", "-use_wallclock_as_timestamps", "1", "-f", "h264", "-i", "pipe:0",
		"-c:v", "copy", "-bsf:v", "filter_units=remove_types=9", "-video_track_timescale", "90000", "-movflags", "+faststart", "/tmp/out.mp4",
	}
	if !reflect.DeepEqual(copyArgs, wantCopy) {
		t.Fatalf("copy args = %#v want %#v", copyArgs, wantCopy)
	}
	for _, platform := range []string{"linux", "darwin"} {
		args := BuildRecordingFfmpegArgs("/tmp/out.mp4", ResolutionOriginal, Fps60, platform)
		if args[len(args)-1] != "/tmp/out.mp4" {
			t.Fatalf("output missing for %s: %#v", platform, args)
		}
		if args[indexOf(args, "-c:v")+1] != "copy" {
			t.Fatalf("original+60fps should copy on %s: %#v", platform, args)
		}
	}
	cases := []struct {
		platform string
		res      RecordingResolution
		fps      RecordingFps
	}{
		{"linux", Resolution540p, Fps24},
		{"linux", Resolution720p, Fps30},
		{"linux", Resolution1080p, Fps60},
		{"linux", ResolutionOriginal, Fps30},
		{"darwin", Resolution540p, Fps24},
		{"darwin", Resolution720p, Fps30},
		{"darwin", Resolution1080p, Fps60},
		{"darwin", ResolutionOriginal, Fps30},
	}
	for _, tc := range cases {
		args := BuildRecordingFfmpegArgs("/tmp/out.mp4", tc.res, tc.fps, tc.platform)
		if args[indexOf(args, "-use_wallclock_as_timestamps")+1] != "1" ||
			args[indexOf(args, "-f")+1] != "h264" ||
			args[indexOf(args, "-i")+1] != "pipe:0" ||
			args[indexOf(args, "-r")+1] != intString(int(tc.fps)) ||
			args[indexOf(args, "-movflags")+1] != "+faststart" {
			t.Fatalf("base args wrong for %#v: %#v", tc, args)
		}
		if indexOf(args, "-fflags") != -1 || indexOf(args, "+genpts") != -1 {
			t.Fatalf("unexpected fflags/genpts in %#v", args)
		}
		if tc.platform == "darwin" {
			if args[indexOf(args, "-c:v")+1] != "h264_videotoolbox" {
				t.Fatalf("darwin codec = %#v", args)
			}
			if indexOf(args, "-preset") != -1 || indexOf(args, "-crf") != -1 {
				t.Fatalf("darwin args had x264 flags: %#v", args)
			}
		} else {
			if args[indexOf(args, "-c:v")+1] != "libx264" ||
				args[indexOf(args, "-preset")+1] != "veryfast" ||
				args[indexOf(args, "-crf")+1] != "24" {
				t.Fatalf("linux x264 args = %#v", args)
			}
		}
		if tc.res != ResolutionOriginal {
			heights := map[RecordingResolution]string{
				Resolution540p:  "scale=-2:540",
				Resolution720p:  "scale=-2:720",
				Resolution1080p: "scale=-2:1080",
			}
			if args[indexOf(args, "-vf")+1] != heights[tc.res] {
				t.Fatalf("vf for %s = %#v", tc.res, args)
			}
		} else if indexOf(args, "-vf") != -1 {
			t.Fatalf("original should not have -vf: %#v", args)
		}
	}
	if FFMPEGFinalizeTimeoutMs < 30000 {
		t.Fatalf("FFMPEGFinalizeTimeoutMs = %d", FFMPEGFinalizeTimeoutMs)
	}
}

func indexOf(values []string, target string) int {
	for i, value := range values {
		if value == target {
			return i
		}
	}
	return -1
}

func intString(v int) string {
	if v == 0 {
		return "0"
	}
	digits := []byte{}
	for v > 0 {
		digits = append([]byte{byte('0' + v%10)}, digits...)
		v /= 10
	}
	return string(digits)
}

func TestActiveRecordingMarkerTimingAndFirstFrameSync(t *testing.T) {
	dir := t.TempDir()
	ffmpegScript := filepath.Join(dir, "fake-ffmpeg")
	script := "#!/bin/sh\nout=\"\"\nfor arg in \"$@\"; do out=\"$arg\"; done\ncat >/dev/null\nprintf \"FAKEVIDEO\" > \"$out\"\n"
	if err := os.WriteFile(ffmpegScript, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	recordingsDir := filepath.Join(dir, "recordings")
	now := int64(1_000_000)
	ffmpegCmd := ffmpegScript
	rec, err := StartActiveRecording(StartActiveRecordingOptions{
		RecordingsDir:       recordingsDir,
		ID:                  "rec_first_frame",
		SessionID:           "rec_first_frame",
		Name:                "marker-first-frame",
		Platform:            "ios",
		Device:              "iPhone 17 Pro",
		RetentionDays:       7,
		NowMs:               testInt64Ptr(1_000_000),
		FfmpegCommand:       &ffmpegCmd,
		RecordingResolution: Resolution720p,
		RecordingFps:        Fps30,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec.nowFn = func() int64 { return now }
	now = 1_000_400
	rec.AddMarker(RecordingMarkerDraft{Kind: "tap", Label: "before first frame", OK: true})
	now = 1_000_900
	rec.PushVideo([]byte{0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84})
	now = 1_001_400
	rec.AddMarker(RecordingMarkerDraft{Kind: "tap", Label: "after first frame", OK: true})
	now = 1_002_400
	meta, err := rec.Finalize()
	if err != nil {
		t.Fatal(err)
	}
	if meta.DurationSec != 1.5 {
		t.Fatalf("durationSec = %v want 1.5", meta.DurationSec)
	}
	if !meta.HasVideo || meta.MarkerCount != 2 {
		t.Fatalf("meta = %#v", meta)
	}
	markers := ReadRecordingMarkers(recordingsDir, "rec_first_frame")
	if len(markers) != 2 || markers[0].T != 0 || markers[1].T != 0.5 {
		t.Fatalf("markers = %#v", markers)
	}
	video, err := os.ReadFile(filepath.Join(recordingsDir, "rec_first_frame", RecordingVideoFile))
	if err != nil || string(video) != "FAKEVIDEO" {
		t.Fatalf("video = %q err=%v", video, err)
	}

	// Draft.At marker seconds.
	rec2, err := StartActiveRecording(StartActiveRecordingOptions{
		RecordingsDir: recordingsDir,
		ID:            "rec_marker_at",
		SessionID:     "rec_marker_at",
		Name:          "marker-at",
		Platform:      "ios",
		Device:        "iPhone 17 Pro",
		RetentionDays: 7,
		NowMs:         testInt64Ptr(1_000_000),
	})
	if err != nil {
		t.Fatal(err)
	}
	at := int64(1_000_250)
	rec2.AddMarker(RecordingMarkerDraft{Kind: "tap", Label: "tap 1, 2", OK: true, At: &at})
	if _, err := rec2.Finalize(); err != nil {
		t.Fatal(err)
	}
	markers2 := ReadRecordingMarkers(recordingsDir, "rec_marker_at")
	if len(markers2) != 1 || markers2[0].T != 0.25 {
		t.Fatalf("draft.At markers = %#v", markers2)
	}

	// Retention expiry from meta.json (7 days).
	meta2 := ReadRecordingMeta(recordingsDir, "rec_marker_at")
	if meta2 == nil || meta2.ExpiresAt == nil {
		t.Fatalf("meta2 = %#v", meta2)
	}
	recorded, _ := time.Parse(time.RFC3339Nano, meta2.RecordedAt)
	expires, _ := time.Parse(time.RFC3339Nano, *meta2.ExpiresAt)
	if expires.Sub(recorded) != 7*24*time.Hour {
		t.Fatalf("expires delta = %v", expires.Sub(recorded))
	}
}

func TestRecordingsHTTPEndpoints(t *testing.T) {
	recordingsDir := t.TempDir()
	oldMeta := RecordingMeta{
		ID: "rec_old", SessionID: "rec_old", Name: "old", Platform: "ios", Device: "iPhone 17 Pro",
		RecordedAt: "2026-01-01T00:00:00.000Z", DurationSec: 12, ExpiresAt: nil, MarkerCount: 1,
		HasVideo: false, HasThumbnail: false,
	}
	newMeta := RecordingMeta{
		ID: "rec_new", SessionID: "rec_new", Name: "new", Platform: "ios", Device: "iPhone 17 Pro",
		RecordedAt: "2026-02-01T00:00:00.000Z", DurationSec: 12, ExpiresAt: nil, MarkerCount: 0,
		HasVideo: true, HasThumbnail: true,
	}
	markers := []RecordingMarker{{T: 1.25, Kind: "tap", Label: "tap 10, 20", OK: true}}
	png := makeTestPNG(120, 200)
	seedTestRecording(t, recordingsDir, oldMeta, markers, nil, nil)
	seedTestRecording(t, recordingsDir, newMeta, nil, []byte("0123456789"), png)

	env := setupTestEnv(t, testServerOptions{configure: func(config *Config, fake *fakeRunner) {
		config.RecordingsDir = recordingsDir
	}})

	status, rawList := env.request("GET", "/api/recordings", nil)
	if status != 200 {
		t.Fatalf("list recordings = %d %s", status, rawList)
	}
	var list struct {
		Recordings []RecordingMeta `json:"recordings"`
	}
	if err := json.Unmarshal(rawList, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Recordings) != 2 || list.Recordings[0].ID != "rec_new" || list.Recordings[1].ID != "rec_old" {
		t.Fatalf("recordings order = %#v", list.Recordings)
	}

	status, detailRaw := env.request("GET", "/api/recordings/rec_old", nil)
	if status != 200 {
		t.Fatalf("detail = %d %s", status, detailRaw)
	}
	var detail struct {
		Recording RecordingMeta     `json:"recording"`
		Markers   []RecordingMarker `json:"markers"`
	}
	if err := json.Unmarshal(detailRaw, &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Recording.ID != "rec_old" || len(detail.Markers) != 1 || detail.Markers[0].T != 1.25 {
		t.Fatalf("detail = %#v", detail)
	}
	status, missingDetail := env.requestJSON("GET", "/api/recordings/rec_missing", nil)
	if status != 404 || missingDetail["code"] != "RECORDING_NOT_FOUND" {
		t.Fatalf("missing detail = %d %#v", status, missingDetail)
	}

	fetchVideo := func(rangeHeader string) (*http.Response, []byte) {
		req, _ := http.NewRequest("GET", env.server.URL+"/api/recordings/rec_new/video", nil)
		if rangeHeader != "" {
			req.Header.Set("Range", rangeHeader)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, body
	}
	fullResp, fullBody := fetchVideo("")
	if fullResp.StatusCode != 200 || fullResp.Header.Get("Content-Type") != "video/mp4" ||
		fullResp.Header.Get("Accept-Ranges") != "bytes" || string(fullBody) != "0123456789" {
		t.Fatalf("full video = %d headers=%v body=%q", fullResp.StatusCode, fullResp.Header, fullBody)
	}
	partialResp, partialBody := fetchVideo("bytes=2-5")
	if partialResp.StatusCode != 206 || partialResp.Header.Get("Content-Range") != "bytes 2-5/10" ||
		string(partialBody) != "2345" {
		t.Fatalf("partial video = %d headers=%v body=%q", partialResp.StatusCode, partialResp.Header, partialBody)
	}
	openResp, openBody := fetchVideo("bytes=7-")
	if openResp.StatusCode != 206 || string(openBody) != "789" {
		t.Fatalf("open-ended video = %d body=%q", openResp.StatusCode, openBody)
	}
	suffixResp, suffixBody := fetchVideo("bytes=-2")
	if suffixResp.StatusCode != 206 || string(suffixBody) != "89" {
		t.Fatalf("suffix video = %d body=%q", suffixResp.StatusCode, suffixBody)
	}
	invalidResp, _ := fetchVideo("bytes=50-60")
	if invalidResp.StatusCode != 416 || invalidResp.Header.Get("Content-Range") != "bytes */10" {
		t.Fatalf("invalid range = %d headers=%v", invalidResp.StatusCode, invalidResp.Header)
	}
	missingVideoResp, _ := http.Get(env.server.URL + "/api/recordings/rec_old/video")
	missingVideoResp.Body.Close()
	if missingVideoResp.StatusCode != 404 {
		t.Fatalf("missing video = %d", missingVideoResp.StatusCode)
	}
	thumbResp, err := http.Get(env.server.URL + "/api/recordings/rec_new/thumbnail")
	if err != nil {
		t.Fatal(err)
	}
	thumbBody, _ := io.ReadAll(thumbResp.Body)
	thumbResp.Body.Close()
	if thumbResp.StatusCode != 200 || thumbResp.Header.Get("Content-Type") != "image/png" || string(thumbBody) != string(png) {
		t.Fatalf("thumbnail = %d headers=%v", thumbResp.StatusCode, thumbResp.Header)
	}
	missingThumbResp, _ := http.Get(env.server.URL + "/api/recordings/rec_old/thumbnail")
	missingThumbResp.Body.Close()
	if missingThumbResp.StatusCode != 404 {
		t.Fatalf("missing thumb = %d", missingThumbResp.StatusCode)
	}
	status, deleted := env.requestJSON("DELETE", "/api/recordings/rec_new", nil)
	if status != 200 || deleted["ok"] != true {
		t.Fatalf("delete recording = %d %#v", status, deleted)
	}
	if _, err := os.Stat(filepath.Join(recordingsDir, "rec_new")); !os.IsNotExist(err) {
		t.Fatalf("recording dir still exists: %v", err)
	}
	status, deleteMissing := env.requestJSON("DELETE", "/api/recordings/rec_missing", nil)
	if status != 404 || deleteMissing["code"] != "RECORDING_NOT_FOUND" {
		t.Fatalf("delete missing = %d %#v", status, deleteMissing)
	}
}

func TestRecordingCleanupAndRetention(t *testing.T) {
	dir := t.TempDir()
	oldArtifact := filepath.Join(dir, "old.png")
	newArtifact := filepath.Join(dir, "new.png")
	if err := os.WriteFile(oldArtifact, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newArtifact, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	oldTime := now.Add(-10 * 24 * time.Hour)
	newTime := now.Add(-2 * 24 * time.Hour)
	_ = os.Chtimes(oldArtifact, oldTime, oldTime)
	_ = os.Chtimes(newArtifact, newTime, newTime)
	result := CleanupExpiredRecordings(CleanupRecordingsOptions{ArtifactsDir: dir, RetentionDays: 7, NowMs: now.UnixMilli()})
	if len(result.Removed) != 1 || result.Removed[0] != "old.png" || result.Failed != 0 {
		t.Fatalf("artifact cleanup = %#v", result)
	}
	if _, err := os.Stat(newArtifact); err != nil {
		t.Fatal("new artifact was removed")
	}

	recordingsDir := t.TempDir()
	nowMs := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	makeMeta := func(id string, expiresAt *string, recordedAt time.Time) RecordingMeta {
		return RecordingMeta{
			ID: id, SessionID: id, Name: id, Platform: "ios", Device: "iPhone",
			RecordedAt: recordedAt.UTC().Format(time.RFC3339Nano), ExpiresAt: expiresAt,
		}
	}
	expired := nowMs.Add(-24 * time.Hour).UTC().Format(time.RFC3339Nano)
	future := nowMs.Add(5 * 24 * time.Hour).UTC().Format(time.RFC3339Nano)
	seedTestRecording(t, recordingsDir, makeMeta("rec_expired", &expired, nowMs.Add(-40*24*time.Hour)), nil, nil, nil)
	seedTestRecording(t, recordingsDir, makeMeta("rec_fresh", &future, nowMs), nil, nil, nil)
	seedTestRecording(t, recordingsDir, makeMeta("rec_forever", nil, nowMs.Add(-1000*24*time.Hour)), nil, nil, nil)
	legacyDir := filepath.Join(recordingsDir, "rec_legacy")
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldDirTime := nowMs.Add(-30 * 24 * time.Hour)
	_ = os.Chtimes(legacyDir, oldDirTime, oldDirTime)
	for _, id := range []string{"rec_fresh", "rec_forever"} {
		p := filepath.Join(recordingsDir, id)
		_ = os.Chtimes(p, oldDirTime, oldDirTime)
	}
	clean := CleanupExpiredRecordings(CleanupRecordingsOptions{RecordingsDir: recordingsDir, RetentionDays: 7, NowMs: nowMs.UnixMilli()})
	if clean.Failed != 0 || len(clean.Removed) != 2 {
		t.Fatalf("recording cleanup = %#v", clean)
	}
	removed := map[string]bool{}
	for _, id := range clean.Removed {
		removed[id] = true
	}
	if !removed["rec_expired"] || !removed["rec_legacy"] {
		t.Fatalf("recording cleanup removed = %#v", clean.Removed)
	}
	if isDirectory(filepath.Join(recordingsDir, "rec_fresh")) == false || isDirectory(filepath.Join(recordingsDir, "rec_forever")) == false {
		t.Fatal("fresh/forever recordings were removed")
	}
	kept := CleanupExpiredRecordings(CleanupRecordingsOptions{RecordingsDir: recordingsDir, RetentionDays: 0, NowMs: nowMs.UnixMilli()})
	if len(kept.Removed) != 0 {
		t.Fatalf("retention=0 removed %#v", kept.Removed)
	}
}

func TestRecordingConfigOverrideAndSessionRecording(t *testing.T) {
	// Recording resolution/fps defaults apply to ActiveRecording via session config.
	dir := t.TempDir()
	artifactsDir := filepath.Join(dir, "artifacts")
	recordingsDir := filepath.Join(dir, "recordings")
	configDir := filepath.Join(dir, "config")
	env := setupTestEnv(t, testServerOptions{configure: func(config *Config, fake *fakeRunner) {
		config.ConfigDir = configDir
		config.ArtifactsDir = artifactsDir
		config.RecordingsDir = recordingsDir
	}})
	status, patched := env.requestJSON("PATCH", "/api/config", map[string]any{
		"recordingResolution": "1080p", "recordingFps": 24,
	})
	if status != 200 || patched["recordingResolution"] != "1080p" || patched["recordingFps"].(float64) != 24 {
		t.Fatalf("patch recording config = %d %#v", status, patched)
	}
	status, created := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "ios", "templateId": "iPhone 17 Pro", "name": "rec-test", "record": true,
	})
	if status != 201 || created["recording"] != true {
		t.Fatalf("create recording session = %d %#v", status, created)
	}
	sessionID := created["id"].(string)
	initialMeta := ReadRecordingMeta(recordingsDir, sessionID)
	if initialMeta == nil || !initialMeta.HasThumbnail {
		t.Fatalf("initial recording meta = %#v", initialMeta)
	}
	// Feed one H264 keyframe through the video hub recorder sink.
	callbacks := env.videoFactory.callbacksSnapshot()
	if len(callbacks) == 0 {
		t.Fatal("expected video source callbacks for recording session")
	}
	callbacks[0].OnConfig(VideoConfigMessage{Type: "config", Codec: VideoCodecH264, Width: 1206, Height: 2622})
	callbacks[0].OnH264AccessUnit(H264AccessUnit{Keyframe: true, Data: []byte{0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84}})
	// Ensure marker for action exists.
	status, _ = env.requestJSON("POST", "/api/sessions/"+sessionID+"/input", map[string]any{
		"_tag": "tap", "x": 0.5, "y": 0.5,
	})
	if status != 200 {
		t.Fatalf("recording tap = %d", status)
	}
	status, stopped := env.requestJSON("POST", "/api/sessions/"+sessionID+"/stop", map[string]any{})
	if status != 200 || stopped["status"] != "stopped" || stopped["recording"] != false {
		t.Fatalf("stop recording session = %d %#v", status, stopped)
	}
	meta := ReadRecordingMeta(recordingsDir, sessionID)
	if meta == nil || meta.MarkerCount < 1 || !meta.HasThumbnail {
		t.Fatalf("final meta = %#v", meta)
	}
	if meta.Name != "rec-test" || meta.SessionID != sessionID || meta.Platform != "ios" {
		t.Fatalf("final meta identity = %#v", meta)
	}
}

func TestConfigSettingsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"port":6080,"publicUrl":"https://sim.example.com"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	settings := HostConfig{
		MaxSessions:            8,
		RecordingRetentionDays: 14,
		RecordByDefault:        true,
		DefaultIdleTimeoutSec:  3600,
		RecordingResolution:    Resolution1080p,
		RecordingFps:           Fps60,
		WarmPoolSize:           2,
		WarmPoolDevices:        []string{"iPhone 17 Pro", " iPhone 16 "},
		PinnedDevices:          []string{"iPhone 17 Pro", " Pixel_8_API_36 ", "iPhone 17 Pro"},
		DeviceLabels:           map[string]string{"Pixel_8_API_36": " Pixel 8 ", " iPhone 17 Pro ": "Primary", "": "ignored"},
	}
	if err := WritePersistedHostSettings(dir, settings); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "config.json"))
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if raw["port"].(float64) != 6080 || raw["publicUrl"] != "https://sim.example.com" ||
		raw["maxSessions"].(float64) != 8 || raw["recordingRetentionDays"].(float64) != 14 ||
		raw["recordByDefault"] != true || raw["defaultIdleTimeoutSec"].(float64) != 3600 ||
		raw["recordingResolution"] != "1080p" || raw["recordingFps"].(float64) != 60 ||
		raw["warmPoolSize"].(float64) != 2 {
		t.Fatalf("persisted settings = %#v", raw)
	}
	if !reflect.DeepEqual(raw["warmPoolDevices"], []any{"iPhone 17 Pro", "iPhone 16"}) ||
		!reflect.DeepEqual(raw["pinnedDevices"], []any{"iPhone 17 Pro", "Pixel_8_API_36"}) {
		t.Fatalf("persisted lists = %#v %#v", raw["warmPoolDevices"], raw["pinnedDevices"])
	}
	loaded := ReadPersistedHostSettings(dir)
	if loaded["maxSessions"] != 8 || loaded["recordingResolution"] != Resolution1080p ||
		loaded["recordingFps"] != Fps60 || loaded["warmPoolSize"] != 2 {
		t.Fatalf("loaded settings = %#v", loaded)
	}
	// Malformed/clamped settings.
	badDir := t.TempDir()
	if got := ReadPersistedHostSettings(badDir); len(got) != 0 {
		t.Fatalf("missing dir settings = %#v", got)
	}
	_ = os.WriteFile(filepath.Join(badDir, "config.json"), []byte("{not json"), 0o600)
	if got := ReadPersistedHostSettings(badDir); len(got) != 0 {
		t.Fatalf("malformed settings = %#v", got)
	}
	_ = os.WriteFile(filepath.Join(badDir, "config.json"), []byte(`{"maxSessions":99,"recordingRetentionDays":-4,"recordByDefault":true,"defaultIdleTimeoutSec":0}`), 0o600)
	clamped := ReadPersistedHostSettings(badDir)
	if clamped["maxSessions"] != 16 || clamped["recordingRetentionDays"] != 0 || clamped["recordByDefault"] != true {
		t.Fatalf("clamped settings = %#v", clamped)
	}
	if _, exists := clamped["defaultIdleTimeoutSec"]; exists {
		t.Fatalf("zero idle timeout should be ignored: %#v", clamped)
	}
}

func TestCORSAndNoAuthDefaults(t *testing.T) {
	env := setupTestEnv(t)
	req, _ := http.NewRequest("OPTIONS", env.server.URL+"/api/sessions/abc/stop", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 204 || resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("default preflight = %d headers=%v", resp.StatusCode, resp.Header)
	}
	status, health := env.requestJSON("GET", "/api/health", nil)
	if status != 200 || health["status"] != "online" {
		t.Fatalf("zero-config health = %d %#v", status, health)
	}

	corsEnv := setupTestEnv(t, testServerOptions{configure: func(config *Config, fake *fakeRunner) {
		config.CorsOrigin = "https://mote.example.com"
	}})
	status, _ = corsEnv.request("GET", "/api/health", nil)
	if status != 200 {
		t.Fatalf("cors health = %d", status)
	}
	resp2, err := http.Get(corsEnv.server.URL + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.Header.Get("Access-Control-Allow-Origin") != "https://mote.example.com" {
		t.Fatalf("configured CORS header = %q", resp2.Header.Get("Access-Control-Allow-Origin"))
	}
}

func TestRecordingMarkerDurationMsSerializedAndPreservedOnTrim(t *testing.T) {
	recordingsDir := t.TempDir()
	now := int64(1000)
	ffmpegCmd := ""
	rec := NewActiveRecording(StartActiveRecordingOptions{
		RecordingsDir: recordingsDir,
		ID:            "rec_duration_ms",
		SessionID:     "rec_duration_ms",
		Name:          "duration-test",
		Platform:      "ios",
		Device:        "iPhone 17 Pro",
		NowMs:         &now,
		FfmpegCommand: &ffmpegCmd,
	})
	rec.nowFn = func() int64 { return now }
	if err := rec.Initialize(); err != nil {
		t.Fatal(err)
	}

	at1 := int64(2500)
	dur1 := int64(420)
	rec.AddMarker(RecordingMarkerDraft{Kind: "tap", Label: "tap @e1", OK: true, DurationMs: &dur1, At: &at1})

	at2 := int64(4000)
	rec.AddMarker(RecordingMarkerDraft{Kind: "mark", Label: "checkpoint", OK: true, At: &at2})

	rawPath := RecordingFilePath(recordingsDir, "rec_duration_ms", RecordingMarkersFile)
	rawBytes, err := os.ReadFile(rawPath)
	if err != nil {
		t.Fatal(err)
	}
	var raw []map[string]any
	if err := json.Unmarshal(rawBytes, &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw) != 2 {
		t.Fatalf("expected 2 markers, got %d", len(raw))
	}
	if got, ok := raw[0]["durationMs"].(float64); !ok || int64(got) != 420 {
		t.Fatalf("marker[0].durationMs = %#v, want 420", raw[0]["durationMs"])
	}
	if _, exists := raw[1]["durationMs"]; exists {
		t.Fatalf("marker[1] should omit nil durationMs, got %#v", raw[1]["durationMs"])
	}

	parsed := ReadRecordingMarkers(recordingsDir, "rec_duration_ms")
	if len(parsed) != 2 || parsed[0].DurationMs == nil || *parsed[0].DurationMs != 420 || parsed[1].DurationMs != nil {
		t.Fatalf("ReadRecordingMarkers = %#v", parsed)
	}

	trimmedRaw, kept, err := TrimMarkersJSON(rawBytes, ClipRange{FromSec: 1.0, ToSec: 2.5})
	if err != nil {
		t.Fatalf("TrimMarkersJSON failed: %v", err)
	}
	if len(kept) != 1 {
		t.Fatalf("expected 1 kept marker, got %d (%s)", len(kept), string(trimmedRaw))
	}
	trimmed := parseRecordingMarkers(trimmedRaw)
	if len(trimmed) != 1 || trimmed[0].T != 0.5 || trimmed[0].DurationMs == nil || *trimmed[0].DurationMs != 420 {
		t.Fatalf("trimmed markers = %#v (raw=%s)", trimmed, string(trimmedRaw))
	}
}

var _ = strings.TrimSpace
