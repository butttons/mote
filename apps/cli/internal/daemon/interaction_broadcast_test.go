package daemon

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEmitInteractionAllowsSnapshotAndScreenshotWithoutGeometry(t *testing.T) {
	cfg := LoadConfig(nil)
	manager := NewSessionManager(SessionManagerOptions{
		Config:   cfg,
		Driver:   NewDeviceDriver(cfg, newFakeRunner()),
		Hub:      NewEventHub(),
		Hostname: "test-host",
	})
	manager.records["sess_test"] = &sessionRecord{
		state: sessionState{
			id:     "sess_test",
			status: "running",
		},
	}

	var emitted []InteractionEvent
	manager.SetInteractionBroadcaster(func(sessionID string, event InteractionEvent) {
		if sessionID == "sess_test" {
			emitted = append(emitted, event)
		}
	})

	if _, apiErr := manager.RecordActivity("sess_test", RecordActivityDraft{
		Kind:    "snapshot",
		Command: "snapshot",
		Detail:  "snapshot (12 elements)",
		Status:  "ok",
	}); apiErr != nil {
		t.Fatalf("RecordActivity snapshot failed: %v", apiErr)
	}

	manager.emitInteraction("sess_test", "agent", "", "screenshot", "Screenshot captured (shot.png)", nil)

	// Other geometry-less actions should remain suppressed.
	if _, apiErr := manager.RecordActivity("sess_test", RecordActivityDraft{
		Kind:    "open",
		Command: "open",
		Detail:  "opened com.example.app",
		Status:  "ok",
	}); apiErr != nil {
		t.Fatalf("RecordActivity open failed: %v", apiErr)
	}

	if len(emitted) != 2 {
		t.Fatalf("expected 2 emitted interaction events, got %d: %+v", len(emitted), emitted)
	}

	snap := emitted[0]
	if snap.Action != "snapshot" || snap.Geometry != nil {
		t.Fatalf("unexpected snapshot event: %+v", snap)
	}
	rawSnap, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snapshot event: %v", err)
	}
	if strings.Contains(string(rawSnap), `"geometry"`) {
		t.Fatalf("expected geometry to be omitted from snapshot JSON, got %s", string(rawSnap))
	}

	shot := emitted[1]
	if shot.Action != "screenshot" || shot.Geometry != nil {
		t.Fatalf("unexpected screenshot event: %+v", shot)
	}
	rawShot, err := json.Marshal(shot)
	if err != nil {
		t.Fatalf("marshal screenshot event: %v", err)
	}
	if strings.Contains(string(rawShot), `"geometry"`) {
		t.Fatalf("expected geometry to be omitted from screenshot JSON, got %s", string(rawShot))
	}
}
