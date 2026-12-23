package client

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

type Health struct {
	Host              string                    `json:"host"`
	Status            string                    `json:"status"`
	Version           string                    `json:"version"`
	APIVersion        int                       `json:"apiVersion"`
	Capabilities      map[string]any            `json:"capabilities"`
	ActiveSessions    *float64                  `json:"activeSessions"`
	MaxSessions       *float64                  `json:"maxSessions"`
	WarmSims          []WarmSimInfo             `json:"warmSims,omitempty"`
	PersistedSessions []PersistedSessionSummary `json:"persistedSessions,omitempty"`
	SavedStates       []string                  `json:"savedStates,omitempty"`
}

type DeviceTemplate struct {
	ID            string   `json:"id"`
	Platform      string   `json:"platform"`
	Name          string   `json:"name"`
	Label         string   `json:"label,omitempty"`
	Runtime       string   `json:"runtime"`
	Resolution    string   `json:"resolution"`
	Warm          float64  `json:"warm"`
	Booting       float64  `json:"booting"`
	BootEtaSec    *float64 `json:"bootEtaSec"`
	InstalledApps []string `json:"installedApps,omitempty"`
}

type SessionDevice struct {
	TemplateID string `json:"templateId"`
	Name       string `json:"name"`
	Runtime    string `json:"runtime"`
	Resolution string `json:"resolution"`
	UDID       string `json:"udid"`
}

type AppBuildInfo struct {
	URL          string `json:"buildUrl,omitempty"`
	ID           string `json:"easBuildId,omitempty"`
	GitCommit    string `json:"gitCommit,omitempty"`
	AppVersion   string `json:"appVersion,omitempty"`
	BuildVersion string `json:"appBuildVersion,omitempty"`
	Profile      string `json:"profile,omitempty"`
	Channel      string `json:"channel,omitempty"`
}

type Session struct {
	ID                string                  `json:"id"`
	Name              *string                 `json:"name"`
	Platform          string                  `json:"platform"`
	Status            string                  `json:"status"`
	Device            *SessionDevice          `json:"device"`
	CreatedBy         string                  `json:"createdBy"`
	StartedAt         *float64                `json:"startedAt"`
	EndedAt           *float64                `json:"endedAt"`
	EndedBy           string                  `json:"endedBy"`
	LastActivityAt    *float64                `json:"lastActivityAt"`
	IdleTimeoutSec    *float64                `json:"idleTimeoutSec"`
	LastCommand       *string                 `json:"lastCommand"`
	FailedCommands    int                     `json:"failedCommands"`
	Artifacts         int                     `json:"artifacts"`
	ViewerURL         string                  `json:"viewerUrl"`
	ViewURL           string                  `json:"viewUrl"`
	ForegroundApp     string                  `json:"foregroundApp"`
	InstalledUserApps []string                `json:"installedUserApps"`
	AppBuilds         map[string]AppBuildInfo `json:"appBuilds,omitempty"`
	AutoScreenshots   string                  `json:"autoScreenshots,omitempty"`
	Persist           bool                    `json:"persist,omitempty"`
	Resumed           bool                    `json:"resumed,omitempty"`
	RunLabel          string                  `json:"runLabel,omitempty"`
	PoolHit           bool                    `json:"poolHit"`
}

type AxFrame struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

type AxElement struct {
	Ref        string  `json:"ref"`
	Role       string  `json:"role"`
	Label      string  `json:"label"`
	Value      string  `json:"value"`
	Frame      AxFrame `json:"frame"`
	Enabled    bool    `json:"enabled"`
	Subrole    string  `json:"subrole,omitempty"`
	Identifier string  `json:"identifier,omitempty"`
}

type Snapshot struct {
	OK                *bool       `json:"ok,omitempty"`
	ElapsedMs         *float64    `json:"elapsedMs"`
	Elements          []AxElement `json:"elements"`
	ForegroundApp     string      `json:"foregroundApp,omitempty"`
	InstalledUserApps []string    `json:"installedUserApps,omitempty"`
	Summary           string      `json:"summary,omitempty"`
}

type AxChange struct {
	Before AxElement `json:"before"`
	After  AxElement `json:"after"`
}

type Diff struct {
	Added   []AxElement `json:"added"`
	Removed []AxElement `json:"removed"`
	Changed []AxChange  `json:"changed"`
}

type WaitResponse struct {
	OK        bool        `json:"ok"`
	Matched   bool        `json:"matched"`
	Idle      bool        `json:"idle,omitempty"`
	ElapsedMs *float64    `json:"elapsedMs"`
	Elements  []AxElement `json:"elements"`
	Element   *AxElement  `json:"element"`
}

type FindResponse struct {
	OK        bool        `json:"ok"`
	Exists    bool        `json:"exists"`
	Count     *int        `json:"count"`
	ElapsedMs *float64    `json:"elapsedMs"`
	Elements  []AxElement `json:"elements"`
}

type DiffResponse struct {
	OK          bool        `json:"ok"`
	HadPrevious bool        `json:"hadPrevious"`
	ElapsedMs   *float64    `json:"elapsedMs"`
	Diff        *Diff       `json:"diff"`
	Elements    []AxElement `json:"elements"`
}

type Screenshot struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type BatchResultItem struct {
	Index     int      `json:"index"`
	Type      string   `json:"type"`
	OK        bool     `json:"ok"`
	ElapsedMs *float64 `json:"elapsedMs"`
	Error     string   `json:"error"`
}

type BatchResponse struct {
	OK            bool              `json:"ok"`
	Results       []BatchResultItem `json:"results"`
	ElapsedMs     *float64          `json:"elapsedMs"`
	StoppedAt     *int              `json:"stoppedAt"`
	ErrorSnapshot *Snapshot         `json:"errorSnapshot,omitempty"`
}

type ActivityGeometry struct {
	Kind      string   `json:"kind"`
	X         *float64 `json:"x"`
	Y         *float64 `json:"y"`
	X2        *float64 `json:"x2"`
	Y2        *float64 `json:"y2"`
	Ref       string   `json:"ref"`
	Label     string   `json:"label"`
	Text      string   `json:"text"`
	Direction string   `json:"direction"`
}

type ActivityEntry struct {
	ID         string            `json:"id"`
	SessionID  string            `json:"sessionId"`
	At         float64           `json:"at"`
	Kind       string            `json:"kind"`
	Command    string            `json:"command"`
	Ref        string            `json:"ref,omitempty"`
	Args       string            `json:"args,omitempty"`
	Detail     string            `json:"detail"`
	Status     string            `json:"status"`
	DurationMs *float64          `json:"durationMs"`
	Error      string            `json:"error,omitempty"`
	Actor      string            `json:"actor,omitempty"`
	ActorLabel string            `json:"actorLabel,omitempty"`
	Geometry   *ActivityGeometry `json:"geometry,omitempty"`
}

type ActivityResponse struct {
	SessionID string          `json:"sessionId"`
	Activity  []ActivityEntry `json:"activity"`
}

type RecordingMeta struct {
	ID             string  `json:"id"`
	SessionID      string  `json:"sessionId"`
	Name           string  `json:"name"`
	RunLabel       string  `json:"runLabel,omitempty"`
	Platform       string  `json:"platform"`
	Device         string  `json:"device"`
	Agent          string  `json:"agent,omitempty"`
	GitCommit      string  `json:"gitCommit,omitempty"`
	GitBranch      string  `json:"gitBranch,omitempty"`
	URL            string  `json:"url,omitempty"`
	RecordedAt     string  `json:"recordedAt"`
	DurationSec    float64 `json:"durationSec"`
	ExpiresAt      *string `json:"expiresAt"`
	MarkerCount    int     `json:"markerCount"`
	HasVideo       bool    `json:"hasVideo"`
	HasThumbnail   bool    `json:"hasThumbnail"`
	VideoError     string  `json:"videoError,omitempty"`
	VideoDeletedAt string  `json:"videoDeletedAt,omitempty"`
	StorageState   string  `json:"storageState,omitempty"`
	StorageError   string  `json:"storageError,omitempty"`
	UploadError    string  `json:"uploadError,omitempty"`
	ActionCount    *int    `json:"actionCount,omitempty"`
	ErrorCount     *int    `json:"errorCount,omitempty"`
	CrashCount     *int    `json:"crashCount,omitempty"`
	ViewURL        string  `json:"viewUrl,omitempty"`
}

type RecordingsResponse struct {
	Recordings []RecordingMeta `json:"recordings"`
}
