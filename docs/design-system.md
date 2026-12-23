# Mote Design System, Core Components & Paper Workflow

The single source of truth for Mote's visual language, reusable UI components, and design-to-code workflow. It describes the system architecturally so it stays valid as artboards, screens, and code evolve.

## Visual Principles

### Dark & Light minimal aesthetic

Mote ships both **Dark** and **Light** themes with identical chrome, typography, and tactile depth. The active theme defaults to `system` (following `prefers-color-scheme`) and persists in `localStorage["mote.theme"]` (`"system"` | `"dark"` | `"light"`), applied via `data-theme="light"` on `:root` (`apps/web/src/styles.css`). Users can switch themes from the **Appearance** segmented control in **Settings** (`/app/:host/settings`).

- **Canvas:** near-black `#0c0d0e` (Dark) / crisp `#ffffff` (Light) canvas with layered surfaces, `1px` hairline borders, and restrained contrast between chrome and content.
- **Intentionally dark elements:** simulator phone hardware bezels, live/replay stage video overlays, `#fff` labels on primary/danger buttons, and the screenshot lightbox backdrop remain dark in both modes for contrast.
- **Semantic color only:** blue for primary actions, focus, and live/agent activity; green for running/pass; red for destructive actions, errors, and active recording; amber for system attention. Everything else stays monochrome.
- **Typography:** **Geist** for UI copy and headings; **Geist Mono** for metrics, commands, device/session refs, timestamps, and identifiers (families loaded in `apps/web/index.html`, tokens `--font-sans` / `--font-mono`). One size scale — `--text-2xs` 10, `xs` 11, `sm` 12, `base` 13, `md` 14, `lg` 16, `xl` 20, `2xl` 28, `3xl` 36, `display` 56 — each with a paired `--leading-*`; weights `400` / `500` / `600` only (`--weight-*`); tracking `--tracking-display` (-0.03em), `heading` (-0.02em), `tight` (-0.01em), `label` (0.06em) and `caps` (0.1em) for micro-labels only. Timestamps, durations, FPS, counts, byte sizes, and steppers use `tabular-nums`. Never add ad-hoc `px` font sizes; use the tokens (mirrored 1:1 as Paper `--text-*` / `--leading-*` / `--tracking-*` tokens).
- **Texture:** subtle top-edge sheen and hairline highlights instead of loud gradients, glows, or decorative blobs.

#### Theme token map (1:1 with Paper)

| Token | Dark (`:root`) | Light (`:root[data-theme="light"]`) |
|---|---|---|
| `--bg-canvas` | `#0c0d0e` | `#ffffff` |
| `--bg-surface` | `#15171c` | `#f6f7f9` |
| `--bg-subtle` | `#1a1c22` | `#eff1f4` |
| `--bg-element` | `#22252d` | `#e6e9ee` |
| `--bg-stage` | `#0a0b0e` | `#f0f2f5` |
| `--surface-deep` | `#111113` | `#f9fafb` |
| `--border` | `#262932` | `#e2e5ea` |
| `--border-strong` | `#343844` | `#cdd2db` |
| `--text` | `#edeef0` | `#111318` |
| `--text-secondary` | `#b0b4ba` | `#4c525e` |
| `--text-tertiary` / `--text-muted` | `#8e95a2` | `#5f6673` |
| `--icon-muted` | `#a1a6b3` | `#6e7582` |
| `--accent` | `#0090ff` | `#0068c2` |
| `--link` | `#70b8ff` | `#0070d6` |
| `--success` | `#30a46c` | `#167448` |
| `--danger` | `#ec5d5e` | `#c02f35` |
| `--warning` | `#ffca16` | `#8f6000` |
| `--rail-bg` | `rgba(17, 17, 19, 0.94)` | `rgba(255, 255, 255, 0.94)` |
| `--skeleton-bg` | `#1b1e23` | `#e6e9ee` |
| `--skeleton-shine` | `rgba(255, 255, 255, 0.08)` | `rgba(255, 255, 255, 0.65)` |
| `--stage-dot` | `rgba(255, 255, 255, 0.06)` | `rgba(17, 19, 24, 0.09)` |
| `--hairline` | `rgba(255, 255, 255, 0.06)` | `rgba(17, 19, 24, 0.08)` |
| `--hover-tint` | `rgba(255, 255, 255, 0.05)` | `rgba(17, 19, 24, 0.04)` |
| `--active-tint` | `rgba(255, 255, 255, 0.08)` | `rgba(17, 19, 24, 0.07)` |
| `--pill-bg` | `rgba(255, 255, 255, 0.06)` | `rgba(17, 19, 24, 0.05)` |
| `--pill-border` | `rgba(255, 255, 255, 0.1)` | `rgba(17, 19, 24, 0.1)` |
| `--btn-sheen` | `linear-gradient(180deg, rgba(255,255,255,0.06) 0%, rgba(255,255,255,0) 100%)` | `linear-gradient(180deg, rgba(255,255,255,0.9) 0%, rgba(255,255,255,0) 100%)` |
| `--btn-inset-highlight` | `rgba(255, 255, 255, 0.08)` | `rgba(255, 255, 255, 0.85)` |
| `--header-glass` | `rgba(12, 13, 14, 0.92)` | `rgba(255, 255, 255, 0.9)` |
| `--shadow-sm` | `0 1px 2px rgba(0, 0, 0, 0.35)` | `0 1px 2px rgba(17, 19, 24, 0.06)` |
| `--shadow-md` | `0 8px 24px rgba(0, 0, 0, 0.45)` | `0 8px 24px rgba(17, 19, 24, 0.1)` |
| `--backdrop` | `rgba(0, 0, 0, 0.6)` | `rgba(17, 19, 24, 0.32)` |

### Tactile button craft

Buttons are physical, not flat. Grayscale (`Secondary`/`Ghost`) and `Primary`/`Danger` buttons share the same depth recipe:

- subtle vertical top sheen across the fill,
- a crisp `1px` specular edge/border,
- an `inset 0 1px 0` top highlight,
- a soft drop shadow that lifts the control off the canvas,
- a `:active` press (`translateY(1px)`) that collapses the lift.

Keep one consistent corner radius and height rhythm across a view. Hover brightens or raises contrast; disabled states drop to muted text and reduced contrast without changing layout.

### Zero layout shift

Landing (`/`) and App (`/app`) are the same product chrome:

- identical topbar height (`56px`) and horizontal padding,
- identical wordmark scale, logo size, and vertical alignment,
- identical header border treatment and sticky behavior.

Switching between `/` and `/app` should not move the header, wordmark, or first content row.

### Mobile-first breathing room

- Secondary actions collapse to compact **icon-only** controls on narrow viewports (`≤390px`), while primary actions keep a clear label.
- Sidebars and rail lists scroll **inside their own container** (`overflow-y: auto`, `overscroll-behavior: contain`) and never hijack window/page scroll.
- No horizontal overflow at any width: wide tables and matrices scroll inside their own framed region, and long commands/strings truncate with ellipsis instead of pushing layout.
- Touch targets stay comfortable and dialogs become bottom sheets on mobile.

## Core Reusable Components

Every component below has a 1:1 counterpart between **Paper** (design source) and **`apps/web`** (implementation). Update the shared component in both places before touching any screen that uses it.

### Buttons

One unified button family: `Primary`, `Danger`, `Secondary`/`Ghost`, and `Icon`.

| Variant | Use | Treatment |
|---|---|---|
| `Primary` | One main action per region | Accent fill, tactile depth, white label, optional trailing icon |
| `Danger` | Stop/destructive actions | Danger fill or soft-danger treatment, same tactile depth |
| `Secondary`/`Ghost` | Supporting actions | Dark surface fill or transparent ghost, hairline border, subtle sheen |
| `Icon` | Compact toolbar/row actions | Square/round icon-only control, `aria-label` + tooltip, icon-only on mobile |

All variants share height, radius, typography, focus ring, and press behavior. Never mix pill and rounded-square button shapes in the same control group.

### `CopyableCommand`

A command bar with copy-to-clipboard feedback and a fixed **40px** height so it aligns with adjacent buttons and inputs.

- Monospace command text with prefix prompt styling and truncation on overflow.
- Copy button sits inside the bar; on success it swaps to a checkmark and shows a short-lived `Copied` confirmation.
- Failure feedback is explicit, not silent. When a command fails (for example `exit 127` / `command not found`), render the error state and the alert glyph, e.g.:
  ```text
  [command failed (exit 127)]: bash: prompt,: command not found✓
  ```
- Used on Landing (quick-start and install steps) and in App surfaces that hand a command to the user.

### `SimulatorRail`

The shared vertical device-control rail rendered identically on **Landing** and **Live Session** (and reused by replay where applicable). One component, one style set.

- **Watch / Control toggle:** switches between view-only watching and interactive control (label tooltips reflect `Watch` / `Control` or `View only` / `Interact`).
- **Optional Overlays toggle:** layers icon button that shows/hides `InteractionOverlay` rendering; only shown where overlays are supported.
- **Device actions:** Home, App switcher, Back, Rotate, Screenshot, Keyboard input, Fullscreen.
- **Zoom controls:** zoom in, reset/percentage readout, zoom out, grouped as a single toolbar group.
- Hover/focus tooltips to the side of the rail, disabled states when a session ends or an action is unavailable, and compact sizing on mobile.

### `InteractionOverlay`

A synchronized transparent **SVG + HTML** layer rendered above the live simulator `<canvas>` and the replay `<video>` stage. It is `pointer-events: none`, uses normalized coordinates, and never intercepts input.

- **Agent taps:** blue ripple/dot + target highlight box + compact monospace pill (`@ref · label`); long-press uses square dot and dashed box.
- **System alerts:** amber `⚡` pill/badge for auto-dismissed system alerts (ATT, permissions, Expo Dev Client prompt, etc.), visually distinct from agent taps.
- **Swipe / scroll trails:** SVG vector line with glow, arrowhead marker, origin/tip dots, and a direction pill.
- **Fill / type badges:** keyboard-icon badge with truncated text preview, anchored to the target field or floating when no rect exists.
- **Action pills:** compact pills for `button` and `open` actions.
- Items animate in, hold briefly (~1.4s window), and fade out; replay derives active items from timeline markers synced to video time. Respect `prefers-reduced-motion` by showing static geometry without animation.

### `ActivityFeed`

Unified activity list shared by the live Activity rail and the recorded session timeline.

- **Semantic levels:** `✓` pass (green), `•` action (blue), `→` info (muted), `✕` error (red). Classification is based on the command verb and status.
- **Row anatomy:** level glyph, monospace command + ref/args, detail/error line (plus screenshot thumb when present), and right-aligned metadata.
- **Right-aligned metadata:** duration, timestamp, and subtle inter-event deltas (`+ms` under a second, `+s` above, e.g. `+320ms`, `+2.9s`, `+1m 21s`).
- **Actor awareness:** entries carry `human` / `agent` / `system` actor tags and are rendered so a human takeover or lifecycle/system event is distinguishable from agent actions.
- **States:** running, failed (with retry/error styling), lifecycle rows, `Failed only` filter, empty state with attach/command hint. Lists render newest-first while deltas are computed chronologically.

### `DevicePool`

The host-aware device template pool on the dashboard.

- **`Pinned | All` segmented control:** `Pinned` shows the host-persisted pinned subset (default pinned selection when none configured); `All` shows every template with count.
- **Host-persisted state:** pin toggles persist to host config; custom device labels are shared host-wide and override the raw template name for every viewer.
- **Rows:** platform icon, display name (with inline rename), runtime/API + warm/booting/cold meta line, pin/rename icon actions, and a `Lease` button.
- Empty, loading, failed, cold, and booting states are explicit; mobile collapses the grid to a single column.

### `CapabilitiesGrid`

The 4-card product capabilities section on Landing (`#capabilities`), replacing any competitor comparison table.

- **2×2 grid on desktop, 1 column on mobile (`≤768px`)**, matching the dark minimal surface cards (`--surface-deep`, `1px` hairline border, subtle hover border bump).
- **4 distinct capabilities** (no duplication with Install, `attach`/`lease`, or Use Cases): native control + batching, Watch/Interact + actor attribution, `--persist` state across runs, and embedded MCP (tools, prompts, resources).

## Paper Workflow & Slots

### Use Paper Slots for reusable containers

Build reusable Paper components with **Slots** — open host areas inside components such as cards, modals, rails, and headers. The component owns the container chrome (frame, border, radius, header/footer spacing, background, shadow), while the instance fills the slot with screen-specific content.

- Prefer one component with a slot over duplicating frames/artboards for each content variant.
- Keep slot names semantic (`Body`, `Header actions`, `Footer`, `Items`, `Content`) and document default padding/constraints in the component description.
- Compose nested components inside slots (e.g. an `ActivityFeed` inside a side panel slot, `Buttons` inside modal footer slots) rather than detaching or redrawing them.

### Keep Paper and `apps/web` in 1:1 parity

- **Update shared components first** in Paper and in `apps/web`; then apply them to individual screens. Never patch a one-off screen to diverge from a shared component.
- Match tokens (canvas/surface/border/text/accent/semantic colors, radii, spacing, type scale) between Paper and CSS variables.
- **Paper `Light Mode` page convention:** represent canonical light-mode artboards on the dedicated `Light Mode` page (`Pb6`) using the `--color-light-*` tokens and passing `theme="light"` on shared component instances (`Cb1`–`CbE`, which default to `theme="dark"` and switch token sets cleanly without detaching instances).
- **Verify visually on both desktop and 390px mobile** (and in both Dark and Light themes) after any shared component or screen change: check header alignment/zero layout shift, no horizontal overflow, container-only sidebar scrolling, compact icon-only secondary actions, and overlay/rail parity.
- When a design decision changes behavior or structure, update this document and the shared component implementation in the same change.
