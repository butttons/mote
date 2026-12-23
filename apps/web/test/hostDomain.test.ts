// @vitest-environment happy-dom
import { beforeEach, describe, expect, it } from "vitest"
import { hostDomain, resolveHostByDomain, saveRemoteHost } from "../src/api/host.ts"

describe("host domains", () => {
  beforeEach(() => {
    localStorage.clear()
    window.history.replaceState(null, "", "/app"); Object.defineProperty(window, "location", { value: new URL("http://localhost:6099/app"), configurable: true })
  })

  it("names the same-origin daemon `localhost` and resolves both `localhost` and `localhost:<port>`", () => {
    expect(hostDomain({ name: "Localhost", url: "", token: "" })).toBe("localhost")
    expect(resolveHostByDomain("localhost")?.url).toBe("")
    expect(resolveHostByDomain("localhost:6099")?.url).toBe("")
    expect(resolveHostByDomain("localhost:7000")).toBeNull()
  })

  it("names saved remote hosts by host[:port]", () => {
    saveRemoteHost({ name: "sim", url: "https://sim.example.com", token: "t" })
    saveRemoteHost({ name: "other", url: "http://10.0.0.5:6080", token: "t" })
    expect(resolveHostByDomain("sim.example.com")?.name).toBe("sim")
    expect(resolveHostByDomain("10.0.0.5:6080")?.name).toBe("other")
    expect(resolveHostByDomain("nope.example.com")).toBeNull()
  })

  it("treats any local daemon as a known host with no token, and canonicalises the default port", () => {
    Object.defineProperty(window, "location", { value: new URL("https://mote.now/app"), configurable: true })
    expect(resolveHostByDomain("localhost")).toEqual({ name: "localhost", url: "http://localhost:6080", token: "" })
    expect(resolveHostByDomain("localhost:6099")?.url).toBe("http://localhost:6099")
    expect(resolveHostByDomain("127.0.0.1")?.url).toBe("http://127.0.0.1:6080")
    expect(hostDomain({ name: "x", url: "http://localhost:6080", token: "" })).toBe("localhost")
    expect(hostDomain({ name: "x", url: "http://localhost:6099", token: "" })).toBe("localhost:6099")
    expect(resolveHostByDomain("sim.example.com")).toBeNull()
  })
})
