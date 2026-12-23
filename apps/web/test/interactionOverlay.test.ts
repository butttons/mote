// @vitest-environment happy-dom
import { assert, describe, it, layer } from "@effect/vitest"
import { Effect, Schema } from "effect"
import { UiSchema } from "effect/ui"
import { Html } from "effect/ui/html"
import { HtmlLocator, HtmlPlay } from "effect/ui/html/testing"
import { Locator, TestHost } from "effect/ui/testing"
import {
  activeRecordingOverlayItems,
  InteractionOverlay,
  isAutoDismissedInteraction,
  overlayPillLabel,
  swipeVectorFor,
  truncateOverlayText,
  type InteractionOverlayItem
} from "../src/components/InteractionOverlay.ts"
import type { RecordingMarker } from "../src/domain.ts"

const LONG_TEXT = "this-is-a-very-long-email-address@example.com"
const TRUNCATED = truncateOverlayText(LONG_TEXT)

const ITEMS: Record<string, ReadonlyArray<InteractionOverlayItem>> = {
  tap: [
    {
      id: "tap-1",
      geometry: {
        kind: "tap",
        x: 0.5,
        y: 0.25,
        rect: { x: 0.2, y: 0.2, w: 0.6, h: 0.1 },
        ref: "@e4",
        label: "Continue"
      },
      summary: "tap @e4 (Continue)",
      ageMs: 0,
      durationMs: 1400
    }
  ],
  coordinateTap: [
    {
      id: "coord-tap-1",
      geometry: { kind: "tap", x: 0.25, y: 0.75 },
      summary: "tap 12, 34",
      ageMs: 0,
      durationMs: 1400
    }
  ],
  fill: [
    {
      id: "fill-1",
      geometry: {
        kind: "fill",
        x: 0.5,
        y: 0.3,
        rect: { x: 0.1, y: 0.26, w: 0.8, h: 0.08 },
        ref: "@e3",
        label: "Email input",
        text: LONG_TEXT
      },
      summary: `fill @e3 "${LONG_TEXT}"`,
      ageMs: 100,
      durationMs: 1400
    }
  ],
  swipe: [
    {
      id: "swipe-1",
      geometry: {
        kind: "swipe",
        x: 0.2,
        y: 0.8,
        x2: 0.8,
        y2: 0.2,
        direction: "up",
        durationMs: 180
      },
      summary: "swipe 216,1920 -> 864,480",
      ageMs: 0,
      durationMs: 1400
    }
  ],
  scroll: [
    {
      id: "scroll-1",
      geometry: { kind: "scroll", x: 0.5, y: 0.2, x2: 0.5, y2: 0.8, direction: "down" },
      summary: "scroll down",
      ageMs: 0,
      durationMs: 1400
    }
  ],
  actions: [
    {
      id: "button-1",
      geometry: { kind: "button", label: "app_switcher" },
      summary: "button app_switcher",
      ageMs: 0,
      durationMs: 1400
    },
    {
      id: "open-1",
      geometry: { kind: "open", label: "com.example.application" },
      summary: "open com.example.application",
      ageMs: 0,
      durationMs: 1400
    }
  ],
  autoDismiss: [
    {
      id: "auto-1",
      geometry: {
        kind: "tap",
        x: 0.5,
        y: 0.5,
        rect: { x: 0.2, y: 0.45, w: 0.6, h: 0.1 },
        label: "Allow While Using App"
      },
      summary: "auto-dismiss Allow While Using App",
      ageMs: 0,
      durationMs: 1400
    }
  ],
  snapshot: [
    {
      id: "snap-1",
      snapshot: true,
      summary: "snapshot (3 elements)",
      ageMs: 0,
      durationMs: 450
    }
  ],
  screenshot: [
    {
      id: "shot-1",
      screenshot: true,
      summary: "screenshot",
      ageMs: 0,
      durationMs: 500
    }
  ],
  empty: []
}

const InteractionOverlayHarness = Html.component({
  name: "InteractionOverlayHarness",
  props: Schema.Struct({ variant: Schema.String }),
  model: Schema.Struct({}),
  message: UiSchema.TaggedEnum({ Noop: {} })
}).make({
  init: () => ({}),
  update: {
    Noop: ($) => $.model
  },
  view: (h) => InteractionOverlay(h, { items: ITEMS[h.props.variant] ?? [] })
})

describe("InteractionOverlay helpers", () => {
  it("truncates overlay text longer than 32 characters", () => {
    assert.strictEqual(truncateOverlayText("short"), "short")
    assert.strictEqual(truncateOverlayText("a".repeat(32)), "a".repeat(32))
    assert.strictEqual(truncateOverlayText("a".repeat(40)).length, 32)
    assert.isTrue(truncateOverlayText("a".repeat(40)).endsWith("…"))
    assert.strictEqual(TRUNCATED.length, 32)
  })

  it("builds pill labels for every interaction kind", () => {
    assert.strictEqual(
      overlayPillLabel({ kind: "tap", ref: "@e4", label: "Continue" }),
      "@e4 · Continue"
    )
    assert.strictEqual(overlayPillLabel({ kind: "longpress", label: "Row" }), "Row")
    assert.strictEqual(overlayPillLabel({ kind: "fill", text: LONG_TEXT }), TRUNCATED)
    assert.strictEqual(overlayPillLabel({ kind: "type", text: "hello" }), "hello")
    assert.strictEqual(overlayPillLabel({ kind: "swipe", direction: "left" }), "swipe left")
    assert.strictEqual(overlayPillLabel({ kind: "scroll", direction: "down" }), "scroll down")
    assert.strictEqual(overlayPillLabel({ kind: "button", label: "app_switcher" }), "App switcher")
    assert.strictEqual(
      overlayPillLabel({ kind: "open", label: "com.example.application" }),
      "Open com.example.application"
    )
  })

  it("normalizes swipe/scroll vectors and falls back from scroll directions", () => {
    assert.deepStrictEqual(
      swipeVectorFor({ kind: "swipe", x: 0.2, y: 0.3, x2: 0.8, y2: 0.7 }),
      { x: 0.2, y: 0.3, x2: 0.8, y2: 0.7, direction: "right" }
    )
    assert.deepStrictEqual(
      swipeVectorFor({ kind: "scroll", direction: "down" }),
      { x: 0.5, y: 0.7, x2: 0.5, y2: 0.3, direction: "down" }
    )
    assert.deepStrictEqual(
      swipeVectorFor({ kind: "scroll", direction: "refresh" }),
      { x: 0.5, y: 0.22, x2: 0.5, y2: 0.84, direction: "refresh" }
    )
    assert.deepStrictEqual(
      swipeVectorFor({ kind: "scroll", x: 0.2, y: 0.8, x2: 0.8, y2: 0.2 }),
      { x: 0.2, y: 0.8, x2: 0.8, y2: 0.2, direction: "right" }
    )
  })

  it("detects auto-dismissed system alert interactions", () => {
    assert.isTrue(isAutoDismissedInteraction("auto-dismiss Allow While Using App"))
    assert.isTrue(isAutoDismissedInteraction("system alert dismissed: Ask App Not to Track"))
    assert.isFalse(isAutoDismissedInteraction("tap @e4 Continue"))
  })

  it("selects recording markers with replay lead-in/trail and highlighted markers", () => {
    const markers: RecordingMarker[] = [
      {
        t: 1,
        kind: "tap",
        label: "tap @e4 Continue",
        ok: true,
        geometry: { kind: "tap", x: 0.5, y: 0.25, ref: "@e4", label: "Continue" }
      },
      {
        t: 2,
        kind: "fill",
        label: "fill @e3",
        ok: true,
        geometry: { kind: "fill", x: 0.5, y: 0.3, text: "hello" }
      },
      { t: 3, kind: "snapshot", label: "snapshot (3 elements)", ok: true }
    ]

    // Replay overlays start 120ms before marker.t and trail 680ms after (800ms total).
    assert.strictEqual(activeRecordingOverlayItems(markers, 0.87).length, 0)
    const duringLeadIn = activeRecordingOverlayItems(markers, 0.9)
    assert.strictEqual(duringLeadIn.length, 1)
    assert.strictEqual(duringLeadIn[0]!.id, "marker-0-1")
    assert.strictEqual(Math.round(duringLeadIn[0]!.ageMs), 20)
    assert.strictEqual(duringLeadIn[0]!.durationMs, 800)

    const atOnePointFive = activeRecordingOverlayItems(markers, 1.5)
    assert.strictEqual(atOnePointFive.length, 1)
    assert.strictEqual(atOnePointFive[0]!.id, "marker-0-1")
    assert.strictEqual(Math.round(atOnePointFive[0]!.ageMs), 620)
    assert.strictEqual(atOnePointFive[0]!.durationMs, 800)

    assert.strictEqual(activeRecordingOverlayItems(markers, 1.69).length, 0)
    const duringFillLeadIn = activeRecordingOverlayItems(markers, 2.0)
    assert.strictEqual(duringFillLeadIn.length, 1)
    assert.strictEqual(duringFillLeadIn[0]!.id, "marker-1-2")
    assert.strictEqual(Math.round(duringFillLeadIn[0]!.ageMs), 120)

    // Clicking a marker briefly highlights it even when outside the playback window.
    const highlighted = activeRecordingOverlayItems(markers, 8, { highlightedIndex: 1 })
    assert.strictEqual(highlighted.length, 1)
    assert.strictEqual(highlighted[0]!.id, "marker-1-2")
    assert.strictEqual(highlighted[0]!.ageMs, 0)

    // Snapshot markers animate an 850ms pulse frame even without geometry (no lead-in).
    const snapshotMarkers: RecordingMarker[] = [{ t: 3, kind: "snapshot", label: "snapshot (3 elements)", ok: true }]
    assert.strictEqual(activeRecordingOverlayItems(snapshotMarkers, 2.7).length, 0)
    const snapshotItems = activeRecordingOverlayItems(snapshotMarkers, 3.2)
    assert.strictEqual(snapshotItems.length, 1)
    assert.isTrue(snapshotItems[0]!.snapshot)
    assert.strictEqual(snapshotItems[0]!.durationMs, 850)
    assert.isUndefined(snapshotItems[0]!.geometry)
    assert.strictEqual(activeRecordingOverlayItems(snapshotMarkers, 3.86).length, 0)

    // Screenshot markers fire a distinct 500ms shutter frame (no lead-in, no geometry).
    const screenshotMarkers: RecordingMarker[] = [{ t: 4, kind: "screenshot", label: "screenshot", ok: true }]
    assert.strictEqual(activeRecordingOverlayItems(screenshotMarkers, 3.7).length, 0)
    const screenshotItems = activeRecordingOverlayItems(screenshotMarkers, 4.2)
    assert.strictEqual(screenshotItems.length, 1)
    assert.isTrue(screenshotItems[0]!.screenshot)
    assert.isUndefined(screenshotItems[0]!.snapshot)
    assert.strictEqual(screenshotItems[0]!.durationMs, 500)
    assert.strictEqual(activeRecordingOverlayItems(screenshotMarkers, 4.51).length, 0)

    // Freeform coordinate tap markers keep x/y without a ref or element box.
    const coordinateMarkers: RecordingMarker[] = [
      { t: 5, kind: "tap", label: "tap 12, 34", ok: true, geometry: { kind: "tap", x: 0.25, y: 0.75 } }
    ]
    const coordinateItems = activeRecordingOverlayItems(coordinateMarkers, 5.2)
    assert.strictEqual(coordinateItems.length, 1)
    assert.deepStrictEqual(coordinateItems[0]!.geometry, { kind: "tap", x: 0.25, y: 0.75 })
  })
})

layer(TestHost.layer(), { buildPerTest: true })("InteractionOverlay rendering", (it) => {
  it.effect("renders tap ripple, element box, and floating ref · label pill", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(InteractionOverlayHarness, { variant: "tap" })
      yield* play.expect(Locator.className("interaction-overlay")).toExist()
      yield* play.expect(Locator.className("interaction-overlay-svg")).toExist()
      yield* play.expect(Locator.className("interaction-point")).toExist()
      yield* play.expect(Locator.className("interaction-highlight-box")).toExist()
      yield* play.expect(Locator.className("interaction-pill")).toExist()
      yield* play.expect(Locator.text("@e4 · Continue")).toExist()
    }))

  it.effect("renders the same ripple at normalized x/y for freeform coordinate taps", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(InteractionOverlayHarness, { variant: "coordinateTap" })
      yield* play.expect(Locator.className("interaction-point")).toHaveStyle({
        left: "25.00%",
        top: "75.00%"
      })
      yield* play.expect(Locator.className("interaction-ripple")).toExist()
      yield* play.expect(Locator.className("interaction-pill")).toHaveText("tap 12, 34")
    }))

  it.effect("renders amber auto-dismissed ripple, highlight, and pill", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(InteractionOverlayHarness, { variant: "autoDismiss" })
      yield* play.expect(Locator.className("is-auto-dismissed")).toExist()
      yield* play.expect(Locator.text("⚡ Auto-dismissed")).toExist()
    }))

  it.effect("renders fill highlight + typing badge with truncated text", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(InteractionOverlayHarness, { variant: "fill" })
      yield* play.expect(Locator.className("interaction-highlight-box")).toExist()
      yield* play.expect(Locator.className("interaction-typing-badge")).toExist()
      yield* play.expect(Locator.text(TRUNCATED)).toExist()
      yield* play.expect(Locator.text(LONG_TEXT)).toBeAbsent()
    }))

  it.effect("renders swipe vector trail with arrowhead and direction pill", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(InteractionOverlayHarness, { variant: "swipe" })
      yield* play.expect(Locator.className("interaction-vector-trail")).toExist()
      yield* play.expect(Locator.className("interaction-vector-glow")).toExist()
      yield* play.expect(Locator.className("interaction-vector-traveler")).toExist()
      yield* play.expect(Locator.text("swipe up")).toExist()
      yield* play.expect(HtmlLocator.role("img")).toBeAbsent()
    }))

  it.effect("renders scroll direction pill with fallback vector", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(InteractionOverlayHarness, { variant: "scroll" })
      yield* play.expect(Locator.className("interaction-vector-trail")).toExist()
      yield* play.expect(Locator.className("interaction-vector-traveler")).toExist()
      yield* play.expect(Locator.text("scroll down")).toExist()
    }))

  it.effect("renders button and open top-center action pills", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(InteractionOverlayHarness, { variant: "actions" })
      yield* play.expect(Locator.className("interaction-action-pill")).toExist()
      yield* play.expect(Locator.text("App switcher")).toExist()
      yield* play.expect(Locator.text("Open com.example.application")).toExist()
    }))

  it.effect("renders a snapshot scan frame with corner brackets and scanline", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(InteractionOverlayHarness, { variant: "snapshot" })
      yield* play.expect(Locator.className("interaction-snapshot-frame")).toExist()
      yield* play.expect(Locator.className("interaction-snapshot-bracket")).toHaveCount(4)
      yield* play.expect(Locator.className("interaction-snapshot-scanline")).toExist()
      yield* play.expect(Locator.className("interaction-pill")).toBeAbsent()
    }))

  it.effect("renders a white camera-shutter frame for screenshot events, distinct from snapshot", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(InteractionOverlayHarness, { variant: "screenshot" })
      yield* play.expect(Locator.className("interaction-screenshot-frame")).toExist()
      yield* play.expect(Locator.className("interaction-screenshot-flash")).toExist()
      yield* play.expect(Locator.className("interaction-screenshot-bracket")).toHaveCount(4)
      yield* play.expect(Locator.className("interaction-screenshot-aperture")).toExist()
      yield* play.expect(Locator.className("interaction-snapshot-frame")).toBeAbsent()
    }))

  it.effect("renders an empty overlay root when there are no active items", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(InteractionOverlayHarness, { variant: "empty" })
      yield* play.expect(Locator.className("interaction-overlay")).toExist()
      yield* play.expect(Locator.className("interaction-overlay")).toHaveAttribute("aria-hidden", "true")
      yield* play.expect(Locator.className("interaction-pill")).toBeAbsent()
    }))
})
