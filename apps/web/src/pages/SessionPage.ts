/**
 * Live Session Detail (`/app/sessions/:id`): header with timer and actions, the
 * framed live viewport (`/api/sessions/:id/stream`) with tap, drag-to-swipe
 * and keyboard input in Interact mode, the control bar, and the Inspector
 * (Activity, Screenshots, Connect). Mobile gets a full-bleed viewport, an icon
 * bar and segmented tabs.
 */
import { trackEvent, trackOnce } from "../analytics.ts"
import { getClientId } from "../api/clientIdentity.ts"
import { ScreenshotLightbox, type ScreenshotLightboxItem } from "../components/ScreenshotLightbox.ts"
import { SkeletonText } from "../ui/skeleton.ts"
import { VitalsPanel } from "../ui/vitalsChart.ts"
import { Clock, Effect, Layer, Queue, Schema, Stream } from "effect"
import { AsyncResult } from "effect/reactivity"
import { Command, Component, Head, Mount, Subscription, UiSchema } from "effect/ui"
import { Html, HtmlCommand, HtmlSubscription } from "effect/ui/html"
import { makeTabs } from "effect/ui/kit"
import {
  ApplyDeviceOverrides,
  CheckRecordingReady,
  ClearStatusBar,
  CopyText,
  FetchSessionLogs,
  GetDeviceSettings,
  GetDisplayInfo,
  InstallAppFile,
  InstallAppUrl,
  OverrideStatusBar,
  RenameSession,
  RotateDevice,
  SendInput,
  SendWsButton,
  SendWsKey,
  SendWsPointer,
  SendWsText,
  SetSessionPersist,
  ShakeDevice,
  StopSession,
  TakeScreenshot,
  Wait
} from "../api/commands.ts"
import { activeDomain, artifactThumbnailUrl, getActiveHost, LOCALHOST_HOST, logsWsUrl, mediaUrl, videoWsUrl } from "../api/host.ts"
import { createLogStreamClient, type LogStreamEvent } from "../api/logStream.ts"
import { GetHost, GetSessionApps, GetSessionVitals, ListRecordings, LiveActivity, LiveScreenshots, LiveSession } from "../api/queries.ts"
import {
  createVideoStreamPlayer,
  isVideoWsInputReady,
  keyNameToHidCode,
  registerVideoPlayer,
  sendVideoWsMultiTouch,
  sendVideoWsPointer,
  sendVideoWsQuality,
  sendVideoWsScroll,
  setVideoWsAdaptive,
  type VideoPlayerEvent
} from "../api/videoPlayer.ts"
import {
  type ActivityEntry,
  type ApiError,
  ColorFilter,
  type DeviceLogEntry,
  DeviceInput,
  DeviceOrientation,
  DeviceOverridesPatch,
  DeviceSettings,
  type HostConnection,
  type HostHealth,
  type HostInfo,
  InteractionGeometry,
  isLandscapeOrientation,
  isNotFoundApiError,
  isUnauthorizedApiError,
  LogLevel,
  type LiveInteractionEvent,
  type Screenshot,
  type SessionApp,
  type VitalsSample,
  type Session
} from "../domain.ts"
import { DeviceControlsPopover } from "../components/DeviceControlsPopover.ts"
import { AppNavigation, AppRoute } from "../routes.ts"
import { defaultViewerZoom } from "../viewport.ts"
import { takeInteractOnOpen } from "../interactOnOpen.ts"
import {
  INTERACTION_OVERLAY_DURATION_MS,
  InteractionOverlay,
  type InteractionOverlayItem,
  SCREENSHOT_FRAME_DURATION_MS,
  SNAPSHOT_FRAME_DURATION_MS,
  StageStatusPills
} from "../components/InteractionOverlay.ts"

const LIVE_SNAPSHOT_BURST_GAP_MS = 1200
import { SimulatorRail } from "../components/SimulatorRail.ts"
import {
  LiveQualityMenu,
  PlaybackQuality,
  readStoredLiveAdaptive,
  readStoredLiveQuality,
  storeLiveAdaptive,
  storeLiveQuality
} from "../components/PlaybackMenu.ts"
import { AgentBadge, GitBadge } from "../ui/badges.ts"
import { Icon, PlatformIcon } from "../ui/icons.ts"
import { ActivityIcon, formatInteractionDuration, getInteractionLevel } from "../ui/activity.ts"
import {
  attachSnippet,
  clock,
  deviceLabel,
  duration,
  EmptyState,
  formatDelta,
  isFoldableDeviceName,
  isTabletDeviceName,
  longClock,
  StatusPill,
  timeOfDay
} from "../ui/parts.ts"

export { getInteractionLevel } from "../ui/activity.ts"

export const ViewMode = Schema.Literals(["view", "interact"])
export type ViewMode = typeof ViewMode.Type
export const InspectorTab = Schema.Literals(["activity", "screenshots", "performance", "connect"])
export type InspectorTab = typeof InspectorTab.Type
export const StreamTransport = Schema.Literals(["ws", "mjpeg"])
export type StreamTransport = typeof StreamTransport.Type
export const StreamCodec = Schema.Literals(["h264", "jpeg"])
export type StreamCodec = typeof StreamCodec.Type
const DeviceButton = Schema.Literals(["home", "back", "rotate", "app_switcher", "lock"])

const InspectorTabs = makeTabs({ value: InspectorTab })
const Box = Schema.Struct({ left: Schema.Number, top: Schema.Number, width: Schema.Number, height: Schema.Number })
type BoxValue = typeof Box.Type

const Drag = Schema.Struct({
  pointerId: Schema.Number,
  startX: Schema.Number,
  startY: Schema.Number,
  currentX: Schema.Number,
  currentY: Schema.Number,
  startedAt: Schema.Number,
  maxDistance: Schema.Number,
  box: Schema.NullOr(Box),
  wsLive: Schema.Boolean,
  /** Sampled client-space pointer positions, flattened `[x0, y0, x1, y1, …]`. */
  path: Schema.Array(Schema.Number)
})
type DragState = typeof Drag.Type

/** Max sampled points kept for the live drag trace (oldest are dropped). */
export const DRAG_PATH_MAX_POINTS = 240
/** Minimum pointer travel (CSS px) between sampled drag-trace points. */
export const DRAG_PATH_MIN_STEP_PX = 2

/** Appends a pointer sample to a flattened drag path, skipping sub-pixel jitter. */
export const appendDragPathPoint = (path: ReadonlyArray<number>, x: number, y: number): ReadonlyArray<number> => {
  const n = path.length
  if (n >= 2 && Math.hypot(x - path[n - 2]!, y - path[n - 1]!) < DRAG_PATH_MIN_STEP_PX) return path
  const next = n >= DRAG_PATH_MAX_POINTS * 2 ? path.slice(2) : path.slice()
  next.push(x, y)
  return next
}

/**
 * Builds a smooth SVG path through the points (Catmull-Rom → cubic Bézier), so
 * the drag preview traces the actual gesture instead of a straight chord.
 */
export const smoothDragPathD = (points: ReadonlyArray<{ readonly x: number; readonly y: number }>): string => {
  if (points.length === 0) return ""
  const f = (n: number) => n.toFixed(1)
  const first = points[0]!
  if (points.length === 1) return `M ${f(first.x)} ${f(first.y)}`
  let d = `M ${f(first.x)} ${f(first.y)}`
  for (let i = 0; i < points.length - 1; i++) {
    const p0 = points[Math.max(0, i - 1)]!
    const p1 = points[i]!
    const p2 = points[i + 1]!
    const p3 = points[Math.min(points.length - 1, i + 2)]!
    const c1x = p1.x + (p2.x - p0.x) / 6
    const c1y = p1.y + (p2.y - p0.y) / 6
    const c2x = p2.x - (p3.x - p1.x) / 6
    const c2y = p2.y - (p3.y - p1.y) / 6
    d += ` C ${f(c1x)} ${f(c1y)} ${f(c2x)} ${f(c2y)} ${f(p2.x)} ${f(p2.y)}`
  }
  return d
}

/** Minimum pointer travel in CSS pixels before a press becomes a swipe. */
export const SWIPE_MIN_DISTANCE_PX = 8
export const SWIPE_MIN_DURATION_MS = 120
export const SWIPE_MAX_DURATION_MS = 1500
export const LOG_LINES = 200
export const MAX_LOG_ENTRIES = 1000
export const LOG_POLL_MS = 3_000
export const ZOOM_MIN = 50
export const ZOOM_MAX = 200
export const ZOOM_STEP = 25
export const DEFAULT_SCREEN_ASPECT_RATIO = 9 / 19.5
export const TAP_FEEDBACK_MS = 900
export const INPUT_PILL_MS = 1100
/** Reopen the MJPEG stream before Cloudflare Tunnel's ~100s response timeout. */
export const STREAM_REFRESH_MS = 75_000
/** Delay before reopening a dropped stream. */
export const STREAM_RETRY_MS = 1_000
/**
 * Live interaction frames arrive over WebSocket immediately, while the H.264
 * video pipeline adds ~350ms of encode/decode latency. Hold live overlays for
 * the same window so they land on the matching video frame. Tests run without
 * delay so overlay assertions stay instant and deterministic.
 */
/** Activity rows rendered per page in the session rail. */
export const ACTIVITY_PAGE_SIZE = 50

export const LIVE_OVERLAY_DELAY_MS =
  import.meta.env.MODE === "test" || Boolean(import.meta.env.VITEST) ? 0 : 350
/** How often to poll the recording endpoint once a session stops. */
export const RECORDING_PROBE_INTERVAL_MS = 600
export const RECORDING_PROBE_MAX_ATTEMPTS = 3
const MAX_INPUT_PILL_TEXT = 26
/** Width/height parsed from a resolution like `1206×2622`, or `null` if malformed. */
const parseScreenDimensions = (resolution: string | null | undefined) => {
  if (resolution === null || resolution === undefined) return null
  const match = resolution.match(/(\d+(?:\.\d+)?)\s*[×xX*]\s*(\d+(?:\.\d+)?)/)
  if (match === null) return null
  const width = Number(match[1])
  const height = Number(match[2])
  if (!Number.isFinite(width) || !Number.isFinite(height) || width <= 0 || height <= 0) return null
  return { width, height }
}

/** Width/height aspect ratio parsed from a resolution like `1206×2622`. */
export const screenAspectRatio = (resolution: string | null | undefined): number => {
  const dimensions = parseScreenDimensions(resolution)
  return dimensions === null ? DEFAULT_SCREEN_ASPECT_RATIO : dimensions.width / dimensions.height
}

/** The tap coordinate/action pill, in device pixels when resolution is known. */
export const tapPillLabel = (resolution: string | null | undefined, x: number, y: number): string => {
  const dimensions = parseScreenDimensions(resolution)
  return dimensions === null
    ? `tap · (${Math.round(x * 100)}%, ${Math.round(y * 100)}%)`
    : `tap · (${Math.round(x * dimensions.width)}, ${Math.round(y * dimensions.height)})`
}

const keyPillLabel = (key: string): string => {
  const labels: Record<string, string> = {
    enter: "Enter",
    backspace: "Backspace",
    delete: "Delete",
    tab: "Tab",
    escape: "Esc",
    space: "Space",
    up: "↑",
    down: "↓",
    left: "←",
    right: "→"
  }
  return `key ${labels[key] ?? key.charAt(0).toUpperCase() + key.slice(1)}`
}

const textPillLabel = (text: string): string => {
  const compact = text.replace(/[\r\n\t]+/g, " ")
  const clipped = compact.length > MAX_INPUT_PILL_TEXT ? `${compact.slice(0, MAX_INPUT_PILL_TEXT - 1)}…` : compact
  return `type "${clipped}"`
}

const buttonPillLabel = (button: "home" | "back" | "rotate" | "app_switcher" | "lock"): string =>
  button === "app_switcher" ? "App Switcher" : button.charAt(0).toUpperCase() + button.slice(1)

export type LogLineTone = "error" | "warn" | "normal"

/** Highlights Android/iOS error and warning lines in the Logs drawer. */
export const logLineTone = (line: string): LogLineTone => {
  if (/(?:^|\s)E\/|\bERROR\b|\bFATAL\b/i.test(line)) return "error"
  if (/(?:^|\s)W\/|\bWARN(?:ING)?\b/i.test(line)) return "warn"
  return "normal"
}

export const LogRow = Schema.Struct({
  id: Schema.Number,
  ts: Schema.String,
  level: LogLevel,
  tag: Schema.String,
  message: Schema.String,
  raw: Schema.String
})
export type LogRow = typeof LogRow.Type

export const formatLogEntryLine = (entry: DeviceLogEntry): string => {
  const prefix = [entry.ts, entry.level.toUpperCase(), entry.tag].filter((part) => part.length > 0).join(" ")
  return prefix.length > 0 ? `${prefix}: ${entry.message}` : entry.message
}

export const filterLogRows = (rows: ReadonlyArray<LogRow>, query: string): ReadonlyArray<LogRow> => {
  const needle = query.trim().toLowerCase()
  if (needle.length === 0) return rows
  return rows.filter(
    (row) =>
      row.raw.toLowerCase().includes(needle) ||
      row.tag.toLowerCase().includes(needle) ||
      row.message.toLowerCase().includes(needle) ||
      row.level.toLowerCase().includes(needle)
  )
}

/** True when a dropped filename looks like an installable `.apk`, `.tar.gz`, `.tgz`, or `.zip`. */
export const isInstallableAppFilename = (filename: string): boolean =>
  /\.(?:apk|tar\.gz|tgz|zip)$/i.test(filename.trim())

const logLevelFromLine = (line: string): LogLevel => {
  const tone = logLineTone(line)
  if (tone === "error") return "error"
  if (tone === "warn") return "warn"
  return "info"
}

export const SessionMessage = UiSchema.TaggedEnum({
  Ticked: { now: Schema.Number },
  PickedMode: { mode: ViewMode },
  PickedTab: { tab: InspectorTab },
  ToggledFailedOnly: {},
  ShowedEarlierActivity: {},
  OpenedLightbox: { id: Schema.String },
  ClosedLightbox: {},
  PressedScreen: { pointerId: Schema.Number, x: Schema.Number, y: Schema.Number, at: Schema.Number },
  MovedScreen: { pointerId: Schema.Number, x: Schema.Number, y: Schema.Number },
  ReleasedScreen: { pointerId: Schema.Number, x: Schema.Number, y: Schema.Number, at: Schema.Number },
  CanceledScreen: { pointerId: Schema.Number },
  MeasuredScreen: { pointerId: Schema.Number, box: Schema.NullOr(Box) },
  MeasuredRelease: {
    pointerId: Schema.Number,
    x: Schema.Number,
    y: Schema.Number,
    at: Schema.Number,
    box: Schema.NullOr(Box)
  },
  PressedKey: { key: Schema.String },
  PressedText: { text: Schema.String },
  FocusedScreen: {},
  BlurredScreen: {},
  ToggledTextBar: {},
  UpdatedTextDraft: { value: Schema.String },
  SubmittedTextDraft: {},
  SentTextDraft: {},
  ClickedDeviceButton: { button: DeviceButton },
  FallbackHttpInput: { input: DeviceInput, clearDraft: Schema.optional(Schema.Boolean) },
  SentInput: {},
  FailedInput: { reason: Schema.String },
  ExpiredTap: { seq: Schema.Number },
  ExpiredInputPill: { seq: Schema.Number },
  ClickedScreenshot: {},
  SucceededScreenshot: { name: Schema.String },
  FailedScreenshot: { reason: Schema.String },
  ToggledFullscreen: {},
  ClickedZoomIn: {},
  ClickedZoomOut: {},
  ClickedZoomReset: {},
  PressedEscape: {},
  ClickedStop: {},
  SucceededStopSession: {},
  FailedStopSession: { reason: Schema.String },
  RedirectedToRecording: {},
  SessionStopped: {},
  ProbeRecording: { attempt: Schema.Number },
  RecordingProbeFailed: { attempt: Schema.Number },
  ClickedCopy: { text: Schema.String, label: Schema.String },
  CopiedText: { ok: Schema.Boolean, label: Schema.String },
  ExpiredNotice: { seq: Schema.Number },
  FailedStream: {},
  LoadedStream: {},
  RefreshedStream: {},
  RetriedStream: {},
  VideoStreamConnecting: {},
  VideoStreamLive: {
    codec: StreamCodec,
    fps: Schema.Number,
    latencyMs: Schema.NullOr(Schema.Number),
    latencyHistory: Schema.Array(Schema.Number)
  },
  VideoStreamFallback: {},
  ToggledQualityMenu: {},
  ClosedQualityMenu: {},
  PickedStreamQuality: { quality: PlaybackQuality },
  ToggledStreamAdaptive: {},
  AdaptiveQualityChanged: { quality: PlaybackQuality },
  ToggledLogs: {},
  RefreshedLogs: {},
  LoadedLogs: { lines: Schema.Array(Schema.String), updatedAt: Schema.Number },
  FailedLogs: { reason: Schema.String },
  LogsWsConnecting: {},
  LogsWsConnected: {},
  LogsWsEntry: {
    ts: Schema.String,
    level: LogLevel,
    tag: Schema.String,
    message: Schema.String
  },
  LogsWsFallback: { reason: Schema.String },
  UpdatedLogsFilter: { value: Schema.String },
  ClearedLogs: {},
  ToggledInstallBar: {},
  UpdatedInstallUrlDraft: { value: Schema.String },
  SubmittedInstallUrl: {},
  EnteredStageDrop: {},
  LeftStageDrop: {},
  DroppedAppFile: { file: Schema.instanceOf(File) },
  SucceededInstall: { label: Schema.String, bundleId: Schema.optional(Schema.String) },
  FailedInstall: { reason: Schema.String },
  StartedRename: { name: Schema.String },
  UpdatedRenameDraft: { name: Schema.String },
  SubmittedRename: {},
  CanceledRename: {},
  SucceededRename: { name: Schema.String },
  FailedRename: { reason: Schema.String },
  ToggledPersist: { persist: Schema.Boolean },
  SucceededPersist: { persist: Schema.Boolean },
  FailedPersist: { reason: Schema.String },
  ToggledOverlays: {},
  ToggledDeviceControls: {},
  ClosedDeviceControls: {},
  RefreshedDeviceSettings: {},
  LoadedDeviceSettings: { settings: DeviceSettings },
  FailedDeviceSettings: { reason: Schema.String },
  LoadedDisplayInfo: { info: Schema.NullOr(Schema.Record(Schema.String, Schema.Unknown)) },
  RequestedRotate: { orientation: Schema.optional(DeviceOrientation) },
  SucceededRotate: { orientation: Schema.optional(Schema.String) },
  FailedDeviceAction: { reason: Schema.String },
  RequestedShake: {},
  SucceededShake: {},
  AppliedDeviceOverride: { patch: DeviceOverridesPatch },
  SucceededDeviceOverride: { patch: DeviceOverridesPatch },
  UpdatedLiquidGlassDraft: { value: Schema.Number },
  UpdatedHingeAngleDraft: { value: Schema.Number },
  UpdatedStatusBarTime: { value: Schema.String },
  UpdatedStatusBarBattery: { value: Schema.String },
  UpdatedStatusBarWifi: { value: Schema.String },
  RequestedStatusBarPreset: {},
  RequestedStatusBarApply: {},
  RequestedStatusBarClear: {},
  SucceededStatusBar: { message: Schema.String },
  UpdatedLocationDraft: { value: Schema.String },
  RequestedLocationApply: {},
  RequestedLocationClear: {},
  ReceivedInteraction: {
    ts: Schema.Number,
    action: Schema.String,
    summary: Schema.String,
    actor: Schema.optional(Schema.String),
    geometry: Schema.optional(InteractionGeometry)
  },
  ExpiredInteraction: { id: Schema.String }
})
export type SessionMessage = typeof SessionMessage.Type

const Notice = Schema.Struct({ text: Schema.String, tone: Schema.Literals(["ok", "error"]), seq: Schema.Number })
const LiveInteractionEntry = Schema.Struct({
  id: Schema.String,
  action: Schema.String,
  summary: Schema.String,
  actor: Schema.optional(Schema.String),
  geometry: Schema.optional(InteractionGeometry),
  at: Schema.Number,
  durationMs: Schema.Number
})

const SessionModel = Schema.Struct({
  now: Schema.Number,
  mode: ViewMode,
  tab: InspectorTab,
  failedOnly: Schema.Boolean,
  /** How many of the newest activity rows the rail renders; "Show earlier" pages back. */
  activityLimit: Schema.Number,
  landscape: Schema.Boolean,
  fullscreen: Schema.Boolean,
  /** Live viewport zoom percentage (50–200, 100 = fit). */
  zoom: Schema.Number,
  /** Whether agent/user interaction overlays are rendered on the live screen. */
  overlaysEnabled: Schema.Boolean,
  /** Short-lived active live interaction overlays from video WS text frames. */
  interactions: Schema.Array(LiveInteractionEntry),
  nextInteractionId: Schema.Number,
  /** The last tap, as fractions of the screen, for the ripple. */
  tap: Schema.NullOr(Schema.Struct({ x: Schema.Number, y: Schema.Number, seq: Schema.Number })),
  /** The transient input pill shown near the bottom of the device viewport. */
  inputPill: Schema.NullOr(Schema.Struct({ label: Schema.String, seq: Schema.Number })),
  /** The in-progress pointer gesture, for drag preview and tap-vs-swipe. */
  drag: Schema.NullOr(Drag),
  stageFocused: Schema.Boolean,
  textBarOpen: Schema.Boolean,
  textDraft: Schema.String,
  notice: Schema.NullOr(Notice),
  stopping: Schema.Boolean,
  finalizing: Schema.Boolean,
  finalizingAttempts: Schema.Number,
  capturing: Schema.Boolean,
  stream: Schema.Literals(["loading", "live", "failed"]),
  streamTransport: StreamTransport,
  streamCodec: Schema.NullOr(StreamCodec),
  streamFps: Schema.Number,
  streamLatencyMs: Schema.NullOr(Schema.Number),
  streamLatencyHistory: Schema.Array(Schema.Number),
  streamQuality: PlaybackQuality,
  streamAdaptive: Schema.Boolean,
  activeStreamQuality: Schema.NullOr(PlaybackQuality),
  qualityMenuOpen: Schema.Boolean,
  /** Cache-busting counter; bumped whenever the MJPEG stream reconnects. */
  streamAttempt: Schema.Number,
  logsOpen: Schema.Boolean,
  logs: Schema.Array(LogRow),
  logsNextSeq: Schema.Number,
  logsFilter: Schema.String,
  logsWsState: Schema.Literals(["idle", "connecting", "live"]),
  logsWsFallback: Schema.Boolean,
  logsLoading: Schema.Boolean,
  logsUnavailable: Schema.Boolean,
  logsError: Schema.NullOr(Schema.String),
  logsUpdatedAt: Schema.NullOr(Schema.Number),
  dropActive: Schema.Boolean,
  installBarOpen: Schema.Boolean,
  installUrlDraft: Schema.String,
  installing: Schema.Boolean,
  installingLabel: Schema.NullOr(Schema.String),
  renaming: Schema.Boolean,
  renameDraft: Schema.String,
  deviceControlsOpen: Schema.Boolean,
  /** Panel opened before the simulator finished booting; load settings once it is running. */
  deviceControlsWaiting: Schema.Boolean,
  deviceSettings: DeviceSettings,
  deviceSettingsLoading: Schema.Boolean,
  deviceSettingsError: Schema.NullOr(Schema.String),
  deviceApplying: Schema.Boolean,
  displayInfo: Schema.NullOr(Schema.Record(Schema.String, Schema.Unknown)),
  liquidGlassDraft: Schema.Number,
  hingeAngleDraft: Schema.Number,
  statusBarTime: Schema.String,
  statusBarBattery: Schema.String,
  statusBarWifi: Schema.String,
  locationDraft: Schema.String,
  lightboxShotId: Schema.NullOr(Schema.String)
})
type Model = typeof SessionModel.Type

const effectiveStreamTransport = (model: Model, _host: HostHealth | null): StreamTransport =>
  model.streamTransport === "ws" ? "ws" : "mjpeg"

const currentHostHealth = (hostQuery: AsyncResult.AsyncResult<HostInfo, unknown>): HostHealth | null =>
  AsyncResult.isSuccess(hostQuery) ? hostQuery.value.health : null

const useLogsWs = (model: Model, host: HostHealth | null, ended: boolean): boolean =>
  host?.capabilities?.logsWs === true && !ended && !model.logsWsFallback

const canUseWsInput = (model: Model, host: HostHealth | null, sessionId: string): boolean =>
  host?.capabilities?.wsInput === true &&
  effectiveStreamTransport(model, host) === "ws" &&
  isVideoWsInputReady(sessionId)

/**
 * True when `AttachDirectScreenInput` is already streaming this gesture over the
 * video WebSocket. The model path must then only drive preview/feedback and never
 * send input itself, or every down/move/up reaches the daemon twice (Android turns
 * the orphan second "up" into an extra `input tap`).
 */
const directInputOwnsGesture = (model: Model, host: HostHealth | null, sessionId: string): boolean =>
  model.mode === "interact" &&
  effectiveStreamTransport(model, host) === "ws" &&
  isVideoWsInputReady(sessionId)

const Screen = Html.ref("SessionScreen", "div")

type VideoPlayerStreamEvent =
  | VideoPlayerEvent
  | { readonly _tag: "interaction"; readonly event: LiveInteractionEvent }
  | { readonly _tag: "adaptive"; readonly quality: PlaybackQuality }

type LiveOverlayTimer = ReturnType<typeof setTimeout>

/** Queues a live overlay after the video-pipeline delay. */
export const scheduleLiveOverlay = (
  event: LiveInteractionEvent,
  pending: Set<LiveOverlayTimer>,
  emit: (event: LiveInteractionEvent) => void,
  delayMs: number = LIVE_OVERLAY_DELAY_MS
): void => {
  if (delayMs <= 0) {
    emit(event)
    return
  }
  const timer = setTimeout(() => {
    pending.delete(timer)
    emit(event)
  }, delayMs)
  pending.add(timer)
}

/** Cancels queued live overlay events when the player unmounts. */
export const clearPendingLiveOverlays = (pending: Set<LiveOverlayTimer>): void => {
  for (const timer of pending) clearTimeout(timer)
  pending.clear()
}

const HOME_INDICATOR_BAND_NORM = 0.94
const HID_EDGE_BOTTOM = 3
const WHEEL_LINE_HEIGHT_PX = 16

const clampUnit = (v: number): number => Math.min(1, Math.max(0, v))

const wheelDeltaToPixels = (delta: number, deltaMode: number, axisLengthPx: number): number => {
  if (!Number.isFinite(delta)) return 0
  const safeAxis = Number.isFinite(axisLengthPx) && axisLengthPx > 0 ? axisLengthPx : 1
  if (deltaMode === 1) return delta * WHEEL_LINE_HEIGHT_PX
  if (deltaMode === 2) return delta * safeAxis
  return delta
}

/**
 * Direct low-latency DOM input mount on the live screen container.
 *
 * When WS input is active in Interact mode, this dispatches pointerdown,
 * pointermove, pointerup, trackpad/wheel scroll, bottom-edge swipe-to-home
 * (iOS Face ID), and Alt+drag two-finger pinch/pan synchronously over the
 * WebSocket without waiting on async layout measurement or UI re-renders.
 * Falls back transparently to SessionPage's HTTP/MJPEG handlers when WS input
 * is unavailable.
 */
export const AttachDirectScreenInput = Mount.make(
  "AttachDirectScreenInput",
  {
    args: {
      sessionId: Schema.String,
      enabled: Schema.Boolean,
      platform: Schema.Literals(["ios", "android"])
    }
  },
  (screen: HTMLDivElement, initialArgs, changes) =>
    Effect.gen(function*() {
      const state = {
        sessionId: initialArgs.sessionId,
        enabled: initialArgs.enabled,
        platform: initialArgs.platform
      }

      const makeFingerDot = (): HTMLDivElement => {
        const dot = document.createElement("div")
        dot.setAttribute("aria-hidden", "true")
        dot.style.position = "absolute"
        dot.style.width = "22px"
        dot.style.height = "22px"
        dot.style.marginLeft = "-11px"
        dot.style.marginTop = "-11px"
        dot.style.borderRadius = "9999px"
        dot.style.background = "rgba(255, 255, 255, 0.45)"
        dot.style.border = "1.5px solid rgba(0, 0, 0, 0.5)"
        dot.style.boxShadow = "0 1px 4px rgba(0, 0, 0, 0.35)"
        dot.style.pointerEvents = "none"
        dot.style.zIndex = "25"
        dot.style.display = "none"
        screen.appendChild(dot)
        return dot
      }

      const dot1 = makeFingerDot()
      const dot2 = makeFingerDot()

      const showDot = (dot: HTMLDivElement, x: number, y: number): void => {
        dot.style.left = `${x * 100}%`
        dot.style.top = `${y * 100}%`
        dot.style.display = "block"
      }

      const hideDots = (): void => {
        dot1.style.display = "none"
        dot2.style.display = "none"
      }

      let activePointerId: number | null = null
      let activePointerType = ""
      let activeRect: DOMRect | null = null
      let activeEdge = 0
      let multiTouchActive = false
      let multiTouchPan = false
      let realMultiTouch = false
      let panOffsetX = 0
      let panOffsetY = 0
      let lastX = 0.5
      let lastY = 0.5
      const touchPointers = new Map<number, { x: number; y: number }>()

      const isDirectActive = (): boolean =>
        state.enabled && isVideoWsInputReady(state.sessionId)

      const releaseCaptureSafe = (pointerId: number): void => {
        try {
          if (screen.hasPointerCapture(pointerId)) {
            screen.releasePointerCapture(pointerId)
          }
        } catch {
          // Ignore if capture already released.
        }
      }

      const finishActiveGesture = (x: number, y: number): void => {
        if (realMultiTouch) {
          const pts = Array.from(touchPointers.values())
          const p1 = pts[0] ?? { x, y }
          const p2 = pts[1] ?? { x: lastX, y: lastY }
          for (const pid of touchPointers.keys()) releaseCaptureSafe(pid)
          touchPointers.clear()
          realMultiTouch = false
          activePointerId = null
          activePointerType = ""
          activeRect = null
          activeEdge = 0
          sendVideoWsMultiTouch(state.sessionId, "up", p1.x, p1.y, p2.x, p2.y)
          hideDots()
          return
        }
        if (activePointerId === null) return
        const pointerId = activePointerId
        const wasMulti = multiTouchActive
        const wasPan = multiTouchPan
        const edge = activeEdge
        activePointerId = null
        activePointerType = ""
        activeRect = null
        activeEdge = 0
        multiTouchActive = false
        multiTouchPan = false
        touchPointers.delete(pointerId)
        releaseCaptureSafe(pointerId)
        if (wasMulti) {
          const x2 = wasPan ? clampUnit(x + panOffsetX) : clampUnit(1 - x)
          const y2 = wasPan ? clampUnit(y + panOffsetY) : clampUnit(1 - y)
          sendVideoWsMultiTouch(state.sessionId, "up", x, y, x2, y2)
        } else {
          sendVideoWsPointer(state.sessionId, "up", x, y, edge, true)
        }
        hideDots()
      }

      const onPointerDown = (event: PointerEvent): void => {
        if (!isDirectActive()) return
        if (event.button > 0 && event.pointerType !== "touch") return
        const rect = activeRect ?? screen.getBoundingClientRect()
        if (rect.width <= 0 || rect.height <= 0) return

        const x = clampUnit((event.clientX - rect.left) / rect.width)
        const y = clampUnit((event.clientY - rect.top) / rect.height)
        lastX = x
        lastY = y

        // Real touchscreen: support native 1-finger drag + 2-finger pinch/pan.
        if (event.pointerType === "touch") {
          touchPointers.set(event.pointerId, { x, y })
          try {
            screen.setPointerCapture(event.pointerId)
          } catch {
            // Ignore capture errors on synthetic events.
          }

          if (touchPointers.size === 1) {
            const edge = state.platform === "ios" && y >= HOME_INDICATOR_BAND_NORM
              ? HID_EDGE_BOTTOM
              : 0
            if (!sendVideoWsPointer(state.sessionId, "down", x, y, edge, true)) {
              touchPointers.delete(event.pointerId)
              releaseCaptureSafe(event.pointerId)
              return
            }
            activePointerId = event.pointerId
            activePointerType = "touch"
            activeRect = rect
            activeEdge = edge
            multiTouchActive = false
            realMultiTouch = false
            hideDots()
          } else if (touchPointers.size === 2 && state.platform === "ios") {
            const [p1, p2] = Array.from(touchPointers.values())
            if (p1 && p2) {
              realMultiTouch = true
              activeEdge = 0
              activeRect = rect
              sendVideoWsMultiTouch(state.sessionId, "down", p1.x, p1.y, p2.x, p2.y)
            }
          }
          event.preventDefault()
          event.stopImmediatePropagation()
          return
        }

        // Mouse / pen input.
        const useMulti = state.platform === "ios" && event.altKey
        const edge = !useMulti && state.platform === "ios" && y >= HOME_INDICATOR_BAND_NORM
          ? HID_EDGE_BOTTOM
          : 0

        let sent = false
        if (useMulti) {
          const x2 = clampUnit(1 - x)
          const y2 = clampUnit(1 - y)
          sent = sendVideoWsMultiTouch(state.sessionId, "down", x, y, x2, y2)
          if (sent) {
            multiTouchActive = true
            multiTouchPan = event.shiftKey
            panOffsetX = x2 - x
            panOffsetY = y2 - y
            showDot(dot1, x, y)
            showDot(dot2, x2, y2)
          }
        } else {
          sent = sendVideoWsPointer(state.sessionId, "down", x, y, edge, true)
          if (sent) {
            multiTouchActive = false
            multiTouchPan = false
            showDot(dot1, x, y)
            dot2.style.display = "none"
          }
        }

        if (!sent) return
        activePointerId = event.pointerId
        activePointerType = event.pointerType || "mouse"
        activeRect = rect
        activeEdge = edge
        try {
          screen.setPointerCapture(event.pointerId)
        } catch {
          // Ignore capture errors on synthetic events.
        }
        screen.focus({ preventScroll: true })
        event.preventDefault()
        event.stopImmediatePropagation()
      }

      const onPointerMove = (event: PointerEvent): void => {
        if (event.pointerType === "touch" && touchPointers.has(event.pointerId)) {
          const rect = activeRect ?? screen.getBoundingClientRect()
          if (rect.width <= 0 || rect.height <= 0) return
          const x = clampUnit((event.clientX - rect.left) / rect.width)
          const y = clampUnit((event.clientY - rect.top) / rect.height)
          lastX = x
          lastY = y
          touchPointers.set(event.pointerId, { x, y })
          if (realMultiTouch) {
            const [p1, p2] = Array.from(touchPointers.values())
            if (p1 && p2) {
              sendVideoWsMultiTouch(state.sessionId, "move", p1.x, p1.y, p2.x, p2.y)
            }
          } else if (activePointerId === event.pointerId) {
            sendVideoWsPointer(state.sessionId, "move", x, y, activeEdge, true)
          }
          event.stopImmediatePropagation()
          return
        }

        if (activePointerId !== null && event.pointerId === activePointerId) {
          const rect = activeRect ?? screen.getBoundingClientRect()
          if (rect.width <= 0 || rect.height <= 0) return
          const x = clampUnit((event.clientX - rect.left) / rect.width)
          const y = clampUnit((event.clientY - rect.top) / rect.height)
          lastX = x
          lastY = y
          if (multiTouchActive) {
            const x2 = multiTouchPan ? clampUnit(x + panOffsetX) : clampUnit(1 - x)
            const y2 = multiTouchPan ? clampUnit(y + panOffsetY) : clampUnit(1 - y)
            sendVideoWsMultiTouch(state.sessionId, "move", x, y, x2, y2)
            showDot(dot1, x, y)
            showDot(dot2, x2, y2)
          } else {
            sendVideoWsPointer(state.sessionId, "move", x, y, activeEdge, true)
            if (activePointerType !== "touch") showDot(dot1, x, y)
          }
          event.stopImmediatePropagation()
          return
        }

        // Alt-hover two-finger pinch preview before pressing (desktop mouse).
        if (
          event.pointerType !== "touch" &&
          isDirectActive() &&
          state.platform === "ios" &&
          event.buttons === 0 &&
          event.altKey
        ) {
          const rect = screen.getBoundingClientRect()
          if (rect.width <= 0 || rect.height <= 0) return
          const x = clampUnit((event.clientX - rect.left) / rect.width)
          const y = clampUnit((event.clientY - rect.top) / rect.height)
          lastX = x
          lastY = y
          showDot(dot1, x, y)
          showDot(dot2, clampUnit(1 - x), clampUnit(1 - y))
        }
      }

      const onPointerUpOrCancel = (event: PointerEvent): void => {
        if (event.pointerType === "touch" && touchPointers.has(event.pointerId)) {
          const rect = activeRect ?? screen.getBoundingClientRect()
          const x = rect.width > 0 ? clampUnit((event.clientX - rect.left) / rect.width) : lastX
          const y = rect.height > 0 ? clampUnit((event.clientY - rect.top) / rect.height) : lastY
          lastX = x
          lastY = y
          touchPointers.set(event.pointerId, { x, y })
          if (realMultiTouch) {
            finishActiveGesture(x, y)
          } else if (activePointerId === event.pointerId) {
            finishActiveGesture(x, y)
          } else {
            touchPointers.delete(event.pointerId)
            releaseCaptureSafe(event.pointerId)
          }
          event.stopImmediatePropagation()
          return
        }

        if (activePointerId === null || event.pointerId !== activePointerId) return
        const rect = activeRect ?? screen.getBoundingClientRect()
        const x = rect.width > 0 ? clampUnit((event.clientX - rect.left) / rect.width) : lastX
        const y = rect.height > 0 ? clampUnit((event.clientY - rect.top) / rect.height) : lastY
        lastX = x
        lastY = y
        finishActiveGesture(x, y)
        if (event.altKey && state.platform === "ios" && isDirectActive()) {
          showDot(dot1, x, y)
          showDot(dot2, clampUnit(1 - x), clampUnit(1 - y))
        }
        event.stopImmediatePropagation()
      }

      const onTouchMove = (event: TouchEvent): void => {
        // Prevent iOS Safari rubber-banding / swipe-back during live interact drags.
        if (isDirectActive()) {
          event.preventDefault()
        }
      }

      const onWheel = (event: WheelEvent): void => {
        if (!isDirectActive() || activePointerId !== null) return
        const rect = screen.getBoundingClientRect()
        if (rect.width <= 0 || rect.height <= 0) return
        const dxPx = wheelDeltaToPixels(event.deltaX, event.deltaMode, rect.width)
        const dyPx = wheelDeltaToPixels(event.deltaY, event.deltaMode, rect.height)
        if (dxPx === 0 && dyPx === 0) return
        const anchorX = clampUnit((event.clientX - rect.left) / rect.width)
        const anchorY = clampUnit((event.clientY - rect.top) / rect.height)
        if (sendVideoWsScroll(state.sessionId, dxPx / rect.width, dyPx / rect.height, anchorX, anchorY)) {
          event.preventDefault()
          event.stopPropagation()
        }
      }

      const onKeyUp = (event: KeyboardEvent): void => {
        if (event.key === "Alt" && activePointerId === null) {
          hideDots()
        }
      }

      const onWindowBlur = (): void => {
        if (activePointerId !== null || realMultiTouch) {
          finishActiveGesture(lastX, lastY)
        } else {
          hideDots()
        }
      }

      yield* Effect.forkScoped(
        changes.pipe(
          Stream.runForEach((next) =>
            Effect.sync(() => {
              const disabled = !next.enabled || next.sessionId !== state.sessionId
              if (disabled && (activePointerId !== null || realMultiTouch)) {
                finishActiveGesture(lastX, lastY)
              } else if (disabled) {
                hideDots()
              }
              state.sessionId = next.sessionId
              state.enabled = next.enabled
              state.platform = next.platform
            })
          )
        )
      )

      yield* Effect.acquireRelease(
        Effect.sync(() => {
          screen.addEventListener("pointerdown", onPointerDown, { capture: true })
          screen.addEventListener("pointermove", onPointerMove, { capture: true })
          screen.addEventListener("pointerup", onPointerUpOrCancel, { capture: true })
          screen.addEventListener("pointercancel", onPointerUpOrCancel, { capture: true })
          screen.addEventListener("touchmove", onTouchMove, { passive: false })
          screen.addEventListener("wheel", onWheel, { passive: false })
          window.addEventListener("keyup", onKeyUp)
          window.addEventListener("blur", onWindowBlur)
        }),
        () =>
          Effect.sync(() => {
            if (activePointerId !== null || realMultiTouch) {
              finishActiveGesture(lastX, lastY)
            }
            screen.removeEventListener("pointerdown", onPointerDown, { capture: true })
            screen.removeEventListener("pointermove", onPointerMove, { capture: true })
            screen.removeEventListener("pointerup", onPointerUpOrCancel, { capture: true })
            screen.removeEventListener("pointercancel", onPointerUpOrCancel, { capture: true })
            screen.removeEventListener("touchmove", onTouchMove)
            screen.removeEventListener("wheel", onWheel)
            window.removeEventListener("keyup", onKeyUp)
            window.removeEventListener("blur", onWindowBlur)
            dot1.remove()
            dot2.remove()
          })
      )

      return Component.noop
    })
)

/**
 * Mounts the WebSocket + WebCodecs/JPEG `<canvas>` video player on the live
 * screen element and forwards status + live FPS + interaction updates back to `SessionPage`.
 */
export const AttachVideoPlayer = Mount.makeStream(
  "AttachVideoPlayer",
  { args: { sessionId: Schema.String, url: Schema.String } },
  (canvas: HTMLCanvasElement, _args, changes) =>
    changes.pipe(
      Stream.switchMap(({ sessionId, url }) =>
        Stream.callback<VideoPlayerStreamEvent>((queue) =>
          Effect.acquireRelease(
            Effect.sync(() => {
              const pendingOverlays = new Set<LiveOverlayTimer>()
              const player = createVideoStreamPlayer({
                canvas,
                url,
                initialQuality: readStoredLiveQuality(),
                adaptiveQuality: readStoredLiveAdaptive(),
                onAdaptiveQuality: (quality) => {
                  Queue.offerUnsafe(queue, { _tag: "adaptive", quality })
                },
                onEvent: (event) => {
                  Queue.offerUnsafe(queue, event)
                },
                onInteraction: (event) => {
                  // This browser's own input already shows its live drag trail / tap feedback; replaying it would
                  // double-animate. Other people's input (another browser) still animates.
                  if (event.actor === "human" && (event.actorId === "" || event.actorId === getClientId())) return
                  scheduleLiveOverlay(event, pendingOverlays, (delayed) => {
                    Queue.offerUnsafe(queue, { _tag: "interaction", event: delayed })
                  })
                }
              })
              const unregister = registerVideoPlayer(sessionId, player)
              return { player, unregister, pendingOverlays }
            }),
            ({ player, unregister, pendingOverlays }) =>
              Effect.sync(() => {
                clearPendingLiveOverlays(pendingOverlays)
                unregister()
                player.stop()
              })
          )
        )
      )
    )
)

/**
 * Mounts the real-time WebSocket device log client while the Logs drawer is
 * open on hosts advertising `capabilities.logsWs`.
 */
export const AttachLogStream = Mount.makeStream(
  "AttachLogStream",
  { args: { sessionId: Schema.String, url: Schema.String } },
  (_element: HTMLElement, _args, changes) =>
    changes.pipe(
      Stream.switchMap(({ url }) =>
        Stream.callback<LogStreamEvent>((queue) =>
          Effect.acquireRelease(
            Effect.sync(() =>
              createLogStreamClient({
                url,
                onEvent: (event) => {
                  Queue.offerUnsafe(queue, event)
                }
              })
            ),
            (client) => Effect.sync(() => client.stop())
          )
        )
      )
    )
)

/** Maps a viewport point to 0..1 screen coordinates, or `null` outside the screen. */
export const toScreenFraction = (
  point: { readonly x: number; readonly y: number },
  box: { readonly left: number; readonly top: number; readonly width: number; readonly height: number }
) => {
  if (box.width <= 0 || box.height <= 0) return null
  const x = (point.x - box.left) / box.width
  const y = (point.y - box.top) / box.height
  return x < 0 || x > 1 || y < 0 || y > 1 ? null : { x: Math.round(x * 1e4) / 1e4, y: Math.round(y * 1e4) / 1e4 }
}

/** Maps a viewport point to 0..1 screen coordinates, clamping to the screen edges. */
export const clampScreenFraction = (
  point: { readonly x: number; readonly y: number },
  box: { readonly left: number; readonly top: number; readonly width: number; readonly height: number }
) => {
  if (box.width <= 0 || box.height <= 0) return null
  const clamp = (value: number) => Math.min(1, Math.max(0, value))
  const x = clamp((point.x - box.left) / box.width)
  const y = clamp((point.y - box.top) / box.height)
  return { x: Math.round(x * 1e4) / 1e4, y: Math.round(y * 1e4) / 1e4 }
}

/** Clamps a drag's elapsed wall time into a usable swipe duration. */
export const swipeDurationMs = (startedAt: number, endedAt: number): number => {
  const elapsed = endedAt - startedAt
  const safe = Number.isFinite(elapsed) ? elapsed : SWIPE_MIN_DURATION_MS
  return Math.min(SWIPE_MAX_DURATION_MS, Math.max(SWIPE_MIN_DURATION_MS, Math.round(safe)))
}

const gestureInputForRelease = (
  drag: DragState,
  end: { readonly x: number; readonly y: number },
  box: BoxValue,
  at: number
): DeviceInput | null => {
  const start = clampScreenFraction({ x: drag.startX, y: drag.startY }, box)
  if (start === null) return null
  const maxDistance = Math.max(drag.maxDistance, Math.hypot(end.x - drag.startX, end.y - drag.startY))
  if (maxDistance < SWIPE_MIN_DISTANCE_PX) return { _tag: "tap", x: start.x, y: start.y }
  const finish = clampScreenFraction(end, box)
  if (finish === null) return null
  return {
    _tag: "swipe",
    x1: start.x,
    y1: start.y,
    x2: finish.x,
    y2: finish.y,
    durationMs: swipeDurationMs(drag.startedAt, at)
  }
}

const specialKey = (key: string): string | undefined => {
  const lower = key.toLowerCase()
  if (lower === "enter" || lower === "return") return "enter"
  if (lower === "backspace") return "backspace"
  if (lower === "delete") return "delete"
  if (lower === "tab") return "tab"
  if (lower === "escape" || lower === "esc") return "escape"
  if (key === " " || lower === "space" || lower === "spacebar") return "space"
  if (lower === "arrowup") return "up"
  if (lower === "arrowdown") return "down"
  if (lower === "arrowleft") return "left"
  if (lower === "arrowright") return "right"
  return undefined
}

const isSessionReadyForDeviceControls = (status: string): boolean => status === "running" || status === "idle"

/** Daemon answers 409 SESSION_NOT_RUNNING while a simulator is still booting. */
const isNotReadyReason = (reason: string): boolean => /\b409\b|not running|SESSION_NOT_RUNNING/i.test(reason)

const flash = (model: Model, text: string, tone: "ok" | "error") => {
  const seq = (model.notice?.seq ?? 0) + 1
  return {
    notice: { text, tone, seq },
    wait: Wait.make({ ms: 2600 }).pipe(Command.map(() => SessionMessage.ExpiredNotice({ seq })))
  }
}

const inputPillFor = (model: Model, label: string) => {
  const seq = (model.inputPill?.seq ?? 0) + 1
  return {
    inputPill: { label, seq },
    wait: Wait.make({ ms: INPUT_PILL_MS }).pipe(Command.map(() => SessionMessage.ExpiredInputPill({ seq })))
  }
}

const failInput = (error: { readonly reason: string }) => SessionMessage.FailedInput({ reason: error.reason })

const fetchLogs = (id: string) =>
  FetchSessionLogs.make({ id, lines: LOG_LINES }).pipe(
    Command.match({
      onSuccess: (logs) => SessionMessage.LoadedLogs({ lines: [...logs.lines], updatedAt: logs.updatedAt }),
      onFailure: (error) => SessionMessage.FailedLogs({ reason: error.reason })
    })
  )

const apiErrorOf = <A>(result: AsyncResult.AsyncResult<A, ApiError>): ApiError | null => {
  if (!AsyncResult.isFailure(result)) return null
  const error = AsyncResult.error(result)
  return error._tag === "Some" ? error.value : null
}

const SessionErrorState = <M>(
  h: Html.H<M>,
  options: {
    readonly id: string
    readonly error: ApiError | null
    readonly hostName: string
    readonly recordingId: string | null
  }
) => {
  const { id, error, hostName, recordingId } = options
  const notFound = error !== null && isNotFoundApiError(error)
  const unauthorized = error !== null && isUnauthorizedApiError(error)
  const knownStatus = error !== null && error.status !== undefined
  const title = notFound
    ? "Session not found"
    : unauthorized
    ? "Host unauthorized"
    : knownStatus
    ? "Couldn't load session"
    : "Host unreachable"
  const body = notFound
    ? `Session ${id} does not exist on ${hostName}, or it may have already ended.`
    : unauthorized
    ? `The host ${hostName} rejected the saved credentials. Update the host token in the host switcher to view session ${id}.`
    : knownStatus
    ? `The host ${hostName} could not load session ${id}.`
    : `Couldn't reach ${hostName} to load session ${id}. Check that the host is running and try again.`
  const canViewRecording = notFound && recordingId !== null
  return h.div.class("page", "session-page").children(
    h.div.class("card", "empty-card", "error-card").attr("role", "alert").children(
      EmptyState(h, {
        icon: notFound ? "search" : "server",
        title,
        body
      }),
      h.div.class("empty-actions").children(
        canViewRecording
          ? h.a.class("btn", "btn-primary")
            .attrs({ href: AppRoute.Recording.href({ params: { domain: activeDomain(), id: recordingId } }) })
            .children(Icon(h, "film", 14), "View Recording")
          : null,
        h.a.class("btn", canViewRecording ? "btn-outline" : "btn-primary")
          .attrs({ href: AppRoute.Sessions.href({ params: { domain: activeDomain() } }) })
          .children(Icon(h, "arrowLeft", 14), "Back to Sessions")
      )
    )
  )
}

export const SessionPageNoDeps = Html.component({
  name: "SessionPage",
  props: Schema.Struct({ id: Schema.String }),
  model: SessionModel,
  message: SessionMessage,
  queries: {
    host: { query: GetHost, args: () => ({}) },
    session: {
      query: LiveSession,
      args: ({ props }) => ({ id: props.id }),
      onChange: (result) =>
        AsyncResult.isSuccess(result) && result.value.status === "stopped"
          ? SessionMessage.SessionStopped()
          : undefined
    },
    activity: {
      query: LiveActivity,
      args: ({ props, queries }) => AsyncResult.isSuccess(queries.session) ? { id: props.id } : undefined
    },
    screenshots: {
      query: LiveScreenshots,
      args: ({ props, queries }) => AsyncResult.isSuccess(queries.session) ? { id: props.id } : undefined
    },
    apps: {
      query: GetSessionApps,
      args: ({ props, queries }) =>
        AsyncResult.isSuccess(queries.session) && queries.session.value.status !== "stopped" ? { id: props.id } : undefined
    },
    vitals: {
      query: GetSessionVitals,
      // Ended sessions still show what the host sampled while it ran.
      args: ({ props, queries }) =>
        AsyncResult.isSuccess(queries.session) &&
          (queries.session.value.status === "running" || queries.session.value.status === "stopped")
          ? { id: props.id }
          : undefined
    },
    recordings: {
      query: ListRecordings,
      args: ({ queries }) => {
        const error = apiErrorOf(queries.session)
        return error !== null && isNotFoundApiError(error) ? {} : undefined
      }
    }
  }
}).make({
  init: () => ({
    now: 0,
    mode: takeInteractOnOpen() ? "interact" : "view",
    tab: "activity",
    failedOnly: false,
    activityLimit: ACTIVITY_PAGE_SIZE,
    landscape: false,
    fullscreen: false,
    zoom: defaultViewerZoom(),
    overlaysEnabled: true,
    interactions: [],
    nextInteractionId: 1,
    tap: null,
    inputPill: null,
    drag: null,
    stageFocused: false,
    textBarOpen: false,
    textDraft: "",
    notice: null,
    stopping: false,
    finalizing: false,
    finalizingAttempts: 0,
    capturing: false,
    stream: "loading",
    streamTransport: "ws",
    streamCodec: null,
    streamFps: 0,
    streamLatencyMs: null,
    streamLatencyHistory: [],
    streamQuality: readStoredLiveQuality(),
    streamAdaptive: readStoredLiveAdaptive(),
    activeStreamQuality: null,
    qualityMenuOpen: false,
    streamAttempt: 0,
    logsOpen: false,
    logs: [],
    logsNextSeq: 1,
    logsFilter: "",
    logsWsState: "idle",
    logsWsFallback: false,
    logsLoading: false,
    logsUnavailable: false,
    logsError: null,
    logsUpdatedAt: null,
    dropActive: false,
    installBarOpen: false,
    installUrlDraft: "",
    installing: false,
    installingLabel: null,
    renaming: false,
    renameDraft: "",
    deviceControlsOpen: false,
    deviceControlsWaiting: false,
    deviceSettings: {},
    deviceSettingsLoading: false,
    deviceSettingsError: null,
    deviceApplying: false,
    displayInfo: null,
    liquidGlassDraft: 0.5,
    hingeAngleDraft: 0,
    statusBarTime: "9:41",
    statusBarBattery: "100",
    statusBarWifi: "3",
    locationDraft: "",
    lightboxShotId: null
  }),
  update: {
    Ticked: ($, { now }) => {
      const next = $.evolve({ now })
      if (!$.model.deviceControlsOpen || !$.model.deviceControlsWaiting || now % 2000 >= 1000) return next
      const session = AsyncResult.isSuccess($.queries.session) ? $.queries.session.value : undefined
      if (session === undefined || !isSessionReadyForDeviceControls(session.status)) return next
      // The simulator finished booting: load the settings that were deferred.
      return next.evolve({ deviceControlsWaiting: false }).run(
        Wait.make({ ms: 0 }).pipe(Command.map(() => SessionMessage.RefreshedDeviceSettings()))
      )
    },
    ToggledOverlays: ($) => $.evolve({ overlaysEnabled: (b) => !b }),
    ToggledDeviceControls: ($) => {
      const opening = !$.model.deviceControlsOpen
      if (!opening) return $.evolve({ deviceControlsOpen: false })
      const session = AsyncResult.isSuccess($.queries.session) ? $.queries.session.value : undefined
      if (session !== undefined && !isSessionReadyForDeviceControls(session.status)) {
        return $.evolve({
          deviceControlsOpen: true,
          deviceControlsWaiting: true,
          deviceSettingsLoading: false,
          deviceSettingsError: null
        })
      }
      const next = $.evolve({
        deviceControlsOpen: true,
        deviceControlsWaiting: false,
        deviceSettingsLoading: true,
        deviceSettingsError: null
      })
      const base = next.run(
        GetDeviceSettings.make({ id: $.props.id }).pipe(Command.match({
          onSuccess: (res) => SessionMessage.LoadedDeviceSettings({ settings: res.settings }),
          onFailure: (error) => SessionMessage.FailedDeviceSettings({ reason: error.reason })
        }))
      )
      return session?.platform === "ios"
        ? base.run(
          GetDisplayInfo.make({ id: $.props.id }).pipe(Command.match({
            onSuccess: (res) => SessionMessage.LoadedDisplayInfo({ info: res.displayInfo }),
            onFailure: () => SessionMessage.LoadedDisplayInfo({ info: null })
          }))
        )
        : base
    },
    ClosedDeviceControls: ($) => $.evolve({ deviceControlsOpen: false }),
    RefreshedDeviceSettings: ($) => {
      const session = AsyncResult.isSuccess($.queries.session) ? $.queries.session.value : undefined
      if (session !== undefined && !isSessionReadyForDeviceControls(session.status)) {
        return $.evolve({ deviceControlsWaiting: true, deviceSettingsLoading: false, deviceSettingsError: null })
      }
      const base = $.evolve({ deviceControlsWaiting: false, deviceSettingsLoading: true, deviceSettingsError: null }).run(
        GetDeviceSettings.make({ id: $.props.id }).pipe(Command.match({
          onSuccess: (res) => SessionMessage.LoadedDeviceSettings({ settings: res.settings }),
          onFailure: (error) => SessionMessage.FailedDeviceSettings({ reason: error.reason })
        }))
      )
      return session?.platform === "ios"
        ? base.run(
          GetDisplayInfo.make({ id: $.props.id }).pipe(Command.match({
            onSuccess: (res) => SessionMessage.LoadedDisplayInfo({ info: res.displayInfo }),
            onFailure: () => SessionMessage.LoadedDisplayInfo({ info: null })
          }))
        )
        : base
    },
    LoadedDeviceSettings: ($, { settings }) =>
      $.evolve({
        deviceSettingsLoading: false,
        deviceControlsWaiting: false,
        deviceSettingsError: null,
        deviceSettings: settings,
        ...(settings.liquidGlassOpacity === undefined ? {} : { liquidGlassDraft: settings.liquidGlassOpacity }),
        ...(settings.hingeAngle === undefined ? {} : { hingeAngleDraft: settings.hingeAngle }),
        ...(settings.orientation === undefined ? {} : { landscape: isLandscapeOrientation(settings.orientation) })
      }),
    FailedDeviceSettings: ($, { reason }) =>
      // 409 means the session is not running yet (still booting): wait and retry
      // instead of showing an error.
      isNotReadyReason(reason)
        ? $.evolve({ deviceSettingsLoading: false, deviceControlsWaiting: true, deviceSettingsError: null })
        : $.evolve({ deviceSettingsLoading: false, deviceSettingsError: reason }),
    LoadedDisplayInfo: ($, { info }) => $.evolve({ displayInfo: info }),
    RequestedRotate: ($, { orientation }) => {
      trackOnce("tool:rotate", "tool_opened", { path: "/app", target: "rotate" })
      return $.evolve({ deviceApplying: true, deviceSettingsError: null }).run(
        RotateDevice.make({ id: $.props.id, ...(orientation === undefined ? {} : { target: orientation }) }).pipe(
          Command.match({
            onSuccess: (res) => SessionMessage.SucceededRotate({ orientation: res.orientation }),
            onFailure: (error) => SessionMessage.FailedDeviceAction({ reason: error.reason })
          })
        )
      )
    },
    SucceededRotate: ($, { orientation }) => {
      if (orientation !== undefined) {
        return $.evolve({
          deviceApplying: false,
          landscape: isLandscapeOrientation(orientation),
          deviceSettings: { ...$.model.deviceSettings, orientation }
        })
      }
      return $.evolve({ deviceApplying: false, landscape: (l) => !l })
    },
    FailedDeviceAction: ($, { reason }) => {
      const { notice, wait } = flash($.model, reason, "error")
      return $.evolve({ deviceApplying: false, deviceSettingsError: reason, notice }).run(wait)
    },
    RequestedShake: ($) =>
      $.evolve({ deviceApplying: true, deviceSettingsError: null }).run(
        ShakeDevice.make({ id: $.props.id }).pipe(Command.match({
          onSuccess: () => SessionMessage.SucceededShake(),
          onFailure: (error) => SessionMessage.FailedDeviceAction({ reason: error.reason })
        }))
      ),
    SucceededShake: ($) => {
      const { notice, wait } = flash($.model, "Sent shake", "ok")
      return $.evolve({ deviceApplying: false, notice }).run(wait)
    },
    AppliedDeviceOverride: ($, { patch }) => {
      const prev = $.model.deviceSettings
      const postureAngle = patch.hingeAngle !== undefined
        ? Number(patch.hingeAngle)
        : patch.posture === "open"
          ? 180
          : patch.posture === "partially-open"
            ? 120
            : patch.posture === "closed"
              ? 0
              : undefined
      const resolvedPosture = patch.posture !== undefined
        ? patch.posture
        : postureAngle !== undefined
          ? (postureAngle < 111 ? "closed" : postureAngle < 165 ? "partially-open" : "open")
          : undefined
      const resolvedDisplay = postureAngle !== undefined
        ? (postureAngle >= 111 ? "inner" : "outer")
        : undefined
      return $.evolve({
        deviceApplying: true,
        deviceSettingsError: null,
        ...(postureAngle !== undefined
          ? {
            hingeAngleDraft: postureAngle,
            deviceSettings: {
              ...prev,
              ...(resolvedPosture !== undefined ? { posture: resolvedPosture } : {}),
              hingeAngle: postureAngle,
              ...(resolvedDisplay !== undefined ? { activeDisplay: resolvedDisplay } : {})
            }
          }
          : {})
      }).run(
        ApplyDeviceOverrides.make({ id: $.props.id, patch }).pipe(Command.match({
          onSuccess: () => SessionMessage.SucceededDeviceOverride({ patch }),
          onFailure: (error) => SessionMessage.FailedDeviceAction({ reason: error.reason })
        }))
      )
    },
    SucceededDeviceOverride: ($, { patch }) => {
      const prev = $.model.deviceSettings
      const postureAngle = patch.hingeAngle !== undefined
        ? Number(patch.hingeAngle)
        : patch.posture === "open"
          ? 180
          : patch.posture === "partially-open"
            ? 120
            : patch.posture === "closed"
              ? 0
              : undefined
      const resolvedPosture = patch.posture !== undefined
        ? patch.posture
        : postureAngle !== undefined
          ? (postureAngle < 111 ? "closed" : postureAngle < 165 ? "partially-open" : "open")
          : undefined
      const resolvedDisplay = postureAngle !== undefined
        ? (postureAngle >= 111 ? "inner" : "outer")
        : undefined
      const next: DeviceSettings = {
        ...prev,
        ...(patch.appearance !== undefined ? { appearance: patch.appearance } : {}),
        ...(patch.textSize !== undefined ? { textSize: patch.textSize } : {}),
        ...(patch.largerA11ySizes !== undefined ? { largerA11ySizes: patch.largerA11ySizes === "on" } : {}),
        ...(patch.increaseContrast !== undefined ? { increaseContrast: patch.increaseContrast === "on" } : {}),
        ...(patch.reduceMotion !== undefined ? { reduceMotion: patch.reduceMotion === "on" } : {}),
        ...(patch.reduceTransparency !== undefined ? { reduceTransparency: patch.reduceTransparency === "on" } : {}),
        ...(patch.showBorders !== undefined ? { showBorders: patch.showBorders === "on" } : {}),
        ...(patch.colorFilter !== undefined ? { colorFilter: patch.colorFilter } : {}),
        ...(patch.voiceOver !== undefined ? { voiceOver: patch.voiceOver === "on" } : {}),
        ...(patch.liquidGlass !== undefined ? { liquidGlassOpacity: Number(patch.liquidGlass) } : {}),
        ...(resolvedPosture !== undefined ? { posture: resolvedPosture } : {}),
        ...(postureAngle !== undefined ? { hingeAngle: postureAngle } : {}),
        ...(resolvedDisplay !== undefined ? { activeDisplay: resolvedDisplay } : {}),
        ...(patch.orientation !== undefined ? { orientation: patch.orientation } : {})
      }
      return $.evolve({
        deviceApplying: false,
        deviceSettings: next,
        ...(patch.orientation !== undefined ? { landscape: isLandscapeOrientation(patch.orientation) } : {}),
        ...(patch.liquidGlass !== undefined ? { liquidGlassDraft: Number(patch.liquidGlass) } : {}),
        ...(postureAngle !== undefined ? { hingeAngleDraft: postureAngle } : {})
      })
    },
    UpdatedLiquidGlassDraft: ($, { value }) => $.evolve({ liquidGlassDraft: value }),
    UpdatedHingeAngleDraft: ($, { value }) => $.evolve({ hingeAngleDraft: value }),
    UpdatedStatusBarTime: ($, { value }) => $.evolve({ statusBarTime: value }),
    UpdatedStatusBarBattery: ($, { value }) => $.evolve({ statusBarBattery: value }),
    UpdatedStatusBarWifi: ($, { value }) => $.evolve({ statusBarWifi: value }),
    RequestedStatusBarPreset: ($) =>
      $.evolve({
        deviceApplying: true,
        deviceSettingsError: null,
        statusBarTime: "9:41",
        statusBarBattery: "100",
        statusBarWifi: "3"
      }).run(
        OverrideStatusBar.make({
          id: $.props.id,
          body: {
            action: "override",
            time: "9:41",
            dataNetwork: "wifi",
            wifiMode: "active",
            wifiBars: "3",
            batteryState: "charged",
            batteryLevel: "100"
          }
        }).pipe(Command.match({
          onSuccess: () => SessionMessage.SucceededStatusBar({ message: "Status bar preset applied" }),
          onFailure: (error) => SessionMessage.FailedDeviceAction({ reason: error.reason })
        }))
      ),
    RequestedStatusBarApply: ($) => {
      const time = $.model.statusBarTime.trim()
      const batteryLevel = $.model.statusBarBattery.trim()
      const wifiBars = $.model.statusBarWifi.trim()
      if (time === "" && batteryLevel === "" && wifiBars === "") {
        return $.evolve({ deviceSettingsError: "Enter time, battery level, or Wi-Fi bars." })
      }
      return $.evolve({ deviceApplying: true, deviceSettingsError: null }).run(
        OverrideStatusBar.make({
          id: $.props.id,
          body: {
            action: "override",
            ...(time === "" ? {} : { time }),
            ...(batteryLevel === "" ? {} : { batteryLevel }),
            ...(wifiBars === "" ? {} : { wifiBars, wifiMode: "active", dataNetwork: "wifi" })
          }
        }).pipe(Command.match({
          onSuccess: () => SessionMessage.SucceededStatusBar({ message: "Status bar updated" }),
          onFailure: (error) => SessionMessage.FailedDeviceAction({ reason: error.reason })
        }))
      )
    },
    RequestedStatusBarClear: ($) =>
      $.evolve({ deviceApplying: true, deviceSettingsError: null }).run(
        ClearStatusBar.make({ id: $.props.id }).pipe(Command.match({
          onSuccess: () => SessionMessage.SucceededStatusBar({ message: "Status bar reset" }),
          onFailure: (error) => SessionMessage.FailedDeviceAction({ reason: error.reason })
        }))
      ),
    SucceededStatusBar: ($, { message }) => {
      const { notice, wait } = flash($.model, message, "ok")
      return $.evolve({ deviceApplying: false, notice }).run(wait)
    },
    UpdatedLocationDraft: ($, { value }) => $.evolve({ locationDraft: value }),
    RequestedLocationApply: ($) => {
      const loc = $.model.locationDraft.trim()
      if (loc === "") return $.evolve({ deviceSettingsError: "Enter coordinates as lat,lon." })
      trackOnce("tool:location", "tool_opened", { path: "/app", target: "location" })
      return $.evolve({ deviceApplying: true, deviceSettingsError: null }).run(
        ApplyDeviceOverrides.make({ id: $.props.id, patch: { location: loc } }).pipe(Command.match({
          onSuccess: () => SessionMessage.SucceededStatusBar({ message: "Location updated" }),
          onFailure: (error) => SessionMessage.FailedDeviceAction({ reason: error.reason })
        }))
      )
    },
    RequestedLocationClear: ($) =>
      $.evolve({ deviceApplying: true, deviceSettingsError: null }).run(
        ApplyDeviceOverrides.make({ id: $.props.id, patch: { location: "clear" } }).pipe(Command.match({
          onSuccess: () => SessionMessage.SucceededStatusBar({ message: "Location cleared" }),
          onFailure: (error) => SessionMessage.FailedDeviceAction({ reason: error.reason })
        }))
      ),
    ReceivedInteraction: ($, { action, summary, actor, geometry }) => {
      if (!$.model.overlaysEnabled) return $.model
      const normalizedAction = action.trim().toLowerCase()
      const isSnapshot = normalizedAction === "snapshot"
      const isScreenshot = normalizedAction === "screenshot"
      if (geometry === undefined && !isSnapshot && !isScreenshot) return $.model
      const now = Date.now()
      if (isSnapshot) {
        const lastSnapshot = $.model.interactions.findLast(
          (item) => item.action.trim().toLowerCase() === "snapshot"
        )
        if (lastSnapshot !== undefined && now - lastSnapshot.at < LIVE_SNAPSHOT_BURST_GAP_MS) {
          return $.model
        }
      }
      const durationMs = isScreenshot
        ? SCREENSHOT_FRAME_DURATION_MS
        : isSnapshot
          ? SNAPSHOT_FRAME_DURATION_MS
          : INTERACTION_OVERLAY_DURATION_MS
      const id = `live-${$.model.nextInteractionId}`
      const entry = {
        id,
        action,
        summary,
        ...(actor !== undefined ? { actor } : {}),
        ...(geometry !== undefined ? { geometry } : {}),
        at: now,
        durationMs
      }
      const interactions = [...$.model.interactions, entry].slice(-16)
      return $.evolve({ interactions, nextInteractionId: $.model.nextInteractionId + 1 }).run(
        Wait.make({ ms: durationMs }).pipe(
          Command.map(() => SessionMessage.ExpiredInteraction({ id }))
        )
      )
    },
    ExpiredInteraction: ($, { id }) => {
      const next = $.model.interactions.filter((entry) => entry.id !== id)
      return next.length === $.model.interactions.length ? $.model : $.evolve({ interactions: next })
    },
    PickedMode: ($, { mode }) => {
      if (mode === "interact") {
        const session = AsyncResult.isSuccess($.queries.session) ? $.queries.session.value : null
        trackOnce(`session_interact:${$.props.id}`, "session_interact", {
          path: "/app",
          ...(session ? { target: session.platform } : {})
        })
      }
      return $.evolve({ mode })
    },
    PickedTab: ($, { tab }) => {
      if (tab === "performance") {
        trackOnce("tool:vitals", "tool_opened", { path: "/app", target: "vitals" })
      }
      return $.evolve({ tab })
    },
    ToggledFailedOnly: ($) => $.evolve({ failedOnly: (b) => !b, activityLimit: ACTIVITY_PAGE_SIZE }),
    ShowedEarlierActivity: ($) => $.evolve({ activityLimit: (n) => n + ACTIVITY_PAGE_SIZE }),
    OpenedLightbox: ($, { id }) => $.evolve({ lightboxShotId: id }),
    ClosedLightbox: ($) => $.evolve({ lightboxShotId: null }),
    PressedScreen: ($, { pointerId, x, y, at }) =>
      $.model.mode !== "interact"
        ? $.model
        : $.evolve({
          drag: {
            pointerId,
            startX: x,
            startY: y,
            currentX: x,
            currentY: y,
            startedAt: at,
            maxDistance: 0,
            box: null,
            wsLive: false,
            path: [x, y]
          }
        }).run(HtmlCommand.measure(Screen, (rect) =>
          SessionMessage.MeasuredScreen({
            pointerId,
            box: rect._tag === "Some"
              ? { left: rect.value.left, top: rect.value.top, width: rect.value.width, height: rect.value.height }
              : null
          }))).run(
          HtmlCommand.focus(
            Screen,
            ({ found }) => found ? SessionMessage.FocusedScreen() : SessionMessage.SentInput(),
            { preventScroll: true }
          )
        ),
    MeasuredScreen: ($, { pointerId, box }) => {
      const drag = $.model.drag
      if (drag === null || drag.pointerId !== pointerId) return $.model
      if (directInputOwnsGesture($.model, currentHostHealth($.queries.host), $.props.id)) {
        return $.evolve({ drag: { ...drag, box } })
      }
      if (box !== null && canUseWsInput($.model, currentHostHealth($.queries.host), $.props.id)) {
        const start = clampScreenFraction({ x: drag.startX, y: drag.startY }, box)
        if (start !== null) {
          let next = $.evolve({ drag: { ...drag, box, wsLive: true } }).run(
            SendWsPointer.make({ id: $.props.id, phase: "down", x: start.x, y: start.y }).pipe(
              Command.map(() => SessionMessage.SentInput())
            )
          )
          if (drag.currentX !== drag.startX || drag.currentY !== drag.startY) {
            const cur = clampScreenFraction({ x: drag.currentX, y: drag.currentY }, box)
            if (cur !== null) {
              next = next.run(
                SendWsPointer.make({ id: $.props.id, phase: "move", x: cur.x, y: cur.y }).pipe(
                  Command.map(() => SessionMessage.SentInput())
                )
              )
            }
          }
          return next
        }
      }
      return $.evolve({ drag: { ...drag, box } })
    },
    MovedScreen: ($, { pointerId, x, y }) => {
      const drag = $.model.drag
      if (drag === null || drag.pointerId !== pointerId) return $.model
      const maxDistance = Math.max(drag.maxDistance, Math.hypot(x - drag.startX, y - drag.startY))
      const evolved = $.evolve({
        drag: { ...drag, currentX: x, currentY: y, maxDistance, path: appendDragPathPoint(drag.path, x, y) }
      })
      if (drag.wsLive && drag.box !== null) {
        const pt = clampScreenFraction({ x, y }, drag.box)
        if (pt !== null) {
          return evolved.run(
            SendWsPointer.make({ id: $.props.id, phase: "move", x: pt.x, y: pt.y }).pipe(
              Command.map(() => SessionMessage.SentInput())
            )
          )
        }
      }
      return evolved
    },
    CanceledScreen: ($, { pointerId }) => {
      const drag = $.model.drag
      if (drag === null || drag.pointerId !== pointerId) return $.model
      if (drag.wsLive && drag.box !== null) {
        const pt = clampScreenFraction({ x: drag.currentX, y: drag.currentY }, drag.box)
        if (pt !== null) {
          return $.evolve({ drag: null }).run(
            SendWsPointer.make({ id: $.props.id, phase: "up", x: pt.x, y: pt.y }).pipe(
              Command.map(() => SessionMessage.SentInput())
            )
          )
        }
      }
      return $.evolve({ drag: null })
    },
    ReleasedScreen: ($, { pointerId, x, y, at }) => {
      const drag = $.model.drag
      if (drag === null || drag.pointerId !== pointerId) return $.model
      const moved = {
        ...drag,
        currentX: x,
        currentY: y,
        maxDistance: Math.max(drag.maxDistance, Math.hypot(x - drag.startX, y - drag.startY))
      }
      if (moved.box === null) {
        return $.evolve({ drag: moved }).run(HtmlCommand.measure(Screen, (rect) =>
          SessionMessage.MeasuredRelease({
            pointerId,
            x,
            y,
            at,
            box: rect._tag === "Some"
              ? { left: rect.value.left, top: rect.value.top, width: rect.value.width, height: rect.value.height }
              : null
          })))
      }
      const input = gestureInputForRelease(moved, { x, y }, moved.box, at)
      if (input === null) return $.evolve({ drag: null })
      if (directInputOwnsGesture($.model, currentHostHealth($.queries.host), $.props.id)) {
        // Direct listener already sent down/up; only show local tap feedback.
        if (input._tag !== "tap") return $.evolve({ drag: null })
        const seq = ($.model.tap?.seq ?? 0) + 1
        return $.evolve({ drag: null, tap: { x: input.x, y: input.y, seq } })
          .run(Wait.make({ ms: TAP_FEEDBACK_MS }).pipe(Command.map(() => SessionMessage.ExpiredTap({ seq }))))
      }
      if (moved.wsLive) {
        const end = clampScreenFraction({ x, y }, moved.box)
        const wsUp = end === null
          ? SendInput.make({ id: $.props.id, input }).pipe(Command.match({
            onSuccess: () => SessionMessage.SentInput(),
            onFailure: failInput
          }))
          : SendWsPointer.make({ id: $.props.id, phase: "up", x: end.x, y: end.y }).pipe(
            Command.map((ok) => ok ? SessionMessage.SentInput() : SessionMessage.FallbackHttpInput({ input }))
          )
        if (input._tag === "tap") {
          const seq = ($.model.tap?.seq ?? 0) + 1
          return $.evolve({ drag: null, tap: { x: input.x, y: input.y, seq } })
            .run(wsUp)
            .run(Wait.make({ ms: TAP_FEEDBACK_MS }).pipe(Command.map(() => SessionMessage.ExpiredTap({ seq }))))
        }
        return $.evolve({ drag: null }).run(wsUp)
      }
      if (input._tag === "tap") {
        const seq = ($.model.tap?.seq ?? 0) + 1
        return $.evolve({ drag: null, tap: { x: input.x, y: input.y, seq } })
          .run(
            SendInput.make({ id: $.props.id, input }).pipe(Command.match({
              onSuccess: () => SessionMessage.SentInput(),
              onFailure: failInput
            }))
          )
          .run(Wait.make({ ms: TAP_FEEDBACK_MS }).pipe(Command.map(() => SessionMessage.ExpiredTap({ seq }))))
      }
      return $.evolve({ drag: null }).run(
        SendInput.make({ id: $.props.id, input }).pipe(Command.match({
          onSuccess: () => SessionMessage.SentInput(),
          onFailure: failInput
        }))
      )
    },
    MeasuredRelease: ($, { pointerId, x, y, at, box }) => {
      const drag = $.model.drag
      if (drag === null || drag.pointerId !== pointerId) return $.model
      if (box === null) return $.evolve({ drag: null })
      const moved = {
        ...drag,
        currentX: x,
        currentY: y,
        maxDistance: Math.max(drag.maxDistance, Math.hypot(x - drag.startX, y - drag.startY))
      }
      const input = gestureInputForRelease(moved, { x, y }, box, at)
      if (input === null) return $.evolve({ drag: null })
      if (directInputOwnsGesture($.model, currentHostHealth($.queries.host), $.props.id)) {
        // Direct listener already sent down/up; only show local tap feedback.
        if (input._tag !== "tap") return $.evolve({ drag: null })
        const seq = ($.model.tap?.seq ?? 0) + 1
        return $.evolve({ drag: null, tap: { x: input.x, y: input.y, seq } })
          .run(Wait.make({ ms: TAP_FEEDBACK_MS }).pipe(Command.map(() => SessionMessage.ExpiredTap({ seq }))))
      }
      if (input._tag === "tap" && canUseWsInput($.model, currentHostHealth($.queries.host), $.props.id)) {
        const seq = ($.model.tap?.seq ?? 0) + 1
        return $.evolve({ drag: null, tap: { x: input.x, y: input.y, seq } })
          .run(
            SendWsPointer.make({ id: $.props.id, phase: "down", x: input.x, y: input.y }).pipe(
              Command.map(() => SessionMessage.SentInput())
            )
          )
          .run(
            SendWsPointer.make({ id: $.props.id, phase: "up", x: input.x, y: input.y }).pipe(
              Command.map((ok) => ok ? SessionMessage.SentInput() : SessionMessage.FallbackHttpInput({ input }))
            )
          )
          .run(Wait.make({ ms: TAP_FEEDBACK_MS }).pipe(Command.map(() => SessionMessage.ExpiredTap({ seq }))))
      }
      if (input._tag === "tap") {
        const seq = ($.model.tap?.seq ?? 0) + 1
        return $.evolve({ drag: null, tap: { x: input.x, y: input.y, seq } })
          .run(
            SendInput.make({ id: $.props.id, input }).pipe(Command.match({
              onSuccess: () => SessionMessage.SentInput(),
              onFailure: failInput
            }))
          )
          .run(Wait.make({ ms: TAP_FEEDBACK_MS }).pipe(Command.map(() => SessionMessage.ExpiredTap({ seq }))))
      }
      return $.evolve({ drag: null }).run(
        SendInput.make({ id: $.props.id, input }).pipe(Command.match({
          onSuccess: () => SessionMessage.SentInput(),
          onFailure: failInput
        }))
      )
    },
    PressedKey: ($, { key }) => {
      const { inputPill, wait } = inputPillFor($.model, keyPillLabel(key))
      const code = keyNameToHidCode(key)
      if (code !== null && canUseWsInput($.model, currentHostHealth($.queries.host), $.props.id)) {
        return $.evolve({ inputPill }).run(
          SendWsKey.make({ id: $.props.id, code }).pipe(
            Command.map((ok) =>
              ok ? SessionMessage.SentInput() : SessionMessage.FallbackHttpInput({ input: { _tag: "key", key } })
            )
          )
        ).run(wait)
      }
      return $.evolve({ inputPill }).run(
        SendInput.make({ id: $.props.id, input: { _tag: "key", key } }).pipe(Command.match({
          onSuccess: () => SessionMessage.SentInput(),
          onFailure: failInput
        }))
      ).run(wait)
    },
    PressedText: ($, { text }) => {
      const { inputPill, wait } = inputPillFor($.model, textPillLabel(text))
      if (canUseWsInput($.model, currentHostHealth($.queries.host), $.props.id)) {
        return $.evolve({ inputPill }).run(
          SendWsText.make({ id: $.props.id, text }).pipe(
            Command.map((ok) =>
              ok ? SessionMessage.SentInput() : SessionMessage.FallbackHttpInput({ input: { _tag: "text", text } })
            )
          )
        ).run(wait)
      }
      return $.evolve({ inputPill }).run(
        SendInput.make({ id: $.props.id, input: { _tag: "text", text } }).pipe(Command.match({
          onSuccess: () => SessionMessage.SentInput(),
          onFailure: failInput
        }))
      ).run(wait)
    },
    FocusedScreen: ($) => ($.model.stageFocused ? $.model : $.evolve({ stageFocused: true })),
    BlurredScreen: ($) => ($.model.stageFocused ? $.evolve({ stageFocused: false }) : $.model),
    ToggledTextBar: ($) => {
      if (!$.model.textBarOpen) {
        trackOnce("tool:clipboard", "tool_opened", { path: "/app", target: "clipboard" })
      }
      return $.evolve({ textBarOpen: (b) => !b })
    },
    UpdatedTextDraft: ($, { value }) => $.evolve({ textDraft: value }),
    SubmittedTextDraft: ($) => {
      if ($.model.textDraft.length === 0) return $.model
      const text = $.model.textDraft
      const { inputPill, wait } = inputPillFor($.model, textPillLabel(text))
      if (canUseWsInput($.model, currentHostHealth($.queries.host), $.props.id)) {
        return $.evolve({ inputPill }).run(
          SendWsText.make({ id: $.props.id, text }).pipe(
            Command.map((ok) =>
              ok
                ? SessionMessage.SentTextDraft()
                : SessionMessage.FallbackHttpInput({ input: { _tag: "text", text }, clearDraft: true })
            )
          )
        ).run(wait)
      }
      return $.evolve({ inputPill }).run(
        SendInput.make({ id: $.props.id, input: { _tag: "text", text } }).pipe(Command.match({
          onSuccess: () => SessionMessage.SentTextDraft(),
          onFailure: failInput
        }))
      ).run(wait)
    },
    SentTextDraft: ($) => $.evolve({ textDraft: "" }),
    ClickedDeviceButton: ($, { button }) => {
      const { inputPill, wait } = inputPillFor($.model, buttonPillLabel(button))
      const health = currentHostHealth($.queries.host)
      if (button === "rotate" && health?.capabilities?.deviceOverrides === true) {
        return $.evolve({ inputPill }).run(
          RotateDevice.make({ id: $.props.id }).pipe(Command.match({
            onSuccess: (res) => SessionMessage.SucceededRotate({ orientation: res.orientation }),
            onFailure: (error) => SessionMessage.FailedInput({ reason: error.reason })
          }))
        ).run(wait)
      }
      const evolved = $.evolve({ landscape: (l) => (button === "rotate" ? !l : l), inputPill })
      if (button !== "rotate" && button !== "lock" && canUseWsInput($.model, health, $.props.id)) {
        return evolved.run(
          SendWsButton.make({ id: $.props.id, name: button }).pipe(
            Command.map((ok) =>
              ok ? SessionMessage.SentInput() : SessionMessage.FallbackHttpInput({ input: { _tag: "button", button } })
            )
          )
        ).run(wait)
      }
      return evolved.run(
        SendInput.make({ id: $.props.id, input: { _tag: "button", button } }).pipe(Command.match({
          onSuccess: () => SessionMessage.SentInput(),
          onFailure: failInput
        }))
      ).run(wait)
    },
    FallbackHttpInput: ($, { input, clearDraft }) =>
      $.run(
        SendInput.make({ id: $.props.id, input }).pipe(Command.match({
          onSuccess: () => (clearDraft === true ? SessionMessage.SentTextDraft() : SessionMessage.SentInput()),
          onFailure: failInput
        }))
      ),
    SentInput: ($) => $.model,
    FailedInput: ($, { reason }) => {
      const { notice, wait } = flash($.model, `Input failed: ${reason}`, "error")
      return $.evolve({ notice }).run(wait)
    },
    ExpiredTap: ($, { seq }) => ($.model.tap?.seq === seq ? $.evolve({ tap: null }) : $.model),
    ExpiredInputPill: ($, { seq }) => ($.model.inputPill?.seq === seq ? $.evolve({ inputPill: null }) : $.model),
    ClickedScreenshot: ($) => {
      if ($.model.capturing) return $.model
      trackOnce("tool:screenshot", "tool_opened", { path: "/app", target: "screenshot" })
      return $.evolve({ capturing: true }).run(
        TakeScreenshot.make({ id: $.props.id }).pipe(Command.match({
          onSuccess: (shot) => SessionMessage.SucceededScreenshot({ name: shot.name }),
          onFailure: (error) => SessionMessage.FailedScreenshot({ reason: error.reason })
        }))
      )
    },
    SucceededScreenshot: ($, { name }) => {
      const { notice, wait } = flash($.model, `Saved ${name}`, "ok")
      return $.evolve({ capturing: false, notice }).run(wait)
    },
    FailedScreenshot: ($, { reason }) => {
      const { notice, wait } = flash($.model, `Screenshot failed: ${reason}`, "error")
      return $.evolve({ capturing: false, notice }).run(wait)
    },
    ToggledFullscreen: ($) => $.evolve({ fullscreen: (b) => !b }),
    ClickedZoomIn: ($) => $.evolve({ zoom: Math.min(ZOOM_MAX, $.model.zoom + ZOOM_STEP) }),
    ClickedZoomOut: ($) => $.evolve({ zoom: Math.max(ZOOM_MIN, $.model.zoom - ZOOM_STEP) }),
    ClickedZoomReset: ($) => $.evolve({ zoom: 100 }),
    PressedEscape: ($) => {
      if ($.model.deviceControlsOpen) return $.evolve({ deviceControlsOpen: false })
      if ($.model.qualityMenuOpen) return $.evolve({ qualityMenuOpen: false })
      return $.model.fullscreen ? $.evolve({ fullscreen: false }) : $.model
    },
    ClickedStop: ($) =>
      $.model.stopping ? $.model : $.evolve({ stopping: true }).run(
        StopSession.make({ id: $.props.id }).pipe(Command.match({
          onSuccess: () => SessionMessage.SucceededStopSession(),
          onFailure: (error) => SessionMessage.FailedStopSession({ reason: error.reason })
        }))
      ),
    SucceededStopSession: ($) => {
      const { notice, wait } = flash($.model, "Session stopped", "ok")
      return $.evolve({ stopping: false, mode: "view", notice }).run(wait)
    },
    FailedStopSession: ($, { reason }) => {
      const { notice, wait } = flash($.model, `Couldn't stop: ${reason}`, "error")
      return $.evolve({ stopping: false, notice }).run(wait)
    },
    SessionStopped: ($) => {
      if ($.model.finalizing) return $.model
      return $.evolve({ finalizing: true, finalizingAttempts: 1 }).run(
        CheckRecordingReady.make({ id: $.props.id }).pipe(
          Command.map((ready) =>
            ready
              ? SessionMessage.RedirectedToRecording()
              : SessionMessage.RecordingProbeFailed({ attempt: 1 })
          )
        )
      )
    },
    ProbeRecording: ($, { attempt }) =>
      $.run(
        CheckRecordingReady.make({ id: $.props.id }).pipe(
          Command.map((ready) =>
            ready
              ? SessionMessage.RedirectedToRecording()
              : SessionMessage.RecordingProbeFailed({ attempt })
          )
        )
      ),
    RecordingProbeFailed: ($, { attempt }) => {
      if (attempt >= RECORDING_PROBE_MAX_ATTEMPTS) {
        return $.run(
          AppNavigation.Recording.replace({ params: { domain: activeDomain(), id: $.props.id } }).pipe(Command.asNoop)
        )
      }
      const next = attempt + 1
      return $.evolve({ finalizingAttempts: next }).run(
        Wait.make({ ms: RECORDING_PROBE_INTERVAL_MS }).pipe(
          Command.map(() => SessionMessage.ProbeRecording({ attempt: next }))
        )
      )
    },
    RedirectedToRecording: ($) =>
      $.run(AppNavigation.Recording.replace({ params: { domain: activeDomain(), id: $.props.id } }).pipe(Command.asNoop)),
    ClickedCopy: ($, { text, label }) =>
      $.run(CopyText.make({ text }).pipe(Command.map((ok) => SessionMessage.CopiedText({ ok, label })))),
    CopiedText: ($, { ok, label }) => {
      const { notice, wait } = flash($.model, ok ? `Copied ${label}` : "Clipboard unavailable", ok ? "ok" : "error")
      return $.evolve({ notice }).run(wait)
    },
    ExpiredNotice: ($, { seq }) => ($.model.notice?.seq === seq ? $.evolve({ notice: null }) : $.model),
    FailedStream: ($) => {
      const session = AsyncResult.isSuccess($.queries.session) ? $.queries.session.value : null
      if (session?.status === "stopped") return $.evolve({ stream: "failed" })
      return $.evolve({ stream: "failed" }).run(
        Wait.make({ ms: STREAM_RETRY_MS }).pipe(Command.map(() => SessionMessage.RetriedStream()))
      )
    },
    LoadedStream: ($) => $.evolve({ stream: "live" }),
    // Cloudflare Tunnel closes long-lived MJPEG responses (~100s), so refresh
    // the stream URL before it can freeze the <img> on its last frame.
    RefreshedStream: ($) => {
      if ($.model.stream !== "live") return $.model
      const session = AsyncResult.isSuccess($.queries.session) ? $.queries.session.value : null
      return session?.status === "stopped" ? $.model : $.evolve({ streamAttempt: (n) => n + 1 })
    },
    RetriedStream: ($) => {
      if ($.model.stream !== "failed") return $.model
      const session = AsyncResult.isSuccess($.queries.session) ? $.queries.session.value : null
      return session?.status === "stopped"
        ? $.model
        : $.evolve({ stream: "loading", streamAttempt: (n) => n + 1 })
    },
    VideoStreamConnecting: ($) =>
      $.model.streamTransport !== "ws" || $.model.stream === "live"
        ? $.model
        : $.evolve({ stream: "loading" }),
    VideoStreamLive: ($, { codec, fps, latencyMs, latencyHistory }) =>
      $.model.streamTransport !== "ws"
        ? $.model
        : $.evolve({
          stream: "live",
          streamCodec: codec,
          streamFps: fps,
          streamLatencyMs: latencyMs,
          streamLatencyHistory: latencyHistory
        }),
    VideoStreamFallback: ($) =>
      $.evolve({
        streamTransport: "mjpeg",
        stream: "loading",
        streamCodec: null,
        streamFps: 0,
        streamLatencyMs: null,
        streamLatencyHistory: [],
        qualityMenuOpen: false,
        streamAttempt: (n) => n + 1
      }),
    ToggledQualityMenu: ($) => $.evolve({ qualityMenuOpen: (open) => !open }),
    ClosedQualityMenu: ($) => ($.model.qualityMenuOpen ? $.evolve({ qualityMenuOpen: false }) : $.model),
    PickedStreamQuality: ($, { quality }) => {
      storeLiveQuality(quality)
      sendVideoWsQuality($.props.id, quality)
      return $.evolve({ streamQuality: quality, activeStreamQuality: quality, qualityMenuOpen: false })
    },
    ToggledStreamAdaptive: ($) => {
      const next = !$.model.streamAdaptive
      storeLiveAdaptive(next)
      setVideoWsAdaptive($.props.id, next)
      return $.evolve({
        streamAdaptive: next,
        activeStreamQuality: next ? $.model.activeStreamQuality : $.model.streamQuality
      })
    },
    AdaptiveQualityChanged: ($, { quality }) => $.evolve({ activeStreamQuality: quality }),
    ToggledLogs: ($) => {
      if ($.model.logsOpen) {
        return $.evolve({ logsOpen: false, logsWsState: "idle" })
      }
      trackOnce("tool:logs", "tool_opened", { path: "/app", target: "logs" })
      const hostInfo = AsyncResult.isSuccess($.queries.host) ? $.queries.host.value : null
      const session = AsyncResult.isSuccess($.queries.session) ? $.queries.session.value : null
      const ended = session?.status === "stopped"
      const caps = hostInfo?.health?.capabilities
      const logsWsSupported = caps?.logsWs === true
      if (logsWsSupported && !ended) {
        return $.evolve({
          logsOpen: true,
          logsLoading: false,
          logsUnavailable: false,
          logsError: null,
          logsWsFallback: false,
          logsWsState: "connecting"
        })
      }
      return $.evolve({
        logsOpen: true,
        logsLoading: true,
        logsUnavailable: false,
        logsError: null,
        logsWsFallback: true,
        logsWsState: "idle"
      }).run(fetchLogs($.props.id))
    },
    RefreshedLogs: ($) => {
      if (!$.model.logsOpen || $.model.logsUnavailable) return $.model
      return $.evolve({ logsLoading: true, logsError: null }).run(fetchLogs($.props.id))
    },
    LoadedLogs: ($, { lines, updatedAt }) => {
      const startSeq = $.model.logsNextSeq
      const rows = lines.map((line, index) => ({
        id: startSeq + index,
        ts: "",
        level: logLevelFromLine(line),
        tag: "",
        message: line,
        raw: line
      }))
      return $.evolve({
        logs: rows,
        logsNextSeq: startSeq + rows.length,
        logsUpdatedAt: updatedAt,
        logsLoading: false,
        logsUnavailable: false,
        logsError: null
      })
    },
    FailedLogs: ($, { reason }) =>
      reason === "LOGS_UNAVAILABLE"
        ? $.evolve({ logsLoading: false, logsUnavailable: true, logsError: null })
        : $.evolve({ logsLoading: false, logsError: reason }),
    LogsWsConnecting: ($) =>
      $.model.logsOpen && !$.model.logsWsFallback
        ? $.evolve({ logsWsState: "connecting", logsError: null })
        : $.model,
    LogsWsConnected: ($) =>
      $.model.logsOpen && !$.model.logsWsFallback
        ? $.evolve({ logsWsState: "live", logsLoading: false, logsUnavailable: false, logsError: null })
        : $.model,
    LogsWsEntry: ($, entry) => {
      if (!$.model.logsOpen) return $.model
      const seq = $.model.logsNextSeq
      const nextRow: LogRow = {
        id: seq,
        ts: entry.ts,
        level: entry.level,
        tag: entry.tag,
        message: entry.message,
        raw: formatLogEntryLine(entry)
      }
      const nextLogs = $.model.logs.length >= MAX_LOG_ENTRIES
        ? [...$.model.logs.slice(-(MAX_LOG_ENTRIES - 1)), nextRow]
        : [...$.model.logs, nextRow]
      return $.evolve({
        logs: nextLogs,
        logsNextSeq: seq + 1,
        logsWsState: "live",
        logsLoading: false,
        logsError: null,
        logsUpdatedAt: $.model.now > 0 ? $.model.now : $.model.logsUpdatedAt
      })
    },
    LogsWsFallback: ($, { reason }) => {
      if (!$.model.logsOpen || $.model.logsWsFallback) return $.model
      const hostInfo = AsyncResult.isSuccess($.queries.host) ? $.queries.host.value : null
      if (hostInfo?.health?.capabilities?.logs === true) {
        return $.evolve({
          logsWsFallback: true,
          logsWsState: "idle",
          logsLoading: true,
          logsError: null
        }).run(fetchLogs($.props.id))
      }
      return $.evolve({
        logsWsFallback: true,
        logsWsState: "idle",
        logsLoading: false,
        logsError: reason
      })
    },
    UpdatedLogsFilter: ($, { value }) => $.evolve({ logsFilter: value }),
    ClearedLogs: ($) => $.evolve({ logs: [], logsError: null }),
    ToggledInstallBar: ($) => {
      if (!$.model.installBarOpen) {
        trackOnce("tool:files", "tool_opened", { path: "/app", target: "files" })
      }
      return $.evolve({ installBarOpen: (b) => !b })
    },
    UpdatedInstallUrlDraft: ($, { value }) => $.evolve({ installUrlDraft: value }),
    SubmittedInstallUrl: ($) => {
      if ($.model.installing) return $.model
      const url = $.model.installUrlDraft.trim()
      if (url.length === 0) return $.model
      if (!/^https?:\/\/\S+$/i.test(url)) {
        const { notice, wait } = flash($.model, "Enter a valid http:// or https:// app URL", "error")
        return $.evolve({ notice }).run(wait)
      }
      const label = url.split("/").filter(Boolean).pop() ?? url
      return $.evolve({ installing: true, installingLabel: label }).run(
        InstallAppUrl.make({ id: $.props.id, url, launch: true }).pipe(
          Command.match({
            onSuccess: (res) => SessionMessage.SucceededInstall({ label, bundleId: res.bundleId }),
            onFailure: (error) => SessionMessage.FailedInstall({ reason: error.reason })
          })
        )
      )
    },
    EnteredStageDrop: ($) => ($.model.dropActive ? $.model : $.evolve({ dropActive: true })),
    LeftStageDrop: ($) => ($.model.dropActive ? $.evolve({ dropActive: false }) : $.model),
    DroppedAppFile: ($, { file }) => {
      if ($.model.installing) return $.evolve({ dropActive: false })
      if (!isInstallableAppFilename(file.name)) {
        const { notice, wait } = flash(
          $.model,
          `Unsupported file "${file.name}". Drop an .apk, .tar.gz, or .zip build.`,
          "error"
        )
        return $.evolve({ dropActive: false, notice }).run(wait)
      }
      return $.evolve({ dropActive: false, installing: true, installingLabel: file.name }).run(
        InstallAppFile.make({ id: $.props.id, file, launch: true }).pipe(
          Command.match({
            onSuccess: (res) => SessionMessage.SucceededInstall({ label: file.name, bundleId: res.bundleId }),
            onFailure: (error) => SessionMessage.FailedInstall({ reason: error.reason })
          })
        )
      )
    },
    SucceededInstall: ($, { label, bundleId }) => {
      const session = AsyncResult.isSuccess($.queries.session) ? $.queries.session.value : null
      trackEvent("app_uploaded", {
        path: "/app",
        ...(session ? { target: session.platform } : {})
      })
      const target = bundleId ?? label
      const { notice, wait } = flash($.model, `Installed ${target}`, "ok")
      return $.evolve({
        installing: false,
        installingLabel: null,
        installUrlDraft: "",
        installBarOpen: false,
        notice
      }).run(wait)
    },
    FailedInstall: ($, { reason }) => {
      const { notice, wait } = flash($.model, `Install failed: ${reason}`, "error")
      return $.evolve({ installing: false, installingLabel: null, notice }).run(wait)
    },
    StartedRename: ($, { name }) => $.evolve({ renaming: true, renameDraft: name }),
    UpdatedRenameDraft: ($, { name }) => $.evolve({ renameDraft: name }),
    CanceledRename: ($) => $.evolve({ renaming: false, renameDraft: "" }),
    SubmittedRename: ($) => {
      const name = $.model.renameDraft.trim()
      if (name.length === 0) return $.model
      const session = AsyncResult.isSuccess($.queries.session) ? $.queries.session.value : null
      if (session !== null && session.name === name) {
        return $.evolve({ renaming: false, renameDraft: "" })
      }
      return $.run(
        RenameSession.make({ id: $.props.id, name }).pipe(
          Command.match({
            onSuccess: (updated) => SessionMessage.SucceededRename({ name: updated.name }),
            onFailure: (error) => SessionMessage.FailedRename({ reason: error.reason })
          })
        )
      )
    },
    SucceededRename: ($, { name }) => {
      const { notice, wait } = flash($.model, `Renamed session to ${name}`, "ok")
      return $.evolve({ renaming: false, renameDraft: name, notice }).run(wait)
    },
    FailedRename: ($, { reason }) => {
      const { notice, wait } = flash($.model, `Couldn't rename: ${reason}`, "error")
      return $.evolve({ notice }).run(wait)
    },
    ToggledPersist: ($, { persist }) =>
      $.run(
        SetSessionPersist.make({ id: $.props.id, persist }).pipe(
          Command.match({
            onSuccess: (updated) => SessionMessage.SucceededPersist({ persist: updated.persist === true }),
            onFailure: (error) => SessionMessage.FailedPersist({ reason: error.reason })
          })
        )
      ),
    SucceededPersist: ($, { persist }) => {
      const { notice, wait } = flash(
        $.model,
        persist ? "Session will persist its simulator on stop" : "Session persistence disabled",
        "ok"
      )
      return $.evolve({ notice }).run(wait)
    },
    FailedPersist: ($, { reason }) => {
      const { notice, wait } = flash($.model, `Couldn't update persistence: ${reason}`, "error")
      return $.evolve({ notice }).run(wait)
    },
  },
  subscriptions: ({ model, queries }) => {
    const hostInfo = AsyncResult.isSuccess(queries.host) ? queries.host.value : null
    const host = hostInfo?.health ?? null
    const session = AsyncResult.isSuccess(queries.session) ? queries.session.value : null
    const ended = session?.status === "stopped"
    const transport = effectiveStreamTransport(model, host)
    const pollingLogs = model.logsOpen && !ended && !model.logsUnavailable && !useLogsWs(model, host, ended)
    return [
      Subscription.make(
        "clock",
        Stream.tick("1 second").pipe(
          Stream.mapEffect(() => Clock.currentTimeMillis),
          Stream.map((now) => SessionMessage.Ticked({ now }))
        )
      ),
      ...(transport === "mjpeg" && model.stream === "live" && !ended
        ? [
          Subscription.make(
            "stream-refresh",
            Stream.tick(`${STREAM_REFRESH_MS} millis`).pipe(
              Stream.drop(1),
              Stream.map(() => SessionMessage.RefreshedStream())
            )
          )
        ]
        : []),
      ...(pollingLogs
        ? [
          Subscription.make(
            "logs-poll",
            Stream.tick(`${LOG_POLL_MS} millis`).pipe(
              Stream.drop(1),
              Stream.map(() => SessionMessage.RefreshedLogs())
            )
          )
        ]
        : []),
      HtmlSubscription.onDocument(
        "keydown",
        (payload) => {
          if (payload.defaultPrevented) return undefined
          if (model.lightboxShotId !== null) return undefined
          if (payload.key === "Escape" && model.renaming) return SessionMessage.CanceledRename()
          if (payload.key === "Escape" && model.fullscreen) return SessionMessage.PressedEscape()
          const session = AsyncResult.isSuccess(queries.session) ? queries.session.value : null
          if (session?.status === "stopped" || model.renaming) return undefined
          if (payload.editable || payload.composing) return undefined
          const keyboardActive = model.mode === "interact" || model.stageFocused || model.textBarOpen
          if (!keyboardActive) return undefined
          const special = specialKey(payload.key)
          if (special !== undefined) return SessionMessage.PressedKey({ key: special })
          if (payload.ctrl || payload.meta || payload.alt) return undefined
          if (payload.key.length === 1) return SessionMessage.PressedText({ text: payload.key })
          return undefined
        },
        { preventDefault: true }
      )
    ]
  },
  head: () => [Head.title("Live session")],
  view: (h, model) => {
    const errorView = (error: ApiError | null) => {
      const hostInfo = AsyncResult.isSuccess(h.queries.host) ? h.queries.host.value : null
      const connection = hostInfo?.connection ?? getActiveHost() ?? LOCALHOST_HOST
      const hostName = connection.name.trim() !== ""
        ? connection.name.trim()
        : hostInfo?.health?.host ?? "the active host"
      const recordings = AsyncResult.isSuccess(h.queries.recordings) ? h.queries.recordings.value : null
      const recording = recordings?.find((rec) => rec.id === h.props.id || rec.sessionId === h.props.id)
      return SessionErrorState(h, {
        id: h.props.id,
        error,
        hostName,
        recordingId: recording?.id ?? null
      })
    }
    return AsyncResult.matchWithError(h.queries.session, {
      onInitial: () =>
        h.div.class("page", "session-page", "is-loading").attr("aria-busy", "true").children(
          SessionLoadingSkeleton(h)
        ),
      onError: (error) => errorView(error),
      onDefect: () => errorView(null),
      onSuccess: ({ value: session }) => {
        trackOnce(`session_opened:${session.id}`, "session_opened", {
          path: "/app",
          target: session.platform
        })
        const hostInfo = AsyncResult.isSuccess(h.queries.host) ? h.queries.host.value : null
        const host = hostInfo?.health ?? null
        const connection = hostInfo?.connection ?? LOCALHOST_HOST
        const activity = AsyncResult.isSuccess(h.queries.activity) ? h.queries.activity.value : []
        const activityState = AsyncResult.isSuccess(h.queries.activity)
          ? "ready"
          : AsyncResult.isFailure(h.queries.activity) ? "failed" : "loading"
        const shots = AsyncResult.isSuccess(h.queries.screenshots) ? h.queries.screenshots.value : []
        const apps = AsyncResult.isSuccess(h.queries.apps) ? h.queries.apps.value : null
        const vitals = AsyncResult.isSuccess(h.queries.vitals)
          ? h.queries.vitals.value
          : AsyncResult.isFailure(h.queries.vitals) ? [] : null
        return SessionView(h, model, session, host, activity, activityState, shots, connection, apps, vitals)
      }
    })
  }
})

const FinalizingScrubber = <M extends SessionMessage>(h: Html.H<M>) =>
  h.div.class("finalizing-dock", "scrubber-skeleton").attr("aria-hidden", "true").children(
    h.div.class("scrubber-markers", "finalizing-markers").children(
      h.span.class("skeleton-block", "sk-marker-dot", "is-first"),
      h.span.class("skeleton-block", "sk-marker-dot"),
      h.span.class("skeleton-block", "sk-marker-dot")
    ),
    h.div.class("scrubber-track", "finalizing-track").children(
      h.div.class("scrubber-rail").children(
        h.span.class("skeleton-block", "finalizing-rail")
      )
    ),
    h.div.class("player-toolbar", "finalizing-toolbar").children(
      h.div.class("player-toolbar-left").children(
        h.span.class("skeleton-block", "sk-play-btn"),
        h.span.class("skeleton-block", "sk-time")
      ),
      h.div.class("player-toolbar-right").children(
        h.span.class("skeleton-block", "sk-toolbar-btn"),
        h.span.class("skeleton-block", "sk-toolbar-btn")
      )
    )
  )

const BootingOverlay = <M extends SessionMessage>(h: Html.H<M>) =>
  h.div.class("booting-overlay").attrs({
    role: "status",
    "aria-live": "polite",
    "aria-label": "Starting simulator"
  }).children(
    // Shimmer the whole screen (any aspect: phone or iPad) with a small status chip, instead of a spinner card.
    h.span.class("skeleton-block", "booting-screen-shimmer").attr("aria-hidden", "true"),
    h.div.class("booting-overlay-card").children(
      h.span.class("booting-spinner").attr("aria-hidden", "true"),
      h.span.class("booting-overlay-text").children("Starting simulator")
    )
  )

/** iPads (and any wide non-foldable screen) get a tablet frame: thinner bezel, smaller corners, no notch. */
const isTabletDevice = (name: string, aspectRatio: number, foldable?: boolean): boolean => {
  if (foldable === true || isFoldableDeviceName(name)) return false
  return isTabletDeviceName(name) || aspectRatio > 0.62
}

const SessionLoadingSkeleton = <M extends SessionMessage>(h: Html.H<M>) =>
  h.div.class("session-skeleton").attrs({ role: "status", "aria-label": "Connecting to session" }).children(
    h.div.class("session-skeleton-header").children(
      h.span.class("skeleton-block", "sk-back"),
      h.div.class("session-skeleton-heading").children(
        h.span.class("skeleton-block", "sk-title"),
        h.span.class("skeleton-block", "sk-sub")
      ),
      h.div.class("session-skeleton-actions").children(
        h.span.class("skeleton-block", "sk-pill"),
        h.span.class("skeleton-block", "sk-btn"),
        h.span.class("skeleton-block", "sk-btn-wide")
      )
    ),
    h.div.class("stage-status").children(h.span.class("skeleton-block", "sk-status")),
    h.div.class("session-skeleton-body").children(
      h.div.class("device-viewport").children(
        h.div.class("device", "device-skeleton").children(
          h.div.class("device-bezel").children(
            h.div.class("device-screen").children(
              h.div.class("skeleton-block", "device-skeleton-screen")
            )
          )
        )
      )
    )
  )

const SessionView = <M extends SessionMessage>(
  h: Html.H<M>,
  model: Model,
  session: Session,
  host: HostHealth | null,
  activity: ReadonlyArray<ActivityEntry>,
  activityState: "loading" | "ready" | "failed",
  shots: ReadonlyArray<Screenshot>,
  connection: HostConnection,
  apps: ReadonlyArray<SessionApp> | null,
  vitals: ReadonlyArray<VitalsSample> | null
) => {
  const ended = session.status === "stopped"
  const finalizing = ended
  const elapsed = (session.endedAt ?? model.now) - session.startedAt
  const timer = ended ? duration(elapsed) : model.now === 0 ? "--:--:--" : longClock(elapsed)
  const snippet = attachSnippet(host, session.id)
  const send = (message: SessionMessage) => message as M
  const latest = activity.at(-1)
  const canRename = true
  const canInstall = host?.capabilities?.install === true
  const canPersist = host?.capabilities?.persistSessions === true && (session.platform === "ios" || session.persist === true)
  const canDeviceControls = host?.capabilities?.deviceControl === true
  const mobileStatus = ended ? "ended" : model.stream === "loading" ? null : streamLabel(model, host)
  const wsLive = !ended && model.stream === "live" && effectiveStreamTransport(model, host) === "ws"
  const inspectorTabs = InspectorTabs(h, {
    props: {
      value: model.tab,
      tabs: [{ value: "activity" }, { value: "screenshots" }, { value: "performance" }, { value: "connect" }]
    },
    onEmit: { Selected: ({ value }) => send(SessionMessage.PickedTab({ tab: value })) },
    view: (tabs) =>
      tabs.root(h.div.class("inspector-tabs")).children(
        tabs.list(h.div.class("tabs").attr("aria-label", "Inspector")).children(
          (
            [
              ["activity", "Activity", "zap", activity.length],
              ["screenshots", "Screenshots", "image", shots.length],
              ["performance", "Performance", "activity", null],
              ["connect", "Connect", "terminal", null]
            ] as const
          ).map(([tab, label, icon, count]) =>
            tabs.tab({
              element: h.button.class("tab", model.tab === tab && "is-active").attr("aria-label", label).attr("title", label),
              value: tab
            }).children(
              h.span.class("tab-icon").attr("aria-hidden", "true").children(Icon(h, icon, 15)),
              h.span.class("tab-label").children(label),
              count === null ? null : h.span.class("tab-count", "mono").children(`${count}`)
            )
          )
        ),
        tabs.panel({ element: h.div.class("inspector-panel"), value: "activity" })?.children(
          ActivityRail(h, model, activity, activityState, shots, ended, connection)
        ),
        tabs.panel({ element: h.div.class("inspector-panel"), value: "screenshots" })?.children(
          Gallery(h, shots, ended, connection)
        ),
        tabs.panel({ element: h.div.class("inspector-panel"), value: "performance" })?.children(
          VitalsPanel(h, vitals, ended)
        ),
        tabs.panel({ element: h.div.class("inspector-panel"), value: "connect" })?.children(
          Connect(h, model, session, host, apps)
        )
      )
  })

  return h.div.class(
    "page",
    "session-page",
    model.fullscreen && "is-fullscreen",
    finalizing && "is-finalizing"
  ).attrs(finalizing ? { "aria-busy": "true" } : {}).children(
    // ── Header ──
    h.header.class("session-header").children(
      h.a.class("back-btn").attrs({ href: AppRoute.Sessions.href({ params: { domain: activeDomain() } }), "aria-label": "Back to sessions" }).children(
        Icon(h, "arrowLeft", 14),
        h.span.class("desk-only").children("Sessions")
      ),
      h.span.class("v-divider", "desk-only"),
      h.div.class("session-heading").children(
        h.div.class("session-title-row").children(
          model.renaming
            ? h.form.class("session-rename-form").on("submit", send(SessionMessage.SubmittedRename())).children(
              h.input.class("session-rename-input")
                .attrs({ type: "text", "aria-label": "Session name", autocomplete: "off", spellcheck: "false" })
                .value(model.renameDraft)
                .on("input", ({ value }) => send(SessionMessage.UpdatedRenameDraft({ name: value }))),
              h.button.class("icon-btn", "rename-save").attrs({ type: "button", "aria-label": "Save session name" })
                .on("click", send(SessionMessage.SubmittedRename()))
                .children(Icon(h, "check", 13)),
              h.button.class("icon-btn", "rename-cancel").attrs({ type: "button", "aria-label": "Cancel rename" })
                .on("click", send(SessionMessage.CanceledRename()))
                .children(Icon(h, "x", 13))
            )
            : h.h1.class("session-title").children(session.name),
          !model.renaming && canRename
            ? h.button.class("icon-btn", "title-edit-btn")
              .attrs({ type: "button", "aria-label": "Rename session" })
              .on("click", send(SessionMessage.StartedRename({ name: session.name })))
              .children(Icon(h, "pencil", 13))
            : null,
          h.span.class("desk-only").children(StatusPill(h, session.status))
        ),
        h.div.class("session-sub", "desk-only").children(
          PlatformIcon(h, session.platform, 12),
          h.span.children(deviceLabel(session)),
          h.span.class("sep").children("·"),
          h.span.class("mono").children(`${session.id} on ${host?.host ?? "host"}`),
          AgentBadge(h, session.agent),
          GitBadge(h, session.gitCommit, session.gitBranch, session.url)
        ),
        h.div.class("session-sub", "mob-only").children(
          ended
            ? h.span.class("text-tertiary", "mono").children("ENDED")
            : session.recording === true
            ? h.span.class("rec-pill", "mono").attr("aria-label", "Recording active").children(
              h.span.class("rec-dot"),
              "REC"
            )
            : h.span.class("live-tag", "mono").children(h.span.class("dot", "dot-live"), "LIVE"),
          AgentBadge(h, session.agent)
        )
      ),
      h.div.class("session-actions").children(
        session.recording === true && !ended
          ? h.span.class("rec-pill", "desk-only", "mono").attr("aria-label", "Recording active").children(
            h.span.class("rec-dot"),
            "REC"
          )
          : null,
        canPersist
          ? h.button.class("btn", "btn-outline", "desk-only", "session-persist-btn", session.persist === true && "is-active")
            .attrs({
              type: "button",
              title: session.persist === true
                ? "Persisted: simulator clone is kept on stop and resumed by name"
                : "Persist: keep simulator clone on stop and resume by name",
              "aria-label": session.persist === true ? "Disable session persistence" : "Enable session persistence",
              "aria-pressed": `${session.persist === true}`
            })
            .on("click", send(SessionMessage.ToggledPersist({ persist: session.persist !== true })))
            .children(
              Icon(h, "database", 13),
              session.persist === true ? (session.resumed === true ? "Persisted · resumed" : "Persisted") : "Persist"
            )
          : null,
        h.span.class("session-timer", "desk-only", "mono", ended && "is-ended").attr("aria-label", "Elapsed").children(
          timer
        ),
        h.button.class("btn", "btn-outline", "desk-only", "session-icon-btn")
          .attrs({ type: "button", title: "Copy CLI command", "aria-label": "Copy CLI command" })
          .on("click", send(SessionMessage.ClickedCopy({ text: snippet, label: "CLI env" })))
          .children(Icon(h, "terminal", 13)),
        canInstall && !ended
          ? h.button.class("btn", "btn-outline", "desk-only", "session-icon-btn", model.installBarOpen && "is-active")
            .attrs({
              type: "button",
              title: "Install app",
              "aria-label": "Install app",
              "aria-pressed": `${model.installBarOpen}`
            })
            .disabled(model.installing)
            .on("click", send(SessionMessage.ToggledInstallBar()))
            .children(Icon(h, "download", 13))
          : null,
        ended ? null : h.button.class("btn", "btn-danger").attr("type", "button")
          .disabled(model.stopping)
          .on("click", send(SessionMessage.ClickedStop()))
          .children(
            h.span.class("stop-square", "on-danger"),
            model.stopping ? "Stopping…" : "Stop"
          )
      )
    ),
    h.div.class("stage-status").children(
      h.span.class("stage-status-label", "mono").children(
        [
          session.device.name,
          ended ? duration(elapsed) : clock(model.now === 0 ? 0 : elapsed),
          mobileStatus
        ].filter(Boolean).join(" · ")
      ),
      wsLive ? LatencyIndicator(h, model) : null,
      wsLive
        ? LiveQualityMenu(h, {
          quality: model.streamQuality,
          adaptive: model.streamAdaptive,
          activeQuality: model.activeStreamQuality,
          open: model.qualityMenuOpen,
          placement: "down",
          onToggle: () => send(SessionMessage.ToggledQualityMenu()),
          onClose: () => send(SessionMessage.ClosedQualityMenu()),
          onPickQuality: (quality) => send(SessionMessage.PickedStreamQuality({ quality })),
          onToggleAdaptive: () => send(SessionMessage.ToggledStreamAdaptive())
        })
        : null
    ),
    // ── Body ──
    h.div.class("session-body").children(
      (() => {
        const baseStage = h.section
          .class(
            "stage",
            model.landscape && "has-landscape",
            (model.textBarOpen || (model.installBarOpen && canInstall && !ended)) && "has-text-bar",
            model.dropActive && "is-drop-active",
            finalizing && "is-finalizing-stage"
          )
          .attr("aria-label", "Live device")
        const stageEl = canInstall && !ended
          ? baseStage
            .dropTarget({ accepts: ["Files"], dropEffect: "copy" })
            .on("dragenter", send(SessionMessage.EnteredStageDrop()))
            .on("dragleave", send(SessionMessage.LeftStageDrop()))
            .on("drop", ({ files }) => {
              const file = files[0]
              return file === undefined
                ? send(SessionMessage.LeftStageDrop())
                : send(SessionMessage.DroppedAppFile({ file }))
            })
          : baseStage
        return stageEl.children(
          DeviceFrame(h, model, session, connection, host),
          finalizing ? FinalizingScrubber(h) : ControlBar(h, model, session, canDeviceControls),
          !finalizing && canDeviceControls
            ? DeviceControlsPopover(h, {
              open: model.deviceControlsOpen,
              platform: session.platform,
              runtime: session.device.runtime,
              ended,
              loading: model.deviceSettingsLoading,
              waiting: model.deviceControlsWaiting,
              applying: model.deviceApplying,
              error: model.deviceSettingsError,
              settings: model.deviceSettings,
              displayInfo: model.displayInfo,
              foldable: session.device.foldable === true || isFoldableDeviceName(session.device.name),
              hingeAngleDraft: model.hingeAngleDraft,
              liquidGlassDraft: model.liquidGlassDraft,
              statusBarTime: model.statusBarTime,
              statusBarBattery: model.statusBarBattery,
              statusBarWifi: model.statusBarWifi,
              locationDraft: model.locationDraft,
              onClose: () => send(SessionMessage.ClosedDeviceControls()),
              onRefresh: () => send(SessionMessage.RefreshedDeviceSettings()),
              onRotate: (orientation) => send(SessionMessage.RequestedRotate({ orientation })),
              onShake: () => send(SessionMessage.RequestedShake()),
              onPosture: (posture) => send(SessionMessage.AppliedDeviceOverride({ patch: { posture } })),
              onHingeAngleInput: (value) => send(SessionMessage.UpdatedHingeAngleDraft({ value })),
              onHingeAngleCommit: (value) => send(SessionMessage.AppliedDeviceOverride({ patch: { hingeAngle: value } })),
              onAppearance: (appearance) => send(SessionMessage.AppliedDeviceOverride({ patch: { appearance } })),
              onTextSize: (textSize) => send(SessionMessage.AppliedDeviceOverride({ patch: { textSize } })),
              onLiquidGlassInput: (value) => send(SessionMessage.UpdatedLiquidGlassDraft({ value })),
              onLiquidGlassCommit: (value) => send(SessionMessage.AppliedDeviceOverride({ patch: { liquidGlass: value } })),
              onColorFilter: (colorFilter) => send(SessionMessage.AppliedDeviceOverride({ patch: { colorFilter } })),
              onToggle: (field, on) =>
                send(SessionMessage.AppliedDeviceOverride({ patch: { [field]: on ? "on" : "off" } })),
              onStatusBarTime: (value) => send(SessionMessage.UpdatedStatusBarTime({ value })),
              onStatusBarBattery: (value) => send(SessionMessage.UpdatedStatusBarBattery({ value })),
              onStatusBarWifi: (value) => send(SessionMessage.UpdatedStatusBarWifi({ value })),
              onStatusBarPreset: () => send(SessionMessage.RequestedStatusBarPreset()),
              onStatusBarApply: () => send(SessionMessage.RequestedStatusBarApply()),
              onStatusBarClear: () => send(SessionMessage.RequestedStatusBarClear()),
              onLocationDraft: (value) => send(SessionMessage.UpdatedLocationDraft({ value })),
              onLocationApply: () => send(SessionMessage.RequestedLocationApply()),
              onLocationClear: () => send(SessionMessage.RequestedLocationClear())
            })
            : null,
          !finalizing && model.dropActive && canInstall && !ended
            ? h.div.class("drop-overlay").attrs({ role: "status", "aria-label": "Drop app to install" }).children(
              h.div.class("drop-overlay-card").children(
                Icon(h, "download", 24),
                h.p.class("drop-overlay-title").children("Drop app to install"),
                h.p.class("drop-overlay-sub", "mono").children(
                  session.platform === "ios" ? ".app.tar.gz or .zip simulator build" : ".apk Android build"
                )
              )
            )
            : null,
          !finalizing && model.textBarOpen ? TextInputBar(h, model, ended) : null,
          !finalizing && model.installBarOpen && canInstall && !ended ? InstallUrlBar(h, model, session, ended) : null,
          finalizing
            ? null
            : h.div.class("log-strip", "desk-only").children(
              h.button.class("log-tab", "log-toggle", model.logsOpen && "is-active")
                .attrs({
                  type: "button",
                  "aria-expanded": `${model.logsOpen}`,
                  "aria-controls": "session-logs"
                })
                .on("click", send(SessionMessage.ToggledLogs()))
                .children(Icon(h, "chevronUp", 12), "Logs"),
              h.span.class("v-divider"),
              h.p.class("log-line", "mono").children(
                latest !== undefined
                  ? [
                    h.span.class("text-tertiary").children(timeOfDay(latest.at, true)),
                    " ",
                    h.span.class("text-link").children(latest.command),
                    ` ${latest.ref ?? ""} ${latest.args ?? ""} — ${latest.detail}`
                  ]
                  : activityState === "failed"
                  ? h.span.class("text-danger").children("Couldn't load activity.")
                  : activityState === "ready"
                  ? h.span.class("text-tertiary").children("No commands yet.")
                  : SkeletonText(h, "Waiting for activity", 160)
              ),
              h.span.class("log-status").children(
                wsLive
                  ? LiveQualityMenu(h, {
                    quality: model.streamQuality,
                    adaptive: model.streamAdaptive,
                    activeQuality: model.activeStreamQuality,
                    open: model.qualityMenuOpen,
                    placement: "up",
                    onToggle: () => send(SessionMessage.ToggledQualityMenu()),
                    onClose: () => send(SessionMessage.ClosedQualityMenu()),
                    onPickQuality: (quality) => send(SessionMessage.PickedStreamQuality({ quality })),
                    onToggleAdaptive: () => send(SessionMessage.ToggledStreamAdaptive())
                  })
                  : null,
                h.span.class(
                  "bar-meta",
                  "mono",
                  wsLive && model.streamFps > 0 && model.streamFps <= STREAM_IDLE_FPS_THRESHOLD && "is-idle"
                ).attrs(
                  wsLive && model.streamFps > 0 && model.streamFps <= STREAM_IDLE_FPS_THRESHOLD
                    ? { title: "Screen static. Frame rate ramps up automatically on motion." }
                    : {}
                ).children(ended ? "ended" : streamLabel(model, host)),
                wsLive ? LatencyIndicator(h, model) : null,
                h.span.class("dot", ended ? "dot-muted" : "dot-live")
              )
            ),
          !finalizing && model.logsOpen ? LogsDrawer(h, model, session, host, connection, send) : null
        )
      })(),
      h.aside.class("inspector").attr("aria-label", "Inspector").children(
        inspectorTabs
      )
    ),
    model.notice === null ? null : h.div.class("toast", `toast-${model.notice.tone}`).attr("role", "status")
      .children(Icon(h, model.notice.tone === "ok" ? "check" : "x", 13), model.notice.text),
    (() => {
      if (model.lightboxShotId === null) return null
      const lightboxItems: ReadonlyArray<ScreenshotLightboxItem> = shots.toReversed().flatMap((shot) =>
        shot.url === undefined
          ? []
          : [{
            id: shot.id,
            name: shot.name,
            url: mediaUrl(connection, shot.url),
            thumbUrl: artifactThumbnailUrl(connection, shot.url),
            at: shot.at,
            width: shot.width,
            height: shot.height
          }]
      )
      if (lightboxItems.length === 0) return null
      return ScreenshotLightbox(h, {
        key: `session-lightbox-${model.lightboxShotId}`,
        props: { items: lightboxItems, initialId: model.lightboxShotId, platform: session.platform },
        onEmit: { RequestedClose: () => send(SessionMessage.ClosedLightbox()) }
      })
    })()
  )
}

/** MJPEG stream URL; `attempt` busts the cache to reopen a dropped stream. */
export const streamSrc = (host: HostConnection, sessionId: string, attempt: number): string => {
  const url = mediaUrl(host, `/api/sessions/${encodeURIComponent(sessionId)}/stream`)
  if (attempt <= 0) return url
  return `${url}${url.includes("?") ? "&" : "?"}t=${attempt}`
}

export const STREAM_IDLE_FPS_THRESHOLD = 6

export const formatStreamLabel = (state: {
  readonly stream: "loading" | "live" | "failed"
  readonly streamTransport: "ws" | "mjpeg"
  readonly streamCodec: "h264" | "jpeg" | null
  readonly streamFps: number
}): string => {
  if (state.stream === "failed") return "stream offline"
  if (state.stream !== "live") return "connecting…"
  if (state.streamTransport === "mjpeg") return "live · MJPEG"
  const codecLabel = state.streamCodec === "h264" ? "H.264" : "WS"
  if (state.streamFps > STREAM_IDLE_FPS_THRESHOLD) {
    return `live · ${codecLabel} · ${state.streamFps} fps`
  }
  return state.streamFps > 0 ? `live · ${codecLabel} · idle` : `live · ${codecLabel}`
}

export const LATENCY_SPARKLINE_WIDTH = 44
export const LATENCY_SPARKLINE_HEIGHT = 14

export const formatLatencyLabel = (latencyMs: number | null): string =>
  latencyMs === null ? "— ms" : `${Math.round(latencyMs)} ms`

export const sparklinePoints = (
  history: ReadonlyArray<number>,
  width: number = LATENCY_SPARKLINE_WIDTH,
  height: number = LATENCY_SPARKLINE_HEIGHT
): string => {
  if (history.length === 0) return ""
  const inset = 1.5
  const usableWidth = Math.max(1, width - inset * 2)
  const usableHeight = Math.max(1, height - inset * 2)
  const min = Math.min(...history)
  const max = Math.max(...history)
  const span = max - min
  return history
    .map((value, index) => {
      const x = history.length === 1 ? width / 2 : inset + (usableWidth * index) / (history.length - 1)
      const y = span === 0 ? height / 2 : inset + usableHeight * (1 - (value - min) / span)
      return `${x.toFixed(1)},${y.toFixed(1)}`
    })
    .join(" ")
}

const LatencyIndicator = <M extends SessionMessage>(h: Html.H<M>, model: Model) => {
  const points = sparklinePoints(model.streamLatencyHistory)
  return h.span.class("latency").attrs({
    "aria-label": model.streamLatencyMs === null
      ? "Stream latency unavailable"
      : `Stream latency ${Math.round(model.streamLatencyMs)} ms`
  }).children(
    h.span.class("latency-sep").attr("aria-hidden", "true").children(" · "),
    h.span.class("latency-value", "mono").children(formatLatencyLabel(model.streamLatencyMs)),
    h.svg.class("latency-sparkline").attrs({
      width: `${LATENCY_SPARKLINE_WIDTH}`,
      height: `${LATENCY_SPARKLINE_HEIGHT}`,
      viewBox: `0 0 ${LATENCY_SPARKLINE_WIDTH} ${LATENCY_SPARKLINE_HEIGHT}`,
      fill: "none",
      "aria-hidden": "true"
    }).children(
      points === ""
        ? null
        : h.polyline.attrs({
          points,
          stroke: "currentColor",
          "stroke-width": "1.25",
          "stroke-linecap": "round",
          "stroke-linejoin": "round",
          "vector-effect": "non-scaling-stroke"
        })
    )
  )
}

const streamLabel = (model: Model, host: HostHealth | null) =>
  formatStreamLabel({ ...model, streamTransport: effectiveStreamTransport(model, host) })

const LogsDrawer = <M extends SessionMessage>(
  h: Html.H<M>,
  model: Model,
  session: Session,
  host: HostHealth | null,
  connection: HostConnection,
  send: (message: SessionMessage) => M
) => {
  const ended = session.status === "stopped"
  const wsMode = !model.logsUnavailable && useLogsWs(model, host, ended)
  const visible = filterLogRows(model.logs, model.logsFilter)
  const filtered = model.logsFilter.trim().length > 0
  const countLabel = filtered ? `${visible.length} / ${model.logs.length} lines` : `${model.logs.length} lines`
  const metaText = wsMode
    ? model.logsWsState === "connecting"
      ? "Connecting…"
      : countLabel
    : model.logsLoading
    ? SkeletonText(h, "Loading logs", 90)
    : model.logsUpdatedAt === null
    ? countLabel
    : `${countLabel} · updated ${timeOfDay(model.logsUpdatedAt, true)}`

  const baseSection = h.section
    .class("logs-drawer", "desk-only")
    .attrs({ id: "session-logs", "aria-label": "Session logs" })

  const section = wsMode
    ? baseSection.onMount(
      AttachLogStream({ sessionId: session.id, url: logsWsUrl(connection, session.id) }).pipe(
        Mount.map((event): M => {
          if (event._tag === "connected") return send(SessionMessage.LogsWsConnected())
          if (event._tag === "entry") {
            return send(
              SessionMessage.LogsWsEntry({
                ts: event.entry.ts,
                level: event.entry.level,
                tag: event.entry.tag,
                message: event.entry.message
              })
            )
          }
          if (event._tag === "fallback") return send(SessionMessage.LogsWsFallback({ reason: event.reason }))
          return send(SessionMessage.LogsWsConnecting())
        })
      )
    )
    : baseSection

  return section.children(
    h.div.class("logs-head").children(
      h.div.class("logs-heading").children(
        h.h2.class("logs-title").children("Session logs"),
        wsMode && model.logsWsState === "live"
          ? h.span.class("logs-live-badge", "mono").children(h.span.class("dot", "dot-live"), "LIVE")
          : null,
        h.span.class("logs-meta", "mono").children(metaText)
      ),
      h.div.class("logs-actions").children(
        model.logsUnavailable
          ? null
          : h.input.class("logs-filter")
            .attrs({
              type: "search",
              placeholder: "Filter logs…",
              "aria-label": "Filter logs",
              autocomplete: "off",
              spellcheck: "false"
            })
            .value(model.logsFilter)
            .on("input", ({ value }) => send(SessionMessage.UpdatedLogsFilter({ value }))),
        h.button.class("btn", "btn-outline", "logs-action").attrs({ type: "button" })
          .disabled(model.logs.length === 0 || model.logsUnavailable)
          .on("click", send(SessionMessage.ClearedLogs()))
          .children("Clear"),
        wsMode
          ? null
          : h.button.class("btn", "btn-outline", "logs-action").attrs({ type: "button" })
            .disabled(model.logsLoading || model.logsUnavailable)
            .on("click", send(SessionMessage.RefreshedLogs()))
            .children("Refresh"),
        h.button.class("btn", "btn-outline", "logs-action").attrs({ type: "button" })
          .disabled(visible.length === 0 || model.logsUnavailable)
          .on("click", send(SessionMessage.ClickedCopy({
            text: visible.map((row) => row.raw).join("\n"),
            label: "logs"
          })))
          .children(Icon(h, "copy", 12), "Copy logs"),
        h.button.class("btn", "btn-outline", "logs-action").attrs({ type: "button", "aria-label": "Close logs" })
          .on("click", send(SessionMessage.ToggledLogs()))
          .children(Icon(h, "x", 12), "Close")
      )
    ),
    model.logsUnavailable
      ? h.p.class("logs-notice").attr("role", "status").children("Update host daemon to view live logs")
      : model.logsError === null
      ? null
      : h.p.class("form-error", "logs-error").attr("role", "alert").children(model.logsError),
    model.logsUnavailable
      ? null
      : h.div.class("logs-body").children(
        visible.length === 0
          ? h.p.class("logs-empty").children(
            model.logs.length > 0 && filtered
              ? "No matching log lines."
              : wsMode && model.logsWsState === "connecting"
              ? "Connecting to device logs…"
              : model.logsLoading
              ? SkeletonText(h, "Loading logs", 220)
              : "No log lines yet."
          )
          : h.ol.class("logs-list", "mono").children(visible.map((row) => {
            const toneClass =
              row.level === "error"
                ? "is-error"
                : row.level === "warn"
                ? "is-warn"
                : row.level === "debug"
                ? "is-debug"
                : false
            const structured = row.ts.length > 0 || row.tag.length > 0
            return h.li.key(`${row.id}`).class("log-entry", toneClass).children(
              structured
                ? [
                  row.ts.length > 0 ? h.span.class("log-ts").children(row.ts) : null,
                  row.ts.length > 0 ? " " : null,
                  row.tag.length > 0 ? h.span.class("log-tag").children(row.tag) : null,
                  row.tag.length > 0 ? " " : null,
                  row.message
                ]
                : row.raw
            )
          }))
      )
  )
}

const StreamSkeleton = <M extends SessionMessage>(h: Html.H<M>) =>
  h.div.class("screen-skeleton").attrs({ role: "status", "aria-label": "Connecting to stream" }).children(
    h.div.class("skeleton-status").children(
      h.span.class("skeleton-dot"),
      h.span.class("skeleton-status-label", "mono").children("connecting")
    ),
    h.div.class("skeleton-body").children(
      h.span.class("skeleton-block", "is-title"),
      h.span.class("skeleton-block", "is-hero"),
      h.span.class("skeleton-block", "is-line"),
      h.span.class("skeleton-block", "is-line", "is-short"),
      h.span.class("skeleton-block", "is-card"),
      h.span.class("skeleton-block", "is-line"),
      h.span.class("skeleton-block", "is-line", "is-short"),
      h.span.class("skeleton-block", "is-nav")
    )
  )


const DeviceFrame = <M extends SessionMessage>(
  h: Html.H<M>,
  model: Model,
  session: Session,
  connection: HostConnection,
  host: HostHealth | null
) => {
  const ended = session.status === "stopped"
  const interact = model.mode === "interact" && !ended
  const transport = effectiveStreamTransport(model, host)
  const drag = model.drag
  const dragPreview = drag === null || drag.box === null || drag.maxDistance < SWIPE_MIN_DISTANCE_PX
    ? null
    : (() => {
      const start = clampScreenFraction({ x: drag.startX, y: drag.startY }, drag.box)
      const end = clampScreenFraction({ x: drag.currentX, y: drag.currentY }, drag.box)
      if (start === null || end === null) return null
      const width = drag.box.width
      const height = drag.box.height
      const toLocal = (px: number, py: number) => {
        const pt = clampScreenFraction({ x: px, y: py }, drag.box!)
        return pt === null ? null : { x: pt.x * width, y: pt.y * height }
      }
      const points: Array<{ x: number; y: number }> = []
      for (let i = 0; i + 1 < drag.path.length; i += 2) {
        const pt = toLocal(drag.path[i]!, drag.path[i + 1]!)
        if (pt !== null) points.push(pt)
      }
      const tip = { x: end.x * width, y: end.y * height }
      const last = points[points.length - 1]
      if (last === undefined || last.x !== tip.x || last.y !== tip.y) points.push(tip)
      const origin = points[0]!
      const d = smoothDragPathD(points)
      return h.svg.key("drag-line").class("drag-line").attrs({
        viewBox: `0 0 ${width} ${height}`,
        "aria-hidden": "true"
      }).children(
        h.path.class("drag-glow").attrs({ d }),
        h.path.class("drag-trail").attrs({ d }),
        h.circle.class("drag-anchor-start").attrs({ cx: `${origin.x}`, cy: `${origin.y}`, r: "4" }),
        h.circle.class("drag-anchor-end-halo").attrs({ cx: `${tip.x}`, cy: `${tip.y}`, r: "11" }),
        h.circle.class("drag-anchor-end").attrs({ cx: `${tip.x}`, cy: `${tip.y}`, r: "5" })
      )
    })()
  const dragging = drag !== null && drag.maxDistance >= SWIPE_MIN_DISTANCE_PX
  const pointerIdOf = (event: { readonly pointerId?: number }) =>
    typeof event.pointerId === "number" ? event.pointerId : 1
  const aspectRatio = screenAspectRatio(session.device.resolution)
  const showMedia = !ended || model.stream === "live"
  const showBootingOverlay = !ended && model.stream !== "live" &&
    (session.status === "booting" || model.stream === "loading")
  const overlayItems: ReadonlyArray<InteractionOverlayItem> = [
    ...(model.overlaysEnabled
      ? model.interactions.map((entry): InteractionOverlayItem => {
        const normalizedAction = entry.action.trim().toLowerCase()
        const isSnapshot = normalizedAction === "snapshot"
        const isScreenshot = normalizedAction === "screenshot"
        return {
          id: entry.id,
          ...(entry.geometry !== undefined ? { geometry: entry.geometry } : {}),
          ...(isSnapshot ? { snapshot: true } : {}),
          ...(isScreenshot ? { screenshot: true } : {}),
          summary: entry.summary,
          ...(entry.actor !== undefined ? { actor: entry.actor } : {}),
          ageMs: Math.max(0, Date.now() - entry.at),
          durationMs: entry.durationMs
        }
      })
      : []),
    ...(model.tap === null
      ? []
      : [{
        id: `manual-tap-${model.tap.seq}`,
        geometry: { kind: "tap", x: model.tap.x, y: model.tap.y },
        summary: tapPillLabel(session.device.resolution, model.tap.x, model.tap.y),
        ageMs: 0,
        durationMs: TAP_FEEDBACK_MS
      } satisfies InteractionOverlayItem])
  ]
  return h.div.class("device-viewport", model.zoom > 100 && "is-zoomed").children(
    h.div.class(
      "device",
      `device-${session.platform}`,
      (session.device.foldable === true || isFoldableDeviceName(session.device.name)) && "is-foldable",
      isTabletDevice(session.device.name, aspectRatio, session.device.foldable) && "is-tablet",
      model.landscape && "is-landscape",
      interact && "is-interactive"
    )
      .style({ "--screen-ar": `${aspectRatio}`, "--zoom": `${model.zoom / 100}` })
      .attrs({
        ...(session.device.posture !== undefined ? { "data-posture": session.device.posture } : {}),
        ...(model.landscape
          ? {
            "data-orientation": isLandscapeOrientation(model.deviceSettings.orientation)
              ? model.deviceSettings.orientation!
              : "landscapeLeft"
          }
          : {})
      })
      .children(
        h.div.class("device-bezel").children(
          h.div.ref(Screen)
            .class("device-screen", dragging && "is-dragging", model.stageFocused && "is-focused")
            .onMount(
              AttachDirectScreenInput({
                sessionId: session.id,
                enabled: interact && transport === "ws",
                platform: session.platform
              })
            )
            .attrs({
              role: interact ? "application" : "img",
              tabindex: ended ? undefined : "0",
              "aria-label": interact
                ? `${session.device.name} screen, click or drag to interact`
                : `${session.device.name} live screen`
            })
            .on("focus", SessionMessage.FocusedScreen() as M)
            .on("blur", SessionMessage.BlurredScreen() as M)
            .on("paste", (event) => {
              if (ended || event.text.length === 0) return undefined
              return SessionMessage.PressedText({ text: event.text }) as M
            }, { preventDefault: true })
            .on("pointerdown", (event) => {
              if (!interact) return undefined
              if (event.button > 0 && event.pointerType !== "touch") return undefined
              return SessionMessage.PressedScreen({
                pointerId: pointerIdOf(event),
                x: event.x,
                y: event.y,
                at: Date.now()
              }) as M
            }, { capturePointer: true, preventDefault: true })
            .on("pointermove", (event) => {
              if (!interact || model.drag === null) return undefined
              return SessionMessage.MovedScreen({
                pointerId: pointerIdOf(event),
                x: event.x,
                y: event.y
              }) as M
            })
            .on("pointerup", (event) => {
              if (!interact || model.drag === null) return undefined
              const pointerId = pointerIdOf(event)
              if (pointerId !== model.drag.pointerId) return undefined
              return SessionMessage.ReleasedScreen({
                pointerId,
                x: event.x,
                y: event.y,
                at: Date.now()
              }) as M
            })
            .on("pointercancel", (event) => {
              if (!interact || model.drag === null) return undefined
              return SessionMessage.CanceledScreen({ pointerId: pointerIdOf(event) }) as M
            })
            .children(
              showMedia
                ? transport === "ws"
                  ? session.status === "booting"
                    // The host rejects the video socket (409) until the device is up; mounting early burns the
                    // player's retries and strands the page on MJPEG.
                    ? null
                    : h.canvas.key(`video-${session.id}`).class("screen-stream")
                    .attrs({ "aria-hidden": "true" })
                    .onMount(
                      AttachVideoPlayer({ sessionId: session.id, url: videoWsUrl(connection, session.id) }).pipe(
                        Mount.map((event): M => {
                          if (event._tag === "live") {
                            return SessionMessage.VideoStreamLive({
                              codec: event.codec,
                              fps: event.fps,
                              latencyMs: event.latencyMs,
                              latencyHistory: [...event.latencyHistory]
                            }) as M
                          }
                          if (event._tag === "interaction") {
                            return SessionMessage.ReceivedInteraction({
                              ts: event.event.ts,
                              action: event.event.action,
                              summary: event.event.summary,
                              actor: event.event.actor,
                              ...(event.event.geometry !== undefined ? { geometry: event.event.geometry } : {})
                            }) as M
                          }
                          if (event._tag === "adaptive") {
                            return SessionMessage.AdaptiveQualityChanged({ quality: event.quality }) as M
                          }
                          if (event._tag === "fallback") {
                            return SessionMessage.VideoStreamFallback() as M
                          }
                          return SessionMessage.VideoStreamConnecting() as M
                        })
                      )
                    )
                  : h.img.key(`stream-${session.id}`).class("screen-stream", model.stream === "failed" && "is-hidden")
                    .attrs({
                      src: streamSrc(connection, session.id, model.streamAttempt),
                      alt: "",
                      draggable: "false"
                    })
                    .on("load", SessionMessage.LoadedStream() as M)
                    .on("error", SessionMessage.FailedStream() as M)
                : null,
              !ended && model.stream !== "live"
                ? model.stream === "failed"
                  ? h.div.class("screen-placeholder").children(
                    Icon(h, "x", 20),
                    h.p.children("Stream unavailable"),
                    h.p.class("text-tertiary", "small", "mono").children(
                      `GET /api/sessions/${session.id}/stream`
                    )
                  )
                  : StreamSkeleton(h)
                : null,
              showBootingOverlay ? BootingOverlay(h) : null,
              ended && !showMedia
                ? h.div.class("screen-placeholder", "finalizing-bezel-hold").children(
                  h.span.class("finalizing-bezel-shimmer").attr("aria-hidden", "true")
                )
                : null,
              ended ? h.div.class("finalizing-screen-overlay") : null,
              dragPreview,
              h.div.class("live-interaction-overlay-wrap").children(
                InteractionOverlay(h, overlayItems)
              )
            )
        ),
        StageStatusPills(h, {
          install: model.installing
            ? { label: `Installing ${model.installingLabel ?? "app"}…` }
            : null,
          finalizing: ended
        })
      ),
    model.inputPill === null
      ? null
      : h.div.key(`input-pill-${model.inputPill.seq}`).class("input-pill").attr("aria-hidden", "true")
        .children(h.span.class("input-pill-text").children(model.inputPill.label))
  )
}

const ControlBar = <M extends SessionMessage>(
  h: Html.H<M>,
  model: Model,
  session: Session,
  showDeviceControls: boolean
) => {
  const ended = session.status === "stopped"
  const send = (message: SessionMessage) => message as M
  return SimulatorRail(h, {
    key: "simulator-rail",
    props: {
      interactive: true,
      mode: model.mode,
      zoom: model.zoom,
      zoomInDisabled: model.zoom >= ZOOM_MAX,
      zoomOutDisabled: model.zoom <= ZOOM_MIN,
      ended,
      capturing: model.capturing,
      fullscreen: model.fullscreen,
      textBarOpen: model.textBarOpen,
      overlaysEnabled: model.overlaysEnabled,
      showDeviceControls,
      deviceControlsOpen: model.deviceControlsOpen
    },
    onEmit: {
      PickedMode: ({ mode }) => send(SessionMessage.PickedMode({ mode })),
      ClickedTool: ({ tool }) => {
        switch (tool) {
          case "overlays":
            return send(SessionMessage.ToggledOverlays())
          case "home":
          case "app_switcher":
          case "back":
          case "rotate":
          case "lock":
            return send(SessionMessage.ClickedDeviceButton({ button: tool }))
          case "controls":
            return send(SessionMessage.ToggledDeviceControls())
          case "screenshot":
            return send(SessionMessage.ClickedScreenshot())
          case "keyboard":
            return send(SessionMessage.ToggledTextBar())
          case "fullscreen":
            return send(SessionMessage.ToggledFullscreen())
        }
      },
      ClickedZoom: ({ action }) =>
        send(
          action === "in"
            ? SessionMessage.ClickedZoomIn()
            : action === "out"
            ? SessionMessage.ClickedZoomOut()
            : SessionMessage.ClickedZoomReset()
        )
    }
  })
}

const TextInputBar = <M extends SessionMessage>(h: Html.H<M>, model: Model, ended: boolean) => {
  const send = (message: SessionMessage) => message as M
  const draft = model.textDraft
  return h.form.class("text-bar")
    .on("submit", send(SessionMessage.SubmittedTextDraft()))
    .children(
      h.input.class("text-bar-input")
        .attrs({
          type: "text",
          placeholder: "Type or paste text…",
          "aria-label": "Text to device",
          autocomplete: "off"
        })
        .disabled(ended)
        .value(draft)
        .on("input", ({ value }) => send(SessionMessage.UpdatedTextDraft({ value }))),
      h.button.class("btn", "btn-primary", "text-bar-send")
        .attr("type", "submit")
        .disabled(ended || draft.length === 0)
        .children("Send")
    )
}

const InstallUrlBar = <M extends SessionMessage>(
  h: Html.H<M>,
  model: Model,
  session: Session,
  ended: boolean
) => {
  const send = (message: SessionMessage) => message as M
  const draft = model.installUrlDraft
  return h.form.class("text-bar", "install-bar")
    .on("submit", send(SessionMessage.SubmittedInstallUrl()))
    .children(
      h.input.class("text-bar-input")
        .attrs({
          type: "url",
          placeholder: session.platform === "ios"
            ? "Paste .app.tar.gz or .zip URL…"
            : "Paste .apk build URL…",
          "aria-label": "Quick install app URL",
          autocomplete: "off",
          spellcheck: "false"
        })
        .disabled(ended || model.installing)
        .value(draft)
        .on("input", ({ value }) => send(SessionMessage.UpdatedInstallUrlDraft({ value }))),
      h.button.class("btn", "btn-primary", "text-bar-send")
        .attr("type", "submit")
        .disabled(ended || model.installing || draft.trim().length === 0)
        .children(model.installing ? "Installing…" : "Install"),
      h.button.class("icon-btn")
        .attrs({ type: "button", "aria-label": "Close install bar" })
        .on("click", send(SessionMessage.ToggledInstallBar()))
        .children(Icon(h, "x", 13))
    )
}


const ShotThumb = <M>(
  h: Html.H<M>,
  shot: Screenshot | undefined,
  size: "sm" | "md",
  connection: HostConnection
) =>
  shot?.url !== undefined
    ? h.img.key(`shot-${shot.id}`).class("shot-img", `shot-${size}`).attrs({
      src: artifactThumbnailUrl(connection, shot.url),
      alt: shot.name,
      loading: "lazy",
      decoding: "async",
      draggable: "false"
    })
    : h.div.class("shot-mock", `shot-${size}`).attr("aria-hidden", "true").children(
      h.span.class("shot-mock-card"),
      h.span.class("shot-mock-dots"),
      h.span.class("shot-mock-sheet")
    )

const ActivityRail = <M extends SessionMessage>(
  h: Html.H<M>,
  model: Model,
  activity: ReadonlyArray<ActivityEntry>,
  activityState: "loading" | "ready" | "failed",
  shots: ReadonlyArray<Screenshot>,
  ended: boolean,
  connection: HostConnection
) => {
  const isFailedStatus = (status: ActivityEntry["status"]): boolean => status === "failed" || status === "error"
  const chronological = activity.toSorted((a, b) => a.at - b.at)
  const deltaByEntry = new Map<string, number>()
  for (let i = 1; i < chronological.length; i++) {
    const current = chronological[i]!
    const previous = chronological[i - 1]!
    deltaByEntry.set(current.id, current.at - previous.at)
  }
  const rows = activity.filter((e) => !model.failedOnly || isFailedStatus(e.status)).toReversed()
  return h.div.class("rail").children(
    h.div.class("rail-head").children(
      h.p.class("rail-live").children(
        h.span.class("dot", ended ? "dot-muted" : "dot-live"),
        ended ? "Recorded from mote" : "Live from mote"
      ),
      h.button.class("chip-outline", model.failedOnly && "is-active")
        .attrs({ type: "button", "aria-pressed": `${model.failedOnly}` })
        .on("click", SessionMessage.ToggledFailedOnly() as M)
        .children(Icon(h, "filter", 12), model.failedOnly ? "Failed only" : "Filter")
    ),
    rows.length === 0
      ? h.div.class("rail-empty").children(
        h.p.children(
          activityState === "failed"
            ? "Couldn't load activity."
            : model.failedOnly ? "No failed commands." : "No commands yet."
        ),
        activityState === "failed" || model.failedOnly ? null : h.p.class("text-tertiary").children(
          "Connect an agent from the Connect tab, then run ",
          h.code.class("mono").children("mote snapshot <sessionId>"),
          "."
        )
      )
      : h.ol.class("rail-list").children(rows.slice(0, model.activityLimit).map((entry) => {
        const failed = isFailedStatus(entry.status)
        const shot = entry.screenshotId === undefined ? undefined : shots.find((s) => s.id === entry.screenshotId)
        const level = getInteractionLevel(entry.command, failed ? "error" : entry.status)
        const deltaMs = deltaByEntry.get(entry.id)
        return h.li.key(entry.id).class(
          "rail-row",
          `is-${failed ? "failed" : entry.status}`,
          `level-${level}`,
          entry.kind === "session" && "is-lifecycle"
        ).children(
          ActivityIcon(h, {
            action: entry.command,
            kind: entry.kind,
            detail: entry.detail,
            status: entry.status,
            active: entry.status === "running",
            actor: entry.actor
          }),
          h.div.class("rail-text").children(
            h.p.class("rail-cmd", entry.kind === "session" ? "sans" : "mono").children(
              entry.command,
              entry.ref === undefined ? null : h.span.class("text-link").children(` ${entry.ref}`),
              entry.args === undefined ? null : h.span.class("text-secondary").children(` ${entry.args}`)
            ),
            h.p.class("rail-detail", failed && "mono").children(
              entry.actor === "human"
                ? h.span.class("rail-actor").attr("title", "Done by a person in the viewer")
                  .children(Icon(h, "pointer", 10), entry.actorLabel ?? "Viewer")
                : null,
              entry.error ?? entry.detail
            ),
            entry.kind === "screenshot"
              ? shot?.url === undefined
                ? ShotThumb(h, shot, "sm", connection)
                : h.button
                  .class("shot-trigger", "shot-trigger-sm")
                  .attrs({ type: "button", "aria-label": `Open screenshot ${shot.name}` })
                  .on("click", SessionMessage.OpenedLightbox({ id: shot.id }) as M)
                  .children(ShotThumb(h, shot, "sm", connection))
              : null
          ),
          h.div.class("rail-meta", "mono").children(
            entry.status === "running"
              ? h.span.class("text-link").children("running…")
              : failed
              ? h.span.class("text-danger").children(entry.retry ?? "failed")
              : null,
            entry.durationMs === null || entry.status === "running"
              ? null
              : h.span.class("rail-duration").children(formatInteractionDuration(entry.durationMs)),
            h.span.class("rail-at").children(timeOfDay(entry.at, true)),
            deltaMs === undefined ? null : h.span.class("rail-delta").children(formatDelta(deltaMs))
          )
        )
      })),
    rows.length > model.activityLimit
      ? h.div.class("rail-more").children(
        h.button.class("btn", "btn-outline")
          .attrs({ type: "button" })
          .on("click", SessionMessage.ShowedEarlierActivity() as M)
          .children(
            `Show ${Math.min(ACTIVITY_PAGE_SIZE, rows.length - model.activityLimit)} earlier`,
            h.span.class("text-tertiary").children(` · ${rows.length - model.activityLimit} more`)
          )
      )
      : null
  )
}

const Gallery = <M extends SessionMessage>(
  h: Html.H<M>,
  shots: ReadonlyArray<Screenshot>,
  ended: boolean,
  connection: HostConnection
) =>
  shots.length === 0
    ? h.div.class("rail-empty").children(
      h.p.children("No screenshots yet."),
      h.p.class("text-tertiary").children(
        ended ? "This session ended without captures." : "Use the camera button, or have an agent run ",
        ended ? null : h.code.class("mono").children("mote screenshot <sessionId>")
      )
    )
    : h.ul.class("gallery").children(shots.toReversed().map((shot) =>
      h.li.key(shot.id).class("gallery-item").children(
        shot.url === undefined
          ? ShotThumb(h, shot, "md", connection)
          : h.button
            .class("shot-trigger")
            .attrs({ type: "button", "aria-label": `Open screenshot ${shot.name}` })
            .on("click", SessionMessage.OpenedLightbox({ id: shot.id }) as M)
            .children(ShotThumb(h, shot, "md", connection)),
        h.p.class("gallery-name", "mono").children(shot.name),
        h.p.class("gallery-meta", "text-tertiary").children(`${timeOfDay(shot.at, true)} · ${shot.width}×${shot.height}`)
      )
    ))

/** "Which exact build is this?": installed apps with version/build and, when known, git commit + EAS build. */
const InstalledApps = <M>(h: Html.H<M>, apps: ReadonlyArray<SessionApp> | null) =>
  h.div.key("Installed apps").class("connect-block", "installed-apps").children(
    h.div.class("attach-head").children(h.p.class("attach-title").children("Installed apps")),
    apps === null
      ? h.div.class("installed-apps-loading").children(
        SkeletonText(h, "Loading installed apps", 180),
        SkeletonText(h, "Loading installed apps", 120)
      )
      : apps.length === 0
      ? h.p.class("connect-body").children("No apps installed yet.")
      : h.ul.class("installed-apps-list").children(apps.map((app) =>
        h.li.key(app.id).class("installed-app").children(
          h.div.class("installed-app-head").children(
            h.span.class("installed-app-name").children(app.name ?? app.id),
            app.version === undefined
              ? null
              : h.span.class("installed-app-version", "mono").children(
                app.build === undefined || app.build === app.version ? app.version : `${app.version} (${app.build})`
              )
          ),
          h.span.class("installed-app-id", "mono").children(app.id),
          app.easBuild === undefined
            ? null
            : h.div.class("installed-app-build", "mono").children(
              app.easBuild.gitCommit === undefined
                ? null
                : h.span.attr("title", app.easBuild.gitCommit).children(Icon(h, "diff", 11), app.easBuild.gitCommit.slice(0, 7)),
              app.easBuild.profile === undefined ? null : h.span.children(app.easBuild.profile),
              app.easBuild.easBuildId === undefined
                ? null
                : h.span.attr("title", `EAS build ${app.easBuild.easBuildId}`).children(`EAS ${app.easBuild.easBuildId.slice(0, 8)}`)
            )
        )
      ))
  )

const Connect = <M extends SessionMessage>(
  h: Html.H<M>,
  model: Model,
  session: Session,
  host: HostHealth | null,
  apps: ReadonlyArray<SessionApp> | null
) => {
  const snippet = attachSnippet(host, session.id)
  const ended = session.status === "stopped"
  const canInstall = host?.capabilities?.install === true
  const send = (message: SessionMessage) => message as M
  const block = (title: string, body: string, code: string, label: string) =>
    h.div.key(title).class("connect-block").children(
      h.div.class("attach-head").children(
        h.p.class("attach-title").children(title),
        h.button.class("link-btn").attr("type", "button")
          .on("click", send(SessionMessage.ClickedCopy({ text: code, label })))
          .children(Icon(h, "copy", 13), "Copy")
      ),
      h.p.class("connect-body").children(body),
      h.pre.class("code-block", "mono").children(code)
    )
  return h.div.class("connect").children(
    ended ? null : InstalledApps(h, apps),
    canInstall
      ? h.div.key("Install app").class("connect-block").children(
        h.div.class("attach-head").children(
          h.p.class("attach-title").children("Install app")
        ),
        h.p.class("connect-body").children(
          session.platform === "ios"
            ? "Install from an EAS build URL (.tar.gz / .zip) or drag and drop a simulator build onto the device stage."
            : "Install from an EAS build URL (.apk) or drag and drop an .apk onto the device stage."
        ),
        h.form.class("install-form")
          .on("submit", send(SessionMessage.SubmittedInstallUrl()))
          .children(
            h.input.class("install-url-input")
              .attrs({
                type: "url",
                placeholder: session.platform === "ios"
                  ? "https://expo.dev/artifacts/…/app.tar.gz"
                  : "https://expo.dev/artifacts/…/app.apk",
                "aria-label": "Install app URL",
                autocomplete: "off",
                spellcheck: "false"
              })
              .disabled(ended || model.installing)
              .value(model.installUrlDraft)
              .on("input", ({ value }) => send(SessionMessage.UpdatedInstallUrlDraft({ value }))),
            h.button.class("btn", "btn-primary", "install-submit")
              .attr("type", "submit")
              .disabled(ended || model.installing || model.installUrlDraft.trim().length === 0)
              .children(Icon(h, "download", 13), model.installing ? "Installing…" : "Install")
          )
      )
      : null,
    block(
      "Attach an agent",
      "Point the mote CLI at this session. Keep the token in your secret store.",
      snippet,
      "env vars"
    ),
    block(
      "Drive it from a shell",
      "Every command shows up in the Activity rail as it runs.",
      [`mote snapshot ${session.id}`, `mote tap ${session.id} @e4 --settle`, `mote screenshot ${session.id}`].join("\n"),
      "commands"
    ),
    block(
      "Manage the session",
      "Stop the session when the agent is done, or let the idle timeout do it.",
      [`mote status ${session.id}`, `mote stop ${session.id}`].join("\n"),
      "commands"
    )
  )
}

/** The queries and Commands this page uses, over the `SimApi` from the App root. */
export const sessionPageLayer = Layer.mergeAll(
  GetHost.layer,
  GetSessionApps.layer,
  GetSessionVitals.layer,
  LiveSession.layer,
  LiveActivity.layer,
  LiveScreenshots.layer,
  ListRecordings.layer,
  FetchSessionLogs.layer,
  InstallAppUrl.layer,
  InstallAppFile.layer,
  SendInput.layer,
  SendWsPointer.layer,
  SendWsButton.layer,
  SendWsKey.layer,
  SendWsText.layer,
  StopSession.layer,
  CheckRecordingReady.layer,
  RenameSession.layer,
  SetSessionPersist.layer,
  TakeScreenshot.layer,
  GetDeviceSettings.layer,
  ApplyDeviceOverrides.layer,
  RotateDevice.layer,
  ShakeDevice.layer,
  OverrideStatusBar.layer,
  ClearStatusBar.layer,
  GetDisplayInfo.layer,
  CopyText.layer,
  Wait.layer
)

export const SessionPage = SessionPageNoDeps.pipe(Component.provide(sessionPageLayer))
