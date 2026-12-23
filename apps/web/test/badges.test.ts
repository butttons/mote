import { assert, describe, it } from "@effect/vitest"
import { formatGitMeta, resolveAgent } from "../src/ui/badges.ts"
import { formatDelta, formatDurationClock, formatExpiry, formatTenthsClock, startCommand } from "../src/ui/parts.ts"

describe("Agent glossary & metadata badges", () => {
  it("resolves all famous coding agents, aliases, and manual fallback", () => {
    assert.deepStrictEqual(resolveAgent("claude"), { id: "claude", label: "Claude" })
    assert.deepStrictEqual(resolveAgent("claude-code"), { id: "claude", label: "Claude" })
    assert.deepStrictEqual(resolveAgent("codex"), { id: "codex", label: "Codex" })
    assert.deepStrictEqual(resolveAgent("gemini"), { id: "gemini", label: "Gemini" })
    assert.deepStrictEqual(resolveAgent("cursor"), { id: "cursor", label: "Cursor" })
    assert.deepStrictEqual(resolveAgent("deepseek"), { id: "deepseek", label: "DeepSeek" })
    assert.deepStrictEqual(resolveAgent("windsurf"), { id: "windsurf", label: "Windsurf" })
    assert.deepStrictEqual(resolveAgent("aider"), { id: "aider", label: "Aider" })
    assert.deepStrictEqual(resolveAgent("opencode"), { id: "opencode", label: "OpenCode" })
    assert.deepStrictEqual(resolveAgent("openai"), { id: "codex", label: "Codex" })
    assert.deepStrictEqual(resolveAgent("neon"), { id: "gemini", label: "Gemini" })
    assert.deepStrictEqual(resolveAgent("pi"), { id: "pi", label: "Pi" })
    assert.deepStrictEqual(resolveAgent("amp"), { id: "amp", label: "Amp" })
    assert.deepStrictEqual(resolveAgent("manual"), { id: "manual", label: "Manual" })
    assert.deepStrictEqual(resolveAgent(undefined), { id: "manual", label: "Manual" })
    assert.deepStrictEqual(resolveAgent("  "), { id: "manual", label: "Manual" })
    assert.deepStrictEqual(resolveAgent("custom-bot"), { id: "custom", label: "custom-bot" })
    assert.deepStrictEqual(resolveAgent("sample"), { id: "custom", label: "sample" })
    assert.deepStrictEqual(resolveAgent("pilot"), { id: "custom", label: "pilot" })
    assert.deepStrictEqual(resolveAgent("pi-coding-agent"), { id: "pi", label: "Pi" })
    assert.deepStrictEqual(resolveAgent("amp-code"), { id: "amp", label: "Amp" })
  })

  it("formats compact GitHub branch and commit metadata", () => {
    assert.strictEqual(formatGitMeta("a1b2c3d4e5f6", "feat/player"), "feat/player · a1b2c3d")
    assert.strictEqual(formatGitMeta("a1b2c3d4e5f6", undefined), "a1b2c3d")
    assert.strictEqual(formatGitMeta(undefined, "main"), "main")
    assert.strictEqual(formatGitMeta(undefined, undefined), null)
  })

  it("formats duration clocks, tenths timestamps, expiry labels, and CLI --record flag", () => {
    assert.strictEqual(formatDurationClock(0), "0:00")
    assert.strictEqual(formatDurationClock(84), "1:24")
    assert.strictEqual(formatDurationClock(3661), "1:01:01")
    assert.strictEqual(formatTenthsClock(14.24), "0:14.2")
    assert.strictEqual(formatTenthsClock(65.96), "1:06.0")
    assert.strictEqual(formatDelta(320), "+320ms")
    assert.strictEqual(formatDelta(2900), "+2.9s")
    assert.strictEqual(formatDelta(81_000), "+1m 21s")

    const now = Date.UTC(2026, 11, 17, 14, 0, 0)
    assert.strictEqual(formatExpiry(null, now), "Never expires")
    assert.strictEqual(formatExpiry(new Date(now + 5 * 86_400_000).toISOString(), now), "Expires in 5d")
    assert.strictEqual(formatExpiry(new Date(now + 6 * 3_600_000).toISOString(), now), "Expires in 6h")
    assert.strictEqual(formatExpiry(new Date(now - 1000).toISOString(), now), "Expires soon")

    assert.strictEqual(
      startCommand({ platform: "ios", device: "iPhone 17 Pro", idle: "30m", name: "demo", record: true }),
      "mote lease --platform ios --device \"iPhone 17 Pro\" --name demo --idle 30m --record"
    )
    assert.strictEqual(
      startCommand({ platform: "ios", device: "iPhone 17 Pro", idle: "30m", name: "", record: false }),
      "mote lease --platform ios --device \"iPhone 17 Pro\" --idle 30m --no-record"
    )
    assert.strictEqual(
      startCommand({ platform: "ios", device: "iPhone 17 Pro", idle: "30m", name: "" }),
      "mote lease --platform ios --device \"iPhone 17 Pro\" --idle 30m"
    )
  })
})
