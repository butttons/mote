/**
 * SPA deploy detection: compares the bundle's injected build id against the
 * `version.json` emitted next to it on each build.
 */

declare const __MOTE_BUILD_ID__: string | undefined

export const CURRENT_BUILD_ID: string = typeof __MOTE_BUILD_ID__ === "string" ? __MOTE_BUILD_ID__ : "dev"

export interface VersionManifest {
  readonly version: string
  readonly buildId: string
}

export const versionManifestUrl = (now: number = Date.now()): string => `/version.json?t=${now}`

export const parseVersionManifest = (value: unknown): VersionManifest | null => {
  if (typeof value !== "object" || value === null) return null
  const record = value as { readonly version?: unknown; readonly buildId?: unknown }
  if (typeof record.version !== "string") return null
  if (typeof record.buildId !== "string" || record.buildId.length === 0) return null
  return { version: record.version, buildId: record.buildId }
}

export const fetchVersionManifest = async (
  fetchImpl: typeof fetch = globalThis.fetch,
  now: () => number = Date.now
): Promise<VersionManifest | null> => {
  try {
    const response = await fetchImpl(versionManifestUrl(now()), { cache: "no-store" })
    if (!response.ok) return null
    return parseVersionManifest(await response.json())
  } catch {
    return null
  }
}

export const isUpdateAvailable = (
  remoteBuildId: string | null,
  currentBuildId: string = CURRENT_BUILD_ID
): boolean =>
  remoteBuildId !== null && remoteBuildId.length > 0 && remoteBuildId !== currentBuildId
