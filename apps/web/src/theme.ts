/**
 * Theme engine for mote (`apps/web`).
 *
 * Preferences: "system" | "light" | "dark", persisted in localStorage under
 * `mote.theme`. Defaults to "system" when missing or invalid.
 *
 * Applies the resolved theme to `<html data-theme="light|dark">` and updates
 * `<meta name="theme-color">`, dispatching a `mote-theme-change` CustomEvent on
 * `window` so UI controls stay in sync across navbar, Settings, landing page,
 * OS preference changes, and other browser tabs.
 */

export type ThemePreference = "system" | "light" | "dark"
export type ResolvedTheme = "light" | "dark"

export const THEME_STORAGE_KEY = "mote.theme"
export const THEME_CHANGE_EVENT = "mote-theme-change"

export interface ThemeChangeDetail {
  readonly preference: ThemePreference
  readonly resolved: ResolvedTheme
}

const LIGHT_MEDIA_QUERY = "(prefers-color-scheme: light)"
const THEME_COLORS: Record<ResolvedTheme, string> = {
  light: "#ffffff",
  dark: "#0c0d0e"
}

const isThemePreference = (value: unknown): value is ThemePreference =>
  value === "system" || value === "light" || value === "dark"

const getSystemTheme = (): ResolvedTheme => {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
    return "dark"
  }
  return window.matchMedia(LIGHT_MEDIA_QUERY).matches ? "light" : "dark"
}

const updateThemeColorMeta = (resolved: ResolvedTheme): void => {
  if (typeof document === "undefined") return
  const color = THEME_COLORS[resolved]
  const meta = document.querySelector<HTMLMetaElement>('meta[name="theme-color"]')
  if (meta !== null) {
    meta.setAttribute("content", color)
    meta.content = color
  }
}

const dispatchThemeChange = (preference: ThemePreference, resolved: ResolvedTheme): void => {
  if (typeof window === "undefined" || typeof window.dispatchEvent !== "function") return
  window.dispatchEvent(
    new CustomEvent<ThemeChangeDetail>(THEME_CHANGE_EVENT, {
      detail: { preference, resolved }
    })
  )
}

/** Read the stored theme preference, falling back to `"system"` if missing or invalid. */
export const getThemePreference = (): ThemePreference => {
  try {
    if (typeof localStorage === "undefined") return "system"
    const raw = localStorage.getItem(THEME_STORAGE_KEY)
    return isThemePreference(raw) ? raw : "system"
  } catch {
    return "system"
  }
}

/** Resolve a preference (or the current stored preference) to `"light"` or `"dark"`. */
export const resolveTheme = (pref?: ThemePreference): ResolvedTheme => {
  const effective = pref ?? getThemePreference()
  if (effective === "light" || effective === "dark") return effective
  return getSystemTheme()
}

/** Apply a preference (or the current stored preference) to the DOM and notify listeners. */
export const applyTheme = (pref?: ThemePreference): ResolvedTheme => {
  const effective = pref ?? getThemePreference()
  const resolved = resolveTheme(effective)
  if (typeof document !== "undefined" && document.documentElement) {
    document.documentElement.dataset.theme = resolved
  }
  updateThemeColorMeta(resolved)
  dispatchThemeChange(effective, resolved)
  return resolved
}

/** Persist a theme preference, apply it to the DOM, and return the resolved theme. */
export const setThemePreference = (pref: ThemePreference): ResolvedTheme => {
  const normalized: ThemePreference = isThemePreference(pref) ? pref : "system"
  try {
    if (typeof localStorage !== "undefined") {
      localStorage.setItem(THEME_STORAGE_KEY, normalized)
    }
  } catch {
    // Ignore storage quota/privacy mode failures; still apply to DOM.
  }
  return applyTheme(normalized)
}

/** Flip the currently resolved theme: dark -> light, light -> dark. */
export const toggleResolvedTheme = (): ResolvedTheme => {
  const current = resolveTheme()
  return setThemePreference(current === "dark" ? "light" : "dark")
}

/**
 * Subscribe to OS color-scheme changes (applied when preference is `"system"`)
 * and cross-tab `storage` events. Returns a cleanup function.
 */
export const initThemeListener = (): (() => void) => {
  if (typeof window === "undefined") return () => {}

  const cleanups: Array<() => void> = []

  if (typeof window.matchMedia === "function") {
    const mq = window.matchMedia(LIGHT_MEDIA_QUERY)
    const onMediaChange = () => {
      if (getThemePreference() === "system") {
        applyTheme("system")
      }
    }
    if (typeof mq.addEventListener === "function") {
      mq.addEventListener("change", onMediaChange)
      cleanups.push(() => mq.removeEventListener("change", onMediaChange))
    } else if (typeof mq.addListener === "function") {
      mq.addListener(onMediaChange)
      cleanups.push(() => mq.removeListener(onMediaChange))
    }
  }

  const onStorage = (event: StorageEvent) => {
    if (event.key === THEME_STORAGE_KEY || event.key === null) {
      applyTheme()
    }
  }
  window.addEventListener("storage", onStorage)
  cleanups.push(() => window.removeEventListener("storage", onStorage))

  applyTheme()

  return () => {
    for (const cleanup of cleanups) cleanup()
  }
}
