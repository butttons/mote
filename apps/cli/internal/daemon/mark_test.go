package daemon

import (
	"testing"
)

func TestAddMarkWritesSingleMarker(t *testing.T) {
	dir := t.TempDir()
	rec := &ActiveRecording{
		ID:           "sess_mark",
		SessionID:    "sess_mark",
		Dir:          dir,
		RecordedAtMs: 1000,
	}
	sm := &SessionManager{
		records: map[string]*sessionRecord{
			"sess_mark": {state: sessionState{}},
		},
		activeRecordings: map[string]*ActiveRecording{
			"sess_mark": rec,
		},
	}

	marker, apiErr := sm.AddMark("sess_mark", "start", "agent")
	if apiErr != nil {
		t.Fatalf("AddMark failed: %v", apiErr)
	}
	if marker.Kind != "mark" || marker.Label != "start" {
		t.Fatalf("unexpected marker: %+v", marker)
	}

	if len(rec.markers) != 1 {
		t.Fatalf("expected exactly 1 mark in active recording, got %d: %+v", len(rec.markers), rec.markers)
	}
	if rec.markers[0].Kind != "mark" || rec.markers[0].Label != "start" {
		t.Fatalf("unexpected rec.markers[0]: %+v", rec.markers[0])
	}
}
