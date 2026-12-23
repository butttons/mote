# Full Host & Client Setup Guide

Everything you need to go from a fresh Mac to a remotely drivable iOS + Android simulator host with the mote viewer, instant phone pairing, and multi-host pooling. Use placeholders (`sim.example.com`, `<token>`, `<TUNNEL_ID>`) anywhere a real value is needed.

---

## 1. Mac Host Prerequisites

### Node.js, pnpm & Homebrew

```bash
# Install Homebrew if missing, then Node 22+
brew install node
npm i -g pnpm
```

### iOS (Xcode + iOS Simulator)

Use [`xcodes`](https://github.com/XcodesOrg/xcodes) + `aria2` for fast, resumable CLI downloads if you don't already have Xcode installed:

```bash
brew install xcodesorg/made/xcodes aria2
xcodes list                              # pick the latest Xcode matching your macOS version
xcodes install <version>                 # e.g. 26.4.1
sudo xcode-select -s /Applications/Xcode.app/Contents/Developer
sudo xcodebuild -license accept
xcodebuild -runFirstLaunch
xcodebuild -downloadPlatform iOS
xcrun simctl list devices               # verify simulators appear
```

### Android (SDK + Emulator + AVD)

```bash
brew install openjdk@17
# Add to ~/.zshrc:
export JAVA_HOME=/opt/homebrew/opt/openjdk@17
export ANDROID_HOME="$HOME/Library/Android/sdk"
export PATH="$ANDROID_HOME/cmdline-tools/latest/bin:$ANDROID_HOME/platform-tools:$ANDROID_HOME/emulator:$PATH"
```

Download Android Command-line Tools into `~/Library/Android/sdk/cmdline-tools/latest/`, then install the emulator and an Apple Silicon (`arm64-v8a`) system image:

```bash
yes | sdkmanager --licenses
yes | sdkmanager \
  "platform-tools" \
  "emulator" \
  "platforms;android-36" \
  "system-images;android-36;google_apis;arm64-v8a"

echo no | avdmanager create avd \
  -n Pixel_8_API_36 \
  -k "system-images;android-36;google_apis;arm64-v8a" \
  -d pixel_8 --force

emulator -list-avds
```

### Tunnels

Pick one (or more):

```bash
brew install cloudflared     # recommended, zero-account quick tunnel works with `--tunnel`
brew install ngrok           # alternative; configured via `ngrok config add-authtoken <token>`
brew install tailscale       # alternative; private tailnet via `tailscale serve` or public via `tailscale funnel`
```

### Install mote from source

```bash
git clone https://github.com/butttons/mote
cd mote
pnpm install
./motex build   # builds the viewer and bundles it into apps/cli/bin/mote

# (A plain `cd apps/cli && go build` has no bundled viewer, so `/app` returns "web build not found"; use the script, or point `MOTE_WEB_DIST_DIR` at a built `apps/web/dist`.)
```

The viewer opens at `http://localhost:6080` with no pairing: requests from this machine addressed to `localhost` skip the token. Over a tunnel or any public hostname the daemon serves the API only, so open `https://mote.now/app` and pair with the `#pair=` link. On your LAN the daemon also serves the viewer, but the token is still required (pair once).

Run `apps/cli/bin/mote` directly (`export PATH="$PWD/apps/cli/bin:$PATH"`). The single Go binary bundles CLI, embedded MCP server, and embedded daemon.

---

## 2. One Daemon, One Port, One Token

The `mote` daemon (`apps/cli/internal/daemon`) is embedded in the single Go binary:

- Main HTTP server: `http://127.0.0.1:6080` (configurable with `MOTE_PORT`) serves `/app` (the web UI), `/api/*`, and `/api/ws`. `/` redirects to `/app`.
- Native device stack: iOS zero-runner accessibility tree (`ios-ax-tree.m`), IndigoHID input (`ios-hid-input.m`), IOSurface screenshots (`ios-screenshot.m`), and VideoToolbox H.264 (`ios-video-stream.m`) embedded via `go:embed` and compiled on demand; Android via `adb` / `emulator` / `uiautomator`.
- `mote daemon` / `mote up` start the daemon directly (no Node runtime). `mote attach` connects to an already-booted local simulator and `mote detach` leaves it running.

Local config lives under `~/.config/mote/`:

| File | Contents |
| --- | --- |
| `auth-token` | 32-byte random hex token, mode `0600` (never printed) |
| `config.json` | `{ "port": 6080, "publicUrl"?: "https://sim.example.com" }` |
| `hosts.json` | CLI multi-host list `[{ "name"?, "url", "token"? }]` |
| `start-daemon.sh` | Launcher written by `--install-launchd` (mode `0700`) |

---

## 3. Quick Start (Zero-Account Tunnel + Pairing)

On the Mac host:

```bash
mote host init
```

`host init`:

1. Loads `~/.config/mote/auth-token` or generates a fresh 32-byte hex token (`chmod 600`).
2. Saves `~/.config/mote/config.json` (`port` and optional `publicUrl`).
3. Optionally writes `~/Library/LaunchAgents/com.mote.daemon.plist` and a launcher with `--install-launchd` (macOS).
4. For local-only setup (no `--url`), prints `http://localhost:<port>/app` (tokenless on loopback). When `--url` is set, prints the pairing URL (`<publicUrl>/app#pair=<base64url(JSON)>`) and a `mote host add` CLI snippet for colleagues.

Then start everything with one command:

```bash
mote host start --tunnel
```

- With `cloudflared` installed, this spawns `cloudflared tunnel --url http://127.0.0.1:6080`, filters routine `INF` noise (set `MOTE_VERBOSE=1` for full logs), parses the `https://<random>.trycloudflare.com` URL, waits for `/api/health` to respond (up to 30s), and prints the pairing URL plus a `mote host add` CLI snippet.
- With `ngrok` installed instead, `--tunnel` (or `--tunnel ngrok`) spawns `ngrok http 6080 --log stdout --log-format json` and surfaces JSON/exit errors clearly if ngrok fails (for example, unverified account or missing authtoken).
- With `tailscale` installed instead (or Tailscale.app on macOS), `--tunnel` (or `--tunnel tailscale`) runs `tailscale serve --yes http://127.0.0.1:6080` to expose a private HTTPS `https://<machine>.<tailnet>.ts.net` URL inside your tailnet; `--tunnel tailscale-funnel` runs `tailscale funnel --yes http://127.0.0.1:6080` for a public internet URL.
- Explicit modes: `--tunnel cloudflared`, `--tunnel ngrok`, `--tunnel tailscale`, or `--tunnel tailscale-funnel`. `--tunnel` with no value tries `cloudflared`, then `ngrok`, then `tailscale`.
- `mote host start --tunnel` loads the token from `~/.config/mote/auth-token` (or creates one if missing) and passes it to the daemon as `MOTE_AUTH_TOKEN`.
- `--port <port>` overrides the port. Run `mote host pair --url <public-url>` later to re-print the pairing URL and colleague CLI command without restarting the daemon.

Open the pairing URL on desktop or mobile. The viewer consumes the `#pair=` payload at `/app` and connects immediately (and its **Pair device (QR)** modal can generate a scannable SVG QR code in the browser).

---

## 4. Production Setup with a Named Cloudflare Tunnel + launchd

Recommended for an always-on host with a stable HTTPS hostname such as `sim.example.com`.

### 4.1 Authorize and create the tunnel

```bash
brew install cloudflared
cloudflared tunnel login                 # authorize your domain in the browser
cloudflared tunnel create mote           # note the printed <TUNNEL_ID>
cloudflared tunnel route dns mote sim.example.com
```

Create `~/.cloudflared/mote.yml`:

```yaml
tunnel: <TUNNEL_ID>
credentials-file: /Users/<you>/.cloudflared/<TUNNEL_ID>.json
ingress:
  - hostname: sim.example.com
    service: http://127.0.0.1:6080
  - service: http_status:404
```

One ingress rule covers everything served by the daemon:

- `https://sim.example.com/app` → mote viewer UI
- `https://sim.example.com/api/*` and `/api/ws` → daemon API

> Cloudflare Universal SSL covers single-level subdomains (`sim.example.com`). Use a single-level hostname; avoid `view.sim.example.com`.

Run the tunnel with `cloudflared tunnel --config ~/.cloudflared/mote.yml run mote` (or install it as a launchd service).

### 4.2 Configure mote and install the daemon LaunchAgent

```bash
mote host init --url https://sim.example.com --install-launchd
```

This writes:

- `~/.config/mote/auth-token` (`chmod 600`)
- `~/.config/mote/config.json` with `{ "port": 6080, "publicUrl": "https://sim.example.com" }`
- `~/.config/mote/start-daemon.sh` (`chmod 700`), which exports the token and starts the built daemon
- `~/Library/LaunchAgents/com.mote.daemon.plist` with `RunAtLoad` and `KeepAlive`

Load it:

```bash
launchctl bootstrap "gui/$(id -u)" ~/Library/LaunchAgents/com.mote.daemon.plist
# Restart after changes:
launchctl kickstart -k "gui/$(id -u)/com.mote.daemon"
# Unload:
launchctl bootout "gui/$(id -u)" ~/Library/LaunchAgents/com.mote.daemon.plist
```

Logs are written to `~/.config/mote/daemon.log` and `~/.config/mote/daemon.err.log`. Verify from any machine:

```bash
curl -sS https://sim.example.com/api/health -H "Authorization: Bearer <token>"
```

### 4.3 Optional Cloudflare Access policy

In **Cloudflare Zero Trust → Access → Applications → Add Application (Self-hosted)**, protect `sim.example.com` with your team's email allowlist or IdP. Remember `MOTE_AUTH_TOKEN` protects `/api/*` and `/api/ws` regardless.

---

## 5. ngrok Alternative

```bash
brew install ngrok
ngrok config add-authtoken <NGROK_TOKEN>
```

Start mote with ngrok:

```bash
mote host start --tunnel ngrok
```

How it works:

1. The CLI spawns `ngrok http 6080 --log stdout --log-format json`.
2. It parses the public `https://*.ngrok-free.app` / `https://*.ngrok.io` URL from ngrok's JSON log lines, and surfaces any JSON or exit errors clearly to stderr.
3. Once found, it waits for `/api/health` to respond and prints the same pairing URL + colleague CLI snippet as the Cloudflare quick tunnel.

For a reserved/stable ngrok domain, configure a domain in the ngrok dashboard or use `ngrok http 6080 --domain sim.example.com` in your own ngrok config; then run `mote host start --tunnel ngrok` or point your tunnel at `http://127.0.0.1:6080` directly.

### Tailscale Serve & Funnel Alternative

```bash
brew install tailscale       # or install Tailscale.app on macOS
tailscale up
```

Start mote privately inside your tailnet (recommended for teams on Tailscale):

```bash
mote host start --tunnel tailscale
```

Or expose it publicly on the internet (for mobile 5G or external reviewers without Tailscale):

```bash
mote host start --tunnel tailscale-funnel
```

How it works:

1. The CLI runs `tailscale serve --yes http://127.0.0.1:6080` (or `tailscale funnel --yes ...`) in the foreground so stopping mote cleanly removes the route.
2. It parses the assigned `https://<machine>.<tailnet>.ts.net` URL from Tailscale output (and prints any `login.tailscale.com` enablement link or error to stderr).
3. Once found, it waits for `/api/health` to respond and prints the same pairing URL + colleague CLI snippet.

---

## 6. Pairing Desktop & Mobile (Including 5G)

Pairing links use the URL hash fragment so the token is never sent to any server, proxy, or access log:

```
https://mote.now/app#pair=<base64url(JSON)>
```

When self-hosting the viewer on your own daemon, the same URL is `<public-url>/app#pair=<base64url(JSON)>`.

Payload JSON shape:

```json
{ "url": "https://sim.example.com", "token": "<token>", "name": "my-host" }
```

- **CLI:** `mote host init --url ...`, `mote host pair --url ...`, and `mote host start --tunnel` print this URL plus a copyable `mote host add ... --token "$MOTE_AUTH_TOKEN"` snippet.
- **Viewer modal:** when connected to a host with a URL, open the host switcher (click the host pill in the top bar) and click **Pair device (QR)**. The modal shows:
  - a scannable SVG QR code generated in the browser with `qrcode`,
  - a **Copy pairing link** button,
  - a **Copy CLI command** button for colleagues using the CLI or MCP,
  - the note: “Scan with your phone camera to connect instantly. The token stays in the URL hash and never leaves your browser.”

When a browser opens a `#pair=` link, the viewer on boot:

1. Decodes base64url JSON `{ url, token?, name? }`.
2. Validates `url` is `http://` or `https://`.
3. Upserts the host into `localStorage["mote.hosts"]` and sets `localStorage["mote.active-host"]`.
4. Immediately strips the hash with `history.replaceState(null, "", pathname + search)` so the token never remains in the URL bar or history.

Share the link with a colleague over cellular/5G; they open it in any modern browser and the viewer reconnects to your host with the token already configured.

---

## 7. Multi-Host Pooling & Colleague / Agent Usage

### 7.1 Configure hosts

Host precedence for the CLI:

1. `MOTE_HOSTS` — comma-separated URLs (tokens from `MOTE_AUTH_TOKEN` if set).
2. `~/.config/mote/hosts.json` — array of `{ name?, url, token? }`.
3. `MOTE_URL` fallback, then `http://127.0.0.1:6080` (with local `auth-token` fallback when available).

Manage `hosts.json`:

```bash
mote host add https://sim.example.com --token <token> --name studio-a
mote host add https://other.example.com --token <token> --name studio-b
mote host list
```

Or use env vars:

```bash
export MOTE_HOSTS="https://studio-a.example.com,https://studio-b.example.com"
export MOTE_AUTH_TOKEN="<token>"
```

### 7.2 Lease an isolated simulator (`mote lease`)

```bash
mote lease --platform ios --name pr-123 --idle 30m
mote lease --platform android --json
mote screenshot <sessionId> --out screenshot.png
```

With multiple hosts, `lease`:

1. Queries `GET /api/health` and `GET /api/devices` on all hosts in parallel with a ~3s timeout.
2. Keeps healthy hosts (`status` not `offline`) with `activeSessions < maxSessions` and at least one template for the requested platform.
3. Prefers the **lowest utilization** (`activeSessions / maxSessions`), breaking ties by the most **warm devices** for that platform.
4. Leases on the winning host and prints:

   ```text
   Host: studio-a (https://studio-a.example.com)
   Session ID: sess_...
   View URL: https://studio-a.example.com/app/studio-a.example.com/sessions/sess_...
   ```

`mote status` prints health, platform availability, active sessions, and leases for every configured host when multiple hosts are present (`--json` outputs structured per-host results). `mote stop <sessionId>` tries configured hosts until the session is stopped.

### 7.3 Local Simulator Attach (`mote attach` / `mote detach`)

When you already have a simulator open in Xcode Simulator or `emulator -avd` (for example while iterating with Metro or a local dev server), attach Mote to it in place instead of leasing a clone:

```bash
# Start the embedded Go daemon (no Node required)
mote daemon                 # alias: mote up [--port 6080] [--host 127.0.0.1] [--token <token>]

# Attach to the single booted device, or choose with --platform / pass a UDID or adb serial
mote attach                 # flags: --platform ios|android  --record | --no-record  [--name <session>]  [-q] [--json]
mote attach --platform android --record
SESSION_ID="<sessionId from attach output>"   # or: SESSION_ID="$(mote attach -q)"

# Drive it with the regular native command set
mote snapshot "$SESSION_ID"
mote tap "$SESSION_ID" @e3 --settle
mote fill "$SESSION_ID" @e2 "hello@example.com" --settle
mote wait "$SESSION_ID" text "Welcome" --timeout 10000

# Detach cleanly — leaves your simulator booted and does not delete it
mote detach "$SESSION_ID"   # alias of mote stop
```

- **Auto-pick:** with no device ID, `mote attach` selects the only booted iOS simulator / Android emulator. If both platforms are booted, pass `--platform ios|android`. If multiple same-platform devices are booted, pass the UDID / adb serial; otherwise the command errors with the list of booted devices.
- **Recording off by default:** `mote attach` defaults to `record: false`; pass `--record` to capture `.mp4` + `markers.json` or `--no-record` to force it off even when `recordByDefault` is enabled.
- **Quiet / JSON output:** `-q` prints only the session ID (for `SESSION_ID="$(mote attach -q)"`); `--json` prints the full session object.
- **Daemon token:** `mote daemon` / `mote up` auto-generate `~/.config/mote/auth-token` (`0600`) if missing.
- **Clean detach:** `mote detach <sessionId>` (alias of `mote stop`) detaches without running `simctl shutdown`, `simctl delete`, or `adb emu kill`.
- **Full command set:** attached sessions support `snapshot`, `tap`, `fill`, `scroll`, `swipe`, `wait`, `batch`, `screenshot`, live H.264 streaming, device logs, and recordings.

| | `mote attach` | `mote lease` |
| --- | --- | --- |
| Device | Your already-booted local iOS Simulator / Android Emulator | Isolated clone from a template (`simctl clone` / multi-AVD) or the warm pool |
| Best for | Local interactive dev with your existing Simulator/Emulator + Metro, zero-copy iteration | Parallel PRs, CI runners, remote Mac Mini farms, anything needing a clean device |
| State | Keeps your device, installed apps, and booted state | Fresh clone per session, cleaned up on stop / idle |
| Hosts | Local daemon (`mote daemon` / `mote up`) | Local or any configured remote host (`MOTE_HOSTS` / `hosts.json`) |
| End | `mote detach <sessionId>` leaves the device untouched | `mote stop <sessionId>` releases the lease and finalizes recordings |

Use `mote attach` for local interactive development on your own booted simulator; use `mote lease` for isolated clones, parallel PR/QA runs, CI runners, and the remote Mac Mini farm.

### 7.4 Connect an agent or CI runner

```bash
export MOTE_URL="https://sim.example.com"
export MOTE_AUTH_TOKEN="<token>"

mote status
mote lease --platform ios --name "pr-123"
mote snapshot "$SESSION_ID"
```

### 7.5 MCP server

```bash
mote mcp
```

Configure an MCP client with `command: "mote"`, `args: ["mcp"]`, and `MOTE_HOSTS` / `MOTE_AUTH_TOKEN` env vars. The MCP server is embedded in the same Go binary and exposes:

- **Tools:** native simulator/session control tools (see `README.md`).
- **Prompts:** `qa_app`, `inspect_screen`, `expo_simulator_workflow`, `ios_xcode_build_install`.
- **Resources:** `mote://guide` (static markdown guide), `mote://hosts` (configured hosts + live reachability, no tokens exposed), `mote://status`, `mote://devices`, and `mote://sessions` (live host data with viewer URLs).

---

## 8. Security Model

- **Bearer token:** `~/.config/mote/auth-token` is generated with 32 random bytes (64 hex chars), stored mode `0600`, and never printed. `MOTE_AUTH_TOKEN` protects `/api/*` and `/api/ws` (`?token=` or bearer). Media/artifact URLs accept `?token=` because `<img>` tags can't send headers.
- **Pairing hash:** `#pair=` payloads stay client-side in the URL fragment, are removed with `history.replaceState` on boot, and are stored only in browser `localStorage`.
- **Local access & the viewer:** the daemon serves `/app` only when reached as `localhost`/loopback or a private-LAN address (`192.168.x`, `10.x`, `172.16–31.x`, `*.local`); any other hostname (a tunnel) is API-only, so use `https://mote.now/app` and pair. Requests from this machine addressed to `localhost` skip the token (`MOTE_LOCAL_TRUST=0` disables, `MOTE_TRUSTED_ORIGINS` lists extra viewer origins such as the hosted viewer); LAN and tunnel access always need the token.
- **CORS:** API CORS defaults to `*`; set `MOTE_CORS_ORIGIN=https://mote.now` to restrict browser API access to your viewer origin.
- **Tunnels:** Quick tunnels (`trycloudflare.com`, ngrok free URLs) are publicly reachable, so keep `MOTE_AUTH_TOKEN` set (the CLI does this automatically for `--tunnel`). For production, use a named Cloudflare Tunnel + optional Cloudflare Access policy, or a private Tailscale tailnet.
- **Secrets:** Never commit tokens, tunnel credentials, or auth files; `.gitignore` excludes `.env`, `dist/`, logs, and `.cloudflare/`. Never log tokens in CLI output.

---

## 9. Configuration & Environment Reference

### Daemon (`apps/cli/internal/daemon`)

| Variable | Default | Purpose |
| --- | --- | --- |
| `MOTE_PORT` | `6080` | Main HTTP/WS port (viewer + API) |
| `MOTE_HOST` | `0.0.0.0` | Bind address |
| `MOTE_AUTH_TOKEN` | unset | Bearer token for `/api/*` and `/api/ws` |
| `MOTE_CORS_ORIGIN` | `*` | Allowed browser origin for `/api/*` |
| `MOTE_MAX_SESSIONS` | `4` | Initial concurrent leases (runtime `PATCH /api/config`, 1–16) |
| `MOTE_RECORDING_RETENTION_DAYS` | `7` | Days to keep recordings/artifacts (`0` = forever) |
| `MOTE_RECORDING_CLEANUP_INTERVAL_MS` | `3600000` | Expired recording cleanup interval |
| `MOTE_DEFAULT_IDLE_TIMEOUT_SEC` | `1800` | Default idle timeout in seconds |
| `MOTE_DEFAULT_IDLE_TIMEOUT_MINUTES` | `30` | Deprecated minutes fallback for the default idle timeout |
| `MOTE_IDLE_REAPER_INTERVAL_MS` | `5000` | Idle reaper interval |
| `MOTE_STREAM_INTERVAL_MS` | `500` | MJPEG frame poll interval |
| `MOTE_ARTIFACTS_DIR` | OS temp `mote-artifacts` | Screenshot storage |
| `MOTE_WEB_DIST_DIR` | _(bundled build)_ | Serve the viewer from this directory instead of the build bundled in the binary |
| `MOTE_LOCAL_TRUST` | `1` | Let requests from this machine addressed to `localhost`/`127.0.0.1`/`[::1]` skip the bearer token (loopback peer, no forwarding headers, same-origin or trusted `Origin`). `0` always requires the token |
| `MOTE_TRUSTED_ORIGINS` | `https://mote.now` | Comma-separated viewer origins whose local requests also skip the token (needs `MOTE_LOCAL_TRUST`); `none` trusts only the daemon's own viewer |
| `ANDROID_HOME` / `ANDROID_SDK_ROOT` | — | Android SDK discovery |
| `ANDROID_PORT_START` | `5554` | First emulator console port |

### CLI (`apps/cli`)

| Variable | Purpose |
| --- | --- |
| `MOTE_URL` | Single-host fallback URL (default `http://127.0.0.1:6080`) |
| `MOTE_HOSTS` | Comma-separated host URLs; overrides `hosts.json` |
| `MOTE_AUTH_TOKEN` | Token attached to env/configured hosts without their own token |
| `MOTE_VIEW_URL` | Viewer base URL used when printing session/pairing links |
| `MOTE_CONFIG_DIR` | Config directory (default `~/.config/mote`) |

### Web viewer (`apps/web`)

| Variable | Purpose |
| --- | --- |
| `MOTE_API_URL` | Vite dev/preview proxy target for `/api` (default `http://127.0.0.1:6080`) |

### Daemon HTTP API highlights

- `GET /api/health` → `{ host, status, version, apiVersion: 1, capabilities: { videoWs, wsInput, logs, logsWs, install, config, renameSession, recordings, snapshot, wsRpc, deviceOverrides, deviceControl, state, clipboard, biometric, clearData, container, prefs, webInspect, apps, vitals, dismissAlert, prune, recover, forward, platforms }, activeSessions, maxSessions }`
- `GET /api/config` / `PATCH /api/config` → persisted host config (`maxSessions` clamped 1–16, `recordingRetentionDays` 0 = forever, `recordByDefault`, `defaultIdleTimeoutSec`, `warmPoolSize`, `warmPoolDevices`, `pinnedDevices`, `deviceLabels`) in `~/.config/mote/config.json`
- `GET /api/devices`, `POST /api/prune`, `POST /api/host/recover`, `POST /api/host/restart`
- `GET/POST /api/sessions` (`persist: true` on iOS keeps the clone across stop/lease by `name`), `GET/PATCH/DELETE /api/sessions/:id` (`PATCH` updates `{ name?, persist? }`; `DELETE ?forget=true` deletes a persisted clone), `POST /api/sessions/:id/stop`, `POST /api/sessions/:id/ensure`
- `GET /api/sessions/:id/snapshot`, `GET|POST /api/sessions/:id/diff`, `POST /api/sessions/:id/wait`, `POST /api/sessions/:id/find`, `POST /api/sessions/:id/batch`, `POST /api/sessions/:id/dismiss-alert`
- `GET /api/sessions/:id/video` (WebSocket H.264/JPEG when `capabilities.videoWs`), `GET /api/sessions/:id/stream` (MJPEG fallback), `GET /api/sessions/:id/logs?lines=200` (`{ lines, updatedAt }`), `WS /api/sessions/:id/logs`
- `GET /api/recordings`, `GET/DELETE /api/recordings/:id` (+ `/video`, `/thumbnail`, `/logs`, `/markers`, `/crashes`, `/upload`, `/share`)

See `README.md` (`API surface`) for the full endpoint list.

---

## 10. Troubleshooting

- **`Cannot reach mote daemon`** — confirm `curl http://127.0.0.1:6080/api/health` (add `-H "Authorization: Bearer <token>"` if auth is on). Check `~/.config/mote/config.json` port and `MOTE_PORT` env.
- **401 from `/api/*`** — make sure the client sends `Authorization: Bearer <token>` matching `~/.config/mote/auth-token` / `MOTE_AUTH_TOKEN`. Pairing links carry the token in the one-time `#pair=` hash and strip it after saving.
- **`--tunnel` printed no pairing URL** — make sure `cloudflared`, `ngrok`, or `tailscale` is on `PATH` (or Tailscale.app is installed on macOS). For cloudflared/tailscale, re-run with `MOTE_VERBOSE=1` to inspect all tunnel log lines. For ngrok, check any `[mote] ngrok tunnel error:` line on stderr (for example, unverified account or missing authtoken). For Tailscale, make sure you are logged in (`tailscale status`) and HTTPS / Serve / Funnel is enabled on your tailnet. Use `--tunnel cloudflared`, `--tunnel ngrok`, `--tunnel tailscale`, or `--tunnel tailscale-funnel` to force a provider.
- **launchd issues** — inspect `~/.config/mote/daemon.log` and `daemon.err.log`, verify the plist path with `launchctl print "gui/$(id -u)/com.mote.daemon"`, and re-bootstrap after changes (`launchctl bootout` then `launchctl bootstrap`).
- **No iOS or Android templates** — verify `xcrun simctl list devices` and `emulator -list-avds`; ensure `ANDROID_HOME`/`PATH` are visible to the daemon environment.
- **`mote attach` fails with `NO_BOOTED_DEVICES` / `AMBIGUOUS_ATTACH_DEVICE` / `DEVICE_NOT_FOUND`** — boot a simulator/emulator first, or pass `--platform ios|android` or an explicit UDID / adb serial. The error lists the currently booted devices; `mote detach <sessionId>` never shuts down or deletes them.
- **Clipboard copy button unavailable** — browsers restrict `navigator.clipboard` to HTTPS or localhost; the pairing URL and QR remain usable.
- **Older host daemon** — the viewer auto-falls back to MJPEG when `videoWs` is missing, shows a muted notice for missing logs, and hides config/rename controls when unsupported. Open the version pill (`v0.1.0`) in the topbar for the changelog and host version comparison.
