# Raw Swift/Xcode, Android APKs & Persistent State

Mote has zero dependency on Expo or React Native. Native `UIAccessibility` / SwiftUI trees on iOS and `uiautomator` on Android work out of the box.

## 1. Build, upload & launch a raw Swift / Xcode iOS app

### Check the host iOS runtime first

Check which iOS runtimes are installed on the target host (`mote doctor --json` on the host, or `GET /api/devices`). Compare against your project's `IPHONEOS_DEPLOYMENT_TARGET`:

```bash
grep IPHONEOS_DEPLOYMENT_TARGET ExampleApp.xcodeproj/project.pbxproj
```

### Build for the simulator

If the project targets a newer iOS than the host runs, lower `IPHONEOS_DEPLOYMENT_TARGET` at build time:

```bash
# Example: project targets iOS 26.5, host runs iOS 26.4 -> build with 26.0
IPHONEOS_DEPLOYMENT_TARGET=26.0 xcodebuild \
  -scheme ExampleApp \
  -sdk iphonesimulator \
  -destination 'generic/platform=iOS Simulator' \
  -configuration Debug \
  -derivedDataPath /tmp/example-derived build
```

### Add `mote.json` without `easProfile`

For raw Xcode builds, omit `easProfile` so `mote ensure` knows not to query EAS:

```json
{
  "ios": { "bundleId": "com.example.app" },
  "autoDismissAlerts": true,
  "grantPermissions": true
}
```

### Install and launch with `mote install`

Works from any machine — no local Xcode required on the client. `mote install` automatically archives a `.app` directory into `<Name>.app.tar.gz` (preserving symlinks and executable permissions) and uploads it using your saved host auth:

```bash
mote install /tmp/example-derived/Build/Products/Debug-iphonesimulator/ExampleApp.app --launch
```

Accepted formats: `.app` directory, `.app.tar.gz`, `.tar.gz`, `.tgz`, `.zip` (containing a `.app`), or `.apk`.

Raw HTTP API fallback (`curl`):

```bash
APP_PATH="/tmp/example-derived/Build/Products/Debug-iphonesimulator/ExampleApp.app"
tar -czf /tmp/ExampleApp.app.tar.gz -C "$(dirname "$APP_PATH")" "$(basename "$APP_PATH")"

# Upload via octet-stream without printing MOTE_AUTH_TOKEN
curl -fsS -X POST "https://sim.example.com/api/sessions/$SESSION_ID/install?launch=true" \
  -H "Authorization: Bearer $MOTE_AUTH_TOKEN" \
  -H "Content-Type: application/octet-stream" \
  -H "X-Filename: ExampleApp.app.tar.gz" \
  --data-binary @/tmp/ExampleApp.app.tar.gz
```

Both the `X-Filename` header and `?filename=<name>` query parameter are supported. You can also drag-and-drop artifacts onto the device stage in the web viewer, or pass `{ "url": "<build-url>", "launch": true }` as JSON.

### Verify launch

```bash
mote snapshot "$SESSION_ID"    # expect foregroundApp == com.example.app and @e1..@eN refs
```

### Fast local & remote iteration with `mote dev` and `--hot`

`mote dev` watches your local Xcode project (150ms polling, debounced 150ms), auto-matches the target session's iOS runtime via a temporary `.xcconfig` (zero edits to `.xcodeproj`), builds with `xcodebuild`, and pushes minimal delta `.app` updates (`?delta=true&launch=true`, falling back to a full upload on HTTP `409 DELTA_NO_BASE`):

```bash
# Incremental xcodebuild + delta .app install on every save
mote dev "$SESSION_ID"

# Experimental single-file Swift hot reload (~1s, @State preserved when ABI-safe)
mote dev "$SESSION_ID" --hot

# Single build + install without watching (CI / scripted)
mote dev "$SESSION_ID" --once --json
```

Optional `mote.json` defaults: `ios.project`, `ios.workspace`, `ios.scheme`, `ios.derivedDataPath`. With `--hot`, single `.swift` file edits compile via `swift-frontend -primary-file`, pass a static ABI safety check (`*QOMQ` opaque-type descriptors, `Wvd`/`MF`/`Mn` metadata), generate pure-Go arm64 trampolines for hidden symbols, link `patch_<n>.dylib`, ad-hoc sign, and upload to `POST /api/sessions/:id/hot-reload`. Structural/ABI-breaking changes (or compile errors) automatically fall back to incremental `xcodebuild` + delta install and refresh baseline symbols.

## 2. Install & launch an Android `.apk`

Install a local `.apk` (from `./gradlew assembleDebug` or CI) directly:

```bash
mote install ./app-debug.apk --launch
mote snapshot "$SESSION_ID"
```

Raw HTTP API fallback (`curl`):

```bash
curl -fsS -X POST "https://sim.example.com/api/sessions/$SESSION_ID/install?launch=true" \
  -H "Authorization: Bearer $MOTE_AUTH_TOKEN" \
  -H "Content-Type: application/octet-stream" \
  -H "X-Filename: app-debug.apk" \
  --data-binary @app/build/outputs/apk/debug/app-debug.apk
```

On Android, `POST /api/sessions/:id/install` runs `adb install -r` and best-effort `adb shell pm grant` for common runtime permissions (when `grantPermissions !== false`).

### Installing from a URL

```bash
curl -fsS -X POST "https://sim.example.com/api/sessions/$SESSION_ID/install" \
  -H "Authorization: Bearer $MOTE_AUTH_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"url":"https://artifacts.example.com/app-debug.apk","launch":true,"grantPermissions":true}'
```

URL installs are cached on the host under `~/.cache/mote/builds/<sha256(url)>/`.

## 3. Persist login state across sessions (`--persist`)

Use `--persist` to keep the **entire cloned device** across `stop`/`lease` cycles — installed apps, logins, Keychain/Keystore entries, and system permissions stay intact:

- **iOS:** keeps the cloned simulator (`simctl clone`).
- **Android:** keeps the cloned writable AVD.

Both are protected from `mote prune` and orphan reaping via `persisted-sessions.json`.

```bash
# First run: lease a named persisted device and sign in
SESSION_ID="$(mote lease --platform ios --name login-qa --persist --json | jq -r '.sessionId')"
# (or --platform android)
mote open "$SESSION_ID" com.example.app
# Sign in via CLI or browser Interact mode (for 2FA/SSO)
mote stop "$SESSION_ID"                 # shuts down the clone without deleting it

# Next run: same platform + name + --persist boots the exact same device back up
SESSION_ID="$(mote lease --platform ios --name login-qa --persist --json | jq -r '.sessionId')"
# Output shows: Persist: yes (resumed)

# Permanently remove the persisted clone when done
mote stop "$SESSION_ID" --forget
```

Toggle persistence on an active session via `PATCH /api/sessions/:id { "persist": true|false }` or the viewer header toggle.

## 4. Lightweight app data snapshots (`mote state`)

When you only need a single app's data container (without keeping a full cloned simulator, Keychain/Keystore items, or system permissions):

```bash
# Save after logging in or seeding test data
mote state save "$SESSION_ID" logged-in com.example.app

# Restore into a fresh session and launch immediately
mote state restore "$NEW_SESSION_ID" logged-in com.example.app --launch

# List or remove saved snapshots on the host
mote state list --json
mote state delete logged-in
```

## 5. Additional app & device helpers

```bash
mote apps "$SESSION_ID" --json                          # list installed user apps
mote clear-data "$SESSION_ID" com.example.app           # Android pm clear; iOS terminate + privacy reset + container wipe
mote file push "$SESSION_ID" ./sample.pdf               # iOS Files.app / Android /sdcard/Download
mote push "$SESSION_ID" ./payload.json --bundle com.example.app --push-type alert   # iOS simulated APNs
```
