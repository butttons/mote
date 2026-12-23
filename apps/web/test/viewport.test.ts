// @vitest-environment happy-dom
import { assert, describe, it } from "@effect/vitest"
import {
  defaultViewerZoom,
  defaultZoomForViewport,
  DESKTOP_DEFAULT_ZOOM,
  isMobileViewport,
  MOBILE_DEFAULT_ZOOM,
  MOBILE_VIEWPORT_QUERY
} from "../src/viewport.ts"

const withMatchMedia = (matches: boolean, run: (queries: string[]) => void) => {
  const original = Object.getOwnPropertyDescriptor(window, "matchMedia")
  const queries: string[] = []
  Object.defineProperty(window, "matchMedia", {
    configurable: true,
    writable: true,
    value: (query: string) => {
      queries.push(query)
      return {
        matches,
        media: query,
        onchange: null,
        addListener: () => undefined,
        removeListener: () => undefined,
        addEventListener: () => undefined,
        removeEventListener: () => undefined,
        dispatchEvent: () => false
      } as MediaQueryList
    }
  })
  try {
    run(queries)
  } finally {
    if (original !== undefined) Object.defineProperty(window, "matchMedia", original)
    else Reflect.deleteProperty(window, "matchMedia")
  }
}

describe("default viewer zoom", () => {
  it("uses 125% on mobile and 100% on desktop", () => {
    assert.strictEqual(MOBILE_DEFAULT_ZOOM, 125)
    assert.strictEqual(DESKTOP_DEFAULT_ZOOM, 100)
    assert.strictEqual(defaultZoomForViewport(true), 125)
    assert.strictEqual(defaultZoomForViewport(false), 100)
  })

  it("reads the phone media query via matchMedia", () => {
    withMatchMedia(true, (queries) => {
      assert.isTrue(isMobileViewport())
      assert.strictEqual(defaultViewerZoom(), 125)
      assert.isTrue(queries.length > 0)
      assert.isTrue(queries.every((query) => query === MOBILE_VIEWPORT_QUERY))
    })
    withMatchMedia(false, (queries) => {
      assert.isFalse(isMobileViewport())
      assert.strictEqual(defaultViewerZoom(), 100)
      assert.isTrue(queries.length > 0)
      assert.isTrue(queries.every((query) => query === MOBILE_VIEWPORT_QUERY))
    })
  })

  it("falls back to innerWidth when matchMedia is unavailable", () => {
    const originalMatchMedia = Object.getOwnPropertyDescriptor(window, "matchMedia")
    const originalWidth = Object.getOwnPropertyDescriptor(window, "innerWidth")
    Object.defineProperty(window, "matchMedia", { configurable: true, value: undefined })
    Object.defineProperty(window, "innerWidth", { configurable: true, value: 390 })
    try {
      assert.isTrue(isMobileViewport())
      assert.strictEqual(defaultViewerZoom(), 125)
      Object.defineProperty(window, "innerWidth", { configurable: true, value: 1440 })
      assert.isFalse(isMobileViewport())
      assert.strictEqual(defaultViewerZoom(), 100)
    } finally {
      if (originalMatchMedia !== undefined) Object.defineProperty(window, "matchMedia", originalMatchMedia)
      else Reflect.deleteProperty(window, "matchMedia")
      if (originalWidth !== undefined) Object.defineProperty(window, "innerWidth", originalWidth)
    }
  })
})
