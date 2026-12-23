import { assert, layer } from "@effect/vitest"
import { Effect, Layer, Schema } from "effect"
import { Router, UiSchema } from "effect/ui"
import { Html } from "effect/ui/html"
import { HtmlLocator, HtmlPlay, TestHtmlHost } from "effect/ui/html/testing"
import { Locator, TestHost } from "effect/ui/testing"
import { AttachRecordingVideo, registerRecordingVideo } from "../src/api/recordingPlayer.ts"
import type { RecordingMarker } from "../src/domain.ts"
import { RecordingLoadingSkeleton, RecordingPlayerPage } from "../src/pages/RecordingPlayerPage.ts"
import { AppRoute } from "../src/routes.ts"
import { activityEntry, device, memorySimApi, recording, screenshot, session, T0 } from "./memorySimApi.ts"

const MARKERS: ReadonlyArray<RecordingMarker> = [
  { t: 1.2, kind: "open", label: "open com.example.app", ok: true, geometry: { kind: "open", label: "com.example.app" } },
  { t: 8.5, kind: "tap", label: "tap @e4 Search", ok: true, geometry: { kind: "tap", x: 0.5, y: 0.5 } },
  { t: 14.2, kind: "tap", label: "tap Submit", ok: false, error: "Timeout waiting for button" }
]

const REC = recording({
  id: "rec-player-1",
  name: "checkout-e2e",
  platform: "ios",
  device: "iPhone 17 Pro",
  agent: "codex",
  gitBranch: "fix/stripe",
  gitCommit: "deadbeef123",
  durationSec: 45,
  expiresAt: new Date(T0 + 7 * 86_400_000).toISOString(),
  markerCount: MARKERS.length
})

const SHOTS = [
  screenshot({
    id: "shot-1",
    sessionId: REC.id,
    name: "login-step.png",
    at: T0 + 5_000,
    url: `/api/sessions/${REC.id}/screenshots/login-step.png`
  })
]

const VIEWPORT = { left: 0, top: 0, width: 400, height: 18, right: 400, bottom: 18, x: 0, y: 0 }

const makeEnv = (seed: Parameters<typeof memorySimApi>[0], url: string) =>
  Layer.mergeAll(
    memorySimApi(seed),
    Router.memory({ routes: AppRoute, url }),
    TestHtmlHost.layer({ measure: () => VIEWPORT })
  ).pipe(Layer.provideMerge(TestHost.layer()))

const Env = () =>
  makeEnv(
    {
      sessions: [],
      devices: [device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro" })],
      recordings: [REC],
      recordingMarkers: { [REC.id]: MARKERS },
      screenshots: SHOTS
    },
    `/app/localhost/recordings/${REC.id}?t=8.5`
  )

layer(Env(), { buildPerTest: true })("RecordingPlayerPage", (it) => {
  it.effect("renders header badges, zero-overlay video, ?t= initial highlight, speed menu, and synced activity seek", () =>
    Effect.gen(function*() {
      const calls: Array<unknown> = []
      const unregister = registerRecordingVideo(REC.id, {
        play: () => { calls.push("play") },
        pause: () => { calls.push("pause") },
        togglePlay: () => { calls.push("toggle") },
        seek: (seconds) => { calls.push(["seek", seconds]) },
        setRate: (rate) => { calls.push(["rate", rate]) },
        setSmartSpeed: (enabled) => { calls.push(["smartSpeed", enabled]) }
      })
      try {
        const play = yield* HtmlPlay.make(RecordingPlayerPage, { id: REC.id, initialTime: 8.5 })

        // Single-row header metadata
        yield* play.expect(HtmlLocator.role("heading", { name: "checkout-e2e" })).toExist()
        yield* play.expect(Locator.className("site-footer")).toBeAbsent()
        yield* play.expect(Locator.text("Codex")).toExist()
        yield* play.expect(Locator.text("iPhone 17 Pro")).toExist()
        yield* play.expect(Locator.text("fix/stripe · deadbee")).toExist()
        yield* play.expect(Locator.text("Expires in 7d")).toExist()
        yield* play.expect(Locator.text("Mote 0s · Agent 13s")).toExist()
        yield* play.expect(Locator.inside(Locator.className("player-time-row"), Locator.className("player-time"))).toExist()
        yield* play.expect(Locator.className("scrubber-thinking")).toHaveCount(2)

        // Overlays toggle lives inside Playback settings, not the toolbar
        yield* play.expect(HtmlLocator.role("button", { name: /Overlays:/ })).toBeAbsent()
        yield* play.expect(Locator.className("overlays-toggle")).toBeAbsent()
        // Portrait <video> with zero native controls and metadata preload + scrubber preview video
        const mainVideo = Locator.className("player-video")
        yield* play.expect(mainVideo).toExist()
        yield* play.expect(mainVideo).toHaveAttribute("controls", false)
        yield* play.expect(mainVideo).toHaveAttribute("preload", "auto")
        yield* play.expect(mainVideo).toHaveAttribute("autoplay", "true")
        yield* play.expect(mainVideo).toHaveAttribute("muted", "true")
        yield* play.expect(mainVideo).toHaveAttribute("playsinline", "true")
        yield* play.expect(mainVideo).toHaveAttribute("muted", "true")
        yield* play.expect(Locator.className("scrubber-preview-video")).toExist()

        // Deep-link ?t=8.5 highlights marker index 1 ("tap @e4 Search") with aria-current="true"
        const currentItem = Locator.attr("aria-current", "true")
        yield* play.expect(currentItem).toHaveCount(1)
        yield* play.expect(Locator.inside(currentItem, Locator.text("tap @e4 Search"))).toExist()

        // Play/Pause button invokes controller
        yield* play.click(HtmlLocator.role("button", { name: "Play" }))
        assert.deepStrictEqual(calls.at(-1), "toggle")

        // Playback settings gear trigger: defaults show gear only, then a compact non-default summary
        const settingsTrigger = HtmlLocator.role("button", { name: "Playback settings" })
        yield* play.expect(settingsTrigger).toExist()
        yield* play.expect(settingsTrigger).toHaveAttribute("title", "Playback speed & quality")
        yield* play.expect(Locator.inside(settingsTrigger, Locator.className("playback-settings-summary"))).toBeAbsent()
        yield* play.click(settingsTrigger)
        yield* play.expect(HtmlLocator.role("menu", { name: "Playback speed options" })).toExist()
        yield* play.expect(HtmlLocator.role("group", { name: "Speed" })).toExist()
        yield* play.expect(HtmlLocator.role("group", { name: "Quality" })).toExist()
        yield* play.expect(HtmlLocator.role("menuitemradio", { name: "1x" })).toHaveAttribute("aria-checked", "true")
        yield* play.expect(HtmlLocator.role("menuitemradio", { name: "Source" })).toHaveAttribute("aria-checked", "true")

        // Overlays switch lives below Quality and toggles live replay overlay items
        const overlaysSwitch = HtmlLocator.role("switch", { name: "Overlays" })
        yield* play.expect(overlaysSwitch).toExist()
        yield* play.expect(overlaysSwitch).toHaveAttribute("aria-checked", "true")
        yield* play.expect(overlaysSwitch).toHaveAttribute("title", "Interaction overlays: On")
        yield* play.expect(Locator.className("interaction-point")).toExist()
        yield* play.click(overlaysSwitch)
        const overlaysSwitchOff = HtmlLocator.role("switch", { name: "Overlays" })
        yield* play.expect(overlaysSwitchOff).toHaveAttribute("aria-checked", "false")
        yield* play.expect(overlaysSwitchOff).toHaveAttribute("title", "Interaction overlays: Off")
        yield* play.expect(Locator.className("interaction-point")).toBeAbsent()
        yield* play.expect(HtmlLocator.role("menu", { name: "Playback speed options" })).toExist()

        yield* play.click(HtmlLocator.role("menuitemradio", { name: "2x" }))
        assert.deepStrictEqual(calls.at(-1), ["rate", 2])
        yield* play.expect(
          Locator.inside(HtmlLocator.role("button", { name: "Playback settings" }), Locator.text("2x"))
        ).toExist()

        yield* play.click(HtmlLocator.role("button", { name: "Playback settings" }))
        yield* play.expect(HtmlLocator.role("menuitemradio", { name: "2x" })).toHaveAttribute("aria-checked", "true")
        yield* play.click(HtmlLocator.role("menuitemradio", { name: "720p" }))
        yield* play.expect(Locator.className("player-video"))
          .toHaveAttribute("src", `/api/recordings/${REC.id}/video?res=720p`)
        yield* play.expect(
          Locator.inside(HtmlLocator.role("button", { name: "Playback settings" }), Locator.text("2x · 720p"))
        ).toExist()

        // Non-Original stream failure falls back to the original stream without breaking playback
        yield* play.mounted(AttachRecordingVideo, { _tag: "error" })
        yield* play.expect(Locator.className("player-video"))
          .toHaveAttribute("src", `/api/recordings/${REC.id}/video`)
        yield* play.expect(Locator.text("Video could not be loaded")).toBeAbsent()
        yield* play.expect(
          Locator.inside(HtmlLocator.role("button", { name: "Playback settings" }), Locator.text("2x"))
        ).toExist()

        // Outside click and Escape close the popover
        yield* play.click(HtmlLocator.role("button", { name: "Playback settings" }))
        yield* play.expect(HtmlLocator.role("menu", { name: "Playback speed options" })).toExist()
        yield* play.click(Locator.className("playback-menu-backdrop"))
        yield* play.expect(HtmlLocator.role("menu", { name: "Playback speed options" })).toBeAbsent()
        yield* play.click(HtmlLocator.role("button", { name: "Playback settings" }))
        yield* play.press("Escape")
        yield* play.expect(HtmlLocator.role("menu", { name: "Playback speed options" })).toBeAbsent()

        // Restore Original quality for the rest of the suite
        yield* play.click(HtmlLocator.role("button", { name: "Playback settings" }))
        yield* play.click(HtmlLocator.role("menuitemradio", { name: "Source" }))
        yield* play.expect(Locator.className("player-video"))
          .toHaveAttribute("src", `/api/recordings/${REC.id}/video`)

        // Clicking an Activity marker seeks and updates aria-current="true"
        yield* play.click(HtmlLocator.role("button", { name: /Jump to 0:14\.2: tap Submit/ }))
        assert.deepStrictEqual(calls.at(-1), ["seek", 14.2])
        yield* play.expect(Locator.inside(Locator.attr("aria-current", "true"), Locator.text("tap Submit"))).toExist()

        // Video timeupdate advances synced state
        yield* play.mounted(AttachRecordingVideo, {
          _tag: "timeupdate",
          currentTime: 1.5,
          duration: 45,
          smartBoosting: false
        })
        yield* play.expect(Locator.inside(Locator.attr("aria-current", "true"), Locator.text("open com.example.app"))).toExist()
        yield* play.expect(Locator.text("✦ Thinking · 0.3s / 7.3s")).toExist()
        // Status pills render outside the device frame in .stage-status-pills (never on Dynamic Island)
        yield* play.expect(
          Locator.inside(Locator.className("stage-status-pills"), Locator.className("thinking-pill"))
        ).toExist()
        yield* play.expect(Locator.className("is-dynamic-island")).toBeAbsent()
        yield* play.expect(Locator.className("thinking-pill-dot")).toExist()

        // Buffered range and buffering spinner pill follow video events
        yield* play.mounted(AttachRecordingVideo, { _tag: "buffer", buffered: 22.5, duration: 45 })
        yield* play.expect(Locator.className("scrubber-buffered")).toHaveStyle({ transform: "scaleX(0.5)" })
        yield* play.mounted(AttachRecordingVideo, { _tag: "buffering", buffering: true })
        yield* play.expect(Locator.text("Buffering…")).toExist()
        yield* play.expect(
          Locator.inside(Locator.className("stage-status-pills"), Locator.className("player-buffering-pill"))
        ).toExist()
        yield* play.expect(Locator.className("is-dynamic-island")).toBeAbsent()
        yield* play.mounted(AttachRecordingVideo, { _tag: "buffering", buffering: false })
        yield* play.expect(Locator.text("Buffering…")).toBeAbsent()

        // Download MP4 link and Copy link button exist
        yield* play.expect(HtmlLocator.role("link", { name: "Download MP4" })).toExist()
        yield* play.expect(HtmlLocator.role("button", { name: "Copy link at current timestamp" })).toExist()

        // Inspector tabs match SessionPage: Activity | Screenshots (no Connect)
        yield* play.expect(HtmlLocator.role("tab", { name: /^Activity/ })).toExist()
        yield* play.expect(HtmlLocator.role("tab", { name: /^Screenshots/ })).toExist()
        yield* play.expect(HtmlLocator.role("tab", { name: /Connect/ })).toBeAbsent()
        yield* play.click(HtmlLocator.role("tab", { name: /^Screenshots/ }))
        yield* play.expect(Locator.text("login-step.png")).toExist()
        const shotImg = HtmlLocator.role("img", { name: "login-step.png" })
        yield* play.expect(shotImg).toExist()
        yield* play.expect(shotImg).toHaveAttribute("src", `/api/sessions/${REC.id}/screenshots/login-step.png?thumb=1`)
        yield* play.expect(shotImg).toHaveAttribute("loading", "lazy")
        yield* play.expect(shotImg).toHaveAttribute("decoding", "async")
        const openShotBtn = HtmlLocator.role("button", { name: "Open screenshot login-step.png" })
        yield* play.expect(openShotBtn).toExist()
        yield* play.click(openShotBtn)
        const lightbox = HtmlLocator.role("dialog")
        yield* play.expect(lightbox).toExist()
        yield* play.expect(Locator.inside(lightbox, HtmlLocator.role("img", { name: "login-step.png" }))).toHaveAttribute(
          "src",
          `/api/sessions/${REC.id}/screenshots/login-step.png`
        )
        yield* play.click(HtmlLocator.role("button", { name: "Close screenshot viewer" }))
        yield* play.expect(lightbox).toBeAbsent()
        yield* play.click(HtmlLocator.role("tab", { name: /^Activity/ }))
        yield* play.expect(HtmlLocator.role("button", { name: /Jump to 0:14\.2: tap Submit/ })).toExist()

        // Compact zoom controls sit beside playback settings and scale the phone frame + overlay
        yield* play.click(HtmlLocator.role("button", { name: "Playback settings" }))
        const overlaysOffSwitch = HtmlLocator.role("switch", { name: "Overlays" })
        yield* play.expect(overlaysOffSwitch).toHaveAttribute("aria-checked", "false")
        yield* play.click(overlaysOffSwitch)
        yield* play.expect(HtmlLocator.role("switch", { name: "Overlays" })).toHaveAttribute("aria-checked", "true")
        yield* play.click(Locator.className("playback-menu-backdrop"))
        yield* play.expect(HtmlLocator.role("menu", { name: "Playback speed options" })).toBeAbsent()
        const frame = Locator.className("player-video-frame")
        yield* play.expect(frame).toHaveStyle({ "--zoom": "1" })
        yield* play.expect(Locator.inside(frame, Locator.className("interaction-overlay"))).toExist()
        yield* play.expect(HtmlLocator.role("button", { name: "Reset zoom" })).toHaveText("100%")
        yield* play.click(HtmlLocator.role("button", { name: "Zoom in" }))
        yield* play.expect(HtmlLocator.role("button", { name: "Reset zoom" })).toHaveText("125%")
        yield* play.expect(frame).toHaveStyle({ "--zoom": "1.25" })
        yield* play.expect(Locator.inside(frame, Locator.className("interaction-overlay"))).toExist()
        yield* play.click(HtmlLocator.role("button", { name: "Zoom in" }))
        yield* play.expect(HtmlLocator.role("button", { name: "Reset zoom" })).toHaveText("150%")
        yield* play.expect(HtmlLocator.role("button", { name: "Zoom in" })).toBeDisabled()
        yield* play.click(HtmlLocator.role("button", { name: "Reset zoom" }))
        yield* play.expect(HtmlLocator.role("button", { name: "Reset zoom" })).toHaveText("100%")
        yield* play.click(HtmlLocator.role("button", { name: "Zoom out" }))
        yield* play.click(HtmlLocator.role("button", { name: "Zoom out" }))
        yield* play.expect(HtmlLocator.role("button", { name: "Reset zoom" })).toHaveText("50%")
        yield* play.expect(HtmlLocator.role("button", { name: "Zoom out" })).toBeDisabled()

        // Buffering clears immediately at the end of the video instead of sticking at 0:45 / 0:45.
        yield* play.mounted(AttachRecordingVideo, { _tag: "buffering", buffering: true })
        yield* play.mounted(AttachRecordingVideo, { _tag: "ended", duration: 45 })
        yield* play.expect(Locator.text("Buffering…")).toBeAbsent()
        yield* play.expect(Locator.text("0:45 / 0:45")).toExist()
      } finally {
        unregister()
      }
    }))
})

const NO_VIDEO = recording({
  id: "rec-novideo",
  name: "no-video-flow",
  platform: "ios",
  device: "iPhone 17 Pro",
  hasVideo: false,
  markerCount: 2
})
const NO_VIDEO_MARKERS: ReadonlyArray<RecordingMarker> = [
  { t: 1.0, kind: "tap", label: "tap @e1 Login", ok: true },
  { t: 3.0, kind: "tap", label: "tap @e2 Submit", ok: false, error: "boom" }
]

layer(
  makeEnv(
    {
      sessions: [],
      devices: [device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro" })],
      recordings: [NO_VIDEO],
      recordingMarkers: { [NO_VIDEO.id]: NO_VIDEO_MARKERS },
      screenshots: [screenshot({ id: "nv-shot", sessionId: NO_VIDEO.id, name: "no-video.png" })]
    },
    `/app/localhost/recordings/${NO_VIDEO.id}`
  ),
  { buildPerTest: true }
)("RecordingPlayerPage (no video)", (it) => {
  it.effect("shows an empty phone frame with usable Activity and Screenshots tabs and no scrubber", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(RecordingPlayerPage, { id: NO_VIDEO.id, initialTime: null })
      yield* play.expect(Locator.text("No video recorded for this session")).toExist()
      yield* play.expect(Locator.tag("video")).toBeAbsent()
      yield* play.expect(Locator.className("scrubber-track")).toBeAbsent()
      yield* play.expect(HtmlLocator.role("slider", { name: "Seek timeline" })).toBeAbsent()
      yield* play.expect(HtmlLocator.role("button", { name: "Play" })).toBeAbsent()
      yield* play.expect(HtmlLocator.role("button", { name: "Playback settings" })).toBeAbsent()

      yield* play.expect(HtmlLocator.role("tab", { name: /^Activity/ })).toExist()
      yield* play.click(HtmlLocator.role("button", { name: /Jump to 0:01\.0: tap @e1 Login/ }))
      yield* play.expect(Locator.inside(Locator.attr("aria-current", "true"), Locator.text("tap @e1 Login"))).toExist()

      yield* play.click(HtmlLocator.role("tab", { name: /^Screenshots/ }))
      yield* play.expect(Locator.text("no-video.png")).toExist()
      yield* play.expect(Locator.className("shot-md")).toExist()
    }))
})

const STOPPED_SESSION = session({
  id: "sess-timeline",
  name: "login-timeline",
  platform: "ios",
  status: "stopped",
  endedAt: T0 + 30_000,
  artifacts: 1,
  lastCommand: "tap @e4"
})
const STOPPED_ACTIVITY = [
  activityEntry({ id: "a1", sessionId: STOPPED_SESSION.id, at: T0 + 2_000, kind: "open", command: "open", args: "com.example.app" }),
  activityEntry({ id: "a2", sessionId: STOPPED_SESSION.id, at: T0 + 10_000, kind: "tap", command: "tap", ref: "@e4" })
]

layer(
  makeEnv(
    {
      sessions: [STOPPED_SESSION],
      devices: [device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro" })],
      recordings: [],
      activity: STOPPED_ACTIVITY,
      screenshots: [screenshot({ id: "tl-shot", sessionId: STOPPED_SESSION.id, name: "timeline-shot.png" })]
    },
    `/app/localhost/recordings/${STOPPED_SESSION.id}`
  ),
  { buildPerTest: true }
)("RecordingPlayerPage (session without recording)", (it) => {
  it.effect("falls back to session activity and screenshots when the recording 404s", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(RecordingPlayerPage, { id: STOPPED_SESSION.id, initialTime: null })
      yield* play.expect(HtmlLocator.role("heading", { name: "login-timeline" })).toExist()
      yield* play.expect(Locator.text("No video recorded for this session")).toExist()
      yield* play.expect(Locator.text("Recording unavailable")).toBeAbsent()
      yield* play.expect(Locator.tag("video")).toBeAbsent()
      yield* play.expect(Locator.className("scrubber-track")).toBeAbsent()

      yield* play.expect(HtmlLocator.role("tab", { name: /^Activity/ })).toExist()
      yield* play.expect(Locator.text("open com.example.app")).toExist()
      yield* play.click(HtmlLocator.role("button", { name: /Jump to 0:10\.0: tap @e4/ }))
      yield* play.expect(Locator.inside(Locator.attr("aria-current", "true"), Locator.text("tap @e4"))).toExist()

      yield* play.click(HtmlLocator.role("tab", { name: /^Screenshots/ }))
      yield* play.expect(Locator.text("timeline-shot.png")).toExist()
      yield* play.expect(HtmlLocator.role("tab", { name: /Connect/ })).toBeAbsent()
    }))
})

const INSTALL_REC = recording({
  id: "rec-install",
  name: "install-flow",
  platform: "ios",
  device: "iPhone 17 Pro",
  agent: "codex",
  durationSec: 20,
  markerCount: 3
})
const INSTALL_MARKERS: ReadonlyArray<RecordingMarker> = [
  { t: 1.0, kind: "open", label: "open com.example.app", ok: true },
  { t: 5.0, kind: "install", label: "installed com.example.app", ok: true },
  { t: 9.0, kind: "tap", label: "tap @e1 Start", ok: true }
]

layer(
  makeEnv(
    {
      sessions: [],
      devices: [device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro" })],
      recordings: [INSTALL_REC],
      recordingMarkers: { [INSTALL_REC.id]: INSTALL_MARKERS },
      screenshots: []
    },
    `/app/localhost/recordings/${INSTALL_REC.id}?t=3`
  ),
  { buildPerTest: true }
)("RecordingPlayerPage (install spans)", (it) => {
  it.effect("renders install scrubber spans and the live Installing app pill inside install spans", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(RecordingPlayerPage, { id: INSTALL_REC.id, initialTime: 3 })
      yield* play.expect(Locator.className("scrubber-install-span")).toHaveCount(1)
      yield* play.expect(Locator.className("scrubber-thinking")).toHaveCount(1)
      yield* play.expect(Locator.text("Installing app…")).toExist()
      yield* play.expect(Locator.className("install-pill-dot")).toExist()
      yield* play.expect(
        Locator.inside(Locator.className("stage-status-pills"), Locator.className("install-pill"))
      ).toExist()
      yield* play.expect(Locator.className("is-dynamic-island")).toBeAbsent()

      yield* play.mounted(AttachRecordingVideo, {
        _tag: "timeupdate",
        currentTime: 6,
        duration: 20,
        smartBoosting: false
      })
      yield* play.expect(Locator.text("Installing app…")).toBeAbsent()
    }))
})

const ANDROID_REC = recording({
  id: "rec-android",
  name: "android-flow",
  platform: "android",
  device: "Pixel 8 API 36",
  agent: "codex",
  durationSec: 20,
  markerCount: 2
})
const ANDROID_MARKERS: ReadonlyArray<RecordingMarker> = [
  { t: 1.0, kind: "open", label: "open com.example.app", ok: true },
  { t: 8.0, kind: "tap", label: "tap @e1 Start", ok: true }
]

layer(
  makeEnv(
    {
      sessions: [],
      devices: [device({ id: "pixel-8", platform: "android", name: "Pixel 8 API 36" })],
      recordings: [ANDROID_REC],
      recordingMarkers: { [ANDROID_REC.id]: ANDROID_MARKERS },
      screenshots: []
    },
    `/app/localhost/recordings/${ANDROID_REC.id}?t=2.5`
  ),
  { buildPerTest: true }
)("RecordingPlayerPage (Android fallback)", (it) => {
  it.effect("keeps the floating stage thinking pill on Android without Dynamic Island styling", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(RecordingPlayerPage, { id: ANDROID_REC.id, initialTime: 2.5 })
      yield* play.expect(Locator.text("✦ Thinking · 1.5s / 7.0s")).toExist()
      yield* play.expect(
        Locator.inside(Locator.className("stage-status-pills"), Locator.className("thinking-pill"))
      ).toExist()
      yield* play.expect(Locator.className("is-dynamic-island")).toBeAbsent()
    }))
})

const FIND_PROBE_REC = recording({
  id: "rec-find-probes",
  name: "find-probes-flow",
  platform: "ios",
  device: "iPhone 17 Pro",
  agent: "codex",
  durationSec: 30,
  markerCount: 7
})
const FIND_PROBE_MARKERS: ReadonlyArray<RecordingMarker> = [
  { t: 1.0, kind: "open", label: "open com.example.app", ok: true },
  { t: 5.0, kind: "snapshot", label: "find home (0 matched)", ok: true },
  { t: 6.0, kind: "snapshot", label: "find home (0 matched)", ok: true },
  { t: 7.0, kind: "snapshot", label: "find home (0 matched)", ok: true },
  { t: 10.0, kind: "tap", label: "tap @e1 Login", ok: true },
  { t: 15.0, kind: "snapshot", label: "find settings (0 matched)", ok: true },
  { t: 20.0, kind: "tap", label: "tap @e2 Done", ok: true }
]

layer(
  makeEnv(
    {
      sessions: [],
      devices: [device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro" })],
      recordings: [FIND_PROBE_REC],
      recordingMarkers: { [FIND_PROBE_REC.id]: FIND_PROBE_MARKERS },
      screenshots: []
    },
    `/app/localhost/recordings/${FIND_PROBE_REC.id}`
  ),
  { buildPerTest: true }
)("RecordingPlayerPage (missed find probes)", (it) => {
  it.effect("collapses consecutive 0-matched find probes in the Activity list and scrubber, with click-to-expand", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(RecordingPlayerPage, { id: FIND_PROBE_REC.id, initialTime: null })

      // Three consecutive missed probes collapse into one row and one scrubber dot
      yield* play.expect(Locator.inside(Locator.className("scrubber-markers"), Locator.className("marker-cluster-pill"))).toHaveCount(5)
      yield* play.expect(Locator.className("player-marker-item")).toHaveCount(5)
      yield* play.expect(Locator.text("3 missed find probes")).toExist()
      yield* play.expect(Locator.text("3 find probes (0 matched)")).toExist()
      yield* play.expect(HtmlLocator.role("button", { name: /Jump to .*find home/ })).toBeAbsent()

      const summary = HtmlLocator.role("button", { name: /3 missed find probes/ })
      yield* play.expect(summary).toHaveAttribute("aria-expanded", "false")
      yield* play.click(summary)
      const expandedSummary = HtmlLocator.role("button", { name: /3 missed find probes/ })
      yield* play.expect(expandedSummary).toHaveAttribute("aria-expanded", "true")
      yield* play.expect(HtmlLocator.role("button", { name: /Jump to 0:05\.0: find home \(0 matched\)/ })).toExist()
      yield* play.expect(HtmlLocator.role("button", { name: /Jump to 0:06\.0: find home \(0 matched\)/ })).toExist()
      yield* play.expect(HtmlLocator.role("button", { name: /Jump to 0:07\.0: find home \(0 matched\)/ })).toExist()
      yield* play.expect(Locator.className("player-marker-item")).toHaveCount(8)

      yield* play.click(expandedSummary)
      yield* play.expect(HtmlLocator.role("button", { name: /3 missed find probes/ })).toHaveAttribute("aria-expanded", "false")
      yield* play.expect(HtmlLocator.role("button", { name: /Jump to .*find home/ })).toBeAbsent()
      yield* play.expect(Locator.className("player-marker-item")).toHaveCount(5)

      // A lone 0-matched probe stays a normal marker row
      yield* play.expect(HtmlLocator.role("button", { name: /Jump to 0:15\.0: find settings \(0 matched\)/ })).toExist()
    }))
})

const INFERRED_AGENT_REC = recording({
  id: "rec-agent-inferred",
  name: "Inferred Agent Run",
  platform: "ios",
  device: "iPhone 16 Pro",
  durationSec: 12,
  markerCount: 2,
  hasVideo: false,
  hasThumbnail: false
})
const INFERRED_AGENT_MARKERS: ReadonlyArray<RecordingMarker> = [
  { t: 1, kind: "tap", label: "tap @e1", ok: true, actor: "agent" },
  { t: 4, kind: "fill", label: "fill @e2 hi", ok: true, actor: "agent" }
]
const HUMAN_ONLY_REC = recording({
  id: "rec-human-only",
  name: "Human Only Run",
  platform: "ios",
  device: "iPhone 16 Pro",
  durationSec: 12,
  markerCount: 2,
  hasVideo: false,
  hasThumbnail: false
})
const HUMAN_ONLY_MARKERS: ReadonlyArray<RecordingMarker> = [
  { t: 1, kind: "tap", label: "tap @e1", ok: true, actor: "human" },
  { t: 4, kind: "swipe", label: "swipe up", ok: true, actor: "human" }
]

layer(
  makeEnv(
    {
      sessions: [],
      devices: [device({ id: "iphone-16-pro", platform: "ios", name: "iPhone 16 Pro" })],
      recordings: [INFERRED_AGENT_REC, HUMAN_ONLY_REC],
      recordingMarkers: {
        [INFERRED_AGENT_REC.id]: INFERRED_AGENT_MARKERS,
        [HUMAN_ONLY_REC.id]: HUMAN_ONLY_MARKERS
      },
      screenshots: []
    },
    `/app/localhost/recordings/${INFERRED_AGENT_REC.id}`
  ),
  { buildPerTest: true }
)("RecordingPlayerPage (inferred agent badge)", (it) => {
  it.effect("renders Agent badge when agent is omitted but markers include actor agent", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(RecordingPlayerPage, { id: INFERRED_AGENT_REC.id, initialTime: null })
      const badges = Locator.className("player-badges")
      yield* play.expect(Locator.inside(badges, Locator.text("Agent"))).toExist()
      yield* play.expect(Locator.inside(badges, Locator.text("Manual"))).toBeAbsent()
    }))

  it.effect("renders Manual badge when agent is omitted and markers are only human", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(RecordingPlayerPage, { id: HUMAN_ONLY_REC.id, initialTime: null })
      const badges = Locator.className("player-badges")
      yield* play.expect(Locator.inside(badges, Locator.text("Manual"))).toExist()
    }))
})

const RecordingLoadingHarness = Html.component({
  name: "RecordingLoadingHarness",
  model: Schema.Struct({}),
  message: UiSchema.TaggedEnum({ Noop: {} })
}).make({
  init: () => ({}),
  update: { Noop: ($) => $.model },
  view: (h) => RecordingLoadingSkeleton(h)
})

layer(TestHost.layer(), { buildPerTest: true })("RecordingPlayerPage loading skeleton", (it) => {
  it.effect("renders a matching two-column phone + scrubber + activity skeleton", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(RecordingLoadingHarness, {})
      yield* play.expect(Locator.className("player-page")).toExist()
      yield* play.expect(Locator.className("player-body")).toExist()
      yield* play.expect(Locator.className("player-skeleton-phone")).toExist()
      yield* play.expect(Locator.className("player-skeleton-screen")).toExist()
      yield* play.expect(Locator.className("scrubber-skeleton")).toExist()
      yield* play.expect(Locator.className("player-rail")).toExist()
      yield* play.expect(Locator.className("player-skeleton-row")).toHaveCount(8)
      yield* play.expect(Locator.className("site-footer")).toBeAbsent()
    }))
})

const ROTATE_REC = recording({
  id: "rec-rotate-1",
  name: "landscape-flow",
  platform: "ios",
  device: "iPhone 17 Pro",
  durationSec: 20,
  markerCount: 3
})

const ROTATE_MARKERS: ReadonlyArray<RecordingMarker> = [
  { t: 1, kind: "open", label: "open com.example.app", ok: true },
  { t: 5, kind: "press", label: "rotate landscapeRight", ok: true },
  { t: 12, kind: "press", label: "rotate", ok: true }
]

layer(
  makeEnv(
    {
      sessions: [],
      devices: [device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro" })],
      recordings: [ROTATE_REC],
      recordingMarkers: { [ROTATE_REC.id]: ROTATE_MARKERS }
    },
    `/app/localhost/recordings/${ROTATE_REC.id}`
  ),
  { buildPerTest: true }
)("RecordingPlayerPage (orientation markers)", (it) => {
  it.effect("applies and clears landscape bezel state when jumping across rotate markers", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(RecordingPlayerPage, { id: ROTATE_REC.id, initialTime: 0 })
      const frame = Locator.className("player-video-frame")
      const landscapeFrame = Locator.className("is-landscape")

      yield* play.expect(frame).toExist()
      yield* play.expect(landscapeFrame).toBeAbsent()

      // Jump to rotate landscapeRight marker at t=5s
      yield* play.click(HtmlLocator.role("button", { name: /Jump to 0:05\.0: rotate landscapeRight/ }))
      yield* play.expect(landscapeFrame).toExist()
      yield* play.expect(landscapeFrame).toHaveAttribute("data-orientation", "landscapeRight")

      // Jump to bare rotate marker at t=12s -> toggles back to portrait
      yield* play.click(HtmlLocator.role("button", { name: /Jump to 0:12\.0: rotate/ }))
      yield* play.expect(landscapeFrame).toBeAbsent()

      // Scrub backward to t=5s -> returns to landscapeRight
      yield* play.click(HtmlLocator.role("button", { name: /Jump to 0:05\.0: rotate landscapeRight/ }))
      yield* play.expect(landscapeFrame).toExist()
      yield* play.expect(landscapeFrame).toHaveAttribute("data-orientation", "landscapeRight")
    }))
})

const TIMED_REC = recording({ id: "rec-timed", name: "timed", platform: "ios", device: "iPhone 17 Pro", agent: "codex", durationSec: 20, markerCount: 2 })
const TIMED_MARKERS: ReadonlyArray<RecordingMarker> = [
  { t: 1, kind: "snapshot", label: "snapshot", ok: true, durationMs: 100 },
  { t: 7, kind: "tap", label: "tap Continue", ok: true, durationMs: 23 }
]

layer(
  makeEnv(
    {
      sessions: [],
      devices: [device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro" })],
      recordings: [REC, TIMED_REC],
      recordingMarkers: { [REC.id]: MARKERS, [TIMED_REC.id]: TIMED_MARKERS },
      screenshots: []
    },
    `/app/localhost/recordings/${TIMED_REC.id}`
  ),
  { buildPerTest: true }
)("RecordingPlayerPage (mote vs idle timing)", (it) => {
  it.effect("splits mote time from idle wait and shows the rail summary", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(RecordingPlayerPage, { id: TIMED_REC.id, initialTime: null })
      yield* play.expect(Locator.inside(Locator.className("player-timing-summary"), Locator.text("mote 123ms"))).toExist()
      yield* play.expect(Locator.inside(Locator.className("player-timing-summary"), Locator.text("idle 6.0s"))).toExist()
      yield* play.expect(Locator.text("6.0s idle")).toExist()
      yield* play.expect(Locator.text("23ms")).toExist()
      yield* play.expect(Locator.className("marker-delta")).toBeAbsent()
    }))

  it.effect("keeps legacy +Δs deltas and omits the summary without durationMs", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(RecordingPlayerPage, { id: REC.id, initialTime: null })
      yield* play.expect(Locator.className("player-timing-summary")).toBeAbsent()
      yield* play.expect(Locator.className("marker-idle-gap")).toBeAbsent()
      yield* play.expect(Locator.text("+7.3s")).toExist()
    }))
})
