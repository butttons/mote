package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const recordingStorageRedirectTTL = 15 * time.Minute

var recordingUploadState = struct {
	mu     sync.Mutex
	active map[string]bool
	wg     sync.WaitGroup
}{active: map[string]bool{}}

func recordingObjectPrefix(prefix, id string) string {
	clean := strings.TrimLeft(strings.TrimSpace(prefix), "/")
	if clean != "" && !strings.HasSuffix(clean, "/") {
		clean += "/"
	}
	return clean + id + "/"
}

func recordingStorageKeyPrefix(meta *RecordingMeta, fallbackPrefix, id string) string {
	if meta != nil && meta.Storage != nil && strings.TrimSpace(meta.Storage.Prefix) != "" {
		prefix := strings.TrimLeft(strings.TrimSpace(meta.Storage.Prefix), "/")
		if !strings.HasSuffix(prefix, "/") {
			prefix += "/"
		}
		return prefix
	}
	return recordingObjectPrefix(fallbackPrefix, id)
}

func recordingStorageHasFile(meta *RecordingMeta, filename string) bool {
	if meta == nil || meta.Storage == nil {
		return false
	}
	for _, name := range meta.Storage.Files {
		if name == filename {
			return true
		}
	}
	return false
}

func recordingStorageContentType(filename string) string {
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".mp4":
		return "video/mp4"
	case ".png":
		return "image/png"
	case ".json":
		return "application/json"
	case ".ndjson":
		return "application/x-ndjson"
	}
	return "application/octet-stream"
}

func recordingUploadCandidates(dir string) []string {
	names := []string{RecordingVideoFile, RecordingThumbFile, RecordingMarkersFile, RecordingLogsFile, RecordingVitalsFile}
	seen := map[string]bool{}
	for _, name := range names {
		seen[name] = true
	}
	entries, err := os.ReadDir(dir)
	if err == nil {
		transcoded := []string{}
		for _, entry := range entries {
			name := entry.Name()
			if seen[name] || entry.IsDir() {
				continue
			}
			if strings.HasPrefix(name, "video-") && strings.HasSuffix(name, ".mp4") {
				transcoded = append(transcoded, name)
			}
		}
		sort.Strings(transcoded)
		names = append(names, transcoded...)
	}
	names = append(names, RecordingMetaFile)
	return names
}

func updateRecordingMetaRaw(recordingsDir, id string, mutate func(map[string]any)) error {
	path := RecordingFilePath(recordingsDir, id, RecordingMetaFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	raw, err := decodeJSONObject(data)
	if err != nil {
		return err
	}
	mutate(raw)
	encoded, err := marshalJSONIndent(raw)
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	tmpPath := fmt.Sprintf("%s.%d.%s.tmp", path, os.Getpid(), randomHex(4))
	if err := os.WriteFile(tmpPath, encoded, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func updateRecordingStorageMeta(recordingsDir, id string, storageMeta RecordingStorageMeta) error {
	return updateRecordingMetaRaw(recordingsDir, id, func(raw map[string]any) {
		raw["storage"] = storageMeta
		raw["storageState"] = "remote"
		delete(raw, "storageError")
		delete(raw, "uploadError")
	})
}

func updateRecordingUploadState(recordingsDir, id, state, errMsg string) error {
	return updateRecordingMetaRaw(recordingsDir, id, func(raw map[string]any) {
		raw["storageState"] = state
		if state == "failed" && errMsg != "" {
			raw["storageError"] = errMsg
			raw["uploadError"] = errMsg
		} else {
			delete(raw, "storageError")
			delete(raw, "uploadError")
		}
	})
}

func deleteLocalRecordingMedia(recordingsDir, id string) {
	dir := RecordingDirFor(recordingsDir, id)
	for _, name := range []string{RecordingThumbFile, RecordingMarkersFile, RecordingLogsFile, RecordingVitalsFile} {
		_ = os.Remove(RecordingFilePath(recordingsDir, id, name))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		_ = os.Remove(RecordingFilePath(recordingsDir, id, RecordingVideoFile))
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, "video") && strings.HasSuffix(name, ".mp4") {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// prepareRecordingUploadVariants transcodes each configured quality that is
// missing locally so it is uploaded with the original. Failures are logged and
// skipped: the player falls back to Original for any variant not in storage.
func prepareRecordingUploadVariants(dir string, variants []RecordingResolution) {
	sourcePath := filepath.Join(dir, RecordingVideoFile)
	if info, err := os.Stat(sourcePath); err != nil || !info.Mode().IsRegular() {
		return
	}
	for _, res := range variants {
		if res == ResolutionOriginal {
			continue
		}
		outPath := filepath.Join(dir, RecordingTranscodedVideoFile(res))
		if info, err := os.Stat(outPath); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
			continue
		}
		if apiErr := recordingVariantTranscoder(sourcePath, outPath, res); apiErr != nil {
			fmt.Fprintf(os.Stderr, "[mote] failed to transcode %s variant for %s: %s\n", res, filepath.Base(dir), apiErr.Message)
		}
	}
}

// recordingVariantTranscoder is swapped in tests to avoid running ffmpeg.
var recordingVariantTranscoder = transcodeRecordingVideo

func uploadRecordingToStorage(recordingsDir string, storage RecordingStorageConfig, id string) error {
	if !storage.IsConfigured() {
		return nil
	}
	dir := RecordingDirFor(recordingsDir, id)
	if info, err := os.Stat(RecordingFilePath(recordingsDir, id, RecordingMetaFile)); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("recording meta.json not found")
	}
	client, err := NewS3ClientFromConfig(storage)
	if err != nil {
		return err
	}
	prepareRecordingUploadVariants(dir, storage.UploadVariants)
	objectPrefix := recordingObjectPrefix(storage.Prefix, id)
	uploadedFiles := []string{}
	for _, name := range recordingUploadCandidates(dir) {
		localPath := filepath.Join(dir, name)
		info, err := os.Stat(localPath)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if err := client.PutFile(context.Background(), objectPrefix+name, localPath, recordingStorageContentType(name)); err != nil {
			return fmt.Errorf("upload %s: %w", name, err)
		}
		if name != RecordingMetaFile {
			uploadedFiles = append(uploadedFiles, name)
		}
	}
	storageMeta := RecordingStorageMeta{
		Provider:   "s3",
		Bucket:     storage.Bucket,
		Prefix:     objectPrefix,
		UploadedAt: time.Now().UTC().Format(time.RFC3339),
		Files:      uploadedFiles,
	}
	if err := updateRecordingStorageMeta(recordingsDir, id, storageMeta); err != nil {
		return err
	}
	if storage.DeleteLocalAfterUpload && storage.LocalGracePeriodSec <= 0 {
		deleteLocalRecordingMedia(recordingsDir, id)
	}
	return nil
}

func enqueueRecordingUploadTask(recordingsDir string, storage RecordingStorageConfig, id string) {
	if !storage.IsConfigured() || !IsSafeRecordingID(id) || strings.TrimSpace(recordingsDir) == "" {
		return
	}
	if meta := ReadRecordingMeta(recordingsDir, id); meta != nil && meta.Storage != nil && strings.TrimSpace(meta.Storage.UploadedAt) != "" {
		return
	}
	key := recordingsDir + "\x00" + id
	recordingUploadState.mu.Lock()
	if recordingUploadState.active[key] {
		recordingUploadState.mu.Unlock()
		return
	}
	recordingUploadState.active[key] = true
	recordingUploadState.wg.Add(1)
	// Write the state before releasing the lock so a concurrent enqueue that
	// sees active[key] also sees "uploading" on disk.
	if err := updateRecordingUploadState(recordingsDir, id, "uploading", ""); err != nil {
		fmt.Fprintf(os.Stderr, "[mote] failed to mark recording %s uploading: %v\n", id, err)
	}
	recordingUploadState.mu.Unlock()
	go func() {
		defer recordingUploadState.wg.Done()
		defer func() {
			recordingUploadState.mu.Lock()
			delete(recordingUploadState.active, key)
			recordingUploadState.mu.Unlock()
		}()
		if err := uploadRecordingToStorage(recordingsDir, storage, id); err != nil {
			if stateErr := updateRecordingUploadState(recordingsDir, id, "failed", err.Error()); stateErr != nil {
				fmt.Fprintf(os.Stderr, "[mote] failed to mark recording %s upload failed: %v\n", id, stateErr)
			}
			fmt.Fprintf(os.Stderr, "[mote] failed to upload recording %s to %s: %v\n", id, storage.Bucket, err)
		}
	}()
}

// WaitForRecordingUploads blocks until all in-flight background uploads finish.
func WaitForRecordingUploads() {
	recordingUploadState.wg.Wait()
}

func parseRecordingUploadedAt(raw string) (time.Time, bool) {
	if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return parsed.UTC(), true
	}
	if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
		return parsed.UTC(), true
	}
	return time.Time{}, false
}

func cleanupOffloadedRecordingMedia(recordingsDir string, storage RecordingStorageConfig, nowMs int64) {
	if !storage.IsConfigured() || !storage.DeleteLocalAfterUpload || strings.TrimSpace(recordingsDir) == "" {
		return
	}
	if nowMs == 0 {
		nowMs = time.Now().UnixMilli()
	}
	graceMs := int64(storage.LocalGracePeriodSec) * 1000
	if graceMs < 0 {
		graceMs = 0
	}
	entries, err := os.ReadDir(recordingsDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := entry.Name()
		if !IsSafeRecordingID(id) {
			continue
		}
		meta := ReadRecordingMeta(recordingsDir, id)
		if meta == nil || meta.Storage == nil || !strings.EqualFold(strings.TrimSpace(meta.Storage.Provider), "s3") {
			continue
		}
		uploadedAt, ok := parseRecordingUploadedAt(meta.Storage.UploadedAt)
		if !ok {
			continue
		}
		if nowMs-uploadedAt.UnixMilli() < graceMs {
			continue
		}
		deleteLocalRecordingMedia(recordingsDir, id)
	}
}

func recoverPendingRecordingUploads(recordingsDir string, storage RecordingStorageConfig) {
	if !storage.IsConfigured() || strings.TrimSpace(recordingsDir) == "" {
		return
	}
	cleanupOffloadedRecordingMedia(recordingsDir, storage, time.Now().UnixMilli())
	entries, err := os.ReadDir(recordingsDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := entry.Name()
		if !IsSafeRecordingID(id) {
			continue
		}
		videoPath := RecordingFilePath(recordingsDir, id, RecordingVideoFile)
		info, err := os.Stat(videoPath)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		meta := ReadRecordingMeta(recordingsDir, id)
		if meta == nil {
			continue
		}
		if meta.Storage != nil && strings.TrimSpace(meta.Storage.UploadedAt) != "" {
			continue
		}
		enqueueRecordingUploadTask(recordingsDir, storage, id)
	}
}

func presignRecordingStorageObject(storage RecordingStorageConfig, meta *RecordingMeta, id, filename string, ttl time.Duration) (string, error) {
	client, err := NewS3ClientFromConfig(storage)
	if err != nil {
		return "", err
	}
	keyPrefix := recordingStorageKeyPrefix(meta, storage.Prefix, id)
	return client.PresignGetURL(keyPrefix+filename, ttl)
}

func deleteRecordingStorageObjects(recordingsDir string, storage RecordingStorageConfig, meta *RecordingMeta, id string) {
	if !storage.IsConfigured() || meta == nil || meta.Storage == nil || !strings.EqualFold(strings.TrimSpace(meta.Storage.Provider), "s3") {
		return
	}
	client, err := NewS3ClientFromConfig(storage)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[mote] failed to delete remote recording %s: %v\n", id, err)
		return
	}
	keyPrefix := recordingStorageKeyPrefix(meta, storage.Prefix, id)
	nameSet := map[string]bool{RecordingMetaFile: true}
	for _, name := range meta.Storage.Files {
		if strings.TrimSpace(name) != "" {
			nameSet[name] = true
		}
	}
	names := make([]string, 0, len(nameSet))
	for name := range nameSet {
		names = append(names, name)
	}
	sort.Strings(names)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, name := range names {
		if err := client.DeleteObject(ctx, keyPrefix+name); err != nil {
			fmt.Fprintf(os.Stderr, "[mote] failed to delete remote recording object %s%s: %v\n", keyPrefix, name, err)
		}
	}
}

func deleteRecordingVideoStorageObjects(recordingsDir string, storage RecordingStorageConfig, meta *RecordingMeta, id string) {
	if !storage.IsConfigured() || meta == nil || meta.Storage == nil || !strings.EqualFold(strings.TrimSpace(meta.Storage.Provider), "s3") {
		return
	}
	client, err := NewS3ClientFromConfig(storage)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[mote] failed to delete remote recording videos %s: %v\n", id, err)
		return
	}
	keyPrefix := recordingStorageKeyPrefix(meta, storage.Prefix, id)
	nameSet := map[string]bool{}
	for _, name := range meta.Storage.Files {
		if isRecordingVideoFile(name) {
			nameSet[name] = true
		}
	}
	if len(nameSet) == 0 {
		return
	}
	names := make([]string, 0, len(nameSet))
	for name := range nameSet {
		names = append(names, name)
	}
	sort.Strings(names)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, name := range names {
		if err := client.DeleteObject(ctx, keyPrefix+name); err != nil {
			fmt.Fprintf(os.Stderr, "[mote] failed to delete remote recording video %s%s: %v\n", keyPrefix, name, err)
		}
	}
}
