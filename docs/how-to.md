# Mote How-To Recipes

Practical, copy-pasteable workflows for iOS Simulators and Android Emulators. All examples use placeholder values (`sim.example.com`, `com.example.app`, `<token>`).

---

## 1. Local dev without cloning (`mote attach` / `mote detach`)

Attach to an already-booted simulator or emulator in place — no cloning, booting, shutting down, or deleting:

```bash
# Start the embedded daemon locally
mote daemon

# Attach to the booted device (auto-picks if only one is booted)
SESSION_ID="$(mote attach -q)"

# Drive it normally
mote snapshot "$SESSION_ID"
mote tap "$SESSION_ID" "label=Continue" --settle

# Detach cleanly — your simulator stays booted with state intact
mote detach "$SESSION_ID"
```

---

## 2. Live Metro + local APIs on a remote Mac Mini (`mote forward`)

Forward your laptop's local ports to a remote simulator over Mote's authenticated WebSocket — no LAN, VPN, or ngrok required:

```bash
mote lease --platform ios --name "dev-local" --idle 30m --json
SESSION_ID="<sessionId>"

# Forward Metro (8081) and a local API (5100), and print the Expo dev-client URL
mote forward "$SESSION_ID" 8081 5100 --print-expo-url exp+myapp
```

On iOS, shared loopback exposes `http://127.0.0.1:8081` and `http://127.0.0.1:5100`. On Android, `mote forward` runs `adb reverse` automatically.

---

## 3. Stay logged in across runs (`--persist` vs `mote state`)

Use `--persist` to keep the full cloned device (apps, logins, Keychain/Keystore, permissions) across `stop`/`lease` for the same `--name`:

```bash
# First run: create and sign in
mote lease --platform ios --name login-qa --persist --json
SESSION_ID="<sessionId>"
mote open "$SESSION_ID" com.example.app
# ... sign in ...
mote stop "$SESSION_ID"

# Next run: resumes the exact same clone
mote lease --platform ios --name login-qa --persist --json

# Permanently delete the persisted clone
mote stop "$SESSION_ID" --forget
```

For lightweight single-app data snapshots (without Keychain/Keystore or system permissions), use `mote state`:

```bash
mote state save "$SESSION_ID" logged-in com.example.app
mote state restore "$NEW_SESSION_ID" logged-in com.example.app --launch
```

---

## 4. One-command Expo / React Native bootstrap (`mote.json` + `mote ensure`)

Add `mote.json` at your repo root:

```json
{
  "ios": { "bundleId": "com.example.app", "easProfile": "preview-simulator" },
  "android": { "packageId": "com.example.app", "easProfile": "preview-simulator" },
  "autoDismissAlerts": true,
  "grantPermissions": true
}
```

Bootstrap a standalone `preview-simulator` build (uses the host build cache):

```bash
mote lease --platform ios --name "pr-123" --idle 30m --record --json
SESSION_ID="<sessionId>"
mote ensure "$SESSION_ID"
```

For JS-only changes, publish an OTA update and relaunch:

```bash
eas update --branch preview --message "PR #123"
mote open "$SESSION_ID" com.example.app
```

For live Metro dev clients (`development-simulator`), always use the `?url=` deep link (never `?__expo_url=`):

```bash
mote open "$SESSION_ID" "exp+example://expo-development-client/?url=<encoded-tunnel-url>"
```

---

## 5. Build, upload & test a raw Swift / Xcode iOS app

```bash
# Build for simulator (lower IPHONEOS_DEPLOYMENT_TARGET if project > host runtime)
IPHONEOS_DEPLOYMENT_TARGET=26.0 xcodebuild \
  -scheme ExampleApp -sdk iphonesimulator \
  -destination 'generic/platform=iOS Simulator' \
  -configuration Debug -derivedDataPath /tmp/example-derived build

# Archive the .app bundle
tar -czf /tmp/ExampleApp.app.tar.gz \
  -C /tmp/example-derived/Build/Products/Debug-iphonesimulator ExampleApp.app

# Upload to the session without printing MOTE_AUTH_TOKEN
curl -fsS -X POST "https://sim.example.com/api/sessions/$SESSION_ID/install" \
  -H "Authorization: Bearer $MOTE_AUTH_TOKEN" \
  -H "Content-Type: application/octet-stream" \
  -H "X-Filename: ExampleApp.app.tar.gz" \
  --data-binary @/tmp/ExampleApp.app.tar.gz

# Launch and verify
mote open "$SESSION_ID" com.example.app
mote snapshot "$SESSION_ID"
```

### Fast loop with `mote dev --hot`

Watch your local Xcode project and push minimal delta `.app` updates (or ~1s live SwiftUI hot reload with `--hot`) to a local or remote Mac — zero `.xcodeproj` edits, with automatic fallback to an incremental delta rebuild on structural ABI changes:

```bash
# Install a built .app bundle directly (auto-archives and uploads)
mote install /tmp/example-derived/Build/Products/Debug-iphonesimulator/ExampleApp.app --launch

# Watch + incremental delta .app sync on save
mote dev "$SESSION_ID"

# Experimental live SwiftUI hot reload (~1s, safe fallback on ABI changes)
mote dev "$SESSION_ID" --hot
```

---

## 6. Fast autonomous agent QA loop

Prefer `--settle` over extra snapshots and `batch` for multi-step flows:

```bash
mote snapshot "$SESSION_ID"
mote tap "$SESSION_ID" @e3 --settle
mote wait "$SESSION_ID" text "Email" --timeout 10000

mote batch "$SESSION_ID" '[
  {"type":"fill","selector":"id=email","text":"alice@example.com"},
  {"type":"tap","selector":"label=Continue"},
  {"type":"wait","text":"Home","timeoutMs":10000},
  {"type":"snapshot"}
]'
```

---

## 7. Record, bookmark & share tightly cropped PR replays

```bash
mote lease --platform ios --name "pr-42" --record --json
SESSION_ID="<sessionId>"

mote mark "$SESSION_ID" "checkout start"
# ... run checkout flow ...
mote mark "$SESSION_ID" "checkout complete"

mote stop "$SESSION_ID"

# Find exact marker timestamps, then share a cropped replay
mote inspect "$SESSION_ID" --json
mote share "$SESSION_ID" --from 1:12 --to 1:48
```

---

## 8. Human-in-the-loop takeover for 2FA / SSO

1. Share the `viewUrl` from `mote lease` and keep the session running.
2. In the browser, switch the side rail from **Watch** to **Interact** to complete 2FA/SSO.
3. Inspect what changed before resuming automation:

```bash
mote activity "$SESSION_ID" --actor human
mote snapshot "$SESSION_ID"
```

---

## 9. Files, push notifications, biometrics, Dynamic Island & accessibility

```bash
# Push a file to Files.app / /sdcard/Download
mote file push "$SESSION_ID" ./sample.pdf

# Simulated push notification (iOS)
mote push "$SESSION_ID" ./payload.json --bundle com.example.app --push-type alert

# Simulate Face ID / Touch ID / fingerprint match
mote biometric "$SESSION_ID" match

# Capture expanded Dynamic Island on iOS
mote screenshot "$SESSION_ID" --window --long-press 0.5 0.05 750 --settle 400 --out island.png

# Dark mode & large accessibility text
mote device "$SESSION_ID" --appearance dark --text-size ax-l

# Visual pixel diff between two PNGs
mote diff --visual before.png after.png --out diff.png --mask-status-bar --json
```

---

## 10. CI / GitHub Actions headless QA with guaranteed cleanup

Always install a `trap` so sessions are never left running on failure or abort:

```bash
#!/usr/bin/env bash
set -euo pipefail

SESSION_ID=""
cleanup() {
  if [ -n "$SESSION_ID" ]; then
    mote stop "$SESSION_ID" || true
  fi
}
trap cleanup EXIT

SESSION_ID="$(mote lease --platform ios --name "ci-${GITHUB_RUN_ID:-local}" --idle 15m --record --json | jq -r '.sessionId')"
mote ensure "$SESSION_ID"
mote batch "$SESSION_ID" --file tests/smoke-flow.json
```

---

## 11. Multi-host pooling & disk reclamation

```bash
# Register remote hosts (tokens are saved to ~/.config/mote/hosts.json, chmod 0600)
mote host add https://sim-a.example.com --name mac-mini-a --token "$MOTE_AUTH_TOKEN_A"
mote host add https://sim-b.example.com --name mac-mini-b --token "$MOTE_AUTH_TOKEN_B"
mote host list

# mote lease automatically probes all hosts and picks the least-loaded healthy host
mote lease --platform ios --name "pool-test" --json

# Preview and reclaim stale temp files, expired recordings, and orphaned clones
mote prune --dry-run --host mac-mini-a
mote prune --builds --older-than 7d --host mac-mini-a
```

### Refresh an iOS golden template and recycle the warm pool (zero SSH)

```bash
SESSION_ID=$(mote lease --platform ios --device "iPhone 17 Pro" --no-pool --json | jq -r .sessionId)
mote ensure "$SESSION_ID"
# Optional: sign in as an E2E user or configure app state, then promote:
mote template promote "$SESSION_ID"      # swaps into mote-template-<device>-<runtime> and recycles warm pool
mote template list                       # inspect golden template status & warm/booting counts
mote pool recycle --device "iPhone 17 Pro"
mote template reset --device "iPhone 17 Pro"  # remove golden template and recycle warm pool
```
