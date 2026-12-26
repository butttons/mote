---
name: mote
description: Drive iOS Simulators and Android Emulators with the native zero-runner Mote CLI/MCP — fast agent UI QA, Expo/React Native testing with live Metro port forwarding, raw Swift/Xcode and Android APK installs, screenshots, trimmed mote.now/r/... PR replays, and Mote host or MCP setup.
---

# Mote

[Mote](https://github.com/butttons/mote) is a single Go binary bundling a CLI, embedded stdio MCP server (`mote mcp`), and native daemon (iOS accessibility tree + IndigoHID/`dtuhidd`, Android `uiautomator` + `adb`, H.264/WebCodecs streaming, live logs, and shareable recordings). No XCUITest runner required.

## Decision table

Load only the reference file that matches your task:

| You need to… | Reference |
| --- | --- |
| Run the fast UI loop (`attach` vs `lease`, filtered `snapshot`, `--settle`, `batch`, `wait`/`find`/`diff`, `device` overrides, `lock`/`unlock`, `logs`/`vitals`, HITL `activity`, cleanup) | [`references/agent-loop.md`](references/agent-loop.md) |
| Record a run, drop `mote mark` bookmarks, inspect timestamps, crop dead air with `mote share --from/--to`, and attach `mote.now/r/...` replays to PRs | [`references/pr-replays.md`](references/pr-replays.md) |
| Bootstrap or test an Expo / React Native app (`mote.json`, `mote ensure`, `preview-simulator` vs `development-simulator`, `mote forward 8081`, deep-link rule, `eas update`, ATT alerts) | [`references/expo-and-rn.md`](references/expo-and-rn.md) |
| Raw Swift/Xcode fast loop (`mote dev --hot`, `mote install`, `.app.tar.gz`), Android `.apk`, persisted logins (`--persist`), or app data snapshots (`mote state`) | [`references/xcode-and-android.md`](references/xcode-and-android.md) |
| Set up a local or remote Mote host (`doctor`, `host start --tunnel`), pair clients securely, pool multiple hosts, configure `mote mcp`, prune disk, or promote golden templates | [`references/host-and-mcp.md`](references/host-and-mcp.md) |

## Quick workflow

```bash
# Isolated QA/PR run (or `mote attach -q` for an already-booted local sim)
SESSION_ID="$(mote lease --platform ios --name "pr-123" --idle 30m --record --json | jq -r '.sessionId')"
trap '[ -n "${SESSION_ID:-}" ] && mote stop "$SESSION_ID" || true' EXIT

mote ensure "$SESSION_ID"                        # reads mote.json; caches build, grants perms, dismisses alerts
mote snapshot "$SESSION_ID"                      # @e1..@eN refs, roles, labels, frames
mote tap "$SESSION_ID" @e3 --settle              # returns UI diff + fresh elements
mote screenshot "$SESSION_ID" --out shot.png
mote stop "$SESSION_ID"                          # finalizes recording; detach leaves local sims booted
```

## Rules at a glance

- **Never poll `mote find` in a loop** to probe for optional alerts or buttons — it wastes round trips and floods the Activity timeline with `0 matched` events. Use `autoDismissAlerts: true` or take one `mote snapshot`.
- **Always pass `--settle` and never reuse stale `@ref`s** — mutations invalidate refs. Prefer `@ref`s or semantic selectors (`label=...`, `id=...`, `role=...`) over pixel coordinates.
- **Always stop sessions (`mote stop` / `trap cleanup EXIT`)** — never rely on `idleTimeoutSec` reaping. Verify with `mote status`.
- **`mote attach` for local Metro vs `mote lease` for QA/PR runs** — `attach` hooks into an already-booted local simulator and `detach` leaves it running; `lease` creates an isolated slimmed clone (`iosSlimMode`: `slim` default, `auto` on-demand, `off` stock; configurable via `PATCH /api/config` or `MOTE_IOS_SLIM_MODE`) from the warm pool.
- **Run `mote doctor` if iOS RAM spikes** — `ios-dyld-cache` detects missing simulator dyld shared caches (with the exact `xcrun simctl runtime dyld_shared_cache update <runtime>` fix) and host-level unshared `__DATA_CONST` regressions.
- **Keep `autoDismissAlerts: true` for ATT** — Apple excludes "Ask App Not to Track" from `xcrun simctl privacy grant all`.
- **Never print, log, or commit auth tokens** — load `MOTE_AUTH_TOKEN` silently without `set -x`; persist hosts in `~/.config/mote/hosts.json` (`0600`) via `mote host add`.
