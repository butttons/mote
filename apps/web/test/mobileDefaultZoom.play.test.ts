// @vitest-environment happy-dom
import { layer } from "@effect/vitest"
import { Effect, Layer } from "effect"
import { Router } from "effect/ui"
import { HtmlLocator, HtmlPlay, TestHtmlHost } from "effect/ui/html/testing"
import { Locator, TestHost } from "effect/ui/testing"
import { RecordingPlayerPage } from "../src/pages/RecordingPlayerPage.ts"
import { SessionPage } from "../src/pages/SessionPage.ts"
import { AppRoute } from "../src/routes.ts"
import { MOBILE_VIEWPORT_QUERY } from "../src/viewport.ts"
import { device, memorySimApi, recording, session, T0 } from "./memorySimApi.ts"

const SESSION = session({ id: "mobile-session", name: "mobile-session", platform: "ios", status: "running" })
const DEVICE = device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro" })
const REC = recording({
  id: "mobile-recording",
  name: "mobile-recording",
  platform: "ios",
  device: "iPhone 17 Pro",
  agent: "codex",
  durationSec: 20,
  markerCount: 1,
  expiresAt: new Date(T0 + 7 * 86_400_000).toISOString()
})
const VIEWPORT = { left: 0, top: 0, width: 400, height: 18, right: 400, bottom: 18, x: 0, y: 0 }

const withPhoneViewport = <A, E, R>(effect: Effect.Effect<A, E, R>) =>
  Effect.acquireUseRelease(
    Effect.sync(() => {
      const original = Object.getOwnPropertyDescriptor(window, "matchMedia")
      Object.defineProperty(window, "matchMedia", {
        configurable: true,
        writable: true,
        value: (query: string) => ({
          matches: query === MOBILE_VIEWPORT_QUERY,
          media: query,
          onchange: null,
          addListener: () => undefined,
          removeListener: () => undefined,
          addEventListener: () => undefined,
          removeEventListener: () => undefined,
          dispatchEvent: () => false
        } as MediaQueryList)
      })
      return original
    }),
    () => effect,
    (original) =>
      Effect.sync(() => {
        if (original !== undefined) Object.defineProperty(window, "matchMedia", original)
        else Reflect.deleteProperty(window, "matchMedia")
      })
  )

const sessionEnv = () =>
  Layer.mergeAll(
    memorySimApi({ sessions: [SESSION], devices: [DEVICE] }),
    Router.memory({ routes: AppRoute, url: `/app/localhost/sessions/${SESSION.id}` }),
    TestHtmlHost.layer({ measure: () => VIEWPORT })
  ).pipe(Layer.provideMerge(TestHost.layer()))

const recordingEnv = () =>
  Layer.mergeAll(
    memorySimApi({
      sessions: [],
      devices: [DEVICE],
      recordings: [REC],
      recordingMarkers: { [REC.id]: [{ t: 1, kind: "open", label: "open app", ok: true }] }
    }),
    Router.memory({ routes: AppRoute, url: `/app/localhost/recordings/${REC.id}` }),
    TestHtmlHost.layer({ measure: () => VIEWPORT })
  ).pipe(Layer.provideMerge(TestHost.layer()))

layer(sessionEnv(), { buildPerTest: true })("SessionPage mobile default zoom", (it) => {
  it.effect("defaults to 125% zoom on phone viewports", () =>
    withPhoneViewport(
      Effect.gen(function*() {
        const play = yield* HtmlPlay.make(SessionPage, { id: SESSION.id })
        const reset = HtmlLocator.role("button", { name: "Reset zoom" })
        yield* play.expect(reset).toHaveText("125%")
        yield* play.expect(Locator.className("is-zoomed")).toExist()
        yield* play.expect(Locator.className("device")).toHaveStyle({ "--zoom": "1.25" })
      })
    ))
})

layer(recordingEnv(), { buildPerTest: true })("RecordingPlayerPage mobile default zoom", (it) => {
  it.effect("starts the replay at 100% on phone viewports (frame is sized to fit)", () =>
    withPhoneViewport(
      Effect.gen(function*() {
        const play = yield* HtmlPlay.make(RecordingPlayerPage, { id: REC.id, initialTime: null })
        yield* play.expect(HtmlLocator.role("button", { name: "Reset zoom" })).toHaveText("100%")
        yield* play.expect(Locator.className("player-video-frame")).toHaveStyle({ "--zoom": "1" })
      })
    ))
})
