/**
 * The mote viewer's view of the daemon API. Every wire shape the UI reads
 * is decoded through these Schemas, so a daemon that drifts fails loudly in
 * one place. See `apps/web/README.md` for the endpoint contract.
 */
import { Effect, Schema } from "effect"
import { Query } from "effect/ui"

export const Platform = Schema.Literals(["ios", "android"])
export type Platform = typeof Platform.Type

export const SessionStatus = Schema.Literals(["booting", "running", "idle", "stopped"])
export type SessionStatus = typeof SessionStatus.Type

/** Video recording output resolution (`original` keeps the captured resolution). */
export const RecordingResolution = Schema.Literals(["540p", "720p", "1080p", "original"])
export type RecordingResolution = typeof RecordingResolution.Type

/** Video recording output frame rate. */
export const RecordingFps = Schema.Literals([24, 30, 60])
export type RecordingFps = typeof RecordingFps.Type

export const DEFAULT_RECORDING_RESOLUTION: RecordingResolution = "720p"
export const DEFAULT_RECORDING_FPS: RecordingFps = 30
export const DEFAULT_WARM_POOL_SIZE = 0

/** S3/R2 recording upload state reported on recordings by newer daemons. */
export const RecordingStorageState = Schema.Literals(["local", "uploading", "remote", "failed"])
export type RecordingStorageState = typeof RecordingStorageState.Type

/** Settings for uploading finished recordings to S3-compatible object storage. */
export const RecordingStorageType = Schema.Literals(["local", "s3"])
export type RecordingStorageType = typeof RecordingStorageType.Type
export const DEFAULT_RECORDING_STORAGE_REGION = "auto"
export const DEFAULT_RECORDING_STORAGE_PREFIX = "recordings/"
export const DEFAULT_LOCAL_GRACE_PERIOD_SEC = 600
/** Downscaled copies transcoded + uploaded alongside the original so remote playback can switch quality. */
export const RecordingUploadVariant = Schema.Literals(["1080p", "720p", "540p"])
export type RecordingUploadVariant = typeof RecordingUploadVariant.Type
export const RECORDING_UPLOAD_VARIANTS: ReadonlyArray<RecordingUploadVariant> = ["1080p", "720p", "540p"]

export const RecordingStorageConfig = Schema.Struct({
  type: Schema.optional(Schema.String),
  endpoint: Schema.optional(Schema.String),
  region: Schema.optional(Schema.String),
  bucket: Schema.optional(Schema.String),
  prefix: Schema.optional(Schema.String),
  accessKeyId: Schema.optional(Schema.String),
  publicUrl: Schema.optional(Schema.String),
  deleteLocalAfterUpload: Schema.optional(Schema.Boolean),
  localGracePeriodSec: Schema.optional(Schema.Number),
  uploadVariants: Schema.optional(Schema.Array(RecordingUploadVariant)),
  hasSecretAccessKey: Schema.optional(Schema.Boolean)
})
export type RecordingStorageConfig = typeof RecordingStorageConfig.Type

export const RecordingStoragePatch = Schema.Struct({
  type: Schema.optional(RecordingStorageType),
  endpoint: Schema.optional(Schema.String),
  region: Schema.optional(Schema.String),
  bucket: Schema.optional(Schema.String),
  prefix: Schema.optional(Schema.String),
  accessKeyId: Schema.optional(Schema.String),
  secretAccessKey: Schema.optional(Schema.String),
  publicUrl: Schema.optional(Schema.String),
  deleteLocalAfterUpload: Schema.optional(Schema.Boolean),
  localGracePeriodSec: Schema.optional(Schema.Number),
  uploadVariants: Schema.optional(Schema.Array(RecordingUploadVariant))
})
export type RecordingStoragePatch = typeof RecordingStoragePatch.Type

/** Capability flags advertised by newer daemons; all optional for older hosts. */
export const HostCapabilities = Schema.Struct({
  videoWs: Schema.optional(Schema.Boolean),
  wsInput: Schema.optional(Schema.Boolean),
  logs: Schema.optional(Schema.Boolean),
  logsWs: Schema.optional(Schema.Boolean),
  install: Schema.optional(Schema.Boolean),
  config: Schema.optional(Schema.Boolean),
  renameSession: Schema.optional(Schema.Boolean),
  persistSessions: Schema.optional(Schema.Boolean),
  recordings: Schema.optional(Schema.Boolean),
  snapshot: Schema.optional(Schema.Boolean),
  wsRpc: Schema.optional(Schema.Boolean),
  cloudShare: Schema.optional(Schema.Boolean),
  deviceOverrides: Schema.optional(Schema.Boolean),
  /** Live device controls (`GET /device`, rotate, shake, status bar); absent on older daemons. */
  deviceControl: Schema.optional(Schema.Boolean)
})
export type HostCapabilities = typeof HostCapabilities.Type

/** Host resource vitals reported by newer daemons on `/api/health`. */
export const HostVitals = Schema.Struct({
  diskFreeBytes: Schema.Number,
  diskTotalBytes: Schema.Number,
  memoryPressure: Schema.String
})
export type HostVitals = typeof HostVitals.Type

/** `GET /api/health` */
export const HostHealth = Schema.Struct({
  host: Schema.String,
  status: Schema.Literals(["online", "degraded", "offline"]),
  version: Schema.String,
  apiVersion: Schema.optional(Schema.Number),
  capabilities: Schema.optional(HostCapabilities),
  vitals: Schema.optional(HostVitals),
  activeSessions: Schema.Number,
  maxSessions: Schema.Number
})
export type HostHealth = typeof HostHealth.Type

/** `POST /api/host/recover` response. */
export const HostRecoverResult = Schema.Struct({
  ok: Schema.Boolean,
  stoppedSessions: Schema.Number,
  reapedClones: Schema.Number,
  freedCacheBytes: Schema.Number,
  simServiceReset: Schema.Boolean
})
export type HostRecoverResult = typeof HostRecoverResult.Type

/** `POST /api/host/restart` response. */
export const HostRestartResult = Schema.Struct({
  ok: Schema.Boolean,
  restarting: Schema.Boolean
})
export type HostRestartResult = typeof HostRestartResult.Type

export interface HostRecoverOptions {
  readonly force?: boolean | undefined
  readonly resetSimService?: boolean | undefined
  readonly pruneBuildCache?: boolean | undefined
}

export interface HostCapabilityFlags {
  readonly videoWs: boolean
  readonly wsInput: boolean
  readonly logs: boolean
  readonly logsWs: boolean
  readonly install: boolean
  readonly config: boolean
  readonly renameSession: boolean
  readonly persistSessions: boolean
  readonly recordings: boolean
  readonly snapshot: boolean
  readonly wsRpc: boolean
  readonly cloudShare: boolean
  readonly deviceOverrides: boolean
  readonly deviceControl: boolean
}

/**
 * Resolve capabilities from `/api/health`. A missing `videoWs` flag means an
 * older daemon, so the viewer automatically uses MJPEG instead of WebSocket
 * video. Editing/log/wsInput/recordings/install capabilities are enabled only
 * when the host advertises them.
 */
export const hostCapabilities = (health: HostHealth | null): HostCapabilityFlags => ({
  videoWs: health === null ? true : health.capabilities?.videoWs === true,
  wsInput: health?.capabilities?.wsInput === true,
  logs: health?.capabilities?.logs === true,
  logsWs: health?.capabilities?.logsWs === true,
  install: health?.capabilities?.install === true,
  config: health?.capabilities?.config === true,
  renameSession: health?.capabilities?.renameSession === true,
  persistSessions: health?.capabilities?.persistSessions === true,
  recordings: health?.capabilities?.recordings === true,
  snapshot: health?.capabilities?.snapshot === true,
  wsRpc: health?.capabilities?.wsRpc === true,
  cloudShare: health?.capabilities?.cloudShare === true,
  deviceOverrides: health?.capabilities?.deviceOverrides === true,
  deviceControl: health?.capabilities?.deviceControl === true
})
/** `GET /api/config` and `PATCH /api/config` response. */
export const HostConfig = Schema.Struct({
  maxSessions: Schema.Number,
  recordingRetentionDays: Schema.Number.pipe(Schema.withDecodingDefaultKey(Effect.succeed(7))),
  videoRetentionDays: Schema.Number.pipe(Schema.withDecodingDefaultKey(Effect.succeed(0))),
  recordByDefault: Schema.Boolean.pipe(Schema.withDecodingDefaultKey(Effect.succeed(false))),
  defaultIdleTimeoutSec: Schema.Number.pipe(Schema.withDecodingDefaultKey(Effect.succeed(1800))),
  recordingResolution: RecordingResolution.pipe(
    Schema.withDecodingDefaultKey(Effect.succeed(DEFAULT_RECORDING_RESOLUTION))
  ),
  recordingFps: RecordingFps.pipe(Schema.withDecodingDefaultKey(Effect.succeed(DEFAULT_RECORDING_FPS))),
  warmPoolSize: Schema.Number.pipe(Schema.withDecodingDefaultKey(Effect.succeed(DEFAULT_WARM_POOL_SIZE))),
  pinnedDevices: Schema.optional(Schema.Array(Schema.String)),
  deviceLabels: Schema.optional(Schema.Record(Schema.String, Schema.String)),
  recordingStorage: Schema.optional(RecordingStorageConfig),
  cloudUrl: Schema.optional(Schema.String),
  hasCloudToken: Schema.optional(Schema.Boolean)
})
export type HostConfig = typeof HostConfig.Type

/** `PATCH /api/config` partial body. */
export const HostConfigPatch = Schema.Struct({
  maxSessions: Schema.optional(Schema.Number),
  recordingRetentionDays: Schema.optional(Schema.Number),
  videoRetentionDays: Schema.optional(Schema.Number),
  recordByDefault: Schema.optional(Schema.Boolean),
  defaultIdleTimeoutSec: Schema.optional(Schema.Number),
  recordingResolution: Schema.optional(RecordingResolution),
  recordingFps: Schema.optional(RecordingFps),
  warmPoolSize: Schema.optional(Schema.Number),
  pinnedDevices: Schema.optional(Schema.Array(Schema.String)),
  deviceLabels: Schema.optional(Schema.Record(Schema.String, Schema.String)),
  recordingStorage: Schema.optional(RecordingStoragePatch)
})
export type HostConfigPatch = typeof HostConfigPatch.Type
/** The selected API host: localhost same-origin (`url: ""`) or a saved remote host. */
export const HostConnection = Schema.Struct({
  name: Schema.String,
  url: Schema.String,
  token: Schema.String
})
export type HostConnection = typeof HostConnection.Type

/**
 * What the UI knows about the host. `health` is `null` while the daemon
 * can't be reached, and the UI shows how to start it.
 */
export const HostInfo = Schema.Struct({
  health: Schema.NullOr(HostHealth),
  checkedAt: Schema.Number,
  connection: Schema.optional(HostConnection)
})
export type HostInfo = typeof HostInfo.Type

/** `GET /api/sessions/:id/logs` — recent device log lines. */
export const SessionLogs = Schema.Struct({
  lines: Schema.Array(Schema.String),
  updatedAt: Schema.Number
})
export type SessionLogs = typeof SessionLogs.Type

export const LogLevel = Schema.Literals(["debug", "info", "warn", "error"])
export type LogLevel = typeof LogLevel.Type

/** JSON line frame pushed over `WS /api/sessions/:id/logs`. */
export const DeviceLogEntry = Schema.Struct({
  ts: Schema.String,
  level: LogLevel,
  tag: Schema.String,
  message: Schema.String
})
export type DeviceLogEntry = typeof DeviceLogEntry.Type

/** `POST /api/sessions/:id/install` response. */
export const InstallAppResult = Schema.Struct({
  ok: Schema.Boolean,
  bundleId: Schema.optional(Schema.String)
})
export type InstallAppResult = typeof InstallAppResult.Type

/** `GET /api/devices`: one row per simulator / emulator template. */
export const DeviceTemplate = Schema.Struct({
  id: Schema.String,
  platform: Platform,
  name: Schema.String,
  /** e.g. `iOS 26.4`, `Android 16` */
  runtime: Schema.String,
  /** e.g. `1206×2622` */
  resolution: Schema.String,
  foldable: Schema.optional(Schema.Boolean),
  outerResolution: Schema.optional(Schema.String),
  innerResolution: Schema.optional(Schema.String),
  warm: Schema.Number,
  booting: Schema.Number,
  /** Seconds until a booting instance is ready, or a cold boot estimate. */
  bootEtaSec: Schema.NullOr(Schema.Number)
})
export type DeviceTemplate = typeof DeviceTemplate.Type

export const FoldablePosture = Schema.Literals(["closed", "partially-open", "open"])
export type FoldablePosture = typeof FoldablePosture.Type

export const SessionDevice = Schema.Struct({
  templateId: Schema.String,
  name: Schema.String,
  runtime: Schema.String,
  /** e.g. `1206×2622`; optional for older daemons. */
  resolution: Schema.optional(Schema.String),
  /** Simulator UDID or emulator serial. */
  udid: Schema.optional(Schema.String),
  foldable: Schema.optional(Schema.Boolean),
  posture: Schema.optional(Schema.String),
  hingeAngle: Schema.optional(Schema.Number),
  activeDisplay: Schema.optional(Schema.String),
  displayId: Schema.optional(Schema.Number),
  outerResolution: Schema.optional(Schema.String),
  innerResolution: Schema.optional(Schema.String)
})

/** `GET /api/sessions` rows and `GET /api/sessions/:id`. Times are epoch ms. */
export const Session = Schema.Struct({
  id: Schema.String,
  name: Schema.String,
  platform: Platform,
  status: SessionStatus,
  device: SessionDevice,
  createdBy: Schema.String,
  startedAt: Schema.Number,
  endedAt: Schema.NullOr(Schema.Number),
  endedBy: Schema.optional(Schema.String),
  lastActivityAt: Schema.Number,
  /** Seconds of inactivity before auto-stop, `null` when disabled. */
  idleTimeoutSec: Schema.NullOr(Schema.Number),
  lastCommand: Schema.NullOr(Schema.String),
  failedCommands: Schema.Number,
  artifacts: Schema.Number,
  /** Optional accent for the card thumbnail, e.g. the app's brand color. */
  accent: Schema.optional(Schema.String),
  /** True when the daemon is actively recording this session. */
  recording: Schema.optional(Schema.Boolean),
  /** True when this iOS session keeps its simulator clone on stop for future resumes. */
  persist: Schema.optional(Schema.Boolean),
  /** True when this session resumed an existing persisted simulator clone. */
  resumed: Schema.optional(Schema.Boolean),
  /** Controlling coding agent identifier (e.g. `claude`, `codex`, `gemini`). */
  agent: Schema.optional(Schema.String),
  /** Optional git commit hash associated with the session. */
  gitCommit: Schema.optional(Schema.String),
  /** Optional git branch associated with the session. */
  gitBranch: Schema.optional(Schema.String),
  /** Optional deep link / PR / repository URL associated with the session. */
  url: Schema.optional(Schema.String)
})
export type Session = typeof Session.Type

export const ActivityKind = Schema.Literals([
  "tap",
  "longpress",
  "fill",
  "type",
  "snapshot",
  "screenshot",
  "open",
  "press",
  "swipe",
  "scroll",
  "button",
  "wait",
  "find",
  "diff",
  "logs",
  "install",
  "session",
  "device",
  "clipboard",
  "location",
  "gesture",
  "mark",
  "network_error"
])
export type ActivityKind = typeof ActivityKind.Type

/** Normalized `0..1` bounds relative to the simulator screen. */
export const NormalizedRect = Schema.Struct({
  x: Schema.Number,
  y: Schema.Number,
  w: Schema.Number,
  h: Schema.Number
})
export type NormalizedRect = typeof NormalizedRect.Type

/** Normalized geometry attached to live and recorded interaction overlays. */
export const InteractionGeometry = Schema.Struct({
  kind: Schema.Literals(["tap", "longpress", "fill", "type", "swipe", "scroll", "button", "open"]),
  x: Schema.optional(Schema.Number),
  y: Schema.optional(Schema.Number),
  x2: Schema.optional(Schema.Number),
  y2: Schema.optional(Schema.Number),
  rect: Schema.optional(NormalizedRect),
  ref: Schema.optional(Schema.String),
  label: Schema.optional(Schema.String),
  text: Schema.optional(Schema.String),
  direction: Schema.optional(Schema.String),
  durationMs: Schema.optional(Schema.Number)
})
export type InteractionGeometry = typeof InteractionGeometry.Type

/** JSON text frame pushed over the video WebSocket for live overlays. */
export interface LiveInteractionEvent {
  readonly type: "interaction"
  readonly ts: number
  readonly action: string
  readonly summary: string
  readonly geometry?: InteractionGeometry
  /** `human` (viewer input), `agent` (API/CLI/MCP) or `system`. */
  readonly actor: string
  /** Viewer client id for human input ("" otherwise). */
  readonly actorId: string
}

/** One native command (or lifecycle event) in a session. */
export const ActivityEntry = Schema.Struct({
  id: Schema.String,
  sessionId: Schema.String,
  at: Schema.Number,
  kind: Schema.Union([ActivityKind, Schema.String]),
  /** The verb as typed, e.g. `tap`, `snapshot`, `open`. */
  command: Schema.String,
  /** A ref such as `@e4`, highlighted in the rail. */
  ref: Schema.optional(Schema.String),
  /** Remaining args, e.g. `-i` or `"NX48…"`. */
  args: Schema.optional(Schema.String),
  detail: Schema.String,
  status: Schema.Literals(["running", "ok", "failed", "error"]),
  durationMs: Schema.NullOr(Schema.Number),
  error: Schema.optional(Schema.String),
  retry: Schema.optional(Schema.String),
  screenshotId: Schema.optional(Schema.String),
  geometry: Schema.optional(InteractionGeometry),
  /** Who acted: `human` (viewer), `agent` (API/CLI/MCP) or `system`. */
  actor: Schema.optional(Schema.String),
  /** For human input: the viewer's name from Settings › This browser. */
  actorLabel: Schema.optional(Schema.String)
})
export type ActivityEntry = typeof ActivityEntry.Type

export const Screenshot = Schema.Struct({
  id: Schema.String,
  sessionId: Schema.String,
  name: Schema.String,
  at: Schema.Number,
  width: Schema.Number,
  height: Schema.Number,
  /** Absolute or `/api/...` URL. Missing in demo mode. */
  url: Schema.optional(Schema.String)
})
export type Screenshot = typeof Screenshot.Type

/** `GET /api/recordings` item and recording header metadata. */
export const RecordingMeta = Schema.Struct({
  id: Schema.String,
  sessionId: Schema.String,
  name: Schema.String,
  platform: Platform,
  device: Schema.String,
  agent: Schema.optional(Schema.String),
  gitCommit: Schema.optional(Schema.String),
  gitBranch: Schema.optional(Schema.String),
  url: Schema.optional(Schema.String),
  recordedAt: Schema.Union([Schema.String, Schema.Number]),
  durationSec: Schema.Number,
  expiresAt: Schema.NullOr(Schema.String),
  markerCount: Schema.Number,
  hasVideo: Schema.Boolean,
  videoDeletedAt: Schema.optional(Schema.String),
  hasThumbnail: Schema.Boolean,
  storageState: Schema.optional(RecordingStorageState),
  storageError: Schema.optional(Schema.String)
})
export type RecordingMeta = typeof RecordingMeta.Type

/** One timeline marker in `GET /api/recordings/:id`. */
export const RecordingMarker = Schema.Struct({
  t: Schema.Number,
  kind: Schema.String,
  label: Schema.String,
  ok: Schema.Boolean,
  durationMs: Schema.optional(Schema.NullOr(Schema.Number)),
  error: Schema.optional(Schema.String),
  /** Screenshot artifact filename referenced by this marker. */
  artifact: Schema.optional(Schema.String),
  actor: Schema.optional(Schema.Literals(["human", "agent", "system"])),
  geometry: Schema.optional(InteractionGeometry)
})
export type RecordingMarker = typeof RecordingMarker.Type

/** One CPU/memory reading of a session's simulator in `GET /api/sessions/:id/vitals`. */
export const VitalsSample = Schema.Struct({
  t: Schema.Number,
  /** Percent of one CPU core (can exceed 100 on multi-core use). */
  cpu: Schema.Number,
  memBytes: Schema.Number,
  /** iOS app the reading belongs to (bundle id, or "SpringBoard" on the home screen). */
  app: Schema.optional(Schema.String)
})
export type VitalsSample = typeof VitalsSample.Type

/** `GET /api/recordings/:id` response; newer hosts may embed screenshots. */
export const RecordingDetail = Schema.Struct({
  recording: RecordingMeta,
  markers: Schema.Array(RecordingMarker),
  screenshots: Schema.optional(Schema.Array(Screenshot)),
  /** CPU/memory samples captured while recording (`t` = ms since recording start). */
  vitals: Schema.optional(Schema.Array(VitalsSample))
})
export type RecordingDetail = typeof RecordingDetail.Type

/** `GET /api/recordings` response wrapper. */
export const RecordingsList = Schema.Struct({
  recordings: Schema.Array(RecordingMeta)
})
export type RecordingsList = typeof RecordingsList.Type

/** `GET /api/recordings/storage` response. */
export const RecordingStorageStats = Schema.Struct({
  videoBytes: Schema.Number,
  metadataBytes: Schema.Number,
  videoCount: Schema.Number,
  totalCount: Schema.Number
})
export type RecordingStorageStats = typeof RecordingStorageStats.Type

/** `DELETE /api/recordings/:id/video` response. */
export const DeleteRecordingVideoResult = Schema.Struct({
  ok: Schema.Boolean,
  id: Schema.String,
  freedBytes: Schema.Number
})
export type DeleteRecordingVideoResult = typeof DeleteRecordingVideoResult.Type

/** `POST /api/recordings/prune-videos` response. */
export const PruneVideosResult = Schema.Struct({
  ok: Schema.Boolean,
  prunedCount: Schema.Number,
  freedBytes: Schema.Number
})
export type PruneVideosResult = typeof PruneVideosResult.Type

/** Formats a byte count cleanly for storage summaries (e.g. `1.4 GB`, `12 MB`, `0 B`). */
export const formatBytes = (bytes: number): string => {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B"
  if (bytes >= 1024 ** 3) return `${(bytes / 1024 ** 3).toFixed(1)} GB`
  if (bytes >= 1024 ** 2) return `${(bytes / 1024 ** 2).toFixed(bytes >= 10 * 1024 ** 2 ? 0 : 1)} MB`
  if (bytes >= 1024) return `${(bytes / 1024).toFixed(0)} KB`
  return `${Math.round(bytes)} B`
}

export const IdleTimeout = Schema.Literals(["10m", "30m", "1h", "off"])
export type IdleTimeout = typeof IdleTimeout.Type

export const idleTimeoutSeconds = (idle: IdleTimeout): number | null =>
  idle === "10m" ? 600 : idle === "30m" ? 1800 : idle === "1h" ? 3600 : null

/** `POST /api/sessions` body. */
export const StartSessionRequest = Schema.Struct({
  platform: Platform,
  templateId: Schema.String,
  name: Schema.NullOr(Schema.String),
  idleTimeoutSec: Schema.NullOr(Schema.Number),
  record: Schema.optional(Schema.Boolean),
  /** Keep the cloned simulator / writable AVD on stop and resume it on the next lease with the same name. */
  persist: Schema.optional(Schema.Boolean),
  /** Return the booting session at once instead of waiting for the device to be ready. */
  async: Schema.optional(Schema.Boolean)
})
export type StartSessionRequest = typeof StartSessionRequest.Type

/** `POST /api/sessions/:id/input` body. Coordinates are 0..1 of the screen. */
export const DeviceInput = Schema.Union([
  Schema.TaggedStruct("tap", { x: Schema.Number, y: Schema.Number }),
  Schema.TaggedStruct("swipe", {
    x1: Schema.Number,
    y1: Schema.Number,
    x2: Schema.Number,
    y2: Schema.Number,
    durationMs: Schema.optional(Schema.Number)
  }),
  Schema.TaggedStruct("text", { text: Schema.String }),
  Schema.TaggedStruct("key", {
    key: Schema.String,
    modifiers: Schema.optional(Schema.Array(Schema.String))
  }),
  Schema.TaggedStruct("button", { button: Schema.Literals(["home", "back", "rotate", "app_switcher", "lock"]) })
])
export type DeviceInput = typeof DeviceInput.Type

/** Frames pushed over `/api/ws`. */
export type HostEvent =
  | { readonly type: "session.updated"; readonly session: Session }
  | { readonly type: "session.removed"; readonly id: string }
  | { readonly type: "activity"; readonly entry: ActivityEntry }
  | { readonly type: "screenshot"; readonly screenshot: Screenshot }
  | { readonly type: "devices.changed" }

export class ApiError extends Schema.TaggedError<ApiError>()("ApiError", {
  reason: Schema.String,
  status: Schema.optional(Schema.Number)
}) {}

/** True when the host answered 404 (or a test double reported a missing row). */
export const isNotFoundApiError = (error: ApiError): boolean =>
  error.status === 404 || /\b404\b|\bnot found\b|\bno (?:session|recording)\b/i.test(error.reason)

/** True when the host rejected the saved bearer token. */
export const isUnauthorizedApiError = (error: ApiError): boolean =>
  error.status === 401 || error.status === 403 || /\b40[13]\b|\bunauthorized\b/i.test(error.reason)

export const HostTag = Query.Tag("host")
export const SessionsTag = Query.Tag("sessions")
export const DevicesTag = Query.Tag("devices")
export const ScreenshotsTag = Query.Tag("screenshots")
export const RecordingsTag = Query.Tag("recordings")

/** EAS build an app was installed from (sent by `mote ensure`). */
export const AppBuildInfo = Schema.Struct({
  buildUrl: Schema.optional(Schema.String),
  easBuildId: Schema.optional(Schema.String),
  gitCommit: Schema.optional(Schema.String),
  appVersion: Schema.optional(Schema.String),
  appBuildVersion: Schema.optional(Schema.String),
  profile: Schema.optional(Schema.String),
  channel: Schema.optional(Schema.String)
})
export type AppBuildInfo = typeof AppBuildInfo.Type

/** One installed user app in `GET /api/sessions/:id/apps`. */
export const SessionApp = Schema.Struct({
  id: Schema.String,
  name: Schema.optional(Schema.String),
  version: Schema.optional(Schema.String),
  build: Schema.optional(Schema.String),
  easBuild: Schema.optional(AppBuildInfo)
})
export type SessionApp = typeof SessionApp.Type

/** Explicit simulator orientation values accepted by `POST /api/sessions/:id/rotate`. */
export const DeviceOrientation = Schema.Literals([
  "portrait",
  "portraitUpsideDown",
  "landscapeLeft",
  "landscapeRight"
])
export type DeviceOrientation = typeof DeviceOrientation.Type

export const isLandscapeOrientation = (orientation: string | undefined): boolean =>
  orientation === "landscapeLeft" || orientation === "landscapeRight"

/** iOS color filter modes accepted by `POST /api/sessions/:id/device`. */
export const ColorFilter = Schema.Literals([
  "off",
  "grayscale",
  "deuteranopia",
  "protanopia",
  "tritanopia"
])
export type ColorFilter = typeof ColorFilter.Type

/** Live device settings reported by `GET /api/sessions/:id/device`. */
export const DeviceSettings = Schema.Struct({
  appearance: Schema.optional(Schema.String),
  textSize: Schema.optional(Schema.String),
  largerA11ySizes: Schema.optional(Schema.Boolean),
  increaseContrast: Schema.optional(Schema.Boolean),
  reduceMotion: Schema.optional(Schema.Boolean),
  reduceTransparency: Schema.optional(Schema.Boolean),
  showBorders: Schema.optional(Schema.Boolean),
  colorFilter: Schema.optional(Schema.String),
  voiceOver: Schema.optional(Schema.Boolean),
  liquidGlassOpacity: Schema.optional(Schema.Number),
  orientation: Schema.optional(Schema.String),
  orientationLocked: Schema.optional(Schema.Boolean),
  foldable: Schema.optional(Schema.Boolean),
  posture: Schema.optional(Schema.String),
  hingeAngle: Schema.optional(Schema.Number),
  activeDisplay: Schema.optional(Schema.String),
  displayId: Schema.optional(Schema.Number),
  outerResolution: Schema.optional(Schema.String),
  innerResolution: Schema.optional(Schema.String)
})
export type DeviceSettings = typeof DeviceSettings.Type

/** `GET /api/sessions/:id/device` response. */
export const DeviceSettingsResponse = Schema.Struct({
  ok: Schema.Boolean,
  sessionId: Schema.String,
  platform: Schema.String,
  settings: DeviceSettings
})
export type DeviceSettingsResponse = typeof DeviceSettingsResponse.Type

/** `POST /api/sessions/:id/device` request body. */
export const DeviceOverridesPatch = Schema.Struct({
  appearance: Schema.optional(Schema.Literals(["light", "dark"])),
  textSize: Schema.optional(Schema.String),
  largerA11ySizes: Schema.optional(Schema.Literals(["on", "off"])),
  increaseContrast: Schema.optional(Schema.Literals(["on", "off"])),
  reduceMotion: Schema.optional(Schema.Literals(["on", "off"])),
  reduceTransparency: Schema.optional(Schema.Literals(["on", "off"])),
  showBorders: Schema.optional(Schema.Literals(["on", "off"])),
  colorFilter: Schema.optional(ColorFilter),
  voiceOver: Schema.optional(Schema.Literals(["on", "off"])),
  liquidGlass: Schema.optional(Schema.Union([Schema.String, Schema.Number])),
  orientation: Schema.optional(DeviceOrientation),
  location: Schema.optional(Schema.String),
  posture: Schema.optional(FoldablePosture),
  hingeAngle: Schema.optional(Schema.Union([Schema.String, Schema.Number]))
})
export type DeviceOverridesPatch = typeof DeviceOverridesPatch.Type

/** `POST /api/sessions/:id/device` response. */
export const DeviceOverridesResponse = Schema.Struct({
  ok: Schema.Boolean,
  sessionId: Schema.String,
  platform: Schema.String,
  overrides: Schema.Array(Schema.String),
  posture: Schema.optional(Schema.String),
  hingeAngle: Schema.optional(Schema.Number),
  activeDisplay: Schema.optional(Schema.String),
  displayId: Schema.optional(Schema.Number),
  resolution: Schema.optional(Schema.String),
  outerResolution: Schema.optional(Schema.String),
  innerResolution: Schema.optional(Schema.String)
})
export type DeviceOverridesResponse = typeof DeviceOverridesResponse.Type

/** `POST /api/sessions/:id/rotate` response. */
export const RotateResponse = Schema.Struct({
  ok: Schema.Boolean,
  sessionId: Schema.String,
  platform: Schema.String,
  orientation: Schema.optional(Schema.String)
})
export type RotateResponse = typeof RotateResponse.Type

/** `POST /api/sessions/:id/shake` response. */
export const ShakeResponse = Schema.Struct({
  ok: Schema.Boolean,
  sessionId: Schema.String,
  platform: Schema.String
})
export type ShakeResponse = typeof ShakeResponse.Type

/** `POST /api/sessions/:id/status-bar` request body. */
export const StatusBarOverride = Schema.Struct({
  action: Schema.optional(Schema.Literals(["list", "clear", "override"])),
  time: Schema.optional(Schema.String),
  dataNetwork: Schema.optional(Schema.String),
  wifiMode: Schema.optional(Schema.String),
  wifiBars: Schema.optional(Schema.String),
  cellularMode: Schema.optional(Schema.String),
  cellularBars: Schema.optional(Schema.String),
  operatorName: Schema.optional(Schema.String),
  batteryState: Schema.optional(Schema.String),
  batteryLevel: Schema.optional(Schema.String)
})
export type StatusBarOverride = typeof StatusBarOverride.Type

/** `GET`/`POST`/`DELETE /api/sessions/:id/status-bar` response. */
export const StatusBarResponse = Schema.Struct({
  ok: Schema.Boolean,
  sessionId: Schema.String,
  action: Schema.String,
  output: Schema.optional(Schema.String)
})
export type StatusBarResponse = typeof StatusBarResponse.Type

/** `GET /api/sessions/:id/display-info` response. */
export const DisplayInfoResponse = Schema.Struct({
  ok: Schema.Boolean,
  sessionId: Schema.String,
  platform: Schema.String,
  displayInfo: Schema.NullOr(Schema.Record(Schema.String, Schema.Unknown))
})
export type DisplayInfoResponse = typeof DisplayInfoResponse.Type

