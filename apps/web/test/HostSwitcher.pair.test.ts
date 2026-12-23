// @vitest-environment happy-dom
import { assert, describe, it } from "@effect/vitest"
import { Effect, Layer } from "effect"
import * as QRCode from "qrcode"
import { HtmlLocator, HtmlPlay } from "effect/ui/html/testing"
import { Locator, TestHost } from "effect/ui/testing"
import { HostSwitcher } from "../src/components/HostSwitcher.ts"
import { currentOrigin, pairingLinkForHost, parsePairingHash } from "../src/api/pairing.ts"
import { health as defaultHealth, memorySimApi } from "./memorySimApi.ts"

const host = { name: "mac-mini", url: "https://sim.example.com", token: "secret-token" }

describe("HostSwitcher pair device QR modal", () => {
  it.effect("opens the QR modal with an SVG code and copyable pairing link", () =>
    Effect.gen(function*() {
      localStorage.clear()
      const play = yield* HtmlPlay.make(HostSwitcher, { active: host })

      yield* play.click(HtmlLocator.role("button", { name: "Pair device (QR)" }))
      yield* play.expect(HtmlLocator.role("dialog", { name: "Pair device" })).toExist()

      const expectedLink = pairingLinkForHost(host, currentOrigin())
      assert.strictEqual(new URL(expectedLink).pathname, "/app")
      const expectedHash = new URL(expectedLink).hash
      assert.deepStrictEqual(parsePairingHash(expectedHash), {
        url: host.url,
        token: host.token,
        name: host.name
      })
      yield* play.expect(Locator.text(expectedLink)).toExist()
      yield* play.expect(
        Locator.text(
          "Scan with your phone camera to connect instantly. The token stays in the URL hash and never leaves your browser."
        )
      ).toExist()
      yield* play.expect(HtmlLocator.role("button", { name: "Copy pairing link" })).toExist()
      yield* play.expect(Locator.text("CLI / MCP (colleagues)")).toExist()
      yield* play.expect(
        Locator.text(`mote host add ${host.url} --name ${host.name} --token "$MOTE_AUTH_TOKEN"`)
      ).toExist()
      yield* play.expect(HtmlLocator.role("button", { name: "Copy CLI command" })).toExist()

      const svg = yield* Effect.promise(() =>
        QRCode.toString(expectedLink, { type: "svg", margin: 1, width: 240 })
      )
      const expectedSrc = `data:image/svg+xml;charset=utf-8,${encodeURIComponent(svg)}`
      yield* play.expect(HtmlLocator.role("img", { name: "Pairing QR code" }))
        .toHaveAttribute("src", expectedSrc)
    }).pipe(Effect.provide(Layer.mergeAll(TestHost.layer(), memorySimApi({ sessions: [], devices: [] })))))
})

describe("HostSwitcher capabilities", () => {
  it.effect("shows the version mismatch while leaving max sessions to Settings", () =>
    Effect.gen(function*() {
      localStorage.clear()
      localStorage.setItem("mote.hosts", JSON.stringify([host]))
      const play = yield* HtmlPlay.make(HostSwitcher, {
        active: host,
        health: { ...defaultHealth, version: "0.0.9" }
      })
      yield* play.expect(Locator.text("daemon v0.0.9")).toExist()
      yield* play.expect(HtmlLocator.role("button", { name: "Increase max sessions" })).toBeAbsent()
      yield* play.expect(Locator.text("Max sessions")).toBeAbsent()
    }).pipe(Effect.provide(Layer.mergeAll(TestHost.layer(), memorySimApi({ sessions: [], devices: [] })))))

  it.effect("leaves max sessions to Settings when config capability is missing", () =>
    Effect.gen(function*() {
      localStorage.clear()
      const play = yield* HtmlPlay.make(HostSwitcher, {
        active: host,
        health: { ...defaultHealth, capabilities: { videoWs: true, logs: true, renameSession: true } }
      })
      yield* play.expect(HtmlLocator.role("button", { name: "Increase max sessions" })).toBeAbsent()
      yield* play.expect(Locator.text("Max sessions")).toBeAbsent()
    }).pipe(Effect.provide(Layer.mergeAll(TestHost.layer(), memorySimApi({ sessions: [], devices: [] })))))
})
