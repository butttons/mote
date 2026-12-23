package daemon

import (
	"context"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Newer iOS simulator runtimes (seen on iOS 27) restart their whole userspace
// (launchd_sim, SpringBoard, backboardd) a minute or so after a fresh clone first
// boots, and backboardd can also restart independently. Helpers attached before
// that (HID input, video, AX tree, screenshot, persistent driver) stay bound to
// the dead instance: input reports success but never lands, and video only emits
// idle heartbeats. The watcher notices launchd_sim or backboardd PID changes and
// reattaches everything.

var launchdSimUDIDRegex = regexp.MustCompile(`/Devices/([0-9A-Fa-f-]{36})/`)

type iosUserspacePids struct {
	launchdSim int
	backboardd int
}

// parseIosUserspacePids maps simulator UDID -> {launchd_sim PID, backboardd PID}
// from `ps -axo pid=,ppid=,command=`.
func parseIosUserspacePids(psOut string) map[string]iosUserspacePids {
	out := map[string]iosUserspacePids{}
	launchdToUDID := map[int]string{}
	type procRow struct {
		pid  int
		ppid int
		cmd  string
	}
	var rows []procRow
	for _, line := range strings.Split(psOut, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.Contains(line, "launchd_sim") && !strings.Contains(line, "backboardd") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil {
			continue
		}
		ppid, err := strconv.Atoi(fields[1])
		if err != nil {
			continue
		}
		cmd := strings.Join(fields[2:], " ")
		rows = append(rows, procRow{pid: pid, ppid: ppid, cmd: cmd})
		if strings.Contains(cmd, "launchd_sim") {
			if m := launchdSimUDIDRegex.FindStringSubmatch(cmd); m != nil {
				u := strings.ToUpper(m[1])
				entry := out[u]
				entry.launchdSim = pid
				out[u] = entry
				launchdToUDID[pid] = u
			}
		}
	}
	for _, r := range rows {
		if r.ppid <= 0 || !strings.Contains(r.cmd, "backboardd") {
			continue
		}
		if u, ok := launchdToUDID[r.ppid]; ok {
			entry := out[u]
			entry.backboardd = r.pid
			out[u] = entry
		}
	}
	return out
}

// parseLaunchdSimPids maps simulator UDID -> launchd_sim PID from `ps` output.
func parseLaunchdSimPids(psOut string) map[string]int {
	parsed := parseIosUserspacePids(psOut)
	out := make(map[string]int, len(parsed))
	for u, p := range parsed {
		if p.launchdSim > 0 {
			out[u] = p.launchdSim
		}
	}
	return out
}

// iosRestartTracker remembers the last launchd_sim and backboardd PIDs per UDID
// and reports UDIDs where either PID changed since the previous observation.
type iosRestartTracker struct {
	last map[string]iosUserspacePids
}

func (t *iosRestartTracker) observe(active []string, pids map[string]int) []string {
	converted := make(map[string]iosUserspacePids, len(pids))
	for u, pid := range pids {
		converted[strings.ToUpper(u)] = iosUserspacePids{launchdSim: pid}
	}
	return t.observeUserspace(active, converted)
}

func (t *iosRestartTracker) observeUserspace(active []string, pids map[string]iosUserspacePids) []string {
	if t.last == nil {
		t.last = map[string]iosUserspacePids{}
	}
	var restarted []string
	keep := map[string]iosUserspacePids{}
	for _, udid := range active {
		u := strings.ToUpper(udid)
		cur, ok := pids[u]
		if !ok || cur.launchdSim == 0 {
			if prev, had := t.last[u]; had {
				keep[u] = prev
			}
			continue
		}
		prev, had := t.last[u]
		launchdChanged := had && prev.launchdSim != 0 && prev.launchdSim != cur.launchdSim
		backboardChanged := had && prev.backboardd != 0 && cur.backboardd != 0 && prev.backboardd != cur.backboardd
		if launchdChanged || backboardChanged {
			restarted = append(restarted, udid)
		}
		if cur.backboardd == 0 && had && !launchdChanged {
			// backboardd briefly absent mid-restart: remember the old PID.
			cur.backboardd = prev.backboardd
		}
		keep[u] = cur
	}
	t.last = keep
	return restarted
}

func (s *daemonServer) watchIosUserspaceRestarts(ctx context.Context, onRestart func(sess Session)) {
	if runtime.GOOS != "darwin" {
		return
	}
	tracker := &iosRestartTracker{}
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		var running []Session
		var udids []string
		for _, sess := range s.manager.ListSessions() {
			if sess.Platform == "ios" && sess.Status == "running" && sess.Device.UDID != "" {
				running = append(running, sess)
				udids = append(udids, sess.Device.UDID)
			}
		}
		if len(running) == 0 {
			tracker.observeUserspace(nil, nil)
			continue
		}
		out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,command=").Output()
		if err != nil {
			continue
		}
		restarted := tracker.observeUserspace(udids, parseIosUserspacePids(string(out)))
		for _, udid := range restarted {
			for _, sess := range running {
				if strings.EqualFold(sess.Device.UDID, udid) {
					onRestart(sess)
				}
			}
		}
	}
}
