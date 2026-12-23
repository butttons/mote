# @mote/telemetry

Tiny, privacy-first telemetry collector for Mote. It is a single Cloudflare Worker with no database or object storage: accepted events are written as one Analytics Engine data point and forgotten.

## Endpoints

- `GET /health` → `200 {"ok":true,"service":"mote-telemetry"}`
- `POST /v1/events` → public, no auth. Requires `Content-Type: application/json`, body ≤ 4096 bytes. Returns `204 No Content` on success, `400` invalid JSON/schema, `413` oversized, `415` wrong content type.
- `POST /v1/web` (plus `OPTIONS /v1/web` CORS for `https://mote.now`) → public, no auth, cookie-free web analytics. Accepts `application/json` and `text/plain` (for zero-preflight `navigator.sendBeacon`), body ≤ 2048 bytes. Returns `204 No Content` with `Access-Control-Allow-Origin: https://mote.now`.

## Event schema

```json
{
  "install_id": "1f0c2d3e-4a5b-4c6d-8e7f-901234567890",
  "event": "cmd",
  "cmd": "lease",
  "platform": "ios",
  "os": "darwin",
  "arch": "arm64",
  "version": "0.1.0",
  "ok": true,
  "ci": false,
  "duration_ms": 124
}
```

Crash events send `"event": "crash"` with `cmd`, `ci`, `error_kind`, and the scrubbed `stack`; `platform`, `ok`, and `duration_ms` are omitted.

| Field | Type | Required | Notes |
| --- | --- | --- | --- |
| `install_id` | string | yes | UUID v4 generated once by the CLI and persisted in `~/.mote/config.json` (`installId`); server truncates to 64 chars in the Analytics Engine index |
| `event` | `"cmd" \| "crash"` | yes | Event type |
| `cmd` | string | no | CLI command name only (never flags/args); absent when empty |
| `platform` | string | no | `ios` or `android` when supplied via `--platform`; absent otherwise |
| `os` | string | yes | Go `runtime.GOOS`, e.g. `darwin`, `linux` |
| `arch` | string | yes | Go `runtime.GOARCH`, e.g. `arm64`, `amd64` |
| `version` | string | yes | Mote CLI version, e.g. `0.1.0` |
| `ok` | boolean | no | `cmd` events; stored as `1` / `0` |
| `ci` | boolean | no | Set when `CI`, `GITHUB_ACTIONS`, `BUILDKITE`, or `GITLAB_CI` is present; stored as `1` / `0` |
| `duration_ms` | number | no | `cmd` events; integer milliseconds from the CLI; stored as `0` when absent |
| `error_kind` | string | no | `crash` events; `error` for error panics, otherwise the Go kind (`string`, etc.) or `nil` |
| `stack` | string | no | `crash` events; client scrubs `$HOME` and absolute paths to `apps/cli/...:line`/basenames and caps at 2048 bytes; server truncates to 2048 chars |

## Client behavior

The Go client (`apps/cli/internal/telemetry/telemetry.go`) posts to `https://t.mote.now/v1/events` (`MOTE_TELEMETRY_URL` overrides it) with a 250ms timeout and silently drops errors. It short-circuits before any network call when `DO_NOT_TRACK` is set to anything other than `""`/`"0"`, `MOTE_NO_TELEMETRY=1|true`, or `~/.mote/config.json` has `"telemetry": false` (`mote telemetry off|on|status`). On first enabled run it prints a one-time stderr notice and persists `installId` and `telemetryNoticeShown`.

## Zero-PII guarantee

- **No IP addresses, cookies, auth tokens, or extra request data** are read, logged, or stored. The handler only reads the URL path/method, `Content-Type`/`Content-Length` to enforce limits, and the event JSON body; none of the headers or connection metadata are persisted.
- **No logging:** there are no `console.log` calls and no D1/R2/other storage bindings.
- **Install ID is a random UUID v4** generated locally by the CLI — not a hardware ID, account ID, or email.
- **No user content:** the CLI never sends hostnames, usernames, local paths, bundle IDs, selectors, UI text/input, command arguments, environment variables, or panic values.
- Only the fields above are written to Analytics Engine (`mote_telemetry`), with `stack` capped at 2048 bytes by the client and 2048 chars by the Worker. Analytics Engine data points expire according to your Cloudflare retention settings.

## Analytics Engine layout

Dataset: `mote_telemetry` (binding `TELEMETRY`).

- `index1`: `install_id`
- `blob1..blob8`: `event`, `cmd`, `platform`, `os`, `arch`, `version`, `error_kind`, `stack`
- `double1..double3`: `ok` (0/1), `ci` (0/1), `duration_ms`

## Querying with Analytics Engine SQL

```sql
-- Events per day and type
SELECT toStartOfDay(timestamp) AS day, blob1 AS event, count() AS events
FROM mote_telemetry
WHERE timestamp > NOW() - INTERVAL '7' DAY
GROUP BY day, event
ORDER BY day DESC;

-- Crashes by error kind and version
SELECT blob6 AS version, blob7 AS error_kind, count() AS crashes
FROM mote_telemetry
WHERE blob1 = 'crash' AND timestamp > NOW() - INTERVAL '30' DAY
GROUP BY version, error_kind
ORDER BY crashes DESC;

-- Active installs and average command duration
SELECT count(DISTINCT index1) AS installs, avg(double3) AS avg_ms
FROM mote_telemetry
WHERE blob1 = 'cmd' AND timestamp > NOW() - INTERVAL '30' DAY;
```

## Web analytics (`mote_web_analytics`)

Dataset: `mote_web_analytics` (binding `WEB_ANALYTICS`).

- `index1`: `visit_id` (ephemeral in-memory UUID per tab visit; never stored in cookies or web storage)
- `blob1..blob9`: `event`, `path`, `target`, `referrer_host`, `country`, `viewport`, `theme`, `utm_source`, `version`
- `double1..double5`: `is_pageview` (0/1), `is_mobile` (0/1), `screen_w`, `seq`, `elapsed_s`

```sql
-- Daily visits and pageviews (last 14 days)
SELECT
  toStartOfDay(timestamp) AS day,
  count(DISTINCT index1) AS visits,
  sum(double1) AS pageviews
FROM mote_web_analytics
WHERE timestamp > NOW() - INTERVAL '14' DAY
GROUP BY day
ORDER BY day DESC;

-- Landing → Install → App → Session → Interact funnel (last 30 days)
SELECT
  count(DISTINCT IF(blob1 = 'pageview' AND blob2 = '/', index1, NULL)) AS landed,
  count(DISTINCT IF(blob1 = 'copy_install', index1, NULL)) AS copied_install,
  count(DISTINCT IF(blob1 = 'host_connected', index1, NULL)) AS connected_host,
  count(DISTINCT IF(blob1 = 'session_created', index1, NULL)) AS created_session,
  count(DISTINCT IF(blob1 = 'session_interact', index1, NULL)) AS interacted
FROM mote_web_analytics
WHERE timestamp > NOW() - INTERVAL '30' DAY;

-- Top referrers and UTM sources
SELECT blob4 AS referrer_host, blob8 AS utm_source, count(DISTINCT index1) AS visits
FROM mote_web_analytics
WHERE blob1 = 'pageview' AND timestamp > NOW() - INTERVAL '30' DAY
GROUP BY referrer_host, utm_source
ORDER BY visits DESC
LIMIT 20;
```

## Development & deploy

```bash
pnpm --filter @mote/telemetry typecheck
pnpm --filter @mote/telemetry test
pnpm --filter @mote/telemetry deploy   # targets t.mote.now (releases also deploy it automatically from CI)
```
