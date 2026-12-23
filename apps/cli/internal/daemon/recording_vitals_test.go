package daemon

import "testing"

func TestRecordingVitalsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	rec := NewActiveRecording(StartActiveRecordingOptions{RecordingsDir: dir, ID: "vit1", SessionID: "vit1", Platform: "ios", Device: "iPhone"})
	if err := rec.Initialize(); err != nil {
		t.Fatal(err)
	}
	rec.mu.Lock()
	rec.vitals = []VitalsSample{{T: rec.RecordedAtMs + 2000, CPU: 12.5, MemBytes: 1 << 30}}
	rec.mu.Unlock()
	if _, err := rec.Finalize(); err != nil {
		t.Fatal(err)
	}
	got := ReadRecordingVitals(dir, "vit1")
	if len(got) != 1 || got[0].T != 2000 || got[0].CPU != 12.5 {
		t.Fatalf("unexpected vitals: %+v", got)
	}
	if len(ReadRecordingVitals(dir, "missing")) != 0 {
		t.Fatal("expected empty for missing")
	}
}
