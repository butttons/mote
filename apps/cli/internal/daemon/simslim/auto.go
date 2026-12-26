// Adapted from simslim (https://github.com/interlap/simslim),
// Copyright (c) 2026 Interlap, MIT License.

package simslim

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed autolib
var autoLibFiles embed.FS

var autoLibSource = func() []byte {
	var all []byte
	entries, _ := autoLibFiles.ReadDir("autolib")
	for _, e := range entries {
		b, _ := autoLibFiles.ReadFile("autolib/" + e.Name())
		all = append(append(all, e.Name()+"\n"...), b...)
	}
	return all
}()

// DefaultAutoIdle is how long an on-demand daemon stays up after an app last used it.
const DefaultAutoIdle = 30 * time.Second

const (
	autoJobPrefix = "dev.simslim.auto."
	autoStateFile = "auto.json"
	autoLibFile   = "libauto.dylib"
)

var autoKept = map[string]bool{
	"com.apple.nsurlsessiond": true,
	"com.apple.nanoregistryd": true, "com.apple.nanoregistrylaunchd": true, "com.apple.nanoprefsyncd.2": true,
	"com.apple.nanobackupd": true, "com.apple.sleepd": true, "com.apple.appprotectiond": true,
	"com.apple.ManagedSettingsAgent": true, "com.apple.managedconfiguration.profiled": true,
	"com.apple.mobiletimerd": true, "com.apple.routined": true, "com.apple.biomed": true,
	"com.apple.biomesyncd": true, "com.apple.dmd": true, "com.apple.donotdisturbd": true,
}

var autoOpen = map[string]bool{"com.apple.swcd": true}

var autoProxies = map[string][]string{
	"com.apple.apsd":    {"/SpringBoard.app/SpringBoard"},
	"com.apple.chronod": {"/SpringBoard.app/SpringBoard", "/WidgetRenderer_Default.app/WidgetRenderer_Default"},
}

var autoWidgetProxied = map[string]bool{"com.apple.chronod": true}

var autoLaunchTriggers = []string{
	"LaunchEvents", "RunAtLoad", "KeepAlive", "StartInterval",
	"StartCalendarInterval", "WatchPaths", "QueueDirectories", "Sockets",
}

type autoState struct {
	IdleSeconds int      `json:"idleSeconds"`
	Jobs        []string `json:"jobs"`
	Disabled    []string `json:"disabled"`
}

// AutoPreBootResult summarizes what PreBootAuto installed on a shutdown simulator.
type AutoPreBootResult struct {
	Slimmed  int
	OnDemand int
	LibPath  string
}

func autoDirForData(dataPath string) string     { return filepath.Join(dataPath, "Library", "simslim") }
func autoJobsDirForData(dataPath string) string { return filepath.Join(dataPath, "Library", "LaunchDaemons") }

// AutoLibCacheDirOverride allows tests to redirect libauto compilation cache.
var AutoLibCacheDirOverride string

var (
	autoLibBuildMu   sync.Mutex
	autoLibCached    string
	runtimeJobsMu    sync.Mutex
	runtimeJobsCache = map[string]cachedRuntimeJobs{}
)

type cachedRuntimeJobs struct {
	jobs  map[string]map[string]any
	paths map[string]string
}

// PreBootAuto installs on-demand services (libauto + replacement LaunchDaemon
// plists + disabled.plist) onto a shutdown iOS simulator before `simctl boot`.
// Because runtime job plists and libauto.dylib are cached across clones,
// repeat invocations complete in ~15ms with zero extra boot cycle.
func PreBootAuto(ctx context.Context, udid, runtimeID, dataPath string, profile Profile, idle time.Duration) (AutoPreBootResult, error) {
	udid = strings.TrimSpace(udid)
	if udid == "" {
		return AutoPreBootResult{}, fmt.Errorf("empty simulator UDID")
	}
	d := Device{UDID: udid, RuntimeID: runtimeID, DataPath: dataPath}
	if d.PlatformName() != "" && d.PlatformName() != "iOS" {
		return AutoPreBootResult{}, fmt.Errorf("auto mode supports iOS simulators only (got %s)", d.RuntimeName())
	}
	if !SupportsPersistentOverrides(runtimeID) {
		return AutoPreBootResult{}, fmt.Errorf("auto mode requires iOS 18.5 or newer (got %s)", d.RuntimeName())
	}
	if d.DataPath == "" {
		d.DataPath = DefaultDeviceDataPath(udid)
	}
	if _, err := os.Stat(d.DataPath); err != nil {
		return AutoPreBootResult{}, fmt.Errorf("simulator data directory not found: %w", err)
	}
	if idle <= 0 {
		idle = DefaultAutoIdle
	}
	libPath, err := BuildAutoLib(ctx)
	if err != nil {
		return AutoPreBootResult{}, err
	}
	root, err := runtimeRoot(ctx, runtimeID)
	if err != nil {
		return AutoPreBootResult{}, err
	}
	jobs, _ := readJobsCached(ctx, root)
	if len(jobs) == 0 {
		return AutoPreBootResult{}, fmt.Errorf("no launchd jobs found in runtime %s", runtimeID)
	}

	entries, err := ReadStoreEntries(udid)
	if err != nil {
		return AutoPreBootResult{}, err
	}
	desired := profile.DesiredForDevice(d)
	plan := planAuto(jobs, desired, func(label string) bool { return entries[label] })

	dir := autoDirForData(d.DataPath)
	jobsDir := autoJobsDirForData(d.DataPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return AutoPreBootResult{}, err
	}
	if err := copyFileAtomic(libPath, filepath.Join(dir, autoLibFile)); err != nil {
		return AutoPreBootResult{}, err
	}
	_ = os.RemoveAll(filepath.Join(dir, "started"))
	_ = os.Remove(filepath.Join(dir, "ready"))
	if err := removeAutoJobsAt(jobsDir); err != nil {
		return AutoPreBootResult{}, err
	}
	if err := os.MkdirAll(jobsDir, 0o755); err != nil {
		return AutoPreBootResult{}, err
	}

	env := autoEnv{
		lib:        filepath.Join(dir, autoLibFile),
		dir:        dir,
		idle:       int(idle / time.Second),
		categories: labelCategories(),
	}
	st := autoState{IdleSeconds: env.idle, Disabled: plan.open}
	allJobs := make([]autoJob, 0, len(plan.slimmed)+len(plan.onDemand))
	allJobs = append(allJobs, plan.slimmed...)
	allJobs = append(allJobs, plan.onDemand...)
	for _, j := range allJobs {
		jobLabel := autoJobPrefix + j.label
		st.Jobs = append(st.Jobs, jobLabel)
		plistBytes := encodePlist(env.job(j))
		if err := os.WriteFile(filepath.Join(jobsDir, jobLabel+".plist"), plistBytes, 0o644); err != nil {
			return AutoPreBootResult{}, err
		}
	}
	if err := writeAutoStateAt(dir, st); err != nil {
		return AutoPreBootResult{}, err
	}
	_ = os.MkdirAll(filepath.Join(d.DataPath, "Library", "Shortcuts"), 0o755)

	// Disable both the slimmed profile labels AND the open on-demand originals
	// so launchd_sim starts only our libauto-wrapped replacements.
	toDisableSet := make(map[string]bool, len(desired)+len(plan.open))
	for l := range desired {
		toDisableSet[l] = true
	}
	for _, l := range plan.open {
		toDisableSet[l] = true
	}
	toDisable := sortedKeys(toDisableSet)
	if err := WriteDisabledStore(udid, toDisable, nil); err != nil {
		return AutoPreBootResult{}, err
	}
	return AutoPreBootResult{
		Slimmed:  len(plan.slimmed),
		OnDemand: len(plan.onDemand),
		LibPath:  libPath,
	}, nil
}

// BuildAutoLib compiles libauto.dylib for the host's simulator architecture
// using the iPhoneSimulator SDK, caching it under ~/.cache/mote/native/.
func BuildAutoLib(ctx context.Context) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", fmt.Errorf("libauto is macOS-only")
	}
	autoLibBuildMu.Lock()
	defer autoLibBuildMu.Unlock()
	if autoLibCached != "" {
		if _, err := os.Stat(autoLibCached); err == nil {
			return autoLibCached, nil
		}
		autoLibCached = ""
	}
	arch := "arm64"
	if runtime.GOARCH == "amd64" {
		arch = "x86_64"
	}
	sum := sha256.Sum256(append(append([]byte{}, autoLibSource...), arch...))
	hash := hex.EncodeToString(sum[:16])

	cacheDir := AutoLibCacheDirOverride
	if cacheDir == "" {
		if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
			cacheDir = filepath.Join(home, ".cache", "mote", "native")
		} else {
			cacheDir = os.TempDir()
		}
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", err
	}
	lib := filepath.Join(cacheDir, fmt.Sprintf("libauto-%s-%s.dylib", arch, hash))
	if _, err := os.Stat(lib); err == nil {
		autoLibCached = lib
		return lib, nil
	}
	tmp, err := os.MkdirTemp(cacheDir, "libauto-build-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	srcs, err := writeAutoLibSources(tmp)
	if err != nil {
		return "", err
	}
	out := filepath.Join(tmp, autoLibFile)
	if err := compileAutoLib(ctx, srcs, out, arch); err != nil {
		return "", err
	}
	if err := os.Rename(out, lib); err != nil {
		return "", err
	}
	autoLibCached = lib
	return lib, nil
}

func writeAutoLibSources(dir string) ([]string, error) {
	entries, err := autoLibFiles.ReadDir("autolib")
	if err != nil {
		return nil, err
	}
	var srcs []string
	for _, e := range entries {
		b, err := autoLibFiles.ReadFile("autolib/" + e.Name())
		if err != nil {
			return nil, err
		}
		path := filepath.Join(dir, e.Name())
		if err := os.WriteFile(path, b, 0o644); err != nil {
			return nil, err
		}
		if strings.HasSuffix(path, ".c") {
			srcs = append(srcs, path)
		}
	}
	return srcs, nil
}

var compileAutoLib = func(ctx context.Context, srcs []string, out, arch string) error {
	args := []string{
		"-sdk", "iphonesimulator", "clang", "-arch", arch,
		"-mios-simulator-version-min=18.0", "-O2", "-fblocks",
		"-fvisibility=hidden", "-dynamiclib",
		"-framework", "CoreFoundation", "-lobjc",
	}
	cc := exec.CommandContext(ctx, "xcrun", append(append(args, srcs...), "-o", out)...)
	if b, err := cc.CombinedOutput(); err != nil {
		return fmt.Errorf("compile libauto (needs Xcode iOS simulator SDK): %v: %s", err, strings.TrimSpace(string(b)))
	}
	if b, err := exec.CommandContext(ctx, "codesign", "-s", "-", "-f", out).CombinedOutput(); err != nil {
		return fmt.Errorf("codesign libauto: %v: %s", err, strings.TrimSpace(string(b)))
	}
	return nil
}

func readJobsCached(ctx context.Context, root string) (map[string]map[string]any, map[string]string) {
	runtimeJobsMu.Lock()
	if cached, ok := runtimeJobsCache[root]; ok {
		runtimeJobsMu.Unlock()
		return cached.jobs, cached.paths
	}
	runtimeJobsMu.Unlock()

	jobs, paths := readJobs(ctx, root)
	if len(jobs) > 0 {
		runtimeJobsMu.Lock()
		runtimeJobsCache[root] = cachedRuntimeJobs{jobs: jobs, paths: paths}
		runtimeJobsMu.Unlock()
	}
	return jobs, paths
}

func readJobs(ctx context.Context, root string) (jobs map[string]map[string]any, jobPaths map[string]string) {
	var paths []string
	for _, dir := range launchdJobDirs {
		names, _ := filepath.Glob(filepath.Join(root, dir, "*.plist"))
		paths = append(paths, names...)
	}
	jobs, jobPaths = map[string]map[string]any{}, map[string]string{}
	seen := map[string]int{}
	var mu sync.Mutex
	work := make(chan string)
	workers := runtime.NumCPU()
	if workers < 4 {
		workers = 4
	}
	if workers > 8 {
		workers = 8
	}
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for path := range work {
				job, err := readJob(ctx, path)
				label, _ := job["Label"].(string)
				if err != nil || label == "" {
					continue
				}
				mu.Lock()
				jobs[label], jobPaths[label] = job, path
				seen[label]++
				mu.Unlock()
			}
		}()
	}
	for _, p := range paths {
		work <- p
	}
	close(work)
	wg.Wait()
	for label, n := range seen {
		if n > 1 {
			delete(jobs, label)
		}
	}
	return jobs, jobPaths
}

func readJob(ctx context.Context, path string) (map[string]any, error) {
	out, err := exec.CommandContext(ctx, "plutil", "-convert", "json", "-o", "-", path).Output()
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	var job map[string]any
	return job, dec.Decode(&job)
}

type autoJob struct {
	label string
	job   map[string]any
	open  bool
}

type autoPlan struct {
	slimmed, onDemand []autoJob
	open              []string
}

func planAuto(jobs map[string]map[string]any, desired map[string]bool, stockDisabled func(string) bool) autoPlan {
	var plan autoPlan
	for _, label := range sortedJobLabels(jobs) {
		job := jobs[label]
		services, _ := job["MachServices"].(map[string]any)
		if len(services) == 0 {
			continue
		}
		switch {
		case desired[label]:
			plan.slimmed = append(plan.slimmed, autoJob{label: label, job: job, open: autoOpen[label]})
		case autoKept[label] || stockDisabled(label) || plistDisabled(job) || runsAlways(job) || job["EnablePressuredExit"] != true:
		default:
			plan.onDemand = append(plan.onDemand, autoJob{label: label, job: job, open: true})
			plan.open = append(plan.open, label)
		}
	}
	return plan
}

func plistDisabled(job map[string]any) bool {
	v, ok := job["Disabled"]
	return ok && v != false
}

func runsAlways(job map[string]any) bool {
	if v, ok := job["MultipleInstances"].(bool); ok && v {
		return true
	}
	if v, ok := job["RunAtLoad"].(bool); ok && v {
		return true
	}
	if v, ok := job["KeepAlive"]; ok && v != false {
		return true
	}
	return false
}

type autoEnv struct {
	lib, dir   string
	idle       int
	categories map[string][]string
}

func (e autoEnv) job(j autoJob) map[string]any {
	out := make(map[string]any, len(j.job)+1)
	for k, v := range j.job {
		out[k] = v
	}
	drop := autoLaunchTriggers
	if j.open {
		drop = []string{"RunAtLoad", "KeepAlive"}
	}
	for _, k := range drop {
		delete(out, k)
	}
	env := map[string]any{}
	if old, ok := j.job["EnvironmentVariables"].(map[string]any); ok {
		for k, v := range old {
			env[k] = v
		}
	}
	services, _ := j.job["MachServices"].(map[string]any)
	env["DYLD_INSERT_LIBRARIES"] = e.lib
	env["SIMSLIM_AUTO_DIR"] = e.dir
	env["SIMSLIM_AUTO_LABEL"] = autoJobPrefix + j.label
	env["SIMSLIM_AUTO_SERVICES"] = strings.Join(sortedAnyKeys(services), ",")
	env["SIMSLIM_AUTO_CATS"] = strings.Join(e.categories[j.label], ",")
	env["SIMSLIM_AUTO_IDLE"] = fmt.Sprint(e.idle)
	if j.open {
		env["SIMSLIM_AUTO_OPEN"] = "1"
	} else if p := autoProxies[j.label]; len(p) > 0 {
		env["SIMSLIM_AUTO_PROXIES"] = strings.Join(p, ",")
		if autoWidgetProxied[j.label] {
			env["SIMSLIM_AUTO_PROXY_WIDGETS"] = "1"
		}
	}
	out["EnvironmentVariables"] = env
	out["Label"] = autoJobPrefix + j.label
	kind, _ := out["ProcessType"].(string)
	if kind == "" {
		kind, _ = out["POSIXSpawnType"].(string)
	}
	if kind == "" || kind == "Adaptive" {
		delete(out, "ProcessType")
		out["POSIXSpawnType"] = "Interactive"
	}
	return out
}

func labelCategories() map[string][]string {
	cats := map[string][]string{}
	for _, c := range Categories {
		for _, l := range c.Labels {
			cats[l] = append(cats[l], c.ID)
		}
	}
	return cats
}

func encodePlist(v any) []byte {
	var b bytes.Buffer
	b.WriteString(xml.Header)
	b.WriteString("<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n<plist version=\"1.0\">\n")
	encodePlistValue(&b, v)
	b.WriteString("</plist>\n")
	return b.Bytes()
}

func encodePlistValue(b *bytes.Buffer, v any) {
	text := func(tag, s string) {
		b.WriteString("<" + tag + ">")
		xml.EscapeText(b, []byte(s))
		b.WriteString("</" + tag + ">\n")
	}
	switch v := v.(type) {
	case map[string]any:
		b.WriteString("<dict>\n")
		for _, k := range sortedAnyKeys(v) {
			text("key", k)
			encodePlistValue(b, v[k])
		}
		b.WriteString("</dict>\n")
	case []any:
		b.WriteString("<array>\n")
		for _, x := range v {
			encodePlistValue(b, x)
		}
		b.WriteString("</array>\n")
	case string:
		text("string", v)
	case bool:
		if v {
			b.WriteString("<true/>\n")
		} else {
			b.WriteString("<false/>\n")
		}
	case json.Number:
		if strings.ContainsAny(string(v), ".eE") {
			text("real", string(v))
		} else {
			text("integer", string(v))
		}
	}
}

func removeAutoJobsAt(jobsDir string) error {
	names, err := filepath.Glob(filepath.Join(jobsDir, autoJobPrefix+"*.plist"))
	if err != nil {
		return err
	}
	for _, n := range names {
		if err := os.Remove(n); err != nil {
			return err
		}
	}
	return nil
}

func writeAutoStateAt(dir string, st autoState) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, autoStateFile)
	if err := os.WriteFile(path+".tmp", b, 0o644); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func copyFileAtomic(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dst+".tmp", b, 0o755); err != nil {
		return err
	}
	return os.Rename(dst+".tmp", dst)
}

func sortedAnyKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedJobLabels(jobs map[string]map[string]any) []string {
	labels := make([]string, 0, len(jobs))
	for l := range jobs {
		labels = append(labels, l)
	}
	sort.Strings(labels)
	return labels
}
