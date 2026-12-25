// @vitest-environment happy-dom
import { assert, describe, it } from "@effect/vitest"
import { Effect, Layer } from "effect"
import { HtmlLocator, HtmlPlay } from "effect/ui/html/testing"
import { Locator, TestHost } from "effect/ui/testing"
import { getActiveHost, listRemoteHosts, setActiveHost } from "../src/api/host.ts"
import { APP_VERSION } from "../src/changelog.ts"
import { SettingsPage } from "../src/pages/SettingsPage.ts"
import { health as defaultHealth, memorySimApi } from "./memorySimApi.ts"

const setUrl = (url: string) => {
  ;(window as unknown as { happyDOM: { setURL(value: string): void } }).happyDOM.setURL(url)
}

const Env = (overrides: Partial<Parameters<typeof memorySimApi>[0]> = {}) =>
  Layer.mergeAll(
    memorySimApi({ sessions: [], devices: [], ...overrides }),
    TestHost.layer()
  )

describe("SettingsPage", () => {
  it.effect("shows host config controls, saves retention, stepper and idle timeout", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(SettingsPage, {})
      yield* play.expect(HtmlLocator.role("heading", { name: "Settings" })).toExist()
      yield* play.expect(HtmlLocator.role("link", { name: "Back to app" })).toExist()
      yield* play.expect(Locator.text("App")).toExist()
      yield* play.expect(
        Locator.inside(Locator.className("settings-header-top"), HtmlLocator.role("heading", { name: "Settings" }))
      ).toExist()
      yield* play.expect(
        Locator.inside(Locator.className("settings-header-top"), HtmlLocator.role("link", { name: "Back to app" }))
      ).toExist()
      yield* play.expect(
        Locator.inside(Locator.className("settings-header"), Locator.text("Host behavior, recording retention, and capabilities."))
      ).toExist()
      yield* play.expect(
        Locator.inside(Locator.className("settings-header-top"), Locator.text("Host behavior, recording retention, and capabilities."))
      ).toBeAbsent()
      yield* play.expect(Locator.text("Session retention")).toExist()
      yield* play.click(HtmlLocator.role("button", { name: "14d" }))
      yield* play.expect(Locator.text("Saved")).toExist()

      yield* play.click(HtmlLocator.role("button", { name: "Increase max sessions" }))
      yield* play.expect(Locator.className("stepper-value")).toHaveText("5")

      yield* play.click(HtmlLocator.role("button", { name: "1h" }))
      yield* play.expect(HtmlLocator.role("button", { name: "1h" })).toExist()
      yield* play.expect(Locator.text(`v${APP_VERSION}`)).toExist()
      yield* play.expect(Locator.text("Video stream")).toExist()
      yield* play.expect(Locator.text("Session rename")).toExist()
      yield* play.expect(Locator.text("WS RPC")).toExist()
      yield* play.expect(Locator.text("UI snapshot")).toExist()
      yield* play.expect(Locator.text("videoWs")).toBeAbsent()
      yield* play.expect(Locator.text("renameSession")).toBeAbsent()
    }).pipe(Effect.provide(Env())))

  it.effect("wires recording resolution, frame rate and warm simulator pool to /api/config", () => {
    const patches: Array<unknown> = []
    return Effect.gen(function*() {
      const play = yield* HtmlPlay.make(SettingsPage, {})
      yield* play.expect(Locator.text("Recording resolution")).toExist()
      yield* play.expect(Locator.text("Recording frame rate")).toExist()
      yield* play.expect(Locator.text("Warm simulator pool")).toExist()
      yield* play.expect(
        Locator.text("Keep simulators booted in the background so new sessions start instantly (keep Off on laptops)")
      ).toExist()

      const resolutionGroup = HtmlLocator.role("group", { name: "Recording resolution" })
      const fpsGroup = HtmlLocator.role("group", { name: "Recording frame rate" })
      const warmGroup = HtmlLocator.role("group", { name: "Warm simulator pool" })
      yield* play.expect(resolutionGroup).toExist()
      yield* play.expect(Locator.inside(resolutionGroup, HtmlLocator.role("button", { name: "720p" })))
        .toHaveAttribute("aria-pressed", "true")
      yield* play.expect(Locator.inside(fpsGroup, HtmlLocator.role("button", { name: "30 fps" })))
        .toHaveAttribute("aria-pressed", "true")
      yield* play.expect(Locator.inside(warmGroup, HtmlLocator.role("button", { name: "Off (0)" })))
        .toHaveAttribute("aria-pressed", "true")

      yield* play.click(Locator.inside(resolutionGroup, HtmlLocator.role("button", { name: "Source" })))
      yield* play.expect(Locator.inside(resolutionGroup, HtmlLocator.role("button", { name: "Source" })))
        .toHaveAttribute("aria-pressed", "true")
      yield* play.click(Locator.inside(fpsGroup, HtmlLocator.role("button", { name: "60 fps" })))
      yield* play.expect(Locator.inside(fpsGroup, HtmlLocator.role("button", { name: "60 fps" })))
        .toHaveAttribute("aria-pressed", "true")
      yield* play.click(Locator.inside(warmGroup, HtmlLocator.role("button", { name: "2" })))
      yield* play.expect(Locator.inside(warmGroup, HtmlLocator.role("button", { name: "2" })))
        .toHaveAttribute("aria-pressed", "true")

      assert.deepStrictEqual(patches, [
        { recordingResolution: "original" },
        { recordingFps: 60 },
        { warmPoolSize: 2 }
      ])
      const savedConfig = play.root.model()
      assert.isDefined(savedConfig)
      assert.strictEqual(savedConfig!.resolutionOverride, "original")
      assert.strictEqual(savedConfig!.fpsOverride, 60)
      assert.strictEqual(savedConfig!.warmPoolOverride, 2)
    }).pipe(
      Effect.provide(
        Env({
          config: { recordingResolution: "720p", recordingFps: 30, warmPoolSize: 0 },
          onConfig: (patch) => patches.push(patch)
        })
      )
    )
  })

  it.effect("toggles Record sessions by default", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(SettingsPage, {})
      const toggle = HtmlLocator.role("switch", { name: "Record sessions by default" })
      yield* play.expect(toggle).toHaveAttribute("aria-checked", "false")
      yield* play.click(toggle)
      yield* play.expect(HtmlLocator.role("switch", { name: "Record sessions by default" }))
        .toHaveAttribute("aria-checked", "true")
      yield* play.expect(Locator.text("Saved")).toExist()
    }).pipe(Effect.provide(Env())))

  it.effect("removes the active remote host after confirmation and switches to the next saved host", () =>
    Effect.gen(function*() {
      localStorage.clear()
      setUrl("https://mote.now/app/settings")
      const primary = { name: "mac-mini", url: "https://sim.example.com", token: "t1" }
      const secondary = { name: "studio", url: "https://studio.example.com", token: "t2" }
      localStorage.setItem("mote.hosts", JSON.stringify([primary, secondary]))
      setActiveHost(primary)
      const play = yield* HtmlPlay.make(SettingsPage, {})
      yield* play.expect(HtmlLocator.role("heading", { name: "Danger zone" })).toExist()
      yield* play.expect(HtmlLocator.role("button", { name: "Remove Host" })).toExist()
      yield* play.click(HtmlLocator.role("button", { name: "Remove Host" }))
      yield* play.expect(Locator.text("Remove mac-mini?")).toExist()
      yield* play.click(HtmlLocator.role("button", { name: "Cancel" }))
      yield* play.expect(HtmlLocator.role("button", { name: "Delete Host" })).toBeAbsent()
      yield* play.click(HtmlLocator.role("button", { name: "Remove Host" }))
      yield* play.click(HtmlLocator.role("button", { name: "Delete Host" }))
      assert.deepStrictEqual(listRemoteHosts(), [secondary])
      assert.deepStrictEqual(getActiveHost(), secondary)
    }).pipe(
      Effect.ensuring(
        Effect.sync(() => {
          localStorage.clear()
          setUrl("http://localhost:3000/")
        })
      ),
      Effect.provide(Env({ connection: { name: "mac-mini", url: "https://sim.example.com", token: "t1" } }))
    ))

  it.effect("clears the active host when the last saved host is removed", () =>
    Effect.gen(function*() {
      localStorage.clear()
      setUrl("https://mote.now/app/settings")
      const only = { name: "mac-mini", url: "https://sim.example.com", token: "t1" }
      localStorage.setItem("mote.hosts", JSON.stringify([only]))
      setActiveHost(only)
      const play = yield* HtmlPlay.make(SettingsPage, {})
      yield* play.click(HtmlLocator.role("button", { name: "Remove Host" }))
      yield* play.click(HtmlLocator.role("button", { name: "Delete Host" }))
      assert.deepStrictEqual(listRemoteHosts(), [])
      assert.isNull(getActiveHost())
    }).pipe(
      Effect.ensuring(
        Effect.sync(() => {
          localStorage.clear()
          setUrl("http://localhost:3000/")
        })
      ),
      Effect.provide(Env({ connection: { name: "mac-mini", url: "https://sim.example.com", token: "t1" } }))
    ))

  it.effect("shows the trimmed entry footer with version and GitHub", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(SettingsPage, {})
      yield* play.expect(Locator.text(`v${APP_VERSION} · GitHub`)).toExist()
      yield* play.expect(HtmlLocator.role("link", { name: "GitHub" }))
        .toHaveAttribute("href", "https://github.com/butttons/mote")
    }).pipe(Effect.provide(Env())))

  it.effect("persists Mote Cloud URL and upload token in localStorage with reveal toggle", () =>
    Effect.gen(function*() {
      localStorage.clear()
      const play = yield* HtmlPlay.make(SettingsPage, {})
      yield* play.expect(HtmlLocator.role("heading", { name: "Mote Cloud" })).toExist()
      yield* play.expect(
        Locator.text("Optional self-hosted Cloudflare Worker for public /r/:id replay links.")
      ).toExist()
      const urlInput = HtmlLocator.role("textbox", { name: "Cloud URL" })
      const tokenInput = HtmlLocator.role("textbox", { name: "Upload token" })
      yield* play.expect(urlInput).toHaveAttribute("placeholder", "https://cloud.mote.now")
      yield* play.expect(tokenInput).toHaveAttribute("type", "password")
      yield* play.type(urlInput, "https://cloud.example.com")
      yield* play.type(tokenInput, "secret-token")
      assert.strictEqual(localStorage.getItem("mote_cloud_url"), "https://cloud.example.com")
      assert.strictEqual(localStorage.getItem("mote_cloud_token"), "secret-token")
      yield* play.click(HtmlLocator.role("button", { name: "Show upload token" }))
      yield* play.expect(tokenInput).toHaveAttribute("type", "text")
      yield* play.click(HtmlLocator.role("button", { name: "Hide upload token" }))
      yield* play.expect(tokenInput).toHaveAttribute("type", "password")
    }).pipe(
      Effect.ensuring(Effect.sync(() => localStorage.clear())),
      Effect.provide(Env())
    ))

  it.effect("shows host vitals and runs recover host and restart daemon actions", () => {
    const recoverCalls: Array<unknown> = []
    let restartCalls = 0
    return Effect.gen(function*() {
      const play = yield* HtmlPlay.make(SettingsPage, {})
      yield* play.expect(HtmlLocator.role("heading", { name: "Host Health & Recovery" })).toExist()
      yield* play.expect(Locator.text("Disk free")).toExist()
      yield* play.expect(Locator.text("42.0 GB of 500.0 GB")).toExist()
      yield* play.expect(Locator.text("Memory pressure")).toExist()
      yield* play.expect(Locator.text("warn")).toExist()

      yield* play.click(HtmlLocator.role("button", { name: "Recover host" }))
      yield* play.expect(
        Locator.text("Stopped 1 session · Removed 3 leftover simulators · Freed 256 MB")
      ).toExist()
      assert.deepStrictEqual(recoverCalls, [{ force: false, pruneBuildCache: true }])

      yield* play.click(HtmlLocator.role("button", { name: "Restart daemon" }))
      yield* play.expect(Locator.text("Restarting daemon…")).toExist()
      assert.strictEqual(restartCalls, 1)
    }).pipe(
      Effect.provide(
        Env({
          health: {
            ...defaultHealth,
            vitals: {
              diskFreeBytes: 42 * 1024 ** 3,
              diskTotalBytes: 500 * 1024 ** 3,
              memoryPressure: "warn"
            }
          },
          onRecoverHost: (options) => {
            recoverCalls.push(options)
            return {
              ok: true,
              stoppedSessions: 1,
              reapedClones: 3,
              freedCacheBytes: 256 * 1024 * 1024,
              simServiceReset: false
            }
          },
          onRestartHost: () => {
            restartCalls++
            return { ok: true, restarting: true }
          }
        })
      )
    )
  })
})
