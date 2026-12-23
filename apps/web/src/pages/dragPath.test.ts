import { describe, expect, it } from "vitest"
import { appendDragPathPoint, DRAG_PATH_MAX_POINTS, smoothDragPathD } from "./SessionPage.ts"

describe("drag path trace", () => {
  it("skips sub-step jitter and caps length", () => {
    let path: ReadonlyArray<number> = [0, 0]
    path = appendDragPathPoint(path, 0.5, 0.5)
    expect(path).toEqual([0, 0])
    for (let i = 1; i <= DRAG_PATH_MAX_POINTS + 10; i++) path = appendDragPathPoint(path, i * 5, 0)
    expect(path.length).toBe(DRAG_PATH_MAX_POINTS * 2)
    expect(path[path.length - 2]).toBe((DRAG_PATH_MAX_POINTS + 10) * 5)
  })

  it("draws curves through every sampled point", () => {
    const d = smoothDragPathD([{ x: 0, y: 0 }, { x: 10, y: 10 }, { x: 20, y: 0 }])
    expect(d.startsWith("M 0.0 0.0")).toBe(true)
    expect(d.match(/C /g)?.length).toBe(2)
    expect(d.endsWith("20.0 0.0")).toBe(true)
  })
})
