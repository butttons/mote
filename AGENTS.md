# AGENTS.md — mote

Open-source, self-hosted iOS Simulator & Android Emulator host + **mote** viewer (landing page + web UI). Native daemon API (iOS accessibility tree + HID, Android `uiautomator` + `adb`), H.264/WebCodecs streaming with MJPEG fallback, CLI, and MCP.

## Audience & Doc Layout

- `README.md` — human-facing overview, prerequisites, quick start, pairing, and multi-host CLI usage.
- `CONTRIBUTING.md` — minimal contributor guide: `./motex` dev CLI, codebase map, and key invariants.
- `AGENTS.md` (this file) — How-to playbooks, Do/Don't rules, and repo map for coding agents.
- `docs/reference.md` — complete CLI, HTTP/WS API, MCP (tools/prompts/resources), and env/config reference.
- `docs/how-to.md` — copy-pasteable workflow recipes (attach, forward, persist, Expo, Xcode, QA loops, replays, HITL, CI).
- `docs/setup.md` — deep deployment guide (Cloudflare Tunnel, ngrok, launchd, security, troubleshooting).
- `docs/self-hosting-web.md` — deploy the static viewer anywhere.
- `docs/architecture.md` — system overview.
- `docs/design-system.md` — visual principles, shared components, and Paper workflow.

## Developing & Contributing (`./motex`)

Use `./motex` (pure-Go dev CLI at `apps/cli/cmd/motex/`, invoked via the repo-root `./motex` wrapper so it always runs live working-tree code with zero install) as the single entry point for working on this repo — run `./motex --help` or `./motex <cmd> --help` to discover commands and flags recursively:

- `./motex build` — build `apps/web`, sync embedded viewer assets, compile `apps/cli/bin/mote` (`--skip-web` for Go-only rebuilds).
- `./motex verify-bundle` — smoke-test the built binary's bundled viewer and auth-trust rules.
- `./motex test [--web] [--race]` — run Go CLI/daemon tests (plus web typecheck & Vitest with `--web`).
- `./motex fuzz [--time 10s]` — discover and run Go native `Fuzz*` targets.
- `./motex deploy web` — build and deploy `mote.now` via `cf` (never `wrangler`).
- `./motex deploy host [--host mac-mini]` — build `mote`, push to remote host, restart `com.mote.daemon`, verify `/api/health`.
- `./motex release check` / `./motex release notes` — validate `releases.json` sync and generate release notes.
- `./motex conformance` / `./motex bench` — parity/live conformance and benchmark entry points.

Note: `apps/cli/cmd/motex/` is a separate `package main` binary — it adds 0 bytes to `mote` while sharing `apps/cli/go.mod`. Edit `apps/cli/cmd/motex/*.go` directly; `./motex` always runs your live changes without reinstalling.

## How to set up a host & pair a client

1. **Inspect prerequisites:** `mote doctor --json` runs 16 checks (`xcrun-simctl`, `ios-dyld-cache`, `adb`, `ffmpeg`, `swiftc`, `clang`, optional `cloudflared`, `ngrok`, `tailscale`, optional macOS `screen-recording` & `accessibility`, `config`, `hosts`, `daemon`, optional `storage`, `telemetry`). Missing `ios-dyld-cache` prints the exact `xcrun simctl runtime dyld_shared_cache update <runtime>` fix (and warns if macOS is not sharing `__DATA_CONST` across simulator processes). Missing `config` → `mote host init`; missing `daemon` → `mote host start`; missing `ffmpeg` → `brew install ffmpeg`; missing `cloudflared`/`ngrok`/`tailscale` → optional for remote access (`brew install cloudflared|ngrok|tailscale`).
2. **Initialize once:** `mote host init [--port 6080] [--url https://sim.example.com] [--install-launchd]`. Writes `~/.config/mote/config.json` and generates `~/.config/mote/auth-token` (`chmod 600`) if missing. Local-only init prints `http://localhost:<port>/app`; setting `--url` prints the pairing URL (`.../app#pair=<base64url>`) and colleague `mote host add` command. `--install-launchd` writes `~/Library/LaunchAgents/com.mote.daemon.plist` and prints the `launchctl bootstrap` command.
3. **Start the daemon + tunnel:** `mote host start --tunnel [cloudflared|ngrok|tailscale|tailscale-funnel]` (also `--port`, `--host`). Serves `/app`, `/api/*`, and `/api/ws` on one port (default `6080`), waits for tunnel `/api/health` reachability, filters routine `cloudflared`/`tailscale` noise (`MOTE_VERBOSE=1` for full logs), surfaces `ngrok`/`tailscale` errors, and prints the pairing URL + colleague CLI command. Auto-creates missing config/token on first run. Use `mote host pair [--url <public-url>] [--name <name>] [--show-token] [--json]` to re-print pairing info later.
4. **Verify:** `curl -fsS -H "Authorization: Bearer $(cat ~/.config/mote/auth-token)" https://sim.example.com/api/health` → `status: "online"` (`"degraded"` if only one platform is available), `apiVersion: 1`, `capabilities.snapshot: true`.
5. **Pair a client:** open `https://mote.now/app#pair=...` (or your own viewer base via `--url`), or add the host URL + bearer token in the viewer's Host Switcher. The token lives only in the URL `#pair=` fragment; the viewer stores it in `localStorage` (`mote.hosts`, `mote.active-host`) and strips the hash via `history.replaceState`.
6. **Connect a remote CLI/MCP host without printing tokens:** load the token from 1Password/Keychain into `MOTE_AUTH_TOKEN` without echoing it, then `mote host add https://sim.example.com --name mac-mini --token "$MOTE_AUTH_TOKEN"` and check `mote host list` (prints `token: set` / `-`, never the token). Hosts persist in `~/.config/mote/hosts.json` (`[{ "name?", "url", "token?" }]`, `0600`). `MOTE_HOSTS=https://a,https://b` overrides the file; `MOTE_URL` / `MOTE_AUTH_TOKEN` target a single host. `mote lease` probes all hosts in parallel and picks the least-loaded / warmest.
7. **MCP:** configure clients to run `mote mcp` (embedded in the single Go binary) with the same `MOTE_HOSTS` / `~/.config/mote/hosts.json` / `MOTE_URL` + `MOTE_AUTH_TOKEN` config.

## How to install & launch an Expo / React Native app

1. Add `mote.json` at the repo root (discovered from cwd or nearest parent):
   ```json
   {
     "ios": { "bundleId": "com.example.app", "easProfile": "preview-simulator" },
     "android": { "packageId": "com.example.app", "easProfile": "preview-simulator" },
     "autoDismissAlerts": true,
     "grantPermissions": true
   }
   ```
2. Lease: `mote lease --platform ios --name "<fresh-run-name>" --json` → capture `sessionId` + `viewUrl`. Claims the warm simulator pool in <1 s when ready; otherwise cold-clones + boots.
3. Bootstrap from inside the repo: `mote ensure <sessionId>`. It reads session state (`installedUserApps[]`, `foregroundApp`), installs only if missing, launches, pre-grants permissions, and auto-dismisses system alerts.
4. Build resolution: `ensure` runs `eas build:list --platform <ios|android> --profile <easProfile> --status finished --limit 1 --json --non-interactive` (or uses the `eas` binary) and installs the latest finished build's `buildUrl`. The host caches artifacts by URL hash in `~/.cache/mote/builds/<sha256(url)>/` (~2 s repeat vs ~100 MB download). Override with `--app`, `--profile`, `--url`, `--cwd`.
5. Launch separately with `mote open <sessionId> <bundleId-or-url>`. For JS-only changes to a `preview-simulator` build, publish to the `preview` channel; for live Metro use `development-simulator` + `mote open <id> "exp+<scheme>://expo-development-client/?url=<encoded-tunnel>"` (never `?__expo_url=`).

## How to build, install & launch a raw Swift / Xcode iOS app

1. Inspect the scheme/bundle ID and check the host iOS runtime version (from `mote doctor --json` on the host, or `GET /api/devices`).
2. Build for the simulator:
   ```bash
   xcodebuild -scheme <Scheme> -sdk iphonesimulator \
     -destination 'generic/platform=iOS Simulator' \
     -configuration Debug -derivedDataPath /tmp/<app>-derived build
   ```
   If the project's deployment target is newer than the host runtime, lower it at build time: `IPHONEOS_DEPLOYMENT_TARGET=<host-major.minor> xcodebuild ...` (e.g. project 26.5 on a host running iOS 26.4 → build with `IPHONEOS_DEPLOYMENT_TARGET=26.0`).
3. Add `mote.json` **without** `easProfile`:
   ```json
   { "ios": { "bundleId": "app.example.app" }, "autoDismissAlerts": true, "grantPermissions": true }
   ```
   (`mote ensure` cannot download a raw Xcode build; install it yourself and let `ensure`/`open` launch it.)
4. Install the built `.app` (auto-archived to `.app.tar.gz` preserving symlinks and permissions) or `.apk` using `mote install`:
   ```bash
   mote install "$SESSION_ID" /tmp/<app>-derived/Build/Products/Debug-iphonesimulator/<App>.app --launch
   ```
   (Raw HTTP API fallback: `tar -czf /tmp/<App>.app.tar.gz -C /tmp/<app>-derived/Build/Products/Debug-iphonesimulator <App>.app` and `curl -fsS -X POST "https://sim.example.com/api/sessions/$SESSION_ID/install" -H "Authorization: Bearer $MOTE_AUTH_TOKEN" -H "Content-Type: application/octet-stream" -H "X-Filename: <App>.app.tar.gz" --data-binary @/tmp/<App>.app.tar.gz`.)
   `?filename=<name>` is also accepted; uploads can be `.app` directories, `.tar.gz`/`.tgz`/`.zip` containing a `.app`, or a `.apk`. Works from any machine without local Xcode; the viewer also accepts drag-and-drop.
5. Verify: `mote open <sessionId> <bundleId>` then `mote snapshot <sessionId>` (expect `@e1..@eN` refs and `foregroundApp` = bundle ID).

## How to persist login state across sessions (iOS & Android)

- Lease with `--persist --name <name>` (or `persist: true` on `POST /api/sessions` / MCP `session_lease`). `mote stop <id>` shuts down and keeps the clone — a cloned simulator on iOS or a cloned writable AVD on Android (protected from `mote prune` and orphan reaping via `persisted-sessions.json`).
- The next lease with the same `platform`, `name`, and `persist: true` boots that clone back up with `resumed: true` (apps, logins, Keychain/Keystore, permissions intact).
- Toggle via `PATCH /api/sessions/:id { "persist": true|false }`; permanently remove the clone with `mote stop <id> --forget` (`DELETE /api/sessions/:id?forget=true`).
- For lightweight single-app data snapshots (without Keychain/Keystore or system permissions), `mote state save|restore [sessionId] <name> <app> [--launch]` remains available.

## How to run the fast agent UI loop

- **Lease:** `mote lease --platform <ios|android> [--device <template>] --name <run> --idle 30m [--record|--no-record] --json`. Use a fresh unique name per run; each lease is an isolated clone. `idleTimeoutSec` is only a safety net.
- **Bootstrap:** `mote ensure <sessionId>` (Expo via `mote.json`; `--url` forces reinstall and returns `alreadyInstalled: false`, `replaced: true`) or `mote open <sessionId> <bundle-or-url>` (`--force-stop` on Android).
- **Zero-LAN tunnel:** `mote forward [sessionId] <port...> [--host <name|url>] [--auto-port] [--json]` forwards local ports over Mote's WS tunnel (iOS shared loopback, Android `adb reverse`; verified end-to-end on real iOS and Android sessions over a remote `wss://` tunnel). Controlled by `forwardEnabled` / `MOTE_FORWARD_ENABLED` (default `true`, `capabilities.forward`).
- **Logs & vitals:** `mote logs [sessionId] [--app <pkg>] [--tag <tag>] [--grep <substr>] [--json]` prints plain text by default (`--json` preserved). `mote vitals` reports `scope` (`"app"` on iOS, `"emulator"` on Android), `cpuNote`, `cpuCores`, plus `simMemBytes` (whole-simulator `phys_footprint`) and `simProcesses` (`launchd_sim` tree count) on iOS.
- **iOS simulator slimming:** Cloned iOS simulators are slimmed pre-boot by default (`iosSlimMode: "slim"`, configurable via `PATCH /api/config` or `MOTE_IOS_SLIM_MODE=off|slim|auto`, `MOTE_IOS_SLIM_EXCEPT`, `MOTE_IOS_SLIM_KEEP`), with post-clone symlink/plist rebasing and transient cache cleanup. Use `"auto"` to load non-essential services on demand (`libauto.dylib`), or `POST /api/sessions/:id/services` (`{"action":"enable"|"disable","services":[...]}`) to toggle categories/daemons live without rebooting.
- **Inspect:** `mote snapshot <sessionId>` → `@e1..@eN` refs + roles, labels, values, frames (plus `foregroundApp`, `installedUserApps[]`). On Android, `foregroundApp` is inferred from the AX tree when `dumpsys` is empty or stuck on a launcher; on iOS, a wedged `CoreSimulatorBridge` returning an empty unlabeled root is auto-restarted (with cooldown).
- **Act with settle:** `mote tap|press|click <id> <@ref|selector|x y> [--settle]`, `mote fill <id> <@ref|selector> <text> [--settle]`, `mote scroll <id> <up|down|left|right|top|bottom|refresh> [amount] [--settle]`, `mote swipe`, `mote longpress`, `mote type`, `mote back`, `mote home`. `--settle` returns a UI diff + fresh elements — prefer it over extra snapshots. Refs go stale after mutations.
- **Wait/assert:** `mote wait <id> text "..." [--timeout 10000] | absent "..." | selector ...`, `mote find <id> text "..." exists`, `mote find <id> <selector>`, `mote diff <id>`.
- **Batch:** `mote batch <id> '<actions-json>'` (or `--file`/`--stdin`) — 1–100 actions in one `POST /api/sessions/:id/batch` round trip (`tap`, `fill`, `scroll`, `longpress`, `swipe`, `text`/`type`, `key`, `button`, `home`/`back`, `wait`, `snapshot`, `find`, `diff`, `open`, `screenshot`); `--continue-on-error` optional.
- **Capture:** `mote screenshot <id> --out|-o /tmp/shot.png`.
- **Always stop:** `mote stop <id>` (alias `close`) on success, failure, or abort; verify with `mote status`.
- **Surfaces:** repo binary `apps/cli/bin/mote` (build with `./motex build`; pure Go stdlib), Homebrew (`brew install butttons/tap/mote`), install script (`curl -fsSL https://mote.now/install.sh | sh`), MCP `mote mcp`, or the HTTP/WS API. `--json` works on every command. Prefer refs/selectors over coordinates.

## How to handle permissions, ATT alerts & popups

- Set `grantPermissions: true` and `autoDismissAlerts: true` in `mote.json` (both default to enabled in `mote ensure`; override per call with `--grant-permissions`/`--no-grant-permissions`, `--auto-dismiss-alerts`/`--no-auto-dismiss-alerts`).
- On install the daemon pre-grants permissions: iOS `xcrun simctl privacy <udid> grant all <bundleId>`; Android best-effort `adb shell pm grant`.
- With `autoDismissAlerts: true` the daemon inspects snapshots for known blocking alerts, taps the highest-priority button via native HID, and records each dismissal in session activity + `markers.json` (returned as `dismissedAlerts`): priority `Ask App Not to Track` (ATT) → `Allow While Using App` / `While using the app` → `Allow` → Expo Dev Client welcome `Continue`.
- **Apple excludes ATT from `simctl privacy grant all`** — the "Ask App Not to Track" prompt can still appear after pre-granting, so rely on `autoDismissAlerts` (or a manual `mote find ... exists` + `tap` check) rather than assuming `grant all` handled it.

## How to collaborate with a human (HITL)

- Share the session URL (`https://mote.now/app/<host>/sessions/<id>`) and keep the session running. In the viewer the human switches the rail from **View only** (watch) to **Interact** (control) to tap/type directly.
- Every action is actor-tagged: HTTP/CLI/API actions are `agent`, WebSocket/viewer input is `human`, lifecycle events are `system`; recording markers carry the same actor.
- Read who did what: `mote activity <sessionId> [--limit N] [--actor human|agent] [--json]` prints lines like `[human] 15:04:05 tap @e3 "Continue"` vs `[agent] ...` vs `[system] ...`. API: `GET /api/sessions/:id/activity?limit=&actor=` → `{ sessionId, activity }`; MCP: `session_activity`.
- While a human is interacting, pause autonomous taps, read `mote activity <id> --actor human` to see what changed, then snapshot before resuming. Don't stop a session the human is actively using without asking.

## How to record & share replays

- Host-wide default: `recordByDefault` (default `false`, env `MOTE_RECORD_BY_DEFAULT`) via `PATCH /api/config {"recordByDefault": true}` or the viewer Settings toggle.
- Per lease: `mote lease --record` forces recording on; `--no-record` forces it off (an explicit `record` boolean on `POST /api/sessions` always wins over the host default).
- `mote stop <id>` finalizes the `.mp4` + `markers.json` (timed, actor-tagged activity markers) under `MOTE_RECORDINGS_DIR` (default `~/.local/share/mote/recordings`); retention `recordingRetentionDays` default `7` days (`0` = keep forever).
- Share/browse: `https://mote.now/app/<host>/recordings/<id>` (Recordings gallery under Sessions | Recordings); API `GET /api/recordings`, `GET /api/recordings/:id`, `/video`, `/thumbnail`. Trim on share with `mote share <recordingId> [--from|--start <ts>] [--to|--end <ts>]` (rebases markers, vitals, and logs; timeout/gateway errors hint to trim). Verified end-to-end on real iOS and Android recordings over a remote `wss://` tunnel.
- Recording is not finalized until the session is stopped.

## How to self-host the Web UI

- `apps/web` is a 100% static Vite SPA (landing page `/` + viewer `/app`); no server runtime. Build: `pnpm install && pnpm --filter @mote/web build` → `apps/web/dist`.
- **Releases deploy `mote.now` and the telemetry collector too:** the release workflow (`v*` tags) bundles `apps/web/dist` into the binaries, runs `cf deploy ./dist`, and then deploys `apps/telemetry` (`t.mote.now`) with the `CLOUDFLARE_API_TOKEN` and `CLOUDFLARE_ACCOUNT_ID` repository secrets, so the site, collector and binary never drift. The token needs only Workers Scripts Write and Account Settings Read on the account, plus Workers Routes Write, DNS Write and Zone Read on the `mote.now` zone.
- **Deploy `mote.now` (always use `./motex deploy web`, NEVER `wrangler`):** run `./motex deploy web` (executes `vite build && cf deploy ./dist --profile personal` using `apps/web/cloudflare.config.ts`). Do not run bare `cf deploy` without `./dist` (a stale `.cloudflare/output` directory will silently re-upload old assets).
- **Vercel / Netlify / any static host:** publish `apps/web/dist` and add an SPA rewrite `/* → /index.html` (200); no build command needed if uploading prebuilt `dist`.
- Point pairing links at your viewer with `mote host init --url https://mote.example.com` or `MOTE_VIEW_URL` (use `mote host pair` to re-print anytime). Daemon CORS defaults to `*` (`MOTE_CORS_ORIGIN`); set an explicit origin to lock it down.
- Local preview: `pnpm --filter @mote/web preview` (proxies `/api` to `MOTE_API_URL`, default `http://127.0.0.1:6080`).

## How to keep the CLI, API and MCP in parity (Zero-Drift Rule)

- **Single API Surface:** `apps/cli/internal/daemon/server.go` is the sole HTTP/WS source of truth; `apps/cli/internal/mcp/route_coverage.go` (`mcp.RouteCoverage()`) is the canonical MCP-tool-to-route map; `apps/cli/internal/cli/parity.go` (`parityRegistry`) maps every daemon capability across HTTP/WS, CLI, and MCP.
- **Mechanical gate (`./motex test` / `go test ./internal/cli`):** `apps/cli/internal/cli/parity_test.go` extracts every HTTP and WebSocket route directly from `daemon/server.go` and asserts 100% classification between `mcp.RouteCoverage()` and `nonMCPRoutes` (zero duplicates, zero overlap, zero stale or unclassified routes), plus 1:1 agreement across `mcp.ToolNames()`, `parityRegistry`, `cli.go` dispatch, and `help.go`. `./motex conformance --check-parity` enforces CLI conformance coverage on top.
- **Adding a capability:** add the daemon route in `daemon/server.go`, map it in `mcp.RouteCoverage()` (or classify it in `nonMCPRoutes` with a reason if intentionally excluded), add one row to `parityRegistry`, wire the CLI command (`apps/cli/internal/cli/` + `help.go`), and add the MCP tool (pass-through endpoints go in `apps/cli/internal/mcp/mcp_forward.go`'s `mcpForwardTools`). `/api/health` `capabilities` (host flags + per-platform `platforms.ios|android`) tells clients what is supported before they call.

## How to reclaim host disk (`mote prune`)

- `mote prune --dry-run [--host <name|url>]` reports; without flags it removes stale `$TMPDIR/mote-*` files, expired artifacts/recordings, orphaned `mote-*` simulator clones (never `mote-template-*` golden devices, active sessions or warm-pool devices) and stale build-cache staging dirs. Opt in to cached builds, native helpers and saved states with `--builds`, `--native`, `--states` plus `--older-than 7d` (or `--all`). API: `POST /api/prune`; MCP: `host_prune`.

## How to refresh golden templates & recycle the warm pool (zero SSH)

- List template status: `mote template list [--host <name|url>] [--json]` (`GET /api/templates`, MCP: `host_templates`).
- Promote an active iOS clone session into `mote-template-<device>-<runtime>` and recycle the warm pool:
  1. `mote lease --platform ios --device "iPhone 17 Pro" --no-pool --json`
  2. `mote ensure <sessionId>` (+ optional login/setup taps)
  3. `mote template promote <sessionId> [--no-recycle] [--host <name|url>] [--json]` (`POST /api/templates/promote`, MCP: `host_template_promote`).
- Delete a golden template and recycle the pool: `mote template reset --device <name|id> [--runtime <ver>] [--no-recycle] [--host <name|url>] [--json]` (`POST /api/templates/reset`, MCP: `host_template_reset`).
- Recycle warm-pool clones only: `mote pool recycle [--device <name|id>] [--runtime <ver>] [--host <name|url>] [--json]` (`POST /api/warm-pool/recycle`, MCP: `host_pool_recycle`).

## How to pick a device, runtime and host

- `mote lease --device <name|id|udid> [--runtime 26.4] [--host <name|url>]`. Zero matches → `DEVICE_NOT_FOUND`; several matches (same name on two runtimes, or several iPhones with no `--device`) → `DEVICE_AMBIGUOUS` with candidates (`id`, `name`, `runtime`, `udid`). `pinnedDevices` in host config restricts `/api/devices` and default selection per platform; `deviceLabels` adds a `label` to each device.

## How to read only part of the accessibility tree

- `mote snapshot <id> --role button --text-contains "Allow" --id <identifier> --max-nodes 5 --in-viewport`. Refs stay valid. JSON includes `totalElements`, `matched` and `truncated` (the native reader stops at 2500 iOS / 4000 Android nodes). When the frontmost app tree is empty because a SpringBoard alert (notification/location/ATT prompt) covers it, iOS snapshots fall back to screenshot OCR (Vision) so the alert buttons are visible, tappable and auto-dismissable.

## Do / Don't

**Do**

- DO use native `mote` (`apps/cli/bin/mote`, installed `mote`, `mote mcp`, or the HTTP/WS API) for all device interaction.
- DO lease with a fresh unique `--name` per run and always `mote stop <sessionId>` on success, failure, or abort (install a `trap cleanup EXIT` in scripts).
- DO run `mote ensure` from inside the repo so it finds `mote.json`; keep `easProfile: "preview-simulator"` for standalone Expo QA builds.
- DO pass `--settle` to actions, prefer `@ref`s / semantic selectors (`label=…`, `id=…`, `role=…`) over coordinates, and use `wait` / `find ... exists` for transitions.
- DO match raw Xcode builds to the host iOS runtime via `IPHONEOS_DEPLOYMENT_TARGET`, and upload `.app.tar.gz` with the `X-Filename` header.
- DO load `MOTE_AUTH_TOKEN` from 1Password/Keychain without echoing it; let `mote host add` persist it to `~/.config/mote/hosts.json` (0600); check with `mote host list` (prints `set`/`-`, never the token).
- DO keep `grantPermissions: true` and `autoDismissAlerts: true`; remember ATT is not covered by `simctl privacy`.
- DO record important runs (`--record` / `recordByDefault`) and share `/app/<host>/recordings/<id>`.
- DO verify the viewer at both desktop (`1440px`) and mobile (`390px`) widths when touching `apps/web`.
- DO use `effect/ui/kit` headless primitives (`Dialog`, `Tabs`, `ToggleGroup`, `Toolbar`, `Tooltip`) for interactive web controls.

**Don't**

- DON'T print, echo, log, commit, or paste `MOTE_AUTH_TOKEN`, tunnel credentials, or E2E credentials (never `set -x` while loading them; never put tokens in logged URLs — use `Authorization: Bearer` headers).
- DON'T hardcode personal domains, tunnel IDs, vault IDs, emails, or company names in this public open-source repo — use placeholders (`sim.example.com`, `<token>`), env vars, or config files.
- DON'T use a contributor's local simulator for automated QA when a shared/remote host is available; local simulators are for interactive dev / live Metro.
- DON'T rely on idle reaping as cleanup or leave leases running.
- DON'T reuse stale `@ref`s after a mutation or hardcode pixel coordinates when a ref/selector exists.
- DON'T use the legacy `exp+<scheme>://?__expo_url=...` deep link (the dev client ignores it) — use `exp+<scheme>://expo-development-client/?url=<encoded>`.

## Repo Map & Core Components

- `apps/cli/internal/daemon/` (embedded in `apps/cli/bin/mote`) — Go host service: simulator pool (`xcrun simctl` + `adb`/`emulator`), session leases, idle auto-stop, event/artifact streaming, H.264/WebCodecs video, `/logs`, warm pool, recordings (`recordByDefault`, retention), build cache (`~/.cache/mote/builds`), permission pre-grant + alert auto-dismiss (ATT, iOS 26 `"Open in ...?"`, Android permission-controller, Expo Dev Client), native helpers (`apps/cli/internal/daemon/native/ios-*.m`), and embedded stdio MCP server.
  - `GET /api/health` returns `host`, `status`, `version`, `apiVersion: 1`, `capabilities: { videoWs, wsInput, logs, logsWs, install, config, renameSession, recordings, snapshot, forward }`, `activeSessions`, `maxSessions`.
  - `GET /api/config` and `PATCH /api/config` support `maxSessions` (clamped 1–16), `recordingRetentionDays` (0 = keep forever), `recordByDefault`, `forwardEnabled`, `defaultIdleTimeoutSec`, `warmPoolSize`, `warmPoolDevices`; settings persist in `~/.config/mote/config.json`.
  - Expired recordings older than `recordingRetentionDays` are cleaned from the artifacts directory on startup and periodically.
  - `PATCH /api/sessions/:id` (`{ name }`, trimmed/non-empty) renames a session.
- `apps/web/` (`@mote/web`) — single Vite SPA: landing page at `/`, dashboard/viewer at `/app`, `/app/:domain/sessions/:id`, `/app/:domain/recordings/:id`, `/app/:domain/settings`, `/terms`, `/privacy`; deployed as the static Cloudflare Worker `mote` at `https://mote.now` via `./motex deploy web` (`cf deploy ./dist --profile personal` + `cloudflare.config.ts`). No custom Worker JS.
  - Landing assets in `apps/web/public/` (`favicon.svg`, `apple-touch-icon.png`, `og.png`, `llms.txt`, `icon.svg`, `404.html`).
  - Features: capability negotiation, changelog modal, editable host nicknames, `maxSessions` stepper, Settings page, inline session rename, live logs drawer, H.264/WebCodecs + MJPEG fallback, touch-dot interact cursor, View only / Interact rail modes, recordings gallery + player.
- `apps/cli/` — single self-contained pure-Go stdlib binary (`apps/cli/bin/mote`, module `github.com/butttons/mote/apps/cli`) bundling CLI + MCP server + daemon: `daemon`/`up`, `host init|start|add|list`, `attach`/`detach`, `doctor`, `status`, `lease`, `ensure`, `open`, `snapshot`, `tap`/`fill`/`scroll`/`swipe`/`longpress`/`type`/`back`/`home`/`lock`/`unlock`, `wait`, `find`, `diff`, `activity`, `batch`, `screenshot`, `stop`, `recordings`, `mcp`. Config lives in `~/.config/mote/` (`auth-token` 0600, `config.json`, `hosts.json`). Default pairing URL: `https://mote.now/app#pair=...`.

## Where the viewer is served & when the token is skipped

- The viewer is bundled into the binary (`go:embed`, `apps/cli/internal/webui/assets`). Build it with `./motex build` (syncs `apps/web/dist` into `apps/cli/internal/webui/assets`, then compiles `apps/cli/bin/mote`); the release workflow uses `./motex build --web-only` before cross-compiling, and CI/release smoke-test the result with `./motex verify-bundle`. A plain `go build` has no bundle; `MOTE_WEB_DIST_DIR` (a built `apps/web/dist`) replaces it.
- The daemon serves `/app` only for `localhost`/loopback and private-LAN `Host`s (`192.168.x`, `10.x`, `172.16–31.x`, `*.local`). Any other hostname (a tunnel) is API-only: `/` and `/app` return 404 and the viewer comes from `https://mote.now/app/<host>/sessions` after pairing.
- `/api` skips the bearer token only when the peer is loopback, `Host` is localhost/127.x/::1, no forwarding headers (`X-Forwarded-*`, `CF-*`) are present, and `Origin` is absent or same-origin. LAN and tunnel access always need the token (pair once via the `#pair=` link). `MOTE_LOCAL_TRUST=0` disables the skip.
- Viewer URLs are `/app/:domain/...` where `:domain` is the host's `host[:port]` (`localhost` for the same-origin daemon): `/app/<domain>/sessions[/:id]`, `/recordings[/:id]`, `/settings`. `/app` alone forwards to the active host's sessions.

## Hard Rules

1. **Zero org/personal hardcoding:** This is a public open-source repo. Never hardcode personal domains, tunnel IDs, 1Password vault IDs, emails, or company names in source code, defaults, or examples. Use placeholders (`sim.example.com`, `<token>`) and env vars / config files. GitHub links point to `https://github.com/butttons/mote`; the public viewer lives at `https://mote.now`.
2. **Never print or commit secrets:** Never log or commit `MOTE_AUTH_TOKEN`, Cloudflare tunnel credentials, ngrok tokens, or test account credentials.
3. **Native-first, don't rebuild what exists:** Device control is native to the daemon (iOS `ios-ax-tree.m` + `ios-hid-input.m` + `ios-screenshot.m`, Android `uiautomator` + `adb`). The CLI, MCP, and viewer are the client surfaces.
4. **Desktop + Mobile first for the viewer:** Every viewer screen must work cleanly on both desktop (`1440px`) and mobile (`390px`) viewports.
5. **Single daemon contract:** The embedded Go daemon listens on one port (`MOTE_PORT`, default `6080`) and serves `/app` (web UI, local/LAN hosts only), `/api/*`, and `/api/ws`. `/` redirects to `/app`.
6. **Pairing security:** Pairing links carry `#pair=<base64url(JSON)>` (`{ url, token?, name? }`) in the URL fragment only, on `/app#pair=...` (default `https://mote.now/app#pair=...`). The viewer must decode, save/activate the host in `localStorage` (`mote.hosts`, `mote.active-host`), and strip the hash with `history.replaceState` on boot.
7. **Clean env/config names:** Use `MOTE_*` env vars and `~/.config/mote/` only — never legacy config prefixes or directories.
8. **Graceful version handling:** The viewer reads `version`, `apiVersion`, and `capabilities` from `/api/health`. Missing `videoWs` auto-falls back to MJPEG; missing `logs` shows a muted notice; missing `config`/`renameSession` hides edit controls.
9. **Use `effect/ui/kit` primitives for interactive web UI controls:** Always use `effect/ui/kit` headless primitives (such as `Dialog`, `Tabs`, `ToggleGroup`, `Toolbar`, `Tooltip`) instead of hand-rolling ARIA, focus, or keyboard logic.

## Key External Primitives & Env

- **Auth:** `MOTE_AUTH_TOKEN` protects `/api/*` and `/api/ws?token=`; media/artifact URLs use `?token=`. Local requests to `localhost` skip it unless `MOTE_LOCAL_TRUST=0`; `MOTE_TRUSTED_ORIGINS` (default `https://mote.now`) lists extra viewer origins trusted for local requests; `MOTE_WEB_DIST_DIR` overrides the bundled viewer.
- **Tunnels:** `cloudflared` quick tunnel (`--tunnel` / `--tunnel cloudflared`) or `ngrok http <port> --log stdout --log-format json` (`--tunnel ngrok`). One ingress hostname → `http://127.0.0.1:6080` covers everything.
- **iOS isolation:** `xcrun simctl clone <template-udid> mote-<id>` for fast ephemeral clones; `xcrun simctl delete <udid>` on teardown. Warm pool keeps pre-booted clones ready (`MOTE_WARM_POOL_SIZE`, default `1`; `MOTE_WARM_POOL_DEVICES`).
- **Android isolation:** `emulator -avd <name> -read-only` (or pooled AVDs) on distinct console ports (`emulator-5554`, `emulator-5556`, …).
- **CLI multi-host config:** `MOTE_HOSTS` (comma-separated URLs) overrides `~/.config/mote/hosts.json` (`[{ name?, url, token? }]`), falling back to `MOTE_URL` / `http://127.0.0.1:6080`.

## MCP Setup

Configure MCP clients to run `mote mcp` (embedded in the single Go binary) with the same `MOTE_HOSTS` / `~/.config/mote/hosts.json` / `MOTE_URL` + `MOTE_AUTH_TOKEN` config as the CLI:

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

The MCP server advertises `tools` (`listChanged: true`), `prompts`, and `resources` (protocol `2025-11-25`, compatible back to `2024-10-07`) plus top-level `instructions`. `apps/cli/internal/cli/parity.go` tracks HTTP/CLI/MCP-tool parity only; prompts and resources live in `apps/cli/internal/mcp/mcp_prompts_resources.go`.

- **Prompts:** `qa_app` (`app*`, `flow*`, `platform`, `device`, `record`), `inspect_screen` (`sessionId*`, `hostUrl`, `focus`), `expo_simulator_workflow` (`bundleId*`, `repoPath`, `platform`, `mode`, `scheme`, `metroUrl`), `ios_xcode_build_install` (`scheme*`, `bundleId*`, `appName`, `deploymentTarget`, `sessionId`). Missing required args or unknown prompts return `-32602`.
- **Resources** (`resources/list` is static; `resources/read` fetches live data without leaking tokens): `mote://guide` (`text/markdown`), `mote://hosts`, `mote://status`, `mote://devices`, `mote://sessions` (`application/json`). Unknown URIs return `-32002`; upstream read failures return `-32000`.

## Dev, Tests & Deploy

Always use `./motex` as the single entry point (never manual `pnpm --filter @mote/web run deploy` or ad-hoc `go build` commands):

```bash
./motex test --web --race     # Go unit tests + web typecheck & Vitest
./motex build                 # Build web, bundle viewer, compile apps/cli/bin/mote (--skip-web / --web-only)
./motex verify-bundle         # Smoke-test bundled viewer & auth-trust rules
./motex conformance --check-parity  # Verify 100% CLI/MCP/HTTP parity
./motex deploy web            # Build and deploy https://mote.now via cf (never wrangler)
./motex deploy host --host mac-mini # Build, upload, restart com.mote.daemon, verify /api/health
```

- Self-hosting web notes: see `docs/self-hosting-web.md`.
