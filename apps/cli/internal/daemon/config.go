package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/butttons/mote/apps/cli/internal/daemon/simslim"
)

const (
	MaxSessionsLimit = 16
	MaxWarmPoolSize  = 2
)

// Config is the daemon runtime configuration, loaded from env/config.json.
type Config struct {
	Port                         int
	Host                         string
	CorsOrigin                   string
	AuthToken                    string
	MaxSessions                  int
	RecordingRetentionDays       int
	VideoRetentionDays           int
	RecordByDefault              bool
	ForwardEnabled               bool
	DefaultIdleTimeoutSec        int
	IdleReaperIntervalMs         int
	RecordingCleanupIntervalMs   int
	StreamIntervalMs             int
	ArtifactsDir                 string
	RecordingsDir                string
	BuildCacheDir                string
	MinFreeDiskBytes             int64
	BuildCacheMaxBytes           int64
	ConfigDir                    string
	StateDir                     string
	CloudURL                     string
	CloudToken                   string
	WebDistDir                   string
	// LocalTrust lets loopback requests addressed to localhost skip the bearer token (MOTE_LOCAL_TRUST=0 disables).
	LocalTrust bool
	// TrustedOrigins are browser origins (default https://mote.now) whose local requests also skip the token.
	TrustedOrigins          []string
	AndroidSdkPaths         []string
	AndroidPortStart        int
	RecordingResolution     RecordingResolution
	RecordingFps            RecordingFps
	WarmPoolSize            int
	WarmPoolDevices         []string
	PinnedDevices           []string
	DeviceLabels            map[string]string
	IosSlimMode             string
	IosSlimExcept           []string
	IosSlimKeep             []string
	RecordingStorage        RecordingStorageConfig
}

func parseNumber(raw string, fallback float64, allowZero bool, integer bool) float64 {
	if strings.TrimSpace(raw) == "" {
		return fallback
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return fallback
	}
	if allowZero {
		if value < 0 {
			return fallback
		}
	} else if value <= 0 {
		return fallback
	}
	if integer {
		return math.Floor(value)
	}
	return value
}

func parseBool(raw string) bool {
	if raw == "" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes":
		return true
	}
	return false
}

func ParseRecordingResolution(raw string) RecordingResolution {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "540p":
		return Resolution540p
	case "720p":
		return Resolution720p
	case "1080p":
		return Resolution1080p
	case "original":
		return ResolutionOriginal
	}
	return DefaultRecordingResolution
}

func IsRecordingResolution(value any) (RecordingResolution, bool) {
	switch v := value.(type) {
	case RecordingResolution:
		switch v {
		case Resolution540p, Resolution720p, Resolution1080p, ResolutionOriginal:
			return v, true
		}
	case string:
		switch RecordingResolution(v) {
		case Resolution540p, Resolution720p, Resolution1080p, ResolutionOriginal:
			return RecordingResolution(v), true
		}
	}
	return "", false
}

func ParseRecordingFps(raw string) RecordingFps {
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err == nil {
		switch RecordingFps(value) {
		case Fps24:
			return Fps24
		case Fps30:
			return Fps30
		case Fps60:
			return Fps60
		}
	}
	return DefaultRecordingFps
}

func IsRecordingFps(value any) (RecordingFps, bool) {
	switch v := value.(type) {
	case RecordingFps:
		if v == 24 || v == 30 || v == 60 {
			return v, true
		}
	case float64:
		if v == 24 || v == 30 || v == 60 {
			return RecordingFps(int(v)), true
		}
	case int:
		if v == 24 || v == 30 || v == 60 {
			return RecordingFps(v), true
		}
	}
	return 0, false
}

func parseIntList(raw string) []string {
	if raw == "" {
		return []string{}
	}
	seen := map[string]bool{}
	out := []string{}
	for _, part := range strings.Split(raw, ",") {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	return out
}

func getenvOr(getenv func(string) string, key string) string {
	if getenv == nil {
		return os.Getenv(key)
	}
	return getenv(key)
}

func defaultRecordingStorageConfig() RecordingStorageConfig {
	return RecordingStorageConfig{Region: "auto", Prefix: "recordings/", LocalGracePeriodSec: 600, UploadVariants: DefaultRecordingUploadVariants()}
}

// DefaultRecordingUploadVariants uploads every downscaled quality so the
// player's quality picker works for offloaded recordings.
func DefaultRecordingUploadVariants() []RecordingResolution {
	return []RecordingResolution{Resolution1080p, Resolution720p, Resolution540p}
}

// ParseRecordingUploadVariants validates a list of variant names (540p, 720p,
// 1080p), dropping duplicates and returning them largest first.
func ParseRecordingUploadVariants(value any) ([]RecordingResolution, bool) {
	var items []string
	switch v := value.(type) {
	case []RecordingResolution:
		for _, item := range v {
			items = append(items, string(item))
		}
	case []string:
		items = v
	case []any:
		list, ok := stringSliceValue(v)
		if !ok {
			return nil, false
		}
		items = list
	case string:
		for _, part := range strings.Split(v, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				items = append(items, trimmed)
			}
		}
	default:
		return nil, false
	}
	seen := map[RecordingResolution]bool{}
	for _, item := range items {
		res := RecordingResolution(strings.ToLower(strings.TrimSpace(item)))
		switch res {
		case Resolution540p, Resolution720p, Resolution1080p:
			seen[res] = true
		default:
			return nil, false
		}
	}
	out := []RecordingResolution{}
	for _, res := range DefaultRecordingUploadVariants() {
		if seen[res] {
			out = append(out, res)
		}
	}
	return out, true
}

// Public returns a copy safe to expose over the API: the secret key is removed
// and hasSecretAccessKey reports whether one is configured.
func (c RecordingStorageConfig) Public() RecordingStorageConfig {
	pub := c
	pub.HasSecretAccessKey = strings.TrimSpace(c.SecretAccessKey) != ""
	pub.SecretAccessKey = ""
	return pub
}

// IsConfigured reports whether S3/R2 object storage is enabled.
func (c RecordingStorageConfig) IsConfigured() bool {
	t := strings.ToLower(strings.TrimSpace(c.Type))
	if t == "s3" {
		return strings.TrimSpace(c.Endpoint) != "" && strings.TrimSpace(c.Bucket) != ""
	}
	if t != "" {
		return false
	}
	return strings.TrimSpace(c.Endpoint) != "" && strings.TrimSpace(c.Bucket) != "" &&
		strings.TrimSpace(c.AccessKeyID) != "" && strings.TrimSpace(c.SecretAccessKey) != ""
}

func hasRecordingStorageSettings(c RecordingStorageConfig) bool {
	return strings.TrimSpace(c.Type) != "" || strings.TrimSpace(c.Endpoint) != "" ||
		strings.TrimSpace(c.Bucket) != "" || strings.TrimSpace(c.AccessKeyID) != "" ||
		strings.TrimSpace(c.SecretAccessKey) != "" || strings.TrimSpace(c.PublicURL) != ""
}

func loadRecordingStorageConfig(getenv func(string) string, configDir string) RecordingStorageConfig {
	storage := defaultRecordingStorageConfig()
	if persisted, ok := readPersistedRecordingStorage(configDir); ok {
		storage = persisted
		if strings.TrimSpace(storage.Region) == "" {
			storage.Region = "auto"
		}
		if strings.TrimSpace(storage.Prefix) == "" {
			storage.Prefix = "recordings/"
		}
	}
	envS3Set := false
	if raw := strings.TrimSpace(getenvOr(getenv, "MOTE_S3_ENDPOINT")); raw != "" {
		storage.Endpoint = raw
		envS3Set = true
	}
	if raw := strings.TrimSpace(getenvOr(getenv, "MOTE_S3_REGION")); raw != "" {
		storage.Region = raw
	}
	if raw := strings.TrimSpace(getenvOr(getenv, "MOTE_S3_BUCKET")); raw != "" {
		storage.Bucket = raw
		envS3Set = true
	}
	if raw := strings.TrimSpace(getenvOr(getenv, "MOTE_S3_PREFIX")); raw != "" {
		storage.Prefix = raw
	}
	if raw := strings.TrimSpace(getenvOr(getenv, "MOTE_S3_UPLOAD_VARIANTS")); raw != "" {
		if strings.EqualFold(raw, "none") {
			storage.UploadVariants = []RecordingResolution{}
		} else if variants, ok := ParseRecordingUploadVariants(raw); ok {
			storage.UploadVariants = variants
		}
	}
	if raw := strings.TrimSpace(getenvOr(getenv, "MOTE_S3_ACCESS_KEY_ID")); raw != "" {
		storage.AccessKeyID = raw
		envS3Set = true
	}
	if raw := strings.TrimSpace(getenvOr(getenv, "MOTE_S3_SECRET_ACCESS_KEY")); raw != "" {
		storage.SecretAccessKey = raw
		envS3Set = true
	}
	if raw := strings.TrimSpace(getenvOr(getenv, "MOTE_S3_PUBLIC_URL")); raw != "" {
		storage.PublicURL = raw
	}
	if raw := strings.TrimSpace(getenvOr(getenv, "MOTE_S3_DELETE_LOCAL")); raw != "" {
		storage.DeleteLocalAfterUpload = parseBool(raw)
	}
	if raw := strings.TrimSpace(getenvOr(getenv, "MOTE_S3_LOCAL_GRACE_SEC")); raw != "" {
		storage.LocalGracePeriodSec = int(parseNumber(raw, float64(storage.LocalGracePeriodSec), true, true))
	}
	if envS3Set {
		storage.Type = "s3"
	}
	if strings.TrimSpace(storage.Region) == "" {
		storage.Region = "auto"
	}
	if strings.TrimSpace(storage.Prefix) == "" {
		storage.Prefix = "recordings/"
	}
	storage.HasSecretAccessKey = false
	return storage
}

// LoadConfig loads configuration from environment variables with TS daemon defaults.
func LoadConfig(getenv func(string) string) *Config {
	if getenv == nil {
		getenv = os.Getenv
	}
	home := strings.TrimSpace(getenvOr(getenv, "HOME"))
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = h
		} else {
			home = "."
		}
	}
	sdk := []string{}
	seenSdk := map[string]bool{}
	for _, entry := range []string{
		getenvOr(getenv, "ANDROID_HOME"),
		getenvOr(getenv, "ANDROID_SDK_ROOT"),
		filepath.Join(home, "Library", "Android", "sdk"),
		filepath.Join(home, "Android", "Sdk"),
	} {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" || seenSdk[trimmed] {
			continue
		}
		seenSdk[trimmed] = true
		sdk = append(sdk, trimmed)
	}
	defaultIdleMinutes := parseNumber(getenvOr(getenv, "MOTE_DEFAULT_IDLE_TIMEOUT_MINUTES"), 30, false, false)
	defaultIdleSec := int(parseNumber(getenvOr(getenv, "MOTE_DEFAULT_IDLE_TIMEOUT_SEC"), math.Max(1, math.Round(defaultIdleMinutes*60)), false, true))

	host := strings.TrimSpace(getenvOr(getenv, "MOTE_HOST"))
	if host == "" {
		host = "0.0.0.0"
	}
	cors := strings.TrimSpace(getenvOr(getenv, "MOTE_CORS_ORIGIN"))
	if cors == "" {
		cors = "*"
	}
	webDist := strings.TrimSpace(getenvOr(getenv, "MOTE_WEB_DIST_DIR"))
	artifacts := strings.TrimSpace(getenvOr(getenv, "MOTE_ARTIFACTS_DIR"))
	if artifacts == "" {
		artifacts = filepath.Join(os.TempDir(), "mote-artifacts")
	}
	recordings := strings.TrimSpace(getenvOr(getenv, "MOTE_RECORDINGS_DIR"))
	if recordings == "" {
		recordings = filepath.Join(home, ".local", "share", "mote", "recordings")
	}
	buildCache := strings.TrimSpace(getenvOr(getenv, "MOTE_BUILD_CACHE_DIR"))
	if buildCache == "" {
		buildCache = filepath.Join(home, ".cache", "mote", "builds")
	}
	configDir := strings.TrimSpace(getenvOr(getenv, "MOTE_CONFIG_DIR"))
	if configDir == "" {
		configDir = filepath.Join(home, ".config", "mote")
	}
	stateDir := strings.TrimSpace(getenvOr(getenv, "MOTE_STATE_DIR"))
	if stateDir == "" {
		stateDir = filepath.Join(home, ".mote", "states")
	}
	cloudURL := strings.TrimSpace(getenvOr(getenv, "MOTE_CLOUD_URL"))
	cloudToken := strings.TrimSpace(getenvOr(getenv, "MOTE_CLOUD_TOKEN"))
	persistedCloudURL, persistedCloudToken := readPersistedCloudConfig(configDir, home)
	if cloudURL == "" {
		cloudURL = persistedCloudURL
	}
	if cloudToken == "" {
		cloudToken = persistedCloudToken
	}
	forwardEnabled := true
	if rawForward := strings.TrimSpace(getenvOr(getenv, "MOTE_FORWARD_ENABLED")); rawForward != "" {
		forwardEnabled = parseBool(rawForward)
	}
	recordingStorage := loadRecordingStorageConfig(getenv, configDir)
	return &Config{
		Port:                         int(parseNumber(getenvOr(getenv, "MOTE_PORT"), 6080, true, true)),
		Host:                         host,
		CorsOrigin:                   cors,
		AuthToken:                    strings.TrimSpace(getenvOr(getenv, "MOTE_AUTH_TOKEN")),
		MaxSessions:                  int(parseNumber(getenvOr(getenv, "MOTE_MAX_SESSIONS"), 4, false, true)),
		RecordingRetentionDays:       int(parseNumber(getenvOr(getenv, "MOTE_RECORDING_RETENTION_DAYS"), 7, true, true)),
		VideoRetentionDays:           int(parseNumber(getenvOr(getenv, "MOTE_VIDEO_RETENTION_DAYS"), 0, true, true)),
		RecordByDefault:              parseBool(getenvOr(getenv, "MOTE_RECORD_BY_DEFAULT")),
		ForwardEnabled:               forwardEnabled,
		DefaultIdleTimeoutSec:        defaultIdleSec,
		IdleReaperIntervalMs:         int(parseNumber(getenvOr(getenv, "MOTE_IDLE_REAPER_INTERVAL_MS"), 5000, false, true)),
		RecordingCleanupIntervalMs:   int(parseNumber(getenvOr(getenv, "MOTE_RECORDING_CLEANUP_INTERVAL_MS"), 60*60*1000, false, true)),
		StreamIntervalMs:             int(parseNumber(getenvOr(getenv, "MOTE_STREAM_INTERVAL_MS"), 500, false, true)),
		ArtifactsDir:                 artifacts,
		RecordingsDir:                recordings,
		BuildCacheDir:                buildCache,
		MinFreeDiskBytes:             int64(parseNumber(getenvOr(getenv, "MOTE_MIN_FREE_DISK_GB"), float64(DefaultMinFreeDiskGB), true, true)) * BytesPerGB,
		BuildCacheMaxBytes:           int64(parseNumber(getenvOr(getenv, "MOTE_BUILD_CACHE_MAX_GB"), float64(DefaultBuildCacheMaxGB), true, true)) * BytesPerGB,
		ConfigDir:                    configDir,
		StateDir:                     stateDir,
		CloudURL:                     cloudURL,
		CloudToken:                   cloudToken,
		WebDistDir:                   webDist,
		LocalTrust:                   getenvOr(getenv, "MOTE_LOCAL_TRUST") != "0",
		TrustedOrigins:               parseTrustedOrigins(getenvOr(getenv, "MOTE_TRUSTED_ORIGINS")),
		AndroidSdkPaths:              sdk,
		AndroidPortStart:             int(parseNumber(getenvOr(getenv, "ANDROID_PORT_START"), 5554, false, true)),
		RecordingResolution:          ParseRecordingResolution(getenvOr(getenv, "MOTE_RECORDING_RESOLUTION")),
		RecordingFps:                 ParseRecordingFps(getenvOr(getenv, "MOTE_RECORDING_FPS")),
		WarmPoolSize:                 int(parseNumber(getenvOr(getenv, "MOTE_WARM_POOL_SIZE"), 0, true, true)),
		WarmPoolDevices:              parseIntList(getenvOr(getenv, "MOTE_WARM_POOL_DEVICES")),
		PinnedDevices:                []string{},
		DeviceLabels:                 map[string]string{},
		IosSlimMode:                  string(simslim.NormalizeMode(getenvOr(getenv, "MOTE_IOS_SLIM_MODE"))),
		IosSlimExcept:                parseIntList(getenvOr(getenv, "MOTE_IOS_SLIM_EXCEPT")),
		IosSlimKeep:                  parseIntList(getenvOr(getenv, "MOTE_IOS_SLIM_KEEP")),
		RecordingStorage:             recordingStorage,
	}
}

func readPersistedRecordingStorage(configDir string) (RecordingStorageConfig, bool) {
	storage := defaultRecordingStorageConfig()
	if strings.TrimSpace(configDir) == "" {
		return storage, false
	}
	data, err := os.ReadFile(HostSettingsPathFor(configDir))
	if err != nil {
		return storage, false
	}
	raw, err := decodeJSONObject(data)
	if err != nil {
		return storage, false
	}
	obj, ok := raw["recordingStorage"].(map[string]any)
	if !ok {
		return storage, false
	}
	if v, ok := obj["type"].(string); ok {
		storage.Type = strings.TrimSpace(v)
	}
	if v, ok := obj["endpoint"].(string); ok {
		storage.Endpoint = strings.TrimSpace(v)
	}
	if v, ok := obj["region"].(string); ok && strings.TrimSpace(v) != "" {
		storage.Region = strings.TrimSpace(v)
	}
	if v, ok := obj["bucket"].(string); ok {
		storage.Bucket = strings.TrimSpace(v)
	}
	if v, ok := obj["prefix"].(string); ok && v != "" {
		storage.Prefix = v
	}
	if v, ok := obj["accessKeyId"].(string); ok {
		storage.AccessKeyID = strings.TrimSpace(v)
	}
	if v, ok := obj["secretAccessKey"].(string); ok {
		storage.SecretAccessKey = v
	}
	if v, ok := obj["publicUrl"].(string); ok {
		storage.PublicURL = strings.TrimSpace(v)
	}
	if v, ok := obj["deleteLocalAfterUpload"].(bool); ok {
		storage.DeleteLocalAfterUpload = v
	}
	if v, ok := obj["localGracePeriodSec"].(float64); ok && isFinite(v) && v >= 0 {
		storage.LocalGracePeriodSec = int(math.Round(v))
	}
	if v, ok := ParseRecordingUploadVariants(obj["uploadVariants"]); ok {
		storage.UploadVariants = v
	}
	return storage, true
}

func readPersistedCloudConfig(configDir, home string) (string, string) {
	paths := []string{}
	if strings.TrimSpace(configDir) != "" {
		paths = append(paths, HostSettingsPathFor(configDir))
	}
	if strings.TrimSpace(home) != "" {
		paths = append(paths, filepath.Join(home, ".mote", "config.json"))
	}
	cloudURL, cloudToken := "", ""
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		raw, err := decodeJSONObject(data)
		if err != nil {
			continue
		}
		if cloudURL == "" {
			if value, ok := raw["cloudUrl"].(string); ok {
				cloudURL = strings.TrimSpace(value)
			}
		}
		if cloudToken == "" {
			if value, ok := raw["cloudToken"].(string); ok {
				cloudToken = strings.TrimSpace(value)
			}
		}
		if cloudURL != "" && cloudToken != "" {
			break
		}
	}
	return cloudURL, cloudToken
}

// CloudShareConfigured reports whether both cloudUrl and cloudToken are set.
func (c *Config) CloudShareConfigured() bool {
	return c != nil && strings.TrimSpace(c.CloudURL) != "" && strings.TrimSpace(c.CloudToken) != ""
}
func ClampMaxSessions(value int) int {
	if value < 1 {
		return 1
	}
	if value > MaxSessionsLimit {
		return MaxSessionsLimit
	}
	return value
}

func NormalizeRetentionDays(value int) int {
	if value < 0 {
		return 0
	}
	return value
}

func NormalizeIdleTimeoutSec(value int) int {
	if value < 1 {
		return 1
	}
	return value
}

func NormalizeWarmPoolSize(value int) int {
	if value < 0 {
		return 0
	}
	if value > MaxWarmPoolSize {
		return MaxWarmPoolSize
	}
	return value
}

func NormalizeStringList(values []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, raw := range values {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	return out
}

func NormalizeDeviceLabels(values map[string]string) map[string]string {
	out := map[string]string{}
	for rawKey, rawValue := range values {
		key := strings.TrimSpace(rawKey)
		value := strings.TrimSpace(rawValue)
		if key == "" || value == "" {
			continue
		}
		out[key] = value
	}
	return out
}

func (c *Config) HostConfig() HostConfig {
	return HostConfig{
		MaxSessions:            ClampMaxSessions(c.MaxSessions),
		RecordingRetentionDays: NormalizeRetentionDays(c.RecordingRetentionDays),
		VideoRetentionDays:     NormalizeRetentionDays(c.VideoRetentionDays),
		RecordByDefault:        c.RecordByDefault,
		ForwardEnabled:         c.ForwardEnabled,
		DefaultIdleTimeoutSec:  NormalizeIdleTimeoutSec(c.DefaultIdleTimeoutSec),
		RecordingResolution:    c.RecordingResolution,
		RecordingFps:           c.RecordingFps,
		WarmPoolSize:           NormalizeWarmPoolSize(c.WarmPoolSize),
		WarmPoolDevices:        NormalizeStringList(c.WarmPoolDevices),
		PinnedDevices:          NormalizeStringList(c.PinnedDevices),
		DeviceLabels:           NormalizeDeviceLabels(c.DeviceLabels),
		IosSlimMode:            string(simslim.NormalizeMode(c.IosSlimMode)),
		IosSlimExcept:          NormalizeStringList(c.IosSlimExcept),
		IosSlimKeep:            NormalizeStringList(c.IosSlimKeep),
		RecordingStorage:       c.RecordingStorage,
		CloudURL:               strings.TrimRight(strings.TrimSpace(c.CloudURL), "/"),
		HasCloudToken:          strings.TrimSpace(c.CloudToken) != "",
	}
}

func HostSettingsPathFor(configDir string) string {
	return filepath.Join(configDir, "config.json")
}

// ReadPersistedHostSettings reads host settings from ~/.config/mote/config.json.
func ReadPersistedHostSettings(configDir string) map[string]any {
	out := map[string]any{}
	data, err := os.ReadFile(HostSettingsPathFor(configDir))
	if err != nil {
		return out
	}
	raw, err := decodeJSONObject(data)
	if err != nil {
		return out
	}
	if number, ok := raw["maxSessions"].(float64); ok && isFinite(number) {
		out["maxSessions"] = ClampMaxSessions(int(math.Round(number)))
	}
	if number, ok := raw["recordingRetentionDays"].(float64); ok && isFinite(number) {
		out["recordingRetentionDays"] = NormalizeRetentionDays(int(math.Round(number)))
	}
	if number, ok := raw["videoRetentionDays"].(float64); ok && isFinite(number) {
		out["videoRetentionDays"] = NormalizeRetentionDays(int(math.Round(number)))
	}
	if value, ok := raw["recordByDefault"].(bool); ok {
		out["recordByDefault"] = value
	}
	if value, ok := raw["forwardEnabled"].(bool); ok {
		out["forwardEnabled"] = value
	}
	if number, ok := raw["defaultIdleTimeoutSec"].(float64); ok && isFinite(number) && number > 0 {
		out["defaultIdleTimeoutSec"] = NormalizeIdleTimeoutSec(int(math.Round(number)))
	}
	if number, ok := raw["warmPoolSize"].(float64); ok && isFinite(number) {
		out["warmPoolSize"] = NormalizeWarmPoolSize(int(math.Round(number)))
	}
	if res, ok := IsRecordingResolution(raw["recordingResolution"]); ok {
		out["recordingResolution"] = res
	}
	if fps, ok := IsRecordingFps(raw["recordingFps"]); ok {
		out["recordingFps"] = fps
	}
	if list, ok := stringSliceValue(raw["warmPoolDevices"]); ok {
		out["warmPoolDevices"] = NormalizeStringList(list)
	}
	if list, ok := stringSliceValue(raw["pinnedDevices"]); ok {
		out["pinnedDevices"] = NormalizeStringList(list)
	}
	if labels, ok := stringMapValue(raw["deviceLabels"]); ok {
		out["deviceLabels"] = NormalizeDeviceLabels(labels)
	}
	if modeRaw, ok := raw["iosSlimMode"].(string); ok {
		if mode, valid := simslim.ParseMode(modeRaw); valid {
			out["iosSlimMode"] = string(mode)
		}
	}
	if list, ok := stringSliceValue(raw["iosSlimExcept"]); ok {
		out["iosSlimExcept"] = NormalizeStringList(list)
	}
	if list, ok := stringSliceValue(raw["iosSlimKeep"]); ok {
		out["iosSlimKeep"] = NormalizeStringList(list)
	}
	if storage, ok := readPersistedRecordingStorage(configDir); ok {
		out["recordingStorage"] = storage
	}
	return out
}

func ApplyPersistedHostSettings(config *Config) {
	persisted := ReadPersistedHostSettings(config.ConfigDir)
	if value, ok := persisted["maxSessions"].(int); ok {
		config.MaxSessions = value
	}
	if value, ok := persisted["recordingRetentionDays"].(int); ok {
		config.RecordingRetentionDays = value
	}
	if value, ok := persisted["videoRetentionDays"].(int); ok {
		config.VideoRetentionDays = value
	}
	if value, ok := persisted["recordByDefault"].(bool); ok {
		config.RecordByDefault = value
	}
	if value, ok := persisted["forwardEnabled"].(bool); ok {
		config.ForwardEnabled = value
	}
	if value, ok := persisted["defaultIdleTimeoutSec"].(int); ok {
		config.DefaultIdleTimeoutSec = value
	}
	if value, ok := persisted["recordingResolution"].(RecordingResolution); ok {
		config.RecordingResolution = value
	}
	if value, ok := persisted["recordingFps"].(RecordingFps); ok {
		config.RecordingFps = value
	}
	if value, ok := persisted["warmPoolSize"].(int); ok {
		config.WarmPoolSize = value
	}
	if value, ok := persisted["warmPoolDevices"].([]string); ok {
		config.WarmPoolDevices = value
	}
	if value, ok := persisted["pinnedDevices"].([]string); ok {
		config.PinnedDevices = value
	}
	if value, ok := persisted["deviceLabels"].(map[string]string); ok {
		config.DeviceLabels = value
	}
	if value, ok := persisted["iosSlimMode"].(string); ok {
		config.IosSlimMode = value
	}
	if value, ok := persisted["iosSlimExcept"].([]string); ok {
		config.IosSlimExcept = value
	}
	if value, ok := persisted["iosSlimKeep"].([]string); ok {
		config.IosSlimKeep = value
	}
	if value, ok := persisted["recordingStorage"].(RecordingStorageConfig); ok {
		if !hasRecordingStorageSettings(config.RecordingStorage) {
			config.RecordingStorage = value
		}
	}
}

// WritePersistedHostSettings persists the host settings into config.json while
// preserving unrelated CLI keys such as port/publicUrl.
func WritePersistedHostSettings(configDir string, settings HostConfig) error {
	path := HostSettingsPathFor(configDir)
	existing := map[string]any{}
	if data, err := os.ReadFile(path); err == nil {
		if parsed, err := decodeJSONObject(data); err == nil {
			existing = parsed
		}
	}
	existing["maxSessions"] = ClampMaxSessions(settings.MaxSessions)
	existing["recordingRetentionDays"] = NormalizeRetentionDays(settings.RecordingRetentionDays)
	existing["videoRetentionDays"] = NormalizeRetentionDays(settings.VideoRetentionDays)
	existing["recordByDefault"] = settings.RecordByDefault
	existing["forwardEnabled"] = settings.ForwardEnabled
	existing["defaultIdleTimeoutSec"] = NormalizeIdleTimeoutSec(settings.DefaultIdleTimeoutSec)
	resolution := settings.RecordingResolution
	if _, ok := IsRecordingResolution(resolution); !ok {
		resolution = DefaultRecordingResolution
	}
	existing["recordingResolution"] = resolution
	fps := settings.RecordingFps
	if _, ok := IsRecordingFps(fps); !ok {
		fps = DefaultRecordingFps
	}
	existing["recordingFps"] = fps
	existing["warmPoolSize"] = NormalizeWarmPoolSize(settings.WarmPoolSize)
	existing["warmPoolDevices"] = NormalizeStringList(settings.WarmPoolDevices)
	existing["pinnedDevices"] = NormalizeStringList(settings.PinnedDevices)
	existing["deviceLabels"] = NormalizeDeviceLabels(settings.DeviceLabels)
	existing["iosSlimMode"] = string(simslim.NormalizeMode(settings.IosSlimMode))
	existing["iosSlimExcept"] = NormalizeStringList(settings.IosSlimExcept)
	existing["iosSlimKeep"] = NormalizeStringList(settings.IosSlimKeep)
	storage := settings.RecordingStorage
	if storage.SecretAccessKey == "" {
		if existingStorage, ok := existing["recordingStorage"].(map[string]any); ok {
			if secret, ok := existingStorage["secretAccessKey"].(string); ok {
				storage.SecretAccessKey = secret
			}
		}
	}
	storageMap := map[string]any{
		"type":                   storage.Type,
		"endpoint":               storage.Endpoint,
		"region":                 storage.Region,
		"bucket":                 storage.Bucket,
		"prefix":                 storage.Prefix,
		"accessKeyId":            storage.AccessKeyID,
		"publicUrl":              storage.PublicURL,
		"deleteLocalAfterUpload": storage.DeleteLocalAfterUpload,
		"localGracePeriodSec":    storage.LocalGracePeriodSec,
	}
	if variants, ok := ParseRecordingUploadVariants(storage.UploadVariants); ok {
		storageMap["uploadVariants"] = variants
	}
	if storage.SecretAccessKey != "" {
		storageMap["secretAccessKey"] = storage.SecretAccessKey
	}
	existing["recordingStorage"] = storageMap
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return err
	}
	data, err := marshalJSONIndent(existing)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return err
	}
	_ = os.Chmod(path, 0o600)
	return nil
}

func isFinite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func stringSliceValue(value any) ([]string, bool) {
	arr, ok := value.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		s, ok := item.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

func stringMapValue(value any) (map[string]string, bool) {
	obj, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	out := map[string]string{}
	for key, item := range obj {
		s, ok := item.(string)
		if !ok {
			return nil, false
		}
		out[key] = s
	}
	return out, true
}

func applyRecordingStoragePatch(current RecordingStorageConfig, value any) (RecordingStorageConfig, *ApiError) {
	obj, ok := value.(map[string]any)
	if !ok {
		return current, NewApiError(400, "INVALID_CONFIG", `"recordingStorage" must be an object.`, nil)
	}
	next := current
	stringFields := []struct {
		key   string
		dst   *string
		lower bool
	}{
		{"type", &next.Type, true},
		{"endpoint", &next.Endpoint, false},
		{"region", &next.Region, false},
		{"bucket", &next.Bucket, false},
		{"prefix", &next.Prefix, false},
		{"accessKeyId", &next.AccessKeyID, false},
		{"publicUrl", &next.PublicURL, false},
	}
	for _, field := range stringFields {
		raw, exists := obj[field.key]
		if !exists {
			continue
		}
		str, ok := raw.(string)
		if !ok {
			return current, NewApiError(400, "INVALID_CONFIG", fmt.Sprintf(`"recordingStorage.%s" must be a string.`, field.key), nil)
		}
		str = strings.TrimSpace(str)
		if field.lower {
			str = strings.ToLower(str)
		}
		*field.dst = str
	}
	if raw, exists := obj["secretAccessKey"]; exists {
		secret, ok := raw.(string)
		if !ok {
			return current, NewApiError(400, "INVALID_CONFIG", `"recordingStorage.secretAccessKey" must be a string.`, nil)
		}
		if secret != "" {
			next.SecretAccessKey = secret
		}
	}
	if raw, exists := obj["deleteLocalAfterUpload"]; exists {
		flag, ok := raw.(bool)
		if !ok {
			return current, NewApiError(400, "INVALID_CONFIG", `"recordingStorage.deleteLocalAfterUpload" must be a boolean.`, nil)
		}
		next.DeleteLocalAfterUpload = flag
	}
	if raw, exists := obj["localGracePeriodSec"]; exists {
		num, ok := raw.(float64)
		if !ok || !isFinite(num) || math.Trunc(num) != num || num < 0 {
			return current, NewApiError(400, "INVALID_CONFIG", `"recordingStorage.localGracePeriodSec" must be a non-negative integer.`, nil)
		}
		next.LocalGracePeriodSec = int(num)
	}
	if raw, exists := obj["uploadVariants"]; exists {
		variants, ok := ParseRecordingUploadVariants(raw)
		if !ok {
			return current, NewApiError(400, "INVALID_CONFIG", `"recordingStorage.uploadVariants" must be an array of "540p", "720p", "1080p".`, nil)
		}
		next.UploadVariants = variants
	}
	if strings.TrimSpace(next.Region) == "" {
		next.Region = "auto"
	}
	if strings.TrimSpace(next.Prefix) == "" {
		next.Prefix = "recordings/"
	}
	next.HasSecretAccessKey = false
	return next, nil
}

// ValidateHostConfigPatch applies and validates a PATCH /api/config body,
// returning the candidate HostConfig or a 400 ApiError.
func ValidateHostConfigPatch(config *Config, raw any) (HostConfig, *ApiError) {
	body, ok := raw.(map[string]any)
	if !ok {
		return HostConfig{}, NewApiError(400, "INVALID_CONFIG", "Request body must be a JSON object.", nil)
	}
	next := config.HostConfig()

	if value, exists := body["maxSessions"]; exists {
		num, ok := value.(float64)
		if !ok || !isFinite(num) {
			return HostConfig{}, NewApiError(400, "INVALID_CONFIG", `"maxSessions" must be a number.`, nil)
		}
		next.MaxSessions = ClampMaxSessions(int(math.Round(num)))
	}
	if value, exists := body["recordingRetentionDays"]; exists {
		num, ok := value.(float64)
		if !ok || !isFinite(num) {
			return HostConfig{}, NewApiError(400, "INVALID_CONFIG", `"recordingRetentionDays" must be a number.`, nil)
		}
		next.RecordingRetentionDays = NormalizeRetentionDays(int(math.Round(num)))
	}
	if value, exists := body["videoRetentionDays"]; exists {
		num, ok := value.(float64)
		if !ok || !isFinite(num) || num < 0 {
			return HostConfig{}, NewApiError(400, "INVALID_CONFIG", `"videoRetentionDays" must be a non-negative number.`, nil)
		}
		next.VideoRetentionDays = NormalizeRetentionDays(int(math.Round(num)))
	}
	if value, exists := body["recordByDefault"]; exists {
		b, ok := value.(bool)
		if !ok {
			return HostConfig{}, NewApiError(400, "INVALID_CONFIG", `"recordByDefault" must be a boolean.`, nil)
		}
		next.RecordByDefault = b
	}
	if value, exists := body["forwardEnabled"]; exists {
		b, ok := value.(bool)
		if !ok {
			return HostConfig{}, NewApiError(400, "INVALID_CONFIG", `"forwardEnabled" must be a boolean.`, nil)
		}
		next.ForwardEnabled = b
	}
	if value, exists := body["defaultIdleTimeoutSec"]; exists {
		num, ok := value.(float64)
		if !ok || !isFinite(num) || num <= 0 {
			return HostConfig{}, NewApiError(400, "INVALID_CONFIG", `"defaultIdleTimeoutSec" must be a positive number.`, nil)
		}
		next.DefaultIdleTimeoutSec = NormalizeIdleTimeoutSec(int(math.Round(num)))
	}
	if value, exists := body["recordingResolution"]; exists {
		res, ok := IsRecordingResolution(value)
		if !ok {
			return HostConfig{}, NewApiError(400, "INVALID_CONFIG", `"recordingResolution" must be one of "540p", "720p", "1080p", "original".`, nil)
		}
		next.RecordingResolution = res
	}
	if value, exists := body["recordingFps"]; exists {
		fps, ok := IsRecordingFps(value)
		if !ok {
			return HostConfig{}, NewApiError(400, "INVALID_CONFIG", `"recordingFps" must be one of 24, 30, 60.`, nil)
		}
		next.RecordingFps = fps
	}
	if value, exists := body["warmPoolSize"]; exists {
		num, ok := value.(float64)
		if !ok || !isFinite(num) || math.Trunc(num) != num || num < 0 || num > MaxWarmPoolSize {
			return HostConfig{}, NewApiError(400, "INVALID_CONFIG", `"warmPoolSize" must be an integer between 0 and 2.`, nil)
		}
		next.WarmPoolSize = NormalizeWarmPoolSize(int(num))
	}
	if value, exists := body["warmPoolDevices"]; exists {
		list, ok := stringSliceValue(value)
		if !ok {
			return HostConfig{}, NewApiError(400, "INVALID_CONFIG", `"warmPoolDevices" must be an array of strings.`, nil)
		}
		next.WarmPoolDevices = NormalizeStringList(list)
	}
	if value, exists := body["pinnedDevices"]; exists {
		list, ok := stringSliceValue(value)
		if !ok {
			return HostConfig{}, NewApiError(400, "INVALID_CONFIG", `"pinnedDevices" must be an array of strings.`, nil)
		}
		next.PinnedDevices = NormalizeStringList(list)
	}
	if value, exists := body["deviceLabels"]; exists {
		labels, ok := stringMapValue(value)
		if !ok {
			return HostConfig{}, NewApiError(400, "INVALID_CONFIG", `"deviceLabels" must be an object of string values.`, nil)
		}
		next.DeviceLabels = NormalizeDeviceLabels(labels)
	}
	if value, exists := body["iosSlimMode"]; exists {
		raw, ok := value.(string)
		if !ok {
			return HostConfig{}, NewApiError(400, "INVALID_CONFIG", `"iosSlimMode" must be one of "off", "slim", "auto".`, nil)
		}
		mode, valid := simslim.ParseMode(raw)
		if !valid {
			return HostConfig{}, NewApiError(400, "INVALID_CONFIG", `"iosSlimMode" must be one of "off", "slim", "auto".`, nil)
		}
		next.IosSlimMode = string(mode)
	}
	if value, exists := body["iosSlimExcept"]; exists {
		list, ok := stringSliceValue(value)
		if !ok {
			return HostConfig{}, NewApiError(400, "INVALID_CONFIG", `"iosSlimExcept" must be an array of strings.`, nil)
		}
		normalized := NormalizeStringList(list)
		for _, id := range normalized {
			if _, valid := simslim.CategoryByID(id); !valid {
				return HostConfig{}, NewApiError(400, "INVALID_CONFIG", fmt.Sprintf(`unknown iosSlimExcept category %q.`, id), nil)
			}
		}
		next.IosSlimExcept = normalized
	}
	if value, exists := body["iosSlimKeep"]; exists {
		list, ok := stringSliceValue(value)
		if !ok {
			return HostConfig{}, NewApiError(400, "INVALID_CONFIG", `"iosSlimKeep" must be an array of strings.`, nil)
		}
		next.IosSlimKeep = NormalizeStringList(list)
	}
	if value, exists := body["recordingStorage"]; exists {
		updated, apiErr := applyRecordingStoragePatch(next.RecordingStorage, value)
		if apiErr != nil {
			return HostConfig{}, apiErr
		}
		next.RecordingStorage = updated
	}
	return next, nil
}

func ApplyHostConfig(config *Config, next HostConfig) {
	config.MaxSessions = next.MaxSessions
	config.RecordingRetentionDays = next.RecordingRetentionDays
	config.VideoRetentionDays = next.VideoRetentionDays
	config.RecordByDefault = next.RecordByDefault
	config.ForwardEnabled = next.ForwardEnabled
	config.DefaultIdleTimeoutSec = next.DefaultIdleTimeoutSec
	config.RecordingResolution = next.RecordingResolution
	config.RecordingFps = next.RecordingFps
	config.WarmPoolSize = next.WarmPoolSize
	config.WarmPoolDevices = next.WarmPoolDevices
	config.PinnedDevices = next.PinnedDevices
	config.DeviceLabels = next.DeviceLabels
	config.IosSlimMode = string(simslim.NormalizeMode(next.IosSlimMode))
	config.IosSlimExcept = NormalizeStringList(next.IosSlimExcept)
	config.IosSlimKeep = NormalizeStringList(next.IosSlimKeep)
	config.RecordingStorage = next.RecordingStorage
}

// ParseBoolValue parses an env string truthy value.
func ParseBoolValue(raw string) bool { return parseBool(raw) }

func validateHTTPURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("Install URL must be a valid HTTP or HTTPS URL.")
	}
	return parsed, nil
}

func randomHex(byteCount int) string {
	buf := make([]byte, byteCount)
	if _, err := rand.Read(buf); err != nil {
		// crypto/rand failure is effectively impossible; fall back to zeros.
		return strings.Repeat("00", byteCount)
	}
	return hex.EncodeToString(buf)
}
