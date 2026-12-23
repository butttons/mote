# `mote forward` — Zero-LAN Reverse Tunnel Design

**Status:** Implemented (`apps/cli/internal/forward/`, `apps/cli/internal/daemon/forward.go`, `apps/cli/commands_forward.go`) — verified end-to-end on real iOS Simulator and Android Emulator sessions over a remote `wss://` tunnel (256 KiB POST SHA-256 match, concurrent requests, `adb reverse`, `PORT_IN_USE`, `--auto-port`, and clean teardown).

## Problem

Testing live dev servers (e.g., Metro on `:8081`, local APIs on `:3000`) against a remote Mote host currently requires both machines on the same LAN/VPN or ad-hoc external tunnels (`ngrok`, `cloudflared`). Those break on corporate/mobile networks, expire URLs, and add setup friction per QA run.

## Goal

Provide a built-in, session-scoped reverse tunnel:

```sh
mote forward [sessionId] <port...> [--host <name|url>] [--auto-port] [--json]
# e.g. mote forward sess_abc 8081 3000:3001
# e.g. mote forward sess_abc 8081:0 --json
```

Applications running inside the remote iOS Simulator or Android Emulator reach `http://127.0.0.1:<remotePort>` directly over Mote's existing HTTPS/WebSocket endpoint (`wss://sim.example.com`), with zero LAN, VPN, or extra binaries.

## Architecture

```
Developer machine                      Mote host (macOS)                  Device
─────────────────                      ─────────────────                  ──────
127.0.0.1:<localPort> ◄── mote CLI ◄══ WSS /api/ws (mux) ══► daemon ──► 127.0.0.1:<remotePort>
                                                                          ├─ iOS Sim (shared loopback)
                                                                          └─ Android Emu (adb reverse)
```

1. **Transport & Auth:** Reuse the existing authenticated WebSocket path (`Authorization: Bearer <token>` via Cloudflare Tunnel / reverse proxy). Open a dedicated channel `wss://sim.example.com/api/sessions/<id>/forward` (also `/api/sessions/<id>/ws/forward`).
2. **Control Handshake (WebSocket text JSON):**
   - Client sends `{"type":"forward.init","ports":[{"localPort":8081,"remotePort":8081}],"autoPort":false}`.
   - Daemon responds with `{"type":"forward.ready","platform":"ios|android","mappings":[{"localPort":8081,"remotePort":8081,"addr":"127.0.0.1:8081","autoPicked":false}]}` or `{"type":"forward.error","code":"PORT_IN_USE|LIMIT_EXCEEDED|INVALID_REQUEST|ADB_REVERSE_FAILED","message":"...","port":8081}`.
   - `forwardEnabled: false` returns HTTP `403 FORWARD_DISABLED` before WebSocket upgrade.
3. **Stream Multiplexing (WebSocket binary frames, zero external deps):** 5-byte header (`uint8 type` + big-endian `uint32 streamId`):
   - `OPEN (0x01)` — `streamId`, 2-byte `remotePort`; daemon sends when a device connects to `127.0.0.1:<remotePort>`.
   - `DATA (0x02)` — `streamId`, raw TCP payload (32 KiB send chunks, 1 MiB max frame / per-stream buffer cap).
   - `CLOSE (0x03)` — `streamId`, 1-byte reason (`0` = graceful half-close EOF, `1` = reset, `2` = connect_failed, `3` = idle_timeout, `4` = limit_reached, `5` = shutdown, `6` = protocol_error).
   - `PING (0x05)` / `PONG (0x06)` — `streamId = 0`, 25 s keepalive interval (well under Cloudflare ~100 s idle timeout).
   - `WINDOW (0x07)` — `streamId`, 4-byte credit delta for per-stream backpressure (512 KiB default window).
4. **Host Daemon Listener:** For each requested `<localPort>:<remotePort>` spec (default `port:port`), bind `127.0.0.1:<remotePort>` only (never `0.0.0.0`). On port collision across concurrent sessions, return `PORT_IN_USE` (or allow `<local>:0` / `--auto-port` to pick an ephemeral port and print the mapping).
5. **Platform Wiring:**
   - **iOS Simulator:** Shares host macOS loopback directly; `127.0.0.1:<remotePort>` works immediately.
   - **Android Emulator:** Runs in an isolated network namespace; daemon automatically runs:
     - On attach: `adb -s <serial> reverse tcp:<remotePort> tcp:<remotePort>`
     - On teardown: `adb -s <serial> reverse --remove tcp:<remotePort>`

## Lifecycle & Safety

- **Session-bound:** Teardown automatically on Ctrl-C, WebSocket disconnect, or `mote stop <sessionId>` (closing listeners and removing `adb reverse` entries).
- **Loopback-only:** Daemon never exposes forwarded ports beyond host `127.0.0.1`; CLI dials `127.0.0.1:<localPort>` only.
- **Limits & Config:** Max 8 ports per tunnel (`LIMIT_EXCEEDED`), max 64 concurrent streams per tunnel, 5 m idle stream reaping, and optional host config flag `forwardEnabled` (env `MOTE_FORWARD_ENABLED`, `config.json` / `PATCH /api/config`, default `true`; reflected in `/api/health` `capabilities.forward`).

## Why Not Alternatives

- **Per-dev `ngrok`/`cloudflared`:** Ephemeral URLs, extra installs/auth, rate limits.
- **Tailscale/WireGuard:** Requires VPN enrollment on every contributor device and host.
- **SSH `-R`:** Requires exposing SSH and user shell accounts on the shared host.

## Implementation Summary

1. `apps/cli/internal/forward/` — port spec parser, binary frame codec, and concurrent stream mux with unit tests.
2. `apps/cli/internal/daemon/forward.go` — `GET /api/sessions/:id/forward` WS handler, loopback listener, injectable `AdbReverser`, config flag `forwardEnabled`, and session-stop/disconnect teardown hooks.
3. `apps/cli/commands_forward.go` — `mote forward` CLI command, `parityRegistry` entry, and `help.go` docs.
4. Future follow-up: automatic `adb reverse` re-apply on adb/emulator reconnect while a tunnel stays open.
