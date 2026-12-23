import { describe, expect, it, vi } from "vitest"
import {
  CURRENT_BUILD_ID,
  fetchVersionManifest,
  isUpdateAvailable,
  parseVersionManifest,
  versionManifestUrl
} from "../src/api/versionCheck.ts"

describe("version manifest helpers", () => {
  it("builds cache-busted manifest URLs", () => {
    expect(versionManifestUrl(1234)).toBe("/version.json?t=1234")
  })

  it("validates version manifests", () => {
    expect(parseVersionManifest({ version: "0.1.0", buildId: "abc" })).toEqual({
      version: "0.1.0",
      buildId: "abc"
    })
    expect(parseVersionManifest({ version: "0.1.0", buildId: "" })).toBeNull()
    expect(parseVersionManifest({ buildId: "abc" })).toBeNull()
    expect(parseVersionManifest(null)).toBeNull()
  })

  it("fetches version.json with no-store and a cache-busting timestamp", async () => {
    const fetchImpl = vi.fn(async () => ({
      ok: true,
      json: async () => ({ version: "0.1.0", buildId: "next" })
    }) as Response)
    await expect(fetchVersionManifest(fetchImpl, () => 555)).resolves.toEqual({
      version: "0.1.0",
      buildId: "next"
    })
    expect(fetchImpl).toHaveBeenCalledWith("/version.json?t=555", { cache: "no-store" })
  })

  it("returns null for HTTP, parse, and network failures", async () => {
    const notFound = vi.fn(async () => ({ ok: false, json: async () => ({}) }) as Response)
    await expect(fetchVersionManifest(notFound)).resolves.toBeNull()

    const badJson = vi.fn(async () => ({ ok: true, json: async () => null }) as Response)
    await expect(fetchVersionManifest(badJson)).resolves.toBeNull()

    const offline = vi.fn(async () => {
      throw new Error("offline")
    })
    await expect(fetchVersionManifest(offline as unknown as typeof fetch)).resolves.toBeNull()
  })

  it("detects a different remote buildId", () => {
    expect(isUpdateAvailable("next", "current")).toBe(true)
    expect(isUpdateAvailable("current", "current")).toBe(false)
    expect(isUpdateAvailable(null, "current")).toBe(false)
    expect(isUpdateAvailable(CURRENT_BUILD_ID, CURRENT_BUILD_ID)).toBe(false)
  })
})
