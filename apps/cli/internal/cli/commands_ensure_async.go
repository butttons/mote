package cli

import (
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"net/url"
	"strings"
	"time"
)

type installJobResponse struct {
	OK            bool   `json:"ok"`
	JobID         string `json:"jobId"`
	Status        string `json:"status"`
	Stage         string `json:"stage"`
	ProgressBytes int64  `json:"progressBytes"`
	TotalBytes    int64  `json:"totalBytes"`
	Error         string `json:"error,omitempty"`
	BundleID      string `json:"bundleId,omitempty"`
}

type installProgressPrinter struct {
	w        io.Writer
	enabled  bool
	lastLine string
	finished bool
}

func newInstallProgressPrinter(w io.Writer) *installProgressPrinter {
	return &installProgressPrinter{w: w, enabled: isTerminalWriter(w)}
}

func (p *installProgressPrinter) update(job installJobResponse) {
	if p == nil || !p.enabled || p.finished {
		return
	}
	line := formatInstallProgressLine(job)
	if line == "" || line == p.lastLine {
		return
	}
	p.lastLine = line
	fmt.Fprintf(p.w, "\r\x1b[2K%s", line)
}

func (p *installProgressPrinter) finish() {
	if p == nil || !p.enabled || p.finished || p.lastLine == "" {
		return
	}
	p.finished = true
	fmt.Fprintln(p.w)
}

func formatInstallProgressLine(job installJobResponse) string {
	stage := strings.TrimSpace(job.Stage)
	if stage == "" {
		stage = strings.ToLower(strings.TrimSpace(job.Status))
	}
	if stage == "" {
		stage = "installing"
	}
	if job.TotalBytes > 0 {
		pct := job.ProgressBytes * 100 / job.TotalBytes
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		return fmt.Sprintf("Installing: %s %d%% (%s / %s)", stage, pct, formatInstallBytes(job.ProgressBytes), formatInstallBytes(job.TotalBytes))
	}
	if job.ProgressBytes > 0 {
		return fmt.Sprintf("Installing: %s (%s)", stage, formatInstallBytes(job.ProgressBytes))
	}
	return fmt.Sprintf("Installing: %s", stage)
}

func formatInstallBytes(bytes int64) string {
	if bytes < 0 {
		bytes = 0
	}
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := int64(unit), 0
	for value := bytes / unit; value >= unit; value /= unit {
		div *= unit
		exp++
	}
	units := []string{"KB", "MB", "GB", "TB"}
	if exp >= len(units) {
		exp = len(units) - 1
	}
	return fmt.Sprintf("%.1f %s", float64(bytes)/float64(div), units[exp])
}

// installAppOnSession starts an async install job and polls GET /install/:jobId
// until the job finishes.
func installAppOnSession(targetHost client.Host, sessionID string, payload map[string]any, stderr io.Writer) error {
	asyncPayload := map[string]any{}
	for key, value := range payload {
		asyncPayload[key] = value
	}
	asyncPayload["async"] = true
	statusCode, raw, err := client.RequestJSONWithStatus("POST", client.SessionURL(targetHost, sessionID, "/install")+"?async=true", asyncPayload, 60_000, targetHost.Token)
	if err != nil {
		return err
	}
	if statusCode != 202 {
		return nil
	}
	var job installJobResponse
	if err := json.Unmarshal(raw, &job); err != nil {
		return fmt.Errorf("invalid async install response: %v", err)
	}
	if strings.TrimSpace(job.JobID) == "" {
		return fmt.Errorf("async install response did not include a jobId")
	}
	progress := newInstallProgressPrinter(stderr)
	progress.update(job)
	deadline := time.Now().Add(30 * time.Minute)
	pollURL := client.SessionURL(targetHost, sessionID, "/install/"+url.PathEscape(job.JobID))
	for {
		switch job.Status {
		case "done":
			progress.finish()
			return nil
		case "error":
			progress.finish()
			message := strings.TrimSpace(job.Error)
			if message == "" {
				message = fmt.Sprintf("install job %s failed", job.JobID)
			}
			return fmt.Errorf("%s", message)
		}
		if time.Now().After(deadline) {
			progress.finish()
			return fmt.Errorf("timed out waiting for install job %s", job.JobID)
		}
		pollRaw, pollErr := client.RequestJSON("GET", pollURL, nil, 30_000, targetHost.Token)
		if pollErr != nil {
			progress.finish()
			return pollErr
		}
		var next installJobResponse
		if err := json.Unmarshal(pollRaw, &next); err != nil {
			progress.finish()
			return fmt.Errorf("invalid install job response: %v", err)
		}
		job = next
		progress.update(job)
		if job.Status != "done" && job.Status != "error" {
			time.Sleep(time.Second)
		}
	}
}
