package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

type ShareJobStatus struct {
	JobID       string            `json:"jobId"`
	RecordingID string            `json:"recordingId"`
	Status      string            `json:"status"` // "running", "done", "error"
	Stage       string            `json:"stage"`
	Result      *CloudShareResult `json:"result,omitempty"`
	Error       string            `json:"error,omitempty"`
	CreatedAt   string            `json:"createdAt"`
	UpdatedAt   string            `json:"updatedAt"`
}

var shareJobsStore = struct {
	mu   sync.RWMutex
	jobs map[string]*ShareJobStatus
}{
	jobs: map[string]*ShareJobStatus{},
}

func newShareJobID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "sh_" + hex.EncodeToString(b[:])
}

func createShareJob(recordingID string) *ShareJobStatus {
	now := time.Now().UTC().Format(time.RFC3339)
	job := &ShareJobStatus{
		JobID:       newShareJobID(),
		RecordingID: recordingID,
		Status:      "running",
		Stage:       "queued",
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	shareJobsStore.mu.Lock()
	shareJobsStore.jobs[job.JobID] = job
	// Prune old completed jobs to avoid unbounded growth.
	if len(shareJobsStore.jobs) > 200 {
		for id, j := range shareJobsStore.jobs {
			if j.Status != "running" {
				if t, err := time.Parse(time.RFC3339, j.UpdatedAt); err == nil && time.Since(t) > 1*time.Hour {
					delete(shareJobsStore.jobs, id)
				}
			}
		}
	}
	shareJobsStore.mu.Unlock()
	return job
}

func updateShareJob(jobID, status, stage string, result *CloudShareResult, errMsg string) {
	now := time.Now().UTC().Format(time.RFC3339)
	shareJobsStore.mu.Lock()
	if job, ok := shareJobsStore.jobs[jobID]; ok {
		if status != "" {
			job.Status = status
		}
		if stage != "" {
			job.Stage = stage
		}
		if result != nil {
			job.Result = result
		}
		if errMsg != "" {
			job.Error = errMsg
		}
		job.UpdatedAt = now
	}
	shareJobsStore.mu.Unlock()
}

func getShareJob(recordingID, jobID string) *ShareJobStatus {
	shareJobsStore.mu.RLock()
	defer shareJobsStore.mu.RUnlock()
	job, ok := shareJobsStore.jobs[jobID]
	if !ok || (recordingID != "" && job.RecordingID != recordingID) {
		return nil
	}
	copy := *job
	return &copy
}
