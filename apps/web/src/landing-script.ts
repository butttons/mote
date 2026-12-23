// mote landing — setup tab switcher, copy-to-clipboard, and lightweight live viewer loop.
import { trackEvent } from "./analytics.ts"
import {
  THEME_CHANGE_EVENT,
  initThemeListener,
  resolveTheme,
  toggleResolvedTheme,
  type ResolvedTheme,
  type ThemeChangeDetail
} from "./theme.ts"

type Cleanup = () => void

export const setupLanding = (root: HTMLElement): Cleanup => {
  const cleanups: Cleanup[] = []

  // Keep landing synced with OS prefers-color-scheme and cross-tab Settings changes
  cleanups.push(initThemeListener())

  // Header light/dark theme toggle
  const themeToggle = root.querySelector<HTMLButtonElement>("[data-theme-toggle]")
  if (themeToggle) {
    const syncThemeToggle = (resolved: ResolvedTheme) => {
      const label = resolved === "dark" ? "Switch to light mode" : "Switch to dark mode"
      themeToggle.setAttribute("aria-label", label)
      themeToggle.setAttribute("title", label)
    }
    syncThemeToggle(resolveTheme())
    const onToggleClick = () => {
      const resolved = toggleResolvedTheme()
      trackEvent("toggle_theme", { path: "/", target: resolved, theme: resolved })
    }
    const onThemeChange = (event: Event) => {
      const detail = (event as CustomEvent<ThemeChangeDetail>).detail
      syncThemeToggle(detail?.resolved ?? resolveTheme())
    }
    themeToggle.addEventListener("click", onToggleClick)
    window.addEventListener(THEME_CHANGE_EVENT, onThemeChange)
    cleanups.push(() => {
      themeToggle.removeEventListener("click", onToggleClick)
      window.removeEventListener(THEME_CHANGE_EVENT, onThemeChange)
    })
  }

  async function copyText(text: string): Promise<boolean> {
    try {
      await navigator.clipboard.writeText(text)
      return true
    } catch {
      const ta = document.createElement("textarea")
      ta.value = text
      ta.setAttribute("readonly", "")
      ta.style.cssText = "position:fixed;opacity:0;pointer-events:none"
      document.body.appendChild(ta)
      ta.select()
      let ok = false
      try { ok = document.execCommand("copy") } catch {}
      ta.remove()
      return ok
    }
  }

  const inferCopyTarget = (box: HTMLElement, text: string): string => {
    if (box.closest(".hero")) return "hero"
    if (box.closest(".prompt-card")) return "agent"
    if (text.includes("brew install")) return "brew"
    if (text.includes("mote host")) return "host"
    if (text.includes("mote mcp")) return "mcp"
    if (text.includes("mote doctor")) return "doctor"
    if (text.includes("skill")) return "skill"
    if (text.includes("curl ")) return "curl"
    return "cmd"
  }

  // Copyable command bars and prompt card
  for (const box of root.querySelectorAll<HTMLElement>("[data-copy]")) {
    const btn = box.querySelector<HTMLButtonElement>(".copy")
    if (!btn) continue
    const toast = box.querySelector<HTMLElement>(".toast")
    const labelEl = btn.querySelector<HTMLElement>(".copy-label")
    const defaultLabel = labelEl?.textContent ?? ""
    const defaultAria = btn.getAttribute("aria-label") ?? "Copy"
    let timer: ReturnType<typeof setTimeout> | undefined
    const onClick = async () => {
      const text = box.dataset.copy ?? ""
      const ok = await copyText(text)
      trackEvent("copy_install", { path: "/", target: inferCopyTarget(box, text) })
      if (toast) toast.textContent = ok ? "Copied to clipboard" : "Press ⌘C to copy"
      if (labelEl) labelEl.textContent = ok ? "Copied" : "Copy failed"
      btn.setAttribute("aria-label", ok ? "Copied" : defaultAria)
      box.classList.add("copied")
      if (timer !== undefined) clearTimeout(timer)
      timer = setTimeout(() => {
        box.classList.remove("copied")
        btn.setAttribute("aria-label", defaultAria)
        if (labelEl) labelEl.textContent = defaultLabel
      }, 1600)
    }
    btn.addEventListener("click", onClick)
    cleanups.push(() => {
      btn.removeEventListener("click", onClick)
      if (timer !== undefined) clearTimeout(timer)
    })
  }

  // Installation Journey two-tab switcher
  const tabs = Array.from(root.querySelectorAll<HTMLButtonElement>("[data-tab]"))
  const panels = Array.from(root.querySelectorAll<HTMLElement>("[data-panel]"))
  const activateTab = (target: string) => {
    for (const tab of tabs) {
      const active = tab.dataset.tab === target
      tab.classList.toggle("is-active", active)
      tab.setAttribute("aria-selected", active ? "true" : "false")
    }
    for (const panel of panels) {
      panel.hidden = panel.dataset.panel !== target
    }
  }
  for (const tab of tabs) {
    const onClick = () => {
      if (tab.dataset.tab) {
        activateTab(tab.dataset.tab)
        trackEvent("switch_tab", { path: "/", target: tab.dataset.tab })
      }
    }
    tab.addEventListener("click", onClick)
    cleanups.push(() => tab.removeEventListener("click", onClick))
  }

  // Track nav/hero/footer CTA link clicks
  const ctaTargetForLink = (link: HTMLAnchorElement): string | null => {
    const href = link.getAttribute("href") ?? ""
    if (href === "#install") return "get_started"
    if (href === "/app" || href.startsWith("/app/")) return "open_app"
    if (href === "/llms.txt") return "llms_txt"
    if (href === "https://github.com/butttons/mote") return "github"
    if (href.startsWith("https://github.com/butttons/mote#readme")) return "docs"
    if (href.startsWith("https://github.com/butttons/mote/releases")) return "releases"
    return null
  }
  const onCtaClick = (event: MouseEvent) => {
    const link = (event.target as Element | null)?.closest<HTMLAnchorElement>("a[href]")
    if (!link || !root.contains(link)) return
    const target = ctaTargetForLink(link)
    if (target) trackEvent("click_cta", { path: "/", target })
  }
  root.addEventListener("click", onCtaClick)
  cleanups.push(() => root.removeEventListener("click", onCtaClick))

  // Benchmarks iOS / Android tab switcher
  const benchTabs = Array.from(root.querySelectorAll<HTMLButtonElement>("[data-bench-tab]"))
  const benchPanels = Array.from(root.querySelectorAll<HTMLElement>("[data-bench-panel]"))
  const activateBenchTab = (target: string) => {
    for (const tab of benchTabs) {
      const active = tab.dataset.benchTab === target
      tab.classList.toggle("is-active", active)
      tab.setAttribute("aria-selected", active ? "true" : "false")
    }
    for (const panel of benchPanels) {
      panel.hidden = panel.dataset.benchPanel !== target
    }
    benchPlatform = target
    updateBenchVideo()
  }

  // Benchmarks flow switcher (Simple / Complex / Cross-App) + video
  const benchVideos: Record<string, string> = {
    "ios:simple": "bench-1-ios-simple-settings",
    "ios:complex": "bench-2-ios-complex-contacts",
    "ios:cross": "bench-5-ios-cross-app-torture",
    "android:simple": "bench-3-android-simple-settings",
    "android:complex": "bench-4-android-complex-contacts",
    "android:cross": "bench-6-android-cross-app-torture",
  }
  const benchFlowNames: Record<string, string> = { simple: "Simple", complex: "Complex", cross: "Cross-App" }
  const benchFlows = Array.from(root.querySelectorAll<HTMLButtonElement>("[data-bench-flow]"))
  const benchVideo = root.querySelector<HTMLVideoElement>("[data-bench-video]")
  const benchCaption = root.querySelector<HTMLElement>("[data-bench-caption]")
  let benchPlatform = "ios"
  let benchFlow = "simple"
  function updateBenchVideo() {
    let activeTime = ""
    for (const flow of benchFlows) {
      const active = flow.dataset.benchFlow === benchFlow
      flow.classList.toggle("is-active", active)
      flow.setAttribute("aria-pressed", active ? "true" : "false")
      const time = flow.querySelector<HTMLElement>(".bench-flow-time")
      if (time) {
        time.textContent = time.dataset[benchPlatform] ?? ""
        if (active) activeTime = time.textContent
      }
    }
    const platformName = benchPlatform === "ios" ? "iOS" : "Android"
    const flowName = benchFlowNames[benchFlow] ?? benchFlow
    if (benchCaption) benchCaption.textContent = `${platformName} · ${flowName} · mote ${activeTime}`
    const base = benchVideos[`${benchPlatform}:${benchFlow}`]
    if (!benchVideo || !base) return
    const poster = `/bench/${base}.webp`
    if (benchVideo.getAttribute("poster") === poster) return
    const wasPlaying = !benchVideo.paused
    benchVideo.setAttribute("poster", poster)
    benchVideo.setAttribute("aria-label", `Recorded mote run: ${platformName} ${flowName} flow`)
    for (const source of Array.from(benchVideo.querySelectorAll<HTMLSourceElement>("[data-bench-src]"))) {
      source.src = `/bench/${base}.${source.dataset.benchSrc}`
    }
    benchVideo.load()
    if (wasPlaying) void benchVideo.play().catch(() => {})
  }
  for (const flow of benchFlows) {
    const onClick = () => {
      if (!flow.dataset.benchFlow) return
      benchFlow = flow.dataset.benchFlow
      updateBenchVideo()
    }
    flow.addEventListener("click", onClick)
    cleanups.push(() => flow.removeEventListener("click", onClick))
  }
  for (const tab of benchTabs) {
    const onClick = () => {
      if (tab.dataset.benchTab) activateBenchTab(tab.dataset.benchTab)
    }
    tab.addEventListener("click", onClick)
    cleanups.push(() => tab.removeEventListener("click", onClick))
  }

  // Lightweight live viewer demo loop (single iPhone device)
  const reduceMotion = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches
  const log = root.querySelector<HTMLElement>("#log")
  const pay = root.querySelector<HTMLElement>("#pay")
  const stats = root.querySelector<HTMLElement>("#stats")
  const latencyEl = root.querySelector<HTMLElement>("#latency")

  const SEQ = [
    { icon: "s", glyph: "✓", cmd: "session_wait", arg: '"Confirm · $10.00"', detail: "Visible · @e4", ms: "31ms" },
    { icon: "a", glyph: "•", cmd: "session_tap", arg: '@e4 "Confirm"', detail: "iPhone 17 Pro · (0.50, 0.83)", ms: "98ms", act: "pay" },
    { icon: "s", glyph: "✓", cmd: "session_wait", arg: '"Order placed"', detail: "Verified · Pickup in 8 min", ms: "24ms" },
    { icon: "g", glyph: "→", cmd: "session_logs", arg: "ios", argCls: "dim", detail: "0 errors · 200 OK", ms: "19ms" },
    { icon: "g", glyph: "…", cmd: "session_screenshot", arg: "ios", argCls: "dim", detail: "", ms: "17ms" },
  ] as const

  const esc = (s: string) => s.replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c] ?? c)

  function row(e: typeof SEQ[number], options: { pending?: boolean; now?: boolean } = {}) {
    const li = document.createElement("li")
    const cls = "argCls" in e ? e.argCls : "str"
    if (options.pending) {
      li.className = "pending"
      li.innerHTML =
        `<i class="g">…</i>` +
        `<div><code>${esc(e.cmd)} <span class="${cls}">${esc(e.arg)}</span></code></div>` +
        `<time>${esc(e.ms)}</time>`
    } else {
      li.innerHTML =
        `<i class="${e.icon}">${e.glyph}</i>` +
        `<div><code>${esc(e.cmd)} <span class="${cls}">${esc(e.arg)}</span></code>${e.detail === "" ? "" : `<small>${esc(e.detail)}</small>`}</div>` +
        `<time>${options.now ? "now" : e.ms}</time>`
    }
    return li
  }

  const pressTimers = new Set<ReturnType<typeof setTimeout>>()
  function press(el: HTMLElement | null) {
    if (!el) return
    el.classList.add("pressed")
    const timer = setTimeout(() => {
      el.classList.remove("pressed")
      pressTimers.delete(timer)
    }, 220)
    pressTimers.add(timer)
  }

  let cursor = 4
  const done: Array<typeof SEQ[number]> = [...SEQ.slice(0, 4)]

  function tick() {
    const e = SEQ[cursor % SEQ.length]!
    if ("act" in e && e.act === "pay") press(pay)

    done.push(e)
    if (done.length > 4) done.shift()
    cursor += 1

    if (log) {
      log.replaceChildren(
        ...done.map((d, i) => row(d, { now: i === done.length - 1 })),
        row(SEQ[cursor % SEQ.length]!, { pending: true }),
      )
    }

    const latency = 36 + Math.round(Math.random() * 14)
    if (latencyEl) latencyEl.textContent = `${latency} ms`
    if (stats) stats.textContent = `${latency} ms · H.264 · tunnel via 5G`
  }

  if (!reduceMotion && log) {
    let interval: ReturnType<typeof setInterval> | undefined
    let inView = false
    const sync = () => {
      if (!root.isConnected) {
        if (interval !== undefined) clearInterval(interval)
        interval = undefined
        observer?.disconnect()
        return
      }
      const run = inView && !document.hidden && root.isConnected
      if (run && interval === undefined) interval = setInterval(tick, 1900)
      if (!run && interval !== undefined) {
        clearInterval(interval)
        interval = undefined
      }
    }
    const win = root.querySelector(".window")
    const observer = typeof IntersectionObserver === "function" && win
      ? new IntersectionObserver(([entry]) => {
        inView = entry?.isIntersecting ?? false
        sync()
      }, { threshold: 0.15 })
      : null
    if (observer && win) observer.observe(win)
    const onVisibility = () => sync()
    document.addEventListener("visibilitychange", onVisibility)
    cleanups.push(() => {
      document.removeEventListener("visibilitychange", onVisibility)
      observer?.disconnect()
      if (interval !== undefined) clearInterval(interval)
      for (const timer of pressTimers) clearTimeout(timer)
    })
  }

  return () => {
    for (const cleanup of cleanups) cleanup()
  }
}
