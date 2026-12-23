// @vitest-environment happy-dom
import { assert, describe, it } from "@effect/vitest"
import { Effect } from "effect"
import { Story } from "effect/ui/testing"
import { getActiveHost, listHosts, listRemoteHosts, LOCALHOST_HOST, setActiveHost } from "../src/api/host.ts"
import {
  HostSwitcher,
  HostSwitcherEvents,
  HostSwitcherMessage
} from "../src/components/HostSwitcher.ts"

const setUrl = (url: string) => {
  ;(window as unknown as { happyDOM: { setURL(value: string): void } }).happyDOM.setURL(url)
}

describe("HostSwitcher", () => {
  it.effect("adds a remote host, persists it, selects it, and emits Switched", () =>
    Effect.gen(function*() {
      localStorage.clear()
      const s = yield* Story.make(HostSwitcher, { active: LOCALHOST_HOST })

      s.send(HostSwitcherMessage.UpdatedName({ name: "mac-mini" }))
        .send(HostSwitcherMessage.UpdatedUrl({ url: "https://sim.example.com/" }))
        .send(HostSwitcherMessage.UpdatedToken({ token: "secret-token" }))
        .send(HostSwitcherMessage.SubmittedForm())

      const host = { name: "mac-mini", url: "https://sim.example.com", token: "secret-token" }
      s.emitted(HostSwitcherEvents.Switched({ host }))
      assert.deepStrictEqual(listRemoteHosts(), [host])
      assert.deepStrictEqual(getActiveHost(), host)
      assert.strictEqual(s.model.error, null)
    }))

  it.effect("rejects an invalid URL", () =>
    Effect.gen(function*() {
      localStorage.clear()
      const s = yield* Story.make(HostSwitcher, { active: LOCALHOST_HOST })
      s.send(HostSwitcherMessage.UpdatedUrl({ url: "ftp://nope.example.com" }))
        .send(HostSwitcherMessage.SubmittedForm())
      assert.match(s.model.error ?? "", /http/)
      assert.deepStrictEqual(listRemoteHosts(), [])
    }))

  it.effect("switches to Localhost", () =>
    Effect.gen(function*() {
      localStorage.clear()
      const host = { name: "mac-mini", url: "https://sim.example.com", token: "t" }
      localStorage.setItem("mote.hosts", JSON.stringify([host]))
      const s = yield* Story.make(HostSwitcher, { active: host })

      s.send(HostSwitcherMessage.PickedHost({ url: "" }))
      s.emitted(HostSwitcherEvents.Switched({ host: LOCALHOST_HOST }))
      assert.deepStrictEqual(getActiveHost(), LOCALHOST_HOST)
    }))

  it.effect("starts empty on a remote origin and adds localhost:6080 in one click", () =>
    Effect.gen(function*() {
      localStorage.clear()
      setUrl("https://mote.now/app")
      const s = yield* Story.make(HostSwitcher, { active: null })
      assert.deepStrictEqual(s.model.hosts, [])
      assert.deepStrictEqual(listHosts(), [])

      s.send(HostSwitcherMessage.ClickedLocalhostPreset())
      const saved = { name: "localhost:6080", url: "http://localhost:6080", token: "" }
      s.emitted(HostSwitcherEvents.Switched({ host: saved }))
      assert.deepStrictEqual(listRemoteHosts(), [saved])
      assert.deepStrictEqual(s.model.hosts, [saved])
      assert.deepStrictEqual(getActiveHost(), saved)
      setUrl("http://localhost:3000/")
    }))
})
