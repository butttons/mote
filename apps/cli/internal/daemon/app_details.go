package daemon

import (
	"regexp"
	"sort"
	"strings"
)

// AppBuildInfo identifies the exact EAS build installed into a session (sent by `mote ensure`).
type AppBuildInfo struct {
	URL          string `json:"buildUrl,omitempty"`
	ID           string `json:"easBuildId,omitempty"`
	GitCommit    string `json:"gitCommit,omitempty"`
	AppVersion   string `json:"appVersion,omitempty"`
	BuildVersion string `json:"appBuildVersion,omitempty"`
	Profile      string `json:"profile,omitempty"`
	Channel      string `json:"channel,omitempty"`
}

// SessionApp is one installed user app with the version read from the device and,
// when it came from `mote ensure`, the EAS build (and git commit) it was built from.
type SessionApp struct {
	ID       string        `json:"id"`
	Name     string        `json:"name,omitempty"`
	Version  string        `json:"version,omitempty"`
	Build    string        `json:"build,omitempty"`
	EasBuild *AppBuildInfo `json:"easBuild,omitempty"`
}

var (
	androidVersionNameRe = regexp.MustCompile(`versionName=([^\s]+)`)
	androidVersionCodeRe = regexp.MustCompile(`versionCode=(\d+)`)
)

// ParseAndroidPackageVersion reads versionName / versionCode from `dumpsys package <pkg>`.
func ParseAndroidPackageVersion(output string) (string, string) {
	name, code := "", ""
	if m := androidVersionNameRe.FindStringSubmatch(output); m != nil {
		name = m[1]
	}
	if m := androidVersionCodeRe.FindStringSubmatch(output); m != nil {
		code = m[1]
	}
	return name, code
}

// ListUserApps returns installed user apps with names and versions straight from the device.
func (d *DeviceDriver) ListUserApps(params InspectAppStateParams) ([]SessionApp, *DeviceError) {
	apps := []SessionApp{}
	if params.Platform == "ios" {
		udid := params.UDID
		if udid == "" {
			udid = params.DeviceID
		}
		out, err := d.runner.Run("xcrun", []string{"simctl", "listapps", udid}, CommandOptions{TimeoutMs: 10000, AllowFailure: true})
		if err != nil || out.ExitCode != 0 {
			return apps, nil
		}
		userApps, all := ParseIosListApps(out.StdoutText)
		byID := map[string]ParsedIosAppEntry{}
		for _, entry := range all {
			byID[entry.BundleID] = entry
		}
		for _, id := range userApps {
			entry := byID[id]
			name := entry.DisplayName
			if name == "" {
				name = entry.Name
			}
			apps = append(apps, SessionApp{ID: id, Name: name, Version: entry.Version, Build: entry.Build})
		}
		return apps, nil
	}
	adbBin, findErr := d.findAndroidBinary("adb")
	if findErr != nil {
		return apps, nil
	}
	serial := params.Serial
	if serial == "" {
		serial = params.DeviceID
	}
	out, err := d.runner.Run(adbBin, []string{"-s", serial, "shell", "pm", "list", "packages", "-3"}, CommandOptions{TimeoutMs: 10000, AllowFailure: true})
	if err != nil || out.ExitCode != 0 {
		return apps, nil
	}
	for _, pkg := range ParseAndroidUserPackages(out.StdoutText) {
		app := SessionApp{ID: pkg}
		if dump, dumpErr := d.runner.Run(adbBin, []string{"-s", serial, "shell", "dumpsys", "package", pkg}, CommandOptions{TimeoutMs: 8000, AllowFailure: true}); dumpErr == nil && dump.ExitCode == 0 {
			app.Version, app.Build = ParseAndroidPackageVersion(dump.StdoutText)
		}
		apps = append(apps, app)
	}
	return apps, nil
}

// SessionApps lists a running session's user apps, joined with the EAS build each was installed from.
func (s *SessionManager) SessionApps(id string) ([]SessionApp, *ApiError) {
	s.mu.Lock()
	rec := s.records[id]
	if rec == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	state := rec.state
	builds := map[string]AppBuildInfo{}
	for k, v := range rec.state.appBuilds {
		builds[k] = v
	}
	s.mu.Unlock()
	if state.status != "running" && state.status != "idle" {
		return []SessionApp{}, nil
	}
	apps, derr := s.driver.ListUserApps(InspectAppStateParams{
		Platform: state.platform,
		DeviceID: state.deviceID,
		UDID:     state.udid,
		Serial:   state.serial,
	})
	if derr != nil {
		return nil, NewApiError(502, "APPS_FAILED", derr.Message, nil)
	}
	for i := range apps {
		if info, ok := builds[apps[i].ID]; ok {
			copied := info
			apps[i].EasBuild = &copied
		}
	}
	sort.SliceStable(apps, func(i, j int) bool {
		// Apps with a known build (yours) first, then alphabetical.
		if (apps[i].EasBuild != nil) != (apps[j].EasBuild != nil) {
			return apps[i].EasBuild != nil
		}
		return strings.ToLower(apps[i].ID) < strings.ToLower(apps[j].ID)
	})
	return apps, nil
}
