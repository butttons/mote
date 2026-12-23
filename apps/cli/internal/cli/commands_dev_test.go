package cli

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/butttons/mote/apps/cli/internal/client"
)

func TestCreateDeltaAppArchive(t *testing.T) {
	dir := t.TempDir()
	appDir := filepath.Join(dir, "Demo.app")
	if err := os.MkdirAll(filepath.Join(appDir, "Assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "Demo"), []byte("binary-v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "Info.plist"), []byte("<plist>v1</plist>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "Assets", "bg.png"), []byte("png-data"), 0o644); err != nil {
		t.Fatal(err)
	}

	prev, err := computeAppManifest(appDir)
	if err != nil {
		t.Fatal(err)
	}

	// Modify one file and add one file; leave Info.plist and Assets/bg.png untouched.
	if err := os.WriteFile(filepath.Join(appDir, "Demo"), []byte("binary-v2"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "Demo.debug.dylib"), []byte("dylib-v2"), 0o755); err != nil {
		t.Fatal(err)
	}

	curr, err := computeAppManifest(appDir)
	if err != nil {
		t.Fatal(err)
	}

	archivePath, filename, size, changed, err := createDeltaAppArchive(appDir, prev, curr)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(archivePath)

	if filename != "Demo.app.delta.tar.gz" {
		t.Fatalf("filename = %q, want Demo.app.delta.tar.gz", filename)
	}
	if size <= 0 {
		t.Fatalf("size = %d, want > 0", size)
	}
	if changed != 2 {
		t.Fatalf("changed = %d, want 2", changed)
	}

	names := listTarGzEntries(t, archivePath)
	want := []string{"Demo.app/Demo", "Demo.app/Demo.debug.dylib"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("delta entries = %v, want %v", names, want)
	}
}

func TestUploadAppBundleWithFallback_DeltaNoBaseRetriesFull(t *testing.T) {
	dir := t.TempDir()
	appDir := filepath.Join(dir, "Demo.app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "Demo"), []byte("v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	prev, err := computeAppManifest(appDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "Demo"), []byte("v2"), 0o755); err != nil {
		t.Fatal(err)
	}
	curr, err := computeAppManifest(appDir)
	if err != nil {
		t.Fatal(err)
	}

	var queries []string
	var filenames []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		filenames = append(filenames, r.Header.Get("X-Filename"))
		if r.URL.Query().Get("delta") == "true" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{
					"code":    "DELTA_NO_BASE",
					"message": "no base app installed yet",
				},
			})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer srv.Close()

	hosts := []client.Host{{URL: srv.URL, Name: "test"}}
	usedDelta, err := uploadAppBundleWithFallback(hosts, "sess_123", appDir, prev, curr, true, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if usedDelta {
		t.Fatalf("usedDelta = true, want false after 409 DELTA_NO_BASE fallback")
	}
	if len(queries) != 2 {
		t.Fatalf("expected 2 requests (delta then full), got %d: %v", len(queries), queries)
	}
	if !strings.Contains(queries[0], "delta=true") || !strings.Contains(queries[0], "hotReload=true") || !strings.Contains(queries[0], "launch=true") {
		t.Fatalf("first query = %q, want launch=true&hotReload=true&delta=true", queries[0])
	}
	if strings.Contains(queries[1], "delta=true") || !strings.Contains(queries[1], "hotReload=true") || !strings.Contains(queries[1], "launch=true") {
		t.Fatalf("second query = %q, want full upload with launch=true&hotReload=true", queries[1])
	}
	if filenames[0] != "Demo.app.delta.tar.gz" || filenames[1] != "Demo.app.tar.gz" {
		t.Fatalf("filenames = %v, want [Demo.app.delta.tar.gz Demo.app.tar.gz]", filenames)
	}
}

func TestCheckHotPatchABISafety(t *testing.T) {
	baselineABI := map[string]string{
		"_$s4Demo14OnboardingFlowV4bodyQrvgQOMQ": "S",
		"_$s4Demo14OnboardingFlowVMn":            "S",
		"_$s4Demo14OnboardingFlowV5countSivWvd":  "S",
	}

	// Case 1: text-only change + existing QOMQ descriptor -> safe
	safeSyms := map[string]string{
		"_$s4Demo14OnboardingFlowV4bodyQrvg":     "T",
		"_$s4Demo14OnboardingFlowV4bodyQrvgQOMQ": "S",
		"_$s4Demo14OnboardingFlowV6helper33_ABC": "t",
		"_$s7SwiftUI4TextVyACSScfC":              "U",
	}
	safe, reason := checkHotPatchABISafety(baselineABI, safeSyms)
	if !safe {
		t.Fatalf("expected safe=true for text-only diff, got false (%s)", reason)
	}

	// Case 2: new opaque return type descriptor *QOMQ -> unsafe
	opaqueSyms := map[string]string{
		"_$s4Demo14OnboardingFlowV4bodyQrvg":     "T",
		"_$s4Demo14OnboardingFlowV8subtitleQOMQ": "S",
	}
	safe, reason = checkHotPatchABISafety(baselineABI, opaqueSyms)
	if safe {
		t.Fatalf("expected safe=false for new *QOMQ descriptor")
	}
	if !strings.Contains(reason, "opaque return type") {
		t.Fatalf("unexpected reason: %q", reason)
	}

	// Case 3: new stored property field offset Wvd -> unsafe
	propSyms := map[string]string{
		"_$s4Demo14OnboardingFlowV6newVarSivWvd": "S",
	}
	safe, reason = checkHotPatchABISafety(baselineABI, propSyms)
	if safe {
		t.Fatalf("expected safe=false for new stored property Wvd")
	}
	if !strings.Contains(reason, "stored property") {
		t.Fatalf("unexpected reason: %q", reason)
	}
}

func TestGenerateHiddenTrampolinesASM(t *testing.T) {
	hidden := []string{"_$s4Demo3foo33_ABCyyF", "_$s4Demo3bar33_ABCyyF"}
	asm := generateHiddenTrampolinesASM(hidden)

	mustContain := []string{
		".section __TEXT,__cstring,cstring_literals",
		`L_mote_name_0: .asciz "_$s4Demo3foo33_ABCyyF"`,
		`L_mote_name_1: .asciz "_$s4Demo3bar33_ABCyyF"`,
		".globl _mote_hidden_count",
		"_mote_hidden_count: .quad 2",
		".globl _mote_hidden_names",
		".quad L_mote_name_0",
		".quad L_mote_name_1",
		".globl _mote_hidden_ptrs",
		".private_extern _$s4Demo3foo33_ABCyyF",
		"adrp x16, _mote_hidden_ptrs@PAGE",
		"add  x16, x16, _mote_hidden_ptrs@PAGEOFF",
		"ldr  x16, [x16, #0]",
		"ldr  x16, [x16, #8]",
		"br   x16",
	}
	for _, needle := range mustContain {
		if !strings.Contains(asm, needle) {
			t.Errorf("generated ASM missing %q\n--- ASM ---\n%s", needle, asm)
		}
	}
}

func TestWriteDevXCConfig(t *testing.T) {
	dir := t.TempDir()

	plainPath, err := writeDevXCConfig(dir, "26.0", false)
	if err != nil {
		t.Fatal(err)
	}
	plainData, err := os.ReadFile(plainPath)
	if err != nil {
		t.Fatal(err)
	}
	plain := string(plainData)
	if !strings.Contains(plain, "ARCHS = arm64") || !strings.Contains(plain, "IPHONEOS_DEPLOYMENT_TARGET = 26.0") {
		t.Fatalf("plain xcconfig missing required keys: %s", plain)
	}
	if strings.Contains(plain, "-interposable") {
		t.Fatalf("plain xcconfig should not contain -interposable: %s", plain)
	}

	hotPath, err := writeDevXCConfig(dir, "26.0", true)
	if err != nil {
		t.Fatal(err)
	}
	hotData, err := os.ReadFile(hotPath)
	if err != nil {
		t.Fatal(err)
	}
	hot := string(hotData)
	for _, want := range []string{
		"ARCHS = arm64",
		"IPHONEOS_DEPLOYMENT_TARGET = 26.0",
		"OTHER_LDFLAGS = $(inherited) -Xlinker -interposable",
	} {
		if !strings.Contains(hot, want) {
			t.Fatalf("hot xcconfig missing %q:\n%s", want, hot)
		}
	}
}

func TestNormalizeMajorRuntimeAndShellSplit(t *testing.T) {
	cases := map[string]string{
		"26.4":     "26.0",
		"iOS 18.2": "18.0",
		"com.apple.CoreSimulator.SimRuntime.iOS-26-4": "26.0",
		"com.apple.CoreSimulator.SimRuntime.iOS-17-5": "17.0",
		"": "",
	}
	for in, want := range cases {
		if got := normalizeMajorRuntime(in); got != want {
			t.Errorf("normalizeMajorRuntime(%q) = %q, want %q", in, got, want)
		}
	}

	tokens := shellSplit(`swiftc -default-isolation\=MainActor -external-plugin-path '/a/b#/c/d' -DDEBUG\=1`)
	want := []string{"swiftc", "-default-isolation=MainActor", "-external-plugin-path", "/a/b#/c/d", "-DDEBUG=1"}
	if !reflect.DeepEqual(tokens, want) {
		t.Fatalf("shellSplit = %#v, want %#v", tokens, want)
	}
}

func TestScanDevWatchFilesIgnoresBuildDirs(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel string) {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("App/ContentView.swift")
	mustWrite("App/Bridge.m")
	mustWrite("App/Bridge.h")
	mustWrite("App/Info.plist")
	mustWrite("App/Assets.xcassets/AccentColor.colorset/Contents.json")
	mustWrite("App/README.md")
	mustWrite(".git/HEAD.swift")
	mustWrite("DerivedData/Foo.swift")
	mustWrite("build/Bar.swift")
	mustWrite("node_modules/pkg/Baz.swift")

	got := scanDevWatchFiles(root)
	var rels []string
	for p := range got {
		rel, err := filepath.Rel(root, p)
		if err != nil {
			t.Fatal(err)
		}
		rels = append(rels, filepath.ToSlash(rel))
	}
	sort.Strings(rels)
	want := []string{
		"App/Assets.xcassets/AccentColor.colorset/Contents.json",
		"App/Bridge.h",
		"App/Bridge.m",
		"App/ContentView.swift",
		"App/Info.plist",
	}
	if !reflect.DeepEqual(rels, want) {
		t.Fatalf("watched files = %v, want %v", rels, want)
	}
}

func TestParseMoteManifestIOSDevFields(t *testing.T) {
	raw := map[string]any{
		"ios": map[string]any{
			"bundleId":        "com.example.app",
			"project":         "MyApp.xcodeproj",
			"workspace":       "MyApp.xcworkspace",
			"scheme":          "MyApp",
			"derivedDataPath": ".derived",
		},
	}
	m, err := parseMoteManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if m.IOS == nil || m.IOS.Project != "MyApp.xcodeproj" || m.IOS.Workspace != "MyApp.xcworkspace" ||
		m.IOS.Scheme != "MyApp" || m.IOS.DerivedDataPath != ".derived" {
		t.Fatalf("unexpected ios manifest: %+v", m.IOS)
	}
}

func TestDetectXcodeProjectHints(t *testing.T) {
	expoDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(expoDir, "app.json"), []byte(`{"expo":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := detectXcodeProject(expoDir); err == nil || !strings.Contains(err.Error(), "mote forward <sessionId> 8081") {
		t.Fatalf("expected Expo hint, got: %v", err)
	}

	androidDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(androidDir, "gradlew"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := detectXcodeProject(androidDir); err == nil || !strings.Contains(err.Error(), "./gradlew assembleDebug") {
		t.Fatalf("expected Android Gradle hint, got: %v", err)
	}
}

func TestResolveSwiftHotContext_CachesAndReloads(t *testing.T) {
	derivedData := t.TempDir()
	moduleCache := filepath.Join(derivedData, "ModuleCache.noindex")
	if err := os.MkdirAll(moduleCache, 0o755); err != nil {
		t.Fatal(err)
	}
	fileList := filepath.Join(derivedData, "Demo.SwiftFileList")
	if err := os.WriteFile(fileList, []byte("/src/App.swift\n/src/ContentView.swift\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	appDir := filepath.Join(derivedData, "Build", "Products", "Debug-iphonesimulator", "Demo.app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dylibPath := filepath.Join(appDir, "Demo.debug.dylib")
	if err := os.WriteFile(dylibPath, []byte("fake-dylib"), 0o755); err != nil {
		t.Fatal(err)
	}

	buildLog := "SwiftDriver Demo normal arm64\n" +
		"builtin-SwiftDriver -- /usr/bin/swiftc -module-name Demo -target arm64-apple-ios17.0-simulator " +
		"-sdk /fake/iPhoneSimulator.sdk -module-cache-path " + moduleCache + " @" + fileList + "\n"

	ctx, err := resolveSwiftHotContext(buildLog, derivedData, appDir)
	if err != nil {
		t.Fatalf("initial resolveSwiftHotContext failed: %v", err)
	}
	if ctx.moduleName != "Demo" || ctx.targetTriple != "arm64-apple-ios17.0-simulator" {
		t.Fatalf("unexpected ctx: module=%q target=%q", ctx.moduleName, ctx.targetTriple)
	}
	if !reflect.DeepEqual(ctx.swiftFiles, []string{"/src/App.swift", "/src/ContentView.swift"}) {
		t.Fatalf("swiftFiles = %v", ctx.swiftFiles)
	}

	cachePath := filepath.Join(derivedData, hotContextCacheFile)
	if _, err := os.Stat(cachePath); err != nil {
		t.Fatalf("expected %s to exist: %v", cachePath, err)
	}

	// Simulate warm incremental/no-op xcodebuild log with no builtin-SwiftDriver line.
	warmLog := "note: Using stub executor library\n** BUILD SUCCEEDED **\n"
	reloaded, err := resolveSwiftHotContext(warmLog, derivedData, appDir)
	if err != nil {
		t.Fatalf("warm resolveSwiftHotContext failed: %v", err)
	}
	if reloaded.moduleName != "Demo" {
		t.Fatalf("reloaded.moduleName = %q, want Demo", reloaded.moduleName)
	}
	if reloaded.moduleCachePath != moduleCache {
		t.Fatalf("reloaded.moduleCachePath = %q, want %q", reloaded.moduleCachePath, moduleCache)
	}
	if reloaded.swiftFileList != fileList {
		t.Fatalf("reloaded.swiftFileList = %q, want %q", reloaded.swiftFileList, fileList)
	}
	if reloaded.debugDylibPath != dylibPath {
		t.Fatalf("reloaded.debugDylibPath = %q, want %q", reloaded.debugDylibPath, dylibPath)
	}

	// Removing swiftFileList invalidates the cache.
	if err := os.Remove(fileList); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveSwiftHotContext(warmLog, derivedData, appDir); err == nil {
		t.Fatalf("expected error after removing cached swiftFileList")
	}
}

func TestResolveSwiftHotContext_XCActivityLogFallback(t *testing.T) {
	derivedData := t.TempDir()
	moduleCache := filepath.Join(derivedData, "ModuleCache.noindex")
	if err := os.MkdirAll(moduleCache, 0o755); err != nil {
		t.Fatal(err)
	}
	fileList := filepath.Join(derivedData, "Demo.SwiftFileList")
	if err := os.WriteFile(fileList, []byte("/src/Main.swift\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	logsDir := filepath.Join(derivedData, "Logs", "Build")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Write a gzipped .xcactivitylog with \r-delimited records.
	activityContent := "SLF0header\r" +
		"builtin-SwiftDriver -- /usr/bin/swiftc -module-name Demo -target arm64-apple-ios18.0-simulator " +
		"-sdk /fake/iPhoneSimulator.sdk -module-cache-path " + moduleCache + " @" + fileList + "\r" +
		"swift-frontend -c -primary-file /src/Main.swift\r" +
		"** BUILD SUCCEEDED **\r"

	logPath := filepath.Join(logsDir, "test.xcactivitylog")
	f, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	gzw := gzip.NewWriter(f)
	if _, err := gzw.Write([]byte(activityContent)); err != nil {
		t.Fatal(err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	// No mote-hot-ctx.json exists yet, and build log has no builtin-SwiftDriver line.
	ctx, err := resolveSwiftHotContext("** BUILD SUCCEEDED **\n", derivedData, "")
	if err != nil {
		t.Fatalf("xcactivitylog fallback failed: %v", err)
	}
	if ctx.moduleName != "Demo" {
		t.Fatalf("ctx.moduleName = %q, want Demo", ctx.moduleName)
	}
	if ctx.targetTriple != "arm64-apple-ios18.0-simulator" {
		t.Fatalf("ctx.targetTriple = %q, want arm64-apple-ios18.0-simulator", ctx.targetTriple)
	}
	if !reflect.DeepEqual(ctx.swiftFiles, []string{"/src/Main.swift"}) {
		t.Fatalf("ctx.swiftFiles = %v, want [/src/Main.swift]", ctx.swiftFiles)
	}
	// Verify fallback also persisted mote-hot-ctx.json.
	if _, err := os.Stat(filepath.Join(derivedData, hotContextCacheFile)); err != nil {
		t.Fatalf("expected fallback to save %s: %v", hotContextCacheFile, err)
	}
}

func listTarGzEntries(t *testing.T, path string) []string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gzr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gzr.Close()
	tr := tar.NewReader(gzr)
	var names []string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, hdr.Name)
	}
	sort.Strings(names)
	return names
}

func TestDiffSwiftStringLiteralsOnly(t *testing.T) {
	base := `import SwiftUI

struct OnboardingFlow: View {
    var body: some View {
        // Initial comment
        VStack(spacing: 16) {
            Text("Start collecting")
                .fontWeight(.semibold)
            Text("Sub • \u{2022}")
        }
        .navigationTitle("Stoww")
    }
}
`
	t.Run("accepts single and multi-string literal edits and comment edits", func(t *testing.T) {
		edited := `import SwiftUI

struct OnboardingFlow: View {
    /* nested /* block */ comment */
    var body: some View {
        VStack(spacing: 16) {
            Text("Start collecting • 3")
                .fontWeight(.semibold)
            Text("Updated\nLine")
        }
        .navigationTitle("Stow Fast")
    }
}
`
		repls, ok := diffSwiftStringLiteralsOnly(base, edited)
		if !ok {
			t.Fatalf("expected ok=true for string-literal-only diff")
		}
		want := []swiftLiteralReplacement{
			{Old: "Start collecting", New: "Start collecting • 3"},
			{Old: "Sub • •", New: "Updated\nLine"},
			{Old: "Stoww", New: "Stow Fast"},
		}
		if !reflect.DeepEqual(repls, want) {
			t.Fatalf("replacements = %#v, want %#v", repls, want)
		}
	})

	t.Run("rejects identifier, numeric, interpolation, empty-origin, directive, and ambiguous duplicate edits", func(t *testing.T) {
		cases := []struct {
			name string
			orig string
			next string
		}{
			{
				name: "identifier change",
				orig: base,
				next: strings.Replace(base, ".semibold", ".bold", 1),
			},
			{
				name: "numeric literal change",
				orig: base,
				next: strings.Replace(base, "spacing: 16", "spacing: 20", 1),
			},
			{
				name: "string interpolation added",
				orig: base,
				next: strings.Replace(base, `"Stoww"`, `"Stow \(1 + 1)"`, 1),
			},
			{
				name: "empty origin string",
				orig: `let x = ""`,
				next: `let x = "non-empty"`,
			},
			{
				name: "directive attribute string",
				orig: `@available(iOS, deprecated, message: "old") func f() {}`,
				next: `@available(iOS, deprecated, message: "new") func f() {}`,
			},
			{
				name: "ambiguous duplicate string where only one changed",
				orig: `VStack { Text("Same"); Text("Same") }`,
				next: `VStack { Text("Changed"); Text("Same") }`,
			},
		}
		for _, tc := range cases {
			if repls, ok := diffSwiftStringLiteralsOnly(tc.orig, tc.next); ok {
				t.Errorf("%s: expected ok=false, got ok=true with %#v", tc.name, repls)
			}
		}
	})
}

func TestParseSimulatorTripleSDKAndExplicitModuleConfig(t *testing.T) {
	arch, minOS := parseSimulatorTriple("arm64-apple-ios26.0-simulator")
	if arch != "arm64" || minOS != "26.0" {
		t.Fatalf("parseSimulatorTriple = (%q, %q), want (arm64, 26.0)", arch, minOS)
	}

	dir := t.TempDir()
	sdkDir := filepath.Join(dir, "iPhoneSimulator27.3.sdk")
	if err := os.MkdirAll(sdkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sdkDir, "SDKSettings.json"), []byte(`{"Version":"27.3"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := detectSimulatorSDKVersion(sdkDir, "17.0"); got != "27.3" {
		t.Fatalf("detectSimulatorSDKVersion = %q, want 27.3", got)
	}

	objDir := filepath.Join(dir, "Objects-normal", "arm64")
	if err := os.MkdirAll(objDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fileList := filepath.Join(objDir, "Demo.SwiftFileList")
	if err := os.WriteFile(fileList, []byte("/src/App.swift\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	depMap := filepath.Join(objDir, "Demo-dependencies-1.json")
	if err := os.WriteFile(depMap, []byte(`[{"moduleName":"SwiftUI"}]`), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx := &swiftCompileContext{
		moduleName:    "Demo",
		sdkPath:       sdkDir,
		targetTriple:  "arm64-apple-ios26.0-simulator",
		swiftFileList: fileList,
	}
	ctx.refreshExplicitModuleConfig()
	if ctx.explicitModuleMapPath != depMap {
		t.Fatalf("explicitModuleMapPath = %q, want %q", ctx.explicitModuleMapPath, depMap)
	}
	if ctx.clangTarget != "arm64-apple-ios27.3-simulator" {
		t.Fatalf("clangTarget = %q, want arm64-apple-ios27.3-simulator", ctx.clangTarget)
	}
	if !containsFlag(ctx.explicitModuleFlags, "-explicit-swift-module-map-file") {
		t.Fatalf("explicitModuleFlags missing -explicit-swift-module-map-file: %v", ctx.explicitModuleFlags)
	}
}

func TestReadMachOSymbolsAndNativeWatcher(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin-only kqueue and Mach-O toolchain test")
	}

	t.Run("kqueue watcher detects in-place and atomic rename saves", func(t *testing.T) {
		root := t.TempDir()
		swiftPath := filepath.Join(root, "View.swift")
		if err := os.WriteFile(swiftPath, []byte("struct V {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		w, err := newDevFileWatcher(root)
		if err != nil {
			t.Fatalf("newDevFileWatcher: %v", err)
		}
		defer w.Close()

		// 1. In-place write
		if err := os.WriteFile(swiftPath, []byte("struct V { let x = 1 }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-w.Events():
			if len(got) == 0 || filepath.Base(got[0]) != "View.swift" {
				t.Fatalf("unexpected event paths: %v", got)
			}
		case <-time.After(1 * time.Second):
			t.Fatal("timed out waiting for kqueue in-place write event")
		}

		// 2. Two consecutive atomic rename saves (verifies inode re-registration!)
		for i := 0; i < 2; i++ {
			tmp := filepath.Join(root, ".View.swift.tmp")
			content := []byte("struct V { let x = " + string(rune('2'+i)) + " }\n")
			if err := os.WriteFile(tmp, content, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(tmp, swiftPath); err != nil {
				t.Fatal(err)
			}
			select {
			case got := <-w.Events():
				found := false
				for _, p := range got {
					if filepath.Base(p) == "View.swift" {
						found = true
					}
				}
				if !found {
					t.Fatalf("atomic save #%d did not report View.swift: %v", i+1, got)
				}
			case <-time.After(1 * time.Second):
				t.Fatalf("timed out waiting for kqueue atomic save #%d", i+1)
			}
		}
	})

	t.Run("pure-Go readMachOSymbols extracts defined, hidden, and undefined symbols", func(t *testing.T) {
		clangPath, err := exec.LookPath("clang")
		if err != nil {
			t.Skip("clang not available")
		}
		dir := t.TempDir()
		cSrc := filepath.Join(dir, "probe.c")
		objPath := filepath.Join(dir, "probe.o")
		code := `
extern int ext_needed(void);
static int local_helper(void) { return 7; }
int exported_fn(void) { return ext_needed() + local_helper(); }
`
		if err := os.WriteFile(cSrc, []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(clangPath, "-O0", "-c", cSrc, "-o", objPath).CombinedOutput(); err != nil {
			t.Fatalf("clang -c failed: %v: %s", err, string(out))
		}
		syms, undefs, err := readMachOSymbols(objPath)
		if err != nil {
			t.Fatalf("readMachOSymbols: %v", err)
		}
		if syms["_exported_fn"] != "T" {
			t.Fatalf("expected _exported_fn = T, got %q (all=%v)", syms["_exported_fn"], syms)
		}
		if syms["_local_helper"] != "t" {
			t.Fatalf("expected _local_helper = t, got %q", syms["_local_helper"])
		}
		if syms["_ext_needed"] != "U" || len(undefs) == 0 {
			t.Fatalf("expected _ext_needed = U in syms=%v undefs=%v", syms, undefs)
		}
		textSyms, err := readMachOTextSymbols(objPath)
		if err != nil {
			t.Fatalf("readMachOTextSymbols: %v", err)
		}
		if !reflect.DeepEqual(textSyms, []string{"_exported_fn", "_local_helper"}) {
			t.Fatalf("textSyms = %v, want [_exported_fn _local_helper]", textSyms)
		}
	})
}

func TestCheckHotPatchOpaqueTypeSafety_SwiftC(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin-only swiftc opaque type descriptor test")
	}
	swiftcPath, err := exec.LookPath("swiftc")
	if err != nil {
		t.Skip("swiftc not available")
	}

	dir := t.TempDir()
	writeVariant := func(name, body string) string {
		src := "import SwiftUI\npublic struct DemoView: View {\n    public init() {}\n    public var body: some View {\n        " + body + "\n    }\n}\n"
		p := filepath.Join(dir, name+".swift")
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	v1Src := writeVariant("v1", `Text("hello")`)
	v2Src := writeVariant("v2", `Text("world")`)
	v3Src := writeVariant("v3", `VStack { Text("world"); Image(systemName: "star") }`)
	v4Src := writeVariant("v4", `Image(systemName: "star")`)
	v5Src := writeVariant("v5", `Text("hello").padding()`)

	v1Dylib := filepath.Join(dir, "v1.dylib")
	if out, err := exec.Command(swiftcPath, "-module-name", "Demo", "-parse-as-library", "-emit-library", "-o", v1Dylib, v1Src).CombinedOutput(); err != nil {
		t.Fatalf("swiftc v1.dylib failed: %v\n%s", err, string(out))
	}

	compileObj := func(name, src string) string {
		obj := filepath.Join(dir, name+".o")
		if out, err := exec.Command(swiftcPath, "-module-name", "Demo", "-parse-as-library", "-c", "-o", obj, src).CombinedOutput(); err != nil {
			t.Fatalf("swiftc %s.o failed: %v\n%s", name, err, string(out))
		}
		return obj
	}

	v2Obj := compileObj("v2", v2Src)
	v3Obj := compileObj("v3", v3Src)
	v4Obj := compileObj("v4", v4Src)
	v5Obj := compileObj("v5", v5Src)

	baseSigs, err := readMachOOpaqueTypeSignatures(v1Dylib)
	if err != nil {
		t.Fatalf("readMachOOpaqueTypeSignatures(v1.dylib): %v", err)
	}
	if len(baseSigs) == 0 {
		t.Fatalf("expected at least one *QOMQ signature in v1.dylib")
	}
	t.Logf("v1.dylib signatures: %#v", baseSigs)

	// Make sure all variants share the exact same *QOMQ symbol name.
	var qomqSym string
	for sym := range baseSigs {
		qomqSym = sym
		break
	}

	cases := []struct {
		name     string
		objPath  string
		wantSafe bool
	}{
		{name: "v2_text_to_text", objPath: v2Obj, wantSafe: true},
		{name: "v3_text_to_vstack", objPath: v3Obj, wantSafe: false},
		{name: "v4_text_to_image", objPath: v4Obj, wantSafe: false},
		{name: "v5_text_to_padded", objPath: v5Obj, wantSafe: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			patchSigs, err := readMachOOpaqueTypeSignatures(tc.objPath)
			if err != nil {
				t.Fatalf("readMachOOpaqueTypeSignatures(%s): %v", tc.name, err)
			}
			if _, ok := patchSigs[qomqSym]; !ok {
				t.Fatalf("patch %s missing expected symbol %s (got=%#v)", tc.name, qomqSym, patchSigs)
			}
			t.Logf("%s signature: %q", tc.name, patchSigs[qomqSym])

			safe, reason := checkHotPatchOpaqueTypeSafety(baseSigs, patchSigs)
			if safe != tc.wantSafe {
				t.Fatalf("%s: safe=%v reason=%q, want safe=%v (base=%q patch=%q)",
					tc.name, safe, reason, tc.wantSafe, baseSigs[qomqSym], patchSigs[qomqSym])
			}
			if !tc.wantSafe && !strings.Contains(reason, "opaque return type changed") {
				t.Fatalf("%s: unexpected reason %q, want substring 'opaque return type changed'", tc.name, reason)
			}
		})
	}
}
