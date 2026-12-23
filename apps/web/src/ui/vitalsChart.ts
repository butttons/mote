/** Live CPU / memory graphs for a session's simulator (Performance tab). */
import type { Html } from "effect/ui/html"
import type { VitalsSample } from "../domain.ts"

/** Cores assumed when showing an app's CPU as a share of the whole phone. */
const IPHONE_CORES = 6
const W = 240
const H = 64

/** SVG line + area paths for `samples` over the time window [t0, t1], scaled to `max`; `null` until there are two points. */
export const sparkline = (
  samples: ReadonlyArray<VitalsSample>,
  pick: (s: VitalsSample) => number,
  max: number,
  t0: number,
  t1: number
): { readonly line: string; readonly area: string } | null => {
  if (samples.length < 2 || max <= 0 || t1 <= t0) return null
  const x = (t: number) => Math.min(W, Math.max(0, ((t - t0) / (t1 - t0)) * W))
  const points = samples.map((s) => `${x(s.t).toFixed(1)},${(H - 2 - (Math.min(pick(s), max) / max) * (H - 4)).toFixed(1)}`)
  const line = `M${points.join(" L")}`
  const first = x(samples[0]!.t).toFixed(1)
  const last = x(samples[samples.length - 1]!.t).toFixed(1)
  return { line, area: `${line} L${last},${H} L${first},${H} Z` }
}

/** The reading in effect at `ms` (the latest sample at or before it; the first one before any). */
export const sampleAt = (samples: ReadonlyArray<VitalsSample>, ms: number): VitalsSample => {
  let found = samples[0]!
  for (const s of samples) {
    if (s.t <= ms) found = s
    else break
  }
  return found
}

/** "Home screen" for SpringBoard, otherwise the app's bundle id. */
export const vitalsAppLabel = (app: string | undefined): string | null =>
  app === undefined || app === "" ? null : app === "SpringBoard" ? "the home screen" : app

export const formatMemory = (bytes: number): string =>
  bytes >= 1024 ** 3 ? `${(bytes / 1024 ** 3).toFixed(1)} GB` : `${Math.round(bytes / 1024 ** 2)} MB`

/** Round the chart ceiling up so the line doesn't hug the top as the peak moves. */
export const niceMax = (peak: number, floor: number): number => {
  const target = Math.max(peak * 1.15, floor)
  const magnitude = 10 ** Math.floor(Math.log10(target))
  return Math.ceil(target / magnitude) * magnitude
}

const Chart = <M>(
  h: Html.H<M>,
  o: {
    readonly title: string
    readonly current: string
    readonly path: { readonly line: string; readonly area: string } | null
    readonly maxLabel: string
    /** 0..1 position of the video playhead along the time axis; draws a marker when set. */
    readonly playhead?: number | null
  }
) => {
  const playX = o.playhead != null ? Math.min(1, Math.max(0, o.playhead)) * W : null
  return h.div.class("vitals-chart").children(
    h.div.class("vitals-chart-head").children(
      h.span.class("vitals-chart-title").children(o.title),
      h.span.class("vitals-chart-value", "mono").attr("aria-live", "off").children(o.current)
    ),
    h.div.class("vitals-chart-plot").children(
      h.svg.class("vitals-chart-svg")
        .attrs({ viewBox: `0 0 ${W} ${H}`, preserveAspectRatio: "none", role: "img", "aria-label": `${o.title} over time` })
        .children(
          o.path === null ? null : h.path.class("vitals-area").attr("d", o.path.area),
          o.path === null ? null : h.path.class("vitals-line").attr("d", o.path.line),
          playX === null ? null : h.line.class("vitals-playhead").attrs({ x1: `${playX}`, x2: `${playX}`, y1: "0", y2: `${H}` })
        ),
      h.span.class("vitals-chart-max", "mono").children(o.maxLabel)
    )
  )
}

/**
 * Two stacked graphs of the iPhone app's CPU and memory. For a recording pass `durationMs` and
 * `playheadMs`: the time axis then spans the whole video and the marker follows the scrubber.
 */
export const VitalsPanel = <M>(
  h: Html.H<M>,
  samples: ReadonlyArray<VitalsSample> | null,
  ended: boolean,
  playheadMs?: number,
  durationMs?: number
) => {
  if (samples === null) {
    return h.div.class("vitals").children(
      h.div.class("vitals-chart", "skeleton-block").attr("aria-busy", "true").attr("aria-label", "Loading performance"),
      h.div.class("vitals-chart", "skeleton-block").attr("aria-busy", "true")
    )
  }
  if (samples.length === 0) {
    return h.div.class("vitals").children(
      h.p.class("connect-body").children(
        ended
          ? "No performance data was captured for this session."
          : "Waiting for the first reading… The host may not support performance graphs."
      )
    )
  }
  const recorded = durationMs !== undefined && durationMs > 0
  const t0 = recorded ? 0 : samples[0]!.t
  const t1 = recorded ? durationMs : Math.max(samples[samples.length - 1]!.t, t0 + 1)
  const playhead = playheadMs === undefined || !recorded ? null : (playheadMs - t0) / (t1 - t0)
  const shown = playheadMs === undefined ? samples[samples.length - 1]! : sampleAt(samples, playheadMs)
  // Per-app readings are in "cores busy" (100 = one core); show them as a share of an iPhone's six cores
  // so the graph reads like a 0-100% load instead of "415%".
  const perApp = samples.some((s) => s.app !== undefined)
  const cpuOf = (s: VitalsSample): number => Math.min(100, perApp ? s.cpu / IPHONE_CORES : s.cpu)
  const cpuMax = perApp ? 100 : niceMax(Math.max(...samples.map((s) => s.cpu)), 100)
  const memMax = niceMax(Math.max(...samples.map((s) => s.memBytes)), 512 * 1024 ** 2)
  const app = vitalsAppLabel(shown.app)
  const what = app === null ? "The simulator process" : `The iPhone app on screen (${app})`
  return h.div.class("vitals").children(
    Chart(h, {
      title: "App CPU",
      current: `${Math.round(perApp ? cpuOf(shown) : shown.cpu)}%`,
      path: sparkline(samples, cpuOf, cpuMax, t0, t1),
      maxLabel: `${cpuMax}%`,
      playhead
    }),
    Chart(h, {
      title: "App memory",
      current: formatMemory(shown.memBytes),
      path: sparkline(samples, (s) => s.memBytes, memMax, t0, t1),
      maxLabel: formatMemory(memMax),
      playhead
    }),
    h.p.class("vitals-note").children(
      perApp
        ? `${what}${playhead === null ? ", sampled every 2 seconds" : "; readings follow the video playhead"}. CPU is the share of an iPhone's processor the app is using (approximate).`
        : `${what}${playhead === null ? ", sampled every 2 seconds" : "; readings follow the video playhead"}. 100% is one CPU core.`
    )
  )
}
