import { assert, layer } from "@effect/vitest"
import { Effect, Layer } from "effect"
import { Component, Router } from "effect/ui"
import { HtmlLocator, HtmlPlay } from "effect/ui/html/testing"
import { Locator, TestHost } from "effect/ui/testing"
import { SimApi } from "../src/api/SimApi.ts"
import { APP_VERSION } from "../src/changelog.ts"
import { RecordingsPageNoDeps, recordingsPageLayer } from "../src/pages/RecordingsPage.ts"
import { AppRoute } from "../src/routes.ts"
import { device, health as defaultHealth, memorySimApi, recording, T0 } from "./memorySimApi.ts"

const RecordingsTest = RecordingsPageNoDeps.pipe(Component.provide(recordingsPageLayer))

const Env = (api: Layer.Layer<SimApi>) =>
  Layer.mergeAll(api, Router.memory({ routes: AppRoute, url: "/app/localhost/recordings" })).pipe(
    Layer.provideMerge(TestHost.layer())
  )

const seed = {
  sessions: [],
  devices: [device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro", warm: 1 })],
  recordings: [
    recording({
      id: "rec-1",
      name: "checkout-flow",
      platform: "ios",
      device: "iPhone 17 Pro",
      agent: "claude",
      gitBranch: "feat/checkout",
      gitCommit: "a1b2c3d4",
      durationSec: 84,
      expiresAt: new Date(T0 + 5 * 86_400_000).toISOString()
    }),
    recording({
      id: "rec-2",
      name: "android-onboarding",
      platform: "android",
      device: "Pixel 8 API 36",
      agent: "gemini",
      durationSec: 42,
      expiresAt: null,
      hasThumbnail: false
    })
  ]
}

layer(Env(memorySimApi(seed)), { buildPerTest: true })("RecordingsPage", (it) => {
  it.effect("renders recording cards with duration, monochrome badges, uniform expiry, search, and delete", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(RecordingsTest, {})
      const cards = HtmlLocator.role("article")
      yield* play.expect(cards).toHaveCount(2)
      yield* play.expect(Locator.text("1:24")).toExist()
      yield* play.expect(Locator.text("Claude")).toExist()
      yield* play.expect(Locator.text("feat/checkout · a1b2c3d")).toExist()
      yield* play.expect(Locator.text("Expires in 5d")).toExist()
      yield* play.expect(Locator.text("Never expires")).toExist()
      yield* play.expect(Locator.text("Gemini")).toExist()
      yield* play.expect(Locator.text(`v${APP_VERSION} · GitHub`)).toExist()
      yield* play.expect(
        Locator.inside(Locator.className("page-header-bar"), HtmlLocator.role("heading", { name: "Recordings" }))
      ).toExist()
      yield* play.expect(
        Locator.inside(Locator.className("page-header-bar"), HtmlLocator.role("tab", { name: "Recordings" }))
      ).toExist()
      yield* play.expect(
        Locator.inside(Locator.className("page-header-bar"), HtmlLocator.role("searchbox", { name: "Filter recordings" }))
      ).toExist()

      // Search filters by agent or name
      yield* play.type(HtmlLocator.role("searchbox", { name: "Filter recordings" }), "gemini")
      yield* play.expect(cards).toHaveCount(1)
      yield* play.expect(HtmlLocator.role("article", { name: "android-onboarding" })).toExist()

      yield* play.type(HtmlLocator.role("searchbox", { name: "Filter recordings" }), "")
      yield* play.expect(cards).toHaveCount(2)

      // Delete removes the recording and shows confirmation via overflow menu
      const checkoutCard = HtmlLocator.role("article", { name: "checkout-flow" })
      yield* play.click(Locator.inside(checkoutCard, HtmlLocator.role("button", { name: "Recording actions" })))
      const actionsMenu = HtmlLocator.role("menu", { name: "Recording actions" })
      yield* play.expect(actionsMenu).toExist()
      yield* play.click(Locator.inside(actionsMenu, HtmlLocator.role("menuitem", { name: "Delete recording" })))
      yield* play.expect(cards).toHaveCount(1)
      yield* play.expect(HtmlLocator.role("article", { name: "checkout-flow" })).toBeAbsent()
    }))
  it.effect("filters recordings through the Filters popover", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(RecordingsTest, {})
      const cards = HtmlLocator.role("article")
      const trigger = HtmlLocator.role("button", { name: "Filters" })
      const panel = HtmlLocator.role("dialog", { name: "Filter options" })
      yield* play.click(trigger)
      yield* play.expect(trigger).toHaveAttribute("aria-expanded", "true")
      yield* play.expect(panel).toExist()
      yield* play.expect(Locator.inside(panel, HtmlLocator.role("radio", { name: "All" })))
        .toHaveAttribute("aria-checked", "true")
      yield* play.click(Locator.inside(panel, HtmlLocator.role("radio", { name: "iOS" })))
      yield* play.expect(cards).toHaveCount(1)
      yield* play.expect(HtmlLocator.role("article", { name: "checkout-flow" })).toExist()
      yield* play.click(Locator.inside(panel, HtmlLocator.role("radio", { name: "Android" })))
      yield* play.expect(cards).toHaveCount(1)
      yield* play.expect(HtmlLocator.role("article", { name: "android-onboarding" })).toExist()
      yield* play.press("Escape")
      yield* play.expect(panel).toBeAbsent()
      yield* play.click(HtmlLocator.role("button", { name: "Remove filter Android" }))
      yield* play.expect(cards).toHaveCount(2)
      yield* play.click(trigger)
      yield* play.click(Locator.className("platform-menu-backdrop"))
      yield* play.expect(panel).toBeAbsent()
    }))

  it.effect("switches back to Sessions tab via the segmented control", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(RecordingsTest, {})
      const router = yield* Router.Router
      yield* play.expect(HtmlLocator.role("tab", { name: "Recordings" })).toHaveAttribute("aria-selected", "true")
      yield* play.click(HtmlLocator.role("tab", { name: "Sessions" }))
      assert.strictEqual(router.location().route._tag, "Sessions")
      assert.strictEqual(router.location().url, "/app/localhost/sessions")
    }))
})

layer(
  Env(memorySimApi({ sessions: [], devices: [], recordings: [], connection: null, health: null })),
  { buildPerTest: true }
)("RecordingsPage (no host connected)", (it) => {
  it.effect("shows a clean empty state with Connect a host button", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(RecordingsTest, {})
      yield* play.expect(HtmlLocator.role("heading", { name: "No host connected" })).toExist()
      yield* play.expect(HtmlLocator.role("button", { name: "Connect a host" })).toExist()
    }))
})

