# Host Setup, Pairing, MCP & Fleet Maintenance

Set up Mote on a local Mac or shared Mac host, pair remote clients without exposing bearer tokens, run the embedded MCP server, reclaim disk, and manage golden simulator templates.

## 1. Install the `mote` binary

```bash
# Homebrew (macOS; includes `brew services start mote`)
brew install butttons/tap/mote

# Or SHA-256 verified install script (macOS / Linux, arm64 or amd64)
curl -fsSL https://mote.now/install.sh | sh
```

The single Go binary bundles the CLI, daemon, embedded web viewer, and stdio MCP server.

## 2. Local Mac setup (`mote doctor` & `mote host start`)

```bash
# 1. Verify prerequisites (xcrun simctl, adb, ffmpeg, swiftc, clang, tunnels, permissions)
mote doctor --json

# 2. Initialize config and generate ~/.config/mote/auth-token (chmod 0600)
mote host init

# 3. Start the daemon locally (port 6080)
mote host start                     # or `mote daemon` / `mote up`
```

Key `mote doctor` hints:
- Missing `config` -> `mote host init`
- Missing `daemon` -> `mote host start`
- Missing `ffmpeg` -> `brew install ffmpeg` (needed for H.264 streaming and `--record`)
- Missing `cloudflared` / `ngrok` / `tailscale` -> optional, needed only for remote tunnels
- Missing `adb` -> needed only for Android

On loopback (`http://localhost:6080`), requests skip auth unless `MOTE_LOCAL_TRUST=0`.

## 3. Remote sharing (`--tunnel`) & permanent hosts

Expose a single daemon port (default `6080`) that serves `/app`, `/api/*`, and `/api/ws`:

```bash
mote host start --tunnel                    # auto-picks cloudflared, ngrok, then tailscale
mote host start --tunnel cloudflared        # Cloudflare quick tunnel
mote host start --tunnel ngrok              # ngrok http <port>
mote host start --tunnel tailscale          # private tailnet HTTPS (tailscale serve)
mote host start --tunnel tailscale-funnel   # public HTTPS (tailscale funnel)
```

For a permanent macOS host with a named domain (e.g. `https://sim.example.com`):

```bash
mote host init --url https://sim.example.com --install-launchd
# Writes ~/.config/mote/config.json, auth-token (0600), and
# ~/Library/LaunchAgents/com.mote.daemon.plist, then prints the launchctl bootstrap command.
```

Point a single tunnel ingress rule at `http://127.0.0.1:6080`. Re-print pairing links anytime with:

```bash
mote host pair --url https://sim.example.com --name office-mac
```

## 4. Secure pairing (never print tokens)

Browser pairing links embed `{ url, token?, name? }` as base64url JSON in the `#pair=` URL fragment (`https://mote.now/app#pair=...`). The viewer saves the host in `localStorage` and immediately strips the hash with `history.replaceState` so the token never hits a server or browser history.

For CLI/MCP clients, load `MOTE_AUTH_TOKEN` from your secret manager without echoing it (never use `set -x`), then register the host:

```bash
# Persist to ~/.config/mote/hosts.json (chmod 0600)
mote host add https://sim.example.com --name primary-mac --token "$MOTE_AUTH_TOKEN"
mote host list      # prints `token: set` / `-`, never the raw token
```

Verify health without printing the token:

```bash
test -n "$MOTE_AUTH_TOKEN"
curl -fsS -H "Authorization: Bearer $MOTE_AUTH_TOKEN" https://sim.example.com/api/health \
  | jq '{status, version, activeSessions, maxSessions, capabilities}'
```

Host resolution order: `MOTE_HOSTS` (comma-separated URLs) overrides `~/.config/mote/hosts.json`; `MOTE_URL` + `MOTE_AUTH_TOKEN` target a single host.

## 5. Multi-host pooling

Register multiple hosts and let `mote lease` choose automatically:

```bash
mote host add https://sim-a.example.com --name mac-a --token "$TOKEN_A"
mote host add https://sim-b.example.com --name mac-b --token "$TOKEN_B"
mote lease --platform ios --name "ci-run" --json
```

`mote lease` probes `/api/health` and `/api/devices` across all configured hosts in parallel (~3s timeout) and picks the healthy host with the requested platform, lowest utilization, and most warm devices.

## 6. MCP server (`mote mcp`)

Configure your MCP client to run the embedded stdio server:

```json
{
  "mcpServers": {
    "mote": {
      "command": "mote",
      "args": ["mcp"],
      "env": {
        "MOTE_HOSTS": "https://sim.example.com",
        "MOTE_AUTH_TOKEN": "<token>"
      }
    }
  }
}
```

For local-only use against `http://127.0.0.1:6080`, omit `env`. If `~/.config/mote/hosts.json` is already configured, you can omit `MOTE_HOSTS` and `MOTE_AUTH_TOKEN`.

Available surfaces:
- **43 tools:** `session_status`, `session_lease`, `session_stop`, `session_screenshot`, `session_input`, `session_snapshot`, `session_open`, `session_tap`, `session_fill`, `session_type`, `session_scroll`, `session_swipe`, `session_longpress`, `session_pinch`, `session_edge_swipe`, `session_button`, `session_wait`, `session_find`, `session_diff`, `session_batch`, `session_logs`, `session_activity`, `session_mark`, `session_apps`, `session_vitals`, `session_dismiss_alert`, `session_device`, `session_rotate`, `session_shake`, `session_status_bar`, `session_clipboard`, `session_biometric`, `session_push`, `session_clear_data`, `session_state`, `session_container`, `session_prefs`, `session_web`, `host_prune`, `host_templates`, `host_template_promote`, `host_template_reset`, `host_pool_recycle`.
- **4 prompts:** `qa_app`, `inspect_screen`, `expo_simulator_workflow`, `ios_xcode_build_install`.
- **5 resources:** `mote://guide`, `mote://hosts`, `mote://status`, `mote://devices`, `mote://sessions` (no raw tokens ever exposed).

## 7. Disk reclamation (`mote prune`)

```bash
mote prune --dry-run --host primary-mac             # preview only
mote prune --host primary-mac                       # remove stale tmp, expired recordings/artifacts, orphaned clones
mote prune --builds --older-than 7d --host primary-mac
mote prune --states --native --older-than 14d       # opt-in cleanup of states & native helpers
```

`mote prune` never deletes config/auth files, active sessions, warm-pool devices, `--persist` clones, or `mote-template-*` golden devices.

## 8. Golden templates & warm pool (zero SSH)

Pre-seed an iOS simulator (app installed, logged in, or configured) and promote it into a golden template so every warm-pool lease starts ready in `<1s`:

```bash
# 1. Inspect current templates & warm counts
mote template list --host primary-mac

# 2. Lease a non-pool clone and set it up
SESSION_ID="$(mote lease --platform ios --device "iPhone 17 Pro" --no-pool --json | jq -r '.sessionId')"
mote ensure "$SESSION_ID"
# Optional: complete login or seed state

# 3. Promote into mote-template-<device>-<runtime> and recycle the warm pool
mote template promote "$SESSION_ID" --host primary-mac

# Recycle warm pool only, or delete a golden template and recycle
mote pool recycle --device "iPhone 17 Pro" --host primary-mac
mote template reset --device "iPhone 17 Pro" --host primary-mac
```

Warm pool tuning via `PATCH /api/config` (or env vars): `warmPoolSize` / `MOTE_WARM_POOL_SIZE` (default `1`, max `2`, `0` disables) and `warmPoolDevices` / `MOTE_WARM_POOL_DEVICES`.

## 9. Key environment variables

| Variable | Purpose |
| --- | --- |
| `MOTE_PORT` / `MOTE_HOST` | Daemon bind port (`6080`) and address (`0.0.0.0`) |
| `MOTE_AUTH_TOKEN` | Bearer token for `/api/*` and WebSockets |
| `MOTE_MAX_SESSIONS` | Concurrent session limit (`1..16`, default `4`) |
| `MOTE_RECORD_BY_DEFAULT` | Record new sessions when `record` is omitted (`false`) |
| `MOTE_FORWARD_ENABLED` | Enable `mote forward` reverse tunnels (`true`) |
| `MOTE_RECORDING_RETENTION_DAYS` | Retention for recordings (`7`; `0` = keep forever) |
| `MOTE_VIEW_URL` | Viewer base URL for links (`https://mote.now/app`) |
| `MOTE_CORS_ORIGIN` | Allowed CORS origin (`*`) |
| `MOTE_LOCAL_TRUST` | `0` requires bearer token even on loopback (`1`) |
| `DO_NOT_TRACK=1` / `MOTE_NO_TELEMETRY=1` | Disable anonymous usage/crash telemetry (`mote telemetry off`) |
