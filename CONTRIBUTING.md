# Contributing to mote

## Dev CLI (`./motex`)

`./motex` is the single entry point for working on this repo. It is pure Go (`apps/cli/cmd/motex/`, a separate `package main` sharing `apps/cli/go.mod`), runs live working-tree code via the `./motex` wrapper — zero install, no extra bytes in `mote` — and is invoked as `go run ./cmd/motex` from `apps/cli`. Edit `apps/cli/cmd/motex/*.go` directly; no reinstall needed.

Discover commands and flags recursively with `./motex --help` or `./motex <cmd> --help`.

- `./motex build` — build `apps/web`, sync embedded viewer assets, compile `apps/cli/bin/mote` (`--skip-web` for Go-only rebuilds).
- `./motex verify-bundle` — smoke-test the built binary's bundled viewer and auth-trust rules.
- `./motex test [--web] [--race]` — run Go CLI/daemon tests (with `--web`: web typecheck & Vitest too).
- `./motex fuzz [--time 10s]` — discover and run Go native `Fuzz*` targets.
- `./motex release check` / `./motex release notes` — validate `releases.json` sync and generate release notes.
- `./motex deploy web` — build and deploy `mote.now` via `cf` (never `wrangler`).
- `./motex deploy host [--host <name>]` — build `mote`, push to a remote host, restart `com.mote.daemon`, verify `/api/health`.
- `./motex conformance` / `./motex bench` — parity/live conformance and benchmark entry points.

## Codebase Map

- `apps/cli/` — single self-contained Go binary: CLI, embedded HTTP/WS daemon, embedded stdio MCP server, plus the separate `cmd/motex/` dev CLI. Native platform helpers live in `apps/cli/internal/daemon/native/`.
- `apps/web/` — 100% static Vite SPA (landing page + viewer). Use `effect/ui/kit` primitives for interactive controls and reuse shared CSS classes/tokens; verify desktop (`1440px`) and mobile (`390px`).
- `apps/telemetry/` — open-source Cloudflare Worker telemetry collector.
- `docs/` — reference, how-to, setup, architecture, self-hosting, platform parity, and design-system docs.

## Key Invariants / Gotchas

- **Parity tests:** `apps/cli/internal/cli/parity.go` maps every daemon capability to its HTTP route, CLI command, and MCP tool. `apps/cli/internal/cli/parity_test.go` fails on unregistered or missing surfaces — update the registry when adding a capability.
- **Embedded viewer:** viewer assets are bundled with `go:embed`. Build with `./motex build`; a plain `go build` produces a binary with no viewer (`/app` returns "web build not found"). `MOTE_WEB_DIST_DIR` overrides the bundle.
- **Web deploy:** always use `./motex deploy web` (`cf`, never `wrangler`).
- **Go-first tooling:** prefer Go for tooling; avoid Python unless strictly needed.
- **No personal data in-repo:** never hardcode personal domains, tunnel IDs, vault IDs, emails, or company names; never log/commit tokens or credentials. Use placeholders (`sim.example.com`, `<token>`) and env/config. This is a public open-source repo.
