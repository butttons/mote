import { describe, expect, it } from "vitest"
import type { RecordingMeta } from "../src/domain.ts"
import { activeFilterCount, DEFAULT_FILTERS, filterChoices, filterRecordings } from "../src/recordingFilters.ts"

const NOW = Date.parse("2026-06-15T12:00:00Z")
const rec = (o: Partial<RecordingMeta> & { id: string }): RecordingMeta => ({
  sessionId: o.id,
  name: o.id,
  platform: "ios",
  device: "iPhone 17 Pro",
  recordedAt: new Date(NOW - 3600_000).toISOString(),
  durationSec: 20,
  expiresAt: null,
  markerCount: 3,
  hasVideo: true,
  hasThumbnail: false,
  ...o
})
const data = [
  rec({ id: "a", durationSec: 10, markerCount: 1 }),
  rec({ id: "b", platform: "android", device: "Pixel 8", agent: "claude", durationSec: 90, markerCount: 9, recordedAt: new Date(NOW - 3 * 86_400_000).toISOString() }),
  rec({ id: "c", agent: "codex", durationSec: 300, markerCount: 5, recordedAt: new Date(NOW - 20 * 86_400_000).toISOString() })
]
const ids = (f: Partial<typeof DEFAULT_FILTERS>) => filterRecordings(data, f, NOW).map((r) => r.id)

describe("filterRecordings", () => {
  it("defaults to newest first", () => expect(ids({})).toEqual(["a", "b", "c"]))
  it("filters by range", () => {
    expect(ids({ range: "today" })).toEqual(["a"])
    expect(ids({ range: "7d" })).toEqual(["a", "b"])
    expect(ids({ range: "30d" })).toEqual(["a", "b", "c"])
  })
  it("filters by source", () => {
    expect(ids({ source: "manual" })).toEqual(["a"])
    expect(ids({ source: "codex" })).toEqual(["c"])
  })
  it("filters by device and platform", () => {
    expect(ids({ device: "Pixel 8" })).toEqual(["b"])
    expect(ids({ platform: "ios" })).toEqual(["a", "c"])
  })
  it("filters by duration", () => {
    expect(ids({ duration: "short" })).toEqual(["a"])
    expect(ids({ duration: "medium" })).toEqual(["b"])
    expect(ids({ duration: "long" })).toEqual(["c"])
  })
  it("sorts", () => {
    expect(ids({ sort: "oldest" })).toEqual(["c", "b", "a"])
    expect(ids({ sort: "longest" })).toEqual(["c", "b", "a"])
    expect(ids({ sort: "steps" })).toEqual(["b", "c", "a"])
  })
  it("combines filters", () => expect(ids({ platform: "ios", range: "7d", source: "manual" })).toEqual(["a"]))
  it("derives choices and counts", () => {
    expect(filterChoices(data)).toEqual({ agents: ["claude", "codex"], hasManual: true, devices: ["Pixel 8", "iPhone 17 Pro"].toSorted() })
    expect(activeFilterCount({ ...DEFAULT_FILTERS, platform: "ios", sort: "oldest" })).toBe(1)
  })
})
