/**
 * Per-browser identity for live sessions: a stable random client id plus a
 * user-editable label ("Settings › This browser"). Sent with viewer input so
 * activity shows who did what when several people share a session.
 */
const CLIENT_ID_KEY = "mote.client-id"
const CLIENT_LABEL_KEY = "mote.client-label"

const randomId = (): string =>
  typeof crypto !== "undefined" && typeof crypto.randomUUID === "function"
    ? crypto.randomUUID().replace(/-/g, "").slice(0, 12)
    : Math.random().toString(36).slice(2, 14)

/** Stable id for this browser (created on first use). */
export const getClientId = (): string => {
  try {
    const existing = localStorage.getItem(CLIENT_ID_KEY)
    if (existing !== null && existing !== "") return existing
    const id = randomId()
    localStorage.setItem(CLIENT_ID_KEY, id)
    return id
  } catch {
    return "anonymous"
  }
}

/** Label shown in activity when no name was set. */
export const defaultClientLabel = (): string => detectClientLabel() ?? `Browser ${getClientId().slice(0, 4)}`

/** "iOS · Safari", "macOS · Chrome", … from the user agent; null when nothing is recognisable. */
export const detectClientLabel = (
  ua: string = typeof navigator === "undefined" ? "" : navigator.userAgent,
  touchPoints: number = typeof navigator === "undefined" ? 0 : navigator.maxTouchPoints ?? 0
): string | null => {
  const os = /iPhone|iPad|iPod/.test(ua) || (/Macintosh/.test(ua) && touchPoints > 1)
    ? "iOS"
    : /Android/.test(ua)
    ? "Android"
    : /CrOS/.test(ua)
    ? "ChromeOS"
    : /Macintosh|Mac OS X/.test(ua)
    ? "macOS"
    : /Windows/.test(ua)
    ? "Windows"
    : /Linux|X11/.test(ua)
    ? "Linux"
    : null
  const browser = /Edg(e|A|iOS)?\//.test(ua)
    ? "Edge"
    : /OPR\/|Opera/.test(ua)
    ? "Opera"
    : /Firefox\/|FxiOS/.test(ua)
    ? "Firefox"
    : /Chrome\/|CriOS/.test(ua)
    ? "Chrome"
    : /Safari\//.test(ua)
    ? "Safari"
    : null
  const parts = [os, browser].filter((part): part is string => part !== null)
  return parts.length === 0 ? null : parts.join(" · ")
}

/** The name this browser shows in session activity. */
export const getClientLabel = (): string => {
  try {
    const label = localStorage.getItem(CLIENT_LABEL_KEY)?.trim() ?? ""
    return label === "" ? defaultClientLabel() : label
  } catch {
    return defaultClientLabel()
  }
}

/** Stored label, or "" when unset (for the Settings input). */
export const getStoredClientLabel = (): string => {
  try {
    return localStorage.getItem(CLIENT_LABEL_KEY) ?? ""
  } catch {
    return ""
  }
}

export const setClientLabel = (label: string): void => {
  try {
    const trimmed = label.trim().slice(0, 40)
    if (trimmed === "") localStorage.removeItem(CLIENT_LABEL_KEY)
    else localStorage.setItem(CLIENT_LABEL_KEY, trimmed)
  } catch {
    // Storage blocked: the default label is used.
  }
}
