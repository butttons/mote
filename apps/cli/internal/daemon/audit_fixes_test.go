package daemon

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

func fillAndroidXML(value string, includeField bool) string {
	field := ""
	if includeField {
		field = fmt.Sprintf(`<node index="1" text="%s" resource-id="com.app:id/email" class="android.widget.EditText" content-desc="Email input" enabled="true" bounds="[100,600][980,700]" />`, value)
	}
	return `<?xml version='1.0' encoding='UTF-8' standalone='yes' ?>
<hierarchy rotation="0">
  <node index="0" text="" resource-id="" class="android.widget.FrameLayout" content-desc="" enabled="true" bounds="[0,0][1080,2400]">
    ` + field + `
  </node>
</hierarchy>`
}

func alertAndroidXML() string {
	return `<?xml version='1.0' encoding='UTF-8' standalone='yes' ?>
<hierarchy rotation="0">
  <node index="0" text="" resource-id="" class="android.widget.FrameLayout" content-desc="" enabled="true" bounds="[0,0][1080,2400]">
    <node index="0" text="Allow app to track your activity?" resource-id="" class="android.widget.TextView" content-desc="" enabled="true" bounds="[40,300][1040,340]" />
    <node index="1" text="Allow" resource-id="" class="android.widget.Button" content-desc="" enabled="true" bounds="[40,420][1040,464]" />
    <node index="2" text="Ask App Not to Track" resource-id="" class="android.widget.Button" content-desc="" enabled="true" bounds="[40,370][1040,414]" />
  </node>
</hierarchy>`
}

func appContentAndroidXML() string {
	return defaultAndroidAXXML
}

func TestFillSkipsClearOnEmptyFieldAndVerifies(t *testing.T) {
	t.Run("empty field skips clear and verifies", func(t *testing.T) {
		var mu sync.Mutex
		dumpCalls := 0
		axHub := NewAxTreeHub(AxTreeHubOptions{
			DumpAndroidXml: func(serial string) (string, error) {
				mu.Lock()
				defer mu.Unlock()
				dumpCalls++
				if dumpCalls == 1 {
					return fillAndroidXML("", true), nil
				}
				return fillAndroidXML("Hi", true), nil
			},
		})
		env := setupTestEnv(t, testServerOptions{axTreeHub: axHub})
		status, created := env.requestJSON("POST", "/api/sessions", map[string]any{
			"platform": "android", "templateId": "Pixel_8_API_36", "name": "fill-empty", "record": false,
		})
		if status != 201 {
			t.Fatalf("create = %d %#v", status, created)
		}
		sessionID := created["id"].(string)

		status, filled := env.requestJSON("POST", "/api/sessions/"+sessionID+"/fill", map[string]any{
			"selector": "Email input", "text": "Hi",
		})
		if status != 200 || filled["ok"] != true {
			t.Fatalf("fill = %d %#v", status, filled)
		}
		if filled["verified"] != true {
			t.Fatalf("fill verified = %#v; want true", filled["verified"])
		}
		if _, hasWarning := filled["warning"]; hasWarning {
			t.Fatalf("fill unexpected warning: %#v", filled["warning"])
		}
		calls := env.androidShell.snapshotCalls()
		sawText := false
		for _, call := range calls {
			if strings.Contains(call, "keycombination") || strings.Contains(call, "KEYCODE_DEL") {
				t.Fatalf("fill on empty field should not send clear sequence, calls=%#v", calls)
			}
			if strings.Contains(call, "input text") {
				sawText = true
			}
		}
		if !sawText {
			t.Fatalf("fill did not type text, calls=%#v", calls)
		}
	})

	t.Run("non-empty field still clears", func(t *testing.T) {
		var mu sync.Mutex
		dumpCalls := 0
		axHub := NewAxTreeHub(AxTreeHubOptions{
			DumpAndroidXml: func(serial string) (string, error) {
				mu.Lock()
				defer mu.Unlock()
				dumpCalls++
				if dumpCalls == 1 {
					return fillAndroidXML("Old", true), nil
				}
				return fillAndroidXML("New", true), nil
			},
		})
		env := setupTestEnv(t, testServerOptions{axTreeHub: axHub})
		status, created := env.requestJSON("POST", "/api/sessions", map[string]any{
			"platform": "android", "templateId": "Pixel_8_API_36", "name": "fill-existing", "record": false,
		})
		if status != 201 {
			t.Fatalf("create = %d %#v", status, created)
		}
		sessionID := created["id"].(string)

		status, filled := env.requestJSON("POST", "/api/sessions/"+sessionID+"/fill", map[string]any{
			"selector": "Email input", "text": "New",
		})
		if status != 200 || filled["ok"] != true || filled["verified"] != true {
			t.Fatalf("fill = %d %#v", status, filled)
		}
		calls := env.androidShell.snapshotCalls()
		sawClear := false
		for _, call := range calls {
			if strings.Contains(call, "input keycombination KEYCODE_CTRL_LEFT KEYCODE_A") {
				sawClear = true
			}
		}
		if !sawClear {
			t.Fatalf("fill on non-empty field did not clear, calls=%#v", calls)
		}
	})

	t.Run("vanished field with missing text warns", func(t *testing.T) {
		var mu sync.Mutex
		dumpCalls := 0
		axHub := NewAxTreeHub(AxTreeHubOptions{
			DumpAndroidXml: func(serial string) (string, error) {
				mu.Lock()
				defer mu.Unlock()
				dumpCalls++
				if dumpCalls == 1 {
					return fillAndroidXML("", true), nil
				}
				return fillAndroidXML("", false), nil
			},
		})
		env := setupTestEnv(t, testServerOptions{axTreeHub: axHub})
		status, created := env.requestJSON("POST", "/api/sessions", map[string]any{
			"platform": "android", "templateId": "Pixel_8_API_36", "name": "fill-vanished", "record": false,
		})
		if status != 201 {
			t.Fatalf("create = %d %#v", status, created)
		}
		sessionID := created["id"].(string)

		status, filled := env.requestJSON("POST", "/api/sessions/"+sessionID+"/fill", map[string]any{
			"selector": "Email input", "text": "Lost text",
		})
		if status != 200 || filled["ok"] != true {
			t.Fatalf("fill = %d %#v", status, filled)
		}
		if filled["verified"] != false {
			t.Fatalf("fill verified = %#v; want false", filled["verified"])
		}
		warning, _ := filled["warning"].(string)
		if !strings.Contains(warning, "may not have stuck") || !strings.Contains(warning, "Lost text") {
			t.Fatalf("fill warning = %q", warning)
		}
	})
}

func TestAutoDismissAlertsDuringSnapshotAndWait(t *testing.T) {
	t.Run("snapshot", func(t *testing.T) {
		var mu sync.Mutex
		frames := []string{appContentAndroidXML()}
		index := 0
		axHub := NewAxTreeHub(AxTreeHubOptions{
			DumpAndroidXml: func(serial string) (string, error) {
				mu.Lock()
				defer mu.Unlock()
				if len(frames) == 0 {
					return appContentAndroidXML(), nil
				}
				if index >= len(frames) {
					return frames[len(frames)-1], nil
				}
				frame := frames[index]
				index++
				return frame, nil
			},
		})
		env := setupTestEnv(t, testServerOptions{axTreeHub: axHub})
		status, created := env.requestJSON("POST", "/api/sessions", map[string]any{
			"platform": "android", "templateId": "Pixel_8_API_36", "name": "alert-snapshot", "record": false, "autoDismissAlerts": true,
		})
		if status != 201 {
			t.Fatalf("create = %d %#v", status, created)
		}
		sessionID := created["id"].(string)

		mu.Lock()
		frames = []string{alertAndroidXML(), appContentAndroidXML()}
		index = 0
		mu.Unlock()
		env.server.AxTreeHub.InvalidateSnapshotCache(sessionID)

		status, snap := env.requestJSON("GET", "/api/sessions/"+sessionID+"/snapshot", nil)
		if status != 200 || snap["ok"] != true {
			t.Fatalf("snapshot = %d %#v", status, snap)
		}
		dismissed, ok := snap["dismissedAlerts"].([]any)
		if !ok || len(dismissed) != 1 || dismissed[0] != "Ask App Not to Track" {
			t.Fatalf("dismissedAlerts = %#v", snap["dismissedAlerts"])
		}
		elements, _ := snap["elements"].([]any)
		foundApp := false
		for _, raw := range elements {
			element, _ := raw.(map[string]any)
			if element["label"] == "Continue" {
				foundApp = true
			}
			if element["label"] == "Ask App Not to Track" {
				t.Fatalf("snapshot returned alert after dismissal: %#v", snap)
			}
		}
		if !foundApp {
			t.Fatalf("snapshot was not refreshed after dismissing alert: %#v", snap)
		}
		calls := env.androidShell.snapshotCalls()
		sawTap := false
		for _, call := range calls {
			if strings.HasPrefix(call, "input tap ") {
				sawTap = true
				break
			}
		}
		if !sawTap {
			t.Fatalf("auto-dismiss did not tap via native input, calls=%#v", calls)
		}
		activity, apiErr := env.manager.Activity(sessionID)
		if apiErr != nil {
			t.Fatalf("activity: %v", apiErr)
		}
		foundActivity := false
		for _, entry := range activity {
			if entry.Command == "auto-dismiss-alert" && entry.Kind == "tap" && entry.Status == "ok" && entry.Args == "Ask App Not to Track" {
				foundActivity = true
			}
		}
		if !foundActivity {
			t.Fatalf("auto-dismiss activity missing: %#v", activity)
		}
	})

	t.Run("wait", func(t *testing.T) {
		var mu sync.Mutex
		frames := []string{appContentAndroidXML()}
		index := 0
		axHub := NewAxTreeHub(AxTreeHubOptions{
			DumpAndroidXml: func(serial string) (string, error) {
				mu.Lock()
				defer mu.Unlock()
				if len(frames) == 0 {
					return appContentAndroidXML(), nil
				}
				if index >= len(frames) {
					return frames[len(frames)-1], nil
				}
				frame := frames[index]
				index++
				return frame, nil
			},
		})
		env := setupTestEnv(t, testServerOptions{axTreeHub: axHub})
		status, created := env.requestJSON("POST", "/api/sessions", map[string]any{
			"platform": "android", "templateId": "Pixel_8_API_36", "name": "alert-wait", "record": false, "autoDismissAlerts": true,
		})
		if status != 201 {
			t.Fatalf("create = %d %#v", status, created)
		}
		sessionID := created["id"].(string)

		mu.Lock()
		frames = []string{alertAndroidXML(), appContentAndroidXML()}
		index = 0
		mu.Unlock()
		env.server.AxTreeHub.InvalidateSnapshotCache(sessionID)

		status, waited := env.requestJSON("POST", "/api/sessions/"+sessionID+"/wait", map[string]any{
			"text": "Ask App Not to Track", "timeoutMs": 1000,
		})
		if status != 200 || waited["ok"] != true {
			t.Fatalf("wait = %d %#v", status, waited)
		}
		dismissed, ok := waited["dismissedAlerts"].([]any)
		if !ok || len(dismissed) != 1 || dismissed[0] != "Ask App Not to Track" {
			t.Fatalf("wait dismissedAlerts = %#v", waited["dismissedAlerts"])
		}
		elements, _ := waited["elements"].([]any)
		foundContinue := false
		for _, raw := range elements {
			element, _ := raw.(map[string]any)
			if element["label"] == "Continue" {
				foundContinue = true
			}
		}
		if !foundContinue {
			t.Fatalf("wait elements were not refreshed after dismissal: %#v", waited)
		}
	})
}

func TestFindActivityMarkerKindIsFind(t *testing.T) {
	env := setupTestEnv(t)
	status, created := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "android", "templateId": "Pixel_8_API_36", "name": "find-kind", "record": false,
	})
	if status != 201 {
		t.Fatalf("create = %d %#v", status, created)
	}
	sessionID := created["id"].(string)

	status, found := env.requestJSON("POST", "/api/sessions/"+sessionID+"/find", map[string]any{
		"text": "Continue",
	})
	if status != 200 || found["exists"] != true {
		t.Fatalf("find = %d %#v", status, found)
	}
	activity, apiErr := env.manager.Activity(sessionID)
	if apiErr != nil {
		t.Fatalf("activity: %v", apiErr)
	}
	foundEntry := false
	for _, entry := range activity {
		if entry.Command == "find" && entry.Status == "ok" {
			foundEntry = true
			if entry.Kind != "find" {
				t.Fatalf("find activity kind = %q; want find", entry.Kind)
			}
		}
	}
	if !foundEntry {
		t.Fatalf("find activity entry missing: %#v", activity)
	}
}

func TestCreateSessionReportsPoolHit(t *testing.T) {
	env := setupTestEnv(t)
	templates, err := env.driver.ListTemplates()
	if err != nil {
		t.Fatalf("list templates: %v", err)
	}
	var iosTemplate DriverTemplate
	foundTemplate := false
	for _, template := range templates {
		if template.Platform == "ios" {
			iosTemplate = template
			foundTemplate = true
			break
		}
	}
	if !foundTemplate {
		t.Fatalf("no iOS template in %#v", templates)
	}

	warmPool := NewWarmPoolManager(env.config, env.driver, env.hub, func() int {
		return env.manager.ActiveSessionCount()
	})
	warmPool.mu.Lock()
	warmPool.ready = []warmEntry{{
		template:   iosTemplate,
		deviceID:   "warm-device-1",
		deviceName: iosTemplate.Name,
		udid:       "warm-udid-1",
		cloneName:  "warm-clone-1",
	}}
	warmPool.mu.Unlock()
	env.manager.warmPool = warmPool

	status, warm := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "ios", "templateId": iosTemplate.ID, "name": "pool-hit", "record": false,
	})
	if status != 201 {
		t.Fatalf("warm create = %d %#v", status, warm)
	}
	if warm["poolHit"] != true {
		t.Fatalf("warm lease poolHit = %#v; want true", warm["poolHit"])
	}

	status, cold := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "ios", "templateId": iosTemplate.ID, "name": "pool-miss", "record": false,
	})
	if status != 201 {
		t.Fatalf("cold create = %d %#v", status, cold)
	}
	if cold["poolHit"] != false {
		t.Fatalf("cold lease poolHit = %#v; want false", cold["poolHit"])
	}
}
