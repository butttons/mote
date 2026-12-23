import { assert, describe, it } from "@effect/vitest"
import { Effect } from "effect"
import { Story } from "effect/ui/testing"
import { StartSession } from "../src/api/commands.ts"
import { NewSessionDialog, NewSessionEvents, NewSessionMessage } from "../src/components/NewSessionDialog.ts"
import { device, health, session } from "./memorySimApi.ts"

const devices = [
  device({ id: "iphone-17-pro", platform: "ios", name: "iPhone 17 Pro", warm: 2 }),
  device({ id: "ipad", platform: "ios", name: "iPad Air", warm: 0, bootEtaSec: 35 }),
  device({ id: "pixel-8", platform: "android", name: "Pixel 8 API 36", warm: 1 })
]

describe("NewSessionDialog", () => {
  it.effect("picks a platform, device, name and idle timeout, then starts the session", () =>
    Effect.gen(function*() {
      const s = yield* Story.make(NewSessionDialog, { devices, health, templateId: null })

      // Opens on iOS with the warm template pre-selected.
      assert.strictEqual(s.model.platform, "ios")
      assert.strictEqual(s.model.templateId, "iphone-17-pro")
      assert.strictEqual(s.model.idle, "30m")

      // Switching platform re-picks the best template for it.
      s.send(NewSessionMessage.PickedPlatform({ platform: "android" }))
      assert.strictEqual(s.model.templateId, "pixel-8")

      s.send(NewSessionMessage.PickedPlatform({ platform: "ios" }))
        .send(NewSessionMessage.PickedTemplate({ id: "ipad" }))
        .send(NewSessionMessage.UpdatedName({ name: "  pr-114-passport-share " }))
        .send(NewSessionMessage.PickedIdle({ idle: "1h" }))
        .send(NewSessionMessage.SubmittedForm())
        .expectExact(StartSession)

      assert.isTrue(s.model.starting)
      assert.deepStrictEqual(s.pending[0]!.command.args, {
        request: { platform: "ios", templateId: "ipad", name: "pr-114-passport-share", idleTimeoutSec: 3600, record: false, async: true }
      })

      s.resolve(StartSession, session({ id: "abc123", name: "pr-114-passport-share", platform: "ios", status: "running" }))
      assert.isFalse(s.model.starting)
      s.emitted(NewSessionEvents.Started({ id: "abc123" }))
    }))

  it.effect("keeps the dialog open and shows why a start failed", () =>
    Effect.gen(function*() {
      const s = yield* Story.make(NewSessionDialog, { devices, health, templateId: "pixel-8" })
      assert.strictEqual(s.model.platform, "android")
      s.send(NewSessionMessage.PickedIdle({ idle: "off" }))
        .send(NewSessionMessage.SubmittedForm())
        .expectExact(StartSession)
      assert.deepStrictEqual(s.pending[0]!.command.args, {
        request: { platform: "android", templateId: "pixel-8", name: null, idleTimeoutSec: null, record: false, async: true }
      })
      s.fail(StartSession, { _tag: "ApiError", reason: "All simulator slots are busy" } as never)
      assert.strictEqual(s.model.error, "All simulator slots are busy")
      assert.isFalse(s.model.starting)
    }))

  it.effect("toggles Record session and includes record: true in the request", () =>
    Effect.gen(function*() {
      const s = yield* Story.make(NewSessionDialog, { devices, health, templateId: null })
      assert.isNull(s.model.record) // follows the host setting (off) until the user flips it
      s.send(NewSessionMessage.ToggledRecord())
      assert.isTrue(s.model.record)
      s.send(NewSessionMessage.SubmittedForm()).expectExact(StartSession)
      assert.deepStrictEqual(s.pending[0]!.command.args, {
        request: {
          platform: "ios",
          templateId: "iphone-17-pro",
          name: null,
          idleTimeoutSec: 1800,
          record: true, async: true
        }
      })
      s.resolve(StartSession, session({ id: "rec1", name: "session-rec1", platform: "ios", status: "running", recording: true }))
      s.emitted(NewSessionEvents.Started({ id: "rec1" }))
    }))

  it.effect("initializes Record session from recordByDefault and honors explicit overrides", () =>
    Effect.gen(function*() {
      const on = yield* Story.make(NewSessionDialog, {
        devices,
        health,
        templateId: null,
        recordByDefault: true
      })
      assert.isNull(on.model.record) // untouched: follows recordByDefault, so the request below sends true
      on.send(NewSessionMessage.SubmittedForm()).expectExact(StartSession)
      assert.deepStrictEqual(on.pending[0]!.command.args, {
        request: {
          platform: "ios",
          templateId: "iphone-17-pro",
          name: null,
          idleTimeoutSec: 1800,
          record: true, async: true
        }
      })
      on.resolve(StartSession, session({ id: "rec2", name: "session-rec2", platform: "ios", status: "running" }))
      on.emitted(NewSessionEvents.Started({ id: "rec2" }))

      const off = yield* Story.make(NewSessionDialog, {
        devices,
        health,
        templateId: null,
        recordByDefault: true
      })
      off.send(NewSessionMessage.ToggledRecord())
      assert.isFalse(off.model.record)
      off.send(NewSessionMessage.SubmittedForm()).expectExact(StartSession)
      assert.deepStrictEqual(off.pending[0]!.command.args, {
        request: {
          platform: "ios",
          templateId: "iphone-17-pro",
          name: null,
          idleTimeoutSec: 1800,
          record: false, async: true
        }
      })
      off.resolve(StartSession, session({ id: "rec3", name: "session-rec3", platform: "ios", status: "running" }))
      off.emitted(NewSessionEvents.Started({ id: "rec3" }))
    }))

  it.effect("refuses to start while the host is offline", () =>
    Effect.gen(function*() {
      const s = yield* Story.make(NewSessionDialog, { devices, health: null, templateId: null })
      s.send(NewSessionMessage.SubmittedForm())
      assert.match(s.model.error ?? "", /mote host start/)
    }))
})
