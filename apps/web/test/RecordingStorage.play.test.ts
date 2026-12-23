// @vitest-environment happy-dom
import { assert, describe, it, layer } from "@effect/vitest"
import { Effect, Layer } from "effect"
import { Router } from "effect/ui"
import { HtmlLocator, HtmlPlay, TestHtmlHost } from "effect/ui/html/testing"
import { Locator, TestHost } from "effect/ui/testing"
import { health as defaultHealth, memorySimApi, recording } from "./memorySimApi.ts"
import type { RecordingMeta } from "../src/domain.ts"
import { RecordingPlayerPage } from "../src/pages/RecordingPlayerPage.ts"
import { RecordingsPage } from "../src/pages/RecordingsPage.ts"
import { SettingsPage } from "../src/pages/SettingsPage.ts"
import { AppRoute } from "../src/routes.ts"

const storageRecording = (
  id: string,
  name: string,
  storageState?: RecordingMeta["storageState"],
  storageError?: string
): RecordingMeta =>
  recording({
    id,
    name,
    platform: "ios",
    device: "iPhone 17 Pro",
    ...(storageState === undefined ? {} : { storageState }),
    ...(storageError === undefined ? {} : { storageError })
  })

const GalleryEnv = Layer.mergeAll(
  memorySimApi({
    sessions: [],
    devices: [],
    recordings: [
      storageRecording("rec-uploading", "uploading-rec", "uploading"),
      storageRecording("rec-remote", "remote-rec", "remote"),
      storageRecording("rec-failed", "failed-rec", "failed", "NoSuchBucket"),
      storageRecording("rec-local", "local-rec", "local"),
      storageRecording("rec-legacy", "legacy-rec")
    ]
  }),
  Router.memory({ routes: AppRoute, url: "/app/localhost/recordings" })
).pipe(Layer.provideMerge(TestHost.layer()))

layer(GalleryEnv, { buildPerTest: true })("Recording storageState badges (gallery)", (it) => {
  it.effect("renders uploading, remote, and failed badges while omitting local and absent states", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(RecordingsPage, {})
      yield* play.expect(Locator.className("storage-state-badge")).toHaveCount(3)
      yield* play.expect(
        Locator.inside(HtmlLocator.role("article", { name: "uploading-rec" }), Locator.text("Uploading…"))
      ).toExist()
      yield* play.expect(
        Locator.inside(HtmlLocator.role("article", { name: "remote-rec" }), Locator.text("R2"))
      ).toExist()
      yield* play.expect(
        Locator.inside(HtmlLocator.role("article", { name: "failed-rec" }), Locator.text("Upload failed"))
      ).toExist()
      yield* play.expect(
        Locator.and(Locator.className("storage-state-badge"), Locator.className("is-failed"))
      ).toHaveAttribute("title", "NoSuchBucket")
      yield* play.expect(
        Locator.inside(
          HtmlLocator.role("article", { name: "local-rec" }),
          Locator.className("storage-state-badge")
        )
      ).toBeAbsent()
      yield* play.expect(
        Locator.inside(
          HtmlLocator.role("article", { name: "legacy-rec" }),
          Locator.className("storage-state-badge")
        )
      ).toBeAbsent()
    }))
})

const StoragePlayerRec = storageRecording("rec-storage-player", "storage-player", "failed", "Upload timed out")
const PlayerEnv = Layer.mergeAll(
  memorySimApi({
    sessions: [],
    devices: [],
    recordings: [{ ...StoragePlayerRec, hasVideo: false }]
  }),
  Router.memory({ routes: AppRoute, url: `/app/localhost/recordings/${StoragePlayerRec.id}` }),
  TestHtmlHost.layer({ measure: () => ({ left: 0, top: 0, width: 400, height: 18, right: 400, bottom: 18, x: 0, y: 0 }) })
).pipe(Layer.provideMerge(TestHost.layer()))

layer(PlayerEnv, { buildPerTest: true })("Recording storageState badge (player)", (it) => {
  it.effect("renders the failed storage badge in the recording header with the host error tooltip", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(RecordingPlayerPage, { id: StoragePlayerRec.id, initialTime: null })
      yield* play.expect(HtmlLocator.role("heading", { name: "storage-player" })).toExist()
      yield* play.expect(
        Locator.inside(Locator.className("player-header"), Locator.text("Upload failed"))
      ).toExist()
      yield* play.expect(
        Locator.inside(Locator.className("player-badges"), Locator.className("storage-state-badge"))
      ).toHaveAttribute("title", "Upload timed out")
    }))
})

const SettingsEnv = (overrides: Partial<Parameters<typeof memorySimApi>[0]> = {}) =>
  Layer.mergeAll(memorySimApi({ sessions: [], devices: [], ...overrides }), TestHost.layer())

describe("Settings recordingStorage form", () => {
  it.effect("saves S3/R2 settings without clobbering a saved secret, and sends a rotated secret", () => {
    const patches: Array<unknown> = []
    return Effect.gen(function*() {
      const play = yield* HtmlPlay.make(SettingsPage, {})
      yield* play.expect(HtmlLocator.role("heading", { name: "Storage" })).toExist()
      const typeGroup = HtmlLocator.role("group", { name: "Recording storage type" })
      const endpoint = HtmlLocator.role("textbox", { name: "Endpoint" })
      const region = HtmlLocator.role("textbox", { name: "Region" })
      const bucket = HtmlLocator.role("textbox", { name: "Bucket" })
      const prefix = HtmlLocator.role("textbox", { name: "Prefix" })
      const accessKeyId = HtmlLocator.role("textbox", { name: "Access key ID" })
      const secret = HtmlLocator.role("textbox", { name: "Secret access key" })
      const publicUrl = HtmlLocator.role("textbox", { name: "Public URL (optional)" })
      const grace = HtmlLocator.role("textbox", { name: "Local grace period (seconds)" })

      yield* play.expect(
        Locator.inside(typeGroup, HtmlLocator.role("button", { name: "S3 / R2" }))
      ).toHaveAttribute("aria-pressed", "true")
      yield* play.expect(endpoint).toHaveValue("https://account.r2.cloudflarestorage.com")
      yield* play.expect(region).toHaveValue("auto")
      yield* play.expect(bucket).toHaveValue("mote-recordings")
      yield* play.expect(prefix).toHaveValue("recordings/")
      yield* play.expect(accessKeyId).toHaveValue("AKIAEXAMPLE")
      yield* play.expect(secret).toHaveValue("")
      yield* play.expect(secret).toHaveAttribute("type", "password")
      yield* play.expect(secret).toHaveAttribute("placeholder", "•••••••• (saved)")
      yield* play.expect(grace).toHaveValue("600")

      // Secret access key reveal toggle matches Mote Cloud upload token.
      yield* play.click(HtmlLocator.role("button", { name: "Show secret access key" }))
      yield* play.expect(secret).toHaveAttribute("type", "text")
      yield* play.click(HtmlLocator.role("button", { name: "Hide secret access key" }))
      yield* play.expect(secret).toHaveAttribute("type", "password")

      // Switching to Local hides S3-only fields; switching back restores them.
      yield* play.click(Locator.inside(typeGroup, HtmlLocator.role("button", { name: "Local" })))
      yield* play.expect(endpoint).toBeAbsent()
      yield* play.click(Locator.inside(typeGroup, HtmlLocator.role("button", { name: "S3 / R2" })))
      yield* play.expect(endpoint).toExist()

      yield* play.type(endpoint, "https://r2.example.com")
      yield* play.type(bucket, "new-bucket")
      yield* play.type(prefix, "recordings/custom/")
      yield* play.type(accessKeyId, "AKIANEW")
      yield* play.type(publicUrl, "https://cdn.example.com")
      yield* play.type(grace, "120")
      yield* play.click(HtmlLocator.role("switch", { name: "Delete local files after upload" }))
      yield* play.expect(HtmlLocator.role("switch", { name: "Delete local files after upload" }))
        .toHaveAttribute("aria-checked", "true")
      yield* play.click(HtmlLocator.role("button", { name: "Save storage" }))
      yield* play.expect(Locator.text("Saved")).toExist()

      assert.deepStrictEqual(patches, [
        {
          recordingStorage: {
            type: "s3",
            endpoint: "https://r2.example.com",
            region: "auto",
            bucket: "new-bucket",
            prefix: "recordings/custom/",
            accessKeyId: "AKIANEW",
            publicUrl: "https://cdn.example.com",
            deleteLocalAfterUpload: true,
            localGracePeriodSec: 120,
            uploadVariants: ["1080p", "720p", "540p"]
          }
        }
      ])

      // Entering a secret includes it in the next PATCH; after save the field clears again.
      yield* play.type(secret, "rotated-secret")
      yield* play.click(HtmlLocator.role("button", { name: "Save storage" }))
      yield* play.expect(HtmlLocator.role("textbox", { name: "Secret access key" })).toHaveValue("")
      assert.lengthOf(patches, 2)
      assert.deepStrictEqual(patches[1], {
        recordingStorage: {
          type: "s3",
          endpoint: "https://r2.example.com",
          region: "auto",
          bucket: "new-bucket",
          prefix: "recordings/custom/",
          accessKeyId: "AKIANEW",
          secretAccessKey: "rotated-secret",
          publicUrl: "https://cdn.example.com",
          deleteLocalAfterUpload: true,
          localGracePeriodSec: 120,
          uploadVariants: ["1080p", "720p", "540p"]
        }
      })
    }).pipe(
      Effect.provide(
        SettingsEnv({
          config: {
            recordingStorage: {
              type: "s3",
              endpoint: "https://account.r2.cloudflarestorage.com",
              region: "auto",
              bucket: "mote-recordings",
              prefix: "recordings/",
              accessKeyId: "AKIAEXAMPLE",
              publicUrl: "",
              deleteLocalAfterUpload: false,
              localGracePeriodSec: 600,
              hasSecretAccessKey: true
            }
          },
          onConfig: (patch) => patches.push(patch)
        })
      )
    )
  })
})
