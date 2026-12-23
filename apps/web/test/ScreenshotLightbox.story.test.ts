// @vitest-environment happy-dom
import { assert, describe, it } from "@effect/vitest"
import { Effect, Layer } from "effect"
import { HtmlLocator, HtmlPlay, TestHtmlHost } from "effect/ui/html/testing"
import { Locator, Story, TestHost } from "effect/ui/testing"
import {
  DownloadScreenshot,
  ScreenshotLightbox,
  ScreenshotLightboxEvents,
  ScreenshotLightboxMessage,
  ScreenshotLightboxNoDeps,
  type ScreenshotLightboxItem
} from "../src/components/ScreenshotLightbox.ts"

const items: ReadonlyArray<ScreenshotLightboxItem> = [
  {
    id: "shot-1",
    name: "home.png",
    url: "https://sim.example.com/api/artifacts/shot-1.png",
    thumbUrl: "https://sim.example.com/api/artifacts/shot-1.png?thumb=1",
    at: 1_700_000_001_000,
    width: 1179,
    height: 2556
  },
  {
    id: "shot-2",
    name: "login.png",
    url: "https://sim.example.com/api/artifacts/shot-2.png",
    thumbUrl: "https://sim.example.com/api/artifacts/shot-2.png?thumb=1",
    at: 1_700_000_002_000,
    width: 1179,
    height: 2556
  },
  {
    id: "shot-3",
    name: "settings.png",
    url: "https://sim.example.com/api/artifacts/shot-3.png",
    at: 1_700_000_003_000,
    width: 1179,
    height: 2556
  }
]

describe("ScreenshotLightbox", () => {
  it.effect("opens on the clicked screenshot and wraps navigation across the gallery", () =>
    Effect.gen(function*() {
      const s = yield* Story.make(ScreenshotLightboxNoDeps, { items, initialId: "shot-2" })

      assert.strictEqual(s.model.index, 1)
      assert.isFalse(s.model.zoomed)

      s.send(ScreenshotLightboxMessage.ClickedNext())
      assert.strictEqual(s.model.index, 2)

      // Wraps from last to first
      s.send(ScreenshotLightboxMessage.ClickedNext())
      assert.strictEqual(s.model.index, 0)

      // Wraps from first to last
      s.send(ScreenshotLightboxMessage.ClickedPrev())
      assert.strictEqual(s.model.index, 2)

      // Keyboard navigation + zoom toggle
      s.send(ScreenshotLightboxMessage.PressedKey({ key: "z" }))
      assert.isTrue(s.model.zoomed)

      // Navigating resets zoom back to Fit
      s.send(ScreenshotLightboxMessage.PressedKey({ key: "ArrowLeft" }))
      assert.strictEqual(s.model.index, 1)
      assert.isFalse(s.model.zoomed)

      s.send(ScreenshotLightboxMessage.PressedKey({ key: "ArrowRight" }))
      assert.strictEqual(s.model.index, 2)

      // Direct thumbnail jump
      s.send(ScreenshotLightboxMessage.SelectedIndex({ index: 0 }))
      assert.strictEqual(s.model.index, 0)
    }))

  it.effect("triggers download for the current screenshot and emits RequestedClose on dismiss", () =>
    Effect.gen(function*() {
      const s = yield* Story.make(ScreenshotLightboxNoDeps, { items, initialId: "shot-1" })

      s.send(ScreenshotLightboxMessage.ClickedDownload()).expectExact(DownloadScreenshot)
      assert.isTrue(s.model.downloading)
      assert.deepStrictEqual(s.pending[0]!.command.args, {
        url: "https://sim.example.com/api/artifacts/shot-1.png",
        filename: "home.png"
      })

      s.resolve(DownloadScreenshot, true)
      assert.isFalse(s.model.downloading)

      s.send(ScreenshotLightboxMessage.RequestedCloseDialog({ reason: "escape-key" }))
      s.emitted(ScreenshotLightboxEvents.RequestedClose())
    }))

  it.effect("keeps navigation stable for a single screenshot", () =>
    Effect.gen(function*() {
      const s = yield* Story.make(ScreenshotLightboxNoDeps, {
        items: [items[0]!],
        initialId: "missing-id"
      })

      assert.strictEqual(s.model.index, 0)
      s.send(ScreenshotLightboxMessage.ClickedNext())
      assert.strictEqual(s.model.index, 0)
      s.send(ScreenshotLightboxMessage.ClickedPrev())
      assert.strictEqual(s.model.index, 0)
      s.send(ScreenshotLightboxMessage.ToggledZoom())
      assert.isTrue(s.model.zoomed)
    }))

  it.effect("applies the iOS vs Android platform bezel to the screenshot frame", () => {
    const layer = TestHtmlHost.layer({
      measure: () => ({ left: 0, top: 0, width: 1200, height: 800, right: 1200, bottom: 800, x: 0, y: 0 })
    }).pipe(Layer.provideMerge(TestHost.layer()))
    return Effect.gen(function*() {
      yield* Effect.scoped(Effect.gen(function*() {
        const ios = yield* HtmlPlay.make(ScreenshotLightbox, {
          items,
          initialId: "shot-1",
          platform: "ios"
        })
        const iosFrame = Locator.className("lightbox-frame")
        yield* ios.expect(iosFrame).toExist()
        yield* ios.expect(iosFrame).toHaveAttribute("data-platform", "ios")
        yield* ios.expect(iosFrame).toHaveAttribute("class", /(?:^|\s)device-ios(?:\s|$)/)
        yield* ios.expect(iosFrame).toHaveAttribute("class", /^(?!.*device-android)/)
      }))

      yield* Effect.scoped(Effect.gen(function*() {
        const android = yield* HtmlPlay.make(ScreenshotLightbox, {
          items,
          initialId: "shot-1",
          platform: "android"
        })
        const androidFrame = Locator.className("lightbox-frame")
        yield* android.expect(androidFrame).toExist()
        yield* android.expect(androidFrame).toHaveAttribute("data-platform", "android")
        yield* android.expect(androidFrame).toHaveAttribute("class", /(?:^|\s)device-android(?:\s|$)/)
        yield* android.expect(androidFrame).toHaveAttribute("class", /^(?!.*device-ios)/)
      }))
    }).pipe(Effect.provide(layer))
  })

  it.effect("shows the shared phone loading skeleton until the active screenshot loads", () => {
    const layer = TestHtmlHost.layer({
      measure: () => ({ left: 0, top: 0, width: 1200, height: 800, right: 1200, bottom: 800, x: 0, y: 0 })
    }).pipe(Layer.provideMerge(TestHost.layer()))
    return Effect.gen(function*() {
      yield* Effect.scoped(Effect.gen(function*() {
        const play = yield* HtmlPlay.make(ScreenshotLightbox, {
          items,
          initialId: "shot-1",
          platform: "ios"
        })
        const frame = Locator.className("lightbox-frame")
        const image = Locator.className("lightbox-image")

        // First slide starts in the shared phone loading state.
        yield* play.expect(frame).toHaveAttribute("class", /(?:^|\s)is-loading(?:\s|$)/)
        yield* play.expect(frame).toHaveAttribute("class", /(?:^|\s)player-skeleton-phone(?:\s|$)/)
        yield* play.expect(Locator.className("player-skeleton-screen")).toExist()
        yield* play.expect(image).toExist()

        // The load event clears the loader.
        yield* play.fire(image, "load")
        yield* play.expect(Locator.className("player-skeleton-screen")).toBeAbsent()
        yield* play.expect(frame).toHaveAttribute("class", /^(?!.*is-loading)/)

        // Navigating to an uncached slide restores the loader until that image settles.
        yield* play.click(HtmlLocator.role("button", { name: "Next screenshot" }))
        yield* play.expect(Locator.className("player-skeleton-screen")).toExist()
        yield* play.fire(Locator.className("lightbox-image"), "error")
        yield* play.expect(Locator.className("player-skeleton-screen")).toBeAbsent()
      }))
    }).pipe(Effect.provide(layer))
  })
})
