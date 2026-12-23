package cli

import (
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
)

var (
	expoDevClientOnboardingRegex  = regexp.MustCompile(`(?i)expo|dev[\s-]?client|dev(?:eloper)?\s+menu|development\s+build|shake\s+(?:your\s+)?device`)
	expoDevClientDismissAttempts  = 4
	expoDevClientDismissPollDelay = 750 * time.Millisecond
)

func isDevelopmentSimulatorProfile(profile string) bool {
	return strings.EqualFold(strings.TrimSpace(profile), "development-simulator")
}

func findExpoDevClientDismissButton(elements []client.AxElement) *client.AxElement {
	matchedContext := false
	for _, el := range elements {
		combined := el.Label + " " + el.Value + " " + el.Identifier
		if expoDevClientOnboardingRegex.MatchString(combined) {
			matchedContext = true
			break
		}
	}
	if !matchedContext {
		return nil
	}
	targets := []string{"continue", "got it", "close", "dismiss"}
	for _, target := range targets {
		for i := range elements {
			el := elements[i]
			if !el.Enabled || el.Ref == "" || el.Frame.W <= 0 || el.Frame.H <= 0 {
				continue
			}
			if !strings.Contains(strings.ToLower(el.Role), "button") {
				continue
			}
			if strings.ToLower(strings.TrimSpace(el.Label)) == target {
				found := el
				return &found
			}
		}
	}
	return nil
}

func dismissExpoDevClientPopup(targetHost client.Host, sessionID string) []string {
	var dismissed []string
	for attempt := 0; attempt < expoDevClientDismissAttempts; attempt++ {
		rawSnapshot, err := client.RequestJSON("GET", client.SessionURL(targetHost, sessionID, "/snapshot"), nil, 10_000, targetHost.Token)
		if err != nil {
			return dismissed
		}
		var snapshot client.Snapshot
		if json.Unmarshal(rawSnapshot, &snapshot) != nil {
			return dismissed
		}
		btn := findExpoDevClientDismissButton(snapshot.Elements)
		if btn != nil {
			if _, tapErr := client.RequestJSON("POST", client.SessionURL(targetHost, sessionID, "/tap"), map[string]any{"ref": btn.Ref}, 10_000, targetHost.Token); tapErr == nil {
				dismissed = append(dismissed, btn.Label)
			}
			return dismissed
		}
		if attempt+1 < expoDevClientDismissAttempts && expoDevClientDismissPollDelay > 0 {
			time.Sleep(expoDevClientDismissPollDelay)
		}
	}
	return dismissed
}

func runEnsure(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args.Positionals) == 0 || args.Positionals[0] == "" {
		return fail(stderr, "session id is required. Usage: mote ensure <sessionId> [--app <bundleId|packageId>] [--profile <easProfile>] [--url <buildUrl>] [--force] [--cwd <dir>] [--json]")
	}
	sessionID := args.Positionals[0]
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}

	autoDismissFlag := args.truthyFlag("auto-dismiss-alerts")
	noAutoDismissFlag := args.truthyFlag("no-auto-dismiss-alerts")
	if autoDismissFlag && noAutoDismissFlag {
		return fail(stderr, "--auto-dismiss-alerts and --no-auto-dismiss-alerts cannot be used together.")
	}
	grantFlag := args.truthyFlag("grant-permissions")
	noGrantFlag := args.truthyFlag("no-grant-permissions")
	if grantFlag && noGrantFlag {
		return fail(stderr, "--grant-permissions and --no-grant-permissions cannot be used together.")
	}

	cwd := ""
	if value, ok := args.stringFlag("cwd"); ok {
		cwd = value
	}
	if strings.TrimSpace(cwd) == "" {
		if current, err := os.Getwd(); err == nil {
			cwd = current
		}
	}

	loadedManifest, err := findMoteManifest(cwd)
	if err != nil {
		return fail(stderr, "%v", err)
	}

	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	targetHost, rawSession, err := client.RequestOnHosts(hosts, "GET", sessionID, "", nil, 30_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	var session client.Session
	if err := json.Unmarshal(rawSession, &session); err != nil {
		return fail(stderr, "invalid session response: %v", err)
	}

	platform := "ios"
	if session.Platform == "android" {
		platform = "android"
	}

	var manifest *MoteManifest
	manifestPath := ""
	manifestDir := cwd
	if loadedManifest != nil {
		manifest = &loadedManifest.Manifest
		manifestPath = loadedManifest.Path
		manifestDir = loadedManifest.Dir
	}

	appID, _ := args.stringFlag("app")
	appID = strings.TrimSpace(appID)
	if appID == "" {
		appID = manifestAppIDFor(manifest, platform)
	}
	if appID == "" {
		if platform == "ios" {
			return fail(stderr, "no ios app identifier configured. Pass --app <bundleId> or add mote.json.")
		}
		return fail(stderr, "no android app identifier configured. Pass --app <packageId> or add mote.json.")
	}

	easProfile, _ := args.stringFlagAny("profile", "eas-profile")
	easProfile = strings.TrimSpace(easProfile)
	if easProfile == "" {
		easProfile = manifestEasProfileFor(manifest, platform)
	}

	autoDismissAlerts := true
	if manifest != nil && manifest.AutoDismissAlerts != nil {
		autoDismissAlerts = *manifest.AutoDismissAlerts
	}
	if autoDismissFlag {
		autoDismissAlerts = true
	} else if noAutoDismissFlag {
		autoDismissAlerts = false
	}

	grantPermissions := true
	if manifest != nil && manifest.GrantPermissions != nil {
		grantPermissions = *manifest.GrantPermissions
	}
	if grantFlag {
		grantPermissions = true
	} else if noGrantFlag {
		grantPermissions = false
	}

	installedUserApps := session.InstalledUserApps
	if rawSnapshot, snapshotErr := client.RequestJSON("GET", client.SessionURL(targetHost, sessionID, "/snapshot"), nil, 30_000, targetHost.Token); snapshotErr == nil {
		var snapshot client.Snapshot
		if json.Unmarshal(rawSnapshot, &snapshot) == nil && snapshot.InstalledUserApps != nil {
			installedUserApps = snapshot.InstalledUserApps
		}
	}

	alreadyInstalled := false
	for _, app := range installedUserApps {
		if app == appID {
			alreadyInstalled = true
			break
		}
	}
	wasInstalled := alreadyInstalled

	forceFlag := args.truthyFlag("force")
	explicitBuildURL := ""
	if rawURL, ok := args.stringFlag("url"); ok {
		explicitBuildURL = strings.TrimSpace(rawURL)
	}
	installedBuild, hasInstalledBuild := session.AppBuilds[appID]
	profileMismatch := alreadyInstalled && easProfile != "" && hasInstalledBuild && installedBuild.Profile != "" && installedBuild.Profile != easProfile
	forceInstall := forceFlag || explicitBuildURL != "" || profileMismatch

	installedNow := false
	replaced := false
	buildURL := ""
	var easBuild *EasBuildInfo
	if forceInstall || !alreadyInstalled {
		buildURL = explicitBuildURL
		if buildURL == "" {
			resolved, resolveErr := ensureEasBuildResolver(platform, easProfile, manifestDir, getenv)
			if resolveErr != nil {
				return fail(stderr, "%v", resolveErr)
			}
			buildURL = resolved.URL
			easBuild = &resolved
		}
		buildInfo := easBuild
		if buildInfo == nil {
			buildInfo = &EasBuildInfo{URL: buildURL, Profile: easProfile}
		} else if buildInfo.Profile == "" && easProfile != "" {
			copied := *buildInfo
			copied.Profile = easProfile
			buildInfo = &copied
		}
		installPayload := map[string]any{
			"url":              buildURL,
			"launch":           false,
			"grantPermissions": grantPermissions,
			"buildInfo":        buildInfo,
		}
		if installErr := installAppOnSession(targetHost, sessionID, installPayload, stderr); installErr != nil {
			return fail(stderr, "%v", installErr)
		}
		installedNow = true
		if forceInstall && wasInstalled {
			replaced = true
			alreadyInstalled = false
		}
	}

	openPayload := map[string]any{
		"app":               appID,
		"autoDismissAlerts": autoDismissAlerts,
	}
	rawOpen, openErr := client.RequestJSON("POST", client.SessionURL(targetHost, sessionID, "/open"), openPayload, 60_000, targetHost.Token)
	if openErr != nil {
		return fail(stderr, "%v", openErr)
	}
	var openResponse struct {
		DismissedAlerts []string `json:"dismissedAlerts"`
	}
	if err := json.Unmarshal(rawOpen, &openResponse); err != nil {
		return fail(stderr, "invalid open response: %v", err)
	}
	dismissedAlerts := openResponse.DismissedAlerts
	if dismissedAlerts == nil {
		dismissedAlerts = []string{}
	}

	effectiveProfile := easProfile
	if effectiveProfile == "" && hasInstalledBuild {
		effectiveProfile = installedBuild.Profile
	}
	if autoDismissAlerts && isDevelopmentSimulatorProfile(effectiveProfile) {
		dismissedAlerts = append(dismissedAlerts, dismissExpoDevClientPopup(targetHost, sessionID)...)
	}

	if outputFormat == formatJSON {
		client.PrintMarshaledJSON(stdout, struct {
			OK               bool     `json:"ok"`
			Host             hostRef  `json:"host"`
			SessionID        string   `json:"sessionId"`
			Platform         string   `json:"platform"`
			AppID            string   `json:"appId"`
			Profile          string   `json:"profile,omitempty"`
			Installed        bool     `json:"installed"`
			AlreadyInstalled bool     `json:"alreadyInstalled"`
			Replaced         bool     `json:"replaced,omitempty"`
			BuildURL         string   `json:"buildUrl,omitempty"`
			Launched         bool     `json:"launched"`
			DismissedAlerts  []string `json:"dismissedAlerts"`
			ManifestPath     string   `json:"manifestPath,omitempty"`
		}{
			OK:               true,
			Host:             hostRef{Name: targetHost.Name, URL: targetHost.URL},
			SessionID:        sessionID,
			Platform:         platform,
			AppID:            appID,
			Profile:          effectiveProfile,
			Installed:        installedNow,
			AlreadyInstalled: alreadyInstalled,
			Replaced:         replaced,
			BuildURL:         buildURL,
			Launched:         true,
			DismissedAlerts:  dismissedAlerts,
			ManifestPath:     manifestPath,
		})
		return 0
	}
	if outputFormat == formatToon {
		lines := []string{
			"ok: true",
			"sessionId: " + sessionID,
			"platform: " + platform,
			"appId: " + appID,
			fmt.Sprintf("installed: %t", installedNow),
			fmt.Sprintf("alreadyInstalled: %t", alreadyInstalled),
		}
		if replaced {
			lines = append(lines, "replaced: true")
		}
		if buildURL != "" {
			lines = append(lines, "buildUrl: "+buildURL)
		}
		lines = append(lines, "launched: true")
		if len(dismissedAlerts) > 0 {
			lines = append(lines, "dismissedAlerts: "+strings.Join(dismissedAlerts, ", "))
		}
		if manifestPath != "" {
			lines = append(lines, "manifestPath: "+manifestPath)
		}
		fmt.Fprintln(stdout, strings.Join(lines, "\n"))
		return 0
	}

	if replaced {
		fmt.Fprintf(stdout, "Replaced %s on session %s from %s.\n", appID, sessionID, buildURL)
	} else if installedNow {
		fmt.Fprintf(stdout, "Installed %s on session %s from %s.\n", appID, sessionID, buildURL)
	} else if alreadyInstalled {
		fmt.Fprintf(stdout, "App %s is already installed on session %s.\n", appID, sessionID)
	}
	fmt.Fprintf(stdout, "Launched %s on session %s.\n", appID, sessionID)
	if len(dismissedAlerts) > 0 {
		fmt.Fprintf(stdout, "Dismissed alerts: %s\n", strings.Join(dismissedAlerts, ", "))
	}
	return 0
}
