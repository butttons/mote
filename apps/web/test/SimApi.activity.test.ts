import { assert, describe, it } from "@effect/vitest"
import { Effect, Layer, Queue, Schema, Stream } from "effect"
import { HttpClient, HttpClientResponse } from "effect/http"
import { Query } from "effect/ui"
import { makeHttpApi, SimApi } from "../src/api/SimApi.ts"
import { LiveActivity } from "../src/api/queries.ts"
import { ActivityEntry, ActivityKind, type HostEvent } from "../src/domain.ts"
import { activityEntry, screenshot, T0 } from "./memorySimApi.ts"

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

describe("SimApi activity", () => {
  it.effect("decodes the wrapped { sessionId, activity } payload", () => {
    const entry = activityEntry({
      id: "evt_1",
      sessionId: "sess_1",
      kind: "session",
      command: "session.started"
    })
    const shot = screenshot({ id: "shot_1", sessionId: "sess_1" })
    const paths: string[] = []
    const api = makeHttpApi(
      jsonClient((path) => {
        paths.push(path)
        switch (path) {
          case "/api/sessions/sess_1/activity":
            return { body: { sessionId: "sess_1", activity: [entry] } }
          case "/api/sessions/sess_1/screenshots":
            return { body: [shot] }
          default:
            return { status: 404, body: { error: "not found" } }
        }
      }),
      // No live frames needed for the HTTP decoding assertions.
      Stream.empty,
      () => HOST,
      () => Effect.void
    )
    return Effect.gen(function*() {
      assert.deepStrictEqual(yield* api.activity("sess_1"), [entry])
      assert.deepStrictEqual(yield* api.activity("missing"), [])
      assert.deepStrictEqual(yield* api.screenshots("sess_1"), [shot])
      assert.deepStrictEqual(paths, [
        "/api/sessions/sess_1/activity",
        "/api/sessions/missing/activity",
        "/api/sessions/sess_1/screenshots"
      ])
    })
  })

  it("keeps every daemon-emitted activity kind decodable", () => {
    for (const kind of ActivityKind.literals) {
      const decoded = Schema.decodeUnknownOption(ActivityEntry)({
        id: "evt_kind",
        sessionId: "sess_1",
        at: T0,
        kind,
        command: "session.started",
        detail: "detail",
        status: "ok",
        durationMs: null,
        actor: "system"
      })
      assert.strictEqual(decoded._tag, "Some", `expected kind ${kind} to decode`)
    }
  })

  it("decodes device, future unknown kinds, and status 'error' without dropping the list", () => {
    const clearData = {
      id: "evt_20a428dbeac0",
      sessionId: "sess_1",
      at: T0,
      kind: "device",
      command: "clear-data",
      args: "com.zomunk.application",
      detail: "clear-data com.zomunk.application",
      status: "ok",
      durationMs: 1629,
      actor: "agent"
    }
    const futureEntry = {
      id: "evt_future",
      sessionId: "sess_1",
      at: T0 + 500,
      kind: "custom_future_kind",
      command: "future.op",
      detail: "future detail",
      status: "error",
      durationMs: null,
      actor: "system"
    }
    const decoded = Schema.decodeUnknownOption(Schema.Array(ActivityEntry))([clearData, futureEntry])
    assert.strictEqual(decoded._tag, "Some")
    if (decoded._tag === "Some") {
      assert.deepStrictEqual(decoded.value.map((e) => e.id), ["evt_20a428dbeac0", "evt_future"])
      assert.strictEqual(decoded.value[0]?.kind, "device")
      assert.strictEqual(decoded.value[1]?.kind, "custom_future_kind")
      assert.strictEqual(decoded.value[1]?.status, "error")
    }
  })
})

it.effect("appends live WS activity frames to LiveActivity", () =>
  Effect.gen(function*() {
    const first = activityEntry({
      id: "evt_1",
      sessionId: "sess_live",
      kind: "session",
      command: "session.started"
    })
    const second = activityEntry({
      id: "evt_2",
      sessionId: "sess_live",
      at: T0 + 1_000,
      kind: "tap",
      command: "tap",
      ref: "@e1"
    })
    const otherSession = activityEntry({
      id: "evt_3",
      sessionId: "sess_other",
      at: T0 + 1_500,
      kind: "install",
      command: "install"
    })
    const events = yield* Queue.unbounded<HostEvent>()
    const client = jsonClient((path) =>
      path === "/api/sessions/sess_live/activity"
        ? { body: { sessionId: "sess_live", activity: [first] } }
        : { status: 404, body: { error: "not found" } }
    )
    const api = makeHttpApi(client, Stream.fromQueue(events), () => HOST, () => Effect.void)
    const layer = Layer.mergeAll(
      LiveActivity.layer.pipe(Layer.provide(Layer.succeed(SimApi, api))),
      Query.layer()
    )
    yield* Effect.gen(function*() {
      const initial = yield* LiveActivity.get({ id: "sess_live" })
      assert.deepStrictEqual(initial.map((entry) => entry.id), ["evt_1"])
      yield* Queue.offer(events, { type: "activity", entry: second })
      yield* Queue.offer(events, { type: "activity", entry: otherSession })
      yield* Effect.yieldNow
      const updated = yield* LiveActivity.get({ id: "sess_live" })
      assert.deepStrictEqual(updated.map((entry) => entry.id), ["evt_1", "evt_2"])
    }).pipe(Effect.provide(layer))
  }))
