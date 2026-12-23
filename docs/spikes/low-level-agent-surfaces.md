# Spike: Low-level agent surfaces (web inspector, prefs, container files)

Status: proposal · Scope: `apps/cli` (daemon + CLI + MCP) · Constraint: pure Go stdlib, same surface on iOS and Android.

Three surfaces that let an agent look *inside* the app under test instead of only at pixels and the AX tree:

| # | Surface | CLI | Value |
| --- | --- | --- | --- |
| 1 | WebView / browser inspector | `mote web eval\|console\|network` | Debug hybrid/web apps (JS errors, failed XHRs) |
| 2 | App preferences | `mote device prefs get\|set\|delete` | Seed/inspect feature flags, auth state, onboarding |
| 3 | Container files | `mote device container ls\|read\|write` | Inspect/seed SQLite, JSON, caches |

All commands take an optional `[sessionId]` (resolved by `splitOptionalActionSession` / `session_default.go`, like `clear-data`), support `--json`, and follow the existing `mote device ...` dispatch in `commands_device_overrides.go` (`runDevice`); `mote web` is a new top-level case in `main.go`.

## Corrections to the starting assumptions (read first)

1. **The webinspectord keepalive cannot carry RPC.** `ensureWebInspectorKeepalive` (`ios_webinspector.go:553`) holds an *idle* socket whose reader discards every frame; it only keeps launchd's on-demand `webinspectord` resident. `CaptureIosWebElementsFromSocket` dials a **fresh** connection per call and redoes the handshake (`_rpc_reportIdentifier` → `_rpc_forwardGetListing` → `_rpc_forwardSocketSetup` → `_rpc_forwardSocketData`, with `Target.targetCreated` / `Target.sendMessageToTarget` / `Target.dispatchMessageFromTarget` wrapping on iOS 16+). `eval` can reuse that flow as-is; `console`/`network` need a **second, long-lived per-session inspector connection** (keepalive stays as is). Plan: extract steps 1–5 into a `webInspectorSession` type and make `CaptureIosWebElements*` a thin client of it.
2. **iOS prefs must go through `cfprefsd`.** Editing `Library/Preferences/<id>.plist` directly while the app (or cfprefsd cache) is live is silently overwritten. Use `xcrun simctl spawn <udid> defaults ...` (in-simulator cfprefsd) for writes; direct plist reads via `plutil` are fine.
3. **Android `adb root` restarts adbd.** That kills the `MoteDriver` forward and persistent shell (`android_driver.go`). Root must be negotiated once at session start (and the driver re-established), never lazily per call — hence `run-as` first, root only as a pre-flight fallback.
4. **There is no WebSocket client in the daemon.** `websocket.go` is server-only (`upgradeWebSocket`, `wsConn`). Android CDP needs a ~150-line stdlib client (`android_cdp.go`).
5. `mote state save/restore` already proves both container primitives (`get_app_container … data`, `run-as … tar`, `state.go:316-510`). Surfaces 2 and 3 should share one extracted `resolveAppDataRoot()` with it, not re-implement.

## 1. `mote web` — WebView / browser inspector

### CLI
```
mote web eval    [sessionId] <js> [--await] [--timeout 5000] [--target <id>] [--json]
mote web console [sessionId] [--follow] [--level error|warn|log|info|debug] [--limit 200] [--since <seq>]
mote web network [sessionId] [--follow] [--failed] [--limit 200] [--since <seq>] [--bodies]
mote web targets [sessionId]                 # list inspectable pages (needed to disambiguate)
```

### HTTP (all under `/api/sessions/:id`, Bearer auth, routed next to `clear-data` in `server.go`)
| Method + path | Body / query | Response |
| --- | --- | --- |
| `POST /web/eval` | `{expression, awaitPromise?, timeoutMs?, targetId?}` | `{result:{type,value,description?}, exception?:{text,stack?}, targetId}` |
| `GET /web/console` | `?limit&since&level` | `{entries:[{seq,ts,level,text,url?,line?,stack?}], nextSeq}` |
| `GET /web/network` | `?limit&since&failed` | `{entries:[{seq,ts,requestId,method,url,status?,mime?,durationMs?,failed?,errorText?}], nextSeq}` |
| `GET /web/targets` | — | `{targets:[{id,title,url,app,type}]}` |
| `WS /ws/web?stream=console,network` | — | NDJSON frames `{stream,entry}`; add `"web"` to the kind whitelist in `handleWS` (`server.go:~2357`) + a `case "web"` in `handleSessionWS`, mirroring `logs` |

`--follow` = the WS; non-follow = a snapshot of the per-session ring buffer (500 entries/stream, drop-oldest). The first call lazily enables the domains; both protocols replay buffered console messages on enable (`Console.enable` / `Runtime.enable`), so little is lost. Entries carry a monotonic `seq` so agents poll with `since=nextSeq`.

### MCP (convention: `session_*`, `mcpToolDefinitions()` in `mcp_tools.go`; tools are `taskSupport: forbidden`, so **no streaming** — long-poll instead)
`session_web_eval {sessionId, expression, awaitPromise?, targetId?}` · `session_web_console {sessionId, since?, level?, limit?, waitMs?}` · `session_web_network {sessionId, since?, failed?, limit?, waitMs?}` · `session_web_targets {sessionId}`. `waitMs` (≤10 000) blocks until a new entry or timeout.

### Implementation
- **iOS** (`ios_webinspector.go` → new `web_inspector.go`): `webInspectorSession` per UDID holds the plist connection, `connID/appID/pageID/senderID`, a target-id map, and request-id correlation (outer `Target.sendMessageToTarget` id → inner id). Commands: `Runtime.evaluate` (`returnByValue`, `awaitPromise`), `Console.enable` → `Console.messageAdded`, `Network.enable` → `Network.requestWillBeSent / responseReceived / loadingFinished / loadingFailed`. Keep the existing quirk: ignore the outer `-32601` before `Target.targetCreated`. Re-handshake when the keepalive's cleanup (socket-cache eviction) fires after a simulator reboot.
- **Android** (`android_cdp.go`): discover sockets with `adb -s <serial> shell cat /proc/net/unix` → `chrome_devtools_remote` and `webview_devtools_remote_<pid>`; `adb -s <serial> forward tcp:0 localabstract:<name>` (prints the host port; remove with `adb forward --remove` on session stop, as `MoteDriver` already does); `GET http://127.0.0.1:<port>/json/list` → `webSocketDebuggerUrl`; CDP over WS: `Runtime.evaluate`, `Runtime.enable` → `consoleAPICalled` + `exceptionThrown`, `Log.enable` → `entryAdded`, `Network.enable`. Pick the pid owning the foreground package (`foregroundApp` from snapshot state) first, Chrome second.
- Normalise both into one `WebConsoleEntry` / `WebNetworkEntry` type so CLI/MCP/WS are platform-agnostic.

## 2. `mote device prefs` — key-value state

### CLI
```
mote device prefs get    [sessionId] <bundleOrPkg> [key] [--file <name>] [--reveal] [--json]
mote device prefs set    [sessionId] <bundleOrPkg> <key> <value> [--type string|int|bool|float] [--file <name>]
mote device prefs delete [sessionId] <bundleOrPkg> <key> [--file <name>]
```
`--file` selects the Android `shared_prefs/<name>.xml` (default `<pkg>_preferences`) or an iOS defaults domain (default `<bundleId>`; app-group domains via `get_app_container <udid> <id> groups`). Without `--type`, `set` infers (`true|false`→bool, integer→int, decimal→float, else string); `get` always returns typed values `{key,type,value}`.

### HTTP
`GET /prefs?app=&key=&file=&reveal=` · `PUT /prefs {app,key,value,type?,file?}` · `DELETE /prefs?app=&key=&file=`. Errors: `PREFS_NOT_FOUND` (404), `PREFS_UNSUPPORTED_TYPE` (422), `ANDROID_NOT_DEBUGGABLE` (403).

### MCP
`session_prefs_get {sessionId, app, key?, file?, reveal?}` · `session_prefs_set {sessionId, app, key, value, type?, file?}` · `session_prefs_delete {sessionId, app, key, file?}`.

### Implementation (new `app_prefs.go`, driver methods on `DeviceDriver` in the style of `state.go`)
- **iOS**: read = `get_app_container <udid> <bundleId> data` + `plutil -convert json -o - Library/Preferences/<domain>.plist` (handles binary plists; `Data`/`Date` values return as `{"$type":"data","base64":…}` rather than failing). Write/delete = `xcrun simctl spawn <udid> defaults write|delete <domain> <key> -string|-int|-bool|-float <v>`. Terminate the app first (same as `mote clear-data`) unless `--no-stop`.
- **Android**: read = `adb exec-out run-as <pkg> cat shared_prefs/<file>.xml` → `encoding/xml` (`<string name>`, `<int|long|float|boolean name value>`, `<set>`). Write = parse → mutate → re-serialize on host → `run-as <pkg> sh -c 'cat > shared_prefs/<file>.xml'` via `runWithInput` (`clipboard.go`). `am force-stop <pkg>` first — SharedPreferences are cached in-process and would overwrite the edit. Jetpack DataStore (`datastore/*.preferences_pb`) is protobuf: out of scope v1 (use `container read`).

## 3. `mote device container` — app container files

### CLI
```
mote device container ls    [sessionId] <bundleOrPkg> [relPath]            [--json]
mote device container read  [sessionId] <bundleOrPkg> <relPath> [--out <file>] [--max-bytes N]
mote device container write [sessionId] <bundleOrPkg> <relPath> --in <file> [--no-stop]
```
### HTTP
`GET /container/ls?app=&path=` → `{root, entries:[{name,type:file|dir|symlink,size,mtime}]}` · `GET /container/file?app=&path=` → `application/octet-stream` (+ `X-Mote-Truncated`) · `PUT /container/file?app=&path=` raw body (same raw-upload convention as `/install` + `X-Filename`, `server.go:2014`).
### MCP
`session_container_ls {sessionId, app, path?}` · `session_container_read {sessionId, app, path, maxBytes?, encoding?: "utf8"|"base64"}` · `session_container_write {sessionId, app, path, contentBase64}` (MCP bodies are JSON; capped by the write limit below).

### Implementation (new `app_container.go`)
- **iOS**: root = `simctl get_app_container <udid> <bundleId> data`; operate on the host filesystem with `os.ReadDir` / `os.Open` / atomic temp-file + `rename`. Roots `app` and `groups` are exposed read-only via an optional `--root data|bundle|group:<id>`.
- **Android**: root `/data/data/<pkg>`. `ls` = `run-as <pkg> ls -lA --time-style=+%s -- <path>`; read = `exec-out run-as <pkg> head -c <N> -- <path>`; write = stream stdin to `run-as <pkg> sh -c 'cat > "$1"' sh <path>` (path passed as `$1`, **never** interpolated into the script). With root fallback, `chown <uid>:<uid>` (uid from `stat -c %u /data/data/<pkg>`) + `restorecon` after write.

## iOS vs Android parity

| Capability | iOS Simulator primitive | Android Emulator primitive | Known gap / limitation |
| --- | --- | --- | --- |
| web eval/console/network transport | `webinspectord` unix socket (`RWI_LISTEN_SOCKET` via `simctl getenv`) + bplist frames | `adb forward tcp:0 localabstract:*devtools_remote*` + CDP WebSocket | iOS `WKWebView` needs `isInspectable = true` (iOS 16.4+ SDK builds); Safari always inspectable. Android WebView needs app-side `setWebContentsDebuggingEnabled(true)`; Chrome socket exists only while Chrome runs (mind the first-run flow, cf. `fix/chrome-fre-and-safari-webkit-ax`) |
| console events | `Console.messageAdded` | `Runtime.consoleAPICalled`, `exceptionThrown`, `Log.entryAdded` | WebView console may surface via `consoleAPICalled` only; dedupe against `Log.entryAdded` by text+ts |
| network events | `Network.*` | `Network.*` | Response bodies opt-in only (`--bodies`); WebSocket frames not captured v1 |
| prefs read | `plutil -convert json` on `Library/Preferences/<domain>.plist` | `run-as <pkg> cat shared_prefs/*.xml` | Android: debuggable apps only, or root |
| prefs write | `simctl spawn defaults write` | host XML edit + `run-as … cat >` + `force-stop` | iOS values with `Data`/`Date` are read-only in v1; Android DataStore unsupported |
| container ls/read/write | host FS under `simctl get_app_container … data` | `run-as <pkg>` under `/data/data/<pkg>` | **Android Play Store (non-`google_apis`) images**: `adb root` is refused (`adbd cannot run as root in production builds`); release/Play-installed apps are not debuggable → `ANDROID_NOT_DEBUGGABLE` with hint "use a debug build or a `google_apis`/AOSP AVD". `/sdcard/Android/data/<pkg>` is out of scope v1 |
| Root fallback | n/a (no sandbox on simulator) | `adb root` at session start, only on non-Play images; re-establish `MoteDriver` after adbd restart | Needs a per-session `rootAvailable` flag probed at lease; never probed lazily |
| Preflight debuggability | `get_app_container` exit code (app installed?) | `run-as <pkg> true` exit code | Identical error envelope: `{code, message, hint, stderr}` |

Error-code parity: both platforms return the **same codes** (`APP_NOT_INSTALLED`, `ANDROID_NOT_DEBUGGABLE`, `INVALID_PATH`, `PAYLOAD_TOO_LARGE`, `WEB_NO_TARGET`, `WEB_EVAL_FAILED`, `PREFS_*`, `CONTAINER_*`) via `NewApiError` / `deviceErrorCode`, so agents branch on code, not platform.

## Security & sandboxing guardrails

**Identifier hygiene (all three surfaces).** `bundleOrPkg` must match `^[A-Za-z0-9][A-Za-z0-9._-]{0,254}$` before reaching any `exec` (blocks flag/arg injection like `--help`, `../`); always pass after `--` where the tool supports it. Never build shell strings with user input; Android paths are positional `$1` args.

**Path traversal (container, prefs `--file`).**
- Lexical gate: reject empty-after-clean escape, absolute paths, any `..` segment, backslash, NUL, and `~`; normalise with `path.Clean` (POSIX semantics on both sides, never `filepath` on Android paths).
- iOS: after join, `filepath.EvalSymlinks` the root and the target (or its parent for writes) and require `strings.HasPrefix(resolved, root+sep)`; `Lstat` the leaf and refuse symlink writes. This defends against apps that plant symlinks out of the container.
- Android: no host FS, so resolve on-device: `run-as <pkg> readlink -f -- <path>` must stay under `/data/data/<pkg>/` (or `/data/user/0/<pkg>/`); same symlink-leaf refusal for writes.
- `--file` for prefs is a bare name `[A-Za-z0-9._-]+` (no separators), `.xml`/`.plist` suffix appended by the daemon.

**Size & rate caps** (constants in one place; override via `MOTE_*` env, hard ceilings not overridable per request):
| Op | Default | Hard cap |
| --- | --- | --- |
| `container read` | 5 MB (truncate + `X-Mote-Truncated`) | 25 MB |
| `container write` | — | 25 MB (`PAYLOAD_TOO_LARGE`, 413) |
| `container ls` | 1 000 entries | 5 000 |
| prefs value | — | 256 KB |
| `web eval` result | 1 MB (truncate) | 5 MB; expression ≤ 64 KB; timeout ≤ 30 s |
| web ring buffers | 500 entries/stream | 5 000; per-entry text ≤ 8 KB |
| network response body | off | 256 KB, text MIME only, `--bodies` opt-in |
JSON bodies already cap at `maxJSONBodyBytes = 2_000_000` (`util_io.go`); container write uses the raw-body path like `/install`.

**Secret redaction (default on).**
- Network entries mirror `net_proxy.go`'s rule: metadata only — drop `Authorization`, `Cookie`, `Set-Cookie`, `Proxy-Authorization` headers entirely; strip query-string *values* (`?token=abc` → `?token=***`); no bodies unless `--bodies`.
- Console text: mask `Bearer <…>`, JWT-shaped (`eyJ…\.…\.…`), and `key=value` pairs where key ∈ {`token`,`secret`,`password`,`passwd`,`api_key`,`apikey`,`authorization`,`cookie`,`session`}.
- Prefs `get`: values whose key matches the same list (case-insensitive substring) return `"***"` with `redacted:true` unless `--reveal` / `reveal=true`; `reveal` is recorded in activity. `set` echoes the value only if the key is non-sensitive.
- `container read` is raw by design (the caller asked for bytes) but: refuses known credential stores by default (`Library/Cookies/*`, `*.keychain*`, `Library/Application Support/**/Cookies*`) unless `--reveal`; never logs bytes.
- Never print `MOTE_AUTH_TOKEN`; none of these surfaces ever need it in a URL (WS uses the same `?token=` path as `logs`).

**Audit & concurrency.** Every mutating call (`eval`, `prefs set|delete`, `container write`) and every `--reveal` goes through `manager.RecordActivity` with the right actor (`agent` HTTP/CLI, `human` WS) and a 200-char truncated summary (path/key/expression — never value bytes), landing in `markers.json` for recordings. Writes `terminate`/`force-stop` the app first (the existing `state.go` behaviour) unless `--no-stop`. Respect the HITL rule: while a human is interacting, reject mutating calls with `409 HUMAN_ACTIVE` unless `--force` (new check: last `human` entry in `manager.Activity()` within ~10 s; no such guard exists today).

## Phased implementation order

| Phase | Deliverable | Size | Why here |
| --- | --- | --- | --- |
| **0** | Extract `resolveAppDataRoot(params)` + `safeRelPath()` + identifier validator from `state.go`; add `ANDROID_NOT_DEBUGGABLE` preflight. Table-driven traversal tests (incl. symlink-out). | S | Shared foundation for 2 and 3; no behaviour change to `state` |
| **1** | `container ls/read` (HTTP + CLI + MCP), iOS + Android | S | Smallest, read-only, immediately useful (inspect SQLite/JSON), proven primitives |
| **2** | `container write` + audit/size-cap/`--no-stop` plumbing | S | Mutating path; exercises the guardrails once, reused by prefs |
| **3** | `prefs get/set/delete` (iOS `defaults`/`plutil`; Android XML codec) | M | Highest agent leverage for seeding state (flags, onboarding, auth) without UI taps |
| **4** | `web eval` + `web targets` — extract `webInspectorSession`; stdlib WS client + CDP discovery | M | One-shot, no buffering; de-risks both transports before streaming |
| **5** | `web console` / `web network` ring buffers, redaction, `GET` + `since` cursor; MCP `waitMs` long-poll | M | Needs the persistent session from phase 4 |
| **6** | `--follow` via `WS /ws/web`; `docs/platform-parity.md` rows, `help.go` entries, `AGENTS.md` playbook | S | Polish; viewer UI deliberately out of scope |

**Testing.** Reuse existing seams: `TestCaptureIosWebElementsMockSocket` (mock webinspectord socket, incl. `Target.*` wrapping) for iOS sessions; an `httptest` + hand-rolled WS server for CDP; the fake `DeviceDriver.run` runner used by `state` tests for `run-as`/`simctl` (assert argv, never a shell string). Gate real-device coverage behind the existing e2e leases (one Safari page, one debug APK with a known `shared_prefs` file). Run `go test -race -count=1 ./...` per `AGENTS.md`.

## Open questions
- Should `prefs`/`container` default to `--no-stop` when a human is interacting, or always refuse (current proposal: refuse with `HUMAN_ACTIVE`)?
- `web eval` is arbitrary JS in the page — acceptable under the existing Bearer-token trust model (same as `/install`), or gate behind a host config flag (`allowWebEval`, default true)?
- iOS `Network.getResponseBody` through `Target` wrapping is untested on iOS 26; verify in phase 5 before committing to `--bodies` on iOS.
