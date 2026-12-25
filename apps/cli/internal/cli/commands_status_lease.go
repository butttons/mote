package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"math"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type hostRef struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type statusData struct {
	healthRaw   []byte
	sessionsRaw []byte
	devicesRaw  []byte
	health      client.Health
	sessions    []client.Session
	devices     []client.DeviceTemplate
}

func fetchStatusForHost(host client.Host, timeoutMs int) (statusData, error) {
	var raws [3][]byte
	var errs [3]error
	var wg sync.WaitGroup

	fetch := func(index int, path string) {
		defer wg.Done()
		raw, err := client.RequestJSON("GET", strings.TrimRight(host.URL, "/")+path, nil, timeoutMs, host.Token)
		raws[index] = raw
		errs[index] = err
	}
	wg.Add(3)
	go fetch(0, "/api/health")
	go fetch(1, "/api/sessions")
	go fetch(2, "/api/devices")
	wg.Wait()

	for _, err := range errs {
		if err != nil {
			return statusData{}, err
		}
	}

	data := statusData{
		healthRaw:   raws[0],
		sessionsRaw: raws[1],
		devicesRaw:  raws[2],
	}
	if err := json.Unmarshal(raws[0], &data.health); err != nil {
		return statusData{}, fmt.Errorf("invalid health response: %v", err)
	}
	if err := json.Unmarshal(raws[1], &data.sessions); err != nil {
		return statusData{}, fmt.Errorf("invalid sessions response: %v", err)
	}
	if err := json.Unmarshal(raws[2], &data.devices); err != nil {
		return statusData{}, fmt.Errorf("invalid devices response: %v", err)
	}
	return data, nil
}

func runStatus(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	outputFormat, err := resolveOutputFormat(args, defaultOutputFormat(stdout, true))
	if err != nil {
		return fail(stderr, "%v", err)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}

	if len(hosts) == 1 {
		host := hosts[0]
		data, err := fetchStatusForHost(host, 30_000)
		if err != nil {
			return client.FailError(stderr, err)
		}
		switch outputFormat {
		case formatJSON:
			payload := struct {
				Health   json.RawMessage `json:"health"`
				Sessions json.RawMessage `json:"sessions"`
			}{Health: json.RawMessage(data.healthRaw), Sessions: json.RawMessage(data.sessionsRaw)}
			client.PrintMarshaledJSON(stdout, payload)
		case formatToon:
			active := make([]client.Session, 0, len(data.sessions))
			for _, session := range data.sessions {
				if session.Status != "stopped" {
					active = append(active, session)
				}
			}
			fmt.Fprintln(stdout, formatStatusToon(data.health, active, data.devices, true))
		default:
			active := make([]client.Session, 0, len(data.sessions))
			for _, session := range data.sessions {
				if session.Status != "stopped" {
					active = append(active, session)
				}
			}
			fmt.Fprintln(stdout, formatStatus(data.health, active, data.devices, true))
		}
		return 0
	}

	type hostResult struct {
		host client.Host
		data statusData
		err  error
	}
	results := make([]hostResult, len(hosts))
	var wg sync.WaitGroup
	for i, host := range hosts {
		wg.Add(1)
		go func(index int, h client.Host) {
			defer wg.Done()
			data, err := fetchStatusForHost(h, 5000)
			results[index] = hostResult{host: h, data: data, err: err}
		}(i, host)
	}
	wg.Wait()

	anyOK := false
	for _, result := range results {
		if result.err == nil {
			anyOK = true
			break
		}
	}

	if outputFormat == formatJSON {
		items := make([]any, 0, len(results))
		for _, result := range results {
			ref := hostRef{Name: result.host.Name, URL: result.host.URL}
			if result.err != nil {
				items = append(items, struct {
					Host  hostRef `json:"host"`
					Error string  `json:"error"`
				}{Host: ref, Error: result.err.Error()})
				continue
			}
			items = append(items, struct {
				Host     hostRef         `json:"host"`
				Health   json.RawMessage `json:"health"`
				Sessions json.RawMessage `json:"sessions"`
				Devices  json.RawMessage `json:"devices"`
			}{
				Host:     ref,
				Health:   json.RawMessage(result.data.healthRaw),
				Sessions: json.RawMessage(result.data.sessionsRaw),
				Devices:  json.RawMessage(result.data.devicesRaw),
			})
		}
		client.PrintMarshaledJSON(stdout, struct {
			Hosts []any `json:"hosts"`
		}{Hosts: items})
	} else {
		for index, result := range results {
			if index > 0 {
				fmt.Fprintln(stdout)
			}
			if outputFormat == formatToon {
				if result.host.Name != "" {
					fmt.Fprintf(stdout, "host: %s\n", result.host.Name)
				}
				fmt.Fprintf(stdout, "url: %s\n", result.host.URL)
				if result.err != nil {
					fmt.Fprintf(stdout, "error: %s\n", result.err)
					continue
				}
				active := make([]client.Session, 0, len(result.data.sessions))
				for _, session := range result.data.sessions {
					if session.Status != "stopped" {
						active = append(active, session)
					}
				}
				fmt.Fprintln(stdout, formatStatusToon(result.data.health, active, result.data.devices, true))
				continue
			}
			fmt.Fprintf(stdout, "%s · %s\n", result.host.Name, result.host.URL)
			if result.err != nil {
				fmt.Fprintf(stdout, "  Offline: %s\n", result.err)
				continue
			}
			active := make([]client.Session, 0, len(result.data.sessions))
			for _, session := range result.data.sessions {
				if session.Status != "stopped" {
					active = append(active, session)
				}
			}
			fmt.Fprintln(stdout, formatStatus(result.data.health, active, result.data.devices, true))
		}
	}
	if anyOK {
		return 0
	}
	return 1
}

type leaseTimeout struct {
	specified bool
	value     any // int or nil
}

func parseLeaseTimeout(args ParsedArgs) (leaseTimeout, error) {
	if raw, ok := args.stringFlagAny("idle-timeout-sec", "idleTimeoutSec"); ok {
		parsed, valid := parseFiniteNumber(raw)
		if !valid || parsed <= 0 {
			return leaseTimeout{}, fmt.Errorf("--idle-timeout-sec must be a positive number.")
		}
		return leaseTimeout{specified: true, value: int(math.Round(parsed))}, nil
	}
	if raw, ok := args.stringFlagAny("idle-timeout-minutes", "idleTimeoutMinutes"); ok {
		parsed, valid := parseFiniteNumber(raw)
		if !valid || parsed <= 0 {
			return leaseTimeout{}, fmt.Errorf("--idle-timeout-minutes must be a positive number.")
		}
		return leaseTimeout{specified: true, value: int(math.Round(parsed * 60))}, nil
	}
	raw, ok := args.stringFlag("idle")
	if !ok {
		return leaseTimeout{}, nil
	}
	normalized := strings.ToLower(strings.TrimSpace(raw))
	if normalized == "off" || normalized == "none" {
		return leaseTimeout{specified: true, value: nil}, nil
	}
	match := regexp.MustCompile(`^(\d+)(s|m|h)?$`).FindStringSubmatch(normalized)
	if match == nil {
		return leaseTimeout{}, fmt.Errorf("--idle must be <seconds>, <n>m, <n>h, or off.")
	}
	amount, err := strconv.Atoi(match[1])
	if err != nil || amount <= 0 {
		return leaseTimeout{}, fmt.Errorf("--idle must be a positive duration or off.")
	}
	unit := match[2]
	if unit == "" {
		unit = "s"
	}
	multiplier := 1
	switch unit {
	case "m":
		multiplier = 60
	case "h":
		multiplier = 3600
	}
	return leaseTimeout{specified: true, value: amount * multiplier}, nil
}

type hostProbe struct {
	host    client.Host
	ok      bool
	health  client.Health
	devices []client.DeviceTemplate
	err     error
}

func probeHost(host client.Host, timeoutMs int) hostProbe {
	healthRaw, err := client.RequestJSON("GET", strings.TrimRight(host.URL, "/")+"/api/health", nil, timeoutMs, host.Token)
	if err != nil {
		return hostProbe{host: host, ok: false, err: err}
	}
	var health client.Health
	if err := json.Unmarshal(healthRaw, &health); err != nil {
		return hostProbe{host: host, ok: false, err: fmt.Errorf("invalid health response: %v", err)}
	}
	devices := []client.DeviceTemplate{}
	if devicesRaw, err := client.RequestJSON("GET", strings.TrimRight(host.URL, "/")+"/api/devices", nil, timeoutMs, host.Token); err == nil {
		var parsed []client.DeviceTemplate
		if json.Unmarshal(devicesRaw, &parsed) == nil {
			devices = parsed
		}
	}
	return hostProbe{host: host, ok: true, health: health, devices: devices}
}

func probeHosts(hosts []client.Host, timeoutMs int) []hostProbe {
	probes := make([]hostProbe, len(hosts))
	var wg sync.WaitGroup
	for i, host := range hosts {
		wg.Add(1)
		go func(index int, h client.Host) {
			defer wg.Done()
			probes[index] = probeHost(h, timeoutMs)
		}(i, host)
	}
	wg.Wait()
	return probes
}

func selectBestHost(probes []hostProbe, platform string) *hostProbe {
	type candidate struct {
		probe       *hostProbe
		utilization float64
		warm        float64
		index       int
	}
	var candidates []candidate
	for i := range probes {
		probe := &probes[i]
		if !probe.ok {
			continue
		}
		if probe.health.Status == "offline" {
			continue
		}
		maxSessions := 0.0
		if probe.health.MaxSessions != nil {
			maxSessions = *probe.health.MaxSessions
		}
		activeSessions := 0.0
		if probe.health.ActiveSessions != nil {
			activeSessions = *probe.health.ActiveSessions
		}
		if maxSessions <= 0 || activeSessions >= maxSessions {
			continue
		}
		hasPlatform := false
		warm := 0.0
		for _, device := range probe.devices {
			if device.Platform == platform {
				hasPlatform = true
				warm += device.Warm
			}
		}
		if !hasPlatform {
			continue
		}
		candidates = append(candidates, candidate{
			probe:       probe,
			utilization: activeSessions / maxSessions,
			warm:        warm,
			index:       i,
		})
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.utilization != b.utilization {
			return a.utilization < b.utilization
		}
		if a.warm != b.warm {
			return a.warm > b.warm
		}
		return a.index < b.index
	})
	return candidates[0].probe
}

func deriveViewURL(session client.Session, hostURL string, getenv func(string) string) string {
	if explicit := strings.TrimSpace(session.ViewerURL); explicit != "" {
		return explicit
	}
	if explicit := strings.TrimSpace(session.ViewURL); explicit != "" {
		return explicit
	}
	base := client.ViewerBaseURL(hostURL, getenv)
	return base + "/" + client.ViewerDomain(hostURL) + "/sessions/" + url.PathEscape(session.ID)
}

// viewerBaseURL returns the viewer base URL for hostURL. MOTE_VIEW_URL wins;
// otherwise hosts whose daemon serves the bundled viewer (loopback and private
// viewerBaseURL, hostServesOwnViewer, and viewerDomain live in internal/client.

func envVarTruthy(value string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(value))
	return trimmed != "" && trimmed != "0" && trimmed != "false" && trimmed != "no"
}

var githubSSHRemotePattern = regexp.MustCompile(`^(?:git@|ssh://git@)github\.com[:/]([^/\s]+/[^/\s]+?)(?:\.git)?/?$`)

func githubBaseURLFromRemote(remote string) string {
	trimmed := strings.TrimSpace(remote)
	if trimmed == "" {
		return ""
	}
	if match := githubSSHRemotePattern.FindStringSubmatch(trimmed); len(match) == 2 {
		return "https://github.com/" + match[1]
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(parsed.Hostname(), "github.com") {
		return ""
	}
	repoPath := strings.Trim(strings.TrimSuffix(parsed.Path, ".git"), "/")
	if parts := strings.Split(repoPath, "/"); len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return "https://github.com/" + repoPath
}

func deriveGitHubURL(remote, gitCommit, gitBranch string) string {
	base := githubBaseURLFromRemote(remote)
	if base == "" {
		return ""
	}
	if commit := strings.TrimSpace(gitCommit); commit != "" {
		return base + "/commit/" + url.PathEscape(commit)
	}
	if branch := strings.TrimSpace(gitBranch); branch != "" {
		return base + "/tree/" + branch
	}
	return ""
}

func detectGitHubURLForLease(rawCommit, rawBranch any) string {
	commit, _ := rawCommit.(string)
	branch, _ := rawBranch.(string)
	if strings.TrimSpace(commit) == "" && strings.TrimSpace(branch) == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	return deriveGitHubURL(string(out), commit, branch)
}

func detectLeaseAgent(getenv func(string) string) string {
	if value := strings.TrimSpace(getenv("MOTE_AGENT")); value != "" {
		return value
	}
	if value := strings.TrimSpace(getenv("PASEO_AGENT")); value != "" {
		return value
	}
	if envVarTruthy(getenv("CLAUDECODE")) || envVarTruthy(getenv("CLAUDE_CODE")) {
		return "Claude"
	}
	if envVarTruthy(getenv("CODEX_SANDBOX")) || envVarTruthy(getenv("CODEX")) {
		return "Codex"
	}
	if envVarTruthy(getenv("OPENCODE")) {
		return "OpenCode"
	}
	if envVarTruthy(getenv("CURSOR_AGENT")) {
		return "Cursor"
	}
	return ""
}

func runLease(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, true))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	platformFlag, _ := args.stringFlag("platform")
	platform := strings.ToLower(strings.TrimSpace(platformFlag))
	if platform != "ios" && platform != "android" {
		return fail(stderr, "--platform <ios|android> is required.\nRun: mote guide agent-loop")
	}

	var device string
	if value, ok := args.stringFlagAny("template-id", "templateId"); ok {
		device = value
	} else if value, ok := args.stringFlag("device"); ok {
		device = strings.TrimSpace(value)
	}

	var nameValue any
	if rawName, ok := args.stringFlag("name"); ok {
		nameValue = strings.TrimSpace(rawName)
	}

	timeout, err := parseLeaseTimeout(args)
	if err != nil {
		return fail(stderr, "%v", err)
	}

	recordFlag := args.truthyFlag("record")
	noRecordFlag := args.truthyFlag("no-record")
	if recordFlag && noRecordFlag {
		return fail(stderr, "--record and --no-record cannot be used together.")
	}
	persistFlag := args.truthyFlag("persist")
	noPersistFlag := args.truthyFlag("no-persist")
	if persistFlag && noPersistFlag {
		return fail(stderr, "--persist and --no-persist cannot be used together.")
	}
	noPoolFlag := args.truthyFlag("no-pool")
	if persistFlag {
		rawName, _ := args.stringFlag("name")
		if strings.TrimSpace(rawName) == "" {
			return fail(stderr, "--name is required when --persist is used.")
		}
	}
	autoDismissFlag := args.truthyFlag("auto-dismiss-alerts")
	noAutoDismissFlag := args.truthyFlag("no-auto-dismiss-alerts")
	if autoDismissFlag && noAutoDismissFlag {
		return fail(stderr, "--auto-dismiss-alerts and --no-auto-dismiss-alerts cannot be used together.")
	}
	autoScreenshots := ""
	if rawFlag, exists := args.Flags["auto-screenshots"]; exists {
		rawMode, ok := rawFlag.(string)
		mode := strings.ToLower(strings.TrimSpace(rawMode))
		if !ok || (mode != "off" && mode != "on-error" && mode != "on-action") {
			return fail(stderr, "--auto-screenshots must be one of off, on-error, or on-action.")
		}
		autoScreenshots = mode
	}

	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	runtimeFlag, _ := args.stringFlag("runtime")
	var host client.Host
	if len(hosts) == 1 {
		host = hosts[0]
	} else {
		probes := probeHosts(hosts, 3000)
		selection := selectBestHost(probes, platform)
		if selection == nil {
			fmt.Fprintf(stderr, "Error: no healthy host with a free %s slot.\n", platform)
			for _, probe := range probes {
				if !probe.ok {
					fmt.Fprintf(stderr, "  %s (%s): %v\n", probe.host.Name, probe.host.URL, probe.err)
				} else {
					active := 0.0
					if probe.health.ActiveSessions != nil {
						active = *probe.health.ActiveSessions
					}
					maxSessions := 0.0
					if probe.health.MaxSessions != nil {
						maxSessions = *probe.health.MaxSessions
					}
					fmt.Fprintf(stderr, "  %s (%s): %s, %s/%s active\n",
						probe.host.Name, probe.host.URL, probe.health.Status,
						formatNumber(active), formatNumber(maxSessions))
				}
			}
			return 1
		}
		host = selection.host
	}
	cwd, _ := args.stringFlag("cwd")
	if strings.TrimSpace(cwd) == "" {
		cwd, _ = os.Getwd()
	}
	loadedManifest, manifestErr := findMoteManifest(cwd)
	if manifestErr != nil {
		return fail(stderr, "%v", manifestErr)
	}

	body := map[string]any{
		"platform":   platform,
		"templateId": device,
		"name":       nameValue,
	}
	if runtime := strings.TrimSpace(runtimeFlag); runtime != "" {
		body["runtime"] = runtime
	}
	if timeout.specified {
		body["idleTimeoutSec"] = timeout.value
	}
	if recordFlag {
		body["record"] = true
	} else if noRecordFlag {
		body["record"] = false
	}
	if persistFlag {
		body["persist"] = true
	} else if noPersistFlag {
		body["persist"] = false
	}
	if noPoolFlag {
		body["noPool"] = true
	}
	autoDismissAlerts := true
	if loadedManifest != nil && loadedManifest.Manifest.AutoDismissAlerts != nil {
		autoDismissAlerts = *loadedManifest.Manifest.AutoDismissAlerts
	}
	if autoDismissFlag {
		autoDismissAlerts = true
	} else if noAutoDismissFlag {
		autoDismissAlerts = false
	}
	body["autoDismissAlerts"] = autoDismissAlerts
	if value, ok := args.stringFlag("agent"); ok {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			body["agent"] = trimmed
		}
	} else if detected := detectLeaseAgent(getenv); detected != "" {
		body["agent"] = detected
	}
	if value, ok := args.stringFlagAny("git-commit", "gitCommit"); ok {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			body["gitCommit"] = trimmed
		}
	}
	if value, ok := args.stringFlagAny("git-branch", "gitBranch"); ok {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			body["gitBranch"] = trimmed
		}
	}
	if value, ok := args.stringFlagAny("label", "run-tag", "runLabel", "tag"); ok {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			body["runLabel"] = trimmed
		}
	}
	if value, ok := args.stringFlag("url"); ok {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			body["url"] = trimmed
		}
	} else if detectedURL := detectGitHubURLForLease(body["gitCommit"], body["gitBranch"]); detectedURL != "" {
		body["url"] = detectedURL
	}
	if autoScreenshots != "" {
		body["autoScreenshots"] = autoScreenshots
	}

	raw, err := client.RequestJSON("POST", strings.TrimRight(host.URL, "/")+"/api/sessions", body, 120_000, host.Token)
	if err != nil {
		var apiErr *client.APIRequestError
		if errors.As(err, &apiErr) && apiErr.Code == "DEVICE_AMBIGUOUS" {
			fmt.Fprintf(stderr, "Error: %v\n%sRun: mote lease --platform %s --device \"<id>\"\n", err, formatAmbiguousCandidates(apiErr.Details), platform)
			return client.ExitError
		}
		return client.FailError(stderr, err)
	}
	var session client.Session
	if err := json.Unmarshal(raw, &session); err != nil {
		return fail(stderr, "invalid session response: %v", err)
	}
	sessionRaw := raw
	if session.ID == "" {
		var envelope struct {
			Session json.RawMessage `json:"session"`
		}
		if err := json.Unmarshal(raw, &envelope); err == nil && len(envelope.Session) > 0 && string(envelope.Session) != "null" {
			var nested client.Session
			if err := json.Unmarshal(envelope.Session, &nested); err == nil && nested.ID != "" {
				session = nested
				sessionRaw = envelope.Session
			}
		}
	}

	viewURL := deriveViewURL(session, host.URL, getenv)

	deviceLabel := platform
	if session.Device != nil && session.Device.Name != "" {
		deviceLabel = session.Device.Name
	} else if device != "" {
		deviceLabel = device
	}
	deviceID := ""
	if session.Device != nil {
		deviceID = session.Device.UDID
	}

	if args.boolFlag("quiet") {
		fmt.Fprintln(stdout, session.ID)
		return 0
	}

	if outputFormat == formatJSON {
		client.PrintMarshaledJSON(stdout, struct {
			Host      hostRef         `json:"host"`
			SessionID string          `json:"sessionId"`
			PoolHit   bool            `json:"poolHit"`
			Session   json.RawMessage `json:"session"`
			ViewURL   string          `json:"viewUrl"`
		}{
			Host:      hostRef{Name: host.Name, URL: host.URL},
			SessionID: session.ID,
			PoolHit:   session.PoolHit,
			Session:   json.RawMessage(sessionRaw),
			ViewURL:   viewURL,
		})
		return 0
	}
	if outputFormat == formatToon {
		fmt.Fprintln(stdout, formatLeaseToon(host, session, platform, deviceLabel, deviceID, viewURL))
		return 0
	}

	if len(hosts) > 1 {
		fmt.Fprintf(stdout, "Host: %s (%s)\n", host.Name, host.URL)
	}
	fmt.Fprintf(stdout, "Session ID: %s\n", session.ID)
	if session.Name != nil && *session.Name != "" {
		fmt.Fprintf(stdout, "Session name: %s\n", *session.Name)
	}
	if session.RunLabel != "" {
		fmt.Fprintf(stdout, "Run label: %s\n", session.RunLabel)
	}
	if deviceID != "" {
		fmt.Fprintf(stdout, "Device: %s / %s (%s)\n", platform, deviceLabel, deviceID)
	} else {
		fmt.Fprintf(stdout, "Device: %s / %s\n", platform, deviceLabel)
	}
	if session.Persist {
		stateLabel := "new"
		if session.Resumed {
			stateLabel = "resumed"
		}
		fmt.Fprintf(stdout, "Persist: yes (%s)\n", stateLabel)
	}
	if session.ForegroundApp != "" {
		fmt.Fprintf(stdout, "Foreground app: %s\n", session.ForegroundApp)
	}
	if session.InstalledUserApps != nil {
		apps := "(none)"
		if len(session.InstalledUserApps) > 0 {
			apps = strings.Join(session.InstalledUserApps, ", ")
		}
		fmt.Fprintf(stdout, "Installed user apps: %s\n", apps)
	}
	fmt.Fprintf(stdout, "View URL: %s\n", viewURL)
	return 0
}
