<p align="center">
  <img src="apps/web/public/icon.svg" width="96" height="96" alt="mote logo">
</p>

<h1 align="center">mote</h1>

**Give your coding agents iOS & Android simulators.** One Go binary. Native iOS & Android control, live browser takeover, and shareable PR replays—on the Mac you already own. Works in 30 seconds on your MacBook (`mote attach` / `mote host start`) and scales to a spare Mac mini + Linux VMs when you want a shared fleet.

## Quick start (30 seconds)

**1. Install**

```bash
# Homebrew (macOS host daemon: `brew services start mote`)
brew install butttons/tap/mote

# Or one-liner (macOS / Linux, arm64 or amd64 — sha256-verified)
curl -fsSL https://mote.now/install.sh | sh
```

The one-liner installs the latest `mote` binary from [GitHub Releases](https://github.com/butttons/mote/releases) to `~/.local/bin/mote`, falling back to `/usr/local/bin/mote` (override with `MOTE_INSTALL_DIR`).

**2. Start a host or attach to your open simulator**

```bash
# Option A: Start the daemon + instant tunnel & browser pairing URL
mote host init
mote host start --tunnel

# Option B: Attach to an already-booted local simulator (no cloning/booting)
mote daemon &
mote attach
```

**3. Connect MCP** (stdio server built into the same binary)

```json
{
  "mcpServers": {
    "mote": { "command": "mote", "args": ["mcp"] }
  }
}
```

Watch or take over live at **https://mote.now/app** (or `http://localhost:6080` locally). Install the agent skill with `npx skills add butttons/mote`. See [Quick start (zero-account tunnel)](#quick-start-zero-account-tunnel), [Local Simulator Attach](#local-simulator-attach-mote-attach), and [MCP server](#mcp-server) below for full options.

## Why mote

- **Native v0.1 stack (no XCUITest runner)** — embedded `ios-ax-tree`, `ios-screenshot`, and IndigoHID on iOS (`uiautomator` + `adb` on Android) handle snapshots, input, install/launch, batching, and logs directly in the daemon.
- **Warm pool & parallel PR isolation** — pre-booted iOS clones skip cold clone/boot latency; isolated `simctl clone` / multi-instance AVD leases keep PRs and agents separate with automatic idle cleanup.
- **Single Go binary, single port, single token** — `apps/cli/` (pure Go stdlib, viewer bundled inside) ships CLI, MCP server, and daemon. Serves `/app`, `/api/*`, and `/api/ws` behind one bearer token; `mote attach` hooks into an already-booted local simulator.
- **Single-round-trip batching** — `POST /api/sessions/:id/batch` (`mote batch` / MCP `session_batch`) runs up to 100 actions in one request.
- **One-command bootstrap & install** — `mote.json` + `mote ensure` handles host build cache, permission pre-grant, and auto-dismiss alerts. Drag-and-drop `.apk` / `.tar.gz` / `.tgz` / `.zip` onto the viewer or install from a URL over the API.
- **Native Swift & Xcode fast loop (`mote dev --hot` & `mote install`)** — install raw `.app` bundles, push incremental delta `.app` syncs on save, and run ~1s live SwiftUI hot reload locally or on a remote Mac over HTTPS with zero `.xcodeproj` edits and automatic fallback to delta rebuild on structural ABI changes.
- **Native iOS simulator slimming (`iosSlimMode`)** — pre-boot launchd slimming (`slim` default, `auto` on-demand via embedded `libauto.dylib`, or `off` stock) plus post-clone symlink/plist hygiene cuts cold iOS lease time by **38%** (20.9s → 13.0s) and RAM by **65–70%** (1.80 GB → 632 MB idle; 3 concurrent sims in 1.80 GB total on M4 Mac mini). `mote doctor` (`ios-dyld-cache`) catches missing or unshared simulator dyld caches with the exact runnable fix.
- **Zero-LAN reverse tunnel (`mote forward`)** — forward local Metro/API ports to remote iOS and Android sessions over the existing authenticated WebSocket (`wss://`), no LAN, VPN, or ngrok needed.
- **Live browser takeover, logs & replays** — H.264/WebCodecs streaming (up to 60 fps on iOS, MJPEG fallback), live `WS /api/sessions/:id/logs` (`os_log` / `logcat` with bounded replay), and `.mp4` + `markers.json` recordings (`recordByDefault`, `--record` / `--no-record`) in the viewer gallery.
- **Fleet-ready & zero-friction pairing** — any Linux VM, CI runner, or laptop drives remote hosts over HTTPS (Cloudflare Tunnel, ngrok, Tailscale, or LAN). `mote host start --tunnel` prints a `#pair=` URL (token stays in the URL fragment, never hits a server) plus `mote host add`. Multi-host `mote lease` probes hosts in parallel and picks the least-loaded healthy one, with `/api/health` capability negotiation for older daemons.

## Benchmarks

Verified **6-for-6** head-to-head runs on an Apple M4 Mac mini (32 GB), iOS 26.4 (`iPhone 17 Pro`) and Android API 36 (`Pixel 8`). Every tool started pre-warmed before `t = 0.0s` from the same stock Home Screen with hard start, middle, and end assertions.

| # | Flow | `mote` (`0.1.0 · warm`) | `mobile-mcp` (`1.0.23`) | `agent-device` (`0.22.10`) | `Maestro` (`2.14.0`) |
|---|---|---:|---:|---:|---:|
| 1 | iOS Simple (Settings → General → About → Scroll → Shot → Home) | **4.79s** | 5.62s | 10.42s | 18.09s |
| 2 | iOS Complex (Contacts → Add → 3 fields verified → Scroll → Shot → Home) | **5.54s** | 9.68s | 13.22s | 24.43s |
| 3 | Android Simple (Settings → Network & internet → Scroll → Shot → Home) | **4.66s** | 5.77s | 6.70s | 13.28s |
| 4 | Android Complex (Contacts → Create → 3 fields verified → Scroll → Shot → Home) | **8.70s** | 9.86s | 12.46s | 32.83s |
| 5 | iOS Cross-App Torture (Maps alert + search + pan → Contacts → Settings → Home) | **17.12s** | Failed *(Maps search blocked)* | 40.25s | Failed *(Search Maps not found)* |
| 6 | Android Cross-App Torture (Clock → Contacts → Settings → Home) | **13.94s** | Failed *(Create contact not found)* | 16.35s | 60.97s |

See [docs/benchmarks.md](docs/benchmarks.md) for the full methodology, hardware/software versions, notes on failed torture runs, and instructions to reproduce or add flows.

## Live Public Replays

Recorded with `Gemini Helium` (`antigravity/gemini-helium`) + `mote v0.1.0 CLI` on an Apple M4 Mac mini (`iPhone 17 Pro · iOS 26.4` and `Pixel 8 · Android API 36`), zero private apps. Click any link to scrub the 1080p replay with synced `[agent]`/`[system]` markers, vitals, and logs:

| Demo | Device | Duration | Highlights | Prompt | Replay |
| --- | --- | ---: | --- | --- | --- |
| **iOS Maps & Contacts Agent Flow** | `iPhone 17 Pro · iOS 26.4` | `131s` | 2 live alerts auto-dismissed, 3 screenshots, 23 markers | "Open Apple Maps on an iOS simulator, let mote auto-dismiss the location and notification prompts, search Cupertino and pan the map with a screenshot. Then switch to Contacts, create a new contact for Ada Lovelace at Analytical Engine, capture a screenshot, and return Home." | [Watch replay](https://mote.now/r/cloud.mote.now/fa764a26-990e-43a7-a49f-d3f156b9b323) |
| **iOS Dark Mode & Safari Tour** | `iPhone 17 Pro · iOS 26.4` | `70s` | Light ↔ Dark toggle, 2 screenshots, 10 markers | "Open https://mote.now in Safari on iOS, scroll through the page in Light Mode and take a screenshot. Toggle the simulator to Dark Mode, scroll and capture another screenshot, then switch back to Light Mode and go Home." | [Watch replay](https://mote.now/r/cloud.mote.now/29e05519-98e5-4be2-80e7-388672069153) |
| **iOS Landscape & Device Controls** | `iPhone 17 Pro · iOS 26.4` | `35s` | Portrait ↔ landscape rotation + clipboard | "Open Settings → General → About on iOS and capture a portrait screenshot. Rotate the device to landscape, scroll and capture a landscape screenshot, rotate back to portrait, test setting and reading the clipboard, and return Home." | [Watch replay](https://mote.now/r/cloud.mote.now/2e388e6e-4272-474e-b9d4-23e8047692a2) |
| **Android Contacts & Settings Flow** | `Pixel 8 · Android API 36` | `36s` | Fast `ACTION_SET_TEXT` across 3 fields + Settings | "Open Google Contacts on an Android emulator, tap Create contact, fill in Ada Lovelace at Analytical Engine, verify all three fields, and take a screenshot. Then open Settings → Network & internet, scroll down, capture a screenshot, and return Home." | [Watch replay](https://mote.now/r/cloud.mote.now/a6a702b6-9237-45b3-93e2-ed4fad4cf754) |
| **Android Dark Mode & System Tour** | `Pixel 8 · Android API 36` | `27.5s` | Light ↔ Dark toggle + Clock 4-tab tour | "Open Settings on Android and capture a Light Mode screenshot, then toggle the emulator to Dark Mode and capture another screenshot. Launch Clock, cycle through the Clock, Timer, Stopwatch, and Alarm tabs, take a Dark Mode screenshot, restore Light Mode, and go Home." | [Watch replay](https://mote.now/r/cloud.mote.now/c7b0433b-cffb-496c-83b8-39fe2730fb6d) |

## Telemetry & Privacy

Mote CLI sends privacy-first, anonymous telemetry to `https://t.mote.now/v1/events` (override with `MOTE_TELEMETRY_URL`) with a 250ms timeout; network errors are dropped silently so telemetry never fails the CLI. The collector is the auditable open-source Cloudflare Worker in [`apps/telemetry/`](./apps/telemetry/README.md).

**Collected fields**

- `install_id` — random UUID v4 generated once and stored locally in `~/.mote/config.json` (`installId`).
- `event` — `cmd` for command runs (excluding `telemetry`, `--version`, `--help`, and bare usage) or `crash` for top-level panics.
- `cmd` — command name only (e.g. `lease`, `tap`); never flags or arguments.
- `platform` — `ios` or `android` only when supplied via `--platform`; omitted otherwise.
- `os`, `arch`, `version` — `runtime.GOOS`, `runtime.GOARCH`, and the CLI version.
- `ok`, `duration_ms` — command success and integer duration in milliseconds for `cmd` events.
- `ci` — boolean flag when `CI`, `GITHUB_ACTIONS`, `BUILDKITE`, or `GITLAB_CI` is set.
- `error_kind`, `stack` — for `crash` events only: panic kind (`error`, `string`, etc.) and a scrubbed stack trace reduced to `apps/cli/...:line` / basenames, with `$HOME` removed and capped at 2048 bytes.

**Never collected:** IP addresses, hostnames, usernames, local/absolute file paths, bundle IDs, selectors, UI text or typed input, command arguments, environment variables, cookies/auth tokens, or panic values.

On the first telemetry-enabled run, the CLI prints a one-time notice to stderr and persists `telemetryNoticeShown: true` in `~/.mote/config.json`.

**Opt out** (checks short-circuit before any network call):

- `DO_NOT_TRACK=1` — any value other than `""` or `"0"` disables telemetry (per [consoledonottrack.com](https://consoledonottrack.com)).
- `MOTE_NO_TELEMETRY=1` (or `true`).
- `mote telemetry off` — sets `"telemetry": false` in `~/.mote/config.json`; `mote telemetry status` shows the effective state and `mote telemetry on` re-enables it.

## Remote Team & CI workflows

### Live JS/TS iteration (Expo Metro `--tunnel`)

Zero Xcode on the colleague's laptop — Metro stays local, the simulator runs on the shared Mac Mini:

```bash
# Colleague laptop (in the repo)
npx expo start --tunnel          # prints https://<slug>.exp.direct

# Lease a sim on the shared host, install the cached dev build, open the tunnel
export MOTE_HOSTS="https://sim.example.com"
mote lease --platform ios --name "dev-<you>" --idle 30m --record --json
SESSION_ID="<sessionId from lease output>"
mote ensure "$SESSION_ID" --url "<dev-simulator-build-url>"
TUNNEL_URL="https://<slug>.exp.direct"
ENCODED_URL="$(jq -rn --arg u "$TUNNEL_URL" '$u | @uri')"
# Alternatively, skip Expo's tunnel and forward your local Metro port directly over Mote's WSS connection:
# mote forward "$SESSION_ID" 8081
# (iOS uses shared loopback; Android runs adb reverse automatically — point the app at http://127.0.0.1:8081)
mote open "$SESSION_ID" "exp+<scheme>://expo-development-client/?url=${ENCODED_URL}"
```

Live reload in the browser with zero Xcode or local simulator on the laptop. Watch or take over at `https://mote.now/app/<host>/sessions/<id>`.

### PR / QA automation (`preview-simulator`)

```bash
# Lease an isolated, recorded sim, install the EAS artifact, run the flow, stop
mote lease --platform ios --name "pr-123" --idle 30m --record --json
mote ensure "$SESSION_ID" --url "<eas-artifact-url>"
mote batch "$SESSION_ID" --file flow.json
mote stop "$SESSION_ID"
# Recording finalized → share the replay on the PR:
# https://mote.now/app/<host>/recordings/<id>
```

The host build cache makes repeated installs of the same artifact URL ~2s; share `https://mote.now/app/<host>/recordings/<id>` as the PR replay link.

### JS-only PR (`eas update`)

No rebuild needed — publish the PR's JS bundle to its OTA channel and open it on the cached `preview-simulator` build in ~5s:

```bash
eas update --branch <pr-channel> --message "PR #123"
mote open "$SESSION_ID" com.example.app   # relaunches on the PR's OTA channel
```

## Documentation

See [docs/benchmarks.md](docs/benchmarks.md) for the verified 6-flow benchmark breakdown and methodology, [docs/reference.md](docs/reference.md) for the complete CLI, HTTP/WS API, MCP & config reference, [docs/how-to.md](docs/how-to.md) for copy-pasteable workflow recipes, [docs/architecture.md](docs/architecture.md) for the design, [docs/setup.md](docs/setup.md) for the deep setup, tunnel, security, and troubleshooting guide, [docs/platform-parity.md](docs/platform-parity.md) for iOS vs Android command parity and platform quirks, and [docs/design-system.md](docs/design-system.md) for the visual design system, shared components, and Paper workflow.

## Prerequisites

- **macOS host** (Apple Silicon recommended, 16–32 GB RAM) running the simulators
- **Node.js 22+** and **pnpm** (only for developing/building the viewer in `apps/web`)
- **Xcode + iOS Simulator runtime** (`xcrun simctl`) — native Objective-C helpers compile once with `clang` on first use
- **Android SDK** (`platform-tools`, `emulator`, arm64 image) and at least one AVD
- **`ffmpeg`** — H.264 streaming and `--record` MP4 capture
- **`cloudflared`** — `brew install cloudflared` (recommended), **`ngrok`** — `brew install ngrok`, and/or **`tailscale`** — `brew install tailscale` (or Tailscale.app)
- Any modern browser for the mote viewer; remote clients can drive the native API over HTTPS without Xcode

## Run locally

The viewer opens at `http://localhost:6080` with no pairing: requests from this machine addressed to `localhost` skip the token. Over a tunnel or any public hostname the daemon serves the API only, so open `https://mote.now/app` and pair with the `#pair=` link. On your LAN the daemon also serves the viewer, but the token is still required (pair once).

The `mote` binary is all you need on a host or client: `mote daemon` / `mote up` serve the HTTP/WS API, `mote mcp` runs the stdio MCP server, and all CLI commands share the same multi-host config.

## Quick start (zero-account tunnel)

On the Mac host:

```bash
mote host init
# Creates ~/.config/mote/auth-token (chmod 600), saves config.json,
# and prints the local viewer URL (or pairing URL when --url is set).

mote host start --tunnel
# Starts the daemon on :6080 (native HTTP/WS API),
# opens a Cloudflare quick tunnel, waits for /api/health to respond,
# and prints the pairing URL + colleague CLI command.
```

Tunnel options:

```bash
mote host start --tunnel                    # auto: cloudflared, ngrok, then tailscale
mote host start --tunnel cloudflared        # Cloudflare quick tunnel
mote host start --tunnel ngrok              # uses ngrok http <port> (surfaces auth/startup errors)
mote host start --tunnel tailscale          # private tailnet HTTPS via tailscale serve
mote host start --tunnel tailscale-funnel   # public HTTPS via tailscale funnel
mote host pair --url https://sim.example.com # re-print pairing URL + colleague CLI command
```

Open the pairing URL on desktop or mobile — the viewer at `/app` connects immediately (the viewer's **Pair device (QR)** modal also generates an in-browser SVG QR code for phone scanning). By default pairing links point at `https://mote.now/app#pair=...`; pass `--url https://sim.example.com` to `mote host init` or `mote host pair` to target your own viewer URL.

## Local Simulator Attach (`mote attach`)

Already have a simulator open in Xcode Simulator or `emulator -avd` (with Metro / your dev server running locally)? Attach Mote to it in place — no cloning, booting, shutting down, or deleting:

```bash
# Start the embedded daemon (no Node required; auto-generates ~/.config/mote/auth-token if missing)
mote daemon                 # alias: mote up [--port 6080] [--host 127.0.0.1] [--token <token>]

# Attach to the single booted device, or choose with --platform / pass a UDID or adb serial
mote attach                 # flags: --platform ios|android  --record | --no-record  [--name <session>]  [-q] [--json]
mote attach --platform ios --record
SESSION_ID="<sessionId from attach output>"   # or: SESSION_ID="$(mote attach -q)"

# Drive the attached simulator with the normal native commands
mote snapshot "$SESSION_ID"
mote tap "$SESSION_ID" @e3 --settle
mote fill "$SESSION_ID" @e2 "hello@example.com" --settle
mote wait "$SESSION_ID" text "Welcome" --timeout 10000

# Detach cleanly — your simulator stays booted with its apps and state intact
mote detach "$SESSION_ID"   # alias of mote stop
```

- **Auto-pick:** with no device ID, `mote attach` selects the only booted iOS simulator / Android emulator. If both platforms are booted, narrow with `--platform ios|android`; if several same-platform devices are booted, pass the UDID / adb serial (an ambiguous call returns an error listing the booted devices).
- **Recording off by default:** `mote attach` defaults to `record: false`; pass `--record` to capture `.mp4` + `markers.json` (or `--no-record` to force it off).
- **Quiet / JSON output:** `-q` prints only the session ID (great for `SESSION_ID="$(mote attach -q)"`); `--json` prints the full session object.
- **Full command set:** attached sessions support `snapshot`, `tap`, `fill`, `scroll`, `swipe`, `wait`, `batch`, `screenshot`, live H.264 streaming, device logs, and recordings.
- **Clean detach:** `mote detach <sessionId>` (alias of `mote stop`) releases the session without `simctl shutdown`, `simctl delete`, or `adb emu kill`.

| | `mote attach` | `mote lease` |
| --- | --- | --- |
| Device | Your already-booted local iOS Simulator / Android Emulator | Isolated clone from a template (`simctl clone` / multi-AVD) or the warm pool |
| Best for | Local interactive dev with your existing Simulator/Emulator + Metro, zero-copy iteration | Parallel PRs, CI runners, remote Mac Mini farms, anything needing a clean device |
| State | Keeps your device, installed apps, and booted state | Fresh clone per session, cleaned up on stop / idle |
| Hosts | Local daemon (`mote daemon` / `mote up`) | Local or any configured remote host (`MOTE_HOSTS` / `hosts.json`) |
| End | `mote detach <sessionId>` leaves the device untouched | `mote stop <sessionId>` releases the lease and finalizes recordings |

## Production setup (named Cloudflare Tunnel + launchd)

Use a stable hostname such as `sim.example.com` pointing at the single daemon port:

```bash
mote host init --url https://sim.example.com --install-launchd
# Writes ~/.config/mote/config.json, token (0600),
# ~/Library/LaunchAgents/com.mote.daemon.plist and prints the
# launchctl bootstrap "gui/$(id -u)" ... command.

# One Cloudflare Tunnel ingress rule is enough:
#   sim.example.com -> http://127.0.0.1:6080
# It covers the viewer at /app, /api/*, and /api/ws.
```

See [docs/setup.md](docs/setup.md) for `cloudflared tunnel login/create/route dns`, the `~/.cloudflared/mote.yml` example, named ngrok domains, Tailscale Serve/Funnel, and launchd management.

## Self-Hosting the Web UI

`apps/web` is a 100% static SPA — deploy `apps/web/dist` to Cloudflare Pages/Workers Assets, Vercel, Netlify, or any static host and connect it from the browser to any `mote` host over HTTPS/WSS or `http://127.0.0.1:6080`.

See [docs/self-hosting-web.md](docs/self-hosting-web.md) for deploy commands, SPA fallback/rewrite rules, connecting a host, and CORS/tunnel notes. Build and deploy tooling (`./motex build`, `./motex deploy web`) is covered in [CONTRIBUTING.md](CONTRIBUTING.md).

## Pairing desktop & mobile (including 5G)

- **From the CLI:** `mote host init --url ...`, `mote host pair --url ...`, and `mote host start --tunnel` print `https://mote.now/app#pair=<base64url(JSON)>` (or `<your-host>/app#pair=...`) plus a copyable `mote host add ... --token "$MOTE_AUTH_TOKEN"` snippet.
- **From the viewer:** open the host switcher (click the host pill in the top bar) and choose **Pair device (QR)** when connected to a host with a URL. The modal shows an SVG QR code, a **Copy pairing link** button, and a **Copy CLI command** button for colleagues.
- The payload is `{ url, token?, name? }` encoded as base64url JSON in the `#pair=` fragment. On boot the viewer decodes it, saves the host in `localStorage` (`mote.hosts`), sets `mote.active-host`, and strips the hash with `history.replaceState` so the token is never sent to a server or left in browser history.
- Share the pairing link with a colleague over cellular/5G — they open it in any browser and are connected to your host.
- Host nicknames can be edited in the Host Switcher, and saved sessions can be renamed inline from the session header.

## Colleague & coding-agent usage

### Local interactive dev: `mote attach` / `mote detach`

For an already-booted local simulator (Xcode Simulator or `emulator -avd`), start `mote daemon` (or `mote up`) and run `mote attach [--platform ios|android] [--record|--no-record] [-q]`, then drive it with `mote snapshot`, `mote tap`, `mote fill`, etc., and call `mote detach <sessionId>` when done — it detaches without shutting down or deleting the device. See [Local Simulator Attach](#local-simulator-attach-mote-attach) for flags and the attach-vs-lease comparison.

### Multi-host pooling from the CLI

```bash
# Add hosts to ~/.config/mote/hosts.json (tokens never printed):
mote host add https://sim.example.com --token <token> --name mac-mini
mote host add http://192.168.1.20:6080 --name office-mac
mote host list

# Or point at several hosts with an env var:
# MOTE_HOSTS=https://host-a.example.com,https://host-b.example.com
```

`mote lease --platform <ios|android>` probes `/api/health` and `/api/devices` on all configured hosts in parallel (~3s timeout), picks the healthy host with the requested platform and free capacity (lowest utilization, then most warm devices), leases there, and prints:

```text
Host: mac-mini (https://sim.example.com)
Session ID: sess_...
Device: ios / iPhone 17 Pro (UDID)
View URL: https://sim.example.com/app/sim.example.com/sessions/sess_...
```

### Native zero-runner `mote` commands (v0.1)

All device interaction is native to the daemon: iOS accessibility trees + IndigoHID input + IOSurface screenshots on iOS, `uiautomator` + `adb input` + `screencap` on Android. **No XCUITest runner is required.**

```bash
# Lease an isolated simulator (claims a pre-booted iOS warm-pool clone when ready)
mote lease --platform ios --name pr-123 --idle 30m --json
SESSION_ID="<sessionId from lease output>"

# One-command app bootstrap from mote.json (build cache, permissions, alert dismiss)
mote ensure "$SESSION_ID"

# Launch an app by bundle/package ID or deep link
mote open "$SESSION_ID" com.example.app

# Inspect the live accessibility tree (@e1..@eN refs, roles, labels, values, frames)
mote snapshot "$SESSION_ID"

# Drive it natively (`--settle` returns a UI diff + fresh elements)
mote tap "$SESSION_ID" @e3 --settle           # aliases: press, click
mote fill "$SESSION_ID" @e2 "hello@example.com" --settle
mote scroll "$SESSION_ID" down --settle
mote swipe "$SESSION_ID" 0.5 0.8 0.5 0.3 --settle
mote longpress "$SESSION_ID" @e3 800 --settle
mote wait "$SESSION_ID" text "Welcome" --timeout 10000
mote find "$SESSION_ID" text "Welcome" exists
mote diff "$SESSION_ID"

# Run a multi-step flow in one round trip
mote batch "$SESSION_ID" '[{"type":"tap","ref":"@e3"},{"type":"wait","text":"Email"},{"type":"snapshot"}]'

# Capture a screenshot, then always release the session
mote screenshot "$SESSION_ID" --out shot.png
mote stop "$SESSION_ID"
```

| Command | What it does |
| --- | --- |
| `mote lease --platform <ios\|android>` | Create an isolated clone. Flags: `--device <template>`, `--name`, `--idle <10m\|30m\|1h\|off>`, `--record` / `--no-record`, `--persist` / `--no-persist`, `--auto-dismiss-alerts`, `--agent`, `--git-commit`, `--git-branch`, `--url`, `--json`. Claims the **Warm Simulator Pool** when a matching pre-booted iOS simulator is ready, otherwise cold-clones and boots. |
| `mote ensure <sessionId>` | Read `mote.json`, check `installedUserApps` / `foregroundApp`, install from host build cache or latest EAS build if missing, pre-grant permissions, launch, and auto-dismiss system alerts. `--url` explicitly forces a download/reinstall even when already installed (returning `alreadyInstalled: false`, `replaced: true`). Flags: `--app`, `--profile`, `--url`, `--cwd`, `--auto-dismiss-alerts` / `--no-auto-dismiss-alerts`, `--grant-permissions` / `--no-grant-permissions`, `--json`. |
| `mote open <sessionId> <app-or-url>` | Launch a bundle/package ID (`com.apple.Preferences`) or deep link (`myapp://...`). Pass `--force-stop` on Android to run `am force-stop` before launching. |
| `mote snapshot <sessionId>` | Live accessibility tree with `@e1..@eN` refs, roles, labels, values, and frames. |
| `mote tap <sessionId> <@ref \| selector \| x y>` | Tap an element or normalized `0..1` coordinate. `press` and `click` are aliases. |
| `mote fill <sessionId> <@ref \| selector> <text>` | Tap an element, replace its contents (`Cmd+A` + Backspace), and type text via native input. |
| `mote scroll <sessionId> <up\|down\|left\|right\|top\|bottom\|refresh> [amount]` | Semantic scroll (amount `0.1..1.0`, default `0.6`). |
| `mote swipe <sessionId> <x1> <y1> <x2> <y2> [durationMs]` | Normalized coordinate swipe. |
| `mote longpress <sessionId> <@ref \| selector \| x y> [durationMs]` | Press and hold (default `800ms`). |
| `mote wait <sessionId> <text "..." \| absent "..." \| selector>` | Poll snapshots until the condition holds (`--timeout <ms>`, default `10000`, `--exact`). |
| `mote find <sessionId> <selector-or-text \| text\|role\|label\|id\|value "..."> [exists]` | Query elements by selector or text. `mote find <id> text "..." exists` (or `--exists`) prints only `true`/`false`; counts/elapsed are in `--json`. |
| `mote diff <sessionId>` | Fresh snapshot diffed against the previous cached snapshot (added/removed/changed). |
| `mote batch <sessionId> [<actions-json> \| --file <path> \| --stdin]` | Execute 1–100 actions in a single `POST /api/sessions/:id/batch` request. Flags: `--continue-on-error`, `--json`. |
| `mote forward [sessionId] <port...>` | Open a session-scoped zero-LAN reverse TCP tunnel over WebSocket (`<port>` or `<local>:<remote>`, `<local>:0` for ephemeral, `--auto-port`, `--host`, `--json`). Uses shared loopback on iOS and `adb reverse` on Android; verified end-to-end on real iOS and Android sessions over a remote `wss://` tunnel. |
| `mote logs [sessionId] [--lines N]` | Print recent device logs as plain text (or JSON with `--json`). Filter with `--app <pkg>`, `--tag <tag>`, and `--grep <substr>`. |
| `mote vitals [sessionId]` | Print CPU/memory vitals samples with `scope` (`"app"` on iOS, `"emulator"` on Android), `cpuNote`, and `cpuCores`. |
| `mote share <recordingId>` | Upload a finalized recording (or trimmed clip via `--from`/`--start` and `--to`/`--end`) to Mote Cloud for a `/r/:id` link. |
| `mote screenshot <sessionId> [--out\|-o <file>]` | Capture a PNG artifact using the daemon screenshot path (`--window` on iOS includes Dynamic Island). |
| `mote stop <sessionId>` | Release the lease and finalize any recording (`aliases: close, detach`). For attached sessions, detach without shutting down or deleting the user's simulator. |
| `mote type` / `mote back` / `mote home` | Type into the focused field, or press back/home. |
| `mote lock <sessionId>` / `mote unlock <sessionId>` | Lock the device (`button: lock`) or unlock with a full-height swipe (`0.5 0.95 → 0.5 0.15`). |
| `mote daemon` / `mote up` | Start the embedded Go daemon directly (`--port`, `--host`, `--token`). |
| `mote attach [udid]` / `mote detach <sessionId>` | Attach to an already-booted local simulator/emulator (default `record: false`) and detach cleanly without shutting it down. |
| `mote mcp` | Run the embedded stdio MCP server over the same host configuration. |

- **`--settle`** on `tap` / `press` / `click` / `fill` / `scroll` / `swipe` / `longpress` / `type` / `back` / `home` / `lock` / `unlock`: captures a pre-action snapshot, waits for the UI to settle, and returns the diff plus fresh elements. Refs go stale after mutations.
- **Selectors** (accepted anywhere `<@ref | selector>` is): `label=Continue`, `id=submit`, `role=AXButton enabled=true` (quoted values supported). Prefer refs from `snapshot` or selectors over hardcoded pixel coordinates.
- **`--json`** works on every command for machine-readable output.

### Native batch API

`POST /api/sessions/:id/batch` executes `{ "actions": [...] }` in one HTTP round trip (max 100 actions; `stopOnError` defaults to `true`). Each result includes `index`, `type`, `ok`, `elapsedMs`, and the action payload or `error`/`code`; the response includes total `elapsedMs` and optional `stoppedAt`.

```json
{
  "actions": [
    { "type": "tap", "ref": "@e3", "settle": true },
    { "type": "fill", "selector": "label=Email", "text": "user@example.com" },
    { "type": "wait", "text": "Welcome", "timeoutMs": 10000 },
    { "type": "snapshot" }
  ],
  "stopOnError": true
}
```

Supported actions: `tap`, `fill`, `scroll`, `longpress`, `swipe`, `text`/`type`, `key`, `button`, `home`/`back` shorthands, `wait`, `snapshot`, `find`, `diff`, `open`, and `screenshot`. `mote batch` accepts inline JSON, `--file`, or `--stdin`; MCP exposes the same endpoint as `session_batch`.

### `mote.json` + `mote ensure` (zero-fumble app bootstrap)

A tiny `mote.json` in the repo root tells `mote` what to install and how to launch it:

```json
{
  "ios": { "bundleId": "com.example.app", "easProfile": "preview-simulator" },
  "android": { "packageId": "com.example.app", "easProfile": "preview-simulator" },
  "autoDismissAlerts": true,
  "grantPermissions": true
}
```

- **Discovery:** `mote lease` and `mote ensure` search the current directory and parent directories for `mote.json`.
- **State-aware:** `lease` and `snapshot` report `foregroundApp` and `installedUserApps[]` (on Android, `foregroundApp` is inferred from the accessibility tree when `dumpsys` is empty or stuck on a launcher); `ensure` checks these before installing and only downloads when the app is missing. Passing `--url` explicitly forces download/reinstall even when already installed, returning `alreadyInstalled: false` and `replaced: true`.
- **Host build cache:** URL artifacts are cached under `~/.cache/mote/builds/<sha256(url)>/` (`MOTE_BUILD_CACHE_DIR`), so repeated installs of the same build URL take ~2s from cache instead of re-downloading ~100 MB.
- **Permission pre-grant:** when `grantPermissions !== false`, installs pre-grant permissions (`xcrun simctl privacy <udid> grant all <bundleId>` on iOS; best-effort `adb shell pm grant` for common runtime permissions on Android).
- **Auto-dismiss alerts:** when `autoDismissAlerts: true`, the daemon inspects snapshots before/after launch for ATT (`Ask App Not to Track` / `Allow`), iOS 26 `"Open in ...?"` (`Open`), `Allow While Using App` / `While using the app`, `Allow`, Android permission-controller prompts, and Expo Dev Client welcome `Continue`, tapping them via native HID (recorded in activity and `markers.json`). `mote lease` reads the manifest default, and `mote open --auto-dismiss-alerts` can override per call. On iOS, if `CoreSimulatorBridge` wedges and returns an empty unlabeled root, the daemon restarts it automatically (with cooldown) and retries.
- Opt out per project with `"grantPermissions": false` / `"autoDismissAlerts": false`, or per command with `--no-grant-permissions` / `--no-auto-dismiss-alerts`.

### Recording (`recordByDefault` / `--record` / `--no-record`)

Recording produces `.mp4` + `markers.json` under the recordings directory (`MOTE_RECORDINGS_DIR`, default `~/.local/share/mote/recordings`) and is retained for `recordingRetentionDays` days (default `7`; `0` = keep forever).

- Host setting `recordByDefault` (default `false`; env `MOTE_RECORD_BY_DEFAULT`, or `PATCH /api/config {"recordByDefault":true}`) records new sessions automatically when the lease request omits `record`.
- `mote lease --record` forces recording on for that session; `mote lease --no-record` forces it off even when `recordByDefault` is `true`. An explicit `record` boolean in `POST /api/sessions` always wins.
- `mote stop <sessionId>` finalizes the `.mp4` + markers. Browse/download recordings in the viewer or via `GET /api/recordings`.
- **Clip-range sharing:** `mote share <recordingId> --from <ts> --to <ts>` (aliases `--start` / `--end`; accepts seconds, `1:30`, `01:02:03`, or `1m30s`) trims the video and rebases `markers.json`, vitals, and logs to the clip window before uploading. Timeout/gateway errors include a hint to retry with `--from`/`--to`. Verified end-to-end on real iOS and Android recordings over a remote `wss://` tunnel.

### Live device logs (WS + REST)

- **WebSocket:** `WS /api/sessions/:id/logs?token=<token>` (or `Authorization: Bearer`) streams newline-delimited JSON `DeviceLogEntry` frames: `{ "ts", "level": "debug|info|warn|error", "tag", "message" }`. The daemon multiplexes one log source per session (`xcrun simctl spawn <udid> log stream --style compact --level info` on iOS, `adb -s <serial> logcat -v time` on Android), keeps the last 100 entries for replay to new subscribers, and applies 256 KB backpressure.
- **REST & CLI:** `GET /api/sessions/:id/logs?lines=200&app=<pkg>&tag=<tag>&grep=<substr>` returns `{ lines, updatedAt }`. `mote logs` prints plain-text lines by default (`--json` preserves structured output) and supports `--app`, `--tag`, and `--grep`. MCP exposes `session_logs`.
- The viewer's **Logs** panel switches to the live WebSocket stream automatically when the host advertises `capabilities.logsWs` and falls back to polling otherwise.

### One-click app install

- **Viewer:** drag-and-drop an `.apk` / `.tar.gz` / `.tgz` / `.zip` onto the device stage, or paste a build URL in the **Install** bar.
- **API (URL):** `POST /api/sessions/:id/install` with `{ "url": "<build-url>", "launch": true, "grantPermissions": true }`.
- **API (binary upload):** `POST /api/sessions/:id/install?filename=app.tar.gz&launch=true` with `Content-Type: application/octet-stream` and the artifact body.
- Both paths reuse the host build cache, run `xcrun simctl install` / `adb install -r`, optionally pre-grant permissions, and record the install as session activity.

## How-to recipes (common workflows)

### Stay logged in across sessions (`--persist`)

Sign in once, keep the cloned device (iOS simulator clone or Android writable AVD — apps, logins, Keychain/Keystore items, permissions), and resume it on the next lease by name:

```bash
# First run: lease a named persisted simulator or emulator
mote lease --platform ios --name login-qa --persist --json
# (or --platform android)
SESSION_ID="<sessionId from lease output>"
mote open "$SESSION_ID" com.example.app

# Sign in via CLI or switch to Interact mode in the browser for 2FA/SSO.
# Stop shuts down the clone instead of deleting it (protected from `mote prune`).
mote stop "$SESSION_ID"

# Next run: boots the exact same device back up (prints `Persist: yes (resumed)`)
mote lease --platform ios --name login-qa --persist --json

# Done with it permanently? Delete the persisted clone too:
mote stop "$SESSION_ID" --forget
```

You can also toggle persistence on an active session in the browser header (**Persist / Persisted**) or via `PATCH /api/sessions/:id { "persist": true|false }`. `mote state save/restore` remains available for lightweight single-app data snapshots (Keychain/Keystore and system permissions are not included).

### Drive a login flow (or any multi-step UI flow)

```bash
mote snapshot "$SESSION_ID"
mote fill "$SESSION_ID" "id=email" "alice@example.com" --settle
mote fill "$SESSION_ID" "id=password" "$APP_PASSWORD" --settle
mote tap "$SESSION_ID" "label=Sign in" --settle
mote wait "$SESSION_ID" text "Home" --timeout 10000
```

Or run the whole sequence in one round trip:

```bash
mote batch "$SESSION_ID" '[
  {"type":"fill","selector":"id=email","text":"alice@example.com"},
  {"type":"tap","selector":"label=Continue"},
  {"type":"wait","text":"Home","timeoutMs":10000},
  {"type":"snapshot"}
]'
```

Prefer `@ref`s or semantic selectors (`label=...`, `id=...`, `role=...`) over raw coordinates, and pass `--settle` so you get the post-action diff instead of issuing an extra snapshot.

### Hand off to a human for 2FA, SSO, or visual checks

1. Share the session `viewUrl` printed by `mote lease` and leave the session running.
2. In the browser, the human switches the side rail from **Watch** to **Interact** and completes the step.
3. Read what they did before resuming automation:
   ```bash
   mote activity "$SESSION_ID" --actor human
   mote snapshot "$SESSION_ID"
   ```

### Save & restore app data snapshots (iOS + Android)

When you only need an app's data container (not the whole simulator clone, Keychain, or system permissions):

```bash
# Save after logging in or seeding data
mote state save "$SESSION_ID" logged-in com.example.app

# Restore into a fresh session and launch the app
mote state restore "$NEW_SESSION_ID" logged-in com.example.app --launch

# List or remove saved snapshots on the host
mote state list --json
mote state delete logged-in
```

### Debug a stuck screen or blocking alert

```bash
mote snapshot "$SESSION_ID" --text-contains "Allow"   # filtered tree (uses OCR fallback for iOS SpringBoard alerts)
mote dismiss-alert "$SESSION_ID"
mote logs "$SESSION_ID" --lines 100
mote screenshot "$SESSION_ID" --out /tmp/debug.png
```

### Record a PR replay and reclaim disk

```bash
mote lease --platform ios --name pr-42 --record --json
# ... run your checks ...
mote stop "$SESSION_ID"     # finalizes .mp4 + markers in the Recordings gallery

mote prune --dry-run        # preview stale temp files, expired artifacts/recordings, and orphaned clones
mote prune                  # clean up safely (never deletes persisted clones or golden templates)
mote template list          # list templates, golden status, warm/booting counts, installed apps
mote template promote <id>  # atomically swap an iOS session into its golden template and recycle warm pool
mote template reset --device "iPhone 17 Pro"  # delete golden template and recycle warm pool
mote pool recycle           # drain warm pool clones and boot fresh ones from golden templates
```

## MCP server

`mote mcp` is a stdio MCP server embedded in the single Go binary. It uses the same multi-host config resolution as the CLI (`MOTE_HOSTS` / `~/.config/mote/hosts.json` / `MOTE_URL`, `MOTE_AUTH_TOKEN`):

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

**Native zero-runner tools:** `session_status`, `session_lease`, `session_stop`, `session_screenshot`, `session_input`, `session_snapshot`, `session_open`, `session_tap`, `session_fill`, `session_scroll`, `session_longpress`, `session_wait`, `session_find`, `session_diff`, `session_swipe`, `session_type`, `session_button`, `session_logs`, `session_activity`, `session_batch`, `session_device`, `session_rotate`, `session_shake`, `session_status_bar`, `host_prune`, `session_clipboard`, `session_biometric`, `session_push`, `session_clear_data`, `session_state`, `session_pinch`, `session_edge_swipe`, `session_dismiss_alert`, `session_apps`, `session_vitals`, `session_container`, `session_prefs`, `session_web`.

**Prompts** (`prompts/list`, `prompts/get` — workflow templates with typed arguments):
- `qa_app` (`app`, `flow`, optional `platform`, `device`, `record`) — lease a simulator, launch an app, run a flow with `settle`/wait assertions, capture evidence, and stop the session.
- `inspect_screen` (`sessionId`, optional `hostUrl`, `focus`) — inspect snapshot, screenshot, logs, and activity and suggest selectors/next steps.
- `expo_simulator_workflow` (`bundleId`, optional `repoPath`, `platform`, `mode`, `scheme`, `metroUrl`) — Expo/React Native workflow using `mote.json`, `mote ensure`, `preview-simulator`, or live Metro dev-client deep links.
- `ios_xcode_build_install` (`scheme`, `bundleId`, optional `appName`, `deploymentTarget`, `sessionId`) — build with `xcodebuild`, archive `.app.tar.gz`, upload to `/api/sessions/:id/install`, launch, and verify.

**Resources** (`resources/list` is static and fast; `resources/read` serves embedded docs or live host data without exposing auth tokens):
- `mote://guide` (`text/markdown`) — compact agent guide covering the UI loop, selectors, ATT/alert OCR fallback, HITL activity, and error codes (`-32602` invalid params/prompt, `-32002` unknown URI, `-32000` upstream read error).
- `mote://hosts` (`application/json`) — configured hosts with live reachability/health metadata (`tokenConfigured` boolean only, never raw tokens).
- `mote://status` (`application/json`) — combined live host health, capabilities, devices, and active sessions.
- `mote://devices` (`application/json`) — available simulator/emulator templates across configured hosts.
- `mote://sessions` (`application/json`) — active (non-stopped) sessions with viewer URLs.

## Environment variables

| Variable | Purpose |
| --- | --- |
| `MOTE_PORT` | Daemon bind port (default `6080`) |
| `MOTE_HOST` | Daemon bind address (default `0.0.0.0`) |
| `MOTE_AUTH_TOKEN` | Bearer token for `/api/*`, `/api/ws`, and `/api/sessions/:id/logs` |
| `MOTE_MAX_SESSIONS` | Initial concurrent session limit (default `4`; runtime-configurable 1–16 via `PATCH /api/config`) |
| `MOTE_WARM_POOL_SIZE` | Pre-booted iOS clones to keep ready (default `1`; `0` disables the warm pool) |
| `MOTE_WARM_POOL_DEVICES` | Comma-separated iOS template names/IDs to pre-warm (default: first available iOS template) |
| `MOTE_IOS_SLIM_MODE` | iOS simulator slimming mode: `slim` (default), `auto` (on-demand services), or `off` (stock); runtime-configurable via `iosSlimMode` in `PATCH /api/config` |
| `MOTE_IOS_SLIM_EXCEPT` | Comma-separated slimming category IDs to keep enabled (e.g. `store,photos`; runtime-configurable via `iosSlimExcept`) |
| `MOTE_IOS_SLIM_KEEP` | Comma-separated individual launchd labels to keep enabled (e.g. `com.apple.apsd`; runtime-configurable via `iosSlimKeep`) |
| `MOTE_RECORD_BY_DEFAULT` | Record new sessions when the lease omits `record` (default `false`) |
| `MOTE_FORWARD_ENABLED` | Enable `mote forward` / `GET /api/sessions/:id/forward` reverse tunnels (default `true`; runtime-configurable via `forwardEnabled` in `PATCH /api/config`, reflected in `capabilities.forward`) |
| `MOTE_RECORDING_RETENTION_DAYS` | Days to keep recordings/artifacts (default `7`; `0` = keep forever) |
| `MOTE_RECORDINGS_DIR` | Recordings storage directory (default `~/.local/share/mote/recordings`) |
| `MOTE_BUILD_CACHE_DIR` | Host app build cache directory (default `~/.cache/mote/builds`) |
| `MOTE_DEFAULT_IDLE_TIMEOUT_SEC` | Default idle timeout in seconds for new sessions (default `1800`) |
| `MOTE_CORS_ORIGIN` | Restrict API CORS to a viewer origin (default `*`) |
| `MOTE_LOCAL_TRUST` | `0` always requires the token, even for requests from this machine addressed to `localhost` (default `1`) |
| `MOTE_TRUSTED_ORIGINS` | Comma-separated viewer origins whose local requests also skip the token (default `https://mote.now`; `none` for only the daemon's own viewer) |
| `MOTE_WEB_DIST_DIR` | Serve the viewer from this directory instead of the build bundled in the binary |
| `MOTE_URL` | Single host URL fallback for the CLI (default `http://127.0.0.1:6080`) |
| `MOTE_HOSTS` | Comma-separated host URLs for CLI/MCP multi-host pooling |
| `MOTE_VIEW_URL` | Viewer base URL used when printing session/pairing links (default `https://mote.now/app`; loopback/LAN lease links use `<host>/app`) |
| `MOTE_CONFIG_DIR` | Config directory (default `~/.config/mote`) |

## API surface (native v0.1)

- **Host & config:** `GET /api/health`, `GET/PATCH /api/config`, `GET /api/devices`, `GET /api/templates`, `POST /api/templates/promote`, `POST /api/templates/reset`, `POST /api/warm-pool/recycle`, `POST /api/prune`, `POST /api/host/recover`, `POST /api/host/restart`, `WS /api/ws`, `WS /api/ws/rpc`.
- **Sessions:** `GET/POST /api/sessions` (`persist: true` keeps the cloned simulator/AVD on stop and resumes by `name`), `GET/PATCH/DELETE /api/sessions/:id` (`PATCH` supports `{ name?, persist? }`; `DELETE ?forget=true` removes a persisted clone), `POST /api/sessions/:id/stop`, `GET /api/sessions/:id/activity?limit=&actor=`, `WS /api/sessions/:id/activity`, `POST /api/sessions/:id/ensure`.
- **Inspection & assertions:** `GET /api/sessions/:id/snapshot`, `GET|POST /api/sessions/:id/diff`, `POST /api/sessions/:id/wait`, `POST /api/sessions/:id/find`, `POST /api/sessions/:id/dismiss-alert`.
- **Input, gestures & launch:** `POST /api/sessions/:id/input`, `WS /api/sessions/:id/input`, `POST /api/sessions/:id/open`, `POST /api/sessions/:id/batch`, direct actions (`tap`, `fill`, `type`, `swipe`, `press`, `scroll`, `longpress`), `POST /api/sessions/:id/pinch`, `POST /api/sessions/:id/edge-swipe`.
- **Device & app inspection:** `GET/POST /api/sessions/:id/device`, `appearance`, `location`, `rotate`, `shake`, `display-info`, `status-bar`, `clipboard`, `biometric`, `push`, `services` (live iOS background-service enable/disable), `clear-data`, `apps`, `vitals` (includes `scope`, `cpuNote`, `cpuCores`, plus iOS `simMemBytes` / `simProcesses`), `container`, `container/file`, `prefs`, `state/{save,restore}`, `web/{eval,console,network}`, `GET /api/sessions/:id/forward` (WS reverse tunnel).
- **Capture & artifacts:** `POST /api/sessions/:id/screenshot`, `GET /api/sessions/:id/screenshots`, `GET /api/sessions/:id/thumbnail`, `GET /api/artifacts/:filename`, `POST /api/sessions/:id/install` (JSON URL or octet-stream upload).
- **Logs, video & recordings:** `GET /api/sessions/:id/logs`, `WS /api/sessions/:id/logs`, `WS /api/sessions/:id/video`, `GET /api/sessions/:id/stream` (MJPEG fallback), `GET /api/recordings`, `GET/DELETE /api/recordings/:id` (+ `/video`, `/thumbnail`, `/logs`, `/markers`, `/crashes`, `/upload`, `/share`).

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for the codebase map, dev workflow, and key invariants, or run `./motex --help` to explore the single dev CLI (`build`, `test`, `fuzz`, `release`, `deploy`, `conformance`, `bench`).

## Roadmap

- [x] Remote daemon access over HTTPS (Cloudflare Tunnel / ngrok / Tailscale)
- [x] **mote viewer** web dashboard (desktop + mobile) with H.264/WebCodecs streaming (up to 60fps on iOS), MJPEG fallback, input, live logs, QR pairing, recordings gallery
- [x] **`mote` CLI** (`host init`, `host start --tunnel`, `host add/list`, `lease`, `ensure`, `open`, `snapshot`, `tap`, `fill`, `scroll`, `swipe`, `longpress`, `wait`, `find`, `diff`, `batch`, `screenshot`, `stop`, `mcp`)
- [x] **Zero-runner native device API** (`ios-ax-tree --daemon`, `ios-hid-input`, `ios-screenshot --daemon`, Android `uiautomator` + `adb`)
- [x] **Warm Simulator Pool** (pre-booted iOS clones)
- [x] **`mote.json` + `mote ensure`** with host build cache, permission pre-grant, and alert auto-dismiss
- [x] **Batch actions** (`POST /api/sessions/:id/batch`, `mote batch`, MCP `session_batch`)
- [x] **Recording controls** (`recordByDefault`, `--record`, `--no-record`, `.mp4` + markers)
- [x] **Live WS device logs** (`os_log` / `logcat`) and one-click drag-drop/URL app install
- [x] **Persisted sessions** (`mote lease --persist --name <name>` on iOS & Android, `mote stop --forget`, MCP `session_lease` `persist`, web UI toggle)
- [x] **Single self-contained Go binary** (`apps/cli/`: CLI + MCP + daemon + `mote attach`/`detach`)
- [x] **Zero-LAN reverse tunnel** (`mote forward`, iOS shared loopback + Android `adb reverse`, credit flow control)
- [x] **Clip-range recording share** (`mote share --from/--to` with rebased markers, vitals, and logs)
- [x] **Device pool manager** (`simctl clone` + Android multi-AVD leasing, idle reaper)
- [x] **Capability negotiation** (`/api/health`, runtime config, inline rename) and deployment at https://mote.now
- [x] **MCP server** (embedded stdio MCP server with native session tools)

## License

[MIT License](LICENSE). See [LICENSE](LICENSE).
