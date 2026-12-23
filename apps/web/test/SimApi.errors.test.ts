import { assert, describe, it } from "@effect/vitest"
import { Effect, Stream } from "effect"
import { HttpClient, HttpClientResponse } from "effect/http"
import { makeHttpApi } from "../src/api/SimApi.ts"

const HOST = { name: "Localhost", url: "https://sim.test", token: "" }

const jsonClient = (handler: (path: string) => { readonly status?: number; readonly body: unknown }) =>
  HttpClient.make((request) =>
    Effect.sync(() => {
      const path = new URL(request.url).pathname
      const reply = handler(path)
      return HttpClientResponse.fromWeb(
        request,
        new Response(JSON.stringify(reply.body), {
          status: reply.status ?? 200,
          headers: { "content-type": "application/json" }
        })
      )
    })
  )

describe("SimApi error status", () => {
  it.effect("preserves 404 and 401 statuses on ApiError for missing rows and unauthorized hosts", () =>
    Effect.gen(function*() {
      const api = makeHttpApi(
        jsonClient((path) => {
          if (path === "/api/sessions/sess_auth") {
            return { status: 401, body: { error: "Unauthorized" } }
          }
          return { status: 404, body: { error: "Not found" } }
        }),
        Stream.empty,
        () => HOST,
        () => Effect.void
      )
      const missingSession = yield* Effect.flip(api.session("sess_missing"))
      assert.strictEqual(missingSession._tag, "ApiError")
      assert.strictEqual(missingSession.status, 404)
      assert.strictEqual(missingSession.reason, "Not found: /api/sessions/sess_missing")

      const missingRecording = yield* Effect.flip(api.recording("rec_missing"))
      assert.strictEqual(missingRecording._tag, "ApiError")
      assert.strictEqual(missingRecording.status, 404)

      const unauthorized = yield* Effect.flip(api.session("sess_auth"))
      assert.strictEqual(unauthorized._tag, "ApiError")
      assert.strictEqual(unauthorized.status, 401)
    }))
})
