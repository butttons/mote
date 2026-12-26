package daemon

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	_ "image/png"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/butttons/mote/apps/cli/internal/daemon/simslim"
)

const (
	maxActivityEvents = 200
	maxScreenshots    = 100
	thumbnailCacheMs  = 5000
)

type SendInputResult struct {
	OK        bool          `json:"ok"`
	SessionID string        `json:"sessionId"`
	Event     ActivityEntry `json:"event"`
}

type OpenAppResult struct {
	OK        bool          `json:"ok"`
	SessionID string        `json:"sessionId"`
	App       string        `json:"app"`
	Event     ActivityEntry `json:"event"`
}

type RecordActivityDraft struct {
	Kind         string
	Command      string
	Ref          string
	Args         string
	Detail       string
	Status       string
	DurationMs   *int64
	Error        string
	ScreenshotID string
	Geometry     *InteractionGeometry
	Actor        string
	ActorLabel   string
	ActorID      string
	At           *int64
}

type InstallAppRequest struct {
	// BuildInfo identifies the EAS build being installed (sent by `mote ensure`), shown in session app details.
	BuildInfo        *AppBuildInfo
	URL              string
	FilePath         string
	Filename         string
	Launch           bool
	GrantPermissions *bool
	HotReload        bool
	Delta            bool
	OnProgress       InstallProgressFunc
}

type StopSessionOptions struct {
	EndedBy string
	Forget  bool
}

type CaptureScreenshotOptions struct {
	Window    bool
	LongPress *ScreenshotLongPressOptions
	// Format is "png" (default) or "jpeg"; Quality is 1-100 for jpeg.
	Format  string
	Quality int
}

type SessionManagerOptions struct {
	Config        *Config
	Driver        *DeviceDriver
	Hub           *EventHub
	Hostname      string
	WarmPool      *WarmPoolManager
	PersistConfig func(HostConfig) error
	CollectVitals func() HostVitals
}

type sessionState struct {
	id                   string
	name                 string
	platform             string
	templateID           string
	templateName         string
	runtime              string
	deviceID             string
	status               string
	createdBy            string
	createdAtMs          int64
	startedAtMs          int64
	endedAtMs            *int64
	endedBy              string
	lastActivityAtMs     int64
	idleTimeoutSec       *int
	lastCommand          *string
	failedCommands       int
	stopping             bool
	recording            bool
	persist              bool
	resumed              bool
	attached             bool
	owned                bool
	recordingResolution  RecordingResolution
	recordingFps         RecordingFps
	autoDismissAlerts    bool
	autoScreenshots      string
	networkProxy         bool
	networkProxyAddr     string
	poolHit              bool
	agent                string
	runLabel             string
	gitCommit            string
	gitBranch            string
	url                  string
	foregroundApp        string
	hasForegroundApp     bool
	installedUserApps    []string
	appBuilds            map[string]AppBuildInfo
	hasInstalledUserApps bool
	appCatalog           []ParsedIosAppEntry
	udid                 string
	serial               string
	cloneName            string
	screenWidth          int
	screenHeight         int
	foldable             bool
	posture              string
	hingeAngle           float64
	hasHinge             bool
	activeDisplay        string
	activeDisplayID      int
	outerResolution      string
	innerResolution      string
	hotReloadPort        int
	hotReloadDir         string
	hotReloadPatchSeq    int
	lastAppDir           string
	lastAppBundleID      string
}

type sessionRecord struct {
	state       sessionState
	events      []ActivityEntry
	screenshots []Screenshot
}

type thumbnailCacheEntry struct {
	buffer       []byte
	capturedAtMs int64
}

type installFlight struct {
	done   chan struct{}
	result InstallAppResult
	err    *ApiError
}

type SessionManager struct {
	config        *Config
	driver        *DeviceDriver
	hub           *EventHub
	hostname      string
	warmPool      *WarmPoolManager
	persistConfig func(HostConfig) error
	collectVitals func() HostVitals

	mu                   sync.Mutex
	records              map[string]*sessionRecord
	activeRecordings     map[string]*ActiveRecording
	networkProxies       map[string]*NetworkMarkerProxy
	thumbnailCache       map[string]thumbnailCacheEntry
	interactionBroadcast func(sessionID string, event InteractionEvent)
	installFlights       map[string]*installFlight
	installJobsMu        sync.Mutex
	installJobs          map[string]*installJobRecord
	tearingDown          map[string]bool
	persistedSessions    map[string]PersistedSession
	teardownWg           sync.WaitGroup
}

func NewSessionManager(options SessionManagerOptions) *SessionManager {
	hostname := strings.TrimSpace(options.Hostname)
	if hostname == "" {
		if h, err := os.Hostname(); err == nil {
			hostname = h
		} else {
			hostname = "mote"
		}
	}
	return &SessionManager{
		config:            options.Config,
		driver:            options.Driver,
		hub:               options.Hub,
		hostname:          hostname,
		warmPool:          options.WarmPool,
		persistConfig:     options.PersistConfig,
		collectVitals:     options.CollectVitals,
		records:           map[string]*sessionRecord{},
		activeRecordings:  map[string]*ActiveRecording{},
		networkProxies:    map[string]*NetworkMarkerProxy{},
		thumbnailCache:    map[string]thumbnailCacheEntry{},
		installFlights:    map[string]*installFlight{},
		installJobs:       map[string]*installJobRecord{},
		tearingDown:       map[string]bool{},
		persistedSessions: loadPersistedSessions(options.Config),
	}
}

func nowMillis() int64 { return time.Now().UnixMilli() }

func (s *SessionManager) publish(message HostEvent) {
	if s.hub != nil {
		s.hub.Publish(message)
	}
}

func copyInt64Ptr(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func copyIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func copyStringPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func (s *SessionManager) toPublicSessionLocked(record *sessionRecord) Session {
	state := record.state
	deviceUDID := state.udid
	if deviceUDID == "" {
		deviceUDID = state.serial
	}
	if deviceUDID == "" {
		deviceUDID = state.deviceID
	}
	device := SessionDevice{
		TemplateID: state.templateID,
		Name:       state.templateName,
		Runtime:    state.runtime,
		Resolution: fmt.Sprintf("%d×%d", state.screenWidth, state.screenHeight),
		UDID:       deviceUDID,
	}
	if state.foldable || IsFoldableIosDevice(state.templateName) {
		device.Foldable = true
		device.Posture = state.posture
		if state.hasHinge {
			angle := state.hingeAngle
			device.HingeAngle = &angle
		}
		device.ActiveDisplay = state.activeDisplay
		device.DisplayID = state.activeDisplayID
		if state.outerResolution != "" {
			device.OuterResolution = state.outerResolution
		} else {
			device.OuterResolution = iPhoneDuoSpec.OuterResolution
		}
		if state.innerResolution != "" {
			device.InnerResolution = state.innerResolution
		} else {
			device.InnerResolution = iPhoneDuoSpec.InnerResolution
		}
	}
	session := Session{
		ID:               state.id,
		Name:             state.name,
		Platform:         state.platform,
		Status:           state.status,
		Device:           device,
		CreatedBy:        state.createdBy,
		StartedAt:        state.startedAtMs,
		EndedAt:          copyInt64Ptr(state.endedAtMs),
		EndedBy:          state.endedBy,
		LastActivityAt:   state.lastActivityAtMs,
		IdleTimeoutSec:   copyIntPtr(state.idleTimeoutSec),
		LastCommand:      copyStringPtr(state.lastCommand),
		FailedCommands:   state.failedCommands,
		Artifacts:        len(record.screenshots),
		Recording:        state.recording,
		Persist:          state.persist,
		Resumed:          state.resumed,
		Attached:         state.attached,
		Owned:            state.owned,
		Agent:            state.agent,
		RunLabel:         state.runLabel,
		GitCommit:        state.gitCommit,
		GitBranch:        state.gitBranch,
		URL:              state.url,
		ForegroundApp:    state.foregroundApp,
		AutoScreenshots:  state.autoScreenshots,
		NetworkProxy:     state.networkProxy,
		NetworkProxyAddr: state.networkProxyAddr,
		PoolHit:          state.poolHit,
	}
	if state.hasInstalledUserApps {
		slice := append([]string{}, state.installedUserApps...)
		session.InstalledUserApps = &slice
	}
	if len(state.appBuilds) > 0 {
		builds := make(map[string]AppBuildInfo, len(state.appBuilds))
		for k, v := range state.appBuilds {
			builds[k] = v
		}
		session.AppBuilds = builds
	}
	return session
}

func (s *SessionManager) getRecordLocked(id string) *sessionRecord {
	return s.records[id]
}

func (s *SessionManager) appendEntriesLocked(id string, entries ...ActivityEntry) {
	record := s.records[id]
	if record == nil || len(entries) == 0 {
		return
	}
	record.events = append(record.events, entries...)
	if len(record.events) > maxActivityEvents {
		record.events = record.events[len(record.events)-maxActivityEvents:]
	}
}

func createEntry(sessionID string, at int64, draft RecordActivityDraft) ActivityEntry {
	status := draft.Status
	if status == "" {
		status = "ok"
	}
	entry := ActivityEntry{
		ID:           "evt_" + randomHex(6),
		SessionID:    sessionID,
		At:           at,
		Kind:         draft.Kind,
		Command:      draft.Command,
		Ref:          draft.Ref,
		Args:         draft.Args,
		Detail:       draft.Detail,
		Status:       status,
		DurationMs:   copyInt64Ptr(draft.DurationMs),
		Error:        draft.Error,
		ScreenshotID: draft.ScreenshotID,
		Geometry:     draft.Geometry,
		Actor:        draft.Actor,
		ActorLabel:   draft.ActorLabel,
		ActorID:      draft.ActorID,
	}
	return entry
}

func (s *SessionManager) emitInteraction(sessionID, actor, actorID, action, summary string, geometry *InteractionGeometry) {
	if geometry == nil && action != "snapshot" && action != "screenshot" {
		return
	}
	s.mu.Lock()
	broadcaster := s.interactionBroadcast
	s.mu.Unlock()
	if broadcaster == nil {
		return
	}
	func() {
		defer func() { _ = recover() }()
		broadcaster(sessionID, InteractionEvent{
			Type:     "interaction",
			Ts:       nowMillis(),
			Action:   action,
			Summary:  summary,
			Geometry: geometry,
			Actor:    actor,
			ActorID:  actorID,
		})
	}()
}

func (s *SessionManager) SetInteractionBroadcaster(broadcaster func(sessionID string, event InteractionEvent)) {
	s.mu.Lock()
	s.interactionBroadcast = broadcaster
	s.mu.Unlock()
}

func (s *SessionManager) Health() HostHealth {
	s.mu.Lock()
	active := 0
	for _, record := range s.records {
		if record.state.status != "stopped" {
			active++
		}
	}
	maxSessions := s.config.MaxSessions
	capabilities := DefaultCapabilities()
	capabilities.CloudShare = s.config.CloudShareConfigured()
	capabilities.Forward = s.config.ForwardEnabled
	var persistedSummaries []PersistedSessionSummary
	if len(s.persistedSessions) > 0 {
		persistedSummaries = make([]PersistedSessionSummary, 0, len(s.persistedSessions))
		for _, entry := range s.persistedSessions {
			devName := entry.TemplateName
			if devName == "" {
				devName = entry.CloneName
			}
			persistedSummaries = append(persistedSummaries, PersistedSessionSummary{
				Name:       entry.Name,
				Platform:   entry.Platform,
				DeviceName: devName,
				Runtime:    entry.Runtime,
				UpdatedAt:  entry.SavedAt,
			})
		}
		sort.Slice(persistedSummaries, func(i, j int) bool {
			if persistedSummaries[i].Name != persistedSummaries[j].Name {
				return persistedSummaries[i].Name < persistedSummaries[j].Name
			}
			return persistedSummaries[i].Platform < persistedSummaries[j].Platform
		})
	}
	warmPool := s.warmPool
	s.mu.Unlock()
	ios, android := s.driver.PlatformAvailability()
	status := "degraded"
	if ios && android {
		status = "online"
	}
	vitals := s.hostVitals()
	var warmSims []WarmSimInfo
	if warmPool != nil {
		warmSims = warmPool.ListReady()
	}
	var savedStates []string
	if snaps := ListAppStateSnapshots(stateDirForConfig(s.config)); len(snaps) > 0 {
		savedStates = make([]string, 0, len(snaps))
		for _, snap := range snaps {
			savedStates = append(savedStates, snap.Name)
		}
	}
	return HostHealth{
		Host:              s.hostname,
		Status:            status,
		Version:           DefaultVersion,
		APIVersion:        1,
		Capabilities:      capabilities,
		ActiveSessions:    active,
		MaxSessions:       maxSessions,
		Vitals:            &vitals,
		WarmSims:          warmSims,
		PersistedSessions: persistedSummaries,
		SavedStates:       savedStates,
	}
}

func (s *SessionManager) ListTemplates() ([]DeviceTemplate, *ApiError) {
	templates, err := s.driver.ListTemplates()
	if err != nil {
		return nil, NewApiError(500, "DEVICE_DISCOVERY_FAILED", err.Message, nil)
	}
	templates = filterPinnedTemplatesByPlatform(templates, s.config.PinnedDevices)
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := []DeviceTemplate{}
	for _, template := range templates {
		bootingSessions := 0
		for _, record := range s.records {
			if record.state.templateID == template.ID && record.state.status == "booting" {
				bootingSessions++
			}
		}
		poolWarm := 0
		poolBooting := 0
		usePoolWarm := false
		if s.warmPool != nil {
			counts := s.warmPool.CountsForTemplate(template.ID)
			poolWarm = counts.Warm
			poolBooting = counts.Booting
			usePoolWarm = true
		}
		warm := template.Warm
		if usePoolWarm {
			warm = poolWarm
		}
		booting := template.Booting + bootingSessions + poolBooting
		var eta *int
		if warm > 0 {
			zero := 0
			eta = &zero
		} else if template.BootEtaSec != nil {
			value := *template.BootEtaSec
			eta = &value
		}
		var installedApps []string
		if s.warmPool != nil {
			installedApps = s.warmPool.InstalledAppsForTemplate(template.ID)
		}
		rows = append(rows, DeviceTemplate{
			ID:              template.ID,
			Platform:        template.Platform,
			Name:            template.Name,
			Label:           deviceLabelFor(s.config.DeviceLabels, template),
			Runtime:         template.Runtime,
			Resolution:      template.Resolution,
			Foldable:        template.Foldable,
			OuterResolution: template.OuterResolution,
			InnerResolution: template.InnerResolution,
			Warm:            warm,
			Booting:         booting,
			BootEtaSec:      eta,
			InstalledApps:   installedApps,
		})
	}
	return rows, nil
}

func parseResolutionDim(resolution, platform string) (int, int) {
	parts := strings.FieldsFunc(resolution, func(r rune) bool {
		return r == '×' || r == 'x' || r == 'X' || r == '*'
	})
	if len(parts) >= 2 {
		var w, h int
		if _, err := fmt.Sscanf(parts[0], "%d", &w); err == nil {
			if _, err := fmt.Sscanf(parts[1], "%d", &h); err == nil && w > 0 && h > 0 {
				return w, h
			}
		}
	}
	if platform == "ios" {
		return 1179, 2556
	}
	return 1080, 2400
}

func matchesTemplate(template DriverTemplate, query string) bool {
	needle := strings.ToLower(strings.TrimSpace(query))
	for _, value := range []string{template.ID, template.Name, template.UDID, template.AVD} {
		if value != "" && strings.ToLower(value) == needle {
			return true
		}
	}
	return false
}

func pickDefaultTemplate(templates []DriverTemplate, platform string) *DriverTemplate {
	if platform == "ios" {
		for i := range templates {
			if strings.Contains(strings.ToLower(templates[i].Name), "iphone") {
				return &templates[i]
			}
		}
	}
	if len(templates) > 0 {
		return &templates[0]
	}
	return nil
}

func parseOptionalString(body map[string]any, field string) (string, bool, *ApiError) {
	raw, exists := body[field]
	if !exists || raw == nil {
		return "", false, nil
	}
	str, ok := raw.(string)
	if !ok {
		return "", false, NewApiError(400, "INVALID_REQUEST", fmt.Sprintf(`"%s" must be a string when provided.`, field), nil)
	}
	trimmed := strings.TrimSpace(str)
	if trimmed == "" {
		return "", false, nil
	}
	return trimmed, true, nil
}

func (s *SessionManager) CreateSession(raw any) (*Session, *ApiError) {
	body, ok := raw.(map[string]any)
	if !ok {
		return nil, NewApiError(400, "INVALID_REQUEST", "Request body must be a JSON object.", nil)
	}
	if rawAttach, exists := body["attach"]; exists && rawAttach != nil {
		attach, ok := rawAttach.(bool)
		if !ok {
			return nil, NewApiError(400, "INVALID_REQUEST", `"attach" must be a boolean when provided.`, nil)
		}
		if attach {
			return s.createAttachedSession(body)
		}
	}
	platform, _ := body["platform"].(string)
	if platform != "ios" && platform != "android" {
		return nil, NewApiError(400, "INVALID_PLATFORM", `Request body must include "platform": "ios" | "android".`, nil)
	}
	if val, exists := body["templateId"]; exists && val != nil {
		if _, ok := val.(string); !ok {
			return nil, NewApiError(400, "INVALID_DEVICE", `"templateId" must be a string when provided.`, nil)
		}
	}
	if val, exists := body["device"]; exists && val != nil {
		if _, ok := val.(string); !ok {
			return nil, NewApiError(400, "INVALID_DEVICE", `"device" must be a string when provided.`, nil)
		}
	}
	if val, exists := body["name"]; exists && val != nil {
		if _, ok := val.(string); !ok {
			return nil, NewApiError(400, "INVALID_NAME", `"name" must be a string or null when provided.`, nil)
		}
	}
	if val, exists := body["record"]; exists && val != nil {
		if _, ok := val.(bool); !ok {
			return nil, NewApiError(400, "INVALID_REQUEST", `"record" must be a boolean when provided.`, nil)
		}
	}
	if val, exists := body["persist"]; exists && val != nil {
		if _, ok := val.(bool); !ok {
			return nil, NewApiError(400, "INVALID_REQUEST", `"persist" must be a boolean when provided.`, nil)
		}
	}
	persistRequested, _ := body["persist"].(bool)
	if val, exists := body["noPool"]; exists && val != nil {
		if _, ok := val.(bool); !ok {
			return nil, NewApiError(400, "INVALID_REQUEST", `"noPool" must be a boolean when provided.`, nil)
		}
	}
	noPoolRequested, _ := body["noPool"].(bool)
	if val, exists := body["autoDismissAlerts"]; exists && val != nil {
		if _, ok := val.(bool); !ok {
			return nil, NewApiError(400, "INVALID_REQUEST", `"autoDismissAlerts" must be a boolean when provided.`, nil)
		}
	}
	if val, exists := body["networkProxy"]; exists && val != nil {
		if _, ok := val.(bool); !ok {
			return nil, NewApiError(400, "INVALID_REQUEST", `"networkProxy" must be a boolean when provided.`, nil)
		}
	}
	recordRequested := s.config.RecordByDefault
	if val, exists := body["record"]; exists {
		if b, ok := val.(bool); ok {
			recordRequested = b
		}
	}
	vitals := s.hostVitals()
	minFree := s.config.MinFreeDiskBytes
	if minFree > 0 && vitals.DiskFreeBytes > 0 && vitals.DiskFreeBytes < minFree {
		freeGB := float64(vitals.DiskFreeBytes) / float64(BytesPerGB)
		minGB := float64(minFree) / float64(BytesPerGB)
		return nil, NewApiError(503, "host_low_disk", fmt.Sprintf("Host disk space too low (%.1f GB free, minimum %.0f GB required).", freeGB, minGB), map[string]any{
			"diskFreeBytes":    vitals.DiskFreeBytes,
			"minFreeDiskBytes": minFree,
		})
	}
	if vitals.MemoryPressure == "critical" {
		return nil, NewApiError(503, "host_memory_pressure", "Host memory pressure is critical; refusing new session.", map[string]any{
			"memoryPressure": vitals.MemoryPressure,
		})
	}
	if recordRequested && minFree > 0 && vitals.DiskFreeBytes > 0 && vitals.DiskFreeBytes < DefaultRecordDisableDiskGB*BytesPerGB {
		recordRequested = false
	}
	autoDismissAlerts, _ := body["autoDismissAlerts"].(bool)
	networkProxy, _ := body["networkProxy"].(bool)
	agent, _, apiErr := parseOptionalString(body, "agent")
	if apiErr != nil {
		return nil, apiErr
	}
	gitCommit, _, apiErr := parseOptionalString(body, "gitCommit")
	if apiErr != nil {
		return nil, apiErr
	}
	gitBranch, _, apiErr := parseOptionalString(body, "gitBranch")
	if apiErr != nil {
		return nil, apiErr
	}
	runLabel, _, apiErr := parseOptionalString(body, "runLabel")
	if apiErr != nil {
		return nil, apiErr
	}
	if runLabel == "" {
		runLabel, _, apiErr = parseOptionalString(body, "label")
		if apiErr != nil {
			return nil, apiErr
		}
	}
	urlValue, _, apiErr := parseOptionalString(body, "url")
	if apiErr != nil {
		return nil, apiErr
	}
	autoScreenshots, apiErr := parseAutoScreenshots(body)
	if apiErr != nil {
		return nil, apiErr
	}
	var idleTimeoutSec *int
	if val, exists := body["idleTimeoutSec"]; exists {
		if val == nil {
			idleTimeoutSec = nil
		} else if num, ok := numberValue(val); ok && num > 0 {
			sec := int(math.Round(num))
			if sec < 1 {
				sec = 1
			}
			idleTimeoutSec = &sec
		} else {
			return nil, NewApiError(400, "INVALID_IDLE_TIMEOUT", `"idleTimeoutSec" must be a positive number or null.`, nil)
		}
	} else if val, exists := body["idleTimeoutMinutes"]; exists {
		if val == nil {
			idleTimeoutSec = nil
		} else if num, ok := numberValue(val); ok && num > 0 {
			sec := int(math.Round(num * 60))
			if sec < 1 {
				sec = 1
			}
			idleTimeoutSec = &sec
		} else {
			return nil, NewApiError(400, "INVALID_IDLE_TIMEOUT", `"idleTimeoutMinutes" must be a positive number or null.`, nil)
		}
	} else {
		sec := int(math.Round(float64(s.config.DefaultIdleTimeoutSec)))
		if sec < 1 {
			sec = 1
		}
		idleTimeoutSec = &sec
	}
	recordingResolution := s.config.RecordingResolution
	if val, exists := body["recordingResolution"]; exists && val != nil {
		res, ok := IsRecordingResolution(val)
		if !ok {
			return nil, NewApiError(400, "INVALID_REQUEST", `"recordingResolution" must be one of "540p", "720p", "1080p", "original".`, nil)
		}
		recordingResolution = res
	}
	recordingFps := s.config.RecordingFps
	if val, exists := body["recordingFps"]; exists && val != nil {
		fps, ok := IsRecordingFps(val)
		if !ok {
			return nil, NewApiError(400, "INVALID_REQUEST", `"recordingFps" must be one of 24, 30, 60.`, nil)
		}
		recordingFps = fps
	}
	requestedTemplate := ""
	if val, ok := body["templateId"].(string); ok {
		requestedTemplate = strings.TrimSpace(val)
	}
	if requestedTemplate == "" {
		if val, ok := body["device"].(string); ok {
			requestedTemplate = strings.TrimSpace(val)
		}
	}
	requestedRuntime := ""
	if val, ok := body["runtime"].(string); ok {
		requestedRuntime = strings.TrimSpace(val)
	}
	providedName := ""
	if val, ok := body["name"].(string); ok {
		providedName = strings.TrimSpace(val)
	}
	if persistRequested {
		if providedName == "" {
			return nil, NewApiError(400, "INVALID_NAME", `"name" is required when "persist" is true.`, nil)
		}
	}
	createdBy := "local"
	if val, ok := body["createdBy"].(string); ok && strings.TrimSpace(val) != "" {
		createdBy = strings.TrimSpace(val)
	}
	now := nowMillis()
	id := "sess_" + randomHex(6)
	name := providedName
	if name == "" {
		name = platform + "-" + id[len(id)-6:]
	}
	fallbackW, fallbackH := 1179, 2556
	defaultRuntime := "iOS"
	if platform == "android" {
		fallbackW, fallbackH = 1080, 2400
		defaultRuntime = "Android"
	} else if IsFoldableIosDevice(requestedTemplate) {
		fallbackW, fallbackH = iPhoneDuoSpec.OuterWidth, iPhoneDuoSpec.OuterHeight
	}
	s.mu.Lock()
	activeCount := 0
	for _, record := range s.records {
		if record.state.status != "stopped" {
			activeCount++
		}
	}
	if activeCount >= s.config.MaxSessions {
		maxSessions := s.config.MaxSessions
		s.mu.Unlock()
		return nil, NewApiError(409, "MAX_SESSIONS_REACHED", fmt.Sprintf("Maximum active sessions reached (%d). Stop a session or raise MOTE_MAX_SESSIONS.", maxSessions), nil)
	}
	state := sessionState{
		id:                  id,
		name:                name,
		platform:            platform,
		templateID:          requestedTemplate,
		runtime:             defaultRuntime,
		status:              "booting",
		createdBy:           createdBy,
		createdAtMs:         now,
		startedAtMs:         now,
		lastActivityAtMs:    now,
		idleTimeoutSec:      idleTimeoutSec,
		recordingResolution: recordingResolution,
		recordingFps:        recordingFps,
		autoDismissAlerts:   autoDismissAlerts,
		autoScreenshots:     autoScreenshots,
		networkProxy:        networkProxy,
		persist:             persistRequested,
		owned:               true,
		agent:               agent,
		runLabel:            runLabel,
		gitCommit:           gitCommit,
		gitBranch:           gitBranch,
		url:                 urlValue,
		screenWidth:         fallbackW,
		screenHeight:        fallbackH,
		foldable:            platform == "ios" && IsFoldableIosDevice(requestedTemplate),
		outerResolution:     iPhoneDuoSpec.OuterResolution,
		innerResolution:     iPhoneDuoSpec.InnerResolution,
	}
	s.records[id] = &sessionRecord{state: state, events: []ActivityEntry{}, screenshots: []Screenshot{}}
	s.mu.Unlock()

	removeReservation := func() {
		s.mu.Lock()
		delete(s.records, id)
		delete(s.thumbnailCache, id)
		s.mu.Unlock()
	}
	asyncStart, _ := body["async"].(bool)
	failCreate := func(apiErr *ApiError) (*Session, *ApiError) {
		if !asyncStart {
			removeReservation()
			return nil, apiErr
		}
		// The caller already holds this id: keep the record, ended, with the reason in its activity.
		failedAt := nowMillis()
		entry := createEntry(id, failedAt, RecordActivityDraft{
			Kind:    "session",
			Command: "session.failed",
			Detail:  apiErr.Message,
			Status:  "error",
			Actor:   "system",
		})
		s.mu.Lock()
		var failed *Session
		if rec := s.records[id]; rec != nil {
			rec.state.status = "stopped"
			rec.state.endedAtMs = &failedAt
			s.appendEntriesLocked(id, entry)
			pub := s.toPublicSessionLocked(rec)
			failed = &pub
		}
		s.mu.Unlock()
		if failed != nil {
			s.publish(HostEvent{Type: "activity", Entry: &entry})
			s.publish(HostEvent{Type: "session.updated", Session: failed})
		}
		return nil, apiErr
	}
	finish := func() (*Session, *ApiError) {

		var template DriverTemplate
		var info DeviceInstanceInfo
		claimedWarm := false
		resumedPersisted := false
		if persistRequested && platform == "ios" {
			if saved, ok := s.lookupPersistedSession(platform, providedName); ok {
				bootErr := s.driver.BootExistingIosDevice(saved.UDID)
				if bootErr == nil {
					resumedPersisted = true
					template = DriverTemplate{
						ID:         saved.TemplateID,
						Platform:   saved.Platform,
						Name:       saved.TemplateName,
						Runtime:    saved.Runtime,
						Resolution: fmt.Sprintf("%d×%d", saved.ScreenWidth, saved.ScreenHeight),
					}
					info = DeviceInstanceInfo{
						DeviceID:   saved.UDID,
						DeviceName: saved.CloneName,
						UDID:       saved.UDID,
						CloneName:  saved.CloneName,
					}
					s.mu.Lock()
					if record := s.records[id]; record != nil {
						record.state.templateID = saved.TemplateID
						record.state.templateName = saved.TemplateName
						if saved.Runtime != "" {
							record.state.runtime = saved.Runtime
						}
						if saved.ScreenWidth > 0 && saved.ScreenHeight > 0 {
							record.state.screenWidth = saved.ScreenWidth
							record.state.screenHeight = saved.ScreenHeight
						}
					}
					s.mu.Unlock()
				} else if bootErr.Code == "IOS_DEVICE_NOT_FOUND" {
					// Persisted clone was removed outside mote; drop stale metadata and clone fresh.
					s.removePersistedSession(platform, providedName)
				} else {
					return failCreate(NewApiError(502, "DEVICE_START_FAILED", bootErr.Message, map[string]any{
						"platform": platform,
						"udid":     saved.UDID,
						"stderr":   bootErr.Stderr,
					}))
				}
			}
		}
		if persistRequested && platform == "android" {
			if saved, ok := s.lookupPersistedSession(platform, providedName); ok {
				bootInfo, bootErr := s.driver.BootExistingAndroidDevice(saved.CloneName)
				if bootErr == nil {
					resumedPersisted = true
					template = DriverTemplate{
						ID:         saved.TemplateID,
						Platform:   saved.Platform,
						Name:       saved.TemplateName,
						Runtime:    saved.Runtime,
						Resolution: fmt.Sprintf("%d×%d", saved.ScreenWidth, saved.ScreenHeight),
					}
					info = bootInfo
					s.mu.Lock()
					if record := s.records[id]; record != nil {
						record.state.templateID = saved.TemplateID
						record.state.templateName = saved.TemplateName
						if saved.Runtime != "" {
							record.state.runtime = saved.Runtime
						}
						if saved.ScreenWidth > 0 && saved.ScreenHeight > 0 {
							record.state.screenWidth = saved.ScreenWidth
							record.state.screenHeight = saved.ScreenHeight
						}
					}
					s.mu.Unlock()
				} else if bootErr.Code == "ANDROID_DEVICE_NOT_FOUND" {
					// Persisted AVD was removed outside mote; drop stale metadata and clone fresh.
					s.removePersistedSession(platform, providedName)
				} else {
					return failCreate(NewApiError(502, "DEVICE_START_FAILED", bootErr.Message, map[string]any{
						"platform":  platform,
						"cloneName": saved.CloneName,
						"stderr":    bootErr.Stderr,
					}))
				}
			}
		}
		if !resumedPersisted && !noPoolRequested && s.warmPool != nil && platform == "ios" {
			if claimed := s.warmPool.Claim(platform, requestedTemplate, requestedRuntime); claimed != nil {
				claimedWarm = true
				template = claimed.Template
				info = DeviceInstanceInfo{
					DeviceID:   claimed.DeviceID,
					DeviceName: claimed.DeviceName,
					UDID:       claimed.UDID,
					CloneName:  claimed.CloneName,
				}
				w, h := parseResolutionDim(template.Resolution, platform)
				s.mu.Lock()
				if record := s.records[id]; record != nil {
					record.state.templateID = template.ID
					record.state.templateName = template.Name
					if template.Runtime != "" {
						record.state.runtime = template.Runtime
					}
					record.state.screenWidth = w
					record.state.screenHeight = h
					if claimed.AppState != nil {
						if claimed.AppState.HasForegroundApp {
							record.state.foregroundApp = claimed.AppState.ForegroundApp
							record.state.hasForegroundApp = true
						}
						if claimed.AppState.HasInstalledApps {
							record.state.installedUserApps = append([]string{}, claimed.AppState.InstalledUserApps...)
							record.state.hasInstalledUserApps = true
						}
						if len(claimed.AppState.AppCatalog) > 0 {
							record.state.appCatalog = append([]ParsedIosAppEntry{}, claimed.AppState.AppCatalog...)
						}
					}
				}
				s.mu.Unlock()
			}
		}
		if !resumedPersisted && !claimedWarm {
			templates, err := s.driver.ListTemplates()
			if err != nil {
				return failCreate(NewApiError(500, "DEVICE_DISCOVERY_FAILED", err.Message, nil))
			}
			platformTemplates := []DriverTemplate{}
			for _, t := range templates {
				if t.Platform == platform {
					platformTemplates = append(platformTemplates, t)
				}
			}
			platformTemplates = filterPinnedTemplates(platformTemplates, s.config.PinnedDevices)
			matched, resolveErr := resolveTemplate(platformTemplates, platform, requestedTemplate, requestedRuntime, s.config.DeviceLabels)
			if resolveErr != nil {
				return failCreate(resolveErr)
			}
			if matched == nil {
				available := make([]string, 0, len(platformTemplates))
				for _, t := range platformTemplates {
					available = append(available, t.Name)
				}
				if len(platformTemplates) == 0 {
					message := "No iOS simulator templates are available on this host. Install Xcode with an iOS Simulator runtime."
					if platform == "android" {
						message = "No Android AVDs are available on this host. Install the Android SDK and create an AVD."
					}
					return failCreate(NewApiError(409, "NO_DEVICES", message, map[string]any{"platform": platform, "available": available}))
				}
				return failCreate(NewApiError(400, "DEVICE_NOT_FOUND", fmt.Sprintf(`Unknown %s device "%s"%s. Available: %s`, platform, requestedTemplate, runtimeSuffix(requestedRuntime), strings.Join(available, ", ")), map[string]any{"platform": platform, "available": available}))
			}
			template = *matched
			w, h := parseResolutionDim(template.Resolution, platform)
			var updatedPublic *Session
			s.mu.Lock()
			if record := s.records[id]; record != nil {
				record.state.templateID = template.ID
				record.state.templateName = template.Name
				if template.Runtime != "" {
					record.state.runtime = template.Runtime
				}
				record.state.screenWidth = w
				record.state.screenHeight = h
				if template.Foldable || IsFoldableIosDevice(template.Name) {
					record.state.foldable = true
					record.state.outerResolution = iPhoneDuoSpec.OuterResolution
					record.state.innerResolution = iPhoneDuoSpec.InnerResolution
				}
				pub := s.toPublicSessionLocked(record)
				updatedPublic = &pub
			}
			s.mu.Unlock()
			if updatedPublic != nil {
				s.publish(HostEvent{Type: "session.updated", Session: updatedPublic})
			}
			createdInfo, createErr := s.driver.CreateDevice(CreateDeviceParams{
				Platform:    platform,
				Template:    template,
				SessionID:   id,
				SessionName: name,
				Persist:     persistRequested,
			})
			if createErr != nil {
				return failCreate(NewApiError(502, "DEVICE_START_FAILED", createErr.Message, map[string]any{
					"platform": platform,
					"device":   template.Name,
					"stderr":   createErr.Stderr,
				}))
			}
			info = createdInfo
		}
		startedAt := nowMillis()
		w, h := parseResolutionDim(template.Resolution, platform)
		s.mu.Lock()
		record := s.records[id]
		if record == nil {
			s.mu.Unlock()
			return nil, NewApiError(500, "INTERNAL_ERROR", "Session disappeared while starting.", nil)
		}
		record.state.status = "running"
		record.state.poolHit = claimedWarm
		record.state.resumed = resumedPersisted
		record.state.templateID = template.ID
		record.state.templateName = template.Name
		if template.Runtime != "" {
			record.state.runtime = template.Runtime
		}
		record.state.deviceID = info.DeviceID
		record.state.startedAtMs = startedAt
		record.state.lastActivityAtMs = startedAt
		record.state.screenWidth = w
		record.state.screenHeight = h
		if platform == "ios" {
			udid := info.UDID
			if udid == "" {
				udid = info.DeviceID
			}
			record.state.udid = udid
		} else {
			serial := info.Serial
			if serial == "" {
				serial = info.DeviceID
			}
			record.state.serial = serial
		}
		if info.CloneName != "" {
			record.state.cloneName = info.CloneName
		}
		createdCmd := "session.created"
		createdDetail := fmt.Sprintf("Leased %s device %s (%s)", platform, template.Name, info.DeviceID)
		if resumedPersisted {
			createdCmd = "session.resumed"
			createdDetail = fmt.Sprintf("Resumed persisted %s device %s (%s)", platform, template.Name, info.DeviceID)
		}
		createdEntry := createEntry(id, startedAt, RecordActivityDraft{
			Kind:    "session",
			Command: createdCmd,
			Detail:  createdDetail,
			Status:  "ok",
			Actor:   "system",
		})
		startedEntry := createEntry(id, startedAt, RecordActivityDraft{
			Kind:    "session",
			Command: "session.started",
			Detail:  fmt.Sprintf("Session %s is running on %s (%s)", name, template.Name, info.DeviceID),
			Status:  "ok",
			Actor:   "system",
		})
		s.appendEntriesLocked(id, createdEntry, startedEntry)
		s.mu.Unlock()
		s.publish(HostEvent{Type: "activity", Entry: &createdEntry})
		s.publish(HostEvent{Type: "activity", Entry: &startedEntry})

		warmUDID := info.UDID
		if platform == "ios" && warmUDID == "" {
			warmUDID = info.DeviceID
		}
		warmSerial := info.Serial
		if platform == "android" && warmSerial == "" {
			warmSerial = info.DeviceID
		}
		// Start native driver warmup immediately so ios-driver/MoteDriver
		// connects in parallel with InspectAppState and refreshScreenSize.
		s.driver.StartDriverWarmup(platform, warmUDID, warmSerial)
		if platform == "ios" {
			go s.refreshScreenSize(id)
		}
		if recordRequested {
			s.startRecordingForSession(id, claimedWarm)
		}
		if !claimedWarm {
			if appState, stateErr := s.driver.InspectAppState(InspectAppStateParams{
				Platform: platform,
				DeviceID: info.DeviceID,
				UDID:     warmUDID,
				Serial:   warmSerial,
			}); stateErr == nil {
				if appState.HasForegroundApp || appState.HasInstalledApps || len(appState.AppCatalog) > 0 {
					s.mu.Lock()
					if rec := s.records[id]; rec != nil {
						if appState.HasForegroundApp {
							rec.state.foregroundApp = appState.ForegroundApp
							rec.state.hasForegroundApp = true
						}
						if appState.HasInstalledApps {
							rec.state.installedUserApps = append([]string{}, appState.InstalledUserApps...)
							rec.state.hasInstalledUserApps = true
						}
						if len(appState.AppCatalog) > 0 {
							rec.state.appCatalog = append([]ParsedIosAppEntry{}, appState.AppCatalog...)
						}
					}
					s.mu.Unlock()
				}
			}
		}
		s.mu.Lock()
		finalRecord := s.records[id]
		var publicSession Session
		if finalRecord != nil {
			publicSession = s.toPublicSessionLocked(finalRecord)
		}
		s.mu.Unlock()
		if finalRecord == nil {
			return nil, NewApiError(500, "INTERNAL_ERROR", "Session disappeared after starting.", nil)
		}
		s.publish(HostEvent{Type: "session.updated", Session: &publicSession})
		s.publish(HostEvent{Type: "devices.changed"})
		if networkProxy {
			s.startNetworkProxyForSession(id)
			s.mu.Lock()
			if rec := s.records[id]; rec != nil {
				publicSession = s.toPublicSessionLocked(rec)
			}
			s.mu.Unlock()
		}
		return &publicSession, nil
	}
	if asyncStart {
		s.mu.Lock()
		booting := s.toPublicSessionLocked(s.records[id])
		s.mu.Unlock()
		go func() { _, _ = finish() }()
		return &booting, nil
	}
	return finish()
}

func (s *SessionManager) startNetworkProxyForSession(id string) {
	s.mu.Lock()
	if s.records[id] == nil || s.networkProxies[id] != nil {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	proxy := NewNetworkMarkerProxy(func(marker NetworkErrorMarker) {
		duration := marker.DurationMs
		label := fmt.Sprintf("%s %s%s -> %d", marker.Method, marker.Host, marker.Path, marker.Status)
		_, _ = s.RecordActivity(id, RecordActivityDraft{
			Kind:       "network_error",
			Command:    "network-error",
			Args:       marker.Method + " " + marker.Host + marker.Path,
			Detail:     label,
			Status:     "failed",
			DurationMs: &duration,
			Error:      fmt.Sprintf("HTTP %d", marker.Status),
			Actor:      "system",
		})
	})
	if err := proxy.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "[mote] failed to start network marker proxy for session %s: %v\n", id, err)
		return
	}
	s.mu.Lock()
	if s.records[id] == nil || s.networkProxies[id] != nil {
		s.mu.Unlock()
		_ = proxy.Stop()
		return
	}
	s.networkProxies[id] = proxy
	s.records[id].state.networkProxy = true
	s.records[id].state.networkProxyAddr = proxy.Addr()
	public := s.toPublicSessionLocked(s.records[id])
	s.mu.Unlock()
	s.publish(HostEvent{Type: "session.updated", Session: &public})
}

func (s *SessionManager) stopNetworkProxyForSession(id string) {
	s.mu.Lock()
	proxy := s.networkProxies[id]
	delete(s.networkProxies, id)
	if rec := s.records[id]; rec != nil {
		rec.state.networkProxyAddr = ""
	}
	s.mu.Unlock()
	if proxy != nil {
		_ = proxy.Stop()
	}
}

// NetworkProxyAddr returns the active loopback proxy address for a session, if any.
func (s *SessionManager) NetworkProxyAddr(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if proxy := s.networkProxies[id]; proxy != nil {
		return proxy.Addr()
	}
	if rec := s.records[id]; rec != nil {
		return rec.state.networkProxyAddr
	}
	return ""
}

func (s *SessionManager) collectCrashReports(state sessionState) []CrashReport {
	since := time.Time{}
	if state.startedAtMs > 0 {
		since = time.UnixMilli(state.startedAtMs)
	}
	target := state.udid
	if target == "" {
		target = state.serial
	}
	bundleID := strings.TrimSpace(state.foregroundApp)
	if strings.Contains(bundleID, "://") {
		bundleID = ""
	}
	reports, err := CollectCrashReports(context.Background(), state.platform, target, bundleID, since)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[mote] failed to collect crash reports for session %s: %v\n", state.id, err)
		return []CrashReport{}
	}
	if reports == nil {
		reports = []CrashReport{}
	}
	return reports
}

func (s *SessionManager) startRecordingForSession(id string, asyncThumb bool) {
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return
	}
	state := record.state
	config := s.config
	s.mu.Unlock()
	options := StartActiveRecordingOptions{
		RecordingsDir:       config.RecordingsDir,
		ID:                  id,
		SessionID:           id,
		Name:                state.name,
		RunLabel:            state.runLabel,
		Platform:            state.platform,
		Device:              state.templateName,
		Agent:               state.agent,
		GitCommit:           state.gitCommit,
		GitBranch:           state.gitBranch,
		URL:                 state.url,
		RetentionDays:       config.RecordingRetentionDays,
		RecordingResolution: state.recordingResolution,
		RecordingFps:        state.recordingFps,
		Storage:             config.RecordingStorage,
	}
	if options.Device == "" {
		options.Device = state.deviceID
		if options.Device == "" {
			options.Device = state.platform
		}
	}
	active, err := StartActiveRecording(options)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[mote] failed to start recording for session %s: %v\n", id, err)
		return
	}
	captureThumb := func() {
		thumb, thumbErr := s.driver.CaptureScreenshot(CaptureScreenshotParams{
			Platform:   state.platform,
			DeviceID:   state.deviceID,
			UDID:       state.udid,
			Serial:     state.serial,
			DeviceName: state.templateName,
		})
		if thumbErr == nil {
			if err := active.SetThumbnail(thumb); err != nil {
				fmt.Fprintf(os.Stderr, "[mote] failed to save thumbnail for session %s: %v\n", id, err)
			}
		} else {
			fmt.Fprintf(os.Stderr, "[mote] failed to capture thumbnail for session %s: %s\n", id, thumbErr.Message)
		}
	}
	if !asyncThumb {
		captureThumb()
	}
	s.mu.Lock()
	if s.records[id] != nil {
		s.activeRecordings[id] = active
		s.records[id].state.recording = true
	}
	s.mu.Unlock()
	if asyncThumb {
		go captureThumb()
	}
	active.StartVitalsSampler(func() (VitalsSample, bool) {
		samples, apiErr := s.SessionVitals(id)
		if apiErr != nil || len(samples) == 0 {
			return VitalsSample{}, false
		}
		return samples[len(samples)-1], true
	})
}

func (s *SessionManager) finalizeRecordingForSession(id string, state sessionState, precollected ...[]CrashReport) {
	s.mu.Lock()
	active := s.activeRecordings[id]
	delete(s.activeRecordings, id)
	config := s.config
	recordingsDir := config.RecordingsDir
	retention := config.RecordingRetentionDays
	storage := config.RecordingStorage
	s.mu.Unlock()
	if active == nil {
		return
	}
	reports := []CrashReport{}
	if len(precollected) > 0 {
		reports = precollected[0]
	} else {
		reports = s.collectCrashReports(state)
	}
	if err := WriteCrashReports(RecordingDirFor(recordingsDir, id), reports); err != nil {
		fmt.Fprintf(os.Stderr, "[mote] failed to write crash reports for session %s: %v\n", id, err)
	}
	if _, err := active.Finalize(FinalizeRecordingOptions{Name: state.name, RetentionDays: &retention}); err != nil {
		fmt.Fprintf(os.Stderr, "[mote] failed to finalize recording for session %s: %v\n", id, err)
		return
	}
	if storage.IsConfigured() {
		enqueueRecordingUploadTask(recordingsDir, storage, id)
	}
}

func (s *SessionManager) ListSessions() []Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	records := make([]*sessionRecord, 0, len(s.records))
	for _, record := range s.records {
		records = append(records, record)
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].state.createdAtMs > records[j].state.createdAtMs
	})
	out := make([]Session, 0, len(records))
	for _, record := range records {
		out = append(out, s.toPublicSessionLocked(record))
	}
	return out
}

func notFoundSession(id string) *ApiError {
	return NewApiError(404, "SESSION_NOT_FOUND", fmt.Sprintf("Session %s not found.", id), nil)
}

func (s *SessionManager) GetSession(id string) (*Session, *ApiError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record := s.records[id]
	if record == nil {
		return nil, notFoundSession(id)
	}
	session := s.toPublicSessionLocked(record)
	return &session, nil
}

func (s *SessionManager) Activity(id string) ([]ActivityEntry, *ApiError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record := s.records[id]
	if record == nil {
		return nil, notFoundSession(id)
	}
	out := make([]ActivityEntry, len(record.events))
	copy(out, record.events)
	return out, nil
}

func (s *SessionManager) Screenshots(id string) ([]Screenshot, *ApiError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record := s.records[id]
	if record == nil {
		return nil, notFoundSession(id)
	}
	out := make([]Screenshot, len(record.screenshots))
	copy(out, record.screenshots)
	return out, nil
}

func (s *SessionManager) Logs(id string, requestedLines int) (*SessionLogs, *ApiError) {
	return s.LogsWithFilter(id, requestedLines, SessionLogsFilter{})
}

func (s *SessionManager) LogsWithFilter(id string, requestedLines int, filter SessionLogsFilter) (*SessionLogs, *ApiError) {
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	state := record.state
	s.mu.Unlock()
	limit := requestedLines
	if limit < 1 {
		limit = 1
	}
	if limit > 500 {
		limit = 500
	}
	if state.status == "stopped" {
		return &SessionLogs{Lines: []string{}, UpdatedAt: nowMillis()}, nil
	}
	lines, err := s.driver.SessionLogs(SessionLogsParams{
		Platform: state.platform,
		DeviceID: state.deviceID,
		UDID:     state.udid,
		Serial:   state.serial,
		Lines:    limit,
		App:      filter.App,
		Tag:      filter.Tag,
		Grep:     filter.Grep,
	})
	if err != nil {
		lines = []string{}
	}
	if lines == nil {
		lines = []string{}
	}
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	return &SessionLogs{Lines: lines, UpdatedAt: nowMillis()}, nil
}

func (s *SessionManager) hasOtherActiveSessionForDevice(excludeID, platform, deviceID string) bool {
	if deviceID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, rec := range s.records {
		if id == excludeID || rec == nil {
			continue
		}
		if rec.state.status == "stopped" || rec.state.stopping {
			continue
		}
		if rec.state.platform != platform {
			continue
		}
		if rec.state.deviceID == deviceID || rec.state.udid == deviceID || rec.state.serial == deviceID {
			return true
		}
	}
	return false
}

// WaitPendingTeardowns blocks until all asynchronous detach teardown goroutines finish.
func (s *SessionManager) WaitPendingTeardowns() {
	s.teardownWg.Wait()
}

// DetachSession marks an attached session detached/stopped immediately and runs
// driver/channel/recording/proxy teardown asynchronously so detach returns in <20ms.
func (s *SessionManager) DetachSession(id string, options ...StopSessionOptions) (*Session, *ApiError) {
	opts := StopSessionOptions{}
	if len(options) > 0 {
		opts = options[0]
	}
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	if record.state.status == "stopped" {
		session := s.toPublicSessionLocked(record)
		s.mu.Unlock()
		return &session, nil
	}
	if record.state.stopping {
		s.mu.Unlock()
		return nil, NewApiError(409, "SESSION_STOPPING", fmt.Sprintf("Session %s is already stopping.", id), nil)
	}
	state := record.state
	active := s.activeRecordings[id]
	delete(s.activeRecordings, id)
	proxy := s.networkProxies[id]
	delete(s.networkProxies, id)
	s.pruneEndedThumbnailsLocked(id)
	config := s.config
	recordingsDir := config.RecordingsDir
	retention := config.RecordingRetentionDays
	storage := config.RecordingStorage

	keepDevice := state.persist && (state.platform == "ios" || state.platform == "android") && !opts.Forget
	if keepDevice {
		s.upsertPersistedSession(state)
	} else if opts.Forget {
		s.removePersistedSession(state.platform, state.name)
	}

	stoppedAt := nowMillis()
	deviceLabel := state.deviceID
	if deviceLabel == "" {
		deviceLabel = state.templateName
	}
	stoppedDetail := fmt.Sprintf("Released %s device %s", state.platform, deviceLabel)
	if keepDevice {
		stoppedDetail = fmt.Sprintf("Persisted %s device %s (kept for resume)", state.platform, deviceLabel)
	}
	stoppedEntry := createEntry(id, stoppedAt, RecordActivityDraft{
		Kind:    "session",
		Command: "session.stopped",
		Detail:  stoppedDetail,
		Status:  "ok",
		Actor:   "system",
	})
	record.state.status = "stopped"
	record.state.stopping = false
	record.state.recording = false
	record.state.networkProxyAddr = ""
	endedAt := stoppedAt
	record.state.endedAtMs = &endedAt
	if opts.EndedBy != "" {
		record.state.endedBy = opts.EndedBy
	}
	s.appendEntriesLocked(id, stoppedEntry)
	public := s.toPublicSessionLocked(record)
	s.mu.Unlock()

	s.publish(HostEvent{Type: "activity", Entry: &stoppedEntry})
	s.publish(HostEvent{Type: "session.updated", Session: &public})
	s.publish(HostEvent{Type: "devices.changed"})

	s.teardownWg.Add(1)
	go func() {
		defer s.teardownWg.Done()
		var crashReports []CrashReport
		if active != nil {
			crashReports = s.collectCrashReports(state)
		}
		if !s.hasOtherActiveSessionForDevice(id, state.platform, state.deviceID) {
			_ = s.driver.DestroyDevice(DestroyDeviceParams{
				Platform:  state.platform,
				DeviceID:  state.deviceID,
				UDID:      state.udid,
				Serial:    state.serial,
				CloneName: state.cloneName,
				SessionID: state.id,
				Attached:  true,
			})
		}
		if active != nil {
			if err := WriteCrashReports(RecordingDirFor(recordingsDir, id), crashReports); err != nil {
				fmt.Fprintf(os.Stderr, "[mote] failed to write crash reports for session %s: %v\n", id, err)
			}
			if _, err := active.Finalize(FinalizeRecordingOptions{Name: state.name, RetentionDays: &retention}); err != nil {
				fmt.Fprintf(os.Stderr, "[mote] failed to finalize recording for session %s: %v\n", id, err)
			} else if storage.IsConfigured() {
				enqueueRecordingUploadTask(recordingsDir, storage, id)
			}
		}
		if proxy != nil {
			_ = proxy.Stop()
		}
	}()

	return &public, nil
}

func (s *SessionManager) StopSession(id string, options ...StopSessionOptions) (*Session, *ApiError) {
	opts := StopSessionOptions{}
	if len(options) > 0 {
		opts = options[0]
	}
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	if record.state.status == "stopped" {
		session := s.toPublicSessionLocked(record)
		s.mu.Unlock()
		return &session, nil
	}
	if record.state.attached {
		s.mu.Unlock()
		return s.DetachSession(id, options...)
	}
	if record.state.stopping {
		s.mu.Unlock()
		return nil, NewApiError(409, "SESSION_STOPPING", fmt.Sprintf("Session %s is already stopping.", id), nil)
	}
	record.state.stopping = true
	state := record.state
	hasActiveRecording := s.activeRecordings[id] != nil
	s.mu.Unlock()

	crashReports := []CrashReport{}
	if hasActiveRecording {
		crashReports = s.collectCrashReports(state)
	}

	s.finalizeRecordingForSession(id, state, crashReports)
	s.stopNetworkProxyForSession(id)
	cleanupHotReloadSessionDirs(state.hotReloadDir, state.lastAppDir)

	keepDevice := state.persist && (state.platform == "ios" || state.platform == "android") && !opts.Forget
	if keepDevice {
		s.upsertPersistedSession(state)
	} else if opts.Forget {
		s.removePersistedSession(state.platform, state.name)
	}

	stoppedAt := nowMillis()
	deviceLabel := state.deviceID
	if deviceLabel == "" {
		deviceLabel = state.templateName
	}
	stoppedDetail := fmt.Sprintf("Released %s device %s", state.platform, deviceLabel)
	if keepDevice {
		stoppedDetail = fmt.Sprintf("Persisted %s device %s (kept for resume)", state.platform, deviceLabel)
	}
	stoppedEntry := createEntry(id, stoppedAt, RecordActivityDraft{
		Kind:    "session",
		Command: "session.stopped",
		Detail:  stoppedDetail,
		Status:  "ok",
		Actor:   "system",
	})
	s.mu.Lock()
	rec := s.records[id]
	if rec == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	rec.state.status = "stopped"
	rec.state.stopping = false
	rec.state.recording = false
	rec.state.hotReloadPort = 0
	rec.state.hotReloadDir = ""
	rec.state.lastAppDir = ""
	rec.state.lastAppBundleID = ""
	endedAt := stoppedAt
	rec.state.endedAtMs = &endedAt
	if opts.EndedBy != "" {
		rec.state.endedBy = opts.EndedBy
	}
	if s.tearingDown == nil {
		s.tearingDown = map[string]bool{}
	}
	if state.udid != "" {
		s.tearingDown[state.udid] = true
	}
	if state.deviceID != "" {
		s.tearingDown[state.deviceID] = true
	}
	if state.cloneName != "" {
		s.tearingDown[state.cloneName] = true
	}
	s.appendEntriesLocked(id, stoppedEntry)
	public := s.toPublicSessionLocked(rec)
	s.mu.Unlock()
	s.publish(HostEvent{Type: "activity", Entry: &stoppedEntry})
	s.publish(HostEvent{Type: "session.updated", Session: &public})
	s.publish(HostEvent{Type: "devices.changed"})

	s.teardownWg.Add(1)
	go func(st sessionState, keep bool) {
		defer s.teardownWg.Done()
		destroyErr := s.driver.DestroyDevice(DestroyDeviceParams{
			Platform:   st.platform,
			DeviceID:   st.deviceID,
			UDID:       st.udid,
			Serial:     st.serial,
			CloneName:  st.cloneName,
			SessionID:  st.id,
			Attached:   st.attached,
			KeepDevice: keep,
		})
		s.mu.Lock()
		if st.udid != "" {
			delete(s.tearingDown, st.udid)
		}
		if st.deviceID != "" {
			delete(s.tearingDown, st.deviceID)
		}
		if st.cloneName != "" {
			delete(s.tearingDown, st.cloneName)
		}
		s.mu.Unlock()
		if destroyErr != nil {
			atMs := nowMillis()
			errorEntry := createEntry(st.id, atMs, RecordActivityDraft{
				Kind:    "session",
				Command: "session.error",
				Detail:  "Failed to release device: " + destroyErr.Message,
				Status:  "failed",
				Error:   destroyErr.Message,
				Actor:   "system",
			})
			s.mu.Lock()
			if r := s.records[st.id]; r != nil {
				s.appendEntriesLocked(st.id, errorEntry)
			}
			s.mu.Unlock()
			s.publish(HostEvent{Type: "activity", Entry: &errorEntry})
		}
		if s.warmPool != nil && s.ActiveSessionCount() == 0 {
			s.warmPool.Reconcile()
		}
	}(state, keepDevice)

	return &public, nil
}

// UpdateSession updates a session's mutable metadata (name and/or persist).
func (s *SessionManager) UpdateSession(id string, body map[string]any) (*Session, *ApiError) {
	if body == nil {
		return nil, NewApiError(400, "INVALID_REQUEST", "Request body must be a JSON object.", nil)
	}
	rawName, hasName := body["name"]
	rawPersist, hasPersist := body["persist"]
	if !hasName && !hasPersist {
		return nil, NewApiError(400, "INVALID_NAME", `"name" must be a non-empty string.`, nil)
	}
	var nextName string
	if hasName {
		nameString, ok := rawName.(string)
		if !ok || strings.TrimSpace(nameString) == "" {
			return nil, NewApiError(400, "INVALID_NAME", `"name" must be a non-empty string.`, nil)
		}
		nextName = strings.TrimSpace(nameString)
	}
	var nextPersist bool
	if hasPersist {
		value, ok := rawPersist.(bool)
		if !ok {
			return nil, NewApiError(400, "INVALID_REQUEST", `"persist" must be a boolean when provided.`, nil)
		}
		nextPersist = value
	}

	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	if hasPersist && nextPersist && record.state.platform == "android" && record.state.cloneName == "" {
		s.mu.Unlock()
		return nil, NewApiError(400, "INVALID_REQUEST", `Android sessions must be leased with --persist so they boot writable.`, nil)
	}
	prevName := record.state.name
	prevPersist := record.state.persist
	platform := record.state.platform
	if hasName {
		record.state.name = nextName
	}
	if hasPersist {
		record.state.persist = nextPersist
	}
	stateCopy := record.state
	public := s.toPublicSessionLocked(record)
	active := s.activeRecordings[id]
	s.mu.Unlock()

	if hasName && active != nil {
		active.UpdateName(nextName)
	}
	if hasPersist && !nextPersist && prevPersist {
		s.removePersistedSession(platform, prevName)
		if stateCopy.status == "stopped" && (stateCopy.platform == "ios" || stateCopy.platform == "android") {
			go func(st sessionState) {
				_ = s.driver.DestroyDevice(DestroyDeviceParams{
					Platform:  st.platform,
					DeviceID:  st.deviceID,
					UDID:      st.udid,
					CloneName: st.cloneName,
					SessionID: st.id,
				})
			}(stateCopy)
		}
	}
	if hasPersist && nextPersist && stateCopy.status == "stopped" && (stateCopy.platform == "ios" || stateCopy.platform == "android") {
		s.upsertPersistedSession(stateCopy)
	}
	s.publish(HostEvent{Type: "session.updated", Session: &public})
	return &public, nil
}

// ForgetSession stops a session (if still running) and deletes any persisted
// simulator clone saved under its platform + name.
func (s *SessionManager) ForgetSession(id string, options ...StopSessionOptions) (*Session, *ApiError) {
	opts := StopSessionOptions{Forget: true}
	if len(options) > 0 {
		opts.EndedBy = options[0].EndedBy
		opts.Forget = true
	}
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	alreadyStopped := record.state.status == "stopped"
	st := record.state
	s.mu.Unlock()
	if !alreadyStopped {
		return s.StopSession(id, opts)
	}
	if removed, ok := s.removePersistedSession(st.platform, st.name); ok {
		if removed.Platform == "android" && removed.CloneName != "" {
			s.mu.Lock()
			if s.tearingDown == nil {
				s.tearingDown = map[string]bool{}
			}
			s.tearingDown[removed.CloneName] = true
			s.mu.Unlock()
			go func(cloneName string) {
				defer func() {
					s.mu.Lock()
					delete(s.tearingDown, cloneName)
					s.mu.Unlock()
				}()
				_ = s.driver.deleteAndroidAVD(cloneName)
			}(removed.CloneName)
		} else if removed.UDID != "" {
			go func() {
				_ = s.driver.DestroyDevice(DestroyDeviceParams{
					Platform:  removed.Platform,
					DeviceID:  removed.UDID,
					UDID:      removed.UDID,
					CloneName: removed.CloneName,
					SessionID: id,
				})
			}()
		}
	}
	s.mu.Lock()
	rec := s.records[id]
	if rec == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	rec.state.persist = false
	public := s.toPublicSessionLocked(rec)
	s.mu.Unlock()
	s.publish(HostEvent{Type: "session.updated", Session: &public})
	return &public, nil
}

func (s *SessionManager) RenameSession(id string, rawName any) (*Session, *ApiError) {
	nameString, ok := rawName.(string)
	if !ok || strings.TrimSpace(nameString) == "" {
		return nil, NewApiError(400, "INVALID_NAME", `"name" must be a non-empty string.`, nil)
	}
	name := strings.TrimSpace(nameString)
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	record.state.name = name
	public := s.toPublicSessionLocked(record)
	active := s.activeRecordings[id]
	s.mu.Unlock()
	if active != nil {
		active.UpdateName(name)
	}
	s.publish(HostEvent{Type: "session.updated", Session: &public})
	return &public, nil
}

func (s *SessionManager) CaptureScreenshot(id string, actor ...string) (*Screenshot, *ApiError) {
	return s.captureScreenshot(id, CaptureScreenshotOptions{}, actor...)
}

func (s *SessionManager) CaptureScreenshotWithOptions(id string, options CaptureScreenshotOptions, actor ...string) (*Screenshot, *ApiError) {
	return s.captureScreenshot(id, options, actor...)
}

func (s *SessionManager) captureScreenshot(id string, options CaptureScreenshotOptions, actor ...string) (*Screenshot, *ApiError) {
	actorName := "agent"
	if len(actor) > 0 && actor[0] != "" {
		actorName = actor[0]
	}
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	if record.state.status != "running" && record.state.status != "idle" {
		status := record.state.status
		s.mu.Unlock()
		return nil, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", id, status), nil)
	}
	state := record.state
	s.mu.Unlock()

	startedAt := nowMillis()
	buffer, captureErr := s.driver.CaptureScreenshot(CaptureScreenshotParams{
		Platform:   state.platform,
		DeviceID:   state.deviceID,
		UDID:       state.udid,
		Serial:     state.serial,
		Window:     options.Window,
		DeviceName: state.templateName,
		LongPress:  options.LongPress,
	})
	durationMs := nowMillis() - startedAt
	if captureErr != nil {
		atMs := nowMillis()
		failedEntry := createEntry(id, atMs, RecordActivityDraft{
			Kind:       "screenshot",
			Command:    "screenshot",
			Detail:     "Screenshot failed: " + captureErr.Message,
			Status:     "failed",
			DurationMs: int64Pointer(durationMs),
			Error:      captureErr.Message,
			Actor:      actorName,
		})
		s.mu.Lock()
		if rec := s.records[id]; rec != nil {
			rec.state.failedCommands++
			rec.state.lastActivityAtMs = atMs
			s.appendEntriesLocked(id, failedEntry)
		}
		var public Session
		active := s.activeRecordings[id]
		if rec := s.records[id]; rec != nil {
			public = s.toPublicSessionLocked(rec)
		}
		s.mu.Unlock()
		if active != nil {
			active.AddMarker(RecordingMarkerDraft{Kind: "screenshot", Label: failedEntry.Detail, OK: false, DurationMs: int64Pointer(durationMs), Error: captureErr.Message, Actor: actorName})
		}
		s.publish(HostEvent{Type: "activity", Entry: &failedEntry})
		s.publish(HostEvent{Type: "session.updated", Session: &public})
		return nil, NewApiError(502, "SCREENSHOT_FAILED", captureErr.Message, map[string]any{"stderr": captureErr.Stderr})
	}
	atMs := nowMillis()
	width, height := state.screenWidth, state.screenHeight
	if len(buffer) >= 24 && string(buffer[:8]) == string(pngSignature) {
		w := int(binary.BigEndian.Uint32(buffer[16:20]))
		h := int(binary.BigEndian.Uint32(buffer[20:24]))
		if w > 0 && h > 0 {
			width, height = w, h
		}
	}
	extension := "png"
	if format, _ := NormalizeScreenshotFormat(options.Format); format == "jpeg" {
		if encoded, encErr := reencodeScreenshotJPEG(buffer, options.Quality); encErr == nil {
			buffer = encoded
			extension = "jpg"
		}
	}
	filename := fmt.Sprintf("%s-%d-%s.%s", id, atMs, randomHex(3), extension)
	config := s.config
	if err := os.MkdirAll(config.ArtifactsDir, 0o755); err != nil {
		return nil, NewApiError(500, "ARTIFACT_WRITE_FAILED", "Failed to save screenshot artifact: "+err.Error(), nil)
	}
	artifactPath := filepath.Join(config.ArtifactsDir, filename)
	if err := os.WriteFile(artifactPath, buffer, 0o644); err != nil {
		return nil, NewApiError(500, "ARTIFACT_WRITE_FAILED", "Failed to save screenshot artifact: "+err.Error(), nil)
	}
	screenshot := Screenshot{
		ID:        "shot_" + randomHex(4),
		SessionID: id,
		Name:      filename,
		At:        atMs,
		Width:     width,
		Height:    height,
		URL:       "/api/artifacts/" + filename,
	}
	shotEntry := createEntry(id, atMs, RecordActivityDraft{
		Kind:         "screenshot",
		Command:      "screenshot",
		Detail:       "Screenshot captured (" + filename + ")",
		Status:       "ok",
		DurationMs:   int64Pointer(durationMs),
		ScreenshotID: screenshot.ID,
		Actor:        actorName,
	})
	s.mu.Lock()
	rec := s.records[id]
	if rec == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	rec.state.lastActivityAtMs = atMs
	s.appendEntriesLocked(id, shotEntry)
	rec.screenshots = append(rec.screenshots, screenshot)
	if len(rec.screenshots) > maxScreenshots {
		rec.screenshots = rec.screenshots[len(rec.screenshots)-maxScreenshots:]
	}
	public := s.toPublicSessionLocked(rec)
	active := s.activeRecordings[id]
	s.mu.Unlock()
	if active != nil {
		active.AddMarker(RecordingMarkerDraft{Kind: "screenshot", Label: shotEntry.Detail, OK: true, DurationMs: int64Pointer(durationMs), Artifact: filename, Actor: actorName})
	}
	s.emitInteraction(id, actorName, "", "screenshot", shotEntry.Detail, nil)
	shotCopy := screenshot
	s.publish(HostEvent{Type: "screenshot", Screenshot: &shotCopy})
	s.publish(HostEvent{Type: "activity", Entry: &shotEntry})
	s.publish(HostEvent{Type: "session.updated", Session: &public})
	return &screenshot, nil
}

func (s *SessionManager) CaptureFrame(id string) ([]byte, *ApiError) {
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	if record.state.status != "running" && record.state.status != "idle" {
		status := record.state.status
		s.mu.Unlock()
		return nil, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", id, status), nil)
	}
	state := record.state
	s.mu.Unlock()
	data, err := s.driver.CaptureScreenshot(CaptureScreenshotParams{
		Platform:   state.platform,
		DeviceID:   state.deviceID,
		UDID:       state.udid,
		Serial:     state.serial,
		DeviceName: state.templateName,
	})
	if err != nil {
		return nil, NewApiError(502, "SCREENSHOT_FAILED", err.Message, map[string]any{"stderr": err.Stderr})
	}
	return data, nil
}

// maxEndedThumbnails caps how many ended sessions keep their last live frame in memory.
const maxEndedThumbnails = 24

// pruneEndedThumbnailsLocked drops the oldest ended-session thumbnails beyond the cap; `stopping` counts as ended.
func (s *SessionManager) pruneEndedThumbnailsLocked(stopping string) {
	type endedThumb struct {
		id string
		at int64
	}
	ended := []endedThumb{}
	for id, entry := range s.thumbnailCache {
		rec := s.records[id]
		if id == stopping || rec == nil || (rec.state.status != "running" && rec.state.status != "idle") {
			ended = append(ended, endedThumb{id, entry.capturedAtMs})
		}
	}
	if len(ended) <= maxEndedThumbnails {
		return
	}
	sort.Slice(ended, func(i, j int) bool { return ended[i].at > ended[j].at })
	for _, e := range ended[maxEndedThumbnails:] {
		delete(s.thumbnailCache, e.id)
	}
}

func (s *SessionManager) SessionThumbnail(id string) ([]byte, *ApiError) {
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	if record.state.status != "running" && record.state.status != "idle" {
		// Ended: serve the last live frame, else the recording's thumbnail.
		status := record.state.status
		cached, ok := s.thumbnailCache[id]
		recordingsDir := s.config.RecordingsDir
		s.mu.Unlock()
		if ok {
			return append([]byte{}, cached.buffer...), nil
		}
		if data, err := os.ReadFile(RecordingFilePath(recordingsDir, id, RecordingThumbFile)); err == nil && len(data) > 0 {
			return data, nil
		}
		return nil, NewApiError(404, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", id, status), nil)
	}
	now := nowMillis()
	if cached, ok := s.thumbnailCache[id]; ok && now-cached.capturedAtMs < thumbnailCacheMs {
		data := append([]byte{}, cached.buffer...)
		s.mu.Unlock()
		return data, nil
	}
	state := record.state
	s.mu.Unlock()
	data, err := s.driver.CaptureScreenshot(CaptureScreenshotParams{
		Platform:   state.platform,
		DeviceID:   state.deviceID,
		UDID:       state.udid,
		Serial:     state.serial,
		DeviceName: state.templateName,
	})
	if err != nil {
		return nil, NewApiError(502, "SCREENSHOT_FAILED", err.Message, map[string]any{"stderr": err.Stderr})
	}
	s.mu.Lock()
	s.thumbnailCache[id] = thumbnailCacheEntry{buffer: append([]byte{}, data...), capturedAtMs: nowMillis()}
	s.mu.Unlock()
	return data, nil
}

func (s *SessionManager) SendInput(id string, raw any, actor ...string) (*SendInputResult, *ApiError) {
	actorName := "agent"
	if len(actor) > 0 && actor[0] != "" {
		actorName = actor[0]
	}
	// Optional viewer identity for human input: actor[1] = label, actor[2] = client id.
	actorLabel, actorID := "", ""
	if len(actor) > 1 {
		actorLabel = actor[1]
	}
	if len(actor) > 2 {
		actorID = actor[2]
	}
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	if record.state.status != "running" && record.state.status != "idle" {
		status := record.state.status
		s.mu.Unlock()
		return nil, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", id, status), nil)
	}
	state := record.state
	s.mu.Unlock()

	parsed, normErr := NormalizeInput(raw, state.screenWidth, state.screenHeight, state.platform, state.templateName)
	if normErr != nil {
		return nil, normErr
	}
	startedAt := nowMillis()
	driverErr := s.driver.SendInput(SendInputParams{
		Platform:  state.platform,
		DeviceID:  state.deviceID,
		UDID:      state.udid,
		Serial:    state.serial,
		SessionID: state.id,
		Input:     parsed.Input,
	})
	durationMs := nowMillis() - startedAt
	atMs := nowMillis()
	if driverErr != nil {
		failedEntry := createEntry(id, atMs, RecordActivityDraft{
			Kind:       parsed.Kind,
			Command:    parsed.Command,
			Args:       parsed.Args,
			Detail:     parsed.Detail,
			Status:     "failed",
			DurationMs: int64Pointer(durationMs),
			Error:      driverErr.Message,
			Geometry:   parsed.Geometry,
			Actor:      actorName,
			ActorLabel: actorLabel,
			ActorID:    actorID,
		})
		s.mu.Lock()
		if rec := s.records[id]; rec != nil {
			rec.state.lastActivityAtMs = atMs
			rec.state.failedCommands++
			s.appendEntriesLocked(id, failedEntry)
		}
		active := s.activeRecordings[id]
		var public Session
		if rec := s.records[id]; rec != nil {
			public = s.toPublicSessionLocked(rec)
		}
		s.mu.Unlock()
		if active != nil {
			active.AddMarker(RecordingMarkerDraft{Kind: parsed.Kind, Label: parsed.Detail, OK: false, DurationMs: int64Pointer(durationMs), Error: driverErr.Message, Geometry: parsed.Geometry, Actor: actorName})
		}
		s.emitInteraction(id, actorName, actorID, parsed.Command, parsed.Detail, parsed.Geometry)
		s.publish(HostEvent{Type: "activity", Entry: &failedEntry})
		s.publish(HostEvent{Type: "session.updated", Session: &public})
		return nil, NewApiError(502, "INPUT_FAILED", driverErr.Message, map[string]any{"inputType": parsed.Input.Type, "stderr": driverErr.Stderr})
	}
	entry := createEntry(id, atMs, RecordActivityDraft{
		Kind:       parsed.Kind,
		Command:    parsed.Command,
		Args:       parsed.Args,
		Detail:     parsed.Detail,
		Status:     "ok",
		DurationMs: int64Pointer(durationMs),
		Geometry:   parsed.Geometry,
		Actor:      actorName,
		ActorLabel: actorLabel,
		ActorID:    actorID,
	})
	s.mu.Lock()
	rec := s.records[id]
	if rec == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	rec.state.lastActivityAtMs = atMs
	command := parsed.Detail
	rec.state.lastCommand = &command
	s.appendEntriesLocked(id, entry)
	public := s.toPublicSessionLocked(rec)
	active := s.activeRecordings[id]
	s.mu.Unlock()
	if active != nil {
		active.AddMarker(RecordingMarkerDraft{Kind: parsed.Kind, Label: parsed.Detail, OK: true, DurationMs: int64Pointer(durationMs), Geometry: parsed.Geometry, Actor: actorName, At: &startedAt})
	}
	s.emitInteraction(id, actorName, actorID, parsed.Command, parsed.Detail, parsed.Geometry)
	s.publish(HostEvent{Type: "activity", Entry: &entry})
	s.publish(HostEvent{Type: "session.updated", Session: &public})
	return &SendInputResult{OK: true, SessionID: id, Event: entry}, nil
}

func (s *SessionManager) RecordActivity(id string, draft RecordActivityDraft) (*ActivityEntry, *ApiError) {
	atMs := nowMillis()
	if draft.At != nil {
		atMs = *draft.At
	}
	actor := draft.Actor
	if actor == "" {
		actor = "agent"
	}
	draft.Actor = actor
	entry := createEntry(id, atMs, draft)
	s.mu.Lock()
	rec := s.records[id]
	if rec == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	rec.state.lastActivityAtMs = atMs
	if entry.Status == "ok" {
		detail := entry.Detail
		rec.state.lastCommand = &detail
	} else {
		rec.state.failedCommands++
	}
	s.appendEntriesLocked(id, entry)
	public := s.toPublicSessionLocked(rec)
	active := s.activeRecordings[id]
	s.mu.Unlock()
	if active != nil {
		markerDraft := RecordingMarkerDraft{
			Kind:       draft.Kind,
			Label:      draft.Detail,
			OK:         entry.Status == "ok",
			DurationMs: draft.DurationMs,
			Error:      draft.Error,
			Geometry:   draft.Geometry,
			Actor:      actor,
		}
		if draft.At != nil {
			markerDraft.At = &atMs
		}
		active.AddMarker(markerDraft)
	}
	s.emitInteraction(id, actor, draft.ActorID, draft.Command, draft.Detail, draft.Geometry)
	s.publish(HostEvent{Type: "activity", Entry: &entry})
	s.publish(HostEvent{Type: "session.updated", Session: &public})
	return &entry, nil
}

type OpenAppOptions struct {
	ForceStop bool
	HotReload bool
}

// SetForegroundApp updates the cached foreground app for a session (or clears
// it when app is empty, e.g. after pressing Home or opening a deep link).
func (s *SessionManager) SetForegroundApp(id, app string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.records[id]
	if rec == nil {
		return
	}
	trimmed := strings.TrimSpace(app)
	rec.state.foregroundApp = trimmed
	rec.state.hasForegroundApp = trimmed != ""
}

func (s *SessionManager) OpenApp(id string, rawApp any, actor ...string) (*OpenAppResult, *ApiError) {
	return s.OpenAppWithOptions(id, rawApp, OpenAppOptions{}, actor...)
}

func (s *SessionManager) OpenAppWithOptions(id string, rawApp any, opts OpenAppOptions, actor ...string) (*OpenAppResult, *ApiError) {
	actorName := "agent"
	if len(actor) > 0 && actor[0] != "" {
		actorName = actor[0]
	}
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	if record.state.status != "running" && record.state.status != "idle" {
		status := record.state.status
		s.mu.Unlock()
		return nil, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", id, status), nil)
	}
	state := record.state
	s.mu.Unlock()
	appString, ok := rawApp.(string)
	if !ok || strings.TrimSpace(appString) == "" {
		return nil, NewApiError(400, "INVALID_REQUEST", `"app" must be a non-empty bundle ID or deep-link URL string.`, nil)
	}
	app := strings.TrimSpace(appString)
	var hotReloadDylib string
	var hotReloadPort int
	if opts.HotReload && state.platform == "ios" && !deepLinkRegex.MatchString(app) {
		var hrErr *ApiError
		hotReloadDylib, hotReloadPort, hrErr = s.PrepareHotReloadLaunch(id)
		if hrErr != nil {
			return nil, hrErr
		}
	}
	startedAt := nowMillis()
	driverErr := s.driver.OpenApp(OpenAppParams{
		Platform:       state.platform,
		DeviceID:       state.deviceID,
		UDID:           state.udid,
		Serial:         state.serial,
		App:            app,
		ForceStop:      opts.ForceStop,
		HotReloadDylib: hotReloadDylib,
		HotReloadPort:  hotReloadPort,
	})
	durationMs := nowMillis() - startedAt
	durationPtr := durationMs
	if driverErr != nil {
		_, _ = s.RecordActivity(id, RecordActivityDraft{
			Kind:       "open",
			Command:    "open",
			Args:       app,
			Detail:     "open " + app,
			Status:     "failed",
			DurationMs: &durationPtr,
			Error:      driverErr.Message,
			Geometry:   &InteractionGeometry{Kind: "open", Label: app, DurationMs: &durationPtr},
			Actor:      actorName,
		})
		return nil, NewApiError(502, "OPEN_FAILED", driverErr.Message, map[string]any{"app": app, "stderr": driverErr.Stderr})
	}
	s.mu.Lock()
	if rec := s.records[id]; rec != nil {
		if deepLinkRegex.MatchString(app) {
			rec.state.foregroundApp = ""
			rec.state.hasForegroundApp = false
		} else {
			rec.state.foregroundApp = app
			rec.state.hasForegroundApp = true
		}
	}
	s.mu.Unlock()
	event, recErr := s.RecordActivity(id, RecordActivityDraft{
		Kind:       "open",
		Command:    "open",
		Args:       app,
		Detail:     "open " + app,
		Status:     "ok",
		DurationMs: &durationPtr,
		Geometry:   &InteractionGeometry{Kind: "open", Label: app, DurationMs: &durationPtr},
		Actor:      actorName,
	})
	if recErr != nil {
		return nil, recErr
	}
	return &OpenAppResult{OK: true, SessionID: id, App: app, Event: *event}, nil
}

func parseAutoScreenshots(body map[string]any) (string, *ApiError) {
	mode := AutoScreenshotsOnError
	if raw, exists := body["autoScreenshots"]; exists && raw != nil {
		value, ok := raw.(string)
		if !ok {
			return "", NewApiError(400, "INVALID_REQUEST", `"autoScreenshots" must be one of "off", "on-error", "on-action".`, nil)
		}
		normalized := strings.ToLower(strings.TrimSpace(value))
		switch normalized {
		case "", AutoScreenshotsOff, AutoScreenshotsOnError, AutoScreenshotsOnAction:
			if normalized != "" {
				mode = normalized
			}
		default:
			return "", NewApiError(400, "INVALID_REQUEST", `"autoScreenshots" must be one of "off", "on-error", "on-action".`, nil)
		}
	}
	return mode, nil
}

func (s *SessionManager) AutoScreenshotsMode(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	record := s.records[id]
	if record == nil {
		return AutoScreenshotsOff
	}
	mode := record.state.autoScreenshots
	if mode == "" {
		mode = AutoScreenshotsOnError
	}
	return mode
}

func (s *SessionManager) ClearAppData(id, app string, actor ...string) (map[string]any, *ApiError) {
	actorName := "agent"
	if len(actor) > 0 && actor[0] != "" {
		actorName = actor[0]
	}
	app = strings.TrimSpace(app)
	if app == "" {
		return nil, NewApiError(400, "INVALID_REQUEST", `"app" must be a non-empty string.`, nil)
	}
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	if record.state.status != "running" && record.state.status != "idle" {
		status := record.state.status
		s.mu.Unlock()
		return nil, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", id, status), nil)
	}
	state := record.state
	s.mu.Unlock()
	startedAt := nowMillis()
	driverErr := s.driver.ClearAppData(ClearAppDataParams{Platform: state.platform, DeviceID: state.deviceID, UDID: state.udid, Serial: state.serial, App: app})
	duration := nowMillis() - startedAt
	status := "ok"
	errText := ""
	if driverErr != nil {
		status = "failed"
		errText = driverErr.Message
	}
	_, _ = s.RecordActivity(id, RecordActivityDraft{
		Kind:       "device",
		Command:    "clear-data",
		Args:       app,
		Detail:     "clear-data " + app,
		Status:     status,
		DurationMs: int64Pointer(duration),
		Error:      errText,
		Actor:      actorName,
	})
	if driverErr != nil {
		return nil, NewApiError(502, "CLEAR_DATA_FAILED", driverErr.Message, map[string]any{"app": app})
	}
	return map[string]any{"ok": true, "sessionId": id, "app": app, "platform": state.platform}, nil
}

func (s *SessionManager) SetAppearance(id, appearance string, actor ...string) (map[string]any, *ApiError) {
	actorName := "agent"
	if len(actor) > 0 && actor[0] != "" {
		actorName = actor[0]
	}
	appearance = strings.ToLower(strings.TrimSpace(appearance))
	if appearance != "dark" && appearance != "light" {
		return nil, NewApiError(400, "INVALID_REQUEST", `appearance must be "dark" or "light".`, nil)
	}
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	if record.state.status != "running" && record.state.status != "idle" {
		status := record.state.status
		s.mu.Unlock()
		return nil, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", id, status), nil)
	}
	state := record.state
	s.mu.Unlock()
	startedAt := nowMillis()
	driverErr := s.driver.SetAppearance(AppearanceParams{Platform: state.platform, DeviceID: state.deviceID, UDID: state.udid, Serial: state.serial, Appearance: appearance})
	duration := nowMillis() - startedAt
	status := "ok"
	errText := ""
	if driverErr != nil {
		status = "failed"
		errText = driverErr.Message
	}
	_, _ = s.RecordActivity(id, RecordActivityDraft{Kind: "device", Command: "appearance", Args: appearance, Detail: "appearance " + appearance, Status: status, DurationMs: int64Pointer(duration), Error: errText, Actor: actorName})
	if driverErr != nil {
		return nil, NewApiError(502, "APPEARANCE_FAILED", driverErr.Message, map[string]any{"appearance": appearance})
	}
	return map[string]any{"ok": true, "sessionId": id, "appearance": appearance, "platform": state.platform}, nil
}

func (s *SessionManager) SetLocation(id string, latitude, longitude float64, actor ...string) (map[string]any, *ApiError) {
	actorName := "agent"
	if len(actor) > 0 && actor[0] != "" {
		actorName = actor[0]
	}
	if math.IsNaN(latitude) || math.IsInf(latitude, 0) || math.IsNaN(longitude) || math.IsInf(longitude, 0) || latitude < -90 || latitude > 90 || longitude < -180 || longitude > 180 {
		return nil, NewApiError(400, "INVALID_REQUEST", `latitude must be in [-90,90] and longitude in [-180,180].`, nil)
	}
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	if record.state.status != "running" && record.state.status != "idle" {
		status := record.state.status
		s.mu.Unlock()
		return nil, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", id, status), nil)
	}
	state := record.state
	s.mu.Unlock()
	startedAt := nowMillis()
	driverErr := s.driver.SetLocation(LocationParams{Platform: state.platform, DeviceID: state.deviceID, UDID: state.udid, Serial: state.serial, Latitude: latitude, Longitude: longitude})
	duration := nowMillis() - startedAt
	status := "ok"
	errText := ""
	if driverErr != nil {
		status = "failed"
		errText = driverErr.Message
	}
	args := fmt.Sprintf("%s, %s", formatGoNumber(latitude), formatGoNumber(longitude))
	_, _ = s.RecordActivity(id, RecordActivityDraft{Kind: "location", Command: "location", Args: args, Detail: "location " + args, Status: status, DurationMs: int64Pointer(duration), Error: errText, Actor: actorName})
	if driverErr != nil {
		return nil, NewApiError(502, "LOCATION_FAILED", driverErr.Message, map[string]any{"latitude": latitude, "longitude": longitude})
	}
	return map[string]any{"ok": true, "sessionId": id, "lat": latitude, "lng": longitude, "latitude": latitude, "longitude": longitude, "platform": state.platform}, nil
}

func (s *SessionManager) PushNotification(id, bundleID string, payload []byte, pushTypeAndActor ...string) (map[string]any, *ApiError) {
	pushType := ""
	actorName := "agent"
	if len(pushTypeAndActor) > 0 {
		pushType = strings.TrimSpace(pushTypeAndActor[0])
	}
	if len(pushTypeAndActor) > 1 && pushTypeAndActor[1] != "" {
		actorName = pushTypeAndActor[1]
	}
	if len(payload) == 0 {
		return nil, NewApiError(400, "INVALID_REQUEST", `"payload" must be a JSON object.`, nil)
	}
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	if record.state.status != "running" && record.state.status != "idle" {
		status := record.state.status
		s.mu.Unlock()
		return nil, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", id, status), nil)
	}
	state := record.state
	s.mu.Unlock()
	startedAt := nowMillis()
	driverErr := s.driver.PushNotification(PushNotificationParams{Platform: state.platform, DeviceID: state.deviceID, UDID: state.udid, Serial: state.serial, BundleID: bundleID, PushType: pushType, Payload: payload})
	duration := nowMillis() - startedAt
	status := "ok"
	errText := ""
	if driverErr != nil {
		status = "failed"
		errText = driverErr.Message
	}
	label := strings.TrimSpace(bundleID)
	if label == "" {
		label = "push"
	}
	_, _ = s.RecordActivity(id, RecordActivityDraft{Kind: "device", Command: "push", Args: label, Detail: "push " + label, Status: status, DurationMs: int64Pointer(duration), Error: errText, Actor: actorName})
	if driverErr != nil {
		code := "PUSH_FAILED"
		statusCode := 502
		switch driverErr.Code {
		case "PUSH_UNSUPPORTED":
			code = "PUSH_UNSUPPORTED"
		case "LIVE_ACTIVITY_UNSUPPORTED":
			code = "LIVE_ACTIVITY_UNSUPPORTED"
			statusCode = 400
		case "PUSH_TYPE_UNSUPPORTED":
			code = "PUSH_TYPE_UNSUPPORTED"
			statusCode = 400
		}
		return nil, NewApiError(statusCode, code, driverErr.Message, map[string]any{"bundleId": bundleID})
	}
	return map[string]any{"ok": true, "sessionId": id, "bundleId": bundleID, "platform": state.platform}, nil
}

func (s *SessionManager) InstallApp(id string, request InstallAppRequest, actor ...string) (*InstallAppResult, *ApiError) {
	actorName := "agent"
	if len(actor) > 0 && actor[0] != "" {
		actorName = actor[0]
	}
	launchFlag := "0"
	if request.Launch {
		launchFlag = "1"
	}
	grantFlag := "1"
	if request.GrantPermissions != nil && !*request.GrantPermissions {
		grantFlag = "0"
	}
	deltaFlag := "0"
	if request.Delta {
		deltaFlag = "1"
	}
	hotReloadFlag := "0"
	if request.HotReload {
		hotReloadFlag = "1"
	}
	key := strings.Join([]string{id, request.URL, request.FilePath, request.Filename, launchFlag, grantFlag, deltaFlag, hotReloadFlag}, "\x00")
	s.mu.Lock()
	if flight, ok := s.installFlights[key]; ok {
		s.mu.Unlock()
		<-flight.done
		if flight.err != nil {
			return nil, flight.err
		}
		result := flight.result
		return &result, nil
	}
	flight := &installFlight{done: make(chan struct{})}
	s.installFlights[key] = flight
	s.mu.Unlock()

	result, err := s.installAppInternal(id, request, actorName)
	s.mu.Lock()
	if err == nil && result != nil && result.BundleID != "" {
		var buildInfo *AppBuildInfo
		if request.BuildInfo != nil {
			copied := *request.BuildInfo
			if copied.URL == "" {
				copied.URL = request.URL
			}
			buildInfo = &copied
		} else if request.URL != "" {
			buildInfo = &AppBuildInfo{URL: request.URL}
		}
		if buildInfo != nil {
			if rec := s.records[id]; rec != nil {
				if rec.state.appBuilds == nil {
					rec.state.appBuilds = map[string]AppBuildInfo{}
				}
				rec.state.appBuilds[result.BundleID] = *buildInfo
			}
		}
	}
	flight.result = InstallAppResult{}
	if result != nil {
		flight.result = *result
	}
	flight.err = err
	delete(s.installFlights, key)
	close(flight.done)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *SessionManager) installAppInternal(id string, request InstallAppRequest, actorName string) (*InstallAppResult, *ApiError) {
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	if record.state.status != "running" && record.state.status != "idle" {
		status := record.state.status
		s.mu.Unlock()
		return nil, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", id, status), nil)
	}
	state := record.state
	s.mu.Unlock()
	label := request.Filename
	if label == "" {
		label = request.URL
	}
	if label == "" {
		label = "app"
	}
	startedAt := nowMillis()
	var hotReloadDylib string
	var hotReloadPort int
	if request.HotReload && request.Launch && state.platform == "ios" {
		var hrErr *ApiError
		hotReloadDylib, hotReloadPort, hrErr = s.PrepareHotReloadLaunch(id)
		if hrErr != nil {
			return nil, hrErr
		}
	}
	var result InstallAppResult
	var apiErr *ApiError
	if request.Delta {
		if state.platform != "ios" {
			return nil, NewApiError(400, "DELTA_UNSUPPORTED", "Delta install is only supported for iOS Simulator sessions.", nil)
		}
		lastAppDir, lastBundleID, ok := s.GetSessionLastApp(id)
		if !ok || lastAppDir == "" {
			return nil, NewApiError(409, "DELTA_NO_BASE", "No cached base .app bundle exists for this session. Upload a full build first.", nil)
		}
		if info, statErr := os.Stat(lastAppDir); statErr != nil || !info.IsDir() {
			return nil, NewApiError(409, "DELTA_NO_BASE", "Cached base .app bundle is missing on disk. Upload a full build first.", nil)
		}
		if extractErr := extractTarGzOverlay(request.FilePath, filepath.Dir(lastAppDir)); extractErr != nil {
			return nil, NewApiError(400, "INVALID_DELTA_ARCHIVE", extractErr.Error(), nil)
		}
		grant := true
		if request.GrantPermissions != nil {
			grant = *request.GrantPermissions
		}
		result, apiErr = installPreparedArtifact(struct {
			Platform         string
			UDID             string
			Serial           string
			ArtifactPath     string
			KnownBundleID    string
			Launch           bool
			GrantPermissions bool
			HotReloadDylib   string
			HotReloadPort    int
			Runner           CommandRunner
			AdbBin           string
		}{
			Platform:         "ios",
			UDID:             state.udid,
			ArtifactPath:     lastAppDir,
			KnownBundleID:    lastBundleID,
			Launch:           request.Launch,
			GrantPermissions: grant,
			HotReloadDylib:   hotReloadDylib,
			HotReloadPort:    hotReloadPort,
			Runner:           s.driver.runner,
		})
	} else {
		keepAppDir := state.platform == "ios" && request.FilePath != ""
		result, apiErr = s.driver.InstallApp(InstallAppParams{
			Platform:         state.platform,
			DeviceID:         state.deviceID,
			UDID:             state.udid,
			Serial:           state.serial,
			URL:              request.URL,
			FilePath:         request.FilePath,
			Filename:         request.Filename,
			Launch:           request.Launch,
			GrantPermissions: request.GrantPermissions,
			HotReloadDylib:   hotReloadDylib,
			HotReloadPort:    hotReloadPort,
			KeepAppDir:       keepAppDir,
			OnAppDirKept: func(appDir, bundleID string) {
				s.SetSessionLastApp(id, appDir, bundleID)
			},
			OnProgress: request.OnProgress,
		})
	}
	durationMs := nowMillis() - startedAt
	atMs := nowMillis()
	if apiErr != nil {
		failedEntry := createEntry(id, atMs, RecordActivityDraft{
			Kind:       "open",
			Command:    "install",
			Args:       label,
			Detail:     "install " + label,
			Status:     "failed",
			DurationMs: int64Pointer(durationMs),
			Error:      apiErr.Message,
			Actor:      actorName,
		})
		s.mu.Lock()
		if rec := s.records[id]; rec != nil {
			rec.state.lastActivityAtMs = atMs
			rec.state.failedCommands++
			s.appendEntriesLocked(id, failedEntry)
		}
		active := s.activeRecordings[id]
		var public Session
		if rec := s.records[id]; rec != nil {
			public = s.toPublicSessionLocked(rec)
		}
		s.mu.Unlock()
		if active != nil {
			active.AddMarker(RecordingMarkerDraft{Kind: "install", Label: "install " + label, OK: false, DurationMs: int64Pointer(durationMs), Error: apiErr.Message, Actor: actorName})
		}
		s.publish(HostEvent{Type: "activity", Entry: &failedEntry})
		s.publish(HostEvent{Type: "session.updated", Session: &public})
		return nil, apiErr
	}
	detail := "installed " + label
	if result.BundleID != "" {
		detail = "installed " + result.BundleID
	}
	if result.Cached {
		detail += " (cached)"
	}
	args := label
	if result.BundleID != "" {
		args = result.BundleID
	}
	entry := createEntry(id, atMs, RecordActivityDraft{
		Kind:       "open",
		Command:    "install",
		Args:       args,
		Detail:     detail,
		Status:     "ok",
		DurationMs: int64Pointer(durationMs),
		Actor:      actorName,
	})
	s.mu.Lock()
	rec := s.records[id]
	if rec == nil {
		s.mu.Unlock()
		return nil, notFoundSession(id)
	}
	rec.state.lastActivityAtMs = atMs
	detailCopy := detail
	rec.state.lastCommand = &detailCopy
	if result.BundleID != "" {
		existing := append([]string{}, rec.state.installedUserApps...)
		found := false
		for _, item := range existing {
			if item == result.BundleID {
				found = true
				break
			}
		}
		if !found {
			existing = append(existing, result.BundleID)
		}
		sort.Strings(existing)
		rec.state.installedUserApps = existing
		rec.state.hasInstalledUserApps = true
		if request.Launch {
			rec.state.foregroundApp = result.BundleID
			rec.state.hasForegroundApp = true
		}
	}
	s.appendEntriesLocked(id, entry)
	public := s.toPublicSessionLocked(rec)
	active := s.activeRecordings[id]
	s.mu.Unlock()
	if active != nil {
		active.AddMarker(RecordingMarkerDraft{Kind: "install", Label: detail, OK: true, DurationMs: int64Pointer(durationMs), Actor: actorName})
	}
	s.publish(HostEvent{Type: "activity", Entry: &entry})
	s.publish(HostEvent{Type: "session.updated", Session: &public})
	resultCopy := result
	return &resultCopy, nil
}

func resolveForegroundHint(state sessionState, foregroundHint string) string {
	hint := strings.TrimSpace(foregroundHint)
	if hint == "" {
		return ""
	}
	if strings.ToLower(hint) == "springboard" {
		return "com.apple.springboard"
	}
	if state.platform == "ios" && len(state.appCatalog) > 0 {
		lowerHint := strings.ToLower(hint)
		for _, app := range state.appCatalog {
			if strings.ToLower(app.BundleID) == lowerHint ||
				strings.ToLower(app.DisplayName) == lowerHint ||
				strings.ToLower(app.Name) == lowerHint {
				return app.BundleID
			}
		}
	}
	for _, bundle := range state.installedUserApps {
		if bundle == hint {
			return hint
		}
	}
	if state.platform == "android" && (!state.hasForegroundApp || isAndroidLauncherPackage(state.foregroundApp)) &&
		!isAndroidSystemPackage(hint) && !isAndroidLauncherPackage(hint) {
		return hint
	}
	return ""
}

func (s *SessionManager) CachedAppState(id string, foregroundHint string) (DeviceAppState, *ApiError) {
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return DeviceAppState{}, notFoundSession(id)
	}
	if record.state.status != "running" && record.state.status != "idle" {
		s.mu.Unlock()
		return DeviceAppState{}, nil
	}
	state := record.state
	hinted := resolveForegroundHint(state, foregroundHint)
	if hinted != "" && (!state.hasForegroundApp || state.foregroundApp != hinted) {
		record.state.foregroundApp = hinted
		record.state.hasForegroundApp = true
		state = record.state
	}
	s.mu.Unlock()
	out := DeviceAppState{}
	if state.hasForegroundApp {
		out.ForegroundApp = state.foregroundApp
		out.HasForegroundApp = true
	}
	if state.hasInstalledUserApps {
		out.InstalledUserApps = append([]string{}, state.installedUserApps...)
		out.HasInstalledApps = true
	}
	out.AppCatalog = append([]ParsedIosAppEntry{}, state.appCatalog...)
	return out, nil
}

func (s *SessionManager) InspectAppState(id string, foregroundHint string) (DeviceAppState, *ApiError) {
	return s.CachedAppState(id, foregroundHint)
}

func (s *SessionManager) ShouldAutoDismissAlerts(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	record := s.records[id]
	return record != nil && record.state.autoDismissAlerts
}

func (s *SessionManager) RecordingVideoChunk(id string, data []byte) {
	s.mu.Lock()
	active := s.activeRecordings[id]
	s.mu.Unlock()
	if active != nil {
		active.PushVideo(data)
	}
}

func (s *SessionManager) RecordingLogEntry(id string, entry DeviceLogEntry) {
	s.mu.Lock()
	active := s.activeRecordings[id]
	s.mu.Unlock()
	if active != nil {
		active.AppendLog(entry)
	}
}

func (s *SessionManager) RecordRecordingMarker(id string, marker RecordingMarkerDraft) {
	s.mu.Lock()
	active := s.activeRecordings[id]
	s.mu.Unlock()
	if active != nil {
		active.AddMarker(marker)
	}
	if marker.Geometry != nil {
		s.emitInteraction(id, marker.Actor, "", marker.Kind, marker.Label, marker.Geometry)
	}
}

func (s *SessionManager) ReapIdle(nowMs int64) []string {
	if nowMs == 0 {
		nowMs = nowMillis()
	}
	s.mu.Lock()
	expired := []string{}
	for id, record := range s.records {
		state := record.state
		if state.status != "running" && state.status != "idle" {
			continue
		}
		if state.idleTimeoutSec == nil {
			continue
		}
		if nowMs-state.lastActivityAtMs >= int64(*state.idleTimeoutSec)*1000 {
			expired = append(expired, id)
		}
	}
	s.mu.Unlock()
	stopped := []string{}
	for _, id := range expired {
		if _, err := s.StopSession(id, StopSessionOptions{EndedBy: "idle-timeout"}); err == nil {
			stopped = append(stopped, id)
		}
	}
	return stopped
}

func (s *SessionManager) ActiveSessionCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, record := range s.records {
		if record.state.status != "stopped" {
			count++
		}
	}
	return count
}

func (s *SessionManager) StopAll() {
	s.mu.Lock()
	ids := []string{}
	for id, record := range s.records {
		if record.state.status != "stopped" && !record.state.stopping {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	for _, id := range ids {
		_, _ = s.StopSession(id)
	}
	s.teardownWg.Wait()
}

func (s *SessionManager) GetConfig() HostConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.config.HostConfig()
	cfg.RecordingStorage = cfg.RecordingStorage.Public()
	return cfg
}

func (s *SessionManager) UpdateConfig(raw any) (*HostConfig, *ApiError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next, apiErr := ValidateHostConfigPatch(s.config, raw)
	if apiErr != nil {
		return nil, apiErr
	}
	persist := s.persistConfig
	if persist == nil && s.config.ConfigDir != "" {
		configDir := s.config.ConfigDir
		persist = func(settings HostConfig) error {
			return WritePersistedHostSettings(configDir, settings)
		}
	}
	if persist != nil {
		if err := persist(next); err != nil {
			return nil, NewApiError(500, "CONFIG_PERSIST_FAILED", "Failed to persist config: "+err.Error(), nil)
		}
	}
	ApplyHostConfig(s.config, next)
	result := next
	result.RecordingStorage = result.RecordingStorage.Public()
	if s.warmPool != nil {
		go s.warmPool.Reconcile()
	}
	return &result, nil
}

func (s *SessionManager) Config() *Config {
	return s.config
}

// refreshScreenSize replaces the name-guessed resolution with the device's real
// framebuffer size, read from a screenshot header. Devices missing from the
// resolution table (new or odd form factors like "iPhone Duo") otherwise get a
// phone-shaped 1179×2556 that letterboxes the stream.
func (s *SessionManager) refreshScreenSize(id string) {
	for attempt := 0; attempt < 20; attempt++ {
		s.mu.Lock()
		record := s.records[id]
		if record == nil || record.state.status == "stopped" {
			s.mu.Unlock()
			return
		}
		state := record.state
		s.mu.Unlock()
		if state.status != "running" && state.status != "idle" {
			time.Sleep(time.Second)
			continue
		}
		if state.platform == "ios" && (state.foldable || IsFoldableIosDevice(state.templateName)) {
			if info, err := s.driver.FetchActiveIosDisplay(state.udid); err == nil && info != nil {
				_ = s.driver.SetIosDisplayID(state.udid, info.DisplayID)
				s.mu.Lock()
				changed := false
				var public Session
				if rec := s.records[id]; rec != nil {
					if !rec.state.foldable {
						rec.state.foldable = true
						rec.state.outerResolution = iPhoneDuoSpec.OuterResolution
						rec.state.innerResolution = iPhoneDuoSpec.InnerResolution
						changed = true
					}
					if rec.state.activeDisplayID != info.DisplayID || rec.state.activeDisplay != info.Name {
						rec.state.activeDisplayID = info.DisplayID
						rec.state.activeDisplay = info.Name
						changed = true
					}
					if !rec.state.hasHinge {
						if info.Name == "inner" {
							rec.state.posture = "open"
							rec.state.hingeAngle = 180
						} else {
							rec.state.posture = "closed"
							rec.state.hingeAngle = 0
						}
						rec.state.hasHinge = true
						changed = true
					}
					if info.Width > 0 && info.Height > 0 && (rec.state.screenWidth != info.Width || rec.state.screenHeight != info.Height) {
						rec.state.screenWidth = info.Width
						rec.state.screenHeight = info.Height
						changed = true
					}
					if changed {
						public = s.toPublicSessionLocked(rec)
					}
				}
				s.mu.Unlock()
				if changed {
					s.publish(HostEvent{Type: "session.updated", Session: &public})
				}
				return
			}
		}
		data, derr := s.driver.CaptureScreenshot(CaptureScreenshotParams{
			Platform:   state.platform,
			DeviceID:   state.deviceID,
			UDID:       state.udid,
			Serial:     state.serial,
			DeviceName: state.templateName,
		})
		if derr == nil && len(data) > 0 {
			cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
			if err == nil && cfg.Width > 0 && cfg.Height > 0 {
				s.mu.Lock()
				rec := s.records[id]
				changed := false
				if rec != nil && (rec.state.screenWidth != cfg.Width || rec.state.screenHeight != cfg.Height) {
					rec.state.screenWidth = cfg.Width
					rec.state.screenHeight = cfg.Height
					changed = true
				}
				var public Session
				if changed {
					public = s.toPublicSessionLocked(rec)
				}
				s.mu.Unlock()
				if changed {
					s.publish(HostEvent{Type: "session.updated", Session: &public})
				}
				return
			}
		}
		time.Sleep(time.Second)
	}
}

// ToggleSessionServices enables or disables background service categories or
// daemon labels live on a booted iOS session without rebooting.
func (s *SessionManager) ToggleSessionServices(ctx context.Context, id string, services []string, enable bool) (simslim.ServicesOutput, *ApiError) {
	s.mu.Lock()
	record := s.records[id]
	if record == nil {
		s.mu.Unlock()
		return simslim.ServicesOutput{}, NewApiError(404, "SESSION_NOT_FOUND", "Session not found.", nil)
	}
	platform, status, udid := record.state.platform, record.state.status, record.state.udid
	if udid == "" {
		udid = record.state.deviceID
	}
	s.mu.Unlock()
	if platform != "ios" {
		return simslim.ServicesOutput{}, NewApiError(400, "UNSUPPORTED_PLATFORM", "Live service toggling is only supported on iOS simulators.", nil)
	}
	if status != "running" && status != "idle" {
		return simslim.ServicesOutput{}, NewApiError(409, "SESSION_NOT_RUNNING", "Session is not running.", nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	out, apiErr := s.driver.ToggleIosServices(ctx, udid, services, enable)
	if apiErr != nil {
		return out, apiErr
	}
	return out, nil
}
