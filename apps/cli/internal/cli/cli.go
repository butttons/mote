package cli

import (
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"github.com/butttons/mote/apps/cli/internal/telemetry"
)

var cliVersion = "0.1.3"

const usageText = `mote — self-hosted iOS Simulator & Android Emulator farm (Go CLI)

Quickstart:
  1. mote lease --platform ios --name demo --json
  2. export MOTE_SESSION=<sessionId>   # optional default session
  3. mote snapshot && mote tap "Continue" && mote wait idle

Usage:
Session:
  mote lease --platform <ios|android> [--device <name|id>] [--runtime <version>] [--host <name|url>] [--name <session>] [--idle <10m|30m|1h|off>] [--idle-timeout-sec <n>]
             [--record | --no-record] [--persist | --no-persist] [--no-pool] [--auto-dismiss-alerts | --no-auto-dismiss-alerts] [--auto-screenshots off|on-error|on-action] [--agent <name>] [--git-commit <sha>] [--git-branch <branch>] [--url <url>]
             [-q | --quiet] [--json] [--format toon|json|human]
  mote ensure <sessionId> [--app <bundleId|packageId>] [--profile <easProfile>] [--url <buildUrl>] [--force] [--cwd <dir>] [--json]
  mote dev [sessionId] [--hot] [--project <path>] [--workspace <path>] [--scheme <name>] [--derived-data <dir>] [--once] [--host <name|url>] [--json]
  mote install [sessionId] <path-or-app-bundle> [--launch] [--json]
  mote file push <sessionId> <localPath> [--json]
  mote open <sessionId> <app-or-url> [--force-stop] [--auto-dismiss-alerts] [--json]
  mote forward [sessionId] <port...> [--host <name|url>] [--auto-port] [--json]
  mote stop|close|detach <sessionId> [--forget] [--json]
  mote status|ls [--host <name|url>] [--json] [--format toon|json|human]
  mote attach [deviceId] [--platform ios|android] [--host <name|url>] [--record | --no-record] [--auto-screenshots off|on-error|on-action] [-q] [--json]
  mote activity <sessionId> [--limit N] [--actor human|agent] [--json] [--format toon|json|human]
  mote logs [sessionId] [--lines N] [--app <pkg>] [--tag <tag>] [--grep <substr>] [--json]
  mote apps [sessionId] [--json]
  mote vitals [sessionId] [--json]
  mote dismiss-alert [sessionId] [--json]

UI Loop:
  mote snapshot <sessionId> [--role <r>] [--text-contains <t>] [--id <id>] [--max-nodes N] [--in-viewport] [--json] [--format toon|json|human]
  mote tap|press|click <sessionId> <@ref | selector | x y> [--settle] [--json]
  mote fill <sessionId> <@ref | selector> <text> [--settle] [--json]
  mote scroll <sessionId> <up|down|left|right|top|bottom|refresh> [amount] [--settle] [--json]
  mote swipe <sessionId> <x1> <y1> <x2> <y2> [durationMs] [--settle] [--json]
  mote longpress <sessionId> <@ref | selector | x y> [durationMs] [--settle] [--json]
  mote pinch [sessionId] [@ref | x y] [--scale 2] [--duration ms] [--json]
  mote edge-swipe [sessionId] <left|right|top|bottom> [--duration ms] [--json]
  mote button [sessionId] <home|back|app_switcher|rotate> [--settle] [--json]
  mote type <sessionId> <text> [--settle] [--json]
  mote back <sessionId> [--settle] [--json]
  mote home <sessionId> [--settle] [--json]
  mote wait <sessionId> <idle | text "..." | absent "..." | selector> [--timeout <ms>] [--exact] [--json]
  mote find <sessionId> <selector-or-text | text|role|label|id|value "<query>"> [exists] [--exists] [--exact] [--json] [--format toon|json|human]
  mote diff <sessionId> [--json]
  mote diff --visual <before.png> <after.png> [--out <diff.png>] [--mask-status-bar] [--threshold <0-255>] [--json]
  mote batch <sessionId> [<actions-json> | --file <path> | --json-actions <json> | --stdin] [--continue-on-error] [--no-snapshot-on-error] [--json] [--format toon|json|human]
  mote screenshot <sessionId> [--out|-o <file>] [--window [--long-press <nx> <ny> <ms> [--settle <ms>]]] [--json]

Device & Recordings:
  mote device clipboard [sessionId] <get | set <text>> [--json]
  mote device location [sessionId] <lat> <lng> [--json]
  mote device lock [sessionId] [--settle] [--json]
  mote device unlock [sessionId] [--settle] [--json]
  mote device appearance [sessionId] dark|light [--json]
  mote device biometric [sessionId] match|fail [--json]
  mote device clear-data [sessionId] <app> [--json]
  mote device push [sessionId] <payload.json> [--bundle <bundleId>] [--json]
  mote device [sessionId] [--appearance light|dark] [--text-size <size>] [--increase-contrast on|off] [--reduce-motion on|off] [--location <lat,lon>|clear] [--json]
  mote web eval [sessionId] <expression> [--json]
  mote state save|restore [sessionId] <name> <app> [--launch] [--json]
  mote state list [--json] [--format toon|json|human]
  mote state delete <name> [--json]
  mote recordings [list] [--json] [--format toon|json|human]
  mote recordings delete <id> [--video-only] [--json]
  mote recordings prune [--older-than-days N] [--json]
  mote inspect <recordingId> [--errors] [--logs] [--lines <n>] [--json] [--format toon|json|human]
  mote share <recordingId> [--from|--start <ts>] [--to|--end <ts>] [--json]

Host & Admin:
  mote host init [--port <port>] [--url <public-url>] [--install-launchd]
  mote host start [--port <port>] [--host <host>] [--tunnel [cloudflared|ngrok|tailscale|tailscale-funnel]]
  mote host pair [--url <public-url>] [--name <name>] [--show-token] [--json]
  mote host add <url> [--token <token>] [--name <name>]
  mote host list
  mote host recover [--force] [--reset-sim-service] [--json]
  mote host restart [--json]
  mote template list [--host <name|url>] [--json]
  mote template promote <sessionId> [--no-recycle] [--host <name|url>] [--json]
  mote template reset --device <name|id> [--runtime <ver>] [--no-recycle] [--host <name|url>] [--json]
  mote pool recycle [--device <name|id>] [--runtime <ver>] [--host <name|url>] [--json]
  mote prune [--dry-run] [--builds] [--native] [--states] [--older-than <7d>] [--all] [--host <name|url>] [--json]
  mote daemon|up [--port <port>] [--host <host>] [--token <token>]
  mote doctor [--fix] [--json] [--format toon|json|human]
  mote mcp [--no-ws]
  mote guide [topic | list | --list]   (alias: skill)
  mote telemetry [status|on|off]
  mote update|upgrade|self-update [--check] [--version <vX.Y.Z>] [--force] [--json]
  mote --version
  mote --help

Default session:
  <sessionId> is optional on session commands (snapshot, tap, longpress, fill, type,
  swipe, scroll, open, screenshot, wait, find, back, home, lock, unlock, stop/detach,
  batch, diff, activity). Omit it to use MOTE_SESSION or auto-pick the single active session.

Selector grammar:
  Plain strings ("Continue", "Email Address") match text/label/id fuzzily without prefixes
  @e4 matches a snapshot ref; id=email role=AXButton label="Sign in" text="Email" match explicitly
  0.5 0.36 matches normalized coordinates (tap/longpress)

Exit codes:
  0 ok · 1 general/validation error · 2 selector/element not found · 3 timeout · 4 host/auth unreachable

Output defaults to compact TOON on non-TTY stdout and for structured commands;
use --format human or --human for the human layout, or --json / --format json for JSON.

Batch actions are a JSON array of action objects executed by POST /api/sessions/:id/batch:
  [{"type":"tap","ref":"@e1"},{"type":"wait","text":"Email"},{"type":"snapshot"}]

Examples:
  mote tap "Continue" --settle
  mote fill "Email" "you@example.com"
  mote wait idle --timeout 5000
  mote batch '[{"type":"tap","selector":"Continue"},{"type":"wait","idle":true}]'
  mote push push.json --bundle com.example.app

Environment:
  MOTE_SESSION      Default session ID for commands that omit <sessionId>
  MOTE_HOSTS        Comma-separated host URLs (overrides ~/.config/mote/hosts.json)
  MOTE_URL          Single daemon base URL (default: http://127.0.0.1:6080)
  MOTE_AUTH_TOKEN   Bearer token for hosts without one configured
  MOTE_VIEW_URL     Viewer base URL used when printing session links
  MOTE_CONFIG_DIR   Config directory (default: ~/.config/mote)
  MOTE_RECORDINGS_DIR Recordings directory for local inspect fallback (default: ~/.local/share/mote/recordings)
  MOTE_STATE_DIR    App state snapshot directory on the host daemon (default: ~/.mote/states)
  MOTE_NO_TELEMETRY Disable anonymous usage telemetry (or set DO_NOT_TRACK=1)
`

func fail(w io.Writer, format string, args ...any) int {
	fmt.Fprintf(w, "Error: "+format+"\n", args...)
	return 1
}

func run(argv []string, getenv func(string) string, stdout, stderr io.Writer) int {
	args := parseArgs(argv)
	if args.boolFlag("version") && (len(args.Positionals) == 0 || !isUpdateCommand(args.Positionals[0])) {
		fmt.Fprintln(stdout, cliVersion)
		return 0
	}
	if len(args.Positionals) == 0 {
		fmt.Fprint(stdout, usageText)
		return 0
	}
	command := args.Positionals[0]
	if args.boolFlag("help") {
		fmt.Fprint(stdout, commandHelpText(command))
		return 0
	}
	rest := args.Positionals[1:]
	switch command {
	case "doctor":
		return runDoctor(args, getenv, stdout, stderr)
	case "status", "ls":
		return runStatus(args, getenv, stdout, stderr)
	case "recordings":
		return runRecordings(withPositionals(args, rest), getenv, stdout, stderr)
	case "lease":
		return runLease(args, getenv, stdout, stderr)
	case "ensure":
		return runEnsure(withPositionals(args, rest), getenv, stdout, stderr)
	case "dev":
		return runDev(withPositionals(args, rest), getenv, stdout, stderr)
	case "install":
		return runInstall(withPositionals(args, rest), getenv, stdout, stderr)
	case "file":
		return runFile(withPositionals(args, rest), getenv, stdout, stderr)
	case "forward":
		return runForward(withPositionals(args, rest), getenv, stdout, stderr)
	case "stop", "close", "detach":
		return runStop(withPositionals(args, rest), getenv, stdout, stderr)
	case "screenshot":
		return runScreenshot(withPositionals(args, rest), getenv, stdout, stderr)
	case "snapshot":
		return runSnapshot(withPositionals(args, rest), getenv, stdout, stderr)
	case "diff":
		return runDiff(withPositionals(args, rest), getenv, stdout, stderr)
	case "share":
		return runShare(withPositionals(args, rest), getenv, stdout, stderr)
	case "inspect":
		return runInspect(withPositionals(args, rest), getenv, stdout, stderr)
	case "open":
		return runOpen(withPositionals(args, rest), getenv, stdout, stderr)
	case "tap", "press", "click":
		return runTap(withPositionals(args, rest), getenv, stdout, stderr)
	case "state":
		return runState(withPositionals(args, rest), getenv, stdout, stderr)
	case "device":
		return runDevice(withPositionals(args, rest), getenv, stdout, stderr)
	case "web":
		return runWeb(withPositionals(args, rest), getenv, stdout, stderr)
	case "guide", "skill":
		return runSkill(withPositionals(args, rest), stdout, stderr)
	case "telemetry":
		return runTelemetry(rest, getenv, stdout, stderr)
	case "update", "upgrade", "self-update":
		return runUpdate(withPositionals(args, rest), getenv, stdout, stderr)
	case "longpress":
		return runLongPress(withPositionals(args, rest), getenv, stdout, stderr)
	case "scroll":
		return runScroll(withPositionals(args, rest), getenv, stdout, stderr)
	case "swipe":
		return runSwipe(withPositionals(args, rest), getenv, stdout, stderr)
	case "fill":
		return runFill(withPositionals(args, rest), getenv, stdout, stderr)
	case "type":
		return runType(withPositionals(args, rest), getenv, stdout, stderr)
	case "prune":
		return runPrune(withPositionals(args, rest), getenv, stdout, stderr)
	case "template":
		return runTemplate(withPositionals(args, rest), getenv, stdout, stderr)
	case "pool":
		return runPool(withPositionals(args, rest), getenv, stdout, stderr)
	case "logs":
		return runSessionGet("logs", "/logs", withPositionals(args, rest), getenv, stdout, stderr)
	case "apps":
		return runSessionGet("apps", "/apps", withPositionals(args, rest), getenv, stdout, stderr)
	case "vitals":
		return runSessionGet("vitals", "/vitals", withPositionals(args, rest), getenv, stdout, stderr)
	case "dismiss-alert":
		return runDismissAlert(withPositionals(args, rest), getenv, stdout, stderr)
	case "pinch":
		return runGesture("pinch", withPositionals(args, rest), getenv, stdout, stderr)
	case "edge-swipe":
		return runGesture("edge-swipe", withPositionals(args, rest), getenv, stdout, stderr)
	case "button":
		return runButton(withPositionals(args, rest), getenv, stdout, stderr)
	case "back":
		return runDeviceButton("back", withPositionals(args, rest), getenv, stdout, stderr)
	case "home":
		return runDeviceButton("home", withPositionals(args, rest), getenv, stdout, stderr)
	case "lock":
		return runLock(withPositionals(args, rest), getenv, stdout, stderr)
	case "unlock":
		return runUnlock(withPositionals(args, rest), getenv, stdout, stderr)
	case "clipboard":
		return runClipboard(withPositionals(args, rest), getenv, stdout, stderr)
	case "biometric":
		return runBiometric(withPositionals(args, rest), getenv, stdout, stderr)
	case "push":
		return runPush(withPositionals(args, rest), getenv, stdout, stderr)
	case "clear-data":
		return runClearData(withPositionals(args, rest), getenv, stdout, stderr)
	case "location":
		return runLocation(withPositionals(args, rest), getenv, stdout, stderr)
	case "appearance":
		return runAppearance(withPositionals(args, rest), getenv, stdout, stderr)
	case "wait":
		return runWait(withPositionals(args, rest), getenv, stdout, stderr)
	case "find":
		return runFind(withPositionals(args, rest), getenv, stdout, stderr)
	case "activity":
		return runActivity(withPositionals(args, rest), getenv, stdout, stderr)
	case "mark":
		return runMark(withPositionals(args, rest), getenv, stdout, stderr)
	case "batch":
		return runBatch(withPositionals(args, rest), getenv, stdout, stderr)
	case "mcp":
		return runMCPWithArgs(withPositionals(args, rest), getenv, stdout, stderr)
	case "daemon", "up":
		return runDaemon(args, getenv, stdout, stderr)
	case "attach":
		return runAttach(withPositionals(args, rest), getenv, stdout, stderr)
	case "host":
		if len(rest) == 0 {
			return fail(stderr, "host subcommand is required. Try: mote host init|start|pair|add|list|recover|restart\nRun: mote guide host-and-mcp")
		}
		subcommand := rest[0]
		subArgs := withPositionals(args, rest[1:])
		switch subcommand {
		case "init":
			return runHostInit(subArgs, getenv, stdout, stderr)
		case "start":
			return runHostStart(subArgs, getenv, stdout, stderr)
		case "pair":
			return runHostPair(subArgs, getenv, stdout, stderr)
		case "add":
			return runHostAdd(subArgs, getenv, stdout, stderr)
		case "list":
			return runHostList(getenv, stdout, stderr)
		case "recover":
			return runHostRecover(subArgs, getenv, stdout, stderr)
		case "restart":
			return runHostRestart(subArgs, getenv, stdout, stderr)
		default:
			return fail(stderr, "unknown host subcommand %q. Try: mote host init|start|pair|add|list|recover|restart\nRun: mote guide host-and-mcp", subcommand)
		}
	default:
		fmt.Fprintf(stderr, "Error: unknown command %q.\nRun: mote guide list\n\n%s\n", command, usageText)
		return 1
	}
}

func runTelemetry(rest []string, getenv func(string) string, stdout, stderr io.Writer) int {
	subcommand := "status"
	if len(rest) > 0 {
		subcommand = rest[0]
	}
	switch subcommand {
	case "status":
		enabled, reason := telemetry.Status(getenv)
		if enabled {
			fmt.Fprintln(stdout, "Telemetry: enabled")
		} else if reason != "" {
			fmt.Fprintf(stdout, "Telemetry: disabled (%s)\n", reason)
		} else {
			fmt.Fprintln(stdout, "Telemetry: disabled")
		}
		return client.ExitOK
	case "on":
		if err := telemetry.SetEnabled(getenv, true); err != nil {
			return fail(stderr, "could not save telemetry preference: %v", err)
		}
		fmt.Fprintln(stdout, "Telemetry: enabled")
		return client.ExitOK
	case "off":
		if err := telemetry.SetEnabled(getenv, false); err != nil {
			return fail(stderr, "could not save telemetry preference: %v", err)
		}
		fmt.Fprintln(stdout, "Telemetry: disabled")
		return client.ExitOK
	default:
		return fail(stderr, "unknown telemetry subcommand %q. Try: mote telemetry status|on|off\nRun: mote telemetry --help", subcommand)
	}
}

func telemetryCommandContext(argv []string) (cmd, platform string, track bool) {
	args := parseArgs(argv)
	if (args.boolFlag("version") && (len(args.Positionals) == 0 || !isUpdateCommand(args.Positionals[0]))) || args.boolFlag("help") {
		return "", "", false
	}
	if len(args.Positionals) == 0 {
		return "", "", false
	}
	cmd = args.Positionals[0]
	if cmd == "telemetry" {
		return cmd, "", false
	}
	if raw, ok := args.stringFlag("platform"); ok {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "ios":
			platform = "ios"
		case "android":
			platform = "android"
		}
	}
	return cmd, platform, true
}

func Main(argv []string) int {
	startedAt := time.Now()
	cmd, platform, track := telemetryCommandContext(argv)
	defer func() {
		if recovered := recover(); recovered != nil {
			telemetry.TrackCrash(cmd, cliVersion, recovered, debug.Stack())
			panic(recovered)
		}
	}()
	code := run(argv, os.Getenv, os.Stdout, os.Stderr)
	if track {
		telemetry.TrackCommand(cmd, platform, cliVersion, code == client.ExitOK, time.Since(startedAt).Milliseconds())
	}
	return code
}
