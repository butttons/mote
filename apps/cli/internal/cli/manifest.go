package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const moteManifestFilename = "mote.json"

type moteIosManifest struct {
	BundleID        string
	EasProfile      string
	Project         string
	Workspace       string
	Scheme          string
	DerivedDataPath string
}

type moteAndroidManifest struct {
	PackageID  string
	EasProfile string
}

type MoteManifest struct {
	IOS               *moteIosManifest
	Android           *moteAndroidManifest
	AutoDismissAlerts *bool
	GrantPermissions  *bool
}

type LoadedMoteManifest struct {
	Path     string
	Dir      string
	Manifest MoteManifest
}

func isJSONRecord(value any) (map[string]any, bool) {
	record, ok := value.(map[string]any)
	return record, ok
}

func optionalTrimmedString(record map[string]any, field, context string) (string, error) {
	raw, exists := record[field]
	if !exists || raw == nil {
		return "", nil
	}
	text, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("Invalid mote.json: %q must be a string.", context)
	}
	return strings.TrimSpace(text), nil
}

func optionalBool(record map[string]any, field string) (*bool, error) {
	raw, exists := record[field]
	if !exists || raw == nil {
		return nil, nil
	}
	value, ok := raw.(bool)
	if !ok {
		return nil, fmt.Errorf("Invalid mote.json: %q must be a boolean.", field)
	}
	return &value, nil
}

func parseMoteManifest(raw any) (MoteManifest, error) {
	record, ok := isJSONRecord(raw)
	if !ok {
		return MoteManifest{}, fmt.Errorf("Invalid mote.json: root must be a JSON object.")
	}
	manifest := MoteManifest{}

	if rawIOS, exists := record["ios"]; exists && rawIOS != nil {
		iosRecord, ok := isJSONRecord(rawIOS)
		if !ok {
			return MoteManifest{}, fmt.Errorf(`Invalid mote.json: "ios" must be an object.`)
		}
		bundleID, err := optionalTrimmedString(iosRecord, "bundleId", "ios.bundleId")
		if err != nil {
			return MoteManifest{}, err
		}
		easProfile, err := optionalTrimmedString(iosRecord, "easProfile", "ios.easProfile")
		if err != nil {
			return MoteManifest{}, err
		}
		project, err := optionalTrimmedString(iosRecord, "project", "ios.project")
		if err != nil {
			return MoteManifest{}, err
		}
		workspace, err := optionalTrimmedString(iosRecord, "workspace", "ios.workspace")
		if err != nil {
			return MoteManifest{}, err
		}
		scheme, err := optionalTrimmedString(iosRecord, "scheme", "ios.scheme")
		if err != nil {
			return MoteManifest{}, err
		}
		derivedDataPath, err := optionalTrimmedString(iosRecord, "derivedDataPath", "ios.derivedDataPath")
		if err != nil {
			return MoteManifest{}, err
		}
		manifest.IOS = &moteIosManifest{
			BundleID:        bundleID,
			EasProfile:      easProfile,
			Project:         project,
			Workspace:       workspace,
			Scheme:          scheme,
			DerivedDataPath: derivedDataPath,
		}
	}

	if rawAndroid, exists := record["android"]; exists && rawAndroid != nil {
		androidRecord, ok := isJSONRecord(rawAndroid)
		if !ok {
			return MoteManifest{}, fmt.Errorf(`Invalid mote.json: "android" must be an object.`)
		}
		packageID, err := optionalTrimmedString(androidRecord, "packageId", "android.packageId")
		if err != nil {
			return MoteManifest{}, err
		}
		easProfile, err := optionalTrimmedString(androidRecord, "easProfile", "android.easProfile")
		if err != nil {
			return MoteManifest{}, err
		}
		manifest.Android = &moteAndroidManifest{PackageID: packageID, EasProfile: easProfile}
	}

	autoDismissAlerts, err := optionalBool(record, "autoDismissAlerts")
	if err != nil {
		return MoteManifest{}, err
	}
	manifest.AutoDismissAlerts = autoDismissAlerts

	grantPermissions, err := optionalBool(record, "grantPermissions")
	if err != nil {
		return MoteManifest{}, err
	}
	manifest.GrantPermissions = grantPermissions

	return manifest, nil
}

func findMoteManifest(startDir string) (*LoadedMoteManifest, error) {
	if strings.TrimSpace(startDir) == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		startDir = cwd
	}
	current, err := filepath.Abs(startDir)
	if err != nil {
		return nil, err
	}
	for {
		candidate := filepath.Join(current, moteManifestFilename)
		if info, statErr := os.Stat(candidate); statErr == nil && info.Mode().IsRegular() {
			data, readErr := os.ReadFile(candidate)
			if readErr != nil {
				return nil, fmt.Errorf("Failed to parse %s: %v", candidate, readErr)
			}
			var parsed any
			if jsonErr := json.Unmarshal(data, &parsed); jsonErr != nil {
				return nil, fmt.Errorf("Failed to parse %s: %v", candidate, jsonErr)
			}
			manifest, parseErr := parseMoteManifest(parsed)
			if parseErr != nil {
				return nil, parseErr
			}
			return &LoadedMoteManifest{Path: candidate, Dir: current, Manifest: manifest}, nil
		}
		parent := filepath.Dir(current)
		if parent == current {
			return nil, nil
		}
		current = parent
	}
}

func manifestAppIDFor(manifest *MoteManifest, platform string) string {
	if manifest == nil {
		return ""
	}
	if platform == "ios" {
		if manifest.IOS != nil {
			return manifest.IOS.BundleID
		}
		return ""
	}
	if manifest.Android != nil {
		return manifest.Android.PackageID
	}
	return ""
}

func manifestEasProfileFor(manifest *MoteManifest, platform string) string {
	if manifest == nil {
		return ""
	}
	if platform == "ios" {
		if manifest.IOS != nil {
			return manifest.IOS.EasProfile
		}
		return ""
	}
	if manifest.Android != nil {
		return manifest.Android.EasProfile
	}
	return ""
}

func isHTTPURL(value string) bool {
	trimmed := strings.TrimSpace(value)
	lower := strings.ToLower(trimmed)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return false
	}
	return !strings.ContainsAny(trimmed, " \t\r\n")
}

// EasBuildInfo identifies the exact EAS build ensure installs, so the session can show
// "app X · version Y · git abc123 · EAS build …" in its app details.
type EasBuildInfo struct {
	URL          string `json:"buildUrl"`
	ID           string `json:"easBuildId,omitempty"`
	GitCommit    string `json:"gitCommit,omitempty"`
	AppVersion   string `json:"appVersion,omitempty"`
	BuildVersion string `json:"appBuildVersion,omitempty"`
	Profile      string `json:"profile,omitempty"`
	Channel      string `json:"channel,omitempty"`
}

// parseEasBuildList returns the first build in `eas build:list --json` output that has a downloadable artifact.
func parseEasBuildList(raw []byte) EasBuildInfo {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return EasBuildInfo{}
	}
	var parsed any
	if err := json.Unmarshal(trimmed, &parsed); err != nil {
		return EasBuildInfo{}
	}
	var list []any
	switch value := parsed.(type) {
	case []any:
		list = value
	case map[string]any:
		if builds, ok := value["builds"].([]any); ok {
			list = builds
		}
	}
	str := func(record map[string]any, key string) string {
		value, _ := record[key].(string)
		return strings.TrimSpace(value)
	}
	for _, item := range list {
		record, ok := item.(map[string]any)
		if !ok {
			continue
		}
		artifacts, ok := record["artifacts"].(map[string]any)
		if !ok {
			continue
		}
		url := ""
		if buildURL, ok := artifacts["buildUrl"].(string); ok && isHTTPURL(buildURL) {
			url = strings.TrimSpace(buildURL)
		} else if archiveURL, ok := artifacts["applicationArchiveUrl"].(string); ok && isHTTPURL(archiveURL) {
			url = strings.TrimSpace(archiveURL)
		}
		if url == "" {
			continue
		}
		return EasBuildInfo{
			URL:          url,
			ID:           str(record, "id"),
			GitCommit:    str(record, "gitCommitHash"),
			AppVersion:   str(record, "appVersion"),
			BuildVersion: str(record, "appBuildVersion"),
			Profile:      str(record, "buildProfile"),
			Channel:      str(record, "channel"),
		}
	}
	return EasBuildInfo{}
}

func parseEasBuildListURL(raw []byte) string {
	return parseEasBuildList(raw).URL
}

var ensureEasBuildResolver = resolveLatestEasBuildURL

func resolveLatestEasBuildURL(platform, easProfile, cwd string, getenv func(string) string) (EasBuildInfo, error) {
	easBin := findExecutable("eas", getenv)
	command := easBin
	args := []string{}
	if command == "" {
		command = findExecutable("npx", getenv)
		if command == "" {
			command = "npx"
		}
		args = append(args, "--no-install", "eas-cli")
	}
	args = append(args,
		"build:list",
		"--platform", platform,
	)
	if easProfile != "" {
		args = append(args, "--profile", easProfile)
	}
	args = append(args,
		"--status", "finished",
		"--limit", "1",
		"--json",
		"--non-interactive",
	)
	timeout := 120 * time.Second
	result := runExternalInDir(getenv, timeout, cwd, command, args...)
	if result.err != nil || result.exitCode != 0 {
		detail := strings.TrimSpace(result.stderr)
		if detail == "" {
			detail = strings.TrimSpace(result.stdout)
		}
		if detail == "" {
			if result.exitCode >= 0 {
				detail = fmt.Sprintf("exit code %d", result.exitCode)
			} else if result.err != nil {
				detail = result.err.Error()
			} else {
				detail = "unknown error"
			}
		}
		return EasBuildInfo{}, fmt.Errorf("Failed to resolve latest EAS build: %s", detail)
	}
	build := parseEasBuildList([]byte(result.stdout))
	if build.URL == "" {
		profileDesc := ""
		if easProfile != "" {
			profileDesc = fmt.Sprintf(" (profile %q)", easProfile)
		}
		return EasBuildInfo{}, fmt.Errorf("No finished %s EAS build%s with a downloadable artifact URL was found.", platform, profileDesc)
	}
	if build.Profile == "" {
		build.Profile = easProfile
	}
	return build, nil
}
