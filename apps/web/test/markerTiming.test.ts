import { describe, expect, it } from "vitest"
import { computeMarkerTiming, formatSpan } from "../src/ui/parts.ts"

describe("computeMarkerTiming", () => {
  it("splits mote time from idle/agent wait when durationMs is present", () => {
    const split = computeMarkerTiming([
      { t: 1, durationMs: 100 },
      { t: 7, durationMs: 23 },
      { t: 7.5, durationMs: 180 }
    ])
    expect(split.byIndex.get(0)).toBeUndefined()
    expect(split.byIndex.get(1)).toEqual({ deltaMs: 6000, moteMs: 23, idleMs: 5977 })
    expect(split.byIndex.get(2)).toEqual({ deltaMs: 500, moteMs: 180, idleMs: 320 })
    expect(split.summary).toEqual({ moteMs: 303, idleMs: 6297 })
    expect(formatSpan(5977)).toBe("6.0s")
    expect(formatSpan(23)).toBe("23ms")
  })

  it("never reports negative idle time", () => {
    const split = computeMarkerTiming([{ t: 0, durationMs: 10 }, { t: 0.1, durationMs: 500 }])
    expect(split.byIndex.get(1)?.idleMs).toBe(0)
  })

  it("keeps legacy recordings on raw deltas with no summary", () => {
    const split = computeMarkerTiming([{ t: 1 }, { t: 4.3 }, { t: 10.3, durationMs: null }])
    expect(split.summary).toBeNull()
    expect(split.byIndex.get(1)).toEqual({ deltaMs: 3300, moteMs: null, idleMs: null })
    expect(split.byIndex.get(2)).toEqual({ deltaMs: 6000, moteMs: null, idleMs: null })
  })
})
