package daemon

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadConfigCloudFieldsFromEnvAndConfig(t *testing.T) {
	home := t.TempDir()
	configDir := filepath.Join(home, ".config", "mote")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "config.json"), []byte(`{
  "cloudUrl": "https://cloud.config.example/",
  "cloudToken": "config-token"
}`), 0o600); err != nil {
		t.Fatal(err)
	}
	getenv := func(key string) string {
		switch key {
		case "HOME":
			return home
		case "MOTE_CONFIG_DIR":
			return configDir
		}
		return ""
	}
	config := LoadConfig(getenv)
	if config.CloudURL != "https://cloud.config.example/" || config.CloudToken != "config-token" {
		t.Fatalf("persisted cloud config = %q / %q", config.CloudURL, config.CloudToken)
	}
	if !config.CloudShareConfigured() {
		t.Fatal("expected CloudShareConfigured true from config.json")
	}

	envConfig := LoadConfig(func(key string) string {
		switch key {
		case "HOME":
			return home
		case "MOTE_CONFIG_DIR":
			return configDir
		case "MOTE_CLOUD_URL":
			return "https://cloud.env.example"
		case "MOTE_CLOUD_TOKEN":
			return "env-token"
		}
		return ""
	})
	if envConfig.CloudURL != "https://cloud.env.example" || envConfig.CloudToken != "env-token" {
		t.Fatalf("env cloud config = %q / %q", envConfig.CloudURL, envConfig.CloudToken)
	}

	// Also support the ~/.mote/config.json path used by other Mote CLI config.
	home2 := t.TempDir()
	moteDir := filepath.Join(home2, ".mote")
	if err := os.MkdirAll(moteDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(moteDir, "config.json"), []byte(`{"cloudUrl":"https://cloud.dotmote.example","cloudToken":"dot-token"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	dotConfig := LoadConfig(func(key string) string {
		if key == "HOME" {
			return home2
		}
		if key == "MOTE_CONFIG_DIR" {
			return filepath.Join(home2, ".config", "mote")
		}
		return ""
	})
	if dotConfig.CloudURL != "https://cloud.dotmote.example" || dotConfig.CloudToken != "dot-token" {
		t.Fatalf("~/.mote cloud config = %q / %q", dotConfig.CloudURL, dotConfig.CloudToken)
	}

	if (&Config{CloudURL: "x", CloudToken: ""}).CloudShareConfigured() {
		t.Fatal("cloud share requires both URL and token")
	}
}

func TestHealthAdvertisesCloudShareCapability(t *testing.T) {
	env := setupTestEnv(t, testServerOptions{configure: func(config *Config, fake *fakeRunner) {
		config.CloudURL = ""
		config.CloudToken = ""
	}})
	status, health := env.requestJSON("GET", "/api/health", nil)
	if status != 200 {
		t.Fatalf("health status = %d", status)
	}
	caps := health["capabilities"].(map[string]any)
	if caps["cloudShare"] != false {
		t.Fatalf("cloudShare before config = %#v", caps["cloudShare"])
	}

	env.config.CloudURL = "https://cloud.example"
	env.config.CloudToken = "cloud-token"
	status, health = env.requestJSON("GET", "/api/health", nil)
	if status != 200 {
		t.Fatalf("health status = %d", status)
	}
	caps = health["capabilities"].(map[string]any)
	if caps["cloudShare"] != true {
		t.Fatalf("cloudShare after config = %#v", caps["cloudShare"])
	}
}

type capturedCloudUpload struct {
	auth        string
	contentType string
	videoName   string
	videoType   string
	video       []byte
	markers     string
	metadata    map[string]any
	thumbName   string
	thumbType   string
	thumb       []byte
	artifacts   []struct {
		name        string
		contentType string
		data        []byte
	}
}

func readMultipartPart(t *testing.T, header map[string][]string) (string, string) {
	t.Helper()
	cd := ""
	if values := header["Content-Disposition"]; len(values) > 0 {
		cd = values[0]
	}
	name := ""
	idx := strings.Index(cd, "name=\"")
	if idx >= 0 {
		rest := cd[idx+len("name=\""):]
		if end := strings.IndexByte(rest, '"'); end >= 0 {
			name = rest[:end]
		}
	}
	ct := ""
	if values := header["Content-Type"]; len(values) > 0 {
		ct = values[0]
	}
	return name, ct
}

func TestShareRecordingUploadsFormAndReturnsCloudURL(t *testing.T) {
	var upload capturedCloudUpload
	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/replays" {
			t.Errorf("cloud request = %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		upload.auth = r.Header.Get("Authorization")
		upload.contentType = r.Header.Get("Content-Type")
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			t.Errorf("ParseMultipartForm: %v", err)
			w.WriteHeader(400)
			return
		}
		if file, header, err := r.FormFile("video"); err == nil {
			defer file.Close()
			upload.videoName = header.Filename
			upload.videoType = header.Header.Get("Content-Type")
			upload.video, _ = io.ReadAll(file)
		}
		upload.markers = r.FormValue("markers")
		_ = json.Unmarshal([]byte(r.FormValue("metadata")), &upload.metadata)
		if file, header, err := r.FormFile("thumb"); err == nil {
			defer file.Close()
			upload.thumbName = header.Filename
			upload.thumbType = header.Header.Get("Content-Type")
			upload.thumb, _ = io.ReadAll(file)
		}
		for _, fileHeader := range r.MultipartForm.File["artifact"] {
			file, err := fileHeader.Open()
			if err != nil {
				continue
			}
			data, _ := io.ReadAll(file)
			_ = file.Close()
			upload.artifacts = append(upload.artifacts, struct {
				name        string
				contentType string
				data        []byte
			}{name: fileHeader.Filename, contentType: fileHeader.Header.Get("Content-Type"), data: data})
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"id":"cloud-replay-123","shareUrl":"https://cloud.example/r/cloud-replay-123","expiresAt":"2027-01-01T00:00:00.000Z"}`))
	}))
	defer cloudSrv.Close()

	env := setupTestEnv(t, testServerOptions{configure: func(config *Config, fake *fakeRunner) {
		config.CloudURL = cloudSrv.URL
		config.CloudToken = "secret-cloud-token"
	}})

	recDir := env.config.RecordingsDir
	artifactsDir := env.config.ArtifactsDir
	if err := os.MkdirAll(artifactsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(recDir, "rec_share"), 0o755); err != nil {
		t.Fatal(err)
	}
	artA := []byte("\x89PNG\r\n\x1a\na")
	artC := []byte("\x89PNG\r\n\x1a\nc")
	if err := os.WriteFile(filepath.Join(artifactsDir, "shot-a.png"), artA, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recDir, "rec_share", "shot-c.png"), artC, 0o644); err != nil {
		t.Fatal(err)
	}
	meta := RecordingMeta{
		ID:           "rec_share",
		SessionID:    "rec_share",
		Name:         "Share Demo",
		Platform:     "android",
		Device:       "Pixel 8",
		Agent:        "codex",
		RecordedAt:   "2026-12-18T09:00:00.000Z",
		DurationSec:  12.5,
		MarkerCount:  4,
		HasVideo:     true,
		HasThumbnail: true,
	}
	markers := []RecordingMarker{
		{T: 1.0, Kind: "screenshot", Label: "shot", OK: true, Artifact: "shot-a.png"},
		{T: 2.0, Kind: "screenshot", Label: "dupe", OK: true, Artifact: "shot-a.png"},
		{T: 3.0, Kind: "screenshot", Label: "missing", OK: true, Artifact: "missing.png"},
		{T: 4.0, Kind: "screenshot", Label: "url ref", OK: true, Artifact: "/api/artifacts/shot-c.png?t=4"},
	}
	video := []byte("fake-mp4-video")
	thumb := []byte("\x89PNG\r\n\x1a\nthumb")
	seedTestRecording(t, recDir, meta, markers, video, thumb)

	status, body := env.requestJSON("POST", "/api/recordings/rec_share/share", map[string]any{})
	if status != 200 || body["ok"] != true || body["id"] != "cloud-replay-123" ||
		body["url"] != "https://cloud.example/r/cloud-replay-123" {
		t.Fatalf("share response = %d %#v", status, body)
	}
	if upload.auth != "Bearer secret-cloud-token" {
		t.Fatalf("cloud auth = %q", upload.auth)
	}
	if !strings.HasPrefix(upload.contentType, "multipart/form-data; boundary=") {
		t.Fatalf("cloud content type = %q", upload.contentType)
	}
	if upload.videoName != "video.mp4" || upload.videoType != "video/mp4" || string(upload.video) != string(video) {
		t.Fatalf("uploaded video = name=%q type=%q data=%q", upload.videoName, upload.videoType, upload.video)
	}
	var uploadedMarkers []map[string]any
	if err := json.Unmarshal([]byte(upload.markers), &uploadedMarkers); err != nil || len(uploadedMarkers) != 4 {
		t.Fatalf("uploaded markers = %q err=%v", upload.markers, err)
	}
	if uploadedMarkers[0]["artifact"] != "shot-a.png" {
		t.Fatalf("marker artifact not preserved: %#v", uploadedMarkers[0])
	}
	if upload.metadata["name"] != "Share Demo" || upload.metadata["platform"] != "android" ||
		upload.metadata["device"] != "Pixel 8" || upload.metadata["agent"] != "codex" ||
		upload.metadata["durationSec"] != 12.5 || upload.metadata["markerCount"] != float64(4) ||
		upload.metadata["sessionId"] != "rec_share" || upload.metadata["visibility"] != "unlisted" {
		t.Fatalf("uploaded metadata = %#v", upload.metadata)
	}
	if upload.thumbName != "thumb.jpg" || upload.thumbType != "image/png" || string(upload.thumb) != string(thumb) {
		t.Fatalf("uploaded thumb = name=%q type=%q data=%q", upload.thumbName, upload.thumbType, upload.thumb)
	}
	if len(upload.artifacts) != 2 {
		t.Fatalf("uploaded artifacts = %#v", upload.artifacts)
	}
	if upload.artifacts[0].name != "shot-a.png" || upload.artifacts[0].contentType != "image/png" || string(upload.artifacts[0].data) != string(artA) {
		t.Fatalf("artifact 0 = %#v", upload.artifacts[0])
	}
	if upload.artifacts[1].name != "shot-c.png" || upload.artifacts[1].contentType != "image/png" || string(upload.artifacts[1].data) != string(artC) {
		t.Fatalf("artifact 1 = %#v", upload.artifacts[1])
	}
}

func TestShareRecordingMissingURLAndErrors(t *testing.T) {
	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"id":"cloud-only-id"}`))
	}))
	defer cloudSrv.Close()

	env := setupTestEnv(t, testServerOptions{configure: func(config *Config, fake *fakeRunner) {
		config.CloudURL = ""
		config.CloudToken = ""
	}})
	recDir := env.config.RecordingsDir
	seedTestRecording(t, recDir, RecordingMeta{
		ID:          "rec_url",
		SessionID:   "rec_url",
		Name:        "Fallback URL",
		Platform:    "ios",
		RecordedAt:  "2026-12-18T09:00:00.000Z",
		DurationSec: 2,
		HasVideo:    true,
	}, nil, []byte("video-bytes"), nil)

	status, body := env.requestJSON("POST", "/api/recordings/rec_url/share", map[string]any{})
	if status != 400 || body["code"] != "CLOUD_NOT_CONFIGURED" {
		t.Fatalf("unconfigured share = %d %#v", status, body)
	}

	env.config.CloudURL = cloudSrv.URL + "/"
	env.config.CloudToken = "token"
	status, body = env.requestJSON("POST", "/api/recordings/missing/share", map[string]any{})
	if status != 404 || body["code"] != "RECORDING_NOT_FOUND" {
		t.Fatalf("missing share = %d %#v", status, body)
	}
	status, body = env.requestJSON("POST", "/api/recordings/rec_url/share", map[string]any{})
	if status != 502 || body["code"] != "CLOUD_UPLOAD_FAILED" {
		t.Fatalf("share without shareUrl = %d %#v", status, body)
	}

	// Missing video returns a clear error.
	if err := os.Remove(filepath.Join(recDir, "rec_url", RecordingVideoFile)); err != nil {
		t.Fatal(err)
	}
	status, body = env.requestJSON("POST", "/api/recordings/rec_url/share", map[string]any{})
	if status != 404 || body["code"] != "RECORDING_VIDEO_NOT_FOUND" {
		t.Fatalf("missing video share = %d %#v", status, body)
	}
}

func TestResolveClipRange(t *testing.T) {
	f := func(v float64) *float64 { return &v }

	if clip, err := ResolveClipRange(nil, nil, 60); clip != nil || err != nil {
		t.Fatalf("nil bounds = %#v %#v, want nil nil", clip, err)
	}

	clip, err := ResolveClipRange(f(10), f(25), 60)
	if err != nil || clip == nil || clip.FromSec != 10 || clip.ToSec != 25 || clip.DurationSec() != 15 {
		t.Fatalf("valid range = %#v err=%#v", clip, err)
	}

	// Only fromSec defaults toSec to total duration.
	clip, err = ResolveClipRange(f(12.5), nil, 60)
	if err != nil || clip == nil || clip.FromSec != 12.5 || clip.ToSec != 60 {
		t.Fatalf("from-only = %#v err=%#v", clip, err)
	}

	// Only toSec defaults fromSec to 0.
	clip, err = ResolveClipRange(nil, f(20), 60)
	if err != nil || clip == nil || clip.FromSec != 0 || clip.ToSec != 20 {
		t.Fatalf("to-only = %#v err=%#v", clip, err)
	}

	// Clamps toSec > duration down to duration.
	clip, err = ResolveClipRange(f(40), f(999), 60)
	if err != nil || clip == nil || clip.FromSec != 40 || clip.ToSec != 60 {
		t.Fatalf("clamped toSec = %#v err=%#v", clip, err)
	}

	invalid := []struct {
		name     string
		from, to *float64
		duration float64
	}{
		{"negative from", f(-1), f(10), 60},
		{"zero to", f(0), f(0), 60},
		{"negative to", f(0), f(-5), 60},
		{"to equals from", f(10), f(10), 60},
		{"to less than from", f(20), f(10), 60},
		{"from equals duration", f(60), f(70), 60},
		{"from exceeds duration", f(90), f(100), 60},
		{"from only with zero duration", f(10), nil, 0},
		{"NaN from", f(math.NaN()), f(10), 60},
		{"Inf to", f(0), f(math.Inf(1)), 60},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if got, apiErr := ResolveClipRange(tc.from, tc.to, tc.duration); apiErr == nil || got != nil {
				t.Fatalf("ResolveClipRange(%v, %v, %v) = (%#v, %#v), want error", tc.from, tc.to, tc.duration, got, apiErr)
			}
		})
	}
}

func TestTrimMarkersVitalsAndLogs(t *testing.T) {
	clip := ClipRange{FromSec: 10, ToSec: 25}

	markersIn := `[
		{"t": 5.0, "kind": "tap", "label": "before", "ok": true, "artifact": "before.png"},
		{"t": 10.0, "kind": "tap", "label": "start", "ok": true, "actor": "agent", "artifact": "start.png"},
		{"t": 18.25, "kind": "fill", "label": "email", "ok": true, "custom": "keep-me"},
		{"t": 25.0, "kind": "tap", "label": "end-exclusive", "ok": true, "artifact": "end.png"},
		{"t": 30.0, "kind": "tap", "label": "after", "ok": true}
	]`
	trimmedMarkersRaw, kept, err := TrimMarkersJSON([]byte(markersIn), clip)
	if err != nil {
		t.Fatalf("TrimMarkersJSON: %v", err)
	}
	if len(kept) != 2 {
		t.Fatalf("kept markers = %d, want 2: %s", len(kept), trimmedMarkersRaw)
	}
	var parsedMarkers []map[string]any
	if err := json.Unmarshal(trimmedMarkersRaw, &parsedMarkers); err != nil {
		t.Fatal(err)
	}
	if parsedMarkers[0]["label"] != "start" || parsedMarkers[0]["t"] != float64(0) || parsedMarkers[0]["actor"] != "agent" {
		t.Fatalf("marker 0 = %#v", parsedMarkers[0])
	}
	if parsedMarkers[1]["label"] != "email" || parsedMarkers[1]["t"] != 8.25 || parsedMarkers[1]["custom"] != "keep-me" {
		t.Fatalf("marker 1 = %#v", parsedMarkers[1])
	}

	vitalsIn := `[
		{"t": 9999, "cpu": 10, "memBytes": 100},
		{"t": 10000, "cpu": 20, "memBytes": 200, "app": "com.example"},
		{"t": 24500, "cpu": 30, "memBytes": 300},
		{"t": 25000, "cpu": 40, "memBytes": 400}
	]`
	trimmedVitalsRaw, err := TrimVitalsJSON([]byte(vitalsIn), clip)
	if err != nil {
		t.Fatalf("TrimVitalsJSON: %v", err)
	}
	var vitals []VitalsSample
	if err := json.Unmarshal(trimmedVitalsRaw, &vitals); err != nil {
		t.Fatal(err)
	}
	if len(vitals) != 2 || vitals[0].T != 0 || vitals[0].App != "com.example" || vitals[1].T != 14500 {
		t.Fatalf("trimmed vitals = %#v", vitals)
	}

	recordedAt := "2026-12-18T09:00:00.000Z"
	logsIn := strings.Join([]string{
		`{"ts":"2026-12-18T09:00:09.999Z","level":"info","tag":"App","message":"before"}`,
		`{"ts":"2026-12-18T09:00:10.000Z","level":"info","tag":"App","message":"at start","extra":42}`,
		`{"ts":"2026-12-18T09:00:17.500Z","level":"error","tag":"App","message":"inside"}`,
		`{"ts":"2026-12-18T09:00:25.000Z","level":"info","tag":"App","message":"at end"}`,
		`not json`,
	}, "\n") + "\n"
	trimmedLogsRaw, err := TrimLogsNDJSON([]byte(logsIn), recordedAt, clip)
	if err != nil {
		t.Fatalf("TrimLogsNDJSON: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(trimmedLogsRaw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("trimmed logs lines = %d (%q)", len(lines), trimmedLogsRaw)
	}
	var log0, log1 map[string]any
	_ = json.Unmarshal([]byte(lines[0]), &log0)
	_ = json.Unmarshal([]byte(lines[1]), &log1)
	if log0["ts"] != "2026-12-18T09:00:00.000Z" || log0["message"] != "at start" || log0["extra"] != float64(42) {
		t.Fatalf("log 0 = %#v", log0)
	}
	if log1["ts"] != "2026-12-18T09:00:07.500Z" || log1["message"] != "inside" {
		t.Fatalf("log 1 = %#v", log1)
	}
}

func TestShareRecordingTrimmedLeavesOriginalUntouched(t *testing.T) {
	var upload capturedCloudUpload
	var variant720 []byte
	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			t.Errorf("ParseMultipartForm: %v", err)
			w.WriteHeader(400)
			return
		}
		if f, _, err := r.FormFile("video"); err == nil {
			upload.video, _ = io.ReadAll(f)
			_ = f.Close()
		}
		if f, _, err := r.FormFile("video_720p"); err == nil {
			variant720, _ = io.ReadAll(f)
			_ = f.Close()
		}
		if f, h, err := r.FormFile("thumb"); err == nil {
			upload.thumbName = h.Filename
			upload.thumbType = h.Header.Get("Content-Type")
			upload.thumb, _ = io.ReadAll(f)
			_ = f.Close()
		}
		upload.markers = r.FormValue("markers")
		_ = json.Unmarshal([]byte(r.FormValue("metadata")), &upload.metadata)
		for _, fh := range r.MultipartForm.File["artifact"] {
			f, _ := fh.Open()
			d, _ := io.ReadAll(f)
			_ = f.Close()
			upload.artifacts = append(upload.artifacts, struct {
				name        string
				contentType string
				data        []byte
			}{name: fh.Filename, contentType: fh.Header.Get("Content-Type"), data: d})
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"id":"cloud-trim-1","shareUrl":"https://cloud.example/r/cloud-trim-1"}`))
	}))
	defer cloudSrv.Close()

	var trimCalls []struct {
		res  RecordingResolution
		clip ClipRange
	}
	origTrimmer := recordingVideoTrimmer
	origThumb := recordingThumbExtractor
	origFfmpeg := recordingFfmpegResolver
	t.Cleanup(func() {
		recordingVideoTrimmer = origTrimmer
		recordingThumbExtractor = origThumb
		recordingFfmpegResolver = origFfmpeg
	})
	recordingFfmpegResolver = func() string { return "ffmpeg" }
	recordingVideoTrimmer = func(inputPath, outputPath string, clip ClipRange, res RecordingResolution) *ApiError {
		trimCalls = append(trimCalls, struct {
			res  RecordingResolution
			clip ClipRange
		}{res: res, clip: clip})
		return toApiError(os.WriteFile(outputPath, []byte("trimmed-"+string(res)), 0o600))
	}
	var thumbOffset float64
	trimmedThumb := []byte("\x89PNG\r\n\x1a\ntrimmed-thumb")
	recordingThumbExtractor = func(ffmpegCmd, videoPath string, t float64) ([]byte, error) {
		thumbOffset = t
		return trimmedThumb, nil
	}

	env := setupTestEnv(t, testServerOptions{configure: func(config *Config, fake *fakeRunner) {
		config.CloudURL = cloudSrv.URL
		config.CloudToken = "secret-cloud-token"
		config.RecordingStorage.UploadVariants = []RecordingResolution{Resolution720p, Resolution540p}
	}})

	recID := "rec_trim"
	recDir := filepath.Join(env.config.RecordingsDir, recID)
	artifactsDir := env.config.ArtifactsDir
	_ = os.MkdirAll(artifactsDir, 0o755)
	_ = os.MkdirAll(recDir, 0o755)
	_ = os.WriteFile(filepath.Join(artifactsDir, "early.png"), []byte("\x89PNG\r\n\x1a\nearly"), 0o644)
	_ = os.WriteFile(filepath.Join(artifactsDir, "mid.png"), []byte("\x89PNG\r\n\x1a\nmid"), 0o644)
	_ = os.WriteFile(filepath.Join(artifactsDir, "late.png"), []byte("\x89PNG\r\n\x1a\nlate"), 0o644)

	meta := RecordingMeta{
		ID:           recID,
		SessionID:    recID,
		Name:         "Trim Demo",
		Platform:     "ios",
		Device:       "iPhone 16",
		RecordedAt:   "2026-12-18T09:00:00.000Z",
		DurationSec:  12.0,
		MarkerCount:  4,
		HasVideo:     true,
		HasThumbnail: true,
	}
	markers := []RecordingMarker{
		{T: 1.0, Kind: "screenshot", Label: "early", OK: true, Artifact: "early.png"},
		{T: 3.5, Kind: "screenshot", Label: "mid", OK: true, Artifact: "mid.png"},
		{T: 8.0, Kind: "screenshot", Label: "boundary", OK: true, Artifact: "late.png"},
		{T: 10.0, Kind: "screenshot", Label: "late", OK: true, Artifact: "late.png"},
	}
	origVideo := []byte("original-full-video")
	origVariant := []byte("original-720p-video")
	origThumbBytes := []byte("\x89PNG\r\n\x1a\norig-thumb")
	seedTestRecording(t, env.config.RecordingsDir, meta, markers, origVideo, origThumbBytes)
	_ = os.WriteFile(filepath.Join(recDir, "video-720p.mp4"), origVariant, 0o644)
	origVitals := []byte(`[{"t":1000,"cpu":1,"memBytes":10},{"t":4000,"cpu":2,"memBytes":20}]`)
	origLogs := []byte("{\"ts\":\"2026-12-18T09:00:01.000Z\",\"level\":\"info\",\"tag\":\"A\",\"message\":\"skip\"}\n{\"ts\":\"2026-12-18T09:00:04.000Z\",\"level\":\"info\",\"tag\":\"A\",\"message\":\"keep\"}\n")
	_ = os.WriteFile(filepath.Join(recDir, RecordingVitalsFile), origVitals, 0o644)
	_ = os.WriteFile(filepath.Join(recDir, RecordingLogsFile), origLogs, 0o644)
	origMetaBytes, _ := os.ReadFile(filepath.Join(recDir, RecordingMetaFile))
	origMarkersBytes, _ := os.ReadFile(filepath.Join(recDir, RecordingMarkersFile))

	status, body := env.requestJSON("POST", "/api/recordings/"+recID+"/share", map[string]any{
		"fromSec": 2,
		"toSec":   8,
	})
	if status != 200 || body["ok"] != true || body["durationSec"] != float64(6) ||
		body["trimmedFromSec"] != float64(2) || body["trimmedToSec"] != float64(8) {
		t.Fatalf("trimmed share response = %d %#v", status, body)
	}
	if len(trimCalls) != 2 || trimCalls[0].res != ResolutionOriginal || trimCalls[1].res != Resolution720p {
		t.Fatalf("trimCalls = %#v (expected original + existing 720p only)", trimCalls)
	}
	if string(upload.video) != "trimmed-original" || string(variant720) != "trimmed-720p" {
		t.Fatalf("uploaded video=%q variant720=%q", upload.video, variant720)
	}
	if thumbOffset != 0.5 || string(upload.thumb) != string(trimmedThumb) || upload.thumbType != "image/png" {
		t.Fatalf("thumbOffset=%v thumbType=%q thumb=%q", thumbOffset, upload.thumbType, upload.thumb)
	}
	var uploadedMarkers []map[string]any
	if err := json.Unmarshal([]byte(upload.markers), &uploadedMarkers); err != nil || len(uploadedMarkers) != 1 {
		t.Fatalf("uploaded markers = %s (err=%v)", upload.markers, err)
	}
	if uploadedMarkers[0]["label"] != "mid" || uploadedMarkers[0]["t"] != 1.5 {
		t.Fatalf("marker 0 = %#v", uploadedMarkers[0])
	}
	if len(upload.artifacts) != 1 || upload.artifacts[0].name != "mid.png" {
		t.Fatalf("uploaded artifacts = %#v (want only mid.png)", upload.artifacts)
	}
	if upload.metadata["durationSec"] != float64(6) || upload.metadata["markerCount"] != float64(1) ||
		upload.metadata["trimmedFromSec"] != float64(2) || upload.metadata["trimmedToSec"] != float64(8) {
		t.Fatalf("metadata = %#v", upload.metadata)
	}

	// Verify original recording files were never mutated.
	checkUnchanged := func(name string, want []byte) {
		got, err := os.ReadFile(filepath.Join(recDir, name))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("original %s was mutated: err=%v got=%q", name, err, got)
		}
	}
	checkUnchanged(RecordingVideoFile, origVideo)
	checkUnchanged("video-720p.mp4", origVariant)
	checkUnchanged(RecordingThumbFile, origThumbBytes)
	checkUnchanged(RecordingMetaFile, origMetaBytes)
	checkUnchanged(RecordingMarkersFile, origMarkersBytes)
	checkUnchanged(RecordingVitalsFile, origVitals)
	checkUnchanged(RecordingLogsFile, origLogs)
	if _, err := os.Stat(filepath.Join(recDir, "video-540p.mp4")); !os.IsNotExist(err) {
		t.Fatalf("original recording dir should not have generated video-540p.mp4")
	}
}

func toApiError(err error) *ApiError {
	if err == nil {
		return nil
	}
	return NewApiError(500, "TEST_ERR", err.Error(), nil)
}

func TestShareRecordingInvalidTrimRange(t *testing.T) {
	env := setupTestEnv(t, testServerOptions{configure: func(config *Config, fake *fakeRunner) {
		config.CloudURL = "https://cloud.example"
		config.CloudToken = "token"
	}})
	seedTestRecording(t, env.config.RecordingsDir, RecordingMeta{
		ID:          "rec_bad_trim",
		SessionID:   "rec_bad_trim",
		Name:        "Bad Trim",
		Platform:    "ios",
		RecordedAt:  "2026-12-18T09:00:00.000Z",
		DurationSec: 10,
		HasVideo:    true,
	}, nil, []byte("video"), nil)

	cases := []map[string]any{
		{"fromSec": -1},
		{"fromSec": 10},
		{"fromSec": 5, "toSec": 5},
		{"fromSec": 8, "toSec": 4},
		{"fromSec": "bad"},
		{"toSec": "bad"},
	}
	for _, payload := range cases {
		status, body := env.requestJSON("POST", "/api/recordings/rec_bad_trim/share", payload)
		if status != 400 {
			t.Fatalf("payload %#v = %d %#v, want 400", payload, status, body)
		}
	}
}

func TestTrimRecordingVideoWithFFmpeg(t *testing.T) {
	ffmpeg := ResolveFfmpegCommand()
	if ffmpeg == "" || ResolveFfprobeCommand() == "" {
		t.Skip("ffmpeg/ffprobe not installed")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "src.mp4")
	out := filepath.Join(dir, "out.mp4")
	gen := exec.Command(ffmpeg,
		"-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=duration=4:size=160x120:rate=30",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-movflags", "+faststart",
		src,
	)
	if res, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate testsrc mp4: %v (%s)", err, res)
	}
	if apiErr := trimRecordingVideoForOS(src, out, ClipRange{FromSec: 1, ToSec: 3}, ResolutionOriginal, "linux"); apiErr != nil {
		t.Fatalf("trimRecordingVideoForOS: %#v", apiErr)
	}
	dur := probeRecordingDurationSec(out)
	if dur < 1.8 || dur > 2.2 {
		t.Fatalf("trimmed duration = %.3fs, want ~2.0s", dur)
	}
	thumb, err := extractVideoThumbnailFrame(ffmpeg, out, 0.5)
	if err != nil || !bytes.HasPrefix(thumb, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatalf("extractVideoThumbnailFrame err=%v len=%d", err, len(thumb))
	}
}
