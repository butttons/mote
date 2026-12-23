# Expo & React Native Workflows

Use `mote.json` + `mote ensure` for one-command app bootstrap, pick the right EAS simulator build profile, and forward local Metro directly over Mote's authenticated WebSocket (`mote forward`) with zero LAN/VPN setup.

## 1. `mote.json` + `mote ensure`

Place `mote.json` at the repo root (discovered automatically from cwd or nearest parent directory):

```json
{
  "ios": { "bundleId": "com.example.app", "easProfile": "preview-simulator" },
  "android": { "packageId": "com.example.app", "easProfile": "preview-simulator" },
  "autoDismissAlerts": true,
  "grantPermissions": true
}
```

Bootstrap a leased session from anywhere inside the repo:

```bash
SESSION_ID="$(mote lease --platform ios --name "pr-123" --idle 30m --record --json | jq -r '.sessionId')"
mote ensure "$SESSION_ID"
```

What `mote ensure` does:
1. Checks `installedUserApps[]` and `foregroundApp` from session state.
2. If the app is missing, runs `eas build:list --platform <ios|android> --profile <easProfile> --status finished --limit 1 --json --non-interactive` and installs the latest finished build's `buildUrl`.
3. Reuses the host build cache (`~/.cache/mote/builds/<sha256(url)>/`), turning repeat installs into ~2s instead of re-downloading ~100 MB.
4. Pre-grants permissions (`grantPermissions !== false`), launches the app, and auto-dismisses known system alerts (`autoDismissAlerts: true`).

Useful flags:
- `--url <build-url>` — force download/reinstall even when the app is already installed (returns `alreadyInstalled: false`, `replaced: true`). Crucial when `preview-simulator` and `development-simulator` share the same version/build number.
- `--profile <easProfile>` — override `mote.json` (e.g. `--profile development-simulator`).
- `--app <bundleOrPackageId>` / `--cwd <dir>` — override app ID or manifest directory.
- `--no-grant-permissions` / `--no-auto-dismiss-alerts` — opt out per call.

## 2. Expo build profile matrix

| Profile (`eas.json`) | Build type | Best for | How to run on Mote |
| --- | --- | --- | --- |
| `preview-simulator` | Standalone (`developmentClient: false`, `ios.simulator: true`, Android `apk`, channel `preview`). JS bundle embedded — **no Metro needed**. | **Default for QA, E2E, CI, and PR screenshots.** | `mote ensure "$SESSION_ID"` and `mote open "$SESSION_ID" com.example.app`. Boots straight to the app. |
| `development-simulator` | Dev client (`developmentClient: true`, `ios.simulator: true`, Android `apk`, channel `development`). | **Live Fast Refresh** on unmerged branches / uncommitted JS. | `mote ensure "$SESSION_ID" --profile development-simulator`, start Metro, and open the `expo-development-client` deep link below. |
| `development` | Physical-device dev client (`distribution: internal`). | Live dev on physical phones. | Not used on simulators. |
| `preview` | Physical-device internal build (`distribution: internal`). | Internal / TestFlight testing. | Not used on simulators. |
| `production` | Store release (`channel: production`). | App Store / Play Store submission. | Not used on simulators. |

If your branch upgrades Expo SDK, React Native, or native dependencies/config plugins, rebuild the `development-simulator` build from that branch — an older cached dev client may fail to load the newer JS bundle.

## 3. Zero-LAN Metro forwarding (`mote forward`)

Forward local Metro and local backend ports directly to a remote iOS or Android session over Mote's authenticated `wss://` WebSocket — no LAN, VPN, Tailscale, or ngrok required:

```bash
# Start Metro in another terminal (stay in the branch/worktree)
npx expo start --dev-client --port 8081

# Forward Metro (8081) and an optional local API (5100) to the session
mote forward "$SESSION_ID" 8081 5100 --print-expo-url exp+example
```

How it works:
- **iOS:** shared host loopback exposes `http://127.0.0.1:8081` (and `:5100`) to the simulator.
- **Android:** `mote forward` wires `adb reverse` automatically (bypassing QEMU NAT) and cleans it up on exit / `mote stop`.
- **Remapping & port conflicts:** supports `<local>:<remote>`, `<local>:0` (ephemeral), `--auto-port` (picks a free port on `PORT_IN_USE`), and `--json` (prints ready state for scripts).

Point the app at `http://127.0.0.1:<remotePort>` using the exact deep-link format below.

## 4. Exact dev-client deep-link rule (never `?__expo_url=`)

Always open an Expo dev client using `/expo-development-client/?url=<encoded-url>`:

```bash
# Using mote forward (local Metro on 127.0.0.1:8081):
METRO_URL="http://127.0.0.1:8081"
ENCODED_URL="$(jq -rn --arg u "$METRO_URL" '$u | @uri')"
mote open "$SESSION_ID" "exp+example://expo-development-client/?url=${ENCODED_URL}"

# Or using Expo's --tunnel (`npx expo start --dev-client --tunnel`):
TUNNEL_URL="https://<slug>.exp.direct"
ENCODED_URL="$(jq -rn --arg u "$TUNNEL_URL" '$u | @uri')"
mote open "$SESSION_ID" "exp+example://expo-development-client/?url=${ENCODED_URL}"
```

> **Critical:** Never use `exp+<scheme>://?__expo_url=...` — `EXDevLauncherURLHelper` ignores it and leaves the simulator stuck on **"Searching for development servers…"**.

If you see the dev-client launcher during standalone QA, you installed `development-simulator` by mistake — reinstall with `mote ensure "$SESSION_ID" --profile preview-simulator --url <build-url>`.

## 5. JS-only PR loop (`eas update`)

When a PR touches only JavaScript/TypeScript (no native deps or config plugin changes), skip rebuilding by publishing an OTA update to the `preview-simulator` build's channel:

```bash
eas update --channel preview --environment preview --platform ios --message "PR #123"
# Android: --platform android
mote open "$SESSION_ID" com.example.app
```

On Android, pass `--force-stop` if the app is stuck on a cached splash (`mote open "$SESSION_ID" com.example.app --force-stop`).

## 6. Permissions & ATT auto-dismiss

With `grantPermissions: true` and `autoDismissAlerts: true` in `mote.json`:

- **Pre-grant on install:** daemon runs `xcrun simctl privacy <udid> grant all <bundleId>` on iOS and best-effort `adb shell pm grant` on Android.
- **Auto-dismiss alerts:** daemon inspects snapshots for blocking dialogs and taps via native HID (recorded in session activity and `markers.json`), in priority order:
  1. `Ask App Not to Track` (iOS ATT)
  2. `Allow While Using App` / `While using the app` (location)
  3. `Allow` (notifications, camera, photos, etc.)
  4. `Continue` (Expo Dev Client welcome sheet)

> **Gotcha:** Apple excludes **App Tracking Transparency (ATT)** from `xcrun simctl privacy grant all`. Even with `grantPermissions: true`, the ATT prompt can still appear — rely on `autoDismissAlerts: true` (or `mote dismiss-alert "$SESSION_ID"` / a single `mote snapshot` check). On Android `google_apis` images without Play Store, a `"Purchase Error"` / `"Play Store service is not connected"` dialog is expected emulator behavior — dismiss it with `OK`.

## 7. Platform notes

- **WebView debugging:** inspect embedded WebViews with `mote web eval "$SESSION_ID" "document.title"`, `mote web console "$SESSION_ID"`, and `mote web network "$SESSION_ID"`.
- **Manual EAS artifact install:** `eas build:view` requires the **full build UUID** (short prefixes fail) and has no `--non-interactive` flag.
- **Local vs remote Metro:** use `mote attach` for an already-booted local simulator on your Mac; use `mote lease` + `mote forward` when driving a remote Mote host.
