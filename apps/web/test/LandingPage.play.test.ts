// @vitest-environment happy-dom
import { readFileSync } from "node:fs"
import { resolve } from "node:path"
import { assert, describe, it } from "@effect/vitest"
import { Effect } from "effect"
import { HtmlPlay } from "effect/ui/html/testing"
import { TestHost } from "effect/ui/testing"
import landingHtml from "../src/landing.html?raw"
import { setupLanding } from "../src/landing-script.ts"
import { LandingPageNoDeps } from "../src/pages/LandingPage.ts"
import { THEME_STORAGE_KEY } from "../src/theme.ts"

const webRoot = resolve(import.meta.dirname, "..")
const landingBody = landingHtml
  .replace(/^[\s\S]*?<body[^>]*>/i, "")
  .replace(/<\/body>[\s\S]*$/i, "")

describe("LandingPage", () => {
  it.effect("mounts the LandingPage component cleanly", () =>
    Effect.gen(function*() {
      const play = yield* HtmlPlay.make(LandingPageNoDeps, {})
      assert.isDefined(play)
    }).pipe(Effect.provide(TestHost.layer())))

  it("renders the hero, live preview, iOS/Android benchmarks, live agent replays, varied capabilities, access, attach vs lease, setup tabs, and footer", () => {
    const root = document.createElement("div")
    root.className = "landing"
    root.innerHTML = landingBody
    document.body.appendChild(root)
    const cleanup = setupLanding(root)

    try {
      // Hero headline, subheadline, single CTA, dot-grid, zero agent-device / npx in hero
      const hero = root.querySelector(".hero")
      const h1 = root.querySelector("h1.headline")
      assert.strictEqual(
        h1?.textContent?.replace(/\s+/g, " ").trim(),
        "Give your coding agents iOS & Android simulators."
      )
      assert.strictEqual(
        root.querySelector(".hero .sub")?.textContent?.trim(),
        "One Go binary. Native iOS & Android control, live browser takeover, and shareable PR replays, on the Mac you already own."
      )
      const heroCtas = Array.from(root.querySelectorAll<HTMLAnchorElement>(".hero .ctas a"))
      assert.strictEqual(heroCtas.length, 1)
      assert.strictEqual(heroCtas[0]?.textContent?.trim(), "Get started")
      assert.strictEqual(heroCtas[0]?.getAttribute("href"), "#install")
      assert.notMatch(hero?.textContent ?? "", /agent-device/i)
      assert.notMatch(hero?.textContent ?? "", /\bnpx\b/i)
      assert.isNull(root.querySelector(".eyebrow-pill"))
      assert.isNotNull(root.querySelector(".hero-grid"))
      assert.isNull(root.querySelector(".aura"))
      assert.strictEqual(
        root.querySelector<HTMLElement>(".hero .cmd")?.dataset.copy,
        "curl -fsSL https://mote.now/install.sh | sh"
      )
      assert.strictEqual(
        root.querySelector<HTMLElement>(".closing .cmd")?.dataset.copy,
        "curl -fsSL https://mote.now/install.sh | sh"
      )

      // Header logo + wordmark + nav links
      const headerLogo = root.querySelector(".header .brand .logo")
      assert.strictEqual(headerLogo?.getAttribute("width"), "22")
      assert.strictEqual(headerLogo?.getAttribute("height"), "22")
      assert.strictEqual(root.querySelector(".header .wordmark")?.textContent, "mote")
      assert.include(root.innerHTML, "{{APP_VERSION}}")
      const navHrefs = Array.from(root.querySelectorAll<HTMLAnchorElement>(".header .nav a")).map(
        (a) => a.getAttribute("href")
      )
      assert.deepStrictEqual(navHrefs, [
        "#install",
        "#capabilities",
        "#replays",
        "#benchmarks",
        "https://github.com/butttons/mote#readme"
      ])

      // Section order: showcase -> capabilities -> replays -> benchmarks
      const mainSectionIds = Array.from(root.querySelectorAll("main > section")).map(
        (s) => s.id || s.className
      )
      assert.deepStrictEqual(mainSectionIds, [
        "hero",
        "showcase",
        "capabilities",
        "replays",
        "benchmarks",
        "access",
        "local-devices",
        "install",
        "closing"
      ])

      // Single-device preview with shared left tool rail slot, checkout UI, and agent activity
      assert.strictEqual(root.querySelectorAll(".showcase .device").length, 1)
      assert.isNotNull(root.querySelector(".showcase [data-sim-rail-slot]"))
      const checkoutScreen = root.querySelector(".showcase .screen")
      assert.include(checkoutScreen?.textContent ?? "", "Oat flat white")
      assert.include(checkoutScreen?.textContent ?? "", "Almond croissant")
      assert.include(checkoutScreen?.textContent ?? "", "In 8 min · Blue Bottle")
      assert.strictEqual(root.querySelector("#pay")?.textContent?.trim(), "Confirm · $10.00")
      assert.isNotNull(root.querySelector(".screen .tap-highlight"))
      assert.strictEqual(root.querySelector(".screen .ref-tag")?.textContent, "@e4")
      const liveStripText = root.querySelector(".showcase .live-strip")?.textContent ?? ""
      assert.include(liveStripText, "H.264")
      assert.include(liveStripText, "WebCodecs")
      assert.include(root.querySelector(".showcase .rail")?.textContent ?? "", "Agent activity")

      // Varied Capabilities editorial blocks (no old compare table)
      assert.isNull(root.querySelector("section.compare"))
      assert.isNull(root.querySelector(".compare-table"))
      assert.strictEqual(
        root.querySelector("#capabilities-heading")?.textContent,
        "One daemon on your Mac. Every device control your agent needs."
      )
      assert.isNotNull(root.querySelector(".capabilities .cap-feature .cap-terminal"))
      assert.strictEqual(root.querySelectorAll(".capabilities .cap-panel").length, 5)
      assert.isNotNull(root.querySelector(".capabilities .cap-panel-wide"))
      assert.isNotNull(root.querySelector(".capabilities .cap-quality"))
      assert.isNotNull(root.querySelector(".capabilities .cap-scrubber"))
      assert.isNotNull(root.querySelector(".capabilities .cap-ctrl-grid"))
      assert.isNotNull(root.querySelector(".capabilities .cap-mcp-col .icon-chip.is-accent"))
      const capText = root.querySelector(".capabilities")?.textContent ?? ""
      assert.include(capText, "mote forward")
      assert.include(capText, "--persist")
      assert.include(capText, "Live Swift hot reload & delta sync")
      assert.include(capText, "mote dev --hot")
      assert.include(capText, "mote://hosts")
      assert.include(capText, "42 MCP tools")

      // Benchmarks iOS / Android interactive tabs with real numbers
      assert.strictEqual(root.querySelector("#benchmarks-heading")?.textContent, "Benchmarks.")
      const iosTab = root.querySelector<HTMLButtonElement>('[data-bench-tab="ios"]')
      const androidTab = root.querySelector<HTMLButtonElement>('[data-bench-tab="android"]')
      const iosPanel = root.querySelector<HTMLElement>('[data-bench-panel="ios"]')
      const androidPanel = root.querySelector<HTMLElement>('[data-bench-panel="android"]')
      assert.isNotNull(iosTab)
      assert.isNotNull(androidTab)
      assert.isNotNull(iosPanel)
      assert.isNotNull(androidPanel)
      assert.strictEqual(iosTab!.getAttribute("aria-selected"), "true")
      assert.strictEqual(androidTab!.getAttribute("aria-selected"), "false")
      assert.isFalse(iosPanel!.hidden)
      assert.isTrue(androidPanel!.hidden)
      assert.include(iosPanel!.textContent ?? "", "4.79s")
      assert.include(iosPanel!.textContent ?? "", "5.54s")
      assert.include(iosPanel!.textContent ?? "", "17.12s")

      androidTab!.click()
      assert.strictEqual(androidTab!.getAttribute("aria-selected"), "true")
      assert.strictEqual(iosTab!.getAttribute("aria-selected"), "false")
      assert.isTrue(iosPanel!.hidden)
      assert.isFalse(androidPanel!.hidden)
      assert.include(androidPanel!.textContent ?? "", "4.66s")
      assert.include(androidPanel!.textContent ?? "", "8.70s")
      assert.include(androidPanel!.textContent ?? "", "13.94s")
      assert.include(
        root.querySelector("#benchmarks")?.innerHTML ?? "",
        "https://github.com/butttons/mote/blob/main/docs/benchmarks.md"
      )

      // Live Agent Replays section (3+2 grid with exact 5 public replay links)
      assert.strictEqual(root.querySelector("#replays-heading")?.textContent, "Real runs, zero install.")
      assert.include(root.querySelector("#replays .replays-meta-pill")?.textContent ?? "", "5 public replays · v0.1.0")
      assert.strictEqual(root.querySelectorAll("#replays .replays-row-3 .replay-card").length, 3)
      assert.strictEqual(root.querySelectorAll("#replays .replays-row-2 .replay-card").length, 2)
      const replayHrefs = Array.from(root.querySelectorAll<HTMLAnchorElement>("#replays a.replay-card")).map(
        (a) => a.getAttribute("href")
      )
      assert.deepStrictEqual(replayHrefs, [
        "/r/cloud.mote.now/fa764a26-990e-43a7-a49f-d3f156b9b323",
        "/r/cloud.mote.now/29e05519-98e5-4be2-80e7-388672069153",
        "/r/cloud.mote.now/2e388e6e-4272-474e-b9d4-23e8047692a2",
        "/r/cloud.mote.now/a6a702b6-9237-45b3-93e2-ed4fad4cf754",
        "/r/cloud.mote.now/c7b0433b-cffb-496c-83b8-39fe2730fb6d"
      ])
      const replayCards = Array.from(root.querySelectorAll<HTMLAnchorElement>("#replays a.replay-card"))
      for (const card of replayCards) {
        assert.strictEqual(card.getAttribute("target"), "_blank")
        assert.strictEqual(card.getAttribute("rel"), "noopener")
        assert.include(card.textContent ?? "", "Watch replay →")
      }

      // Benchmark flow switcher swaps the recorded run + timing per platform
      const video = root.querySelector<HTMLVideoElement>("[data-bench-video]")
      const flows = root.querySelectorAll<HTMLButtonElement>("[data-bench-flow]")
      assert.strictEqual(flows.length, 3)
      assert.include(root.querySelector("#benchmarks")?.textContent ?? "", "fill and verify 3 text fields")
      assert.strictEqual(video?.getAttribute("preload"), "none")
      assert.strictEqual(video?.getAttribute("poster"), "/bench/bench-3-android-simple-settings.webp")
      root.querySelector<HTMLButtonElement>('[data-bench-flow="cross"]')!.click()
      assert.strictEqual(video?.getAttribute("poster"), "/bench/bench-6-android-cross-app-torture.webp")
      assert.include(video?.querySelector('source[type="video/mp4"]')?.getAttribute("src") ?? "", "bench-6-android-cross-app-torture.mp4")
      assert.strictEqual(root.querySelector("[data-bench-caption]")?.textContent, "Android · Cross-App · mote 13.94s")
      iosTab!.click()
      assert.strictEqual(video?.getAttribute("poster"), "/bench/bench-5-ios-cross-app-torture.webp")
      assert.strictEqual(root.querySelector("[data-bench-caption]")?.textContent, "iOS · Cross-App · mote 17.12s")

      // Access anywhere 3-column section
      assert.strictEqual(root.querySelector("#access-heading")?.textContent, "Reach your Mac from anywhere.")
      assert.strictEqual(root.querySelectorAll("#access .access-col").length, 3)

      // Attach vs lease section (accent chip strictly on mote lease)
      assert.strictEqual(
        root.querySelector("#ways-heading")?.textContent,
        "Bring your simulator, or start a clean one."
      )
      assert.strictEqual(root.querySelectorAll("#local-devices .way-card").length, 2)
      assert.isNotNull(root.querySelector("#local-devices .way-card-lease .icon-chip.is-accent"))
      assert.strictEqual(root.querySelectorAll(".icon-chip.is-accent").length, 2)

      // Installation Journey tabs
      assert.isNull(root.querySelector("section.how"))
      const agentTab = root.querySelector<HTMLButtonElement>('[data-tab="agent"]')
      const manualTab = root.querySelector<HTMLButtonElement>('[data-tab="manual"]')
      const agentPanel = root.querySelector<HTMLElement>('[data-panel="agent"]')
      const manualPanel = root.querySelector<HTMLElement>('[data-panel="manual"]')
      assert.isNotNull(agentTab)
      assert.isNotNull(manualTab)
      assert.isNotNull(agentPanel)
      assert.isNotNull(manualPanel)

      assert.strictEqual(agentTab!.getAttribute("aria-selected"), "true")
      assert.isFalse(agentPanel!.hidden)
      assert.isTrue(manualPanel!.hidden)

      const promptCopy = agentPanel!.querySelector<HTMLElement>(".prompt-card")?.dataset.copy ?? ""
      assert.include(promptCopy, "https://mote.now/llms.txt")
      assert.include(promptCopy, "mote doctor --json")
      assert.include(promptCopy, "host start")
      assert.include(promptCopy, "mote.now/app/localhost/sessions")
      assert.include(promptCopy, "mote mcp")
      assert.notInclude(promptCopy, "npx -y @butttons/mote")

      manualTab!.click()
      assert.strictEqual(manualTab!.getAttribute("aria-selected"), "true")
      assert.strictEqual(agentTab!.getAttribute("aria-selected"), "false")
      assert.isTrue(agentPanel!.hidden)
      assert.isFalse(manualPanel!.hidden)
      const manualCopies = Array.from(manualPanel!.querySelectorAll<HTMLElement>("[data-copy]")).map(
        (el) => el.dataset.copy
      )
      assert.deepStrictEqual(manualCopies, [
        "mote doctor",
        "mote host start",
        "mote mcp",
        "curl -fsSL https://mote.now/install.sh | sh",
        "brew install butttons/tap/mote"
      ])

      // Footer
      assert.include(root.querySelector(".footer .foot-brand")?.textContent ?? "", "mote · MIT licensed")
      const footLinks = Array.from(root.querySelectorAll<HTMLAnchorElement>(".footer .foot-nav a")).map(
        (a) => a.textContent?.trim()
      )
      assert.deepStrictEqual(footLinks, ["Docs", "llms.txt", "Releases", "GitHub", "Terms", "Privacy"])

      // Zero npx / SimView / local-sim anywhere
      assert.notMatch(root.innerHTML, /\bnpx\b/i)
      assert.notMatch(root.innerHTML, /simview|local-sim/i)
    } finally {
      cleanup()
      root.remove()
    }
  })

  it("toggles light/dark theme from the navbar button and syncs aria-label/title", () => {
    localStorage.setItem(THEME_STORAGE_KEY, "dark")
    document.documentElement.dataset.theme = "dark"
    const root = document.createElement("div")
    root.className = "landing"
    root.innerHTML = landingBody
    document.body.appendChild(root)
    const cleanup = setupLanding(root)

    try {
      const btn = root.querySelector<HTMLButtonElement>(".header .actions [data-theme-toggle]")
      assert.isNotNull(btn)
      assert.strictEqual(btn!.getAttribute("aria-label"), "Switch to light mode")
      assert.strictEqual(btn!.getAttribute("title"), "Switch to light mode")

      btn!.click()
      assert.strictEqual(document.documentElement.dataset.theme, "light")
      assert.strictEqual(localStorage.getItem(THEME_STORAGE_KEY), "light")
      assert.strictEqual(btn!.getAttribute("aria-label"), "Switch to dark mode")
      assert.strictEqual(btn!.getAttribute("title"), "Switch to dark mode")

      btn!.click()
      assert.strictEqual(document.documentElement.dataset.theme, "dark")
      assert.strictEqual(localStorage.getItem(THEME_STORAGE_KEY), "dark")
      assert.strictEqual(btn!.getAttribute("aria-label"), "Switch to light mode")
      assert.strictEqual(btn!.getAttribute("title"), "Switch to light mode")
    } finally {
      cleanup()
      root.remove()
      localStorage.removeItem(THEME_STORAGE_KEY)
    }
  })

  it("ships accurate OG meta tags in index.html and an airtight llms.txt playbook", () => {
    const indexHtml = readFileSync(resolve(webRoot, "index.html"), "utf8")
    assert.include(indexHtml, 'property="og:title"')
    assert.include(indexHtml, 'property="og:description"')
    assert.include(indexHtml, 'property="og:image" content="https://mote.now/og.png"')
    assert.include(indexHtml, 'name="twitter:card" content="summary_large_image"')
    assert.notMatch(indexHtml, /simview|local-sim/i)

    const llmsTxt = readFileSync(resolve(webRoot, "public/llms.txt"), "utf8")
    assert.include(llmsTxt, "mote doctor --json")
    assert.notInclude(llmsTxt, "npx -y @butttons/mote")
    assert.include(llmsTxt, "brew install cloudflared")
    assert.include(llmsTxt, "brew install ffmpeg")
    assert.include(llmsTxt, "mote host start --tunnel")
    assert.include(llmsTxt, "/app/localhost/sessions")
    assert.include(llmsTxt, "/api/health")
    assert.include(llmsTxt, "mote mcp")
    assert.include(llmsTxt, "--platform ios")
    assert.include(llmsTxt, "--record")
    assert.include(llmsTxt, "mote lease --platform ios")
    assert.notMatch(llmsTxt, /simview|local-sim/i)
    assert.match(llmsTxt, /^[\x00-\x7f]*$/)

    const headers = readFileSync(resolve(webRoot, "public/_headers"), "utf8")
    assert.include(headers, "Content-Type: text/plain; charset=utf-8")
  })
})
