import { assert, layer } from "@effect/vitest"
import { Effect, Layer } from "effect"
import { Component, Router } from "effect/ui"
import { HtmlLocator, HtmlPlay } from "effect/ui/html/testing"
import { Locator, TestHost } from "effect/ui/testing"
import { SimApi } from "../src/api/SimApi.ts"
import { RecordingPlayerPageNoDeps, recordingPlayerPageLayer } from "../src/pages/RecordingPlayerPage.ts"
import { RecordingsPageNoDeps, recordingsPageLayer } from "../src/pages/RecordingsPage.ts"
import { SettingsPageNoDeps, settingsPageLayer } from "../src/pages/SettingsPage.ts"
import { AppRoute } from "../src/routes.ts"
import { device, memorySimApi, recording } from "./memorySimApi.ts"

const SettingsTest = SettingsPageNoDeps.pipe(Component.provide(settingsPageLayer))
const RecordingsTest = RecordingsPageNoDeps.pipe(Component.provide(recordingsPageLayer))
const PlayerTest = RecordingPlayerPageNoDeps.pipe(Component.provide(recordingPlayerPageLayer))

const Env = (api: Layer.Layer<SimApi>, url: string) =>
  Layer.mergeAll(api, Router.memory({ routes: AppRoute, url })).pipe(
    Layer.provideMerge(TestHost.layer())
  )

const patchedConfigs: Array<unknown> = []

layer(
  Env(
    memorySimApi({
      sessions: [],
      devices: [device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro", warm: 1 })],
      recordings: [
        recording({ id: "rec-1", name: "checkout-flow", platform: "ios", hasVideo: true, hasThumbnail: true })
      ],
      recordingStorage: {
        videoBytes: 1.4 * 1024 ** 3,
        metadataBytes: 12 * 1024 ** 2,
        videoCount: 3,
        totalCount: 5
      },
      config: { videoRetentionDays: 3 },
      onConfig: (patch) => {
        patchedConfigs.push(patch)
      }
    }),
    "/app/localhost/settings"
  ),
  { buildPerTest: true }
)("SettingsPage video retention and storage", (it) => {
  it.effect("shows videoRetentionDays input, storage summary, and Prune all videos button", () =>
    Effect.gen(function*() {
      patchedConfigs.length = 0
      const play = yield* HtmlPlay.make(SettingsTest, {})

      const input = HtmlLocator.role("spinbutton", { name: "Prune MP4s after (days)" })
      yield* play.expect(input).toExist()
      yield* play.expect(
        Locator.text("Delete .mp4 videos after N days while keeping timeline, logs & thumbnails.")
      ).toExist()
      yield* play.expect(Locator.text("1.4 GB videos · 12 MB metadata")).toExist()

      yield* play.type(input, "14")
      yield* play.click(HtmlLocator.role("button", { name: "Save" }))
      assert.deepStrictEqual(patchedConfigs, [{ videoRetentionDays: 14 }])

      const pruneBtn = HtmlLocator.role("button", { name: "Prune all videos" })
      yield* play.click(pruneBtn)
      yield* play.expect(Locator.text("Pruned 1 video (10 MB freed)")).toExist()
    }))
})

layer(
  Env(
    memorySimApi({
      sessions: [],
      devices: [],
      recordings: [],
      recordingStorage: null
    }),
    "/app/localhost/settings"
  ),
  { buildPerTest: true }
)("SettingsPage storage hidden on older daemons", (it) => {
  it.effect("hides storage row when /api/recordings/storage returns 404 (null)", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(SettingsTest, {})
      yield* play.expect(HtmlLocator.role("button", { name: "Prune all videos" })).toBeAbsent()
    }))
})

layer(
  Env(
    memorySimApi({
      sessions: [],
      devices: [device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro", warm: 1 })],
      recordings: [
        recording({ id: "rec-1", name: "checkout-flow", platform: "ios", hasVideo: true, hasThumbnail: true }),
        recording({ id: "rec-2", name: "login-flow", platform: "ios", hasVideo: false, hasThumbnail: true })
      ]
    }),
    "/app/localhost/recordings"
  ),
  { buildPerTest: true }
)("RecordingsPage Delete video", (it) => {
  it.effect("deletes video while keeping the recording card visible", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(RecordingsTest, {})
      const cards = HtmlLocator.role("article")
      yield* play.expect(cards).toHaveCount(2)

      const checkoutCard = HtmlLocator.role("article", { name: "checkout-flow" })
      const loginCard = HtmlLocator.role("article", { name: "login-flow" })

      // Open menu on checkout-flow (hasVideo: true)
      const checkoutTrigger = Locator.inside(checkoutCard, HtmlLocator.role("button", { name: "Recording actions" }))
      yield* play.click(checkoutTrigger)
      const menu = HtmlLocator.role("menu", { name: "Recording actions" })
      yield* play.expect(menu).toExist()
      yield* play.expect(Locator.inside(menu, HtmlLocator.role("menuitem", { name: /Delete video only/ }))).toExist()
      yield* play.expect(Locator.inside(menu, HtmlLocator.role("menuitem", { name: "Delete recording" }))).toExist()

      // Click Delete video only
      yield* play.click(Locator.inside(menu, HtmlLocator.role("menuitem", { name: /Delete video only/ })))
      yield* play.expect(cards).toHaveCount(2)
      yield* play.expect(menu).toBeAbsent()
      yield* play.expect(checkoutCard).toExist()

      // Re-open menu on checkout-flow: Delete video only should now be gone
      yield* play.click(checkoutTrigger)
      yield* play.expect(Locator.inside(menu, HtmlLocator.role("menuitem", { name: /Delete video only/ }))).toBeAbsent()
      yield* play.press("Escape")
      yield* play.expect(menu).toBeAbsent()

      // Open menu on login-flow (hasVideo: false): Delete video only should not be shown
      yield* play.click(Locator.inside(loginCard, HtmlLocator.role("button", { name: "Recording actions" })))
      yield* play.expect(Locator.inside(menu, HtmlLocator.role("menuitem", { name: /Delete video only/ }))).toBeAbsent()
      yield* play.expect(Locator.inside(menu, HtmlLocator.role("menuitem", { name: "Delete recording" }))).toExist()
    }))
})

layer(
  Env(
    memorySimApi({
      sessions: [],
      devices: [],
      recordings: [
        recording({
          id: "rec-pruned",
          name: "pruned-run",
          platform: "ios",
          hasVideo: false,
          hasThumbnail: true,
          videoDeletedAt: "2026-12-18T12:00:00Z"
        })
      ],
      recordingMarkers: {
        "rec-pruned": [
          { t: 1.5, kind: "tap", label: "tap @e1 \"Continue\"", ok: true }
        ]
      }
    }),
    "/app/localhost/recordings/rec-pruned"
  ),
  { buildPerTest: true }
)("RecordingPlayerPage hasVideo: false state", (it) => {
  it.effect("shows thumbnail, quiet notice, and activity timeline without broken video", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(PlayerTest, { id: "rec-pruned", initialTime: null })
      yield* play.expect(Locator.text("Video removed to save space")).toExist()
      yield* play.expect(Locator.text("Activity and screenshots are still available.")).toExist()
      yield* play.expect(HtmlLocator.role("img", { name: "pruned-run thumbnail" })).toExist()
      yield* play.expect(Locator.text("tap @e1 \"Continue\"")).toExist()
      yield* play.expect(HtmlLocator.role("button", { name: "Delete video" })).toBeAbsent()
    }))
})

layer(
  Env(
    memorySimApi({
      sessions: [],
      devices: [],
      recordings: [
        recording({
          id: "rec-live",
          name: "active-video-run",
          platform: "ios",
          hasVideo: true,
          hasThumbnail: true
        })
      ],
      recordingMarkers: {
        "rec-live": [
          { t: 2.0, kind: "tap", label: "tap @e2 \"Submit\"", ok: true }
        ]
      }
    }),
    "/app/localhost/recordings/rec-live"
  ),
  { buildPerTest: true }
)("RecordingPlayerPage Delete video action", (it) => {
  it.effect("switches to quiet video-removed state and keeps activity visible", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(PlayerTest, { id: "rec-live", initialTime: null })
      const deleteVideoBtn = HtmlLocator.role("button", { name: "Delete video" })
      yield* play.expect(deleteVideoBtn).toExist()
      yield* play.click(deleteVideoBtn)

      yield* play.expect(Locator.text("Video removed to save space")).toExist()
      yield* play.expect(HtmlLocator.role("img", { name: "active-video-run thumbnail" })).toExist()
      yield* play.expect(Locator.text("tap @e2 \"Submit\"")).toExist()
      yield* play.expect(deleteVideoBtn).toBeAbsent()
    }))
})
