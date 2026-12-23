// @vitest-environment happy-dom
import { assert, describe, it } from "@effect/vitest"
import { Effect, Layer } from "effect"
import { Router } from "effect/ui"
import { HtmlLocator, HtmlPlay } from "effect/ui/html/testing"
import { Locator, TestHost } from "effect/ui/testing"
import { AppNoDeps } from "../src/App.ts"
import { RefreshHost, SwitchHost } from "../src/api/commands.ts"
import { GetHost } from "../src/api/queries.ts"
import { AppRoute } from "../src/routes.ts"
import { memorySimApi } from "./memorySimApi.ts"

const Env = (url: string) =>
  Layer.mergeAll(
    Layer.mergeAll(GetHost.layer, SwitchHost.layer, RefreshHost.layer).pipe(
      Layer.provideMerge(memorySimApi({ sessions: [], devices: [] }))
    ),
    Router.memory({ routes: AppRoute, url })
  ).pipe(Layer.provideMerge(TestHost.layer()))

describe("Settings route", () => {
  it.effect("navigates to settings from the topbar gear button", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(AppNoDeps, Router.props(AppRoute))
      const router = yield* Router.Router
      yield* play.expect(HtmlLocator.role("button", { name: "Settings" })).toExist()
      yield* play.click(HtmlLocator.role("button", { name: "Settings" }))
      assert.strictEqual(router.location().route._tag, "Settings")
      assert.strictEqual(router.location().url, "/app/localhost/settings")
      yield* play.expect(HtmlLocator.role("heading", { name: "Settings" })).toExist()
      yield* play.expect(Locator.text("Host info")).toExist()
    }).pipe(Effect.provide(Env("/app"))))
})
