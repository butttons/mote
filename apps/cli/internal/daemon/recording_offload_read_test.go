package daemon

import (
	"context"
	"encoding/json"
	"os"
	"testing"
)

// Regression: after upload the local markers/vitals are deleted; the detail endpoint must still return them from storage.
func TestReadRecordingMarkersAndVitalsFromStorageAfterOffload(t *testing.T) {
	fake := newTestS3Server(t)
	storage := testStorageConfig(fake.server.URL)
	dir := t.TempDir()
	id := "rec_offload"
	meta := RecordingMeta{ID: id, SessionID: id, Name: "x", Platform: "ios", Device: "iPhone", MarkerCount: 1}
	seedTestRecording(t, dir, meta, []RecordingMarker{{T: 1.5, Kind: "tap", Label: "tap 1, 2", OK: true}}, []byte("video"), nil)
	vitals, _ := json.Marshal([]VitalsSample{{T: 2000, CPU: 10, MemBytes: 1 << 20}})
	if err := os.WriteFile(RecordingFilePath(dir, id, RecordingVitalsFile), vitals, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := uploadRecordingToStorage(dir, storage, id); err != nil {
		t.Fatalf("upload: %v", err)
	}
	_ = os.Remove(RecordingFilePath(dir, id, RecordingMarkersFile))
	_ = os.Remove(RecordingFilePath(dir, id, RecordingVitalsFile))
	read := ReadRecordingMeta(dir, id)
	if read == nil || read.Storage == nil {
		t.Fatalf("meta missing storage: %+v", read)
	}
	if got := ReadRecordingMarkersOffloaded(context.Background(), dir, storage, read, id); len(got) != 1 || got[0].Label != "tap 1, 2" {
		t.Fatalf("markers from storage = %+v", got)
	}
	if got := ReadRecordingVitalsOffloaded(context.Background(), dir, storage, read, id); len(got) != 1 || got[0].CPU != 10 {
		t.Fatalf("vitals from storage = %+v", got)
	}
}
