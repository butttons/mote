package daemon

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/butttons/mote/apps/cli/internal/daemon/simslim"
)

type DeviceError struct {
	Message string
	Code    string
	Stderr  string
}

func (e *DeviceError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func deviceError(message string) *DeviceError {
	return &DeviceError{Message: message}
}

func deviceErrorCode(message, code, stderr string) *DeviceError {
	return &DeviceError{Message: message, Code: code, Stderr: stderr}
}

type DriverTemplate struct {
	ID              string
	Name            string
	Platform        string
	Runtime         string
	Resolution      string
	Foldable        bool
	OuterResolution string
	InnerResolution string
	Warm            int
	Booting         int
	BootEtaSec      *int
	UDID            string
	RuntimeID       string
	GoldenUDID      string
	GoldenChecked   bool
	AVD             string
	State           string
}

type DeviceInstanceInfo struct {
	DeviceID   string
	DeviceName string
	UDID       string
	Serial     string
	CloneName  string
}

type ParsedIosAppEntry struct {
	BundleID        string
	ApplicationType string
	DisplayName     string
	Name            string
	Version         string // CFBundleShortVersionString
	Build           string // CFBundleVersion
}

type CreateDeviceParams struct {
	Platform    string
	Template    DriverTemplate
	SessionID   string
	SessionName string
	Persist     bool
	CloneName   string
}

type DestroyDeviceParams struct {
	Platform   string
	DeviceID   string
	UDID       string
	Serial     string
	CloneName  string
	SessionID  string
	Attached   bool
	KeepDevice bool
}

type AttachedDevice struct {
	Platform   string
	DeviceID   string
	Name       string
	Runtime    string
	Resolution string
	Width      int
	Height     int
}

type ScreenshotLongPressOptions struct {
	X          float64
	Y          float64
	DurationMs int
	SettleMs   *int
}

type CaptureScreenshotParams struct {
	Platform   string
	DeviceID   string
	UDID       string
	Serial     string
	Format     string
	Quality    *float64
	Window     bool
	DeviceName string
	LongPress  *ScreenshotLongPressOptions
}

type SessionLogsParams struct {
	Platform string
	DeviceID string
	UDID     string
	Serial   string
	Lines    int
	App      string
	Tag      string
	Grep     string
}

type SessionLogsFilter struct {
	App  string
	Tag  string
	Grep string
}

type OpenAppParams struct {
	Platform       string
	DeviceID       string
	UDID           string
	Serial         string
	App            string
	ForceStop      bool
	HotReloadDylib string
	HotReloadPort  int
}

type InputRequest struct {
	Type       string
	X, Y       float64
	X1, Y1     float64
	X2, Y2     float64
	DurationMs *int
	Text       string
	Key        string
	Modifiers  []string
	Button     string
}

type SendInputParams struct {
	Platform  string
	DeviceID  string
	UDID      string
	Serial    string
	SessionID string
	Input     InputRequest
}

type WarmupSessionParams struct {
	Platform  string
	DeviceID  string
	UDID      string
	Serial    string
	SessionID string
	Agent     string
}

type InstallAppParams struct {
	Platform         string
	DeviceID         string
	UDID             string
	Serial           string
	URL              string
	FilePath         string
	Filename         string
	Launch           bool
	GrantPermissions *bool
	HotReloadDylib   string
	HotReloadPort    int
	KeepAppDir       bool
	OnAppDirKept     func(appDir, bundleID string)
	OnProgress       InstallProgressFunc
}

type InspectAppStateParams struct {
	Platform       string
	DeviceID       string
	UDID           string
	Serial         string
	ForegroundHint string
}
type ClearAppDataParams struct {
	Platform string
	DeviceID string
	UDID     string
	Serial   string
	App      string
}

type AppearanceParams struct {
	Platform   string
	DeviceID   string
	UDID       string
	Serial     string
	Appearance string
}

type LocationParams struct {
	Platform  string
	DeviceID  string
	UDID      string
	Serial    string
	Latitude  float64
	Longitude float64
}

type PushNotificationParams struct {
	Platform string
	DeviceID string
	UDID     string
	Serial   string
	BundleID string
	PushType string
	Payload  []byte
}

type DeviceDriverOptions struct {
	NativeIosScreenshot           *bool
	NativeIosFrameCapture         *bool
	ResolveIosScreenshotHelper    func() string
	ResolveIosFrameCaptureHelper  func() string
	ResolveIosWindowCaptureHelper func() string
	ResolveIosDeviceControlHelper func() string
	AndroidReadyTimeoutMs         *int
	AndroidReadyPollMs            *int
	AndroidAutomationDriver       AndroidAutomationDriver
	IosPersistentDriver           *IosPersistentDriver
}

type DeviceDriver struct {
	config  *Config
	runner  CommandRunner
	options DeviceDriverOptions

	mu                      sync.Mutex
	managedClones           map[string]bool
	usedPorts               map[int]bool
	androidPids             map[string]int
	iosScreenshotChannels   map[string]*IosScreenshotChannel
	iosDisplayIDs           map[string]int
	androidAutomationDriver AndroidAutomationDriver
	iosPersistentDriver     *IosPersistentDriver
	installCache            map[installCacheKey]installCacheEntry
	rotateMu                sync.Mutex
	sessionOrientation      map[string]string
}

type installCacheKey struct {
	deviceID    string
	absPath     string
	size        int64
	modTimeUnix int64
}

type installCacheEntry struct {
	bundleID           string
	permissionsGranted bool
}

func NewDeviceDriver(config *Config, runner CommandRunner, options ...DeviceDriverOptions) *DeviceDriver {
	if runner == nil {
		runner = NewExecCommandRunner()
	}
	opts := DeviceDriverOptions{}
	if len(options) > 0 {
		opts = options[0]
	}
	return &DeviceDriver{
		config:                  config,
		runner:                  runner,
		options:                 opts,
		managedClones:           map[string]bool{},
		usedPorts:               map[int]bool{},
		androidPids:             map[string]int{},
		iosScreenshotChannels:   map[string]*IosScreenshotChannel{},
		iosDisplayIDs:           map[string]int{},
		androidAutomationDriver: opts.AndroidAutomationDriver,
		iosPersistentDriver:     opts.IosPersistentDriver,
		installCache:            map[installCacheKey]installCacheEntry{},
		sessionOrientation:      map[string]string{},
	}
}

func makeInstallCacheKey(deviceID, path string) (installCacheKey, bool) {
	devID := strings.TrimSpace(deviceID)
	trimmedPath := strings.TrimSpace(path)
	if devID == "" || trimmedPath == "" {
		return installCacheKey{}, false
	}
	absPath, err := filepath.Abs(trimmedPath)
	if err != nil {
		return installCacheKey{}, false
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return installCacheKey{}, false
	}
	size := info.Size()
	modTime := info.ModTime().UnixNano()
	if info.IsDir() {
		if plistInfo, plistErr := os.Stat(filepath.Join(absPath, "Info.plist")); plistErr == nil {
			size = plistInfo.Size()
			if plistMod := plistInfo.ModTime().UnixNano(); plistMod > modTime {
				modTime = plistMod
			}
		}
	}
	return installCacheKey{
		deviceID:    devID,
		absPath:     absPath,
		size:        size,
		modTimeUnix: modTime,
	}, true
}

func (d *DeviceDriver) lookupInstallCache(deviceID, path string) (installCacheEntry, bool) {
	if d == nil {
		return installCacheEntry{}, false
	}
	key, ok := makeInstallCacheKey(deviceID, path)
	if !ok {
		return installCacheEntry{}, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.installCache == nil {
		return installCacheEntry{}, false
	}
	entry, found := d.installCache[key]
	return entry, found
}

func (d *DeviceDriver) recordInstallCache(deviceID, path, bundleID string, permissionsGranted bool) {
	if d == nil {
		return
	}
	key, ok := makeInstallCacheKey(deviceID, path)
	if !ok {
		return
	}
	d.mu.Lock()
	if d.installCache == nil {
		d.installCache = map[installCacheKey]installCacheEntry{}
	}
	d.installCache[key] = installCacheEntry{
		bundleID:           bundleID,
		permissionsGranted: permissionsGranted,
	}
	d.mu.Unlock()
}

func (d *DeviceDriver) clearInstallCacheForDevice(deviceID string) {
	if d == nil || strings.TrimSpace(deviceID) == "" {
		return
	}
	d.mu.Lock()
	for key := range d.installCache {
		if key.deviceID == deviceID {
			delete(d.installCache, key)
		}
	}
	d.mu.Unlock()
}

func (d *DeviceDriver) SetAndroidAutomationDriver(driver AndroidAutomationDriver) {
	d.mu.Lock()
	d.androidAutomationDriver = driver
	d.mu.Unlock()
}

func (d *DeviceDriver) getAndroidAutomationDriver() AndroidAutomationDriver {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.androidAutomationDriver
}

func (d *DeviceDriver) SetIosPersistentDriver(driver *IosPersistentDriver) {
	d.mu.Lock()
	d.iosPersistentDriver = driver
	d.mu.Unlock()
}

func (d *DeviceDriver) getIosPersistentDriver() *IosPersistentDriver {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.iosPersistentDriver
}

func (d *DeviceDriver) closeIosPersistentUDID(udid string) {
	if udid == "" {
		return
	}
	if driver := d.getIosPersistentDriver(); driver != nil {
		driver.CloseUDID(udid)
	}
}

func CreateDeviceDriver(config *Config, runner CommandRunner, options ...DeviceDriverOptions) *DeviceDriver {
	return NewDeviceDriver(config, runner, options...)
}

var uuidRegex = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
var simctlRuntimePrefix = "com.apple.CoreSimulator.SimRuntime."
var runtimeLabelRegex = regexp.MustCompile(`^(iOS|watchOS|tvOS|visionOS)-(.+)$`)

func runtimeLabel(runtimeKey string) string {
	raw := strings.TrimPrefix(runtimeKey, simctlRuntimePrefix)
	if match := runtimeLabelRegex.FindStringSubmatch(raw); match != nil {
		return match[1] + " " + strings.ReplaceAll(match[2], "-", ".")
	}
	return raw
}

var iosResolutions = map[string]string{
	"iPhone 17 Pro Max":          "1320×2868",
	"iPhone 17 Pro":              "1206×2622",
	"iPhone 17 Air":              "1260×2736",
	"iPhone 17":                  "1206×2622",
	"iPhone 16 Pro Max":          "1320×2868",
	"iPhone 16 Pro":              "1206×2622",
	"iPhone 16 Plus":             "1290×2796",
	"iPhone 16":                  "1179×2556",
	"iPhone 16e":                 "1170×2532",
	"iPhone 15 Pro Max":          "1290×2796",
	"iPhone 15 Pro":              "1179×2556",
	"iPhone 15 Plus":             "1290×2796",
	"iPhone 15":                  "1179×2556",
	"iPhone 14 Pro Max":          "1290×2796",
	"iPhone 14 Pro":              "1179×2556",
	"iPhone 14 Plus":             "1284×2778",
	"iPhone 14":                  "1170×2532",
	"iPhone 13":                  "1170×2532",
	"iPhone SE (3rd generation)": "750×1334",
	"iPhone Duo":                 "1398×2034",
}

func ResolutionForIos(name string) string {
	if exact, ok := iosResolutions[name]; ok {
		return exact
	}
	if strings.Contains(strings.ToLower(name), "ipad") {
		if strings.Contains(strings.ToLower(name), "pro") {
			return "2048×2732"
		}
		return "1640×2360"
	}
	if regexp.MustCompile(`(?i)\bse\b`).MatchString(name) {
		return "750×1334"
	}
	if regexp.MustCompile(`(?i)plus|max`).MatchString(name) {
		return "1290×2796"
	}
	return "1179×2556"
}

func ResolutionForAndroid(avd string) string {
	if strings.Contains(strings.ToLower(avd), "tablet") {
		return "1600×2560"
	}
	return "1080×2400"
}

func normalizeGoldenName(value string) string {
	lower := strings.ToLower(value)
	var b strings.Builder
	lastDash := false
	for _, ch := range lower {
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') {
			b.WriteRune(ch)
			lastDash = false
		} else if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func goldenTemplateName(deviceType, runtime string) string {
	return "mote-template-" + deviceType + "-" + runtime
}

type simctlDeviceEntry struct {
	RuntimeKey   string
	RuntimeLabel string
	UDID         string
	Name         string
	State        string
	IsAvailable  *bool
}

func (d *DeviceDriver) run(command string, args []string, timeoutMs int, allowFailure bool) (CommandOutput, *DeviceError) {
	out, err := d.runner.Run(command, args, CommandOptions{TimeoutMs: timeoutMs, AllowFailure: allowFailure})
	if err != nil {
		cmdErr, _ := err.(*CommandError)
		stderr := ""
		code := -1
		if cmdErr != nil {
			stderr = cmdErr.Stderr
			code = cmdErr.ExitCode
		}
		return CommandOutput{ExitCode: code, StderrText: stderr}, &DeviceError{Message: err.Error(), Stderr: stderr}
	}
	return out, nil
}

func (d *DeviceDriver) listSimctlDevices(availableOnly bool) ([]simctlDeviceEntry, *DeviceError) {
	args := []string{"simctl", "list", "devices", "-j"}
	if availableOnly {
		args = []string{"simctl", "list", "devices", "available", "-j"}
	}
	out, err := d.run("xcrun", args, 15000, false)
	if err != nil {
		return nil, deviceErrorCode("Failed to list iOS simulators: "+err.Message, "IOS_LIST_FAILED", err.Stderr)
	}
	var parsed struct {
		Devices map[string][]struct {
			UDID        string `json:"udid"`
			Name        string `json:"name"`
			State       string `json:"state"`
			IsAvailable *bool  `json:"isAvailable"`
		} `json:"devices"`
	}
	if json.Unmarshal([]byte(out.StdoutText), &parsed) != nil {
		return []simctlDeviceEntry{}, nil
	}
	entries := []simctlDeviceEntry{}
	for runtimeKey, list := range parsed.Devices {
		label := runtimeLabel(runtimeKey)
		for i := range list {
			item := list[i]
			if item.UDID == "" || item.Name == "" {
				continue
			}
			entries = append(entries, simctlDeviceEntry{
				RuntimeKey:   runtimeKey,
				RuntimeLabel: label,
				UDID:         item.UDID,
				Name:         item.Name,
				State:        item.State,
				IsAvailable:  item.IsAvailable,
			})
		}
	}
	return entries, nil
}

func (d *DeviceDriver) discoverIosTemplates() []DriverTemplate {
	entries, err := d.listSimctlDevices(true)
	if err != nil {
		log.Printf("ios template discovery failed: %s", err.Message)
		entries = []simctlDeviceEntry{}
	}
	d.mu.Lock()
	managed := map[string]bool{}
	for id := range d.managedClones {
		managed[id] = true
	}
	d.mu.Unlock()
	goldenByName := map[string]string{}
	for _, entry := range entries {
		if strings.ToLower(entry.State) == "shutdown" && strings.HasPrefix(entry.Name, "mote-template-") {
			goldenByName[normalizeGoldenName(entry.Name)] = entry.UDID
		}
	}
	out := []DriverTemplate{}
	for _, entry := range entries {
		if entry.IsAvailable != nil && !*entry.IsAvailable {
			continue
		}
		if !strings.Contains(entry.RuntimeKey, "iOS") &&
			!strings.HasPrefix(entry.RuntimeLabel, "iOS") &&
			!strings.Contains(entry.RuntimeKey, "IPHONEOS") {
			continue
		}
		if managed[entry.UDID] || strings.HasPrefix(entry.Name, "mote-") {
			continue
		}
		warm := 0
		if entry.State == "Booted" {
			warm = 1
		}
		eta := 30
		goldenKey := normalizeGoldenName(goldenTemplateName(entry.Name, entry.RuntimeLabel))
		tpl := DriverTemplate{
			ID:            entry.UDID,
			Name:          entry.Name,
			Platform:      "ios",
			Runtime:       entry.RuntimeLabel,
			RuntimeID:     entry.RuntimeKey,
			Resolution:    ResolutionForIos(entry.Name),
			Warm:          warm,
			Booting:       0,
			BootEtaSec:    &eta,
			UDID:          entry.UDID,
			GoldenUDID:    goldenByName[goldenKey],
			GoldenChecked: true,
			State:         entry.State,
		}
		if IsFoldableIosDevice(entry.Name) {
			tpl.Foldable = true
			tpl.OuterResolution = iPhoneDuoSpec.OuterResolution
			tpl.InnerResolution = iPhoneDuoSpec.InnerResolution
		}
		out = append(out, tpl)
	}
	return out
}

func (d *DeviceDriver) findAndroidBinary(kind string) (string, *DeviceError) {
	if found := d.runner.Which(kind); found != "" {
		return found, nil
	}
	relative := []string{"platform-tools", "adb"}
	if kind == "emulator" {
		relative = []string{"emulator", "emulator"}
	}
	if d.config != nil {
		for _, sdkPath := range d.config.AndroidSdkPaths {
			candidate := filepath.Join(sdkPath, relative[0], relative[1])
			if found := d.runner.Which(candidate); found != "" {
				return found, nil
			}
		}
	}
	return "", deviceErrorCode(
		fmt.Sprintf("Android %s not found. Install the Android SDK and put %s on PATH or set ANDROID_HOME.", kind, kind),
		"ANDROID_TOOLS_MISSING",
		"",
	)
}

func (d *DeviceDriver) discoverAndroidTemplates() []DriverTemplate {
	emulatorBin, err := d.findAndroidBinary("emulator")
	if err != nil {
		return []DriverTemplate{}
	}
	out, runErr := d.run(emulatorBin, []string{"-list-avds"}, 10000, false)
	if runErr != nil {
		return []DriverTemplate{}
	}
	templates := []DriverTemplate{}
	eta := 30
	for _, raw := range strings.Split(out.StdoutText, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "*") || strings.HasPrefix(line, "INFO") || strings.HasPrefix(line, "mote-persist-") {
			continue
		}
		templates = append(templates, DriverTemplate{
			ID:         line,
			Name:       line,
			Platform:   "android",
			Runtime:    "Android",
			Resolution: ResolutionForAndroid(line),
			Warm:       0,
			Booting:    0,
			BootEtaSec: &eta,
			AVD:        line,
		})
	}
	return templates
}

func (d *DeviceDriver) ListTemplates() ([]DriverTemplate, *DeviceError) {
	ios := d.discoverIosTemplates()
	android := d.discoverAndroidTemplates()
	return append(ios, android...), nil
}

func (d *DeviceDriver) listBootedIosDevices() []AttachedDevice {
	out, err := d.run("xcrun", []string{"simctl", "list", "devices", "booted", "-j"}, 15000, false)
	if err != nil {
		log.Printf("ios booted device discovery failed: %s", err.Message)
		return []AttachedDevice{}
	}
	var parsed struct {
		Devices map[string][]struct {
			UDID        string `json:"udid"`
			Name        string `json:"name"`
			State       string `json:"state"`
			IsAvailable *bool  `json:"isAvailable"`
		} `json:"devices"`
	}
	if json.Unmarshal([]byte(out.StdoutText), &parsed) != nil {
		return []AttachedDevice{}
	}
	devices := []AttachedDevice{}
	for runtimeKey, list := range parsed.Devices {
		label := runtimeLabel(runtimeKey)
		for _, item := range list {
			if item.UDID == "" || item.Name == "" {
				continue
			}
			if item.State != "" && !strings.EqualFold(item.State, "Booted") {
				continue
			}
			resolution := ResolutionForIos(item.Name)
			width, height := parseResolutionDim(resolution, "ios")
			devices = append(devices, AttachedDevice{
				Platform:   "ios",
				DeviceID:   item.UDID,
				Name:       item.Name,
				Runtime:    label,
				Resolution: resolution,
				Width:      width,
				Height:     height,
			})
		}
	}
	return devices
}

func (d *DeviceDriver) listBootedAndroidDevices() []AttachedDevice {
	adbBin, err := d.findAndroidBinary("adb")
	if err != nil {
		return []AttachedDevice{}
	}
	out, runErr := d.run(adbBin, []string{"devices"}, 10000, false)
	if runErr != nil {
		return []AttachedDevice{}
	}
	devices := []AttachedDevice{}
	for _, raw := range strings.Split(out.StdoutText, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(strings.ToLower(line), "list of devices") || strings.HasPrefix(line, "*") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[1] != "device" {
			continue
		}
		serial := fields[0]
		resolution := ResolutionForAndroid(serial)
		width, height := parseResolutionDim(resolution, "android")
		devices = append(devices, AttachedDevice{
			Platform:   "android",
			DeviceID:   serial,
			Name:       serial,
			Runtime:    "Android",
			Resolution: resolution,
			Width:      width,
			Height:     height,
		})
	}
	return devices
}

// ListBootedDevices returns already-booted local simulators/emulators. An
// empty platform lists both platforms.
func (d *DeviceDriver) ListBootedDevices(platform string) []AttachedDevice {
	out := []AttachedDevice{}
	if platform == "" || platform == "ios" {
		out = append(out, d.listBootedIosDevices()...)
	}
	if platform == "" || platform == "android" {
		out = append(out, d.listBootedAndroidDevices()...)
	}
	return out
}

func (d *DeviceDriver) PlatformAvailability() (bool, bool) {
	ios := d.runner.Which("xcrun") != ""
	_, adbErr := d.findAndroidBinary("adb")
	_, emuErr := d.findAndroidBinary("emulator")
	return ios, adbErr == nil && emuErr == nil
}

func (d *DeviceDriver) CreateDevice(params CreateDeviceParams) (DeviceInstanceInfo, *DeviceError) {
	if params.Platform == "ios" {
		return d.createIosDevice(params)
	}
	return d.createAndroidDevice(params)
}

func (d *DeviceDriver) findShutdownGoldenIosTemplate(template DriverTemplate) *simctlDeviceEntry {
	entries, err := d.listSimctlDevices(false)
	if err != nil {
		return nil
	}
	expected := normalizeGoldenName(goldenTemplateName(template.Name, template.Runtime))
	for i := range entries {
		entry := entries[i]
		if strings.ToLower(entry.State) == "shutdown" && normalizeGoldenName(entry.Name) == expected {
			return &entry
		}
	}
	return nil
}

func extractUDID(text string) string {
	if match := uuidRegex.FindString(text); match != "" {
		return match
	}
	return ""
}

func (d *DeviceDriver) iosSlimConfig() (simslim.Mode, simslim.Profile) {
	if d == nil || d.config == nil {
		return simslim.ModeOff, simslim.Profile{}
	}
	mode := simslim.NormalizeMode(d.config.IosSlimMode)
	profile := simslim.NewProfile(d.config.IosSlimExcept, d.config.IosSlimKeep)
	return mode, profile
}

func (d *DeviceDriver) isRealExecRunner() bool {
	if d == nil || d.runner == nil {
		return false
	}
	_, ok := d.runner.(*ExecCommandRunner)
	return ok
}

func (d *DeviceDriver) prepareIosPreBootSlim(udid, runtimeID string) bool {
	if !d.isRealExecRunner() {
		return false
	}
	mode, profile := d.iosSlimConfig()
	if mode == simslim.ModeOff {
		return false
	}
	if !simslim.SupportsPersistentOverrides(runtimeID) {
		return true
	}
	if mode == simslim.ModeAuto {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := simslim.PreBootAuto(ctx, udid, runtimeID, "", profile, simslim.DefaultAutoIdle); err == nil {
			return false
		} else {
			log.Printf("ios pre-boot auto slim failed for %s (%v); falling back to plain slim", udid, err)
		}
	}
	if _, err := simslim.PreBootSlim(udid, runtimeID, profile); err != nil {
		log.Printf("ios pre-boot slim (%s) skipped for %s: %v", mode, udid, err)
	}
	return false
}

func (d *DeviceDriver) applyIosPostBootLiveSlim(udid, runtimeID string) {
	mode, profile := d.iosSlimConfig()
	if mode == simslim.ModeOff {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := simslim.ApplyLiveSlim(ctx, udid, runtimeID, profile); err != nil {
			log.Printf("ios live slim fallback skipped for %s: %v", udid, err)
		}
	}()
}

// ToggleIosServices enables or disables background service categories or
// launchd labels live on a booted iOS simulator without rebooting.
func (d *DeviceDriver) ToggleIosServices(ctx context.Context, udid string, ids []string, enable bool) (simslim.ServicesOutput, *ApiError) {
	out, err := simslim.LiveToggle(ctx, udid, ids, enable)
	if err != nil {
		return out, NewApiError(400, "IOS_SERVICES_TOGGLE_FAILED", err.Error(), nil)
	}
	return out, nil
}

func (d *DeviceDriver) createIosDevice(params CreateDeviceParams) (DeviceInstanceInfo, *DeviceError) {
	templateUDID := params.Template.UDID
	if params.Template.GoldenChecked {
		if params.Template.GoldenUDID != "" {
			templateUDID = params.Template.GoldenUDID
		}
	} else if golden := d.findShutdownGoldenIosTemplate(params.Template); golden != nil && golden.UDID != "" {
		templateUDID = golden.UDID
	}
	if templateUDID == "" {
		templateUDID = params.Template.ID
	}
	cloneName := "mote-" + params.SessionID
	out, err := d.run("xcrun", []string{"simctl", "clone", templateUDID, cloneName}, 60000, false)
	if err != nil {
		return DeviceInstanceInfo{}, deviceErrorCode(
			fmt.Sprintf("Failed to clone iOS simulator %q: %s", params.Template.Name, err.Message),
			"IOS_CLONE_FAILED", err.Stderr,
		)
	}
	udid := extractUDID(out.StdoutText)
	if udid == "" {
		entries, listErr := d.listSimctlDevices(false)
		if listErr == nil {
			matches := []simctlDeviceEntry{}
			for _, entry := range entries {
				if entry.Name == cloneName {
					matches = append(matches, entry)
				}
			}
			if len(matches) > 0 {
				udid = matches[len(matches)-1].UDID
			}
		}
	}
	if udid == "" {
		_, _ = d.run("xcrun", []string{"simctl", "delete", cloneName}, 30000, true)
		return DeviceInstanceInfo{}, deviceErrorCode(
			fmt.Sprintf("Cloned iOS simulator %q but could not determine its UDID.", cloneName),
			"IOS_CLONE_UDID_MISSING", "",
		)
	}
	d.mu.Lock()
	d.managedClones[udid] = true
	d.mu.Unlock()
	// Rebase symlinks/plists and clear copied transient caches on the fresh
	// clone so golden-template clones never leak paths back to templateUDID.
	if d.isRealExecRunner() {
		if sanitizeErr := simslim.SanitizeClonedDevice(templateUDID, udid, "", ""); sanitizeErr != nil {
			log.Printf("ios clone hygiene skipped for %s: %v", udid, sanitizeErr)
		}
	}
	needsLiveSlim := d.prepareIosPreBootSlim(udid, params.Template.RuntimeID)
	if _, bootErr := d.run("xcrun", []string{"simctl", "boot", udid}, 120000, false); bootErr != nil {
		d.mu.Lock()
		delete(d.managedClones, udid)
		d.mu.Unlock()
		_, _ = d.run("xcrun", []string{"simctl", "delete", udid}, 30000, true)
		return DeviceInstanceInfo{}, deviceErrorCode(
			fmt.Sprintf("Failed to boot iOS simulator %s: %s", udid, bootErr.Message),
			"IOS_BOOT_FAILED", bootErr.Stderr,
		)
	}
	if needsLiveSlim {
		d.applyIosPostBootLiveSlim(udid, params.Template.RuntimeID)
	}
	return DeviceInstanceInfo{DeviceID: udid, DeviceName: cloneName, UDID: udid, CloneName: cloneName}, nil
}

// BootExistingIosDevice boots a previously persisted simulator clone without
// cloning or resetting it. Returns code IOS_DEVICE_NOT_FOUND when the clone
// no longer exists on disk so the caller can fall back to a fresh clone.
func (d *DeviceDriver) BootExistingIosDevice(udid string) *DeviceError {
	entries, err := d.listSimctlDevices(false)
	if err != nil {
		return err
	}
	found := false
	alreadyBooted := false
	runtimeID := ""
	for _, entry := range entries {
		if entry.UDID == udid {
			found = true
			alreadyBooted = strings.EqualFold(entry.State, "booted")
			runtimeID = entry.RuntimeKey
			break
		}
	}
	if !found {
		return deviceErrorCode(
			fmt.Sprintf("Persisted iOS simulator %s no longer exists.", udid),
			"IOS_DEVICE_NOT_FOUND", "",
		)
	}
	if !alreadyBooted {
		needsLiveSlim := d.prepareIosPreBootSlim(udid, runtimeID)
		if _, bootErr := d.run("xcrun", []string{"simctl", "boot", udid}, 120000, false); bootErr != nil {
			detail := strings.ToLower(bootErr.Message + " " + bootErr.Stderr)
			if !strings.Contains(detail, "current state: booted") {
				return deviceErrorCode(
					fmt.Sprintf("Failed to boot persisted iOS simulator %s: %s", udid, bootErr.Message),
					"IOS_BOOT_FAILED", bootErr.Stderr,
				)
			}
		}
		if needsLiveSlim {
			d.applyIosPostBootLiveSlim(udid, runtimeID)
		}
	}
	d.mu.Lock()
	d.managedClones[udid] = true
	d.mu.Unlock()
	return nil
}

func (d *DeviceDriver) nextAndroidPort() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	port := 5554
	if d.config != nil {
		port = d.config.AndroidPortStart
	}
	if port%2 != 0 {
		port++
	}
	for d.usedPorts[port] {
		port += 2
	}
	d.usedPorts[port] = true
	return port
}

func (d *DeviceDriver) releaseAndroidPort(serial string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if strings.HasPrefix(serial, "emulator-") {
		if port, err := strconv.Atoi(strings.TrimPrefix(serial, "emulator-")); err == nil {
			delete(d.usedPorts, port)
		}
	}
	delete(d.androidPids, serial)
}

func (d *DeviceDriver) androidReadyTiming() (int, int, bool) {
	timeoutMs := 120000
	pollMs := 500
	if os.Getenv("VITEST") != "" {
		timeoutMs = 150
		pollMs = 10
	}
	if d.options.AndroidReadyTimeoutMs != nil {
		timeoutMs = *d.options.AndroidReadyTimeoutMs
	}
	if d.options.AndroidReadyPollMs != nil {
		pollMs = *d.options.AndroidReadyPollMs
	}
	if raw := strings.TrimSpace(os.Getenv("MOTE_ANDROID_READY_TIMEOUT_MS")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 0 {
			timeoutMs = v
		}
	}
	if raw := strings.TrimSpace(os.Getenv("MOTE_ANDROID_READY_POLL_MS")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			pollMs = v
		}
	}
	return timeoutMs, pollMs, true
}

func (d *DeviceDriver) waitForAndroidBoot(serial string, timeoutMs, pollMs int) *DeviceError {
	adbBin, err := d.findAndroidBinary("adb")
	if err != nil {
		return nil
	}
	probe := func() (ready bool, state string, bootCompleted string) {
		stateOut, stateErr := d.runner.Run(adbBin, []string{"-s", serial, "get-state"}, CommandOptions{TimeoutMs: 5000, AllowFailure: true})
		state = ""
		if stateErr == nil && stateOut.ExitCode == 0 {
			state = strings.TrimSpace(stateOut.StdoutText)
		}
		if state != "device" {
			return false, state, ""
		}
		bootOut, bootErr := d.runner.Run(adbBin, []string{"-s", serial, "shell", "getprop", "sys.boot_completed"}, CommandOptions{TimeoutMs: 5000, AllowFailure: true})
		bootCompleted = ""
		if bootErr == nil && bootOut.ExitCode == 0 {
			bootCompleted = strings.TrimSpace(bootOut.StdoutText)
		}
		return bootCompleted == "1", state, bootCompleted
	}
	if timeoutMs <= 0 {
		_, _, _ = probe()
		return nil
	}
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	lastState := "unknown"
	lastBoot := "unknown"
	for {
		ready, state, boot := probe()
		if state != "" {
			lastState = state
		}
		if boot != "" {
			lastBoot = boot
		}
		if ready {
			return nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return deviceErrorCode(
				fmt.Sprintf("Android emulator %s did not finish booting within %dms (state=%s, sys.boot_completed=%s).", serial, timeoutMs, lastState, lastBoot),
				"ANDROID_BOOT_TIMEOUT", "",
			)
		}
		delay := pollMs
		if int(remaining/time.Millisecond) < delay {
			delay = int(remaining / time.Millisecond)
			if delay < 1 {
				delay = 1
			}
		}
		time.Sleep(time.Duration(delay) * time.Millisecond)
	}
}

// androidAvdDir is an optional package-level override for unit tests.
var androidAvdDir string

func getAndroidAvdDir() string {
	if strings.TrimSpace(androidAvdDir) != "" {
		return strings.TrimSpace(androidAvdDir)
	}
	if dir := strings.TrimSpace(os.Getenv("ANDROID_AVD_HOME")); dir != "" {
		return dir
	}
	if sdkHome := strings.TrimSpace(os.Getenv("ANDROID_SDK_HOME")); sdkHome != "" {
		return filepath.Join(sdkHome, "avd")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".android", "avd")
}

func shortSha256(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func androidPersistedAvdName(sessionName string) string {
	return "mote-persist-" + shortSha256(strings.TrimSpace(sessionName))[:12]
}

func cleanAndroidAvdLocks(avdPath string) {
	entries, err := os.ReadDir(avdPath)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".lock") {
			_ = os.RemoveAll(filepath.Join(avdPath, entry.Name()))
		}
	}
}

func copyFileContent(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func copyAndroidAvdDir(src, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, ".lock") ||
			name == "snapshots" ||
			name == "hardware-qemu.ini" ||
			name == "read-snapshot.txt" ||
			name == "bootcompleted.ini" ||
			name == "snapshot.trace" ||
			name == "emu-launch-params.txt" {
			continue
		}
		srcPath := filepath.Join(src, name)
		dstPath := filepath.Join(dst, name)
		info, err := os.Lstat(srcPath)
		if err != nil {
			return err
		}
		if info.IsDir() {
			if err := copyAndroidAvdDir(srcPath, dstPath); err != nil {
				return err
			}
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if target, err := os.Readlink(srcPath); err == nil {
				_ = os.Symlink(target, dstPath)
			}
			continue
		}
		if err := copyFileContent(srcPath, dstPath, info.Mode().Perm()); err != nil {
			return err
		}
	}
	return nil
}

func rewriteAndroidAvdIni(templateIniPath, cloneIniPath, cloneAvd, cloneAvdDir string) error {
	relPath := filepath.ToSlash(filepath.Join("avd", cloneAvd+".avd"))
	data, err := os.ReadFile(templateIniPath)
	if err != nil {
		content := fmt.Sprintf("avd.ini.encoding=UTF-8\npath=%s\npath.rel=%s\n", cloneAvdDir, relPath)
		return os.WriteFile(cloneIniPath, []byte(content), 0o644)
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	hasPath := false
	hasPathRel := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "path=") {
			lines[i] = "path=" + cloneAvdDir
			hasPath = true
		} else if strings.HasPrefix(trimmed, "path.rel=") {
			lines[i] = "path.rel=" + relPath
			hasPathRel = true
		}
	}
	if !hasPath {
		lines = append(lines, "path="+cloneAvdDir)
	}
	if !hasPathRel {
		lines = append(lines, "path.rel="+relPath)
	}
	return os.WriteFile(cloneIniPath, []byte(strings.Join(lines, "\n")), 0o644)
}

func updateAndroidAvdConfigIni(cloneAvdDir, cloneAvd string) {
	configPath := filepath.Join(cloneAvdDir, "config.ini")
	data, err := os.ReadFile(configPath)
	if err != nil {
		return
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "AvdId=") {
			lines[i] = "AvdId=" + cloneAvd
		} else if strings.HasPrefix(trimmed, "avd.ini.displayname=") {
			lines[i] = "avd.ini.displayname=" + cloneAvd
		}
	}
	_ = os.WriteFile(configPath, []byte(strings.Join(lines, "\n")), 0o644)
}

func (d *DeviceDriver) cloneAndroidAVD(templateAvd, cloneAvd string) *DeviceError {
	avdDir := getAndroidAvdDir()
	srcDir := filepath.Join(avdDir, templateAvd+".avd")
	if info, err := os.Stat(srcDir); err != nil || !info.IsDir() {
		return deviceErrorCode(
			fmt.Sprintf("Android AVD template %q not found at %s.", templateAvd, srcDir),
			"ANDROID_DEVICE_NOT_FOUND", "",
		)
	}
	dstDir := filepath.Join(avdDir, cloneAvd+".avd")
	_ = os.RemoveAll(dstDir)
	if err := copyAndroidAvdDir(srcDir, dstDir); err != nil {
		_ = os.RemoveAll(dstDir)
		return deviceErrorCode(
			fmt.Sprintf("Failed to clone Android AVD %q to %q: %s", templateAvd, cloneAvd, err.Error()),
			"ANDROID_CLONE_FAILED", "",
		)
	}
	srcIni := filepath.Join(avdDir, templateAvd+".ini")
	dstIni := filepath.Join(avdDir, cloneAvd+".ini")
	if err := rewriteAndroidAvdIni(srcIni, dstIni, cloneAvd, dstDir); err != nil {
		_ = os.RemoveAll(dstDir)
		_ = os.Remove(dstIni)
		return deviceErrorCode(
			fmt.Sprintf("Failed to write Android AVD ini %s: %s", dstIni, err.Error()),
			"ANDROID_CLONE_FAILED", "",
		)
	}
	updateAndroidAvdConfigIni(dstDir, cloneAvd)
	return nil
}

var androidDeleteAvdMaxAttempts = 20
var androidDeleteAvdRetryDelay = 250 * time.Millisecond
var androidExitWaitTimeout = 10 * time.Second

func (d *DeviceDriver) deleteAndroidAVD(cloneAvd string) error {
	if !strings.HasPrefix(cloneAvd, "mote-persist-") {
		return nil
	}
	avdDir := getAndroidAvdDir()
	avdPath := filepath.Join(avdDir, cloneAvd+".avd")
	iniPath := filepath.Join(avdDir, cloneAvd+".ini")
	_ = os.Remove(iniPath)
	var lastErr error
	for attempt := 0; attempt < androidDeleteAvdMaxAttempts; attempt++ {
		if err := os.RemoveAll(avdPath); err != nil {
			lastErr = err
		} else if _, statErr := os.Stat(avdPath); os.IsNotExist(statErr) {
			_ = os.Remove(iniPath)
			return nil
		} else if statErr != nil {
			lastErr = statErr
		} else {
			lastErr = fmt.Errorf("directory %s still exists after RemoveAll", avdPath)
		}
		if attempt+1 < androidDeleteAvdMaxAttempts {
			time.Sleep(androidDeleteAvdRetryDelay)
		}
	}
	if lastErr != nil {
		fmt.Fprintf(os.Stderr, "[mote] warning: failed to delete Android AVD %s: %v\n", cloneAvd, lastErr)
	}
	return lastErr
}

func (d *DeviceDriver) waitForAndroidPIDExit(pid int, timeout time.Duration) {
	if d == nil || d.runner == nil || pid <= 0 || timeout <= 0 {
		return
	}
	deadline := time.Now().Add(timeout)
	pidStr := strconv.Itoa(pid)
	for {
		res, err := d.runner.Run("ps", []string{"-p", pidStr, "-o", "pid="}, CommandOptions{TimeoutMs: 2000, AllowFailure: true})
		if err != nil || res.ExitCode != 0 || strings.TrimSpace(res.StdoutText) == "" {
			return
		}
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func androidEmulatorArgs(avdName string, port int) []string {
	return androidEmulatorArgsForMode(avdName, port, false)
}

func androidEmulatorArgsForMode(avdName string, port int, persist bool) []string {
	if persist {
		return []string{"-avd", avdName, "-no-window", "-no-audio", "-port", strconv.Itoa(port)}
	}
	args := []string{"-avd", avdName, "-read-only", "-no-snapshot-save", "-no-window", "-no-audio", "-port", strconv.Itoa(port)}
	if v := strings.TrimSpace(os.Getenv("MOTE_ANDROID_COLD_BOOT")); v == "1" || strings.EqualFold(v, "true") {
		args = append(args, "-no-snapshot-load")
	}
	return args
}

func (d *DeviceDriver) bootAndroidAVD(avdName string, persist bool) (string, *DeviceError) {
	emulatorBin, err := d.findAndroidBinary("emulator")
	if err != nil {
		return "", err
	}
	port := d.nextAndroidPort()
	serial := fmt.Sprintf("emulator-%d", port)
	args := androidEmulatorArgsForMode(avdName, port, persist)
	pid, spawnErr := d.runner.SpawnDetached(emulatorBin, args, CommandOptions{TimeoutMs: 30000})
	if spawnErr != nil {
		d.releaseAndroidPort(serial)
		cmdErr, _ := spawnErr.(*CommandError)
		stderr := ""
		if cmdErr != nil {
			stderr = cmdErr.Stderr
		}
		return "", deviceErrorCode(
			fmt.Sprintf("Failed to start Android emulator %q: %s", avdName, spawnErr.Error()),
			"ANDROID_START_FAILED", stderr,
		)
	}
	d.mu.Lock()
	d.androidPids[serial] = pid
	d.mu.Unlock()
	timeoutMs, pollMs, _ := d.androidReadyTiming()
	if bootErr := d.waitForAndroidBoot(serial, timeoutMs, pollMs); bootErr != nil {
		d.mu.Lock()
		tracked := d.androidPids[serial]
		delete(d.androidPids, serial)
		d.mu.Unlock()
		if tracked > 0 {
			d.runner.Kill(tracked, "SIGTERM")
			d.waitForAndroidPIDExit(tracked, androidExitWaitTimeout)
		}
		d.releaseAndroidPort(serial)
		return "", bootErr
	}
	return serial, nil
}

func (d *DeviceDriver) createAndroidDevice(params CreateDeviceParams) (DeviceInstanceInfo, *DeviceError) {
	avdName := params.Template.AVD
	if avdName == "" {
		avdName = params.Template.Name
	}
	if avdName == "" {
		avdName = params.Template.ID
	}
	targetAvd := avdName
	cloneAvd := ""
	if params.Persist {
		cloneAvd = strings.TrimSpace(params.CloneName)
		if cloneAvd == "" {
			cloneAvd = androidPersistedAvdName(params.SessionName)
		}
		if cloneErr := d.cloneAndroidAVD(avdName, cloneAvd); cloneErr != nil {
			return DeviceInstanceInfo{}, cloneErr
		}
		cleanAndroidAvdLocks(filepath.Join(getAndroidAvdDir(), cloneAvd+".avd"))
		targetAvd = cloneAvd
	}
	serial, bootErr := d.bootAndroidAVD(targetAvd, params.Persist)
	if bootErr != nil {
		if params.Persist && cloneAvd != "" {
			_ = d.deleteAndroidAVD(cloneAvd)
		}
		return DeviceInstanceInfo{}, bootErr
	}
	return DeviceInstanceInfo{DeviceID: serial, DeviceName: avdName, Serial: serial, CloneName: cloneAvd}, nil
}

// BootExistingAndroidDevice boots a previously persisted Android AVD clone
// without cloning or resetting it. Returns code ANDROID_DEVICE_NOT_FOUND when
// the clone no longer exists on disk so the caller can fall back to cloning fresh.
func (d *DeviceDriver) BootExistingAndroidDevice(cloneAvd string) (DeviceInstanceInfo, *DeviceError) {
	avdDir := getAndroidAvdDir()
	avdPath := filepath.Join(avdDir, cloneAvd+".avd")
	iniPath := filepath.Join(avdDir, cloneAvd+".ini")
	if info, err := os.Stat(avdPath); err != nil || !info.IsDir() {
		return DeviceInstanceInfo{}, deviceErrorCode(
			fmt.Sprintf("Persisted Android AVD %s no longer exists.", cloneAvd),
			"ANDROID_DEVICE_NOT_FOUND", "",
		)
	}
	if _, err := os.Stat(iniPath); err != nil {
		return DeviceInstanceInfo{}, deviceErrorCode(
			fmt.Sprintf("Persisted Android AVD %s ini no longer exists.", cloneAvd),
			"ANDROID_DEVICE_NOT_FOUND", "",
		)
	}
	cleanAndroidAvdLocks(avdPath)
	serial, bootErr := d.bootAndroidAVD(cloneAvd, true)
	if bootErr != nil {
		return DeviceInstanceInfo{}, bootErr
	}
	return DeviceInstanceInfo{DeviceID: serial, DeviceName: cloneAvd, Serial: serial, CloneName: cloneAvd}, nil
}

func (d *DeviceDriver) DestroyDevice(params DestroyDeviceParams) *DeviceError {
	if params.Attached {
		if params.Platform == "ios" {
			target := params.UDID
			if target == "" {
				target = params.DeviceID
			}
			if target != "" {
				d.closeIosScreenshotChannel(target)
				d.closeIosPersistentUDID(target)
			}
		}
		return nil
	}
	if params.Platform == "ios" {
		return d.destroyIosDevice(params)
	}
	return d.destroyAndroidDevice(params)
}

func (d *DeviceDriver) destroyIosDevice(params DestroyDeviceParams) *DeviceError {
	target := params.UDID
	if target == "" {
		target = params.DeviceID
	}
	if target == "" {
		return nil
	}
	d.closeIosScreenshotChannel(target)
	d.closeIosPersistentUDID(target)
	_, _ = d.run("xcrun", []string{"simctl", "shutdown", target}, 60000, true)
	if params.KeepDevice {
		return nil
	}
	if delErr := func() *DeviceError {
		_, err := d.run("xcrun", []string{"simctl", "delete", target}, 60000, false)
		return err
	}(); delErr != nil {
		detail := delErr.Message + " " + delErr.Stderr
		lower := strings.ToLower(detail)
		if !strings.Contains(lower, "invalid device") && !strings.Contains(lower, "not found") && !strings.Contains(lower, "no devices") {
			return deviceErrorCode(
				fmt.Sprintf("Failed to delete iOS simulator %s: %s", target, delErr.Message),
				"IOS_DELETE_FAILED", delErr.Stderr,
			)
		}
	}
	d.mu.Lock()
	delete(d.managedClones, target)
	d.mu.Unlock()
	d.clearInstallCacheForDevice(target)
	return nil
}

func (d *DeviceDriver) destroyAndroidDevice(params DestroyDeviceParams) *DeviceError {
	serial := params.Serial
	if serial == "" {
		serial = params.DeviceID
	}
	pid := 0
	if serial != "" {
		d.mu.Lock()
		pid = d.androidPids[serial]
		delete(d.androidPids, serial)
		d.mu.Unlock()
		adbBin, findErr := d.findAndroidBinary("adb")
		if findErr == nil {
			if params.KeepDevice {
				// Flush guest filesystem buffers before shutting down so persisted
				// userdata/qcow2 writes are cleanly committed on exit.
				_, _ = d.run(adbBin, []string{"-s", serial, "shell", "sync"}, 5000, true)
			}
			_, killErr := d.run(adbBin, []string{"-s", serial, "emu", "kill"}, 20000, false)
			if killErr != nil {
				killedByPID := false
				if pid > 0 {
					killedByPID = d.runner.Kill(pid, "SIGTERM")
				}
				detail := strings.ToLower(killErr.Message + " " + killErr.Stderr)
				alreadyGone := strings.Contains(detail, "not found") || strings.Contains(detail, "no devices") || strings.Contains(detail, "unknown")
				if !killedByPID && !alreadyGone {
					return deviceErrorCode(
						fmt.Sprintf("Failed to stop Android emulator %s: %s", serial, killErr.Message),
						"ANDROID_STOP_FAILED", killErr.Stderr,
					)
				}
			}
		} else if pid > 0 {
			d.runner.Kill(pid, "SIGTERM")
		}
		d.releaseAndroidPort(serial)
		d.clearInstallCacheForDevice(serial)
	}
	if !params.KeepDevice && strings.HasPrefix(params.CloneName, "mote-persist-") {
		// Wait for QEMU/emulator to finish exiting before removing the AVD dir
		// so it doesn't leave behind locked files or recreate an empty stub dir.
		d.waitForAndroidPIDExit(pid, androidExitWaitTimeout)
		_ = d.deleteAndroidAVD(params.CloneName)
	}
	return nil
}

// ---------------------------------------------------------------------------
// iOS screenshot channel

type IosScreenshotOptions struct {
	Format   string
	Quality  *float64
	ScreenID int
}

type screenshotResult struct {
	data []byte
	err  error
}

type screenshotQueueItem struct {
	options IosScreenshotOptions
	resCh   chan screenshotResult
}

type screenshotInFlight struct {
	item  *screenshotQueueItem
	timer *time.Timer
}

type IosScreenshotChannel struct {
	udid       string
	helperBin  string
	helperArgs []string
	timeout    time.Duration

	mu        sync.Mutex
	proc      *managedProcess
	stdin     io.WriteCloser
	started   bool
	ready     bool
	closed    bool
	dead      bool
	readyCh   chan struct{}
	readyOnce sync.Once
	queue     []*screenshotQueueItem
	inFlight  *screenshotInFlight
}

const (
	iosScreenshotReadyTimeoutMs   = 6000
	iosScreenshotCaptureTimeoutMs = 10000
)

func NewIosScreenshotChannel(udid, helperBin string) *IosScreenshotChannel {
	return NewIosScreenshotChannelWithArgs(udid, helperBin, []string{udid, "--daemon"}, time.Duration(iosScreenshotCaptureTimeoutMs)*time.Millisecond)
}

func NewIosScreenshotChannelWithArgs(udid, helperBin string, args []string, timeout time.Duration) *IosScreenshotChannel {
	if len(args) == 0 {
		args = []string{udid, "--daemon"}
	}
	if timeout <= 0 {
		timeout = time.Duration(iosScreenshotCaptureTimeoutMs) * time.Millisecond
	}
	return &IosScreenshotChannel{
		udid:       udid,
		helperBin:  helperBin,
		helperArgs: append([]string{}, args...),
		timeout:    timeout,
		readyCh:    make(chan struct{}),
	}
}

func (c *IosScreenshotChannel) IsAlive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.closed && !c.dead
}

func (c *IosScreenshotChannel) closeReadyLocked() {
	c.readyOnce.Do(func() {
		if c.readyCh != nil {
			close(c.readyCh)
		}
	})
}

func (c *IosScreenshotChannel) failAllPendingLocked(err error) {
	if c.inFlight != nil {
		if c.inFlight.timer != nil {
			c.inFlight.timer.Stop()
		}
		item := c.inFlight.item
		c.inFlight = nil
		item.resCh <- screenshotResult{err: err}
	}
	for _, item := range c.queue {
		item.resCh <- screenshotResult{err: err}
	}
	c.queue = nil
}

func (c *IosScreenshotChannel) markDead(reason string) {
	c.mu.Lock()
	if c.dead || c.closed {
		c.mu.Unlock()
		return
	}
	c.dead = true
	c.ready = false
	c.failAllPendingLocked(fmt.Errorf("%s", reason))
	proc := c.proc
	c.proc = nil
	c.stdin = nil
	c.closeReadyLocked()
	c.mu.Unlock()
	if proc != nil {
		proc.Terminate()
	}
}

func (c *IosScreenshotChannel) ensureStarted() bool {
	c.mu.Lock()
	if c.closed || c.dead {
		c.mu.Unlock()
		return false
	}
	if c.ready && c.proc != nil && !c.proc.Exited() {
		c.mu.Unlock()
		return true
	}
	if c.started {
		ch := c.readyCh
		c.mu.Unlock()
		timer := time.NewTimer(time.Duration(iosScreenshotReadyTimeoutMs) * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ch:
		case <-timer.C:
			return false
		}
		c.mu.Lock()
		ok := c.ready && !c.dead && !c.closed
		c.mu.Unlock()
		return ok
	}
	c.started = true
	cmd := exec.Command(c.helperBin, c.helperArgs...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		c.dead = true
		c.closeReadyLocked()
		c.mu.Unlock()
		return false
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		c.dead = true
		c.closeReadyLocked()
		c.mu.Unlock()
		return false
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		c.dead = true
		c.closeReadyLocked()
		c.mu.Unlock()
		return false
	}
	proc, err := startManagedProcess(cmd)
	if err != nil {
		c.dead = true
		c.closeReadyLocked()
		c.mu.Unlock()
		return false
	}
	c.proc = proc
	c.stdin = stdin
	ch := c.readyCh
	c.mu.Unlock()
	go c.readStdout(stdout)
	go c.readStderr(stderr)
	go func() {
		<-proc.Done()
		c.mu.Lock()
		current := c.proc == proc
		c.mu.Unlock()
		if current {
			c.markDead(fmt.Sprintf("ios-screenshot process exited for %s.", c.udid))
		}
	}()
	timer := time.NewTimer(time.Duration(iosScreenshotReadyTimeoutMs) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
	}
	c.mu.Lock()
	ok := c.ready && !c.dead && !c.closed
	if !ok && !c.dead && !c.closed {
		c.dead = true
		c.failAllPendingLocked(fmt.Errorf("ios-screenshot helper for %s failed to become ready.", c.udid))
		c.closeReadyLocked()
		proc := c.proc
		c.proc = nil
		c.stdin = nil
		c.mu.Unlock()
		if proc != nil {
			proc.Terminate()
		}
		return false
	}
	c.mu.Unlock()
	return ok
}

func (c *IosScreenshotChannel) readStderr(reader io.Reader) {
	buf := make([]byte, 4096)
	var acc strings.Builder
	for {
		n, err := reader.Read(buf)
		if n > 0 {
			acc.Write(buf[:n])
			if strings.Contains(acc.String(), "ready") {
				c.mu.Lock()
				if !c.ready && !c.dead && !c.closed {
					c.ready = true
					c.closeReadyLocked()
				}
				c.mu.Unlock()
			}
		}
		if err != nil {
			return
		}
	}
}

func (c *IosScreenshotChannel) readStdout(reader io.Reader) {
	br := bufio.NewReader(reader)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		var header struct {
			OK    *bool  `json:"ok"`
			Bytes *int   `json:"bytes"`
			Error string `json:"error"`
		}
		if json.Unmarshal([]byte(trimmed), &header) != nil {
			c.mu.Lock()
			active := c.inFlight
			c.mu.Unlock()
			if active != nil {
				c.finishRequest(active, nil, fmt.Errorf("Invalid JSON header from ios-screenshot"))
			}
			continue
		}
		c.mu.Lock()
		active := c.inFlight
		c.mu.Unlock()
		if active == nil {
			continue
		}
		if header.OK == nil || !*header.OK {
			msg := header.Error
			if msg == "" {
				msg = "iOS native screenshot failed."
			}
			c.finishRequest(active, nil, fmt.Errorf("%s", msg))
			continue
		}
		byteCount := 0
		if header.Bytes != nil {
			byteCount = *header.Bytes
		}
		if byteCount <= 0 {
			c.finishRequest(active, nil, fmt.Errorf("iOS native screenshot returned 0 bytes."))
			continue
		}
		data := make([]byte, byteCount)
		if _, err := io.ReadFull(br, data); err != nil {
			c.finishRequest(active, nil, fmt.Errorf("Failed to read iOS screenshot bytes: %v", err))
			c.markDead(fmt.Sprintf("ios-screenshot read failed for %s.", c.udid))
			return
		}
		c.finishRequest(active, data, nil)
	}
}

func (c *IosScreenshotChannel) finishRequest(active *screenshotInFlight, data []byte, err error) {
	c.mu.Lock()
	if c.inFlight == active {
		if active.timer != nil {
			active.timer.Stop()
		}
		c.inFlight = nil
	}
	c.mu.Unlock()
	active.item.resCh <- screenshotResult{data: data, err: err}
	c.mu.Lock()
	c.drainLocked()
	c.mu.Unlock()
}

func (c *IosScreenshotChannel) drainLocked() {
	if c.closed || c.dead || !c.ready || c.inFlight != nil || len(c.queue) == 0 {
		return
	}
	next := c.queue[0]
	c.queue = c.queue[1:]
	if c.stdin == nil {
		next.resCh <- screenshotResult{err: fmt.Errorf("ios-screenshot stdin is not writable for %s.", c.udid)}
		go c.markDead(fmt.Sprintf("ios-screenshot stdin closed for %s.", c.udid))
		return
	}
	active := &screenshotInFlight{item: next}
	c.inFlight = active
	active.timer = time.AfterFunc(c.timeout, func() {
		c.mu.Lock()
		if c.inFlight == active {
			c.inFlight = nil
			c.mu.Unlock()
			next.resCh <- screenshotResult{err: fmt.Errorf("ios-screenshot timed out after %dms for %s.", c.timeout.Milliseconds(), c.udid)}
			c.markDead(fmt.Sprintf("ios-screenshot timed out for %s.", c.udid))
			return
		}
		c.mu.Unlock()
	})
	payload := map[string]any{"format": "png"}
	if next.options.Format == "jpeg" {
		payload["format"] = "jpeg"
	}
	if next.options.Quality != nil {
		payload["quality"] = *next.options.Quality
	}
	if next.options.Format == "" {
		payload["format"] = "png"
	}
	if next.options.ScreenID > 0 {
		payload["screenId"] = next.options.ScreenID
		if rot := DuoDisplayRotationCW(next.options.ScreenID); rot > 0 {
			payload["rotate"] = rot
		}
	}
	data, _ := json.Marshal(payload)
	if _, err := c.stdin.Write(append(data, '\n')); err != nil {
		if active.timer != nil {
			active.timer.Stop()
		}
		if c.inFlight == active {
			c.inFlight = nil
		}
		next.resCh <- screenshotResult{err: fmt.Errorf("ios-screenshot write failed for %s: %v", c.udid, err)}
		go c.markDead(fmt.Sprintf("ios-screenshot write failed for %s.", c.udid))
	}
}

func (c *IosScreenshotChannel) Capture(options IosScreenshotOptions) ([]byte, error) {
	c.mu.Lock()
	if c.closed || c.dead {
		c.mu.Unlock()
		return nil, fmt.Errorf("iOS screenshot channel for %s is closed.", c.udid)
	}
	item := &screenshotQueueItem{options: options, resCh: make(chan screenshotResult, 1)}
	c.queue = append(c.queue, item)
	c.mu.Unlock()
	if !c.ensureStarted() {
		c.mu.Lock()
		c.failAllPendingLocked(fmt.Errorf("Failed to start ios-screenshot helper for %s.", c.udid))
		c.mu.Unlock()
	}
	c.mu.Lock()
	c.drainLocked()
	c.mu.Unlock()
	res := <-item.resCh
	if res.err != nil {
		return nil, res.err
	}
	return res.data, nil
}

func (c *IosScreenshotChannel) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.ready = false
	c.failAllPendingLocked(fmt.Errorf("iOS screenshot channel for %s was closed.", c.udid))
	proc := c.proc
	stdin := c.stdin
	c.proc = nil
	c.stdin = nil
	c.closeReadyLocked()
	c.mu.Unlock()
	if stdin != nil {
		_ = stdin.Close()
	}
	if proc != nil {
		proc.Terminate()
	}
}

func (d *DeviceDriver) closeIosScreenshotChannel(udid string) {
	d.mu.Lock()
	channel := d.iosScreenshotChannels[udid]
	delete(d.iosScreenshotChannels, udid)
	d.mu.Unlock()
	if channel != nil {
		channel.Close()
	}
}

func (d *DeviceDriver) nativeIosScreenshotEnabled() bool {
	if d.options.NativeIosScreenshot != nil {
		return *d.options.NativeIosScreenshot
	}
	return runtime.GOOS == "darwin"
}

func (d *DeviceDriver) nativeIosFrameCaptureEnabled() bool {
	if d.options.NativeIosFrameCapture != nil {
		return *d.options.NativeIosFrameCapture
	}
	if d.options.ResolveIosFrameCaptureHelper != nil {
		return true
	}
	if d.options.NativeIosScreenshot != nil {
		return *d.options.NativeIosScreenshot
	}
	return runtime.GOOS == "darwin"
}

func (d *DeviceDriver) resolveScreenshotHelper() string {
	if d.options.ResolveIosScreenshotHelper != nil {
		return d.options.ResolveIosScreenshotHelper()
	}
	return EnsureIosScreenshotHelper()
}

func (d *DeviceDriver) resolveFrameCaptureHelper() string {
	if d.options.ResolveIosFrameCaptureHelper != nil {
		return d.options.ResolveIosFrameCaptureHelper()
	}
	return EnsureIosFrameCaptureHelper()
}

func (d *DeviceDriver) resolveWindowCaptureHelper() string {
	if d.options.ResolveIosWindowCaptureHelper != nil {
		return d.options.ResolveIosWindowCaptureHelper()
	}
	return EnsureIosWindowCaptureHelper()
}

func (d *DeviceDriver) captureIosWindowScreenshot(params CaptureScreenshotParams) ([]byte, *DeviceError) {
	helperBin := d.resolveWindowCaptureHelper()
	if helperBin == "" {
		return nil, deviceErrorCode(
			"iOS window capture helper (ios-window-capture) is unavailable on this host.",
			"SCREENSHOT_FAILED", "",
		)
	}
	title := strings.TrimSpace(params.DeviceName)
	if title == "" {
		title = strings.TrimSpace(params.UDID)
	}
	if title == "" {
		title = strings.TrimSpace(params.DeviceID)
	}
	if title == "" {
		return nil, deviceErrorCode("iOS window capture requires a device name.", "SCREENSHOT_FAILED", "")
	}
	tmpFile := filepath.Join(os.TempDir(), "mote-window-"+randomHex(6)+".png")
	args := []string{"--title", title, "--out", tmpFile}
	if params.LongPress != nil {
		args = append(args,
			"--long-press",
			strconv.FormatFloat(params.LongPress.X, 'f', -1, 64),
			strconv.FormatFloat(params.LongPress.Y, 'f', -1, 64),
			strconv.Itoa(params.LongPress.DurationMs),
		)
		if params.LongPress.SettleMs != nil {
			args = append(args, "--settle", strconv.Itoa(*params.LongPress.SettleMs))
		}
	}
	_, runErr := d.run(helperBin, args, 30000, false)
	if runErr != nil {
		_ = os.Remove(tmpFile)
		return nil, deviceErrorCode("Failed to capture iOS window screenshot: "+runErr.Message, "SCREENSHOT_FAILED", runErr.Stderr)
	}
	data, readErr := os.ReadFile(tmpFile)
	_ = os.Remove(tmpFile)
	if readErr != nil {
		return nil, deviceErrorCode("Failed to read iOS window screenshot: "+readErr.Error(), "SCREENSHOT_READ_FAILED", "")
	}
	if len(data) == 0 {
		return nil, deviceErrorCode("iOS window screenshot was empty.", "SCREENSHOT_FAILED", "")
	}
	return data, nil
}

func (d *DeviceDriver) captureIosFrameScreenshot(udid string) ([]byte, bool) {
	if udid == "" {
		return nil, false
	}
	helperBin := d.resolveFrameCaptureHelper()
	if helperBin == "" {
		return nil, false
	}
	tmpFile := filepath.Join(os.TempDir(), "mote-frame-"+randomHex(6)+".png")
	args := []string{udid, tmpFile}
	if screenID := d.IosDisplayID(udid); screenID > 0 {
		args = append(args, "--screen-id", strconv.Itoa(screenID))
	}
	if _, err := d.run(helperBin, args, 15000, false); err != nil {
		_ = os.Remove(tmpFile)
		return nil, false
	}
	data, err := os.ReadFile(tmpFile)
	_ = os.Remove(tmpFile)
	if err != nil || len(data) == 0 {
		return nil, false
	}
	return data, true
}

func (d *DeviceDriver) captureIosScreenshot(params CaptureScreenshotParams) ([]byte, *DeviceError) {
	if params.Window {
		return d.captureIosWindowScreenshot(params)
	}
	udid := params.UDID
	if udid == "" {
		udid = params.DeviceID
	}
	if driver := d.getIosPersistentDriver(); driver != nil && udid != "" {
		if data, err := driver.Screenshot(context.Background(), udid); err == nil && len(data) > 0 {
			return data, nil
		}
	}
	if d.nativeIosFrameCaptureEnabled() {
		if data, ok := d.captureIosFrameScreenshot(udid); ok {
			return data, nil
		}
	}
	if d.nativeIosScreenshotEnabled() {
		helperBin := d.resolveScreenshotHelper()
		if helperBin != "" {
			d.mu.Lock()
			channel := d.iosScreenshotChannels[udid]
			if channel != nil && !channel.IsAlive() {
				channel.Close()
				delete(d.iosScreenshotChannels, udid)
				channel = nil
			}
			if channel == nil {
				channel = NewIosScreenshotChannel(udid, helperBin)
				d.iosScreenshotChannels[udid] = channel
			}
			d.mu.Unlock()
			format := params.Format
			if format == "" {
				format = "png"
			}
			data, err := channel.Capture(IosScreenshotOptions{Format: format, Quality: params.Quality, ScreenID: d.IosDisplayID(udid)})
			if err == nil && len(data) > 0 {
				return data, nil
			}
			d.closeIosScreenshotChannel(udid)
		}
	}
	tmpFile := filepath.Join(os.TempDir(), "mote-shot-"+randomHex(6)+".png")
	_, runErr := d.run("xcrun", []string{"simctl", "io", udid, "screenshot", tmpFile}, 30000, false)
	if runErr != nil {
		_ = os.Remove(tmpFile)
		return nil, deviceErrorCode("Failed to capture iOS screenshot: "+runErr.Message, "SCREENSHOT_FAILED", runErr.Stderr)
	}
	data, readErr := os.ReadFile(tmpFile)
	_ = os.Remove(tmpFile)
	if readErr != nil {
		return nil, deviceErrorCode("Failed to read iOS screenshot: "+readErr.Error(), "SCREENSHOT_READ_FAILED", "")
	}
	return data, nil
}

func (d *DeviceDriver) captureAndroidScreenshot(params CaptureScreenshotParams) ([]byte, *DeviceError) {
	serial := params.Serial
	if serial == "" {
		serial = params.DeviceID
	}
	if driver := d.getAndroidAutomationDriver(); driver != nil && serial != "" {
		if data, err := driver.Screenshot(serial); err == nil && len(data) > 0 {
			return data, nil
		}
	}
	adbBin, err := d.findAndroidBinary("adb")
	if err != nil {
		return nil, deviceErrorCode("Failed to capture Android screenshot: "+err.Message, "SCREENSHOT_FAILED", "")
	}
	out, runErr := d.run(adbBin, []string{"-s", serial, "exec-out", "screencap", "-p"}, 30000, false)
	if runErr != nil {
		return nil, deviceErrorCode("Failed to capture Android screenshot: "+runErr.Message, "SCREENSHOT_FAILED", runErr.Stderr)
	}
	if len(out.Stdout) == 0 {
		return nil, deviceErrorCode(fmt.Sprintf("Android screenshot for %s was empty.", serial), "SCREENSHOT_FAILED", "")
	}
	return out.Stdout, nil
}

func (d *DeviceDriver) CaptureScreenshot(params CaptureScreenshotParams) ([]byte, *DeviceError) {
	if params.Platform == "ios" {
		return d.captureIosScreenshot(params)
	}
	return d.captureAndroidScreenshot(params)
}

func splitLogOutput(text string, limit int) []string {
	lines := []string{}
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimRightFunc(strings.TrimSuffix(raw, "\r"), unicode.IsSpace)
		if len(line) > 0 {
			lines = append(lines, line)
		}
	}
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	return lines
}

var (
	logcatThreadtimeTagRe = regexp.MustCompile(`^\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}\.\d+\s+\d+\s+\d+\s+[VDIWEFA]\s+([^:]+?)\s*:`)
	logcatBriefTagRe      = regexp.MustCompile(`^[VDIWEFA]/([^(]+?)\(\s*\d+\):`)
	iosCompactTagRe       = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}\.\d+\s+[A-Za-z]+\s+([^\[:\s]+)(?:\[|:|\s)`)
)

func extractLogTag(line string) (string, bool) {
	if m := logcatThreadtimeTagRe.FindStringSubmatch(line); m != nil {
		return strings.TrimSpace(m[1]), true
	}
	if m := logcatBriefTagRe.FindStringSubmatch(line); m != nil {
		return strings.TrimSpace(m[1]), true
	}
	if m := iosCompactTagRe.FindStringSubmatch(line); m != nil {
		return strings.TrimSpace(m[1]), true
	}
	return "", false
}

func (f SessionLogsFilter) isEmpty() bool {
	return strings.TrimSpace(f.App) == "" && strings.TrimSpace(f.Tag) == "" && strings.TrimSpace(f.Grep) == ""
}

func filterLogLines(lines []string, filter SessionLogsFilter) []string {
	app := strings.ToLower(strings.TrimSpace(filter.App))
	tag := strings.TrimSpace(filter.Tag)
	grep := strings.ToLower(strings.TrimSpace(filter.Grep))
	if app == "" && tag == "" && grep == "" {
		return lines
	}
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		lower := strings.ToLower(line)
		if app != "" && !strings.Contains(lower, app) {
			continue
		}
		if tag != "" {
			if extracted, ok := extractLogTag(line); ok {
				if !strings.EqualFold(extracted, tag) {
					continue
				}
			} else if !strings.Contains(lower, strings.ToLower(tag)) {
				continue
			}
		}
		if grep != "" && !strings.Contains(lower, grep) {
			continue
		}
		out = append(out, line)
	}
	return out
}

func (d *DeviceDriver) SessionLogs(params SessionLogsParams) ([]string, *DeviceError) {
	limit := params.Lines
	if limit < 1 {
		limit = 1
	}
	if limit > 500 {
		limit = 500
	}
	filter := SessionLogsFilter{App: params.App, Tag: params.Tag, Grep: params.Grep}
	rawLimit := limit
	if !filter.isEmpty() {
		rawLimit = limit * 5
		if rawLimit < 500 {
			rawLimit = 500
		}
		if rawLimit > 2000 {
			rawLimit = 2000
		}
	}
	if params.Platform == "ios" {
		udid := params.UDID
		if udid == "" {
			udid = params.DeviceID
		}
		out, err := d.run("xcrun", []string{"simctl", "spawn", udid, "log", "show", "--last", "2m", "--style", "compact"}, 30000, false)
		if err != nil {
			return nil, deviceErrorCode("Failed to read iOS logs: "+err.Message, "LOGS_FAILED", err.Stderr)
		}
		lines := filterLogLines(splitLogOutput(out.StdoutText, rawLimit), filter)
		if len(lines) > limit {
			lines = lines[len(lines)-limit:]
		}
		return lines, nil
	}
	adbBin, err := d.findAndroidBinary("adb")
	if err != nil {
		return nil, deviceErrorCode("Failed to read Android logs: "+err.Message, "LOGS_FAILED", "")
	}
	serial := params.Serial
	if serial == "" {
		serial = params.DeviceID
	}
	out, runErr := d.run(adbBin, []string{"-s", serial, "logcat", "-d", "-t", strconv.Itoa(rawLimit)}, 30000, false)
	if runErr != nil {
		return nil, deviceErrorCode("Failed to read Android logs: "+runErr.Message, "LOGS_FAILED", runErr.Stderr)
	}
	lines := filterLogLines(splitLogOutput(out.StdoutText, rawLimit), filter)
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	return lines, nil
}

var deepLinkRegex = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)

func quoteAndroidShellArg(value string) string {
	if regexp.MustCompile(`[&;|<>()$` + "`" + `"'\\ \t*?\[\]{}!]`).MatchString(value) {
		return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
	}
	return value
}

func (d *DeviceDriver) OpenApp(params OpenAppParams) *DeviceError {
	target := strings.TrimSpace(params.App)
	isURL := deepLinkRegex.MatchString(target)
	if params.Platform == "ios" {
		udid := params.UDID
		if udid == "" {
			udid = params.DeviceID
		}
		args := []string{"simctl", "launch", udid, target}
		cmdOpts := CommandOptions{TimeoutMs: 30000, AllowFailure: true}
		if isURL {
			args = []string{"simctl", "openurl", udid, target}
		} else if params.HotReloadDylib != "" && params.HotReloadPort > 0 {
			args = []string{"simctl", "launch", "--terminate-running-process", udid, target}
			cmdOpts.Env = map[string]string{
				"SIMCTL_CHILD_DYLD_INSERT_LIBRARIES": params.HotReloadDylib,
				"SIMCTL_CHILD_MOTE_HOT_RELOAD_PORT":  strconv.Itoa(params.HotReloadPort),
			}
		}
		out, err := d.runner.Run("xcrun", args, cmdOpts)
		if err != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to open %q on iOS simulator: %s", target, err.Error()), "OPEN_FAILED", "")
		}
		if out.ExitCode != 0 {
			detail := strings.TrimSpace(out.StderrText)
			if detail == "" {
				detail = fmt.Sprintf("exit %d", out.ExitCode)
			}
			return deviceErrorCode(fmt.Sprintf("Failed to open %q on iOS simulator: %s", target, detail), "OPEN_FAILED", out.StderrText)
		}
		return nil
	}
	adbBin, err := d.findAndroidBinary("adb")
	if err != nil {
		return deviceErrorCode(fmt.Sprintf("Failed to open %q on Android emulator: %s", target, err.Message), "OPEN_FAILED", "")
	}
	serial := params.Serial
	if serial == "" {
		serial = params.DeviceID
	}
	if params.ForceStop && !isURL && target != "" {
		_, _ = d.runner.Run(adbBin, []string{"-s", serial, "shell", "am", "force-stop", target}, CommandOptions{TimeoutMs: 15000, AllowFailure: true})
	}
	var args []string
	var lastErr *DeviceError
	maxAttempts := 1
	if !isURL {
		maxAttempts = 3
	}
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			time.Sleep(androidOpenRetryDelay)
		}
		if isURL {
			// Best-effort disable Chrome's First-Run Experience so the initial VIEW intent is not dropped.
			_, _ = d.runner.Run(adbBin, []string{"-s", serial, "shell", "echo 'chrome --disable-fre --no-default-browser-check --no-first-run' > /data/local/tmp/chrome-command-line"}, CommandOptions{TimeoutMs: 5000, AllowFailure: true})
			args = []string{"-s", serial, "shell", "am", "start", "-a", "android.intent.action.VIEW", "-d", quoteAndroidShellArg(target)}
		} else {
			component := ""
			resolved, resolveErr := d.runner.Run(adbBin, []string{"-s", serial, "shell", "cmd", "package", "resolve-activity", "--brief", target}, CommandOptions{TimeoutMs: 30000, AllowFailure: true})
			if resolveErr == nil && resolved.ExitCode == 0 {
				component = parseAndroidResolvedActivity(resolved.StdoutText)
			}
			if component != "" {
				args = []string{"-s", serial, "shell", "am", "start", "-n", component}
			} else {
				args = []string{"-s", serial, "shell", "monkey", "-p", target, "-c", "android.intent.category.LAUNCHER", "1"}
			}
		}
		out, execErr := d.runner.Run(adbBin, args, CommandOptions{TimeoutMs: 30000, AllowFailure: true})
		if execErr == nil && out.ExitCode == 0 {
			lastErr = nil
			break
		}
		errMsg := ""
		stderr := out.StderrText
		if execErr != nil {
			errMsg = execErr.Error()
		} else {
			errMsg = fmt.Sprintf("exit status %d", out.ExitCode)
			parts := []string{}
			if s := strings.TrimSpace(out.StderrText); s != "" {
				parts = append(parts, s)
			}
			if s := strings.TrimSpace(out.StdoutText); s != "" && s != strings.TrimSpace(out.StderrText) {
				parts = append(parts, s)
			}
			if len(parts) > 0 {
				// monkey prints verbose args first and the actual error (e.g.
				// "** No activities found to run, monkey aborted.") at the end
				// of stdout/stderr.
				flat := strings.ReplaceAll(strings.Join(parts, " "), "\n", " ")
				if len(flat) > 300 {
					flat = "..." + flat[len(flat)-300:]
				}
				errMsg += ": " + flat
			}
		}
		lastErr = deviceErrorCode(fmt.Sprintf("Failed to open %q on Android emulator: %s", target, errMsg), "OPEN_FAILED", stderr)
		if isURL || !isTransientAndroidOpenOutput(errMsg, out.StdoutText, stderr) {
			break
		}
	}
	if lastErr != nil {
		return lastErr
	}
	if !isURL {
		d.waitForAndroidForeground(adbBin, serial, target, androidOpenForegroundTimeout, androidOpenForegroundPollInterval)
	}
	return nil
}

var (
	androidOpenForegroundTimeout      = 3 * time.Second
	androidOpenForegroundPollInterval = 50 * time.Millisecond
	androidOpenSettleDelay            = 100 * time.Millisecond
	androidOpenRetryDelay             = 350 * time.Millisecond
)

func isTransientAndroidOpenOutput(parts ...string) bool {
	combined := strings.ToLower(strings.Join(parts, " "))
	return strings.Contains(combined, "no activities found") ||
		strings.Contains(combined, "activity class") ||
		strings.Contains(combined, "monkey aborted") ||
		strings.Contains(combined, "package manager")
}

func isTransientAndroidOpenError(err *DeviceError) bool {
	if err == nil {
		return false
	}
	return isTransientAndroidOpenOutput(err.Message, err.Stderr)
}

func isAndroidStartingWindow(dumpsysOutput string) bool {
	for _, line := range strings.Split(dumpsysOutput, "\n") {
		if !strings.Contains(line, "mCurrentFocus=") && !strings.Contains(line, "mFocusedApp=") {
			continue
		}
		if strings.Contains(line, "Splash Screen") || strings.Contains(line, "SnapshotStartingWindow") {
			return true
		}
	}
	return false
}

func (d *DeviceDriver) waitForAndroidForeground(adbBin, serial, target string, timeout, interval time.Duration) {
	if target == "" || timeout <= 0 {
		return
	}
	if interval <= 0 {
		interval = 100 * time.Millisecond
	}
	deadline := time.Now().Add(timeout)
	for {
		out, err := d.runner.Run(adbBin, []string{"-s", serial, "shell", "dumpsys", "window"}, CommandOptions{TimeoutMs: 5000, AllowFailure: true})
		if err == nil && out.ExitCode == 0 &&
			ParseAndroidForegroundPackage(out.StdoutText) == target &&
			!isAndroidStartingWindow(out.StdoutText) {
			if androidOpenSettleDelay > 0 {
				time.Sleep(androidOpenSettleDelay)
			}
			return
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return
		}
		sleep := interval
		if remaining < sleep {
			sleep = remaining
		}
		time.Sleep(sleep)
	}
}

func (d *DeviceDriver) ClearAppData(params ClearAppDataParams) *DeviceError {
	app := strings.TrimSpace(params.App)
	if app == "" {
		return deviceErrorCode("App identifier is required.", "INVALID_REQUEST", "")
	}
	if params.Platform == "ios" {
		udid := params.UDID
		if udid == "" {
			udid = params.DeviceID
		}
		_, _ = d.run("xcrun", []string{"simctl", "terminate", udid, app}, 10000, true)
		_, _ = d.run("xcrun", []string{"simctl", "privacy", udid, "reset", "all", app}, 10000, true)
		out, err := d.run("xcrun", []string{"simctl", "get_app_container", udid, app, "data"}, 10000, false)
		if err != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to clear data for %q on iOS simulator: %s", app, err.Message), "CLEAR_DATA_FAILED", err.Stderr)
		}
		container := strings.TrimSpace(out.StdoutText)
		if container != "" {
			entries, readErr := os.ReadDir(container)
			if readErr != nil {
				return deviceErrorCode(fmt.Sprintf("Failed to clear data for %q on iOS simulator: %v", app, readErr), "CLEAR_DATA_FAILED", "")
			}
			for _, entry := range entries {
				if removeErr := os.RemoveAll(filepath.Join(container, entry.Name())); removeErr != nil {
					return deviceErrorCode(fmt.Sprintf("Failed to clear data for %q on iOS simulator: %v", app, removeErr), "CLEAR_DATA_FAILED", "")
				}
			}
		}
		return nil
	}
	adbBin, err := d.findAndroidBinary("adb")
	if err != nil {
		return deviceErrorCode(fmt.Sprintf("Failed to clear data for %q on Android emulator: %s", app, err.Message), "CLEAR_DATA_FAILED", "")
	}
	serial := params.Serial
	if serial == "" {
		serial = params.DeviceID
	}
	if _, runErr := d.run(adbBin, []string{"-s", serial, "shell", "pm", "clear", app}, 30000, false); runErr != nil {
		return deviceErrorCode(fmt.Sprintf("Failed to clear data for %q on Android emulator: %s", app, runErr.Message), "CLEAR_DATA_FAILED", runErr.Stderr)
	}
	return nil
}

func (d *DeviceDriver) SetAppearance(params AppearanceParams) *DeviceError {
	appearance := strings.ToLower(strings.TrimSpace(params.Appearance))
	if appearance != "dark" && appearance != "light" {
		return deviceErrorCode(`appearance must be "dark" or "light".`, "INVALID_INPUT", "")
	}
	if params.Platform == "ios" {
		udid := params.UDID
		if udid == "" {
			udid = params.DeviceID
		}
		if _, err := d.run("xcrun", []string{"simctl", "ui", udid, "appearance", appearance}, 15000, false); err != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to set appearance on iOS simulator: %s", err.Message), "APPEARANCE_FAILED", err.Stderr)
		}
		return nil
	}
	adbBin, err := d.findAndroidBinary("adb")
	if err != nil {
		return deviceErrorCode(fmt.Sprintf("Failed to set appearance on Android emulator: %s", err.Message), "APPEARANCE_FAILED", "")
	}
	serial := params.Serial
	if serial == "" {
		serial = params.DeviceID
	}
	mode := "no"
	if appearance == "dark" {
		mode = "yes"
	}
	if _, runErr := d.run(adbBin, []string{"-s", serial, "shell", "cmd", "uimode", "night", mode}, 15000, false); runErr != nil {
		return deviceErrorCode(fmt.Sprintf("Failed to set appearance on Android emulator: %s", runErr.Message), "APPEARANCE_FAILED", runErr.Stderr)
	}
	return nil
}

func (d *DeviceDriver) SetLocation(params LocationParams) *DeviceError {
	lat := strings.TrimSpace(formatGoNumber(params.Latitude))
	lng := strings.TrimSpace(formatGoNumber(params.Longitude))
	if params.Platform == "ios" {
		udid := params.UDID
		if udid == "" {
			udid = params.DeviceID
		}
		if _, err := d.run("xcrun", []string{"simctl", "location", udid, "set", lat + "," + lng}, 15000, false); err != nil {
			return deviceErrorCode(fmt.Sprintf("Failed to set location on iOS simulator: %s", err.Message), "LOCATION_FAILED", err.Stderr)
		}
		return nil
	}
	adbBin, err := d.findAndroidBinary("adb")
	if err != nil {
		return deviceErrorCode(fmt.Sprintf("Failed to set location on Android emulator: %s", err.Message), "LOCATION_FAILED", "")
	}
	serial := params.Serial
	if serial == "" {
		serial = params.DeviceID
	}
	if _, runErr := d.run(adbBin, []string{"-s", serial, "emu", "geo", "fix", lng, lat}, 15000, false); runErr != nil {
		return deviceErrorCode(fmt.Sprintf("Failed to set location on Android emulator: %s", runErr.Message), "LOCATION_FAILED", runErr.Stderr)
	}
	return nil
}

func (d *DeviceDriver) PushNotification(params PushNotificationParams) *DeviceError {
	if len(params.Payload) == 0 {
		return deviceErrorCode("Push payload is required.", "INVALID_REQUEST", "")
	}
	if params.Platform != "ios" {
		return deviceErrorCode("Push notifications are only supported on iOS simulators.", "PUSH_UNSUPPORTED", "")
	}
	pushType := strings.ToLower(strings.TrimSpace(params.PushType))
	if pushType == "" {
		var parsed map[string]any
		if json.Unmarshal(params.Payload, &parsed) == nil {
			if raw, ok := parsed["apns-push-type"].(string); ok {
				pushType = strings.ToLower(strings.TrimSpace(raw))
			}
		}
	}
	if pushType == "liveactivity" {
		return deviceErrorCode("iOS Simulator xcrun simctl push does not support apns-push-type: liveactivity (only application remote push notifications are supported; VoIP, Complication, File Provider, and other types are not supported).", "LIVE_ACTIVITY_UNSUPPORTED", "")
	}
	if pushType != "" && pushType != "alert" && pushType != "background" {
		return deviceErrorCode(fmt.Sprintf("iOS Simulator xcrun simctl push does not support apns-push-type: %s (only application remote push notifications are supported; VoIP, Complication, File Provider, and other types are not supported).", pushType), "PUSH_TYPE_UNSUPPORTED", "")
	}
	udid := params.UDID
	if udid == "" {
		udid = params.DeviceID
	}
	tmp, err := os.CreateTemp("", "mote-push-*.json")
	if err != nil {
		return deviceErrorCode(fmt.Sprintf("Failed to prepare push payload: %v", err), "PUSH_FAILED", "")
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, writeErr := tmp.Write(params.Payload); writeErr != nil {
		_ = tmp.Close()
		return deviceErrorCode(fmt.Sprintf("Failed to prepare push payload: %v", writeErr), "PUSH_FAILED", "")
	}
	_ = tmp.Close()
	args := []string{"simctl", "push", udid}
	if strings.TrimSpace(params.BundleID) != "" {
		args = append(args, strings.TrimSpace(params.BundleID))
	}
	args = append(args, tmpPath)
	if _, runErr := d.run("xcrun", args, 30000, false); runErr != nil {
		return deviceErrorCode(fmt.Sprintf("Failed to send push notification on iOS simulator: %s", runErr.Message), "PUSH_FAILED", runErr.Stderr)
	}
	return nil
}

// ---------------------------------------------------------------------------
// App state parsing

func isAppleSystemBundleID(bundleID string) bool {
	return strings.HasPrefix(strings.ToLower(bundleID), "com.apple.")
}

type openStepParser struct {
	src   []rune
	index int
}

func (p *openStepParser) skipTrivia() {
	for p.index < len(p.src) {
		ch := p.src[p.index]
		if unicode.IsSpace(ch) {
			p.index++
			continue
		}
		if ch == '/' && p.index+1 < len(p.src) && p.src[p.index+1] == '/' {
			p.index += 2
			for p.index < len(p.src) && p.src[p.index] != '\n' {
				p.index++
			}
			continue
		}
		if ch == '/' && p.index+1 < len(p.src) && p.src[p.index+1] == '*' {
			p.index += 2
			for p.index+1 < len(p.src) && !(p.src[p.index] == '*' && p.src[p.index+1] == '/') {
				p.index++
			}
			if p.index+1 < len(p.src) {
				p.index += 2
			}
			continue
		}
		break
	}
}

func (p *openStepParser) parseQuotedString() string {
	quote := p.src[p.index]
	p.index++
	var out strings.Builder
	for p.index < len(p.src) {
		ch := p.src[p.index]
		if ch == '\\' && p.index+1 < len(p.src) {
			next := p.src[p.index+1]
			switch next {
			case 'n':
				out.WriteRune('\n')
			case 'r':
				out.WriteRune('\r')
			case 't':
				out.WriteRune('\t')
			default:
				out.WriteRune(next)
			}
			p.index += 2
			continue
		}
		if ch == quote {
			p.index++
			return out.String()
		}
		out.WriteRune(ch)
		p.index++
	}
	return out.String()
}

func (p *openStepParser) parseBareString() string {
	start := p.index
	for p.index < len(p.src) {
		ch := p.src[p.index]
		if unicode.IsSpace(ch) || strings.ContainsRune(";=,{}()<>", ch) {
			break
		}
		p.index++
	}
	return string(p.src[start:p.index])
}

func (p *openStepParser) parseValue() any {
	p.skipTrivia()
	if p.index >= len(p.src) {
		return nil
	}
	ch := p.src[p.index]
	if ch == '{' {
		p.index++
		obj := map[string]any{}
		for p.index < len(p.src) {
			p.skipTrivia()
			if p.index >= len(p.src) || p.src[p.index] == '}' {
				if p.index < len(p.src) {
					p.index++
				}
				break
			}
			keyRaw := p.parseValue()
			key := ""
			if s, ok := keyRaw.(string); ok {
				key = s
			} else if keyRaw != nil {
				key = fmt.Sprint(keyRaw)
			}
			p.skipTrivia()
			if p.index < len(p.src) && p.src[p.index] == '=' {
				p.index++
			} else {
				break
			}
			value := p.parseValue()
			if key != "" {
				obj[key] = value
			}
			p.skipTrivia()
			if p.index < len(p.src) && p.src[p.index] == ';' {
				p.index++
			}
		}
		return obj
	}
	if ch == '(' {
		p.index++
		arr := []any{}
		for p.index < len(p.src) {
			p.skipTrivia()
			if p.index >= len(p.src) || p.src[p.index] == ')' {
				if p.index < len(p.src) {
					p.index++
				}
				break
			}
			arr = append(arr, p.parseValue())
			p.skipTrivia()
			if p.index < len(p.src) && p.src[p.index] == ',' {
				p.index++
			}
		}
		return arr
	}
	if ch == '"' || ch == '\'' {
		return p.parseQuotedString()
	}
	if ch == '<' {
		start := p.index
		for p.index < len(p.src) && p.src[p.index] != '>' {
			p.index++
		}
		if p.index < len(p.src) {
			p.index++
		}
		return string(p.src[start:p.index])
	}
	return p.parseBareString()
}

func parseOpenStepPlist(source string) any {
	parser := &openStepParser{src: []rune(source)}
	return parser.parseValue()
}

func ParseIosListApps(output string) ([]string, []ParsedIosAppEntry) {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return []string{}, []ParsedIosAppEntry{}
	}
	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		parsed = parseOpenStepPlist(trimmed)
	}
	obj, ok := parsed.(map[string]any)
	if !ok {
		return []string{}, []ParsedIosAppEntry{}
	}
	allApps := []ParsedIosAppEntry{}
	userSet := map[string]bool{}
	for key, raw := range obj {
		rec, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		bundleID, _ := rec["CFBundleIdentifier"].(string)
		bundleID = strings.TrimSpace(bundleID)
		if bundleID == "" {
			bundleID = strings.TrimSpace(key)
		}
		if bundleID == "" {
			continue
		}
		appType, _ := rec["ApplicationType"].(string)
		appType = strings.TrimSpace(appType)
		displayName, _ := rec["CFBundleDisplayName"].(string)
		displayName = strings.TrimSpace(displayName)
		name, _ := rec["CFBundleName"].(string)
		name = strings.TrimSpace(name)
		entry := ParsedIosAppEntry{BundleID: bundleID}
		if v, ok := rec["CFBundleShortVersionString"].(string); ok {
			entry.Version = strings.TrimSpace(v)
		}
		if v, ok := rec["CFBundleVersion"].(string); ok {
			entry.Build = strings.TrimSpace(v)
		}
		if appType != "" {
			entry.ApplicationType = appType
		}
		if displayName != "" {
			entry.DisplayName = displayName
		}
		if name != "" {
			entry.Name = name
		}
		allApps = append(allApps, entry)
		isUser := !isAppleSystemBundleID(bundleID) && (appType == "" || strings.ToLower(appType) == "user")
		if isUser {
			userSet[bundleID] = true
		}
	}
	userApps := make([]string, 0, len(userSet))
	for bundle := range userSet {
		userApps = append(userApps, bundle)
	}
	sort.Strings(userApps)
	return userApps, allApps
}

var uikitAppRegex = regexp.MustCompile(`^UIKitApplication:([A-Za-z0-9._-]+)(?:\[|$)`)
var applicationLabelRegex = regexp.MustCompile(`^application\.([A-Za-z0-9._-]+)\.\d+\.\d+$`)

func ParseIosForegroundApp(launchctlOutput string, userApps []string, allApps []ParsedIosAppEntry, foregroundHint string) string {
	hint := strings.TrimSpace(foregroundHint)
	if hint != "" {
		if strings.ToLower(hint) == "springboard" {
			return "com.apple.springboard"
		}
		if len(allApps) > 0 {
			lowerHint := strings.ToLower(hint)
			for _, app := range allApps {
				if strings.ToLower(app.BundleID) == lowerHint ||
					strings.ToLower(app.DisplayName) == lowerHint ||
					strings.ToLower(app.Name) == lowerHint {
					return app.BundleID
				}
			}
		}
	}
	userSet := map[string]bool{}
	for _, bundle := range userApps {
		userSet[bundle] = true
	}
	type runningApp struct {
		pid      int
		bundleID string
	}
	running := []runningApp{}
	springBoardRunning := false
	for _, rawLine := range strings.Split(launchctlOutput, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < 3 {
			continue
		}
		pid, err := strconv.Atoi(parts[0])
		if err != nil || pid <= 0 {
			continue
		}
		label := strings.Join(parts[2:], " ")
		bundleID := ""
		if match := uikitAppRegex.FindStringSubmatch(label); match != nil {
			bundleID = match[1]
		} else if match := applicationLabelRegex.FindStringSubmatch(label); match != nil {
			bundleID = match[1]
		}
		if bundleID == "" {
			continue
		}
		if strings.ToLower(bundleID) == "com.apple.springboard" {
			springBoardRunning = true
			continue
		}
		running = append(running, runningApp{pid: pid, bundleID: bundleID})
	}
	if len(running) > 0 {
		preferred := []runningApp{}
		for _, entry := range running {
			if userSet[entry.bundleID] || !isAppleSystemBundleID(entry.bundleID) {
				preferred = append(preferred, entry)
			}
		}
		candidates := preferred
		if len(candidates) == 0 {
			candidates = running
		}
		sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].pid > candidates[j].pid })
		return candidates[0].bundleID
	}
	if springBoardRunning {
		return "com.apple.springboard"
	}
	return ""
}

func isAndroidSystemPackage(pkg string) bool {
	lower := strings.ToLower(pkg)
	return lower == "android" || strings.HasPrefix(lower, "com.android.") || strings.HasPrefix(lower, "com.google.android.")
}

func isAndroidLauncherPackage(pkg string) bool {
	lower := strings.ToLower(strings.TrimSpace(pkg))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "launcher")
}

// inferAndroidForegroundPackageFromElements derives the foreground Android
// package from resource-id prefixes ("pkg:id/name") in a live snapshot when
// cached or dumpsys foreground state is empty or stuck on a launcher.
func inferAndroidForegroundPackageFromElements(elements []AxElement) string {
	counts := map[string]int{}
	nonSystemTotal := 0
	launcherCount := 0
	for _, el := range elements {
		id := strings.TrimSpace(el.Identifier)
		colon := strings.Index(id, ":id/")
		if colon <= 0 {
			continue
		}
		pkg := strings.TrimSpace(id[:colon])
		if pkg == "" || !strings.Contains(pkg, ".") {
			continue
		}
		lower := strings.ToLower(pkg)
		if lower == "android" || strings.HasPrefix(lower, "com.android.") {
			continue
		}
		if isAndroidLauncherPackage(pkg) {
			launcherCount++
			nonSystemTotal++
			continue
		}
		if isAndroidSystemPackage(pkg) {
			continue
		}
		counts[pkg]++
		nonSystemTotal++
	}
	if nonSystemTotal == 0 {
		return ""
	}
	bestPkg := ""
	bestCount := 0
	for pkg, count := range counts {
		if count > bestCount || (count == bestCount && (bestPkg == "" || pkg < bestPkg)) {
			bestPkg = pkg
			bestCount = count
		}
	}
	if bestPkg == "" || bestCount*2 <= nonSystemTotal {
		return ""
	}
	if launcherCount > 0 && bestCount < 2 {
		return ""
	}
	return bestPkg
}

func ParseAndroidUserPackages(output string) []string {
	set := map[string]bool{}
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if !strings.HasPrefix(line, "package:") {
			continue
		}
		pkg := strings.TrimSpace(strings.TrimPrefix(line, "package:"))
		if pkg == "" || isAndroidSystemPackage(pkg) {
			continue
		}
		set[pkg] = true
	}
	out := make([]string, 0, len(set))
	for pkg := range set {
		out = append(out, pkg)
	}
	sort.Strings(out)
	return out
}

var androidForegroundExtractRegex = regexp.MustCompile(`\s([A-Za-z][A-Za-z0-9_]*(?:\.[A-Za-z0-9_]+)+)\/[^\s}]+`)
var androidForegroundOnSystemBarRegex = regexp.MustCompile(`\b(?:StatusBar|NotificationShade|NavigationBar)\b`)

func ParseAndroidForegroundPackage(output string) string {
	lines := strings.Split(output, "\n")
	priorities := []*regexp.Regexp{
		regexp.MustCompile(`\bmCurrentFocus=`),
		regexp.MustCompile(`\bmFocusedApp=`),
		regexp.MustCompile(`\btopResumedActivity=`),
		regexp.MustCompile(`\bmResumedActivity\b`),
		regexp.MustCompile(`\bResumedActivity:`),
	}
	for _, pattern := range priorities {
		for _, raw := range lines {
			line := strings.TrimSuffix(raw, "\r")
			if !pattern.MatchString(line) {
				continue
			}
			if androidForegroundOnSystemBarRegex.MatchString(line) {
				continue
			}
			if match := androidForegroundExtractRegex.FindStringSubmatch(line); match != nil {
				pkg := strings.TrimSpace(match[1])
				if pkg != "" {
					return pkg
				}
			}
		}
	}
	return ""
}

func (d *DeviceDriver) InspectAppState(params InspectAppStateParams) (DeviceAppState, *DeviceError) {
	if params.Platform == "ios" {
		udid := params.UDID
		if udid == "" {
			udid = params.DeviceID
		}
		var (
			listAppsOut  CommandOutput
			listAppsErr  error
			launchctlOut CommandOutput
			launchctlErr error
			wg           sync.WaitGroup
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			listAppsOut, listAppsErr = d.runner.Run("xcrun", []string{"simctl", "listapps", udid}, CommandOptions{TimeoutMs: 10000, AllowFailure: true})
		}()
		go func() {
			defer wg.Done()
			launchctlOut, launchctlErr = d.runner.Run("xcrun", []string{"simctl", "spawn", udid, "launchctl", "list"}, CommandOptions{TimeoutMs: 5000, AllowFailure: true})
		}()
		wg.Wait()
		hasListApps := listAppsErr == nil && listAppsOut.ExitCode == 0
		userApps := []string{}
		allApps := []ParsedIosAppEntry{}
		if hasListApps {
			userApps, allApps = ParseIosListApps(listAppsOut.StdoutText)
		}
		launchctlText := ""
		if launchctlErr == nil && launchctlOut.ExitCode == 0 {
			launchctlText = launchctlOut.StdoutText
		}
		foreground := ParseIosForegroundApp(launchctlText, userApps, allApps, params.ForegroundHint)
		state := DeviceAppState{}
		if foreground != "" {
			state.ForegroundApp = foreground
			state.HasForegroundApp = true
		}
		if hasListApps {
			state.InstalledUserApps = userApps
			state.HasInstalledApps = true
			state.AppCatalog = allApps
		}
		return state, nil
	}
	adbBin, err := d.findAndroidBinary("adb")
	if err != nil {
		return DeviceAppState{}, nil
	}
	serial := params.Serial
	if serial == "" {
		serial = params.DeviceID
	}
	packagesOut, packagesErr := d.runner.Run(adbBin, []string{"-s", serial, "shell", "pm", "list", "packages", "-3"}, CommandOptions{TimeoutMs: 10000, AllowFailure: true})
	windowOut, windowErr := d.runner.Run(adbBin, []string{"-s", serial, "shell", "dumpsys", "window"}, CommandOptions{TimeoutMs: 10000, AllowFailure: true})
	state := DeviceAppState{}
	if packagesErr == nil && packagesOut.ExitCode == 0 {
		state.InstalledUserApps = ParseAndroidUserPackages(packagesOut.StdoutText)
		state.HasInstalledApps = true
	}
	if windowErr == nil && windowOut.ExitCode == 0 {
		if foreground := ParseAndroidForegroundPackage(windowOut.StdoutText); foreground != "" {
			state.ForegroundApp = foreground
			state.HasForegroundApp = true
		}
	}
	return state, nil
}

func installCacheDeviceID(params InstallAppParams) string {
	if params.Platform == "ios" {
		if strings.TrimSpace(params.UDID) != "" {
			return strings.TrimSpace(params.UDID)
		}
	} else {
		if strings.TrimSpace(params.Serial) != "" {
			return strings.TrimSpace(params.Serial)
		}
	}
	return strings.TrimSpace(params.DeviceID)
}

func (d *DeviceDriver) InstallApp(params InstallAppParams) (InstallAppResult, *ApiError) {
	adbBin := ""
	if params.Platform == "android" {
		resolvedAdb, err := d.findAndroidBinary("adb")
		if err != nil {
			return InstallAppResult{}, NewApiError(500, err.Code, err.Message, nil)
		}
		adbBin = resolvedAdb
	}
	devID := installCacheDeviceID(params)
	wantGrant := params.GrantPermissions == nil || *params.GrantPermissions
	if params.URL != "" {
		return InstallAppFromUrl(InstallAppFromUrlOptions{
			Platform:         params.Platform,
			UDID:             params.UDID,
			Serial:           params.Serial,
			URL:              params.URL,
			Launch:           params.Launch,
			GrantPermissions: params.GrantPermissions,
			CacheDir:         d.config.BuildCacheDir,
			Runner:           d.runner,
			AdbBin:           adbBin,
			OnProgress:       params.OnProgress,
			CheckInstalled: func(artifactPath string) (string, bool, bool) {
				entry, hit := d.lookupInstallCache(devID, artifactPath)
				return entry.bundleID, entry.permissionsGranted, hit
			},
			RecordInstalled: func(artifactPath, bundleID string, permissionsGranted bool) {
				d.recordInstallCache(devID, artifactPath, bundleID, permissionsGranted)
			},
		})
	}
	if params.FilePath != "" {
		skipCache := params.HotReloadDylib != "" || params.KeepAppDir
		if !skipCache {
			if entry, hit := d.lookupInstallCache(devID, params.FilePath); hit {
				emitInstallProgress(params.OnProgress, "installing", 0, 0)
				if wantGrant && !entry.permissionsGranted && entry.bundleID != "" {
					GrantAppPermissions(params.Platform, params.UDID, params.Serial, entry.bundleID, d.runner, adbBin)
					d.recordInstallCache(devID, params.FilePath, entry.bundleID, true)
				}
				if params.Launch && entry.bundleID != "" {
					if apiErr := launchInstalledApp(params.Platform, params.UDID, params.Serial, entry.bundleID, d.runner, adbBin); apiErr != nil {
						return InstallAppResult{}, apiErr
					}
				}
				return InstallAppResult{OK: true, BundleID: entry.bundleID, Cached: true}, nil
			}
		}
		result, apiErr := InstallAppFromFile(InstallAppFromFileOptions{
			Platform:         params.Platform,
			UDID:             params.UDID,
			Serial:           params.Serial,
			FilePath:         params.FilePath,
			Filename:         params.Filename,
			Launch:           params.Launch,
			GrantPermissions: params.GrantPermissions,
			HotReloadDylib:   params.HotReloadDylib,
			HotReloadPort:    params.HotReloadPort,
			KeepAppDir:       params.KeepAppDir,
			OnAppDirKept:     params.OnAppDirKept,
			Runner:           d.runner,
			AdbBin:           adbBin,
			OnProgress:       params.OnProgress,
		})
		if apiErr != nil {
			return InstallAppResult{}, apiErr
		}
		d.recordInstallCache(devID, params.FilePath, result.BundleID, wantGrant)
		return result, nil
	}
	return InstallAppResult{}, NewApiError(400, "INVALID_REQUEST", "Provide either a JSON url or a binary app upload.", nil)
}

// ---------------------------------------------------------------------------
// Native input helpers

var androidKeycodes = map[string]string{
	"home": "KEYCODE_HOME", "back": "KEYCODE_BACK", "enter": "KEYCODE_ENTER", "return": "KEYCODE_ENTER",
	"tab": "KEYCODE_TAB", "escape": "KEYCODE_ESCAPE", "esc": "KEYCODE_ESCAPE", "delete": "KEYCODE_DEL",
	"del": "KEYCODE_DEL", "backspace": "KEYCODE_DEL", "space": "KEYCODE_SPACE", "power": "KEYCODE_POWER",
	"volumeup": "KEYCODE_VOLUME_UP", "volumedown": "KEYCODE_VOLUME_DOWN", "mute": "KEYCODE_MUTE",
	"menu": "KEYCODE_MENU", "appswitch": "KEYCODE_APP_SWITCH", "recent": "KEYCODE_APP_SWITCH",
	"up": "KEYCODE_DPAD_UP", "down": "KEYCODE_DPAD_DOWN", "left": "KEYCODE_DPAD_LEFT",
	"right": "KEYCODE_DPAD_RIGHT", "center": "KEYCODE_DPAD_CENTER", "select": "KEYCODE_DPAD_CENTER",
	"ok": "KEYCODE_DPAD_CENTER",
}

func androidKeycode(key string) string {
	trimmed := strings.TrimSpace(key)
	if regexp.MustCompile(`^\d+$`).MatchString(trimmed) {
		return trimmed
	}
	if strings.HasPrefix(strings.ToUpper(trimmed), "KEYCODE_") {
		return strings.ToUpper(trimmed)
	}
	normalized := strings.ToLower(strings.Map(func(r rune) rune {
		if r == ' ' || r == '_' || r == '-' {
			return -1
		}
		return r
	}, trimmed))
	if mapped, ok := androidKeycodes[normalized]; ok {
		return mapped
	}
	upper := strings.ToUpper(trimmed)
	upper = regexp.MustCompile(`[^A-Z0-9]+`).ReplaceAllString(upper, "_")
	return "KEYCODE_" + upper
}

func escapeAdbInputText(text string) string {
	spaced := strings.ReplaceAll(text, " ", "%s")
	spaced = strings.ReplaceAll(spaced, "\r\n", "%s")
	spaced = strings.ReplaceAll(spaced, "\n", "%s")
	return "'" + strings.ReplaceAll(spaced, "'", `'\''`) + "'"
}

func formatGoNumber(v float64) string {
	if v == math.Trunc(v) {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// StartDriverWarmup eagerly warms the per-device native automation driver
// (ios-driver on iOS, MoteDriver.dex on Android) in a background goroutine so
// the next command (e.g. open / snapshot) does not pay startup latency.
func (d *DeviceDriver) StartDriverWarmup(platform, udid, serial string) {
	if d == nil {
		return
	}
	switch platform {
	case "ios":
		target := strings.TrimSpace(udid)
		if target == "" {
			return
		}
		iosDriver := d.getIosPersistentDriver()
		if iosDriver == nil {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), iosDriver.readyTimeoutOrDefault())
			defer cancel()
			_ = iosDriver.Warm(ctx, target)
		}()
	case "android":
		target := strings.TrimSpace(serial)
		if target == "" {
			return
		}
		androidDriver := d.getAndroidAutomationDriver()
		if androidDriver == nil {
			return
		}
		warmer, ok := androidDriver.(interface{ Warm(string) error })
		if !ok {
			return
		}
		go func() {
			_ = warmer.Warm(target)
		}()
	}
}

func (d *DeviceDriver) StartWarmupSession(params WarmupSessionParams) {
	d.StartDriverWarmup(params.Platform, params.UDID, params.Serial)
}

func (d *DeviceDriver) WarmupSession(params WarmupSessionParams) *DeviceError {
	return nil
}

func (d *DeviceDriver) sendViaAdb(params SendInputParams) *DeviceError {
	adbBin, err := d.findAndroidBinary("adb")
	if err != nil {
		return deviceErrorCode("adb input failed: "+err.Message, "INPUT_FAILED", "")
	}
	serial := params.Serial
	if serial == "" {
		serial = params.DeviceID
	}
	input := params.Input
	var shellArgs []string
	switch input.Type {
	case "tap":
		shellArgs = []string{"shell", "input", "tap", formatGoNumber(input.X), formatGoNumber(input.Y)}
	case "swipe":
		duration := 300
		if input.DurationMs != nil {
			duration = *input.DurationMs
		}
		if duration < 0 {
			duration = 0
		}
		shellArgs = []string{"shell", "input", "swipe", formatGoNumber(input.X1), formatGoNumber(input.Y1), formatGoNumber(input.X2), formatGoNumber(input.Y2), strconv.Itoa(duration)}
	case "text":
		shellArgs = []string{"shell", "input", "text", escapeAdbInputText(input.Text)}
	case "key":
		shellArgs = []string{"shell", "input", "keyevent", androidKeycode(input.Key)}
	case "button":
		switch input.Button {
		case "home":
			shellArgs = []string{"shell", "input", "keyevent", "KEYCODE_HOME"}
		case "back":
			shellArgs = []string{"shell", "input", "keyevent", "KEYCODE_BACK"}
		case "app_switcher":
			shellArgs = []string{"shell", "input", "keyevent", "187"}
		case "lock":
			shellArgs = []string{"shell", "input", "keyevent", "KEYCODE_POWER"}
		case "unlock":
			// Android API 36 requires waking, dismissing keyguard, and sending MENU
			// so the unlocked app/home screen is immediately visible to uiautomator.
			unlockSeq := [][]string{
				{"shell", "input", "keyevent", "KEYCODE_WAKEUP"},
				{"shell", "wm", "dismiss-keyguard"},
				{"shell", "input", "keyevent", "KEYCODE_MENU"},
			}
			for _, cmdArgs := range unlockSeq {
				args := append([]string{"-s", serial}, cmdArgs...)
				if _, runErr := d.run(adbBin, args, 30000, false); runErr != nil {
					return deviceErrorCode("adb input failed: "+runErr.Message, "INPUT_FAILED", runErr.Stderr)
				}
			}
			return nil
		default:
			shellArgs = []string{"shell", "settings", "put", "system", "user_rotation", "1"}
		}
	}
	args := append([]string{"-s", serial}, shellArgs...)
	if _, runErr := d.run(adbBin, args, 30000, false); runErr != nil {
		return deviceErrorCode("adb input failed: "+runErr.Message, "INPUT_FAILED", runErr.Stderr)
	}
	return nil
}

func (d *DeviceDriver) SendInput(params SendInputParams) *DeviceError {
	if params.Input.Type == "button" && params.Input.Button == "rotate" {
		return d.rotateDevice(params)
	}
	if params.Platform == "android" {
		if driver := d.getAndroidAutomationDriver(); driver != nil {
			if driverErr := sendViaAndroidAutomation(driver, params); driverErr == nil {
				return nil
			}
		}
	}
	if params.Platform == "ios" {
		if sendViaIosPersistentDriver(d.getIosPersistentDriver(), params) {
			return nil
		}
		return deviceErrorCode("iOS native input driver unavailable", "INPUT_FAILED", "")
	}
	return d.sendViaAdb(params)
}

func nextAndroidUserRotation(current string) string {
	switch strings.TrimSpace(current) {
	case "1", "3":
		return "0"
	default:
		return "1"
	}
}

func (d *DeviceDriver) rotateDevice(params SendInputParams) *DeviceError {
	d.rotateMu.Lock()
	defer d.rotateMu.Unlock()
	switch params.Platform {
	case "android":
		return d.rotateAndroid(params)
	case "ios":
		return d.rotateIos(params)
	default:
		return deviceErrorCode("rotate is not supported on "+params.Platform+".", "INPUT_FAILED", "")
	}
}

func (d *DeviceDriver) rotateAndroid(params SendInputParams) *DeviceError {
	adbBin, err := d.findAndroidBinary("adb")
	if err != nil {
		return deviceErrorCode("adb rotate failed: "+err.Message, "INPUT_FAILED", "")
	}
	serial := params.Serial
	if serial == "" {
		serial = params.DeviceID
	}
	if serial == "" {
		return deviceErrorCode("Android device serial is unavailable.", "INPUT_FAILED", "")
	}
	out, err := d.run(adbBin, []string{"-s", serial, "shell", "settings", "get", "system", "user_rotation"}, 5000, true)
	if err != nil {
		return deviceErrorCode("adb rotate query failed: "+err.Message, "INPUT_FAILED", err.Stderr)
	}
	if out.ExitCode != 0 {
		return deviceErrorCode("adb rotate query failed: "+strings.TrimSpace(out.StderrText), "INPUT_FAILED", out.StderrText)
	}
	next := nextAndroidUserRotation(out.StdoutText)
	if _, err := d.run(adbBin, []string{"-s", serial, "shell", "settings", "put", "system", "accelerometer_rotation", "0"}, 5000, false); err != nil {
		return deviceErrorCode("adb disable auto-rotate failed: "+err.Message, "INPUT_FAILED", err.Stderr)
	}
	if _, err := d.run(adbBin, []string{"-s", serial, "shell", "settings", "put", "system", "user_rotation", next}, 5000, false); err != nil {
		return deviceErrorCode("adb set user_rotation failed: "+err.Message, "INPUT_FAILED", err.Stderr)
	}
	return nil
}

// iosRotateTarget picks the orientation a rotate press moves to: any portrait
// orientation (or an unknown one) goes to landscape, and landscape goes back
// to portrait.
func iosRotateTarget(current string) string {
	switch strings.TrimSpace(current) {
	case "", "portrait", "portraitUpsideDown":
		return "landscapeLeft"
	default:
		return "portrait"
	}
}

// rotateIos turns an iOS simulator through the guest's CoreDevice orientation
// service (see native/ios-device-control.m). It needs neither Simulator.app,
// which Xcode 27 no longer ships, nor Accessibility permission.
func (d *DeviceDriver) rotateIos(params SendInputParams) *DeviceError {
	key := params.SessionID
	if key == "" {
		key = params.UDID
	}
	if key == "" {
		key = params.DeviceID
	}
	if key == "" {
		return deviceErrorCode("iOS session or device id is unavailable for rotate.", "INPUT_FAILED", "")
	}
	udid := params.UDID
	if udid == "" {
		udid = params.DeviceID
	}
	if udid == "" {
		return deviceErrorCode("iOS simulator UDID is unavailable for rotate.", "INPUT_FAILED", "")
	}
	if d.sessionOrientation == nil {
		d.sessionOrientation = map[string]string{}
	}
	next := iosRotateTarget(d.sessionOrientation[key])
	_, err := d.rotateIosTarget(key, udid, next, false)
	return err
}

func (d *DeviceDriver) rotateIosTarget(key, udid, value string, isDirection bool) (string, *DeviceError) {
	cmd := "rotate"
	if isDirection {
		cmd = "rotate-direction"
	}
	payload, err := d.runDeviceControl(udid, cmd, value)
	if err != nil && iosOrientationServiceMissing(err.Message) {
		// Xcode 26.x runtimes have no CoreDevice orientation service; rotate the
		// way Simulator.app does (GSEvent to PurpleWorkspacePort) instead.
		target := value
		if isDirection {
			// Callers already hold rotateMu, so read the cache directly.
			target = iosRotateDirectionTarget(d.sessionOrientation[key], value)
		}
		payload, err = d.runDeviceControl(udid, "gs-rotate", target)
	}
	if err != nil {
		return "", deviceErrorCode("iOS simulator rotation failed: "+strings.TrimPrefix(err.Message, "iOS device control failed: ")+". Make sure the simulator is booted.", "INPUT_FAILED", err.Stderr)
	}
	actual, _ := payload["orientation"].(string)
	if actual == "" && !isDirection {
		actual = value
	}
	if actual != "" {
		if d.sessionOrientation == nil {
			d.sessionOrientation = map[string]string{}
		}
		d.sessionOrientation[key] = actual
	}
	return actual, nil
}

// RotateIosExplicit sets an iOS simulator to a specific orientation
// ("portrait", "portraitUpsideDown", "landscapeLeft", "landscapeRight") or
// rotates relative to the current orientation ("left", "right").
func (d *DeviceDriver) RotateIosExplicit(sessionID, udid, target string) (string, *DeviceError) {
	d.rotateMu.Lock()
	defer d.rotateMu.Unlock()
	key := sessionID
	if key == "" {
		key = udid
	}
	if key == "" || udid == "" {
		return "", deviceErrorCode("iOS simulator UDID is unavailable for rotate.", "INPUT_FAILED", "")
	}
	trimmed := strings.TrimSpace(target)
	switch strings.ToLower(trimmed) {
	case "left", "right":
		return d.rotateIosTarget(key, udid, strings.ToLower(trimmed), true)
	case "portrait":
		return d.rotateIosTarget(key, udid, "portrait", false)
	case "portraitupsidedown", "portrait-upside-down", "upsidedown", "upside-down":
		return d.rotateIosTarget(key, udid, "portraitUpsideDown", false)
	case "landscapeleft", "landscape-left", "landscape":
		return d.rotateIosTarget(key, udid, "landscapeLeft", false)
	case "landscaperight", "landscape-right":
		return d.rotateIosTarget(key, udid, "landscapeRight", false)
	case "":
		if d.sessionOrientation == nil {
			d.sessionOrientation = map[string]string{}
		}
		next := iosRotateTarget(d.sessionOrientation[key])
		return d.rotateIosTarget(key, udid, next, false)
	default:
		return "", deviceErrorCode("orientation must be portrait, portraitUpsideDown, landscapeLeft, landscapeRight, left, or right.", "INVALID_REQUEST", "")
	}
}

func (d *DeviceDriver) resolveDeviceControlHelper() string {
	if d.options.ResolveIosDeviceControlHelper != nil {
		return d.options.ResolveIosDeviceControlHelper()
	}
	return EnsureIosDeviceControlHelper()
}

// runDeviceControl invokes ios-device-control for a single CoreDevice command
// and decodes its final JSON line.
func (d *DeviceDriver) runDeviceControl(udid string, args ...string) (map[string]any, *DeviceError) {
	if udid == "" {
		return nil, deviceErrorCode("iOS simulator UDID is unavailable.", "INPUT_FAILED", "")
	}
	helper := d.resolveDeviceControlHelper()
	if helper == "" {
		return nil, deviceErrorCode("iOS device control needs the native device-control helper, which could not be built. Install the Xcode command line tools (xcode-select --install).", "INPUT_FAILED", "")
	}
	cmdArgs := append([]string{udid}, args...)
	out, runErr := d.run(helper, cmdArgs, 15000, true)
	if runErr != nil {
		return nil, deviceErrorCode("iOS device control failed: "+runErr.Message, "INPUT_FAILED", runErr.Stderr)
	}
	line := strings.TrimSpace(out.StdoutText)
	if idx := strings.LastIndex(line, "\n"); idx >= 0 {
		line = strings.TrimSpace(line[idx+1:])
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(line), &payload); err != nil {
		detail := strings.TrimSpace(out.StderrText)
		if detail == "" {
			detail = strings.TrimSpace(out.StdoutText)
		}
		if detail == "" {
			detail = fmt.Sprintf("device-control helper exited with code %d", out.ExitCode)
		}
		return nil, deviceErrorCode("iOS device control failed: "+detail, "INPUT_FAILED", out.StderrText)
	}
	if ok, _ := payload["ok"].(bool); !ok {
		detail, _ := payload["error"].(string)
		if detail == "" {
			detail = strings.TrimSpace(out.StderrText)
		}
		if detail == "" {
			detail = fmt.Sprintf("device-control helper exited with code %d", out.ExitCode)
		}
		return nil, deviceErrorCode("iOS device control failed: "+detail, "INPUT_FAILED", out.StderrText)
	}
	return payload, nil
}

// IosOrientation returns the cached orientation for an iOS simulator session.
// If unknown, it queries dtmotiond once and caches the result.
func (d *DeviceDriver) IosOrientation(sessionID, udid string) string {
	key := sessionID
	if key == "" {
		key = udid
	}
	if key == "" {
		return "portrait"
	}
	d.rotateMu.Lock()
	if cur := strings.TrimSpace(d.sessionOrientation[key]); cur != "" {
		d.rotateMu.Unlock()
		return cur
	}
	d.rotateMu.Unlock()
	if udid == "" {
		return "portrait"
	}
	return d.RefreshIosOrientation(sessionID, udid)
}

// RefreshIosOrientation queries the live orientation from dtmotiond and updates
// the session cache.
func (d *DeviceDriver) RefreshIosOrientation(sessionID, udid string) string {
	key := sessionID
	if key == "" {
		key = udid
	}
	if key == "" || udid == "" {
		return "portrait"
	}
	payload, err := d.runDeviceControl(udid, "get-orientation")
	if err != nil {
		return "portrait"
	}
	orient, _ := payload["orientation"].(string)
	nonFlat, _ := payload["nonFlatOrientation"].(string)
	orient = normalizeIosOrientation(orient, nonFlat)
	d.rotateMu.Lock()
	if d.sessionOrientation == nil {
		d.sessionOrientation = map[string]string{}
	}
	d.sessionOrientation[key] = orient
	d.rotateMu.Unlock()
	return orient
}

func normalizeIosOrientation(orientation, nonFlat string) string {
	switch strings.TrimSpace(orientation) {
	case "portrait", "portraitUpsideDown", "landscapeLeft", "landscapeRight":
		return strings.TrimSpace(orientation)
	}
	switch strings.TrimSpace(nonFlat) {
	case "portrait", "portraitUpsideDown", "landscapeLeft", "landscapeRight":
		return strings.TrimSpace(nonFlat)
	}
	return "portrait"
}

// IsLandscapeOrientation reports whether the orientation name is horizontal.
func IsLandscapeOrientation(orientation string) bool {
	return orientation == "landscapeLeft" || orientation == "landscapeRight"
}

func sendViaIosPersistentDriver(driver *IosPersistentDriver, params SendInputParams) bool {
	if driver == nil {
		return false
	}
	udid := params.UDID
	if udid == "" {
		udid = params.DeviceID
	}
	if udid == "" {
		return false
	}
	input := params.Input
	switch input.Type {
	case "tap":
		return driver.Tap(context.Background(), udid, input.X, input.Y) == nil
	case "swipe":
		duration := 300
		if input.DurationMs != nil {
			duration = *input.DurationMs
		}
		return driver.Swipe(context.Background(), udid, input.X1, input.Y1, input.X2, input.Y2, duration) == nil
	default:
		return false
	}
}

func sendViaAndroidAutomation(driver AndroidAutomationDriver, params SendInputParams) *DeviceError {
	serial := params.Serial
	if serial == "" {
		serial = params.DeviceID
	}
	if serial == "" {
		return deviceErrorCode("Android device serial is unavailable.", "INPUT_FAILED", "")
	}
	input := params.Input
	switch input.Type {
	case "tap":
		if err := driver.Tap(serial, input.X, input.Y); err != nil {
			return deviceErrorCode(err.Error(), "INPUT_FAILED", "")
		}
		return nil
	case "swipe":
		duration := 300
		if input.DurationMs != nil {
			duration = *input.DurationMs
		}
		if err := driver.Swipe(serial, input.X1, input.Y1, input.X2, input.Y2, duration); err != nil {
			return deviceErrorCode(err.Error(), "INPUT_FAILED", "")
		}
		return nil
	case "text":
		if err := driver.Text(serial, input.Text); err != nil {
			return deviceErrorCode(err.Error(), "INPUT_FAILED", "")
		}
		return nil
	default:
		return deviceErrorCode("Android automation driver does not support input type "+input.Type+".", "INPUT_FAILED", "")
	}
}

var _ = bytes.NewReader
var _ = bufio.NewReader

// iosOrientationServiceMissing reports whether the helper failed because the
// guest has no CoreDevice orientation service (Xcode 26.x and older runtimes).
func iosOrientationServiceMissing(message string) bool {
	lower := strings.ToLower(message)
	return strings.Contains(lower, "orientation is not available") || strings.Contains(lower, "failed to find service")
}

// iosRotateDirectionTarget turns a relative "left"/"right" into an absolute
// orientation. Left rotates the device counter-clockwise.
func iosRotateDirectionTarget(current, direction string) string {
	order := []string{"portrait", "landscapeLeft", "portraitUpsideDown", "landscapeRight"}
	idx := 0
	for i, name := range order {
		if name == strings.TrimSpace(current) {
			idx = i
		}
	}
	if direction == "right" {
		idx = (idx + len(order) - 1) % len(order)
	} else {
		idx = (idx + 1) % len(order)
	}
	return order[idx]
}
