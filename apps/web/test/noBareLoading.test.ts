import { readdirSync, readFileSync, statSync } from "node:fs"
import { join } from "node:path"
import { describe, expect, it } from "vitest"

const walk = (dir: string): Array<string> =>
  readdirSync(dir).flatMap((name) => {
    const path = join(dir, name)
    return statSync(path).isDirectory() ? walk(path) : path.endsWith(".ts") ? [path] : []
  })

describe("loading states", () => {
  it("never renders bare \"Loading…\" text; use ui/skeleton.ts instead", () => {
    const offenders = walk(join(__dirname, "../src")).flatMap((file) =>
      readFileSync(file, "utf8").split("\n").flatMap((line, i) =>
        /["'`]Loading[^"'`]*(…|\.\.\.)["'`]/.test(line) && !line.includes("aria-label")
          ? [`${file}:${i + 1}: ${line.trim()}`]
          : []
      )
    )
    expect(offenders).toEqual([])
  })
})
