/**
 * Pure playback logic (Smart Speed idle-gap skipping, marker clustering, active
 * marker lookup) and the DOM `<video>` mount/controller bridge for the
 * Expo-style Recorded Session Video Player.
 */
import { Effect, Fiber, Queue, Schema, Stream } from "effect"
import { Component, Mount } from "effect/ui"
import type { RecordingMarker } from "../domain.ts"

export const PLAYBACK_SPEEDS = [0.5, 1, 1.5, 2] as const
export type PlaybackSpeed = (typeof PLAYBACK_SPEEDS)[number]

/** Gaps strictly longer than 2s between markers are accelerated by Smart Speed. */
export const SMART_SPEED_GAP_SEC = 2.0
/** Small breathing buffer kept at normal speed around each marker edge. */
export const SMART_SPEED_EDGE_BUFFER_SEC = 0.35
/** Multiplier applied while traversing an idle gap when Smart Speed is enabled. */
export const SMART_SPEED_MULTIPLIER = 4
export const SMART_SPEED_MAX_RATE = 10

/** Minimum gap between consecutive markers treated as Agent thinking time. */
export const THINKING_SPAN_MIN_SEC = 1.0

export interface ThinkingSpan {
  readonly start: number
  readonly end: number
  readonly duration: number
}

export type InstallSpan = ThinkingSpan

const isInstallMarker = (marker: { readonly kind?: string | undefined; readonly label?: string | undefined }): boolean => {
  const kind = marker.kind?.trim().toLowerCase() ?? ""
  if (kind === "install" || kind === "ensure") return true
  return /install/i.test(marker.label ?? "")
}

/** Raw-coordinate pointer actions ("tap 266, 226", "swipe 1,2 -> 3,4") only come from a viewer; agents use @refs/selectors. */
const COORDINATE_ACTION = /^(?:tap|longpress|swipe|scroll|click)\s+-?\d/i

/**
 * Older recordings tagged taps made in the viewer over HTTP as `agent`. When the recording has no agent
 * name, treat those raw-coordinate pointer markers as human so they don't count as agent thinking.
 */
export const reattributeViewerMarkers = <T extends { readonly actor?: string | undefined; readonly label: string }>(
  markers: ReadonlyArray<T>,
  agentName: string | undefined
): ReadonlyArray<T> => {
  const named = agentName !== undefined && agentName.trim() !== "" && agentName.trim().toLowerCase() !== "manual"
  if (named) return markers
  return markers.map((m) => (m.actor === "agent" && COORDINATE_ACTION.test(m.label.trim()) ? { ...m, actor: "human" } : m))
}

/** Computes Agent thinking spans from gaps >= `minGapSec` between consecutive agent markers, excluding Mote execution time (`durationMs`) and app install/ensure steps. */
export const computeThinkingSpans = (
  markers: ReadonlyArray<
    Pick<RecordingMarker, "t"> & {
      readonly actor?: string | undefined
      readonly kind?: string | undefined
      readonly label?: string | undefined
      readonly durationMs?: number | null | undefined
    }
  >,
  minGapSec: number = THINKING_SPAN_MIN_SEC
): ReadonlyArray<ThinkingSpan> => {
  const ordered = markers
    .filter((marker) => marker.actor !== "human" && marker.actor !== "system")
    .filter((marker) => Number.isFinite(marker.t) && marker.t >= 0)
    .toSorted((a, b) => a.t - b.t)
  const spans: Array<ThinkingSpan> = []
  for (let i = 1; i < ordered.length; i++) {
    const prev = ordered[i - 1]!
    const curr = ordered[i]!
    if (isInstallMarker(curr)) continue
    const moteWorkSec =
      typeof curr.durationMs === "number" && Number.isFinite(curr.durationMs) && curr.durationMs > 0
        ? curr.durationMs / 1000
        : 0
    const start = prev.t
    const end = Math.max(start, curr.t - moteWorkSec)
    const duration = end - start
    if (duration >= minGapSec) spans.push({ start, end, duration })
  }
  return spans
}

/** Computes app install spans from the previous marker (or 0) up to each install/ensure marker, clamped to `[0, durationSec]`. */
export const computeInstallSpans = (
  markers: ReadonlyArray<
    Pick<RecordingMarker, "t"> & {
      readonly kind?: string | undefined
      readonly label?: string | undefined
    }
  >,
  durationSec: number
): ReadonlyArray<InstallSpan> => {
  if (!Number.isFinite(durationSec) || durationSec <= 0) return []
  const clamp = (value: number): number => Math.min(durationSec, Math.max(0, value))
  const ordered = markers
    .filter((marker) => Number.isFinite(marker.t) && marker.t >= 0)
    .toSorted((a, b) => a.t - b.t)
  const spans: Array<InstallSpan> = []
  for (let i = 0; i < ordered.length; i++) {
    const marker = ordered[i]!
    if (!isInstallMarker(marker)) continue
    const start = clamp(i === 0 ? 0 : ordered[i - 1]!.t)
    const end = clamp(marker.t)
    const duration = end - start
    if (duration > 0) spans.push({ start, end, duration })
  }
  return spans
}

/** Formats thinking/split durations like `1.8s` or `1m 42s`. */
export const formatThinkingDuration = (seconds: number): string => {
  if (!Number.isFinite(seconds) || seconds <= 0) return "0s"
  if (seconds < 60) {
    const rounded = Math.round(seconds * 10) / 10
    return Number.isInteger(rounded) ? `${rounded}s` : `${rounded.toFixed(1)}s`
  }
  const total = Math.round(seconds)
  const minutes = Math.floor(total / 60)
  const remainder = total % 60
  return remainder === 0 ? `${minutes}m` : `${minutes}m ${remainder}s`
}

export interface IdleGap {
  readonly start: number
  readonly end: number
}

export interface MarkerCluster {
  readonly id: string
  /** Position along the timeline as a 0..100 percentage. */
  readonly pct: number
  /** Span of the cluster on the timeline, as a 0..100 percentage (start of the first event to end of the last). */
  readonly widthPct: number
  /** Representative seek timestamp (first marker in the cluster). */
  readonly t: number
  /** True if any marker in this cluster failed (`ok === false`). */
  readonly hasError: boolean
  /** Indices into the original markers array. */
  readonly indices: ReadonlyArray<number>
  readonly markers: ReadonlyArray<RecordingMarker>
}

/** Matches successful `find` probes that reported zero matches. */
export const isZeroMatchFindProbe = (
  marker: Pick<RecordingMarker, "ok" | "kind" | "label">
): boolean => {
  if (!marker.ok) return false
  const label = marker.label.trim()
  const kind = marker.kind.trim().toLowerCase()
  const isFind = kind === "find" || /^find\b/i.test(label)
  return isFind && /\(\s*0\s+matched\s*\)/i.test(label)
}

export interface MarkerRow {
  readonly _tag: "Marker"
  readonly index: number
  readonly marker: RecordingMarker
}

export interface MissedFindGroupRow {
  readonly _tag: "MissedFindGroup"
  readonly id: string
  readonly indices: ReadonlyArray<number>
  readonly markers: ReadonlyArray<RecordingMarker>
  readonly startT: number
  readonly endT: number
}

export type ActivityMarkerRow = MarkerRow | MissedFindGroupRow

export interface GroupActivityMarkersOptions {
  /** Optional visibility filter (e.g. Failed only); indices remain original. */
  readonly include?: ((marker: RecordingMarker, index: number) => boolean) | undefined
}

/**
 * Collapses runs of consecutive zero-match `find` markers into one summary
 * row, preserving original marker indices for seek/highlight behavior.
 */
export const groupActivityMarkers = (
  markers: ReadonlyArray<RecordingMarker>,
  options?: GroupActivityMarkersOptions
): ReadonlyArray<ActivityMarkerRow> => {
  const rows: Array<ActivityMarkerRow> = []
  let probeIndices: Array<number> = []
  let probeMarkers: Array<RecordingMarker> = []

  const flushProbes = () => {
    if (probeIndices.length === 0) return
    if (probeIndices.length === 1) {
      rows.push({ _tag: "Marker", index: probeIndices[0]!, marker: probeMarkers[0]! })
    } else {
      rows.push({
        _tag: "MissedFindGroup",
        id: `missed-finds-${probeIndices[0]}`,
        indices: probeIndices,
        markers: probeMarkers,
        startT: probeMarkers[0]!.t,
        endT: probeMarkers[probeMarkers.length - 1]!.t
      })
    }
    probeIndices = []
    probeMarkers = []
  }

  markers.forEach((marker, index) => {
    if (options?.include !== undefined && !options.include(marker, index)) return
    if (isZeroMatchFindProbe(marker)) {
      probeIndices.push(index)
      probeMarkers.push(marker)
      return
    }
    flushProbes()
    rows.push({ _tag: "Marker", index, marker })
  })
  flushProbes()
  return rows
}

/** Replaces each collapsed zero-match `find` run with one timeline marker. */
export const collapseMissedFindProbes = (
  markers: ReadonlyArray<RecordingMarker>
): ReadonlyArray<RecordingMarker> =>
  groupActivityMarkers(markers).map((row) => {
    if (row._tag === "Marker") return row.marker
    const count = row.markers.length
    return {
      ...row.markers[0]!,
      label: `${count} find probes (0 matched)`
    }
  })

export type RecordingVideoEvent =
  | { readonly _tag: "metadata"; readonly duration: number }
  | { readonly _tag: "timeupdate"; readonly currentTime: number; readonly duration: number; readonly smartBoosting: boolean }
  | { readonly _tag: "buffer"; readonly buffered: number; readonly duration: number }
  | { readonly _tag: "buffering"; readonly buffering: boolean }
  | { readonly _tag: "play" }
  | { readonly _tag: "pause" }
  | { readonly _tag: "ended"; readonly duration: number }
  | { readonly _tag: "error" }

export interface RecordingVideoHandle {
  play(): void
  pause(): void
  togglePlay(): void
  seek(seconds: number): void
  setRate(rate: number): void
  setSmartSpeed(enabled: boolean): void
}

const handles = new Map<string, RecordingVideoHandle>()

export const registerRecordingVideo = (id: string, handle: RecordingVideoHandle): () => void => {
  handles.set(id, handle)
  return () => {
    if (handles.get(id) === handle) handles.delete(id)
  }
}

export const controlRecordingVideo = (
  id: string,
  action: (handle: RecordingVideoHandle) => void
): boolean => {
  const handle = handles.get(id)
  if (handle === undefined) return false
  action(handle)
  return true
}

/**
 * Finds idle spans longer than `SMART_SPEED_GAP_SEC` between timeline markers
 * (including leading/trailing idle time), trimmed by a small edge buffer so
 * actions remain legible.
 */
export const computeIdleGaps = (
  markers: ReadonlyArray<RecordingMarker>,
  durationSec: number,
  gapThresholdSec: number = SMART_SPEED_GAP_SEC
): ReadonlyArray<IdleGap> => {
  if (!Number.isFinite(durationSec) || durationSec <= 0 || markers.length === 0) return []
  const sorted = markers.map((m) => m.t).filter((t) => Number.isFinite(t) && t >= 0).toSorted((a, b) => a - b)
  if (sorted.length === 0) return []
  const gaps: IdleGap[] = []
  const pushIfLong = (from: number, to: number, trimStart: boolean, trimEnd: boolean) => {
    const rawSpan = to - from
    if (rawSpan <= gapThresholdSec) return
    const start = trimStart ? from + SMART_SPEED_EDGE_BUFFER_SEC : from
    const end = trimEnd ? to - SMART_SPEED_EDGE_BUFFER_SEC : to
    if (end - start > 0.25) gaps.push({ start, end })
  }
  pushIfLong(0, sorted[0]!, false, true)
  for (let i = 0; i < sorted.length - 1; i++) {
    pushIfLong(sorted[i]!, sorted[i + 1]!, true, true)
  }
  pushIfLong(sorted[sorted.length - 1]!, durationSec, true, false)
  return gaps
}

/** Returns whether `currentTime` is currently inside a Smart Speed idle gap. */
export const isInIdleGap = (currentTime: number, gaps: ReadonlyArray<IdleGap>): boolean =>
  gaps.some((gap) => currentTime >= gap.start && currentTime < gap.end)

/** Computes the effective video playbackRate given base rate, Smart Speed, and idle gaps. */
export const effectivePlaybackRate = (
  currentTime: number,
  baseRate: number,
  smartSpeed: boolean,
  gaps: ReadonlyArray<IdleGap>
): { readonly rate: number; readonly boosting: boolean } => {
  const safeBase = Number.isFinite(baseRate) && baseRate > 0 ? baseRate : 1
  if (!smartSpeed || !isInIdleGap(currentTime, gaps)) {
    return { rate: safeBase, boosting: false }
  }
  const boosted = Math.min(SMART_SPEED_MAX_RATE, Math.max(safeBase * SMART_SPEED_MULTIPLIER, 4))
  return { rate: boosted, boosting: boosted > safeBase }
}

/** How long an event ran, in seconds (0 for instant events). */
const markerDurationSec = (marker: RecordingMarker): number =>
  typeof marker.durationMs === "number" && Number.isFinite(marker.durationMs) ? Math.max(0, marker.durationMs) / 1000 : 0

/**
 * Groups markers whose timeline positions fall within `thresholdPct` percent
 * of each other into single clickable scrubber cluster pills.
 */
export const clusterMarkers = (
  markers: ReadonlyArray<RecordingMarker>,
  durationSec: number,
  thresholdPct = 2.4
): ReadonlyArray<MarkerCluster> => {
  if (markers.length === 0) return []
  const safeDuration = Number.isFinite(durationSec) && durationSec > 0
    ? durationSec
    : Math.max(1, ...markers.map((m) => m.t))
  const indexed = markers
    .map((marker, index) => ({
      marker,
      index,
      pct: Math.min(100, Math.max(0, (marker.t / safeDuration) * 100)),
      endPct: Math.min(100, Math.max(0, ((marker.t + markerDurationSec(marker)) / safeDuration) * 100))
    }))
    .toSorted((a, b) => a.marker.t - b.marker.t || a.index - b.index)

  const clusters: MarkerCluster[] = []
  for (const item of indexed) {
    const prev = clusters.at(-1)
    if (prev !== undefined && Math.abs(item.pct - prev.pct) <= thresholdPct) {
      const nextMarkers = [...prev.markers, item.marker]
      const nextIndices = [...prev.indices, item.index]
      clusters[clusters.length - 1] = {
        ...prev,
        hasError: prev.hasError || !item.marker.ok,
        widthPct: Math.max(prev.widthPct, item.endPct - prev.pct),
        indices: nextIndices,
        markers: nextMarkers
      }
    } else {
      clusters.push({
        id: `cluster-${item.index}`,
        pct: item.pct,
        widthPct: Math.max(0, item.endPct - item.pct),
        t: item.marker.t,
        hasError: !item.marker.ok,
        indices: [item.index],
        markers: [item.marker]
      })
    }
  }
  return clusters
}

/**
 * Returns the index of the currently active marker (the latest marker at or
 * just before `currentTime`), or `-1` before the first marker.
 */
export const activeMarkerIndex = (
  markers: ReadonlyArray<RecordingMarker>,
  currentTime: number
): number => {
  let active = -1
  let bestT = -Infinity
  for (let i = 0; i < markers.length; i++) {
    const t = markers[i]!.t
    if (t <= currentTime + 0.05 && t >= bestT) {
      bestT = t
      active = i
    }
  }
  return active
}

/** Formats a speed value like `0.25x`, `1x`, `1.5x`, `10x`. */
export const formatSpeed = (speed: number): string =>
  `${Number.isInteger(speed) ? speed : Number(speed.toFixed(2))}x`

const MarkerArg = Schema.Struct({
  t: Schema.Number,
  kind: Schema.String,
  label: Schema.String,
  ok: Schema.Boolean,
  error: Schema.optional(Schema.String)
})

/**
 * Mounts onto a `<video>` element to wire playback events, initial `?t=` seek,
 * imperative play/pause/seek/rate commands, and Smart Speed idle-gap skipping.
 */
export const AttachRecordingVideo = Mount.makeStream(
  "AttachRecordingVideo",
  {
    args: {
      recordingId: Schema.String,
      src: Schema.String,
      initialTime: Schema.NullOr(Schema.Number),
      durationSec: Schema.Number,
      speed: Schema.Number,
      smartSpeed: Schema.Boolean,
      markers: Schema.Array(MarkerArg)
    }
  },
  (video: HTMLVideoElement, initialArgs, changes) =>
    Stream.callback<RecordingVideoEvent>((queue) =>
      Effect.acquireRelease(
        Effect.sync(() => {
          let baseRate = initialArgs.speed
          let smartSpeed = initialArgs.smartSpeed
          let durationHint = initialArgs.durationSec
          let gaps = computeIdleGaps(initialArgs.markers, durationHint)
          let initialSeekDone = false
          const pendingInitialTime = initialArgs.initialTime
          let activeSrc = initialArgs.src
          let lastKnownTime =
            pendingInitialTime !== null && Number.isFinite(pendingInitialTime) && pendingInitialTime > 0
              ? pendingInitialTime
              : 0
          let desiredPlaying = video.paused === false && !video.ended
          let autoplayAttempted = false
          let restoreOnMetadata: { readonly time: number; readonly play: boolean } | null = null

          const resolvedDuration = () =>
            Number.isFinite(video.duration) && video.duration > 0 ? video.duration : durationHint

          const syncRate = (): boolean => {
            const { rate, boosting } = effectivePlaybackRate(video.currentTime || 0, baseRate, smartSpeed, gaps)
            if (Math.abs(video.playbackRate - rate) > 0.01) {
              try {
                video.playbackRate = rate
              } catch {
                // Ignore browser rate clamping errors.
              }
            }
            return boosting
          }

          const seekVideo = (seconds: number): number => {
            const dur = resolvedDuration()
            const clamped = dur > 0 ? Math.min(dur, Math.max(0, seconds)) : Math.max(0, seconds)
            try {
              video.currentTime = clamped
            } catch {
              // Ignore seek before metadata ready in tests.
            }
            lastKnownTime = clamped
            return clamped
          }

          const applyInitialSeek = () => {
            if (initialSeekDone || pendingInitialTime === null || !Number.isFinite(pendingInitialTime)) return
            initialSeekDone = true
            seekVideo(pendingInitialTime)
          }

          const applyPendingRestore = (): boolean => {
            if (restoreOnMetadata === null) return false
            const restore = restoreOnMetadata
            restoreOnMetadata = null
            initialSeekDone = true
            seekVideo(restore.time)
            if (restore.play) {
              syncRate()
              void video.play?.()
            } else if (video.paused === false) {
              video.pause?.()
            }
            return true
          }

          const bufferedEnd = (): number => {
            const ranges = video.buffered
            if (ranges === undefined || ranges === null || ranges.length === 0) return 0
            let end = 0
            for (let i = 0; i < ranges.length; i++) {
              const value = ranges.end(i)
              if (Number.isFinite(value) && value > end) end = value
            }
            return end
          }

          const emitBuffer = () => {
            Queue.offerUnsafe(queue, {
              _tag: "buffer",
              buffered: bufferedEnd(),
              duration: resolvedDuration()
            })
          }

          const onLoadedMetadata = () => {
            durationHint = resolvedDuration()
            gaps = computeIdleGaps(initialArgs.markers, durationHint)
            if (!applyPendingRestore()) applyInitialSeek()
            syncRate()
            Queue.offerUnsafe(queue, { _tag: "metadata", duration: durationHint })
            emitBuffer()
            tryAutoplay()
          }

          // Muted inline autoplay on initial load (shared /r/ links included).
          // Set properties, not just attributes: Chrome/Safari only allow
          // unattended playback when the element is actually muted + inline.
          video.muted = true
          video.defaultMuted = true
          video.playsInline = true
          video.autoplay = true
          const tryAutoplay = () => {
            if (autoplayAttempted || video.paused === false) return
            autoplayAttempted = true
            const result = video.play?.()
            result?.catch?.(() => {
              autoplayAttempted = false
            })
          }
          const onReadyForAutoplay = () => tryAutoplay()

          const onProgress = () => emitBuffer()
          const onBuffering = (buffering: boolean) => () =>
            Queue.offerUnsafe(queue, { _tag: "buffering", buffering })

          const onTimeUpdate = () => {
            if (restoreOnMetadata !== null) return
            const currentTime = video.currentTime || 0
            if (Number.isFinite(currentTime)) lastKnownTime = currentTime
            const boosting = syncRate()
            Queue.offerUnsafe(queue, {
              _tag: "timeupdate",
              currentTime,
              duration: resolvedDuration(),
              smartBoosting: boosting
            })
          }

          const onPlay = () => {
            desiredPlaying = true
            syncRate()
            Queue.offerUnsafe(queue, { _tag: "play" })
          }

          const onPause = () => {
            if (restoreOnMetadata !== null) return
            desiredPlaying = false
            Queue.offerUnsafe(queue, { _tag: "pause" })
            Queue.offerUnsafe(queue, { _tag: "buffering", buffering: false })
          }

          const onEnded = () => {
            desiredPlaying = false
            Queue.offerUnsafe(queue, { _tag: "ended", duration: resolvedDuration() })
            Queue.offerUnsafe(queue, { _tag: "buffering", buffering: false })
          }

          const onError = () => {
            if (restoreOnMetadata === null) {
              const currentTime = video.currentTime || 0
              if (Number.isFinite(currentTime) && currentTime > 0) lastKnownTime = currentTime
            }
            Queue.offerUnsafe(queue, { _tag: "error" })
          }

          const onLoadStart = onBuffering(true)
          const onWaiting = onBuffering(true)
          const onStalled = onBuffering(true)
          const onPlaying = onBuffering(false)
          const onCanPlay = onBuffering(false)
          const onCanPlayThrough = onBuffering(false)
          const onSeeked = onBuffering(false)

          video.addEventListener("loadedmetadata", onLoadedMetadata)
          video.addEventListener("loadeddata", onReadyForAutoplay)
          video.addEventListener("canplay", onReadyForAutoplay)
          if (video.readyState >= 2) tryAutoplay()
          video.addEventListener("timeupdate", onTimeUpdate)
          video.addEventListener("progress", onProgress)
          video.addEventListener("loadstart", onLoadStart)
          video.addEventListener("waiting", onWaiting)
          video.addEventListener("stalled", onStalled)
          video.addEventListener("playing", onPlaying)
          video.addEventListener("canplay", onCanPlay)
          video.addEventListener("canplaythrough", onCanPlayThrough)
          video.addEventListener("seeked", onSeeked)
          video.addEventListener("play", onPlay)
          video.addEventListener("pause", onPause)
          video.addEventListener("ended", onEnded)
          video.addEventListener("error", onError)
          if (video.readyState >= 1) onLoadedMetadata()
          else if (video.error !== null && video.error !== undefined) onError()

          const unregister = registerRecordingVideo(initialArgs.recordingId, {
            play: () => {
              desiredPlaying = true
              if (restoreOnMetadata !== null) restoreOnMetadata = { ...restoreOnMetadata, play: true }
              syncRate()
              void video.play?.()
            },
            pause: () => {
              desiredPlaying = false
              if (restoreOnMetadata !== null) restoreOnMetadata = { ...restoreOnMetadata, play: false }
              video.pause?.()
            },
            togglePlay: () => {
              if (video.paused) {
                desiredPlaying = true
                if (restoreOnMetadata !== null) restoreOnMetadata = { ...restoreOnMetadata, play: true }
                syncRate()
                void video.play?.()
              } else {
                desiredPlaying = false
                if (restoreOnMetadata !== null) restoreOnMetadata = { ...restoreOnMetadata, play: false }
                video.pause?.()
              }
            },
            seek: (seconds) => {
              const clamped = seekVideo(seconds)
              if (restoreOnMetadata !== null) restoreOnMetadata = { ...restoreOnMetadata, time: clamped }
              const boosting = syncRate()
              Queue.offerUnsafe(queue, {
                _tag: "timeupdate",
                currentTime: clamped,
                duration: resolvedDuration(),
                smartBoosting: boosting
              })
            },
            setRate: (rate) => {
              baseRate = rate
              syncRate()
            },
            setSmartSpeed: (enabled) => {
              smartSpeed = enabled
              syncRate()
            }
          })

          // Watch arg updates (speed / smartSpeed / markers / src) without remounting the video element.
          const fiber = Effect.runFork(
            changes.pipe(
              Stream.runForEach((next) =>
                Effect.sync(() => {
                  if (next.src !== activeSrc) {
                    const pending = restoreOnMetadata
                    const currentTime = video.currentTime || 0
                    const time = pending !== null
                      ? pending.time
                      : (Number.isFinite(currentTime) && currentTime > 0 ? currentTime : lastKnownTime)
                    const play = pending !== null ? pending.play : desiredPlaying
                    activeSrc = next.src
                    restoreOnMetadata = { time, play }
                    initialSeekDone = true
                  }
                  baseRate = next.speed
                  smartSpeed = next.smartSpeed
                  if (next.durationSec > 0) durationHint = Math.max(durationHint, next.durationSec)
                  gaps = computeIdleGaps(next.markers, resolvedDuration())
                  syncRate()
                })
              )
            )
          )

          return {
            cleanup: () => {
              unregister()
              Effect.runFork(Fiber.interrupt(fiber))
              video.removeEventListener("loadedmetadata", onLoadedMetadata)
              video.removeEventListener("loadeddata", onReadyForAutoplay)
              video.removeEventListener("canplay", onReadyForAutoplay)
              video.removeEventListener("timeupdate", onTimeUpdate)
              video.removeEventListener("progress", onProgress)
              video.removeEventListener("loadstart", onLoadStart)
              video.removeEventListener("waiting", onWaiting)
              video.removeEventListener("stalled", onStalled)
              video.removeEventListener("playing", onPlaying)
              video.removeEventListener("canplay", onCanPlay)
              video.removeEventListener("canplaythrough", onCanPlayThrough)
              video.removeEventListener("seeked", onSeeked)
              video.removeEventListener("play", onPlay)
              video.removeEventListener("pause", onPause)
              video.removeEventListener("ended", onEnded)
              video.removeEventListener("error", onError)
            }
          }
        }),
        ({ cleanup }) => Effect.sync(cleanup)
      )
    )
)

export type RecordingScrubberEvent =
  | { readonly _tag: "start"; readonly seconds: number }
  | { readonly _tag: "move"; readonly seconds: number }
  | { readonly _tag: "end" }

export interface RafThrottle<T> {
  schedule(value: T): void
  flush(): void
  cancel(): void
}

/**
 * Coalesces rapid updates (e.g. 120Hz/240Hz pointermove scrubbing) to at most
 * one invocation per animation frame, always using the most recent value.
 */
export const createRafThrottle = <T>(
  fn: (value: T) => void,
  options?: {
    readonly requestAnimationFrameFn?: ((cb: () => void) => number) | null | undefined
    readonly cancelAnimationFrameFn?: ((id: number) => void) | null | undefined
  }
): RafThrottle<T> => {
  const rafFn = options?.requestAnimationFrameFn === null
    ? undefined
    : (options?.requestAnimationFrameFn ??
      (typeof requestAnimationFrame === "function" ? (cb: () => void) => requestAnimationFrame(cb) : undefined))
  const cancelRafFn = options?.cancelAnimationFrameFn === null
    ? undefined
    : (options?.cancelAnimationFrameFn ??
      (typeof cancelAnimationFrame === "function" ? (id: number) => cancelAnimationFrame(id) : undefined))

  let hasPending = false
  let pendingValue: T | undefined
  let scheduledId: number | ReturnType<typeof setTimeout> | null = null
  let scheduledWithRaf = false

  const clearScheduled = (): void => {
    if (scheduledId === null) return
    if (scheduledWithRaf && cancelRafFn) {
      cancelRafFn(scheduledId as number)
    } else {
      clearTimeout(scheduledId as ReturnType<typeof setTimeout>)
    }
    scheduledId = null
    scheduledWithRaf = false
  }

  const run = (): void => {
    scheduledId = null
    scheduledWithRaf = false
    if (!hasPending) return
    const value = pendingValue as T
    hasPending = false
    pendingValue = undefined
    fn(value)
  }

  return {
    schedule: (value) => {
      pendingValue = value
      hasPending = true
      if (scheduledId !== null) return
      if (rafFn) {
        scheduledWithRaf = true
        scheduledId = rafFn(run)
      } else {
        scheduledWithRaf = false
        scheduledId = setTimeout(run, 16)
      }
    },
    flush: () => {
      clearScheduled()
      run()
    },
    cancel: () => {
      clearScheduled()
      hasPending = false
      pendingValue = undefined
    }
  }
}

/**
 * Mounts onto the scrubber track element to handle pointer scrubbing with:
 * - Single bounding-box measurement on `pointerdown` (zero layout reads during drag)
 * - `requestAnimationFrame`-throttled seeks during `pointermove`
 * - Exact final flush on `pointerup` / `pointercancel`
 */
export const AttachRecordingScrubber = Mount.makeStream(
  "AttachRecordingScrubber",
  {
    args: {
      recordingId: Schema.String,
      duration: Schema.Number
    }
  },
  (el: HTMLElement, initialArgs, changes) =>
    Stream.callback<RecordingScrubberEvent>((queue) =>
      Effect.acquireRelease(
        Effect.sync(() => {
          let recordingId = initialArgs.recordingId
          let duration = initialArgs.duration
          let dragging = false
          let box: { readonly left: number; readonly width: number } | null = null
          let pendingPreviewSec: number | null = null

          const previewEl = el.querySelector<HTMLElement>(".scrubber-preview")
          const previewVideo = el.querySelector<HTMLVideoElement>(".scrubber-preview-video")
          const previewTimeEl = el.querySelector<HTMLElement>(".scrubber-preview-time")

          const formatPreviewClock = (seconds: number): string => {
            const safe = Number.isFinite(seconds) && seconds > 0 ? Math.floor(seconds) : 0
            const mins = Math.floor(safe / 60)
            const secs = safe % 60
            return `${mins}:${secs < 10 ? "0" : ""}${secs}`
          }

          const seekPreviewVideo = (seconds: number) => {
            if (previewVideo === null || !Number.isFinite(seconds)) return
            const target = Math.max(0, Math.min(duration > 0 ? duration : seconds, seconds))
            if (previewVideo.readyState < 1 || previewVideo.seeking) {
              pendingPreviewSec = target
              return
            }
            if (Math.abs((previewVideo.currentTime || 0) - target) < 0.08) return
            pendingPreviewSec = null
            try {
              previewVideo.currentTime = target
            } catch {
              // Ignore seek errors before metadata is ready.
            }
          }

          const flushPendingPreview = () => {
            if (pendingPreviewSec === null) return
            const next = pendingPreviewSec
            pendingPreviewSec = null
            seekPreviewVideo(next)
          }

          const showPreview = (clientX: number, rect: { readonly left: number; readonly width: number }) => {
            if (previewEl === null || rect.width <= 0 || !Number.isFinite(duration) || duration <= 0) return
            const ratio = Math.min(1, Math.max(0, (clientX - rect.left) / rect.width))
            const seconds = ratio * duration
            previewEl.dataset.visible = "true"
            previewEl.style.left = `clamp(44px, ${(ratio * 100).toFixed(2)}%, calc(100% - 44px))`
            if (previewTimeEl !== null) previewTimeEl.textContent = formatPreviewClock(seconds)
            seekPreviewVideo(seconds)
          }

          const hidePreview = () => {
            if (previewEl !== null) previewEl.dataset.visible = "false"
            pendingPreviewSec = null
          }

          const computeSeconds = (clientX: number): number => {
            if (box === null || box.width <= 0 || !Number.isFinite(duration) || duration <= 0) return 0
            const ratio = Math.min(1, Math.max(0, (clientX - box.left) / box.width))
            return ratio * duration
          }

          const throttle = createRafThrottle<number>((seconds) => {
            controlRecordingVideo(recordingId, (handle) => handle.seek(seconds))
            Queue.offerUnsafe(queue, { _tag: "move", seconds })
          })

          const onPointerDown = (event: PointerEvent) => {
            event.preventDefault()
            try {
              el.setPointerCapture?.(event.pointerId)
            } catch {
              // Ignore in minimal DOM environments.
            }
            const rect = el.getBoundingClientRect()
            if (rect.width <= 0) return
            dragging = true
            box = { left: rect.left, width: rect.width }
            throttle.cancel()
            const seconds = computeSeconds(event.clientX)
            showPreview(event.clientX, box)
            controlRecordingVideo(recordingId, (handle) => handle.seek(seconds))
            Queue.offerUnsafe(queue, { _tag: "start", seconds })
          }

          const onPointerMove = (event: PointerEvent) => {
            if (dragging && box !== null) {
              showPreview(event.clientX, box)
              throttle.schedule(computeSeconds(event.clientX))
              return
            }
            if (event.pointerType === "touch") return
            const rect = el.getBoundingClientRect()
            if (rect.width > 0) showPreview(event.clientX, rect)
          }

          const onPointerLeave = () => {
            if (!dragging) hidePreview()
          }

          const endDrag = (event: PointerEvent) => {
            if (!dragging) return
            dragging = false
            throttle.flush()
            box = null
            if (event.pointerType === "touch") hidePreview()
            try {
              if (el.hasPointerCapture?.(event.pointerId)) {
                el.releasePointerCapture?.(event.pointerId)
              }
            } catch {
              // Ignore in minimal DOM environments.
            }
            Queue.offerUnsafe(queue, { _tag: "end" })
          }

          el.addEventListener("pointerdown", onPointerDown)
          el.addEventListener("pointermove", onPointerMove)
          el.addEventListener("pointerleave", onPointerLeave)
          el.addEventListener("pointerup", endDrag)
          el.addEventListener("pointercancel", endDrag)
          previewVideo?.addEventListener("seeked", flushPendingPreview)
          previewVideo?.addEventListener("loadedmetadata", flushPendingPreview)

          const fiber = Effect.runFork(
            changes.pipe(
              Stream.runForEach((next) =>
                Effect.sync(() => {
                  recordingId = next.recordingId
                  duration = next.duration
                })
              )
            )
          )

          return {
            cleanup: () => {
              dragging = false
              box = null
              pendingPreviewSec = null
              throttle.cancel()
              Effect.runFork(Fiber.interrupt(fiber))
              el.removeEventListener("pointerdown", onPointerDown)
              el.removeEventListener("pointermove", onPointerMove)
              el.removeEventListener("pointerleave", onPointerLeave)
              el.removeEventListener("pointerup", endDrag)
              el.removeEventListener("pointercancel", endDrag)
              previewVideo?.removeEventListener("seeked", flushPendingPreview)
              previewVideo?.removeEventListener("loadedmetadata", flushPendingPreview)
            }
          }
        }),
        ({ cleanup }) => Effect.sync(cleanup)
      )
    )
)

/** Keeps the active marker visible by scrolling only the Activity list container. */
export const AutoScrollMarker = Mount.make(
  "AutoScrollMarker",
  { args: { active: Schema.Boolean, playing: Schema.Boolean } },
  (el: HTMLLIElement, _args, changes) =>
    changes.pipe(
      Stream.runForEach(({ active, playing }) =>
        Effect.sync(() => {
          if (!active || !playing) return
          const listEl = el.closest<HTMLElement>(".player-marker-list")
          if (listEl === null || listEl.scrollHeight <= listEl.clientHeight) return
          const listRect = listEl.getBoundingClientRect()
          const itemRect = el.getBoundingClientRect()
          if (listRect.height <= 0 || itemRect.height <= 0) {
            const top = el.offsetTop
            const bottom = top + el.offsetHeight
            if (top < listEl.scrollTop) listEl.scrollTop = top
            else if (bottom > listEl.scrollTop + listEl.clientHeight) {
              listEl.scrollTop = bottom - listEl.clientHeight
            }
            return
          }
          if (itemRect.top < listRect.top) {
            listEl.scrollTop -= listRect.top - itemRect.top
          } else if (itemRect.bottom > listRect.bottom) {
            listEl.scrollTop += itemRect.bottom - listRect.bottom
          }
        })
      ),
      Effect.as(Component.noop)
    )
)
