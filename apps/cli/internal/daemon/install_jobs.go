package daemon

import (
	"fmt"
	"os"
)

// InstallProgressFunc reports async/sync app install progress.
// progressBytes is the number of downloaded bytes (0 when not applicable).
type InstallProgressFunc func(stage string, progressBytes, totalBytes int64)

// InstallJobStatus is returned by POST /api/sessions/:id/install?async=true and
// GET /api/sessions/:id/install/:jobId.
type InstallJobStatus struct {
	OK            bool   `json:"ok"`
	JobID         string `json:"jobId"`
	Status        string `json:"status"`
	Stage         string `json:"stage"`
	ProgressBytes int64  `json:"progressBytes"`
	TotalBytes    int64  `json:"totalBytes"`
	Error         string `json:"error,omitempty"`
	BundleID      string `json:"bundleId,omitempty"`
	Cached        bool   `json:"cached,omitempty"`
}

type installJobRecord struct {
	sessionID string
	job       InstallJobStatus
}

func cloneInstallJob(job InstallJobStatus) InstallJobStatus {
	return job
}

func (s *SessionManager) StartInstallJob(sessionID string, request InstallAppRequest, cleanupDir string) (*InstallJobStatus, *ApiError) {
	s.mu.Lock()
	record := s.records[sessionID]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(sessionID)
	}
	if record.state.status != "running" && record.state.status != "idle" {
		status := record.state.status
		s.mu.Unlock()
		return nil, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", sessionID, status), nil)
	}
	s.mu.Unlock()

	jobID := "job_" + randomHex(8)
	job := InstallJobStatus{
		OK:     true,
		JobID:  jobID,
		Status: "running",
		Stage:  "downloading",
	}
	s.installJobsMu.Lock()
	if s.installJobs == nil {
		s.installJobs = map[string]*installJobRecord{}
	}
	s.installJobs[jobID] = &installJobRecord{sessionID: sessionID, job: job}
	s.installJobsMu.Unlock()

	request.OnProgress = func(stage string, progressBytes, totalBytes int64) {
		s.updateInstallJob(jobID, stage, progressBytes, totalBytes)
	}

	go func() {
		if cleanupDir != "" {
			defer os.RemoveAll(cleanupDir)
		}
		result, apiErr := s.InstallApp(sessionID, request, "agent")
		s.finishInstallJob(jobID, result, apiErr)
	}()

	snapshot := cloneInstallJob(job)
	return &snapshot, nil
}

func (s *SessionManager) updateInstallJob(jobID, stage string, progressBytes, totalBytes int64) {
	s.installJobsMu.Lock()
	defer s.installJobsMu.Unlock()
	record := s.installJobs[jobID]
	if record == nil || record.job.Status != "running" {
		return
	}
	if stage != "" {
		record.job.Stage = stage
	}
	if progressBytes > 0 {
		record.job.ProgressBytes = progressBytes
	}
	if totalBytes > 0 {
		record.job.TotalBytes = totalBytes
	}
}

func (s *SessionManager) finishInstallJob(jobID string, result *InstallAppResult, apiErr *ApiError) {
	s.installJobsMu.Lock()
	defer s.installJobsMu.Unlock()
	record := s.installJobs[jobID]
	if record == nil {
		return
	}
	if apiErr != nil {
		record.job.Status = "error"
		record.job.Stage = "error"
		record.job.Error = apiErr.Message
		return
	}
	record.job.Status = "done"
	record.job.Stage = "done"
	record.job.Error = ""
	if result != nil {
		if result.BundleID != "" {
			record.job.BundleID = result.BundleID
		}
		record.job.Cached = result.Cached
	}
	if record.job.TotalBytes > 0 {
		record.job.ProgressBytes = record.job.TotalBytes
	}
}

func (s *SessionManager) GetInstallJob(sessionID, jobID string) (*InstallJobStatus, *ApiError) {
	s.installJobsMu.Lock()
	defer s.installJobsMu.Unlock()
	record := s.installJobs[jobID]
	if record == nil || record.sessionID != sessionID {
		return nil, NewApiError(404, "INSTALL_JOB_NOT_FOUND", fmt.Sprintf("Install job %s not found for session %s.", jobID, sessionID), nil)
	}
	snapshot := cloneInstallJob(record.job)
	return &snapshot, nil
}
