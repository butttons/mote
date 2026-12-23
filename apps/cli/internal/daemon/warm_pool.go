package daemon

import (
	"log"
	"strings"
	"sync"
)

type TemplatePoolCounts struct {
	Warm    int
	Booting int
}

type ClaimedWarmSimulator struct {
	Template   DriverTemplate
	DeviceID   string
	DeviceName string
	UDID       string
	CloneName  string
	AppState   *DeviceAppState
}

type warmEntry struct {
	template   DriverTemplate
	deviceID   string
	deviceName string
	udid       string
	cloneName  string
	appState   *DeviceAppState
}

type WarmPoolManager struct {
	config        *Config
	driver        *DeviceDriver
	hub           *EventHub
	getActive     func() int
	mu            sync.Mutex
	ready         []warmEntry
	booting       map[string]DriverTemplate
	cancelled     map[string]bool
	reconciling   bool
	needReconcile bool
	shuttingDown  bool
}

// ActiveUDIDs returns the set of simulator UDIDs currently held by the warm pool.
func (p *WarmPoolManager) ActiveUDIDs() map[string]bool {
	out := map[string]bool{}
	if p == nil {
		return out
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, entry := range p.ready {
		if entry.udid != "" {
			out[entry.udid] = true
		}
		if entry.deviceID != "" {
			out[entry.deviceID] = true
		}
	}
	return out
}

func NewWarmPoolManager(config *Config, driver *DeviceDriver, hub *EventHub, getActive func() int) *WarmPoolManager {
	return &WarmPoolManager{
		config:    config,
		driver:    driver,
		hub:       hub,
		getActive: getActive,
		booting:   map[string]DriverTemplate{},
		cancelled: map[string]bool{},
	}
}

func (p *WarmPoolManager) Start() {
	if p.getActive == nil || p.getActive() == 0 {
		go p.Reconcile()
	}
}

func (p *WarmPoolManager) CountsForTemplate(templateID string) TemplatePoolCounts {
	p.mu.Lock()
	defer p.mu.Unlock()
	counts := TemplatePoolCounts{}
	for _, entry := range p.ready {
		if entry.template.ID == templateID {
			counts.Warm++
		}
	}
	for id, template := range p.booting {
		if template.ID == templateID && !p.cancelled[id] {
			counts.Booting++
		}
	}
	return counts
}

func (p *WarmPoolManager) TotalWarm() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.ready)
}

func (p *WarmPoolManager) TotalBooting() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	count := 0
	for id := range p.booting {
		if !p.cancelled[id] {
			count++
		}
	}
	return count
}

func normalizeWarmPoolDevices(values []string) []string {
	return NormalizeStringList(values)
}

func (p *WarmPoolManager) ListReady() []WarmSimInfo {
	if p == nil {
		return nil
	}
	var labels map[string]string
	if p.config != nil {
		labels = p.config.DeviceLabels
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.ready) == 0 {
		return nil
	}
	out := make([]WarmSimInfo, 0, len(p.ready))
	for _, entry := range p.ready {
		devName := entry.template.Name
		if devName == "" {
			devName = entry.deviceName
		}
		var installedApps []string
		if entry.appState != nil && entry.appState.HasInstalledApps && len(entry.appState.InstalledUserApps) > 0 {
			installedApps = append([]string{}, entry.appState.InstalledUserApps...)
		}
		out = append(out, WarmSimInfo{
			TemplateID:    entry.template.ID,
			DeviceName:    devName,
			Label:         deviceLabelFor(labels, entry.template),
			Platform:      entry.template.Platform,
			Runtime:       entry.template.Runtime,
			InstalledApps: installedApps,
		})
	}
	return out
}

func (p *WarmPoolManager) InstalledAppsForTemplate(templateID string) []string {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, entry := range p.ready {
		if entry.template.ID == templateID && entry.appState != nil && entry.appState.HasInstalledApps && len(entry.appState.InstalledUserApps) > 0 {
			return append([]string{}, entry.appState.InstalledUserApps...)
		}
	}
	return nil
}

func (p *WarmPoolManager) templateMatches(template DriverTemplate, query string) bool {
	trimmed := strings.TrimSpace(query)
	needle := normalizeGoldenName(trimmed)
	if needle == "" {
		return false
	}
	if normalizeGoldenName(template.ID) == needle || normalizeGoldenName(template.Name) == needle || normalizeGoldenName(template.UDID) == needle {
		return true
	}
	if p != nil && p.config != nil && len(p.config.DeviceLabels) > 0 {
		if label := deviceLabelFor(p.config.DeviceLabels, template); label != "" {
			if strings.EqualFold(label, trimmed) || normalizeGoldenName(label) == needle {
				return true
			}
		}
	}
	return false
}

func (p *WarmPoolManager) Claim(platform, requestedTemplate, requestedRuntime string) *ClaimedWarmSimulator {
	if platform != "ios" {
		return nil
	}
	p.mu.Lock()
	if p.shuttingDown {
		p.mu.Unlock()
		return nil
	}
	query := strings.TrimSpace(requestedTemplate)
	runtime := strings.TrimSpace(requestedRuntime)
	index := -1
	for i := range p.ready {
		tmpl := p.ready[i].template
		if !matchesRuntime(tmpl, runtime) {
			continue
		}
		if query != "" && !p.templateMatches(tmpl, query) {
			continue
		}
		index = i
		break
	}
	if index == -1 {
		p.mu.Unlock()
		return nil
	}
	entry := p.ready[index]
	p.ready = append(p.ready[:index], p.ready[index+1:]...)
	p.mu.Unlock()
	if p.hub != nil {
		p.hub.Publish(HostEvent{Type: "devices.changed"})
	}
	if p.getActive == nil || p.getActive() == 0 {
		go p.Reconcile()
	}
	return &ClaimedWarmSimulator{
		Template:   entry.template,
		DeviceID:   entry.deviceID,
		DeviceName: entry.deviceName,
		UDID:       entry.udid,
		CloneName:  entry.cloneName,
		AppState:   entry.appState,
	}
}

func (p *WarmPoolManager) targetTotal() int {
	poolSize := NormalizeWarmPoolSize(p.config.WarmPoolSize)
	if poolSize <= 0 {
		return 0
	}
	active := 0
	if p.getActive != nil {
		active = p.getActive()
	}
	available := ClampMaxSessions(p.config.MaxSessions) - active
	if available < 0 {
		available = 0
	}
	if poolSize > available {
		return available
	}
	return poolSize
}

func (p *WarmPoolManager) Reconcile() {
	p.mu.Lock()
	if p.shuttingDown {
		p.mu.Unlock()
		return
	}
	if p.reconciling {
		p.needReconcile = true
		p.mu.Unlock()
		return
	}
	p.reconciling = true
	p.mu.Unlock()
	for {
		p.reconcileOnce()
		p.mu.Lock()
		if p.needReconcile && !p.shuttingDown {
			p.needReconcile = false
			p.mu.Unlock()
			continue
		}
		p.reconciling = false
		p.mu.Unlock()
		return
	}
}

func (p *WarmPoolManager) reconcileOnce() {
	p.mu.Lock()
	if p.shuttingDown {
		p.mu.Unlock()
		return
	}
	target := p.targetTotal()
	p.mu.Unlock()
	if p.getActive != nil && p.getActive() > 0 && NormalizeWarmPoolSize(p.config.WarmPoolSize) > 0 {
		// Defer warm-pool replenishment until all active sessions have stopped
		// to avoid simctl clone+boot CPU contention during active runs.
		return
	}
	if target <= 0 {
		p.evictAll()
		return
	}
	templates, err := p.driver.ListTemplates()
	if err != nil {
		return
	}
	iosTemplates := []DriverTemplate{}
	for _, t := range templates {
		if t.Platform == "ios" {
			iosTemplates = append(iosTemplates, t)
		}
	}
	if len(iosTemplates) == 0 {
		p.evictAll()
		return
	}
	configured := normalizeWarmPoolDevices(p.config.WarmPoolDevices)
	desiredTemplates := []DriverTemplate{}
	if len(configured) == 0 {
		desiredTemplates = []DriverTemplate{iosTemplates[0]}
	} else {
		for _, query := range configured {
			matches := []DriverTemplate{}
			for _, t := range iosTemplates {
				if p.templateMatches(t, query) {
					matches = append(matches, t)
				}
			}
			if len(matches) > 1 {
				log.Printf("warm pool: %q matches %d simulators (ambiguous); use a UDID. Skipping.", query, len(matches))
				continue
			}
			desiredTemplates = append(desiredTemplates, matches...)
		}
	}
	if len(desiredTemplates) == 0 {
		p.evictAll()
		return
	}
	desiredByTemplate := map[string]int{}
	for i := 0; i < target; i++ {
		t := desiredTemplates[i%len(desiredTemplates)]
		desiredByTemplate[t.ID]++
	}
	// Evict excess/mismatched ready entries.
	p.mu.Lock()
	kept := []warmEntry{}
	evicted := []warmEntry{}
	keptCounts := map[string]int{}
	for _, entry := range p.ready {
		allowed := desiredByTemplate[entry.template.ID]
		if keptCounts[entry.template.ID] < allowed {
			keptCounts[entry.template.ID]++
			kept = append(kept, entry)
		} else {
			evicted = append(evicted, entry)
		}
	}
	p.ready = kept
	p.mu.Unlock()
	for _, entry := range evicted {
		p.destroyEntry(entry)
	}
	// Cancel excess booting entries.
	p.mu.Lock()
	keptTotal := map[string]int{}
	for id := range keptTotal {
		_ = id
	}
	for templateID, count := range keptCounts {
		keptTotal[templateID] = count
	}
	for id, template := range p.booting {
		if p.cancelled[id] {
			continue
		}
		allowed := desiredByTemplate[template.ID]
		if keptTotal[template.ID] < allowed {
			keptTotal[template.ID]++
		} else {
			p.cancelled[id] = true
		}
	}
	needSpawns := map[string]int{}
	for templateID, desired := range desiredByTemplate {
		if remaining := desired - keptTotal[templateID]; remaining > 0 {
			needSpawns[templateID] = remaining
		}
	}
	p.mu.Unlock()
	// Spawn missing boots asynchronously.
	byID := map[string]DriverTemplate{}
	for _, t := range iosTemplates {
		byID[t.ID] = t
	}
	for templateID, count := range needSpawns {
		template := byID[templateID]
		for i := 0; i < count; i++ {
			go p.bootOne(template)
		}
	}
}

func (p *WarmPoolManager) bootOne(template DriverTemplate) {
	bootID := "warm_" + randomHex(6)
	p.mu.Lock()
	if p.shuttingDown {
		p.mu.Unlock()
		return
	}
	p.booting[bootID] = template
	p.mu.Unlock()
	info, err := p.driver.CreateDevice(CreateDeviceParams{
		Platform:    "ios",
		Template:    template,
		SessionID:   bootID,
		SessionName: bootID,
	})
	var appState *DeviceAppState
	if err == nil {
		udid := info.UDID
		if udid == "" {
			udid = info.DeviceID
		}
		// Pre-warm the persistent ios-driver in the background so the first
		// open/snapshot/tap after Claim has zero cold-start latency.
		p.driver.StartDriverWarmup("ios", udid, "")
		if inspected, stateErr := p.driver.InspectAppState(InspectAppStateParams{
			Platform: "ios",
			DeviceID: info.DeviceID,
			UDID:     udid,
		}); stateErr == nil && (inspected.HasForegroundApp || inspected.HasInstalledApps || len(inspected.AppCatalog) > 0) {
			copied := inspected
			if inspected.HasInstalledApps {
				copied.InstalledUserApps = append([]string{}, inspected.InstalledUserApps...)
			}
			if len(inspected.AppCatalog) > 0 {
				copied.AppCatalog = append([]ParsedIosAppEntry{}, inspected.AppCatalog...)
			}
			appState = &copied
		}
	}
	p.mu.Lock()
	delete(p.booting, bootID)
	cancelled := p.cancelled[bootID] || p.shuttingDown
	delete(p.cancelled, bootID)
	if err != nil || cancelled || len(p.ready) >= p.targetTotal() {
		p.mu.Unlock()
		if err == nil {
			udid := info.UDID
			if udid == "" {
				udid = info.DeviceID
			}
			_ = p.driver.DestroyDevice(DestroyDeviceParams{Platform: "ios", DeviceID: info.DeviceID, UDID: udid, CloneName: info.CloneName})
		}
		if p.hub != nil {
			p.hub.Publish(HostEvent{Type: "devices.changed"})
		}
		return
	}
	entry := warmEntry{
		template:   template,
		deviceID:   info.DeviceID,
		deviceName: info.DeviceName,
		udid:       info.UDID,
		cloneName:  info.CloneName,
		appState:   appState,
	}
	if entry.udid == "" {
		entry.udid = entry.deviceID
	}
	p.ready = append(p.ready, entry)
	p.mu.Unlock()
	if p.hub != nil {
		p.hub.Publish(HostEvent{Type: "devices.changed"})
	}
}

func (p *WarmPoolManager) destroyEntry(entry warmEntry) {
	udid := entry.udid
	if udid == "" {
		udid = entry.deviceID
	}
	if p.driver != nil {
		if iosDriver := p.driver.getIosPersistentDriver(); iosDriver != nil && udid != "" {
			iosDriver.CloseUDID(udid)
		}
		_ = p.driver.DestroyDevice(DestroyDeviceParams{
			Platform:  "ios",
			DeviceID:  entry.deviceID,
			UDID:      udid,
			CloneName: entry.cloneName,
		})
	}
}

func (p *WarmPoolManager) evictAll() {
	p.mu.Lock()
	entries := p.ready
	p.ready = nil
	for id := range p.booting {
		p.cancelled[id] = true
	}
	p.mu.Unlock()
	for _, entry := range entries {
		p.destroyEntry(entry)
	}
	if p.hub != nil {
		p.hub.Publish(HostEvent{Type: "devices.changed"})
	}
}

// Recycle destroys ready warm clones matching templateID (or all ready clones
// when templateID is empty), marks matching in-flight booting entries as
// cancelled so they self-clean when boot completes, and triggers Reconcile()
// asynchronously to boot fresh warm clones from the updated golden template.
// It returns the total number of warm/booting entries drained or cancelled.
func (p *WarmPoolManager) Recycle(templateID string) (int, error) {
	if p == nil {
		return 0, nil
	}
	target := strings.TrimSpace(templateID)
	p.mu.Lock()
	var kept []warmEntry
	var evicted []warmEntry
	for _, entry := range p.ready {
		if target == "" || entry.template.ID == target {
			evicted = append(evicted, entry)
		} else {
			kept = append(kept, entry)
		}
	}
	p.ready = kept
	cancelledBooting := 0
	for id, tmpl := range p.booting {
		if p.cancelled[id] {
			continue
		}
		if target == "" || tmpl.ID == target {
			p.cancelled[id] = true
			cancelledBooting++
		}
	}
	shuttingDown := p.shuttingDown
	p.mu.Unlock()

	for _, entry := range evicted {
		p.destroyEntry(entry)
	}
	if p.hub != nil {
		p.hub.Publish(HostEvent{Type: "devices.changed"})
	}
	if !shuttingDown {
		go p.Reconcile()
	}
	return len(evicted) + cancelledBooting, nil
}

func (p *WarmPoolManager) Shutdown() {
	p.mu.Lock()
	p.shuttingDown = true
	entries := p.ready
	p.ready = nil
	for id := range p.booting {
		p.cancelled[id] = true
	}
	p.mu.Unlock()
	for _, entry := range entries {
		p.destroyEntry(entry)
	}
}
