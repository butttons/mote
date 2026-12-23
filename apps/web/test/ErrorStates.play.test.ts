// @vitest-environment happy-dom
import { assert, beforeEach, describe, it, layer } from "@effect/vitest"
import { Effect, Layer } from "effect"
import { Router } from "effect/ui"
import { HtmlLocator, HtmlPlay, TestHtmlHost } from "effect/ui/html/testing"
import { Locator, TestHost } from "effect/ui/testing"
import { AppNoDeps } from "../src/App.ts"
import { RefreshHost, SwitchHost } from "../src/api/commands.ts"
import { CLOUD_URL_STORAGE_KEY } from "../src/api/cloudReplay.ts"
import { GetHost } from "../src/api/queries.ts"
import { RecordingPlayerPage } from "../src/pages/RecordingPlayerPage.ts"
import { SessionPage } from "../src/pages/SessionPage.ts"
import { AppRoute } from "../src/routes.ts"
import { device, memorySimApi, recording, T0 } from "./memorySimApi.ts"

const VIEWPORT = { left: 0, top: 0, width: 400, height: 18, right: 400, bottom: 18, x: 0, y: 0 }

const setUrl = (url: string) => {
  ;(window as unknown as { happyDOM: { setURL(value: string): void } }).happyDOM.setURL(url)
}

const hostEnv = (seed: Parameters<typeof memorySimApi>[0], url: string) =>
  Layer.mergeAll(
    memorySimApi(seed),
    Router.memory({ routes: AppRoute, url }),
    TestHtmlHost.layer({ measure: () => VIEWPORT })
  ).pipe(Layer.provideMerge(TestHost.layer()))

const appEnv = (seed: Parameters<typeof memorySimApi>[0], url: string) =>
  Layer.mergeAll(
    Layer.mergeAll(GetHost.layer, SwitchHost.layer, RefreshHost.layer).pipe(
      Layer.provideMerge(memorySimApi(seed))
    ),
    Router.memory({ routes: AppRoute, url }),
    TestHtmlHost.layer({ measure: () => VIEWPORT })
  ).pipe(Layer.provideMerge(TestHost.layer()))

const jsonResponse = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" }
  })

const withFetch = <A, E, R>(
  impl: (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>,
  effect: Effect.Effect<A, E, R>
) =>
  Effect.acquireUseRelease(
    Effect.sync(() => {
      const original = globalThis.fetch
      globalThis.fetch = impl as typeof fetch
      return original
    }),
    () => effect,
    (original) => Effect.sync(() => { globalThis.fetch = original })
  )

beforeEach(() => {
  localStorage.clear()
  setUrl("http://localhost:3000/")
})

const MISSING_SESSION = "sess_missing404"

layer(
  hostEnv(
    {
      sessions: [],
      devices: [device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro" })],
      recordings: [recording({ id: MISSING_SESSION, name: "gone-flow", platform: "ios" })]
    },
    `/app/localhost/sessions/${MISSING_SESSION}`
  ),
  { buildPerTest: true }
)("404 session state", (it) => {
  it.effect("renders a clean not-found card with host name, View Recording, and Back to Sessions", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(SessionPage, { id: MISSING_SESSION })
      yield* play.expect(HtmlLocator.role("heading", { name: "Session not found" })).toExist()
      yield* play.expect(
        Locator.text(
          `Session ${MISSING_SESSION} does not exist on Localhost, or it may have already ended.`
        )
      ).toExist()
      const viewRecording = HtmlLocator.role("link", { name: "View Recording" })
      yield* play.expect(viewRecording).toExist()
      yield* play.expect(viewRecording).toHaveAttribute("href", `/app/localhost/recordings/${MISSING_SESSION}`)
      const back = HtmlLocator.role("link", { name: "Back to Sessions" })
      yield* play.expect(back).toExist()
      yield* play.expect(back).toHaveAttribute("href", "/app/localhost/sessions")
      yield* play.expect(Locator.text("Session unavailable")).toBeAbsent()
    }))
})

layer(
  hostEnv(
    {
      sessions: [],
      devices: [device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro" })],
      recordings: []
    },
    `/app/localhost/sessions/${MISSING_SESSION}`
  ),
  { buildPerTest: true }
)("404 session state (no recording)", (it) => {
  it.effect("omits View Recording when no recording exists for the session id", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(SessionPage, { id: MISSING_SESSION })
      yield* play.expect(HtmlLocator.role("heading", { name: "Session not found" })).toExist()
      yield* play.expect(HtmlLocator.role("link", { name: "View Recording" })).toBeAbsent()
      yield* play.expect(HtmlLocator.role("link", { name: "Back to Sessions" })).toExist()
    }))
})

layer(
  hostEnv(
    {
      sessions: [],
      devices: [device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro" })],
      recordings: []
    },
    "/app/localhost/recordings/rec_missing404"
  ),
  { buildPerTest: true }
)("404 recording state", (it) => {
  it.effect("renders a clean Recording not found card with Back to Recordings", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(RecordingPlayerPage, { id: "rec_missing404", initialTime: null })
      yield* play.expect(HtmlLocator.role("heading", { name: "Recording not found" })).toExist()
      yield* play.expect(
        Locator.text(
          "Recording rec_missing404 does not exist on Localhost, or it may have been deleted or expired."
        )
      ).toExist()
      const back = HtmlLocator.role("link", { name: "Back to Recordings" })
      yield* play.expect(back).toExist()
      yield* play.expect(back).toHaveAttribute("href", "/app/localhost/recordings")
      yield* play.expect(Locator.text("Recording unavailable")).toBeAbsent()
      yield* play.expect(Locator.className("player-skeleton-phone")).toBeAbsent()
    }))
})

const COUNTED_REC = recording({
  id: "rec_counted",
  name: "counted-ended-flow",
  platform: "ios",
  device: "iPhone 17 Pro",
  durationSec: 30,
  expiresAt: new Date(T0 + 5 * 86_400_000).toISOString()
})
const endedCounts = { sessions: 0, activity: 0, screenshots: 0, recordings: 0 }

layer(
  hostEnv(
    {
      sessions: [],
      devices: [device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro" })],
      recordings: [COUNTED_REC],
      recordingMarkers: { [COUNTED_REC.id]: [{ t: 1.2, kind: "open", label: "open com.example.app", ok: true }] },
      onSession: () => { endedCounts.sessions++ },
      onActivity: () => { endedCounts.activity++ },
      onScreenshots: () => { endedCounts.screenshots++ },
      onRecording: () => { endedCounts.recordings++ }
    },
    `/app/localhost/recordings/${COUNTED_REC.id}`
  ),
  { buildPerTest: true }
)("ended recording fetches", (it) => {
  it.effect("does not fire live-session, activity, or screenshots fetches", () =>
    Effect.gen(function*() {
      endedCounts.sessions = 0
      endedCounts.activity = 0
      endedCounts.screenshots = 0
      endedCounts.recordings = 0
      const play = yield* HtmlPlay.make(RecordingPlayerPage, { id: COUNTED_REC.id, initialTime: null })
      yield* play.expect(HtmlLocator.role("heading", { name: "counted-ended-flow" })).toExist()
      assert.isAtLeast(endedCounts.recordings, 1)
      assert.strictEqual(endedCounts.sessions, 0)
      assert.strictEqual(endedCounts.activity, 0)
      assert.strictEqual(endedCounts.screenshots, 0)
    }))
})

describe("404 shared replay state", () => {
  it.effect("renders Recording not found with Back to Recordings on /r/:domain/:id", () => {
    localStorage.setItem(CLOUD_URL_STORAGE_KEY, "https://cloud.test")
    setUrl("https://mote.now/r/cloud.test/replay_missing404")
    return withFetch(
      async (input) => {
        const url = String(input)
        if (url.startsWith("/version.json")) return jsonResponse(null, 404)
        return jsonResponse({ error: "not found" }, 404)
      },
      Effect.gen(function*() {
        const play = yield* HtmlPlay.make(AppNoDeps, Router.props(AppRoute))
        yield* play.expect(HtmlLocator.role("heading", { name: "Recording not found" })).toExist()
        const back = HtmlLocator.role("link", { name: "Back to Recordings" })
        yield* play.expect(back).toExist()
        yield* play.expect(back).toHaveAttribute("href", "/app/localhost/recordings")
        yield* play.expect(Locator.className("player-skeleton-phone")).toBeAbsent()
      }).pipe(
        Effect.provide(
          appEnv(
            {
              sessions: [],
              devices: [device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro" })],
              connection: null,
              health: null
            },
            "/r/cloud.test/replay_missing404"
          )
        )
      )
    )
  })
})
