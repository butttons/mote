/**
 * Shared playback menu used by the recorded session player and public shared
 * replay (`/r/:id`): Paper `b4M2` / `b4MT` dark-glass popover with segmented
 * Speed and Quality rows plus an Overlays toggle, triggered by a compact gear.
 */
import { Schema } from "effect"
import type { Html } from "effect/ui/html"
import { PLAYBACK_SPEEDS, formatSpeed } from "../api/recordingPlayer.ts"
import { Icon } from "../ui/icons.ts"

export const PLAYBACK_QUALITIES = ["original", "1080p", "720p", "540p"] as const
export const PlaybackQuality = Schema.Literals(["original", "1080p", "720p", "540p"])
export type PlaybackQuality = typeof PlaybackQuality.Type

export const QUALITY_STORAGE_KEY = "mote_recording_quality"
export const LIVE_QUALITY_STORAGE_KEY = "mote_live_stream_quality"
export const LIVE_ADAPTIVE_STORAGE_KEY = "mote_live_stream_adaptive"
export const DEFAULT_LIVE_QUALITY: PlaybackQuality = "1080p"

/** Reads the persisted playback quality, defaulting to Original. */
export const readStoredQuality = (): PlaybackQuality => {
  try {
    const raw = typeof localStorage === "undefined" ? null : localStorage.getItem(QUALITY_STORAGE_KEY)
    if (raw !== null && (PLAYBACK_QUALITIES as ReadonlyArray<string>).includes(raw)) {
      return raw as PlaybackQuality
    }
  } catch {
    // Storage can be unavailable.
  }
  return "original"
}

export const storeQuality = (quality: PlaybackQuality): void => {
  try {
    if (typeof localStorage !== "undefined") localStorage.setItem(QUALITY_STORAGE_KEY, quality)
  } catch {
    // Storage can be unavailable.
  }
}

/** Reads the persisted live stream quality, defaulting to 1080p (crisp 2× Retina, WAN-friendly). */
export const readStoredLiveQuality = (): PlaybackQuality => {
  try {
    const raw = typeof localStorage === "undefined" ? null : localStorage.getItem(LIVE_QUALITY_STORAGE_KEY)
    if (raw !== null && (PLAYBACK_QUALITIES as ReadonlyArray<string>).includes(raw)) {
      return raw as PlaybackQuality
    }
  } catch {
    // Storage can be unavailable.
  }
  return DEFAULT_LIVE_QUALITY
}

export const storeLiveQuality = (quality: PlaybackQuality): void => {
  try {
    if (typeof localStorage !== "undefined") localStorage.setItem(LIVE_QUALITY_STORAGE_KEY, quality)
  } catch {
    // Storage can be unavailable.
  }
}

/** Reads the persisted adaptive live quality preference, defaulting to enabled. */
export const readStoredLiveAdaptive = (): boolean => {
  try {
    const raw = typeof localStorage === "undefined" ? null : localStorage.getItem(LIVE_ADAPTIVE_STORAGE_KEY)
    if (raw === "false" || raw === "0") return false
    if (raw === "true" || raw === "1") return true
  } catch {
    // Storage can be unavailable.
  }
  return true
}

export const storeLiveAdaptive = (enabled: boolean): void => {
  try {
    if (typeof localStorage !== "undefined") localStorage.setItem(LIVE_ADAPTIVE_STORAGE_KEY, enabled ? "true" : "false")
  } catch {
    // Storage can be unavailable.
  }
}

export const liveQualityHint = (quality: PlaybackQuality): string => {
  switch (quality) {
    case "original":
      return "Native 3× · best on LAN"
    case "1080p":
      return "Crisp 2× Retina · recommended"
    case "720p":
      return "Balanced · lower bandwidth"
    case "540p":
      return "Fastest · slow networks & mobile"
  }
}

export const qualityLabel = (quality: PlaybackQuality): string =>
  quality === "original" ? "Source" : quality

/** Appends `?res=<quality>` for non-Original streams, preserving existing query/hash. */
export const withPlaybackQuality = (url: string, quality: PlaybackQuality): string => {
  if (quality === "original") return url
  const hashIndex = url.indexOf("#")
  const base = hashIndex === -1 ? url : url.slice(0, hashIndex)
  const hash = hashIndex === -1 ? "" : url.slice(hashIndex)
  const separator = base.includes("?") ? "&" : "?"
  return `${base}${separator}res=${encodeURIComponent(quality)}${hash}`
}

/** Compact trigger summary for non-default speed/quality, or null at `1x` + Original. */
export const playbackSettingsSummary = (speed: number, quality: PlaybackQuality): string | null => {
  const parts: Array<string> = []
  if (speed !== 1) parts.push(formatSpeed(speed))
  if (quality !== "original") parts.push(quality)
  return parts.length === 0 ? null : parts.join(" · ")
}

export const PlaybackMenu = <M>(
  h: Html.H<M>,
  options: {
    readonly speed: number
    readonly quality: PlaybackQuality
    /** Qualities this video actually has; defaults to all of them. */
    readonly qualities?: ReadonlyArray<PlaybackQuality> | undefined
    readonly open: boolean
    readonly overlaysEnabled: boolean
    readonly smartBoosting?: boolean
    readonly onToggle: () => M
    readonly onClose: () => M
    readonly onPickSpeed: (speed: number) => M
    readonly onPickQuality: (quality: PlaybackQuality) => M
    readonly onToggleOverlays: () => M
  }
) => {
  const summary = playbackSettingsSummary(options.speed, options.quality)
  return h.div.class("speed-menu-wrap", "playback-menu-wrap").children(
    h.button
      .class("btn", "btn-outline", "speed-btn", summary !== null && "has-summary", options.smartBoosting === true && "is-boosting")
      .attrs({
        type: "button",
        "aria-label": "Playback settings",
        title: "Playback speed & quality",
        "aria-haspopup": "menu",
        "aria-expanded": `${options.open}`
      })
      .on("click", options.onToggle())
      .children(
        Icon(h, "settings", 14),
        summary === null
          ? null
          : h.span.class("playback-settings-summary", "mono").children(summary)
      ),
    options.open
      ? h.div.class("playback-menu-backdrop")
        .attr("aria-hidden", "true")
        .on("click", options.onClose())
      : null,
    options.open
      ? h.div.class("playback-menu-popover").attrs({ role: "menu", "aria-label": "Playback speed options" }).children(
        h.div.class("playback-menu-section").children(
          h.span.class("playback-menu-label").children("Speed"),
          h.div.class("playback-menu-segmented", "is-speed").attrs({ role: "group", "aria-label": "Speed" }).children(
            PLAYBACK_SPEEDS.map((speed) => {
              const active = options.speed === speed
              return h.button
                .key(`speed-${speed}`)
                .class("playback-menu-segment", "is-speed", active && "is-active")
                .attrs({
                  type: "button",
                  role: "menuitemradio",
                  "aria-checked": `${active}`,
                  "aria-label": formatSpeed(speed)
                })
                .on("click", options.onPickSpeed(speed))
                .children(
                  active ? h.span.class("playback-menu-dot").attr("aria-hidden", "true") : null,
                  h.span.class("playback-menu-segment-label", "mono").children(formatSpeed(speed))
                )
            })
          )
        ),
        h.div.class("playback-menu-divider"),
        h.div.class("playback-menu-section").children(
          h.span.class("playback-menu-label").children("Quality"),
          h.div.class("playback-menu-segmented", "is-quality").attrs({ role: "group", "aria-label": "Quality" }).children(
            (options.qualities ?? PLAYBACK_QUALITIES).map((quality) => {
              const active = options.quality === quality
              return h.button
                .key(`quality-${quality}`)
                .class("playback-menu-segment", "is-quality", active && "is-active")
                .attrs({
                  type: "button",
                  role: "menuitemradio",
                  "aria-checked": `${active}`,
                  "aria-label": qualityLabel(quality),
                  title: quality === "original" ? "Original recording quality" : `${quality} copy`
                })
                .on("click", options.onPickQuality(quality))
                .children(
                  active ? h.span.class("playback-menu-dot").attr("aria-hidden", "true") : null,
                  h.span.class("playback-menu-segment-label").children(qualityLabel(quality))
                )
            })
          )
        ),
        h.div.class("playback-menu-divider"),
        h.button
          .class("playback-menu-overlays-toggle", options.overlaysEnabled && "is-on")
          .attrs({
            type: "button",
            role: "switch",
            "aria-checked": `${options.overlaysEnabled}`,
            "aria-label": "Overlays",
            title: `Interaction overlays: ${options.overlaysEnabled ? "On" : "Off"}`
          })
          .on("click", options.onToggleOverlays())
          .children(
            h.span.class("playback-menu-overlays-label").children(
              Icon(h, "layers", 13),
              h.span.children("Overlays")
            ),
            h.span.class("playback-menu-switch").attr("aria-hidden", "true").children(
              h.span.class("playback-menu-switch-thumb")
            )
          )
      )
      : null
  )
}

/** Compact live stream quality selector matching `PlaybackMenu`'s dark-glass popover. */
export const LiveQualityMenu = <M>(
  h: Html.H<M>,
  options: {
    readonly quality: PlaybackQuality
    readonly open: boolean
    readonly placement?: "up" | "down"
    readonly adaptive?: boolean
    readonly activeQuality?: PlaybackQuality | null
    readonly onToggle: () => M
    readonly onClose: () => M
    readonly onPickQuality: (quality: PlaybackQuality) => M
    readonly onToggleAdaptive?: () => M
  }
) => {
  const placement = options.placement ?? "up"
  const adaptive = options.adaptive ?? true
  const steppedDown = adaptive && options.activeQuality != null && options.activeQuality !== options.quality
  const hint = steppedDown
    ? `Auto · currently ${qualityLabel(options.activeQuality!)}`
    : liveQualityHint(options.quality)
  return h.div.class("speed-menu-wrap", "playback-menu-wrap", "live-quality-wrap").children(
    h.button
      .class("live-quality-btn", options.open && "is-open")
      .attrs({
        type: "button",
        "aria-label": `Stream quality: ${qualityLabel(options.quality)}${steppedDown ? ` (auto ${qualityLabel(options.activeQuality!)})` : ""}`,
        title: steppedDown
          ? `Stream quality target ${qualityLabel(options.quality)} (adaptive: ${qualityLabel(options.activeQuality!)})`
          : `Stream quality (${qualityLabel(options.quality)})`,
        "aria-haspopup": "menu",
        "aria-expanded": `${options.open}`
      })
      .on("click", options.onToggle())
      .children(
        Icon(h, "settings", 12),
        h.span.class("mono").children(steppedDown ? `${qualityLabel(options.activeQuality!)} ↑` : qualityLabel(options.quality))
      ),
    options.open
      ? h.div.class("playback-menu-backdrop")
        .attr("aria-hidden", "true")
        .on("click", options.onClose())
      : null,
    options.open
      ? h.div
        .class("playback-menu-popover", "live-quality-popover", placement === "down" ? "is-down" : "is-up")
        .attrs({ role: "menu", "aria-label": "Stream quality options" })
        .children(
          h.div.class("playback-menu-section").children(
            h.div.class("live-quality-head").children(
              h.span.class("playback-menu-label").children("Stream quality"),
              h.span.class("live-quality-hint").children(hint)
            ),
            h.div.class("playback-menu-segmented", "is-quality").attrs({ role: "group", "aria-label": "Stream quality" }).children(
              PLAYBACK_QUALITIES.map((quality) => {
                const active = options.quality === quality
                return h.button
                  .key(`live-quality-${quality}`)
                  .class("playback-menu-segment", "is-quality", active && "is-active")
                  .attrs({
                    type: "button",
                    role: "menuitemradio",
                    "aria-checked": `${active}`,
                    "aria-label": qualityLabel(quality),
                    title: liveQualityHint(quality)
                  })
                  .on("click", options.onPickQuality(quality))
                  .children(
                    active ? h.span.class("playback-menu-dot").attr("aria-hidden", "true") : null,
                    h.span.class("playback-menu-segment-label").children(qualityLabel(quality))
                  )
              })
            )
          ),
          options.onToggleAdaptive
            ? h.div.class("playback-menu-divider")
            : null,
          options.onToggleAdaptive
            ? h.button
              .class("playback-menu-overlays-toggle", adaptive && "is-on")
              .attrs({
                type: "button",
                role: "switch",
                "aria-checked": `${adaptive}`,
                "aria-label": "Adaptive quality",
                title: adaptive
                  ? "Automatically lowers quality on slow links and climbs back up when stable"
                  : "Lock stream to the selected quality"
              })
              .on("click", options.onToggleAdaptive())
              .children(
                h.span.class("playback-menu-overlays-label").children(
                  h.span.children("Adaptive")
                ),
                h.span.class("playback-menu-switch").attr("aria-hidden", "true").children(
                  h.span.class("playback-menu-switch-thumb")
                )
              )
            : null
        )
      : null
  )
}
