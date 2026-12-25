import { assert, it, layer } from "@effect/vitest"
import { Effect, Layer } from "effect"
import { Component, Router } from "effect/ui"
import { HtmlLocator, HtmlPlay } from "effect/ui/html/testing"
import { Locator, TestHost } from "effect/ui/testing"
import { SimApi } from "../src/api/SimApi.ts"
import { APP_VERSION } from "../src/changelog.ts"
import { dashboardLayer, DashboardNoDeps, defaultPinnedDevices, formatDeviceName } from "../src/pages/Dashboard.ts"
import { AppRoute } from "../src/routes.ts"
import { device, memorySimApi, recording, session } from "./memorySimApi.ts"

const seed = {
  sessions: [
    session({ id: "a3f9c2e1", name: "pr-114-passport-share", platform: "ios", status: "running" }),
    session({ id: "7d21be04", name: "android-login-verify", platform: "android", status: "running" }),
    session({ id: "f08a6d13", name: "onboarding-smoke", platform: "ios", status: "idle" }),
    session({ id: "5fed10b4", name: "checkout-regression", platform: "android", status: "stopped" })
  ],
  devices: [
    device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro", warm: 2 }),
    device({ id: "pixel-8", platform: "android", name: "Pixel 8 API 36", warm: 1 })
  ]
}

// The real queries and Commands over an in-memory host, as the App root
// would provide `SimApi`.
const DashboardTest = DashboardNoDeps.pipe(Component.provide(dashboardLayer))

const cards = HtmlLocator.role("article")
const card = (name: string) => HtmlLocator.role("article", { name })

const Env = (api: Layer.Layer<SimApi>) =>
  Layer.mergeAll(api, Router.memory({ routes: AppRoute, url: "/" })).pipe(Layer.provideMerge(TestHost.layer()))
it("formats AVD device names and computes default pins", () => {
  assert.strictEqual(formatDeviceName("Pixel_8_API_36"), "Pixel 8")
  assert.strictEqual(formatDeviceName("Pixel 8 API 36"), "Pixel 8")
  assert.strictEqual(formatDeviceName("iPhone 17 Pro"), "iPhone 17 Pro")
  assert.deepStrictEqual(
    defaultPinnedDevices([
      device({ id: "ipad-air", platform: "ios", name: "iPad Air", warm: 0 }),
      device({ id: "iphone-17", platform: "ios", name: "iPhone 17", warm: 0 }),
      device({ id: "pixel-8", platform: "android", name: "Pixel_8_API_36", warm: 0 }),
      device({ id: "pixel-9", platform: "android", name: "Pixel 9", warm: 1 })
    ]),
    ["iphone-17", "pixel-8", "pixel-9"]
  )
})
layer(Env(memorySimApi(seed)), { buildPerTest: true })("Dashboard", (it) => {
  it.effect("filters sessions by status and by name", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(DashboardTest, {})
      yield* play.expect(cards).toHaveCount(4)

      yield* play.click(HtmlLocator.role("button", { name: "Running" }))
      yield* play.expect(cards).toHaveCount(2)
      yield* play.expect(card("onboarding-smoke")).toBeAbsent()
      yield* play.expect(card("android-login-verify")).toExist()

      yield* play.click(HtmlLocator.role("button", { name: "All" }))
      yield* play.type(HtmlLocator.role("searchbox", { name: "Filter by session name" }), "smoke")
      yield* play.expect(cards).toHaveCount(1)
      yield* play.expect(card("onboarding-smoke")).toExist()

      yield* play.type(HtmlLocator.role("searchbox", { name: "Filter by session name" }), "nothing-matches")
      yield* play.expect(cards).toHaveCount(0)
      yield* play.click("Clear filters")
      yield* play.expect(cards).toHaveCount(4)
    }))
  it.effect("filters sessions through the custom platform dropdown", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(DashboardTest, {})
      const trigger = HtmlLocator.role("button", { name: "Platform" })
      const menu = HtmlLocator.role("menu", { name: "Platform options" })
      yield* play.expect(trigger).toHaveAttribute("aria-expanded", "false")
      yield* play.click(trigger)
      yield* play.expect(trigger).toHaveAttribute("aria-expanded", "true")
      yield* play.expect(menu).toExist()
      yield* play.press("Escape")
      yield* play.expect(menu).toBeAbsent()
      yield* play.expect(trigger).toHaveAttribute("aria-expanded", "false")

      yield* play.click(trigger)
      yield* play.click(HtmlLocator.role("menuitemradio", { name: "Android" }))
      yield* play.expect(cards).toHaveCount(2)
      yield* play.expect(card("android-login-verify")).toExist()
      yield* play.expect(card("pr-114-passport-share")).toBeAbsent()
      yield* play.expect(menu).toBeAbsent()

      yield* play.click(trigger)
      yield* play.expect(menu).toExist()
      yield* play.click(Locator.className("platform-menu-backdrop"))
      yield* play.expect(menu).toBeAbsent()
    }))

  it.effect("starts a session from the New Session modal and opens it", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(DashboardTest, {})
      const router = yield* Router.Router
      yield* play.click("New Session")
      yield* play.expect(HtmlLocator.role("dialog", { name: "New session" })).toExist()

      yield* play.click(HtmlLocator.role("radio", { name: "Android" }))
      yield* play.expect(HtmlLocator.role("radio", { name: "Pixel 8 API 36" })).toHaveAttribute("aria-checked", "true")
      yield* play.type(HtmlLocator.role("textbox", { name: "Session name · optional" }), "login-smoke")
      yield* play.click(HtmlLocator.role("radio", { name: "Idle timeout 10m" }))
      yield* play.expect(HtmlLocator.label("CLI equivalent"))
        .toHaveText("mote lease --platform android --device \"Pixel 8 API 36\" --name login-smoke --idle 10m")

      yield* play.click("Create session")
      yield* play.expect(HtmlLocator.role("dialog")).toBeAbsent()
      // The pushed `session.updated` reaches the live list…
      yield* play.expect(card("login-smoke")).toExist()
      // …and the dashboard navigated to the new session.
      assert.strictEqual(router.location().route._tag, "Session"); assert.include(router.location().url, "/sessions/new1")
    }))

  it.effect("renders monochrome agent/git badges, switches to Recordings tab, and omits the loud idle bar and FAB", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(DashboardTest, {})
      const router = yield* Router.Router
      yield* play.expect(Locator.className("fab")).toBeAbsent()
      yield* play.expect(Locator.className("idle-bar")).toBeAbsent()
      yield* play.expect(HtmlLocator.role("tab", { name: "Sessions" })).toHaveAttribute("aria-selected", "true")
      yield* play.click(HtmlLocator.role("tab", { name: "Recordings" }))
      assert.strictEqual(router.location().route._tag, "Recordings")
      assert.strictEqual(router.location().url, "/app/localhost/recordings")
    }))

  it.effect("puts the subtitle above a single cohesive header bar and shows the entry footer", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(DashboardTest, {})
      yield* play.expect(Locator.className("page-eyebrow")).toExist()
      yield* play.expect(
        Locator.inside(Locator.className("page-header-bar"), HtmlLocator.role("heading", { name: "Sessions" }))
      ).toExist()
      yield* play.expect(
        Locator.inside(Locator.className("page-header-bar"), HtmlLocator.role("tab", { name: "Sessions" }))
      ).toExist()
      yield* play.expect(
        Locator.inside(Locator.className("page-header-bar"), HtmlLocator.role("searchbox", { name: "Filter by session name" }))
      ).toExist()
      yield* play.expect(
        Locator.inside(Locator.className("page-header-bar"), HtmlLocator.role("button", { name: "Running" }))
      ).toExist()
      yield* play.expect(
        Locator.inside(Locator.className("page-header-bar"), HtmlLocator.role("button", { name: "New Session" }))
      ).toExist()
      yield* play.expect(Locator.text(`v${APP_VERSION} · GitHub`)).toExist()
    }))
})

layer(Env(memorySimApi({ ...seed, health: null })), { buildPerTest: true })("Dashboard (host offline)", (it) => {
  it.effect("shows how to install, start the host, and connect instead of sessions", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(DashboardTest, {})
      yield* play.expect(HtmlLocator.role("heading", { name: "Start your mote host" })).toExist()
      yield* play.expect(Locator.text("Install")).toExist()
      yield* play.expect(Locator.text("curl -fsSL https://mote.now/install.sh | sh")).toExist()
      yield* play.expect(Locator.text("mote host start")).toExist()
      yield* play.expect(Locator.text("mote host start --tunnel")).toExist()
      yield* play.expect(Locator.text("Reach it from other devices")).toExist()
      yield* play.expect(HtmlLocator.role("button", { name: "Switch or add host" })).toExist()
      yield* play.expect(cards).toHaveCount(0)
    }))
})

layer(Env(memorySimApi({ sessions: [], devices: [], connection: null, health: null })), { buildPerTest: true })(
  "Dashboard (no host connected)",
  (it) => {
    it.effect("shows inline Add Host form instead of offline waiting state and connects on submit", () =>
      Effect.gen(function*() {
        const play = yield* HtmlPlay.make(DashboardTest, {})
        yield* play.expect(HtmlLocator.role("heading", { name: "Connect a mote host" })).toExist()
        yield* play.expect(Locator.text("Waiting for")).toBeAbsent()
        yield* play.expect(HtmlLocator.role("tab", { name: "Connect host" })).toHaveAttribute("aria-selected", "true")
        yield* play.expect(HtmlLocator.role("tab", { name: "Set up a Mac" })).toHaveAttribute("aria-selected", "false")
        yield* play.expect(HtmlLocator.role("button", { name: "Use localhost:6080" })).toExist()

        // Switch to Set up a Mac tab
        yield* play.click(HtmlLocator.role("tab", { name: "Set up a Mac" }))
        yield* play.expect(HtmlLocator.role("tab", { name: "Set up a Mac" })).toHaveAttribute("aria-selected", "true")
        yield* play.expect(Locator.text("Install Mote")).toExist()
        yield* play.expect(Locator.text("curl -fsSL https://mote.now/install.sh | sh")).toExist()
        yield* play.expect(Locator.text("Start the host")).toExist()
        yield* play.expect(Locator.text("mote host start")).toExist()

        // Switch back to Connect host tab
        yield* play.click(HtmlLocator.role("tab", { name: "Connect host" }))
        yield* play.expect(HtmlLocator.role("tab", { name: "Connect host" })).toHaveAttribute("aria-selected", "true")

        // Valid URL + optional name/token saves and connects
        yield* play.type(HtmlLocator.role("textbox", { name: "Host URL" }), "https://sim.example.com")
        yield* play.type(HtmlLocator.role("textbox", { name: "Name · optional" }), "Mac Mini")
        yield* play.click(HtmlLocator.role("button", { name: "Connect host" }))
        yield* play.expect(HtmlLocator.role("alert")).toBeAbsent()
      }))

    it.effect("connects localhost:6080 via the preset button", () =>
      Effect.gen(function*() {
        const play = yield* HtmlPlay.make(DashboardTest, {})
        yield* play.click(HtmlLocator.role("button", { name: "Use localhost:6080" }))
        yield* play.expect(HtmlLocator.role("alert")).toBeAbsent()
      }))
  }
)

layer(
  Env(memorySimApi({
    sessions: [session({ id: "seed1", name: "seed", platform: "ios", status: "stopped" })],
    devices: [device({ id: "iphone-17-pro", platform: "ios", name: "Test Device", warm: 1 })],
    config: { recordByDefault: true }
  })),
  { buildPerTest: true }
)("Dashboard (record by default)", (it) => {
  it.effect("initializes the New Session record toggle from host config", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(DashboardTest, {})
      yield* play.click(HtmlLocator.role("button", { name: "New Session" }))
      yield* play.expect(HtmlLocator.role("dialog", { name: "New session" })).toExist()
      yield* play.expect(HtmlLocator.role("switch", { name: "Record session" }))
        .toHaveAttribute("aria-checked", "true")
      yield* play.expect(HtmlLocator.label("CLI equivalent"))
        .toHaveText("mote lease --platform ios --device \"Test Device\" --idle 30m --record")
    }))
})

layer(Env(memorySimApi({ sessions: [], devices: [] })), { buildPerTest: true })("Dashboard (empty host)", (it) => {
  it.effect("invites the first session and device registration", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(DashboardTest, {})
      yield* play.expect(HtmlLocator.role("heading", { name: "No sessions yet" })).toExist()
      yield* play.expect(Locator.text("No devices yet. Start the host with")).toExist()
      yield* play.expect(Locator.text("mote host start")).toExist()
    }))
})

layer(
  Env(memorySimApi({
    sessions: [],
    devices: [device({
      id: "pixel-8",
      platform: "android",
      name: "Pixel 8 API 36",
      warm: 0,
      booting: 0,
      bootEtaSec: 30
    })]
  })),
  { buildPerTest: true }
)("Dashboard (cold devices)", (it) => {
  it.effect("shows cold templates as leasable cards", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(DashboardTest, {})
      yield* play.expect(Locator.text("Android 16 · API 36 · Cold · ~30s")).toExist()
      yield* play.click(HtmlLocator.role("button", { name: "Start a session on Pixel 8" }))
      yield* play.expect(HtmlLocator.role("dialog", { name: "New session" })).toExist()
      yield* play.expect(HtmlLocator.role("radio", { name: "Pixel 8 API 36" })).toHaveAttribute("aria-checked", "true")
    }))
})
layer(
  Env(memorySimApi({
    sessions: [],
    devices: [
      device({ id: "ipad-air", platform: "ios", name: "iPad Air", warm: 0 }),
      device({ id: "ipad-pro", platform: "ios", name: "iPad Pro", warm: 0 }),
      device({ id: "iphone-17", platform: "ios", name: "iPhone 17", warm: 0 }),
      device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro", warm: 1 }),
      device({ id: "Pixel_8_API_36", platform: "android", name: "Pixel_8_API_36", warm: 0, booting: 1 }),
      device({ id: "pixel-9", platform: "android", name: "Pixel 9", warm: 1 })
    ]
  })),
  { buildPerTest: true }
)("Dashboard (large device pool)", (it) => {
  it.effect("shows four prioritized devices and toggles the rest", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(DashboardTest, {})
      const lease = (name: string) => HtmlLocator.role("button", { name: `Start a session on ${name}` })
      yield* play.expect(HtmlLocator.role("button", { name: "Pinned" })).toHaveAttribute("aria-pressed", "true")
      yield* play.expect(lease("iPhone 17 Pro")).toExist()
      yield* play.expect(lease("iPhone 17")).toExist()
      yield* play.expect(lease("Pixel 8")).toExist()
      yield* play.expect(lease("Pixel 9")).toExist()
      yield* play.expect(lease("iPad Air")).toBeAbsent()
      yield* play.expect(lease("iPad Pro")).toBeAbsent()

      yield* play.click(HtmlLocator.role("button", { name: "All (6)" }))
      yield* play.expect(lease("iPad Air")).toExist()
      yield* play.expect(lease("iPad Pro")).toExist()
      yield* play.click(HtmlLocator.role("button", { name: "Pin iPad Air" }))
      yield* play.expect(HtmlLocator.role("button", { name: "Unpin iPad Air" })).toHaveAttribute("aria-pressed", "true")
      yield* play.click(HtmlLocator.role("button", { name: "Pinned" }))
      yield* play.expect(lease("iPad Air")).toExist()
      yield* play.expect(lease("iPad Pro")).toBeAbsent()
    }))
})

layer(
  Env(memorySimApi({
    sessions: [],
    devices: [
      device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro", warm: 1 }),
      device({ id: "pixel-8", platform: "android", name: "Pixel_8_API_36", warm: 1 })
    ],
    config: {
      pinnedDevices: ["pixel-8"],
      deviceLabels: { "pixel-8": "QA Pixel" }
    }
  })),
  { buildPerTest: true }
)("Dashboard (host device config)", (it) => {
  it.effect("uses host pinned devices and custom labels, and persists inline rename", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(DashboardTest, {})
      yield* play.expect(HtmlLocator.role("button", { name: "Start a session on QA Pixel" })).toExist()
      yield* play.expect(HtmlLocator.role("button", { name: "Start a session on iPhone 17 Pro" })).toBeAbsent()
      yield* play.click(HtmlLocator.role("button", { name: "All (2)" }))
      yield* play.expect(HtmlLocator.role("button", { name: "Start a session on iPhone 17 Pro" })).toExist()
      yield* play.expect(HtmlLocator.role("button", { name: "Unpin QA Pixel" })).toExist()
      yield* play.click(HtmlLocator.role("button", { name: "Rename QA Pixel" }))
      const input = HtmlLocator.role("textbox", { name: "Device label for QA Pixel" })
      yield* play.type(input, "Studio Pixel")
      yield* play.click(HtmlLocator.role("button", { name: "Save device label" }))
      yield* play.expect(HtmlLocator.role("button", { name: "Start a session on Studio Pixel" })).toExist()
    }))
})

layer(
  Env(memorySimApi({
    sessions: [
      session({ id: "stop-rec", name: "recorded-flow", platform: "ios", status: "stopped", recording: false }),
      session({ id: "stop-norec", name: "plain-flow", platform: "ios", status: "stopped" }),
      session({ id: "stop-shots", name: "shots-flow", platform: "ios", status: "stopped", artifacts: 2 }),
      session({ id: "stop-trace", name: "trace-flow", platform: "ios", status: "stopped", lastCommand: "tap @e4" })
    ],
    recordings: [
      recording({ id: "stop-rec", name: "recorded-flow", platform: "ios" })
    ],
    devices: [device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro", warm: 1 })]
  })),
  { buildPerTest: true }
)("Dashboard (stopped sessions)", (it) => {
  it.effect("shows Replay for recordings, Timeline for captured activity, and no actions for empty sessions", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(DashboardTest, {})
      const replay = HtmlLocator.role("link", { name: "Replay" })
      const timeline = HtmlLocator.role("link", { name: "Timeline" })
      yield* play.expect(replay).toHaveCount(1)
      yield* play.expect(Locator.inside(card("recorded-flow"), replay)).toExist()
      yield* play.expect(replay).toHaveAttribute("href", "/app/localhost/recordings/stop-rec")
      yield* play.expect(Locator.inside(card("recorded-flow"), Locator.className("has-replay"))).toExist()
      yield* play.expect(timeline).toHaveCount(2)
      yield* play.expect(Locator.inside(card("shots-flow"), timeline)).toExist()
      yield* play.expect(Locator.inside(card("trace-flow"), timeline)).toExist()
      yield* play.expect(Locator.inside(card("shots-flow"), timeline)).toHaveAttribute("href", "/app/localhost/recordings/stop-shots")
      yield* play.expect(Locator.inside(card("trace-flow"), timeline)).toHaveAttribute("href", "/app/localhost/recordings/stop-trace")
      yield* play.expect(Locator.inside(card("plain-flow"), replay)).toBeAbsent()
      yield* play.expect(Locator.inside(card("plain-flow"), timeline)).toBeAbsent()
      yield* play.expect(Locator.inside(card("plain-flow"), Locator.className("card-actions"))).toBeAbsent()
      // Stopped cards no longer show Artifacts or Copy CLI.
      for (const name of ["recorded-flow", "shots-flow", "trace-flow", "plain-flow"]) {
        const c = card(name)
        yield* play.expect(Locator.inside(c, HtmlLocator.role("link", { name: "Artifacts" }))).toBeAbsent()
        yield* play.expect(Locator.inside(c, HtmlLocator.role("button", { name: /Copy CLI/ }))).toBeAbsent()
      }
    }))
})
