import { assert, describe, it } from "@effect/vitest"
import {
  formatInteractionDuration,
  getActivityTone,
  getInteractionLevel,
  interactionGlyph,
  resolveActivityIcon
} from "../src/ui/activity.ts"

describe("activity interaction levels", () => {
  it("classifies errors, passes, actions, and info", () => {
    assert.strictEqual(getInteractionLevel("tap", "error"), "error")
    assert.strictEqual(getInteractionLevel("error", "ok"), "error")
    assert.strictEqual(getInteractionLevel("tap", "failed"), "error")
    for (const action of ["wait", "find", "diff"]) {
      assert.strictEqual(getInteractionLevel(action, "ok"), "pass")
    }
    for (const action of ["tap", "longpress", "fill", "type", "swipe", "scroll", "button"]) {
      assert.strictEqual(getInteractionLevel(action, "ok"), "action")
    }
    for (const action of ["snapshot", "open", "install", "logs", "screenshot"]) {
      assert.strictEqual(getInteractionLevel(action, "ok"), "info")
    }
    assert.strictEqual(getInteractionLevel("session_wait", "ok"), "pass")
    assert.strictEqual(getInteractionLevel("session_screenshot", "ok"), "info")
  })

  it("maps levels to glyphs and formats durations", () => {
    assert.strictEqual(interactionGlyph("pass"), "✓")
    assert.strictEqual(interactionGlyph("action"), "•")
    assert.strictEqual(interactionGlyph("info"), "→")
    assert.strictEqual(interactionGlyph("error"), "✕")
    assert.strictEqual(formatInteractionDuration(14), "14ms")
    assert.strictEqual(formatInteractionDuration(1250), "1.3s")
  })

  it("maps activity kinds to Paper icons and tones", () => {
    assert.strictEqual(resolveActivityIcon("tap"), "pointer")
    assert.strictEqual(resolveActivityIcon("swipe"), "swipe")
    assert.strictEqual(resolveActivityIcon("fill"), "pencil")
    assert.strictEqual(resolveActivityIcon("type"), "type")
    assert.strictEqual(resolveActivityIcon("snapshot"), "scan")
    assert.strictEqual(resolveActivityIcon("screenshot"), "camera")
    assert.strictEqual(resolveActivityIcon("open"), "arrowUpRight")
    assert.strictEqual(resolveActivityIcon("install"), "install")
    assert.strictEqual(resolveActivityIcon("wait"), "clock")
    assert.strictEqual(resolveActivityIcon("find"), "search")
    assert.strictEqual(resolveActivityIcon("diff"), "diff")
    assert.strictEqual(resolveActivityIcon("logs"), "terminal")
    assert.strictEqual(resolveActivityIcon("press"), "mousePointerClick")
    assert.strictEqual(resolveActivityIcon("longpress"), "mousePointerClick")
    assert.strictEqual(resolveActivityIcon("scroll"), "mouse")
    assert.strictEqual(resolveActivityIcon("session"), "play")
    assert.strictEqual(resolveActivityIcon("session.started"), "play")
    assert.strictEqual(resolveActivityIcon("session_wait"), "clock")
    assert.strictEqual(resolveActivityIcon("session_screenshot"), "camera")
    assert.strictEqual(resolveActivityIcon("batch"), "listChecks")
    assert.strictEqual(resolveActivityIcon("alert"), "bell")
    assert.strictEqual(resolveActivityIcon("auto-dismiss-alert", "tap"), "bell")
    assert.strictEqual(resolveActivityIcon("unknown"), "activity")

    assert.strictEqual(getActivityTone("error"), "error")
    assert.strictEqual(getActivityTone("failed"), "error")
    assert.strictEqual(getActivityTone("running"), "running")
    assert.strictEqual(getActivityTone("ok", true), "running")
    assert.strictEqual(getActivityTone("ok"), "default")
  })
})
