package daemon

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestPrepareRecordingUploadVariantsTranscodesMissingOnly(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, RecordingVideoFile), []byte("SRC"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, RecordingTranscodedVideoFile(Resolution720p)), []byte("CACHED"), 0o644); err != nil {
		t.Fatal(err)
	}
	var calls []RecordingResolution
	prev := recordingVariantTranscoder
	recordingVariantTranscoder = func(_, out string, res RecordingResolution) *ApiError {
		calls = append(calls, res)
		return nil
	}
	defer func() { recordingVariantTranscoder = prev }()

	prepareRecordingUploadVariants(dir, []RecordingResolution{Resolution1080p, Resolution720p, Resolution540p})
	if want := []RecordingResolution{Resolution1080p, Resolution540p}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("transcoded %v, want %v", calls, want)
	}
}

func TestParseRecordingUploadVariants(t *testing.T) {
	got, ok := ParseRecordingUploadVariants([]any{"540p", "1080p", "540p"})
	if !ok || !reflect.DeepEqual(got, []RecordingResolution{Resolution1080p, Resolution540p}) {
		t.Fatalf("got %v %v", got, ok)
	}
	if got, ok := ParseRecordingUploadVariants([]any{}); !ok || len(got) != 0 {
		t.Fatalf("empty list should be valid, got %v %v", got, ok)
	}
	if _, ok := ParseRecordingUploadVariants([]any{"original"}); ok {
		t.Fatal("original must be rejected")
	}
	next, apiErr := applyRecordingStoragePatch(defaultRecordingStorageConfig(), map[string]any{"uploadVariants": []any{"720p"}})
	if apiErr != nil || !reflect.DeepEqual(next.UploadVariants, []RecordingResolution{Resolution720p}) {
		t.Fatalf("patch = %v %v", next.UploadVariants, apiErr)
	}
	if _, apiErr := applyRecordingStoragePatch(defaultRecordingStorageConfig(), map[string]any{"uploadVariants": "nope"}); apiErr == nil {
		t.Fatal("expected invalid patch error")
	}
}

func TestRecordingUploadVariantsPersist(t *testing.T) {
	dir := t.TempDir()
	settings := HostConfig{RecordingStorage: defaultRecordingStorageConfig()}
	settings.RecordingStorage.UploadVariants = []RecordingResolution{Resolution540p}
	if err := WritePersistedHostSettings(dir, settings); err != nil {
		t.Fatal(err)
	}
	storage, ok := readPersistedRecordingStorage(dir)
	if !ok || !reflect.DeepEqual(storage.UploadVariants, []RecordingResolution{Resolution540p}) {
		t.Fatalf("persisted variants = %v", storage.UploadVariants)
	}
}
