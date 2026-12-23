import { layer } from "@effect/vitest"
import { Effect, Schema } from "effect"
import { UiSchema } from "effect/ui"
import { Html } from "effect/ui/html"
import { HtmlPlay } from "effect/ui/html/testing"
import { Locator, TestHost } from "effect/ui/testing"
import { AgentBadge } from "../src/ui/badges.ts"

const AGENTS = [
  "claude",
  "codex",
  "openai",
  "gemini",
  "neon",
  "deepseek",
  "cursor",
  "opencode",
  "windsurf",
  "pi",
  "amp",
  "aider",
  "manual",
  "custom-bot"
] as const

const BadgeHarness = Html.component({
  name: "BadgeHarness",
  model: Schema.Struct({}),
  message: UiSchema.TaggedEnum({ Noop: {} })
}).make({
  init: () => ({}),
  update: { Noop: ($) => $.model },
  view: (h) => h.div.children(...AGENTS.map((agent) => AgentBadge(h, agent)))
})

layer(TestHost.layer(), { buildPerTest: true })("Agent badge icons", (it) => {
  it.effect("renders a crisp 14x14 monochrome SVG for every known agent and the custom fallback", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(BadgeHarness, {})
      yield* play.expect(Locator.className("agent-icon")).toHaveCount(AGENTS.length)
      yield* play.expect(Locator.attr("width", "14")).toHaveCount(AGENTS.length)
      yield* play.expect(Locator.attr("height", "14")).toHaveCount(AGENTS.length)
      for (const id of ["claude", "codex", "gemini", "deepseek", "cursor", "opencode", "windsurf", "pi", "amp", "aider", "manual", "custom"]) {
        yield* play.expect(Locator.className(`meta-agent-${id}`)).toExist()
      }
      yield* play.expect(Locator.className("meta-agent-codex")).toHaveCount(2)
      yield* play.expect(Locator.className("meta-agent-gemini")).toHaveCount(2)
    }))
})
