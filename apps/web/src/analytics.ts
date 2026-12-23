/**
 * First-party, cookie-free web analytics for mote.now.
 *
 * - Ephemeral in-memory `visit_id` (UUID v4 per tab visit).
 * - NEVER writes to cookies, localStorage, or sessionStorage.
 * - Gated strictly to `location.hostname === "mote.now"`.
 * - Honors `navigator.doNotTrack === "1"`.
 * - Never sends full URLs, query strings, `#pair=` hashes, host domains, or session IDs.
 */
import { APP_VERSION } from "./changelog.ts"
import type { AppRoute } from "./routes.ts"
import { resolveTheme } from "./theme.ts"

export const ANALYTICS_ENDPOINT = "https://t.mote.now/v1/web"

export type WebEventName =
  | "pageview"
  | "copy_install"
  | "click_cta"
  | "switch_tab"
  | "toggle_theme"
  | "replay_play"
  | "host_connected"
  | "session_created"
  | "session_opened"
  | "session_interact"
  | "app_uploaded"
  | "tool_opened"
  | "recording_opened"
  | "replay_shared"

export type WebPath = "/" | "/app" | "/r" | "/terms" | "/privacy" | "/other"
export type WebViewport = "mobile" | "tablet" | "desktop"
export type WebTheme = "dark" | "light"

export interface WebAnalyticsPayload {
  readonly visit_id: string
  readonly event: WebEventName
  readonly path: WebPath
  readonly target: string
  readonly referrer_host: string
  readonly viewport: WebViewport
  readonly theme: WebTheme
  readonly utm_source: string
  readonly version: string
  readonly seq: number
  readonly elapsed_s: number
  readonly screen_w: number
}

export interface TrackEventOptions {
  readonly path?: WebPath
  readonly target?: string
  readonly theme?: WebTheme
}

const SCREEN_BUCKETS = [360, 390, 430, 768, 1024, 1280, 1440, 1920] as const

export const bucketScreenWidth = (width: number): number => {
  if (!Number.isFinite(width) || width <= 0) return 0
  let best: number = SCREEN_BUCKETS[0]
  let bestDiff = Math.abs(width - best)
  for (let i = 1; i < SCREEN_BUCKETS.length; i++) {
    const candidate = SCREEN_BUCKETS[i]!
    const diff = Math.abs(width - candidate)
    if (diff < bestDiff) {
      best = candidate
      bestDiff = diff
    }
  }
  return best
}

export const viewportForWidth = (width: number): WebViewport => {
  if (width < 768) return "mobile"
  if (width < 1024) return "tablet"
  return "desktop"
}

export const sanitizeSlug = (raw: string | undefined | null, maxLen: number): string => {
  if (!raw) return ""
  return raw
    .toLowerCase()
    .replace(/[^a-z0-9_-]+/g, "_")
    .replace(/^_+|_+$/g, "")
    .slice(0, maxLen)
}

export const extractReferrerHost = (referrer: string): string => {
  const trimmed = referrer.trim()
  if (!trimmed) return ""
  try {
    const host = new URL(trimmed).hostname.toLowerCase().replace(/\.+$/, "")
    if (!host || host === "mote.now" || host === "www.mote.now") return ""
    return host.slice(0, 128)
  } catch {
    return ""
  }
}

export const extractUtmSource = (search: string): string => {
  if (!search) return ""
  try {
    const withoutHash = search.split("#")[0] ?? ""
    const raw = new URLSearchParams(withoutHash).get("utm_source")
    return sanitizeSlug(raw, 32)
  } catch {
    return ""
  }
}

export const normalizeRoute = (route: AppRoute): { path: WebPath; target: string } => {
  switch (route._tag) {
    case "Landing":
      return { path: "/", target: "" }
    case "Entry":
      return { path: "/app", target: "entry" }
    case "Sessions":
      return { path: "/app", target: "sessions" }
    case "Session":
      return { path: "/app", target: "session" }
    case "Recordings":
      return { path: "/app", target: "recordings" }
    case "Recording":
      return { path: "/app", target: "recording" }
    case "Settings":
      return { path: "/app", target: "settings" }
    case "SharedReplay":
      return { path: "/r", target: "shared" }
    case "Terms":
      return { path: "/terms", target: "" }
    case "Privacy":
      return { path: "/privacy", target: "" }
    case "NotFound":
    default:
      return { path: "/other", target: "" }
  }
}

export const pathFromLocation = (pathname?: string): WebPath => {
  const p = pathname ?? (typeof location === "undefined" ? "/" : location.pathname)
  if (p === "/" || p === "") return "/"
  if (p === "/app" || p.startsWith("/app/")) return "/app"
  if (p === "/r" || p.startsWith("/r/")) return "/r"
  if (p === "/terms") return "/terms"
  if (p === "/privacy") return "/privacy"
  return "/other"
}

const makeVisitId = (): string => {
  try {
    if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") {
      return crypto.randomUUID()
    }
  } catch {
    // fall through
  }
  return `v-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`
}

export interface AnalyticsEnv {
  readonly enabled?: () => boolean
  readonly getWidth?: () => number
  readonly getPath?: () => WebPath
  readonly getTheme?: () => WebTheme
  readonly getReferrer?: () => string
  readonly getSearch?: () => string
  readonly now?: () => number
  readonly send?: (url: string, json: string) => void
  readonly endpoint?: string
  readonly version?: string
  readonly visitId?: string
}

const defaultIsEnabled = (): boolean => {
  try {
    if (typeof window === "undefined" || typeof location === "undefined") return false
    if (location.hostname !== "mote.now") return false
    if (typeof navigator !== "undefined" && navigator.doNotTrack === "1") return false
    return true
  } catch {
    return false
  }
}

const defaultSend = (url: string, json: string): void => {
  try {
    if (typeof navigator !== "undefined" && typeof navigator.sendBeacon === "function") {
      const blob = new Blob([json], { type: "text/plain" })
      if (navigator.sendBeacon(url, blob)) return
    }
    if (typeof fetch === "function") {
      void fetch(url, {
        method: "POST",
        body: json,
        headers: { "content-type": "text/plain" },
        keepalive: true
      }).catch(() => {})
    }
  } catch {
    // Always swallow analytics errors silently.
  }
}

export const createAnalytics = (env: AnalyticsEnv = {}) => {
  const endpoint = env.endpoint ?? ANALYTICS_ENDPOINT
  const version = env.version ?? APP_VERSION
  const now = env.now ?? (() => Date.now())
  const visitId = env.visitId ?? makeVisitId()
  const visitStartMs = now()
  const isEnabled = env.enabled ?? defaultIsEnabled
  const getWidth = env.getWidth ?? (() => (typeof window === "undefined" ? 0 : window.innerWidth))
  const getPath = env.getPath ?? (() => pathFromLocation())
  const getTheme = env.getTheme ?? (() => resolveTheme())
  const send = env.send ?? defaultSend

  // Capture referrer_host and utm_source once per visit (never re-read after SPA navigation).
  let initialReferrerHost: string | null = null
  let initialUtmSource: string | null = null
  const getInitialReferrerHost = (): string => {
    if (initialReferrerHost === null) {
      const raw = env.getReferrer
        ? env.getReferrer()
        : typeof document === "undefined"
        ? ""
        : document.referrer
      initialReferrerHost = extractReferrerHost(raw)
    }
    return initialReferrerHost
  }
  const getInitialUtmSource = (): string => {
    if (initialUtmSource === null) {
      const raw = env.getSearch
        ? env.getSearch()
        : typeof location === "undefined"
        ? ""
        : location.search
      initialUtmSource = extractUtmSource(raw)
    }
    return initialUtmSource
  }

  let seq = 0
  const onceKeys = new Set<string>()

  const trackEvent = (event: WebEventName, opts: TrackEventOptions = {}): boolean => {
    try {
      if (!isEnabled()) return false
      if (seq >= 10000) return false
      seq += 1
      const rawWidth = getWidth()
      const elapsedS = Math.min(86400, Math.max(0, (now() - visitStartMs) / 1000))
      const payload: WebAnalyticsPayload = {
        visit_id: visitId,
        event,
        path: opts.path ?? getPath(),
        target: sanitizeSlug(opts.target, 48),
        referrer_host: getInitialReferrerHost(),
        viewport: viewportForWidth(rawWidth),
        theme: opts.theme ?? getTheme(),
        utm_source: getInitialUtmSource(),
        version,
        seq,
        elapsed_s: Math.round(elapsedS * 100) / 100,
        screen_w: bucketScreenWidth(rawWidth)
      }
      send(endpoint, JSON.stringify(payload))
      return true
    } catch {
      return false
    }
  }

  const trackOnce = (key: string, event: WebEventName, opts: TrackEventOptions = {}): boolean => {
    try {
      if (!isEnabled()) return false
      if (onceKeys.has(key)) return false
      onceKeys.add(key)
      return trackEvent(event, opts)
    } catch {
      return false
    }
  }

  const trackPageview = (route: AppRoute): boolean => {
    const normalized = normalizeRoute(route)
    return trackEvent("pageview", normalized)
  }

  return { trackEvent, trackOnce, trackPageview }
}

const defaultClient = createAnalytics()

export const trackEvent = (event: WebEventName, opts?: TrackEventOptions): boolean =>
  defaultClient.trackEvent(event, opts)

export const trackOnce = (key: string, event: WebEventName, opts?: TrackEventOptions): boolean =>
  defaultClient.trackOnce(key, event, opts)

export const trackPageview = (route: AppRoute): boolean =>
  defaultClient.trackPageview(route)
