package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/butttons/mote/apps/cli/internal/client"
)

const (
	devWatchNativeDebounce = 20 * time.Millisecond
	devWatchPollInterval   = 50 * time.Millisecond
	devWatchPollDebounce   = 50 * time.Millisecond
	hotReloadTimeoutMs     = 30_000
	devKeepAliveInterval   = 25 * time.Second
)

type devOptions struct {
	sessionID   string
	hot         bool
	once        bool
	project     string
	workspace   string
	scheme      string
	derivedData string
	jsonOutput  bool
}

type hotReloadResponse struct {
	OK           bool    `json:"ok"`
	SessionID    string  `json:"sessionId"`
	ReboundCount int     `json:"reboundCount"`
	DlopenMs     float64 `json:"dlopenMs"`
	RebindMs     float64 `json:"rebindMs"`
	RedrawMs     float64 `json:"redrawMs"`
	TotalMs      float64 `json:"totalMs"`
	PID          int     `json:"pid"`
}

// appFileManifest maps slash-separated relative paths inside a .app bundle
// (starting with "<App>.app/...") to their SHA-256 content hashes (or
// "symlink:<target>" for symlinks).
type appFileManifest map[string]string

func newDevHTTPClient() *http.Client {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 15 * time.Second,
	}
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       5 * time.Minute,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 0,
	}
	return &http.Client{Transport: transport}
}

func warmDevHostConnection(ctx context.Context, httpClient *http.Client, host client.Host) {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	endpoint := strings.TrimRight(host.URL, "/") + "/api/health"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return
	}
	if tok := strings.TrimSpace(host.Token); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
}

func startDevHostKeepAlive(ctx context.Context, httpClient *http.Client, hosts []client.Host) {
	var remoteHosts []client.Host
	for _, h := range hosts {
		if !isLoopbackHostURL(h.URL) {
			remoteHosts = append(remoteHosts, h)
		}
	}
	if len(remoteHosts) == 0 {
		return
	}
	go func() {
		for _, h := range remoteHosts {
			warmDevHostConnection(ctx, httpClient, h)
		}
		ticker := time.NewTicker(devKeepAliveInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				for _, h := range remoteHosts {
					warmDevHostConnection(ctx, httpClient, h)
				}
			}
		}
	}()
}

func runDev(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args.Positionals) > 1 {
		return fail(stderr, "Usage: mote dev [sessionId] [--hot] [--project <path>] [--workspace <path>] [--scheme <name>] [--derived-data <dir>] [--once] [--host <name|url>] [--json]")
	}
	opts := devOptions{
		hot:  args.boolFlag("hot"),
		once: args.boolFlag("once"),
	}
	if len(args.Positionals) == 1 {
		opts.sessionID = strings.TrimSpace(args.Positionals[0])
	}
	if v, ok := args.stringFlag("project"); ok {
		opts.project = strings.TrimSpace(v)
	}
	if v, ok := args.stringFlag("workspace"); ok {
		opts.workspace = strings.TrimSpace(v)
	}
	if v, ok := args.stringFlag("scheme"); ok {
		opts.scheme = strings.TrimSpace(v)
	}
	if v, ok := args.stringFlag("derived-data"); ok {
		opts.derivedData = strings.TrimSpace(v)
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	opts.jsonOutput = outputFormat == formatJSON

	cwd, err := os.Getwd()
	if err != nil {
		return fail(stderr, "failed to get working directory: %v", err)
	}

	// Merge defaults from mote.json when present.
	if loaded, mErr := findMoteManifest(cwd); mErr == nil && loaded != nil && loaded.Manifest.IOS != nil {
		iosCfg := loaded.Manifest.IOS
		if opts.project == "" && opts.workspace == "" {
			if iosCfg.Workspace != "" {
				opts.workspace = resolveMaybeRelative(loaded.Dir, iosCfg.Workspace)
			} else if iosCfg.Project != "" {
				opts.project = resolveMaybeRelative(loaded.Dir, iosCfg.Project)
			}
		}
		if opts.scheme == "" && iosCfg.Scheme != "" {
			opts.scheme = iosCfg.Scheme
		}
		if opts.derivedData == "" && iosCfg.DerivedDataPath != "" {
			opts.derivedData = resolveMaybeRelative(loaded.Dir, iosCfg.DerivedDataPath)
		}
	}

	// Auto-detect *.xcworkspace or *.xcodeproj in cwd if not explicitly provided.
	if opts.workspace == "" && opts.project == "" {
		ws, proj, detectErr := detectXcodeProject(cwd)
		if detectErr != nil {
			return fail(stderr, "%v", detectErr)
		}
		opts.workspace = ws
		opts.project = proj
	}

	// Resolve scheme via `xcodebuild -list -json` if omitted.
	if opts.scheme == "" {
		scheme, sErr := detectXcodeScheme(opts.workspace, opts.project)
		if sErr != nil {
			return fail(stderr, "failed to detect Xcode scheme: %v (pass --scheme <name>)", sErr)
		}
		opts.scheme = scheme
	}

	// Default derivedData inside tmp scoped to scheme name.
	if opts.derivedData == "" {
		opts.derivedData = filepath.Join(os.TempDir(), "mote-dev-"+sanitizeDevName(opts.scheme))
	}
	if err := os.MkdirAll(opts.derivedData, 0o755); err != nil {
		return fail(stderr, "failed to create derived data dir %s: %v", opts.derivedData, err)
	}

	// Resolve target session and hosts.
	sessionID, resolveErr := resolveSessionForCommand(opts.sessionID, getenv)
	if resolveErr != nil {
		return fail(stderr, "%v", resolveErr)
	}
	opts.sessionID = sessionID

	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}

	// Auto-match host iOS runtime version and pin to the host owning sessionID.
	deploymentTarget, pinnedHosts := detectSessionDeploymentTargetAndHost(hosts, opts.sessionID)
	hosts = pinnedHosts

	devClient := newDevHTTPClient()
	keepAliveCtx, cancelKeepAlive := context.WithCancel(context.Background())
	defer cancelKeepAlive()
	startDevHostKeepAlive(keepAliveCtx, devClient, hosts)

	var hotWS *devHotReloadWSClient
	if opts.hot && !opts.once && len(hosts) > 0 {
		hotWS = newDevHotReloadWSClient(hosts[0], opts.sessionID)
		defer hotWS.Close()
	}

	xcconfigPath, cfgErr := writeDevXCConfig(opts.derivedData, deploymentTarget, opts.hot)
	if cfgErr != nil {
		return fail(stderr, "failed to write dev xcconfig: %v", cfgErr)
	}

	watchRoot := cwd
	if opts.workspace != "" {
		watchRoot = filepath.Dir(opts.workspace)
	} else if opts.project != "" {
		watchRoot = filepath.Dir(opts.project)
	}

	if !opts.jsonOutput {
		modeLabel := "incremental"
		if opts.hot {
			modeLabel = "hot"
		}
		fmt.Fprintf(stdout, "[dev] scheme=%s mode=%s session=%s target=iOS %s\n", opts.scheme, modeLabel, opts.sessionID, deploymentTarget)
	}

	// Initial build + full install (overlapping Swift context parsing & module pre-warm).
	buildLogPath := filepath.Join(opts.derivedData, "mote-build.log")
	start := time.Now()
	appPath, buildLog, buildErr := runDevXcodeBuild(opts.workspace, opts.project, opts.scheme, opts.derivedData, xcconfigPath, buildLogPath)
	if buildErr != nil {
		return fail(stderr, "xcodebuild failed (see %s): %v", buildLogPath, buildErr)
	}

	var swiftCtx *swiftCompileContext
	var swiftCtxWg sync.WaitGroup
	if opts.hot {
		swiftCtxWg.Add(1)
		go func() {
			defer swiftCtxWg.Done()
			swiftCtx = initSwiftHotContext(buildLog, opts.derivedData, appPath, stderr, opts.jsonOutput)
			if swiftCtx != nil && !opts.once {
				go prewarmSwiftHotContext(swiftCtx)
			}
		}()
	}

	manifest, mErr := computeAppManifest(appPath)
	if mErr != nil {
		swiftCtxWg.Wait()
		return fail(stderr, "failed to hash app bundle %s: %v", appPath, mErr)
	}
	if _, _, _, err := uploadAppBundleTimedWithClient(devClient, hosts, opts.sessionID, appPath, nil, manifest, opts.hot, true); err != nil {
		swiftCtxWg.Wait()
		return client.FailError(stderr, err)
	}
	if hotWS != nil {
		hotWS.Preconnect()
	}
	swiftCtxWg.Wait()

	if opts.jsonOutput {
		payload := map[string]any{
			"ok":               true,
			"sessionId":        opts.sessionID,
			"scheme":           opts.scheme,
			"appPath":          appPath,
			"hot":              opts.hot,
			"deploymentTarget": deploymentTarget,
			"elapsedMs":        time.Since(start).Milliseconds(),
		}
		if swiftCtx != nil {
			payload["hotReady"] = true
			payload["swiftFiles"] = len(swiftCtx.swiftFiles)
		}
		raw, _ := json.Marshal(payload)
		client.PrintJSON(stdout, raw)
	} else {
		fmt.Fprintf(stdout, "[dev] built & installed %s in %.2fs\n", filepath.Base(appPath), time.Since(start).Seconds())
	}

	if opts.once {
		return client.ExitOK
	}

	// Watch loop (native macOS kqueue watcher with tight 20ms debounce, falling back to polling).
	if !opts.jsonOutput {
		fmt.Fprintf(stdout, "[dev] watching %s (Ctrl-C to stop)\n", watchRoot)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	var nativeEventsCh <-chan []string
	var pollTickerCh <-chan time.Time
	var prevSnapshot map[string]int64
	debounceDur := devWatchNativeDebounce

	nativeWatcher, watchErr := newDevFileWatcher(watchRoot)
	if watchErr == nil && nativeWatcher != nil && nativeWatcher.IsNative() {
		defer nativeWatcher.Close()
		nativeEventsCh = nativeWatcher.Events()
	} else {
		debounceDur = devWatchPollDebounce
		prevSnapshot = scanDevWatchFiles(watchRoot)
		ticker := time.NewTicker(devWatchPollInterval)
		defer ticker.Stop()
		pollTickerCh = ticker.C
	}

	patchSeq := 0
	var pendingChanges map[string]struct{}
	var firstDetectTime time.Time
	var debounceTimer *time.Timer
	var debounceCh <-chan time.Time

	enqueueChanges := func(changed []string) {
		if len(changed) == 0 {
			return
		}
		now := time.Now()
		if pendingChanges == nil {
			pendingChanges = make(map[string]struct{}, len(changed))
			firstDetectTime = now
		}
		for _, f := range changed {
			pendingChanges[f] = struct{}{}
		}
		if debounceTimer == nil {
			debounceTimer = time.NewTimer(debounceDur)
		} else {
			if !debounceTimer.Stop() {
				select {
				case <-debounceTimer.C:
				default:
				}
			}
			debounceTimer.Reset(debounceDur)
		}
		debounceCh = debounceTimer.C
	}

	for {
		select {
		case <-sigCh:
			if !opts.jsonOutput {
				fmt.Fprintln(stdout, "\n[dev] stopped.")
			}
			return client.ExitOK

		case changed, ok := <-nativeEventsCh:
			if !ok {
				nativeEventsCh = nil
				continue
			}
			enqueueChanges(changed)

		case <-pollTickerCh:
			currSnapshot := scanDevWatchFiles(watchRoot)
			changed := diffDevWatchFiles(prevSnapshot, currSnapshot)
			if len(changed) == 0 {
				continue
			}
			prevSnapshot = currSnapshot
			enqueueChanges(changed)

		case <-debounceCh:
			debounceCh = nil
			files := sortedKeys(pendingChanges)
			detectStart := firstDetectTime
			pendingChanges = nil
			firstDetectTime = time.Time{}
			if len(files) == 0 {
				continue
			}
			compileStart := time.Now()
			watchStart := measureWatchOrigin(files, detectStart, compileStart)
			watchMs := compileStart.Sub(watchStart).Milliseconds()
			if watchMs < 0 {
				watchMs = 0
			}

			// Try fast single-file Swift hot patch when --hot is enabled.
			if opts.hot && swiftCtx != nil && len(files) == 1 && strings.HasSuffix(strings.ToLower(files[0]), ".swift") {
				// Wave 2: Zero-swift-frontend literal fast-path (<30ms local, 1 WS RTT remote).
				if absChanged, aErr := filepath.Abs(files[0]); aErr == nil {
					cleanChanged := filepath.Clean(absChanged)
					tLit := time.Now()
					if compiledSrc, hasBase := swiftCtx.compiledSources[cleanChanged]; hasBase {
						if editedBytes, rErr := os.ReadFile(cleanChanged); rErr == nil {
							if repls, litOK := diffSwiftStringLiteralsOnly(compiledSrc, string(editedBytes)); litOK && (len(repls) > 0 || swiftCtx.activeLiteralPatch[cleanChanged]) {
								if textSyms := swiftCtx.textSymbolsForFile(cleanChanged); len(textSyms) > 0 {
									abiCheckMs := time.Since(tLit).Milliseconds()
									tUp := time.Now()
									raw, litErr := sendLiteralHotPatch(hotWS, devClient, hosts, opts.sessionID, cleanChanged, textSyms, repls, hotReloadTimeoutMs)
									httpMs := time.Since(tUp).Milliseconds()
									if litErr == nil {
										swiftCtx.activeLiteralPatch[cleanChanged] = len(repls) > 0
										var hr hotReloadResponse
										_ = json.Unmarshal(raw, &hr)
										applyMs := int64(math.Round(hr.TotalMs))
										uploadMs := httpMs - applyMs
										if uploadMs < 0 {
											uploadMs = 0
										}
										totalDur := time.Since(watchStart)
										totalMs := totalDur.Milliseconds()
										if opts.jsonOutput {
											enriched := enrichHotReloadJSON(raw, map[string]any{
												"watch":    watchMs,
												"compile":  int64(0),
												"abi":      abiCheckMs,
												"link":     int64(0),
												"sign":     int64(0),
												"upload":   uploadMs,
												"apply":    applyMs,
												"dlopen":   hr.DlopenMs,
												"rebind":   hr.RebindMs,
												"redraw":   hr.RedrawMs,
												"total":    totalMs,
												"fastPath": "literal",
											})
											client.PrintJSON(stdout, enriched)
										} else {
											fmt.Fprintf(
												stdout,
												"[hot] %s reloaded in %.2fs (%dms: watch=%dms compile=0ms abi=%dms link=0ms sign=0ms upload=%dms apply=%dms [literal]; %d symbols, @State preserved)\n",
												filepath.Base(files[0]),
												totalDur.Seconds(),
												totalMs,
												watchMs,
												abiCheckMs,
												uploadMs,
												applyMs,
												hr.ReboundCount,
											)
										}
										continue
									}
								}
							}
						}
					}
				}

				// Wave 1: Explicit-module swift-frontend + pure-Go Mach-O ABI + direct ld + persistent binary WS.
				patchSeq++
				patchName := fmt.Sprintf("patch_%d", patchSeq)
				res, patchErr := buildHotPatchDylib(swiftCtx, files[0], opts.derivedData, patchName)
				if patchErr == nil && res != nil && res.abiSafe {
					tUp := time.Now()
					raw, upErr := uploadHotPatchViaWSOrHTTP(hotWS, devClient, hosts, opts.sessionID, res, hotReloadTimeoutMs)
					httpMs := time.Since(tUp).Milliseconds()
					if res.dylibPath != "" {
						_ = os.Remove(res.dylibPath)
					}
					if upErr == nil {
						if absChanged, aErr := filepath.Abs(files[0]); aErr == nil {
							cleanChanged := filepath.Clean(absChanged)
							if res.compiledSource != "" {
								swiftCtx.compiledSources[cleanChanged] = res.compiledSource
							}
							if len(res.textSymbols) > 0 {
								swiftCtx.fileTextSymbols[cleanChanged] = res.textSymbols
							}
							swiftCtx.activeLiteralPatch[cleanChanged] = false
						}
						var hr hotReloadResponse
						_ = json.Unmarshal(raw, &hr)
						applyMs := int64(math.Round(hr.TotalMs))
						uploadMs := httpMs - applyMs
						if uploadMs < 0 {
							uploadMs = 0
						}
						totalDur := time.Since(watchStart)
						totalMs := totalDur.Milliseconds()
						if opts.jsonOutput {
							enriched := enrichHotReloadJSON(raw, map[string]any{
								"watch":   watchMs,
								"compile": res.compileMs,
								"abi":     res.abiMs,
								"link":    res.linkMs,
								"sign":    res.signMs,
								"upload":  uploadMs,
								"apply":   applyMs,
								"dlopen":  hr.DlopenMs,
								"rebind":  hr.RebindMs,
								"redraw":  hr.RedrawMs,
								"total":   totalMs,
							})
							client.PrintJSON(stdout, enriched)
						} else {
							fmt.Fprintf(
								stdout,
								"[hot] %s reloaded in %.2fs (%dms: watch=%dms compile=%dms abi=%dms link=%dms sign=%dms upload=%dms apply=%dms; %d symbols, @State preserved)\n",
								filepath.Base(files[0]),
								totalDur.Seconds(),
								totalMs,
								watchMs,
								res.compileMs,
								res.abiMs,
								res.linkMs,
								res.signMs,
								uploadMs,
								applyMs,
								hr.ReboundCount,
							)
						}
						continue
					}
					if !opts.jsonOutput {
						fmt.Fprintf(stderr, "[hot] upload failed (%v), falling back to incremental build\n", upErr)
					}
				} else if res != nil && !res.abiSafe {
					if !opts.jsonOutput {
						fmt.Fprintf(stdout, "[hot] ABI change detected (%s; compile=%dms abi=%dms), falling back to incremental build\n", res.abiBreakReason, res.compileMs, res.abiMs)
					}
				} else if patchErr != nil && !opts.jsonOutput {
					fmt.Fprintf(stderr, "[hot] patch failed (%v), falling back to incremental build\n", patchErr)
				}
			}

			// Incremental xcodebuild + delta install.
			tBuild := time.Now()
			newAppPath, newBuildLog, incErr := runDevXcodeBuild(opts.workspace, opts.project, opts.scheme, opts.derivedData, xcconfigPath, buildLogPath)
			buildMs := time.Since(tBuild).Milliseconds()
			if incErr != nil {
				if !opts.jsonOutput {
					fmt.Fprintf(stderr, "[dev] build failed (see %s): %v\n", buildLogPath, incErr)
				}
				continue
			}
			tHash := time.Now()
			newManifest, hmErr := computeAppManifest(newAppPath)
			hashMs := time.Since(tHash).Milliseconds()
			if hmErr != nil {
				if !opts.jsonOutput {
					fmt.Fprintf(stderr, "[dev] hash failed: %v\n", hmErr)
				}
				continue
			}
			usedDelta, archiveMs, installMs, upErr := uploadAppBundleTimedWithClient(devClient, hosts, opts.sessionID, newAppPath, manifest, newManifest, opts.hot, true)
			if upErr != nil {
				if !opts.jsonOutput {
					fmt.Fprintf(stderr, "[dev] install failed: %v\n", upErr)
				}
				continue
			}
			manifest = newManifest
			appPath = newAppPath
			var ctxMs int64
			if opts.hot {
				tCtx := time.Now()
				swiftCtx = initSwiftHotContext(newBuildLog, opts.derivedData, appPath, stderr, opts.jsonOutput)
				ctxMs = time.Since(tCtx).Milliseconds()
			}
			if !opts.jsonOutput {
				kind := "full"
				if usedDelta {
					kind = "delta"
				}
				totalDur := time.Since(watchStart)
				fmt.Fprintf(
					stdout,
					"[dev] %s rebuilt & installed %s in %.2fs (%dms: watch=%dms build=%dms hash=%dms archive=%dms install=%dms ctx=%dms)\n",
					kind,
					filepath.Base(appPath),
					totalDur.Seconds(),
					totalDur.Milliseconds(),
					watchMs,
					buildMs,
					hashMs,
					archiveMs,
					installMs,
					ctxMs,
				)
			}
		}
	}
}

func initSwiftHotContext(buildLog, derivedData, appPath string, stderr io.Writer, jsonOutput bool) *swiftCompileContext {
	ctx, err := resolveSwiftHotContext(buildLog, derivedData, appPath)
	if err != nil {
		if !jsonOutput {
			fmt.Fprintf(stderr, "[hot] disabled (could not parse SwiftDriver flags: %v)\n", err)
		}
		return nil
	}
	syms, abi, err := collectBaselineSymbols(ctx.debugDylibPath)
	if err != nil {
		if !jsonOutput {
			fmt.Fprintf(stderr, "[hot] disabled (could not read baseline symbols: %v)\n", err)
		}
		return nil
	}
	ctx.baselineSymbols = syms
	ctx.baselineABI = abi
	if opaqueSigs, oErr := readMachOOpaqueTypeSignatures(ctx.debugDylibPath); oErr == nil {
		ctx.baselineOpaqueSigs = opaqueSigs
	}
	ctx.populateLiteralFastPathState()
	return ctx
}

func buildSwiftFrontendArgs(ctx *swiftCompileContext, absPrimary, patchO string, useExplicit bool) []string {
	feArgs := make([]string, 0, len(ctx.swiftFiles)+len(ctx.frontendFlags)+len(ctx.explicitModuleFlags)+len(ctx.pluginFlags)+8)
	feArgs = append(feArgs, "-frontend", "-c", "-primary-file", absPrimary)
	cleanPrimary := filepath.Clean(absPrimary)
	for _, f := range ctx.swiftFiles {
		if filepath.Clean(f) == cleanPrimary {
			continue
		}
		feArgs = append(feArgs, f)
	}
	feArgs = append(feArgs, ctx.frontendFlags...)
	if useExplicit && len(ctx.explicitModuleFlags) > 0 {
		feArgs = append(feArgs, ctx.explicitModuleFlags...)
	}
	feArgs = append(feArgs, ctx.pluginFlags...)
	feArgs = append(feArgs, "-o", patchO)
	return feArgs
}

func isExplicitModuleFallbackError(output string) bool {
	return strings.Contains(output, "missing required module") ||
		strings.Contains(output, "no such module") ||
		strings.Contains(output, "precompiled file") ||
		strings.Contains(output, "explicit-swift-module-map-file") ||
		strings.Contains(output, "cannot be loaded due to a configuration mismatch")
}

// buildHotPatchDylib compiles a single changed Swift file, runs pure-Go Mach-O
// ABI safety checks against the baseline debug dylib, generates arm64
// hidden-symbol trampolines when needed, links & ad-hoc signs patch_<n>.dylib
// directly via ld, and pre-buffers compressed upload bytes in memory.
func buildHotPatchDylib(ctx *swiftCompileContext, primaryFile, workDir, patchName string) (*hotPatchResult, error) {
	absPrimary, err := filepath.Abs(primaryFile)
	if err != nil {
		return nil, err
	}

	patchO := filepath.Join(workDir, patchName+".o")
	stubsS := filepath.Join(workDir, patchName+"_stubs.s")
	stubsO := filepath.Join(workDir, patchName+"_stubs.o")
	patchDylib := filepath.Join(workDir, patchName+".dylib")
	defer func() {
		_ = os.Remove(patchO)
		_ = os.Remove(stubsS)
		_ = os.Remove(stubsO)
	}()

	useExplicit := len(ctx.explicitModuleFlags) > 0 && ctx.explicitModuleMapPath != ""
	if useExplicit {
		if _, statErr := os.Stat(ctx.explicitModuleMapPath); statErr != nil {
			useExplicit = false
		}
	}

	t0 := time.Now()
	feCmd := exec.Command(ctx.frontendPath, buildSwiftFrontendArgs(ctx, absPrimary, patchO, useExplicit)...)
	if out, feErr := feCmd.CombinedOutput(); feErr != nil {
		outStr := string(out)
		if useExplicit && isExplicitModuleFallbackError(outStr) {
			// Fall back to implicit ModuleCache.noindex (e.g., if a new framework was imported mid-session).
			retryCmd := exec.Command(ctx.frontendPath, buildSwiftFrontendArgs(ctx, absPrimary, patchO, false)...)
			if retryOut, retryErr := retryCmd.CombinedOutput(); retryErr != nil {
				return nil, fmt.Errorf("swift-frontend failed: %s", truncateBuildOutput(string(retryOut)))
			}
		} else {
			return nil, fmt.Errorf("swift-frontend failed: %s", truncateBuildOutput(outStr))
		}
	}
	compileMs := time.Since(t0).Milliseconds()

	// Inspect patch object symbols & undefined references in pure Go via debug/macho.
	tABI := time.Now()
	patchSyms, undefNames, err := readMachOSymbols(patchO)
	if err != nil {
		return nil, fmt.Errorf("read symbols %s: %w", patchO, err)
	}
	if safe, reason := checkHotPatchABISafety(ctx.baselineABI, patchSyms); !safe {
		return &hotPatchResult{
			abiSafe:        false,
			abiBreakReason: reason,
			compileMs:      compileMs,
			abiMs:          time.Since(tABI).Milliseconds(),
		}, nil
	}
	if len(ctx.baselineOpaqueSigs) > 0 {
		patchOpaqueSigs, oErr := readMachOOpaqueTypeSignatures(patchO)
		if oErr != nil {
			return &hotPatchResult{
				abiSafe:        false,
				abiBreakReason: fmt.Sprintf("opaque return type inspection failed: %v", oErr),
				compileMs:      compileMs,
				abiMs:          time.Since(tABI).Milliseconds(),
			}, nil
		}
		if safe, reason := checkHotPatchOpaqueTypeSafety(ctx.baselineOpaqueSigs, patchOpaqueSigs); !safe {
			return &hotPatchResult{
				abiSafe:        false,
				abiBreakReason: reason,
				compileMs:      compileMs,
				abiMs:          time.Since(tABI).Milliseconds(),
			}, nil
		}
	}
	hidden := findHiddenUndefinedSymbolList(ctx.baselineSymbols, undefNames)
	patchTextSyms, _ := readMachOTextSymbols(patchO)
	var compiledSrc string
	if srcBytes, rErr := os.ReadFile(absPrimary); rErr == nil {
		compiledSrc = string(srcBytes)
	}
	abiMs := time.Since(tABI).Milliseconds()

	t1 := time.Now()
	clang := ctx.clangPath
	if clang == "" {
		clang = "clang"
	}

	linkInputs := []string{patchO}
	if len(hidden) > 0 {
		asmSrc := generateHiddenTrampolinesASM(hidden)
		if err := os.WriteFile(stubsS, []byte(asmSrc), 0o644); err != nil {
			return nil, fmt.Errorf("write stubs asm: %w", err)
		}
		asmCmd := exec.Command(clang, "-target", ctx.targetTriple, "-c", stubsS, "-o", stubsO)
		if out, err := asmCmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("clang assemble stubs failed: %s", truncateBuildOutput(string(out)))
		}
		linkInputs = append(linkInputs, stubsO)
	}

	var signMs int64
	linkedViaDirectLD := false
	if ctx.ldPath != "" && ctx.targetArch != "" && ctx.minOSVersion != "" && ctx.sdkVersion != "" && ctx.sdkPath != "" {
		ldArgs := []string{
			"-dylib",
			"-arch", ctx.targetArch,
			"-platform_version", "ios-simulator", ctx.minOSVersion, ctx.sdkVersion,
			"-adhoc_codesign",
			"-ignore_auto_link",
			"-undefined", "dynamic_lookup",
			"-interposable",
			"-S",
			"-syslibroot", ctx.sdkPath,
			"-lSystem",
			"-o", patchDylib,
		}
		ldArgs = append(ldArgs, linkInputs...)
		ldCmd := exec.Command(ctx.ldPath, ldArgs...)
		if _, ldErr := ldCmd.CombinedOutput(); ldErr == nil {
			linkedViaDirectLD = true
		}
	}

	linkMs := time.Since(t1).Milliseconds()

	if !linkedViaDirectLD {
		// Fallback to clang -dynamiclib + codesign if direct ld is unavailable or rejected a flag.
		tFallbackLink := time.Now()
		linkArgs := []string{
			"-target", ctx.targetTriple,
			"-isysroot", ctx.sdkPath,
			"-dynamiclib",
			"-undefined", "dynamic_lookup",
			"-Xlinker", "-interposable",
			"-Xlinker", "-S",
		}
		if ctx.swiftLibDir != "" {
			linkArgs = append(linkArgs, "-L"+ctx.swiftLibDir)
		}
		linkArgs = append(linkArgs, "-L/usr/lib/swift", "-o", patchDylib)
		linkArgs = append(linkArgs, linkInputs...)
		linkCmd := exec.Command(clang, linkArgs...)
		if out, err := linkCmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("clang link failed: %s", truncateBuildOutput(string(out)))
		}
		linkMs = time.Since(tFallbackLink).Milliseconds()

		tSign := time.Now()
		signCmd := exec.Command("codesign", "--force", "--sign", "-", "--timestamp=none", patchDylib)
		if out, err := signCmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("codesign failed: %s", truncateBuildOutput(string(out)))
		}
		signMs = time.Since(tSign).Milliseconds()
	}

	rawBytes, err := os.ReadFile(patchDylib)
	if err != nil {
		return nil, err
	}
	_ = os.Remove(patchDylib)

	var gzBuf bytes.Buffer
	gzBuf.Grow(len(rawBytes) / 3)
	if gzw, gzErr := gzip.NewWriterLevel(&gzBuf, gzip.BestSpeed); gzErr == nil {
		_, _ = gzw.Write(rawBytes)
		_ = gzw.Close()
	}

	return &hotPatchResult{
		filename:       patchName + ".dylib",
		size:           int64(len(rawBytes)),
		rawBytes:       rawBytes,
		gzipBytes:      gzBuf.Bytes(),
		compiledSource: compiledSrc,
		textSymbols:    patchTextSyms,
		hiddenCount:    len(hidden),
		compileMs:      compileMs,
		abiMs:          abiMs,
		linkMs:         linkMs,
		signMs:         signMs,
		abiSafe:        true,
	}, nil
}

func uploadHotPatchViaWSOrHTTP(hotWS *devHotReloadWSClient, httpClient *http.Client, hosts []client.Host, sessionID string, res *hotPatchResult, timeoutMs int) ([]byte, error) {
	if hotWS != nil && len(hosts) == 1 && len(res.rawBytes) > 0 {
		useGzip := !isLoopbackHostURL(hosts[0].URL)
		raw, wsErr := hotWS.SendDylib(res, useGzip, time.Duration(timeoutMs)*time.Millisecond)
		if wsErr == nil {
			return raw, nil
		}
		// If the agent itself rejected the patch (e.g. HOT_RELOAD_FAILED), do not
		// retry over HTTP; only fall back to HTTP on WS upgrade/transport errors.
		var apiErr *client.APIRequestError
		if errors.As(wsErr, &apiErr) && apiErr.Status != 404 {
			return nil, wsErr
		}
	}
	return uploadHotPatchToHosts(httpClient, hosts, sessionID, res, timeoutMs)
}

func sendLiteralHotPatch(hotWS *devHotReloadWSClient, httpClient *http.Client, hosts []client.Host, sessionID, fileKey string, symbols []string, replacements []swiftLiteralReplacement, timeoutMs int) ([]byte, error) {
	if hotWS != nil && len(hosts) == 1 {
		raw, wsErr := hotWS.SendLiteralPatch(fileKey, symbols, replacements, time.Duration(timeoutMs)*time.Millisecond)
		if wsErr == nil {
			return raw, nil
		}
		var apiErr *client.APIRequestError
		if errors.As(wsErr, &apiErr) && apiErr.Status != 404 {
			return nil, wsErr
		}
	}
	if httpClient == nil {
		httpClient = client.HTTPClient
	}
	reqBody, err := json.Marshal(map[string]any{
		"fileKey":      fileKey,
		"symbols":      symbols,
		"replacements": replacements,
	})
	if err != nil {
		return nil, err
	}
	var lastErr error
	for _, host := range hosts {
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs)*time.Millisecond)
		endpoint := client.SessionURL(host, sessionID, "/hot-reload")
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(reqBody))
		if reqErr != nil {
			cancel()
			lastErr = reqErr
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		if trimmed := strings.TrimSpace(host.Token); trimmed != "" {
			req.Header.Set("Authorization", "Bearer "+trimmed)
		}
		resp, doErr := httpClient.Do(req)
		if doErr != nil {
			cancel()
			lastErr = doErr
			continue
		}
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		cancel()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		apiRes := &client.APIResponse{Status: resp.StatusCode, Body: body, Header: resp.Header}
		if apiRes.Status >= 200 && apiRes.Status < 300 {
			return body, nil
		}
		lastErr = client.ErrorFromResponse(apiRes)
	}
	if lastErr == nil {
		lastErr = &client.UnreachableError{Message: "no hosts configured"}
	}
	return nil, lastErr
}

func uploadHotPatchToHosts(httpClient *http.Client, hosts []client.Host, sessionID string, res *hotPatchResult, timeoutMs int) ([]byte, error) {
	if httpClient == nil {
		httpClient = client.HTTPClient
	}
	if len(res.rawBytes) == 0 && res.dylibPath != "" {
		return uploadBinaryToHostsWithClient(httpClient, hosts, sessionID, "/hot-reload", res.dylibPath, res.filename, res.size, timeoutMs)
	}
	var lastErr error
	for _, host := range hosts {
		useGzip := !isLoopbackHostURL(host.URL) && len(res.gzipBytes) > 0 && len(res.gzipBytes) < len(res.rawBytes)
		body, err := postHotPatchBytes(httpClient, host, sessionID, res, useGzip, timeoutMs)
		if err == nil {
			return body, nil
		}
		var apiErr *client.APIRequestError
		if errors.As(err, &apiErr) && !client.IsSessionNotFoundAPIError(apiErr) {
			return nil, err
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = &client.UnreachableError{Message: "no hosts configured"}
	}
	return nil, lastErr
}

func postHotPatchBytes(httpClient *http.Client, host client.Host, sessionID string, res *hotPatchResult, useGzip bool, timeoutMs int) ([]byte, error) {
	payload := res.rawBytes
	if useGzip {
		payload = res.gzipBytes
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()

	endpoint := client.SessionURL(host, sessionID, "/hot-reload")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, &client.UnreachableError{Message: fmt.Sprintf("Cannot reach mote daemon at %s: %v", client.URLOrigin(endpoint), err)}
	}
	req.ContentLength = int64(len(payload))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Filename", res.filename)
	if useGzip {
		req.Header.Set("Content-Encoding", "gzip")
	}
	if trimmed := strings.TrimSpace(host.Token); trimmed != "" {
		req.Header.Set("Authorization", "Bearer "+trimmed)
	}
	resp, doErr := httpClient.Do(req)
	if doErr != nil {
		return nil, &client.UnreachableError{Message: fmt.Sprintf("Cannot reach mote daemon at %s: %v", client.URLOrigin(endpoint), doErr)}
	}
	body, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil {
		return nil, &client.UnreachableError{Message: fmt.Sprintf("Cannot reach mote daemon at %s: %v", client.URLOrigin(endpoint), readErr)}
	}
	apiRes := &client.APIResponse{Status: resp.StatusCode, Body: body, Header: resp.Header}
	if apiRes.Status >= 200 && apiRes.Status < 300 {
		return body, nil
	}
	return nil, client.ErrorFromResponse(apiRes)
}

// writeDevXCConfig creates a temporary xcconfig file so xcodebuild builds for
// arm64 simulator matching the host runtime without touching .xcodeproj, while
// disabling unnecessary indexing, coverage, dSYM, and localization passes.
func writeDevXCConfig(dir, deploymentTarget string, hot bool) (string, error) {
	if deploymentTarget == "" {
		deploymentTarget = "17.0"
	}
	var b strings.Builder
	b.WriteString("ARCHS = arm64\n")
	b.WriteString("ONLY_ACTIVE_ARCH = YES\n")
	fmt.Fprintf(&b, "IPHONEOS_DEPLOYMENT_TARGET = %s\n", deploymentTarget)
	b.WriteString("COMPILER_INDEX_STORE_ENABLE = NO\n")
	b.WriteString("SWIFT_EMIT_LOC_STRINGS = NO\n")
	b.WriteString("CLANG_COVERAGE_MAPPING = NO\n")
	b.WriteString("GCC_INSTRUMENT_PROGRAM_FLOW_ARCS = NO\n")
	b.WriteString("CLANG_STATIC_ANALYZER_ENABLED = NO\n")
	b.WriteString("DEBUG_INFORMATION_FORMAT = dwarf\n")
	b.WriteString("DWARF_DSYM_FILE_SHOULD_ACCOMPANY_PRODUCT = NO\n")
	b.WriteString("ENABLE_PREVIEWS = NO\n")
	if hot {
		b.WriteString("ENABLE_DEBUG_DYLIB = YES\n")
		b.WriteString("OTHER_LDFLAGS = $(inherited) -Xlinker -interposable\n")
	}
	path := filepath.Join(dir, "mote-dev.xcconfig")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

func runDevXcodeBuild(workspace, project, scheme, derivedData, xcconfigPath, buildLogPath string) (string, string, error) {
	args := []string{}
	if workspace != "" {
		args = append(args, "-workspace", workspace)
	} else if project != "" {
		args = append(args, "-project", project)
	}
	args = append(args,
		"-scheme", scheme,
		"-sdk", "iphonesimulator",
		"-destination", "generic/platform=iOS Simulator",
		"-configuration", "Debug",
		"-derivedDataPath", derivedData,
		"-xcconfig", xcconfigPath,
		"-skipPackagePluginValidation",
		"-skipMacroValidation",
		"-skipPackageUpdates",
		"build",
	)
	cmd := exec.Command("xcodebuild", args...)
	out, err := cmd.CombinedOutput()
	buildLog := string(out)
	_ = os.WriteFile(buildLogPath, out, 0o644)
	if err != nil {
		return "", buildLog, fmt.Errorf("%w", err)
	}
	productsDir := filepath.Join(derivedData, "Build", "Products", "Debug-iphonesimulator")
	apps, _ := filepath.Glob(filepath.Join(productsDir, "*.app"))
	if len(apps) == 0 {
		return "", buildLog, fmt.Errorf("no .app bundle found under %s", productsDir)
	}
	sort.Strings(apps)
	return apps[0], buildLog, nil
}

func detectXcodeProject(dir string) (workspace, project string, err error) {
	workspaces, _ := filepath.Glob(filepath.Join(dir, "*.xcworkspace"))
	// Ignore project.xcworkspace nested inside .xcodeproj (Glob won't match it anyway).
	if len(workspaces) > 0 {
		sort.Strings(workspaces)
		return workspaces[0], "", nil
	}
	projects, _ := filepath.Glob(filepath.Join(dir, "*.xcodeproj"))
	if len(projects) > 0 {
		sort.Strings(projects)
		return "", projects[0], nil
	}
	if isExpoOrRNProject(dir) {
		return "", "", fmt.Errorf("mote dev currently targets native iOS Xcode projects; detected an Expo / React Native project in %s.\nFor live Fast Refresh, start Metro and run:\n  mote forward <sessionId> 8081\n  mote open <sessionId> \"exp+<scheme>://expo-development-client/?url=http%%3A%%2F%%2F127.0.0.1%%3A8081\"\n(Or use 'mote ensure <sessionId>' for EAS builds.)", dir)
	}
	if isAndroidGradleProject(dir) {
		return "", "", fmt.Errorf("mote dev currently targets native iOS Xcode projects; detected an Android Gradle project in %s.\nBuild and install directly with:\n  ./gradlew assembleDebug && mote install <sessionId> app/build/outputs/apk/debug/app-debug.apk --launch", dir)
	}
	return "", "", fmt.Errorf("no .xcworkspace or .xcodeproj found in %s (pass --project or --workspace; mote dev currently targets native iOS Xcode projects)", dir)
}

func isExpoOrRNProject(dir string) bool {
	for _, name := range []string{"app.json", "app.config.js", "app.config.ts", "app.config.mjs", "metro.config.js", "metro.config.cjs"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	if data, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		s := string(data)
		if strings.Contains(s, `"expo"`) || strings.Contains(s, `"react-native"`) {
			return true
		}
	}
	return false
}

func isAndroidGradleProject(dir string) bool {
	for _, name := range []string{"gradlew", "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

func detectXcodeScheme(workspace, project string) (string, error) {
	args := []string{"-list", "-json"}
	if workspace != "" {
		args = append([]string{"-workspace", workspace}, args...)
	} else if project != "" {
		args = append([]string{"-project", project}, args...)
	}
	out, err := exec.Command("xcodebuild", args...).Output()
	if err != nil {
		return "", err
	}
	var parsed struct {
		Workspace struct {
			Schemes []string `json:"schemes"`
		} `json:"workspace"`
		Project struct {
			Schemes []string `json:"schemes"`
		} `json:"project"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return "", err
	}
	schemes := parsed.Workspace.Schemes
	if len(schemes) == 0 {
		schemes = parsed.Project.Schemes
	}
	if len(schemes) == 0 {
		return "", fmt.Errorf("no schemes found")
	}
	return schemes[0], nil
}

func detectSessionDeploymentTarget(hosts []client.Host, sessionID string) string {
	target, _ := detectSessionDeploymentTargetAndHost(hosts, sessionID)
	return target
}

func detectSessionDeploymentTargetAndHost(hosts []client.Host, sessionID string) (string, []client.Host) {
	for _, host := range hosts {
		raw, err := client.RequestJSON("GET", strings.TrimRight(host.URL, "/")+"/api/sessions", nil, 15_000, host.Token)
		if err != nil {
			continue
		}
		var sessions []client.Session
		if json.Unmarshal(raw, &sessions) != nil {
			continue
		}
		for _, s := range sessions {
			if s.ID == sessionID {
				pinned := []client.Host{host}
				if s.Device != nil && s.Device.Runtime != "" {
					if target := normalizeMajorRuntime(s.Device.Runtime); target != "" {
						return target, pinned
					}
				}
				return detectHostDeviceDeploymentTarget(pinned), pinned
			}
		}
	}
	return detectHostDeviceDeploymentTarget(hosts), hosts
}

func detectHostDeviceDeploymentTarget(hosts []client.Host) string {
	for _, host := range hosts {
		raw, err := client.RequestJSON("GET", strings.TrimRight(host.URL, "/")+"/api/devices", nil, 15_000, host.Token)
		if err != nil {
			continue
		}
		var devices []client.DeviceTemplate
		if json.Unmarshal(raw, &devices) != nil {
			continue
		}
		for _, d := range devices {
			if d.Platform == "ios" && d.Runtime != "" {
				if target := normalizeMajorRuntime(d.Runtime); target != "" {
					return target
				}
			}
		}
	}
	return "17.0"
}

// normalizeMajorRuntime extracts "<major>.0" from runtime strings like
// "26.4", "iOS 26.4", or "com.apple.CoreSimulator.SimRuntime.iOS-26-4".
func normalizeMajorRuntime(runtimeStr string) string {
	r := strings.TrimSpace(runtimeStr)
	if idx := strings.LastIndex(r, "iOS-"); idx >= 0 {
		r = r[idx+4:]
		r = strings.ReplaceAll(r, "-", ".")
	}
	r = strings.TrimPrefix(r, "iOS ")
	r = strings.TrimPrefix(r, "ios ")
	parts := strings.Split(r, ".")
	if len(parts) > 0 && isDigits(parts[0]) {
		return parts[0] + ".0"
	}
	return ""
}

func computeAppManifest(appPath string) (appFileManifest, error) {
	absPath, err := filepath.Abs(appPath)
	if err != nil {
		return nil, err
	}
	parentDir := filepath.Dir(absPath)
	manifest := make(appFileManifest)

	type hashJob struct {
		rel  string
		path string
	}
	var jobs []hashJob

	err = filepath.WalkDir(absPath, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(parentDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			manifest[rel] = "symlink:" + target
			return nil
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		jobs = append(jobs, hashJob{rel: rel, path: path})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(jobs) == 0 {
		return manifest, nil
	}

	workers := runtime.GOMAXPROCS(0)
	if workers > 8 {
		workers = 8
	}
	if workers > len(jobs) {
		workers = len(jobs)
	}
	if workers <= 1 {
		for _, j := range jobs {
			sum, hErr := sha256File(j.path)
			if hErr != nil {
				return nil, hErr
			}
			manifest[j.rel] = sum
		}
		return manifest, nil
	}

	jobCh := make(chan hashJob, len(jobs))
	for _, j := range jobs {
		jobCh <- j
	}
	close(jobCh)

	var mu sync.Mutex
	var firstErr error
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for j := range jobCh {
				mu.Lock()
				failed := firstErr != nil
				mu.Unlock()
				if failed {
					return
				}
				sum, hErr := sha256File(j.path)
				mu.Lock()
				if hErr != nil && firstErr == nil {
					firstErr = hErr
				} else if hErr == nil {
					manifest[j.rel] = sum
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return manifest, nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// createDeltaAppArchive builds a fast-compressed gzipped tarball containing
// only files whose hash changed or was added compared to prev.
func createDeltaAppArchive(appPath string, prev, curr appFileManifest) (archivePath, filename string, size int64, changedCount int, err error) {
	absPath, err := filepath.Abs(appPath)
	if err != nil {
		return "", "", 0, 0, err
	}
	parentDir := filepath.Dir(absPath)
	baseName := filepath.Base(absPath)
	filename = baseName + ".delta.tar.gz"

	var changed []string
	for rel, hash := range curr {
		if prev == nil || prev[rel] != hash {
			changed = append(changed, rel)
		}
	}
	sort.Strings(changed)

	tmpFile, err := os.CreateTemp("", "mote-delta-*.tar.gz")
	if err != nil {
		return "", "", 0, 0, err
	}
	tmpPath := tmpFile.Name()
	cleanup := func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
	}

	gzw, err := gzip.NewWriterLevel(tmpFile, gzip.BestSpeed)
	if err != nil {
		cleanup()
		return "", "", 0, 0, err
	}
	tw := tar.NewWriter(gzw)

	for _, rel := range changed {
		fullPath := filepath.Join(parentDir, filepath.FromSlash(rel))
		info, err := os.Lstat(fullPath)
		if err != nil {
			_ = tw.Close()
			_ = gzw.Close()
			cleanup()
			return "", "", 0, 0, err
		}
		var linkTarget string
		if info.Mode()&os.ModeSymlink != 0 {
			linkTarget, err = os.Readlink(fullPath)
			if err != nil {
				_ = tw.Close()
				_ = gzw.Close()
				cleanup()
				return "", "", 0, 0, err
			}
		}
		hdr, err := tar.FileInfoHeader(info, linkTarget)
		if err != nil {
			_ = tw.Close()
			_ = gzw.Close()
			cleanup()
			return "", "", 0, 0, err
		}
		hdr.Name = rel
		hdr.Mode = int64(info.Mode().Perm()) | (hdr.Mode &^ 0o7777)
		if err := tw.WriteHeader(hdr); err != nil {
			_ = tw.Close()
			_ = gzw.Close()
			cleanup()
			return "", "", 0, 0, err
		}
		if info.Mode().IsRegular() {
			f, err := os.Open(fullPath)
			if err != nil {
				_ = tw.Close()
				_ = gzw.Close()
				cleanup()
				return "", "", 0, 0, err
			}
			_, copyErr := io.Copy(tw, f)
			_ = f.Close()
			if copyErr != nil {
				_ = tw.Close()
				_ = gzw.Close()
				cleanup()
				return "", "", 0, 0, copyErr
			}
		}
	}

	if err := tw.Close(); err != nil {
		_ = gzw.Close()
		cleanup()
		return "", "", 0, 0, err
	}
	if err := gzw.Close(); err != nil {
		cleanup()
		return "", "", 0, 0, err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", "", 0, 0, err
	}
	stat, err := os.Stat(tmpPath)
	if err != nil {
		_ = os.Remove(tmpPath)
		return "", "", 0, 0, err
	}
	return tmpPath, filename, stat.Size(), len(changed), nil
}

func isDeltaNoBaseError(err error) bool {
	var apiErr *client.APIRequestError
	if !errors.As(err, &apiErr) {
		return false
	}
	if apiErr.Status == 409 {
		if strings.EqualFold(apiErr.Code, "DELTA_NO_BASE") || strings.Contains(apiErr.Message, "DELTA_NO_BASE") {
			return true
		}
	}
	return false
}

func installQueryString(launch, hotReload, delta bool) string {
	var params []string
	if launch {
		params = append(params, "launch=true")
	}
	if hotReload {
		params = append(params, "hotReload=true")
	}
	if delta {
		params = append(params, "delta=true", "grantPermissions=false")
	}
	if len(params) == 0 {
		return "/install"
	}
	return "/install?" + strings.Join(params, "&")
}

// uploadAppBundleWithFallback uploads a delta archive when prevManifest is
// non-nil, automatically retrying a full .app.tar.gz upload if the daemon
// returns HTTP 409 DELTA_NO_BASE.
func uploadAppBundleWithFallback(hosts []client.Host, sessionID, appPath string, prevManifest, currManifest appFileManifest, hotReload, launch bool) (usedDelta bool, err error) {
	usedDelta, _, _, err = uploadAppBundleTimedWithClient(client.HTTPClient, hosts, sessionID, appPath, prevManifest, currManifest, hotReload, launch)
	return usedDelta, err
}

func uploadAppBundleTimedWithClient(httpClient *http.Client, hosts []client.Host, sessionID, appPath string, prevManifest, currManifest appFileManifest, hotReload, launch bool) (usedDelta bool, archiveMs, installMs int64, err error) {
	if prevManifest != nil {
		tArch := time.Now()
		deltaPath, deltaName, deltaSize, changed, dErr := createDeltaAppArchive(appPath, prevManifest, currManifest)
		dArchMs := time.Since(tArch).Milliseconds()
		if dErr == nil && changed > 0 {
			defer os.Remove(deltaPath)
			subpath := installQueryString(launch, hotReload, true)
			tUp := time.Now()
			_, upErr := uploadBinaryToHostsWithClient(httpClient, hosts, sessionID, subpath, deltaPath, deltaName, deltaSize, installUploadTimeoutMs)
			dUpMs := time.Since(tUp).Milliseconds()
			if upErr == nil {
				return true, dArchMs, dUpMs, nil
			}
			if !isDeltaNoBaseError(upErr) {
				return false, dArchMs, dUpMs, upErr
			}
			// Daemon returned 409 DELTA_NO_BASE -> fall through to full upload.
		}
	}

	tArch := time.Now()
	fullPath, fullName, fullSize, aErr := archiveAppBundle(appPath)
	fArchMs := time.Since(tArch).Milliseconds()
	if aErr != nil {
		return false, fArchMs, 0, aErr
	}
	defer os.Remove(fullPath)
	subpath := installQueryString(launch, hotReload, false)
	tUp := time.Now()
	_, err = uploadBinaryToHostsWithClient(httpClient, hosts, sessionID, subpath, fullPath, fullName, fullSize, installUploadTimeoutMs)
	fUpMs := time.Since(tUp).Milliseconds()
	return false, fArchMs, fUpMs, err
}

func measureWatchOrigin(files []string, detectStart, compileStart time.Time) time.Time {
	origin := detectStart
	if origin.IsZero() {
		origin = compileStart
	}
	for _, f := range files {
		info, err := os.Stat(f)
		if err != nil {
			continue
		}
		mt := info.ModTime()
		if !mt.After(compileStart) && compileStart.Sub(mt) <= 5*time.Second {
			if mt.Before(origin) {
				origin = mt
			}
		}
	}
	return origin
}

func enrichHotReloadJSON(raw []byte, timings map[string]any) []byte {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return raw
	}
	m["timingsMs"] = timings
	out, err := json.Marshal(m)
	if err != nil {
		return raw
	}
	return out
}

func shouldSkipDevWatchDir(name string) bool {
	switch name {
	case ".git", "DerivedData", "build", "node_modules", ".build":
		return true
	}
	return false
}

func scanDevWatchFiles(root string) map[string]int64 {
	state := make(map[string]int64)
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if shouldSkipDevWatchDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !isWatchedDevFile(path) {
			return nil
		}
		if info, iErr := d.Info(); iErr == nil {
			state[path] = info.ModTime().UnixNano()
		}
		return nil
	})
	return state
}

func isWatchedDevFile(path string) bool {
	lower := strings.ToLower(path)
	if strings.HasSuffix(lower, ".swift") ||
		strings.HasSuffix(lower, ".m") ||
		strings.HasSuffix(lower, ".h") ||
		strings.HasSuffix(lower, "info.plist") {
		return true
	}
	return strings.Contains(lower, ".xcassets"+string(filepath.Separator))
}

func diffDevWatchFiles(prev, curr map[string]int64) []string {
	var changed []string
	for p, mtime := range curr {
		if prevMtime, ok := prev[p]; !ok || prevMtime != mtime {
			changed = append(changed, p)
		}
	}
	sort.Strings(changed)
	return changed
}

func resolveMaybeRelative(base, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(base, p)
}

func sanitizeDevName(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "app"
	}
	return out
}

func sortedKeys(m map[string]struct{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func truncateBuildOutput(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 800 {
		return s[len(s)-800:]
	}
	return s
}
