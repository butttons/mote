package daemon

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestWarmPoolRecycleDrainsReadyCancelsBootingAndReconciles(t *testing.T) {
	env := setupTestEnv(t, testServerOptions{})
	templates, err := env.driver.ListTemplates()
	if err != nil {
		t.Fatalf("ListTemplates: %v", err)
	}
	var iosTmpl, otherTmpl DriverTemplate
	for _, tmpl := range templates {
		if tmpl.Platform == "ios" {
			if iosTmpl.ID == "" {
				iosTmpl = tmpl
			} else if otherTmpl.ID == "" {
				otherTmpl = tmpl
			}
		}
	}
	if iosTmpl.ID == "" || otherTmpl.ID == "" {
		t.Fatalf("expected at least 2 iOS templates, got %#v", templates)
	}

	// Register fake clones so DestroyDevice succeeds.
	env.fake.mu.Lock()
	env.fake.clones["warm-udid-1"] = &fakeClone{Name: "mote-warm-1", Booted: true}
	env.fake.clones["warm-udid-2"] = &fakeClone{Name: "mote-warm-2", Booted: true}
	env.fake.mu.Unlock()

	env.config.WarmPoolSize = 1
	env.config.WarmPoolDevices = []string{iosTmpl.ID}

	warmPool := NewWarmPoolManager(env.config, env.driver, env.hub, func() int {
		return env.manager.ActiveSessionCount()
	})
	warmPool.mu.Lock()
	warmPool.ready = []warmEntry{
		{template: iosTmpl, deviceID: "warm-udid-1", deviceName: "mote-warm-1", udid: "warm-udid-1", cloneName: "mote-warm-1"},
		{template: otherTmpl, deviceID: "warm-udid-2", deviceName: "mote-warm-2", udid: "warm-udid-2", cloneName: "mote-warm-2"},
	}
	warmPool.booting["boot-target"] = iosTmpl
	warmPool.booting["boot-other"] = otherTmpl
	warmPool.mu.Unlock()

	recycled, rerr := warmPool.Recycle(iosTmpl.ID)
	if rerr != nil {
		t.Fatalf("Recycle: %v", rerr)
	}
	if recycled != 2 {
		t.Fatalf("recycled = %d; want 2 (1 ready + 1 booting for target)", recycled)
	}

	warmPool.mu.Lock()
	if !warmPool.cancelled["boot-target"] {
		t.Fatalf("expected boot-target to be marked cancelled")
	}
	if warmPool.cancelled["boot-other"] {
		t.Fatalf("expected boot-other to NOT be cancelled")
	}
	warmPool.mu.Unlock()

	// Ready clone for target must be destroyed; other must remain.
	env.fake.mu.Lock()
	_, targetStillExists := env.fake.clones["warm-udid-1"]
	_, otherStillExists := env.fake.clones["warm-udid-2"]
	env.fake.mu.Unlock()
	if targetStillExists {
		t.Fatalf("expected warm-udid-1 to be destroyed by Recycle")
	}
	if !otherStillExists {
		t.Fatalf("expected warm-udid-2 to remain untouched")
	}

	// Reconcile should run asynchronously and spawn a replacement warm clone.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if warmPool.CountsForTemplate(iosTmpl.ID).Warm > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected Recycle to trigger Reconcile and warm a fresh clone for %s", iosTmpl.ID)
}

func TestPromoteGoldenTemplateAtomicSwapAndRollback(t *testing.T) {
	env := setupTestEnv(t, testServerOptions{})
	oldGoldenUDID := "old-golden-udid"
	promotedUDID := "promoted-clone-udid"
	deviceName := "iPhone 17 Pro"
	runtimeStr := "iOS 26.4"
	expectedGoldenName := goldenTemplateName(deviceName, runtimeStr)

	env.fake.mu.Lock()
	env.fake.clones[oldGoldenUDID] = &fakeClone{Name: expectedGoldenName, Booted: true}
	env.fake.clones[promotedUDID] = &fakeClone{Name: "mote-sess-1", Booted: true}
	env.fake.mu.Unlock()

	// First test rollback when renaming the promoted simulator fails.
	env.fake.mu.Lock()
	env.fake.failRenameFor = map[string]string{promotedUDID: "simulated rename failure"}
	env.fake.mu.Unlock()

	if _, err := env.driver.PromoteIosSimulatorToGolden(promotedUDID, deviceName, runtimeStr); err == nil {
		t.Fatalf("expected error when promoted rename fails")
	}

	env.fake.mu.Lock()
	oldAfterRollback := env.fake.clones[oldGoldenUDID]
	promotedAfterRollback := env.fake.clones[promotedUDID]
	env.fake.failRenameFor = nil
	env.fake.mu.Unlock()
	if oldAfterRollback == nil || oldAfterRollback.Name != expectedGoldenName {
		t.Fatalf("old golden was not rolled back: %+v", oldAfterRollback)
	}
	if promotedAfterRollback == nil || promotedAfterRollback.Name != "mote-sess-1" {
		t.Fatalf("promoted clone state unexpected: %+v", promotedAfterRollback)
	}

	// Now test successful atomic swap.
	goldenName, err := env.driver.PromoteIosSimulatorToGolden(promotedUDID, deviceName, runtimeStr)
	if err != nil {
		t.Fatalf("PromoteIosSimulatorToGolden: %v", err)
	}
	if goldenName != expectedGoldenName {
		t.Fatalf("goldenName = %q; want %q", goldenName, expectedGoldenName)
	}

	env.fake.mu.Lock()
	_, oldExists := env.fake.clones[oldGoldenUDID]
	newGolden := env.fake.clones[promotedUDID]
	env.fake.mu.Unlock()
	if oldExists {
		t.Fatalf("expected old golden %s to be deleted after swap", oldGoldenUDID)
	}
	if newGolden == nil || newGolden.Name != expectedGoldenName || newGolden.Booted {
		t.Fatalf("expected promoted clone to be shutdown with name %q, got %+v", expectedGoldenName, newGolden)
	}
}

func TestTemplatesPromoteResetAndRecycleEndpoints(t *testing.T) {
	env := setupTestEnv(t, testServerOptions{})
	warmPool := NewWarmPoolManager(env.config, env.driver, env.hub, func() int {
		return env.manager.ActiveSessionCount()
	})
	env.manager.warmPool = warmPool

	// 1. GET /api/templates returns template metadata with hasGolden=false initially.
	resp, err := http.Get(env.server.URL + "/api/templates")
	if err != nil {
		t.Fatalf("GET /api/templates: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("GET /api/templates status = %d; want 200", resp.StatusCode)
	}
	var templates []TemplateInfo
	if err := json.NewDecoder(resp.Body).Decode(&templates); err != nil {
		t.Fatalf("decode templates: %v", err)
	}
	var iphone TemplateInfo
	for _, tmpl := range templates {
		if tmpl.Platform == "ios" && tmpl.Name == "iPhone 17 Pro" {
			iphone = tmpl
			break
		}
	}
	if iphone.ID == "" {
		t.Fatalf("iPhone 17 Pro template not found in %#v", templates)
	}
	if iphone.HasGolden {
		t.Fatalf("expected hasGolden=false initially")
	}

	// 2. Refuse promoting an Android session.
	status, androidSess := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "android", "name": "android-refuse", "record": false,
	})
	if status != 201 {
		t.Fatalf("create android session = %d %#v", status, androidSess)
	}
	androidID, _ := androidSess["id"].(string)
	status, errBody := env.requestJSON("POST", "/api/templates/promote", map[string]any{
		"sessionId": androidID,
	})
	if status != 400 || errBody["code"] != "UNSUPPORTED_PLATFORM" {
		t.Fatalf("expected 400 UNSUPPORTED_PLATFORM for android promote, got %d %#v", status, errBody)
	}
	_, _ = env.manager.StopSession(androidID)

	// 3. Refuse promoting an attached local iOS session.
	attachedID := "sess_attached_test"
	env.manager.mu.Lock()
	env.manager.records[attachedID] = &sessionRecord{
		state: sessionState{
			id:           attachedID,
			platform:     "ios",
			status:       "running",
			attached:     true,
			templateID:   iphone.ID,
			templateName: iphone.Name,
			runtime:      iphone.Runtime,
			udid:         "user-local-udid",
			deviceID:     "user-local-udid",
		},
	}
	env.manager.mu.Unlock()
	status, errBody = env.requestJSON("POST", "/api/templates/promote", map[string]any{
		"sessionId": attachedID,
	})
	if status != 400 || errBody["code"] != "ATTACHED_SESSION_UNSUPPORTED" {
		t.Fatalf("expected 400 ATTACHED_SESSION_UNSUPPORTED, got %d %#v", status, errBody)
	}
	env.manager.mu.Lock()
	delete(env.manager.records, attachedID)
	env.manager.mu.Unlock()

	// 4. Create an iOS clone session and promote it via POST /api/templates/promote.
	status, iosSess := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "ios", "device": "iPhone 17 Pro", "name": "golden-builder", "record": false, "noPool": true,
	})
	if status != 201 {
		t.Fatalf("create ios session = %d %#v", status, iosSess)
	}
	sessID, _ := iosSess["id"].(string)
	devMap, _ := iosSess["device"].(map[string]any)
	promotedUDID, _ := devMap["udid"].(string)

	status, promoResp := env.requestJSON("POST", "/api/templates/promote", map[string]any{
		"sessionId": sessID,
	})
	if status != 200 {
		t.Fatalf("POST /api/templates/promote = %d %#v", status, promoResp)
	}
	if promoResp["ok"] != true || promoResp["goldenUdid"] != promotedUDID {
		t.Fatalf("unexpected promote response: %#v", promoResp)
	}

	// Session must be removed without deleting the promoted UDID.
	if _, apiErr := env.manager.GetSession(sessID); apiErr == nil {
		t.Fatalf("expected promoted session %s to be removed", sessID)
	}
	env.fake.mu.Lock()
	clone, stillExists := env.fake.clones[promotedUDID]
	env.fake.mu.Unlock()
	if !stillExists || clone == nil || clone.Booted {
		t.Fatalf("expected promoted UDID %s to exist and be shutdown, got exists=%v clone=%+v", promotedUDID, stillExists, clone)
	}

	// 5. GET /api/templates now reports hasGolden=true for iPhone 17 Pro.
	resp2, err := http.Get(env.server.URL + "/api/templates")
	if err != nil {
		t.Fatalf("GET /api/templates #2: %v", err)
	}
	defer resp2.Body.Close()
	var afterTemplates []TemplateInfo
	if err := json.NewDecoder(resp2.Body).Decode(&afterTemplates); err != nil {
		t.Fatalf("decode templates #2: %v", err)
	}
	foundGolden := false
	for _, tmpl := range afterTemplates {
		if tmpl.ID == iphone.ID && tmpl.HasGolden && tmpl.GoldenUDID == promotedUDID {
			foundGolden = true
		}
	}
	if !foundGolden {
		t.Fatalf("expected iPhone 17 Pro to have golden UDID %s in %#v", promotedUDID, afterTemplates)
	}

	// 6. POST /api/warm-pool/recycle succeeds.
	status, recycleResp := env.requestJSON("POST", "/api/warm-pool/recycle", map[string]any{
		"device": "iPhone 17 Pro",
	})
	if status != 200 || recycleResp["ok"] != true {
		t.Fatalf("POST /api/warm-pool/recycle = %d %#v", status, recycleResp)
	}

	// 7. POST /api/templates/reset deletes the golden template.
	status, resetResp := env.requestJSON("POST", "/api/templates/reset", map[string]any{
		"device": "iPhone 17 Pro",
	})
	if status != 200 || resetResp["ok"] != true || resetResp["deleted"] != true {
		t.Fatalf("POST /api/templates/reset = %d %#v", status, resetResp)
	}
	env.fake.mu.Lock()
	_, afterResetExists := env.fake.clones[promotedUDID]
	env.fake.mu.Unlock()
	if afterResetExists {
		t.Fatalf("expected golden template %s to be deleted after reset", promotedUDID)
	}
}
