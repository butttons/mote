# Mote Reference — CLI, HTTP/WS API, MCP & Config

Complete reference generated from `apps/cli/internal/cli/parity.go`, `apps/cli/internal/cli/help.go`, `apps/cli/internal/mcp/mcp_tool_schemas.go`, `apps/cli/internal/mcp/mcp_forward.go`, `apps/cli/internal/mcp/mcp_prompts_resources.go`, `apps/cli/internal/daemon/server.go`, and `apps/cli/internal/daemon/config.go`.

---

## 1. CLI Reference

### Global conventions

| Concept | Details |
| --- | --- |
| Output flags | `--json` (machine-readable JSON), `--format toon\|json\|human`, `-q` (quiet session ID on `attach`) |
| Host targeting | `--host <name\|url>` (overrides default host / auto-selection) |
| Default session | Omit `<sessionId>` to use `MOTE_SESSION` or auto-pick the single active session |
| Selector grammar | Plain string (`"Continue"`, `"Email Address"`) matches text/label/id fuzzily · `@e4` matches a snapshot ref (stale after mutations) · `id=email`, `role=AXButton`, `label="Sign in"`, `text="Email"` match explicitly · `0.5 0.36` matches normalized coordinates (`tap`, `longpress`) |
| Exit codes | `0` ok · `1` general/validation error · `2` selector/element not found · `3` timeout · `4` host/auth unreachable |

### Host, daemon & maintenance commands

| Command | Usage & key flags | Description |
| --- | --- | --- |
| `host` | `mote host <init\|start\|pair\|add\|list\|recover\|restart>` | Initialize (`--port`, `--url`, `--install-launchd`), start daemon + tunnel (`--tunnel [cloudflared\|ngrok\|tailscale\|tailscale-funnel]`), pair (`--url`, `--name`, `--show-token`), register (`add <url> [--token] [--name]`), list (tokens masked), recover (`--force`, `--reset-sim-service`), or restart daemon. |
| `daemon` (`up`) | `mote daemon [--port <port>] [--host <host>] [--token <token>]` | Run the embedded HTTP/WS daemon directly. |
| `doctor` | `mote doctor [--fix] [--json]` | Check toolchains (`xcrun simctl`, `adb`, `ffmpeg`, `swiftc`, `clang`), tunnels, macOS permissions, daemon health, hosts, storage, and telemetry. `--fix` opens System Settings panes. |
| `status` (`ls`) | `mote status [--host <name\|url>] [--json]` | Show hosts, devices, and active sessions. |
| `prune` | `mote prune [--dry-run] [--older-than <7d\|24h>] [--all] [--builds] [--native] [--states] [--recordings] [--artifacts] [--tmp] [--orphans] [--host <name\|url>]` | Reclaim disk safely. Never touches config, auth, active sessions, warm-pool devices, persisted clones, or `mote-template-*` golden devices. |
| `template` | `mote template list\|promote <sessionId>\|reset --device <name\|id> [--runtime <ver>] [--no-recycle] [--host <name\|url>]` | Manage iOS golden templates (`mote-template-<device>-<runtime>`) over HTTP without SSH and recycle the warm pool. |
| `pool` | `mote pool recycle [--device <name\|id>] [--runtime <ver>] [--host <name\|url>]` | Drain warm simulator pool clones and cancel in-flight warm boots, then trigger fresh replenishment. |
| `mcp` | `mote mcp [--no-ws]` | Run the embedded stdio MCP server. |
| `skill` | `mote skill` | Print a compact `SKILL.md` for AI coding agents. |
| `telemetry` | `mote telemetry [status\|on\|off]` | Show or change anonymous usage/crash telemetry settings. |
| `update` (`upgrade`, `self-update`) | `mote update [--check] [--version <vX.Y.Z>] [--force] [--json]` | Self-update from GitHub Releases (SHA-256 verified). |

### Session lifecycle & app bootstrap

| Command | Usage & key flags | Description |
| --- | --- | --- |
| `lease` | `mote lease --platform <ios\|android> [--device <name\|id>] [--runtime <ver>] [--host <name\|url>] [--name <session>] [--idle <10m\|30m\|1h\|off>] [--record\|--no-record] [--persist\|--no-persist] [--no-pool] [--auto-screenshots off\|on-error\|on-action] [--json]` | Lease an isolated simulator clone (claims iOS warm pool when ready) on the least-loaded healthy host. |
| `attach` | `mote attach [deviceId] [--platform ios\|android] [--host <name\|url>] [--record\|--no-record] [--auto-screenshots off\|on-error\|on-action] [-q] [--json]` | Attach to an already-booted local simulator or emulator without cloning. |
| `stop` (`close`, `detach`) | `mote stop [sessionId] [--forget] [--json]` | Stop/release a session (or detach an attached device without shutting it down). `--forget` deletes a persisted clone. |
| `ensure` | `mote ensure <sessionId> [--app <id>] [--profile <easProfile>] [--url <buildUrl>] [--force] [--cwd <dir>] [--json]` | Install (async job polling, host build cache) and launch the app defined in `mote.json`. |
| `dev` | `mote dev [sessionId] [--hot] [--project <path>] [--workspace <path>] [--scheme <name>] [--derived-data <dir>] [--once] [--host <name\|url>] [--json]` | Watch a local Xcode/iOS project, auto-matching host runtime via temp `.xcconfig`, pushing delta `.app` updates (`?delta=true`) or single-file Swift hot-patch dylibs (`--hot`) with automatic ABI-checked fallback. |
| `install` | `mote install [sessionId] <path-or-app-bundle> [--launch] [--json]` | Upload and install a local `.app` directory (auto-archived to `.app.tar.gz` preserving symlinks/permissions), `.app.tar.gz`, `.tgz`, `.zip`, or `.apk` using saved host auth. |
| `open` | `mote open [sessionId] <app-or-url> [--force-stop] [--auto-dismiss-alerts] [--json]` | Launch a bundle/package ID or open a deep link. `--force-stop` runs `am force-stop` on Android. |
| `dismiss-alert` | `mote dismiss-alert [sessionId] [--json]` | Dismiss a blocking system alert (ATT, permission, notification, Open in…). |
| `clear-data` | `mote clear-data [sessionId] <app> [--json]` | Clear app data (Android `pm clear`; iOS terminate + privacy reset + container wipe). |
| `push` | `mote push [sessionId] <payload.json> [--bundle <bundleId>] [--push-type <alert\|background\|liveactivity>] [--json]` | Send a simulated push notification (iOS). Note: `xcrun simctl push` does not support `liveactivity`. |
| `file` | `mote file push <sessionId> <localPath> [--json]` | Push a local file to Android `/sdcard/Download` or iOS Files.app "On My iPhone". |
| `state` | `mote state save\|restore [sessionId] <name> <app> [--launch] [--json]` · `list [--json]` · `delete <name> [--json]` | Save, restore, list, or delete single-app data snapshots on the host (no Keychain/Keystore). |
| `forward` | `mote forward [sessionId] <port...> [--host <name\|url>] [--auto-port] [--print-expo-url <scheme>] [--json]` | Reverse TCP tunnel over WebSocket (`<port>` or `<local>:<remote>`, `<local>:0` ephemeral). iOS shared loopback, Android `adb reverse`. |

### Inspection, assertions & batching

| Command | Usage & key flags | Description |
| --- | --- | --- |
| `snapshot` | `mote snapshot [sessionId] [--role <r>] [--text-contains <t>] [--id <id>] [--max-nodes N] [--in-viewport] [--json] [--format toon\|json\|human]` | Capture live accessibility tree with `@e1..@eN` refs. JSON includes `totalElements`, `matched`, and `truncated`. |
| `wait` | `mote wait [sessionId] <idle \| text "..." \| absent "..." \| selector> [--timeout <ms>] [--exact] [--json]` | Wait for text, absence, selector, or AX tree idle (~300ms stable). |
| `find` | `mote find [sessionId] <selector-or-text \| text\|role\|label\|id\|value "<q>"> [exists] [--json]` | Search the live accessibility tree. |
| `diff` | `mote diff [sessionId] [--json]` · `mote diff --visual <before.png> <after.png> [--out <diff.png>] [--mask-status-bar] [--threshold <0-255>] [--json]` | Diff AX snapshots, or pixel-diff two PNGs with `--visual`. |
| `batch` | `mote batch [sessionId] [<actions-json> \| --file <path> \| --json-actions <json> \| --stdin] [--continue-on-error] [--no-snapshot-on-error] [--json]` | Execute 1–100 actions in a single HTTP round trip. |
| `screenshot` | `mote screenshot [sessionId] [--out\|-o <file>] [--image-format png\|jpeg] [--quality 1-100] [--window [--long-press <nx> <ny> <ms> [--settle <ms>]]] [--json]` | Capture PNG/JPEG. `--window` on iOS captures the full Simulator window including Dynamic Island. |
| `logs` | `mote logs [sessionId] [--lines N] [--app <pkg>] [--tag <tag>] [--grep <substr>] [--json]` | Recent device logs (default 200, max 500) as plain text or JSON. |
| `activity` | `mote activity [sessionId] [--limit N] [--actor human\|agent] [--json]` | Read actor-tagged session activity entries. |
| `mark` | `mote mark [sessionId] <label> [--json]` | Add a labeled timeline marker to the active recording. |
| `apps` | `mote apps [sessionId] [--json]` | List installed user apps. |
| `vitals` | `mote vitals [sessionId] [--json]` | Per-session CPU/memory samples (`scope`, `cpuNote`, `cpuCores`). |
| `web` | `mote web eval [sessionId] <expr> [--json]` · `mote web console\|network [sessionId] [--limit N] [--json]` | Inspect active WebView (iOS webinspectord, Android Chrome CDP). |

### Input & gestures

| Command | Usage & key flags | Description |
| --- | --- | --- |
| `tap` (`press`, `click`) | `mote tap [sessionId] <@ref \| selector \| x y> [--settle] [--json]` | Tap an element or normalized coordinates. |
| `fill` | `mote fill [sessionId] <@ref \| selector> <text> [--settle] [--json]` | Tap, clear, and type text into a field. |
| `type` | `mote type [sessionId] <text> [--settle] [--json]` | Type into the currently focused field. |
| `longpress` | `mote longpress [sessionId] <@ref \| selector \| x y> [durationMs] [--settle] [--json]` | Press and hold (default `800ms`). |
| `scroll` | `mote scroll [sessionId] <up\|down\|left\|right\|top\|bottom\|refresh> [amount] [--settle] [--json]` | Semantic scroll (`amount` `0.1..1.0`, default `0.6`). |
| `swipe` | `mote swipe [sessionId] <x1> <y1> <x2> <y2> [durationMs] [--settle] [--json]` | Swipe between normalized coordinates or device points. |
| `pinch` | `mote pinch [sessionId] [@ref \| x y] [--scale 2] [--duration ms] [--json]` | Two-finger pinch zoom (iOS). |
| `edge-swipe` | `mote edge-swipe [sessionId] <left\|right\|top\|bottom> [--duration ms] [--json]` | Edge gesture (iOS): left = back, bottom = home, top = Notification Center. |
| `button` | `mote button [sessionId] <home\|back\|app_switcher\|rotate> [--settle] [--json]` | Press a device/control button. |
| `back` / `home` / `lock` / `unlock` | `mote <cmd> [sessionId] [--settle] [--json]` | Hardware/control shortcuts. |

### Device settings & recordings

| Command | Usage & key flags | Description |
| --- | --- | --- |
| `device` | `mote device <subcommand>` or `mote device [sessionId] [flags]` | Subcommands: `get`, `rotate`, `shake`, `status-bar list\|clear\|override`, `display-info`, `clipboard get\|set`, `location <lat> <lng>`, `lock`, `unlock`, `appearance dark\|light`, `biometric match\|fail`, `clear-data <app>`, `push <payload.json>`, `container ls\|read\|write`, `prefs get\|set\|delete`. Inline flags: `--appearance`, `--text-size`, `--larger-a11y-sizes`, `--increase-contrast`, `--reduce-motion`, `--reduce-transparency`, `--show-borders`, `--color-filter`, `--voiceover`, `--liquid-glass`, `--orientation`, `--location`. |
| `clipboard` | `mote clipboard [sessionId] <get \| set <text>> [--json]` | Read or write the clipboard. |
| `biometric` | `mote biometric [sessionId] match\|fail [--json]` | Simulate Face ID / Touch ID / fingerprint match or failure. |
| `appearance` | `mote appearance [sessionId] dark\|light [--json]` | Shortcut for `device appearance`. |
| `location` | `mote location [sessionId] <lat> <lng> [--json]` | Shortcut for `device location`. |
| `recordings` | `mote recordings [list \| delete <id> [--video-only] \| prune [--older-than-days N]] [--json]` | List, delete, or prune session recordings. |
| `inspect` | `mote inspect <recordingId> [--errors] [--logs] [--lines <n>] [--json]` | Summarize recording timeline, errors, slowest steps, and optional logs tail. |
| `share` | `mote share <recordingId> [--from\|--start <ts>] [--to\|--end <ts>] [--json]` | Upload a recording (or trimmed clip) to Mote Cloud for a `/r/:id` link. |

---

## 2. HTTP & WebSocket API Reference

### Authentication & errors

- **Header:** `Authorization: Bearer <token>` on all `/api/*` requests.
- **Query parameter:** `?token=<token>` for WebSockets and media/artifact URLs.
- **Local trust:** When `MOTE_LOCAL_TRUST` is not `0`, loopback requests addressed to `localhost` / `127.0.0.1` / `::1` without forwarding headers (`X-Forwarded-*`, `CF-*`) skip auth.
- **Error shape:** `{ "error": "<human message>", "code": "<MACHINE_CODE>", ... }` with standard HTTP status codes (`400`, `401`, `404`, `409`, `500`, `502`).

### Host & Config

| Method | Route | Description |
| --- | --- | --- |
| `GET` | `/api/health` | Health status, `version`, `apiVersion`, `capabilities`, `activeSessions`, `maxSessions`. |
| `GET` / `PATCH` | `/api/config` | Read or update runtime host settings (persisted in `~/.config/mote/config.json`). |
| `GET` | `/api/devices` | List simulator/emulator templates (respects `pinnedDevices` and `deviceLabels`). |
| `GET` | `/api/templates` | List device templates with golden template (`mote-template-*`) status, warm/booting counts, and installed user apps. |
| `POST` | `/api/templates/promote` | Promote an active iOS clone session into its golden template (`sessionId`, optional `recyclePool`). |
| `POST` | `/api/templates/reset` | Delete an iOS golden template (`device`, optional `runtime`, `recyclePool`). |
| `POST` | `/api/warm-pool/recycle` | Drain warm pool clones and cancel in-flight warm boots (optional `device`, `runtime`), then replenish. |
| `POST` | `/api/prune` | Reclaim disk (`dryRun`, `all`, `builds`, `native`, `states`, `recordings`, `artifacts`, `tmp`, `orphans`, `olderThan`). |
| `POST` | `/api/host/recover` | Reap stale clones and recover host (`force`, `resetSimService`). |
| `POST` | `/api/host/restart` | Drain active sessions and request daemon restart. |
| `GET` | `/api/state` | List saved app state snapshots. |
| `DELETE` | `/api/state/:name` | Delete a saved app state snapshot. |

### Sessions & Lifecycle

| Method | Route | Description |
| --- | --- | --- |
| `GET` | `/api/sessions` | List sessions. |
| `POST` | `/api/sessions` | Lease a session (`platform`, `device`, `runtime`, `name`, `idleTimeoutSec`, `record`, `persist`, `noPool`, `autoDismissAlerts`). |
| `GET` | `/api/sessions/:id` | Get session details. |
| `PATCH` | `/api/sessions/:id` | Update session (`name`, `persist`). |
| `DELETE` | `/api/sessions/:id` | Stop session (`?forget=true` deletes a persisted clone). |
| `POST` | `/api/sessions/:id/stop` | Stop session (optional `{ "endedBy": "..." }`). |
| `POST` | `/api/sessions/:id/ensure` | Bootstrap app from manifest/URL/profile. |
| `POST` | `/api/sessions/:id/install` | Install app from JSON `{ "url": "..." }` or `application/octet-stream` body with `X-Filename` / `?filename=`. Supports `?launch=true`, `?hotReload=true`, and `?delta=true` (overlay onto last installed `.app`; returns HTTP `409 DELTA_NO_BASE` if no base exists). |
| `POST` | `/api/sessions/:id/hot-reload` | Upload an ad-hoc-signed `patch_<n>.dylib` (`application/octet-stream`, `X-Filename: patch_<n>.dylib`) for live Swift hot patching. Returns `{ ok, sessionId, reboundCount, dlopenMs, rebindMs, redrawMs, totalMs, pid }`. |
| `GET` | `/api/sessions/:id/install/:jobId` | Poll async install job status. |
| `GET` | `/api/sessions/:id/activity` | Activity entries (`?limit=`, `?actor=human\|agent\|system`). |
| `POST` | `/api/sessions/:id/mark` | Add timeline marker (`{ "label", "actor?" }`). |

### Inspection & Assertions

| Method | Route | Description |
| --- | --- | --- |
| `GET` / `POST` | `/api/sessions/:id/snapshot` | Live AX tree (`?role=`, `?textContains=`, `?id=`, `?maxNodes=`, `?inViewport=`). |
| `GET` / `POST` | `/api/sessions/:id/diff` | Diff against previous cached snapshot. |
| `POST` | `/api/sessions/:id/wait` | Wait for `text`, `absent`, `selector`, `idle`, or fixed `ms`. |
| `POST` | `/api/sessions/:id/find` | Search elements by `selector` or `text` (`existsOnly`, `exact`). |
| `POST` | `/api/sessions/:id/dismiss-alert` | Dismiss a blocking system alert now. |

### Input & Gestures

| Method | Route | Description |
| --- | --- | --- |
| `POST` | `/api/sessions/:id/input` | Raw input payload (`tap`, `swipe`, `text`, `key`, `button`). |
| `POST` | `/api/sessions/:id/open` | Launch bundle/package ID or deep link (`forceStop`, `autoDismissAlerts`). |
| `POST` | `/api/sessions/:id/batch` | Run 1–100 actions (`{ "actions": [...], "stopOnError": true }`). |
| `POST` | `/api/sessions/:id/{tap,fill,type,swipe,press,scroll,longpress}` | Direct action endpoints. |
| `POST` | `/api/sessions/:id/pinch` | Two-finger pinch zoom (iOS). |
| `POST` | `/api/sessions/:id/edge-swipe` | Screen-edge swipe (iOS). |

### Device & App Inspection

| Method | Route | Description |
| --- | --- | --- |
| `GET` / `POST` | `/api/sessions/:id/device` | Read or apply device/accessibility overrides. |
| `POST` | `/api/sessions/:id/appearance` | Set `dark` or `light`. |
| `POST` | `/api/sessions/:id/location` | Set `{ "latitude", "longitude" }`. |
| `POST` | `/api/sessions/:id/rotate` | Set orientation (`portrait`, `portraitUpsideDown`, `landscapeLeft`, `landscapeRight`, `left`, `right`). |
| `POST` | `/api/sessions/:id/shake` | Simulate device shake (iOS). |
| `GET` | `/api/sessions/:id/display-info` | Display mode, scale, refresh rate, backlight state (iOS). |
| `GET` / `POST` / `DELETE` | `/api/sessions/:id/status-bar` | List, override, or clear iOS status bar. |
| `GET` / `POST` | `/api/sessions/:id/clipboard` | Read or write device clipboard. |
| `POST` | `/api/sessions/:id/biometric` | `{ "action": "match" \| "fail" }`. |
| `POST` | `/api/sessions/:id/push` | Simulated push notification (`bundleId`, `payload`, `pushType`). |
| `POST` | `/api/sessions/:id/clear-data` | Clear app data (`{ "app": "..." }`). |
| `GET` | `/api/sessions/:id/apps` | Installed user apps. |
| `GET` | `/api/sessions/:id/vitals` | CPU/memory samples with `scope`, `cpuNote`, `cpuCores`. |
| `GET` | `/api/sessions/:id/container` | List app data container (`?app=`, `?path=`). |
| `GET` / `PUT` | `/api/sessions/:id/container/file` | Read or write a file in an app data container. |
| `GET` / `PUT` / `DELETE` | `/api/sessions/:id/prefs` | Read, set, or delete `UserDefaults` / `SharedPreferences`. |
| `POST` | `/api/sessions/:id/state/{save,restore}` | Save or restore app data snapshot. |
| `POST` | `/api/sessions/:id/web/eval` | Evaluate JS in active WebView. |
| `GET` | `/api/sessions/:id/web/{console,network}` | Recent WebView console or network entries (`?limit=`). |
| `POST` | `/api/sessions/:id/files` | Upload a local file into simulator Files/Downloads. |

### Capture, Artifacts & Logs

| Method | Route | Description |
| --- | --- | --- |
| `GET` / `POST` | `/api/sessions/:id/screenshot` | Capture screenshot (`window`, `format`, `quality`, `longPress`). |
| `GET` | `/api/sessions/:id/screenshots` | List captured screenshots for session. |
| `GET` | `/api/sessions/:id/thumbnail` | Latest PNG thumbnail. |
| `GET` | `/api/sessions/:id/logs` | Recent logs (`?lines=`, `?app=`, `?tag=`, `?grep=`). |
| `GET` | `/api/artifacts/:filename` | Serve a generated artifact file. |
| `GET` | `/api/sessions/:id/stream` | MJPEG video fallback stream. |

### WebSockets

| Route | Purpose |
| --- | --- |
| `WS /api/ws` | Host event stream. |
| `WS /api/ws/rpc` | Multiplexed RPC socket. |
| `WS /api/sessions/:id/video` | H.264/WebCodecs video stream. |
| `WS /api/sessions/:id/input` | Interactive viewer input. |
| `WS /api/sessions/:id/logs` | Live `DeviceLogEntry` stream (100-entry replay, 256 KB backpressure). |
| `WS /api/sessions/:id/activity` | Live activity event stream. |
| `WS /api/sessions/:id/forward` | Reverse TCP tunnel (`GET` upgrade). |

### Recordings & Sharing

| Method | Route | Description |
| --- | --- | --- |
| `GET` | `/api/recordings` | List recordings. |
| `GET` / `DELETE` | `/api/recordings/:id` | Recording metadata or delete. |
| `GET` | `/api/recordings/:id/{video,thumbnail,logs,markers,crashes}` | Recording media & metadata streams. |
| `POST` | `/api/recordings/:id/upload` | Upload recording to configured object storage. |
| `POST` | `/api/recordings/:id/share` | Create cloud share job (supports clip range). |
| `GET` | `/api/recordings/:id/share/jobs/:jobId` | Poll share job status. |
| `GET` / `PATCH` | `/api/recordings/storage` | Read or update storage settings. |
| `POST` | `/api/recordings/prune-videos` | Prune old recording videos. |

---

## 3. MCP Reference (`mote mcp`)

### Client Setup

```json
{
  "mcpServers": {
    "mote": {
      "command": "mote",
      "args": ["mcp"],
      "env": {
        "MOTE_HOSTS": "https://sim.example.com,http://127.0.0.1:6080",
        "MOTE_AUTH_TOKEN": "<token>"
      }
    }
  }
}
```

For local-only use against `http://127.0.0.1:6080`, omit `MOTE_HOSTS` and `MOTE_AUTH_TOKEN`.

### Tools (42)

| Tool | Required args | Description |
| --- | --- | --- |
| `session_status` | — | Host health, capabilities, devices, and active sessions. |
| `session_lease` | `platform` | Lease a simulator (`device`, `runtime`, `name`, `idleTimeoutMinutes`, `record`, `persist`, `host`, `agent`, `gitCommit`, `gitBranch`, `url`). |
| `session_stop` | `sessionId` | Stop a session (`forget` deletes persisted clone). |
| `session_screenshot` | `sessionId` | Capture PNG/JPEG (`format`, `quality`, `window`). |
| `session_input` | `sessionId`, `input` | Raw input (`tap`, `swipe`, `text`, `key`, `button`). |
| `session_snapshot` | `sessionId` | Live AX tree (`role`, `textContains`, `id`, `maxNodes`, `inViewport`). |
| `session_open` | `sessionId`, `app` | Launch bundle/package ID or deep link. |
| `session_tap` | `sessionId` | Tap by `ref`, `selector`, or `x`/`y` (`settle`). |
| `session_fill` | `sessionId`, `text` | Tap, clear, and fill (`ref`/`selector`, `settle`). |
| `session_type` | `sessionId`, `text` | Type into focused field. |
| `session_scroll` | `sessionId`, `direction` | Scroll `up\|down\|left\|right\|top\|bottom\|refresh` (`amount`, `settle`). |
| `session_swipe` | `sessionId`, `x1`, `y1`, `x2`, `y2` | Normalized swipe (`durationMs`, `settle`). |
| `session_longpress` | `sessionId` | Long-press by `ref`, `selector`, or `x`/`y` (`durationMs`, `settle`). |
| `session_pinch` | `sessionId` | Two-finger pinch zoom (iOS: `ref`/`x`/`y`, `scale`, `durationMs`). |
| `session_edge_swipe` | `sessionId`, `edge` | Edge swipe (iOS: `left\|right\|top\|bottom`, `durationMs`). |
| `session_button` | `sessionId`, `button` | Press `home\|back\|rotate\|app_switcher` (`settle`). |
| `session_wait` | `sessionId` | Wait for `text`, `absent`, `selector`, or `idle` (`timeoutMs`, `exact`). |
| `session_find` | `sessionId` | Find by `selector` or `text` (`existsOnly`, `exact`). |
| `session_diff` | `sessionId` | Diff against previous cached snapshot. |
| `session_batch` | `sessionId`, `actions` | Run 1–100 actions in one round trip (`stopOnError`). |
| `session_logs` | `sessionId` | Recent logs (`lines` 1–500). |
| `session_activity` | `sessionId` | Recent activity (`limit` 1–500, `actor`). |
| `session_apps` | `sessionId` | List installed user apps. |
| `session_vitals` | `sessionId` | CPU/memory vitals samples. |
| `session_dismiss_alert` | `sessionId` | Dismiss blocking system alert. |
| `session_device` | `sessionId` | Read or set appearance, text size, a11y, liquid glass, orientation, location. |
| `session_rotate` | `sessionId` | Rotate device (`orientation`). |
| `session_shake` | `sessionId` | Simulate device shake (iOS). |
| `session_status_bar` | `sessionId`, `action` | `list`, `clear`, or `override` iOS status bar. |
| `session_clipboard` | `sessionId`, `action` | `get` or `set` clipboard (`text`). |
| `session_biometric` | `sessionId`, `action` | Simulate `match` or `fail`. |
| `session_push` | `sessionId`, `bundleId`, `payload` | Send APNs push payload (iOS). |
| `session_clear_data` | `sessionId`, `app` | Clear app data container. |
| `session_state` | `sessionId`, `action`, `name`, `app` | `save` or `restore` app data snapshot (`launch`). |
| `session_container` | `sessionId`, `app` | List files in app data container (`path`). |
| `session_prefs` | `sessionId`, `action`, `app`, `key` | `get`, `set`, or `delete` app preference (`value`, `type`, `file`). |
| `session_web` | `sessionId`, `action` | `eval` (`expression`), `console`, or `network`. |
| `host_prune` | — | Reclaim host disk (`host` required if multiple hosts configured). |
| `host_templates` | — | List device templates with golden template status, warm/booting counts, and installed apps. |
| `host_template_promote` | `sessionId` | Promote an active iOS clone session into `mote-template-<device>-<runtime>` (`recyclePool`). |
| `host_template_reset` | `device` | Delete an iOS golden template (`runtime`, `recyclePool`). |
| `host_pool_recycle` | — | Drain warm pool clones and cancel in-flight warm boots (`device`, `runtime`). |

### Prompts (4)

| Prompt | Arguments (`*` = required) | Purpose |
| --- | --- | --- |
| `qa_app` | `app*`, `flow*`, `platform`, `device`, `record` | Lease, launch, run flow with `settle`/wait, capture evidence, stop. |
| `inspect_screen` | `sessionId*`, `hostUrl`, `focus` | Inspect snapshot, screenshot, logs, and activity; suggest selectors. |
| `expo_simulator_workflow` | `bundleId*`, `repoPath`, `platform`, `mode`, `scheme`, `metroUrl` | Expo/RN workflow using `mote.json`, `mote ensure`, or live Metro dev client. |
| `ios_xcode_build_install` | `scheme*`, `bundleId*`, `appName`, `deploymentTarget`, `sessionId` | Build with `xcodebuild`, upload `.app.tar.gz`, launch, verify. |

### Resources (5)

| URI | MIME type | Description |
| --- | --- | --- |
| `mote://guide` | `text/markdown` | Static agent guide (UI loop, selectors, alerts, HITL, error codes). |
| `mote://hosts` | `application/json` | Configured hosts with live reachability (`tokenConfigured` bool only). |
| `mote://status` | `application/json` | Combined health, capabilities, devices, and active sessions. |
| `mote://devices` | `application/json` | Live device templates across configured hosts. |
| `mote://sessions` | `application/json` | Active sessions with viewer URLs. |

---

## 4. Environment Variables & Runtime Config

| Env var | Default | Config key (`PATCH /api/config`) | Notes |
| --- | --- | --- | --- |
| `MOTE_PORT` | `6080` | — | Daemon bind port. |
| `MOTE_HOST` | `0.0.0.0` | — | Daemon bind address. |
| `MOTE_AUTH_TOKEN` | `""` | — | Bearer token for `/api/*` and WS. |
| `MOTE_CORS_ORIGIN` | `*` | — | Allowed CORS origin. |
| `MOTE_LOCAL_TRUST` | `1` | — | `0` disables tokenless loopback access. |
| `MOTE_TRUSTED_ORIGINS` | `https://mote.now` | — | Extra origins allowed for local tokenless requests. |
| `MOTE_WEB_DIST_DIR` | `""` | — | Override bundled viewer dist directory. |
| `MOTE_MAX_SESSIONS` | `4` | `maxSessions` | Clamped `1..16`. |
| `MOTE_WARM_POOL_SIZE` | `0` | `warmPoolSize` | Clamped `0..2`. |
| `MOTE_WARM_POOL_DEVICES` | `[]` | `warmPoolDevices` | Comma-separated template names/IDs. |
| `MOTE_RECORD_BY_DEFAULT` | `false` | `recordByDefault` | Record new sessions when `record` is omitted. |
| `MOTE_RECORDING_RESOLUTION` | default | `recordingResolution` | `540p`, `720p`, `1080p`, `original`. |
| `MOTE_RECORDING_FPS` | default | `recordingFps` | `24`, `30`, `60`. |
| `MOTE_RECORDING_RETENTION_DAYS` | `7` | `recordingRetentionDays` | `0` = keep forever. |
| `MOTE_VIDEO_RETENTION_DAYS` | `0` | `videoRetentionDays` | `0` = keep forever. |
| `MOTE_FORWARD_ENABLED` | `true` | `forwardEnabled` | Enables `/api/sessions/:id/forward`. |
| `MOTE_DEFAULT_IDLE_TIMEOUT_SEC` | `1800` | `defaultIdleTimeoutSec` | Also accepts `MOTE_DEFAULT_IDLE_TIMEOUT_MINUTES`. |
| `MOTE_IDLE_REAPER_INTERVAL_MS` | `5000` | — | Idle reaper check interval. |
| `MOTE_RECORDING_CLEANUP_INTERVAL_MS` | `3600000` | — | Recording cleanup interval. |
| `MOTE_STREAM_INTERVAL_MS` | `500` | — | MJPEG fallback interval. |
| `MOTE_ARTIFACTS_DIR` | `$TMPDIR/mote-artifacts` | — | Screenshot/artifact directory. |
| `MOTE_RECORDINGS_DIR` | `~/.local/share/mote/recordings` | — | Recordings storage directory. |
| `MOTE_BUILD_CACHE_DIR` | `~/.cache/mote/builds` | — | App build cache directory. |
| `MOTE_CONFIG_DIR` | `~/.config/mote` | — | `config.json`, `auth-token`, `hosts.json`. |
| `MOTE_STATE_DIR` | `~/.mote/states` | — | Saved app state snapshots directory. |
| `MOTE_MIN_FREE_DISK_GB` | default | — | Minimum free disk threshold. |
| `MOTE_BUILD_CACHE_MAX_GB` | default | — | Max build cache size. |
| `MOTE_CLOUD_URL` / `MOTE_CLOUD_TOKEN` | `""` | `cloudUrl` | Cloud replay sharing endpoint & token. |
| `MOTE_S3_*` | — | `recordingStorage` | `ENDPOINT`, `REGION`, `BUCKET`, `PREFIX`, `ACCESS_KEY_ID`, `SECRET_ACCESS_KEY`, `PUBLIC_URL`, `DELETE_LOCAL`, `LOCAL_GRACE_SEC`, `UPLOAD_VARIANTS`. |
| `MOTE_URL` / `MOTE_HOSTS` | `http://127.0.0.1:6080` | — | CLI/MCP host discovery. |
| `MOTE_VIEW_URL` | `https://mote.now/app` | — | Viewer base URL for links. |
| `ANDROID_PORT_START` | `5554` | — | Starting Android emulator console port. |
