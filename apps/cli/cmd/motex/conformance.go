package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"math"
	"math/rand"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/butttons/mote/apps/cli/internal/client"
)

var confPNGMagic = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// confExemptCommands documents host-setup and interactive-only commands that are
// intentionally outside the real-device conformance matrix.
var confExemptCommands = map[string]string{
	"host init":    "Writes local config/auth-token and optionally installs launchd; host setup, not a leased device capability.",
	"host start":   "Starts the daemon/tunnel process; conformance targets an already-running --mote-url host.",
	"host pair":    "Prints pairing URLs/tokens; interactive/secret-bearing host setup, intentionally excluded.",
	"host add":     "Mutates ~/.config/mote/hosts.json (secret token storage); host configuration, not device behavior.",
	"host list":    "Reads local host configuration; host setup, not a leased device capability.",
	"host":         "Host setup/lifecycle umbrella command (init/start/pair/add/list/recover/restart); individual subcommands are exempt above.",
	"host recover": "Host recovery/maintenance operation that may reap clones; not a leased device capability.",
	"host restart": "Requests a daemon restart; host lifecycle, not a leased device capability.",
	"press":        "Alias for tap; tap is covered by conformance cases.",
	"template":     "Manages host golden templates (promote/reset/list); destructive host admin operation outside normal leased-device conformance.",
	"pool":         "Drains and recycles the host warm simulator pool; host admin operation outside normal leased-device conformance.",
	"mcp":          "Embedded stdio MCP server runs an interactive JSON-RPC loop; not a one-shot daemon capability.",
	"daemon":       "Runs the embedded HTTP/WS server in the foreground; conformance talks to a running daemon instead.",
	"up":           "Alias for daemon (foreground server); excluded for the same reason as daemon.",
	"doctor":       "Host environment/toolchain/permission diagnostic; does not exercise a leased device.",
	"attach":       "Attaches to an already-booted simulator/emulator outside the lease lifecycle.",
	"detach":       "Alias for stop; stop is covered by lifecycle cases.",
	"skill":        "Prints static agent documentation; no daemon/device interaction.",
	"telemetry":    "Local telemetry preference only; no device state.",
	"update":       "Self-updates the local binary from GitHub Releases; intentionally excluded from device conformance.",
	"upgrade":      "Alias for update; intentionally excluded from device conformance.",
	"self-update":  "Alias for update; intentionally excluded from device conformance.",
	"dev":          "Interactive local Xcode build/watch loop with single-file Swift hot patching; unit-tested in commands_dev_test.go.",
	"install":      "Uploads a caller-local .app/.tar.gz/.zip/.apk build artifact; unit-tested with mock HTTP server in commands_install_test.go.",
	"inspect":      "Post-hoc recording timeline/log summary (local or remote recording metadata); not a live leased-device action.",
}

var confStockApps = map[string]map[string][]string{
	"ios": {
		"settings": {"com.apple.Preferences"},
		"contacts": {"com.apple.MobileAddressBook"},
		"maps":     {"com.apple.Maps"},
		"browser":  {"com.apple.mobilesafari"},
	},
	"android": {
		"settings": {"com.android.settings"},
		"contacts": {"com.android.contacts", "com.google.android.contacts"},
		"maps":     {"com.google.android.apps.maps"},
		"browser":  {"com.android.chrome", "com.android.browser"},
	},
}

type confSkipError struct {
	reason string
}

func (e confSkipError) Error() string { return e.reason }

type confToolTimeoutError struct {
	msg string
}

func (e confToolTimeoutError) Error() string { return e.msg }

type confAssertionError struct {
	msg string
}

func (e confAssertionError) Error() string { return e.msg }

func confSkip(reason string) error {
	return confSkipError{reason: reason}
}

func confAssertFail(format string, args ...any) error {
	return confAssertionError{msg: fmt.Sprintf(format, args...)}
}

type confParityEntry struct {
	Name string
	HTTP string
	CLI  string
	MCP  string
	Gap  string
}

// parseParityRegistry parses `var parityRegistry = []parityEntry{...}` from
// apps/cli/internal/cli/parity.go using Go's stdlib AST parser.
func parseParityRegistry(path string) ([]confParityEntry, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}

	var entries []confParityEntry
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, ident := range vs.Names {
				if ident.Name != "parityRegistry" || i >= len(vs.Values) {
					continue
				}
				cl, ok := vs.Values[i].(*ast.CompositeLit)
				if !ok {
					continue
				}
				for _, elt := range cl.Elts {
					row, ok := elt.(*ast.CompositeLit)
					if !ok {
						continue
					}
					var entry confParityEntry
					for _, field := range row.Elts {
						kv, ok := field.(*ast.KeyValueExpr)
						if !ok {
							continue
						}
						key, ok := kv.Key.(*ast.Ident)
						if !ok {
							continue
						}
						lit, ok := kv.Value.(*ast.BasicLit)
						if !ok || lit.Kind != token.STRING {
							continue
						}
						val, err := strconv.Unquote(lit.Value)
						if err != nil {
							return nil, fmt.Errorf("unquote %s field %s: %w", path, key.Name, err)
						}
						switch key.Name {
						case "Name":
							entry.Name = val
						case "HTTP":
							entry.HTTP = val
						case "CLI":
							entry.CLI = val
						case "MCP":
							entry.MCP = val
						case "Gap":
							entry.Gap = val
						}
					}
					if entry.Name != "" && entry.HTTP != "" {
						entries = append(entries, entry)
					}
				}
			}
		}
	}

	if len(entries) == 0 {
		return nil, fmt.Errorf("parsed zero parityRegistry entries from %s", path)
	}
	return entries, nil
}

type confCaseSpec struct {
	id          string
	suite       string
	command     string
	covers      []string
	platforms   []string
	budgetMs    int
	description string
	run         func(ctx *confCtx) error
}

func (c confCaseSpec) supportsPlatform(platform string) bool {
	for _, p := range c.platforms {
		if p == platform {
			return true
		}
	}
	return false
}

func (c confCaseSpec) coversList() []string {
	if c.covers != nil {
		return c.covers
	}
	return []string{c.command}
}

var conformanceCases = []confCaseSpec{
	// INPUT SUITE
	{id: "input.open", suite: "input", command: "open", platforms: []string{"ios", "android"}, budgetMs: 8000, description: "open stock app bundle ID and deep link", run: confCaseInputOpen},
	{id: "input.tap", suite: "input", command: "tap", platforms: []string{"ios", "android"}, budgetMs: 2500, description: "tap by @ref, selector, coordinates with --settle", run: confCaseInputTap},
	{id: "input.fill_ascii_unicode", suite: "input", command: "fill", platforms: []string{"ios", "android"}, budgetMs: 4000, description: "fill ASCII, Unicode punctuation, clear+refill with exact readback", run: confCaseInputFill},
	{id: "input.type", suite: "input", command: "type", platforms: []string{"ios", "android"}, budgetMs: 2500, description: "type text into focused stock field and verify exact readback", run: confCaseInputType},
	{id: "input.scroll", suite: "input", command: "scroll", platforms: []string{"ios", "android"}, budgetMs: 800, description: "scroll down/up/top/bottom/refresh with state change", run: confCaseInputScroll},
	{id: "input.swipe", suite: "input", command: "swipe", platforms: []string{"ios", "android"}, budgetMs: 1500, description: "normalized coordinate swipe", run: confCaseInputSwipe},
	{id: "input.longpress", suite: "input", command: "longpress", platforms: []string{"ios", "android"}, budgetMs: 2500, description: "long press an element ref", run: confCaseInputLongpress},
	{id: "input.pinch", suite: "input", command: "pinch", platforms: []string{"ios"}, budgetMs: 2000, description: "two-finger pinch zoom", run: confCaseInputPinch},
	{id: "input.edge_swipe", suite: "input", command: "edge-swipe", platforms: []string{"ios"}, budgetMs: 2000, description: "edge swipe from left/right/top/bottom", run: confCaseInputEdgeSwipe},
	{id: "input.back", suite: "input", command: "back", covers: []string{"button"}, platforms: []string{"ios", "android"}, budgetMs: 1200, description: "hardware/software back button", run: confCaseInputBack},
	{id: "input.home", suite: "input", command: "home", covers: []string{"button"}, platforms: []string{"ios", "android"}, budgetMs: 400, description: "home button leaves foreground app", run: confCaseInputHome},
	{id: "input.button_app_switcher", suite: "input", command: "button", platforms: []string{"ios", "android"}, budgetMs: 1500, description: "button app_switcher", run: confCaseInputButtonAppSwitcher},
	{id: "input.lock_unlock", suite: "input", command: "lock", covers: []string{"button"}, platforms: []string{"ios", "android"}, budgetMs: 2500, description: "lock and unlock device buttons", run: confCaseInputLockUnlock},
	{id: "input.batch", suite: "input", command: "batch", platforms: []string{"ios", "android"}, budgetMs: 5000, description: "multi-step batch in one round trip", run: confCaseInputBatch},

	// INSPECT SUITE
	{id: "inspect.snapshot", suite: "inspect", command: "snapshot", platforms: []string{"ios", "android"}, budgetMs: 500, description: "full snapshot plus role/text/id/max-nodes/in-viewport filters", run: confCaseInspectSnapshot},
	{id: "inspect.find", suite: "inspect", command: "find", platforms: []string{"ios", "android"}, budgetMs: 1500, description: "find exists true/false and selector query", run: confCaseInspectFind},
	{id: "inspect.wait", suite: "inspect", command: "wait", platforms: []string{"ios", "android"}, budgetMs: 4000, description: "wait text, absent, selector, idle", run: confCaseInspectWait},
	{id: "inspect.diff", suite: "inspect", command: "diff", platforms: []string{"ios", "android"}, budgetMs: 2000, description: "AX diff and --visual pixel diff", run: confCaseInspectDiff},
	{id: "inspect.screenshot", suite: "inspect", command: "screenshot", platforms: []string{"ios", "android"}, budgetMs: 2000, description: "screenshot writes a valid non-empty PNG", run: confCaseInspectScreenshot},
	{id: "inspect.video_interaction_events", suite: "inspect", command: "snapshot", covers: []string{"snapshot", "screenshot"}, platforms: []string{"ios", "android"}, budgetMs: 8000, description: "video WS broadcasts snapshot and screenshot interaction events without geometry", run: confCaseInspectVideoInteractionEvents},
	{id: "inspect.activity", suite: "inspect", command: "activity", platforms: []string{"ios", "android"}, budgetMs: 1200, description: "activity lists actor-tagged entries", run: confCaseInspectActivity},
	{id: "inspect.logs", suite: "inspect", command: "logs", platforms: []string{"ios", "android"}, budgetMs: 5000, description: "logs returns structured lines and supports filters", run: confCaseInspectLogs},
	{id: "inspect.vitals", suite: "inspect", command: "vitals", platforms: []string{"ios", "android"}, budgetMs: 2000, description: "vitals reports platform scope and samples", run: confCaseInspectVitals},
	{id: "inspect.mark", suite: "inspect", command: "mark", platforms: []string{"ios", "android"}, budgetMs: 1200, description: "mark adds a labeled timeline marker", run: confCaseInspectMark},
	{id: "inspect.apps", suite: "inspect", command: "apps", platforms: []string{"ios", "android"}, budgetMs: 2500, description: "apps lists installed user apps", run: confCaseInspectApps},

	// DEVICE SUITE
	{id: "device.appearance", suite: "device", command: "device", platforms: []string{"ios", "android"}, budgetMs: 2500, description: "device appearance dark and light round-trip", run: confCaseDeviceAppearance},
	{id: "device.text_size", suite: "device", command: "device", platforms: []string{"ios", "android"}, budgetMs: 2500, description: "device text size override round-trip", run: confCaseDeviceTextSize},
	{id: "device.location", suite: "device", command: "device", platforms: []string{"ios", "android"}, budgetMs: 2500, description: "device simulated location set and clear", run: confCaseDeviceLocation},
	{id: "device.rotate", suite: "device", command: "device", platforms: []string{"ios", "android"}, budgetMs: 3000, description: "rotate landscape then portrait", run: confCaseDeviceRotate},
	{id: "device.shake", suite: "device", command: "device", platforms: []string{"ios"}, budgetMs: 2000, description: "shake simulation", run: confCaseDeviceShake},
	{id: "device.status_bar", suite: "device", command: "device", platforms: []string{"ios"}, budgetMs: 2500, description: "iOS status bar override/list/clear", run: confCaseDeviceStatusBar},
	{id: "device.clipboard", suite: "device", command: "clipboard", platforms: []string{"ios", "android"}, budgetMs: 2000, description: "clipboard set/get exact round-trip", run: confCaseDeviceClipboard},
	{id: "device.biometric", suite: "device", command: "biometric", platforms: []string{"ios", "android"}, budgetMs: 2000, description: "biometric match and fail", run: confCaseDeviceBiometric},
	{id: "device.push", suite: "device", command: "push", platforms: []string{"ios"}, budgetMs: 4000, description: "simulated push to a stock app", run: confCaseDevicePush},
	{id: "device.dismiss_alert", suite: "device", command: "dismiss-alert", platforms: []string{"ios", "android"}, budgetMs: 5000, description: "dismiss-alert on Maps permission prompt", run: confCaseDeviceDismissAlert},
	{id: "device.clear_data", suite: "device", command: "clear-data", platforms: []string{"ios", "android"}, budgetMs: 8000, description: "clear stock app data then reopen it", run: confCaseDeviceClearData},
	{id: "device.web", suite: "device", command: "web", platforms: []string{"ios", "android"}, budgetMs: 12000, description: "Safari/Chrome web eval, console, network", run: confCaseDeviceWeb},

	// LIFECYCLE SUITE
	{id: "lifecycle.status", suite: "lifecycle", command: "status", platforms: []string{"ios", "android"}, budgetMs: 5000, description: "status health, capabilities and sessions", run: confCaseLifecycleStatus},
	{id: "lifecycle.lease_persist", suite: "lifecycle", command: "lease", covers: []string{"lease", "stop"}, platforms: []string{"ios", "android"}, budgetMs: 120000, description: "lease --persist stop/resume resumed=true and --forget", run: confCaseLifecycleLeasePersist},
	{id: "lifecycle.state", suite: "lifecycle", command: "state", platforms: []string{"ios", "android"}, budgetMs: 120000, description: "state save, list, restore and delete", run: confCaseLifecycleState},
	{id: "lifecycle.ensure", suite: "lifecycle", command: "ensure", platforms: []string{"ios", "android"}, budgetMs: 3000, description: "ensure deterministic preflight on empty repo (stock apps have no build artifact)", run: confCaseLifecycleEnsure},
	{id: "lifecycle.file", suite: "lifecycle", command: "file", platforms: []string{"ios", "android"}, budgetMs: 5000, description: "file push temp payload into device Files/Downloads", run: confCaseLifecycleFile},
	{id: "lifecycle.forward", suite: "lifecycle", command: "forward", platforms: []string{"ios", "android"}, budgetMs: 20000, description: "forward websocket tunnel smoke with ephemeral remote port", run: confCaseLifecycleForward},
	{id: "lifecycle.recordings_share", suite: "lifecycle", command: "recordings", covers: []string{"recordings", "share", "stop"}, platforms: []string{"ios", "android"}, budgetMs: 180000, description: "short recording list + share --from/--to + cleanup", run: confCaseLifecycleRecordingsShare},
	{id: "lifecycle.prune", suite: "lifecycle", command: "prune", platforms: []string{"ios", "android"}, budgetMs: 30000, description: "prune --dry-run reports reclaimable categories without deleting", run: confCaseLifecyclePrune},

	// FUZZ SUITE
	{id: "fuzz.random", suite: "fuzz", command: "fuzz", covers: []string{}, platforms: []string{"ios", "android"}, budgetMs: 15000, description: "seeded random valid action fuzz with invariants", run: confCaseFuzzRandom},
}

type confOptions struct {
	platform      string
	suite         string
	moteURL       string
	moteBin       string
	fuzz          int
	seed          int64
	checkParity   bool
	strictLatency bool
	parallel      bool
	asJSON        bool
	outPath       string
}

func newConfFlagSet(opts *confOptions, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("conformance", flag.ContinueOnError)
	fs.SetOutput(stderr)

	fs.StringVar(&opts.platform, "platform", "all", "Platform(s) to test: ios, android, or all")
	fs.StringVar(&opts.suite, "suite", "all", "Suite to run: all, input, inspect, device, lifecycle, or fuzz")
	fs.StringVar(&opts.moteURL, "mote-url", "http://127.0.0.1:6080", "Daemon URL (MOTE_URL)")
	fs.StringVar(&opts.moteBin, "mote-bin", "", "mote CLI binary (default: apps/cli/bin/mote if executable, else mote on PATH)")
	fs.IntVar(&opts.fuzz, "fuzz", 0, "Number of seeded fuzz iterations (0; --suite fuzz without --fuzz uses 25)")
	fs.Int64Var(&opts.seed, "seed", 1337, "Deterministic fuzz RNG seed")
	fs.BoolVar(&opts.checkParity, "check-parity", false, "Verify every parityRegistry CLI command is covered (or exempted), then exit")
	fs.BoolVar(&opts.strictLatency, "strict-latency", false, "Turn latency-budget warnings into failures")
	fs.BoolVar(&opts.parallel, "parallel", true, "Run platforms and isolated lifecycle cases concurrently (--parallel=false for deterministic single-lane debugging)")
	fs.BoolVar(&opts.asJSON, "json", false, "Emit the full JSON report to stdout")
	fs.StringVar(&opts.outPath, "out", "", "Write the full JSON report to PATH")

	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: motex conformance [flags]")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Pure-Go real-device conformance & seeded fuzz suite for mote.")
		fmt.Fprintln(stderr, "Latency budgets are warnings by default and become failures with --strict-latency.")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Flags:")
		fs.PrintDefaults()
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Examples:")
		fmt.Fprintln(stderr, "  motex conformance --check-parity")
		fmt.Fprintln(stderr, "  motex conformance --platform ios --suite input --mote-url http://127.0.0.1:6080")
		fmt.Fprintln(stderr, "  motex conformance --platform all --suite all --strict-latency --json --out /tmp/report.json")
		fmt.Fprintln(stderr, "  motex conformance --platform all --parallel=false --suite all")
		fmt.Fprintln(stderr, "  motex conformance --platform ios --suite fuzz --fuzz 25 --seed 1337")
	}

	return fs
}

func runConformanceCmd(args []string, stdout, stderr io.Writer) int {
	var opts confOptions
	fs := newConfFlagSet(&opts, stderr)

	if hasHelpArg(args) {
		fs.Usage()
		return exitOK
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "motex conformance: unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		fs.Usage()
		return exitUsage
	}

	switch opts.platform {
	case "ios", "android", "all":
	default:
		fmt.Fprintf(stderr, "motex conformance: invalid --platform %q (want ios, android, or all)\n", opts.platform)
		return exitUsage
	}
	switch opts.suite {
	case "all", "input", "inspect", "device", "lifecycle", "fuzz":
	default:
		fmt.Fprintf(stderr, "motex conformance: invalid --suite %q (want all, input, inspect, device, lifecycle, or fuzz)\n", opts.suite)
		return exitUsage
	}
	if opts.fuzz < 0 {
		fmt.Fprintln(stderr, "motex conformance: --fuzz must be >= 0")
		return exitUsage
	}

	root, err := findRepoRoot("")
	if err != nil {
		fmt.Fprintln(stderr, formatCmdError("conformance", err))
		return exitFail
	}

	if opts.checkParity {
		parityPath := filepath.Join(root, "apps", "cli", "internal", "cli", "parity.go")
		return runCheckParity(parityPath, opts.asJSON, stdout, stderr)
	}

	return runConformanceSuite(root, opts, stdout, stderr)
}

type confParitySummary struct {
	OK                    bool                  `json:"ok"`
	ParityGo              string                `json:"parityGo"`
	RegistryEntries       int                   `json:"registryEntries"`
	RegistryCliCommands   int                   `json:"registryCliCommands"`
	CoveredCliCommands    int                   `json:"coveredCliCommands"`
	Covered               []string              `json:"covered"`
	Missing               []string              `json:"missing"`
	NoCliEntries          []string              `json:"noCliEntries"`
	ExemptCommands        map[string]string     `json:"exemptCommands"`
	ExemptUsedByRegistry  []confExemptUsedEntry `json:"exemptUsedByRegistry"`
	ExtraCoveredCommands  []string              `json:"extraCoveredCommands"`
	TotalConformanceCases int                   `json:"totalConformanceCases"`
}

type confExemptUsedEntry struct {
	Command string `json:"command"`
	Reason  string `json:"reason"`
}

func runCheckParity(parityPath string, asJSON bool, stdout, stderr io.Writer) int {
	entries, err := parseParityRegistry(parityPath)
	if err != nil {
		fmt.Fprintln(stderr, formatCmdError("conformance", err))
		return exitFail
	}

	var cliCommands []string
	cliSeen := make(map[string]bool)
	var noCliEntries []string
	for _, entry := range entries {
		cli := strings.TrimSpace(entry.CLI)
		if cli == "" {
			name := entry.Name
			if name == "" {
				name = "?"
			}
			noCliEntries = append(noCliEntries, name)
			continue
		}
		if !cliSeen[cli] {
			cliSeen[cli] = true
			cliCommands = append(cliCommands, cli)
		}
	}

	covered := make(map[string][]string)
	for _, spec := range conformanceCases {
		for _, cmd := range spec.coversList() {
			covered[cmd] = append(covered[cmd], spec.id)
		}
	}

	var missing []string
	var exemptUsed []confExemptUsedEntry
	var coveredRegistry []string
	for _, cmd := range cliCommands {
		if reason, isExempt := confExemptCommands[cmd]; isExempt {
			exemptUsed = append(exemptUsed, confExemptUsedEntry{Command: cmd, Reason: reason})
			continue
		}
		if _, ok := covered[cmd]; ok {
			coveredRegistry = append(coveredRegistry, cmd)
		} else {
			missing = append(missing, cmd)
		}
	}

	var extraCovered []string
	for cmd := range covered {
		if !cliSeen[cmd] {
			if _, isExempt := confExemptCommands[cmd]; !isExempt {
				extraCovered = append(extraCovered, cmd)
			}
		}
	}
	sort.Strings(extraCovered)

	ok := len(missing) == 0
	summary := confParitySummary{
		OK:                    ok,
		ParityGo:              parityPath,
		RegistryEntries:       len(entries),
		RegistryCliCommands:   len(cliCommands),
		CoveredCliCommands:    len(coveredRegistry),
		Covered:               coveredRegistry,
		Missing:               missing,
		NoCliEntries:          noCliEntries,
		ExemptCommands:        confExemptCommands,
		ExemptUsedByRegistry:  exemptUsed,
		ExtraCoveredCommands:  extraCovered,
		TotalConformanceCases: len(conformanceCases),
	}

	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		if err := enc.Encode(summary); err != nil {
			fmt.Fprintln(stderr, formatCmdError("conformance", err))
			return exitFail
		}
		if ok {
			return exitOK
		}
		return exitFail
	}

	totalRequired := len(cliCommands) - len(exemptUsed)
	pct := 100
	if totalRequired > 0 {
		pct = int(math.Round(float64(len(coveredRegistry)) * 100.0 / float64(totalRequired)))
	}
	fmt.Fprintf(stdout, "Parity check against %s\n", parityPath)
	fmt.Fprintf(stdout, "  Registry entries:        %d\n", len(entries))
	fmt.Fprintf(stdout, "  Registry CLI commands:   %d\n", len(cliCommands))
	fmt.Fprintf(stdout, "  Covered CLI commands:    %d/%d (%d%%)\n", len(coveredRegistry), totalRequired, pct)
	fmt.Fprintf(stdout, "  No-CLI entries (Gap):    %d (%s)\n", len(noCliEntries), strings.Join(noCliEntries, ", "))
	fmt.Fprintf(stdout, "  Conformance cases:       %d\n", len(conformanceCases))
	fmt.Fprintf(stdout, "  Documented exemptions:   %d\n", len(confExemptCommands))

	exemptKeys := make([]string, 0, len(confExemptCommands))
	for k := range confExemptCommands {
		exemptKeys = append(exemptKeys, k)
	}
	sort.Strings(exemptKeys)
	for _, k := range exemptKeys {
		fmt.Fprintf(stdout, "    - %s: %s\n", k, confExemptCommands[k])
	}
	if len(extraCovered) > 0 {
		fmt.Fprintf(stdout, "  Extra non-registry coverage (meta/aliases): %s\n", strings.Join(extraCovered, ", "))
	}
	if len(missing) > 0 {
		fmt.Fprintln(stdout, "  MISSING conformance coverage:")
		for _, cmd := range missing {
			var cands []string
			for _, spec := range conformanceCases {
				if spec.command == cmd {
					cands = append(cands, spec.id)
				}
			}
			fmt.Fprintf(stdout, "    - %s (cases named after command: %v)\n", cmd, cands)
		}
		fmt.Fprintln(stdout, "FAIL")
		return exitFail
	}
	fmt.Fprintln(stdout, "PASS: 100% of parityRegistry CLI commands are covered by conformance cases.")
	return exitOK
}

// ---------------------------------------------------------------------------
// Live runner
// ---------------------------------------------------------------------------

type confExecResult struct {
	args      []string
	rc        int
	stdout    string
	stderr    string
	elapsedMs float64
	data      any
	jsonOK    bool
	timedOut  bool
}

type confRunner struct {
	root           string
	moteURL        string
	moteBin        string
	strictLatency  bool
	platformFlag   string
	suite          string
	fuzzIterations int
	seed           int64
	env            []string
	workdir        string
	stderr         io.Writer
}

func newConfRunner(root string, opts confOptions, stderr io.Writer) (*confRunner, error) {
	workdir, err := os.MkdirTemp("", "mote-conformance-*")
	if err != nil {
		return nil, err
	}
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "MOTE_URL=") || strings.HasPrefix(kv, "MOTE_HOSTS=") || strings.HasPrefix(kv, "MOTE_SESSION=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "MOTE_URL="+strings.TrimRight(opts.moteURL, "/"))

	fuzzIters := 0
	if opts.suite == "fuzz" && opts.fuzz <= 0 {
		fuzzIters = 25
	} else if opts.fuzz > 0 {
		fuzzIters = opts.fuzz
	}

	return &confRunner{
		root:           root,
		moteURL:        strings.TrimRight(opts.moteURL, "/"),
		moteBin:        resolveConfMoteBin(root, opts.moteBin),
		strictLatency:  opts.strictLatency,
		platformFlag:   opts.platform,
		suite:          opts.suite,
		fuzzIterations: fuzzIters,
		seed:           opts.seed,
		env:            env,
		workdir:        workdir,
		stderr:         stderr,
	}, nil
}

func resolveConfMoteBin(root, raw string) string {
	if raw != "" {
		if !filepath.IsAbs(raw) {
			if _, err := os.Stat(raw); err != nil && root != "" {
				candidate := filepath.Join(root, raw)
				if _, err := os.Stat(candidate); err == nil {
					return candidate
				}
			}
		}
		return raw
	}
	defaultBin := filepath.Join(root, "apps", "cli", "bin", "mote")
	if info, err := os.Stat(defaultBin); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
		return defaultBin
	}
	if found, err := exec.LookPath("mote"); err == nil {
		return found
	}
	return defaultBin
}

func (r *confRunner) cleanup() {
	_ = os.RemoveAll(r.workdir)
}

func (r *confRunner) call(parent context.Context, cliArgs []string, timeout time.Duration) confExecResult {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, r.moteBin, cliArgs...)
	cmd.Env = r.env
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf

	start := time.Now()
	err := cmd.Run()
	elapsedMs := float64(time.Since(start).Microseconds()) / 1000.0

	res := confExecResult{
		args:      cliArgs,
		stdout:    outBuf.String(),
		stderr:    errBuf.String(),
		elapsedMs: elapsedMs,
	}

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		res.rc = -1
		res.timedOut = true
		return res
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.rc = exitErr.ExitCode()
		} else {
			res.rc = -1
			if res.stderr == "" {
				res.stderr = err.Error()
			}
		}
	}

	trimmed := strings.TrimSpace(res.stdout)
	if trimmed != "" {
		var parsed any
		if json.Unmarshal([]byte(trimmed), &parsed) == nil {
			res.data = parsed
			res.jsonOK = true
		} else {
			lines := strings.Split(trimmed, "\n")
			for i := len(lines) - 1; i >= 0; i-- {
				line := strings.TrimSpace(lines[i])
				if line == "" {
					continue
				}
				if json.Unmarshal([]byte(line), &parsed) == nil {
					res.data = parsed
					res.jsonOK = true
					break
				}
			}
		}
	}
	return res
}

type confTrackedSession struct {
	forget  bool
	name    string
	persist bool
}

type confPool struct {
	mu         sync.Mutex
	runner     *confRunner
	platform   string
	tracked    map[string]confTrackedSession
	sharedID   string
	sharedName string
	closed     bool
}

func newConfPool(r *confRunner, platform string) *confPool {
	return &confPool{
		runner:   r,
		platform: platform,
		tracked:  make(map[string]confTrackedSession),
	}
}

func confUniqueSuffix() string {
	return fmt.Sprintf("%d_%d_%d", os.Getpid(), time.Now().UnixMilli()%1000000, rand.Intn(9000)+1000)
}

func (p *confPool) lease(ctx context.Context, name string, record *bool, persist bool, idle string, timeout time.Duration) (string, map[string]any, error) {
	sessName := name
	if sessName == "" {
		sessName = fmt.Sprintf("conf_%s_%s", p.platform, confUniqueSuffix())
	}
	if idle == "" {
		idle = "15m"
	}
	if timeout <= 0 {
		timeout = 180 * time.Second
	}
	args := []string{
		"lease",
		"--platform", p.platform,
		"--name", sessName,
		"--idle", idle,
		"--json",
		"--auto-dismiss-alerts",
	}
	if record != nil {
		if *record {
			args = append(args, "--record")
		} else {
			args = append(args, "--no-record")
		}
	}
	if persist {
		args = append(args, "--persist")
	}

	res := p.runner.call(ctx, args, timeout)
	if res.timedOut {
		return "", nil, confToolTimeoutError{msg: fmt.Sprintf("lease timed out after %v for %s", timeout, p.platform)}
	}
	m, ok := res.data.(map[string]any)
	if res.rc != 0 || !res.jsonOK || !ok {
		return "", nil, confAssertFail("lease failed rc=%d stderr=%s stdout=%s", res.rc, confTrim(res.stderr, 500), confTrim(res.stdout, 500))
	}
	sid := confString(m["sessionId"])
	if sid == "" {
		if sess, ok := m["session"].(map[string]any); ok {
			sid = confString(sess["id"])
		}
	}
	if sid == "" {
		return "", nil, confAssertFail("lease response missing sessionId: %v", m)
	}
	p.mu.Lock()
	p.tracked[sid] = confTrackedSession{
		forget:  persist,
		name:    sessName,
		persist: persist,
	}
	p.mu.Unlock()
	return sid, m, nil
}

func (p *confPool) shared(ctx context.Context) (string, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return "", confAssertFail("session pool already cleaned up")
	}
	if p.sharedID != "" {
		sid := p.sharedID
		p.mu.Unlock()
		return sid, nil
	}
	name := fmt.Sprintf("conf_%s_%s_shared", p.platform, confUniqueSuffix())
	p.mu.Unlock()

	f := false
	sid, _, err := p.lease(ctx, name, &f, false, "15m", 180*time.Second)
	if err != nil {
		return "", err
	}

	p.mu.Lock()
	if p.sharedID == "" {
		p.sharedName = name
		p.sharedID = sid
	} else {
		sid = p.sharedID
	}
	p.mu.Unlock()
	return sid, nil
}

func (p *confPool) stop(ctx context.Context, sid string, forget bool, timeout time.Duration) confExecResult {
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	args := []string{"stop", sid, "--json"}
	if forget {
		args = []string{"stop", sid, "--forget", "--json"}
	}
	res := p.runner.call(ctx, args, timeout)
	p.mu.Lock()
	delete(p.tracked, sid)
	if p.sharedID == sid {
		p.sharedID = ""
	}
	p.mu.Unlock()
	return res
}

func (p *confPool) untrack(sid string) {
	p.mu.Lock()
	delete(p.tracked, sid)
	if p.sharedID == sid {
		p.sharedID = ""
	}
	p.mu.Unlock()
}

func (p *confPool) cleanup() []string {
	p.mu.Lock()
	p.closed = true
	sharedID := p.sharedID
	ids := make([]string, 0, len(p.tracked))
	metas := make(map[string]confTrackedSession, len(p.tracked))
	for sid, meta := range p.tracked {
		metas[sid] = meta
		if sid == sharedID {
			continue
		}
		ids = append(ids, sid)
	}
	if sharedID != "" {
		if _, ok := p.tracked[sharedID]; ok {
			ids = append(ids, sharedID)
		}
	}
	p.mu.Unlock()

	var errs []string
	cleanCtx := context.Background()
	for _, sid := range ids {
		meta := metas[sid]
		args := []string{"stop", sid, "--json"}
		if meta.forget {
			args = []string{"stop", sid, "--forget", "--json"}
		}
		res := p.runner.call(cleanCtx, args, 60*time.Second)
		if res.timedOut {
			errs = append(errs, fmt.Sprintf("cleanup stop %s: timeout", sid))
		}
		p.mu.Lock()
		delete(p.tracked, sid)
		p.mu.Unlock()
	}
	p.mu.Lock()
	p.sharedID = ""
	p.mu.Unlock()
	return errs
}

type confCallRecord struct {
	cmd       string
	args      []string
	elapsedMs float64
	rc        int
	timedOut  bool
}

type confCtx struct {
	bg         context.Context
	runner     *confRunner
	pool       *confPool
	platform   string
	assertions []string
	details    map[string]any
	calls      []confCallRecord
}

func newConfCtx(bg context.Context, r *confRunner, p *confPool, platform string) *confCtx {
	return &confCtx{
		bg:       bg,
		runner:   r,
		pool:     p,
		platform: platform,
		details:  make(map[string]any),
	}
}

func (c *confCtx) note(msg string) {
	c.assertions = append(c.assertions, msg)
}

func (c *confCtx) assertTrue(cond bool, msg string) error {
	if !cond {
		return confAssertFail("%s", msg)
	}
	c.assertions = append(c.assertions, msg)
	return nil
}

func (c *confCtx) assertEq(actual, expected any, msg string) error {
	if !confEqual(actual, expected) {
		return confAssertFail("%s: expected %#v, got %#v", msg, expected, actual)
	}
	c.assertions = append(c.assertions, msg)
	return nil
}

func confEqual(a, b any) bool {
	if af, aok := confAsFloat(a); aok {
		if bf, bok := confAsFloat(b); bok {
			return af == bf
		}
	}
	return fmt.Sprintf("%T:%#v", a, a) == fmt.Sprintf("%T:%#v", b, b)
}

type confCallOpt struct {
	timeout    time.Duration
	expectJSON bool
	allowCodes []int
	record     bool
}

func defaultCallOpt() confCallOpt {
	return confCallOpt{
		timeout:    60 * time.Second,
		expectJSON: true,
		allowCodes: []int{0},
		record:     true,
	}
}

func (c *confCtx) call(cliArgs []string, opts ...func(*confCallOpt)) (confExecResult, error) {
	opt := defaultCallOpt()
	for _, fn := range opts {
		fn(&opt)
	}
	res := c.runner.call(c.bg, cliArgs, opt.timeout)
	if opt.record {
		cmdName := ""
		if len(cliArgs) > 0 {
			cmdName = cliArgs[0]
		}
		c.calls = append(c.calls, confCallRecord{
			cmd:       cmdName,
			args:      cliArgs,
			elapsedMs: res.elapsedMs,
			rc:        res.rc,
			timedOut:  res.timedOut,
		})
	}
	if res.timedOut {
		return res, confToolTimeoutError{msg: fmt.Sprintf("TIMEOUT/HANG: mote %s exceeded %v", strings.Join(cliArgs, " "), opt.timeout)}
	}
	allowed := false
	for _, code := range opt.allowCodes {
		if res.rc == code {
			allowed = true
			break
		}
	}
	if !allowed {
		return res, confAssertFail("mote %s failed rc=%d stderr=%s stdout=%s", strings.Join(cliArgs, " "), res.rc, confTrim(res.stderr, 500), confTrim(res.stdout, 500))
	}
	if opt.expectJSON && (!res.jsonOK || res.data == nil) {
		return res, confAssertFail("mote %s did not return valid JSON; stdout=%s stderr=%s", strings.Join(cliArgs, " "), confTrim(res.stdout, 500), confTrim(res.stderr, 500))
	}
	return res, nil
}

func withTimeout(d time.Duration) func(*confCallOpt) {
	return func(o *confCallOpt) { o.timeout = d }
}

func withAllowCodes(codes ...int) func(*confCallOpt) {
	return func(o *confCallOpt) { o.allowCodes = codes }
}

func (c *confCtx) sharedSID() (string, error) {
	return c.pool.shared(c.bg)
}

func (c *confCtx) snapshot(sid string, extra []string, requireElements bool, timeout time.Duration) (map[string]any, error) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	args := append([]string{"snapshot", sid, "--json"}, extra...)
	res, err := c.call(args, withTimeout(timeout))
	if err != nil {
		return nil, err
	}
	data, ok := res.data.(map[string]any)
	if !ok {
		return nil, confAssertFail("snapshot response is not an object: %T", res.data)
	}
	els, ok := data["elements"].([]any)
	if !ok {
		return nil, confAssertFail("snapshot response missing elements list")
	}
	if requireElements && len(els) == 0 {
		return nil, confAssertFail("snapshot returned an empty AX tree (elements=[])")
	}
	return data, nil
}

func (c *confCtx) activity(sid string, limit int) ([]map[string]any, error) {
	res, err := c.call([]string{"activity", sid, "--limit", strconv.Itoa(limit), "--json"})
	if err != nil {
		return nil, err
	}
	var raw []any
	switch v := res.data.(type) {
	case map[string]any:
		arr, ok := v["activity"].([]any)
		if !ok {
			return nil, confAssertFail("activity response missing activity list")
		}
		raw = arr
	case []any:
		raw = v
	default:
		return nil, confAssertFail("activity response missing activity list")
	}
	entries := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		if m, ok := item.(map[string]any); ok {
			entries = append(entries, m)
		}
	}
	return entries, nil
}

func (c *confCtx) assertActivity(sid, command, status string) error {
	entries, err := c.activity(sid, 100)
	if err != nil {
		return err
	}
	found := false
	for _, e := range entries {
		cmdMatch := confString(e["command"]) == command || confString(e["kind"]) == command
		statusMatch := status == "" || confString(e["status"]) == status
		if cmdMatch && statusMatch {
			found = true
			break
		}
	}
	return c.assertTrue(found, fmt.Sprintf("activity recorded %s with status=%s", command, status))
}

func (c *confCtx) assertActionOK(res confExecResult, contextLabel string) (map[string]any, error) {
	data, ok := res.data.(map[string]any)
	if !ok {
		return nil, confAssertFail("%s: expected JSON object, got %T", contextLabel, res.data)
	}
	if _, hasOK := data["ok"]; hasOK {
		if err := c.assertTrue(confBool(data["ok"]), contextLabel+": response ok=true"); err != nil {
			return nil, err
		}
	}
	return data, nil
}

func (c *confCtx) pngFile(path, contextLabel string) error {
	info, err := os.Stat(path)
	if err := c.assertTrue(err == nil && !info.IsDir(), fmt.Sprintf("%s: PNG file exists at %s", contextLabel, path)); err != nil {
		return err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return confAssertFail("%s: read PNG: %v", contextLabel, err)
	}
	if err := c.assertTrue(len(raw) > 100, fmt.Sprintf("%s: PNG is non-empty (%d bytes)", contextLabel, len(raw))); err != nil {
		return err
	}
	return c.assertTrue(bytes.HasPrefix(raw, confPNGMagic), contextLabel+": valid PNG signature header")
}

func (c *confCtx) latencyFor(command string, covers []string) *float64 {
	wanted := map[string]bool{command: true}
	for _, cov := range covers {
		wanted[cov] = true
	}
	found := false
	maxMs := 0.0
	for _, call := range c.calls {
		if wanted[call.cmd] {
			if !found || call.elapsedMs > maxMs {
				maxMs = call.elapsedMs
				found = true
			}
		}
	}
	if !found && len(c.calls) > 0 {
		for _, call := range c.calls {
			if !found || call.elapsedMs > maxMs {
				maxMs = call.elapsedMs
				found = true
			}
		}
	}
	if !found {
		return nil
	}
	return &maxMs
}

// ---------------------------------------------------------------------------
// Stock-app helpers
// ---------------------------------------------------------------------------

func confHasEditableRole(el map[string]any) bool {
	role := strings.ToLower(confString(el["role"]))
	for _, tok := range []string{"textfield", "text field", "edittext", "searchfield", "search field"} {
		if strings.Contains(role, tok) {
			return true
		}
	}
	return false
}

func confIsEditableElement(el map[string]any) bool {
	if confHasEditableRole(el) {
		return true
	}
	role := strings.ToLower(confString(el["role"]))
	ident := strings.ToLower(confString(el["identifier"]))
	label := strings.ToLower(confString(el["label"]))
	for _, tok := range []string{"image", "logo", "icon", "button", "switch", "checkbox"} {
		if strings.Contains(role, tok) {
			return false
		}
	}
	for _, tok := range []string{"logo", "icon", "button", "badge", "image", "avatar"} {
		if strings.Contains(ident, tok) {
			return false
		}
	}
	for _, tok := range []string{"textfield", "search", "url", "address", "edit"} {
		if strings.Contains(ident, tok) {
			return true
		}
	}
	if strings.Contains(label, "search") && (strings.Contains(label, "field") || strings.Contains(label, "bar") || role == "" || role == "other") {
		return true
	}
	return false
}

func confElements(snap map[string]any) []map[string]any {
	raw, _ := snap["elements"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func confFindEditable(snap map[string]any) map[string]any {
	els := confElements(snap)
	for _, el := range els {
		if confString(el["ref"]) != "" && confHasEditableRole(el) {
			return el
		}
	}
	for _, el := range els {
		if confString(el["ref"]) != "" && confIsEditableElement(el) {
			return el
		}
	}
	return nil
}

func confEditableValues(snap map[string]any) []string {
	var vals []string
	for _, el := range confElements(snap) {
		if confIsEditableElement(el) {
			if s, ok := el["value"].(string); ok {
				vals = append(vals, s)
			}
		}
	}
	return vals
}

func confQuoteSelector(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, `"`, `\"`)
	return `"` + v + `"`
}

func confSelectorForElement(el map[string]any) string {
	if label := strings.TrimSpace(confString(el["label"])); label != "" {
		return "label=" + confQuoteSelector(label)
	}
	if ident := strings.TrimSpace(confString(el["identifier"])); ident != "" {
		return "id=" + confQuoteSelector(ident)
	}
	return ""
}

func confLooksLikeMissingApp(text string) bool {
	low := strings.ToLower(text)
	for _, tok := range []string{
		"not installed", "unknown package", "unable to find", "does not exist",
		"activity class not found", "no activities found", "unknown application", "not found on device",
	} {
		if strings.Contains(low, tok) {
			return true
		}
	}
	return false
}

func confSnapshotRetry(c *confCtx, sid string, attempts int, delay time.Duration) (map[string]any, error) {
	var lastErr error
	for i := 0; i < attempts; i++ {
		snap, err := c.snapshot(sid, nil, true, 30*time.Second)
		if err == nil {
			return snap, nil
		}
		lastErr = err
		msg := strings.ToLower(err.Error())
		if i+1 < attempts && (strings.Contains(msg, "empty ax tree") || strings.Contains(msg, "process exited")) {
			time.Sleep(delay)
			continue
		}
		return nil, err
	}
	return nil, lastErr
}

func (c *confCtx) waitForForegroundMatch(sid string, timeout time.Duration, match func(fg string) bool) (map[string]any, error) {
	if timeout <= 0 {
		timeout = 2500 * time.Millisecond
	}
	deadline := time.Now().Add(timeout)
	var lastSnap map[string]any
	var lastErr error
	for {
		snap, err := c.snapshot(sid, nil, false, 30*time.Second)
		if err == nil {
			lastSnap = snap
			fg := confString(snap["foregroundApp"])
			if len(confElements(snap)) > 0 && match(fg) {
				return snap, nil
			}
			lastErr = nil
		} else {
			lastErr = err
			msg := strings.ToLower(err.Error())
			if !strings.Contains(msg, "empty ax tree") && !strings.Contains(msg, "process exited") {
				return nil, err
			}
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if lastSnap != nil {
		return lastSnap, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, confAssertFail("snapshot timed out waiting for foregroundApp")
}

func (c *confCtx) waitForForeground(sid, expected string, timeout time.Duration) (map[string]any, error) {
	return c.waitForForegroundMatch(sid, timeout, func(fg string) bool {
		return fg != "" && strings.EqualFold(fg, expected)
	})
}

func (c *confCtx) waitForForegroundNot(sid, prev string, timeout time.Duration) (map[string]any, error) {
	return c.waitForForegroundMatch(sid, timeout, func(fg string) bool {
		return fg != "" && !strings.EqualFold(fg, prev)
	})
}

func confIsEmptyOrPlaceholder(v, initialValue string) bool {
	if v == "" {
		return true
	}
	if initialValue != "" && v == initialValue {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(v), "search or enter website")
}

func confOpenStock(c *confCtx, sid, appKey string) (string, error) {
	candidates := confStockApps[c.platform][appKey]
	if len(candidates) == 0 {
		return "", confAssertFail("no stock app mapping for %s/%s", c.platform, appKey)
	}
	lastErr := ""
	for _, app := range candidates {
		args := []string{"open", sid, app, "--json"}
		res := c.runner.call(c.bg, args, 60*time.Second)
		c.calls = append(c.calls, confCallRecord{
			cmd: "open", args: args, elapsedMs: res.elapsedMs, rc: res.rc, timedOut: res.timedOut,
		})
		if res.timedOut {
			return "", confToolTimeoutError{msg: fmt.Sprintf("TIMEOUT/HANG: open %s exceeded 60s", app)}
		}
		data, ok := res.data.(map[string]any)
		if res.rc != 0 || !res.jsonOK || !ok {
			lastErr = fmt.Sprintf("rc=%d stderr=%s stdout=%s", res.rc, confTrim(res.stderr, 500), confTrim(res.stdout, 500))
			if c.platform == "android" && confLooksLikeMissingApp(lastErr) {
				continue
			}
			return "", confAssertFail("open stock app %s failed: %s", app, lastErr)
		}
		if err := c.assertTrue(confBool(data["ok"]), fmt.Sprintf("open %s returned ok=true", app)); err != nil {
			return "", err
		}
		var snap map[string]any
		var snapErr error
		if c.platform == "ios" && strings.HasPrefix(app, "com.apple.") {
			snap, snapErr = c.waitForForeground(sid, app, 2500*time.Millisecond)
			if snapErr != nil {
				return "", snapErr
			}
			if len(confElements(snap)) == 0 {
				return "", confAssertFail("snapshot returned an empty AX tree (elements=[])")
			}
		} else {
			attempts := 1
			if c.platform == "android" {
				attempts = 8
			}
			for i := 0; i < attempts; i++ {
				snap, snapErr = c.snapshot(sid, nil, true, 30*time.Second)
				if snapErr == nil {
					break
				}
				if i+1 < attempts && strings.Contains(snapErr.Error(), "empty AX tree") {
					time.Sleep(500 * time.Millisecond)
					continue
				}
				return "", snapErr
			}
			if snapErr != nil {
				return "", snapErr
			}
		}
		fg := confString(snap["foregroundApp"])
		if c.platform == "ios" && strings.HasPrefix(app, "com.apple.") && fg != "" {
			if err := c.assertTrue(strings.EqualFold(fg, app), fmt.Sprintf("foregroundApp is %s (got %s)", app, fg)); err != nil {
				return "", err
			}
		}
		c.note(fmt.Sprintf("opened stock app %s=%s", appKey, app))
		return app, nil
	}
	return "", confSkip(fmt.Sprintf("stock app '%s' is unavailable on %s: %s", appKey, c.platform, lastErr))
}

func confOpenBrowserAndFindField(c *confCtx, sid string) (string, map[string]any, error) {
	app, err := confOpenStock(c, sid, "browser")
	if err != nil {
		return "", nil, err
	}
	_ = c.runner.call(c.bg, []string{"dismiss-alert", sid, "--json"}, 30*time.Second)
	_, _ = c.call([]string{"wait", sid, "idle", "--timeout", "3000", "--json"}, withTimeout(15*time.Second))

	snap, err := c.snapshot(sid, nil, true, 30*time.Second)
	if err != nil {
		return "", nil, err
	}
	field := confFindEditable(snap)
	for i := 0; i < 4 && field == nil; i++ {
		time.Sleep(400 * time.Millisecond)
		snap, err = c.snapshot(sid, nil, true, 30*time.Second)
		if err != nil {
			return "", nil, err
		}
		field = confFindEditable(snap)
	}
	if field == nil {
		app, err = confOpenStock(c, sid, "settings")
		if err != nil {
			return "", nil, err
		}
		snap, err = c.snapshot(sid, nil, true, 30*time.Second)
		if err != nil {
			return "", nil, err
		}
		field = confFindEditable(snap)
	}
	if field == nil {
		return "", nil, confSkip(fmt.Sprintf("no editable text field in stock browser/Settings on %s", c.platform))
	}
	return app, field, nil
}

func confAssertFillReadback(c *confCtx, sid, expected, contextLabel string) error {
	snap, err := c.snapshot(sid, nil, true, 30*time.Second)
	if err != nil {
		return err
	}
	vals := confEditableValues(snap)
	found := false
	for _, v := range vals {
		if v == expected {
			found = true
			break
		}
	}
	return c.assertTrue(found, fmt.Sprintf("%s: exact readback value %q present in editable AX values %v", contextLabel, expected, vals))
}

func confChooseTappable(snap map[string]any) map[string]any {
	var cands []map[string]any
	for _, el := range confElements(snap) {
		if confString(el["ref"]) == "" {
			continue
		}
		role := strings.ToLower(confString(el["role"]))
		label := strings.TrimSpace(confString(el["label"]))
		frame, _ := el["frame"].(map[string]any)
		w := confFloat(frame["w"])
		h := confFloat(frame["h"])
		if label == "" || w < 10 || h < 10 {
			continue
		}
		for _, tok := range []string{"button", "cell", "link", "tab", "switch"} {
			if strings.Contains(role, tok) {
				cands = append(cands, el)
				break
			}
		}
	}
	if len(cands) == 0 {
		return nil
	}
	idx := len(cands) / 4
	if idx >= len(cands) {
		idx = len(cands) - 1
	}
	return cands[idx]
}

func confFingerprint(snap map[string]any) string {
	var b strings.Builder
	for _, el := range confElements(snap) {
		frame, _ := el["frame"].(map[string]any)
		fmt.Fprintf(&b, "%s|%s|%s|%s|%.0f|%.0f|%.0f|%.0f\n",
			confString(el["role"]),
			confString(el["label"]),
			confString(el["value"]),
			confString(el["identifier"]),
			math.Round(confFloat(frame["x"])),
			math.Round(confFloat(frame["y"])),
			math.Round(confFloat(frame["w"])),
			math.Round(confFloat(frame["h"])),
		)
	}
	return b.String()
}

// ---------------------------------------------------------------------------
// INPUT SUITE
// ---------------------------------------------------------------------------

func confCaseInputOpen(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	app, err := confOpenStock(c, sid, "settings")
	if err != nil {
		return err
	}
	snap, err := c.waitForForeground(sid, app, 2500*time.Millisecond)
	if err != nil {
		return err
	}
	if fg := confString(snap["foregroundApp"]); fg != "" {
		if err := c.assertEq(strings.ToLower(fg), strings.ToLower(app), "snapshot foregroundApp matches opened Settings bundle"); err != nil {
			return err
		}
	}
	if err := c.assertActivity(sid, "open", "ok"); err != nil {
		return err
	}
	res, err := c.call([]string{"open", sid, "https://example.com", "--json"})
	if err != nil {
		return err
	}
	data, err := c.assertActionOK(res, "open deep link")
	if err != nil {
		return err
	}
	if err := c.assertEq(confBool(data["ok"]), true, "deep link open ok=true"); err != nil {
		return err
	}
	snap2, err := c.waitForForegroundMatch(sid, 2500*time.Millisecond, func(fg string) bool {
		low := strings.ToLower(fg)
		return strings.Contains(low, "safari") || strings.Contains(low, "chrome") || strings.Contains(low, "browser")
	})
	if err != nil {
		return err
	}
	if fg := strings.ToLower(confString(snap2["foregroundApp"])); fg != "" {
		isBrowser := strings.Contains(fg, "safari") || strings.Contains(fg, "chrome") || strings.Contains(fg, "browser")
		return c.assertTrue(isBrowser, fmt.Sprintf("deep link foregroundApp is a stock browser (got %s)", fg))
	}
	return nil
}

func confCaseInputTap(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	snap, err := c.snapshot(sid, nil, true, 30*time.Second)
	if err != nil {
		return err
	}
	target := confChooseTappable(snap)
	if target == nil {
		return confSkip("no tappable stock element found in Settings snapshot")
	}
	res, err := c.call([]string{"tap", sid, confString(target["ref"]), "--settle", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	if _, err := c.assertActionOK(res, "tap @ref"); err != nil {
		return err
	}
	if _, err := c.snapshot(sid, nil, true, 30*time.Second); err != nil {
		return err
	}
	if err := c.assertActivity(sid, "tap", "ok"); err != nil {
		return err
	}
	snap2, err := c.snapshot(sid, nil, true, 30*time.Second)
	if err != nil {
		return err
	}
	selTarget := confChooseTappable(snap2)
	if selTarget == nil {
		selTarget = target
	}
	sel := confSelectorForElement(selTarget)
	if err := c.assertTrue(sel != "", "could not derive selector from stock Settings element"); err != nil {
		return err
	}
	res2, err := c.call([]string{"tap", sid, sel, "--settle", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	if _, err := c.assertActionOK(res2, "tap selector"); err != nil {
		return err
	}
	if _, err := c.snapshot(sid, nil, true, 30*time.Second); err != nil {
		return err
	}
	res3, err := c.call([]string{"tap", sid, "0.5", "0.5", "--settle", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	if _, err := c.assertActionOK(res3, "tap coords"); err != nil {
		return err
	}
	_, err = c.snapshot(sid, nil, true, 30*time.Second)
	return err
}

func confCaseInputFill(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	_, field, err := confOpenBrowserAndFindField(c, sid)
	if err != nil {
		return err
	}
	initialValue := confString(field["value"])
	res, err := c.call([]string{"fill", sid, confString(field["ref"]), "Conformance 123", "--settle", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	data, err := c.assertActionOK(res, "fill ASCII")
	if err != nil {
		return err
	}
	if err := c.assertTrue(confBool(data["verified"]), "fill ASCII verified=true"); err != nil {
		return err
	}
	if err := c.assertTrue(confString(data["warning"]) == "", "fill ASCII has no verification warning"); err != nil {
		return err
	}
	if err := confAssertFillReadback(c, sid, "Conformance 123", "fill ASCII"); err != nil {
		return err
	}

	snap, err := c.snapshot(sid, nil, true, 30*time.Second)
	if err != nil {
		return err
	}
	field = confFindEditable(snap)
	if field == nil {
		return confAssertFail("editable field disappeared after ASCII fill")
	}
	unicodeText := "Café 123 — O'Brien & Co."
	res, err = c.call([]string{"fill", sid, confString(field["ref"]), unicodeText, "--settle", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	data, err = c.assertActionOK(res, "fill Unicode/punctuation")
	if err != nil {
		return err
	}
	if err := c.assertTrue(confBool(data["verified"]), "fill Unicode verified=true"); err != nil {
		return err
	}
	if err := confAssertFillReadback(c, sid, unicodeText, "fill Unicode/punctuation"); err != nil {
		return err
	}

	snap, err = c.snapshot(sid, nil, true, 30*time.Second)
	if err != nil {
		return err
	}
	field = confFindEditable(snap)
	if field == nil {
		return confAssertFail("editable field disappeared before clear")
	}
	res, err = c.call([]string{"fill", sid, confString(field["ref"]), "", "--settle", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	data, err = c.assertActionOK(res, "fill clear")
	if err != nil {
		return err
	}
	if err := c.assertTrue(confBool(data["verified"]), "fill clear verified=true"); err != nil {
		return err
	}
	snapEmpty, err := c.snapshot(sid, nil, true, 30*time.Second)
	if err != nil {
		return err
	}
	valsAfter := confEditableValues(snapEmpty)
	hasUnicode, hasEmptyOrInit := false, false
	for _, v := range valsAfter {
		if v == unicodeText {
			hasUnicode = true
		}
		if confIsEmptyOrPlaceholder(v, initialValue) {
			hasEmptyOrInit = true
		}
	}
	if err := c.assertTrue(!hasUnicode, "fill clear removed previous text"); err != nil {
		return err
	}
	if err := c.assertTrue(hasEmptyOrInit, fmt.Sprintf("fill clear readback is empty or initial placeholder (got %v)", valsAfter)); err != nil {
		return err
	}

	snap, err = c.snapshot(sid, nil, true, 30*time.Second)
	if err != nil {
		return err
	}
	field = confFindEditable(snap)
	if field == nil {
		return confAssertFail("editable field disappeared before refill")
	}
	res, err = c.call([]string{"fill", sid, confString(field["ref"]), "Refill ✓ 456", "--settle", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	data, err = c.assertActionOK(res, "fill refill")
	if err != nil {
		return err
	}
	if err := c.assertTrue(confBool(data["verified"]), "fill refill verified=true"); err != nil {
		return err
	}
	if err := confAssertFillReadback(c, sid, "Refill ✓ 456", "fill refill"); err != nil {
		return err
	}
	return c.assertActivity(sid, "fill", "ok")
}

func confCaseInputType(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	_, field, err := confOpenBrowserAndFindField(c, sid)
	if err != nil {
		return err
	}
	res, err := c.call([]string{"fill", sid, confString(field["ref"]), "Base", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	if _, err := c.assertActionOK(res, "prep fill before type"); err != nil {
		return err
	}
	snap, err := c.snapshot(sid, nil, true, 30*time.Second)
	if err != nil {
		return err
	}
	field = confFindEditable(snap)
	if field == nil {
		return confAssertFail("no focused editable field after prep fill")
	}
	if _, err := c.call([]string{"tap", sid, confString(field["ref"]), "--json"}, withTimeout(30*time.Second)); err != nil {
		return err
	}
	res, err = c.call([]string{"type", sid, " 42", "--settle", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	if _, err := c.assertActionOK(res, "type"); err != nil {
		return err
	}
	if err := confAssertFillReadback(c, sid, "Base 42", "type"); err != nil {
		return err
	}
	return c.assertActivity(sid, "type", "ok")
}

func confCaseInputScroll(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	before, err := c.snapshot(sid, nil, true, 30*time.Second)
	if err != nil {
		return err
	}
	res, err := c.call([]string{"scroll", sid, "down", "0.7", "--settle", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	if _, err := c.assertActionOK(res, "scroll down"); err != nil {
		return err
	}
	after, err := c.snapshot(sid, nil, true, 30*time.Second)
	if err != nil {
		return err
	}
	if confFingerprint(before) == confFingerprint(after) {
		time.Sleep(300 * time.Millisecond)
		res, err = c.call([]string{"scroll", sid, "down", "0.85", "--settle", "--json"}, withTimeout(30*time.Second))
		if err != nil {
			return err
		}
		if _, err := c.assertActionOK(res, "scroll down retry"); err != nil {
			return err
		}
		after, err = c.snapshot(sid, nil, true, 30*time.Second)
		if err != nil {
			return err
		}
	}
	if err := c.assertTrue(confFingerprint(before) != confFingerprint(after), "scroll down changed the visible AX tree/frame fingerprint"); err != nil {
		return err
	}
	for _, dir := range []string{"up", "top", "bottom", "refresh"} {
		r, err := c.call([]string{"scroll", sid, dir, "--json"}, withTimeout(30*time.Second))
		if err != nil {
			return err
		}
		if _, err := c.assertActionOK(r, "scroll "+dir); err != nil {
			return err
		}
		if _, err := c.snapshot(sid, nil, true, 30*time.Second); err != nil {
			return err
		}
	}
	return c.assertActivity(sid, "scroll", "ok")
}

func confCaseInputSwipe(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	res, err := c.call([]string{"swipe", sid, "0.5", "0.75", "0.5", "0.35", "--settle", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	if _, err := c.assertActionOK(res, "swipe"); err != nil {
		return err
	}
	if _, err := c.snapshot(sid, nil, true, 30*time.Second); err != nil {
		return err
	}
	return c.assertActivity(sid, "swipe", "ok")
}

func confCaseInputLongpress(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	snap, err := c.snapshot(sid, nil, true, 30*time.Second)
	if err != nil {
		return err
	}
	target := confChooseTappable(snap)
	if target == nil {
		return confSkip("no tappable stock element for longpress")
	}
	res, err := c.call([]string{"longpress", sid, confString(target["ref"]), "800", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	if _, err := c.assertActionOK(res, "longpress"); err != nil {
		return err
	}
	if _, err := c.snapshot(sid, nil, true, 30*time.Second); err != nil {
		return err
	}
	return c.assertActivity(sid, "longpress", "ok")
}

func confCaseInputPinch(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "maps"); err != nil {
		return err
	}
	res, err := c.call([]string{"pinch", sid, "0.5", "0.5", "--scale", "2", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	data, err := c.assertActionOK(res, "pinch")
	if err != nil {
		return err
	}
	if err := c.assertEq(confString(data["gesture"]), "pinch", "pinch response gesture=pinch"); err != nil {
		return err
	}
	if _, err := c.snapshot(sid, nil, true, 30*time.Second); err != nil {
		return err
	}
	return c.assertActivity(sid, "pinch", "ok")
}

func confCaseInputEdgeSwipe(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	res, err := c.call([]string{"edge-swipe", sid, "left", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	data, err := c.assertActionOK(res, "edge-swipe left")
	if err != nil {
		return err
	}
	if err := c.assertEq(confString(data["gesture"]), "edge-swipe", "edge-swipe response gesture=edge-swipe"); err != nil {
		return err
	}
	if _, err := c.snapshot(sid, nil, true, 30*time.Second); err != nil {
		return err
	}
	return c.assertActivity(sid, "edge-swipe", "ok")
}

func confCaseInputBack(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	res, err := c.call([]string{"back", sid, "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	if _, err := c.assertActionOK(res, "back"); err != nil {
		return err
	}
	if _, err := c.snapshot(sid, nil, true, 30*time.Second); err != nil {
		return err
	}
	return c.assertActivity(sid, "button", "ok")
}

func confCaseInputHome(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	app, err := confOpenStock(c, sid, "settings")
	if err != nil {
		return err
	}
	res, err := c.call([]string{"home", sid, "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	if _, err := c.assertActionOK(res, "home"); err != nil {
		return err
	}
	snap, err := c.waitForForegroundNot(sid, app, 2500*time.Millisecond)
	if err != nil {
		return err
	}
	if fg := confString(snap["foregroundApp"]); fg != "" {
		if err := c.assertTrue(!strings.EqualFold(fg, app), fmt.Sprintf("home left Settings foreground (got %s)", fg)); err != nil {
			return err
		}
	}
	return c.assertActivity(sid, "button", "ok")
}

func confCaseInputButtonAppSwitcher(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	res, err := c.call([]string{"button", sid, "app_switcher", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	if _, err := c.assertActionOK(res, "button app_switcher"); err != nil {
		return err
	}
	if _, err := c.snapshot(sid, nil, true, 30*time.Second); err != nil {
		return err
	}
	return c.assertActivity(sid, "button", "ok")
}

func confCaseInputLockUnlock(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	res, err := c.call([]string{"lock", sid, "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	if _, err := c.assertActionOK(res, "lock"); err != nil {
		return err
	}
	if _, err := c.snapshot(sid, nil, true, 30*time.Second); err != nil {
		return err
	}
	res2, err := c.call([]string{"unlock", sid, "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	if _, err := c.assertActionOK(res2, "unlock"); err != nil {
		return err
	}
	var snap map[string]any
	if c.platform == "android" {
		time.Sleep(500 * time.Millisecond)
		snap, err = c.snapshot(sid, nil, false, 30*time.Second)
		if err != nil {
			return err
		}
		for attempt := 1; attempt <= 3 && len(confElements(snap)) == 0; attempt++ {
			c.note(fmt.Sprintf("android unlock retry %d/3: empty AX tree, retrying unlock+swipe+home", attempt))
			if r, e := c.call([]string{"unlock", sid, "--json"}, withTimeout(30*time.Second)); e == nil {
				_, _ = c.assertActionOK(r, "unlock retry")
			}
			_, _ = c.call([]string{"swipe", sid, "0.5", "0.85", "0.5", "0.2", "--json"}, withTimeout(30*time.Second))
			_, _ = c.call([]string{"home", sid, "--json"}, withTimeout(30*time.Second))
			time.Sleep(500 * time.Millisecond)
			snap, err = c.snapshot(sid, nil, false, 30*time.Second)
			if err != nil {
				return err
			}
		}
	} else {
		snap, err = c.snapshot(sid, nil, true, 30*time.Second)
		if err != nil {
			return err
		}
	}
	return c.assertTrue(len(confElements(snap)) > 0, "unlock leaves a non-empty AX tree")
}

func confCaseInputBatch(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	app := confStockApps[c.platform]["settings"][0]
	actions := []map[string]any{
		{"type": "open", "app": app},
		{"type": "wait", "idle": true, "timeoutMs": 5000},
		{"type": "snapshot"},
	}
	raw, _ := json.Marshal(actions)
	res, err := c.call([]string{"batch", sid, string(raw), "--json"}, withTimeout(45*time.Second))
	if err != nil {
		return err
	}
	data, err := c.assertActionOK(res, "batch")
	if err != nil {
		return err
	}
	results, ok := data["results"].([]any)
	if err := c.assertTrue(ok && len(results) == len(actions), "batch returned one result per action"); err != nil {
		return err
	}
	for _, r := range results {
		rm, ok := r.(map[string]any)
		if err := c.assertTrue(ok && confBool(rm["ok"]), "all batch results ok=true"); err != nil {
			return err
		}
	}
	snap, err := c.waitForForeground(sid, app, 2500*time.Millisecond)
	if err != nil {
		return err
	}
	if fg := confString(snap["foregroundApp"]); fg != "" {
		return c.assertEq(strings.ToLower(fg), strings.ToLower(app), "batch opened Settings and left it foreground")
	}
	return nil
}

// ---------------------------------------------------------------------------
// INSPECT SUITE
// ---------------------------------------------------------------------------

func confCaseInspectSnapshot(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	full, err := c.snapshot(sid, nil, true, 30*time.Second)
	if err != nil {
		return err
	}
	els := confElements(full)
	if err := c.assertTrue(len(els) > 0, "full snapshot contains elements"); err != nil {
		return err
	}
	totalEl, totalOK := confAsInt(full["totalElements"])
	if err := c.assertTrue(totalOK, "full snapshot reports totalElements"); err != nil {
		return err
	}
	_, truncOK := full["truncated"].(bool)
	if err := c.assertTrue(truncOK, "full snapshot reports truncated bool"); err != nil {
		return err
	}
	if err := c.assertTrue(totalEl >= len(els), "totalElements >= returned elements"); err != nil {
		return err
	}

	snapRole, err := c.snapshot(sid, []string{"--role", "button"}, false, 30*time.Second)
	if err != nil {
		return err
	}
	_, mOK := confAsInt(snapRole["matched"])
	if err := c.assertTrue(mOK, "--role reports matched count"); err != nil {
		return err
	}
	for _, el := range confElements(snapRole) {
		if err := c.assertTrue(strings.Contains(strings.ToLower(confString(el["role"])), "button"), "--role button elements match button role"); err != nil {
			return err
		}
	}

	label, ident := "", ""
	for _, el := range els {
		if label == "" {
			label = strings.TrimSpace(confString(el["label"]))
		}
		if ident == "" {
			ident = strings.TrimSpace(confString(el["identifier"]))
		}
	}
	if label == "" {
		return confAssertFail("stock Settings snapshot had no label for --text-contains test")
	}
	needle := label
	if len(needle) > 12 {
		needle = needle[:12]
	}
	snapText, err := c.snapshot(sid, []string{"--text-contains", needle}, false, 30*time.Second)
	if err != nil {
		return err
	}
	_, mtOK := confAsInt(snapText["matched"])
	if err := c.assertTrue(mtOK, "--text-contains reports matched count"); err != nil {
		return err
	}
	for _, el := range confElements(snapText) {
		hay := strings.ToLower(confString(el["label"]) + "\n" + confString(el["value"]) + "\n" + confString(el["identifier"]))
		if err := c.assertTrue(strings.Contains(hay, strings.ToLower(needle)), fmt.Sprintf("--text-contains %q matched element text", needle)); err != nil {
			return err
		}
	}

	if ident != "" {
		snapID, err := c.snapshot(sid, []string{"--id", ident}, false, 30*time.Second)
		if err != nil {
			return err
		}
		m, _ := confAsInt(snapID["matched"])
		if err := c.assertTrue(m >= 1, fmt.Sprintf("--id %q matches at least one element", ident)); err != nil {
			return err
		}
	} else {
		snapID, err := c.snapshot(sid, []string{"--id", "__nonexistent_identifier__"}, false, 30*time.Second)
		if err != nil {
			return err
		}
		m, _ := confAsInt(snapID["matched"])
		if err := c.assertEq(m, 0, "--id nonexistent matches zero elements"); err != nil {
			return err
		}
	}

	snapMax, err := c.snapshot(sid, []string{"--max-nodes", "5"}, false, 30*time.Second)
	if err != nil {
		return err
	}
	if err := c.assertTrue(len(confElements(snapMax)) <= 5, "--max-nodes 5 returns at most 5 elements"); err != nil {
		return err
	}

	snapVP, err := c.snapshot(sid, []string{"--in-viewport"}, false, 30*time.Second)
	if err != nil {
		return err
	}
	vpMatched, _ := confAsInt(snapVP["matched"])
	vpEls := confElements(snapVP)
	if err := c.assertEq(vpMatched, len(vpEls), "--in-viewport matched == returned count"); err != nil {
		return err
	}
	for _, el := range vpEls {
		frame, _ := el["frame"].(map[string]any)
		if err := c.assertTrue(confFloat(frame["w"]) > 0 && confFloat(frame["h"]) > 0, "--in-viewport frames are positive"); err != nil {
			return err
		}
	}
	return nil
}

func confCaseInspectFind(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	snap, err := c.snapshot(sid, nil, true, 30*time.Second)
	if err != nil {
		return err
	}
	label := ""
	for _, el := range confElements(snap) {
		if l := strings.TrimSpace(confString(el["label"])); len(l) >= 2 {
			label = l
			break
		}
	}
	if label == "" {
		return confAssertFail("stock Settings snapshot had no label for find")
	}
	short := label
	if len(short) > 24 {
		short = short[:24]
	}
	res, err := c.call([]string{"find", sid, short, "exists", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	data, err := c.assertActionOK(res, "find text exists")
	if err != nil {
		return err
	}
	if err := c.assertEq(confBool(data["exists"]), true, fmt.Sprintf("find text %q exists=true", short)); err != nil {
		return err
	}
	cnt, _ := confAsInt(data["count"])
	if err := c.assertTrue(cnt >= 1, "find text count >= 1"); err != nil {
		return err
	}

	resSel, err := c.call([]string{"find", sid, "label", label, "exists", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	dataSel, err := c.assertActionOK(resSel, "find selector exists")
	if err != nil {
		return err
	}
	if err := c.assertEq(confBool(dataSel["exists"]), true, "find selector exists=true"); err != nil {
		return err
	}

	missing := "zz_conformance_missing_" + confUniqueSuffix()
	resMiss, err := c.call([]string{"find", sid, "text", missing, "exists", "--json"}, withTimeout(30*time.Second), withAllowCodes(0, 2))
	if err != nil {
		return err
	}
	dataMiss, err := c.assertActionOK(resMiss, "find missing")
	if err != nil {
		return err
	}
	if err := c.assertEq(confBool(dataMiss["exists"]), false, "find missing exists=false"); err != nil {
		return err
	}
	mcnt, _ := confAsInt(dataMiss["count"])
	return c.assertEq(mcnt, 0, "find missing count=0")
}

func confCaseInspectWait(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	snap, err := c.snapshot(sid, nil, true, 30*time.Second)
	if err != nil {
		return err
	}
	label := ""
	for _, el := range confElements(snap) {
		if l := strings.TrimSpace(confString(el["label"])); len(l) >= 2 {
			label = l
			break
		}
	}
	if label == "" {
		return confAssertFail("stock Settings snapshot had no label for wait")
	}
	short := label
	if len(short) > 24 {
		short = short[:24]
	}
	res, err := c.call([]string{"wait", sid, "text", short, "--timeout", "5000", "--json"}, withTimeout(20*time.Second))
	if err != nil {
		return err
	}
	data, err := c.assertActionOK(res, "wait text")
	if err != nil {
		return err
	}
	if err := c.assertTrue(confBool(data["matched"]), fmt.Sprintf("wait text %q matched=true", short)); err != nil {
		return err
	}
	missing := "zz_wait_absent_" + confUniqueSuffix()
	resAbs, err := c.call([]string{"wait", sid, "absent", missing, "--timeout", "5000", "--json"}, withTimeout(20*time.Second))
	if err != nil {
		return err
	}
	dataAbs, err := c.assertActionOK(resAbs, "wait absent")
	if err != nil {
		return err
	}
	if err := c.assertTrue(confBool(dataAbs["matched"]), "wait absent matched=true"); err != nil {
		return err
	}
	resSel, err := c.call([]string{"wait", sid, "label=" + confQuoteSelector(label), "--timeout", "5000", "--json"}, withTimeout(20*time.Second))
	if err != nil {
		return err
	}
	dataSel, err := c.assertActionOK(resSel, "wait selector")
	if err != nil {
		return err
	}
	if err := c.assertTrue(confBool(dataSel["matched"]), "wait selector matched=true"); err != nil {
		return err
	}
	resIdle, err := c.call([]string{"wait", sid, "idle", "--timeout", "5000", "--json"}, withTimeout(20*time.Second))
	if err != nil {
		return err
	}
	dataIdle, err := c.assertActionOK(resIdle, "wait idle")
	if err != nil {
		return err
	}
	return c.assertTrue(confBool(dataIdle["idle"]) || confBool(dataIdle["matched"]), "wait idle returns idle/matched=true")
}

func confCaseInspectDiff(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	if _, err := c.snapshot(sid, nil, true, 30*time.Second); err != nil {
		return err
	}
	if _, err := c.call([]string{"scroll", sid, "down", "0.8", "--json"}, withTimeout(30*time.Second)); err != nil {
		return err
	}
	// Let the scroll animation settle without advancing GetLastElements (so diff compares against pre-scroll snapshot).
	time.Sleep(400 * time.Millisecond)
	res, err := c.call([]string{"diff", sid, "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	data, err := c.assertActionOK(res, "AX diff")
	if err != nil {
		return err
	}
	if err := c.assertEq(confBool(data["hadPrevious"]), true, "AX diff hadPrevious=true"); err != nil {
		return err
	}
	diff, ok := data["diff"].(map[string]any)
	if err := c.assertTrue(ok, "AX diff includes diff object"); err != nil {
		return err
	}
	changed := confLen(diff["added"]) + confLen(diff["removed"]) + confLen(diff["changed"])
	if err := c.assertTrue(changed > 0, "AX diff detected concrete added/removed/changed elements"); err != nil {
		return err
	}

	before := filepath.Join(c.runner.workdir, "before_"+confUniqueSuffix()+".png")
	after := filepath.Join(c.runner.workdir, "after_"+confUniqueSuffix()+".png")
	out := filepath.Join(c.runner.workdir, "diff_"+confUniqueSuffix()+".png")
	if _, err := c.call([]string{"screenshot", sid, "--out", before, "--json"}); err != nil {
		return err
	}
	if err := c.pngFile(before, "visual diff before"); err != nil {
		return err
	}
	if _, err := c.call([]string{"scroll", sid, "up", "0.8", "--json"}, withTimeout(30*time.Second)); err != nil {
		return err
	}
	if _, err := c.call([]string{"wait", sid, "idle", "--timeout", "5000", "--json"}, withTimeout(20*time.Second)); err != nil {
		return err
	}
	if _, err := c.call([]string{"screenshot", sid, "--out", after, "--json"}); err != nil {
		return err
	}
	if err := c.pngFile(after, "visual diff after"); err != nil {
		return err
	}
	resVis, err := c.call([]string{"diff", "--visual", before, after, "--out", out, "--mask-status-bar", "--json"})
	if err != nil {
		return err
	}
	vdata, ok := resVis.data.(map[string]any)
	if err := c.assertTrue(ok, "visual diff returns JSON object"); err != nil {
		return err
	}
	if err := c.assertEq(confBool(vdata["ok"]), true, "visual diff ok=true"); err != nil {
		return err
	}
	w, _ := confAsInt(vdata["width"])
	h, _ := confAsInt(vdata["height"])
	if err := c.assertTrue(w > 0 && h > 0, "visual diff reports image dimensions"); err != nil {
		return err
	}
	tp, _ := confAsInt(vdata["totalPixels"])
	cp, _ := confAsInt(vdata["changedPixels"])
	if err := c.assertTrue(tp > 0, "visual diff reports totalPixels > 0"); err != nil {
		return err
	}
	if err := c.assertTrue(cp > 0, "visual diff changedPixels > 0 after scroll"); err != nil {
		return err
	}
	if err := c.assertEq(confBool(vdata["maskedStatusBar"]), true, "visual diff status bar masked"); err != nil {
		return err
	}
	return c.pngFile(out, "visual diff overlay")
}

func confCaseInspectScreenshot(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	out := filepath.Join(c.runner.workdir, "shot_"+confUniqueSuffix()+".png")
	res, err := c.call([]string{"screenshot", sid, "--out", out, "--json"})
	if err != nil {
		return err
	}
	data, ok := res.data.(map[string]any)
	if err := c.assertTrue(ok, "screenshot returns JSON object"); err != nil {
		return err
	}
	if err := c.assertTrue(confString(data["path"]) == out, "screenshot JSON path matches --out"); err != nil {
		return err
	}
	sc, _ := data["screenshot"].(map[string]any)
	if err := c.assertTrue(confString(sc["url"]) != "", "screenshot includes artifact URL"); err != nil {
		return err
	}
	return c.pngFile(out, "screenshot")
}

type confWSInteractionEvent struct {
	raw    string
	parsed map[string]any
}

type confVideoWSStream struct {
	conn   net.Conn
	events chan confWSInteractionEvent
	done   chan struct{}
	mu     sync.Mutex
	err    error
	once   sync.Once
}

func (s *confVideoWSStream) close() {
	s.once.Do(func() {
		_ = s.conn.Close()
		<-s.done
	})
}

func (s *confVideoWSStream) readErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

func confAuthToken(baseURL string) string {
	if tok := client.EnvToken(os.Getenv); tok != "" {
		return tok
	}
	normalized := client.NormalizeHostURL(baseURL)
	for _, host := range client.ReadHostsFile(os.Getenv) {
		if client.NormalizeHostURL(host.URL) == normalized && host.Token != "" {
			return host.Token
		}
	}
	if u, err := url.Parse(baseURL); err == nil {
		h := strings.ToLower(u.Hostname())
		if h == "127.0.0.1" || h == "localhost" || h == "::1" {
			return client.ReadLocalAuthToken(os.Getenv)
		}
	}
	return ""
}

func confOpenVideoInteractionStream(baseURL, sid string, dialTimeout time.Duration) (*confVideoWSStream, error) {
	wsPath := "/api/sessions/" + url.PathEscape(sid) + "/video"
	token := confAuthToken(baseURL)
	conn, reader, err := client.DialWSPath(baseURL, wsPath, token, dialTimeout)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", wsPath, err)
	}
	stream := &confVideoWSStream{
		conn:   conn,
		events: make(chan confWSInteractionEvent, 64),
		done:   make(chan struct{}),
	}
	var writeMu sync.Mutex
	go func() {
		defer close(stream.done)
		var textBuf bytes.Buffer
		inText := false
		for {
			fin, opcode, payload, err := client.ReadWSFrame(reader)
			if err != nil {
				stream.mu.Lock()
				stream.err = err
				stream.mu.Unlock()
				return
			}
			switch opcode {
			case client.WSOpcodePing:
				writeMu.Lock()
				_ = client.WriteWSFrame(conn, client.WSOpcodePong, payload, true)
				writeMu.Unlock()
			case client.WSOpcodeClose:
				stream.mu.Lock()
				stream.err = io.EOF
				stream.mu.Unlock()
				return
			case client.WSOpcodeText:
				if fin {
					confRecordInteractionText(stream.events, payload)
					inText = false
					textBuf.Reset()
				} else {
					textBuf.Reset()
					textBuf.Write(payload)
					inText = true
				}
			case client.WSOpcodeContinuation:
				if inText {
					textBuf.Write(payload)
					if fin {
						confRecordInteractionText(stream.events, textBuf.Bytes())
						inText = false
						textBuf.Reset()
					}
				}
			default:
				// Ignore binary H.264/JPEG frames and other control frames.
			}
		}
	}()
	return stream, nil
}

func confRecordInteractionText(ch chan<- confWSInteractionEvent, payload []byte) {
	var parsed map[string]any
	if err := json.Unmarshal(payload, &parsed); err != nil {
		return
	}
	if confString(parsed["type"]) != "interaction" {
		return
	}
	select {
	case ch <- confWSInteractionEvent{raw: string(payload), parsed: parsed}:
	default:
	}
}

func confWaitForInteraction(stream *confVideoWSStream, wantAction string, timeout time.Duration) (confWSInteractionEvent, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case evt := <-stream.events:
			if confString(evt.parsed["action"]) != wantAction {
				continue
			}
			if geom, hasGeom := evt.parsed["geometry"]; hasGeom && geom != nil {
				return evt, confAssertFail("expected %s interaction event without geometry, got %s", wantAction, evt.raw)
			}
			return evt, nil
		case <-stream.done:
			// Drain any buffered events that arrived just before close.
			for {
				select {
				case evt := <-stream.events:
					if confString(evt.parsed["action"]) != wantAction {
						continue
					}
					if geom, hasGeom := evt.parsed["geometry"]; hasGeom && geom != nil {
						return evt, confAssertFail("expected %s interaction event without geometry, got %s", wantAction, evt.raw)
					}
					return evt, nil
				default:
					return confWSInteractionEvent{}, confAssertFail("video WS closed before %s interaction event arrived (err=%v)", wantAction, stream.readErr())
				}
			}
		case <-timer.C:
			return confWSInteractionEvent{}, confAssertFail("timed out after %v waiting for %s interaction event on video WS", timeout, wantAction)
		}
	}
}

func confCaseInspectVideoInteractionEvents(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}

	stream, err := confOpenVideoInteractionStream(c.runner.moteURL, sid, 10*time.Second)
	if err != nil {
		return confAssertFail("open video WS for session %s: %v", sid, err)
	}
	defer stream.close()

	if _, err := c.snapshot(sid, nil, true, 30*time.Second); err != nil {
		return err
	}
	snapEvt, err := confWaitForInteraction(stream, "snapshot", 10*time.Second)
	if err != nil {
		return err
	}
	if err := c.assertEq(confString(snapEvt.parsed["type"]), "interaction", "snapshot WS event type is interaction"); err != nil {
		return err
	}
	if err := c.assertEq(confString(snapEvt.parsed["action"]), "snapshot", "snapshot WS event action is snapshot"); err != nil {
		return err
	}

	out := filepath.Join(c.runner.workdir, "ws_shot_"+confUniqueSuffix()+".png")
	if _, err := c.call([]string{"screenshot", sid, "--out", out, "--json"}); err != nil {
		return err
	}
	shotEvt, err := confWaitForInteraction(stream, "screenshot", 10*time.Second)
	if err != nil {
		return err
	}
	if err := c.assertEq(confString(shotEvt.parsed["type"]), "interaction", "screenshot WS event type is interaction"); err != nil {
		return err
	}
	if err := c.assertEq(confString(shotEvt.parsed["action"]), "screenshot", "screenshot WS event action is screenshot"); err != nil {
		return err
	}
	return nil
}

func confCaseInspectActivity(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	res, err := c.call([]string{"activity", sid, "--limit", "20", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	data, ok := res.data.(map[string]any)
	if err := c.assertTrue(ok, "activity returns object envelope"); err != nil {
		return err
	}
	if err := c.assertEq(confString(data["sessionId"]), sid, "activity envelope sessionId matches"); err != nil {
		return err
	}
	raw, ok := data["activity"].([]any)
	if err := c.assertTrue(ok && len(raw) > 0, "activity returns non-empty entries"); err != nil {
		return err
	}
	hasOpen := false
	for _, item := range raw {
		e, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if confString(e["command"]) == "open" && confString(e["status"]) == "ok" {
			hasOpen = true
		}
	}
	if err := c.assertTrue(hasOpen, "activity includes open/ok entry"); err != nil {
		return err
	}
	resAgent, err := c.call([]string{"activity", sid, "--limit", "20", "--actor", "agent", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	da, ok := resAgent.data.(map[string]any)
	if !ok {
		return confAssertFail("activity --actor filter did not return object")
	}
	rawAgent, ok := da["activity"].([]any)
	if err := c.assertTrue(ok, "activity --actor filter returns list"); err != nil {
		return err
	}
	for _, item := range rawAgent {
		if e, ok := item.(map[string]any); ok {
			if err := c.assertTrue(confString(e["actor"]) == "agent", "activity --actor agent filters correctly"); err != nil {
				return err
			}
		}
	}
	return nil
}

func confCaseInspectLogs(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	_, _ = c.call([]string{"wait", sid, "idle", "--timeout", "3000", "--json"}, withTimeout(15*time.Second))
	res, err := c.call([]string{"logs", sid, "--lines", "50", "--json"}, withTimeout(90*time.Second))
	if err != nil {
		return err
	}
	data, ok := res.data.(map[string]any)
	if err := c.assertTrue(ok, "logs returns object envelope"); err != nil {
		return err
	}
	if _, ok := data["lines"].([]any); !ok {
		return confAssertFail("logs has lines list")
	}
	_, hasUpdated := data["updatedAt"]
	if err := c.assertTrue(hasUpdated, "logs includes updatedAt timestamp"); err != nil {
		return err
	}
	resF, err := c.call([]string{"logs", sid, "--lines", "20", "--grep", "conformance_no_such_log_token", "--json"}, withTimeout(90*time.Second))
	if err != nil {
		return err
	}
	fdata, ok := resF.data.(map[string]any)
	if !ok {
		return confAssertFail("filtered logs did not return object")
	}
	lines, ok := fdata["lines"].([]any)
	if err := c.assertTrue(ok, "filtered logs returns lines list"); err != nil {
		return err
	}
	return c.assertEq(len(lines), 0, "impossible --grep returns zero log lines")
}

func confCaseInspectVitals(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	res, err := c.call([]string{"vitals", sid, "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	data, ok := res.data.(map[string]any)
	if err := c.assertTrue(ok, "vitals returns object"); err != nil {
		return err
	}
	if err := c.assertEq(confString(data["sessionId"]), sid, "vitals sessionId matches"); err != nil {
		return err
	}
	expectedScope := "emulator"
	if c.platform == "ios" {
		expectedScope = "app"
	}
	if err := c.assertEq(confString(data["scope"]), expectedScope, "vitals scope is "+expectedScope); err != nil {
		return err
	}
	samples, ok := data["samples"].([]any)
	if err := c.assertTrue(ok && len(samples) >= 1, "vitals has at least one sample"); err != nil {
		return err
	}
	cores, _ := confAsInt(data["cpuCores"])
	if err := c.assertTrue(cores >= 1, "vitals reports cpuCores >= 1"); err != nil {
		return err
	}
	return c.assertTrue(confString(data["cpuNote"]) != "", "vitals includes cpuNote")
}

func confCaseInspectMark(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	label := "conf-mark-" + confUniqueSuffix()
	res, err := c.call([]string{"mark", sid, label, "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	data, err := c.assertActionOK(res, "mark")
	if err != nil {
		return err
	}
	if err := c.assertEq(confString(data["label"]), label, "mark returns requested label"); err != nil {
		return err
	}
	tVal, tOK := confAsFloat(data["t"])
	if err := c.assertTrue(tOK && tVal >= 0, "mark returns numeric timestamp"); err != nil {
		return err
	}
	marker, ok := data["marker"].(map[string]any)
	if err := c.assertTrue(ok, "mark includes marker object"); err != nil {
		return err
	}
	return c.assertEq(confString(marker["label"]), label, "marker object label matches")
}

func confCaseInspectApps(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	res, err := c.call([]string{"apps", sid, "--json"})
	if err != nil {
		return err
	}
	data, ok := res.data.(map[string]any)
	if err := c.assertTrue(ok, "apps returns object envelope"); err != nil {
		return err
	}
	if err := c.assertEq(confString(data["sessionId"]), sid, "apps sessionId matches"); err != nil {
		return err
	}
	apps, ok := data["apps"].([]any)
	if err := c.assertTrue(ok, "apps returns a list"); err != nil {
		return err
	}
	for _, item := range apps {
		m, ok := item.(map[string]any)
		if !ok || confString(m["id"]) == "" {
			return confAssertFail("each app entry has string id")
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// DEVICE SUITE
// ---------------------------------------------------------------------------

func confCaseDeviceAppearance(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	resDark, err := c.call([]string{"device", sid, "--appearance", "dark", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	dark, err := c.assertActionOK(resDark, "device appearance dark")
	if err != nil {
		return err
	}
	if err := c.assertEq(confString(dark["appearance"]), "dark", "device appearance dark response confirms dark"); err != nil {
		return err
	}
	resLight, err := c.call([]string{"device", sid, "--appearance", "light", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	light, err := c.assertActionOK(resLight, "device appearance light")
	if err != nil {
		return err
	}
	if err := c.assertEq(confString(light["appearance"]), "light", "device appearance light response confirms light"); err != nil {
		return err
	}
	if c.platform == "ios" {
		resGet, err := c.call([]string{"device", "get", sid, "--json"}, withTimeout(30*time.Second))
		if err != nil {
			return err
		}
		gdata, err := c.assertActionOK(resGet, "device get")
		if err != nil {
			return err
		}
		if settings, ok := gdata["settings"].(map[string]any); ok {
			if ap, exists := settings["appearance"]; exists {
				return c.assertEq(strings.ToLower(confString(ap)), "light", "device get reports light appearance")
			}
		}
	}
	return nil
}

func confCaseDeviceTextSize(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	resL, err := c.call([]string{"device", sid, "--text-size", "l", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	dl, err := c.assertActionOK(resL, "device text size l")
	if err != nil {
		return err
	}
	if err := c.assertEq(confString(dl["textSize"]), "l", "device textSize response confirms l"); err != nil {
		return err
	}
	resM, err := c.call([]string{"device", sid, "--text-size", "m", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	dm, err := c.assertActionOK(resM, "device text size m")
	if err != nil {
		return err
	}
	if err := c.assertEq(confString(dm["textSize"]), "m", "device textSize response confirms m"); err != nil {
		return err
	}
	if _, err := c.snapshot(sid, nil, true, 30*time.Second); err != nil {
		return err
	}
	return c.assertActivity(sid, "device", "ok")
}

func confCaseDeviceLocation(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	appKey := "settings"
	if c.platform == "ios" {
		appKey = "maps"
	}
	if _, err := confOpenStock(c, sid, appKey); err != nil {
		return err
	}
	res, err := c.call([]string{"device", sid, "--location", "37.7749,-122.4194", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	data, err := c.assertActionOK(res, "device location set")
	if err != nil {
		return err
	}
	if err := c.assertEq(confString(data["location"]), "37.7749,-122.4194", "device location response confirms coordinates"); err != nil {
		return err
	}
	supportsClear := c.platform == "ios"
	st := c.runner.call(c.bg, []string{"status", "--json"}, 15*time.Second)
	if st.rc == 0 {
		if m, ok := st.data.(map[string]any); ok {
			var host map[string]any
			if hosts, ok := m["hosts"].([]any); ok && len(hosts) > 0 {
				host, _ = hosts[0].(map[string]any)
			} else {
				host = m
			}
			caps, _ := host["capabilities"].(map[string]any)
			plats, _ := caps["platforms"].(map[string]any)
			pcaps, _ := plats[c.platform].(map[string]any)
			if v, ok := pcaps["locationClear"]; ok {
				supportsClear = confBool(v)
			}
		}
	}
	if supportsClear {
		resC, err := c.call([]string{"device", sid, "--location", "clear", "--json"}, withTimeout(30*time.Second))
		if err != nil {
			return err
		}
		cd, err := c.assertActionOK(resC, "device location clear")
		if err != nil {
			return err
		}
		if err := c.assertEq(confString(cd["location"]), "clear", "device location clear response confirms clear"); err != nil {
			return err
		}
	} else {
		c.note(fmt.Sprintf("location clear skipped (capabilities.platforms.%s.locationClear=false)", c.platform))
	}
	return c.assertActivity(sid, "device", "ok")
}

func confCaseDeviceRotate(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	resL, err := c.call([]string{"device", "rotate", sid, "landscapeLeft", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	dl, err := c.assertActionOK(resL, "device rotate landscapeLeft")
	if err != nil {
		return err
	}
	if c.platform == "ios" {
		if err := c.assertTrue(strings.Contains(strings.ToLower(confString(dl["orientation"])), "landscape"), "iOS rotate reports landscape orientation"); err != nil {
			return err
		}
	}
	if _, err := c.snapshot(sid, nil, true, 30*time.Second); err != nil {
		return err
	}
	resP, err := c.call([]string{"device", "rotate", sid, "portrait", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	dp, err := c.assertActionOK(resP, "device rotate portrait")
	if err != nil {
		return err
	}
	if c.platform == "ios" {
		if err := c.assertTrue(strings.Contains(strings.ToLower(confString(dp["orientation"])), "portrait"), "iOS rotate reports portrait orientation"); err != nil {
			return err
		}
	}
	_, err = c.snapshot(sid, nil, true, 30*time.Second)
	return err
}

func confCaseDeviceShake(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	res, err := c.call([]string{"device", "shake", sid, "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	if _, err := c.assertActionOK(res, "device shake"); err != nil {
		return err
	}
	if _, err := c.snapshot(sid, nil, true, 30*time.Second); err != nil {
		return err
	}
	return c.assertActivity(sid, "shake", "ok")
}

func confCaseDeviceStatusBar(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	resO, err := c.call([]string{"device", "status-bar", sid, "override", "--time", "9:41", "--battery-level", "100", "--wifi-bars", "3", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	if _, err := c.assertActionOK(resO, "status-bar override"); err != nil {
		return err
	}
	resL, err := c.call([]string{"device", "status-bar", sid, "list", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	if _, err := c.assertActionOK(resL, "status-bar list"); err != nil {
		return err
	}
	resC, err := c.call([]string{"device", "status-bar", sid, "clear", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	_, err = c.assertActionOK(resC, "status-bar clear")
	return err
}

func confCaseDeviceClipboard(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	text := "Conformance ✓ " + confUniqueSuffix()
	resSet := c.runner.call(c.bg, []string{"clipboard", sid, "set", text, "--json"}, 30*time.Second)
	if resSet.rc != 0 && c.platform == "android" {
		errText := strings.ToLower(resSet.stderr + resSet.stdout)
		if strings.Contains(errText, "clipboard is not supported") || strings.Contains(errText, "no shell command implementation") {
			return confSkip("Android API level does not implement `adb shell cmd clipboard`")
		}
	}
	if _, err := c.assertActionOK(resSet, "clipboard set"); err != nil {
		return err
	}
	resGet, err := c.call([]string{"clipboard", sid, "get", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	gd, ok := resGet.data.(map[string]any)
	if err := c.assertTrue(ok, "clipboard get returns object"); err != nil {
		return err
	}
	if err := c.assertEq(confString(gd["text"]), text, "clipboard get returns exact set text"); err != nil {
		return err
	}
	return c.assertEq(confBool(gd["ok"]), true, "clipboard get ok=true")
}

func confCaseDeviceBiometric(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	for _, action := range []string{"match", "fail"} {
		res, err := c.call([]string{"biometric", sid, action, "--json"}, withTimeout(30*time.Second))
		if err != nil {
			return err
		}
		data, err := c.assertActionOK(res, "biometric "+action)
		if err != nil {
			return err
		}
		if err := c.assertEq(confString(data["action"]), action, "biometric "+action+" response action matches"); err != nil {
			return err
		}
		if err := c.assertEq(confString(data["platform"]), c.platform, "biometric "+action+" response platform matches"); err != nil {
			return err
		}
	}
	_, err = c.snapshot(sid, nil, true, 30*time.Second)
	return err
}

func confCaseDevicePush(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	bundle, err := confOpenStock(c, sid, "contacts")
	if err != nil {
		return err
	}
	payload := map[string]any{
		"aps": map[string]any{
			"alert": map[string]any{"title": "mote conformance", "body": "stock app push smoke"},
			"sound": "default",
		},
	}
	raw, _ := json.Marshal(payload)
	path := filepath.Join(c.runner.workdir, "push_"+confUniqueSuffix()+".json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		return err
	}
	res, err := c.call([]string{"push", sid, path, "--bundle", bundle, "--push-type", "alert", "--json"})
	if err != nil {
		return err
	}
	data, err := c.assertActionOK(res, "push")
	if err != nil {
		return err
	}
	if err := c.assertEq(confString(data["bundleId"]), bundle, "push response bundleId matches stock app"); err != nil {
		return err
	}
	if _, err := c.snapshot(sid, nil, true, 30*time.Second); err != nil {
		return err
	}
	return c.assertActivity(sid, "push", "ok")
}

func confCaseDeviceDismissAlert(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "maps"); err != nil {
		return err
	}
	res, err := c.call([]string{"dismiss-alert", sid, "--json"})
	if err != nil {
		return err
	}
	data, err := c.assertActionOK(res, "dismiss-alert")
	if err != nil {
		return err
	}
	if _, ok := data["dismissedAlerts"].([]any); !ok {
		return confAssertFail("dismiss-alert returns dismissedAlerts list")
	}
	_, err = c.snapshot(sid, nil, true, 30*time.Second)
	return err
}

func confCaseDeviceClearData(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	app, err := confOpenStock(c, sid, "contacts")
	if err != nil {
		return err
	}
	res, err := c.call([]string{"clear-data", sid, app, "--json"})
	if err != nil {
		return err
	}
	if _, err := c.assertActionOK(res, "clear-data"); err != nil {
		return err
	}
	app2, err := confOpenStock(c, sid, "contacts")
	if err != nil {
		return err
	}
	if err := c.assertEq(app2, app, "contacts reopens after clear-data"); err != nil {
		return err
	}
	_, err = c.snapshot(sid, nil, true, 30*time.Second)
	return err
}

func confCaseDeviceWeb(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	if _, err := confOpenStock(c, sid, "browser"); err != nil {
		return err
	}
	if _, err := c.call([]string{"open", sid, "https://example.com", "--json"}); err != nil {
		return err
	}
	_ = c.runner.call(c.bg, []string{"dismiss-alert", sid, "--json"}, 30*time.Second)
	_, _ = c.call([]string{"wait", sid, "idle", "--timeout", "5000", "--json"}, withTimeout(20*time.Second))

	resEval, err := c.call([]string{"web", "eval", sid, "document.title", "--json"}, withTimeout(45*time.Second))
	if err != nil {
		return err
	}
	de, err := c.assertActionOK(resEval, "web eval")
	if err != nil {
		return err
	}
	if _, ok := de["value"]; !ok {
		return confAssertFail("web eval includes value field")
	}
	resCon, err := c.call([]string{"web", "console", sid, "--limit", "20", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	dc, ok := resCon.data.(map[string]any)
	if !ok {
		return confAssertFail("web console returns object")
	}
	if _, ok := dc["entries"].([]any); !ok {
		return confAssertFail("web console includes entries list")
	}
	resNet, err := c.call([]string{"web", "network", sid, "--limit", "20", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	dn, ok := resNet.data.(map[string]any)
	if !ok {
		return confAssertFail("web network returns object")
	}
	_, ok = dn["entries"].([]any)
	return c.assertTrue(ok, "web network includes entries list")
}

// ---------------------------------------------------------------------------
// LIFECYCLE SUITE
// ---------------------------------------------------------------------------

func confCaseLifecycleStatus(c *confCtx) error {
	res, err := c.call([]string{"status", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	data, ok := res.data.(map[string]any)
	if err := c.assertTrue(ok, "status returns object"); err != nil {
		return err
	}
	health, ok := data["health"].(map[string]any)
	if err := c.assertTrue(ok, "status includes health object"); err != nil {
		return err
	}
	st := confString(health["status"])
	if err := c.assertTrue(st == "online" || st == "degraded", fmt.Sprintf("health status online/degraded (got %s)", st)); err != nil {
		return err
	}
	av, _ := confAsInt(health["apiVersion"])
	if err := c.assertEq(av, 1, "health apiVersion=1"); err != nil {
		return err
	}
	if _, ok := health["capabilities"].(map[string]any); !ok {
		return confAssertFail("health includes capabilities map")
	}
	_, ok = data["sessions"].([]any)
	return c.assertTrue(ok, "status includes sessions list")
}

func confCaseLifecycleLeasePersist(c *confCtx) error {
	name := fmt.Sprintf("conf_persist_%s_%s", c.platform, confUniqueSuffix())
	f := false
	var firstSID, secondSID, firstOrig, secondOrig string
	persistCreated, forgot := false, false
	defer func() {
		for _, sid := range []string{secondSID, firstSID} {
			if sid != "" {
				_ = c.runner.call(context.Background(), []string{"stop", sid, "--forget", "--json"}, 60*time.Second)
				c.pool.untrack(sid)
			}
		}
		if persistCreated && !forgot {
			if tmp, _, err := c.pool.lease(context.Background(), name, &f, true, "2m", 90*time.Second); err == nil {
				_ = c.runner.call(context.Background(), []string{"stop", tmp, "--forget", "--json"}, 60*time.Second)
				c.pool.untrack(tmp)
			}
		}
	}()

	var firstData map[string]any
	var err error
	firstSID, firstData, err = c.pool.lease(c.bg, name, &f, true, "5m", 180*time.Second)
	if err != nil {
		return err
	}
	firstOrig = firstSID
	persistCreated = true
	s1, _ := firstData["session"].(map[string]any)
	if s1 == nil {
		s1 = firstData
	}
	if err := c.assertEq(confBool(s1["persist"]), true, "first persist lease session.persist=true"); err != nil {
		return err
	}
	if err := c.assertTrue(!confBool(s1["resumed"]), "first persist lease session.resumed=false"); err != nil {
		return err
	}
	if _, err := confSnapshotRetry(c, firstSID, 5, 600*time.Millisecond); err != nil {
		return err
	}

	stop1, err := c.call([]string{"stop", firstSID, "--json"}, withTimeout(90*time.Second))
	if err != nil {
		return err
	}
	if m, ok := stop1.data.(map[string]any); ok {
		if st, exists := m["status"]; exists {
			if err := c.assertEq(confString(st), "stopped", "first stop status=stopped"); err != nil {
				return err
			}
		}
	}
	c.pool.untrack(firstSID)
	firstSID = ""

	var secondData map[string]any
	secondSID, secondData, err = c.pool.lease(c.bg, name, &f, true, "5m", 180*time.Second)
	if err != nil {
		return err
	}
	secondOrig = secondSID
	s2, _ := secondData["session"].(map[string]any)
	if s2 == nil {
		s2 = secondData
	}
	if err := c.assertEq(confBool(s2["persist"]), true, "resumed lease session.persist=true"); err != nil {
		return err
	}
	if err := c.assertEq(confBool(s2["resumed"]), true, "resumed lease session.resumed=true"); err != nil {
		return err
	}
	if _, err := confSnapshotRetry(c, secondSID, 5, 600*time.Millisecond); err != nil {
		return err
	}

	stop2, err := c.call([]string{"stop", secondSID, "--forget", "--json"}, withTimeout(90*time.Second))
	if err != nil {
		return err
	}
	if m, ok := stop2.data.(map[string]any); ok {
		if st, exists := m["status"]; exists {
			if err := c.assertEq(confString(st), "stopped", "forget stop status=stopped"); err != nil {
				return err
			}
		}
	}
	c.pool.untrack(secondSID)
	forgot = true
	secondSID = ""

	status, err := c.call([]string{"status", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	active := make(map[string]bool)
	if m, ok := status.data.(map[string]any); ok {
		if sessList, ok := m["sessions"].([]any); ok {
			for _, item := range sessList {
				if sm, ok := item.(map[string]any); ok && confString(sm["status"]) != "stopped" {
					active[confString(sm["id"])] = true
				}
			}
		}
	}
	if firstOrig != "" {
		if err := c.assertTrue(!active[firstOrig], "first persisted session not active after stop"); err != nil {
			return err
		}
	}
	if secondOrig != "" {
		return c.assertTrue(!active[secondOrig], "forgotten persisted session not active")
	}
	return nil
}

func confCaseLifecycleState(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	app, err := confOpenStock(c, sid, "contacts")
	if err != nil {
		return err
	}
	name := "conf_state_" + confUniqueSuffix()
	deleted := false
	defer func() {
		if !deleted {
			_ = c.runner.call(context.Background(), []string{"state", "delete", name, "--json"}, 30*time.Second)
		}
	}()
	resSave, err := c.call([]string{"state", "save", sid, name, app, "--json"}, withTimeout(120*time.Second))
	if err != nil {
		return err
	}
	save, err := c.assertActionOK(resSave, "state save")
	if err != nil {
		return err
	}
	sz, _ := confAsInt(save["sizeBytes"])
	if err := c.assertTrue(sz > 0, "state save archive sizeBytes > 0"); err != nil {
		return err
	}
	resList, err := c.call([]string{"state", "list", "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	var states []any
	switch v := resList.data.(type) {
	case map[string]any:
		states, _ = v["states"].([]any)
	case []any:
		states = v
	}
	found := false
	for _, item := range states {
		if m, ok := item.(map[string]any); ok && confString(m["name"]) == name {
			found = true
			break
		}
	}
	if err := c.assertTrue(found, "state list contains saved name"); err != nil {
		return err
	}
	resRestore := c.runner.call(c.bg, []string{"state", "restore", sid, name, app, "--launch", "--json"}, 120*time.Second)
	if resRestore.rc != 0 && c.platform == "android" {
		errText := strings.ToLower(resRestore.stderr + resRestore.stdout)
		if strings.Contains(errText, "not debuggable") || strings.Contains(errText, "requires a debuggable") || strings.Contains(errText, "require a debuggable") {
			return confSkip(fmt.Sprintf("Android stock app %s is not debuggable (run-as requires debuggable build)", app))
		}
	}
	restore, err := c.assertActionOK(resRestore, "state restore")
	if err != nil {
		return err
	}
	if err := c.assertEq(confBool(restore["launched"]), true, "state restore launched=true"); err != nil {
		return err
	}
	if _, err := c.snapshot(sid, nil, true, 30*time.Second); err != nil {
		return err
	}
	resDel, err := c.call([]string{"state", "delete", name, "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	if _, err := c.assertActionOK(resDel, "state delete"); err != nil {
		return err
	}
	deleted = true
	return nil
}

func confCaseLifecycleEnsure(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	emptyRepo := filepath.Join(c.runner.workdir, "empty_repo_"+confUniqueSuffix())
	if err := os.MkdirAll(emptyRepo, 0o755); err != nil {
		return err
	}
	args := []string{"ensure", sid, "--cwd", emptyRepo, "--json"}
	res := c.runner.call(c.bg, args, 30*time.Second)
	c.calls = append(c.calls, confCallRecord{
		cmd: "ensure", args: args, elapsedMs: res.elapsedMs, rc: res.rc, timedOut: res.timedOut,
	})
	if res.timedOut {
		return confToolTimeoutError{msg: "TIMEOUT/HANG: ensure preflight exceeded 30s"}
	}
	if err := c.assertTrue(res.rc != 0, "ensure without mote.json/--app fails fast"); err != nil {
		return err
	}
	combined := strings.ToLower(res.stderr + "\n" + res.stdout)
	okMsg := strings.Contains(combined, "no ios app identifier") || strings.Contains(combined, "no android app identifier") || strings.Contains(combined, "mote.json")
	if err := c.assertTrue(okMsg, "ensure preflight error explains missing app identifier/mote.json"); err != nil {
		return err
	}
	if _, err := c.snapshot(sid, nil, true, 30*time.Second); err != nil {
		return err
	}
	c.note("ensure preflight validated without touching EAS/private apps")
	return nil
}

func confCaseLifecycleFile(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	name := "conformance_" + confUniqueSuffix() + ".txt"
	path := filepath.Join(c.runner.workdir, name)
	content := "mote conformance payload " + name + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return err
	}
	res, err := c.call([]string{"file", "push", sid, path, "--json"})
	if err != nil {
		return err
	}
	data, err := c.assertActionOK(res, "file push")
	if err != nil {
		return err
	}
	if err := c.assertEq(confString(data["sessionId"]), sid, "file push sessionId matches"); err != nil {
		return err
	}
	if err := c.assertEq(confString(data["filename"]), name, "file push filename matches"); err != nil {
		return err
	}
	if err := c.assertTrue(confString(data["remotePath"]) != "", "file push returns remotePath"); err != nil {
		return err
	}
	sz, _ := confAsInt(data["sizeBytes"])
	return c.assertEq(sz, len(content), "file push sizeBytes matches payload")
}

func confFreeTCPPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func confCaseLifecycleForward(c *confCtx) error {
	sid, err := c.sharedSID()
	if err != nil {
		return err
	}
	localPort, err := confFreeTCPPort()
	if err != nil {
		return err
	}
	args := []string{"forward", sid, fmt.Sprintf("%d:0", localPort), "--auto-port", "--json"}
	cmd := exec.CommandContext(c.bg, c.runner.moteBin, args...)
	cmd.Env = c.runner.env
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Signal(syscall.SIGTERM)
			done := make(chan struct{})
			go func() {
				_ = cmd.Wait()
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				_ = cmd.Process.Kill()
				<-done
			}
		}
	}()

	lineCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdoutPipe)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line != "" {
				lineCh <- line
				return
			}
		}
		close(lineCh)
	}()

	var readyLine string
	select {
	case l := <-lineCh:
		readyLine = l
	case <-time.After(20 * time.Second):
	}
	elapsedMs := float64(time.Since(start).Microseconds()) / 1000.0
	c.calls = append(c.calls, confCallRecord{
		cmd: "forward", args: args, elapsedMs: elapsedMs, rc: 0,
	})
	if readyLine == "" {
		return confAssertFail("forward did not emit a ready JSON line (stderr=%s)", confTrim(errBuf.String(), 500))
	}
	var ready map[string]any
	if err := json.Unmarshal([]byte(readyLine), &ready); err != nil {
		return confAssertFail("forward ready line invalid JSON: %v", err)
	}
	if err := c.assertEq(confString(ready["event"]), "ready", "forward emits ready event"); err != nil {
		return err
	}
	if err := c.assertEq(confString(ready["sessionId"]), sid, "forward ready sessionId matches"); err != nil {
		return err
	}
	mappings, ok := ready["mappings"].([]any)
	if err := c.assertTrue(ok && len(mappings) >= 1, "forward ready includes mappings"); err != nil {
		return err
	}
	m, _ := mappings[0].(map[string]any)
	lp, _ := confAsInt(m["localPort"])
	rp, _ := confAsInt(m["remotePort"])
	if err := c.assertEq(lp, localPort, "forward mapping localPort matches requested port"); err != nil {
		return err
	}
	if err := c.assertTrue(rp >= 1, "forward mapping remotePort is allocated"); err != nil {
		return err
	}
	_, err = confSnapshotRetry(c, sid, 5, 600*time.Millisecond)
	return err
}

func confCaseLifecycleRecordingsShare(c *confCtx) error {
	tr := true
	sid, _, err := c.pool.lease(c.bg, fmt.Sprintf("conf_rec_%s_%s", c.platform, confUniqueSuffix()), &tr, false, "5m", 180*time.Second)
	if err != nil {
		return err
	}
	recID := ""
	deleted := false
	defer func() {
		_ = c.runner.call(context.Background(), []string{"stop", sid, "--json"}, 60*time.Second)
		if recID != "" && !deleted {
			_ = c.runner.call(context.Background(), []string{"recordings", "delete", recID, "--json"}, 30*time.Second)
		}
	}()
	if _, err := confOpenStock(c, sid, "settings"); err != nil {
		return err
	}
	if _, err := c.call([]string{"mark", sid, "conf-share-start", "--json"}, withTimeout(30*time.Second)); err != nil {
		return err
	}
	time.Sleep(1200 * time.Millisecond)
	if _, err := c.call([]string{"scroll", sid, "down", "0.5", "--json"}, withTimeout(30*time.Second)); err != nil {
		return err
	}
	if _, err := c.call([]string{"mark", sid, "conf-share-end", "--json"}, withTimeout(30*time.Second)); err != nil {
		return err
	}
	if _, err := c.call([]string{"stop", sid, "--json"}, withTimeout(120*time.Second)); err != nil {
		return err
	}
	c.pool.untrack(sid)

	var found map[string]any
	deadline := time.Now().Add(5 * time.Second)
	for {
		recsRes, err := c.call([]string{"recordings", "--json"}, withTimeout(30*time.Second))
		if err != nil {
			return err
		}
		var recs []any
		switch v := recsRes.data.(type) {
		case map[string]any:
			recs, _ = v["recordings"].([]any)
		case []any:
			recs = v
		}
		for _, item := range recs {
			if m, ok := item.(map[string]any); ok && (confString(m["id"]) == sid || confString(m["sessionId"]) == sid) {
				found = m
				break
			}
		}
		if found != nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if err := c.assertTrue(found != nil, "recordings list contains finalized session recording"); err != nil {
		return err
	}
	recID = confString(found["id"])
	if err := c.assertTrue(confFloat(found["durationSec"]) > 0, "recorded session durationSec > 0"); err != nil {
		return err
	}
	if err := c.assertTrue(confBool(found["hasVideo"]), "recorded session has finalized video"); err != nil {
		return err
	}
	mc, _ := confAsInt(found["markerCount"])
	if err := c.assertTrue(mc >= 2, "recorded session has at least two markers"); err != nil {
		return err
	}
	shareRes, err := c.call([]string{"share", recID, "--from", "0", "--to", "1", "--json"}, withTimeout(180*time.Second))
	if err != nil {
		return err
	}
	sd, err := c.assertActionOK(shareRes, "share")
	if err != nil {
		return err
	}
	url := confString(sd["url"])
	if err := c.assertTrue(strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://"), fmt.Sprintf("share returns public URL (got %q)", url)); err != nil {
		return err
	}
	delRes, err := c.call([]string{"recordings", "delete", recID, "--json"}, withTimeout(30*time.Second))
	if err != nil {
		return err
	}
	if _, err := c.assertActionOK(delRes, "recordings delete cleanup"); err != nil {
		return err
	}
	deleted = true
	return nil
}

func confCaseLifecyclePrune(c *confCtx) error {
	res, err := c.call([]string{"prune", "--dry-run", "--json"}, withTimeout(120*time.Second))
	if err != nil {
		return err
	}
	data, ok := res.data.(map[string]any)
	if err := c.assertTrue(ok, "prune returns object"); err != nil {
		return err
	}
	if err := c.assertEq(confBool(data["dryRun"]), true, "prune dryRun=true"); err != nil {
		return err
	}
	cats, ok := data["categories"].([]any)
	if err := c.assertTrue(ok && len(cats) > 0, "prune reports categories"); err != nil {
		return err
	}
	for _, item := range cats {
		cat, ok := item.(map[string]any)
		if !ok {
			return confAssertFail("prune category is object")
		}
		if _, ok := confAsInt(cat["files"]); !ok {
			return confAssertFail("prune category has integer files")
		}
		if _, ok := confAsInt(cat["bytes"]); !ok {
			return confAssertFail("prune category has integer bytes")
		}
		rem, _ := confAsInt(cat["removed"])
		if err := c.assertEq(rem, 0, "prune dry-run removed=0"); err != nil {
			return err
		}
	}
	tb, ok := confAsInt(data["totalBytes"])
	if err := c.assertTrue(ok && tb >= 0, "prune totalBytes >= 0"); err != nil {
		return err
	}
	tf, ok := confAsInt(data["totalFiles"])
	return c.assertTrue(ok && tf >= 0, "prune totalFiles >= 0")
}

// ---------------------------------------------------------------------------
// FUZZ SUITE
// ---------------------------------------------------------------------------

func confCaseFuzzRandom(c *confCtx) error {
	iterations := c.runner.fuzzIterations
	if iterations <= 0 {
		return confSkip("fuzz iterations = 0 (use --suite fuzz or --fuzz N)")
	}
	rng := rand.New(rand.NewSource(c.runner.seed))
	f := false
	sid, _, err := c.pool.lease(c.bg, fmt.Sprintf("conf_fuzz_%s_%s", c.platform, confUniqueSuffix()), &f, false, "10m", 180*time.Second)
	if err != nil {
		return err
	}
	edgeStrings := []string{
		"",
		"O'Brien & Co.",
		"Café 123",
		strings.Repeat("A", 60),
		`"quoted" & <tag>`,
		"Refill ✓ 123",
	}
	actions := []string{
		"fill", "tap", "tap_coords", "scroll", "rotate", "app_switcher",
		"home", "clipboard", "device_appearance", "open", "back",
	}
	steps := make([]map[string]any, 0, iterations)
	teardownOK := false
	defer func() {
		c.details["steps"] = steps
		c.details["seed"] = c.runner.seed
		c.details["iterations"] = iterations
		c.details["invariants"] = []string{
			"valid-json-response-every-step",
			"zero-hangs-bounded-timeouts",
			"non-empty-ax-tree-after-every-step",
			"clean-session-teardown",
		}
		stopRes := c.pool.stop(context.Background(), sid, true, 90*time.Second)
		teardownOK = !stopRes.timedOut && stopRes.rc == 0
		if !teardownOK {
			c.details["teardown_error"] = fmt.Sprintf("stop rc=%d stderr=%s", stopRes.rc, confTrim(stopRes.stderr, 500))
		}
		c.details["teardown_ok"] = teardownOK
	}()

	if _, err := confOpenStock(c, sid, "browser"); err != nil {
		return err
	}
	if _, err := c.snapshot(sid, nil, true, 30*time.Second); err != nil {
		return err
	}
	for i := 0; i < iterations; i++ {
		stepStart := time.Now()
		action := ""
		if i < len(edgeStrings) {
			action = "fill"
		} else {
			action = actions[rng.Intn(len(actions))]
		}
		desc := ""
		switch action {
		case "fill":
			text := edgeStrings[rng.Intn(len(edgeStrings))]
			if i < len(edgeStrings) {
				text = edgeStrings[i]
			}
			snap, err := c.snapshot(sid, nil, true, 30*time.Second)
			if err != nil {
				return err
			}
			field := confFindEditable(snap)
			if field == nil {
				_, _ = confOpenStock(c, sid, "browser")
				for j := 0; j < 4 && field == nil; j++ {
					snap, _ = c.snapshot(sid, nil, false, 30*time.Second)
					field = confFindEditable(snap)
					if field == nil {
						time.Sleep(400 * time.Millisecond)
					}
				}
			}
			if field == nil {
				_, _ = confOpenStock(c, sid, "settings")
				snap, _ = c.snapshot(sid, nil, false, 30*time.Second)
				field = confFindEditable(snap)
			}
			if field == nil {
				return confAssertFail("fuzz fill could not locate an editable stock field")
			}
			res, err := c.call([]string{"fill", sid, confString(field["ref"]), text, "--settle", "--json"}, withTimeout(30*time.Second))
			if err != nil {
				return err
			}
			data, err := c.assertActionOK(res, "fuzz fill")
			if err != nil {
				return err
			}
			if err := c.assertTrue(confBool(data["verified"]), fmt.Sprintf("fuzz fill verified=true (#%d)", i)); err != nil {
				return err
			}
			desc = fmt.Sprintf("fill(%q)", text)
		case "tap":
			snap, err := c.snapshot(sid, nil, true, 30*time.Second)
			if err != nil {
				return err
			}
			var els []map[string]any
			for _, el := range confElements(snap) {
				role := strings.ToLower(confString(el["role"]))
				if confString(el["ref"]) != "" && role != "" && role != "application" {
					els = append(els, el)
				}
			}
			if len(els) == 0 {
				return confAssertFail("fuzz tap had no snapshot refs")
			}
			el := els[rng.Intn(len(els))]
			res, err := c.call([]string{"tap", sid, confString(el["ref"]), "--json"}, withTimeout(30*time.Second))
			if err != nil {
				return err
			}
			if _, err := c.assertActionOK(res, "fuzz tap"); err != nil {
				return err
			}
			desc = fmt.Sprintf("tap(%s)", confString(el["ref"]))
		case "tap_coords":
			x := math.Round((0.15+rng.Float64()*0.7)*1000) / 1000
			y := math.Round((0.2+rng.Float64()*0.6)*1000) / 1000
			res, err := c.call([]string{"tap", sid, fmt.Sprintf("%.3f", x), fmt.Sprintf("%.3f", y), "--json"}, withTimeout(30*time.Second))
			if err != nil {
				return err
			}
			if _, err := c.assertActionOK(res, "fuzz tap coords"); err != nil {
				return err
			}
			desc = fmt.Sprintf("tap_coords(%.3f,%.3f)", x, y)
		case "scroll":
			dirs := []string{"down", "up", "left", "right", "top", "bottom", "refresh"}
			dir := dirs[rng.Intn(len(dirs))]
			amt := math.Round((0.2+rng.Float64()*0.5)*100) / 100
			res, err := c.call([]string{"scroll", sid, dir, fmt.Sprintf("%.2f", amt), "--json"}, withTimeout(30*time.Second))
			if err != nil {
				return err
			}
			if _, err := c.assertActionOK(res, "fuzz scroll"); err != nil {
				return err
			}
			desc = fmt.Sprintf("scroll(%s,%.2f)", dir, amt)
		case "rotate":
			orients := []string{"landscapeLeft", "portrait", "landscapeRight", "portraitUpsideDown"}
			o := orients[rng.Intn(len(orients))]
			res, err := c.call([]string{"device", "rotate", sid, o, "--json"}, withTimeout(30*time.Second))
			if err != nil {
				return err
			}
			if _, err := c.assertActionOK(res, "fuzz rotate"); err != nil {
				return err
			}
			desc = fmt.Sprintf("rotate(%s)", o)
		case "app_switcher":
			res, err := c.call([]string{"button", sid, "app_switcher", "--json"}, withTimeout(30*time.Second))
			if err != nil {
				return err
			}
			if _, err := c.assertActionOK(res, "fuzz app_switcher"); err != nil {
				return err
			}
			desc = "button(app_switcher)"
		case "home":
			res, err := c.call([]string{"home", sid, "--json"}, withTimeout(30*time.Second))
			if err != nil {
				return err
			}
			if _, err := c.assertActionOK(res, "fuzz home"); err != nil {
				return err
			}
			desc = "home()"
		case "clipboard":
			text := edgeStrings[rng.Intn(len(edgeStrings))]
			if text == "" {
				text = "clip-" + confUniqueSuffix()
			}
			resSet, err := c.call([]string{"clipboard", sid, "set", text, "--json"}, withTimeout(30*time.Second))
			if err != nil {
				return err
			}
			if _, err := c.assertActionOK(resSet, "fuzz clipboard set"); err != nil {
				return err
			}
			resGet, err := c.call([]string{"clipboard", sid, "get", "--json"}, withTimeout(30*time.Second))
			if err != nil {
				return err
			}
			gd, ok := resGet.data.(map[string]any)
			if err := c.assertTrue(ok, fmt.Sprintf("fuzz clipboard get object (#%d)", i)); err != nil {
				return err
			}
			if err := c.assertEq(confString(gd["text"]), text, fmt.Sprintf("fuzz clipboard round-trip exact (#%d)", i)); err != nil {
				return err
			}
			desc = fmt.Sprintf("clipboard(%q)", text)
		case "device_appearance":
			modes := []string{"dark", "light"}
			mode := modes[rng.Intn(len(modes))]
			res, err := c.call([]string{"device", sid, "--appearance", mode, "--json"}, withTimeout(30*time.Second))
			if err != nil {
				return err
			}
			data, err := c.assertActionOK(res, "fuzz device appearance")
			if err != nil {
				return err
			}
			if err := c.assertEq(confString(data["appearance"]), mode, fmt.Sprintf("fuzz appearance %s confirmed (#%d)", mode, i)); err != nil {
				return err
			}
			desc = fmt.Sprintf("device(--appearance %s)", mode)
		case "open":
			keys := []string{"settings", "browser", "contacts"}
			app := confStockApps[c.platform][keys[rng.Intn(len(keys))]][0]
			res, err := c.call([]string{"open", sid, app, "--json"})
			if err != nil {
				return err
			}
			if _, err := c.assertActionOK(res, "fuzz open"); err != nil {
				return err
			}
			desc = fmt.Sprintf("open(%s)", app)
		default:
			res, err := c.call([]string{"back", sid, "--json"}, withTimeout(30*time.Second))
			if err != nil {
				return err
			}
			if _, err := c.assertActionOK(res, "fuzz back"); err != nil {
				return err
			}
			desc = "back()"
		}
		snapAfter, err := c.snapshot(sid, nil, true, 30*time.Second)
		if err != nil {
			return err
		}
		elCount := len(confElements(snapAfter))
		if err := c.assertTrue(elCount > 0, fmt.Sprintf("fuzz step #%d left non-empty AX tree", i)); err != nil {
			return err
		}
		elapsed := math.Round(float64(time.Since(stepStart).Microseconds())/100.0) / 10.0
		steps = append(steps, map[string]any{
			"index":       i,
			"action":      action,
			"description": desc,
			"elapsedMs":   elapsed,
			"elements":    elCount,
			"ok":          true,
		})
	}
	return nil
}

// ---------------------------------------------------------------------------
// Suite execution & reporting
// ---------------------------------------------------------------------------

type confCaseRow struct {
	ID           string         `json:"id"`
	Suite        string         `json:"suite"`
	Command      string         `json:"command"`
	Covers       []string       `json:"covers"`
	Platform     string         `json:"platform"`
	Status       string         `json:"status"`
	LatencyMs    *float64       `json:"latency_ms"`
	WallMs       float64        `json:"wall_ms"`
	BudgetMs     int            `json:"budget_ms"`
	LatencyWarn  bool           `json:"latency_warn"`
	Description  string         `json:"description"`
	Assertions   []string       `json:"assertions"`
	Details      map[string]any `json:"details"`
	Error        string         `json:"error"`
	SkipReason   string         `json:"skip_reason"`
}

func confSuiteSelected(spec confCaseSpec, suite string, fuzz int) bool {
	if suite == "all" {
		if spec.suite == "fuzz" {
			return fuzz > 0
		}
		return true
	}
	if suite == "fuzz" {
		return spec.suite == "fuzz"
	}
	return spec.suite == suite || (fuzz > 0 && spec.suite == "fuzz")
}

var confIsolatedLifecycleCases = map[string]bool{
	"lifecycle.lease_persist":    true,
	"lifecycle.state":            true,
	"lifecycle.recordings_share": true,
}

type confIndexedCase struct {
	index int
	spec  confCaseSpec
}

// partitionConfCases splits selected conformance cases into Lane A (shared session)
// and Lane B (isolated lifecycle cases that lease their own devices). When parallel
// is false, or when only lifecycle or only non-lifecycle cases are selected, all
// cases stay in Lane A.
func partitionConfCases(cases []confCaseSpec, suite string, fuzz int, parallel bool) (laneA, laneB []confIndexedCase) {
	selected := make([]confIndexedCase, 0, len(cases))
	for _, spec := range cases {
		if !confSuiteSelected(spec, suite, fuzz) {
			continue
		}
		selected = append(selected, confIndexedCase{index: len(selected), spec: spec})
	}
	if !parallel {
		return selected, nil
	}

	hasLifecycle := false
	hasNonLifecycle := false
	for _, item := range selected {
		if item.spec.suite == "lifecycle" {
			hasLifecycle = true
		} else {
			hasNonLifecycle = true
		}
	}
	if !hasLifecycle || !hasNonLifecycle {
		return selected, nil
	}

	for _, item := range selected {
		if item.spec.suite == "lifecycle" && confIsolatedLifecycleCases[item.spec.id] {
			laneB = append(laneB, item)
		} else {
			laneA = append(laneA, item)
		}
	}
	return laneA, laneB
}

func runConfLanes(
	bg context.Context,
	laneA, laneB []confIndexedCase,
	parallel bool,
	execFn func(item confIndexedCase, isLaneB bool) confCaseRow,
	onLaneDone func(isLaneB bool),
) []confCaseRow {
	results := make([]confCaseRow, len(laneA)+len(laneB))
	runLane := func(lane []confIndexedCase, isLaneB bool) {
		for _, item := range lane {
			if bg.Err() != nil {
				break
			}
			results[item.index] = execFn(item, isLaneB)
		}
		if onLaneDone != nil {
			onLaneDone(isLaneB)
		}
	}

	if parallel && len(laneB) > 0 {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			runLane(laneA, false)
		}()
		go func() {
			defer wg.Done()
			runLane(laneB, true)
		}()
		wg.Wait()
	} else {
		runLane(laneA, false)
		if len(laneB) > 0 {
			runLane(laneB, true)
		}
	}
	return results
}

func runConformanceSuite(root string, opts confOptions, stdout, stderr io.Writer) int {
	runner, err := newConfRunner(root, opts, stderr)
	if err != nil {
		fmt.Fprintln(stderr, formatCmdError("conformance", err))
		return exitFail
	}
	defer runner.cleanup()

	bg, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	platforms := []string{opts.platform}
	if opts.platform == "all" {
		platforms = []string{"ios", "android"}
	}

	var stderrMu sync.Mutex
	printRow := func(row confCaseRow) {
		stderrMu.Lock()
		printConfProgressRow(stderr, row)
		stderrMu.Unlock()
	}

	type confPlatformResult struct {
		rows        []confCaseRow
		cleanupErrs []string
		fuzzMeta    map[string]any
		interrupted bool
	}

	platformResults := make([]confPlatformResult, len(platforms))
	runPlatform := func(idx int, platform string) {
		// When running both platforms concurrently, keep 1 lane per platform so
		// total concurrent sessions stay within the default maxSessions (4) cap.
		splitLanes := opts.parallel && len(platforms) == 1
		laneA, laneB := partitionConfCases(conformanceCases, opts.suite, opts.fuzz, splitLanes)
		poolA := newConfPool(runner, platform)
		var poolB *confPool
		if len(laneB) > 0 {
			poolB = newConfPool(runner, platform)
		}

		var fuzzMu sync.Mutex
		var fuzzMeta map[string]any
		var errsA, errsB []string

		results := runConfLanes(
			bg,
			laneA,
			laneB,
			splitLanes,
			func(item confIndexedCase, isLaneB bool) confCaseRow {
				pool := poolA
				if isLaneB {
					pool = poolB
				}
				row := executeConfCase(bg, item.spec, platform, runner, pool)
				if item.spec.suite == "fuzz" {
					fuzzMu.Lock()
					fuzzMeta = map[string]any{
						"seed":        opts.seed,
						"iterations":  runner.fuzzIterations,
						"invariants":  row.Details["invariants"],
						"steps":       row.Details["steps"],
						"teardown_ok": row.Details["teardown_ok"],
					}
					fuzzMu.Unlock()
				}
				printRow(row)
				return row
			},
			func(isLaneB bool) {
				if isLaneB {
					if poolB != nil {
						errsB = poolB.cleanup()
					}
				} else {
					errsA = poolA.cleanup()
				}
			},
		)

		filtered := make([]confCaseRow, 0, len(results))
		for _, r := range results {
			if r.ID != "" {
				filtered = append(filtered, r)
			}
		}
		cleanupErrs := make([]string, 0, len(errsA)+len(errsB))
		cleanupErrs = append(cleanupErrs, errsA...)
		cleanupErrs = append(cleanupErrs, errsB...)

		platformResults[idx] = confPlatformResult{
			rows:        filtered,
			cleanupErrs: cleanupErrs,
			fuzzMeta:    fuzzMeta,
			interrupted: bg.Err() != nil,
		}
	}

	if opts.parallel && len(platforms) > 1 {
		var wg sync.WaitGroup
		for i, platform := range platforms {
			wg.Add(1)
			go func(idx int, plat string) {
				defer wg.Done()
				runPlatform(idx, plat)
			}(i, platform)
		}
		wg.Wait()
	} else {
		for i, platform := range platforms {
			runPlatform(i, platform)
			if platformResults[i].interrupted {
				break
			}
		}
	}

	var rows []confCaseRow
	var cleanupErrs []string
	var fuzzMeta map[string]any
	interrupted := false
	for _, res := range platformResults {
		rows = append(rows, res.rows...)
		cleanupErrs = append(cleanupErrs, res.cleanupErrs...)
		if res.fuzzMeta != nil {
			fuzzMeta = res.fuzzMeta
		}
		if res.interrupted {
			interrupted = true
		}
	}

	if interrupted {
		fmt.Fprintln(stderr, "\nInterrupted; leased sessions were cleaned up where possible.")
		return 130
	}

	passed, failed, skipped, warns := 0, 0, 0, 0
	for _, r := range rows {
		switch r.Status {
		case "pass":
			passed++
		case "fail":
			failed++
		case "skip":
			skipped++
		}
		if r.LatencyWarn {
			warns++
		}
	}

	if fuzzMeta == nil {
		fuzzMeta = map[string]any{"seed": opts.seed, "iterations": 0}
	}

	report := map[string]any{
		"schema":        1,
		"generatedAt":   time.Now().UTC().Format(time.RFC3339),
		"moteUrl":       runner.moteURL,
		"moteBin":       runner.moteBin,
		"platformFlag":  opts.platform,
		"suite":         opts.suite,
		"parallel":      opts.parallel,
		"strictLatency": runner.strictLatency,
		"fuzz":          fuzzMeta,
		"summary": map[string]any{
			"total":           len(rows),
			"passed":          passed,
			"failed":          failed,
			"skipped":         skipped,
			"latencyWarnings": warns,
			"cleanupErrors":   cleanupErrs,
		},
		"cases": rows,
	}

	if opts.outPath != "" {
		if err := os.MkdirAll(filepath.Dir(opts.outPath), 0o755); err != nil {
			fmt.Fprintln(stderr, formatCmdError("conformance", err))
			return exitFail
		}
		encoded, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			fmt.Fprintln(stderr, formatCmdError("conformance", err))
			return exitFail
		}
		if err := os.WriteFile(opts.outPath, append(encoded, '\n'), 0o644); err != nil {
			fmt.Fprintln(stderr, formatCmdError("conformance", err))
			return exitFail
		}
	}

	if opts.asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		_ = enc.Encode(report)
	} else {
		fmt.Fprintln(stdout)
		fmt.Fprintln(stdout, renderConfMarkdownTable(rows))
		fmt.Fprintln(stdout)
		fmt.Fprintf(stdout, "Summary: %d passed, %d failed, %d skipped, %d latency warning(s)\n", passed, failed, skipped, warns)
		if len(cleanupErrs) > 0 {
			fmt.Fprintln(stdout, "Cleanup errors:")
			for _, e := range cleanupErrs {
				fmt.Fprintf(stdout, "  - %s\n", e)
			}
		}
	}

	if failed > 0 || len(cleanupErrs) > 0 {
		return exitFail
	}
	return exitOK
}

func executeConfCase(bg context.Context, spec confCaseSpec, platform string, runner *confRunner, pool *confPool) confCaseRow {
	c := newConfCtx(bg, runner, pool, platform)
	start := time.Now()
	status := "pass"
	errMsg := ""
	skipReason := ""

	if !spec.supportsPlatform(platform) {
		status = "skip"
		skipReason = fmt.Sprintf("platform-specific case (supported: %s)", strings.Join(spec.platforms, ", "))
	} else {
		err := spec.run(c)
		if err != nil {
			var skipErr confSkipError
			if errors.As(err, &skipErr) {
				status = "skip"
				skipReason = skipErr.reason
			} else {
				status = "fail"
				errMsg = err.Error()
			}
		}
	}

	wallMs := math.Round(float64(time.Since(start).Microseconds())/100.0) / 10.0
	lat := c.latencyFor(spec.command, spec.coversList())
	if lat != nil {
		rounded := math.Round(*lat*10) / 10
		lat = &rounded
	}
	latWarn := false
	if status == "pass" && lat != nil && spec.budgetMs > 0 && *lat > float64(spec.budgetMs) {
		latWarn = true
		if runner.strictLatency {
			status = "fail"
			errMsg = fmt.Sprintf("strict latency: %.1fms > budget %dms", *lat, spec.budgetMs)
		}
	}

	return confCaseRow{
		ID:          spec.id,
		Suite:       spec.suite,
		Command:     spec.command,
		Covers:      spec.coversList(),
		Platform:    platform,
		Status:      status,
		LatencyMs:   lat,
		WallMs:      wallMs,
		BudgetMs:    spec.budgetMs,
		LatencyWarn: latWarn,
		Description: spec.description,
		Assertions:  c.assertions,
		Details:     c.details,
		Error:       errMsg,
		SkipReason:  skipReason,
	}
}

func printConfProgressRow(w io.Writer, r confCaseRow) {
	mark := map[string]string{"pass": "PASS", "fail": "FAIL", "skip": "SKIP"}[r.Status]
	lat := "-"
	if r.LatencyMs != nil {
		lat = fmt.Sprintf("%.0fms", *r.LatencyMs)
	}
	note := ""
	switch {
	case r.Status == "fail":
		note = confTrim(r.Error, 120)
	case r.Status == "skip":
		note = confTrim(r.SkipReason, 120)
	case r.LatencyWarn:
		note = fmt.Sprintf("latency budget %dms", r.BudgetMs)
	}
	fmt.Fprintf(w, "[%s] %-7s %-9s %-14s %-32s %8s %s\n", mark, r.Platform, r.Suite, r.Command, r.ID, lat, note)
}

func renderConfMarkdownTable(rows []confCaseRow) string {
	var b strings.Builder
	b.WriteString("| Command | Case | Platform | Status | Latency | Budget | Notes |\n")
	b.WriteString("|---|---|---|---|---:|---:|---|\n")
	for _, r := range rows {
		lat := "-"
		if r.LatencyMs != nil {
			lat = fmt.Sprintf("%.0fms", *r.LatencyMs)
		}
		notes := ""
		switch {
		case r.Status == "fail":
			notes = r.Error
		case r.Status == "skip":
			notes = r.SkipReason
		case r.LatencyWarn:
			notes = fmt.Sprintf("over budget (%.0fms > %dms)", *r.LatencyMs, r.BudgetMs)
		}
		notes = strings.ReplaceAll(notes, "|", `\|`)
		notes = strings.ReplaceAll(notes, "\n", " ")
		if len(notes) > 180 {
			notes = notes[:180]
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %dms | %s |\n",
			r.Command, r.ID, r.Platform, r.Status, lat, r.BudgetMs, notes)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// ---------------------------------------------------------------------------
// Small value helpers
// ---------------------------------------------------------------------------

func confTrim(s string, limit int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", `\n`))
	if len(s) > limit {
		return s[:limit] + "..."
	}
	return s
}

func confString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func confBool(v any) bool {
	b, ok := v.(bool)
	return ok && b
}

func confAsFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

func confFloat(v any) float64 {
	f, _ := confAsFloat(v)
	return f
}

func confAsInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), n == math.Trunc(n)
	default:
		return 0, false
	}
}

func confLen(v any) int {
	if arr, ok := v.([]any); ok {
		return len(arr)
	}
	return 0
}
