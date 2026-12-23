// @vitest-environment happy-dom
import { assert, beforeEach, describe, it } from "@effect/vitest"
import { Effect, Layer } from "effect"
import { Router } from "effect/ui"
import { HtmlLocator, HtmlPlay, TestHtmlHost } from "effect/ui/html/testing"
import { Locator, TestHost } from "effect/ui/testing"
import { AppNoDeps } from "../src/App.ts"
import { RefreshHost, SwitchHost } from "../src/api/commands.ts"
import {
  CLOUD_TOKEN_STORAGE_KEY,
  CLOUD_URL_STORAGE_KEY,
  cloudDomainOf,
  cloudOriginFromDomain
} from "../src/api/cloudReplay.ts"
import { GetHost } from "../src/api/queries.ts"
import type { RecordingMarker } from "../src/domain.ts"
import { buildSharedTimestampLink, RecordingPlayerPage } from "../src/pages/RecordingPlayerPage.ts"
import { AppRoute } from "../src/routes.ts"
import { device, health as defaultHealth, memorySimApi, recording, T0 } from "./memorySimApi.ts"

const setUrl = (url: string) => {
  ;(window as unknown as { happyDOM: { setURL(value: string): void } }).happyDOM.setURL(url)
}

const CLOUD_URL = "https://cloud.test"
const SHARED_ID = "replay-shared-1"
const SHARED_REC = recording({
  id: SHARED_ID,
  name: "shared-checkout",
  platform: "ios",
  device: "iPhone 17 Pro",
  agent: "codex",
  durationSec: 45,
  markerCount: 4,
  expiresAt: new Date(T0 + 20 * 86_400_000).toISOString()
})
const SHARED_MARKERS: ReadonlyArray<RecordingMarker> = [
  { t: 1.2, kind: "open", label: "open com.example.app", ok: true, geometry: { kind: "open", label: "com.example.app" } },
  { t: 2.5, kind: "tap", label: "tap @e4 Search", ok: true, actor: "agent", geometry: { kind: "tap", x: 0.5, y: 0.5 } },
  { t: 8.5, kind: "tap", label: "tap @e5 Continue", ok: true, actor: "agent" },
  { t: 14.2, kind: "tap", label: "tap Submit", ok: false, actor: "agent", error: "Timeout waiting for button" }
]

const CLOUD_PAYLOAD = {
  recording: {
    id: SHARED_ID,
    name: SHARED_REC.name,
    platform: SHARED_REC.platform,
    device: SHARED_REC.device,
    agent: SHARED_REC.agent,
    durationSec: SHARED_REC.durationSec,
    markerCount: SHARED_MARKERS.length,
    sessionId: SHARED_REC.sessionId,
    visibility: "unlisted",
    videoSize: 1234,
    thumbSize: 456,
    createdAt: new Date(T0).toISOString(),
    expiresAt: SHARED_REC.expiresAt
  },
  markers: SHARED_MARKERS,
  videoUrl: `/api/replays/${SHARED_ID}/video`,
  qualities: ["720p"],
  thumbnailUrl: `/api/replays/${SHARED_ID}/thumb`
}

const VIEWPORT = { left: 0, top: 0, width: 400, height: 18, right: 400, bottom: 18, x: 0, y: 0 }

const jsonResponse = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" }
  })

const appEnv = (seed: Parameters<typeof memorySimApi>[0], url: string) =>
  Layer.mergeAll(
    Layer.mergeAll(GetHost.layer, SwitchHost.layer, RefreshHost.layer).pipe(
      Layer.provideMerge(memorySimApi(seed))
    ),
    Router.memory({ routes: AppRoute, url }),
    TestHtmlHost.layer({ measure: () => VIEWPORT })
  ).pipe(Layer.provideMerge(TestHost.layer()))

const playerEnv = (seed: Parameters<typeof memorySimApi>[0], url: string) =>
  Layer.mergeAll(
    memorySimApi(seed),
    Router.memory({ routes: AppRoute, url }),
    TestHtmlHost.layer({ measure: () => VIEWPORT })
  ).pipe(Layer.provideMerge(TestHost.layer()))

const withFetch = <A, E, R>(
  impl: (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>,
  effect: Effect.Effect<A, E, R>
) =>
  Effect.acquireUseRelease(
    Effect.sync(() => {
      const original = globalThis.fetch
      globalThis.fetch = impl as typeof fetch
      return original
    }),
    () => effect,
    (original) => Effect.sync(() => { globalThis.fetch = original })
  )

const withClipboard = <A, E, R>(
  writeText: (text: string) => Promise<void>,
  effect: Effect.Effect<A, E, R>
) =>
  Effect.acquireUseRelease(
    Effect.sync(() => {
      const original = Object.getOwnPropertyDescriptor(globalThis.navigator, "clipboard")
      Object.defineProperty(globalThis.navigator, "clipboard", {
        value: { writeText },
        configurable: true
      })
      return original
    }),
    () => effect,
    (original) =>
      Effect.sync(() => {
        if (original === undefined) {
          Reflect.deleteProperty(globalThis.navigator, "clipboard")
        } else {
          Object.defineProperty(globalThis.navigator, "clipboard", original)
        }
      })
  )

beforeEach(() => {
  localStorage.clear()
  setUrl("http://localhost:3000/")
})

describe("Cloud shared replays", () => {
  it.effect("loads /r/:id from Mote Cloud with no host connection, bearer token, or host controls", () => {
    let hostReads = 0
    const requests: Array<{ readonly url: string; readonly init: RequestInit | undefined }> = []
    localStorage.setItem(CLOUD_URL_STORAGE_KEY, CLOUD_URL)
    setUrl(`https://mote.now/r/${SHARED_ID}?t=2.5`)
    return withFetch(
      async (input, init) => {
        const url = String(input)
        requests.push({ url, init })
        if (url.startsWith("/version.json")) return jsonResponse(null, 404)
        if (url === `${CLOUD_URL}/api/replays/${SHARED_ID}`) return jsonResponse(CLOUD_PAYLOAD)
        return jsonResponse({ error: "not found" }, 404)
      },
      Effect.gen(function*() {
        const play = yield* HtmlPlay.make(AppNoDeps, Router.props(AppRoute))
        yield* play.expect(HtmlLocator.role("heading", { name: "shared-checkout" })).toExist()
        yield* play.expect(Locator.text("Shared Replay")).toExist()
        const openMote = HtmlLocator.role("link", { name: "Open Mote" })
        yield* play.expect(openMote).toExist()
        yield* play.expect(openMote).toHaveAttribute("href", "/app/localhost/sessions")

        // No host switcher, settings, version pill, or Share button on public replays.
        yield* play.expect(HtmlLocator.role("button", { name: "Switch host" })).toBeAbsent()
        yield* play.expect(HtmlLocator.role("button", { name: "Settings" })).toBeAbsent()
        yield* play.expect(HtmlLocator.role("button", { name: "Changelog" })).toBeAbsent()
        yield* play.expect(HtmlLocator.role("button", { name: "Share" })).toBeAbsent()

        // Video, scrubber, overlays, out-of-frame stage status pill, and activity timeline all work.
        yield* play.expect(Locator.className("player-video"))
          .toHaveAttribute("src", `${CLOUD_URL}/api/replays/${SHARED_ID}/video`)
        yield* play.expect(Locator.className("scrubber-preview-video"))
          .toHaveAttribute("src", `${CLOUD_URL}/api/replays/${SHARED_ID}/video`)
        yield* play.expect(HtmlLocator.role("slider", { name: "Seek timeline" })).toExist()
        yield* play.expect(Locator.className("interaction-overlay")).toExist()
        yield* play.expect(
          Locator.inside(Locator.className("stage-status-pills"), Locator.className("thinking-pill"))
        ).toExist()
        yield* play.expect(Locator.className("is-dynamic-island")).toBeAbsent()
        yield* play.expect(Locator.text("open com.example.app")).toExist()
        yield* play.expect(Locator.inside(Locator.attr("aria-current", "true"), Locator.text("tap @e4 Search"))).toExist()

        // Public replay uses the same shared playback settings menu as the recorded player.
        yield* play.click(HtmlLocator.role("button", { name: "Playback settings" }))
        yield* play.expect(HtmlLocator.role("menu", { name: "Playback speed options" })).toExist()
        yield* play.expect(HtmlLocator.role("group", { name: "Speed" })).toExist()
        yield* play.expect(HtmlLocator.role("group", { name: "Quality" })).toExist()
        yield* play.expect(HtmlLocator.role("switch", { name: "Overlays" })).toHaveAttribute("aria-checked", "true")
        yield* play.click(HtmlLocator.role("menuitemradio", { name: "1.5x" }))
        yield* play.expect(
          Locator.inside(HtmlLocator.role("button", { name: "Playback settings" }), Locator.text("1.5x"))
        ).toExist()

        assert.strictEqual(hostReads, 0)
        const cloudGet = requests.find((r) => r.url === `${CLOUD_URL}/api/replays/${SHARED_ID}`)
        assert.isDefined(cloudGet)
        assert.strictEqual(cloudGet?.init?.method, "GET")
        assert.strictEqual(cloudGet?.init?.credentials, "include")
      }).pipe(
        Effect.provide(
          appEnv(
            {
              sessions: [],
              devices: [device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro" })],
              connection: null,
              health: null,
              onHost: () => { hostReads++ }
            },
            `/r/cloud.test/${SHARED_ID}?t=2.5`
          )
        )
      )
    )
  })

  const REC = recording({
    id: "rec-share-1",
    name: "share-flow",
    platform: "ios",
    device: "iPhone 17 Pro",
    agent: "codex",
    gitBranch: "feat/share",
    gitCommit: "deadbeef123",
    durationSec: 45,
    markerCount: 3
  })
  const MARKERS: ReadonlyArray<RecordingMarker> = [
    { t: 1.2, kind: "open", label: "open com.example.app", ok: true },
    { t: 8.5, kind: "tap", label: "tap @e4 Search", ok: true, geometry: { kind: "tap", x: 0.5, y: 0.5 } },
    { t: 14.2, kind: "tap", label: "tap Submit", ok: false, error: "Timeout waiting for button" }
  ]

  const seed = {
    sessions: [],
    devices: [device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro" })],
    recordings: [REC],
    recordingMarkers: { [REC.id]: MARKERS },
    screenshots: []
  }

  const hostFetch = (
    cloudResponse: () => Response,
    requests: Array<{ readonly url: string; readonly init: RequestInit | undefined }>
  ) => async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    requests.push({ url, init })
    if (url === `/api/recordings/${REC.id}`) return jsonResponse({ recording: REC, markers: MARKERS })
    if (url === `/api/recordings/${REC.id}/video` || url.startsWith(`/api/recordings/${REC.id}/video?res=`)) {
      return new Response(new Blob(["FAKEVIDEO"], { type: "video/mp4" }), {
        status: 200,
        headers: { "Content-Type": "video/mp4" }
      })
    }
    if (url === `/api/recordings/${REC.id}/thumbnail`) {
      return new Response(new Blob(["FAKETHUMB"], { type: "image/png" }), {
        status: 200,
        headers: { "Content-Type": "image/png" }
      })
    }
    if (url === `${CLOUD_URL}/api/replays`) return cloudResponse()
    return jsonResponse({ error: "not found" }, 404)
  }

  it.effect("uploads video.mp4, markers.json, thumb.jpg to Mote Cloud and copies the share link", () => {
    const requests: Array<{ readonly url: string; readonly init: RequestInit | undefined }> = []
    const clipboardWrites: Array<string> = []
    localStorage.setItem(CLOUD_URL_STORAGE_KEY, CLOUD_URL)
    localStorage.setItem(CLOUD_TOKEN_STORAGE_KEY, "test-upload-token")
    return withClipboard(
      async (text) => { clipboardWrites.push(text) },
      withFetch(
        hostFetch(
          () =>
            jsonResponse({
              id: "cloud-replay-123",
              shareUrl: "https://mote.now/r/cloud-replay-123",
              expiresAt: new Date(T0 + 30 * 86_400_000).toISOString()
            }, 201),
          requests
        ),
        Effect.gen(function*() {
          const play = yield* HtmlPlay.make(RecordingPlayerPage, { id: REC.id, initialTime: null })
          yield* play.click(HtmlLocator.role("button", { name: "Share" }))
          yield* play.click(HtmlLocator.role("button", { name: "Create link" }))
          yield* play.click(HtmlLocator.role("button", { name: "Copy" }))
          yield* play.expect(HtmlLocator.role("button", { name: "Copied" })).toExist()

          assert.deepStrictEqual(clipboardWrites, [
            "https://mote.now/r/cloud-replay-123"
          ])

          const post = requests.find((r) => r.url === `${CLOUD_URL}/api/replays`)
          assert.isDefined(post)
          assert.strictEqual(post?.init?.method, "POST")
          assert.deepStrictEqual(post?.init?.headers, { Authorization: "Bearer test-upload-token" })
          assert.instanceOf(post?.init?.body, FormData)
          const form = post!.init!.body as FormData

          const video = form.get("video")
          assert.instanceOf(video, Blob)
          assert.strictEqual((video as File).name, "video.mp4")
          assert.strictEqual((video as Blob).type, "video/mp4")

          const markers = form.get("markers")
          assert.strictEqual(markers, JSON.stringify(MARKERS))

          const metadata = JSON.parse(String(form.get("metadata")))
          assert.deepStrictEqual(metadata, {
            name: REC.name,
            platform: REC.platform,
            device: REC.device,
            agent: REC.agent,
            durationSec: REC.durationSec,
            markerCount: MARKERS.length,
            sessionId: REC.sessionId,
            visibility: "unlisted"
          })

          const thumb = form.get("thumb")
          assert.instanceOf(thumb, Blob)
          assert.strictEqual((thumb as File).name, "thumb.jpg")
          assert.strictEqual((thumb as Blob).type, "image/png")

          assert.isDefined(requests.find((r) => r.url === `/api/recordings/${REC.id}`))
          assert.isDefined(requests.find((r) => r.url === `/api/recordings/${REC.id}/video`))
          assert.isDefined(requests.find((r) => r.url === `/api/recordings/${REC.id}/thumbnail`))
          assert.isUndefined(requests.find((r) => r.url === `/api/recordings/${REC.id}/share`))
        }).pipe(Effect.provide(playerEnv(seed, `/app/localhost/recordings/${REC.id}`)))
      )
    )
  })

  it.effect("shows an upload error notice when the upload token is rejected", () => {
    const requests: Array<{ readonly url: string; readonly init: RequestInit | undefined }> = []
    const clipboardWrites: Array<string> = []
    localStorage.setItem(CLOUD_URL_STORAGE_KEY, CLOUD_URL)
    localStorage.setItem(CLOUD_TOKEN_STORAGE_KEY, "bad-token")
    setUrl(`https://mote.now/app/recordings/${REC.id}`)
    return withClipboard(
      async (text) => { clipboardWrites.push(text) },
      withFetch(
        hostFetch(() => jsonResponse({ error: "Unauthorized", message: "Authentication required" }, 401), requests),
        Effect.gen(function*() {
          const play = yield* HtmlPlay.make(RecordingPlayerPage, { id: REC.id, initialTime: null })
          yield* play.click(HtmlLocator.role("button", { name: "Share" }))
          yield* play.click(HtmlLocator.role("button", { name: "Create link" }))
          yield* play.expect(Locator.text("Upload token was rejected")).toExist()
          yield* play.expect(HtmlLocator.role("link", { name: "Sign in with GitHub" })).toBeAbsent()
          yield* play.expect(HtmlLocator.role("button", { name: "Share" })).toExist()
          const post = requests.find((r) => r.url === `${CLOUD_URL}/api/replays`)
          assert.isDefined(post)
          assert.deepStrictEqual(post?.init?.headers, { Authorization: "Bearer bad-token" })
          assert.deepStrictEqual(clipboardWrites, [])
        }).pipe(Effect.provide(playerEnv(seed, `/app/localhost/recordings/${REC.id}`)))
      )
    )
  })

  const ARTIFACT_REC = recording({
    id: "rec-share-artifacts",
    name: "artifact-flow",
    platform: "ios",
    device: "iPhone 17 Pro",
    agent: "codex",
    durationSec: 30,
    markerCount: 5
  })
  const ARTIFACT_MARKERS: ReadonlyArray<RecordingMarker> = [
    { t: 1, kind: "open", label: "open com.example.app", ok: true },
    { t: 4, kind: "screenshot", label: "screenshot", ok: true, artifact: "shot-a.png" },
    { t: 5, kind: "screenshot", label: "screenshot", ok: true, artifact: "shot-a.png" },
    { t: 6, kind: "screenshot", label: "screenshot", ok: true, artifact: "missing.png" },
    { t: 7, kind: "screenshot", label: "screenshot", ok: true, artifact: "/api/artifacts/shot-b.png" }
  ]

  it.effect("uploads unique screenshot marker artifacts and skips missing ones during Share", () => {
    const requests: Array<{ readonly url: string; readonly init: RequestInit | undefined }> = []
    const clipboardWrites: Array<string> = []
    localStorage.setItem(CLOUD_URL_STORAGE_KEY, CLOUD_URL)
    localStorage.setItem(CLOUD_TOKEN_STORAGE_KEY, "test-upload-token")
    setUrl(`https://mote.now/app/recordings/${ARTIFACT_REC.id}`)
    const artifactFetch = async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      requests.push({ url, init })
      if (url === `/api/recordings/${ARTIFACT_REC.id}`) {
        return jsonResponse({ recording: ARTIFACT_REC, markers: ARTIFACT_MARKERS })
      }
      if (url === `/api/recordings/${ARTIFACT_REC.id}/video` || url.startsWith(`/api/recordings/${ARTIFACT_REC.id}/video?res=`)) {
        return new Response(new Blob(["FAKEVIDEO"], { type: "video/mp4" }), {
          status: 200,
          headers: { "Content-Type": "video/mp4" }
        })
      }
      if (url === `/api/recordings/${ARTIFACT_REC.id}/thumbnail`) return jsonResponse(null, 404)
      if (url === "/api/artifacts/shot-a.png") {
        return new Response(new Blob(["IMAGE-A"], { type: "image/png" }), {
          status: 200,
          headers: { "Content-Type": "image/png" }
        })
      }
      if (url === "/api/artifacts/shot-b.png") {
        return new Response(new Blob(["IMAGE-B"], { type: "image/png" }), {
          status: 200,
          headers: { "Content-Type": "image/png" }
        })
      }
      if (url === "/api/artifacts/missing.png") return jsonResponse({ error: "missing" }, 404)
      if (url === `${CLOUD_URL}/api/replays`) {
        return jsonResponse({ id: "cloud-artifacts", shareUrl: "https://mote.now/r/cloud-artifacts" }, 201)
      }
      return jsonResponse({ error: "not found" }, 404)
    }
    return withClipboard(
      async (text) => { clipboardWrites.push(text) },
      withFetch(
        artifactFetch,
        Effect.gen(function*() {
          const play = yield* HtmlPlay.make(RecordingPlayerPage, { id: ARTIFACT_REC.id, initialTime: null })
          yield* play.click(HtmlLocator.role("button", { name: "Share" }))
          yield* play.click(HtmlLocator.role("button", { name: "Create link" }))
          yield* play.click(HtmlLocator.role("button", { name: "Copy" }))
          yield* play.expect(HtmlLocator.role("button", { name: "Copied" })).toExist()
          const post = requests.find((r) => r.url === `${CLOUD_URL}/api/replays`)
          assert.isDefined(post)
          assert.deepStrictEqual(post?.init?.headers, { Authorization: "Bearer test-upload-token" })
          const form = post!.init!.body as FormData
          const artifacts = form.getAll("artifact")
          assert.strictEqual(artifacts.length, 2)
          assert.deepStrictEqual(
            artifacts.map((part) => (part as File).name).toSorted(),
            ["shot-a.png", "shot-b.png"]
          )
          for (const part of artifacts) {
            assert.instanceOf(part, Blob)
            assert.strictEqual((part as Blob).type, "image/png")
          }
          assert.isDefined(requests.find((r) => r.url === "/api/artifacts/shot-a.png"))
          assert.isDefined(requests.find((r) => r.url === "/api/artifacts/missing.png"))
          assert.deepStrictEqual(clipboardWrites, [
            "https://mote.now/r/cloud-artifacts"
          ])
        }).pipe(Effect.provide(playerEnv({
          sessions: [],
          devices: [device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro" })],
          recordings: [ARTIFACT_REC],
          recordingMarkers: { [ARTIFACT_REC.id]: ARTIFACT_MARKERS },
          screenshots: []
        }, `/app/localhost/recordings/${ARTIFACT_REC.id}`)))
      )
    )
  })

  it.effect("renders cloud screenshot artifacts in the Screenshots tab and inline Activity preview without a host", () => {
    const sharedArtifactId = "replay-artifacts-1"
    const artifactPayload = {
      recording: {
        id: sharedArtifactId,
        name: "artifact-replay",
        platform: "ios",
        device: "iPhone 17 Pro",
        agent: "codex",
        durationSec: 30,
        markerCount: 4,
        sessionId: sharedArtifactId,
        createdAt: new Date(T0).toISOString(),
        expiresAt: SHARED_REC.expiresAt
      },
      markers: [
        ...SHARED_MARKERS,
        {
          t: 6.0,
          kind: "screenshot",
          label: "screenshot",
          ok: true,
          artifact: "/api/artifacts/shot-a.png"
        }
      ],
      videoUrl: `/api/replays/${sharedArtifactId}/video`,
      qualities: [],
      thumbnailUrl: `/api/replays/${sharedArtifactId}/thumb`,
      artifacts: [{ filename: "shot-a.png", width: 1206, height: 2622 }]
    }
    localStorage.setItem(CLOUD_URL_STORAGE_KEY, CLOUD_URL)
    setUrl(`https://mote.now/r/${sharedArtifactId}`)
    let hostReads = 0
    return withFetch(
      async (input) => {
        const url = String(input)
        if (url.startsWith("/version.json")) return jsonResponse(null, 404)
        if (url === `${CLOUD_URL}/api/replays/${sharedArtifactId}`) return jsonResponse(artifactPayload)
        return jsonResponse({ error: "not found" }, 404)
      },
      Effect.gen(function*() {
        const play = yield* HtmlPlay.make(AppNoDeps, Router.props(AppRoute))
        yield* play.expect(HtmlLocator.role("heading", { name: "artifact-replay" })).toExist()
        yield* play.click(HtmlLocator.role("tab", { name: /Screenshots/ }))
        yield* play.expect(Locator.text("shot-a.png")).toExist()
        yield* play.expect(HtmlLocator.role("img", { name: "shot-a.png" })).toHaveAttribute(
          "src",
          `${CLOUD_URL}/api/replays/${sharedArtifactId}/artifacts/shot-a.png?thumb=1`
        )
        yield* play.expect(Locator.text("1206×2622")).toExist()
        yield* play.click(HtmlLocator.role("tab", { name: /Activity/ }))
        yield* play.expect(Locator.inside(Locator.className("marker-shot"), HtmlLocator.role("img", { name: "shot-a.png" }))).toExist()
        assert.strictEqual(hostReads, 0)
      }).pipe(
        Effect.provide(
          appEnv(
            {
              sessions: [],
              devices: [device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro" })],
              connection: null,
              health: null,
              onHost: () => { hostReads++ }
            },
            `/r/cloud.test/${sharedArtifactId}`
          )
        )
      )
    )
  })

  it.effect("names where Share uploads, and blocks it when no Mote Cloud is set up", () => {
    localStorage.clear()
    setUrl(`https://mote.now/app/recordings/${REC.id}`)
    return withClipboard(
      async () => {},
      withFetch(
        hostFetch(() => jsonResponse({ error: "unused" }, 404), []),
        Effect.gen(function*() {
          // Share is always offered, but with no cloud set up it says so and can't create a link.
          const missing = yield* HtmlPlay.make(RecordingPlayerPage, { id: REC.id, initialTime: null })
          yield* missing.click(HtmlLocator.role("button", { name: "Share" }))
          yield* missing.expect(Locator.text("Not set up")).toExist()
          yield* missing.expect(HtmlLocator.role("button", { name: "Create link" })).toBeDisabled()

          localStorage.setItem(CLOUD_URL_STORAGE_KEY, CLOUD_URL)
          localStorage.setItem(CLOUD_TOKEN_STORAGE_KEY, "test-upload-token")
          const configured = yield* HtmlPlay.make(RecordingPlayerPage, { id: REC.id, initialTime: null })
          yield* configured.click(HtmlLocator.role("button", { name: "Share" }))
          yield* configured.expect(Locator.text("cloud.test")).toExist()

          localStorage.clear()
          const capability = yield* HtmlPlay.make(RecordingPlayerPage, { id: REC.id, initialTime: null })
          yield* capability.click(HtmlLocator.role("button", { name: "Share" }))
          yield* capability.expect(HtmlLocator.role("button", { name: "Create link" })).toBeDisabled()
        }).pipe(Effect.provide(playerEnv(seed, `/app/localhost/recordings/${REC.id}`)))
      )
    )
  })

  it.effect("shares via the host-side share endpoint when capabilities.cloudShare is true", () => {
    const requests: Array<{ readonly url: string; readonly init: RequestInit | undefined }> = []
    const clipboardWrites: Array<string> = []
    const remoteHost = { name: "mac-mini", url: "https://sim.example.com", token: "host-token" }
    const shareURL = "https://mote.now/r/host-cloud-9"
    localStorage.setItem(CLOUD_URL_STORAGE_KEY, CLOUD_URL)
    localStorage.setItem(CLOUD_TOKEN_STORAGE_KEY, "must-not-use-cloud-token")
    return withClipboard(
      async (text) => { clipboardWrites.push(text) },
      withFetch(
        async (input, init) => {
          const url = String(input)
          requests.push({ url, init })
          if (url === `https://sim.example.com/api/recordings/${REC.id}/share?replayId=host-cloud-9`) {
            return jsonResponse({ ok: true, id: "host-cloud-9" }, 200)
          }
          if (url === `https://sim.example.com/api/recordings/${REC.id}/share`) {
            return jsonResponse({
              id: "host-cloud-9",
              url: shareURL,
              expiresAt: new Date(T0 + 30 * 86_400_000).toISOString(),
              qualities: ["1080p"]
            }, 200)
          }
          return jsonResponse({ error: "unexpected request" }, 404)
        },
        Effect.gen(function*() {
          const play = yield* HtmlPlay.make(RecordingPlayerPage, { id: REC.id, initialTime: null })
          yield* play.expect(HtmlLocator.role("button", { name: "Share" })).toExist()
          yield* play.click(HtmlLocator.role("button", { name: "Share" }))
          yield* play.click(HtmlLocator.role("button", { name: "Create link" }))
          yield* play.click(HtmlLocator.role("button", { name: "Copy" }))
          yield* play.expect(HtmlLocator.role("button", { name: "Copied" })).toExist()

          assert.deepStrictEqual(clipboardWrites, [shareURL])

          yield* play.click(HtmlLocator.role("button", { name: "Delete link" }))
          yield* play.click(HtmlLocator.role("button", { name: "Click again to delete this link" }))
          yield* play.expect(HtmlLocator.role("button", { name: "Create link" })).toExist()
          const del = requests.find((r) => r.init?.method === "DELETE")
          assert.strictEqual(del?.url, `https://sim.example.com/api/recordings/${REC.id}/share?replayId=host-cloud-9`)
          const post = requests.find(
            (r) => r.url === `https://sim.example.com/api/recordings/${REC.id}/share`
          )
          assert.isDefined(post)
          assert.strictEqual(post?.init?.method, "POST")
          assert.deepStrictEqual(post?.init?.headers, { Authorization: "Bearer host-token" })
          assert.isUndefined(post?.init?.body)
          assert.isUndefined(requests.find((r) => r.url.includes("/video")))
          assert.isUndefined(requests.find((r) => r.url.endsWith("/thumbnail")))
          assert.isUndefined(requests.find((r) => r.url === `${CLOUD_URL}/api/replays`))
          assert.isFalse(
            requests.some((r) => JSON.stringify(r.init?.headers ?? {}).includes("must-not-use-cloud-token"))
          )
        }).pipe(
          Effect.provide(
            playerEnv(
              {
                ...seed,
                connection: remoteHost,
                health: {
                  ...defaultHealth,
                  capabilities: { ...defaultHealth.capabilities, cloudShare: true }
                }
              },
              `/app/localhost/recordings/${REC.id}`
            )
          )
        )
      )
    )
  })

  it.effect("loads /r/:domain/:id from that cloud's origin", () => {
    const customCloud = "https://replays.example.com"
    const requests: Array<{ readonly url: string }> = []
    return withFetch(
      async (input) => {
        const url = String(input)
        requests.push({ url })
        if (url.startsWith("/version.json")) return jsonResponse(null, 404)
        if (url === `${customCloud}/api/replays/${SHARED_ID}`) return jsonResponse(CLOUD_PAYLOAD)
        return jsonResponse({ error: "not found" }, 404)
      },
      Effect.gen(function*() {
        const play = yield* HtmlPlay.make(AppNoDeps, Router.props(AppRoute))
        yield* play.expect(HtmlLocator.role("heading", { name: "shared-checkout" })).toExist()
        yield* play.expect(Locator.className("player-video"))
          .toHaveAttribute("src", `${customCloud}/api/replays/${SHARED_ID}/video`)
        assert.isDefined(requests.find((r) => r.url === `${customCloud}/api/replays/${SHARED_ID}`))
      }).pipe(
        Effect.provide(
          appEnv(
            { sessions: [], devices: [], connection: null, health: null },
            `/r/replays.example.com/${SHARED_ID}`
          )
        )
      )
    )
  })

  it("maps link domains to cloud origins and builds timestamp links", () => {
    assert.strictEqual(cloudOriginFromDomain("cloud.mote.now"), "https://cloud.mote.now")
    assert.strictEqual(cloudOriginFromDomain("localhost:8787"), "http://localhost:8787")
    assert.strictEqual(cloudOriginFromDomain("127.0.0.1:8787"), "http://127.0.0.1:8787")
    assert.isNull(cloudOriginFromDomain("javascript:alert(1)"))
    assert.isNull(cloudOriginFromDomain("evil.com/path"))
    assert.strictEqual(cloudDomainOf("https://cloud.mote.now"), "cloud.mote.now")
    assert.strictEqual(cloudDomainOf("http://localhost:8787"), "localhost:8787")
    assert.strictEqual(
      buildSharedTimestampLink("abc", 12.34, "https://mote.now", "https://replays.example.com"),
      "https://mote.now/r/replays.example.com/abc?t=12.3"
    )
  })
})
