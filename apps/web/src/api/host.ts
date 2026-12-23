/**
 * Host connections for the mote viewer. A localhost/127.0.0.1 origin can use
 * the same-origin daemon as a zero-config host (`name: "Localhost"`, `url: ""`);
 * remote origins have no implicit host. Remote hosts
 * (`{ name, url, token }`) live in `localStorage`.
 */
import { getClientId, getClientLabel } from "./clientIdentity.ts"
import type { HostConnection } from "../domain.ts"

export const HOSTS_STORAGE_KEY = "mote.hosts"
export const ACTIVE_HOST_STORAGE_KEY = "mote.active-host"

export const LOCALHOST_HOST: HostConnection = { name: "Localhost", url: "", token: "" }
/** One-click preset for reaching a daemon on the default localhost port. */
export const LOCALHOST_PRESET_URL = "http://localhost:6080"

/** Same-origin access is only valid when the viewer is served by a local daemon. */
export const isLocalOrigin = (): boolean => {
  try {
    if (typeof window === "undefined") return false
    const hostname = window.location.hostname
    return hostname === "localhost" || hostname === "127.0.0.1"
  } catch {
    return false
  }
}

export const sameOriginHost = (): HostConnection | null => isLocalOrigin() ? LOCALHOST_HOST : null

const storage = (): Storage | undefined => {
  try {
    return typeof localStorage === "undefined" ? undefined : localStorage
  } catch {
    return undefined
  }
}

const readStorage = (key: string): string | null => {
  try {
    return storage()?.getItem(key) ?? null
  } catch {
    return null
  }
}

const writeStorage = (key: string, value: string | null): void => {
  try {
    const store = storage()
    if (store === undefined) return
    if (value === null) store.removeItem(key)
    else store.setItem(key, value)
  } catch {
    // Storage can be unavailable (private mode, quota); keep the same-origin host.
  }
}

/** Trims whitespace and trailing slashes; adds a scheme when omitted; canonicalizes scheme/hostname case and default ports. */
export const normalizeHostUrl = (raw: string): string => {
  let value = raw.trim().replace(/\/+$/, "")
  if (value === "") return ""
  if (!/^[a-z][a-z0-9+.-]*:\/\//i.test(value)) {
    value = /^(localhost|127\.|0\.0\.0\.0|\[::1\]|10\.|192\.168\.)/i.test(value)
      ? `http://${value}`
      : `https://${value}`
  }
  try {
    const parsed = new URL(value)
    if (parsed.protocol === "http:" || parsed.protocol === "https:") {
      return parsed.toString().replace(/\/+$/, "")
    }
  } catch {
    // Keep the raw normalized string for invalid URLs so callers can reject it.
  }
  return value
}

export const isValidHostUrl = (raw: string): boolean => {
  const normalized = normalizeHostUrl(raw)
  if (normalized === "") return false
  try {
    const url = new URL(normalized)
    return (url.protocol === "http:" || url.protocol === "https:") && url.hostname.length > 0
  } catch {
    return false
  }
}

const hostNameFromUrl = (url: string): string => {
  try {
    return new URL(url).host
  } catch {
    return url
  }
}

const parseRemoteHosts = (raw: string | null): HostConnection[] => {
  if (raw === null) return []
  let parsed: unknown
  try {
    parsed = JSON.parse(raw)
  } catch {
    return []
  }
  if (!Array.isArray(parsed)) return []
  const seen = new Set<string>()
  const hosts: HostConnection[] = []
  for (const entry of parsed) {
    if (typeof entry !== "object" || entry === null) continue
    const record = entry as { name?: unknown; url?: unknown; token?: unknown }
    if (typeof record.url !== "string") continue
    const url = normalizeHostUrl(record.url)
    if (!isValidHostUrl(url) || seen.has(url)) continue
    seen.add(url)
    const name = typeof record.name === "string" && record.name.trim() !== ""
      ? record.name.trim()
      : hostNameFromUrl(url)
    const token = typeof record.token === "string" ? record.token : ""
    hosts.push({ name, url, token })
  }
  return hosts
}

export const listRemoteHosts = (): HostConnection[] => parseRemoteHosts(readStorage(HOSTS_STORAGE_KEY))

/** Localhost same-origin first (only on local origins), then saved remote hosts. */
export const listHosts = (): HostConnection[] => {
  const local = sameOriginHost()
  return local === null ? listRemoteHosts() : [local, ...listRemoteHosts()]
}

export const saveRemoteHost = (host: HostConnection): HostConnection[] => {
  const url = normalizeHostUrl(host.url)
  if (!isValidHostUrl(url)) return listRemoteHosts()
  const next: HostConnection = {
    name: host.name.trim() === "" ? hostNameFromUrl(url) : host.name.trim(),
    url,
    token: host.token
  }
  const hosts = listRemoteHosts()
  const index = hosts.findIndex((existing) => existing.url === url)
  const updated = index === -1
    ? [...hosts, next]
    : hosts.map((existing, i) => (i === index ? next : existing))
  writeStorage(HOSTS_STORAGE_KEY, JSON.stringify(updated))
  return updated
}

export const removeRemoteHost = (url: string): HostConnection[] => {
  const target = normalizeHostUrl(url)
  const updated = listRemoteHosts().filter((host) => host.url !== target)
  writeStorage(HOSTS_STORAGE_KEY, JSON.stringify(updated))
  const activeUrl = readStorage(ACTIVE_HOST_STORAGE_KEY)
  if (activeUrl !== null && activeUrl !== "" && normalizeHostUrl(activeUrl) === target) {
    writeStorage(ACTIVE_HOST_STORAGE_KEY, null)
  }
  return updated
}

/** Rename a saved remote host's local nickname without changing its URL or token. */
export const renameRemoteHost = (url: string, name: string): HostConnection[] => {
  const target = normalizeHostUrl(url)
  const hosts = listRemoteHosts()
  const next = hosts.map((host) =>
    host.url === target
      ? { ...host, name: name.trim() === "" ? hostNameFromUrl(host.url) : name.trim() }
      : host
  )
  writeStorage(HOSTS_STORAGE_KEY, JSON.stringify(next))
  return next
}

export const getActiveHost = (): HostConnection | null => {
  const hosts = listRemoteHosts()
  const fallback = sameOriginHost() ?? hosts[0] ?? null
  const activeUrl = readStorage(ACTIVE_HOST_STORAGE_KEY)
  if (activeUrl === null || activeUrl === "") return fallback
  const normalized = normalizeHostUrl(activeUrl)
  return hosts.find((host) => host.url === normalized) ?? fallback
}

export const setActiveHost = (host: HostConnection | null): void => {
  if (host === null || host.url === "") {
    writeStorage(ACTIVE_HOST_STORAGE_KEY, null)
    return
  }
  const normalized = normalizeHostUrl(host.url)
  const exists = listRemoteHosts().some((existing) => existing.url === normalized)
  writeStorage(ACTIVE_HOST_STORAGE_KEY, exists ? normalized : null)
}

/** Prefixes `/api/*` with the remote host origin; same-origin stays relative. */
export const apiUrl = (host: HostConnection, path: string): string => {
  if (path.startsWith("http://") || path.startsWith("https://")) return path
  const normalizedPath = path.startsWith("/") ? path : `/${path}`
  return host.url === "" ? normalizedPath : `${host.url.replace(/\/+$/, "")}${normalizedPath}`
}

export const authHeaders = (host: HostConnection): Record<string, string> =>
  host.token === "" ? {} : { Authorization: `Bearer ${host.token}` }

const appendQueryParam = (url: string, key: string, value: string): string => {
  const hashIndex = url.indexOf("#")
  const base = hashIndex === -1 ? url : url.slice(0, hashIndex)
  const hash = hashIndex === -1 ? "" : url.slice(hashIndex)
  const separator = base.includes("?") ? "&" : "?"
  return `${base}${separator}${encodeURIComponent(key)}=${encodeURIComponent(value)}${hash}`
}

/** Stream and artifact URLs for `<img src>` / `<video src>`; carries `?token=` when configured. */
export const mediaUrl = (host: HostConnection, rawUrl: string): string => {
  const url = apiUrl(host, rawUrl)
  return host.token === "" ? url : appendQueryParam(url, "token", host.token)
}
/** Fast preview URL for screenshot artifacts (`?thumb=1`) while links keep the full-resolution URL. */
export const artifactThumbnailUrl = (host: HostConnection, rawUrl: string): string =>
  appendQueryParam(mediaUrl(host, rawUrl), "thumb", "1")

/** `GET /api/sessions/:id/thumbnail` for session card previews. */
export const sessionThumbnailUrl = (host: HostConnection, sessionId: string): string =>
  mediaUrl(host, `/api/sessions/${encodeURIComponent(sessionId)}/thumbnail`)

/** `GET /api/recordings/:id/video` for recorded session playback and download. */
export const recordingVideoUrl = (host: HostConnection, recordingId: string): string =>
  mediaUrl(host, `/api/recordings/${encodeURIComponent(recordingId)}/video`)

/** `GET /api/recordings/:id/thumbnail` for recordings gallery cards. */
export const recordingThumbnailUrl = (host: HostConnection, recordingId: string): string =>
  mediaUrl(host, `/api/recordings/${encodeURIComponent(recordingId)}/thumbnail`)

/** `/api/ws` as `ws(s)://<host>/api/ws?token=<token>`. */
export const wsUrl = (
  host: HostConnection,
  currentHref: string = typeof window === "undefined" ? "http://localhost/" : window.location.href
): string => {
  const raw = host.url === ""
    ? new URL("/api/ws", currentHref).toString()
    : `${host.url.replace(/\/+$/, "")}/api/ws`
  const url = new URL(raw)
  url.protocol = url.protocol === "https:" ? "wss:" : "ws:"
  if (host.token !== "") url.searchParams.set("token", host.token)
  return url.toString()
}

/** `/api/sessions/:id/video` as `ws(s)://<host>/api/sessions/:id/video?token=<token>&clientId=&clientLabel=`. */
export const videoWsUrl = (
  host: HostConnection,
  sessionId: string,
  currentHref: string = typeof window === "undefined" ? "http://localhost/" : window.location.href
): string => {
  const path = `/api/sessions/${encodeURIComponent(sessionId)}/video`
  const raw = host.url === ""
    ? new URL(path, currentHref).toString()
    : `${host.url.replace(/\/+$/, "")}${path}`
  const url = new URL(raw)
  url.protocol = url.protocol === "https:" ? "wss:" : "ws:"
  if (host.token !== "") url.searchParams.set("token", host.token)
  // Viewer identity: tags this browser's input in activity and lets it skip replaying its own gestures.
  url.searchParams.set("clientId", getClientId())
  url.searchParams.set("clientLabel", getClientLabel())
  return url.toString()
}

/** `/api/sessions/:id/logs` as `ws(s)://<host>/api/sessions/:id/logs?token=<token>`. */
export const logsWsUrl = (
  host: HostConnection,
  sessionId: string,
  currentHref: string = typeof window === "undefined" ? "http://localhost/" : window.location.href
): string => {
  const path = `/api/sessions/${encodeURIComponent(sessionId)}/logs`
  const raw = host.url === ""
    ? new URL(path, currentHref).toString()
    : `${host.url.replace(/\/+$/, "")}${path}`
  const url = new URL(raw)
  url.protocol = url.protocol === "https:" ? "wss:" : "ws:"
  if (host.token !== "") url.searchParams.set("token", host.token)
  return url.toString()
}

/** Current same-origin address, for display in the host switcher. */
export const sameOriginLabel = (): string => {
  try {
    return typeof window === "undefined" ? "same-origin" : window.location.host
  } catch {
    return "same-origin"
  }
}

const LOOPBACK_DOMAIN = /^(localhost|127\.0\.0\.1|\[::1\])(?::(\d+))?$/i
const DEFAULT_DAEMON_PORT = "6080"

/** The URL segment that names a host: `localhost` for the same-origin daemon and for a local daemon on the default port, else `host[:port]`. */
export const hostDomain = (host: HostConnection | null): string => {
  if (host === null) return "localhost"
  if (host.url === "") {
    try {
      return typeof window === "undefined" ? "localhost" : window.location.hostname
    } catch {
      return "localhost"
    }
  }
  const domain = hostNameFromUrl(host.url)
  const loopback = LOOPBACK_DOMAIN.exec(domain)
  return loopback !== null && (loopback[2] === undefined || loopback[2] === DEFAULT_DAEMON_PORT)
    ? loopback[1]!.toLowerCase()
    : domain
}

/**
 * Finds the connection a `/app/:domain/...` URL refers to: same-origin daemon, a saved host, or any
 * local daemon (`localhost[:port]`), which needs no token because the daemon trusts local requests.
 */
export const resolveHostByDomain = (domain: string): HostConnection | null => {
  const exact = listHosts().find((host) => hostDomain(host) === domain)
  if (exact !== undefined) return exact
  // The daemon's own viewer also answers to `host:port` (what `mote lease` prints in `viewUrl`).
  const local = sameOriginHost()
  if (local !== null && typeof window !== "undefined" && window.location.host === domain) return local
  const loopback = LOOPBACK_DOMAIN.exec(domain)
  if (loopback === null || local !== null) return null
  return { name: domain, url: `http://${loopback[1]!.toLowerCase()}:${loopback[2] ?? DEFAULT_DAEMON_PORT}`, token: "" }
}

/** The `:domain` segment for the active host, for building links. */
export const activeDomain = (): string => hostDomain(getActiveHost())

/** Makes the host named by a `/app/:domain/...` path active (saving a local daemon on first use). Returns it, or null when unknown. */
export const activateDomain = (domain: string): HostConnection | null => {
  const host = resolveHostByDomain(domain)
  if (host === null) return null
  if (host.url !== "" && !listRemoteHosts().some((existing) => existing.url === normalizeHostUrl(host.url))) {
    saveRemoteHost(host)
  }
  setActiveHost(host)
  return host
}
