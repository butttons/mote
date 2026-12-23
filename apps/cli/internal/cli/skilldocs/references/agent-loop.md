# Fast Agent UI Loop

Drive iOS Simulators and Android Emulators natively with zero XCUITest runner overhead. Prefer semantic selectors and `--settle` diffs over repeated full snapshots or pixel coordinates.

## 1. `mote attach` vs `mote lease`

| | `mote attach` | `mote lease` |
| --- | --- | --- |
| Device | Already-booted local iOS Simulator or Android Emulator | Isolated clone (`simctl clone` / multi-AVD) or pre-booted iOS warm pool |
| Best for | Interactive local dev with live Metro, zero-copy iteration | Parallel PRs, CI runners, remote hosts, clean-state QA |
| Recording default | Off (`--record` to enable) | Host `recordByDefault` (`--record` / `--no-record` override) |
| End command | `mote detach <id>` (keeps simulator booted & state intact) | `mote stop <id>` (releases clone & finalizes recording) |

```bash
# Local dev: attach to the single booted simulator (auto-picks if unambiguous)
mote daemon &
SESSION_ID="$(mote attach -q)"          # or: mote attach --platform ios --record
# ... drive normally ...
mote detach "$SESSION_ID"               # alias of mote stop; does NOT shut down or delete

# Isolated QA / PR run: lease from local or configured remote hosts
SESSION_ID="$(mote lease --platform ios --name "pr-123-$(date +%s)" --idle 30m --json | jq -r '.sessionId')"
```

Use a fresh unique `--name` per lease. Narrow device selection with `--device <name|id|udid>` and `--runtime <ver>` when multiple templates exist (avoids `DEVICE_AMBIGUOUS`), or target a specific host with `--host <name|url>`.

## 2. Guaranteed cleanup (`trap cleanup EXIT`)

Never rely on `idleTimeoutSec` reaping as cleanup. Install a trap as soon as the session ID variable exists:

```bash
#!/usr/bin/env bash
set -euo pipefail

SESSION_ID=""
cleanup() {
  if [ -n "$SESSION_ID" ]; then
    mote stop "$SESSION_ID" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

SESSION_ID="$(mote lease --platform ios --name "qa-${GITHUB_RUN_ID:-local}" --idle 15m --json | jq -r '.sessionId')"
# ... run flow ...
```

Verify nothing is left running afterward with `mote status`.

## 3. Core inspection & action commands

```bash
mote open "$SESSION_ID" com.example.app              # bundle/package ID or deep link (--force-stop on Android)
mote snapshot "$SESSION_ID"                          # @e1..@eN refs, roles, labels, values, frames

# Actions — pass --settle to get a UI diff + fresh elements instead of an extra snapshot
mote tap "$SESSION_ID" @e3 --settle                  # aliases: press, click
mote fill "$SESSION_ID" @e2 "hello@example.com" --settle
mote type "$SESSION_ID" "additional text" --settle   # types into the currently focused field
mote scroll "$SESSION_ID" down --settle              # up|down|left|right|top|bottom|refresh [0.1..1.0]
mote swipe "$SESSION_ID" 0.5 0.8 0.5 0.3 300 --settle
mote longpress "$SESSION_ID" @e3 800 --settle
mote back "$SESSION_ID" --settle                     # or: mote home / mote button <home|back|app_switcher|rotate>
```

### Selectors

Accepted anywhere `<@ref | selector>` is expected:

- **Ref:** `@e4` (from the latest `snapshot` — invalidated after mutations)
- **Explicit attributes:** `id=submit`, `label="Sign in"`, `text="Email"`, `role=AXButton enabled=true`
- **Fuzzy string:** `"Continue"` (matches text/label/id)
- **Normalized coordinates (last resort):** `0.5 0.36` (`0..1`)

### Filtered snapshots

Keep trees small and fast on complex screens. Refs remain valid:

```bash
mote snapshot "$SESSION_ID" --role button --text-contains "Allow" --max-nodes 5 --in-viewport
mote snapshot "$SESSION_ID" --id submit-btn --json
```

JSON output includes `totalElements`, `matched`, and `truncated` (native reader caps at 2500 iOS / 4000 Android nodes). When an iOS SpringBoard alert obscures the app tree, Mote automatically falls back to Vision screenshot OCR so alert buttons remain visible and tappable.

## 4. `wait`, `find`, and `diff` (and why never to poll `mote find`)

```bash
mote wait "$SESSION_ID" text "Welcome" --timeout 10000
mote wait "$SESSION_ID" absent "Loading..." --timeout 10000
mote wait "$SESSION_ID" "id=home-tab" --timeout 10000
mote wait "$SESSION_ID" idle                         # waits until AX tree is stable (~300ms)

mote find "$SESSION_ID" "label=Continue"             # one-shot lookup
mote find "$SESSION_ID" text "Welcome" exists        # prints only true / false
mote diff "$SESSION_ID"                              # AX diff against previous cached snapshot
mote diff --visual before.png after.png --out diff.png --mask-status-bar --json
```

> **Never poll `mote find` in a loop** to probe for optional alerts or buttons. Polling burns network round trips and floods the recording Activity timeline with `0 matched` events. Instead:
> 1. Enable `autoDismissAlerts: true` in `mote.json` (handled daemon-side).
> 2. Use `mote wait` when waiting for a known transition.
> 3. Take **one** `mote snapshot` to inspect everything on screen in a single round trip.

## 5. Single-round-trip `batch`

Execute 1–100 actions in a single `POST /api/sessions/:id/batch` request (`stopOnError` defaults to `true`):

```bash
mote batch "$SESSION_ID" '[
  {"type":"fill","selector":"id=email","text":"alice@example.com"},
  {"type":"tap","selector":"label=Continue","settle":true},
  {"type":"wait","text":"Home","timeoutMs":10000},
  {"type":"snapshot"}
]'

# Also accepts --file flow.json or --stdin, plus --continue-on-error
mote batch "$SESSION_ID" --file tests/smoke-flow.json --json
```

Supported action types: `tap`, `fill`, `scroll`, `longpress`, `swipe`, `text`/`type`, `key`, `button`, `home`/`back`, `wait`, `snapshot`, `find`, `diff`, `open`, `screenshot`.

## 6. Device controls, lock/unlock, screenshots

```bash
# Appearance, Dynamic Type / font scale, accessibility toggles, orientation, location
mote device "$SESSION_ID" --appearance dark --text-size ax-l --reduce-motion on --increase-contrast on
mote device "$SESSION_ID" --location 37.3349,-122.0090
mote device "$SESSION_ID" --appearance light --location clear

# Lock / unlock
mote lock "$SESSION_ID" --settle
mote unlock "$SESSION_ID" --settle

# Other shortcuts
mote appearance "$SESSION_ID" dark
mote location "$SESSION_ID" 37.3349 -122.0090
mote biometric "$SESSION_ID" match                   # or: fail
mote clipboard "$SESSION_ID" set "sample text"       # or: get
mote device "$SESSION_ID" rotate landscapeLeft
mote device "$SESSION_ID" shake                      # iOS
mote dismiss-alert "$SESSION_ID"

# Screenshots (PNG/JPEG; --window captures iOS Dynamic Island overlays)
mote screenshot "$SESSION_ID" --out /tmp/shot.png
mote screenshot "$SESSION_ID" --window --long-press 0.5 0.05 750 --settle 400 --out /tmp/island.png
```

## 7. Logs & vitals

```bash
# Plain text by default (--json for structured output)
mote logs "$SESSION_ID" --lines 100
mote logs "$SESSION_ID" --app com.example.app --tag ReactNativeJS --grep "Error"

# CPU/memory vitals
mote vitals "$SESSION_ID" --json
```

Check `scope` in `mote vitals`:
- **iOS:** `scope: "app"` (isolated app process). Software OpenGL/WebGL in the simulator uses more CPU than Metal on a physical device.
- **Android:** `scope: "emulator"` with `cpuNote` and `cpuCores` — reports summed multi-core CPU (can exceed `100%`) and total QEMU process RSS, not isolated app PSS.

## 8. Human-in-the-loop (HITL) collaboration

Every action is actor-tagged: CLI/HTTP/API calls are `agent`, browser viewer input is `human`, and lifecycle events are `system`.

1. Share the `viewUrl` returned by `mote lease` and leave the session running.
2. In the browser viewer, the human switches the side rail from **View only** to **Interact** to complete 2FA, SSO, or visual inspection.
3. Pause autonomous taps while they interact. When they finish, inspect what changed before resuming:

```bash
mote activity "$SESSION_ID" --actor human --limit 50
mote snapshot "$SESSION_ID"
```

Do not stop a session that a human is actively using without asking.

## 9. Output & exit codes

- Default output is human-readable; `--json` works on every command (`--format toon|json|human`).
- Default session: omit `<sessionId>` to use `MOTE_SESSION` or auto-pick the single active session.
- Exit codes: `0` ok · `1` general/validation error · `2` selector/element not found · `3` timeout · `4` host/auth unreachable.

## 10. Common platform caveats

- **iOS `CoreSimulatorBridge` wedge:** if a cold boot briefly returns an empty unlabeled root, the daemon restarts it automatically and retries.
- **Android `foregroundApp`:** inferred from the AX tree when `dumpsys` is empty or stuck on a launcher. Use `mote open <id> <pkg> --force-stop` to recover a hung splash without wiping login state.
- **Sensitive fields / OTPs:** never run `mote snapshot`, `mote diff`, or `mote screenshot` immediately after typing an OTP or password — digits can be exposed as accessibility nodes in logs.
