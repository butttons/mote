import { assert, describe, it } from "@effect/vitest"
import {
  activeMarkerIndex,
  clusterMarkers,
  collapseMissedFindProbes,
  computeIdleGaps,
  computeInstallSpans,
  computeThinkingSpans,
  createRafThrottle,
  effectivePlaybackRate,
  formatSpeed,
  formatThinkingDuration,
  groupActivityMarkers,
  isZeroMatchFindProbe,
  PLAYBACK_SPEEDS
} from "../src/api/recordingPlayer.ts"
import type { RecordingMarker } from "../src/domain.ts"
import {
  buildTimestampLink,
  markerVideoTimeScale,
  scaleMarkersForVideo
} from "../src/pages/RecordingPlayerPage.ts"
import { formatDurationClock, formatTenthsClock } from "../src/ui/parts.ts"

const markers: ReadonlyArray<RecordingMarker> = [
  { t: 1.0, kind: "open", label: "open com.example.app", ok: true },
  { t: 2.2, kind: "tap", label: "tap @e4", ok: true },
  { t: 12.5, kind: "fill", label: "fill @e8 email", ok: true },
  { t: 13.0, kind: "tap", label: "tap Submit", ok: false, error: "Element timed out" },
  { t: 25.0, kind: "screenshot", label: "screenshot", ok: true }
]

describe("recordingPlayer pure helpers", () => {
  it("computes idle gaps longer than 2s and boosts playback rate only inside gaps when Smart Speed is on", () => {
    const gaps = computeIdleGaps(markers, 30)
    // Gap between 2.2 and 12.5, between 13.0 and 25.0, and trailing 25.0..30.0
    assert.strictEqual(gaps.length, 3)
    assert.isAbove(gaps[0]!.start, 2.2)
    assert.isBelow(gaps[0]!.end, 12.5)

    // Inside the idle gap (t = 7.0) with Smart Speed ON -> boosted
    const boosted = effectivePlaybackRate(7.0, 1, true, gaps)
    assert.isTrue(boosted.boosting)
    assert.strictEqual(boosted.rate, 4)

    // Near an active marker (t = 12.5) -> base rate
    const normal = effectivePlaybackRate(12.5, 1, true, gaps)
    assert.isFalse(normal.boosting)
    assert.strictEqual(normal.rate, 1)

    // Smart Speed OFF -> always base rate
    const off = effectivePlaybackRate(7.0, 1.5, false, gaps)
    assert.isFalse(off.boosting)
    assert.strictEqual(off.rate, 1.5)
  })

  it("computes thinking spans from gaps >= 1s between consecutive markers", () => {
    const spans = computeThinkingSpans(markers)
    assert.deepStrictEqual(
      spans.map((span) => ({ start: span.start, end: span.end, duration: Number(span.duration.toFixed(2)) })),
      [
        { start: 1.0, end: 2.2, duration: 1.2 },
        { start: 2.2, end: 12.5, duration: 10.3 },
        { start: 13.0, end: 25.0, duration: 12.0 }
      ]
    )
    assert.strictEqual(computeThinkingSpans([{ t: 1 }, { t: 1.9 }]).length, 0)
    assert.deepStrictEqual(
      computeThinkingSpans([{ t: 5 }, { t: 2 }, { t: 4 }]).map((span) => ({ start: span.start, end: span.end })),
      [{ start: 2, end: 4 }, { start: 4, end: 5 }]
    )
    assert.strictEqual(formatThinkingDuration(0), "0s")
    assert.strictEqual(formatThinkingDuration(1.8), "1.8s")
    assert.strictEqual(formatThinkingDuration(102), "1m 42s")
    assert.strictEqual(formatThinkingDuration(60), "1m")
  })

  it("computes install spans from the previous marker and excludes them from thinking spans", () => {
    const installMarkers: ReadonlyArray<RecordingMarker> = [
      { t: 1.0, kind: "open", label: "open com.example.app", ok: true },
      { t: 5.5, kind: "install", label: "installed com.example.app", ok: true },
      { t: 8.0, kind: "open", label: "install Demo", ok: true },
      { t: 10.0, kind: "tap", label: "tap @e1 Start", ok: true }
    ]
    assert.deepStrictEqual(
      computeInstallSpans(installMarkers, 20).map((span) => ({ start: span.start, end: span.end, duration: span.duration })),
      [
        { start: 1.0, end: 5.5, duration: 4.5 },
        { start: 5.5, end: 8.0, duration: 2.5 }
      ]
    )
    assert.deepStrictEqual(
      computeInstallSpans(
        [
          { t: 2.5, kind: "ensure", label: "ensure app" },
          { t: 9, kind: "install", label: "install" }
        ],
        4
      ).map((span) => ({ start: span.start, end: span.end, duration: span.duration })),
      [
        { start: 0, end: 2.5, duration: 2.5 },
        { start: 2.5, end: 4, duration: 1.5 }
      ]
    )
    assert.strictEqual(computeInstallSpans(installMarkers, 0).length, 0)
    assert.deepStrictEqual(
      computeThinkingSpans(installMarkers).map((span) => ({ start: span.start, end: span.end })),
      [{ start: 8.0, end: 10.0 }]
    )
  })

  it("clusters nearby markers and propagates error state to the cluster", () => {
    const clusters = clusterMarkers(markers, 30, 3)
    // 12.5 and 13.0 are 1.67% apart -> clustered together with hasError = true
    const errorCluster = clusters.find((c) => c.hasError)
    assert.isDefined(errorCluster)
    assert.strictEqual(errorCluster!.markers.length, 2)
    assert.deepStrictEqual(errorCluster!.indices, [2, 3])
  })

  it("collapses consecutive 0-matched find probes into a single group and timeline marker", () => {
    const probeMarkers: ReadonlyArray<RecordingMarker> = [
      { t: 1, kind: "open", label: "open com.example.app", ok: true },
      { t: 2, kind: "snapshot", label: "find id=a (0 matched)", ok: true },
      { t: 3, kind: "snapshot", label: "find id=b (0 matched)", ok: true },
      { t: 4, kind: "tap", label: "tap Login", ok: true },
      { t: 5, kind: "snapshot", label: "find id=c (0 matched)", ok: true },
      { t: 6, kind: "snapshot", label: "find id=d (0 matched)", ok: true },
      { t: 7, kind: "snapshot", label: "find id=e (0 matched)", ok: true },
      { t: 8, kind: "snapshot", label: "find id=f (0 matched)", ok: true }
    ]
    assert.isTrue(isZeroMatchFindProbe(probeMarkers[1]!))
    assert.isTrue(isZeroMatchFindProbe({ kind: "find", label: "find text=foo (0 matched)", ok: true }))
    assert.isFalse(isZeroMatchFindProbe({ kind: "snapshot", label: "find id=a (2 matched)", ok: true }))
    assert.isFalse(isZeroMatchFindProbe({ kind: "snapshot", label: "find id=a (0 matched)", ok: false }))
    assert.isFalse(isZeroMatchFindProbe({ kind: "snapshot", label: "tap @e1 find (0 matched)", ok: true }))

    const rows = groupActivityMarkers(probeMarkers)
    assert.deepStrictEqual(
      rows.map((row) =>
        row._tag === "Marker"
          ? { tag: row._tag, index: row.index }
          : { tag: row._tag, indices: row.indices }
      ),
      [
        { tag: "Marker", index: 0 },
        { tag: "MissedFindGroup", indices: [1, 2] },
        { tag: "Marker", index: 3 },
        { tag: "MissedFindGroup", indices: [4, 5, 6, 7] }
      ]
    )

    const onlyFailedRows = groupActivityMarkers(probeMarkers, {
      include: (marker) => !marker.ok
    })
    assert.deepStrictEqual(onlyFailedRows, [])

    const singleProbe = groupActivityMarkers([probeMarkers[0]!, probeMarkers[1]!])
    assert.strictEqual(singleProbe.length, 2)
    assert.strictEqual(singleProbe[1]!._tag, "Marker")

    const collapsed = collapseMissedFindProbes(probeMarkers)
    assert.deepStrictEqual(
      collapsed.map((marker) => ({ t: marker.t, label: marker.label })),
      [
        { t: 1, label: "open com.example.app" },
        { t: 2, label: "2 find probes (0 matched)" },
        { t: 4, label: "tap Login" },
        { t: 5, label: "4 find probes (0 matched)" }
      ]
    )
  })

  it("tracks the active marker index during playback", () => {
    assert.strictEqual(activeMarkerIndex(markers, 0.2), -1)
    assert.strictEqual(activeMarkerIndex(markers, 1.0), 0)
    assert.strictEqual(activeMarkerIndex(markers, 5.0), 1)
    assert.strictEqual(activeMarkerIndex(markers, 13.0), 3)
    assert.strictEqual(activeMarkerIndex(markers, 29.0), 4)
  })

  it("exposes all expected speed presets and builds ?t= deep links", () => {
    assert.deepStrictEqual([...PLAYBACK_SPEEDS], [0.5, 1, 1.5, 2])
    assert.strictEqual(formatSpeed(0.5), "0.5x")
    assert.strictEqual(formatSpeed(1), "1x")
    assert.strictEqual(formatSpeed(2), "2x")
    assert.strictEqual(
      buildTimestampLink("rec-1", 14.24, "https://mote.now"),
      "https://mote.now/app/localhost/recordings/rec-1?t=14.2"
    )
  })

  it("formats marker seconds (not milliseconds) as m:ss.t", () => {
    assert.strictEqual(formatTenthsClock(30.4), "0:30.4")
    assert.strictEqual(formatTenthsClock(125.6), "2:05.6")
    assert.strictEqual(formatDurationClock(30.4), "0:30")
  })

  it("coalesces rapid scrub updates via rAF throttle and flushes cleanly on release", () => {
    const queue: Array<{ id: number; cb: () => void }> = []
    let nextId = 1
    const applied: number[] = []
    const throttle = createRafThrottle<number>((value) => applied.push(value), {
      requestAnimationFrameFn: (cb) => {
        const id = nextId++
        queue.push({ id, cb })
        return id
      },
      cancelAnimationFrameFn: (id) => {
        const idx = queue.findIndex((item) => item.id === id)
        if (idx !== -1) queue.splice(idx, 1)
      }
    })

    // Multiple pointermove events in a single frame coalesce to the latest timestamp
    throttle.schedule(2.0)
    throttle.schedule(4.5)
    throttle.schedule(7.2)
    assert.strictEqual(queue.length, 1)
    assert.deepStrictEqual(applied, [])

    queue.shift()!.cb()
    assert.deepStrictEqual(applied, [7.2])

    // Flush delivers pending value immediately and cancels the scheduled frame
    throttle.schedule(11.1)
    throttle.schedule(14.8)
    assert.strictEqual(queue.length, 1)
    throttle.flush()
    assert.strictEqual(queue.length, 0)
    assert.deepStrictEqual(applied, [7.2, 14.8])

    // Cancel drops pending value without invoking callback
    throttle.schedule(20.0)
    throttle.cancel()
    assert.strictEqual(queue.length, 0)
    assert.deepStrictEqual(applied, [7.2, 14.8])
  })

  it("scales wall-clock markers onto a shorter VFR video timeline", () => {
    const scale = markerVideoTimeScale(30, 45)
    assert.strictEqual(scale, 30 / 45)
    assert.strictEqual(markerVideoTimeScale(45, 45), 1)
    const scaled = scaleMarkersForVideo(markers.slice(0, 3), scale)
    assert.deepStrictEqual(
      scaled.map((m) => Number(m.t.toFixed(2))),
      [0.67, 1.47, 8.33]
    )
    assert.strictEqual(markers[0]!.t, 1)
  })

  it("sizes cluster pills to the event's duration", () => {
    const markers = [
      { t: 10, kind: "tap", label: "Tap", ok: true, durationMs: 5000 },
      { t: 40, kind: "tap", label: "Tap", ok: true }
    ]
    const [first, second] = clusterMarkers(markers, 100)
    assert.closeTo(first!.widthPct, 5, 0.001)
    assert.strictEqual(second!.widthPct, 0)
  })
})
