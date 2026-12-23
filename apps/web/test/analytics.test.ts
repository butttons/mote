import { afterEach, describe, expect, it, vi } from "vitest"
import {
  ANALYTICS_ENDPOINT,
  bucketScreenWidth,
  createAnalytics,
  extractReferrerHost,
  extractUtmSource,
  normalizeRoute,
  pathFromLocation,
  sanitizeSlug,
  viewportForWidth
} from "../src/analytics.ts"
import type { AppRoute } from "../src/routes.ts"

describe("analytics helpers", () => {
  it("buckets screen widths and derives viewport", () => {
    expect(bucketScreenWidth(375)).toBe(360)
    expect(bucketScreenWidth(390)).toBe(390)
    expect(bucketScreenWidth(428)).toBe(430)
    expect(bucketScreenWidth(800)).toBe(768)
    expect(bucketScreenWidth(1024)).toBe(1024)
    expect(bucketScreenWidth(1400)).toBe(1440)
    expect(bucketScreenWidth(2560)).toBe(1920)
    expect(bucketScreenWidth(0)).toBe(0)

    expect(viewportForWidth(390)).toBe("mobile")
    expect(viewportForWidth(768)).toBe("tablet")
    expect(viewportForWidth(1024)).toBe("desktop")
  })

  it("extracts referrer host and drops self-referrers", () => {
    expect(extractReferrerHost("https://news.ycombinator.com/item?id=999")).toBe("news.ycombinator.com")
    expect(extractReferrerHost("https://mote.now/app/my-mac/sessions")).toBe("")
    expect(extractReferrerHost("https://www.mote.now/privacy?foo=bar")).toBe("")
    expect(extractReferrerHost("not a url")).toBe("")
    expect(extractReferrerHost("")).toBe("")
  })

  it("sanitizes utm_source and slugs", () => {
    expect(extractUtmSource("?utm_source=HackerNews!#pair=secret")).toBe("hackernews")
    expect(extractUtmSource("?utm_medium=email")).toBe("")
    expect(sanitizeSlug("Hello World / 123", 12)).toBe("hello_world_")
  })

  it("normalizes routes without leaking host domains or session IDs", () => {
    const cases: Array<[AppRoute, { path: string; target: string }]> = [
      [{ _tag: "Landing" } as AppRoute, { path: "/", target: "" }],
      [{ _tag: "Entry" } as AppRoute, { path: "/app", target: "entry" }],
      [
        { _tag: "Sessions", params: { domain: "secret-mac.ts.net" } } as AppRoute,
        { path: "/app", target: "sessions" }
      ],
      [
        { _tag: "Session", params: { domain: "secret-mac.ts.net", id: "sess_12345" } } as AppRoute,
        { path: "/app", target: "session" }
      ],
      [
        { _tag: "Recordings", params: { domain: "secret-mac.ts.net" } } as AppRoute,
        { path: "/app", target: "recordings" }
      ],
      [
        { _tag: "Recording", params: { domain: "secret-mac.ts.net", id: "rec_99" }, search: {} } as AppRoute,
        { path: "/app", target: "recording" }
      ],
      [
        { _tag: "Settings", params: { domain: "secret-mac.ts.net" } } as AppRoute,
        { path: "/app", target: "settings" }
      ],
      [
        { _tag: "SharedReplay", params: { domain: "cloud.mote.now", id: "rep_xyz" }, search: {} } as AppRoute,
        { path: "/r", target: "shared" }
      ],
      [{ _tag: "Terms" } as AppRoute, { path: "/terms", target: "" }],
      [{ _tag: "Privacy" } as AppRoute, { path: "/privacy", target: "" }],
      [{ _tag: "NotFound" } as AppRoute, { path: "/other", target: "" }]
    ]
    for (const [route, expected] of cases) {
      expect(normalizeRoute(route)).toEqual(expected)
    }

    expect(pathFromLocation("/")).toBe("/")
    expect(pathFromLocation("/app/my-host/sessions/abc")).toBe("/app")
    expect(pathFromLocation("/r/cloud.mote.now/abc")).toBe("/r")
    expect(pathFromLocation("/terms")).toBe("/terms")
    expect(pathFromLocation("/privacy")).toBe("/privacy")
    expect(pathFromLocation("/unknown")).toBe("/other")
  })
})

describe("createAnalytics", () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it("increments seq, deduplicates trackOnce, captures initial referrer/utm, and never touches storage", () => {
    const sent: Array<{ url: string; body: Record<string, unknown> }> = []
    let t = 1_000_000
    const referrer = "https://github.com/butttons/mote"
    const search = "?utm_source=github&token=supersecret#pair=abc"

    const storageGet = vi.fn(() => null)
    const storageSet = vi.fn()
    const storageRemove = vi.fn()
    const fakeStorage = { getItem: storageGet, setItem: storageSet, removeItem: storageRemove }
    const prevLocal = Object.getOwnPropertyDescriptor(globalThis, "localStorage")
    const prevSession = Object.getOwnPropertyDescriptor(globalThis, "sessionStorage")
    Object.defineProperty(globalThis, "localStorage", { value: fakeStorage, configurable: true })
    Object.defineProperty(globalThis, "sessionStorage", { value: fakeStorage, configurable: true })

    try {
      const client = createAnalytics({
        enabled: () => true,
        getWidth: () => 1440,
        getTheme: () => "dark",
        getReferrer: () => referrer,
        getSearch: () => search,
        now: () => t,
        visitId: "test-visit-id-1",
        version: "0.9.0",
        send: (url, json) => {
          sent.push({ url, body: JSON.parse(json) })
        }
      })

      expect(client.trackPageview({ _tag: "Session", params: { domain: "private.ts.net", id: "s_secret" } } as AppRoute)).toBe(true)
      t += 2500
      expect(client.trackOnce("host_connected", "host_connected", { path: "/app", target: "pair_link" })).toBe(true)
      expect(client.trackOnce("host_connected", "host_connected", { path: "/app", target: "manual" })).toBe(false)

      expect(sent.length).toBe(2)
      expect(sent[0]!.url).toBe(ANALYTICS_ENDPOINT)
      expect(sent[0]!.body).toEqual({
        visit_id: "test-visit-id-1",
        event: "pageview",
        path: "/app",
        target: "session",
        referrer_host: "github.com",
        viewport: "desktop",
        theme: "dark",
        utm_source: "github",
        version: "0.9.0",
        seq: 1,
        elapsed_s: 0,
        screen_w: 1440
      })
      expect(sent[1]!.body).toMatchObject({
        event: "host_connected",
        path: "/app",
        target: "pair_link",
        seq: 2,
        elapsed_s: 2.5
      })
      expect(JSON.stringify(sent)).not.toContain("private.ts.net")
      expect(JSON.stringify(sent)).not.toContain("s_secret")
      expect(JSON.stringify(sent)).not.toContain("supersecret")
      expect(JSON.stringify(sent)).not.toContain("pair=")
      expect(storageGet).not.toHaveBeenCalled()
      expect(storageSet).not.toHaveBeenCalled()
      expect(storageRemove).not.toHaveBeenCalled()
    } finally {
      if (prevLocal) Object.defineProperty(globalThis, "localStorage", prevLocal)
      else delete (globalThis as Record<string, unknown>).localStorage
      if (prevSession) Object.defineProperty(globalThis, "sessionStorage", prevSession)
      else delete (globalThis as Record<string, unknown>).sessionStorage
    }
  })

  it("gates to mote.now and honors Do Not Track", async () => {
    const sent: string[] = []
    const sendBeaconSpy = vi.fn(() => true)
    Object.defineProperty(globalThis.navigator, "sendBeacon", {
      value: sendBeaconSpy,
      configurable: true
    })

    // Default client in test env (localhost) must be a silent no-op.
    const { trackEvent } = await import("../src/analytics.ts")
    expect(trackEvent("pageview", { path: "/" })).toBe(false)
    expect(sendBeaconSpy).not.toHaveBeenCalled()

    // Explicit disabled (e.g. DNT: 1) must be a silent no-op.
    const disabled = createAnalytics({
      enabled: () => false,
      send: (_url, json) => sent.push(json)
    })
    expect(disabled.trackEvent("click_cta", { target: "open_app" })).toBe(false)
    expect(disabled.trackOnce("k", "copy_install", { target: "hero" })).toBe(false)
    expect(sent.length).toBe(0)
  })
})
