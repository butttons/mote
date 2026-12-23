/**
 * Semantic interaction levels and crisp Paper-style icons shared by the live
 * Activity rail and the recording timeline.
 */
import type { Html } from "effect/ui/html"
import { Icon, type IconName } from "./icons.ts"

export type InteractionLevel = "pass" | "action" | "info" | "error"

const PASS_ACTIONS = new Set(["wait", "find", "diff"])
const ACTION_ACTIONS = new Set([
  "tap",
  "longpress",
  "long_press",
  "fill",
  "type",
  "swipe",
  "scroll",
  "button",
  "press",
  "click",
  "key"
])

const normalizeAction = (action: string): string => {
  const lower = action.trim().toLowerCase()
  if (lower.startsWith("session_")) return lower.slice("session_".length)
  return lower
}

/**
 * Classifies an activity command/action into a semantic level:
 * `error` (red ✕), `pass` (green ✓), `action` (blue •), or `info` (muted →).
 */
export const getInteractionLevel = (
  action: string | null | undefined,
  status?: string | null
): InteractionLevel => {
  const verb = normalizeAction(action ?? "")
  const state = (status ?? "").trim().toLowerCase()
  if (state === "error" || state === "failed" || verb === "error" || verb === "failed") return "error"
  if (PASS_ACTIONS.has(verb)) return "pass"
  if (ACTION_ACTIONS.has(verb)) return "action"
  return "info"
}

export const INTERACTION_GLYPHS: Record<InteractionLevel, string> = {
  pass: "✓",
  action: "•",
  info: "→",
  error: "✕"
}

export const interactionGlyph = (level: InteractionLevel): string => INTERACTION_GLYPHS[level]

/** `14ms` under a second, `1.2s` above. */
export const formatInteractionDuration = (durationMs: number): string => {
  if (!Number.isFinite(durationMs)) return ""
  const clamped = Math.max(0, durationMs)
  if (clamped < 1000) return `${Math.round(clamped)}ms`
  return `${(clamped / 1000).toFixed(1)}s`
}

const SESSION_LIFECYCLE = new Set([
  "",
  "created",
  "started",
  "stopped",
  "ready",
  "error",
  "ended",
  "start",
  "stop",
  "create",
  "close",
  "closed"
])

const iconForVerb = (value: string | null | undefined): IconName | undefined => {
  const raw = (value ?? "").trim().toLowerCase()
  if (raw === "") return undefined
  if (/^session[._]/.test(raw)) {
    const rest = raw.replace(/^session[._]/, "")
    if (SESSION_LIFECYCLE.has(rest)) return "play"
    return iconForVerb(rest) ?? "play"
  }
  const key = raw.replace(/[\s-]+/g, "_")
  switch (key) {
    case "tap":
    case "touch":
    case "click":
      return "pointer"
    case "longpress":
    case "long_press":
    case "press":
    case "button":
    case "key":
      return "mousePointerClick"
    case "fill":
    case "set_text":
      return "pencil"
    case "type":
    case "text":
    case "input":
      return "type"
    case "swipe":
      return "swipe"
    case "scroll":
      return "mouse"
    case "snapshot":
    case "inspect":
      return "scan"
    case "screenshot":
    case "capture":
      return "camera"
    case "open":
    case "launch":
      return "arrowUpRight"
    case "install":
    case "ensure":
      return "install"
    case "wait":
    case "sleep":
      return "clock"
    case "find":
    case "locate":
      return "search"
    case "diff":
      return "diff"
    case "logs":
    case "log":
      return "terminal"
    case "session":
      return "play"
    case "batch":
    case "actions":
      return "listChecks"
    case "alert":
    case "dismiss_alert":
    case "auto_dismiss_alert":
      return "bell"
    default:
      return undefined
  }
}

/** Picks the Paper activity icon for a command/kind/detail triple. */
export const resolveActivityIcon = (
  action?: string | null,
  kind?: string | null,
  detail?: string | null
): IconName => {
  const combined = `${action ?? ""} ${kind ?? ""} ${detail ?? ""}`.toLowerCase()
  if (/auto[-_\s]?dismiss[-_\s]?alert/.test(combined)) return "bell"
  return iconForVerb(action) ?? iconForVerb(kind) ?? iconForVerb(detail) ?? "activity"
}

export type ActivityTone = "default" | "running" | "error"

/** Paper activity row tone: error red, running/current blue, otherwise muted. */
export const getActivityTone = (
  status?: string | null,
  active = false
): ActivityTone => {
  const state = (status ?? "").trim().toLowerCase()
  if (state === "error" || state === "failed") return "error"
  if (state === "running" || active) return "running"
  return "default"
}

/** Crisp 14px inline SVG inside the 28px Activity icon tile. */
export const ActivityIcon = <M>(
  h: Html.H<M>,
  options: {
    readonly action?: string | null
    readonly kind?: string | null
    readonly detail?: string | null
    readonly status?: string | null
    readonly active?: boolean
    readonly className?: string
    /** Who did it: tints the tile blue (human) or indigo (agent). */
    readonly actor?: string | null | undefined
  }
) => {
  const tone = getActivityTone(options.status, options.active)
  return h.span
    .class(
      "rail-icon",
      options.className ?? false,
      options.actor === "human" && "is-actor-human",
      options.actor === "agent" && "is-actor-agent",
      tone === "running" && "is-running",
      tone === "error" && "is-error"
    )
    .children(Icon(h, resolveActivityIcon(options.action, options.kind, options.detail), 14))
}
