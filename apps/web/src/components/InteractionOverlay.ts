/**
 * Shared transparent interaction overlay for the live simulator canvas and
 * recorded `<video>` stage. Renders crisp, pointer-events-none SVG geometry +
 * compact HTML pills matching the landing page's agent action visualizers.
 */
import type { View } from "effect/ui"
import type { Html } from "effect/ui/html"
import type { InteractionGeometry, NormalizedRect, RecordingMarker } from "../domain.ts"
import { Icon } from "../ui/icons.ts"

/** How long a live overlay item (or recording hit window) stays visible. */
export const INTERACTION_OVERLAY_DURATION_MS = 1400
export const INTERACTION_OVERLAY_WINDOW_SEC = 1.4
/** Replay overlays lead in before marker.t and trail after it so alerts stay covered. */
export const INTERACTION_OVERLAY_LEAD_IN_SEC = 0.12
export const INTERACTION_OVERLAY_TRAIL_SEC = 0.68
export const INTERACTION_REPLAY_OVERLAY_DURATION_MS = Math.round(
  (INTERACTION_OVERLAY_LEAD_IN_SEC + INTERACTION_OVERLAY_TRAIL_SEC) * 1000
)
export const SNAPSHOT_FRAME_DURATION_MS = 850
/** Snapshots closer together than this collapse into the first one's glow. */
const SNAPSHOT_BURST_GAP_SEC = 2.5
export const SCREENSHOT_FRAME_DURATION_MS = 500
export const MAX_OVERLAY_TEXT_LENGTH = 32

export interface InteractionOverlayItem {
  readonly id: string
  readonly geometry?: InteractionGeometry
  readonly snapshot?: boolean
  readonly screenshot?: boolean
  readonly summary: string
  readonly ageMs: number
  readonly durationMs: number
  readonly ok?: boolean
  /** Who produced it: blue for human (default), indigo for agent. */
  readonly actor?: string
}

export interface StageStatusPillsOptions {
  readonly thinking?: { readonly elapsedSec: number; readonly durationSec: number } | null
  readonly install?: { readonly label?: string } | null
  readonly buffering?: boolean
  readonly finalizing?: boolean
}

export interface InteractionOverlayOptions {
  readonly items: ReadonlyArray<InteractionOverlayItem>
}

/**
 * Renders status pills (Thinking, Installing, Buffering, Finalizing) outside
 * the device frame so they never obscure the iOS Dynamic Island or top bar.
 */
export const StageStatusPills = <M>(
  h: Html.H<M>,
  options: StageStatusPillsOptions
): View.Content<M> | null => {
  const pills: Array<View.Content<M>> = []
  if (options.thinking !== undefined && options.thinking !== null) {
    pills.push(
      h.div
        .key("stage-thinking-pill")
        .class("stage-pill", "thinking-pill")
        .attrs({ role: "status", "aria-live": "off" })
        .children(
          h.span.class("thinking-pill-dot").attr("aria-hidden", "true"),
          `✦ Thinking · ${options.thinking.elapsedSec.toFixed(1)}s / ${options.thinking.durationSec.toFixed(1)}s`
        )
    )
  }
  if (options.install !== undefined && options.install !== null) {
    pills.push(
      h.div
        .key("stage-install-pill")
        .class("stage-pill", "install-pill")
        .attrs({ role: "status", "aria-live": "off" })
        .children(
          h.span.class("install-pill-dot").attr("aria-hidden", "true"),
          options.install.label ?? "Installing app…"
        )
    )
  }
  if (options.buffering === true) {
    pills.push(
      h.div
        .key("stage-buffering-pill")
        .class("stage-pill", "player-buffering-pill")
        .attrs({ role: "status", "aria-live": "polite" })
        .children(
          h.span.class("player-buffering-spinner").attr("aria-hidden", "true"),
          "Buffering…"
        )
    )
  }
  if (options.finalizing === true) {
    pills.push(
      h.div
        .key("stage-finalizing-pill")
        .class("stage-pill", "finalizing-pill")
        .attrs({ role: "status", "aria-live": "polite", "aria-label": "Finalizing recording" })
        .children(
          h.span.class("finalizing-pill-spinner").attr("aria-hidden", "true"),
          h.span.class("finalizing-pill-text").children("Finalizing recording…")
        )
    )
  }
  if (pills.length === 0) return null
  return h.div.class("stage-status-pills").children(...pills)
}

export const clampUnit = (value: number): number =>
  Number.isFinite(value) ? Math.min(1, Math.max(0, value)) : 0

const pct = (value: number): string => `${(clampUnit(value) * 100).toFixed(2)}%`

const clampPercentStyle = (value: number, edgePx = 64): string =>
  `clamp(${edgePx}px, ${pct(value)}, calc(100% - ${edgePx}px))`

const clampVerticalPercentStyle = (value: number, edgePx = 18): string =>
  `clamp(${edgePx}px, ${pct(value)}, calc(100% - ${edgePx}px))`

/** Truncates overlay text previews to `maxLength` characters (default 32). */
export const truncateOverlayText = (text: string, maxLength = MAX_OVERLAY_TEXT_LENGTH): string => {
  const compact = text.replace(/[\r\n\t]+/g, " ").trim()
  if (compact.length <= maxLength) return compact
  return `${compact.slice(0, Math.max(0, maxLength - 1))}…`
}

export const normalizeOverlayRect = (rect: NormalizedRect | undefined): NormalizedRect | null => {
  if (rect === undefined) return null
  if (![rect.x, rect.y, rect.w, rect.h].every((n) => typeof n === "number" && Number.isFinite(n))) return null
  const x = clampUnit(rect.x)
  const y = clampUnit(rect.y)
  return {
    x,
    y,
    w: clampUnit(Math.min(rect.w, 1 - x)),
    h: clampUnit(Math.min(rect.h, 1 - y))
  }
}

const prettifyActionLabel = (raw: string): string => {
  const cleaned = raw.replace(/^button\s+/i, "").trim()
  if (cleaned.length === 0) return "Button"
  if (/^[a-z0-9_]+$/i.test(cleaned)) {
    const words = cleaned.replace(/_/g, " ").toLowerCase()
    return words.charAt(0).toUpperCase() + words.slice(1)
  }
  return cleaned
}

/** Computes the pill label for a given interaction geometry. */
export const overlayPillLabel = (geometry: InteractionGeometry, summary = ""): string => {
  const label = geometry.label?.trim() ?? ""
  const ref = geometry.ref?.trim() ?? ""
  switch (geometry.kind) {
    case "tap":
    case "longpress": {
      if (ref.length > 0 && label.length > 0) return `${ref} · ${label}`
      if (label.length > 0) return label
      if (ref.length > 0) return ref
      return summary
    }
    case "fill":
    case "type":
      return truncateOverlayText(geometry.text ?? label ?? summary)
    case "swipe":
    case "scroll": {
      const direction = geometry.direction?.trim()
      if (direction !== undefined && direction.length > 0) {
        return geometry.kind === "swipe" ? `swipe ${direction}` : `scroll ${direction}`
      }
      return summary
    }
    case "button":
      return prettifyActionLabel(label.length > 0 ? label : summary)
    case "open": {
      const raw = label.length > 0 ? label : summary.replace(/^open\s+/i, "")
      if (/^open\b/i.test(raw)) return raw
      return raw.length > 0 ? `Open ${raw}` : "Open"
    }
  }
}

/** True when an interaction is an automatic system-alert dismissal. */
export const isAutoDismissedInteraction = (summary: string, label?: string): boolean => {
  const combined = label ? `${summary} ${label}` : summary
  return /auto[-_\s]?dismiss|dismissed|ask app not to track|allow while using|don'?t allow|\ballow\b/i.test(combined)
}

export interface SwipeVector {
  readonly x: number
  readonly y: number
  readonly x2: number
  readonly y2: number
  readonly direction: string
}

const inferDirection = (x: number, y: number, x2: number, y2: number): string => {
  const dx = x2 - x
  const dy = y2 - y
  if (Math.abs(dx) >= Math.abs(dy)) return dx < 0 ? "left" : "right"
  return dy < 0 ? "up" : "down"
}

const scrollVectorFor = (direction: string): { x: number; y: number; x2: number; y2: number } => {
  switch (direction) {
    case "up":
      return { x: 0.5, y: 0.3, x2: 0.5, y2: 0.7 }
    case "down":
      return { x: 0.5, y: 0.7, x2: 0.5, y2: 0.3 }
    case "left":
      return { x: 0.3, y: 0.5, x2: 0.7, y2: 0.5 }
    case "right":
      return { x: 0.7, y: 0.5, x2: 0.3, y2: 0.5 }
    case "refresh":
      return { x: 0.5, y: 0.22, x2: 0.5, y2: 0.84 }
    case "top":
      return { x: 0.5, y: 0.2, x2: 0.5, y2: 0.85 }
    case "bottom":
      return { x: 0.5, y: 0.85, x2: 0.5, y2: 0.2 }
    default:
      return { x: 0.5, y: 0.7, x2: 0.5, y2: 0.3 }
  }
}

/** Normalizes swipe/scroll geometry into a `(x, y) -> (x2, y2)` vector. */
export const swipeVectorFor = (geometry: InteractionGeometry): SwipeVector => {
  const direction = geometry.direction?.trim() ?? ""
  const hasEndpoints =
    typeof geometry.x === "number" &&
    typeof geometry.y === "number" &&
    typeof geometry.x2 === "number" &&
    typeof geometry.y2 === "number"
  if (hasEndpoints) {
    const x = clampUnit(geometry.x!)
    const y = clampUnit(geometry.y!)
    const x2 = clampUnit(geometry.x2!)
    const y2 = clampUnit(geometry.y2!)
    return { x, y, x2, y2, direction: direction.length > 0 ? direction : inferDirection(x, y, x2, y2) }
  }
  const fallback = scrollVectorFor(direction)
  return {
    ...fallback,
    direction: direction.length > 0 ? direction : inferDirection(fallback.x, fallback.y, fallback.x2, fallback.y2)
  }
}

const safeId = (id: string): string => id.replace(/[^a-zA-Z0-9_-]/g, "_") || "interaction"

const itemAnchorFromGeometry = (
  geometry: InteractionGeometry,
  rect: NormalizedRect | null
): { x: number; y: number } => {
  if (typeof geometry.x === "number" && typeof geometry.y === "number") {
    return { x: clampUnit(geometry.x), y: clampUnit(geometry.y) }
  }
  if (rect !== null) {
    return { x: rect.x + rect.w / 2, y: rect.y + rect.h / 2 }
  }
  return { x: 0.5, y: 0.5 }
}

const itemDurationStyle = (item: InteractionOverlayItem) => ({
  "--interaction-duration": `${Math.max(1, item.durationMs)}ms`,
  "--interaction-delay": `${-Math.max(0, item.ageMs)}ms`
})

const RenderSwipeSvg = <M>(
  h: Html.H<M>,
  item: InteractionOverlayItem,
  vector: SwipeVector,
  pillLabel: string
) => {
  const markerId = `interaction-arrow-${safeId(item.id)}`
  const kind = item.geometry?.kind ?? "swipe"
  const midX = (vector.x + vector.x2) / 2
  const midY = (vector.y + vector.y2) / 2
  const svg = h.g.class("interaction-svg-item", `kind-${kind}`).attrs({
      "data-kind": kind,
      "data-id": item.id
    }).children(
      h.defs.children(
        h.marker.attrs({
          id: markerId,
          viewBox: "0 0 10 10",
          refX: "8.5",
          refY: "5",
          markerWidth: "7",
          markerHeight: "7",
          orient: "auto-start-reverse",
          markerUnits: "userSpaceOnUse"
        }).children(
          h.path.attrs({ d: "M 0 0 L 10 5 L 0 10 z", fill: "#F05A28" })
        )
      ),
      h.line.class("interaction-vector-glow").attrs({
        x1: pct(vector.x),
        y1: pct(vector.y),
        x2: pct(vector.x2),
        y2: pct(vector.y2)
      }),
      h.line.class("interaction-vector-trail").attrs({
        x1: pct(vector.x),
        y1: pct(vector.y),
        x2: pct(vector.x2),
        y2: pct(vector.y2),
        pathLength: "1",
        "marker-end": `url(#${markerId})`
      }),
      h.circle.class("interaction-vector-origin").attrs({
        cx: pct(vector.x),
        cy: pct(vector.y),
        r: "4"
      }),
      h.circle.class("interaction-vector-tip").attrs({
        cx: pct(vector.x2),
        cy: pct(vector.y2),
        r: "5"
      })
    )
  const traveler = h.div
    .key(`${item.id}-traveler`)
    .class("interaction-vector-traveler", `kind-${kind}`)
    .attr("aria-hidden", "true")
    .style({
      left: pct(vector.x),
      top: pct(vector.y),
      "--interaction-start-x": pct(vector.x),
      "--interaction-start-y": pct(vector.y),
      "--interaction-end-x": pct(vector.x2),
      "--interaction-end-y": pct(vector.y2),
      ...itemDurationStyle(item)
    })
  const pill = h.span
    .key(`${item.id}-direction`)
    .class("interaction-direction-pill")
    .attr("aria-hidden", "true")
    .style({
      left: clampPercentStyle(midX, 52),
      top: clampVerticalPercentStyle(midY, 16),
      ...itemDurationStyle(item)
    })
    .children(h.span.class("interaction-pill-text").children(pillLabel))
  return { svg, traveler, pill }
}

const RenderTapHtml = <M>(h: Html.H<M>, item: InteractionOverlayItem) => {
  const geometry = item.geometry
  if (geometry === undefined) return []
  const rect = normalizeOverlayRect(geometry.rect)
  const anchor = itemAnchorFromGeometry(geometry, rect)
  const autoDismissed = isAutoDismissedInteraction(item.summary, item.geometry?.label)
  const pillLabel = autoDismissed ? "⚡ Auto-dismissed" : overlayPillLabel(geometry, item.summary)
  const isLongPress = geometry.kind === "longpress"
  return [
    rect === null
      ? null
      : h.div
        .key(`${item.id}-rect`)
        .class(
          "interaction-highlight-box",
          isLongPress && "is-longpress",
          item.ok === false && "is-error",
          autoDismissed && "is-auto-dismissed"
        )
        .style({
          left: pct(rect.x),
          top: pct(rect.y),
          width: pct(rect.w),
          height: pct(rect.h),
          ...itemDurationStyle(item)
        }),
    h.div
      .key(`${item.id}-point`)
      .class("interaction-point", isLongPress && "is-longpress", autoDismissed && "is-auto-dismissed")
      .style({ left: pct(anchor.x), top: pct(anchor.y), ...itemDurationStyle(item) })
      .children(
        h.span.class("interaction-ripple", "interaction-ripple-1"),
        h.span.class("interaction-ripple", "interaction-ripple-2"),
        h.span.class("interaction-dot")
      ),
    pillLabel.length === 0
      ? null
      : h.span
        .key(`${item.id}-pill`)
        .class(
          "interaction-pill",
          `kind-${geometry.kind}`,
          anchor.y < 0.17 && "is-below",
          autoDismissed && "is-auto-dismissed"
        )
        .attr("aria-hidden", "true")
        .style({
          left: clampPercentStyle(anchor.x, 64),
          top: pct(anchor.y),
          ...itemDurationStyle(item)
        })
        .children(h.span.class("interaction-pill-text").children(pillLabel))
  ]
}

const RenderInputHtml = <M>(h: Html.H<M>, item: InteractionOverlayItem) => {
  const geometry = item.geometry
  if (geometry === undefined) return []
  const rect = normalizeOverlayRect(geometry.rect)
  const anchor = rect !== null
    ? { x: rect.x + rect.w / 2, y: rect.y }
    : itemAnchorFromGeometry(geometry, null)
  const below = rect !== null ? rect.y < 0.17 : anchor.y < 0.17
  const text = truncateOverlayText(geometry.text ?? geometry.label ?? item.summary)
  return [
    rect === null
      ? null
      : h.div
        .key(`${item.id}-rect`)
        .class("interaction-highlight-box", "is-input", item.ok === false && "is-error")
        .style({
          left: pct(rect.x),
          top: pct(rect.y),
          width: pct(rect.w),
          height: pct(rect.h),
          ...itemDurationStyle(item)
        }),
    h.div
      .key(`${item.id}-badge`)
      .class(
        "interaction-typing-badge",
        `kind-${geometry.kind}`,
        rect === null && "is-floating",
        below && "is-below"
      )
      .attr("aria-hidden", "true")
      .style({
        ...(rect === null ? {} : { left: clampPercentStyle(anchor.x, 72), top: pct(anchor.y) }),
        ...itemDurationStyle(item)
      })
      .children(
        h.span.class("interaction-badge-icon").children(Icon(h, "keyboard", 12)),
        h.span.class("interaction-badge-text").children(text.length > 0 ? text : item.summary)
      )
  ]
}

const RenderSnapshotFrame = <M>(h: Html.H<M>, item: InteractionOverlayItem) =>
  h.div
    .key(`${item.id}-snapshot`)
    .class("interaction-snapshot-frame")
    .attr("aria-hidden", "true")
    .style(itemDurationStyle(item))
    .children(
      h.span.class("interaction-snapshot-bracket", "is-tl"),
      h.span.class("interaction-snapshot-bracket", "is-tr"),
      h.span.class("interaction-snapshot-bracket", "is-bl"),
      h.span.class("interaction-snapshot-bracket", "is-br"),
      h.span.class("interaction-snapshot-scanline")
    )

const RenderScreenshotFrame = <M>(h: Html.H<M>, item: InteractionOverlayItem) =>
  h.div
    .key(`${item.id}-screenshot`)
    .class("interaction-screenshot-frame")
    .attr("aria-hidden", "true")
    .style(itemDurationStyle(item))
    .children(
      h.span.class("interaction-screenshot-flash"),
      h.span.class("interaction-screenshot-bracket", "is-tl"),
      h.span.class("interaction-screenshot-bracket", "is-tr"),
      h.span.class("interaction-screenshot-bracket", "is-bl"),
      h.span.class("interaction-screenshot-bracket", "is-br"),
      h.span.class("interaction-screenshot-aperture")
    )

/** Renders the transparent SVG + HTML interaction overlay for active items. */
export const InteractionOverlay = <M>(
  h: Html.H<M>,
  input: ReadonlyArray<InteractionOverlayItem> | InteractionOverlayOptions
) => {
  const options: InteractionOverlayOptions = Array.isArray(input)
    ? { items: input as ReadonlyArray<InteractionOverlayItem> }
    : (input as InteractionOverlayOptions)
  const { items } = options
  const svgItems: Array<View.Content<M> | null> = []
  const htmlItems: Array<View.Content<M> | null> = []
  const agentWrap = (item: InteractionOverlayItem) => item.actor === "agent"
  for (const item of items) {
    const htmlStart = htmlItems.length
    const svgStart = svgItems.length
    renderItem(item)
    if (agentWrap(item)) {
      const html = htmlItems.splice(htmlStart)
      const svg = svgItems.splice(svgStart)
      if (html.length > 0) htmlItems.push(h.div.key(`${item.id}-ix`).class("ix-agent", "ix-contents").children(...html))
      if (svg.length > 0) svgItems.push(h.g.key(`${item.id}-ixs`).class("ix-agent").children(...svg))
    }
  }
  function renderItem(item: InteractionOverlayItem): void {
    if (item.screenshot === true) {
      htmlItems.push(RenderScreenshotFrame(h, item))
      return
    }
    if (item.snapshot === true) {
      htmlItems.push(RenderSnapshotFrame(h, item))
      return
    }
    const geometry = item.geometry
    if (geometry === undefined) return
    switch (geometry.kind) {
      case "tap":
      case "longpress":
        htmlItems.push(...RenderTapHtml(h, item))
        break
      case "fill":
      case "type":
        htmlItems.push(...RenderInputHtml(h, item))
        break
      case "swipe":
      case "scroll": {
        const vector = swipeVectorFor(geometry)
        const pillLabel = overlayPillLabel(geometry, item.summary)
        const { svg, traveler, pill } = RenderSwipeSvg(h, item, vector, pillLabel)
        svgItems.push(svg)
        htmlItems.push(traveler, pill)
        break
      }
      case "button":
      case "open": {
        const label = overlayPillLabel(geometry, item.summary)
        const kindClass = geometry.kind === "button" ? "button" : "open"
        htmlItems.push(
          h.div
            .key(`${item.id}-action`)
            .class("interaction-action-pill", `is-${kindClass}`)
            .attr("aria-hidden", "true")
            .style(itemDurationStyle(item))
            .children(
              h.span.class("interaction-action-dot"),
              h.span.class("interaction-pill-text").children(
                truncateOverlayText(label, 48)
              )
            )
        )
        break
      }
    }
  }

  return h.div
    .class("interaction-overlay")
    .attrs({
      "aria-hidden": "true",
      "data-count": `${items.length}`
    })
    .style({
      pointerEvents: "none",
      position: "absolute",
      inset: "0"
    })
    .children(
      h.svg
        .class("interaction-overlay-svg")
        .attrs({ "aria-hidden": "true" })
        .children(...svgItems),
      ...htmlItems
    )
}

/**
 * Extracts recording markers active around `currentTime` (lead-in before marker.t
 * plus trail after it) plus an optional clicked/highlighted marker index from the Activity rail.
 */
export const activeRecordingOverlayItems = (
  markers: ReadonlyArray<RecordingMarker>,
  currentTime: number,
  options: {
    readonly highlightedIndex?: number | null
    readonly leadInSec?: number
    readonly trailSec?: number
  } = {}
): ReadonlyArray<InteractionOverlayItem> => {
  const leadInSec = options.leadInSec ?? INTERACTION_OVERLAY_LEAD_IN_SEC
  const trailSec = options.trailSec ?? INTERACTION_OVERLAY_TRAIL_SEC
  const durationMs = Math.max(1, Math.round((leadInSec + trailSec) * 1000))
  const highlighted = options.highlightedIndex ?? null
  const items: InteractionOverlayItem[] = []
  markers.forEach((marker, index) => {
    const kind = marker.kind.trim().toLowerCase()
    const isSnapshot = kind === "snapshot"
    const isScreenshot = kind === "screenshot"
    const geometry = marker.geometry
    if (geometry === undefined && !isSnapshot && !isScreenshot) return
    const frameDurationMs = isScreenshot ? SCREENSHOT_FRAME_DURATION_MS : SNAPSHOT_FRAME_DURATION_MS
    const markerLeadInSec = isSnapshot ? 0 : isScreenshot ? 0 : leadInSec
    const markerTrailSec = isSnapshot ? frameDurationMs / 1000 : isScreenshot ? frameDurationMs / 1000 : trailSec
    const delta = currentTime - (marker.t - markerLeadInSec)
    const inWindow = Number.isFinite(delta) && delta >= 0 && delta <= markerLeadInSec + markerTrailSec
    const isHighlighted = highlighted === index
    if (!inWindow && !isHighlighted) return
    // A burst of snapshots (e.g. an agent polling `find`) shows one glow, not one per probe.
    if (isSnapshot && !isHighlighted) {
      const prev = markers.findLast((m, i) => i < index && m.kind.trim().toLowerCase() === "snapshot")
      if (prev !== undefined && marker.t - prev.t < SNAPSHOT_BURST_GAP_SEC) return
    }
    items.push({
      id: `marker-${index}-${marker.t}`,
      ...(geometry !== undefined ? { geometry } : {}),
      ...(isSnapshot ? { snapshot: true } : {}),
      ...(isScreenshot ? { screenshot: true } : {}),
      summary: marker.label,
      ...(marker.actor !== undefined ? { actor: marker.actor } : {}),
      ageMs: inWindow ? Math.max(0, delta * 1000) : 0,
      durationMs: isSnapshot || isScreenshot ? frameDurationMs : durationMs,
      ok: marker.ok
    })
  })
  return items
}
