// @vitest-environment happy-dom
import { readFileSync } from "node:fs"
import { resolve } from "node:path"
import { assert, describe, it } from "@effect/vitest"
import { Effect, Layer } from "effect"
import { Router } from "effect/ui"
import { HtmlLocator, HtmlPlay } from "effect/ui/html/testing"
import { Locator, TestHost } from "effect/ui/testing"
import { AppNoDeps } from "../src/App.ts"
import { RefreshHost, SwitchHost } from "../src/api/commands.ts"
import { GetHost } from "../src/api/queries.ts"
import { AppRoute } from "../src/routes.ts"
import { THEME_STORAGE_KEY } from "../src/theme.ts"
import { memorySimApi } from "./memorySimApi.ts"

const webRoot = resolve(import.meta.dirname, "..")

const Env = (url: string) =>
  Layer.mergeAll(
    Layer.mergeAll(GetHost.layer, SwitchHost.layer, RefreshHost.layer).pipe(
      Layer.provideMerge(memorySimApi({ sessions: [], devices: [] }))
    ),
    Router.memory({ routes: AppRoute, url })
  ).pipe(Layer.provideMerge(TestHost.layer()))

describe("Legal routes", () => {
  it.effect("renders /terms with license terms, user responsibility, and GitHub Issues contact", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(AppNoDeps, Router.props(AppRoute))
      yield* play.expect(HtmlLocator.role("heading", { name: "Terms of Service" })).toExist()
      yield* play.expect(HtmlLocator.role("link", { name: "mote home" })).toExist()
      yield* play.expect(HtmlLocator.role("link", { name: "Back to home" })).toExist()
      yield* play.expect(Locator.text("License (MIT)")).toExist()
      yield* play.expect(Locator.text("Your responsibility")).toExist()
      yield* play.expect(
        HtmlLocator.role("link", { name: "https://github.com/butttons/mote/issues" })
      ).toExist()
    }).pipe(Effect.provide(Env("/terms"))))

  it.effect("renders /privacy with client-side, direct daemon connection, localStorage, and analytics disclosures", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(AppNoDeps, Router.props(AppRoute))
      yield* play.expect(HtmlLocator.role("heading", { name: "Privacy Policy" })).toExist()
      yield* play.expect(Locator.text("A static, client-side app")).toExist()
      yield* play.expect(Locator.text("Direct connections to your own host")).toExist()
      yield* play.expect(Locator.text("Data stored in your browser")).toExist()
      yield* play.expect(Locator.text("Analytics")).toExist()
      yield* play.expect(Locator.text("cookie-free pageview and feature-usage events")).toExist()
      yield* play.expect(
        HtmlLocator.role("link", { name: "https://github.com/butttons/mote/issues" })
      ).toExist()
    }).pipe(Effect.provide(Env("/privacy"))))

  it.effect("toggles light/dark theme from the legal header button and updates aria-label", () =>
    Effect.gen(function*() {
      localStorage.setItem(THEME_STORAGE_KEY, "dark")
      document.documentElement.dataset.theme = "dark"
      try {
        const play = yield* HtmlPlay.make(AppNoDeps, Router.props(AppRoute))
        const toLight = HtmlLocator.role("button", { name: "Switch to light mode" })
        const toDark = HtmlLocator.role("button", { name: "Switch to dark mode" })
        yield* play.expect(toLight).toExist()

        yield* play.click(toLight)
        assert.strictEqual(document.documentElement.dataset.theme, "light")
        assert.strictEqual(localStorage.getItem(THEME_STORAGE_KEY), "light")
        yield* play.expect(toDark).toExist()

        yield* play.click(toDark)
        assert.strictEqual(document.documentElement.dataset.theme, "dark")
        assert.strictEqual(localStorage.getItem(THEME_STORAGE_KEY), "dark")
        yield* play.expect(toLight).toExist()
      } finally {
        localStorage.removeItem(THEME_STORAGE_KEY)
      }
    }).pipe(Effect.provide(Env("/terms"))))

  it("links Terms and Privacy from the landing page footer", () => {
    const landingHtml = readFileSync(resolve(webRoot, "src/landing.html"), "utf8")
    const footer = landingHtml.slice(landingHtml.indexOf('<footer class="footer">'))
    assert.include(footer, '<a href="/terms">Terms</a>')
    assert.include(footer, '<a href="/privacy">Privacy</a>')
  })
})
