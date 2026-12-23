package daemon

import (
	"reflect"
	"testing"
	"time"
)

func TestWarmPoolClaimPopulatesInstalledUserApps(t *testing.T) {
	env := setupTestEnv(t, testServerOptions{})

	templates, err := env.driver.ListTemplates()
	if err != nil {
		t.Fatalf("ListTemplates: %v", err)
	}
	var iosTemplate DriverTemplate
	found := false
	for _, tmpl := range templates {
		if tmpl.Platform == "ios" {
			iosTemplate = tmpl
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("no iOS template in %#v", templates)
	}

	warmPool := NewWarmPoolManager(env.config, env.driver, env.hub, func() int {
		return env.manager.ActiveSessionCount()
	})
	warmPool.mu.Lock()
	warmPool.ready = []warmEntry{{
		template:   iosTemplate,
		deviceID:   "warm-device-apps",
		deviceName: iosTemplate.Name,
		udid:       "warm-udid-apps",
		cloneName:  "warm-clone-apps",
		appState: &DeviceAppState{
			HasInstalledApps:  true,
			InstalledUserApps: []string{"com.zomunk.application"},
			HasForegroundApp:  true,
			ForegroundApp:     "com.apple.springboard",
		},
	}}
	warmPool.mu.Unlock()
	env.manager.warmPool = warmPool

	status, warm := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "ios", "templateId": iosTemplate.ID, "name": "pool-hit-apps", "record": false,
	})
	if status != 201 {
		t.Fatalf("warm create = %d %#v", status, warm)
	}
	if warm["poolHit"] != true {
		t.Fatalf("poolHit = %#v; want true", warm["poolHit"])
	}
	gotApps, ok := warm["installedUserApps"].([]any)
	if !ok {
		t.Fatalf("installedUserApps = %#v; want []any", warm["installedUserApps"])
	}
	if !reflect.DeepEqual(gotApps, []any{"com.zomunk.application"}) {
		t.Fatalf("installedUserApps = %#v; want [com.zomunk.application]", gotApps)
	}
	if warm["foregroundApp"] != "com.apple.springboard" {
		t.Fatalf("foregroundApp = %#v; want com.apple.springboard", warm["foregroundApp"])
	}
}

func TestConfigPatchTriggersWarmPoolReconcile(t *testing.T) {
	env := setupTestEnv(t, testServerOptions{})

	warmPool := NewWarmPoolManager(env.config, env.driver, env.hub, func() int {
		return env.manager.ActiveSessionCount()
	})
	env.manager.warmPool = warmPool

	status, updated := env.requestJSON("PATCH", "/api/config", map[string]any{
		"warmPoolSize": 1,
	})
	if status != 200 {
		t.Fatalf("PATCH /api/config = %d %#v", status, updated)
	}
	if updated["warmPoolSize"] != float64(1) {
		t.Fatalf("warmPoolSize = %#v; want 1", updated["warmPoolSize"])
	}

	// Wait briefly for the async Reconcile() to spawn a boot or populate ready.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if warmPool.TotalWarm() > 0 || warmPool.TotalBooting() > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected warmPool.Reconcile() to start booting or warming after PATCH /api/config")
}
