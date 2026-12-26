package simslim

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDisabledStoreRoundTripAndMerge(t *testing.T) {
	origRoot := disabledStoreRoot
	disabledStoreRoot = t.TempDir()
	defer func() { disabledStoreRoot = origRoot }()

	udid := "11111111-2222-3333-4444-555555555555"
	// Missing file returns empty map without error.
	got, err := ReadDisabledStore(udid)
	if err != nil {
		t.Fatalf("ReadDisabledStore missing: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected empty map, got %v", got)
	}

	// Write initial entries including an unrelated label and an explicit false.
	if err := WriteDisabledStore(udid, []string{"com.apple.chronod", "com.custom.unrelated"}, []string{"com.apple.explicit.on"}); err != nil {
		t.Fatalf("WriteDisabledStore 1: %v", err)
	}
	// Merge a second write: re-enable chronod, disable siri, ensure unrelated & explicit false stay intact.
	if err := WriteDisabledStore(udid, []string{"com.apple.siriactionsd"}, []string{"com.apple.chronod"}); err != nil {
		t.Fatalf("WriteDisabledStore 2: %v", err)
	}

	entries, err := ReadStoreEntries(udid)
	if err != nil {
		t.Fatalf("ReadStoreEntries: %v", err)
	}
	if !entries["com.custom.unrelated"] {
		t.Errorf("expected unrelated label to remain disabled")
	}
	if val, ok := entries["com.apple.explicit.on"]; !ok || val {
		t.Errorf("expected explicit false entry to be preserved, got ok=%v val=%v", ok, val)
	}
	if val, ok := entries["com.apple.chronod"]; !ok || val {
		t.Errorf("expected chronod to be re-enabled (false), got ok=%v val=%v", ok, val)
	}
	if !entries["com.apple.siriactionsd"] {
		t.Errorf("expected siriactionsd to be disabled")
	}

	disabled, err := ReadDisabledStore(udid)
	if err != nil {
		t.Fatalf("ReadDisabledStore: %v", err)
	}
	if disabled["com.apple.chronod"] || !disabled["com.apple.siriactionsd"] {
		t.Errorf("unexpected disabled map: %v", disabled)
	}

	// Deterministic encoding.
	b1 := EncodeStoreEntries(entries)
	b2 := EncodeStoreEntries(entries)
	if !bytes.Equal(b1, b2) {
		t.Errorf("EncodeStoreEntries not deterministic")
	}
}

func TestFeaturesCoveredByManagedSet(t *testing.T) {
	managed := ManagedSet()
	for _, f := range Features {
		for _, l := range f.Labels {
			if !managed[l] {
				t.Errorf("feature %q references unmanaged label %q", f.ID, l)
			}
		}
	}
	resolved, err := ResolveFeatures([]string{"push", "storekit"})
	if err != nil || len(resolved) != 2 {
		t.Fatalf("ResolveFeatures failed: err=%v len=%d", err, len(resolved))
	}
	if _, err := ResolveFeatures([]string{"no-such-feature"}); err == nil {
		t.Errorf("expected error for unknown feature")
	}
	diag := DiagnoseFeatures(resolved, map[string]bool{"com.apple.apsd": true})
	if diag.OK || len(diag.Features) != 2 || diag.Features[0].OK {
		t.Errorf("unexpected DiagnoseFeatures result: %+v", diag)
	}
}

func TestProfileDesiredAndDelta(t *testing.T) {
	// Store and iCloud share com.apple.amsaccountsd; excepting store must keep it enabled.
	p := NewProfile([]string{"store"}, []string{"com.apple.chronod"})
	desired := p.Desired()
	if desired["com.apple.apsd"] {
		t.Errorf("expected apsd to be kept enabled by excepted store category")
	}
	if desired["com.apple.amsaccountsd"] {
		t.Errorf("expected shared amsaccountsd to be kept enabled by excepted store category")
	}
	if desired["com.apple.chronod"] {
		t.Errorf("expected chronod to be kept enabled by Keep list")
	}
	if !desired["com.apple.PosterBoard"] {
		t.Errorf("expected PosterBoard to be disabled")
	}

	// Delta must never touch unmanaged labels.
	current := map[string]bool{
		"com.unmanaged.daemon": true,
		"com.apple.apsd":       true,
	}
	toDisable, toEnable := Delta(current, desired, ManagedSet())
	for _, l := range toEnable {
		if l == "com.unmanaged.daemon" {
			t.Errorf("Delta must not re-enable unmanaged label")
		}
	}
	foundApsd := false
	for _, l := range toEnable {
		if l == "com.apple.apsd" {
			foundApsd = true
		}
	}
	if !foundApsd {
		t.Errorf("expected apsd in toEnable")
	}
	if len(toDisable) == 0 {
		t.Errorf("expected non-empty toDisable")
	}
}

func TestSupportsPersistentOverridesAndPreBootSlim(t *testing.T) {
	cases := map[string]bool{
		"com.apple.CoreSimulator.SimRuntime.iOS-17-5": false,
		"com.apple.CoreSimulator.SimRuntime.iOS-18-4": false,
		"com.apple.CoreSimulator.SimRuntime.iOS-18-5": true,
		"com.apple.CoreSimulator.SimRuntime.iOS-26-4": true,
		"com.apple.CoreSimulator.SimRuntime.iOS-27-2": true,
		"": true,
	}
	for rt, want := range cases {
		if got := SupportsPersistentOverrides(rt); got != want {
			t.Errorf("SupportsPersistentOverrides(%q) = %v, want %v", rt, got, want)
		}
	}

	origRoot := disabledStoreRoot
	disabledStoreRoot = t.TempDir()
	defer func() { disabledStoreRoot = origRoot }()

	udid := "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE"
	n, err := PreBootSlim(udid, "com.apple.CoreSimulator.SimRuntime.iOS-27-2", NewProfile(nil, nil))
	if err != nil {
		t.Fatalf("PreBootSlim: %v", err)
	}
	if n < 50 {
		t.Errorf("expected >=50 disabled daemons, got %d", n)
	}
	disabled, err := ReadDisabledStore(udid)
	if err != nil {
		t.Fatalf("ReadDisabledStore: %v", err)
	}
	if !disabled["com.apple.PosterBoard"] || !disabled["com.apple.chronod"] {
		t.Errorf("expected PosterBoard and chronod to be written to disabled.plist")
	}
}

func TestDyldCacheDiagnostics(t *testing.T) {
	tmp := t.TempDir()
	runtimeRootPresent := filepath.Join(tmp, "rt-present")
	runtimeRootMissing := filepath.Join(tmp, "rt-missing")
	hostCacheBase := filepath.Join(tmp, "host-cache")
	_ = os.MkdirAll(filepath.Join(runtimeRootPresent, "System/Library/Caches/com.apple.dyld"), 0o755)
	_ = os.WriteFile(filepath.Join(runtimeRootPresent, "System/Library/Caches/com.apple.dyld/dyld_sim_shared_cache_arm64"), []byte("ok"), 0o644)
	_ = os.MkdirAll(runtimeRootMissing, 0o755)
	_ = os.MkdirAll(filepath.Join(hostCacheBase, "26B131"), 0o755)

	origDirs := hostDyldCacheDirs
	hostDyldCacheDirs = []string{hostCacheBase}
	defer func() { hostDyldCacheDirs = origDirs }()

	jsonOut := []byte(`{"runtimes":[
		{"identifier":"com.apple.CoreSimulator.SimRuntime.iOS-27-2","name":"iOS 27.2","runtimeRoot":"` + runtimeRootPresent + `","buildversion":"24B8117","isAvailable":true},
		{"identifier":"com.apple.CoreSimulator.SimRuntime.iOS-26-4","name":"iOS 26.4","runtimeRoot":"` + runtimeRootMissing + `","buildversion":"23E244","isAvailable":true}
	]}`)

	statuses, err := checkRuntimesDyldCacheFromJSON(jsonOut, "26B131")
	if err != nil {
		t.Fatalf("checkRuntimesDyldCacheFromJSON: %v", err)
	}
	if len(statuses) != 2 {
		t.Fatalf("expected 2 statuses, got %d", len(statuses))
	}
	// Sorted by runtimeID: iOS-26-4 first, iOS-27-2 second.
	if !statuses[0].Missing || statuses[0].UpdateCommand != "xcrun simctl runtime dyld_shared_cache update com.apple.CoreSimulator.SimRuntime.iOS-26-4" {
		t.Errorf("expected iOS 26.4 missing with update cmd, got %+v", statuses[0])
	}
	if statuses[1].Missing {
		t.Errorf("expected iOS 27.2 present, got %+v", statuses[1])
	}
}

func TestMeasureAndFootprintParsing(t *testing.T) {
	ps := `  PID  PPID  %CPU COMM
  100     1   0.5 /usr/libexec/launchd_sim
  101   100   2.5 /Runtime/SpringBoard
  102   101   1.0 /Runtime/sharingd
  200     1   5.0 /usr/bin/other
`
	snap := parsePS(ps)
	fp := map[int]int64{100: 10 << 20, 101: 80 << 20, 102: 20 << 20, 200: 500 << 20}
	m := measureTree(100, snap, fp)
	if m.Processes != 3 || m.Bytes != 110<<20 || m.CPU != 4.0 {
		t.Errorf("unexpected measureTree: %+v", m)
	}

	healthyOut := `  Dirty  Clean  Reclaimable  Regions  Category
  848 KB    0 B          0 B       12  __DATA_CONST`
	if dirty, ok := ParseFootprintDataConstDirty(healthyOut); !ok || dirty > sharedCacheUnsharedThreshold {
		t.Errorf("expected healthy __DATA_CONST <= threshold, got ok=%v dirty=%d", ok, dirty)
	}

	unsharedOut := `  Dirty  Clean  Reclaimable  Regions  Category
  88.0 MB   0 B          0 B       12  __DATA_CONST`
	if dirty, ok := ParseFootprintDataConstDirty(unsharedOut); !ok || dirty <= sharedCacheUnsharedThreshold {
		t.Errorf("expected unshared __DATA_CONST > threshold, got ok=%v dirty=%d", ok, dirty)
	}
}

func TestSanitizeClonedDevice(t *testing.T) {
	root := t.TempDir()
	srcUDID := "11111111-1111-1111-1111-111111111111"
	dstUDID := "22222222-2222-2222-2222-222222222222"
	srcData := filepath.Join(root, srcUDID, "data")
	dstData := filepath.Join(root, dstUDID, "data")

	// Create clone directory with stale caches, LaunchServices, FrontBoard, plist, symlink, and user app.
	_ = os.MkdirAll(srcData, 0o755)
	_ = os.MkdirAll(filepath.Join(dstData, "Library", "Caches", "old"), 0o755)
	_ = os.WriteFile(filepath.Join(dstData, "Library", "Caches", "old", "a.bin"), []byte("x"), 0o644)
	_ = os.MkdirAll(filepath.Join(dstData, "var", "db", "lsd"), 0o755)
	_ = os.WriteFile(filepath.Join(dstData, "var", "db", "lsd", "com.apple.LaunchServices-123.csstore"), []byte("stale"), 0o644)
	_ = os.MkdirAll(filepath.Join(dstData, "Library", "FrontBoard"), 0o755)
	_ = os.WriteFile(filepath.Join(dstData, "Library", "FrontBoard", "applicationState.db"), []byte("stale"), 0o644)
	_ = os.MkdirAll(filepath.Join(dstData, "Library", "Preferences"), 0o755)
	plistPath := filepath.Join(dstData, "Library", "Preferences", "wallpaper.plist")
	_ = os.WriteFile(plistPath, []byte("<string>/Devices/"+srcUDID+"/data/img.png</string>"), 0o644)
	linkPath := filepath.Join(dstData, "Library", "stale-link")
	_ = os.Symlink(filepath.Join(srcData, "Library", "Preferences"), linkPath)
	appFile := filepath.Join(dstData, "Containers", "Bundle", "Application", "MyApp.app", "Info.plist")
	_ = os.MkdirAll(filepath.Dir(appFile), 0o755)
	_ = os.WriteFile(appFile, []byte("keep-me"), 0o644)

	if err := SanitizeClonedDevice(srcUDID, dstUDID, srcData, dstData); err != nil {
		t.Fatalf("SanitizeClonedDevice: %v", err)
	}

	if _, err := os.Stat(filepath.Join(dstData, "var", "db", "lsd", "com.apple.LaunchServices-123.csstore")); !os.IsNotExist(err) {
		t.Errorf("expected LaunchServices .csstore to be removed")
	}
	if _, err := os.Stat(filepath.Join(dstData, "Library", "FrontBoard", "applicationState.db")); !os.IsNotExist(err) {
		t.Errorf("expected FrontBoard db to be removed")
	}
	if entries, _ := os.ReadDir(filepath.Join(dstData, "Library", "Caches")); len(entries) != 0 {
		t.Errorf("expected Library/Caches to be emptied")
	}
	plistBytes, _ := os.ReadFile(plistPath)
	if !strings.Contains(string(plistBytes), dstUDID) || strings.Contains(string(plistBytes), srcUDID) {
		t.Errorf("expected plist to be rebased to %s, got %q", dstUDID, string(plistBytes))
	}
	target, err := os.Readlink(linkPath)
	if err != nil || !strings.Contains(target, dstUDID) || strings.Contains(target, srcUDID) {
		t.Errorf("expected symlink to be rebased to %s, got %q (err=%v)", dstUDID, target, err)
	}
	if got, err := os.ReadFile(appFile); err != nil || string(got) != "keep-me" {
		t.Errorf("expected installed app file to be preserved")
	}
}

func TestAutoPlanAndJobPlist(t *testing.T) {
	jobs := map[string]map[string]any{
		"com.apple.apsd": {
			"Label":        "com.apple.apsd",
			"MachServices": map[string]any{"com.apple.apsd": true},
			"RunAtLoad":    true,
			"ProcessType":  "Adaptive",
		},
		"com.apple.someondemand": {
			"Label":               "com.apple.someondemand",
			"MachServices":        map[string]any{"com.apple.someondemand": true},
			"EnablePressuredExit": true,
		},
		"com.apple.nsurlsessiond": {
			"Label":               "com.apple.nsurlsessiond",
			"MachServices":        map[string]any{"com.apple.nsurlsessiond": true},
			"EnablePressuredExit": true,
		},
	}
	desired := map[string]bool{"com.apple.apsd": true}
	plan := planAuto(jobs, desired, func(string) bool { return false })
	if len(plan.slimmed) != 1 || plan.slimmed[0].label != "com.apple.apsd" {
		t.Fatalf("unexpected slimmed plan: %+v", plan.slimmed)
	}
	if len(plan.onDemand) != 1 || plan.onDemand[0].label != "com.apple.someondemand" {
		t.Fatalf("unexpected onDemand plan (nsurlsessiond must be kept): %+v", plan.onDemand)
	}
	env := autoEnv{lib: "/data/Library/simslim/libauto.dylib", dir: "/data/Library/simslim", idle: 30, categories: labelCategories()}
	rebuilt := env.job(plan.slimmed[0])
	if rebuilt["Label"] != autoJobPrefix+"com.apple.apsd" {
		t.Errorf("unexpected replacement label: %v", rebuilt["Label"])
	}
	if _, hasRunAtLoad := rebuilt["RunAtLoad"]; hasRunAtLoad {
		t.Errorf("expected RunAtLoad trigger to be dropped")
	}
	if rebuilt["POSIXSpawnType"] != "Interactive" {
		t.Errorf("expected Adaptive ProcessType to become Interactive POSIXSpawnType")
	}
	ev := rebuilt["EnvironmentVariables"].(map[string]any)
	if !strings.Contains(ev["SIMSLIM_AUTO_PROXIES"].(string), "SpringBoard") {
		t.Errorf("expected apsd proxy env var to include SpringBoard, got %v", ev["SIMSLIM_AUTO_PROXIES"])
	}
	xmlBytes := encodePlist(rebuilt)
	if !strings.Contains(string(xmlBytes), "DYLD_INSERT_LIBRARIES") {
		t.Errorf("expected encoded plist to contain DYLD_INSERT_LIBRARIES")
	}
}
