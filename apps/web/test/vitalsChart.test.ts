import { describe, expect, it } from "vitest"
import { formatMemory, niceMax, sparkline } from "../src/ui/vitalsChart.ts"

describe("vitalsChart", () => {
  const pts = (...cpu: number[]) => cpu.map((c, i) => ({ t: i * 1000, cpu: c, memBytes: 0 }))
  it("needs two points to draw a line", () => {
    expect(sparkline(pts(5), (x) => x.cpu, 100, 0, 1000)).toBeNull()
    expect(sparkline(pts(5, 10), (x) => x.cpu, 100, 0, 1000)?.line.startsWith("M0.0,")).toBe(true)
  })
  it("clamps values to the ceiling and closes the area", () => {
    const path = sparkline(pts(0, 500), (x) => x.cpu, 100, 0, 1000)!
    expect(path.line).toBe("M0.0,62.0 L240.0,2.0")
    expect(path.area.endsWith("L240.0,64 L0.0,64 Z")).toBe(true)
  })
  it("rounds the ceiling up with headroom, never below the floor", () => {
    expect(niceMax(10, 100)).toBe(100)
    expect(niceMax(180, 100)).toBe(300)
  })
  it("formats memory in MB then GB", () => {
    expect(formatMemory(300 * 1024 ** 2)).toBe("300 MB")
    expect(formatMemory(1.5 * 1024 ** 3)).toBe("1.5 GB")
  })
})
