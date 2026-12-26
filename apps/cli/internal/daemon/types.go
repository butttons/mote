package daemon

// Wire types shared with the mote web UI and CLI. JSON shapes are the stable
// daemon API contract.

var DefaultVersion = "0.1.4"

type RecordingResolution string

const (
	Resolution540p     RecordingResolution = "540p"
	Resolution720p     RecordingResolution = "720p"
	Resolution1080p    RecordingResolution = "1080p"
	ResolutionOriginal RecordingResolution = "original"
)

type RecordingFps int

const (
	Fps24 RecordingFps = 24
	Fps30 RecordingFps = 30
	Fps60 RecordingFps = 60
)

const (
	DefaultRecordingResolution = Resolution720p
	DefaultRecordingFps        = Fps30
	AutoScreenshotsOff         = "off"
	AutoScreenshotsOnError     = "on-error"
	AutoScreenshotsOnAction    = "on-action"
)

type HostCapabilities struct {
	VideoWs         bool `json:"videoWs"`
	WsInput         bool `json:"wsInput"`
	Logs            bool `json:"logs"`
	LogsWs          bool `json:"logsWs"`
	Install         bool `json:"install"`
	Config          bool `json:"config"`
	RenameSession   bool `json:"renameSession"`
	PersistSessions bool `json:"persistSessions"`
	Recordings      bool `json:"recordings"`
	Snapshot        bool `json:"snapshot"`
	WsRpc           bool `json:"wsRpc"`
	CloudShare      bool `json:"cloudShare"`
	DeviceOverrides bool `json:"deviceOverrides"`
	DeviceControl   bool `json:"deviceControl"`
	State           bool `json:"state"`
	Clipboard       bool `json:"clipboard"`
	Biometric       bool `json:"biometric"`
	ClearData       bool `json:"clearData"`
	Container       bool `json:"container"`
	Prefs           bool `json:"prefs"`
	WebInspect      bool `json:"webInspect"`
	Apps            bool `json:"apps"`
	Vitals          bool `json:"vitals"`
	DismissAlert    bool `json:"dismissAlert"`
	Prune           bool `json:"prune"`
	Recover         bool `json:"recover"`
	Forward         bool `json:"forward"`
	// Platforms lists what each platform supports so clients can adapt before
	// calling an endpoint that would fail with a *_UNSUPPORTED error.
	Platforms map[string]PlatformCapabilities `json:"platforms,omitempty"`
}

// PlatformCapabilities describes per-platform driver support. "RequiresDebuggable"
// flags mean the feature works only for debuggable Android builds (run-as).
type PlatformCapabilities struct {
	Push               bool   `json:"push"`
	WindowCapture      bool   `json:"windowCapture"`
	State              bool   `json:"state"`
	Container          bool   `json:"container"`
	Prefs              bool   `json:"prefs"`
	RequiresDebuggable bool   `json:"requiresDebuggable"`
	WebInspect         bool   `json:"webInspect"`
	WebInspectScope    string `json:"webInspectScope,omitempty"`
	LocationClear      bool   `json:"locationClear"`
	Shake              bool   `json:"shake"`
	Rotate             bool   `json:"rotate"`
	DeviceControl      bool   `json:"deviceControl"`
	Biometric          bool   `json:"biometric"`
	Clipboard          bool   `json:"clipboard"`
	Multitouch         bool   `json:"multitouch"`
	SystemAlertOcr     bool   `json:"systemAlertOcr"`
}

// DefaultPlatformCapabilities is the support matrix for the built-in drivers.
func DefaultPlatformCapabilities() map[string]PlatformCapabilities {
	return map[string]PlatformCapabilities{
		"ios": {
			Push: true, WindowCapture: true, State: true, Container: true, Prefs: true,
			WebInspect: true, WebInspectScope: "Safari and WKWebView (webinspectord)",
			LocationClear: true, Shake: true, Rotate: true, DeviceControl: true,
			Biometric: true, Clipboard: true, Multitouch: true, SystemAlertOcr: true,
		},
		"android": {
			State: true, Container: true, Prefs: true, RequiresDebuggable: true,
			WebInspect: true, WebInspectScope: "Chrome only (CDP)",
			Rotate: true, Biometric: true, Clipboard: true,
		},
	}
}

func DefaultCapabilities() HostCapabilities {
	return HostCapabilities{
		VideoWs:         true,
		WsInput:         true,
		Logs:            true,
		LogsWs:          true,
		Install:         true,
		Config:          true,
		RenameSession:   true,
		PersistSessions: true,
		Recordings:      true,
		Snapshot:        true,
		WsRpc:           true,
		DeviceOverrides: true,
		DeviceControl:   true,
		State:           true,
		Clipboard:       true,
		Biometric:       true,
		ClearData:       true,
		Container:       true,
		Prefs:           true,
		WebInspect:      true,
		Apps:            true,
		Vitals:          true,
		DismissAlert:    true,
		Prune:           true,
		Recover:         true,
		Forward:         true,
		Platforms:       DefaultPlatformCapabilities(),
	}
}

type WarmSimInfo struct {
	TemplateID    string   `json:"templateId"`
	DeviceName    string   `json:"deviceName"`
	Label         string   `json:"label,omitempty"`
	Platform      string   `json:"platform"`
	Runtime       string   `json:"runtime"`
	InstalledApps []string `json:"installedApps,omitempty"`
}

type PersistedSessionSummary struct {
	Name       string `json:"name"`
	Platform   string `json:"platform"`
	DeviceName string `json:"deviceName"`
	Runtime    string `json:"runtime"`
	UpdatedAt  int64  `json:"updatedAt"`
}

type HostHealth struct {
	Host              string                    `json:"host"`
	Status            string                    `json:"status"`
	Version           string                    `json:"version"`
	APIVersion        int                       `json:"apiVersion"`
	Capabilities      HostCapabilities          `json:"capabilities"`
	ActiveSessions    int                       `json:"activeSessions"`
	MaxSessions       int                       `json:"maxSessions"`
	Vitals            *HostVitals               `json:"vitals,omitempty"`
	WarmSims          []WarmSimInfo             `json:"warmSims,omitempty"`
	PersistedSessions []PersistedSessionSummary `json:"persistedSessions,omitempty"`
	SavedStates       []string                  `json:"savedStates,omitempty"`
}

type RecordingStorageConfig struct {
	Type                   string `json:"type,omitempty"`
	Endpoint               string `json:"endpoint,omitempty"`
	Region                 string `json:"region,omitempty"`
	Bucket                 string `json:"bucket,omitempty"`
	Prefix                 string `json:"prefix,omitempty"`
	AccessKeyID            string `json:"accessKeyId,omitempty"`
	SecretAccessKey        string `json:"secretAccessKey,omitempty"`
	PublicURL              string `json:"publicUrl,omitempty"`
	DeleteLocalAfterUpload bool   `json:"deleteLocalAfterUpload"`
	LocalGracePeriodSec    int    `json:"localGracePeriodSec"`
	// UploadVariants are the downscaled copies (540p/720p/1080p) transcoded and
	// uploaded alongside the original so remote viewers can switch quality.
	UploadVariants     []RecordingResolution `json:"uploadVariants"`
	HasSecretAccessKey bool                  `json:"hasSecretAccessKey"`
}

type HostConfig struct {
	MaxSessions            int                    `json:"maxSessions"`
	RecordingRetentionDays int                    `json:"recordingRetentionDays"`
	VideoRetentionDays     int                    `json:"videoRetentionDays"`
	RecordByDefault        bool                   `json:"recordByDefault"`
	ForwardEnabled         bool                   `json:"forwardEnabled"`
	DefaultIdleTimeoutSec  int                    `json:"defaultIdleTimeoutSec"`
	RecordingResolution    RecordingResolution    `json:"recordingResolution"`
	RecordingFps           RecordingFps           `json:"recordingFps"`
	WarmPoolSize           int                    `json:"warmPoolSize"`
	WarmPoolDevices        []string               `json:"warmPoolDevices"`
	PinnedDevices          []string               `json:"pinnedDevices"`
	DeviceLabels           map[string]string      `json:"deviceLabels"`
	IosSlimMode            string                 `json:"iosSlimMode"`
	IosSlimExcept          []string               `json:"iosSlimExcept"`
	IosSlimKeep            []string               `json:"iosSlimKeep"`
	RecordingStorage       RecordingStorageConfig `json:"recordingStorage"`
	CloudURL               string                 `json:"cloudUrl,omitempty"`
	HasCloudToken          bool                   `json:"hasCloudToken,omitempty"`
}

type DeviceTemplate struct {
	ID              string   `json:"id"`
	Platform        string   `json:"platform"`
	Name            string   `json:"name"`
	Label           string   `json:"label,omitempty"`
	Runtime         string   `json:"runtime"`
	Resolution      string   `json:"resolution"`
	Foldable        bool     `json:"foldable,omitempty"`
	OuterResolution string   `json:"outerResolution,omitempty"`
	InnerResolution string   `json:"innerResolution,omitempty"`
	Warm            int      `json:"warm"`
	Booting         int      `json:"booting"`
	BootEtaSec      *int     `json:"bootEtaSec"`
	InstalledApps   []string `json:"installedApps,omitempty"`
}

type SessionDevice struct {
	TemplateID      string   `json:"templateId"`
	Name            string   `json:"name"`
	Runtime         string   `json:"runtime"`
	Resolution      string   `json:"resolution"`
	UDID            string   `json:"udid,omitempty"`
	Foldable        bool     `json:"foldable,omitempty"`
	Posture         string   `json:"posture,omitempty"`
	HingeAngle      *float64 `json:"hingeAngle,omitempty"`
	ActiveDisplay   string   `json:"activeDisplay,omitempty"`
	DisplayID       int      `json:"displayId,omitempty"`
	OuterResolution string   `json:"outerResolution,omitempty"`
	InnerResolution string   `json:"innerResolution,omitempty"`
}

type Session struct {
	ID                string        `json:"id"`
	Name              string        `json:"name"`
	Platform          string        `json:"platform"`
	Status            string        `json:"status"`
	Device            SessionDevice `json:"device"`
	CreatedBy         string        `json:"createdBy"`
	StartedAt         int64         `json:"startedAt"`
	EndedAt           *int64        `json:"endedAt"`
	EndedBy           string        `json:"endedBy,omitempty"`
	LastActivityAt    int64         `json:"lastActivityAt"`
	IdleTimeoutSec    *int          `json:"idleTimeoutSec"`
	LastCommand       *string       `json:"lastCommand"`
	FailedCommands    int           `json:"failedCommands"`
	Artifacts         int           `json:"artifacts"`
	Accent            string        `json:"accent,omitempty"`
	Recording         bool          `json:"recording"`
	Persist           bool          `json:"persist,omitempty"`
	Resumed           bool          `json:"resumed,omitempty"`
	Attached          bool          `json:"attached"`
	Owned             bool          `json:"owned"`
	Agent             string        `json:"agent,omitempty"`
	RunLabel          string        `json:"runLabel,omitempty"`
	GitCommit         string        `json:"gitCommit,omitempty"`
	GitBranch         string        `json:"gitBranch,omitempty"`
	URL               string        `json:"url,omitempty"`
	ForegroundApp     string                  `json:"foregroundApp,omitempty"`
	InstalledUserApps *[]string               `json:"installedUserApps,omitempty"`
	AppBuilds         map[string]AppBuildInfo `json:"appBuilds,omitempty"`
	AutoScreenshots   string                  `json:"autoScreenshots,omitempty"`
	NetworkProxy      bool          `json:"networkProxy,omitempty"`
	NetworkProxyAddr  string        `json:"networkProxyAddr,omitempty"`
	PoolHit           bool          `json:"poolHit"`
}

type NormalizedRect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

type InteractionGeometry struct {
	Kind       string          `json:"kind"`
	X          *float64        `json:"x,omitempty"`
	Y          *float64        `json:"y,omitempty"`
	X2         *float64        `json:"x2,omitempty"`
	Y2         *float64        `json:"y2,omitempty"`
	Rect       *NormalizedRect `json:"rect,omitempty"`
	Ref        string          `json:"ref,omitempty"`
	Label      string          `json:"label,omitempty"`
	Text       string          `json:"text,omitempty"`
	Direction  string          `json:"direction,omitempty"`
	DurationMs *int64          `json:"durationMs,omitempty"`
	Changed    *bool           `json:"changed,omitempty"`
}

type InteractionEvent struct {
	Type     string               `json:"type"`
	Ts       int64                `json:"ts"`
	Action   string               `json:"action"`
	Summary  string               `json:"summary"`
	Geometry *InteractionGeometry `json:"geometry,omitempty"`
	Actor    string               `json:"actor,omitempty"`
	// ActorID is the viewer client id for human input, so a browser can skip replaying its own gestures.
	ActorID string `json:"actorId,omitempty"`
}

type ActivityEntry struct {
	ID           string               `json:"id"`
	SessionID    string               `json:"sessionId"`
	At           int64                `json:"at"`
	Kind         string               `json:"kind"`
	Command      string               `json:"command"`
	Ref          string               `json:"ref,omitempty"`
	Args         string               `json:"args,omitempty"`
	Detail       string               `json:"detail"`
	Status       string               `json:"status"`
	DurationMs   *int64               `json:"durationMs"`
	Error        string               `json:"error,omitempty"`
	Retry        string               `json:"retry,omitempty"`
	ScreenshotID string               `json:"screenshotId,omitempty"`
	Changed      *bool                `json:"changed,omitempty"`
	Geometry     *InteractionGeometry `json:"geometry,omitempty"`
	Actor        string               `json:"actor,omitempty"`
	// ActorLabel / ActorID identify which viewer (browser) a human action came from.
	ActorLabel string `json:"actorLabel,omitempty"`
	ActorID    string `json:"actorId,omitempty"`
}

type DeviceAppState struct {
	ForegroundApp     string
	HasForegroundApp  bool
	InstalledUserApps []string
	HasInstalledApps  bool
	AppCatalog        []ParsedIosAppEntry
}

type Screenshot struct {
	ID        string `json:"id"`
	SessionID string `json:"sessionId"`
	Name      string `json:"name"`
	At        int64  `json:"at"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	URL       string `json:"url,omitempty"`
}

type SessionLogs struct {
	Lines     []string `json:"lines"`
	UpdatedAt int64    `json:"updatedAt"`
}

type DeviceLogEntry struct {
	Ts      string `json:"ts"`
	Level   string `json:"level"`
	Tag     string `json:"tag"`
	Message string `json:"message"`
}

type InstallAppResult struct {
	OK       bool   `json:"ok"`
	BundleID string `json:"bundleId,omitempty"`
	Cached   bool   `json:"cached,omitempty"`
}

type AxElementFrame struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

type AxElement struct {
	Ref        string         `json:"ref"`
	Role       string         `json:"role"`
	Label      string         `json:"label"`
	Value      string         `json:"value"`
	Frame      AxElementFrame `json:"frame"`
	Enabled    bool           `json:"enabled"`
	Selected   bool           `json:"selected,omitempty"`
	Subrole    string         `json:"subrole,omitempty"`
	Identifier string         `json:"identifier,omitempty"`
	Hint       string         `json:"hint,omitempty"`
	Traits     uint64         `json:"traits,omitempty"`
	// Android-only interaction flags surfaced from the UiAutomation dump.
	Clickable  bool `json:"clickable,omitempty"`
	Focused    bool `json:"focused,omitempty"`
	Scrollable bool `json:"scrollable,omitempty"`
	Checkable  bool `json:"checkable,omitempty"`
}

type AxElementChange struct {
	Before AxElement `json:"before"`
	After  AxElement `json:"after"`
}

type AxSnapshotDiff struct {
	Added   []AxElement       `json:"added"`
	Removed []AxElement       `json:"removed"`
	Changed []AxElementChange `json:"changed"`
}

type AxSnapshotResult struct {
	OK            bool        `json:"ok"`
	ElapsedMs     float64     `json:"elapsedMs"`
	Elements      []AxElement `json:"elements"`
	RootPid       int         `json:"rootPid,omitempty"`
	IsSpringBoard bool        `json:"isSpringBoard,omitempty"`
}

type AxWaitResult struct {
	OK        bool        `json:"ok"`
	Matched   bool        `json:"matched"`
	ElapsedMs float64     `json:"elapsedMs"`
	Elements  []AxElement `json:"elements"`
	Element   *AxElement  `json:"element,omitempty"`
}

type RecordingMarker struct {
	T          float64              `json:"t"`
	Kind       string               `json:"kind"`
	Label      string               `json:"label"`
	OK         bool                 `json:"ok"`
	DurationMs *int64               `json:"durationMs,omitempty"`
	Error      string               `json:"error,omitempty"`
	Artifact   string               `json:"artifact,omitempty"`
	Geometry   *InteractionGeometry `json:"geometry,omitempty"`
	Actor      string               `json:"actor,omitempty"`
}

type RecordingStorageMeta struct {
	Provider   string   `json:"provider"`
	Bucket     string   `json:"bucket"`
	Prefix     string   `json:"prefix"`
	UploadedAt string   `json:"uploadedAt"`
	Files      []string `json:"files"`
}

type RecordingMeta struct {
	ID             string                `json:"id"`
	SessionID      string                `json:"sessionId"`
	Name           string                `json:"name"`
	RunLabel       string                `json:"runLabel,omitempty"`
	Platform       string                `json:"platform"`
	Device         string                `json:"device"`
	Agent          string                `json:"agent,omitempty"`
	GitCommit      string                `json:"gitCommit,omitempty"`
	GitBranch      string                `json:"gitBranch,omitempty"`
	URL            string                `json:"url,omitempty"`
	RecordedAt     string                `json:"recordedAt"`
	DurationSec    float64               `json:"durationSec"`
	ExpiresAt      *string               `json:"expiresAt"`
	MarkerCount    int                   `json:"markerCount"`
	HasVideo       bool                  `json:"hasVideo"`
	HasThumbnail   bool                  `json:"hasThumbnail"`
	VideoError     string                `json:"videoError,omitempty"`
	VideoDeletedAt string                `json:"videoDeletedAt,omitempty"`
	Storage        *RecordingStorageMeta `json:"storage,omitempty"`
	StorageState   string                `json:"storageState,omitempty"`
	StorageError   string                `json:"storageError,omitempty"`
	UploadError    string                `json:"uploadError,omitempty"`
	ActionCount    *int                  `json:"actionCount,omitempty"`
	ErrorCount     *int                  `json:"errorCount,omitempty"`
	CrashCount     *int                  `json:"crashCount,omitempty"`
	ViewURL        string                `json:"viewUrl,omitempty"`
}

type HostEvent struct {
	Type       string         `json:"type"`
	Session    *Session       `json:"session,omitempty"`
	ID         string         `json:"id,omitempty"`
	Entry      *ActivityEntry `json:"entry,omitempty"`
	Screenshot *Screenshot    `json:"screenshot,omitempty"`
}
