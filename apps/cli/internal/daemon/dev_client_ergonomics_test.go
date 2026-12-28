package daemon

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateSessionNoPoolBypassesWarmPool(t *testing.T) {
	env := setupTestEnv(t)
	templates, err := env.driver.ListTemplates()
	if err != nil {
		t.Fatalf("list templates: %v", err)
	}
	var iosTemplate DriverTemplate
	for _, tmpl := range templates {
		if tmpl.Platform == "ios" {
			iosTemplate = tmpl
			break
		}
	}
	if iosTemplate.ID == "" {
		t.Fatalf("no iOS template found")
	}

	warmPool := NewWarmPoolManager(env.config, env.driver, env.hub, func() int {
		return env.manager.ActiveSessionCount()
	})
	warmPool.mu.Lock()
	warmPool.ready = []warmEntry{{
		template:   iosTemplate,
		deviceID:   "warm-device-nopool",
		deviceName: iosTemplate.Name,
		udid:       "warm-udid-nopool",
		cloneName:  "warm-clone-nopool",
	}}
	warmPool.mu.Unlock()
	env.manager.warmPool = warmPool

	// Non-boolean noPool returns 400.
	status, bad := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "ios", "templateId": iosTemplate.ID, "name": "bad-nopool", "noPool": "yes", "record": false,
	})
	if status != 400 {
		t.Fatalf("expected 400 for non-bool noPool, got %d %#v", status, bad)
	}

	// noPool: true bypasses the warm pool, leaving the warm device available.
	status, bypassed := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "ios", "templateId": iosTemplate.ID, "name": "bypass-pool", "noPool": true, "record": false,
	})
	if status != 201 {
		t.Fatalf("noPool create = %d %#v", status, bypassed)
	}
	if bypassed["poolHit"] != false {
		t.Fatalf("expected poolHit=false with noPool=true, got %#v", bypassed["poolHit"])
	}
	if warmPool.TotalWarm() != 1 {
		t.Fatalf("expected warm pool entry to remain untouched, got %d", warmPool.TotalWarm())
	}

	// Default lease still claims from the warm pool.
	status, warm := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "ios", "templateId": iosTemplate.ID, "name": "use-pool", "record": false,
	})
	if status != 201 {
		t.Fatalf("warm create = %d %#v", status, warm)
	}
	if warm["poolHit"] != true {
		t.Fatalf("expected poolHit=true by default, got %#v", warm["poolHit"])
	}
}

func TestSessionAppBuildsExposedOnGetSession(t *testing.T) {
	env := setupTestEnv(t)
	status, created := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "ios", "templateId": "11111111-1111-4111-8111-111111111111", "name": "builds", "record": false,
	})
	if status != 201 {
		t.Fatalf("create session = %d %#v", status, created)
	}
	sessionID := created["id"].(string)

	env.manager.mu.Lock()
	rec := env.manager.records[sessionID]
	rec.state.appBuilds = map[string]AppBuildInfo{
		"com.example.app": {
			URL:     "https://builds.example.com/dev.tar.gz",
			Profile: "development-simulator",
		},
	}
	env.manager.mu.Unlock()

	status, got := env.requestJSON("GET", "/api/sessions/"+sessionID, nil)
	if status != 200 {
		t.Fatalf("get session = %d %#v", status, got)
	}
	appBuilds, _ := got["appBuilds"].(map[string]any)
	entry, _ := appBuilds["com.example.app"].(map[string]any)
	if entry["profile"] != "development-simulator" || entry["buildUrl"] != "https://builds.example.com/dev.tar.gz" {
		t.Fatalf("unexpected appBuilds on session: %#v", got["appBuilds"])
	}
}

func TestFilePushEndpointIOSAndAndroid(t *testing.T) {
	env := setupTestEnv(t)

	// Override CoreSimulator devices dir for iOS test.
	fakeSimDir := t.TempDir()
	oldSimDir := iosCoreSimulatorDevicesDir
	iosCoreSimulatorDevicesDir = fakeSimDir
	defer func() { iosCoreSimulatorDevicesDir = oldSimDir }()

	// iOS session.
	status, iosSession := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "ios", "templateId": "11111111-1111-4111-8111-111111111111", "name": "file-ios", "record": false,
	})
	if status != 201 {
		t.Fatalf("ios create = %d %#v", status, iosSession)
	}
	iosID := iosSession["id"].(string)
	devMap := iosSession["device"].(map[string]any)
	udid := devMap["udid"].(string)

	payload := []byte("hello ios downloads")
	req, reqErr := http.NewRequest(http.MethodPost, env.server.URL+"/api/sessions/"+iosID+"/files", bytes.NewReader(payload))
	if reqErr != nil {
		t.Fatal(reqErr)
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Filename", "../evil/sample file.txt")
	req.Header.Set("Authorization", "Bearer "+env.authToken)
	resp, doErr := http.DefaultClient.Do(req)
	if doErr != nil {
		t.Fatal(doErr)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("ios file push = %d %s", resp.StatusCode, string(bodyBytes))
	}
	var iosResp PushFileResult
	if err := json.Unmarshal(bodyBytes, &iosResp); err != nil {
		t.Fatal(err)
	}
	if !iosResp.OK || iosResp.Platform != "ios" || iosResp.Filename != "sample_file.txt" {
		t.Fatalf("unexpected ios file push resp: %#v", iosResp)
	}
	expectedIOSPath := filepath.Join(fakeSimDir, udid, "data", "Media", "Downloads", "sample_file.txt")
	if iosResp.RemotePath != expectedIOSPath {
		t.Fatalf("remotePath = %q, want %q", iosResp.RemotePath, expectedIOSPath)
	}
	written, err := os.ReadFile(expectedIOSPath)
	if err != nil || string(written) != string(payload) {
		t.Fatalf("written file = %q err=%v", string(written), err)
	}

	// When the iOS simulator has a FileProvider LocalStorage AppGroup container
	// ("On My iPhone" in Files.app / UIDocumentPickerViewController), push there instead.
	fpGroupDir := filepath.Join(fakeSimDir, udid, "data", "Containers", "Shared", "AppGroup", "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE")
	if err := os.MkdirAll(fpGroupDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fpGroupDir, iosContainerMetadataFile), []byte("bplist00...group.com.apple.FileProvider.LocalStorage..."), 0o644); err != nil {
		t.Fatal(err)
	}
	fpPayload := []byte("col1,col2\n1,2\n")
	fpReq, reqErr := http.NewRequest(http.MethodPost, env.server.URL+"/api/sessions/"+iosID+"/files", bytes.NewReader(fpPayload))
	if reqErr != nil {
		t.Fatal(reqErr)
	}
	fpReq.Header.Set("Content-Type", "application/octet-stream")
	fpReq.Header.Set("X-Filename", "flights.csv")
	fpReq.Header.Set("Authorization", "Bearer "+env.authToken)
	fpResp, doErr := http.DefaultClient.Do(fpReq)
	if doErr != nil {
		t.Fatal(doErr)
	}
	fpBody, _ := io.ReadAll(fpResp.Body)
	_ = fpResp.Body.Close()
	if fpResp.StatusCode != 200 {
		t.Fatalf("ios file provider push = %d %s", fpResp.StatusCode, string(fpBody))
	}
	var fpResult PushFileResult
	if err := json.Unmarshal(fpBody, &fpResult); err != nil {
		t.Fatal(err)
	}
	expectedFPPath := filepath.Join(fpGroupDir, iosFileProviderDirName, "flights.csv")
	if fpResult.RemotePath != expectedFPPath {
		t.Fatalf("file provider remotePath = %q, want %q", fpResult.RemotePath, expectedFPPath)
	}
	fpWritten, err := os.ReadFile(expectedFPPath)
	if err != nil || string(fpWritten) != string(fpPayload) {
		t.Fatalf("file provider written = %q err=%v", string(fpWritten), err)
	}

	// Missing filename returns 400.
	badReq, reqErr := http.NewRequest(http.MethodPost, env.server.URL+"/api/sessions/"+iosID+"/files", bytes.NewReader(payload))
	if reqErr != nil {
		t.Fatal(reqErr)
	}
	badReq.Header.Set("Authorization", "Bearer "+env.authToken)
	badResp, doErr := http.DefaultClient.Do(badReq)
	if doErr != nil {
		t.Fatal(doErr)
	}
	badBody, _ := io.ReadAll(badResp.Body)
	_ = badResp.Body.Close()
	if badResp.StatusCode != 400 {
		t.Fatalf("expected 400 without filename, got %d %s", badResp.StatusCode, string(badBody))
	}

	// Android session.
	status, androidSession := env.requestJSON("POST", "/api/sessions", map[string]any{
		"platform": "android", "name": "file-android", "record": false,
	})
	if status != 201 {
		t.Fatalf("android create = %d %#v", status, androidSession)
	}
	androidID := androidSession["id"].(string)

	androidReq, reqErr := http.NewRequest(http.MethodPost, env.server.URL+"/api/sessions/"+androidID+"/files?filename=doc.pdf", bytes.NewReader([]byte("%PDF-1.4")))
	if reqErr != nil {
		t.Fatal(reqErr)
	}
	androidReq.Header.Set("Content-Type", "application/octet-stream")
	androidReq.Header.Set("Authorization", "Bearer "+env.authToken)
	androidHTTPResp, doErr := http.DefaultClient.Do(androidReq)
	if doErr != nil {
		t.Fatal(doErr)
	}
	androidBody, _ := io.ReadAll(androidHTTPResp.Body)
	_ = androidHTTPResp.Body.Close()
	if androidHTTPResp.StatusCode != 200 {
		t.Fatalf("android file push = %d %s", androidHTTPResp.StatusCode, string(androidBody))
	}
	var androidResp PushFileResult
	if err := json.Unmarshal(androidBody, &androidResp); err != nil {
		t.Fatal(err)
	}
	if !androidResp.OK || androidResp.Platform != "android" || androidResp.RemotePath != "/sdcard/Download/doc.pdf" {
		t.Fatalf("unexpected android file push resp: %#v", androidResp)
	}
	calls := env.fake.snapshotCalls()
	sawPush := false
	for _, c := range calls {
		joined := strings.Join(c.Args, " ")
		if strings.HasSuffix(c.Command, "adb") && strings.Contains(joined, "push ") && strings.Contains(joined, "/sdcard/Download/doc.pdf") {
			sawPush = true
			break
		}
	}
	if !sawPush {
		t.Fatalf("expected adb push to /sdcard/Download/doc.pdf, calls=%#v", calls)
	}
}

func TestFindSystemAlertExpoDevClientGotItAndDismiss(t *testing.T) {
	gotItElements := []AxElement{
		{Ref: "@e1", Role: "AXStaticText", Label: "Expo Go development build", Enabled: true, Frame: AxElementFrame{X: 10, Y: 100, W: 300, H: 40}},
		{Ref: "@e2", Role: "AXButton", Label: "Got it", Enabled: true, Frame: AxElementFrame{X: 10, Y: 200, W: 100, H: 44}},
	}
	btn := FindSystemAlertButton(gotItElements)
	if btn == nil || btn.Label != "Got it" {
		t.Fatalf("expected Expo Dev Client Got it button, got %+v", btn)
	}

	dismissElements := []AxElement{
		{Ref: "@e1", Role: "AXStaticText", Label: "Shake your device for developer menu", Enabled: true, Frame: AxElementFrame{X: 10, Y: 100, W: 300, H: 40}},
		{Ref: "@e2", Role: "AXButton", Label: "Dismiss", Enabled: true, Frame: AxElementFrame{X: 10, Y: 200, W: 100, H: 44}},
	}
	btn = FindSystemAlertButton(dismissElements)
	if btn == nil || btn.Label != "Dismiss" {
		t.Fatalf("expected Expo Dev Client Dismiss button, got %+v", btn)
	}

	// Non-Expo screen must NOT auto-tap "Got it".
	regularElements := []AxElement{
		{Ref: "@e1", Role: "AXStaticText", Label: "Welcome to DemoApp", Enabled: true, Frame: AxElementFrame{X: 10, Y: 100, W: 300, H: 40}},
		{Ref: "@e2", Role: "AXButton", Label: "Got it", Enabled: true, Frame: AxElementFrame{X: 10, Y: 200, W: 100, H: 44}},
	}
	if btn := FindSystemAlertButton(regularElements); btn != nil {
		t.Fatalf("expected nil for non-Expo Got it button, got %+v", btn)
	}
}
