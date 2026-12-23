import { describe, expect, it } from "vitest"
import { reattributeViewerMarkers } from "../src/api/recordingPlayer.ts"
import { sampleAt, sparkline } from "../src/ui/vitalsChart.ts"

const s = [0, 2000, 4000, 8000].map((t, i) => ({ t, cpu: i * 10, memBytes: 1 }))
describe("sampleAt", () => {
  it("returns the reading in effect at a time", () => {
    expect(sampleAt(s, -5).t).toBe(0)
    expect(sampleAt(s, 3000).t).toBe(2000)
    expect(sampleAt(s, 99999).t).toBe(8000)
  })
})
describe("sparkline", () => {
  it("spaces points by time over the whole window, leaving gaps empty", () => {
    const late = [{ t: 6000, cpu: 5, memBytes: 1 }, { t: 8000, cpu: 5, memBytes: 1 }]
    const p = sparkline(late, (x) => x.cpu, 100, 0, 8000)!
    expect(p.line.startsWith("M180.0,")).toBe(true) // 6000/8000 of the 240px width
  })
})

describe("reattributeViewerMarkers", () => {
  const m = [
    { t: 1, label: "tap 266, 226", actor: "agent" },
    { t: 2, label: "tap @e3", actor: "agent" },
    { t: 3, label: "swipe 1,2 -> 3,4", actor: "human" }
  ]
  it("treats raw-coordinate agent taps as human when no agent is named", () => {
    expect(reattributeViewerMarkers(m, undefined).map((x) => x.actor)).toEqual(["human", "agent", "human"])
    expect(reattributeViewerMarkers(m, "manual").map((x) => x.actor)).toEqual(["human", "agent", "human"])
  })
  it("leaves named-agent recordings alone", () => {
    expect(reattributeViewerMarkers(m, "claude").map((x) => x.actor)).toEqual(["agent", "agent", "human"])
  })
})
