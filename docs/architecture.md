# Architecture

`mote` turns a macOS host (e.g. a 32 GB Apple Silicon Mac Mini) into a multi-session mobile simulator farm with a single self-contained Go binary (CLI + MCP + daemon), instant phone pairing, and a live web viewer.

## Monorepo Layout (3-part architecture)

| Part | Path | Responsibility |
|---|---|---|
| **CLI / Daemon** | `apps/cli` | Single zero-dep Go binary (CLI + embedded MCP + HTTP/WS daemon): CLI (`host init|start|add|list`, `daemon`/`up`, `attach`/`detach`, `lease`, `ensure`, `forward`, `status`, `stop`, `screenshot`, `recordings`, `share`, `logs`, `vitals`, `lock`/`unlock`, `wait idle`, `clear-data`, `appearance`, `location`, `push`, `batch`, `skill`), embedded HTTP/WS daemon (simulator pool, sessions, reverse TCP tunnel mux, H.264/MJPEG streaming, logs, artifacts, recordings with `markers.json` + `logs.ndjson`, auto-screenshots), and embedded stdio MCP server (`mote mcp`) |
| **Drivers** | `apps/cli/internal/daemon/native/` + `simslim/` | Embedded (`//go:embed`) native platform shims (Obj-C/Swift for iOS CoreSimulator/CoreDevice — `ios-ax-tree.m`, `ios-hid-input.m` including `dtuhidd` keyboard transport, `ios-screenshot.m`, `ios-video-stream.m`) and native iOS simulator slimming (`simslim` — pre-boot `disabled.plist`, `libauto.dylib` on-demand services, post-clone symlink/cache hygiene, `dyld` shared cache diagnostics), compiled once on first run into `~/.cache/mote/native/<sha256>`; Android uses `adb`/`emulator`/`uiautomator` |
| **Web** | `apps/web` | Static Vite live viewer & replay player UI: landing page at `/`, viewer dashboard at `/app` + `/app/:domain/sessions/:id`, recordings gallery/player; deployed as static Cloudflare Worker `mote` at `https://mote.now` (no custom Worker JS) |
## System Overview

| Layer | Responsibility | Underlying Tool |
|---|---|---|
| **Device Control & Remote Transport** | Native zero-runner API: accessibility tree snapshots, `tap`/`fill`/`type`/`open`/`screenshot`, HTTP/WS with bearer-token auth | iOS `ios-ax-tree.m` + `ios-hid-input.m` + `ios-screenshot.m`; Android `uiautomator` + `adb` |
| **Simulator Lifecycle & Pool** | Boot, clone, lease, isolate per PR/session, wipe, and auto-stop idle simulators | `xcrun simctl` (iOS), `adb` / `emulator` (Android) |
| **Viewer (Web UI)** | Landing page, sessions dashboard, live H.264/WebCodecs or MJPEG viewport, activity rail, logs drawer, screenshots, Host Switcher, QR pairing, changelog | Effect UI + Vite SPA + Cloudflare static assets |
| **CLI & Multi-Host Pool** | Host setup wizard, tunnels, QR pairing, host registry, least-loaded lease selection | `apps/cli` |
| **Secure Exposure** | HTTPS ingress from anywhere without opening router ports | Cloudflare Tunnel / ngrok / Tailscale (+ optional Cloudflare Access) |

## Single Daemon Process

The daemon listens on one HTTP/WS port (`MOTE_PORT`, default `6080`) and serves:

- `/app` and `/app/*` → built viewer SPA (from `apps/web/dist`); `/` redirects to `/app`
- `/api/*` and `/api/ws` → sessions, devices, health, screenshots, logs, streams, live events
- `/api/sessions/:id/video` → WebSocket H.264/JPEG stream (low-latency H.264 with WebCodecs, up to 60fps on iOS)
The embedded Go daemon serves the native device stack directly (no Node runtime, no XCUITest runner). One Cloudflare Tunnel / ngrok / Tailscale ingress rule for `sim.example.com -> http://127.0.0.1:6080` covers everything.

## Health, Capabilities & Runtime Config

`GET /api/health` returns:

```json
{
  "host": "mac-mini",
  "status": "online",
  "version": "0.1.0",
  "apiVersion": 1,
  "capabilities": {
    "videoWs": true,
    "wsInput": true,
    "logs": true,
    "logsWs": true,
    "install": true,
    "config": true,
    "renameSession": true,
    "recordings": true,
    "snapshot": true,
    "wsRpc": true,
    "deviceOverrides": true,
    "deviceControl": true,
    "forward": true,
    "platforms": { "ios": { "...": true }, "android": { "...": true } }
  },
  "activeSessions": 0,
  "maxSessions": 4
}
```

- `GET /api/config` returns persisted host settings (`maxSessions`, `recordingRetentionDays`, `recordByDefault`, `forwardEnabled`, `defaultIdleTimeoutSec`, `warmPoolSize`, `warmPoolDevices`, `pinnedDevices`, `deviceLabels`, `iosSlimMode`, `iosSlimExcept`, `iosSlimKeep`, etc.). `PATCH /api/config` accepts a partial update, clamps `maxSessions` to 1–16, validates `iosSlimMode` (`"off"` | `"slim"` | `"auto"`, default `"slim"`), treats `recordingRetentionDays: 0` as keep-forever, updates runtime capacity, and saves to `~/.config/mote/config.json`.
- `GET /api/sessions/:id/forward` upgrades to a multiplexed binary WebSocket reverse tunnel (`apps/cli/internal/forward/`) so remote simulators/emulators reach developer-local `127.0.0.1:<port>` with zero LAN/VPN (`forwardEnabled: false` / `MOTE_FORWARD_ENABLED=0` returns `403 FORWARD_DISABLED`).
- `PATCH /api/sessions/:id` accepts `{ "name": "..." }`, trims it, rejects empty names, and publishes `session.updated`.
- The viewer reads this metadata to negotiate features: missing `videoWs` auto-falls back to MJPEG without an error, missing `logs` shows a muted update notice, and missing `config`/`renameSession` hides edit controls.
- `releases.json` is the single source of truth for both the viewer Changelog modal and GitHub Release notes (`./motex release check` + `./motex release notes`).

## Security Model

- **API and WebSocket:** `MOTE_AUTH_TOKEN` protects `/api/*` and `/api/ws` (`?token=` or bearer); media/artifact URLs accept `?token=` for `<img>` rendering.
- **Pairing links:** `/app#pair=<base64url(JSON)>` carries `{ url, token?, name? }` in the URL fragment only. The viewer decodes it on boot, upserts the host into `localStorage` (`mote.hosts`), activates it (`mote.active-host`), and strips the hash with `history.replaceState` so the token never reaches a server or browser history. Default pairing URL: `https://mote.now/app#pair=...`.
- **Viewer:** Can sit behind Cloudflare Access (email/IdP allowlist) or a private Tailscale tailnet; `MOTE_CORS_ORIGIN` restricts browser API origins.
- **Cloudflare Universal SSL note:** Use single-level subdomains (`sim.example.com`), not two-level subdomains (`view.sim.example.com`).

## Parallel Sessions

- **iOS:** Maintain a clean base template simulator (e.g. `iPhone 17 Pro`). On `lease`, run `xcrun simctl clone` to create an isolated instance named `mote-<sessionId>` with its own UDID and app container, sanitize copied transient caches and rebase any source-UDID symlinks/plists, apply pre-boot slimming (`iosSlimMode`: `"slim"` disables ~120 non-essential background daemons via atomic host-side `disabled.plist`, cutting idle RAM by ~65% and cold boot by ~38%; `"auto"` wraps them with embedded `libauto.dylib` so services start on demand when an app asks; `"off"` boots stock), and boot. On `stop` or idle timeout, `shutdown` and `delete`. Live background service toggling is also available via `POST /api/sessions/:id/services`.
- **Android:** Boot an AVD with `-read-only` (or assign from a small pre-created AVD pool) so concurrent instances run on separate serials (`emulator-5554`, `emulator-5556`, …) without state collision.
- **Client isolation:** Each agent leases its own isolated session ID and targets its leased device UDID/serial. iOS logical-point scaling maps normalized viewer input to device logical points.

## Multi-Host Pooling

The CLI resolves hosts from `MOTE_HOSTS` → `~/.config/mote/hosts.json` → `MOTE_URL` / `http://127.0.0.1:6080`. `mote lease` probes `/api/health` and `/api/devices` on all configured hosts in parallel (~3s timeout), filters to healthy hosts with free capacity and the requested platform, then picks lowest utilization (`activeSessions / maxSessions`) with warm devices as the tiebreaker. It prints the session ID and viewer session URL (`<viewer>/sessions/<id>`).

## Live Viewer & Input Forwarding

- **Streaming:** Each session has a WebSocket H.264/JPEG capture pipeline (`/api/sessions/:id/video`) driven by `adb screenrecord --output-format=h264` on Android or a native CoreSimulator/VideoToolbox helper on iOS. The browser decodes H.264 via WebCodecs onto a canvas; if WebSocket video is unsupported or fails, the viewer automatically uses the MJPEG `<img>` stream (`/api/sessions/:id/stream`).
- **Browser-to-device input:** In **Interact** mode, taps/drags/keystrokes on the viewer canvas map to the device's native resolution and are sent to the daemon, which executes them natively on that exact UDID/serial (`ios-hid-input.m` on iOS, `adb` on Android) and logs them in the Activity rail. Interact mode shows a translucent circular touch-dot cursor.
- **Events:** Session updates, activity, screenshots, and device changes are pushed over `/api/ws`.
- **Landing + viewer routing:** `apps/web` is one SPA. `/` is the landing page, `/app` is the dashboard, and `/app/:domain/sessions/:id` is a live session. The Cloudflare Worker only serves static assets with SPA fallback (`not_found_handling: single-page-application`).

## Host Persistence (macOS `launchd`)

`mote host init --install-launchd` writes `~/Library/LaunchAgents/com.mote.daemon.plist` plus `~/.config/mote/start-daemon.sh` (`RunAtLoad` + `KeepAlive`) that launches the embedded Go binary with `mote daemon`. One daemon LaunchAgent replaces the old three-agent split; run `cloudflared` (or ngrok) as its own service/tunnel pointing at `http://127.0.0.1:6080`.
