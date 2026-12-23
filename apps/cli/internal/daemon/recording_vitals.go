package daemon

import (
	"context"
	"encoding/json"
	"os"
	"time"
)

// RecordingVitalsFile holds the CPU/memory samples captured while a session was recorded.
const RecordingVitalsFile = "vitals.json"

const recordingVitalsInterval = 2 * time.Second

// ReadRecordingVitals returns the saved samples (T = ms since the recording's start), or an empty list.
func ReadRecordingVitals(recordingsDir, id string) []VitalsSample {
	if !IsSafeRecordingID(id) {
		return []VitalsSample{}
	}
	data, err := os.ReadFile(RecordingFilePath(recordingsDir, id, RecordingVitalsFile))
	if err != nil {
		return []VitalsSample{}
	}
	var samples []VitalsSample
	if json.Unmarshal(data, &samples) != nil || samples == nil {
		return []VitalsSample{}
	}
	return samples
}

// StartVitalsSampler samples device vitals every couple of seconds until the
// recording is finalized. `sample` returns false when no reading is available.
func (r *ActiveRecording) StartVitalsSampler(sample func() (VitalsSample, bool)) {
	r.mu.Lock()
	if r.finalized || r.vitalsDone != nil {
		r.mu.Unlock()
		return
	}
	done := make(chan struct{})
	r.vitalsDone = done
	r.mu.Unlock()
	go func() {
		ticker := time.NewTicker(recordingVitalsInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if s, ok := sample(); ok {
					r.mu.Lock()
					if !r.finalized && (len(r.vitals) == 0 || r.vitals[len(r.vitals)-1].T != s.T) {
						r.vitals = append(r.vitals, s)
					}
					r.mu.Unlock()
				}
			}
		}
	}()
}

// writeVitalsLocked stops the sampler and saves samples relative to `originMs`.
func (r *ActiveRecording) writeVitalsLocked(originMs int64) {
	if r.vitalsDone != nil {
		close(r.vitalsDone)
		r.vitalsDone = nil
	}
	if len(r.vitals) == 0 {
		return
	}
	out := make([]VitalsSample, 0, len(r.vitals))
	for _, s := range r.vitals {
		t := s.T - originMs
		if t < 0 {
			continue // before the first video frame
		}
		out = append(out, VitalsSample{T: t, CPU: s.CPU, MemBytes: s.MemBytes, App: s.App})
	}
	if data, err := json.Marshal(out); err == nil {
		_ = os.WriteFile(RecordingFilePath(r.recordingsDir, r.ID, RecordingVitalsFile), data, 0o644)
	}
}

// ReadRecordingVitalsOffloaded reads vitals locally, falling back to object storage.
func ReadRecordingVitalsOffloaded(ctx context.Context, recordingsDir string, storage RecordingStorageConfig, meta *RecordingMeta, id string) []VitalsSample {
	if local := ReadRecordingVitals(recordingsDir, id); len(local) > 0 || meta == nil {
		return local
	}
	data, err := readShareRecordingFile(ctx, ShareRecordingOptions{RecordingsDir: recordingsDir, ID: id, Storage: storage}, meta, RecordingVitalsFile)
	if err != nil {
		return []VitalsSample{}
	}
	var samples []VitalsSample
	if json.Unmarshal(data, &samples) != nil || samples == nil {
		return []VitalsSample{}
	}
	return samples
}
