// @vitest-environment happy-dom
import { beforeEach, describe, it } from "@effect/vitest"
import { Effect, Layer } from "effect"
import { HtmlLocator, HtmlPlay } from "effect/ui/html/testing"
import { TestHost } from "effect/ui/testing"
import { Locator } from "effect/ui/testing"
import { HostSwitcher } from "../src/components/HostSwitcher.ts"
import { memorySimApi } from "./memorySimApi.ts"
const setUrl = (url: string) => {
  ;(window as unknown as { happyDOM: { setURL(value: string): void } }).happyDOM.setURL(url)
}

beforeEach(() => {
  localStorage.clear()
  setUrl("http://localhost:3000/")
})

describe("HostSwitcher on a remote origin", () => {
  it.effect("shows an unconnected state with no This host option and offers the localhost:6080 preset", () =>
    Effect.gen(function*() {
      setUrl("https://mote.now/app")
      const play = yield* HtmlPlay.make(HostSwitcher, { active: null })

      yield* play.expect(Locator.text("This host")).toBeAbsent()
      yield* play.expect(Locator.text("No host connected")).toExist()
      yield* play.expect(HtmlLocator.role("button", { name: "Add localhost:6080" })).toExist()
      yield* play.expect(HtmlLocator.role("button", { name: "Pair device (QR)" })).toBeAbsent()
    }).pipe(Effect.provide(Layer.mergeAll(TestHost.layer(), memorySimApi({ sessions: [], devices: [] })))))
})
