package daemon

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestWarmPoolClaimByRuntimeAndLabel(t *testing.T) {
	cfg := &Config{
		MaxSessions: 4,
		DeviceLabels: map[string]string{
			"tmpl-264": "QA Primary",
			"tmpl-265": "beta-ios",
		},
	}
	pool := NewWarmPoolManager(cfg, nil, nil, func() int { return 0 })
	pool.ready = []warmEntry{
		{
			template:   DriverTemplate{ID: "tmpl-264", Name: "iPhone 17 Pro", Platform: "ios", Runtime: "iOS 26.4", UDID: "udid-264"},
			deviceID:   "dev-264",
			deviceName: "iPhone 17 Pro",
			udid:       "udid-264",
			cloneName:  "clone-264",
		},
		{
			template:   DriverTemplate{ID: "tmpl-265", Name: "iPhone 17 Pro", Platform: "ios", Runtime: "iOS 26.5", UDID: "udid-265"},
			deviceID:   "dev-265",
			deviceName: "iPhone 17 Pro",
			udid:       "udid-265",
			cloneName:  "clone-265",
		},
	}

	// Non-matching runtime returns nil without consuming any entry.
	if got := pool.Claim("ios", "", "18.0"); got != nil {
		t.Fatalf("expected nil for unmatched runtime, got %+v", got)
	}
	if pool.TotalWarm() != 2 {
		t.Fatalf("pool size = %d; want 2", pool.TotalWarm())
	}

	// Claim by runtime substring.
	got := pool.Claim("ios", "", "26.5")
	if got == nil || got.Template.ID != "tmpl-265" {
		t.Fatalf("Claim by runtime 26.5 = %+v; want tmpl-265", got)
	}

	// Claim by case-insensitive device label.
	got = pool.Claim("ios", "qa primary", "")
	if got == nil || got.Template.ID != "tmpl-264" {
		t.Fatalf("Claim by label 'qa primary' = %+v; want tmpl-264", got)
	}
}

func TestResolveTemplateMatchesDeviceLabelCaseInsensitive(t *testing.T) {
	ts := []DriverTemplate{
		{ID: "A", Name: "iPhone 17 Pro", Platform: "ios", Runtime: "iOS 26.4", UDID: "A"},
		{ID: "B", Name: "iPhone 17 Pro", Platform: "ios", Runtime: "iOS 26.5", UDID: "B"},
	}
	labels := map[string]string{
		"B": "Staging iPhone",
	}
	got, err := resolveTemplate(ts, "ios", "staging iphone", "", labels)
	if err != nil || got == nil || got.ID != "B" {
		t.Fatalf("resolveTemplate by label = %+v %+v; want B", got, err)
	}
}

func TestHealthIncludesWarmSimsPersistedSessionsAndSavedStates(t *testing.T) {
	env := setupTestEnv(t, testServerOptions{})
	stateDir := t.TempDir()
	env.config.StateDir = stateDir
	env.config.DeviceLabels = map[string]string{
		"tmpl-warm": "Primary",
	}

	// Write a fake saved app state archive.
	if err := os.WriteFile(filepath.Join(stateDir, "logged-in.tar.gz"), []byte("fake"), 0o600); err != nil {
		t.Fatalf("write saved state: %v", err)
	}

	// Seed a persisted session.
	env.manager.persistedSessions = map[string]PersistedSession{
		persistedSessionKey("ios", "qa-login"): {
			Name:         "qa-login",
			Platform:     "ios",
			UDID:         "persist-udid",
			TemplateName: "iPhone 17 Pro",
			Runtime:      "iOS 26.4",
			SavedAt:      1700000000000,
		},
	}

	// Seed a warm sim with cached installed apps.
	warmPool := NewWarmPoolManager(env.config, env.driver, env.hub, func() int {
		return env.manager.ActiveSessionCount()
	})
	warmPool.ready = []warmEntry{{
		template: DriverTemplate{
			ID:       "tmpl-warm",
			Name:     "iPhone 17 Pro",
			Platform: "ios",
			Runtime:  "iOS 26.4",
			UDID:     "tmpl-warm",
		},
		deviceID:   "warm-dev",
		deviceName: "iPhone 17 Pro",
		udid:       "warm-udid",
		cloneName:  "warm-clone",
		appState: &DeviceAppState{
			HasInstalledApps:  true,
			InstalledUserApps: []string{"com.example.app"},
		},
	}}
	env.manager.warmPool = warmPool

	status, body := env.requestJSON("GET", "/api/health", nil)
	if status != 200 {
		t.Fatalf("GET /api/health = %d %#v", status, body)
	}

	warmSims, ok := body["warmSims"].([]any)
	if !ok || len(warmSims) != 1 {
		t.Fatalf("warmSims = %#v; want 1 entry", body["warmSims"])
	}
	ws := warmSims[0].(map[string]any)
	if ws["templateId"] != "tmpl-warm" || ws["deviceName"] != "iPhone 17 Pro" || ws["label"] != "Primary" || ws["platform"] != "ios" || ws["runtime"] != "iOS 26.4" {
		t.Fatalf("unexpected warmSim: %#v", ws)
	}
	if !reflect.DeepEqual(ws["installedApps"], []any{"com.example.app"}) {
		t.Fatalf("warmSim installedApps = %#v; want [com.example.app]", ws["installedApps"])
	}

	persisted, ok := body["persistedSessions"].([]any)
	if !ok || len(persisted) != 1 {
		t.Fatalf("persistedSessions = %#v; want 1 entry", body["persistedSessions"])
	}
	ps := persisted[0].(map[string]any)
	if ps["name"] != "qa-login" || ps["platform"] != "ios" || ps["deviceName"] != "iPhone 17 Pro" || ps["runtime"] != "iOS 26.4" || ps["updatedAt"] != float64(1700000000000) {
		t.Fatalf("unexpected persistedSession: %#v", ps)
	}

	savedStates, ok := body["savedStates"].([]any)
	if !ok || !reflect.DeepEqual(savedStates, []any{"logged-in"}) {
		t.Fatalf("savedStates = %#v; want [logged-in]", body["savedStates"])
	}
}
