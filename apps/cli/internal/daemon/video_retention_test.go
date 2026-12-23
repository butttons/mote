package daemon

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func seedRecordingFixture(t *testing.T, recordingsDir, id string, recordedAt time.Time, videoBytes, thumbBytes, markersBytes, logsBytes []byte, storage *RecordingStorageMeta) {
	t.Helper()
	dir := filepath.Join(recordingsDir, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	hasVideo := len(videoBytes) > 0
	if hasVideo {
		if err := os.WriteFile(filepath.Join(dir, RecordingVideoFile), videoBytes, 0o644); err != nil {
			t.Fatalf("write video: %v", err)
		}
	}
	if len(thumbBytes) > 0 {
		if err := os.WriteFile(filepath.Join(dir, RecordingThumbFile), thumbBytes, 0o644); err != nil {
			t.Fatalf("write thumb: %v", err)
		}
	}
	if len(markersBytes) > 0 {
		if err := os.WriteFile(filepath.Join(dir, RecordingMarkersFile), markersBytes, 0o644); err != nil {
			t.Fatalf("write markers: %v", err)
		}
	}
	if len(logsBytes) > 0 {
		if err := os.WriteFile(filepath.Join(dir, RecordingLogsFile), logsBytes, 0o644); err != nil {
			t.Fatalf("write logs: %v", err)
		}
	}
	meta := RecordingMeta{
		ID:           id,
		SessionID:    "sess_" + id,
		Name:         id,
		Platform:     "ios",
		Device:       "iPhone 16",
		RecordedAt:   recordedAt.UTC().Format(time.RFC3339Nano),
		DurationSec:  12.5,
		MarkerCount:  1,
		HasVideo:     hasVideo,
		HasThumbnail: len(thumbBytes) > 0,
		Storage:      storage,
		StorageState: "local",
	}
	if storage != nil {
		meta.StorageState = "remote"
	}
	data, err := marshalJSONIndent(meta)
	if err != nil {
		t.Fatalf("marshal meta: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, RecordingMetaFile), append(data, '\n'), 0o644); err != nil {
		t.Fatalf("write meta: %v", err)
	}
}

func TestVideoRetentionDaysConfigAndPatch(t *testing.T) {
	t.Run("env override and persistence", func(t *testing.T) {
		cfgDir := t.TempDir()
		cfg := LoadConfig(func(k string) string {
			switch k {
			case "MOTE_CONFIG_DIR":
				return cfgDir
			case "MOTE_VIDEO_RETENTION_DAYS":
				return "14"
			default:
				return ""
			}
		})
		if cfg.VideoRetentionDays != 14 {
			t.Fatalf("expected VideoRetentionDays=14 from env, got %d", cfg.VideoRetentionDays)
		}
		if err := WritePersistedHostSettings(cfgDir, cfg.HostConfig()); err != nil {
			t.Fatalf("write persisted settings: %v", err)
		}
		persisted := ReadPersistedHostSettings(cfgDir)
		if got, ok := persisted["videoRetentionDays"].(int); !ok || got != 14 {
			t.Fatalf("expected persisted videoRetentionDays=14, got %#v", persisted["videoRetentionDays"])
		}
	})

	t.Run("GET and PATCH /api/config validation", func(t *testing.T) {
		env := setupTestEnv(t)
		status, body := env.requestJSON("GET", "/api/config", nil)
		if status != 200 {
			t.Fatalf("GET /api/config status=%d body=%v", status, body)
		}
		if body["videoRetentionDays"] != float64(0) {
			t.Fatalf("expected default videoRetentionDays=0, got %#v", body["videoRetentionDays"])
		}

		status, patched := env.requestJSON("PATCH", "/api/config", map[string]any{"videoRetentionDays": 10})
		if status != 200 {
			t.Fatalf("PATCH /api/config status=%d body=%v", status, patched)
		}
		if patched["videoRetentionDays"] != float64(10) {
			t.Fatalf("expected patched videoRetentionDays=10, got %#v", patched["videoRetentionDays"])
		}

		status, errBody := env.requestJSON("PATCH", "/api/config", map[string]any{"videoRetentionDays": -3})
		if status != 400 {
			t.Fatalf("expected 400 for negative videoRetentionDays, got %d body=%v", status, errBody)
		}
		status, errBody = env.requestJSON("PATCH", "/api/config", map[string]any{"videoRetentionDays": "bad"})
		if status != 400 {
			t.Fatalf("expected 400 for non-numeric videoRetentionDays, got %d body=%v", status, errBody)
		}
	})
}

func TestDeleteRecordingVideoLocalAndMockS3(t *testing.T) {
	var mu sync.Mutex
	deletedPaths := []string{}
	mockS3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			mu.Lock()
			deletedPaths = append(deletedPaths, r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer mockS3.Close()

	env := setupTestEnv(t)
	env.config.RecordingStorage = RecordingStorageConfig{
		Type:            "s3",
		Endpoint:        mockS3.URL,
		Region:          "auto",
		Bucket:          "mote-bucket",
		Prefix:          "recordings/",
		AccessKeyID:     "test-key",
		SecretAccessKey: "test-secret",
	}

	videoData := []byte("0123456789abcdef")
	transcodedData := []byte("720p-video-bytes")
	thumbData := []byte("png-bytes")
	markersData := []byte(`[{"t":1,"kind":"tap","label":"ok","ok":true}]`)
	logsData := []byte("log line 1\n")

	seedRecordingFixture(t, env.config.RecordingsDir, "rec_del", time.Now(), videoData, thumbData, markersData, logsData, &RecordingStorageMeta{
		Provider:   "s3",
		Bucket:     "mote-bucket",
		Prefix:     "recordings/rec_del/",
		UploadedAt: time.Now().UTC().Format(time.RFC3339),
		Files:      []string{"video.mp4", "video-720p.mp4", "thumb.png", "markers.json", "logs.ndjson"},
	})
	// Also write a transcoded video-720p.mp4 locally.
	if err := os.WriteFile(filepath.Join(env.config.RecordingsDir, "rec_del", "video-720p.mp4"), transcodedData, 0o644); err != nil {
		t.Fatalf("write transcoded video: %v", err)
	}

	status, body := env.requestJSON("DELETE", "/api/recordings/rec_del/video", nil)
	if status != 200 {
		t.Fatalf("DELETE /api/recordings/rec_del/video status=%d body=%v", status, body)
	}
	if body["ok"] != true || body["id"] != "rec_del" {
		t.Fatalf("unexpected response body: %#v", body)
	}
	expectedFreed := float64(len(videoData) + len(transcodedData))
	if body["freedBytes"] != expectedFreed {
		t.Fatalf("expected freedBytes=%v, got %#v", expectedFreed, body["freedBytes"])
	}

	dir := filepath.Join(env.config.RecordingsDir, "rec_del")
	if _, err := os.Stat(filepath.Join(dir, RecordingVideoFile)); !os.IsNotExist(err) {
		t.Fatalf("expected video.mp4 to be deleted")
	}
	if _, err := os.Stat(filepath.Join(dir, "video-720p.mp4")); !os.IsNotExist(err) {
		t.Fatalf("expected video-720p.mp4 to be deleted")
	}
	for _, keep := range []string{RecordingMetaFile, RecordingThumbFile, RecordingMarkersFile, RecordingLogsFile} {
		if _, err := os.Stat(filepath.Join(dir, keep)); err != nil {
			t.Fatalf("expected %s to be preserved: %v", keep, err)
		}
	}

	meta := ReadRecordingMeta(env.config.RecordingsDir, "rec_del")
	if meta == nil {
		t.Fatalf("expected meta.json to remain readable")
	}
	if meta.HasVideo {
		t.Fatalf("expected hasVideo=false")
	}
	if meta.VideoDeletedAt == "" {
		t.Fatalf("expected videoDeletedAt to be set")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(deletedPaths) != 2 {
		t.Fatalf("expected 2 S3 deletes (video.mp4, video-720p.mp4), got %v", deletedPaths)
	}
	for _, p := range deletedPaths {
		if !strings.Contains(p, "video") {
			t.Fatalf("unexpected non-video S3 delete path: %s", p)
		}
	}

	status, _ = env.requestJSON("DELETE", "/api/recordings/missing_id/video", nil)
	if status != 404 {
		t.Fatalf("expected 404 for missing recording, got %d", status)
	}
}

func TestPruneRecordingVideosAndStorageStats(t *testing.T) {
	env := setupTestEnv(t)
	now := time.Now().UTC()
	oldTime := now.Add(-10 * 24 * time.Hour)
	newTime := now.Add(-2 * 24 * time.Hour)

	oldVideo := []byte("old-video-1234567890")
	newVideo := []byte("new-video-12345")
	thumb := []byte("thumb-1234")
	markers := []byte("[]")

	seedRecordingFixture(t, env.config.RecordingsDir, "rec_old", oldTime, oldVideo, thumb, markers, nil, nil)
	seedRecordingFixture(t, env.config.RecordingsDir, "rec_new", newTime, newVideo, thumb, markers, nil, nil)
	seedRecordingFixture(t, env.config.RecordingsDir, "rec_novid", newTime, nil, thumb, markers, nil, nil)

	// Check storage stats before pruning.
	status, stats := env.requestJSON("GET", "/api/recordings/storage", nil)
	if status != 200 {
		t.Fatalf("GET /api/recordings/storage status=%d body=%v", status, stats)
	}
	if stats["totalCount"] != float64(3) || stats["videoCount"] != float64(2) {
		t.Fatalf("unexpected counts: %#v", stats)
	}
	if stats["videoBytes"] != float64(len(oldVideo)+len(newVideo)) {
		t.Fatalf("unexpected videoBytes: %#v", stats["videoBytes"])
	}
	if stats["metadataBytes"].(float64) <= 0 {
		t.Fatalf("expected metadataBytes > 0, got %#v", stats["metadataBytes"])
	}

	// Prune videos older than 7 days.
	status, pruned7 := env.requestJSON("POST", "/api/recordings/prune-videos", map[string]any{"olderThanDays": 7})
	if status != 200 {
		t.Fatalf("POST prune-videos(7) status=%d body=%v", status, pruned7)
	}
	if pruned7["ok"] != true || pruned7["prunedCount"] != float64(1) || pruned7["freedBytes"] != float64(len(oldVideo)) {
		t.Fatalf("unexpected prune-videos(7) result: %#v", pruned7)
	}
	if ReadRecordingMeta(env.config.RecordingsDir, "rec_old").HasVideo {
		t.Fatalf("expected rec_old hasVideo=false")
	}
	if !ReadRecordingMeta(env.config.RecordingsDir, "rec_new").HasVideo {
		t.Fatalf("expected rec_new hasVideo=true")
	}

	// Prune all remaining videos (olderThanDays: 0).
	status, prunedAll := env.requestJSON("POST", "/api/recordings/prune-videos", map[string]any{"olderThanDays": 0})
	if status != 200 {
		t.Fatalf("POST prune-videos(0) status=%d body=%v", status, prunedAll)
	}
	if prunedAll["ok"] != true || prunedAll["prunedCount"] != float64(1) || prunedAll["freedBytes"] != float64(len(newVideo)) {
		t.Fatalf("unexpected prune-videos(0) result: %#v", prunedAll)
	}
	if ReadRecordingMeta(env.config.RecordingsDir, "rec_new").HasVideo {
		t.Fatalf("expected rec_new hasVideo=false after prune-videos(0)")
	}
}

func TestCleanupExpiredRecordingsVideoRetention(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	oldTime := now.Add(-10 * 24 * time.Hour)
	newTime := now.Add(-1 * 24 * time.Hour)

	seedRecordingFixture(t, dir, "rec_expired_vid", oldTime, []byte("expired-video"), []byte("thumb"), []byte("[]"), nil, nil)
	seedRecordingFixture(t, dir, "rec_fresh_vid", newTime, []byte("fresh-video"), []byte("thumb"), []byte("[]"), nil, nil)

	CleanupExpiredRecordings(CleanupRecordingsOptions{
		RecordingsDir:      dir,
		RetentionDays:      0, // keep directories forever
		VideoRetentionDays: 7, // prune videos older than 7 days
		NowMs:              now.UnixMilli(),
	})

	oldMeta := ReadRecordingMeta(dir, "rec_expired_vid")
	if oldMeta == nil {
		t.Fatalf("expected rec_expired_vid meta.json to be kept")
	}
	if oldMeta.HasVideo {
		t.Fatalf("expected rec_expired_vid hasVideo=false")
	}
	if oldMeta.VideoDeletedAt == "" {
		t.Fatalf("expected rec_expired_vid videoDeletedAt to be set")
	}
	if _, err := os.Stat(filepath.Join(dir, "rec_expired_vid", RecordingThumbFile)); err != nil {
		t.Fatalf("expected thumb.png to be kept: %v", err)
	}

	freshMeta := ReadRecordingMeta(dir, "rec_fresh_vid")
	if freshMeta == nil || !freshMeta.HasVideo {
		t.Fatalf("expected rec_fresh_vid to keep its video, got %#v", freshMeta)
	}
}
