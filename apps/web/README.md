# @mote/web — mote landing page + viewer

The landing page (`/`) and web viewer (`/app`, `/app/:domain/sessions/:id`, `/app/:domain/settings`) for mote, built with [Effect UI](https://ui.effect.website) (`effect/ui`, `effect/ui/html`, `effect/ui/kit`) and Vite, deployed as one static Cloudflare Worker (`mote`) at https://mote.now.

- **Landing page** (`/`): hero, live activity demo, copyable `mote host start --tunnel` command, and CTAs linking to `/app`. Static assets (`favicon.svg`, `apple-touch-icon.png`, `og.png`, `llms.txt`, `icon.svg`, `404.html`) live in `public/`.
- **Sessions Dashboard** (`/app`): host health, search, status/platform filters, Device Pool strip, session cards, and the New Session modal.
- **Live Session Detail** (`/app/:domain/sessions/:id`): live viewport (H.264/WebCodecs over WS with automatic MJPEG fallback), tap/drag-to-swipe and keyboard/text input in Interact mode, device control bar, live logs drawer, and Inspector (Activity, Screenshots, Connect).
- **Settings** (`/app/:domain/settings`): recording retention presets, max concurrent sessions stepper, default idle timeout presets, host version/API version/capability badges, and a read-only upgrade notice for older hosts.
- **Capability negotiation:** reads `version`, `apiVersion`, and `capabilities` from `/api/health`. Missing `videoWs` falls back to MJPEG silently, missing `logs` shows a muted update notice, and missing `config`/`renameSession` hides edit controls.
- **Polish:** editable host nicknames and a `maxSessions` stepper in the Host Switcher, inline session rename in the header, version mismatch indicator, and a Changelog modal opened from the topbar version pill (`v0.1.0`).
- If the daemon can't be reached, or has no sessions or devices yet, the viewer shows onboarding and empty states instead.

## Develop

```sh
pnpm install
MOTE_API_URL=http://127.0.0.1:6080 pnpm --filter @mote/web dev   # proxies /api (incl. /api/ws)
pnpm --filter @mote/web typecheck
pnpm --filter @mote/web test        # Story + HtmlPlay tests over an in-memory SimApi
pnpm --filter @mote/web build       # → dist/
```

Deploy the static build to Cloudflare Workers (custom domain `mote.now` configured in `cloudflare.config.ts`):

```sh
pnpm --filter @mote/web run deploy
```

`vite dev` loads the Effect UI DevTools overlay and its MCP server (`http://127.0.0.1:4774/mcp`) through `DevToolsVite.plugin`.

## Layout

```
src/
  main.ts                  entry: BrowserRouter + FetchHttpClient only
  App.ts                   root: routes, viewer top bar, landing shell, changelog modal
  routes.ts                Route.union (/ landing, /app dashboard, /app/:domain/sessions/:id session, /app/:domain/settings, catch-all)
  domain.ts                wire Schemas, capability flags, query tags
  changelog.ts             UI version + release notes
  landing.html             landing markup reused by LandingPage
  landing-script.ts        landing copy-to-clipboard + demo loop
  landing-scoped.css       landing styles scoped under .landing
  api/SimApi.ts            HTTP + /api/ws service (one shared socket, reconnects)
  api/host.ts              localStorage host registry (mote.hosts) + URL builders
  api/pairing.ts           #pair= base64url decode, host auto-connect, hash clearing
  api/queries.ts           Query.Service (host, devices) + Query.StreamService (sessions, activity, screenshots)
  api/commands.ts          StartSession, StopSession, RenameSession, UpdateHostConfig, SendInput, TakeScreenshot, FetchSessionLogs, CopyText, Wait
  pages/LandingPage.ts     / landing route
  pages/Dashboard.ts       /app sessions dashboard
  pages/SessionPage.ts     /app/:domain/sessions/:id live session detail
  pages/SettingsPage.ts    /app/:domain/settings host settings + host info
  components/HostSwitcher.ts       hosts, nickname editing, maxSessions stepper, Pair Device QR modal
  components/ChangelogModal.ts     release notes + host daemon version comparison
  components/NewSessionDialog.ts   kit Dialog
  ui/                      icons + stateless view functions
test/                      in-memory SimApi Layer, Story and HtmlPlay tests
public/                    favicon, touch icon, og image, llms.txt, 404 page
```

## Daemon API contract

All times are epoch milliseconds. Schemas live in `src/domain.ts`.

| Method | Path | Body → Response |
| ------ | ---- | --------------- |
| GET  | `/api/health` | → `{ host, status, version, apiVersion, capabilities: { videoWs, wsInput, logs, logsWs, install, config, renameSession, recordings, snapshot, wsRpc, deviceOverrides, ..., platforms }, activeSessions, maxSessions }` |
| GET  | `/api/config` | → `{ maxSessions, recordingRetentionDays, defaultIdleTimeoutSec }` |
| PATCH | `/api/config` | partial `{ maxSessions?, recordingRetentionDays?, defaultIdleTimeoutSec? }` (`maxSessions` clamped 1–16, `recordingRetentionDays` 0 = forever) → full config |
| GET  | `/api/devices` | → `DeviceTemplate[]` `{ id, platform, name, runtime, resolution, warm, booting, bootEtaSec }` |
| GET  | `/api/sessions` | → `Session[]` |
| POST | `/api/sessions` | `{ platform, templateId, name \| null, idleTimeoutSec \| null }` → `Session` |
| GET  | `/api/sessions/:id` | → `Session` (404 if unknown) |
| PATCH | `/api/sessions/:id` | `{ name }` (trimmed non-empty) → `Session` |
| POST | `/api/sessions/:id/stop` | `{}` → `Session` |
| GET  | `/api/sessions/:id/activity` | → `ActivityEntry[]` (optional; 404 = empty) |
| GET  | `/api/sessions/:id/screenshots` | → `Screenshot[]` (optional; 404 = empty) |
| GET  | `/api/sessions/:id/logs?lines=200` | → `{ lines: string[], updatedAt }` (404/501 = unsupported → muted notice) |
| GET  | `/api/sessions/:id/stream` | MJPEG live feed |
| WS   | `/api/sessions/:id/video?token=` | H.264/JPEG stream (`capabilities.videoWs`) |
| POST | `/api/sessions/:id/input` | `{ _tag: "tap", x, y }` (0..1), `{ _tag: "swipe", x1, y1, x2, y2, durationMs? }` (0..1), `{ _tag: "text", text }`, `{ _tag: "key", key }`, or `{ _tag: "button", button: "home"\|"back"\|"rotate" }` |
| POST | `/api/sessions/:id/screenshot` | `{}` → `Screenshot` |
| WS   | `/api/ws` | JSON frames: `session.updated`, `session.removed`, `activity`, `screenshot`, `devices.changed` |

`Session` is `{ id, name, platform, status: "booting"|"running"|"idle"|"stopped", device: { templateId, name, runtime, resolution?, udid? }, createdBy, startedAt, endedAt, endedBy?, lastActivityAt, idleTimeoutSec, lastCommand, failedCommands, artifacts, accent? }`.

## Environment

| Variable | Purpose |
| --- | --- |
| `MOTE_API_URL` | Vite dev/preview proxy target for `/api` (default `http://127.0.0.1:6080`) |
