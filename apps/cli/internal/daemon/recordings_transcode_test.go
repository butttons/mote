package daemon

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func seedTranscodeTestRecording(t *testing.T, recordingsDir, id string, video []byte) string {
	t.Helper()
	meta := RecordingMeta{
		ID: id, SessionID: id, Name: id, Platform: "ios", Device: "iPhone 17 Pro",
		RecordedAt: "2026-03-01T00:00:00.000Z", DurationSec: 3,
		HasVideo: len(video) > 0,
	}
	seedTestRecording(t, recordingsDir, meta, nil, video, nil)
	return filepath.Join(recordingsDir, id)
}

func writeFakeTranscodeFfmpeg(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func fetchTestRecordingVideo(t *testing.T, url, rangeHeader string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return resp, body
}

func countNonEmptyLines(data []byte) int {
	count := 0
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	return count
}

func TestRecordingVideoTranscodeValidationAndOriginal(t *testing.T) {
	recordingsDir := t.TempDir()
	recDir := seedTranscodeTestRecording(t, recordingsDir, "rec_query", []byte("raw-video-bytes"))
	env := setupTestEnv(t, testServerOptions{configure: func(config *Config, fake *fakeRunner) {
		config.RecordingsDir = recordingsDir
	}})

	for _, raw := range []string{"4k", "360p", "1080", "high", "720P?"} {
		status, body := env.requestJSON("GET", "/api/recordings/rec_query/video?res="+raw, nil)
		if status != 400 || body["code"] != "INVALID_REQUEST" {
			t.Fatalf("res=%s => %d %#v", raw, status, body)
		}
	}

	for _, query := range []string{"", "?res=", "?res=original"} {
		resp, body := fetchTestRecordingVideo(t, env.server.URL+"/api/recordings/rec_query/video"+query, "")
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "video/mp4" ||
			resp.Header.Get("Accept-Ranges") != "bytes" || string(body) != "raw-video-bytes" {
			t.Fatalf("query %q => %d headers=%v body=%q", query, resp.StatusCode, resp.Header, body)
		}
	}
	entries, err := os.ReadDir(recDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "video-") {
			t.Fatalf("unexpected transcoded file %s", entry.Name())
		}
	}

	missingDir := seedTranscodeTestRecording(t, recordingsDir, "rec_no_video", nil)
	if _, err := os.Stat(missingDir); err != nil {
		t.Fatal(err)
	}
	status, missing := env.requestJSON("GET", "/api/recordings/rec_no_video/video?res=720p", nil)
	if status != 404 || missing["code"] != "RECORDING_VIDEO_NOT_FOUND" {
		t.Fatalf("missing source video => %d %#v", status, missing)
	}
}

func TestRecordingVideoTranscodeCacheAndRange(t *testing.T) {
	const transcodedBody = "TRANSCODED-720P-VIDEO"
	toolDir := t.TempDir()
	ffmpeg := writeFakeTranscodeFfmpeg(t, toolDir, "fake-ffmpeg", `printf '%s\n' "$@" >> "$0.calls"
out=""
for arg in "$@"; do out="$arg"; done
printf 'TRANSCODED-720P-VIDEO' > "$out"
`)
	t.Setenv("MOTE_FFMPEG_PATH", ffmpeg)

	recordingsDir := t.TempDir()
	recDir := seedTranscodeTestRecording(t, recordingsDir, "rec_cache", []byte("RAW-VIDEO"))
	env := setupTestEnv(t, testServerOptions{configure: func(config *Config, fake *fakeRunner) {
		config.RecordingsDir = recordingsDir
	}})

	videoURL := env.server.URL + "/api/recordings/rec_cache/video?res=720p"
	resp, body := fetchTestRecordingVideo(t, videoURL, "")
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "video/mp4" ||
		resp.Header.Get("Accept-Ranges") != "bytes" ||
		resp.Header.Get("Cache-Control") != "private, max-age=3600" ||
		string(body) != transcodedBody {
		t.Fatalf("transcoded video = %d headers=%v body=%q", resp.StatusCode, resp.Header, body)
	}

	callsRaw, err := os.ReadFile(ffmpeg + ".calls")
	if err != nil {
		t.Fatalf("read ffmpeg args: %v", err)
	}
	args := strings.Split(strings.TrimRight(string(callsRaw), "\n"), "\n")
	wantPrefix := []string{
		"-hide_banner",
		"-loglevel", "error",
		"-y",
		"-fflags", "+discardcorrupt",
		"-i", filepath.Join(recDir, RecordingVideoFile),
		"-vf", "scale=-2:720",
		"-fps_mode", "cfr",
		"-r", "30",
	}
	if runtime.GOOS == "darwin" {
		wantPrefix = append(wantPrefix, "-c:v", "h264_videotoolbox", "-b:v", "1500k")
	} else {
		wantPrefix = append(wantPrefix, "-c:v", "libx264", "-preset", "veryfast", "-crf", "23")
	}
	wantPrefix = append(wantPrefix,
		"-pix_fmt", "yuv420p",
		"-an",
		"-movflags", "+faststart",
	)
	if len(args) != len(wantPrefix)+1 {
		t.Fatalf("ffmpeg args = %#v", args)
	}
	for i, want := range wantPrefix {
		if args[i] != want {
			t.Fatalf("ffmpeg arg %d = %q want %q (all=%#v)", i, args[i], want, args)
		}
	}
	cachedPath := filepath.Join(recDir, "video-720p.mp4")
	if args[len(args)-1] == cachedPath || !strings.HasPrefix(args[len(args)-1], cachedPath) ||
		!strings.HasSuffix(args[len(args)-1], ".tmp.mp4") {
		t.Fatalf("ffmpeg temp output = %q (cached=%q)", args[len(args)-1], cachedPath)
	}
	if cached, err := os.ReadFile(cachedPath); err != nil || string(cached) != transcodedBody {
		t.Fatalf("cached file = %q err=%v", cached, err)
	}
	entries, err := os.ReadDir(recDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp.") {
			t.Fatalf("leftover temp file %s", entry.Name())
		}
	}

	partialResp, partialBody := fetchTestRecordingVideo(t, videoURL, "bytes=0-3")
	if partialResp.StatusCode != 206 || partialResp.Header.Get("Content-Range") != "bytes 0-3/21" ||
		string(partialBody) != "TRAN" {
		t.Fatalf("range video = %d headers=%v body=%q", partialResp.StatusCode, partialResp.Header, partialBody)
	}
	suffixResp, suffixBody := fetchTestRecordingVideo(t, videoURL, "bytes=-5")
	if suffixResp.StatusCode != 206 || suffixResp.Header.Get("Content-Range") != "bytes 16-20/21" ||
		string(suffixBody) != "VIDEO" {
		t.Fatalf("suffix range video = %d headers=%v body=%q", suffixResp.StatusCode, suffixResp.Header, suffixBody)
	}
	secondResp, secondBody := fetchTestRecordingVideo(t, videoURL, "")
	if secondResp.StatusCode != 200 || string(secondBody) != transcodedBody {
		t.Fatalf("second video = %d body=%q", secondResp.StatusCode, secondBody)
	}
	callsAfter, err := os.ReadFile(ffmpeg + ".calls")
	if err != nil {
		t.Fatal(err)
	}
	if string(callsAfter) != string(callsRaw) {
		t.Fatalf("ffmpeg re-ran after cache creation: before=%q after=%q", callsRaw, callsAfter)
	}
}

func TestRecordingVideoTranscodeCacheHitSkipsFfmpeg(t *testing.T) {
	toolDir := t.TempDir()
	ffmpeg := writeFakeTranscodeFfmpeg(t, toolDir, "unexpected-ffmpeg", `printf 'CALL\n' >> "$0.calls"
exit 1
`)
	t.Setenv("MOTE_FFMPEG_PATH", ffmpeg)

	recordingsDir := t.TempDir()
	recDir := seedTranscodeTestRecording(t, recordingsDir, "rec_precached", []byte("RAW-VIDEO"))
	if err := os.WriteFile(filepath.Join(recDir, "video-540p.mp4"), []byte("CACHED-540-VIDEO"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := setupTestEnv(t, testServerOptions{configure: func(config *Config, fake *fakeRunner) {
		config.RecordingsDir = recordingsDir
	}})

	resp, body := fetchTestRecordingVideo(t, env.server.URL+"/api/recordings/rec_precached/video?res=540p", "")
	if resp.StatusCode != 200 || string(body) != "CACHED-540-VIDEO" {
		t.Fatalf("cached video = %d body=%q", resp.StatusCode, body)
	}
	partialResp, partialBody := fetchTestRecordingVideo(t, env.server.URL+"/api/recordings/rec_precached/video?res=540p", "bytes=7-9")
	if partialResp.StatusCode != 206 || string(partialBody) != "540" {
		t.Fatalf("cached range video = %d body=%q", partialResp.StatusCode, partialBody)
	}
	if _, err := os.Stat(ffmpeg + ".calls"); !os.IsNotExist(err) {
		t.Fatalf("ffmpeg was invoked on cache hit (stat err=%v)", err)
	}
}

func TestRecordingVideoTranscodeSingleflightDedupe(t *testing.T) {
	toolDir := t.TempDir()
	ffmpeg := writeFakeTranscodeFfmpeg(t, toolDir, "slow-ffmpeg", `printf 'CALL\n' >> "$0.calls"
sleep 1
out=""
for arg in "$@"; do out="$arg"; done
printf 'SINGLEFLIGHT-1080' > "$out"
`)
	t.Setenv("MOTE_FFMPEG_PATH", ffmpeg)

	recordingsDir := t.TempDir()
	seedTranscodeTestRecording(t, recordingsDir, "rec_race", []byte("RAW-VIDEO"))
	env := setupTestEnv(t, testServerOptions{configure: func(config *Config, fake *fakeRunner) {
		config.RecordingsDir = recordingsDir
	}})

	const workers = 4
	ready := make(chan struct{}, workers)
	start := make(chan struct{})
	type result struct {
		status int
		header http.Header
		body   string
		err    error
	}
	results := make(chan result, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ready <- struct{}{}
			<-start
			req, err := http.NewRequest("GET", env.server.URL+"/api/recordings/rec_race/video?res=1080p", nil)
			if err != nil {
				results <- result{err: err}
				return
			}
			req.Header.Set("Range", "bytes=0-3")
			resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
			if err != nil {
				results <- result{err: err}
				return
			}
			body, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			results <- result{status: resp.StatusCode, header: resp.Header, body: string(body), err: readErr}
		}()
	}
	for i := 0; i < workers; i++ {
		<-ready
	}
	close(start)
	wg.Wait()
	close(results)
	for res := range results {
		if res.err != nil {
			t.Fatalf("concurrent request failed: %v", res.err)
		}
		if res.status != 206 || res.body != "SING" || res.header.Get("Content-Range") != "bytes 0-3/17" {
			t.Fatalf("concurrent response = %d headers=%v body=%q", res.status, res.header, res.body)
		}
	}

	callsRaw, err := os.ReadFile(ffmpeg + ".calls")
	if err != nil {
		t.Fatalf("read ffmpeg calls: %v", err)
	}
	if calls := countNonEmptyLines(callsRaw); calls != 1 {
		t.Fatalf("ffmpeg invocation count = %d want 1 (calls=%q)", calls, callsRaw)
	}
	cached, err := os.ReadFile(filepath.Join(recordingsDir, "rec_race", "video-1080p.mp4"))
	if err != nil || string(cached) != "SINGLEFLIGHT-1080" {
		t.Fatalf("cached race video = %q err=%v", cached, err)
	}
}

func TestRecordingVideoTranscodeFallbackErrors(t *testing.T) {
	recordingsDir := t.TempDir()
	recDir := seedTranscodeTestRecording(t, recordingsDir, "rec_fail", []byte("RAW-VIDEO"))
	env := setupTestEnv(t, testServerOptions{configure: func(config *Config, fake *fakeRunner) {
		config.RecordingsDir = recordingsDir
	}})

	t.Setenv("MOTE_FFMPEG_PATH", filepath.Join(t.TempDir(), "missing-ffmpeg"))
	status, body := env.requestJSON("GET", "/api/recordings/rec_fail/video?res=720p", nil)
	if status != 500 || body["code"] != "FFMPEG_NOT_FOUND" || body["error"] == "" {
		t.Fatalf("missing ffmpeg => %d %#v", status, body)
	}
	if _, err := os.Stat(filepath.Join(recDir, "video-720p.mp4")); !os.IsNotExist(err) {
		t.Fatalf("cache file should not exist after missing ffmpeg (err=%v)", err)
	}

	toolDir := t.TempDir()
	failing := writeFakeTranscodeFfmpeg(t, toolDir, "failing-ffmpeg", `echo "boom transcode failure" >&2
exit 7
`)
	t.Setenv("MOTE_FFMPEG_PATH", failing)
	status, body = env.requestJSON("GET", "/api/recordings/rec_fail/video?res=540p", nil)
	message, _ := body["error"].(string)
	if status != 500 || body["code"] != "VIDEO_TRANSCODE_FAILED" || !strings.Contains(message, "boom transcode failure") {
		t.Fatalf("failing ffmpeg => %d %#v", status, body)
	}
	if _, err := os.Stat(filepath.Join(recDir, "video-540p.mp4")); !os.IsNotExist(err) {
		t.Fatalf("cache file should not exist after failed ffmpeg (err=%v)", err)
	}
	entries, err := os.ReadDir(recDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp.") {
			t.Fatalf("leftover temp file %s", entry.Name())
		}
	}

	// Failed transcodes are not cached; a missing cache entry still serves clean JSON errors.
	var parsed map[string]any
	status, raw := env.request("GET", "/api/recordings/rec_fail/video?res=1080p", nil)
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("decode error response: %v body=%s", err, raw)
	}
	if status != 500 || parsed["code"] != "VIDEO_TRANSCODE_FAILED" {
		t.Fatalf("failing ffmpeg 1080p => %d %#v", status, parsed)
	}
}
