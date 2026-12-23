import { afterEach, describe, expect, it, vi } from "vitest"
import type { LiveInteractionEvent } from "../src/domain.ts"
import {
  clearPendingLiveOverlays,
  LIVE_OVERLAY_DELAY_MS,
  scheduleLiveOverlay
} from "../src/pages/SessionPage.ts"

const EVENT: LiveInteractionEvent = {
  type: "interaction",
  ts: 1_700_000_000_000,
  action: "tap",
  summary: "tap @e4 (Continue)",
  geometry: { kind: "tap", x: 0.5, y: 0.25, ref: "@e4", label: "Continue" },
  actor: "agent",
  actorId: ""
}

afterEach(() => {
  vi.useRealTimers()
})

describe("live overlay latency alignment", () => {
  it("disables the overlay delay in tests", () => {
    expect(LIVE_OVERLAY_DELAY_MS).toBe(0)
  })

  it("queues immediately when the delay is zero", () => {
    const emitted: Array<LiveInteractionEvent> = []
    const pending = new Set<ReturnType<typeof setTimeout>>()

    scheduleLiveOverlay(EVENT, pending, (event) => emitted.push(event), 0)

    expect(emitted).toEqual([EVENT])
    expect(pending.size).toBe(0)
  })

  it("delays overlays by 350ms and clears pending timers on unmount", () => {
    vi.useFakeTimers()
    const emitted: Array<LiveInteractionEvent> = []
    const pending = new Set<ReturnType<typeof setTimeout>>()

    scheduleLiveOverlay(EVENT, pending, (event) => emitted.push(event), 350)
    expect(emitted).toEqual([])
    expect(pending.size).toBe(1)

    vi.advanceTimersByTime(349)
    expect(emitted).toEqual([])

    vi.advanceTimersByTime(1)
    expect(emitted).toEqual([EVENT])
    expect(pending.size).toBe(0)

    // A pending overlay is dropped when the video player unmounts.
    scheduleLiveOverlay(EVENT, pending, (event) => emitted.push(event), 350)
    expect(pending.size).toBe(1)
    clearPendingLiveOverlays(pending)
    expect(pending.size).toBe(0)

    vi.advanceTimersByTime(1_000)
    expect(emitted).toEqual([EVENT])
  })
})
