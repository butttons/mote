/**
 * Mote Cloud hosted replay helpers: public replay lookup (`GET /api/replays/:id`),
 * bearer-token replay upload (`POST /api/replays`), and local cloud config.
 *
 * The public replay viewer never needs a connected Mote host or host bearer
 * token — it only talks to the Mote Cloud origin.
 */
import { Effect, Schema } from "effect"
import { Command, Query } from "effect/ui"
import {
  ApiError,
  HostConnection,
  type Platform,
  RecordingDetail,
  RecordingMarker,
  RecordingMeta,
  Screenshot
} from "../domain.ts"
import { apiUrl, authHeaders, normalizeHostUrl } from "./host.ts"

export const CLOUD_URL_STORAGE_KEY = "mote_cloud_url"
export const CLOUD_TOKEN_STORAGE_KEY = "mote_cloud_token"

const safeReadStorage = (key: string): string | null => {
  try {
    return typeof localStorage === "undefined" ? null : localStorage.getItem(key)
  } catch {
    return null
  }
}

const safeWriteStorage = (key: string, value: string): void => {
  try {
    if (typeof localStorage === "undefined") return
    if (value === "") localStorage.removeItem(key)
    else localStorage.setItem(key, value)
  } catch {
    // Storage can be unavailable (private mode, quota).
  }
}

const envCloudUrl = (): string => {
  try {
    const value = import.meta.env.VITE_MOTE_CLOUD_URL
    return typeof value === "string" ? value.trim() : ""
  } catch {
    return ""
  }
}

/** This browser's Mote Cloud origin: `localStorage` → `VITE_MOTE_CLOUD_URL`; "" when none is configured. */
export const getCloudUrl = (): string => {
  const stored = safeReadStorage(CLOUD_URL_STORAGE_KEY)?.trim() ?? ""
  const raw = stored !== "" ? stored : envCloudUrl()
  return raw === "" ? "" : normalizeHostUrl(raw)
}

const isLocalHostname = (hostname: string): boolean => hostname === "localhost" || hostname === "127.0.0.1"

/**
 * Cloud origin for a `/r/:domain/:id` link. The domain is the cloud's host
 * (e.g. `cloud.mote.now`, or `localhost:8787` for local dev, served over http).
 * Returns null for anything that isn't a bare host[:port].
 */
export const cloudOriginFromDomain = (domain: string): string | null => {
  const raw = domain.trim().toLowerCase()
  if (!/^[a-z0-9.-]+(:\d{1,5})?$/.test(raw)) return null
  const hostname = raw.replace(/:\d+$/, "")
  return `${isLocalHostname(hostname) ? "http" : "https"}://${raw}`
}

/** The `:domain` segment of a share link for a cloud origin (its host, with port when non-default). */
export const cloudDomainOf = (cloudUrl: string): string => {
  try {
    return new URL(cloudUrl).host
  } catch {
    return ""
  }
}

/** Joins a cloud origin with an API path (keeping absolute URLs untouched). */
export const cloudApiUrl = (cloudUrl: string, path: string): string => {
  if (/^https?:\/\//i.test(path)) return path
  const base = normalizeHostUrl(cloudUrl).replace(/\/+$/, "")
  const normalizedPath = path.startsWith("/") ? path : `/${path}`
  return `${base}${normalizedPath}`
}

/** Raw `mote_cloud_url` value stored in this browser (empty when unset). */
export const getStoredCloudUrl = (): string => safeReadStorage(CLOUD_URL_STORAGE_KEY) ?? ""

/** Raw `mote_cloud_token` upload bearer token stored in this browser. */
export const getCloudToken = (): string => safeReadStorage(CLOUD_TOKEN_STORAGE_KEY)?.trim() ?? ""

export const setStoredCloudUrl = (value: string): void => safeWriteStorage(CLOUD_URL_STORAGE_KEY, value)

export const setStoredCloudToken = (value: string): void => safeWriteStorage(CLOUD_TOKEN_STORAGE_KEY, value)

/** True when both the cloud URL and upload token are configured in localStorage. */
export const isCloudShareConfigured = (): boolean =>
  getStoredCloudUrl().trim() !== "" && getCloudToken() !== ""

const CloudReplayRecording = Schema.Struct({
  id: Schema.String,
  name: Schema.String,
  platform: Schema.String,
  device: Schema.optional(Schema.NullOr(Schema.String)),
  agent: Schema.optional(Schema.NullOr(Schema.String)),
  durationSec: Schema.Number,
  markerCount: Schema.optional(Schema.Number),
  sessionId: Schema.optional(Schema.String),
  visibility: Schema.optional(Schema.String),
  createdAt: Schema.optional(Schema.String),
  recordedAt: Schema.optional(Schema.Union([Schema.String, Schema.Number])),
  expiresAt: Schema.optional(Schema.NullOr(Schema.String)),
  gitCommit: Schema.optional(Schema.String),
  gitBranch: Schema.optional(Schema.String),
  url: Schema.optional(Schema.String)
})

const CloudReplayResponse = Schema.Struct({
  recording: CloudReplayRecording,
  markers: Schema.Array(RecordingMarker),
  videoUrl: Schema.String,
  qualities: Schema.Array(Schema.String),
  thumbnailUrl: Schema.optional(Schema.NullOr(Schema.String)),
  artifacts: Schema.optional(Schema.Unknown)
})
type CloudReplayResponse = typeof CloudReplayResponse.Type

/** Normalized replay payload consumed by `RecordingPlayerPage`. */
export const CloudReplayData = Schema.Struct({
  recording: RecordingMeta,
  markers: Schema.Array(RecordingMarker),
  screenshots: Schema.Array(Screenshot),
  videoUrl: Schema.String,
  qualities: Schema.Array(Schema.String),
  thumbnailUrl: Schema.NullOr(Schema.String)
})
export type CloudReplayData = typeof CloudReplayData.Type

const resolveCloudAssetUrl = (cloudUrl: string, raw: string): string =>
  cloudApiUrl(cloudUrl, raw)

const artifactFilenameFrom = (raw: string): string => {
  const trimmed = raw.trim()
  if (trimmed === "") return ""
  const withoutQuery = trimmed.split(/[?#]/)[0] ?? ""
  const last = withoutQuery.split("/").filter((part) => part !== "").pop() ?? ""
  try {
    return decodeURIComponent(last)
  } catch {
    return last
  }
}

const artifactFilenameFromUnknown = (value: unknown): string => {
  if (typeof value === "string") return artifactFilenameFrom(value)
  if (value === null || typeof value !== "object") return ""
  const record = value as Record<string, unknown>
  for (const key of ["filename", "name", "artifact", "file", "path", "url"]) {
    const field = record[key]
    if (typeof field === "string" && field.trim() !== "") return artifactFilenameFrom(field)
  }
  return ""
}

const collectCloudArtifacts = (
  artifactsRaw: unknown,
  markers: ReadonlyArray<RecordingMarker>
): ReadonlyArray<{ readonly filename: string; readonly width: number; readonly height: number }> => {
  const entries = new Map<string, { filename: string; width: number; height: number }>()
  const add = (value: unknown, fallbackName?: string): void => {
    let filename = fallbackName === undefined ? "" : artifactFilenameFrom(fallbackName)
    let width = 0
    let height = 0
    if (typeof value === "string") {
      if (filename === "") filename = artifactFilenameFrom(value)
    } else if (value !== null && typeof value === "object") {
      const record = value as Record<string, unknown>
      if (filename === "") filename = artifactFilenameFromUnknown(record)
      if (typeof record.width === "number" && Number.isFinite(record.width)) width = record.width
      if (typeof record.height === "number" && Number.isFinite(record.height)) height = record.height
    }
    if (filename === "") return
    const existing = entries.get(filename)
    if (existing !== undefined) {
      if (width > 0) existing.width = width
      if (height > 0) existing.height = height
      return
    }
    entries.set(filename, { filename, width, height })
  }
  if (Array.isArray(artifactsRaw)) {
    for (const item of artifactsRaw) add(item)
  } else if (artifactsRaw !== null && typeof artifactsRaw === "object") {
    for (const [key, value] of Object.entries(artifactsRaw as Record<string, unknown>)) {
      if (value !== null && typeof value === "object") {
        add(value, key)
      } else {
        const keyFilename = artifactFilenameFrom(key)
        if (keyFilename !== "" && !keyFilename.startsWith("http")) add({ filename: keyFilename }, keyFilename)
        else add(value)
      }
    }
  }
  for (const marker of markers) {
    if (marker.kind.trim().toLowerCase() !== "screenshot") continue
    if (typeof marker.artifact === "string" && marker.artifact.trim() !== "") add(marker.artifact)
  }
  return [...entries.values()]
}

export const toCloudReplayData = (payload: CloudReplayResponse, cloudUrl: string): CloudReplayData => {
  const rec = payload.recording
  const platform: Platform = rec.platform.trim().toLowerCase() === "android" ? "android" : "ios"
  const device = rec.device ?? ""
  const agent = rec.agent ?? undefined
  const artifactEntries = collectCloudArtifacts(payload.artifacts, payload.markers)
  const cloudArtifactUrl = (filename: string): string =>
    cloudApiUrl(cloudUrl, `/api/replays/${encodeURIComponent(rec.id)}/artifacts/${encodeURIComponent(filename)}`)
  const screenshotMarkersByArtifact = new Map<string, RecordingMarker>()
  const markers = payload.markers.map((marker) => {
    if (marker.kind.trim().toLowerCase() !== "screenshot") return marker
    if (typeof marker.artifact !== "string" || marker.artifact.trim() === "") return marker
    const filename = artifactFilenameFrom(marker.artifact)
    if (filename === "") return marker
    if (!screenshotMarkersByArtifact.has(filename)) screenshotMarkersByArtifact.set(filename, marker)
    return { ...marker, artifact: cloudArtifactUrl(filename) }
  })
  const recordedRaw = rec.recordedAt ?? rec.createdAt
  const recordedMs = typeof recordedRaw === "number"
    ? recordedRaw
    : typeof recordedRaw === "string"
    ? Date.parse(recordedRaw)
    : Number.NaN
  const baseMs = Number.isFinite(recordedMs) ? recordedMs : 0
  const thumbnailRaw = payload.thumbnailUrl ?? null
  const thumbnailUrl = thumbnailRaw === null || thumbnailRaw.trim() === ""
    ? null
    : resolveCloudAssetUrl(cloudUrl, thumbnailRaw)
  const recording: typeof RecordingMeta.Type = {
    id: rec.id,
    sessionId: rec.sessionId ?? rec.id,
    name: rec.name,
    platform,
    device,
    ...(agent !== undefined && agent !== "" ? { agent } : {}),
    ...(rec.gitCommit !== undefined ? { gitCommit: rec.gitCommit } : {}),
    ...(rec.gitBranch !== undefined ? { gitBranch: rec.gitBranch } : {}),
    ...(rec.url !== undefined ? { url: rec.url } : {}),
    recordedAt: rec.recordedAt ?? rec.createdAt ?? 0,
    durationSec: rec.durationSec,
    expiresAt: rec.expiresAt ?? null,
    markerCount: rec.markerCount ?? markers.length,
    hasVideo: true,
    hasThumbnail: thumbnailUrl !== null
  }
  const screenshots: Screenshot[] = artifactEntries.map((entry) => {
    const marker = screenshotMarkersByArtifact.get(entry.filename)
    const at = marker !== undefined
      ? baseMs > 0
        ? baseMs + marker.t * 1000
        : Math.round(marker.t * 1000)
      : baseMs
    return {
      id: entry.filename,
      sessionId: recording.sessionId,
      name: entry.filename,
      at,
      width: entry.width,
      height: entry.height,
      url: cloudArtifactUrl(entry.filename)
    }
  })
  return {
    recording,
    markers,
    screenshots,
    videoUrl: resolveCloudAssetUrl(cloudUrl, payload.videoUrl),
    qualities: payload.qualities,
    thumbnailUrl
  }
}

/** `GET <cloudUrl>/api/replays/:id` — public for unlisted/public replays, cookie-auth for private. */
export const fetchCloudReplay = (
  id: string,
  cloudUrl: string,
  fetchImpl: typeof fetch = globalThis.fetch
): Effect.Effect<CloudReplayData, ApiError> =>
  Effect.tryPromise({
    try: async () => {
      const response = await fetchImpl(cloudApiUrl(cloudUrl, `/api/replays/${encodeURIComponent(id)}`), {
        method: "GET",
        credentials: "include",
        headers: { Accept: "application/json" }
      })
      if (response.status === 404) {
        throw new ApiError({ reason: "Replay not found", status: 404 })
      }
      if (response.status === 401) {
        throw new ApiError({
          reason: "This replay is private. Sign in with GitHub to view it.",
          status: 401
        })
      }
      if (!response.ok) {
        throw new ApiError({ reason: `Could not load replay (HTTP ${response.status})`, status: response.status })
      }
      const json: unknown = await response.json()
      const decoded = Schema.decodeUnknownOption(CloudReplayResponse)(json)
      if (decoded._tag === "None") throw new Error("Unexpected replay response")
      return toCloudReplayData(decoded.value, cloudUrl)
    },
    catch: (error) =>
      error instanceof ApiError
        ? error
        : new ApiError({ reason: error instanceof Error ? error.message : "Could not load replay" })
  })

/** Public cloud replay query (no host connection required). */
export class GetCloudReplay extends Query.Service<GetCloudReplay>()("mote/GetCloudReplay", {
  args: { id: Schema.String, cloudUrl: Schema.optional(Schema.NullOr(Schema.String)) },
  success: CloudReplayData,
  error: ApiError,
  staleTime: "30 seconds"
}) {
  static readonly layer = this.toLayer(
    ({ id, cloudUrl }: { readonly id: string; readonly cloudUrl?: string | null | undefined }) =>
      fetchCloudReplay(id, cloudUrl ?? "")
  )
}

const SHARE_VIDEO_QUALITIES = ["1080p", "720p", "540p"] as const

/** A share link created for a recording, remembered per host + recording so reopening Share shows it. */
export const StoredShare = Schema.Struct({
  id: Schema.String,
  shareUrl: Schema.String,
  expiresAt: Schema.String,
  qualities: Schema.Array(Schema.String)
})
export type StoredShare = typeof StoredShare.Type

const storedShareKey = (hostUrl: string, recordingId: string) => `mote_share:${hostUrl}:${recordingId}`

export const readStoredShare = (hostUrl: string, recordingId: string): StoredShare | null => {
  const raw = safeReadStorage(storedShareKey(hostUrl, recordingId))
  if (raw === null) return null
  const decoded = Schema.decodeUnknownOption(StoredShare)(JSON.parse(raw))
  if (decoded._tag === "None" || Date.parse(decoded.value.expiresAt) <= Date.now()) return null
  return decoded.value
}

export const writeStoredShare = (hostUrl: string, recordingId: string, share: StoredShare): void =>
  safeWriteStorage(storedShareKey(hostUrl, recordingId), JSON.stringify(share))

export const clearStoredShare = (hostUrl: string, recordingId: string): void => {
  try {
    globalThis.localStorage?.removeItem(storedShareKey(hostUrl, recordingId))
  } catch {
    // Storage can be unavailable.
  }
}

export const ShareResult = Schema.Union([
  Schema.TaggedStruct("Shared", {
    id: Schema.String,
    shareUrl: Schema.String,
    expiresAt: Schema.String,
    qualities: Schema.Array(Schema.String)
  }),
  Schema.TaggedStruct("Failed", { reason: Schema.String })
])
export type ShareResult = typeof ShareResult.Type

const HostShareResponse = Schema.Struct({
  ok: Schema.optional(Schema.Boolean),
  id: Schema.String,
  url: Schema.String,
  expiresAt: Schema.String,
  qualities: Schema.Array(Schema.String)
})


const errorMessage = (error: unknown, fallback: string): string =>
  error instanceof Error && error.message.trim() !== "" ? error.message : fallback

const fetchHostArtifact = async (
  host: HostConnection,
  id: string,
  suffix: string
): Promise<Response> =>
  fetch(apiUrl(host, `/api/recordings/${encodeURIComponent(id)}${suffix}`), {
    headers: authHeaders(host)
  })

const responseErrorMessage = async (response: Response, fallback: string): Promise<string> => {
  let message = fallback
  try {
    const body: unknown = await response.json()
    if (body !== null && typeof body === "object") {
      const record = body as Record<string, unknown>
      if (typeof record.error === "string" && record.error.trim() !== "") {
        message = record.error
      } else if (typeof record.message === "string" && record.message.trim() !== "") {
        message = record.message
      }
    }
  } catch {
    // Keep the status-based fallback message.
  }
  return message
}

/** Host-side share: the daemon uploads the recording using its own Cloud credentials. */
const shareViaHost = async ({
  id,
  host
}: {
  readonly id: string
  readonly host: HostConnection
}): Promise<ShareResult> => {
  try {
    const response = await fetch(apiUrl(host, `/api/recordings/${encodeURIComponent(id)}/share`), {
      method: "POST",
      headers: authHeaders(host)
    })
    if (!response.ok) {
      return {
        _tag: "Failed",
        reason: await responseErrorMessage(response, `Host share failed (HTTP ${response.status})`)
      }
    }
    const payload: unknown = await response.json()
    const decoded = Schema.decodeUnknownOption(HostShareResponse)(payload)
    if (decoded._tag === "None" || decoded.value.ok === false) {
      return { _tag: "Failed", reason: "Host did not return a share link" }
    }
    const shareUrl = decoded.value.url.trim()
    if (shareUrl === "") return { _tag: "Failed", reason: "Host did not return a share link" }
    return {
      _tag: "Shared",
      id: decoded.value.id,
      shareUrl,
      expiresAt: decoded.value.expiresAt,
      qualities: decoded.value.qualities
    }
  } catch (error) {
    return { _tag: "Failed", reason: errorMessage(error, "Share failed") }
  }
}

const screenshotArtifactFilenames = (markers: ReadonlyArray<RecordingMarker>): ReadonlyArray<string> => {
  const seen = new Set<string>()
  const filenames: string[] = []
  for (const marker of markers) {
    if (marker.kind.trim().toLowerCase() !== "screenshot") continue
    if (typeof marker.artifact !== "string" || marker.artifact.trim() === "") continue
    const filename = artifactFilenameFrom(marker.artifact)
    if (filename === "" || seen.has(filename)) continue
    seen.add(filename)
    filenames.push(filename)
  }
  return filenames
}

const fetchHostArtifactFile = async (
  host: HostConnection,
  filename: string
): Promise<File | null> => {
  try {
    const response = await fetch(apiUrl(host, `/api/artifacts/${encodeURIComponent(filename)}`), {
      headers: authHeaders(host)
    })
    if (!response.ok) return null
    const blob = await response.blob()
    const type = blob.type.trim() === "" ? "image/png" : blob.type
    return new File([blob], filename, { type })
  } catch {
    return null
  }
}

const shareToCloud = async ({
  id,
  host,
  cloudUrl,
  token
}: {
  readonly id: string
  readonly host: HostConnection
  readonly cloudUrl: string
  readonly token: string
}): Promise<ShareResult> => {
  try {
    const [detailResponse, videoResponse, thumbResponse] = await Promise.all([
      fetchHostArtifact(host, id, ""),
      fetchHostArtifact(host, id, "/video"),
      fetchHostArtifact(host, id, "/thumbnail")
    ])

    if (!detailResponse.ok) {
      throw new Error(`Could not fetch recording metadata (HTTP ${detailResponse.status})`)
    }
    if (!videoResponse.ok) {
      throw new Error(`Could not fetch recording video (HTTP ${videoResponse.status})`)
    }

    const detailJson: unknown = await detailResponse.json()
    const decodedDetail = Schema.decodeUnknownOption(RecordingDetail)(detailJson)
    if (decodedDetail._tag === "None") throw new Error("Could not read recording metadata")
    const detail: RecordingDetail = decodedDetail.value

    const rawVideo = await videoResponse.blob()
    const videoBytes = rawVideo.type === "video/mp4"
      ? rawVideo
      : new Blob([rawVideo], { type: "video/mp4" })
    const video = new File([videoBytes], "video.mp4", { type: "video/mp4" })

    let thumb: Blob | null = null
    if (thumbResponse.ok) {
      const rawThumb = await thumbResponse.blob()
      const thumbType = rawThumb.type === "image/png" ? "image/png" : "image/jpeg"
      thumb = new File([rawThumb], "thumb.jpg", { type: thumbType })
    }

    const variants = await Promise.all(
      SHARE_VIDEO_QUALITIES.map(async (quality) => {
        const response = await fetchHostArtifact(host, id, `/video?res=${quality}`)
        if (!response.ok) throw new Error(`Could not fetch ${quality} video (HTTP ${response.status})`)
        const blob = await response.blob()
        return { quality, file: new File([blob], `video-${quality}.mp4`, { type: "video/mp4" }) }
      })
    )

    const markers = detail.markers
    const rec = detail.recording
    const artifactFiles = (
      await Promise.all(
        screenshotArtifactFilenames(markers).map((filename) => fetchHostArtifactFile(host, filename))
      )
    ).filter((file): file is File => file !== null)
    const form = new FormData()
    form.append("video", video, "video.mp4")
    for (const variant of variants) form.append(`video_${variant.quality}`, variant.file, variant.file.name)
    form.append("markers", JSON.stringify(markers))
    form.append(
      "metadata",
      JSON.stringify({
        name: rec.name,
        platform: rec.platform,
        device: rec.device,
        agent: rec.agent ?? "",
        durationSec: rec.durationSec,
        markerCount: markers.length,
        sessionId: rec.sessionId,
        visibility: "unlisted"
      })
    )
    if (thumb !== null) form.append("thumb", thumb, "thumb.jpg")
    for (const artifact of artifactFiles) form.append("artifact", artifact, artifact.name)
    const response = await fetch(cloudApiUrl(cloudUrl, "/api/replays"), {
      method: "POST",
      headers: token.trim() === "" ? {} : { Authorization: `Bearer ${token.trim()}` },
      body: form
    })
    if (response.status === 401) return { _tag: "Failed", reason: "Upload token was rejected" }
    if (!response.ok) {
      let message = `Share failed (HTTP ${response.status})`
      try {
        const body: unknown = await response.json()
        if (
          body !== null &&
          typeof body === "object" &&
          "error" in body &&
          typeof (body as { error?: unknown }).error === "string"
        ) {
          message = (body as { error: string }).error
        }
      } catch {
        // Keep the status-based fallback message.
      }
      return { _tag: "Failed", reason: message }
    }

    const payload: unknown = await response.json()
    const rawShareUrl =
      payload !== null && typeof payload === "object" && "shareUrl" in payload &&
        typeof (payload as { shareUrl?: unknown }).shareUrl === "string"
        ? (payload as { shareUrl: string }).shareUrl
        : ""
    if (rawShareUrl === "") return { _tag: "Failed", reason: "Cloud did not return a share link" }
    const shareUrl = rawShareUrl
    const { id: replayId, expiresAt } = payload as { id: string; expiresAt: string }
    return { _tag: "Shared", id: replayId, shareUrl, expiresAt, qualities: [...SHARE_VIDEO_QUALITIES] }
  } catch (error) {
    return { _tag: "Failed", reason: errorMessage(error, "Share failed") }
  }
}

/**
 * Shares a recording via the active host when it advertises `capabilities.cloudShare`,
 * otherwise fetches `video.mp4` + `markers.json` + `thumb.jpg` + screenshot artifacts
 * from the host and uploads them to Mote Cloud directly from the browser.
 */
export class ShareRecording extends Command.Service<ShareRecording>()("mote/ShareRecording", {
  args: {
    id: Schema.String,
    host: HostConnection,
    cloudUrl: Schema.String,
    token: Schema.String,
    hostCloudShare: Schema.optional(Schema.Boolean)
  },
  success: ShareResult
}) {
  static readonly layer = this.toLayer(
    Effect.succeed(({ id, host, cloudUrl, token, hostCloudShare }: {
      readonly id: string
      readonly host: HostConnection
      readonly cloudUrl: string
      readonly token: string
      readonly hostCloudShare?: boolean | undefined
    }) =>
      Effect.promise(() =>
        hostCloudShare === true
          ? shareViaHost({ id, host })
          : shareToCloud({ id, host, cloudUrl, token })
      ))
  )
}

/**
 * Deletes a shared replay from Mote Cloud: through the host when it advertises
 * `capabilities.cloudShare` (it holds the cloud token), else directly with the
 * browser's cloud token.
 */
export class DeleteShare extends Command.Service<DeleteShare>()("mote/DeleteShare", {
  args: {
    recordingId: Schema.String,
    replayId: Schema.String,
    host: HostConnection,
    cloudUrl: Schema.String,
    token: Schema.String,
    hostCloudShare: Schema.Boolean
  },
  success: Schema.Union([
    Schema.TaggedStruct("Deleted", {}),
    Schema.TaggedStruct("Failed", { reason: Schema.String })
  ])
}) {
  static readonly layer = this.toLayer(
    Effect.succeed(({ recordingId, replayId, host, cloudUrl, token, hostCloudShare }: {
      readonly recordingId: string
      readonly replayId: string
      readonly host: HostConnection
      readonly cloudUrl: string
      readonly token: string
      readonly hostCloudShare: boolean
    }) =>
      Effect.promise(async () => {
        try {
          const response = hostCloudShare
            ? await fetch(
              apiUrl(
                host,
                `/api/recordings/${encodeURIComponent(recordingId)}/share?replayId=${encodeURIComponent(replayId)}`
              ),
              { method: "DELETE", headers: authHeaders(host) }
            )
            : await fetch(cloudApiUrl(cloudUrl, `/api/replays/${encodeURIComponent(replayId)}`), {
              method: "DELETE",
              headers: { Authorization: `Bearer ${token.trim()}` }
            })
          if (!response.ok) {
            return {
              _tag: "Failed" as const,
              reason: await responseErrorMessage(response, `Delete failed (HTTP ${response.status})`)
            }
          }
          return { _tag: "Deleted" as const }
        } catch (error) {
          return { _tag: "Failed" as const, reason: errorMessage(error, "Delete failed") }
        }
      }))
  )
}
