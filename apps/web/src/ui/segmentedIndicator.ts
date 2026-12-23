/**
 * Sliding pill indicator for `.segmented` and `.playback-menu-segmented` groups.
 *
 * Drives a CSS `::before` pseudo-element using `--seg-pill-x` and `--seg-pill-w`
 * custom properties so zero extra DOM nodes are inserted inside Effect UI trees.
 * First measurement positions the pill without transitioning; subsequent active
 * segment changes glide smoothly with `transform` + `width` (respecting
 * `prefers-reduced-motion` in CSS).
 */
const CONTAINER_SELECTOR = ".segmented, .playback-menu-segmented"
const ACTIVE_ITEM_SELECTOR =
  ".segment.is-active, .segment[aria-selected='true'], .segment[aria-pressed='true'], .segment[data-active], button.is-active, [aria-selected='true'], [aria-pressed='true']"

const isSegmentedContainer = (node: Node): node is HTMLElement =>
  node instanceof HTMLElement && node.matches(CONTAINER_SELECTOR)

export const findActiveSegment = (container: HTMLElement): HTMLElement | null => {
  for (const child of Array.from(container.children)) {
    if (!(child instanceof HTMLElement)) continue
    if (
      child.classList.contains("is-active") ||
      child.getAttribute("aria-selected") === "true" ||
      child.getAttribute("aria-pressed") === "true" ||
      child.hasAttribute("data-active")
    ) {
      return child
    }
  }
  return container.querySelector<HTMLElement>(ACTIVE_ITEM_SELECTOR)
}

export const updateSegmentedIndicator = (container: HTMLElement, animate: boolean): void => {
  const active = findActiveSegment(container)
  if (active === null || active.offsetWidth === 0) {
    container.removeAttribute("data-seg-ready")
    container.removeAttribute("data-seg-animate")
    return
  }
  const containerRect = container.getBoundingClientRect()
  const activeRect = active.getBoundingClientRect()
  if (containerRect.width === 0 || activeRect.width === 0) return

  const x = activeRect.left - containerRect.left - container.clientLeft
  const y = activeRect.top - containerRect.top - container.clientTop
  const w = activeRect.width
  const h = activeRect.height

  const wasReady = container.getAttribute("data-seg-ready") === "true"
  if (!animate || !wasReady) {
    container.removeAttribute("data-seg-animate")
  } else {
    container.setAttribute("data-seg-animate", "true")
  }

  container.style.setProperty("--seg-pill-x", `${x}px`)
  container.style.setProperty("--seg-pill-y", `${y}px`)
  container.style.setProperty("--seg-pill-w", `${w}px`)
  container.style.setProperty("--seg-pill-h", `${h}px`)

  if (!wasReady) {
    container.setAttribute("data-seg-ready", "true")
    // Promote to animated state on the next frame so the initial paint never slides in from (0,0).
    requestAnimationFrame(() => {
      if (container.getAttribute("data-seg-ready") === "true") {
        container.setAttribute("data-seg-animate", "true")
      }
    })
  }
}

export const installSegmentedIndicators = (root: ParentNode = document.body): (() => void) => {
  if (typeof window === "undefined" || typeof MutationObserver === "undefined") {
    return () => undefined
  }
  const tracked = new Set<HTMLElement>()
  let rafId = 0
  const pendingAnimate = new Set<HTMLElement>()
  const pendingMeasure = new Set<HTMLElement>()

  const resizeObserver = typeof ResizeObserver === "undefined"
    ? null
    : new ResizeObserver((entries) => {
      for (const entry of entries) {
        if (entry.target instanceof HTMLElement) {
          schedule(entry.target, false)
        }
      }
    })

  const flush = () => {
    rafId = 0
    for (const el of pendingMeasure) {
      if (!pendingAnimate.has(el) && el.isConnected) updateSegmentedIndicator(el, false)
    }
    for (const el of pendingAnimate) {
      if (el.isConnected) updateSegmentedIndicator(el, true)
    }
    pendingMeasure.clear()
    pendingAnimate.clear()
  }

  const schedule = (container: HTMLElement, animate: boolean) => {
    if (!container.isConnected) return
    if (animate) pendingAnimate.add(container)
    else pendingMeasure.add(container)
    if (rafId === 0) rafId = requestAnimationFrame(flush)
  }

  const track = (container: HTMLElement) => {
    if (tracked.has(container)) return
    tracked.add(container)
    resizeObserver?.observe(container)
    schedule(container, false)
  }

  const scan = (node: Node) => {
    if (isSegmentedContainer(node)) track(node)
    if (node instanceof Element || node instanceof DocumentFragment || node instanceof Document) {
      for (const el of node.querySelectorAll<HTMLElement>(CONTAINER_SELECTOR)) {
        track(el)
      }
    }
  }

  const prune = () => {
    for (const el of tracked) {
      if (!el.isConnected) {
        resizeObserver?.unobserve(el)
        tracked.delete(el)
      }
    }
  }

  scan(root)

  const mutationObserver = new MutationObserver((mutations) => {
    let sawRemoval = false
    for (const m of mutations) {
      if (m.type === "attributes") {
        const target = m.target
        if (target instanceof HTMLElement) {
          const container = target.closest<HTMLElement>(CONTAINER_SELECTOR)
          if (container !== null) {
            track(container)
            schedule(container, true)
          }
        }
      } else if (m.type === "childList") {
        if (m.addedNodes.length > 0) {
          for (const node of m.addedNodes) scan(node)
        }
        if (m.removedNodes.length > 0) sawRemoval = true
        if (m.target instanceof HTMLElement) {
          const container = m.target.closest<HTMLElement>(CONTAINER_SELECTOR)
          if (container !== null) schedule(container, true)
        }
      }
    }
    if (sawRemoval) prune()
  })

  mutationObserver.observe(root, {
    subtree: true,
    childList: true,
    attributes: true,
    attributeFilter: ["class", "aria-selected", "aria-pressed", "data-active"]
  })

  const onResize = () => {
    for (const el of tracked) schedule(el, false)
  }
  window.addEventListener("resize", onResize)

  return () => {
    if (rafId !== 0) cancelAnimationFrame(rafId)
    mutationObserver.disconnect()
    resizeObserver?.disconnect()
    window.removeEventListener("resize", onResize)
    tracked.clear()
  }
}
