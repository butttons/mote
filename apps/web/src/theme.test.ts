// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import {
  applyTheme,
  getThemePreference,
  initThemeListener,
  resolveTheme,
  setThemePreference,
  THEME_CHANGE_EVENT,
  THEME_STORAGE_KEY,
  type ThemeChangeDetail,
  toggleResolvedTheme
} from "./theme.ts"

const mockMatchMedia = (prefersLight: boolean) => {
  const listeners = new Set<() => void>()
  let matches = prefersLight

  const mq = {
    get matches() {
      return matches
    },
    media: "(prefers-color-scheme: light)",
    onchange: null,
    addEventListener: (_type: string, listener: () => void) => {
      listeners.add(listener)
    },
    removeEventListener: (_type: string, listener: () => void) => {
      listeners.delete(listener)
    },
    addListener: (listener: () => void) => {
      listeners.add(listener)
    },
    removeListener: (listener: () => void) => {
      listeners.delete(listener)
    },
    dispatchEvent: () => true
  }

  const spy = vi.spyOn(window, "matchMedia").mockImplementation(() => mq as unknown as MediaQueryList)

  return {
    setPrefersLight(next: boolean) {
      matches = next
      for (const listener of listeners) listener()
    },
    restore() {
      spy.mockRestore()
    }
  }
}

describe("theme engine", () => {
  let meta: HTMLMetaElement
  let media: ReturnType<typeof mockMatchMedia>

  beforeEach(() => {
    localStorage.clear()
    delete document.documentElement.dataset.theme
    document.head.innerHTML = ""
    meta = document.createElement("meta")
    meta.setAttribute("name", "theme-color")
    meta.setAttribute("content", "#0c0d0e")
    document.head.appendChild(meta)
    media = mockMatchMedia(false)
  })

  afterEach(() => {
    media.restore()
  })

  it("defaults to system when localStorage is empty or invalid", () => {
    expect(getThemePreference()).toBe("system")

    localStorage.setItem(THEME_STORAGE_KEY, "purple")
    expect(getThemePreference()).toBe("system")
  })

  it("resolves system preference against matchMedia", () => {
    media.setPrefersLight(true)
    expect(resolveTheme("system")).toBe("light")
    expect(resolveTheme()).toBe("light")

    media.setPrefersLight(false)
    expect(resolveTheme("system")).toBe("dark")
    expect(resolveTheme()).toBe("dark")
  })

  it("persists light, dark, and system preferences and updates meta theme-color", () => {
    expect(setThemePreference("light")).toBe("light")
    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBe("light")
    expect(document.documentElement.dataset.theme).toBe("light")
    expect(meta.getAttribute("content")).toBe("#ffffff")

    expect(setThemePreference("dark")).toBe("dark")
    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBe("dark")
    expect(document.documentElement.dataset.theme).toBe("dark")
    expect(meta.getAttribute("content")).toBe("#0c0d0e")

    media.setPrefersLight(true)
    expect(setThemePreference("system")).toBe("light")
    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBe("system")
    expect(document.documentElement.dataset.theme).toBe("light")
    expect(meta.getAttribute("content")).toBe("#ffffff")
  })

  it("flips the resolved theme via toggleResolvedTheme()", () => {
    media.setPrefersLight(false)
    expect(toggleResolvedTheme()).toBe("light")
    expect(getThemePreference()).toBe("light")
    expect(document.documentElement.dataset.theme).toBe("light")
    expect(meta.getAttribute("content")).toBe("#ffffff")

    expect(toggleResolvedTheme()).toBe("dark")
    expect(getThemePreference()).toBe("dark")
    expect(document.documentElement.dataset.theme).toBe("dark")
    expect(meta.getAttribute("content")).toBe("#0c0d0e")
  })

  it("dispatches mote-theme-change and reacts to OS and storage events", () => {
    const events: Array<ThemeChangeDetail> = []
    const onThemeChange = (event: Event) => {
      events.push((event as CustomEvent<ThemeChangeDetail>).detail)
    }
    window.addEventListener(THEME_CHANGE_EVENT, onThemeChange)

    const cleanup = initThemeListener()
    try {
      expect(events.at(-1)).toEqual({ preference: "system", resolved: "dark" })

      media.setPrefersLight(true)
      expect(document.documentElement.dataset.theme).toBe("light")
      expect(meta.getAttribute("content")).toBe("#ffffff")
      expect(events.at(-1)).toEqual({ preference: "system", resolved: "light" })

      localStorage.setItem(THEME_STORAGE_KEY, "dark")
      window.dispatchEvent(new StorageEvent("storage", { key: THEME_STORAGE_KEY, newValue: "dark" }))
      expect(document.documentElement.dataset.theme).toBe("dark")
      expect(meta.getAttribute("content")).toBe("#0c0d0e")
      expect(events.at(-1)).toEqual({ preference: "dark", resolved: "dark" })

      // Explicit preference ignores OS changes
      media.setPrefersLight(true)
      expect(document.documentElement.dataset.theme).toBe("dark")
    } finally {
      cleanup()
      window.removeEventListener(THEME_CHANGE_EVENT, onThemeChange)
    }
  })

  it("applyTheme() applies explicit preference without modifying localStorage", () => {
    applyTheme("light")
    expect(document.documentElement.dataset.theme).toBe("light")
    expect(meta.getAttribute("content")).toBe("#ffffff")
    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBeNull()
  })
})
