// @vitest-environment happy-dom
import { assert, beforeEach, describe, it } from "@effect/vitest"
import { Effect, Layer } from "effect"
import { Router } from "effect/ui"
import { HtmlLocator, HtmlPlay } from "effect/ui/html/testing"
import { Locator, TestHost } from "effect/ui/testing"
import { vi } from "vitest"
import { AppNoDeps, UPDATE_AVAILABLE_TOOLTIP } from "../src/App.ts"
import { RefreshHost, SwitchHost } from "../src/api/commands.ts"
import { GetHost } from "../src/api/queries.ts"
import { CURRENT_BUILD_ID } from "../src/api/versionCheck.ts"
import { AppRoute } from "../src/routes.ts"
import { device, memorySimApi, session } from "./memorySimApi.ts"

const setUrl = (url: string) => {
  ;(window as unknown as { happyDOM: { setURL(value: string): void } }).happyDOM.setURL(url)
}

const seed = {
  sessions: [session({ id: "abc123", name: "tap-swipe", platform: "ios", status: "running" })],
  devices: [device({ id: "iphone-17-pro", platform: "ios", name: "Test Device" })]
}

const Env = (url: string) =>
  Layer.mergeAll(
    Layer.mergeAll(GetHost.layer, SwitchHost.layer, RefreshHost.layer).pipe(
      Layer.provideMerge(memorySimApi(seed))
    ),
    Router.memory({ routes: AppRoute, url })
  ).pipe(Layer.provideMerge(TestHost.layer()))

const mockVersionFetch = (buildIds: ReadonlyArray<string>) => {
  const calls: Array<{ readonly url: string; readonly init: RequestInit | undefined }> = []
  const original = globalThis.fetch
  const fetchImpl = async (input: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(input), init })
    const buildId = buildIds[Math.min(calls.length - 1, buildIds.length - 1)] ?? CURRENT_BUILD_ID
    return {
      ok: true,
      json: async () => ({ version: "0.1.0", buildId })
    } as Response
  }
  globalThis.fetch = fetchImpl as typeof fetch
  return {
    calls,
    restore: () => {
      globalThis.fetch = original
    }
  }
}

beforeEach(() => {
  localStorage.clear()
  setUrl("http://localhost:3000/")
})

describe("App update availability", () => {
  it.effect("checks /version.json on boot and shows the update dot when buildId differs", () => {
    const mock = mockVersionFetch(["next-build"])
    return Effect.gen(function*() {
      const play = yield* HtmlPlay.make(AppNoDeps, Router.props(AppRoute))
      yield* play.expect(Locator.className("version-update-dot")).toExist()
      const pill = HtmlLocator.role("button", { name: UPDATE_AVAILABLE_TOOLTIP })
      yield* play.expect(pill).toExist()
      yield* play.expect(pill).toHaveAttribute("title", UPDATE_AVAILABLE_TOOLTIP)
      yield* play.expect(pill).toHaveAttribute("aria-label", UPDATE_AVAILABLE_TOOLTIP)
      assert.strictEqual(mock.calls.length, 1)
      assert.match(mock.calls[0]!.url, /^\/version\.json\?t=\d+$/)
      assert.deepStrictEqual(mock.calls[0]!.init, { cache: "no-store" })
    }).pipe(
      Effect.ensuring(Effect.sync(() => mock.restore())),
      Effect.provide(Env("/app"))
    )
  })

  it.effect("re-checks when the tab becomes visible again without polling", () => {
    const mock = mockVersionFetch([CURRENT_BUILD_ID, "next-build"])
    return Effect.gen(function*() {
      const play = yield* HtmlPlay.make(AppNoDeps, Router.props(AppRoute))
      yield* play.expect(Locator.className("version-update-dot")).toBeAbsent()
      assert.strictEqual(mock.calls.length, 1)

      yield* TestHost.setVisible(false)
      yield* TestHost.settle
      assert.strictEqual(mock.calls.length, 1)

      yield* TestHost.setVisible(true)
      yield* play.expect(Locator.className("version-update-dot")).toExist()
      assert.strictEqual(mock.calls.length, 2)
    }).pipe(
      Effect.ensuring(Effect.sync(() => mock.restore())),
      Effect.provide(Env("/app"))
    )
  })

  it.effect("reloads the page when the update pill is clicked", () => {
    const mock = mockVersionFetch(["next-build"])
    const reload = vi.spyOn(window.location, "reload").mockImplementation(() => undefined)
    return Effect.gen(function*() {
      const play = yield* HtmlPlay.make(AppNoDeps, Router.props(AppRoute))
      yield* play.click(HtmlLocator.role("button", { name: UPDATE_AVAILABLE_TOOLTIP }))
      assert.strictEqual(reload.mock.calls.length, 1)
      yield* play.expect(HtmlLocator.role("dialog", { name: "Changelog" })).toBeAbsent()
    }).pipe(
      Effect.ensuring(Effect.sync(() => {
        reload.mockRestore()
        mock.restore()
      })),
      Effect.provide(Env("/app"))
    )
  })
})
