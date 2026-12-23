package cli

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"debug/macho"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

const hotContextCacheFile = "mote-hot-ctx.json"

type cachedSwiftCompileContext struct {
	ModuleName            string   `json:"moduleName"`
	SDKPath               string   `json:"sdkPath,omitempty"`
	SDKVersion            string   `json:"sdkVersion,omitempty"`
	TargetTriple          string   `json:"targetTriple,omitempty"`
	TargetArch            string   `json:"targetArch,omitempty"`
	MinOSVersion          string   `json:"minOSVersion,omitempty"`
	ClangTarget           string   `json:"clangTarget,omitempty"`
	ModuleCachePath       string   `json:"moduleCachePath,omitempty"`
	StatCachePath         string   `json:"statCachePath,omitempty"`
	ExplicitModuleMapPath string   `json:"explicitModuleMapPath,omitempty"`
	ExplicitModuleFlags   []string `json:"explicitModuleFlags,omitempty"`
	SwiftFileList         string   `json:"swiftFileList,omitempty"`
	SwiftFiles            []string `json:"swiftFiles,omitempty"`
	FrontendPath          string   `json:"frontendPath,omitempty"`
	ClangPath             string   `json:"clangPath,omitempty"`
	LDPath                string   `json:"ldPath,omitempty"`
	SwiftLibDir           string   `json:"swiftLibDir,omitempty"`
	PluginFlags           []string `json:"pluginFlags,omitempty"`
	FrontendFlags         []string `json:"frontendFlags,omitempty"`
	DebugDylibPath        string   `json:"debugDylibPath,omitempty"`
}

type swiftCompileContext struct {
	moduleName            string
	sdkPath               string
	sdkVersion            string
	targetTriple          string
	targetArch            string
	minOSVersion          string
	clangTarget           string
	moduleCachePath       string
	statCachePath         string
	explicitModuleMapPath string
	explicitModuleFlags   []string
	swiftFileList         string
	swiftFiles            []string
	frontendPath          string
	clangPath             string
	ldPath                string
	swiftLibDir           string
	pluginFlags           []string
	frontendFlags         []string
	debugDylibPath        string
	baselineSymbols       map[string]string
	baselineABI           map[string]string
	baselineOpaqueSigs    map[string]string
	compiledSources       map[string]string
	objectFiles           map[string]string
	fileTextSymbols       map[string][]string
	activeLiteralPatch    map[string]bool
}

type hotPatchResult struct {
	dylibPath      string
	filename       string
	size           int64
	rawBytes       []byte
	gzipBytes      []byte
	compiledSource string
	textSymbols    []string
	reboundHint    int
	hiddenCount    int
	compileMs      int64
	abiMs          int64
	linkMs         int64
	signMs         int64
	abiSafe        bool
	abiBreakReason string
}

func (ctx *swiftCompileContext) populateLiteralFastPathState() {
	if ctx == nil {
		return
	}
	ctx.compiledSources = make(map[string]string, len(ctx.swiftFiles))
	for _, f := range ctx.swiftFiles {
		clean := filepath.Clean(f)
		if data, err := os.ReadFile(clean); err == nil {
			ctx.compiledSources[clean] = string(data)
		}
	}
	ctx.objectFiles = loadSwiftOutputObjectMap(ctx.swiftFileList, ctx.moduleName, ctx.swiftFiles)
	ctx.fileTextSymbols = make(map[string][]string, len(ctx.swiftFiles))
	ctx.activeLiteralPatch = make(map[string]bool)
}

func (ctx *swiftCompileContext) textSymbolsForFile(cleanAbsPath string) []string {
	if ctx == nil {
		return nil
	}
	if syms, ok := ctx.fileTextSymbols[cleanAbsPath]; ok {
		return syms
	}
	objPath := ctx.objectFiles[cleanAbsPath]
	if objPath == "" {
		return nil
	}
	syms, err := readMachOTextSymbols(objPath)
	if err != nil || len(syms) == 0 {
		return nil
	}
	ctx.fileTextSymbols[cleanAbsPath] = syms
	return syms
}

// splitLinesCRorLF is a bufio.SplitFunc that splits on \n, \r, or \r\n so
// Xcode .xcactivitylog streams (often \r-delimited) parse identically to
// standard newline-delimited build logs.
func splitLinesCRorLF(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	for i := 0; i < len(data); i++ {
		if data[i] == '\n' {
			return i + 1, data[:i], nil
		}
		if data[i] == '\r' {
			if i+1 < len(data) && data[i+1] == '\n' {
				return i + 2, data[:i], nil
			}
			return i + 1, data[:i], nil
		}
	}
	if atEOF {
		return len(data), data, nil
	}
	return 0, nil, nil
}

func findSwiftDriverLine(r io.Reader) string {
	scanner := bufio.NewScanner(r)
	scanner.Split(splitLinesCRorLF)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if idx := strings.Index(line, "builtin-SwiftDriver -- "); idx >= 0 {
			return line[idx+len("builtin-SwiftDriver -- "):]
		}
	}
	return ""
}

func resolveDebugDylibPath(appPath, moduleName string) string {
	if appPath == "" || moduleName == "" {
		return ""
	}
	candidate := filepath.Join(appPath, moduleName+".debug.dylib")
	if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
		return candidate
	}
	fallback := filepath.Join(appPath, moduleName)
	if info, err := os.Stat(fallback); err == nil && !info.IsDir() {
		return fallback
	}
	return ""
}

func saveSwiftHotContext(derivedData string, ctx *swiftCompileContext) error {
	if derivedData == "" || ctx == nil {
		return nil
	}
	dto := cachedSwiftCompileContext{
		ModuleName:            ctx.moduleName,
		SDKPath:               ctx.sdkPath,
		SDKVersion:            ctx.sdkVersion,
		TargetTriple:          ctx.targetTriple,
		TargetArch:            ctx.targetArch,
		MinOSVersion:          ctx.minOSVersion,
		ClangTarget:           ctx.clangTarget,
		ModuleCachePath:       ctx.moduleCachePath,
		StatCachePath:         ctx.statCachePath,
		ExplicitModuleMapPath: ctx.explicitModuleMapPath,
		ExplicitModuleFlags:   ctx.explicitModuleFlags,
		SwiftFileList:         ctx.swiftFileList,
		SwiftFiles:            ctx.swiftFiles,
		FrontendPath:          ctx.frontendPath,
		ClangPath:             ctx.clangPath,
		LDPath:                ctx.ldPath,
		SwiftLibDir:           ctx.swiftLibDir,
		PluginFlags:           ctx.pluginFlags,
		FrontendFlags:         ctx.frontendFlags,
		DebugDylibPath:        ctx.debugDylibPath,
	}
	data, err := json.MarshalIndent(dto, "", "  ")
	if err != nil {
		return err
	}
	cachePath := filepath.Join(derivedData, hotContextCacheFile)
	return os.WriteFile(cachePath, data, 0o644)
}

func loadSwiftHotContext(derivedData, appPath string) (*swiftCompileContext, error) {
	if derivedData == "" {
		return nil, fmt.Errorf("derivedData path is empty")
	}
	cachePath := filepath.Join(derivedData, hotContextCacheFile)
	data, err := os.ReadFile(cachePath)
	if err != nil {
		return nil, err
	}
	var dto cachedSwiftCompileContext
	if err := json.Unmarshal(data, &dto); err != nil {
		return nil, err
	}
	if dto.ModuleName == "" {
		return nil, fmt.Errorf("cached hot context missing moduleName")
	}
	if dto.SwiftFileList == "" && dto.ModuleCachePath == "" {
		return nil, fmt.Errorf("cached hot context missing swiftFileList and moduleCachePath")
	}
	if dto.SwiftFileList != "" {
		if _, err := os.Stat(dto.SwiftFileList); err != nil {
			return nil, fmt.Errorf("cached swiftFileList missing: %w", err)
		}
	}
	if dto.ModuleCachePath != "" {
		if _, err := os.Stat(dto.ModuleCachePath); err != nil {
			return nil, fmt.Errorf("cached moduleCachePath missing: %w", err)
		}
	}

	ctx := &swiftCompileContext{
		moduleName:            dto.ModuleName,
		sdkPath:               dto.SDKPath,
		sdkVersion:            dto.SDKVersion,
		targetTriple:          dto.TargetTriple,
		targetArch:            dto.TargetArch,
		minOSVersion:          dto.MinOSVersion,
		clangTarget:           dto.ClangTarget,
		moduleCachePath:       dto.ModuleCachePath,
		statCachePath:         dto.StatCachePath,
		explicitModuleMapPath: dto.ExplicitModuleMapPath,
		explicitModuleFlags:   dto.ExplicitModuleFlags,
		swiftFileList:         dto.SwiftFileList,
		swiftFiles:            dto.SwiftFiles,
		frontendPath:          dto.FrontendPath,
		clangPath:             dto.ClangPath,
		ldPath:                dto.LDPath,
		swiftLibDir:           dto.SwiftLibDir,
		pluginFlags:           dto.PluginFlags,
		frontendFlags:         dto.FrontendFlags,
		debugDylibPath:        dto.DebugDylibPath,
	}
	if ctx.swiftFileList != "" {
		if files, err := readSwiftFileList(ctx.swiftFileList); err == nil {
			ctx.swiftFiles = files
		}
	}
	ctx.refreshExplicitModuleConfig()
	if resolved := resolveDebugDylibPath(appPath, ctx.moduleName); resolved != "" {
		ctx.debugDylibPath = resolved
	}
	return ctx, nil
}

func scanXCActivityLogsForSwiftDriver(derivedData, appPath string) (*swiftCompileContext, error) {
	if derivedData == "" {
		return nil, fmt.Errorf("derivedData path is empty")
	}
	pattern := filepath.Join(derivedData, "Logs", "Build", "*.xcactivitylog")
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("no xcactivitylog files found under %s", filepath.Join(derivedData, "Logs", "Build"))
	}

	type logEntry struct {
		path    string
		modTime int64
	}
	entries := make([]logEntry, 0, len(matches))
	for _, p := range matches {
		if info, sErr := os.Stat(p); sErr == nil && !info.IsDir() {
			entries = append(entries, logEntry{path: p, modTime: info.ModTime().UnixNano()})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].modTime > entries[j].modTime
	})

	for _, e := range entries {
		f, oErr := os.Open(e.path)
		if oErr != nil {
			continue
		}
		gzr, gErr := gzip.NewReader(f)
		if gErr != nil {
			_ = f.Close()
			continue
		}
		driverLine := findSwiftDriverLine(gzr)
		_ = gzr.Close()
		_ = f.Close()
		if driverLine == "" {
			continue
		}
		ctx, pErr := parseSwiftDriverFlags("builtin-SwiftDriver -- "+driverLine, derivedData, appPath)
		if pErr == nil && ctx.moduleName != "" {
			return ctx, nil
		}
	}
	return nil, fmt.Errorf("no builtin-SwiftDriver line found in xcactivitylog files")
}

// resolveSwiftHotContext parses SwiftDriver flags from the current build log,
// saving them to <derivedData>/mote-hot-ctx.json on success. On warm
// incremental/no-op builds where xcodebuild skips SwiftDriver, it falls back
// to the cached JSON context and then to scanning *.xcactivitylog archives.
func resolveSwiftHotContext(buildLog, derivedData, appPath string) (*swiftCompileContext, error) {
	ctx, err := parseSwiftDriverFlags(buildLog, derivedData, appPath)
	if err == nil {
		_ = saveSwiftHotContext(derivedData, ctx)
		return ctx, nil
	}
	if !strings.Contains(err.Error(), "no builtin-SwiftDriver line found") {
		return nil, err
	}
	if cached, cErr := loadSwiftHotContext(derivedData, appPath); cErr == nil {
		return cached, nil
	}
	if scanned, sErr := scanXCActivityLogsForSwiftDriver(derivedData, appPath); sErr == nil {
		_ = saveSwiftHotContext(derivedData, scanned)
		return scanned, nil
	}
	return nil, err
}

// parseSwiftDriverFlags parses the `builtin-SwiftDriver -- ...` line from an
// xcodebuild log to extract module name, SDK, target, file list, caches, and
// compiler flags suitable for single-file `swift-frontend -c -primary-file`.
func parseSwiftDriverFlags(buildLog, derivedData, appPath string) (*swiftCompileContext, error) {
	driverLine := findSwiftDriverLine(strings.NewReader(buildLog))
	if driverLine == "" {
		return nil, fmt.Errorf("no builtin-SwiftDriver line found in build log")
	}
	tokens := shellSplit(driverLine)
	if len(tokens) == 0 {
		return nil, fmt.Errorf("empty builtin-SwiftDriver command")
	}

	ctx := &swiftCompileContext{
		frontendPath: findXcodeTool("swift-frontend"),
		clangPath:    findXcodeTool("clang"),
		ldPath:       findXcodeTool("ld"),
	}

	// Derive toolchain swift lib dir and sibling tools from swiftc path when available.
	if strings.HasSuffix(tokens[0], "/swiftc") {
		binDir := filepath.Dir(tokens[0])
		toolchainDir := filepath.Dir(binDir)
		candidate := filepath.Join(toolchainDir, "usr", "lib", "swift", "iphonesimulator")
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			ctx.swiftLibDir = candidate
		}
		fe := filepath.Join(binDir, "swift-frontend")
		if info, err := os.Stat(fe); err == nil && !info.IsDir() {
			ctx.frontendPath = fe
		}
		ldCand := filepath.Join(binDir, "ld")
		if info, err := os.Stat(ldCand); err == nil && !info.IsDir() {
			ctx.ldPath = ldCand
		}
		clangCand := filepath.Join(binDir, "clang")
		if info, err := os.Stat(clangCand); err == nil && !info.IsDir() {
			ctx.clangPath = clangCand
		}
	}
	if ctx.swiftLibDir == "" && ctx.frontendPath != "" {
		toolchainDir := filepath.Dir(filepath.Dir(ctx.frontendPath))
		candidate := filepath.Join(toolchainDir, "usr", "lib", "swift", "iphonesimulator")
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			ctx.swiftLibDir = candidate
		}
	}

	// Collect flags, skipping driver-only flags that swift-frontend rejects or
	// that slow down single-file hot patching (e.g., -g, indexing, coverage, docs).
	var flags []string
	for i := 1; i < len(tokens); i++ {
		tok := tokens[i]
		if strings.HasPrefix(tok, "@") && strings.HasSuffix(tok, ".SwiftFileList") {
			ctx.swiftFileList = strings.TrimPrefix(tok, "@")
			continue
		}
		switch tok {
		case "-module-name":
			if i+1 < len(tokens) {
				ctx.moduleName = tokens[i+1]
				flags = append(flags, tok, tokens[i+1])
				i++
			}
		case "-sdk":
			if i+1 < len(tokens) {
				ctx.sdkPath = tokens[i+1]
				flags = append(flags, tok, tokens[i+1])
				i++
			}
		case "-target":
			if i+1 < len(tokens) {
				ctx.targetTriple = tokens[i+1]
				flags = append(flags, tok, tokens[i+1])
				i++
			}
		case "-module-cache-path":
			if i+1 < len(tokens) {
				val := tokens[i+1]
				if ctx.moduleCachePath == "" {
					ctx.moduleCachePath = val
				}
				i++
			}
		case "-Xcc":
			if i+1 < len(tokens) {
				next := tokens[i+1]
				if next == "-ivfsstatcache" && i+3 < len(tokens) && tokens[i+2] == "-Xcc" {
					ctx.statCachePath = tokens[i+3]
					i += 3
					continue
				}
				flags = append(flags, "-Xcc", next)
				i++
			}
		case "-Xfrontend":
			if i+1 < len(tokens) {
				next := tokens[i+1]
				if next != "-serialize-debugging-options" {
					flags = append(flags, next)
				}
				i++
			}
		// Skip single-token driver/debug/coverage/doc flags.
		case "-g", "-gline-tables-only", "-gdwarf-types", "-gnone",
			"-c", "-enable-batch-mode", "-incremental", "-save-temps",
			"-no-color-diagnostics", "-explicit-module-build",
			"-emit-dependencies", "-emit-module", "-serialize-diagnostics",
			"-validate-clang-modules-once", "-emit-const-values",
			"-emit-objc-header", "-emit-localized-strings",
			"-emit-module-doc", "-emit-module-source-info",
			"-emit-module-interface", "-emit-abi-descriptor", "-emit-tbd",
			"-experimental-emit-module-separately", "-disable-cmo",
			"-whole-module-optimization", "-wmo", "-parseable-output",
			"-profile-coverage-mapping", "-profile-generate":
			continue
		// Skip 2-token driver/debug/index/output flags.
		case "-index-store-path", "-output-file-map", "-supplementary-output-file-map",
			"-emit-module-path", "-emit-module-doc-path", "-emit-module-source-info-path",
			"-emit-module-interface-path", "-emit-private-module-interface-path",
			"-emit-package-module-interface-path", "-emit-abi-descriptor-path",
			"-emit-tbd-path", "-serialize-diagnostics-path",
			"-dependency-scan-serialize-diagnostics-path",
			"-clang-scanner-module-cache-path", "-sdk-module-cache-path",
			"-clang-build-session-file", "-const-gather-protocols-list",
			"-emit-objc-header-path", "-emit-localized-strings-path",
			"-debug-info-format", "-debug-prefix-map", "-coverage-prefix-map",
			"-file-prefix-map", "-num-threads", "-working-directory":
			i++
			continue
		default:
			if strings.HasPrefix(tok, "-j") && len(tok) > 2 && isDigits(tok[2:]) {
				continue
			}
			if strings.HasPrefix(tok, "-debug-info-format=") || strings.HasPrefix(tok, "-dwarf-version=") {
				continue
			}
			flags = append(flags, tok)
		}
	}

	// Fallback stat cache lookup in derivedData if driver didn't specify one.
	if ctx.statCachePath == "" && derivedData != "" {
		matches, _ := filepath.Glob(filepath.Join(derivedData, "SDKStatCaches.noindex", "*.sdkstatcache"))
		if len(matches) > 0 {
			ctx.statCachePath = matches[0]
		}
	}
	if ctx.moduleCachePath == "" && derivedData != "" {
		ctx.moduleCachePath = filepath.Join(derivedData, "ModuleCache.noindex")
	}
	if ctx.moduleCachePath != "" {
		flags = append(flags, "-module-cache-path", ctx.moduleCachePath)
	}
	if ctx.statCachePath != "" {
		flags = append(flags, "-Xcc", "-ivfsstatcache", "-Xcc", ctx.statCachePath)
	}

	ctx.frontendFlags = flags

	if ctx.swiftFileList != "" {
		if files, err := readSwiftFileList(ctx.swiftFileList); err == nil {
			ctx.swiftFiles = files
		}
	}

	ctx.targetArch, ctx.minOSVersion = parseSimulatorTriple(ctx.targetTriple)
	ctx.sdkVersion = detectSimulatorSDKVersion(ctx.sdkPath, ctx.minOSVersion)
	ctx.refreshExplicitModuleConfig()

	if ctx.sdkPath != "" && ctx.targetTriple != "" {
		ctx.pluginFlags = discoverSwiftPluginFlags(ctx.sdkPath, ctx.targetTriple)
	}

	if resolved := resolveDebugDylibPath(appPath, ctx.moduleName); resolved != "" {
		ctx.debugDylibPath = resolved
	}

	return ctx, nil
}

func (ctx *swiftCompileContext) refreshExplicitModuleConfig() {
	if ctx == nil {
		return
	}
	if ctx.targetArch == "" || ctx.minOSVersion == "" {
		ctx.targetArch, ctx.minOSVersion = parseSimulatorTriple(ctx.targetTriple)
	}
	if ctx.sdkVersion == "" {
		ctx.sdkVersion = detectSimulatorSDKVersion(ctx.sdkPath, ctx.minOSVersion)
	}
	if ctx.ldPath == "" {
		ctx.ldPath = findXcodeTool("ld")
	}

	mapPath := ctx.explicitModuleMapPath
	if mapPath != "" {
		if info, err := os.Stat(mapPath); err != nil || info.IsDir() || info.Size() == 0 {
			mapPath = ""
		}
	}
	if mapPath == "" && ctx.swiftFileList != "" && ctx.moduleName != "" {
		objDir := filepath.Dir(ctx.swiftFileList)
		matches, _ := filepath.Glob(filepath.Join(objDir, ctx.moduleName+"-dependencies-*.json"))
		var newest string
		var newestMtime int64
		for _, m := range matches {
			if info, err := os.Stat(m); err == nil && !info.IsDir() && info.Size() > 0 {
				if mt := info.ModTime().UnixNano(); mt >= newestMtime {
					newestMtime = mt
					newest = m
				}
			}
		}
		mapPath = newest
	}
	if mapPath == "" || ctx.targetArch == "" || ctx.sdkVersion == "" {
		ctx.explicitModuleMapPath = ""
		ctx.explicitModuleFlags = nil
		return
	}
	ctx.explicitModuleMapPath = mapPath
	ctx.clangTarget = fmt.Sprintf("%s-apple-ios%s-simulator", ctx.targetArch, ctx.sdkVersion)
	ctx.explicitModuleFlags = []string{
		"-disable-implicit-swift-modules",
		"-Xcc", "-fno-implicit-modules",
		"-Xcc", "-fno-implicit-module-maps",
		"-explicit-swift-module-map-file", mapPath,
		"-clang-target", ctx.clangTarget,
		"-disable-clang-spi",
	}
}

// parseSimulatorTriple extracts ("arm64", "26.0") from triples like
// "arm64-apple-ios26.0-simulator".
func parseSimulatorTriple(triple string) (arch, minOS string) {
	parts := strings.Split(strings.TrimSpace(triple), "-")
	if len(parts) < 3 {
		return "", ""
	}
	arch = parts[0]
	for _, p := range parts[1:] {
		if strings.HasPrefix(p, "ios") && len(p) > 3 {
			ver := strings.TrimPrefix(p, "ios")
			if ver != "" && ver[0] >= '0' && ver[0] <= '9' {
				minOS = ver
				break
			}
		}
	}
	return arch, minOS
}

// detectSimulatorSDKVersion reads SDKSettings.json (or extracts the version
// from "iPhoneSimulator27.3.sdk") so clangTarget and ld -platform_version use
// the exact host SDK version.
func detectSimulatorSDKVersion(sdkPath, fallback string) string {
	if sdkPath != "" {
		if data, err := os.ReadFile(filepath.Join(sdkPath, "SDKSettings.json")); err == nil {
			var parsed struct {
				Version            string `json:"Version"`
				MinimalDisplayName string `json:"MinimalDisplayName"`
			}
			if json.Unmarshal(data, &parsed) == nil {
				if v := strings.TrimSpace(parsed.Version); v != "" {
					return v
				}
				if v := strings.TrimSpace(parsed.MinimalDisplayName); v != "" {
					return v
				}
			}
		}
		realPath := sdkPath
		if resolved, err := filepath.EvalSymlinks(sdkPath); err == nil && resolved != "" {
			realPath = resolved
		}
		base := strings.TrimSuffix(filepath.Base(realPath), ".sdk")
		lower := strings.ToLower(base)
		if strings.HasPrefix(lower, "iphonesimulator") {
			ver := strings.TrimSpace(base[len("iPhoneSimulator"):])
			if ver != "" && ver[0] >= '0' && ver[0] <= '9' {
				return ver
			}
		}
	}
	return fallback
}

func readSwiftFileList(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, raw := range strings.Split(string(data), "\n") {
		clean := strings.TrimSpace(strings.ReplaceAll(raw, `"`, ""))
		if clean != "" {
			out = append(out, clean)
		}
	}
	return out, nil
}

func dirHasMacroDylibs(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".dylib") {
			return true
		}
	}
	return false
}

func discoverSwiftPluginFlags(sdkPath, targetTriple string) []string {
	tmp, err := os.CreateTemp("", "mote-probe-*.swift")
	if err != nil {
		return nil
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)

	cmd := exec.Command("xcrun", "--sdk", "iphonesimulator", "swiftc", "-###",
		"-sdk", sdkPath, "-target", targetTriple, "-c", tmpPath)
	out, _ := cmd.CombinedOutput()
	tokens := shellSplit(string(out))

	var inProcServer string
	for i := 0; i+1 < len(tokens); i++ {
		if tokens[i] == "-in-process-plugin-server-path" {
			inProcServer = tokens[i+1]
			break
		}
	}
	useInProc := inProcServer != ""
	if useInProc {
		if _, err := os.Stat(inProcServer); err != nil {
			useInProc = false
		}
	}

	var flags []string
	seenPluginDirs := make(map[string]bool)
	for i := 0; i+1 < len(tokens); i++ {
		switch tokens[i] {
		case "-in-process-plugin-server-path":
			flags = append(flags, tokens[i], tokens[i+1])
			i++
		case "-plugin-path":
			dir := tokens[i+1]
			if !seenPluginDirs[dir] {
				seenPluginDirs[dir] = true
				flags = append(flags, "-plugin-path", dir)
			}
			i++
		case "-external-plugin-path":
			spec := tokens[i+1]
			// Prefer loading Apple SDK macro .dylibs (SwiftUIMacros, SwiftDataMacros,
			// ObservationMacros) in-process via libSwiftInProcPluginServer.dylib
			// instead of spawning external swift-plugin-server IPC subprocesses.
			if useInProc {
				if hashIdx := strings.IndexByte(spec, '#'); hashIdx > 0 {
					dir := spec[:hashIdx]
					if dirHasMacroDylibs(dir) {
						if !seenPluginDirs[dir] {
							seenPluginDirs[dir] = true
							flags = append(flags, "-plugin-path", dir)
						}
						i++
						continue
					}
				}
			}
			flags = append(flags, tokens[i], spec)
			i++
		}
	}
	return flags
}

// prewarmSwiftHotContext warms the Swift module / macro / VFS page cache in
// the background immediately after initial xcodebuild finishes (overlapping
// with app bundle upload & simulator launch) so Edit #1 runs at warm speed.
func prewarmSwiftHotContext(ctx *swiftCompileContext) {
	if ctx == nil || ctx.frontendPath == "" || len(ctx.swiftFiles) == 0 {
		return
	}
	primary := pickPrewarmSwiftFile(ctx.swiftFiles)
	if primary == "" {
		return
	}
	feArgs := []string{"-frontend", "-typecheck", "-primary-file", primary}
	for _, f := range ctx.swiftFiles {
		if filepath.Clean(f) == filepath.Clean(primary) {
			continue
		}
		feArgs = append(feArgs, f)
	}
	feArgs = append(feArgs, ctx.frontendFlags...)
	if len(ctx.explicitModuleFlags) > 0 {
		feArgs = append(feArgs, ctx.explicitModuleFlags...)
	}
	feArgs = append(feArgs, ctx.pluginFlags...)

	cmd := exec.Command(ctx.frontendPath, feArgs...)
	_ = cmd.Run()
}

// pickPrewarmSwiftFile chooses a representative Swift file importing UI/Data
// modules and macros so pre-warming faults in the hot macro plugins & PCMs.
func pickPrewarmSwiftFile(files []string) string {
	bestFile := ""
	bestScore := -1
	for _, f := range files {
		if strings.Contains(f, "DerivedSources") {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		score := 0
		s := string(data)
		if strings.Contains(s, "import SwiftUI") {
			score += 4
		}
		if strings.Contains(s, "import SwiftData") {
			score += 3
		}
		if strings.Contains(s, "@State") || strings.Contains(s, "@Query") || strings.Contains(s, "@Model") {
			score += 3
		}
		score += strings.Count(s, "\nimport ")
		if score > bestScore {
			bestScore = score
			bestFile = f
		}
	}
	if bestFile == "" && len(files) > 0 {
		return files[0]
	}
	return bestFile
}

func findXcodeTool(name string) string {
	out, err := exec.Command("xcrun", "--find", name).Output()
	if err == nil {
		if p := strings.TrimSpace(string(out)); p != "" {
			return p
		}
	}
	return name
}

// readMachOSymbols reads all symbols and undefined symbol names directly from
// a Mach-O object (.o) or dynamic library (.dylib) in pure Go without spawning
// /usr/bin/nm subprocesses. Falls back to `nm` only if Mach-O parsing fails.
func readMachOSymbols(path string) (syms map[string]string, undefs []string, err error) {
	mf, openErr := openMachOFile(path)
	if openErr == nil {
		defer mf.Close()
		if mf.Symtab == nil {
			return map[string]string{}, nil, nil
		}
		const (
			nStab = 0xe0
			nType = 0x0e
			nExt  = 0x01
			nUndf = 0x00
			nAbs  = 0x02
			nSect = 0x0e
			nIndr = 0x0a
		)
		syms = make(map[string]string, len(mf.Symtab.Syms))
		seenUndef := make(map[string]bool)
		for _, s := range mf.Symtab.Syms {
			if s.Type&nStab != 0 || s.Name == "" {
				continue
			}
			ext := (s.Type & nExt) != 0
			var code string
			switch s.Type & nType {
			case nUndf:
				if s.Value != 0 {
					if ext {
						code = "C"
					} else {
						code = "c"
					}
				} else {
					code = "U"
					if !seenUndef[s.Name] {
						seenUndef[s.Name] = true
						undefs = append(undefs, s.Name)
					}
				}
			case nAbs:
				if ext {
					code = "A"
				} else {
					code = "a"
				}
			case nIndr:
				if ext {
					code = "I"
				} else {
					code = "i"
				}
			case nSect:
				letter := byte('s')
				if s.Sect > 0 && int(s.Sect) <= len(mf.Sections) {
					sec := mf.Sections[s.Sect-1]
					switch {
					case sec.Seg == "__TEXT" && sec.Name == "__text":
						letter = 't'
					case sec.Seg == "__DATA" && sec.Name == "__data":
						letter = 'd'
					case sec.Seg == "__DATA" && sec.Name == "__bss":
						letter = 'b'
					default:
						letter = 's'
					}
				}
				if ext {
					letter -= 'a' - 'A'
				}
				code = string(letter)
			default:
				continue
			}
			// Keep defined symbol entry if duplicate undefined entry also exists.
			if prev, exists := syms[s.Name]; exists && prev != "U" && code == "U" {
				continue
			}
			syms[s.Name] = code
		}
		return syms, undefs, nil
	}

	// Fallback to external `nm` if not a standard Mach-O binary.
	out, nmErr := exec.Command("nm", path).Output()
	if nmErr != nil {
		return nil, nil, fmt.Errorf("nm %s: %w", path, nmErr)
	}
	parsed := parseNmSymbols(string(out))
	for name, typ := range parsed {
		if typ == "U" || typ == "u" {
			undefs = append(undefs, name)
		}
	}
	return parsed, undefs, nil
}

func openMachOFile(path string) (*macho.File, error) {
	if f, err := macho.Open(path); err == nil {
		return f, nil
	}
	fat, err := macho.OpenFat(path)
	if err != nil {
		return nil, err
	}
	// Copy underlying chosen slice before closing FatFile? FatArch embeds *macho.File
	// sharing the reader, so prefer opening via thin offset or keeping first arm64 arch.
	for _, a := range fat.Arches {
		if a.Cpu == macho.CpuArm64 && a.File != nil {
			return a.File, nil
		}
	}
	if len(fat.Arches) > 0 && fat.Arches[0].File != nil {
		return fat.Arches[0].File, nil
	}
	_ = fat.Close()
	return nil, fmt.Errorf("empty universal binary: %s", path)
}

// parseNmSymbols parses standard `nm` output lines into a map[symbol]typeChar.
func parseNmSymbols(output string) map[string]string {
	syms := make(map[string]string)
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 {
			syms[fields[2]] = fields[1]
		} else if len(fields) == 2 {
			// Undefined symbols (`U _foo`)
			syms[fields[1]] = fields[0]
		}
	}
	return syms
}

// isABIDescriptorSymbol reports whether a Swift mangled symbol represents
// structural ABI metadata (opaque-type descriptors, type metadata, stored
// property field offsets/descriptors) that cannot be safely hot-patched in place.
func isABIDescriptorSymbol(sym string) bool {
	if strings.Contains(sym, "QOMQ") || strings.Contains(sym, "OMQ") {
		return true
	}
	// Field offset vector / direct field offset / reflection metadata / nominal type descriptor.
	if strings.HasSuffix(sym, "Wvd") || strings.HasSuffix(sym, "MF") ||
		strings.HasSuffix(sym, "Mn") || strings.HasSuffix(sym, "Ma") ||
		strings.HasSuffix(sym, "Mf") || strings.HasSuffix(sym, "MB") {
		return true
	}
	return false
}

// extractABISymbols filters a symbol map to only structural ABI descriptor symbols.
func extractABISymbols(all map[string]string) map[string]string {
	abi := make(map[string]string)
	for sym, typ := range all {
		// Skip undefined references when collecting defined ABI descriptors.
		if typ == "U" || typ == "u" {
			continue
		}
		if isABIDescriptorSymbol(sym) {
			abi[sym] = typ
		}
	}
	return abi
}

func collectBaselineSymbols(dylibPath string) (map[string]string, map[string]string, error) {
	if dylibPath == "" {
		return nil, nil, fmt.Errorf("no debug dylib found for baseline symbols")
	}
	all, _, err := readMachOSymbols(dylibPath)
	if err != nil {
		return nil, nil, err
	}
	return all, extractABISymbols(all), nil
}

// checkHotPatchABISafety verifies that a single-file compiled patch object does
// not introduce new or incompatible structural ABI symbols (*QOMQ opaque-type
// descriptors, stored-property field offsets, nominal type descriptors).
func checkHotPatchABISafety(baselineABI, patchSyms map[string]string) (bool, string) {
	var newABI []string
	for sym, typ := range patchSyms {
		if typ == "U" || typ == "u" {
			continue
		}
		if !isABIDescriptorSymbol(sym) {
			continue
		}
		if _, existed := baselineABI[sym]; !existed {
			newABI = append(newABI, sym)
		}
	}
	if len(newABI) > 0 {
		sort.Strings(newABI)
		first := newABI[0]
		switch {
		case strings.Contains(first, "QOMQ") || strings.Contains(first, "OMQ"):
			return false, fmt.Sprintf("opaque return type changed (%s)", first)
		case strings.HasSuffix(first, "Wvd"):
			return false, fmt.Sprintf("stored property layout changed (%s)", first)
		case strings.HasSuffix(first, "MF"):
			return false, fmt.Sprintf("type field reflection metadata changed (%s)", first)
		default:
			return false, fmt.Sprintf("type metadata/ABI descriptor changed (%s)", first)
		}
	}
	return true, ""
}

// checkHotPatchOpaqueTypeSafety verifies that every existing `*QOMQ` opaque
// return type descriptor shared between the baseline dylib and the compiled
// patch object resolves to the exact same underlying Swift type signature.
func checkHotPatchOpaqueTypeSafety(baselineOpaqueSigs, patchOpaqueSigs map[string]string) (bool, string) {
	if len(baselineOpaqueSigs) == 0 || len(patchOpaqueSigs) == 0 {
		return true, ""
	}
	var changed []string
	for sym, patchSig := range patchOpaqueSigs {
		baseSig, ok := baselineOpaqueSigs[sym]
		if !ok {
			continue
		}
		if baseSig != patchSig {
			changed = append(changed, sym)
		}
	}
	if len(changed) > 0 {
		sort.Strings(changed)
		return false, fmt.Sprintf("opaque return type changed (%s)", changed[0])
	}
	return true, ""
}

// generateHiddenTrampolinesASM emits arm64 assembly trampolines for hidden
// (non-exported 't') symbols referenced by a hot-patch object file, allowing
// the daemon's runtime loader to populate _mote_hidden_ptrs after dlopen.
func generateHiddenTrampolinesASM(hiddenSymbols []string) string {
	var b strings.Builder
	b.WriteString(".section __TEXT,__cstring,cstring_literals\n")
	for idx, s := range hiddenSymbols {
		fmt.Fprintf(&b, "L_mote_name_%d: .asciz \"%s\"\n", idx, s)
	}
	b.WriteString(".section __DATA,__data\n")
	b.WriteString(".globl _mote_hidden_count\n")
	b.WriteString(".align 3\n")
	fmt.Fprintf(&b, "_mote_hidden_count: .quad %d\n", len(hiddenSymbols))
	b.WriteString(".globl _mote_hidden_names\n")
	b.WriteString(".align 3\n")
	b.WriteString("_mote_hidden_names:\n")
	for idx := range hiddenSymbols {
		fmt.Fprintf(&b, "  .quad L_mote_name_%d\n", idx)
	}
	b.WriteString(".globl _mote_hidden_ptrs\n")
	b.WriteString(".align 3\n")
	b.WriteString("_mote_hidden_ptrs:\n")
	for range hiddenSymbols {
		b.WriteString("  .quad 0\n")
	}
	b.WriteString(".section __TEXT,__text,regular,pure_instructions\n")
	for idx, s := range hiddenSymbols {
		fmt.Fprintf(&b, ".private_extern %s\n", s)
		b.WriteString(".align 2\n")
		fmt.Fprintf(&b, "%s:\n", s)
		b.WriteString("  adrp x16, _mote_hidden_ptrs@PAGE\n")
		b.WriteString("  add  x16, x16, _mote_hidden_ptrs@PAGEOFF\n")
		fmt.Fprintf(&b, "  ldr  x16, [x16, #%d]\n", idx*8)
		b.WriteString("  br   x16\n")
	}
	return b.String()
}

func findHiddenUndefinedSymbols(baselineSyms map[string]string, undefOutput string) []string {
	return findHiddenUndefinedSymbolList(baselineSyms, strings.Split(undefOutput, "\n"))
}

func findHiddenUndefinedSymbolList(baselineSyms map[string]string, undefNames []string) []string {
	var hidden []string
	seen := make(map[string]bool, len(undefNames))
	for _, raw := range undefNames {
		s := strings.TrimSpace(raw)
		if s == "" || seen[s] {
			continue
		}
		if baselineSyms[s] == "t" {
			seen[s] = true
			hidden = append(hidden, s)
		}
	}
	sort.Strings(hidden)
	return hidden
}

// shellSplit splits a command line string respecting single/double quotes and
// backslash escapes (such as Xcode's `\=` in `-default-isolation\=MainActor`).
func shellSplit(input string) []string {
	var tokens []string
	var cur bytes.Buffer
	inToken := false
	inSingle := false
	inDouble := false
	escaped := false

	for i := 0; i < len(input); i++ {
		ch := input[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			inToken = true
			continue
		}
		if inSingle {
			if ch == '\'' {
				inSingle = false
			} else {
				cur.WriteByte(ch)
			}
			inToken = true
			continue
		}
		if inDouble {
			if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inDouble = false
			} else {
				cur.WriteByte(ch)
			}
			inToken = true
			continue
		}
		switch ch {
		case '\\':
			escaped = true
			inToken = true
		case '\'':
			inSingle = true
			inToken = true
		case '"':
			inDouble = true
			inToken = true
		case ' ', '\t', '\r', '\n':
			if inToken {
				tokens = append(tokens, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteByte(ch)
			inToken = true
		}
	}
	if inToken {
		tokens = append(tokens, cur.String())
	}
	return tokens
}

func containsFlag(flags []string, target string) bool {
	for _, f := range flags {
		if f == target {
			return true
		}
	}
	return false
}

func isDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}
