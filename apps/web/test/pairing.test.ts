// @vitest-environment happy-dom
import { beforeEach, describe, expect, it } from "vitest"
import { getActiveHost, listRemoteHosts } from "../src/api/host.ts"
import {
  applyPairingHash,
  buildPairingLink,
  decodePairingPayload,
  encodePairingPayload,
  parsePairingHash
} from "../src/api/pairing.ts"

const payload = {
  url: "https://sim.example.com",
  token: "secret-token",
  name: "mac-mini"
}

beforeEach(() => {
  localStorage.clear()
  window.history.replaceState(null, "", "/")
})

describe("pairing hashes", () => {
  it("round-trips base64url JSON in #pair= and builds hash-fragment links", () => {
    const encoded = encodePairingPayload(payload)
    expect(encoded).toMatch(/^[A-Za-z0-9_-]+$/)
    expect(decodePairingPayload(encoded)).toEqual(payload)
    expect(parsePairingHash(`#pair=${encoded}`)).toEqual(payload)
    expect(parsePairingHash("#other=1")).toBeNull()
    expect(decodePairingPayload("not-valid-json")).toBeNull()

    const link = buildPairingLink("https://view.example.com/", payload)
    expect(link.startsWith("https://view.example.com/app#pair=")).toBe(true)
    const parsed = new URL(link)
    expect(parsed.pathname).toBe("/app")
    expect(parsed.search).toBe("")
    expect(parsePairingHash(parsed.hash)).toEqual(payload)
  })

  it("auto-connects from #pair=, saves and activates the host, and clears the hash", () => {
    const link = buildPairingLink("http://localhost:3000", payload)
    const hash = new URL(link).hash
    window.history.replaceState(null, "", `/app?x=1${hash}`)
    expect(window.location.hash).toBe(hash)

    const host = applyPairingHash()
    expect(host).toEqual(payload)
    expect(getActiveHost()).toEqual(payload)
    expect(listRemoteHosts()).toEqual([payload])
    expect(window.location.pathname).toBe("/app")
    expect(window.location.search).toBe("?x=1")
    expect(window.location.hash).toBe("")
  })

  it("strips invalid pairing hashes without saving a host", () => {
    const encoded = encodePairingPayload({ url: "ftp://bad.example.com", token: "t" })
    window.history.replaceState(null, "", `/app#pair=${encoded}`)
    expect(applyPairingHash()).toBeNull()
    expect(window.location.hash).toBe("")
    expect(listRemoteHosts()).toEqual([])
    expect(getActiveHost()).toEqual({ name: "Localhost", url: "", token: "" })
  })
})
