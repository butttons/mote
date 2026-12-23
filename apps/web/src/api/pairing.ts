/**
 * Pairing deep links. A pairing URL puts `#pair=<base64url(JSON)>` in the
 * fragment, so the bearer token never reaches a server or access log.
 */
import {
  isValidHostUrl,
  normalizeHostUrl,
  saveRemoteHost,
  setActiveHost
} from "./host.ts"
import type { HostConnection } from "../domain.ts"

export const PAIR_HASH_PREFIX = "#pair="

export interface PairingPayload {
  url: string
  token?: string
  name?: string
}

const encodeBase64UrlUtf8 = (value: string): string => {
  const bytes = new TextEncoder().encode(value)
  let binary = ""
  for (const byte of bytes) binary += String.fromCharCode(byte)
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "")
}

const decodeBase64UrlUtf8 = (value: string): string | null => {
  try {
    const normalized = value.replace(/-/g, "+").replace(/_/g, "/")
    const padded = normalized + "=".repeat((4 - (normalized.length % 4)) % 4)
    const binary = atob(padded)
    const bytes = Uint8Array.from(binary, (char) => char.charCodeAt(0))
    return new TextDecoder().decode(bytes)
  } catch {
    return null
  }
}

export const encodePairingPayload = (payload: PairingPayload): string =>
  encodeBase64UrlUtf8(JSON.stringify(payload))

export const decodePairingPayload = (encoded: string): PairingPayload | null => {
  const json = decodeBase64UrlUtf8(encoded)
  if (json === null) return null
  let parsed: unknown
  try {
    parsed = JSON.parse(json)
  } catch {
    return null
  }
  if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) return null
  const record = parsed as { url?: unknown; token?: unknown; name?: unknown }
  if (typeof record.url !== "string" || record.url.trim() === "") return null
  const payload: PairingPayload = { url: record.url }
  if (typeof record.token === "string") payload.token = record.token
  if (typeof record.name === "string") payload.name = record.name
  return payload
}

export const parsePairingHash = (hash: string): PairingPayload | null => {
  if (!hash.startsWith(PAIR_HASH_PREFIX)) return null
  const raw = hash.slice(PAIR_HASH_PREFIX.length)
  if (raw === "") return null
  return decodePairingPayload(raw)
}

export const VIEW_PATH = "/app"

export const buildPairingLink = (origin: string, payload: PairingPayload): string => {
  const trimmed = origin.trim().replace(/\/+$/, "")
  const base = trimmed.endsWith(VIEW_PATH) ? trimmed : `${trimmed}${VIEW_PATH}`
  return `${base}${PAIR_HASH_PREFIX}${encodePairingPayload(payload)}`
}

export const pairingLinkForHost = (host: HostConnection, origin: string): string => {
  const payload: PairingPayload = { url: host.url }
  if (host.token !== "") payload.token = host.token
  if (host.name !== "") payload.name = host.name
  return buildPairingLink(origin, payload)
}

export const currentOrigin = (): string => {
  try {
    return typeof window === "undefined" ? "http://localhost" : window.location.origin
  } catch {
    return "http://localhost"
  }
}

export interface PairingLocation {
  readonly hash: string
  readonly pathname: string
  readonly search: string
}

export interface PairingHistory {
  replaceState(data: unknown, unused: string, url?: string | URL | null): void
}

export interface ApplyPairingOptions {
  readonly location?: PairingLocation
  readonly history?: PairingHistory
}

let pairedFromHash = false

/** True if this page load consumed a valid `#pair=` hash to connect a host. */
export const didPairFromHash = (): boolean => pairedFromHash

/**
 * Decode `#pair=...` on boot, persist the host, make it active, and strip the
 * hash immediately so the token never sits in the URL bar or history.
 */
export const applyPairingHash = (options: ApplyPairingOptions = {}): HostConnection | null => {
  const location =
    options.location ??
    (typeof window === "undefined"
      ? undefined
      : { hash: window.location.hash, pathname: window.location.pathname, search: window.location.search })
  if (location === undefined) return null
  if (!location.hash.startsWith(PAIR_HASH_PREFIX)) return null

  const payload = parsePairingHash(location.hash)
  const history = options.history ?? (typeof window === "undefined" ? undefined : window.history)
  try {
    history?.replaceState(null, "", `${location.pathname}${location.search}`)
  } catch {
    // The payload was still consumed even if history is unavailable.
  }
  if (payload === null) return null

  const url = normalizeHostUrl(payload.url)
  if (!isValidHostUrl(url)) return null
  try {
    const parsed = new URL(url)
    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") return null
  } catch {
    return null
  }

  const token = payload.token ?? ""
  const name = payload.name?.trim() ?? ""
  const hosts = saveRemoteHost({ name, url, token })
  const saved = hosts.find((host) => host.url === url) ?? { name: name === "" ? url : name, url, token }
  setActiveHost(saved)
  pairedFromHash = true
  return saved
}
