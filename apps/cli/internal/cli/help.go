package cli

import (
	"fmt"
	"strings"
)

type commandHelp struct {
	usage string
	desc  string
	flags []string
	ex    []string
}

var commandHelpEntries = map[string]commandHelp{
	"tap": {
		usage: "mote tap [sessionId] <@ref | selector | x y> [--settle] [--json]",
		desc:  "Tap an element by ref/selector or normalized coordinates. Aliases: press, click.",
		ex:    []string{`mote tap "Continue"`, `mote tap @e4`, `mote tap 0.5 0.36`, `mote tap sess_abc "Email Address" --settle`},
	},
	"press": {usage: "mote press [sessionId] <@ref | selector | x y> [--settle] [--json]", desc: "Alias for mote tap."},
	"click": {usage: "mote click [sessionId] <@ref | selector | x y> [--settle] [--json]", desc: "Alias for mote tap."},
	"longpress": {
		usage: "mote longpress [sessionId] <@ref | selector | x y> [durationMs] [--settle] [--json]",
		desc:  "Press and hold an element or normalized coordinates (default 800ms).",
		ex:    []string{`mote longpress "Message" 1200`, `mote longpress 0.5 0.5 800`},
	},
	"fill": {
		usage: "mote fill [sessionId] <@ref | selector> <text> [--settle] [--json]",
		desc:  "Tap a field, clear its contents, and type text.",
		ex:    []string{`mote fill "Email" "you@example.com"`, `mote fill @e2 hello --settle`},
	},
	"type": {
		usage: "mote type [sessionId] <text> [--settle] [--json]",
		desc:  "Type text into the currently focused field.",
		ex:    []string{`mote type "hello@example.com"`},
	},
	"snapshot": {
		usage: "mote snapshot [sessionId] [--role button] [--text-contains <text>] [--id <identifier>] [--max-nodes N] [--in-viewport] [--full] [--json] [--format toon|json|human]",
		desc:  "Capture the live accessibility tree with @e1..@eN refs. Text/TOON output is capped at 120 elements by default; pass --full or --max-nodes N for more. JSON output includes totalElements and truncated.",
		ex:    []string{`mote snapshot`, `mote snapshot sess_abc --full`, `mote snapshot sess_abc --json`},
	},
	"wait": {
		usage: "mote wait [sessionId] <idle | text \"...\" | absent \"...\" | selector> [--timeout <ms>] [--exact] [--json]",
		desc:  "Wait for text, absence, a selector, or until the accessibility tree is idle (~300ms stable).",
		ex:    []string{`mote wait idle`, `mote wait text "Welcome" --timeout 10000`, `mote wait "Continue"`},
	},
	"find": {
		usage: "mote find [sessionId] <selector-or-text | text|role|label|id|value \"<query>\"> [exists] [--json]",
		desc:  "Search the live accessibility tree. Plain text matches label/text/id fuzzily.",
		ex:    []string{`mote find "Email" exists`, `mote find label="Sign in" --json`},
	},
	"batch": {
		usage: "mote batch [sessionId] [<actions-json> | --file <path> | --json-actions <json> | --stdin] [--continue-on-error] [--no-snapshot-on-error] [--json]",
		desc:  "Run up to 100 actions in one round trip.",
		ex:    []string{`mote batch '[{"type":"tap","selector":"Continue"},{"type":"wait","idle":true}]'`, `mote batch sess_abc --file flow.json`},
	},
	"open": {
		usage: "mote open [sessionId] <app-or-url> [--force-stop] [--auto-dismiss-alerts] [--json]",
		desc:  "Launch an app by bundle/package ID or open a deep link (--force-stop runs am force-stop before launching on Android).",
		ex:    []string{`mote open com.apple.Preferences`, `mote open com.example.app --force-stop`, `mote open myapp://home`},
	},
	"scroll": {
		usage: "mote scroll [sessionId] <up|down|left|right|top|bottom|refresh> [amount] [--settle] [--json]",
		desc:  "Semantic scroll gesture (amount 0.1..1.0, default 0.6).",
	},
	"swipe": {
		usage: "mote swipe [sessionId] <x1> <y1> <x2> <y2> [durationMs] [--settle] [--json]",
		desc:  "Swipe between coordinates (normalized 0..1 or device points).",
	},
	"screenshot": {
		usage: "mote screenshot [sessionId] [--out|-o <file>] [--image-format png|jpeg] [--quality 1-100] [--window [--long-press <nx> <ny> <ms> [--settle <ms>]]] [--json]",
		desc:  "Capture a PNG screenshot to a local file and artifact URL (--window on iOS captures the full Simulator window including Dynamic Island; --long-press <nx> <ny> <ms> holds at normalized window coordinates before capture, with optional --settle <ms> delay, default 350ms).",
		ex:    []string{`mote screenshot --window --out island.png`, `mote screenshot --window --long-press 0.5 0.05 750 --settle 400 --out island.png`},
	},
	"diff": {
		usage: "mote diff [sessionId] [--json]  |  mote diff --visual <before.png> <after.png> [--out <diff.png>] [--mask-status-bar] [--threshold <0-255>] [--json]",
		desc:  "Diff accessibility snapshots, or pixel-diff two PNG files with --visual (writes a magenta diff overlay with --out).",
		ex: []string{
			`mote diff`,
			`mote diff --visual before.png after.png --out diff.png --mask-status-bar --json`,
		},
	},
	"activity": {
		usage: "mote activity [sessionId] [--limit N] [--actor human|agent] [--json]",
		desc:  "Read session activity entries.",
	},
	"back":   {usage: "mote back [sessionId] [--settle] [--json]", desc: "Press the device back button."},
	"home":   {usage: "mote home [sessionId] [--settle] [--json]", desc: "Press the device home button."},
	"lock":   {usage: "mote lock [sessionId] [--settle] [--json]", desc: "Lock the device."},
	"unlock": {usage: "mote unlock [sessionId] [--settle] [--json]", desc: "Unlock the device."},
	"stop":   {usage: "mote stop [sessionId] [--forget] [--json]", desc: "Stop a session (add --forget to delete a persisted clone). Aliases: close, detach."},
	"close":  {usage: "mote close [sessionId] [--json]", desc: "Alias for mote stop."},
	"detach": {usage: "mote detach [sessionId] [--json]", desc: "Alias for mote stop."},
	"template": {
		usage: "mote template <list|promote|reset> [args] [--host <name|url>] [--json]",
		desc:  "Manage iOS golden templates (mote-template-<device>-<runtime>) over HTTP without SSH.",
		ex: []string{
			`mote template list`,
			`mote template promote sess_abc`,
			`mote template reset --device "iPhone 17 Pro"`,
		},
	},
	"pool": {
		usage: "mote pool recycle [--device <name|id>] [--runtime <ver>] [--host <name|url>] [--json]",
		desc:  "Drain warm simulator pool clones and trigger fresh replenishment from golden templates.",
		ex: []string{
			`mote pool recycle`,
			`mote pool recycle --device "iPhone 17 Pro"`,
		},
	},
	"clear-data": {
		usage: "mote clear-data [sessionId] <app> [--json]",
		desc:  "Clear app data (Android pm clear; iOS terminate + privacy reset + data container wipe).",
		ex:    []string{`mote clear-data com.example.app`},
	},
	"appearance": {
		usage: "mote appearance [sessionId] dark|light [--json]",
		desc:  "Set simulator appearance.",
		ex:    []string{`mote appearance dark`},
	},
	"location": {
		usage: "mote location [sessionId] <lat> <lng> [--json]",
		desc:  "Set simulated location.",
		ex:    []string{`mote location 37.7749 -122.4194`},
	},
	"push": {
		usage: "mote push [sessionId] <payload.json> [--bundle <bundleId>] [--push-type <alert|background|liveactivity>] [--json]",
		desc:  "Send a simulated push notification (iOS simulator). Note: xcrun simctl push only supports application remote push notifications; --push-type liveactivity returns LIVE_ACTIVITY_UNSUPPORTED.",
		ex:    []string{`mote push push.json`, `mote push push.json --bundle com.example.app`, `mote push push.json --push-type alert`},
	},
	"state": {
		usage: "mote state save|restore [sessionId] <name> <app> [--launch] [--json] | mote state list [--json] | mote state delete <name> [--json]",
		desc:  "Save, restore, list, or delete app data snapshots stored on the session host.",
		ex: []string{
			`mote state save checkpoint com.example.app --launch`,
			`mote state restore checkpoint com.example.app --json`,
			`mote state list --json`,
			`mote state delete checkpoint`,
		},
	},
	"prune": {
		usage: "mote prune [--dry-run] [--older-than <7d|24h>] [--all] [--builds] [--native] [--states] [--recordings] [--artifacts] [--tmp] [--orphans] [--host <name|url>] [--json]",
		desc:  "Reclaim host disk: stale temp files, expired artifacts/recordings, orphaned mote-* simulator clones and build-cache staging dirs by default. --builds/--native/--states are opt-in (use --older-than or --all). Never touches config, auth, active sessions, warm-pool devices or mote-template-* golden devices.",
		ex:    []string{`mote prune --dry-run`, `mote prune --builds --older-than 7d`, `mote prune --all --host mac-mini`},
	},
	"logs": {
		usage: "mote logs [sessionId] [--lines N] [--app <pkg>] [--tag <tag>] [--grep <substr>] [--full] [--json]",
		desc:  "Print recent device logs for a session as plain text lines (capped to the last 100 lines by default unless --lines N or --full is passed; --json returns all filtered lines).",
		ex:    []string{`mote logs sess_abc --lines 100`, `mote logs sess_abc --tag ReactNativeJS --grep Error`, `mote logs sess_abc --full`},
	},
	"apps": {
		usage: "mote apps [sessionId] [--json]",
		desc:  "List installed user apps on the session's device.",
		ex:    []string{`mote apps sess_abc`},
	},
	"vitals": {
		usage: "mote vitals [sessionId] [--json]",
		desc:  "Print per-session CPU/memory vitals samples (includes scope \"app\"/\"emulator\", cpuNote, and cpuCores).",
		ex:    []string{`mote vitals sess_abc`},
	},
	"dismiss-alert": {
		usage: "mote dismiss-alert [sessionId] [--json]",
		desc:  "Dismiss a blocking system alert (ATT, permission, notification, Open in…) now.",
		ex:    []string{`mote dismiss-alert sess_abc`},
	},
	"pinch": {
		usage: "mote pinch [sessionId] [@ref | x y] [--scale 2] [--duration ms] [--json]",
		desc:  "Two-finger pinch (iOS). Centred on a ref or normalized x y (default screen centre). --scale above 1 zooms in, below 1 zooms out.",
		ex:    []string{`mote pinch @e4 --scale 2.5`, `mote pinch 0.5 0.4 --scale 0.5`},
	},
	"edge-swipe": {
		usage: "mote edge-swipe [sessionId] <left|right|top|bottom> [--duration ms] [--json]",
		desc:  "Swipe in from a screen edge (iOS): left = back, bottom = home, top = Notification Center.",
		ex:    []string{`mote edge-swipe left`, `mote edge-swipe bottom`},
	},
	"button": {
		usage: "mote button [sessionId] <home|back|app_switcher|rotate> [--settle] [--json]",
		desc:  "Press a device button, including app switcher and rotate.",
		ex:    []string{`mote button sess_abc app_switcher`, `mote button rotate`},
	},
	"clipboard": {
		usage: "mote clipboard [sessionId] <get | set <text>> [--json]",
		desc:  "Read or write the clipboard on the active simulator/emulator.",
		ex:    []string{`mote clipboard get`, `mote clipboard set "hello world" --json`},
	},
	"biometric": {
		usage: "mote biometric [sessionId] match|fail [--json]",
		desc:  "Simulate a biometric match or failure on the active simulator/emulator.",
		ex:    []string{`mote biometric match`, `mote biometric fail --json`},
	},
	"web": {
		usage: "mote web eval [sessionId] <expression> [--json]  |  mote web console|network [sessionId] [--limit N] [--json]",
		desc:  "Inspect the active web view (iOS Safari/WKWebView via webinspectord, Android Chrome via CDP).",
		ex: []string{
			`mote web eval "document.title"`,
			`mote web eval sess_abc "location.href" --json`,
			`mote web console --limit 50`,
			`mote web network sess_abc --limit 100 --json`,
		},
	},
	"device": {
		usage: "mote device <subcommand> [options]  |  mote device [sessionId] [--appearance light|dark] [--text-size <size>] [--larger-a11y-sizes on|off] [--increase-contrast on|off] [--reduce-motion on|off] [--reduce-transparency on|off] [--show-borders on|off] [--color-filter off|grayscale|deuteranopia|protanopia|tritanopia] [--voiceover on|off] [--liquid-glass <0..1>] [--orientation <dir>] [--location <lat,lon>|clear] [--json]",
		desc:  "Control device state and apply simulator/emulator accessibility, display, and environment overrides.",
		flags: []string{
			"get [sessionId] [--json]                            Read live iOS device settings (appearance, a11y, liquid glass, orientation)",
			"rotate [sessionId] [portrait|portraitUpsideDown|landscapeLeft|landscapeRight|left|right] [--json]",
			"shake [sessionId] [--json]                          Simulate device shake (iOS)",
			"status-bar [sessionId] list|clear|override [...]    Override or clear iOS status bar (time, battery, wifi, cellular)",
			"display-info [sessionId] [--json]                   Inspect display mode, scale, refresh rate, and backlight state (iOS)",
			"clipboard [sessionId] <get | set <text>> [--json]   Read or write the device clipboard",
			"location [sessionId] <lat> <lng> [--json]           Set simulated GPS location",
			"lock [sessionId] [--settle] [--json]                Lock the device",
			"unlock [sessionId] [--settle] [--json]              Unlock the device",
			"appearance [sessionId] dark|light [--json]          Set light or dark appearance",
			"biometric [sessionId] match|fail [--json]           Simulate biometric match or failure",
			"clear-data [sessionId] <app> [--json]               Clear app data and reset privacy state",
			"push [sessionId] <payload.json> [--bundle <id>] [--push-type <type>]  Send a simulated push notification (iOS)",
			"container ls [sessionId] <app> [path] [--json]      List files in an app data container",
			"container read [sessionId] <app> <path> [--out f]   Read a file from an app data container",
			"container write [sessionId] <app> <path> --in f     Write a file to an app data container",
			"prefs get [sessionId] <app> [key] [--json]          Read app preferences (plist/SharedPreferences)",
			"prefs set [sessionId] <app> <key> <val> [--type t]  Write an app preference",
			"prefs delete [sessionId] <app> <key> [--json]       Delete an app preference",
			"--appearance, --text-size (xs..xxxl, ax-m..ax-xxxl), --larger-a11y-sizes, --increase-contrast, --reduce-motion, --reduce-transparency, --show-borders, --color-filter, --voiceover, --liquid-glass, --orientation, --location",
		},
		ex: []string{
			`mote device get --json`,
			`mote device rotate landscapeLeft`,
			`mote device shake`,
			`mote device status-bar override --time 9:41 --battery-level 100 --wifi-bars 3`,
			`mote device clipboard get`,
			`mote device clipboard set "hello world" --json`,
			`mote device location 37.7749 -122.4194`,
			`mote device lock`,
			`mote device appearance dark`,
			`mote device sess_abc --appearance dark --text-size ax-l --reduce-motion on --show-borders on --color-filter grayscale`,
		},
	},
	"lease": {
		usage: "mote lease --platform <ios|android> [--device <name|id>] [--runtime <version>] [--host <name|url>] [--name <session>] [--idle <10m|30m|1h|off>] [--record|--no-record] [--persist|--no-persist] [--no-pool] [--auto-screenshots off|on-error|on-action] [--json]",
		desc:  "Lease a simulator session on the least-loaded healthy host (--persist on iOS and Android keeps the simulator/AVD clone across stop/lease for the same --name; --forget deletes it; --no-pool bypasses the warm simulator pool).",
		ex:    []string{`mote lease --platform ios --name demo --persist --record`, `mote lease --platform ios --name fresh --no-pool`},
	},
	"attach": {
		usage: "mote attach [deviceId] [--platform ios|android] [--host <name|url>] [--record | --no-record] [--auto-screenshots off|on-error|on-action] [-q] [--json]",
		desc:  "Attach to an already-booted simulator or emulator.",
	},
	"dev": {
		usage: "mote dev [sessionId] [--hot] [--project <path>] [--workspace <path>] [--scheme <name>] [--derived-data <dir>] [--once] [--host <name|url>] [--json]",
		desc:  "Watch a local Xcode/iOS project, auto-matching the host simulator runtime via a temp xcconfig, building with xcodebuild, and pushing delta .app updates (or single-file Swift hot-patch dylibs with --hot).",
		flags: []string{
			"--hot                 Enable experimental single-file Swift hot reload (ABI-checked; auto-falls back to incremental xcodebuild)",
			"--project <path>      Explicit .xcodeproj path (auto-detected from cwd or mote.json if omitted)",
			"--workspace <path>    Explicit .xcworkspace path (auto-detected from cwd or mote.json if omitted)",
			"--scheme <name>       Xcode scheme name (auto-detected via xcodebuild -list -json if omitted)",
			"--derived-data <dir>  DerivedData directory (default: $TMPDIR/mote-dev-<scheme>)",
			"--once                Build and install once, then exit without watching",
			"--host <name|url>     Target a specific mote host",
			"--json                Print machine-readable JSON output",
		},
		ex: []string{
			`mote dev`,
			`mote dev --hot`,
			`mote dev sess_abc --hot --scheme MyApp --host mac-mini`,
			`mote dev --once --json`,
		},
	},
	"ensure": {
		usage: "mote ensure <sessionId> [--app <bundleId|packageId>] [--profile <easProfile>] [--url <buildUrl>] [--force] [--cwd <dir>] [--json]",
		desc:  "Install (async job polling) and launch the app described by mote.json (--url, --force, or a --profile differing from the installed build forces reinstall and reports alreadyInstalled: false, replaced: true).",
	},
	"install": {
		usage: "mote install [sessionId] <path-or-app-bundle> [--launch] [--json]",
		desc:  "Upload and install a local iOS .app directory (auto-archived as .app.tar.gz preserving symlinks and permissions), .app.tar.gz, .tgz, .zip, or Android .apk onto a session.",
		flags: []string{
			"--launch    Launch the app immediately after installing",
			"--host      Target a specific configured host",
			"--json      Emit machine-readable JSON output",
		},
		ex: []string{
			`mote install /tmp/app-derived/Build/Products/Debug-iphonesimulator/MyApp.app --launch`,
			`mote install sess_abc ./app-debug.apk --launch`,
			`mote install sess_abc ./MyApp.app.tar.gz --json`,
		},
	},
	"file": {
		usage: "mote file push <sessionId> <localPath> [--json]",
		desc:  "Push a local file into the simulator's shared Files/Downloads directory (Android /sdcard/Download; iOS Files.app 'On My iPhone' File Provider Storage).",
		ex:    []string{`mote file push sess_abc ./sample.pdf`, `mote file push sess_abc ./fixture.json --json`},
	},
	"forward": {
		usage: "mote forward [sessionId] <port...> [--host <name|url>] [--auto-port] [--json]",
		desc:  "Open a session-scoped reverse TCP tunnel so the remote device can reach 127.0.0.1:<localPort> at 127.0.0.1:<remotePort> over WebSocket (iOS shared loopback, Android adb reverse).",
		flags: []string{
			"<port...>             Port specs: <port> or <localPort>:<remotePort> (use <local>:0 for ephemeral remote port)",
			"--host <name|url>     Target a specific configured host",
			"--auto-port           Fall back to an ephemeral remote port when the requested port is in use",
			"--json                Emit machine-readable JSON ready line",
		},
		ex: []string{
			`mote forward sess_abc 8081`,
			`mote forward sess_abc 3000:3001 8081`,
			`mote forward 8081 --auto-port --json`,
		},
	},
	"recordings": {
		usage: "mote recordings [list | delete <id> [--video-only] | prune [--older-than-days N]] [--json] [--format toon|json|human]",
		desc:  "List, delete, or prune session recordings (mp4, markers.json, logs.ndjson).",
		flags: []string{
			"list [--json] [--format toon|json|human]    List session recordings (default)",
			"delete <id> [--video-only] [--json]         Delete a recording or just its video",
			"prune [--older-than-days N] [--json]        Prune old recording videos via POST /api/recordings/prune-videos",
		},
		ex: []string{
			`mote recordings`,
			`mote recordings list --json`,
			`mote recordings delete sess_abc123 --video-only`,
			`mote recordings prune --older-than-days 7`,
		},
	},
	"inspect": {
		usage: "mote inspect <recordingId> [--errors] [--logs] [--lines <n>] [--json] [--format toon|json|human]",
		desc:  "Summarize a recording timeline: duration, action count, error markers, slowest steps, and optional logs tail (--errors filters to failed markers).",
		ex:    []string{`mote inspect sess_abc123`, `mote inspect sess_abc123 --errors --json`, `mote inspect sess_abc123 --logs --lines 50`},
	},
	"mark": {
		usage: "mote mark [sessionId] <label> [--json] [--format toon|json|human]",
		desc:  "Add a labeled timeline marker to the active session recording.",
		ex:    []string{`mote mark "checkout started"`, `mote mark sess_abc "payment confirmed" --json`},
	},
	"share": {
		usage: "mote share <recordingId> [--from|--start <timestamp>] [--to|--end <timestamp>] [--json]",
		desc:  "Upload a recording (or trimmed clip range) to Mote Cloud and return a public /r/:id replay link.",
		flags: []string{
			"--from, --start <timestamp>   Inclusive start offset (e.g. 45, 12.5, 1:30, 01:02:03, 1m30s)",
			"--to, --end <timestamp>       Exclusive end offset (clamped to recording duration)",
			"--json                        Print machine-readable JSON output",
		},
		ex: []string{
			`mote share sess_abc123`,
			`mote share sess_abc123 --from 1:30 --to 2:45`,
			`mote share sess_abc123 --start 30s --end 90s --json`,
		},
	},
	"status": {usage: "mote status|ls [--host <name|url>] [--json] [--format toon|json|human]", desc: "Show hosts, devices, and active sessions."},
	"ls":     {usage: "mote status|ls [--host <name|url>] [--json] [--format toon|json|human]", desc: "Alias for mote status."},
	"daemon": {usage: "mote daemon|up [--port <port>] [--host <host>] [--token <token>]", desc: "Run the embedded HTTP/WS daemon."},
	"up":     {usage: "mote daemon|up [--port <port>] [--host <host>] [--token <token>]", desc: "Alias for mote daemon."},
	"mcp":    {usage: "mote mcp [--no-ws]", desc: "Run the embedded stdio MCP server."},
	"doctor": {
		usage: "mote doctor [--fix] [--json] [--format toon|json|human]",
		desc:  "Check host readiness: toolchains (xcrun simctl, adb/ANDROID_HOME, ffmpeg, swiftc/clang), optional remote tunnels (cloudflared, ngrok, tailscale), optional macOS permissions (Screen Recording, Accessibility), daemon health, configured hosts, storage, and telemetry. --fix opens missing macOS permission panes in System Settings.",
		ex:    []string{`mote doctor`, `mote doctor --json`, `mote doctor --fix`},
	},
	"host": {
		usage: "mote host <init|start|pair|add|list|recover|restart> [options]",
		desc:  "Initialize, run, pair, register, and manage mote hosts.",
		flags: []string{
			"init [--port <port>] [--url <public-url>] [--install-launchd]    Write config.json & auth-token (0600)",
			"start [--port <port>] [--host <host>] [--tunnel [cloudflared|ngrok|tailscale|tailscale-funnel]]  Run daemon (+ optional tunnel)",
			"pair [--url <public-url>] [--name <name>] [--show-token] [--json]  Re-print pairing URL & CLI snippet",
			"add <url> [--token <token>] [--name <name>]                        Save a host to hosts.json (0600)",
			"list                                                               List configured hosts (token masked)",
			"recover [--force] [--reset-sim-service] [--json]                   Reap stale clones and recover host",
			"restart [--json]                                                   Request a daemon restart",
		},
		ex: []string{
			`mote host init`,
			`mote host start --tunnel cloudflared`,
			`mote host start --tunnel tailscale`,
			`mote host pair --url https://sim.example.com`,
			`mote host add https://sim.example.com --name mac-mini --token "$MOTE_AUTH_TOKEN"`,
		},
	},
	"guide": {
		usage: "mote guide [topic | list | --list]",
		desc:  "Print the embedded SKILL.md or a reference topic for AI coding agents (MCP clients should prefer mote://guide). Alias: skill.",
		ex:    []string{`mote guide`, `mote guide list`, `mote guide agent-loop`},
	},
	"skill": {
		usage: "mote skill [topic | list | --list]",
		desc:  "Alias for mote guide.",
	},
	"telemetry": {
		usage: "mote telemetry [status|on|off]",
		desc:  "Show or change anonymous usage and crash telemetry settings.",
		ex:    []string{`mote telemetry status`, `mote telemetry off`},
	},
	"update": {
		usage: "mote update [--check] [--version <vX.Y.Z>] [--force] [--json]",
		desc:  "Self-update the mote binary from GitHub Releases (verifies SHA-256 checksums when present). Aliases: upgrade, self-update.",
		flags: []string{
			"--check              Check for a newer release without modifying the binary",
			"--version <vX.Y.Z>   Install a specific release tag instead of latest",
			"--force              Reinstall even if up to date or installed via Homebrew",
			"--json               Print machine-readable JSON output",
		},
		ex: []string{
			`mote update`,
			`mote update --check --json`,
			`mote update --version v0.3.0`,
		},
	},
	"upgrade": {
		usage: "mote upgrade [--check] [--version <vX.Y.Z>] [--force] [--json]",
		desc:  "Alias for mote update.",
	},
	"self-update": {
		usage: "mote self-update [--check] [--version <vX.Y.Z>] [--force] [--json]",
		desc:  "Alias for mote update.",
	},
}

func commandHelpText(command string) string {
	if command == "guide" || command == "skill" {
		return skillHelpText()
	}
	if entry, ok := commandHelpEntries[command]; ok {
		var b strings.Builder
		fmt.Fprintf(&b, "Usage:\n  %s\n\n%s\n", entry.usage, entry.desc)
		if len(entry.flags) > 0 {
			b.WriteString("\nFlags:\n")
			for _, flag := range entry.flags {
				fmt.Fprintf(&b, "  %s\n", flag)
			}
		}
		if len(entry.ex) > 0 {
			b.WriteString("\nExamples:\n")
			for _, ex := range entry.ex {
				fmt.Fprintf(&b, "  %s\n", ex)
			}
		}
		b.WriteString("\n")
		b.WriteString(commonHelpFooter)
		return b.String()
	}
	return usageText
}

const commonHelpFooter = `Default session:
  Omit <sessionId> to use MOTE_SESSION or auto-pick the single active session.

Selector grammar:
  Plain strings ("Continue", "Email Address") match text/label/id fuzzily
  @e4 matches a snapshot ref; id=email role=AXButton label="Sign in" text="Email" match explicitly
  0.5 0.36 matches normalized coordinates (tap/longpress)

Exit codes:
  0 ok · 2 selector/element not found · 3 timeout · 4 host/auth unreachable
`
