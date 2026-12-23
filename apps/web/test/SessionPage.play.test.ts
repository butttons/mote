import { assert, it, layer } from "@effect/vitest"
import { Effect, Layer } from "effect"
import { Router } from "effect/ui"
import { HtmlLocator, HtmlPlay, TestHtmlHost } from "effect/ui/html/testing"
import { Locator, TestHost } from "effect/ui/testing"
import { registerVideoPlayer } from "../src/api/videoPlayer.ts"
import type { DeviceInput, HostHealth } from "../src/domain.ts"
import {
  AttachLogStream,
  AttachVideoPlayer,
  filterLogRows,
  formatLatencyLabel,
  formatLogEntryLine,
  formatStreamLabel,
  isInstallableAppFilename,
  LATENCY_SPARKLINE_HEIGHT,
  LATENCY_SPARKLINE_WIDTH,
  logLineTone,
  screenAspectRatio,
  SessionPage,
  sparklinePoints,
  STREAM_REFRESH_MS,
  streamSrc,
  swipeDurationMs
} from "../src/pages/SessionPage.ts"
import { AppRoute } from "../src/routes.ts"
import { device, health as defaultHealth, memorySimApi, recording, session } from "./memorySimApi.ts"

const SCREEN_BOX = { left: 0, top: 0, width: 200, height: 400, right: 200, bottom: 400, x: 0, y: 0 }
const SESSION = session({ id: "abc123", name: "tap-swipe", platform: "ios", status: "running" })
const DEVICE = device({ id: "iphone-17-pro", platform: "ios", name: "Test Device" })
const logLines: string[] = []

const installedUrls: Array<{ id: string; url: string; launch: boolean }> = []
const installedFiles: Array<{ id: string; name: string; launch: boolean }> = []

const Env = (inputs: DeviceInput[]) =>
  Layer.mergeAll(
    memorySimApi({
      sessions: [SESSION],
      devices: [DEVICE],
      logs: () => logLines,
      onInput: (id, input) => {
        assert.strictEqual(id, SESSION.id)
        inputs.push(input)
      },
      onInstallUrl: (id, url, launch) => {
        installedUrls.push({ id, url, launch })
        return { ok: true, bundleId: "com.example.url" }
      },
      onInstallFile: (id, file, launch) => {
        installedFiles.push({ id, name: file.name, launch })
        return { ok: true, bundleId: "com.example.dropped" }
      }
    }),
    Router.memory({ routes: AppRoute, url: `/app/localhost/sessions/${SESSION.id}` }),
    TestHtmlHost.layer({ measure: () => SCREEN_BOX })
  ).pipe(Layer.provideMerge(TestHost.layer()))

const EnvWithHealth = (hostHealth: HostHealth | null) =>
  Layer.mergeAll(
    memorySimApi({ sessions: [SESSION], devices: [DEVICE], logs: () => logLines, health: hostHealth }),
    Router.memory({ routes: AppRoute, url: `/app/localhost/sessions/${SESSION.id}` }),
    TestHtmlHost.layer({ measure: () => SCREEN_BOX })
  ).pipe(Layer.provideMerge(TestHost.layer()))

const screen = HtmlLocator.role("application", { name: /Test Device/ })
const pointer = (x: number, y: number, pointerId: number) => ({
  button: 0,
  x,
  y,
  pointerId,
  pointerType: "mouse" as const,
  shift: false,
  ctrl: false,
  alt: false,
  meta: false
})

const interact = (play: HtmlPlay.HtmlPlay<any, any, any, any>) =>
  play.click(HtmlLocator.role("button", { name: "Interact" }))

const inputs: DeviceInput[] = []

layer(Env(inputs), { buildPerTest: true })("SessionPage", (it) => {
  it.effect("treats a small pointer movement as a tap and a drag as a normalized swipe", () =>
    Effect.gen(function*() {
      inputs.length = 0
      const play = yield* HtmlPlay.make(SessionPage, { id: SESSION.id })
      yield* interact(play)

      // Small movement (< 8px) is a tap at the press point, with a ripple.
      yield* play.fire(screen, "pointerdown", pointer(100, 100, 1))
      yield* play.fire(screen, "pointermove", pointer(102, 103, 1))
      yield* play.fire(screen, "pointerup", pointer(102, 103, 1))
      yield* play.expect(Locator.className("interaction-point")).toExist()
      yield* play.expect(Locator.className("interaction-ripple")).toExist()
      assert.deepStrictEqual(inputs.at(-1), { _tag: "tap", x: 0.5, y: 0.25 })

      // Larger movement is a swipe with a live drag indicator and clamped duration.
      inputs.length = 0
      yield* play.fire(screen, "pointerdown", pointer(50, 100, 2))
      yield* play.fire(screen, "pointermove", pointer(150, 300, 2))
      yield* play.expect(Locator.className("drag-line")).toExist()
      yield* play.fire(screen, "pointerup", pointer(150, 300, 2))
      yield* play.expect(Locator.className("drag-line")).toBeAbsent()

      const swipe = inputs.at(-1)
      assert.isDefined(swipe)
      assert.strictEqual(swipe!._tag, "swipe")
      if (swipe!._tag === "swipe") {
        assert.strictEqual(swipe!.x1, 0.25)
        assert.strictEqual(swipe!.y1, 0.25)
        assert.strictEqual(swipe!.x2, 0.75)
        assert.strictEqual(swipe!.y2, 0.75)
        assert.isAtLeast(swipe!.durationMs ?? 0, 120)
        assert.isAtMost(swipe!.durationMs ?? 0, 1500)
      }
    }))

  it.effect("sends typed text, special keys, and the text bar payload", () =>
    Effect.gen(function*() {
      inputs.length = 0
      const play = yield* HtmlPlay.make(SessionPage, { id: SESSION.id })
      yield* interact(play)

      yield* play.press("a")
      yield* play.press("Enter")
      yield* play.press("Backspace")
      yield* play.press("Tab")
      yield* play.press(" ")
      assert.deepStrictEqual(inputs.slice(0, 5), [
        { _tag: "text", text: "a" },
        { _tag: "key", key: "enter" },
        { _tag: "key", key: "backspace" },
        { _tag: "key", key: "tab" },
        { _tag: "key", key: "space" }
      ])

      inputs.length = 0
      yield* play.click(HtmlLocator.role("button", { name: "Keyboard input" }))
      const textbox = HtmlLocator.role("textbox", { name: "Text to device" })
      yield* play.expect(textbox).toExist()
      // Typing into the text bar must not double-send to the device.
      yield* play.focus(textbox)
      yield* play.press("z")
      yield* play.expectIgnored()
      assert.deepStrictEqual(inputs, [])
      yield* play.type(textbox, "hello world")
      yield* play.click(HtmlLocator.role("button", { name: "Send" }))
      assert.deepStrictEqual(inputs, [{ _tag: "text", text: "hello world" }])
      yield* play.expect(textbox).toHaveValue("")
    }))

  it.effect("streams real-time WS logs with highlighting, filter, clear, and fallback to polling", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(SessionPage, { id: SESSION.id })
      const toggle = HtmlLocator.role("button", { name: "Logs" })
      yield* play.expect(toggle).toHaveAttribute("aria-expanded", "false")
      yield* play.expect(Locator.className("logs-drawer")).toBeAbsent()

      yield* play.click(toggle)
      yield* play.expect(toggle).toHaveAttribute("aria-expanded", "true")
      yield* play.expect(Locator.className("logs-drawer")).toExist()

      yield* play.mounted(AttachLogStream, { _tag: "connected" })
      yield* play.expect(Locator.className("logs-live-badge")).toExist()

      yield* play.mounted(AttachLogStream, {
        _tag: "entry",
        entry: { ts: "14:00:01.000", level: "error", tag: "MyApp", message: "Crash boom" }
      })
      yield* play.mounted(AttachLogStream, {
        _tag: "entry",
        entry: { ts: "14:00:02.000", level: "warn", tag: "Network", message: "Slow request" }
      })
      yield* play.mounted(AttachLogStream, {
        _tag: "entry",
        entry: { ts: "14:00:03.000", level: "info", tag: "Router", message: "Opened home" }
      })

      yield* play.expect(Locator.className("is-error")).toExist()
      yield* play.expect(Locator.className("is-warn")).toExist()
      yield* play.expect(Locator.className("log-entry")).toHaveCount(3)

      // Filter input narrows visible lines.
      const filterInput = HtmlLocator.role("searchbox", { name: "Filter logs" })
      yield* play.type(filterInput, "crash")
      yield* play.expect(Locator.className("log-entry")).toHaveCount(1)
      yield* play.expect(Locator.text("Crash boom")).toExist()

      // Clear button empties the log buffer.
      yield* play.click(HtmlLocator.role("button", { name: "Clear" }))
      yield* play.expect(Locator.className("log-entry")).toHaveCount(0)

      // Falling back to HTTP polling fetches recent log lines and shows Refresh.
      yield* play.type(filterInput, "")
      logLines.splice(0, logLines.length, "12-17 14:00:04.000  1000  1000 I/ActivityManager: Polled")
      yield* play.mounted(AttachLogStream, { _tag: "fallback", reason: "WS closed" })
      yield* play.expect(Locator.text("12-17 14:00:04.000  1000  1000 I/ActivityManager: Polled")).toExist()
      yield* play.expect(HtmlLocator.role("button", { name: "Refresh" })).toExist()

      yield* play.click(HtmlLocator.role("button", { name: "Close logs" }))
      yield* play.expect(Locator.className("logs-drawer")).toBeAbsent()
      yield* play.expect(toggle).toHaveAttribute("aria-expanded", "false")
    }))

  it.effect("installs apps via drag-and-drop onto the stage and via URL in Connect tab / action bar", () =>
    Effect.gen(function*() {
      installedUrls.length = 0
      installedFiles.length = 0
      const play = yield* HtmlPlay.make(SessionPage, { id: SESSION.id })
      const stage = HtmlLocator.role("region", { name: "Live device" })

      // Drag enter shows drop overlay; drag leave hides it.
      yield* play.fire(stage, "dragenter")
      yield* play.expect(Locator.className("drop-overlay")).toExist()
      yield* play.fire(stage, "dragleave")
      yield* play.expect(Locator.className("drop-overlay")).toBeAbsent()

      // Dropping an unsupported file shows an error toast without calling API.
      const badFile = new File(["nope"], "notes.png", { type: "image/png" })
      yield* play.fire(stage, "drop", { data: {}, files: [badFile], x: 50, y: 50, width: 200, height: 400 })
      yield* play.expect(Locator.className("toast-error")).toExist()
      assert.deepStrictEqual(installedFiles, [])

      // Dropping a valid .app.tar.gz uploads and installs it.
      const appFile = new File(["tar-bytes"], "Demo.app.tar.gz", { type: "application/gzip" })
      yield* play.fire(stage, "drop", { data: {}, files: [appFile], x: 50, y: 50, width: 200, height: 400 })
      assert.deepStrictEqual(installedFiles, [{ id: SESSION.id, name: "Demo.app.tar.gz", launch: true }])
      yield* play.expect(Locator.text("Installed com.example.dropped")).toExist()

      // Connect tab has the Install app URL form.
      yield* play.click(HtmlLocator.role("tab", { name: "Connect" }))
      const urlInput = HtmlLocator.role("textbox", { name: "Install app URL" })
      yield* play.type(urlInput, "https://expo.dev/artifacts/build.tar.gz")
      yield* play.click(HtmlLocator.role("button", { name: "Install" }))
      assert.deepStrictEqual(installedUrls, [
        { id: SESSION.id, url: "https://expo.dev/artifacts/build.tar.gz", launch: true }
      ])
      yield* play.expect(Locator.text("Installed com.example.url")).toExist()

      // Header Install app action button toggles the inline quick-install bar.
      installedUrls.length = 0
      yield* play.click(HtmlLocator.role("button", { name: "Install app" }))
      const quickInput = HtmlLocator.role("textbox", { name: "Quick install app URL" })
      yield* play.type(quickInput, "https://expo.dev/artifacts/second.tar.gz")
      yield* play.fire(Locator.className("install-bar"), "submit", { fields: {}, entries: [] })
      assert.deepStrictEqual(installedUrls, [
        { id: SESSION.id, url: "https://expo.dev/artifacts/second.tar.gz", launch: true }
      ])
    }))

  it.effect("shows the stream skeleton while connecting and zooms from the control bar", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(SessionPage, { id: SESSION.id })
      yield* play.expect(Locator.className("screen-skeleton")).toExist()
      yield* play.expect(Locator.text("Connecting to stream…")).toBeAbsent()

      const reset = HtmlLocator.role("button", { name: "Reset zoom" })
      yield* play.expect(reset).toHaveText("100%")
      yield* play.click(HtmlLocator.role("button", { name: "Zoom in" }))
      yield* play.expect(reset).toHaveText("125%")
      yield* play.expect(Locator.className("is-zoomed")).toExist()
      yield* play.click(reset)
      yield* play.expect(reset).toHaveText("100%")
      yield* play.expect(Locator.className("is-zoomed")).toBeAbsent()
      yield* play.click(HtmlLocator.role("button", { name: "Zoom out" }))
      yield* play.expect(reset).toHaveText("75%")
    }))

  it.effect("renders the WebSocket video canvas with live codec/FPS badge and falls back to MJPEG on failure", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(SessionPage, { id: SESSION.id })
      yield* play.expect(Locator.tag("canvas")).toExist()
      yield* play.expect(Locator.tag("img")).toBeAbsent()
      yield* play.expect(Locator.className("screen-skeleton")).toExist()
      yield* play.expect(Locator.className("booting-overlay")).toExist()
      yield* play.expect(Locator.text("Starting simulator")).toExist()

      // H.264 live frame removes skeleton and shows live H.264 FPS badge
      yield* play.mounted(AttachVideoPlayer, {
        _tag: "live",
        codec: "h264",
        fps: 48,
        width: 1170,
        height: 2532,
        latencyMs: null,
        latencyHistory: []
      })
      yield* play.expect(Locator.className("screen-skeleton")).toBeAbsent()
      yield* play.expect(Locator.className("booting-overlay")).toBeAbsent()
      yield* play.expect(Locator.text("Starting simulator")).toBeAbsent()
      yield* play.expect(Locator.className("bar-meta")).toHaveText("live · H.264 · 48 fps")

      // JPEG-over-WS updates badge to live · WS · 18 fps
      yield* play.mounted(AttachVideoPlayer, {
        _tag: "live",
        codec: "jpeg",
        fps: 18,
        width: 1170,
        height: 2532,
        latencyMs: null,
        latencyHistory: []
      })
      yield* play.expect(Locator.className("bar-meta")).toHaveText("live · WS · 18 fps")

      // Complete WebSocket failure falls back to <img> MJPEG
      yield* play.mounted(AttachVideoPlayer, { _tag: "fallback" })
      yield* play.expect(Locator.tag("canvas")).toBeAbsent()
      yield* play.expect(Locator.tag("img")).toExist()
    }))

  it.effect("renders latency readout and inline sparkline in both status bars", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(SessionPage, { id: SESSION.id })
      yield* play.mounted(AttachVideoPlayer, {
        _tag: "live",
        codec: "h264",
        fps: 47,
        width: 1170,
        height: 2532,
        latencyMs: 38,
        latencyHistory: [30, 42, 38]
      })
      yield* play.expect(Locator.className("latency")).toHaveCount(2)
      yield* play.expect(Locator.className("latency-sparkline")).toHaveCount(2)
      const mobileValue = Locator.inside(Locator.className("stage-status"), Locator.className("latency-value"))
      const desktopValue = Locator.inside(Locator.className("log-status"), Locator.className("latency-value"))
      yield* play.expect(mobileValue).toHaveText("38 ms")
      yield* play.expect(desktopValue).toHaveText("38 ms")
      const mobileSpark = Locator.inside(Locator.className("stage-status"), Locator.className("latency-sparkline"))
      yield* play.expect(mobileSpark).toHaveAttributes({
        width: `${LATENCY_SPARKLINE_WIDTH}`,
        height: `${LATENCY_SPARKLINE_HEIGHT}`
      })
      const mobileLine = Locator.inside(Locator.className("stage-status"), Locator.tag("polyline"))
      yield* play.expect(mobileLine).toHaveAttribute("points", sparklinePoints([30, 42, 38]))
    }))

  it.effect("leaves live WS pointer events to direct input and sends App Switcher button when wsInput is active, with HTTP fallback", () =>
    Effect.gen(function*() {
      inputs.length = 0
      const wsEvents: Array<unknown> = []
      const unregister = registerVideoPlayer(SESSION.id, {
        isConnected: () => true,
        sendPointer: (phase, x, y) => {
          wsEvents.push({ type: "pointer", phase, x, y })
          return true
        },
        sendButton: (name) => {
          wsEvents.push({ type: "button", name })
          return true
        },
        sendKey: (code) => {
          wsEvents.push({ type: "key", code })
          return true
        },
        sendText: (text) => {
          wsEvents.push({ type: "text", text })
          return true
        },
        stop: () => undefined
      })
      try {
        const play = yield* HtmlPlay.make(SessionPage, { id: SESSION.id })
        yield* interact(play)

        // App Switcher button is present in the left rail and sends over WS.
        const appSwitcher = HtmlLocator.role("button", { name: "App switcher" })
        yield* play.expect(appSwitcher).toExist()
        yield* play.click(appSwitcher)
        assert.deepStrictEqual(wsEvents, [{ type: "button", name: "app_switcher" }])
        assert.deepStrictEqual(inputs, [])

        // Live drag: AttachDirectScreenInput (a DOM mount, not run by this harness) owns
        // the WS down/move/up stream. The model path must only draw the preview and send
        // nothing, otherwise every gesture reaches the daemon twice (double taps on Android).
        wsEvents.length = 0
        yield* play.fire(screen, "pointerdown", pointer(50, 100, 7))
        yield* play.fire(screen, "pointermove", pointer(150, 300, 7))
        yield* play.expect(Locator.className("drag-line")).toExist()
        yield* play.fire(screen, "pointerup", pointer(150, 300, 7))
        yield* play.expect(Locator.className("drag-line")).toBeAbsent()
        assert.deepStrictEqual(wsEvents, [])
        assert.deepStrictEqual(inputs, [])
      } finally {
        unregister()
      }
    }))

  it.effect("sends WS text/key when stage is focused or keyboard bar is open, with HTTP fallback when WS drops", () =>
    Effect.gen(function*() {
      inputs.length = 0
      const wsEvents: Array<unknown> = []
      let connected = true
      const unregister = registerVideoPlayer(SESSION.id, {
        isConnected: () => connected,
        sendPointer: () => connected,
        sendButton: () => connected,
        sendKey: (code) => {
          if (!connected) return false
          wsEvents.push({ type: "key", code })
          return true
        },
        sendText: (text) => {
          if (!connected) return false
          wsEvents.push({ type: "text", text })
          return true
        },
        stop: () => undefined
      })
      try {
        const play = yield* HtmlPlay.make(SessionPage, { id: SESSION.id })

        // In default View mode, focusing the simulator stage enables direct desktop typing + paste over WS.
        const viewStage = HtmlLocator.role("img", { name: /Test Device/ })
        yield* play.focus(viewStage)
        yield* play.press("h")
        yield* play.press("Enter")
        yield* play.press("Backspace")
        yield* play.fire(viewStage, "paste", { text: "pasted text", files: [] })
        assert.deepStrictEqual(wsEvents, [
          { type: "text", text: "h" },
          { type: "key", code: 40 },
          { type: "key", code: 42 },
          { type: "text", text: "pasted text" }
        ])
        assert.deepStrictEqual(inputs, [])

        // Opening the keyboard bar also allows direct typing (outside the input) and sends form submits via WS.
        wsEvents.length = 0
        yield* play.blur(viewStage)
        yield* play.click(HtmlLocator.role("button", { name: "Keyboard input" }))
        yield* play.press("k")
        assert.deepStrictEqual(wsEvents, [{ type: "text", text: "k" }])

        const textbox = HtmlLocator.role("textbox", { name: "Text to device" })
        yield* play.type(textbox, "hello ws")
        yield* play.click(HtmlLocator.role("button", { name: "Send" }))
        assert.deepStrictEqual(wsEvents, [
          { type: "text", text: "k" },
          { type: "text", text: "hello ws" }
        ])
        yield* play.expect(textbox).toHaveValue("")
        assert.deepStrictEqual(inputs, [])

        // Disconnecting WS falls back cleanly to HTTP POST /input for both key and text.
        connected = false
        wsEvents.length = 0
        yield* play.type(textbox, "hello http")
        yield* play.click(HtmlLocator.role("button", { name: "Send" }))
        yield* play.expect(textbox).toHaveValue("")
        yield* play.focus(viewStage)
        yield* play.press("Enter")
        assert.deepStrictEqual(wsEvents, [])
        assert.deepStrictEqual(inputs, [
          { _tag: "text", text: "hello http" },
          { _tag: "key", key: "enter" }
        ])
      } finally {
        unregister()
      }
    }))

  it.effect("moves the overlays toggle into the left rail and out of the top header", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(SessionPage, { id: SESSION.id })
      const overlaysOn = HtmlLocator.role("button", { name: "Interaction overlays: On" })
      yield* play.expect(overlaysOn).toExist()
      yield* play.expect(overlaysOn).toHaveAttribute("title", "Interaction overlays: On")
      yield* play.expect(overlaysOn).toHaveAttribute("aria-pressed", "true")
      yield* play.expect(Locator.inside(Locator.className("tool-rail"), overlaysOn)).toExist()
      yield* play.expect(
        Locator.inside(Locator.className("session-header"), HtmlLocator.role("button", { name: /Interaction overlays/ }))
      ).toBeAbsent()
      yield* play.click(overlaysOn)
      const overlaysOff = HtmlLocator.role("button", { name: "Interaction overlays: Off" })
      yield* play.expect(overlaysOff).toExist()
      yield* play.expect(overlaysOff).toHaveAttribute("title", "Interaction overlays: Off")
      yield* play.expect(overlaysOff).toHaveAttribute("aria-pressed", "false")
    }))

  it.effect("keeps desktop session header actions compact and uses native CLI copy", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(SessionPage, { id: SESSION.id })
      const copy = HtmlLocator.role("button", { name: "Copy CLI command" })
      yield* play.expect(copy).toExist()
      yield* play.expect(copy).toHaveAttribute("title", "Copy CLI command")
      const install = HtmlLocator.role("button", { name: "Install app" })
      yield* play.expect(install).toExist()
      yield* play.expect(install).toHaveAttribute("title", "Install app")
      yield* play.expect(
        Locator.inside(Locator.className("session-header"), HtmlLocator.role("button", { name: "Screenshot" }))
      ).toBeAbsent()
      yield* play.expect(Locator.inside(Locator.className("tool-rail"), HtmlLocator.role("button", { name: "Screenshot" }))).toExist()
      yield* play.expect(HtmlLocator.role("button", { name: "Stop" })).toExist()
      yield* play.expect(Locator.text("Live from mote")).toExist()
      yield* play.expect(Locator.text("Attach another agent")).toBeAbsent()
      yield* play.expect(Locator.className("code-block")).toBeAbsent()
    }))
})

it.effect("SessionPage capability negotiation > polls HTTP logs on older hosts without logsWs", () =>
  Effect.gen(function*() {
    logLines.splice(
      0,
      logLines.length,
      "12-17 14:00:01.000  1000  1000 E/ActivityManager: Boom",
      "12-17 14:00:02.000  1000  1000 W/ActivityManager: Slow"
    )
    const play = yield* HtmlPlay.make(SessionPage, { id: SESSION.id })
    yield* play.click(HtmlLocator.role("button", { name: "Logs" }))
    yield* play.expect(Locator.text("12-17 14:00:01.000  1000  1000 E/ActivityManager: Boom")).toExist()
    yield* play.expect(Locator.className("is-error")).toExist()
    yield* play.expect(Locator.className("is-warn")).toExist()
    yield* play.expect(HtmlLocator.role("button", { name: "Refresh" })).toExist()

    logLines.splice(0, logLines.length, "12-17 14:00:04.000  1000  1000 I/ActivityManager: Refreshed")
    yield* play.click(HtmlLocator.role("button", { name: "Refresh" }))
    yield* play.expect(Locator.text("12-17 14:00:04.000  1000  1000 I/ActivityManager: Refreshed")).toExist()
  }).pipe(Effect.provide(EnvWithHealth({ ...defaultHealth, capabilities: { videoWs: true, logs: true, config: true } }))))

it.effect("SessionPage capability negotiation > hides install controls when install capability is missing", () =>
  Effect.gen(function*() {
    const play = yield* HtmlPlay.make(SessionPage, { id: SESSION.id })
    yield* play.expect(HtmlLocator.role("button", { name: "Install app" })).toBeAbsent()
    yield* play.click(HtmlLocator.role("tab", { name: "Connect" }))
    yield* play.expect(HtmlLocator.role("textbox", { name: "Install app URL" })).toBeAbsent()
  }).pipe(Effect.provide(EnvWithHealth({ ...defaultHealth, capabilities: { videoWs: true, logs: true, config: true } }))))

layer(EnvWithHealth(defaultHealth), { buildPerTest: true })("SessionPage rename", (it) => {
  it.effect("renames the session inline via PATCH", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(SessionPage, { id: SESSION.id })
      yield* play.click(HtmlLocator.role("button", { name: "Rename session" }))
      const input = HtmlLocator.role("textbox", { name: "Session name" })
      yield* play.expect(input).toHaveValue("tap-swipe")
      yield* play.type(input, "tap-swipe-renamed")
      yield* play.click(HtmlLocator.role("button", { name: "Save session name" }))
      yield* play.expect(HtmlLocator.role("heading", { name: "tap-swipe-renamed" })).toExist()
    }))

  it.effect("omits REC badge and redundant Artifacts button by default and shows Manual when unclaimed", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(SessionPage, { id: SESSION.id })
      yield* play.expect(Locator.className("rec-pill")).toBeAbsent()
      yield* play.expect(HtmlLocator.role("button", { name: /Artifacts/ })).toBeAbsent()
      yield* play.expect(Locator.text("Manual")).toExist()
      yield* play.expect(Locator.text("Agent Device")).toBeAbsent()
    }))
})

it.effect("SessionPage shows REC pill and controlling agent + git badges when active", () =>
  Effect.gen(function*() {
    const play = yield* HtmlPlay.make(SessionPage, { id: "rec-sess" })
    yield* play.expect(Locator.className("rec-pill")).toExist()
    yield* play.expect(Locator.text("Claude")).toExist()
    yield* play.expect(Locator.text("feat/checkout · a1b2c3d")).toExist()
  }).pipe(
    Effect.provide(
      Layer.mergeAll(
        memorySimApi({
          sessions: [
            session({
              id: "rec-sess",
              name: "recorded-flow",
              platform: "ios",
              status: "running",
              recording: true,
              agent: "claude",
              gitBranch: "feat/checkout",
              gitCommit: "a1b2c3d4e5f6"
            })
          ],
          devices: [DEVICE]
        }),
        Router.memory({ routes: AppRoute, url: "/app/localhost/sessions/rec-sess" }),
        TestHtmlHost.layer({ measure: () => SCREEN_BOX })
      ).pipe(Layer.provideMerge(TestHost.layer()))
    )
  ))

it.effect("keeps the two-column shell mounted while finalizing and redirects to the recording once ready", () =>
  Effect.gen(function*() {
    const play = yield* HtmlPlay.make(SessionPage, { id: "stopped123" })
    const router = yield* Router.Router
    yield* play.expect(Locator.text("Session ended")).toBeAbsent()
    yield* play.expect(Locator.className("session-body")).toExist()
    yield* play.expect(Locator.className("stage")).toExist()
    yield* play.expect(Locator.className("inspector")).toExist()
    yield* play.expect(Locator.className("finalizing-card")).toBeAbsent()
    yield* play.expect(Locator.text("Finalizing recording…")).toExist()
    yield* play.expect(Locator.className("finalizing-pill")).toExist()
    yield* play.expect(Locator.className("scrubber-skeleton")).toExist()
    yield* play.expect(Locator.className("finalizing-bezel-hold")).toExist()
    yield* play.expect(Locator.className("site-footer")).toBeAbsent()
    assert.strictEqual(router.location().route._tag, "Recording")
    assert.strictEqual(router.location().url, "/app/localhost/recordings/stopped123")
  }).pipe(
    Effect.provide(
      Layer.mergeAll(
        memorySimApi({
          sessions: [session({ id: "stopped123", name: "ended-flow", platform: "ios", status: "stopped" })],
          devices: [DEVICE],
          recordings: [recording({ id: "stopped123", name: "ended-flow", platform: "ios" })]
        }),
        Router.memory({ routes: AppRoute, url: "/app/localhost/sessions/stopped123" }),
        TestHtmlHost.layer({ measure: () => SCREEN_BOX })
      ).pipe(Layer.provideMerge(TestHost.layer()))
    )
  ))

it.effect("holds the last live frame during finalizing after Stop", () =>
  Effect.gen(function*() {
    const play = yield* HtmlPlay.make(SessionPage, { id: SESSION.id })
    yield* play.mounted(AttachVideoPlayer, {
      _tag: "live",
      codec: "h264",
      fps: 30,
      width: 1170,
      height: 2532,
      latencyMs: null,
      latencyHistory: []
    })
    yield* play.click(HtmlLocator.role("button", { name: "Stop" }))
    yield* play.expect(Locator.className("finalizing-pill")).toExist()
    yield* play.expect(Locator.className("scrubber-skeleton")).toExist()
    yield* play.expect(Locator.tag("canvas")).toExist()
    yield* play.expect(Locator.text("Session ended")).toBeAbsent()
    yield* play.expect(Locator.className("inspector")).toExist()
  }).pipe(
    Effect.provide(
      Layer.mergeAll(
        memorySimApi({
          sessions: [SESSION],
          devices: [DEVICE],
          recordings: [recording({ id: SESSION.id, name: SESSION.name, platform: "ios" })]
        }),
        Router.memory({ routes: AppRoute, url: `/app/localhost/sessions/${SESSION.id}` }),
        TestHtmlHost.layer({ measure: () => SCREEN_BOX })
      ).pipe(Layer.provideMerge(TestHost.layer()))
    )
  ))

it.effect("shows the Booting overlay without mounting the video socket while the session boots", () =>
  Effect.gen(function*() {
    const booting = yield* HtmlPlay.make(SessionPage, { id: "boot1" })
    yield* booting.expect(Locator.className("booting-overlay")).toExist()
    yield* booting.expect(Locator.text("Starting simulator")).toExist()
    yield* booting.expect(Locator.className("screen-stream")).toBeAbsent()
  }).pipe(
    Effect.provide(
      Layer.mergeAll(
        memorySimApi({
          sessions: [session({ id: "boot1", name: "cold-boot", platform: "ios", status: "booting" })],
          devices: [DEVICE]
        }),
        Router.memory({ routes: AppRoute, url: "/app/localhost/sessions/boot1" }),
        TestHtmlHost.layer({ measure: () => SCREEN_BOX })
      ).pipe(Layer.provideMerge(TestHost.layer()))
    )
  ))

it.effect("dismisses the Booting overlay on the first video frame of a running session", () =>
  Effect.gen(function*() {
    const booting = yield* HtmlPlay.make(SessionPage, { id: "boot1" })
    yield* booting.expect(Locator.className("booting-overlay")).toExist()
    yield* booting.mounted(AttachVideoPlayer, {
      _tag: "live",
      codec: "h264",
      fps: 30,
      width: 1170,
      height: 2532,
      latencyMs: null,
      latencyHistory: []
    })
    yield* booting.expect(Locator.className("booting-overlay")).toBeAbsent()
  }).pipe(
    Effect.provide(
      Layer.mergeAll(
        memorySimApi({
          sessions: [session({ id: "boot1", name: "cold-boot", platform: "ios", status: "running" })],
          devices: [DEVICE]
        }),
        Router.memory({ routes: AppRoute, url: "/app/localhost/sessions/boot1" }),
        TestHtmlHost.layer({ measure: () => SCREEN_BOX })
      ).pipe(Layer.provideMerge(TestHost.layer()))
    )
  ))

it("clamps swipe durations to 120..1500ms", () => {
  assert.strictEqual(swipeDurationMs(1_000, 1_002), 120)
  assert.strictEqual(swipeDurationMs(1_000, 1_450), 450)
  assert.strictEqual(swipeDurationMs(1_000, 5_000), 1500)
})

it("classifies error and warning log lines", () => {
  assert.strictEqual(logLineTone("12-17 14:00:01.000 E/ActivityManager: Boom"), "error")
  assert.strictEqual(logLineTone("something ERROR happened"), "error")
  assert.strictEqual(logLineTone("12-17 14:00:02.000 W/ActivityManager: Slow"), "warn")
  assert.strictEqual(logLineTone("WARN cache miss"), "warn")
  assert.strictEqual(logLineTone("12-17 14:00:03.000 I/ActivityManager: Start"), "normal")
})

it("parses screen aspect ratios from device resolutions", () => {
  assert.strictEqual(screenAspectRatio("1080×2400"), 0.45)
  assert.strictEqual(screenAspectRatio("1206x2622"), 1206 / 2622)
  assert.strictEqual(screenAspectRatio(undefined), 9 / 19.5)
  assert.strictEqual(screenAspectRatio("not-a-resolution"), 9 / 19.5)
})

it("cache-busts the MJPEG stream URL before Cloudflare's timeout", () => {
  assert.isBelow(STREAM_REFRESH_MS, 100_000)
  const local = { name: "Localhost", url: "", token: "" }
  assert.strictEqual(streamSrc(local, "abc123", 0), "/api/sessions/abc123/stream")
  assert.strictEqual(streamSrc(local, "abc123", 2), "/api/sessions/abc123/stream?t=2")
  const remote = { name: "Remote", url: "https://sim.example.com", token: "secret-token" }
  assert.strictEqual(
    streamSrc(remote, "abc123", 3),
    "https://sim.example.com/api/sessions/abc123/stream?token=secret-token&t=3"
  )
})

it("formats live stream badges for H.264, WS JPEG, and MJPEG fallback", () => {
  assert.strictEqual(
    formatStreamLabel({ stream: "loading", streamTransport: "ws", streamCodec: null, streamFps: 0 }),
    "connecting…"
  )
  assert.strictEqual(
    formatStreamLabel({ stream: "live", streamTransport: "ws", streamCodec: "h264", streamFps: 48 }),
    "live · H.264 · 48 fps"
  )
  assert.strictEqual(
    formatStreamLabel({ stream: "live", streamTransport: "ws", streamCodec: "h264", streamFps: 3 }),
    "live · H.264 · idle"
  )
  assert.strictEqual(
    formatStreamLabel({ stream: "live", streamTransport: "ws", streamCodec: "h264", streamFps: 0 }),
    "live · H.264"
  )
  assert.strictEqual(
    formatStreamLabel({ stream: "live", streamTransport: "ws", streamCodec: "jpeg", streamFps: 18 }),
    "live · WS · 18 fps"
  )
  assert.strictEqual(
    formatStreamLabel({ stream: "live", streamTransport: "mjpeg", streamCodec: null, streamFps: 0 }),
    "live · MJPEG"
  )
  assert.strictEqual(
    formatStreamLabel({ stream: "failed", streamTransport: "mjpeg", streamCodec: null, streamFps: 0 }),
    "stream offline"
  )
})

it("formats latency labels and builds sparkline points", () => {
  assert.strictEqual(formatLatencyLabel(null), "— ms")
  assert.strictEqual(formatLatencyLabel(38.4), "38 ms")
  assert.strictEqual(sparklinePoints([]), "")
  const points = sparklinePoints([30, 42, 38]).split(" ")
  assert.strictEqual(points.length, 3)
  for (const point of points) {
    const [x, y] = point.split(",").map(Number)
    assert.isAtLeast(x!, 0)
    assert.isAtMost(x!, LATENCY_SPARKLINE_WIDTH)
    assert.isAtLeast(y!, 0)
    assert.isAtMost(y!, LATENCY_SPARKLINE_HEIGHT)
  }
  const flat = sparklinePoints([20, 20, 20]).split(" ")
  assert.deepStrictEqual(flat.map((point) => point.split(",")[1]), ["7.0", "7.0", "7.0"])
  assert.strictEqual(sparklinePoints([20]), "22.0,7.0")
})

it("validates installable app filenames and formats/filters structured log rows", () => {
  assert.strictEqual(isInstallableAppFilename("app-release.apk"), true)
  assert.strictEqual(isInstallableAppFilename("MyApp.app.tar.gz"), true)
  assert.strictEqual(isInstallableAppFilename("MyApp.tgz"), true)
  assert.strictEqual(isInstallableAppFilename("MyApp.zip"), true)
  assert.strictEqual(isInstallableAppFilename("screenshot.png"), false)
  assert.strictEqual(isInstallableAppFilename(""), false)

  const line = formatLogEntryLine({ ts: "14:00:00", level: "error", tag: "Auth", message: "Token expired" })
  assert.strictEqual(line, "14:00:00 ERROR Auth: Token expired")

  const rows = [
    { id: 1, ts: "14:00:00", level: "error" as const, tag: "Auth", message: "Token expired", raw: line },
    { id: 2, ts: "14:00:01", level: "info" as const, tag: "Router", message: "Navigated", raw: "14:00:01 INFO Router: Navigated" }
  ]
  assert.strictEqual(filterLogRows(rows, "").length, 2)
  assert.strictEqual(filterLogRows(rows, "expired").length, 1)
  assert.strictEqual(filterLogRows(rows, "router").length, 1)
  assert.strictEqual(filterLogRows(rows, "nomatch").length, 0)
})

it.effect("SessionPage Connect tab > lists installed apps with version, git commit and EAS build", () =>
  Effect.gen(function*() {
    const play = yield* HtmlPlay.make(SessionPage, { id: SESSION.id })
    yield* play.click(HtmlLocator.role("tab", { name: "Connect" }))
    yield* play.expect(Locator.text("Installed apps")).toExist()
    yield* play.expect(Locator.text("Example")).toExist()
    yield* play.expect(Locator.text("1.8.0 (42)")).toExist()
    yield* play.expect(Locator.text("bc86b2d")).toExist()
    yield* play.expect(Locator.text("preview-simulator")).toExist()
  }).pipe(Effect.provide(Layer.mergeAll(
    memorySimApi({
      sessions: [SESSION],
      devices: [DEVICE],
      health: defaultHealth,
      apps: [{
        id: "com.example.application",
        name: "Example",
        version: "1.8.0",
        build: "42",
        easBuild: { gitCommit: "bc86b2dcaa030f69", easBuildId: "6f4f16d9-e0aa", profile: "preview-simulator" }
      }]
    }),
    Router.memory({ routes: AppRoute, url: `/app/localhost/sessions/${SESSION.id}` }),
    TestHtmlHost.layer({ measure: () => SCREEN_BOX })
  ).pipe(Layer.provideMerge(TestHost.layer())))))
