# @mote/cloud

Self-hostable Cloudflare Worker for **Mote Cloud Hosted Replays** — a tiny,
MIT-licensed, single-token backend for sharing Mote recordings.

Upload a replay (MP4 + markers + optional thumbnail + screenshot artifacts), get
a share URL, and stream it back from R2 with HTTP byte-range support (`206
Partial Content`) for instant video scrubbing.

## 60-second self-hosting

Prerequisites: a Cloudflare account, `pnpm install`, and `wrangler login` (or
`CLOUDFLARE_API_TOKEN`). Run these from `apps/cloud`:

```bash
# 1. Create the D1 database and R2 bucket
wrangler d1 create mote-cloud
wrangler r2 bucket create mote-cloud-replays

# 2. Paste the printed database_id into wrangler.jsonc

# 3. Apply the schema migration
wrangler d1 migrations apply mote-cloud --remote

# 4. Set the single bearer token (uploads, listing, deletes, private replays)
wrangler secret put MOTE_CLOUD_TOKEN

# 5. Deploy
wrangler deploy
```

That's it — `GET /health` returns:

```json
{ "ok": true, "service": "mote-cloud", "version": "0.1.0" }
```

### Local development

```bash
cd apps/cloud
cp .dev.vars.example .dev.vars   # set MOTE_CLOUD_TOKEN
pnpm --filter @mote/cloud db:migrate:local
pnpm --filter @mote/cloud dev
```

## Auth (single token, no accounts)

There is no login, OAuth, or multi-user auth. Set one secret:

```bash
wrangler secret put MOTE_CLOUD_TOKEN
```

Send it as `Authorization: Bearer <MOTE_CLOUD_TOKEN>` (checked timing-safely)
for:

- `POST /api/replays` (upload)
- `GET /api/replays` (list all replays)
- `DELETE /api/replays/:id`
- `private` replays (`GET /api/replays/:id`, `/video`, `/thumb`,
  `/artifacts/:filename`)

Non-private replays (`unlisted`, `public`), thumbnails, artifacts, video streaming,
and `/health` are public with no token.

## Endpoints

| Method | Path | Auth | Description |
| --- | --- | --- | --- |
| `GET` | `/health` | public | `{ ok: true, service: "mote-cloud", version: "0.1.0" }` |
| `POST` | `/api/replays` | Bearer token | Multipart upload: `video` (MP4), `markers` (JSON array), `metadata` (JSON), optional `thumb` (JPEG/PNG), optional repeated `artifact`/`artifacts` files (PNG/JPEG/WebP, ≤10 MB each, ≤50 total). Returns `201 { id, shareUrl, expiresAt }` |
| `GET` | `/api/replays` | Bearer token | All replays: `{ replays: [...] }` |
| `GET` | `/api/replays/:id` | public / token for `private` | `{ recording, markers, videoUrl, thumbnailUrl, artifacts: [{ filename, url }] }` |
| `GET` | `/api/replays/:id/video` | public / token for `private` | Streams `video.mp4` from R2 with `Range` / `206 Partial Content`, `Accept-Ranges: bytes`, immutable cache headers |
| `GET` | `/api/replays/:id/thumb` | public / token for `private` | Streams `thumb.jpg` from R2 with immutable caching |
| `GET` | `/api/replays/:id/artifacts/:filename` | public / token for `private` | Streams a screenshot artifact with immutable caching (public) or `private, max-age=3600` (private replay) |
| `DELETE` | `/api/replays/:id` | Bearer token | Deletes all R2 objects (`video`, `markers`, `thumb`, `artifacts/*`) and the D1 row |

### Upload metadata

`metadata` is a JSON string validated with Effect Schema:

```json
{
  "name": "Login flow",
  "platform": "ios",
  "device": "iPhone 16 Pro",
  "agent": "Polish",
  "durationSec": 12.5,
  "markerCount": 2,
  "sessionId": "session-123",
  "visibility": "unlisted"
}
```

`visibility` is `"unlisted" | "public" | "private"` (defaults to `"unlisted"`).
`device`, `agent`, `sessionId` default to `""` and `markerCount` defaults to `0`.

### R2 layout

```
replays/<id>/video.mp4
replays/<id>/markers.json
replays/<id>/thumb.jpg                 (optional)
replays/<id>/artifacts/<filename>      (screenshot artifacts)
```

### Configuration

Bindings (in `wrangler.jsonc`): `DB` (D1) and `REPLAYS_BUCKET` (R2).

Optional `vars`:

| Variable | Description |
| --- | --- |
| `PUBLIC_BASE_URL` | Base URL for `shareUrl` (`<base>/r/<id>`); defaults to the request origin |
| `CORS_ORIGINS` | Comma-separated allowed origins |

Secret: `MOTE_CLOUD_TOKEN` via `wrangler secret put MOTE_CLOUD_TOKEN` (or
`MOTE_CLOUD_TOKEN` in `.dev.vars` locally).

## Stack

- Cloudflare Workers + D1 + R2
- [Hono](https://hono.dev) HTTP routes
- [Effect](https://effect.website) service layer, Schema validation, tagged errors
- [Drizzle ORM](https://orm.drizzle.website) (`drizzle-orm/d1`)
- Vitest against an in-memory `ReplayService` layer

## Tests

```bash
pnpm --filter @mote/cloud typecheck
pnpm --filter @mote/cloud test
```

## License

[MIT License](../../LICENSE).
