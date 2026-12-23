# Self-Hosting the Web UI (`apps/web`)

`apps/web` is the mote landing page (`/`) and viewer (`/app`) built with Vite. It is a **100% static single-page app**: there is no server-side runtime and no backend to deploy. The browser connects directly to whichever `mote` host you configure — over HTTPS/WSS (a tunnel or reverse proxy) or plain `http://127.0.0.1:6080` on the same machine.

## Build

```bash
pnpm install && pnpm --filter @mote/web build
```

The static bundle is written to `apps/web/dist`.

## Deploy

### Cloudflare Workers Assets / Pages

```bash
pnpm --filter @mote/web run deploy   # runs vite build && cf deploy ./dist
```

If you deploy via Cloudflare Workers Assets, `apps/web/cloudflare.config.ts` already configures single-page-application fallback for `/app/*` routes — update its route/custom domain to yours and run `cf deploy ./dist` from `apps/web`. For Cloudflare Pages or any other static host, include a `_redirects` file with `/* /index.html 200` in `apps/web/public/` (copied into `dist` on build) so `/app/*` routes resolve to the app shell.

### Vercel / Netlify / any static host

Set the **publish directory** to `apps/web/dist` and add a SPA rewrite: `/* → /index.html` (status 200). No build command is required if you upload the prebuilt `dist`, otherwise use the build command above.

### Local preview

```bash
pnpm --filter @mote/web preview
```

Vite preview proxies `/api` to `MOTE_API_URL` (default `http://127.0.0.1:6080`), so a local preview can talk to a local daemon out of the box.

## Connecting to your host

1. Open your deployed viewer at `/app` (for example `https://mote.example.com/app`).
2. Click the host pill in the top bar → **Hosts** → **Add remote host**.
3. Enter the host URL — `https://your-host.example.com` (tunnel/reverse proxy) or `http://127.0.0.1:6080` (local daemon) — and its bearer token (`~/.config/mote/auth-token` / `MOTE_AUTH_TOKEN`).
4. Or click **Pair device (QR)** and scan the pairing QR code printed by `mote host init` / `mote host start --tunnel`; the token stays in the URL `#pair=` fragment and is saved to browser `localStorage`.

To make pairing links and QR codes point at your own viewer, pass `--url https://mote.example.com` to `mote host init` (or set `MOTE_VIEW_URL`).

## CORS / tunnel note

`mote host start --tunnel` already enables CORS for any web UI origin (the daemon's `MOTE_CORS_ORIGIN` defaults to `*`), so a self-hosted static viewer on a different origin can connect to your tunneled host without extra server configuration. To lock the daemon down to one viewer origin later, set `MOTE_CORS_ORIGIN=https://mote.example.com`.
