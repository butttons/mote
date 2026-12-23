// @vitest-environment happy-dom
import { assert, beforeEach, describe, it } from "@effect/vitest"
import { Effect, Layer } from "effect"
import { Router } from "effect/ui"
import { HtmlLocator, HtmlPlay } from "effect/ui/html/testing"
import { Locator, TestHost } from "effect/ui/testing"
import { AppNoDeps } from "../src/App.ts"
import { RefreshHost, SwitchHost } from "../src/api/commands.ts"
import { getActiveHost, listRemoteHosts, saveRemoteHost, setActiveHost } from "../src/api/host.ts"
import { GetHost } from "../src/api/queries.ts"
import { AppRoute } from "../src/routes.ts"
import { device, memorySimApi, session } from "./memorySimApi.ts"

const setUrl = (url: string) => {
  ;(window as unknown as { happyDOM: { setURL(value: string): void } }).happyDOM.setURL(url)
}

const seed = {
  sessions: [session({ id: "abc123", name: "tap-swipe", platform: "ios", status: "running" })],
  devices: [device({ id: "iphone-17-pro", platform: "ios", name: "Test Device" })]
}

const Env = (url: string, overrides: Partial<Parameters<typeof memorySimApi>[0]> = {}) =>
  Layer.mergeAll(
    Layer.mergeAll(GetHost.layer, SwitchHost.layer, RefreshHost.layer).pipe(
      Layer.provideMerge(memorySimApi({ ...seed, ...overrides }))
    ),
    Router.memory({ routes: AppRoute, url })
  ).pipe(Layer.provideMerge(TestHost.layer()))

beforeEach(() => {
  localStorage.clear()
  setUrl("http://localhost:3000/")
})

describe("App shell", () => {
  it.effect("keeps the topbar to the wordmark and host controls", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(AppNoDeps, Router.props(AppRoute))
      yield* play.expect(HtmlLocator.role("link", { name: "mote home" })).toExist()
      yield* play.expect(HtmlLocator.role("navigation")).toBeAbsent()
      yield* play.expect(HtmlLocator.role("link", { name: "Sessions" })).toBeAbsent()
      yield* play.expect(HtmlLocator.role("link", { name: "Device Pool" })).toBeAbsent()
    }).pipe(Effect.provide(Env("/app"))))

  it.effect("switches hosts without a reload, invalidates queries, closes the switcher, and navigates to /app", () => {
    let hostReads = 0
    return Effect.gen(function*() {
      saveRemoteHost({ name: "mac-mini", url: "https://sim.example.com", token: "t" })
      setUrl("http://localhost:3000/app/localhost/sessions/abc123?foo=1#bar")
      const play = yield* HtmlPlay.make(AppNoDeps, Router.props(AppRoute))
      const router = yield* Router.Router
      yield* play.click(HtmlLocator.role("button", { name: "Switch host" }))
      yield* play.expect(HtmlLocator.role("dialog", { name: "Hosts" })).toExist()
      const before = hostReads
      yield* play.click(HtmlLocator.role("button", { name: /^mac-mini/ }))
      yield* play.expect(HtmlLocator.role("dialog", { name: "Hosts" })).toBeAbsent()
      assert.strictEqual(router.location().route._tag, "Sessions")
      assert.strictEqual(router.location().url, "/app/sim.example.com/sessions")
      // SPA navigation keeps the browser on the current document (no reload).
      assert.strictEqual(window.location.pathname, "/app/localhost/sessions/abc123")
      assert.strictEqual(window.location.search, "?foo=1")
      assert.strictEqual(window.location.hash, "#bar")
      assert.deepStrictEqual(getActiveHost(), { name: "mac-mini", url: "https://sim.example.com", token: "t" })
      assert.isAbove(hostReads, before)
      yield* play.expect(HtmlLocator.role("status", { name: /^mac-mini online/ })).toExist()
    }).pipe(Effect.provide(Env("/app/localhost/sessions/abc123", { onHost: () => { hostReads++ } })))
  })

  it.effect("invalidates session queries when switching hosts on the dashboard", () => {
    let sessionReads = 0
    return Effect.gen(function*() {
      saveRemoteHost({ name: "mac-mini", url: "https://sim.example.com", token: "t" })
      const play = yield* HtmlPlay.make(AppNoDeps, Router.props(AppRoute))
      yield* play.expect(HtmlLocator.role("article", { name: /tap-swipe/ })).toExist()
      const before = sessionReads
      yield* play.click(HtmlLocator.role("button", { name: "Switch host" }))
      yield* play.click(HtmlLocator.role("button", { name: /^mac-mini/ }))
      yield* play.expect(HtmlLocator.role("status", { name: /^mac-mini online/ })).toExist()
      assert.isAbove(sessionReads, before)
    }).pipe(Effect.provide(Env("/app", { onSessions: () => { sessionReads++ } })))
  })

  it.effect("renames the active host from Settings without reloading and refreshes GetHost and the host list", () => {
    const host = { name: "mac-mini", url: "https://sim.example.com", token: "t" }
    let hostReads = 0
    return Effect.gen(function*() {
      localStorage.setItem("mote.hosts", JSON.stringify([host]))
      setActiveHost(host)
      const play = yield* HtmlPlay.make(AppNoDeps, Router.props(AppRoute))
      const router = yield* Router.Router
      yield* play.expect(HtmlLocator.role("status", { name: /^mac-mini online/ })).toExist()
      yield* play.click(HtmlLocator.role("button", { name: "Settings" }))
      yield* play.type(HtmlLocator.role("textbox", { name: "Host nickname" }), "studio")
      const before = hostReads
      yield* play.click(HtmlLocator.role("button", { name: "Save host nickname" }))
      assert.deepStrictEqual(listRemoteHosts(), [{ ...host, name: "studio" }])
      assert.deepStrictEqual(getActiveHost(), { ...host, name: "studio" })
      yield* play.expect(HtmlLocator.role("status", { name: /^studio online/ })).toExist()
      assert.isAbove(hostReads, before)
      assert.strictEqual(router.location().route._tag, "Settings")
    }).pipe(Effect.provide(Env("/app", { connection: host, onHost: () => { hostReads++ } })))
  })

  it.effect("opens the changelog modal from the topbar version pill", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(AppNoDeps, Router.props(AppRoute))
      yield* play.click(HtmlLocator.role("button", { name: "Changelog" }))
      yield* play.expect(HtmlLocator.role("dialog", { name: "Changelog" })).toExist()
      yield* play.expect(HtmlLocator.role("heading", { name: "Changelog" })).toExist()
      yield* play.expect(Locator.text("Connected host capabilities are negotiated from GET /api/health.")).toExist()
    }).pipe(Effect.provide(Env("/app"))))
})
