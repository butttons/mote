/**
 * Stateless view functions and formatters shared by the pages.
 */
import type { Html } from "effect/ui/html"
import { APP_VERSION } from "../changelog.ts"
import type { DeviceTemplate, HostConnection, HostHealth, HostInfo, Session, SessionStatus } from "../domain.ts"
import { DURATION_OPTIONS, RANGE_OPTIONS, SORT_OPTIONS, type RecordingFilters } from "../recordingFilters.ts"
import { Icon, OrbitLogo } from "./icons.ts"

// ── Formatting ──────────────────────────────────────────────────────────────

const pad = (n: number) => String(Math.max(0, Math.floor(n))).padStart(2, "0")

/** `12:48`, or `1:02:03` past an hour. */
export const clock = (ms: number) => {
  const total = Math.max(0, Math.floor(ms / 1000))
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = total % 60
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${pad(m)}:${pad(s)}`
}

/** `00:12:48` */
export const longClock = (ms: number) => {
  const total = Math.max(0, Math.floor(ms / 1000))
  return `${pad(total / 3600)}:${pad((total % 3600) / 60)}:${pad(total % 60)}`
}

/** `7m 19s`, `1h 04m` */
export const duration = (ms: number) => {
  const total = Math.max(0, Math.round(ms / 1000))
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = total % 60
  return h > 0 ? `${h}h ${pad(m)}m` : m > 0 ? `${m}m ${pad(s)}s` : `${s}s`
}

export const timeOfDay = (epoch: number, seconds = false) => {
  const d = new Date(epoch)
  return seconds ? `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}` : `${pad(d.getHours())}:${pad(d.getMinutes())}`
}

export const ago = (ms: number) => {
  const s = Math.max(0, Math.round(ms / 1000))
  return s < 60 ? `${s}s ago` : s < 3600 ? `${Math.floor(s / 60)}m ago` : `${Math.floor(s / 3600)}h ago`
}

export const isToday = (epoch: number, now: number) => new Date(epoch).toDateString() === new Date(now).toDateString()

/** Normalizes an ISO timestamp or epoch milliseconds into epoch milliseconds. */
export const toEpochMs = (value: string | number): number => {
  if (typeof value === "number") return Number.isFinite(value) ? value : 0
  const parsed = Date.parse(value)
  return Number.isFinite(parsed) ? parsed : 0
}

/** `m:ss` (e.g. `0:14`, `2:05`), or `h:mm:ss` past an hour. */
export const formatDurationClock = (seconds: number): string => {
  const total = Math.max(0, Math.floor(Number.isFinite(seconds) ? seconds : 0))
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = total % 60
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${m}:${pad(s)}`
}

/** `m:ss.d` with tenths precision (e.g. `0:14.2`), for marker popovers. */
export const formatTenthsClock = (seconds: number): string => {
  const clamped = Math.max(0, Number.isFinite(seconds) ? seconds : 0)
  const tenthsTotal = Math.round(clamped * 10)
  const tenths = tenthsTotal % 10
  const totalSec = Math.floor(tenthsTotal / 10)
  const h = Math.floor(totalSec / 3600)
  const m = Math.floor((totalSec % 3600) / 60)
  const s = totalSec % 60
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}.${tenths}` : `${m}:${pad(s)}.${tenths}`
}

/** Inter-event delta (e.g. `+320ms`, `+2.9s`, `+1m 21s`). */
export const formatDelta = (deltaMs: number): string => {
  const ms = Math.max(0, Math.round(Number.isFinite(deltaMs) ? deltaMs : 0))
  if (ms < 1000) return `+${ms}ms`
  if (ms < 60_000) return `+${(ms / 1000).toFixed(1)}s`
  const totalSeconds = Math.floor(ms / 1000)
  const m = Math.floor(totalSeconds / 60)
  const s = totalSeconds % 60
  return `+${m}m ${s}s`
}

/** Uniform muted expiry label: `Never expires` or `Expires in Xd` / `Expires in Xh`. */
export const formatExpiry = (expiresAt: string | null, nowMs: number = Date.now()): string => {
  if (expiresAt === null || expiresAt.trim() === "") return "Never expires"
  const target = Date.parse(expiresAt)
  if (!Number.isFinite(target)) return "Never expires"
  const diffMs = target - nowMs
  if (diffMs <= 0) return "Expires soon"
  const hours = diffMs / 3_600_000
  if (hours < 24) {
    const roundedHours = Math.max(1, Math.ceil(hours))
    return `Expires in ${roundedHours}h`
  }
  const days = Math.max(1, Math.ceil(hours / 24))
  return `Expires in ${days}d`
}

const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"] as const

/** Compact recorded timestamp, e.g. `Today 14:05` or `Dec 17 · 14:05`. */
export const formatRecordedAt = (recordedAt: string | number, nowMs: number = Date.now()): string => {
  const epoch = toEpochMs(recordedAt)
  if (epoch <= 0) return "Recorded"
  const d = new Date(epoch)
  const time = `${pad(d.getHours())}:${pad(d.getMinutes())}`
  if (nowMs > 0 && isToday(epoch, nowMs)) return `Today ${time}`
  return `${MONTHS[d.getMonth()]} ${d.getDate()}, ${time}`
}

/** Milliseconds until an idle session auto-stops, or `null` when it never will. */
export const idleRemaining = (session: Session, now: number) =>
  session.status === "stopped" || session.idleTimeoutSec === null
    ? null
    : Math.max(0, session.idleTimeoutSec * 1000 - (now - session.lastActivityAt))

export const statusLabel: Record<SessionStatus, string> = {
  booting: "Booting",
  running: "Running",
  idle: "Idle",
  stopped: "Stopped"
}

const CAPABILITY_LABELS: Readonly<Record<string, string>> = {
  videoWs: "Video stream",
  wsInput: "Live input",
  logs: "Logs",
  logsWs: "Live logs",
  install: "App install",
  config: "Host config",
  renameSession: "Session rename",
  persistSessions: "Persist sessions",
  recordings: "Recordings",
  snapshot: "UI snapshot",
  wsRpc: "WS RPC",
  cloudShare: "Cloud share"
}

/** Human-friendly label for a raw `/api/health` capability key. */
export const capabilityLabel = (key: string): string => {
  const known = CAPABILITY_LABELS[key]
  if (known !== undefined) return known
  const words = key
    .replace(/([a-z0-9])([A-Z])/g, "$1 $2")
    .replace(/[_\-\s]+/g, " ")
    .trim()
    .split(" ")
    .filter((word) => word.length > 0)
  if (words.length === 0) return key
  return words.map((word) => word[0]!.toUpperCase() + word.slice(1).toLowerCase()).join(" ")
}

// ── CLI snippets ────────────────────────────────────────────────────────────

/** Public host origin for native `mote` CLI commands, derived from host info. */
export const moteUrl = (_health: HostHealth | null) => "https://<your-mote-host>"

export const attachSnippet = (health: HostHealth | null, sessionId: string) =>
  [
    `export MOTE_URL=${moteUrl(health)}`,
    `export MOTE_AUTH_TOKEN=<token>`,
    `mote snapshot ${sessionId}`
  ].join("\n")

export const startCommand = (options: {
  readonly platform: "ios" | "android"
  readonly device: string | null
  readonly idle: string
  readonly name: string
  readonly record?: boolean | undefined
  readonly persist?: boolean | undefined
}) =>
  [
    `mote lease --platform ${options.platform}`,
    options.device === null ? null : `--device "${options.device}"`,
    options.name.trim() === "" ? null : `--name ${options.name.trim()}`,
    `--idle ${options.idle}`,
    options.record === true ? "--record" : options.record === false ? "--no-record" : null,
    options.persist === true ? "--persist" : null
  ].filter((part) => part !== null).join(" ")

// ── Shared pieces ───────────────────────────────────────────────────────────

export const Wordmark = <M>(h: Html.H<M>, href = "/") =>
  h.a.class("wordmark").attrs({ href, "aria-label": "mote home" }).children(
    OrbitLogo(h, 22),
    h.span.class("wordmark-text").children("mote")
  )

/** `● sim-host · Online · 2/6 active`, or the offline variant. */
export const HostPill = <M>(
  h: Html.H<M>,
  host: HostInfo | null,
  compact = false,
  connection?: HostConnection
) => {
  const remote = connection !== undefined && connection.url !== ""
  const displayName = remote ? connection.name : undefined
  if (host === null) {
    return h.div.class("host-pill").attr("aria-label", "Checking host").children(
      h.span.class("dot", "dot-muted"),
      h.span.class("host-name").children(displayName ?? "Connecting…")
    )
  }
  const health = host.health
  if (health === null) {
    if (connection === undefined) {
      return h.div.class("host-pill", "is-unconnected").attrs({ role: "status", "aria-label": "No host connected" }).children(
        h.span.class("dot", "dot-muted"),
        h.span.class("host-state", "text-tertiary").children("Not connected")
      )
    }
    return h.div.class("host-pill", "is-offline").attrs({ role: "status", "aria-label": "Host offline" }).children(
      h.span.class("dot", "dot-danger"),
      h.span.class("host-state", "text-danger").children("Host offline"),
      displayName === undefined ? null : h.span.class("host-name", "text-tertiary").children(displayName)
    )
  }
  const online = health.status === "online"
  const name = displayName ?? health.host
  return h.div.class("host-pill").attrs({
    role: "status",
    "aria-label": `${name} ${health.status}, ${health.activeSessions} of ${health.maxSessions} active`
  }).children(
    h.span.class("dot", online ? "dot-live" : "dot-warn"),
    h.span.class("host-name").children(name),
    compact ? null : h.span.class("sep", "desk-only").children("·"),
    compact ? null : h.span.class("host-state", "desk-only", online ? "text-success" : "text-warning").children(
      online ? "Online" : health.status === "degraded" ? "Degraded" : "Offline"
    ),
    h.span.class("sep").children("·"),
    h.span.class("host-count").children(
      `${health.activeSessions}/${health.maxSessions}`,
      compact ? null : h.span.class("desk-only").children(" active")
    )
  )
}

export const StatusPill = <M>(h: Html.H<M>, status: SessionStatus) =>
  h.span.class("status-pill", `status-${status}`).children(
    h.span.class("status-dot"),
    statusLabel[status]
  )

/**
 * Subtle dark monochrome device silhouette used as a thumbnail fallback when
 * no screenshot/thumbnail image is available yet (or returned 404).
 */
export const DeviceSilhouette = <M>(
  h: Html.H<M>,
  platform: "ios" | "android",
  options?: { readonly ended?: boolean; readonly size?: "md" | "sm" }
) =>
  h.div
    .class(
      "phone-thumb",
      `phone-thumb-${options?.size ?? "md"}`,
      options?.ended === true && "is-ended",
      platform === "android" && "is-android"
    )
    .attr("aria-hidden", "true")
    .children(
      h.span.class("thumb-notch"),
      h.span.class("thumb-card"),
      h.span.class("thumb-line"),
      h.span.class("thumb-line", "short"),
      h.span.class("thumb-spacer"),
      h.span.class("thumb-cta")
    )

/** Shared `Sessions | Recordings` segmented tab switcher for Desktop & Mobile headers. */
export const DashboardViewTabs = <M>(
  h: Html.H<M>,
  active: "sessions" | "recordings",
  onSelect: (tab: "sessions" | "recordings") => M
) =>
  h.div.class("segmented", "view-tabs").attrs({ role: "tablist", "aria-label": "Workspace views" }).children(
    h.button
      .class("segment", active === "sessions" && "is-active")
      .attrs({
        type: "button",
        role: "tab",
        "aria-selected": `${active === "sessions"}`
      })
      .on("click", onSelect("sessions"))
      .children("Sessions"),
    h.button
      .class("segment", active === "recordings" && "is-active")
      .attrs({
        type: "button",
        role: "tab",
        "aria-selected": `${active === "recordings"}`
      })
      .on("click", onSelect("recordings"))
      .children("Recordings")
  )

export type PlatformFilterValue = "all" | "ios" | "android"

const PLATFORM_FILTER_OPTIONS: ReadonlyArray<{
  readonly value: PlatformFilterValue
  readonly label: string
}> = [
  { value: "all", label: "All platforms" },
  { value: "ios", label: "iOS" },
  { value: "android", label: "Android" }
]

export const platformFilterLabel = (value: PlatformFilterValue): string =>
  PLATFORM_FILTER_OPTIONS.find((option) => option.value === value)?.label ?? "All platforms"

/** Dark-glass platform filter button + popover menu shared by Sessions and Recordings. */
export const PlatformMenu = <M>(h: Html.H<M>, options: {
  readonly value: PlatformFilterValue
  readonly open: boolean
  readonly className?: string
  readonly onToggle: () => M
  readonly onClose: () => M
  readonly onPick: (platform: PlatformFilterValue) => M
}) =>
  h.div.class("platform-menu-wrap", options.className ?? false).children(
    h.button
      .class("pill-select", "platform-menu-btn")
      .attrs({
        type: "button",
        "aria-label": "Platform",
        "aria-haspopup": "menu",
        "aria-expanded": `${options.open}`
      })
      .on("click", options.onToggle())
      .children(
        Icon(h, "filter", 14),
        h.span.class("platform-menu-value").children(platformFilterLabel(options.value)),
        Icon(h, "chevronDown", 12)
      ),
    options.open
      ? h.div.class("platform-menu-layer").children(
        h.div.class("platform-menu-backdrop")
          .attr("aria-hidden", "true")
          .on("click", options.onClose()),
        h.div.class("platform-popover").attrs({ role: "menu", "aria-label": "Platform options" }).children(
          h.div.class("platform-options").children(
            PLATFORM_FILTER_OPTIONS.map((option) =>
              h.button
                .key(option.value)
                .class("platform-option", options.value === option.value && "is-active")
                .attrs({
                  type: "button",
                  role: "menuitemradio",
                  "aria-checked": `${options.value === option.value}`
                })
                .on("click", options.onPick(option.value))
                .children(
                  h.span.children(option.label),
                  options.value === option.value ? Icon(h, "check", 12) : null
                )
            )
          )
        )
      )
      : null
  )

export type FilterKey = "platform" | "range" | "source" | "device" | "duration" | "sort"

/** Filters button + popover (desktop) / bottom sheet (mobile) for the Recordings gallery. */
export const RecordingFiltersMenu = <M>(h: Html.H<M>, options: {
  readonly filters: RecordingFilters
  readonly choices: { readonly agents: ReadonlyArray<string>; readonly hasManual: boolean; readonly devices: ReadonlyArray<string> }
  readonly open: boolean
  readonly count: number
  readonly resultCount: number
  readonly onToggle: () => M
  readonly onClose: () => M
  readonly onPick: (key: FilterKey, value: string) => M
  readonly onReset: () => M
}) => {
  const { filters, choices } = options
  const section = (
    key: FilterKey,
    title: string,
    items: ReadonlyArray<{ readonly value: string; readonly label: string }>
  ) =>
    items.length <= 1
      ? null
      : h.div.key(key).class("filter-section").attrs({ role: "group", "aria-label": title }).children(
        h.span.class("filter-section-title").children(title),
        h.div.class("filter-options").children(
          items.map((item) =>
            h.button.key(item.value)
              .class("filter-option", filters[key] === item.value && "is-active")
              .attrs({
                type: "button",
                role: "radio",
                "aria-checked": `${filters[key] === item.value}`
              })
              .on("click", options.onPick(key, item.value))
              .children(item.label)
          )
        )
      )
  return h.div.class("platform-menu-wrap", "filters-menu-wrap").children(
    h.button
      .class("pill-select", "platform-menu-btn", options.count > 0 && "has-filters")
      .attrs({
        type: "button",
        "aria-label": "Filters",
        "aria-haspopup": "dialog",
        "aria-expanded": `${options.open}`
      })
      .on("click", options.onToggle())
      .children(
        Icon(h, "filter", 14),
        h.span.class("platform-menu-value").children("Filters"),
        options.count > 0 ? h.span.class("filter-count").children(`${options.count}`) : null,
        Icon(h, "chevronDown", 12)
      ),
    options.open
      ? h.div.class("platform-menu-layer", "filters-layer").children(
        h.div.class("platform-menu-backdrop")
          .attr("aria-hidden", "true")
          .on("click", options.onClose()),
        h.div.class("platform-popover", "filters-popover").attrs({ role: "dialog", "aria-label": "Filter options" })
          .children(
            h.div.class("filters-head").children(
              h.span.class("filters-title").children("Filters"),
              h.button.class("filters-reset").attr("type", "button")
                .on("click", options.onReset()).children("Reset")
            ),
            section("platform", "Platform", [
              { value: "all", label: "All" },
              { value: "ios", label: "iOS" },
              { value: "android", label: "Android" }
            ]),
            section("range", "Recorded", RANGE_OPTIONS),
            section("source", "Source", [
              { value: "any", label: "Any" },
              ...(choices.hasManual ? [{ value: "manual", label: "Manual" }] : []),
              ...choices.agents.map((a) => ({ value: a, label: a }))
            ]),
            section("device", "Device", [
              { value: "any", label: "Any" },
              ...choices.devices.map((d) => ({ value: d, label: d }))
            ]),
            section("duration", "Duration", DURATION_OPTIONS),
            section("sort", "Sort by", SORT_OPTIONS),
            h.button.class("btn", "btn-primary", "filters-done").attr("type", "button")
              .on("click", options.onClose())
              .children(`Show ${options.resultCount} recording${options.resultCount === 1 ? "" : "s"}`)
          )
      )
      : null
  )
}

/** An empty or onboarding panel with an optional command to copy. */
export const EmptyState = <M>(h: Html.H<M>, options: {
  readonly icon: Parameters<typeof Icon>[1]
  readonly title: string
  readonly body: string
}) =>
  h.div.class("empty-head").children(
    h.span.class("empty-icon").children(Icon(h, options.icon, 18)),
    h.h2.class("empty-title").children(options.title),
    h.p.class("empty-body").children(options.body)
  )

export const deviceLabel = (session: Session) => `${session.device.runtime} · ${session.device.name}`

export const poolSummary = (devices: ReadonlyArray<DeviceTemplate>) => ({
  warm: devices.reduce((n, d) => n + d.warm, 0),
  booting: devices.reduce((n, d) => n + d.booting, 0)
})

const GITHUB_REPO = "https://github.com/butttons/mote"

/** Subtle minimal footer for scrollable entry pages (Sessions, Recordings, Settings). */
export const EntryFooter = <M>(h: Html.H<M>) => {
  const sep = (key: string) =>
    h.span.key(key).class("site-footer-sep").attr("aria-hidden", "true").children(" · ")
  return h.footer.class("site-footer").children(
    h.span.class("site-footer-meta", "mono").children(`v${APP_VERSION}`),
    sep("s1"),
    h.a.class("site-footer-link").attrs({ href: GITHUB_REPO, target: "_blank", rel: "noopener noreferrer" })
      .children("GitHub")
  )
}

/** Foldable phone devices (iPhone Duo): get a foldable frame matching live open/closed posture dimensions. */
export const isFoldableDeviceName = (name: string): boolean => /\biphone\s+duo\b|\bduo\b|\bfold\b/i.test(name)

/** Wide, tablet-shaped devices (iPad, tablets): get the tablet frame instead of the phone shape. */
export const isTabletDeviceName = (name: string): boolean => /\bipad\b|\btablet\b/i.test(name)

/** Per-marker timing split: how long `mote` itself took vs idle/agent wait before the step. */
export interface MarkerTiming {
  /** Raw gap since the previous marker's completion (ms). */
  readonly deltaMs: number
  /** `mote` execution time, when the daemon recorded `durationMs`. */
  readonly moteMs: number | null
  /** Idle / agent thinking time before this step started (ms), when `moteMs` is known. */
  readonly idleMs: number | null
}

export interface MarkerTimingSplit {
  readonly byIndex: ReadonlyMap<number, MarkerTiming>
  /** `null` for legacy recordings where no marker carries `durationMs`. */
  readonly summary: { readonly moteMs: number; readonly idleMs: number } | null
}

const validDuration = (value: number | null | undefined): number | null =>
  typeof value === "number" && Number.isFinite(value) ? Math.max(0, value) : null

/** Split marker gaps into `mote` time (`durationMs`) and idle time (`Δt − durationMs`). */
export const computeMarkerTiming = (
  markers: ReadonlyArray<{ readonly t: number; readonly durationMs?: number | null | undefined }>
): MarkerTimingSplit => {
  const order = markers.map((m, index) => ({ t: m.t, index })).toSorted((a, b) => a.t - b.t)
  const byIndex = new Map<number, MarkerTiming>()
  let moteTotal = 0
  let hasDuration = false
  for (let i = 0; i < order.length; i++) {
    const { index, t } = order[i]!
    const moteMs = validDuration(markers[index]!.durationMs)
    if (moteMs !== null) {
      hasDuration = true
      moteTotal += moteMs
    }
    if (i === 0) continue
    const deltaMs = Math.round((t - order[i - 1]!.t) * 1000)
    byIndex.set(index, {
      deltaMs,
      moteMs,
      idleMs: moteMs === null ? null : Math.max(0, deltaMs - Math.round(moteMs))
    })
  }
  if (!hasDuration || order.length === 0) return { byIndex, summary: null }
  const first = order[0]!
  const firstMote = validDuration(markers[first.index]!.durationMs) ?? 0
  const spanMs = Math.round((order[order.length - 1]!.t - first.t) * 1000) + firstMote
  return { byIndex, summary: { moteMs: moteTotal, idleMs: Math.max(0, spanMs - moteTotal) } }
}

/** Compact unsigned span (`23ms`, `5.9s`, `2m 8s`). */
export const formatSpan = (ms: number): string => formatDelta(ms).slice(1)
