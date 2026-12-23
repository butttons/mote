// @vitest-environment happy-dom
import { isPortraitFramebuffer, resolvePlaybackOrientation } from "../src/ui/framebufferRotation.ts"
import { assert, it } from "@effect/vitest"
import { Effect, Layer } from "effect"
import { Router } from "effect/ui"
import { HtmlLocator, HtmlPlay, TestHtmlHost } from "effect/ui/html/testing"
import { Locator, TestHost } from "effect/ui/testing"
import { normalizeTextSizeForSelect } from "../src/components/DeviceControlsPopover.ts"
import {
  ApiError,
  type DeviceOverridesPatch,
  hostCapabilities,
  type StatusBarOverride
} from "../src/domain.ts"
import { SessionPage } from "../src/pages/SessionPage.ts"
import { AppRoute } from "../src/routes.ts"
import { findActiveSegment } from "../src/ui/segmentedIndicator.ts"
import { device, health as defaultHealth, memorySimApi, session } from "./memorySimApi.ts"

const SCREEN_BOX = { left: 0, top: 0, width: 200, height: 400, right: 200, bottom: 400, x: 0, y: 0 }
const IOS_SESSION = session({ id: "ios-dc", name: "dc-ios", platform: "ios", status: "running" })
const ANDROID_SESSION = session({ id: "and-dc", name: "dc-and", platform: "android", status: "running" })
const IOS_DEVICE = device({ id: "iphone-17", platform: "ios", name: "iPhone 17" })
const ANDROID_DEVICE = device({ id: "pixel-8", platform: "android", name: "Pixel 8" })

it("hostCapabilities decodes deviceOverrides safely", () => {
  assert.strictEqual(hostCapabilities(null).deviceOverrides, false)
  assert.strictEqual(hostCapabilities({ ...defaultHealth, capabilities: {} }).deviceOverrides, false)
  assert.strictEqual(hostCapabilities({ ...defaultHealth, capabilities: { deviceOverrides: true } }).deviceOverrides, true)
  assert.strictEqual(hostCapabilities({ ...defaultHealth, capabilities: { deviceOverrides: true } }).deviceControl, false)
  assert.strictEqual(hostCapabilities({ ...defaultHealth, capabilities: { deviceControl: true } }).deviceControl, true)
})

it("normalizeTextSizeForSelect maps iOS aliases and keeps Android short keys", () => {
  assert.strictEqual(normalizeTextSizeForSelect("ax-xl", "ios"), "accessibilityExtraLarge")
  assert.strictEqual(normalizeTextSizeForSelect("extra-small", "ios"), "extraSmall")
  assert.strictEqual(normalizeTextSizeForSelect("large", "ios"), "large")
  assert.strictEqual(normalizeTextSizeForSelect(undefined, "ios"), "large")
  assert.strictEqual(normalizeTextSizeForSelect("xl", "android"), "xl")
  assert.strictEqual(normalizeTextSizeForSelect(undefined, "android"), "m")
})

it("findActiveSegment locates active class and aria-selected items", () => {
  const wrap = document.createElement("div")
  wrap.className = "segmented"
  const a = document.createElement("button")
  a.className = "segment"
  const b = document.createElement("button")
  b.className = "segment"
  b.setAttribute("aria-selected", "true")
  wrap.append(a, b)
  assert.strictEqual(findActiveSegment(wrap), b)
})

it.effect("SessionPage hides Device controls on older daemons that lack the deviceControl capability", () =>
  Effect.gen(function*() {
    const play = yield* HtmlPlay.make(SessionPage, { id: IOS_SESSION.id })
    yield* play.expect(HtmlLocator.role("button", { name: "Device controls" })).toBeAbsent()
  }).pipe(
    Effect.provide(
      Layer.mergeAll(
        memorySimApi({
          sessions: [IOS_SESSION],
          devices: [IOS_DEVICE],
          health: { ...defaultHealth, capabilities: { ...defaultHealth.capabilities, deviceOverrides: true, deviceControl: false } }
        }),
        Router.memory({ routes: AppRoute, url: `/app/localhost/sessions/${IOS_SESSION.id}` }),
        TestHtmlHost.layer({ measure: () => SCREEN_BOX })
      ).pipe(Layer.provideMerge(TestHost.layer()))
    )
  ))

it.effect("SessionPage opens Device controls, rotates explicitly, applies overrides, and shows inline errors", () => {
  const overrides: Array<DeviceOverridesPatch> = []
  const rotates: Array<string | undefined> = []
  const statusBars: Array<StatusBarOverride | "clear"> = []
  let shakes = 0
  let failNextOverride = false

  return Effect.gen(function*() {
    const play = yield* HtmlPlay.make(SessionPage, { id: IOS_SESSION.id })
    yield* play.click(HtmlLocator.role("button", { name: "Device controls" }))
    yield* play.expect(Locator.text("Device controls")).toExist()
    yield* play.expect(Locator.text("1206×2622")).toExist()
    yield* play.expect(Locator.text("@3x")).toExist()

    // Rotate from rail uses POST /rotate and syncs landscape state from returned orientation.
    yield* play.click(HtmlLocator.role("button", { name: "Rotate" }))
    assert.deepStrictEqual(rotates, [undefined])

    // Explicit orientation inside popover
    yield* play.click(HtmlLocator.role("button", { name: "Left" }))
    assert.deepStrictEqual(rotates, [undefined, "landscapeLeft"])

    // Shake + Appearance + Status bar preset
    yield* play.click(HtmlLocator.role("button", { name: "Shake" }))
    assert.strictEqual(shakes, 1)

    yield* play.click(HtmlLocator.role("button", { name: "Dark" }))
    assert.deepStrictEqual(overrides[0], { appearance: "dark" })

    yield* play.click(HtmlLocator.role("button", { name: "9:41 · 100% · Wi-Fi" }))
    assert.strictEqual(statusBars.length, 1)

    // Inline error stays non-destructive inside popover
    failNextOverride = true
    yield* play.click(HtmlLocator.role("button", { name: "Light" }))
    yield* play.expect(Locator.text("CoreDevice unavailable")).toExist()
    yield* play.expect(Locator.text("Device controls")).toExist()
  }).pipe(
    Effect.provide(
      Layer.mergeAll(
        memorySimApi({
          sessions: [IOS_SESSION],
          devices: [IOS_DEVICE],
          onRotate: (id, target) => {
            rotates.push(target)
            return { ok: true, sessionId: id, platform: "ios", orientation: target ?? "landscapeRight" }
          },
          onShake: (id) => {
            shakes += 1
            return { ok: true, sessionId: id, platform: "ios" }
          },
          onDeviceOverride: (_id, patch) => {
            if (failNextOverride) return new ApiError({ reason: "CoreDevice unavailable", status: 502 })
            overrides.push(patch)
          },
          onStatusBar: (id, body) => {
            statusBars.push(body)
            return { ok: true, sessionId: id, action: body === "clear" ? "clear" : "override", output: "" }
          }
        }),
        Router.memory({ routes: AppRoute, url: `/app/localhost/sessions/${IOS_SESSION.id}` }),
        TestHtmlHost.layer({ measure: () => SCREEN_BOX })
      ).pipe(Layer.provideMerge(TestHost.layer()))
    )
  )
})

it.effect("Device controls hides iOS-only controls on Android", () =>
  Effect.gen(function*() {
    const play = yield* HtmlPlay.make(SessionPage, { id: ANDROID_SESSION.id })
    yield* play.click(HtmlLocator.role("button", { name: "Device controls" }))
    yield* play.expect(HtmlLocator.role("button", { name: "Rotate screen" })).toExist()
    yield* play.expect(HtmlLocator.role("button", { name: "Shake" })).toBeAbsent()
    yield* play.expect(Locator.text("Color filter")).toBeAbsent()
    yield* play.expect(Locator.text("Status bar")).toBeAbsent()
  }).pipe(
    Effect.provide(
      Layer.mergeAll(
        memorySimApi({
          sessions: [ANDROID_SESSION],
          devices: [ANDROID_DEVICE]
        }),
        Router.memory({ routes: AppRoute, url: `/app/localhost/sessions/${ANDROID_SESSION.id}` }),
        TestHtmlHost.layer({ measure: () => SCREEN_BOX })
      ).pipe(Layer.provideMerge(TestHost.layer()))
    )
  ))

it("isPortraitFramebuffer detects frames that were not swapped on rotation", () => {
  assert.strictEqual(isPortraitFramebuffer(1206, 2622), true)
  assert.strictEqual(isPortraitFramebuffer(2622, 1206), false)
  assert.strictEqual(isPortraitFramebuffer(0, 0), false)
})

it("resolvePlaybackOrientation cycles bare rotate markers and respects explicit targets across scrubs", () => {
  const bareCycle = [
    { t: 5, kind: "press", label: "rotate", ok: true },
    { t: 12, kind: "press", label: "rotate", ok: true }
  ]
  assert.strictEqual(resolvePlaybackOrientation(bareCycle, 0), "portrait")
  assert.strictEqual(resolvePlaybackOrientation(bareCycle, 4.9), "portrait")
  assert.strictEqual(resolvePlaybackOrientation(bareCycle, 5), "landscapeLeft")
  assert.strictEqual(resolvePlaybackOrientation(bareCycle, 10), "landscapeLeft")
  assert.strictEqual(resolvePlaybackOrientation(bareCycle, 12), "portrait")
  // Scrubbing backward reverts deterministically.
  assert.strictEqual(resolvePlaybackOrientation(bareCycle, 6), "landscapeLeft")
  assert.strictEqual(resolvePlaybackOrientation(bareCycle, 2), "portrait")

  const explicit = [
    { t: 10, kind: "press", label: "rotate portrait", ok: true },
    { t: 2, kind: "press", label: "rotate landscapeRight", ok: true },
    { t: 4, kind: "press", label: "rotate landscape-left", ok: false },
    { t: 6, kind: "override", label: "device orientation=landscape", ok: true },
    { t: 8, kind: "press", label: "rotate portraitUpsideDown", ok: true },
    { t: 12, kind: "press", label: "button rotate", ok: true }
  ]
  assert.strictEqual(resolvePlaybackOrientation(explicit, 1), "portrait")
  assert.strictEqual(resolvePlaybackOrientation(explicit, 2), "landscapeRight")
  // Failed marker at t=4 is ignored.
  assert.strictEqual(resolvePlaybackOrientation(explicit, 4.5), "landscapeRight")
  assert.strictEqual(resolvePlaybackOrientation(explicit, 6), "landscapeLeft")
  assert.strictEqual(resolvePlaybackOrientation(explicit, 8), "portraitUpsideDown")
  assert.strictEqual(resolvePlaybackOrientation(explicit, 10), "portrait")
  assert.strictEqual(resolvePlaybackOrientation(explicit, 12), "landscapeLeft")

  assert.strictEqual(resolvePlaybackOrientation([], 3, "landscapeRight"), "landscapeRight")
})
