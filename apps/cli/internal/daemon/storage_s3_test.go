package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type testS3Request struct {
	Method      string
	Path        string
	ContentType string
	Body        []byte
	Headers     http.Header
}

type testS3Server struct {
	server *httptest.Server
	mu     sync.Mutex
	puts   map[string][]byte
	reqs   []testS3Request
}

func newTestS3Server(t *testing.T) *testS3Server {
	t.Helper()
	fake := &testS3Server{puts: map[string][]byte{}}
	fake.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fake.mu.Lock()
		fake.reqs = append(fake.reqs, testS3Request{
			Method:      r.Method,
			Path:        r.URL.Path,
			ContentType: r.Header.Get("Content-Type"),
			Body:        append([]byte{}, body...),
			Headers:     r.Header.Clone(),
		})
		switch r.Method {
		case http.MethodPut:
			fake.puts[r.URL.Path] = append([]byte{}, body...)
			w.WriteHeader(http.StatusOK)
		case http.MethodDelete:
			if _, exists := fake.puts[r.URL.Path]; !exists {
				fake.mu.Unlock()
				w.WriteHeader(http.StatusNotFound)
				return
			}
			delete(fake.puts, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		case http.MethodGet:
			data, exists := fake.puts[r.URL.Path]
			if !exists {
				fake.mu.Unlock()
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		fake.mu.Unlock()
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

func (f *testS3Server) snapshot() (map[string][]byte, []testS3Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	puts := map[string][]byte{}
	for key, value := range f.puts {
		puts[key] = append([]byte{}, value...)
	}
	return puts, append([]testS3Request{}, f.reqs...)
}

func (f *testS3Server) requestsByMethod(method string) []testS3Request {
	_, reqs := f.snapshot()
	out := []testS3Request{}
	for _, req := range reqs {
		if req.Method == method {
			out = append(out, req)
		}
	}
	return out
}

func TestS3ClientSigV4PutDeleteAndPresign(t *testing.T) {
	fake := newTestS3Server(t)
	client, err := NewS3Client(fake.server.URL, "auto", "mote-recordings", "AKIAEXAMPLE", "secret-access-key", "")
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	localPath := filepath.Join(t.TempDir(), "video.mp4")
	payload := []byte("hello s3 payload")
	if err := os.WriteFile(localPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := client.PutFile(context.Background(), "recordings/rec_1/video.mp4", localPath, "video/mp4"); err != nil {
		t.Fatalf("PutFile: %v", err)
	}
	puts, _ := fake.snapshot()
	stored, ok := puts["/mote-recordings/recordings/rec_1/video.mp4"]
	if !ok || string(stored) != string(payload) {
		t.Fatalf("stored put = %q ok=%v puts=%v", stored, ok, puts)
	}
	requests := fake.requestsByMethod(http.MethodPut)
	if len(requests) != 1 {
		t.Fatalf("PUT requests = %d", len(requests))
	}
	put := requests[0]
	if put.ContentType != "video/mp4" {
		t.Fatalf("content type = %q", put.ContentType)
	}
	sum := sha256.Sum256(payload)
	wantHash := hex.EncodeToString(sum[:])
	if put.Headers.Get("X-Amz-Content-Sha256") != wantHash {
		t.Fatalf("payload hash = %q want %q", put.Headers.Get("X-Amz-Content-Sha256"), wantHash)
	}
	if len(put.Body) != len(payload) {
		t.Fatalf("body mismatch: body=%d", len(put.Body))
	}
	auth := put.Headers.Get("Authorization")
	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=AKIAEXAMPLE/") ||
		!strings.Contains(auth, "/auto/s3/aws4_request") ||
		!strings.Contains(auth, "SignedHeaders=host;x-amz-content-sha256;x-amz-date") ||
		!strings.Contains(auth, "Signature=") {
		t.Fatalf("authorization header = %q", auth)
	}
	if put.Headers.Get("X-Amz-Date") == "" {
		t.Fatal("missing X-Amz-Date header")
	}

	if err := client.DeleteObject(context.Background(), "recordings/rec_1/video.mp4"); err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}
	deletes := fake.requestsByMethod(http.MethodDelete)
	if len(deletes) != 1 || deletes[0].Path != "/mote-recordings/recordings/rec_1/video.mp4" {
		t.Fatalf("DELETE requests = %#v", deletes)
	}
	if deletes[0].Headers.Get("Authorization") == "" {
		t.Fatal("DELETE missing Authorization")
	}
	if err := client.DeleteObject(context.Background(), "recordings/rec_1/missing.mp4"); err != nil {
		t.Fatalf("DeleteObject 404 should succeed: %v", err)
	}

	presigned, err := client.PresignGetURL("recordings/rec_1/video.mp4", 15*time.Minute)
	if err != nil {
		t.Fatalf("PresignGetURL: %v", err)
	}
	parsed, err := url.Parse(presigned)
	if err != nil {
		t.Fatalf("parse presigned: %v", err)
	}
	if parsed.Path != "/mote-recordings/recordings/rec_1/video.mp4" {
		t.Fatalf("presigned path = %q", parsed.Path)
	}
	query := parsed.Query()
	if query.Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" ||
		!strings.HasPrefix(query.Get("X-Amz-Credential"), "AKIAEXAMPLE/") ||
		!strings.HasSuffix(query.Get("X-Amz-Credential"), "/auto/s3/aws4_request") ||
		query.Get("X-Amz-Date") == "" ||
		query.Get("X-Amz-Expires") != "900" ||
		query.Get("X-Amz-SignedHeaders") != "host" ||
		len(query.Get("X-Amz-Signature")) != 64 {
		t.Fatalf("presigned query = %#v", query)
	}

	publicClient, err := NewS3Client(fake.server.URL, "auto", "mote-recordings", "AKIAEXAMPLE", "secret-access-key", "https://cdn.example.com/")
	if err != nil {
		t.Fatalf("new public client: %v", err)
	}
	publicURL, err := publicClient.PresignGetURL("recordings/rec_1/video.mp4", time.Minute)
	if err != nil || publicURL != "https://cdn.example.com/recordings/rec_1/video.mp4" {
		t.Fatalf("public url = %q err=%v", publicURL, err)
	}
}

func testStorageConfig(endpoint string) RecordingStorageConfig {
	return RecordingStorageConfig{
		Type:                   "s3",
		Endpoint:               endpoint,
		Region:                 "auto",
		Bucket:                 "mote-recordings",
		Prefix:                 "recordings/",
		AccessKeyID:            "AKIAEXAMPLE",
		SecretAccessKey:        "secret-access-key",
		DeleteLocalAfterUpload: true,
	}
}

func waitForTestCondition(t *testing.T, timeout time.Duration, description string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", description)
}

func sortedTestKeys(puts map[string][]byte) []string {
	keys := make([]string, 0, len(puts))
	for key := range puts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func TestRecordingBackgroundUploadCleanupAndOffload(t *testing.T) {
	fake := newTestS3Server(t)
	storage := testStorageConfig(fake.server.URL)
	env := setupTestEnv(t, testServerOptions{configure: func(config *Config, fakeRunner *fakeRunner) {
		config.RecordingStorage = storage
	}})
	recordingsDir := env.config.RecordingsDir
	meta := RecordingMeta{
		ID: "rec_s3", SessionID: "rec_s3", Name: "s3 recording", Platform: "ios", Device: "iPhone 17 Pro",
		RecordedAt: "2026-03-01T00:00:00.000Z", DurationSec: 4.5, HasVideo: true, HasThumbnail: true,
	}
	markers := []RecordingMarker{{T: 0.5, Kind: "tap", Label: "tap", OK: true}}
	png := makeTestPNG(120, 200)
	seedTestRecording(t, recordingsDir, meta, markers, []byte("LOCAL-VIDEO"), png)
	recDir := RecordingDirFor(recordingsDir, "rec_s3")
	if err := os.WriteFile(filepath.Join(recDir, RecordingLogsFile), []byte("{\"line\":1}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recDir, "video-720p.mp4"), []byte("TRANSCODED-720"), 0o644); err != nil {
		t.Fatal(err)
	}

	enqueueRecordingUploadTask(recordingsDir, storage, "rec_s3")
	WaitForRecordingUploads()

	puts, _ := fake.snapshot()
	for _, name := range []string{RecordingVideoFile, RecordingThumbFile, RecordingMarkersFile, RecordingLogsFile, "video-720p.mp4", RecordingMetaFile} {
		path := "/mote-recordings/recordings/rec_s3/" + name
		if _, ok := puts[path]; !ok {
			t.Fatalf("missing uploaded object %s; puts=%v", path, sortedTestKeys(puts))
		}
	}
	if string(puts["/mote-recordings/recordings/rec_s3/video.mp4"]) != "LOCAL-VIDEO" {
		t.Fatalf("uploaded video = %q", puts["/mote-recordings/recordings/rec_s3/video.mp4"])
	}
	if string(puts["/mote-recordings/recordings/rec_s3/video-720p.mp4"]) != "TRANSCODED-720" {
		t.Fatalf("uploaded transcoded video = %q", puts["/mote-recordings/recordings/rec_s3/video-720p.mp4"])
	}

	for _, name := range []string{RecordingVideoFile, RecordingThumbFile, RecordingMarkersFile, RecordingLogsFile, "video-720p.mp4"} {
		if _, err := os.Stat(filepath.Join(recDir, name)); !os.IsNotExist(err) {
			t.Fatalf("local %s should be deleted after upload (err=%v)", name, err)
		}
	}
	if info, err := os.Stat(filepath.Join(recDir, RecordingMetaFile)); err != nil || info.Size() == 0 {
		t.Fatalf("local meta.json should be kept: err=%v", err)
	}
	updated := ReadRecordingMeta(recordingsDir, "rec_s3")
	if updated == nil || updated.Storage == nil {
		t.Fatalf("updated meta storage = %#v", updated)
	}
	if updated.Storage.Provider != "s3" || updated.Storage.Bucket != storage.Bucket ||
		updated.Storage.Prefix != "recordings/rec_s3/" || updated.Storage.UploadedAt == "" {
		t.Fatalf("updated storage meta = %#v", updated.Storage)
	}
	if _, err := time.Parse(time.RFC3339, updated.Storage.UploadedAt); err != nil {
		t.Fatalf("uploadedAt not RFC3339: %q", updated.Storage.UploadedAt)
	}
	filesSeen := map[string]bool{}
	for _, name := range updated.Storage.Files {
		filesSeen[name] = true
	}
	for _, name := range []string{RecordingVideoFile, RecordingThumbFile, RecordingMarkersFile, RecordingLogsFile, "video-720p.mp4"} {
		if !filesSeen[name] {
			t.Fatalf("storage.files missing %s: %v", name, updated.Storage.Files)
		}
	}
	if !updated.HasVideo || !updated.HasThumbnail || updated.StorageState != "remote" {
		t.Fatalf("meta flags after cleanup = %#v", updated)
	}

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
	if len(list.Recordings) != 1 || list.Recordings[0].ID != "rec_s3" ||
		!list.Recordings[0].HasVideo || !list.Recordings[0].HasThumbnail {
		t.Fatalf("gallery recordings = %#v", list.Recordings)
	}

	noRedirect := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	assertRedirect := func(path, wantObjectPath string) {
		t.Helper()
		resp, err := noRedirect.Get(env.server.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusFound {
			t.Fatalf("GET %s status = %d want 302", path, resp.StatusCode)
		}
		if resp.Header.Get("Cache-Control") != "private, max-age=300" {
			t.Fatalf("GET %s Cache-Control = %q", path, resp.Header.Get("Cache-Control"))
		}
		location, err := url.Parse(resp.Header.Get("Location"))
		if err != nil {
			t.Fatalf("GET %s location parse: %v", path, err)
		}
		if location.Host != strings.TrimPrefix(fake.server.URL, "http://") || location.Path != wantObjectPath {
			t.Fatalf("GET %s location = %q want host %q path %q", path, resp.Header.Get("Location"), fake.server.URL, wantObjectPath)
		}
		if location.Query().Get("X-Amz-Signature") == "" || location.Query().Get("X-Amz-Credential") == "" {
			t.Fatalf("GET %s location not presigned: %q", path, resp.Header.Get("Location"))
		}
	}
	assertRedirect("/api/recordings/rec_s3/video", "/mote-recordings/recordings/rec_s3/video.mp4")
	assertRedirect("/api/recordings/rec_s3/video?res=720p", "/mote-recordings/recordings/rec_s3/video-720p.mp4")
	assertRedirect("/api/recordings/rec_s3/video?res=1080p", "/mote-recordings/recordings/rec_s3/video.mp4")
	assertRedirect("/api/recordings/rec_s3/thumbnail", "/mote-recordings/recordings/rec_s3/thumb.png")
	assertRedirect("/api/recordings/rec_s3/logs", "/mote-recordings/recordings/rec_s3/logs.ndjson")
	assertRedirect("/api/recordings/rec_s3/markers", "/mote-recordings/recordings/rec_s3/markers.json")

	status, deleted := env.requestJSON("DELETE", "/api/recordings/rec_s3", nil)
	if status != 200 || deleted["ok"] != true {
		t.Fatalf("delete recording = %d %#v", status, deleted)
	}
	if _, err := os.Stat(recDir); !os.IsNotExist(err) {
		t.Fatalf("local recording dir still exists: %v", err)
	}
	deletePaths := map[string]bool{}
	for _, req := range fake.requestsByMethod(http.MethodDelete) {
		deletePaths[req.Path] = true
	}
	for _, name := range []string{RecordingVideoFile, RecordingThumbFile, RecordingMarkersFile, RecordingLogsFile, "video-720p.mp4", RecordingMetaFile} {
		path := "/mote-recordings/recordings/rec_s3/" + name
		if !deletePaths[path] {
			t.Fatalf("expected remote DELETE for %s; got %v", path, deletePaths)
		}
	}
}

func TestRecordingStorageConfigMaskingAndPersistence(t *testing.T) {
	env := setupTestEnv(t, testServerOptions{configure: func(config *Config, fakeRunner *fakeRunner) {
		config.RecordingStorage = RecordingStorageConfig{
			Type:                   "s3",
			Endpoint:               "https://account.r2.cloudflarestorage.com",
			Region:                 "auto",
			Bucket:                 "mote-recordings",
			Prefix:                 "recordings/",
			AccessKeyID:            "AKIAEXAMPLE",
			SecretAccessKey:        "super-secret-key",
			DeleteLocalAfterUpload: true,
			LocalGracePeriodSec:    600,
		}
	}})
	status, raw := env.request("GET", "/api/config", nil)
	if status != 200 {
		t.Fatalf("GET config = %d %s", status, raw)
	}
	if strings.Contains(string(raw), "super-secret-key") {
		t.Fatalf("GET config leaked secret: %s", raw)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	storageObj, ok := cfg["recordingStorage"].(map[string]any)
	if !ok {
		t.Fatalf("recordingStorage missing: %#v", cfg)
	}
	if _, exists := storageObj["secretAccessKey"]; exists {
		t.Fatalf("recordingStorage leaked secret key: %#v", storageObj)
	}
	if storageObj["hasSecretAccessKey"] != true || storageObj["localGracePeriodSec"].(float64) != 600 {
		t.Fatalf("recordingStorage fields = %#v", storageObj)
	}

	status, patchedRaw := env.request("PATCH", "/api/config", map[string]any{
		"recordingStorage": map[string]any{
			"bucket":                 "new-bucket",
			"deleteLocalAfterUpload": false,
			"localGracePeriodSec":    120,
		},
	})
	if status != 200 {
		t.Fatalf("PATCH config = %d %s", status, patchedRaw)
	}
	if strings.Contains(string(patchedRaw), "super-secret-key") {
		t.Fatalf("PATCH config leaked secret: %s", patchedRaw)
	}
	var patched map[string]any
	if err := json.Unmarshal(patchedRaw, &patched); err != nil {
		t.Fatal(err)
	}
	patchedStorage := patched["recordingStorage"].(map[string]any)
	if patchedStorage["bucket"] != "new-bucket" || patchedStorage["endpoint"] != "https://account.r2.cloudflarestorage.com" ||
		patchedStorage["deleteLocalAfterUpload"] != false || patchedStorage["hasSecretAccessKey"] != true ||
		patchedStorage["localGracePeriodSec"].(float64) != 120 {
		t.Fatalf("patched recordingStorage = %#v", patchedStorage)
	}
	if _, exists := patchedStorage["secretAccessKey"]; exists {
		t.Fatalf("PATCH config leaked secret key: %#v", patchedStorage)
	}
	if env.config.RecordingStorage.SecretAccessKey != "super-secret-key" {
		t.Fatalf("secret not preserved: %q", env.config.RecordingStorage.SecretAccessKey)
	}
	persistedData, err := os.ReadFile(filepath.Join(env.config.ConfigDir, "config.json"))
	if err != nil {
		t.Fatalf("read persisted config: %v", err)
	}
	var persisted map[string]any
	if err := json.Unmarshal(persistedData, &persisted); err != nil {
		t.Fatal(err)
	}
	persistedStorage := persisted["recordingStorage"].(map[string]any)
	if persistedStorage["secretAccessKey"] != "super-secret-key" || persistedStorage["bucket"] != "new-bucket" ||
		persistedStorage["localGracePeriodSec"].(float64) != 120 {
		t.Fatalf("persisted recordingStorage = %#v", persistedStorage)
	}
	if status, invalid := env.requestJSON("PATCH", "/api/config", map[string]any{
		"recordingStorage": map[string]any{"localGracePeriodSec": -1},
	}); status != 400 || invalid["code"] != "INVALID_CONFIG" {
		t.Fatalf("invalid grace patch = %d %#v", status, invalid)
	}

	status, updatedRaw := env.request("PATCH", "/api/config", map[string]any{
		"recordingStorage": map[string]any{"secretAccessKey": "rotated-secret"},
	})
	if status != 200 || strings.Contains(string(updatedRaw), "rotated-secret") {
		t.Fatalf("rotate secret response = %d %s", status, updatedRaw)
	}
	if env.config.RecordingStorage.SecretAccessKey != "rotated-secret" {
		t.Fatalf("rotated secret = %q", env.config.RecordingStorage.SecretAccessKey)
	}

	home := t.TempDir()
	configDir := filepath.Join(home, ".config", "mote")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "config.json"), []byte(`{
		"recordingStorage": {
			"type": "s3",
			"endpoint": "https://file.example.com",
			"region": "auto",
			"bucket": "file-bucket",
			"prefix": "file-prefix/",
			"accessKeyId": "file-key",
			"secretAccessKey": "file-secret",
			"deleteLocalAfterUpload": true,
			"localGracePeriodSec": 30
		}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	envMap := map[string]string{
		"HOME":                      home,
		"MOTE_CONFIG_DIR":           configDir,
		"MOTE_S3_ENDPOINT":          "https://env.example.com",
		"MOTE_S3_REGION":            "us-east-1",
		"MOTE_S3_BUCKET":            "env-bucket",
		"MOTE_S3_PREFIX":            "env-prefix/",
		"MOTE_S3_ACCESS_KEY_ID":     "env-key",
		"MOTE_S3_SECRET_ACCESS_KEY": "env-secret",
		"MOTE_S3_PUBLIC_URL":        "https://cdn.example.com",
		"MOTE_S3_DELETE_LOCAL":      "true",
		"MOTE_S3_LOCAL_GRACE_SEC":   "120",
	}
	loaded := LoadConfig(func(key string) string { return envMap[key] })
	if loaded.RecordingStorage.Type != "s3" || loaded.RecordingStorage.Endpoint != "https://env.example.com" ||
		loaded.RecordingStorage.Region != "us-east-1" || loaded.RecordingStorage.Bucket != "env-bucket" ||
		loaded.RecordingStorage.Prefix != "env-prefix/" || loaded.RecordingStorage.AccessKeyID != "env-key" ||
		loaded.RecordingStorage.SecretAccessKey != "env-secret" || loaded.RecordingStorage.PublicURL != "https://cdn.example.com" ||
		!loaded.RecordingStorage.DeleteLocalAfterUpload || loaded.RecordingStorage.LocalGracePeriodSec != 120 {
		t.Fatalf("env storage = %#v", loaded.RecordingStorage)
	}
	fileLoaded := LoadConfig(func(key string) string {
		switch key {
		case "HOME":
			return home
		case "MOTE_CONFIG_DIR":
			return configDir
		}
		return ""
	})
	if fileLoaded.RecordingStorage.LocalGracePeriodSec != 30 || fileLoaded.RecordingStorage.Bucket != "file-bucket" {
		t.Fatalf("persisted file storage = %#v", fileLoaded.RecordingStorage)
	}
	defaults := LoadConfig(func(key string) string { return "" })
	if defaults.RecordingStorage.Region != "auto" || defaults.RecordingStorage.Prefix != "recordings/" ||
		defaults.RecordingStorage.LocalGracePeriodSec != 600 {
		t.Fatalf("storage defaults = %#v", defaults.RecordingStorage)
	}
}

func TestStartupRecoveryUploadsPendingRecordings(t *testing.T) {
	fake := newTestS3Server(t)
	storage := testStorageConfig(fake.server.URL)
	recordingsDir := t.TempDir()
	pendingMeta := RecordingMeta{
		ID: "rec_pending", SessionID: "rec_pending", Name: "pending", Platform: "ios", Device: "iPhone 17 Pro",
		RecordedAt: "2026-03-02T00:00:00.000Z", DurationSec: 2, HasVideo: true, HasThumbnail: true,
	}
	seedTestRecording(t, recordingsDir, pendingMeta, []RecordingMarker{{T: 0, Kind: "tap", Label: "tap", OK: true}}, []byte("PENDING-VIDEO"), makeTestPNG(20, 40))
	if err := os.WriteFile(RecordingFilePath(recordingsDir, "rec_pending", RecordingLogsFile), []byte("{\"line\":1}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	doneMeta := RecordingMeta{
		ID: "rec_done", SessionID: "rec_done", Name: "done", Platform: "ios", Device: "iPhone 17 Pro",
		RecordedAt: "2026-03-01T00:00:00.000Z", DurationSec: 2, HasVideo: true,
		Storage: &RecordingStorageMeta{Provider: "s3", Bucket: storage.Bucket, Prefix: "recordings/rec_done/", UploadedAt: time.Now().UTC().Format(time.RFC3339), Files: []string{"video.mp4"}},
	}
	seedTestRecording(t, recordingsDir, doneMeta, nil, []byte("DONE-VIDEO"), nil)

	setupTestEnv(t, testServerOptions{configure: func(config *Config, fakeRunner *fakeRunner) {
		config.RecordingsDir = recordingsDir
		config.RecordingStorage = storage
	}})

	waitForTestCondition(t, 5*time.Second, "startup recording upload", func() bool {
		meta := ReadRecordingMeta(recordingsDir, "rec_pending")
		return meta != nil && meta.Storage != nil && meta.Storage.UploadedAt != ""
	})
	puts, _ := fake.snapshot()
	for _, name := range []string{RecordingVideoFile, RecordingThumbFile, RecordingMarkersFile, RecordingLogsFile, RecordingMetaFile} {
		path := "/mote-recordings/recordings/rec_pending/" + name
		if _, ok := puts[path]; !ok {
			t.Fatalf("startup upload missing %s; puts=%v", path, sortedTestKeys(puts))
		}
	}
	for key := range puts {
		if strings.Contains(key, "rec_done") {
			t.Fatalf("already uploaded recording was re-uploaded: %s", key)
		}
	}
	if _, err := os.Stat(filepath.Join(recordingsDir, "rec_pending", RecordingVideoFile)); !os.IsNotExist(err) {
		t.Fatalf("pending local video should be deleted after startup upload: %v", err)
	}
	if _, err := os.Stat(filepath.Join(recordingsDir, "rec_pending", RecordingMetaFile)); err != nil {
		t.Fatalf("pending local meta should be kept after startup upload: %v", err)
	}
}

func seedStorageTestRecording(t *testing.T, recordingsDir, id string, storage *RecordingStorageMeta) {
	t.Helper()
	meta := RecordingMeta{
		ID: id, SessionID: id, Name: id, Platform: "ios", Device: "iPhone 17 Pro",
		RecordedAt: "2026-03-01T00:00:00.000Z", DurationSec: 3, HasVideo: true, HasThumbnail: true,
		Storage: storage, StorageState: "local",
	}
	seedTestRecording(t, recordingsDir, meta, []RecordingMarker{{T: 0, Kind: "tap", Label: "tap", OK: true}}, []byte("LOCAL-"+id), makeTestPNG(20, 40))
	if err := os.WriteFile(RecordingFilePath(recordingsDir, id, RecordingLogsFile), []byte("{\"line\":1}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRecordingStorageLocalGracePeriodCleanup(t *testing.T) {
	fake := newTestS3Server(t)
	storage := testStorageConfig(fake.server.URL)
	storage.LocalGracePeriodSec = 600
	env := setupTestEnv(t, testServerOptions{configure: func(config *Config, fakeRunner *fakeRunner) {
		config.RecordingStorage = storage
	}})
	recordingsDir := env.config.RecordingsDir
	seedStorageTestRecording(t, recordingsDir, "rec_grace", nil)

	enqueueRecordingUploadTask(recordingsDir, storage, "rec_grace")
	WaitForRecordingUploads()

	updated := ReadRecordingMeta(recordingsDir, "rec_grace")
	if updated == nil || updated.Storage == nil || updated.StorageState != "remote" {
		t.Fatalf("uploaded meta = %#v", updated)
	}
	uploadedAt, ok := parseRecordingUploadedAt(updated.Storage.UploadedAt)
	if !ok {
		t.Fatalf("invalid uploadedAt %q", updated.Storage.UploadedAt)
	}
	recDir := RecordingDirFor(recordingsDir, "rec_grace")
	for _, name := range []string{RecordingVideoFile, RecordingThumbFile, RecordingMarkersFile, RecordingLogsFile} {
		if _, err := os.Stat(filepath.Join(recDir, name)); err != nil {
			t.Fatalf("local %s should remain during grace period: %v", name, err)
		}
	}

	// Still inside the 10-minute grace window: cleanup leaves local media intact.
	CleanupExpiredRecordings(CleanupRecordingsOptions{
		RecordingsDir:    recordingsDir,
		RetentionDays:    0,
		NowMs:            uploadedAt.Add(599 * time.Second).UnixMilli(),
		RecordingStorage: storage,
	})
	for _, name := range []string{RecordingVideoFile, RecordingThumbFile, RecordingMarkersFile, RecordingLogsFile} {
		if _, err := os.Stat(filepath.Join(recDir, name)); err != nil {
			t.Fatalf("local %s deleted before grace elapsed: %v", name, err)
		}
	}

	// Past the grace window: cleanup removes local media but keeps meta.json.
	CleanupExpiredRecordings(CleanupRecordingsOptions{
		RecordingsDir:    recordingsDir,
		RetentionDays:    0,
		NowMs:            uploadedAt.Add(601 * time.Second).UnixMilli(),
		RecordingStorage: storage,
	})
	for _, name := range []string{RecordingVideoFile, RecordingThumbFile, RecordingMarkersFile, RecordingLogsFile} {
		if _, err := os.Stat(filepath.Join(recDir, name)); !os.IsNotExist(err) {
			t.Fatalf("local %s should be deleted after grace elapsed (err=%v)", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(recDir, RecordingMetaFile)); err != nil {
		t.Fatalf("meta.json should remain after grace cleanup: %v", err)
	}
	finalMeta := ReadRecordingMeta(recordingsDir, "rec_grace")
	if finalMeta == nil || finalMeta.StorageState != "remote" || finalMeta.Storage == nil {
		t.Fatalf("final meta = %#v", finalMeta)
	}

	// Grace period 0 deletes immediately after upload.
	storage.LocalGracePeriodSec = 0
	seedStorageTestRecording(t, recordingsDir, "rec_immediate", nil)
	enqueueRecordingUploadTask(recordingsDir, storage, "rec_immediate")
	WaitForRecordingUploads()
	if _, err := os.Stat(RecordingFilePath(recordingsDir, "rec_immediate", RecordingVideoFile)); !os.IsNotExist(err) {
		t.Fatalf("grace=0 should delete video immediately (err=%v)", err)
	}
}

func TestRecordingStorageStartupCleanupHonorsGrace(t *testing.T) {
	fake := newTestS3Server(t)
	storage := testStorageConfig(fake.server.URL)
	storage.LocalGracePeriodSec = 600
	recordingsDir := t.TempDir()
	oldUploaded := time.Now().Add(-700 * time.Second).UTC().Format(time.RFC3339)
	recentUploaded := time.Now().Add(-100 * time.Second).UTC().Format(time.RFC3339)
	seedStorageTestRecording(t, recordingsDir, "rec_old_grace", &RecordingStorageMeta{
		Provider: "s3", Bucket: storage.Bucket, Prefix: "recordings/rec_old_grace/", UploadedAt: oldUploaded, Files: []string{"video.mp4"},
	})
	seedStorageTestRecording(t, recordingsDir, "rec_recent_grace", &RecordingStorageMeta{
		Provider: "s3", Bucket: storage.Bucket, Prefix: "recordings/rec_recent_grace/", UploadedAt: recentUploaded, Files: []string{"video.mp4"},
	})

	setupTestEnv(t, testServerOptions{configure: func(config *Config, fakeRunner *fakeRunner) {
		config.RecordingsDir = recordingsDir
		config.RecordingStorage = storage
	}})

	waitForTestCondition(t, 5*time.Second, "startup grace cleanup", func() bool {
		_, err := os.Stat(RecordingFilePath(recordingsDir, "rec_old_grace", RecordingVideoFile))
		return os.IsNotExist(err)
	})
	if _, err := os.Stat(RecordingFilePath(recordingsDir, "rec_recent_grace", RecordingVideoFile)); err != nil {
		t.Fatalf("recent recording media should remain during grace: %v", err)
	}
	for _, id := range []string{"rec_old_grace", "rec_recent_grace"} {
		if _, err := os.Stat(RecordingFilePath(recordingsDir, id, RecordingMetaFile)); err != nil {
			t.Fatalf("meta.json for %s should remain: %v", id, err)
		}
	}
}

func TestRecordingStorageStateDefaultsLocalWithoutS3(t *testing.T) {
	dir := t.TempDir()
	rec, err := StartActiveRecording(StartActiveRecordingOptions{
		RecordingsDir: dir, ID: "rec_local_state", SessionID: "rec_local_state",
		Name: "local state", Platform: "ios", Device: "iPhone 17 Pro", RetentionDays: 7,
	})
	if err != nil {
		t.Fatal(err)
	}
	meta, err := rec.Finalize()
	if err != nil {
		t.Fatal(err)
	}
	if meta.StorageState != "local" {
		t.Fatalf("finalize storageState = %q", meta.StorageState)
	}
	read := ReadRecordingMeta(dir, "rec_local_state")
	if read == nil || read.StorageState != "local" {
		t.Fatalf("read storageState = %#v", read)
	}
	rawData, err := os.ReadFile(RecordingFilePath(dir, "rec_local_state", RecordingMetaFile))
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(rawData, &raw); err != nil {
		t.Fatal(err)
	}
	if raw["storageState"] != "local" {
		t.Fatalf("meta.json storageState = %#v", raw["storageState"])
	}
}

func TestRecordingStorageStateTransitionsAndRetry(t *testing.T) {
	var modeMu sync.Mutex
	failPuts := true
	blockNext := true
	entered := make(chan struct{}, 4)
	gate := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		modeMu.Lock()
		block := blockNext
		blockNext = false
		modeMu.Unlock()
		if block {
			entered <- struct{}{}
			<-gate
		}
		modeMu.Lock()
		fail := failPuts
		modeMu.Unlock()
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("upload failed"))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	storage := testStorageConfig(server.URL)
	storage.LocalGracePeriodSec = 600
	env := setupTestEnv(t, testServerOptions{configure: func(config *Config, fakeRunner *fakeRunner) {
		config.RecordingStorage = storage
	}})
	recordingsDir := env.config.RecordingsDir
	seedStorageTestRecording(t, recordingsDir, "rec_state", nil)
	if initial := ReadRecordingMeta(recordingsDir, "rec_state"); initial == nil || initial.StorageState != "local" {
		t.Fatalf("initial storageState = %#v", initial)
	}

	enqueueRecordingUploadTask(recordingsDir, storage, "rec_state")
	uploading := ReadRecordingMeta(recordingsDir, "rec_state")
	if uploading == nil || uploading.StorageState != "uploading" {
		t.Fatalf("uploading storageState = %#v", uploading)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("upload request never reached server")
	}
	gate <- struct{}{}
	WaitForRecordingUploads()

	failed := ReadRecordingMeta(recordingsDir, "rec_state")
	if failed == nil || failed.StorageState != "failed" || failed.StorageError == "" {
		t.Fatalf("failed storageState = %#v", failed)
	}
	if failed.Storage != nil {
		t.Fatalf("failed upload should not record storage meta: %#v", failed.Storage)
	}

	modeMu.Lock()
	failPuts = false
	blockNext = true
	modeMu.Unlock()
	enqueueRecordingUploadTask(recordingsDir, storage, "rec_state")
	retrying := ReadRecordingMeta(recordingsDir, "rec_state")
	if retrying == nil || retrying.StorageState != "uploading" || retrying.StorageError != "" {
		t.Fatalf("retrying storageState = %#v", retrying)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("retry upload request never reached server")
	}
	gate <- struct{}{}
	WaitForRecordingUploads()

	remote := ReadRecordingMeta(recordingsDir, "rec_state")
	if remote == nil || remote.StorageState != "remote" || remote.StorageError != "" ||
		remote.Storage == nil || remote.Storage.UploadedAt == "" {
		t.Fatalf("remote storageState = %#v", remote)
	}
	if _, err := os.Stat(RecordingFilePath(recordingsDir, "rec_state", RecordingVideoFile)); err != nil {
		t.Fatalf("local media should remain during grace period: %v", err)
	}
}

func TestS3PutFileRetriesAfterDroppedConnection(t *testing.T) {
	var attempts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&attempts, 1) == 1 {
			conn, _, _ := w.(http.Hijacker).Hijack()
			_ = conn.Close() // transient drop mid-request
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	client, err := NewS3Client(srv.URL, "auto", "b", "AKIAEXAMPLE", "secret", "")
	if err != nil {
		t.Fatal(err)
	}
	localPath := filepath.Join(t.TempDir(), "video.mp4")
	if err := os.WriteFile(localPath, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := client.PutFile(context.Background(), "k/video.mp4", localPath, "video/mp4"); err != nil {
		t.Fatalf("PutFile should retry after a dropped connection: %v", err)
	}
	if atomic.LoadInt32(&attempts) != 2 {
		t.Fatalf("attempts = %d", attempts)
	}
}
