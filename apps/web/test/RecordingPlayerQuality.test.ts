// @vitest-environment happy-dom
import { assert, beforeEach, layer } from "@effect/vitest"
import { Effect, Layer } from "effect"
import { Router } from "effect/ui"
import { HtmlLocator, HtmlPlay, TestHtmlHost } from "effect/ui/html/testing"
import { Locator, TestHost } from "effect/ui/testing"
import { AttachRecordingVideo } from "../src/api/recordingPlayer.ts"
import { QUALITY_STORAGE_KEY } from "../src/components/PlaybackMenu.ts"
import type { RecordingMarker } from "../src/domain.ts"
import { RecordingPlayerPage } from "../src/pages/RecordingPlayerPage.ts"
import { AppRoute } from "../src/routes.ts"
import { device, memorySimApi, recording, T0 } from "./memorySimApi.ts"

const MARKERS: ReadonlyArray<RecordingMarker> = [
  { t: 1.2, kind: "open", label: "open com.example.app", ok: true },
  { t: 8.5, kind: "tap", label: "tap @e4 Search", ok: true },
  { t: 14.2, kind: "tap", label: "tap Submit", ok: false, error: "Timeout waiting for button" }
]

const REC = recording({
  id: "rec-quality-1",
  name: "quality-fallback",
  platform: "ios",
  device: "iPhone 17 Pro",
  agent: "codex",
  durationSec: 45,
  expiresAt: new Date(T0 + 7 * 86_400_000).toISOString(),
  markerCount: MARKERS.length
})

const VIEWPORT = { left: 0, top: 0, width: 400, height: 18, right: 400, bottom: 18, x: 0, y: 0 }

const makeEnv = () =>
  Layer.mergeAll(
    memorySimApi({
      sessions: [],
      devices: [device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro" })],
      recordings: [REC],
      recordingMarkers: { [REC.id]: MARKERS },
      screenshots: []
    }),
    Router.memory({ routes: AppRoute, url: `/app/localhost/recordings/${REC.id}?t=8.5` }),
    TestHtmlHost.layer({ measure: () => VIEWPORT })
  ).pipe(Layer.provideMerge(TestHost.layer()))

beforeEach(() => {
  localStorage.clear()
})

layer(makeEnv(), { buildPerTest: true })("RecordingPlayerPage quality fallback", (it) => {
  it.effect("falls back to Original when switching to 720p fails without showing a missing-video error", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(RecordingPlayerPage, { id: REC.id, initialTime: 8.5 })

      yield* play.mounted(AttachRecordingVideo, {
        _tag: "timeupdate",
        currentTime: 12,
        duration: 45,
        smartBoosting: false
      })
      yield* play.mounted(AttachRecordingVideo, { _tag: "play" })

      yield* play.click(HtmlLocator.role("button", { name: "Playback settings" }))
      yield* play.click(HtmlLocator.role("menuitemradio", { name: "720p" }))
      yield* play.expect(Locator.className("player-video"))
        .toHaveAttribute("src", `/api/recordings/${REC.id}/video?res=720p`)

      // The transcoded stream 404s / emits a media error.
      yield* play.mounted(AttachRecordingVideo, { _tag: "error" })

      yield* play.expect(Locator.className("player-video"))
        .toHaveAttribute("src", `/api/recordings/${REC.id}/video`)
      yield* play.expect(Locator.text("Video could not be found")).toBeAbsent()
      yield* play.expect(Locator.text("Video could not be loaded")).toBeAbsent()
      yield* play.expect(Locator.text("Only Source quality available for this recording")).toExist()
      // Playback position and playing state survive the fallback.
      yield* play.expect(Locator.text("0:12 / 0:45")).toExist()
      yield* play.expect(HtmlLocator.role("button", { name: "Pause" })).toExist()
      assert.strictEqual(localStorage.getItem(QUALITY_STORAGE_KEY), "original")

      yield* play.click(HtmlLocator.role("button", { name: "Playback settings" }))
      yield* play.expect(HtmlLocator.role("menuitemradio", { name: "Source" }))
        .toHaveAttribute("aria-checked", "true")
      yield* play.expect(HtmlLocator.role("menuitemradio", { name: "720p" }))
        .toHaveAttribute("aria-checked", "false")
    }))
})

layer(makeEnv(), { buildPerTest: true })("RecordingPlayerPage persisted quality fallback", (it) => {
  it.effect("falls back cleanly on initial playback when localStorage has a non-Original quality", () =>
    Effect.gen(function*() {
      localStorage.setItem(QUALITY_STORAGE_KEY, "720p")
      const play = yield* HtmlPlay.make(RecordingPlayerPage, { id: REC.id, initialTime: 8.5 })

      yield* play.expect(Locator.className("player-video"))
        .toHaveAttribute("src", `/api/recordings/${REC.id}/video?res=720p`)

      yield* play.mounted(AttachRecordingVideo, { _tag: "error" })

      yield* play.expect(Locator.className("player-video"))
        .toHaveAttribute("src", `/api/recordings/${REC.id}/video`)
      yield* play.expect(Locator.text("Video could not be found")).toBeAbsent()
      yield* play.expect(Locator.text("Video could not be loaded")).toBeAbsent()
      yield* play.expect(Locator.text("Only Source quality available for this recording")).toExist()
      assert.strictEqual(localStorage.getItem(QUALITY_STORAGE_KEY), "original")

      yield* play.click(HtmlLocator.role("button", { name: "Playback settings" }))
      yield* play.expect(HtmlLocator.role("menuitemradio", { name: "Source" }))
        .toHaveAttribute("aria-checked", "true")
    }))
})
