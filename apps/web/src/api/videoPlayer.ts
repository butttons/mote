/**
 * Low-latency binary WebSocket video player for the mote viewer.
 *
 * Consumes `WS /api/sessions/:id/video?token=...`:
 * - JSON config frame: `{ type: "config", codec: "h264" | "jpeg", width, height }`
 * - Binary frames:
 *   - `h264`: `[1-byte flags (bit0 = keyframe)] + Annex-B NAL payload` decoded via WebCodecs `VideoDecoder`
 *   - `jpeg`: raw JPEG bytes decoded via `createImageBitmap(blob)`
 *
 * Draws decoded frames directly onto the provided `<canvas>` with zero extra
 * copies, reconnects with exponential backoff on transient drops (e.g.
 * Cloudflare Tunnel's ~100s timeout), and emits `{ _tag: "fallback" }` if
 * WebSocket streaming or WebCodecs is unavailable so the UI falls back to MJPEG.
 */

import type { InteractionGeometry, LiveInteractionEvent, NormalizedRect } from "../domain.ts"

export type VideoCodec = "h264" | "jpeg"
export type WsPointerPhase = "down" | "move" | "up"
export type WsButtonName = "home" | "back" | "app_switcher"

export interface VideoConfigFrame {
  readonly type: "config"
  readonly codec: VideoCodec
  readonly width: number
  readonly height: number
}

export interface VideoPongFrame {
  readonly type: "pong"
  readonly t: number
}

export type VideoPlayerEvent =
  | { readonly _tag: "connecting" }
  | {
    readonly _tag: "live"
    readonly codec: VideoCodec
    readonly fps: number
    readonly width: number
    readonly height: number
    readonly latencyMs: number | null
    readonly latencyHistory: ReadonlyArray<number>
  }
  | { readonly _tag: "fallback" }

export interface VideoPlayerOptions {
  readonly canvas: HTMLCanvasElement
  readonly url: string
  readonly onEvent: (event: VideoPlayerEvent) => void
  /** Receives live interaction overlay frames pushed as JSON text frames. */
  readonly onInteraction?: (event: LiveInteractionEvent) => void
  readonly maxInitialFailures?: number
  readonly initialBackoffMs?: number
  readonly maxBackoffMs?: number
  readonly fpsIntervalMs?: number
  readonly pingIntervalMs?: number
  /** Optional initial live stream quality preset sent on WS open (`original` | `1080p` | `720p` | `540p`). */
  readonly initialQuality?: string
  /** Enables two-way adaptive quality that steps down on congestion and climbs back up to `initialQuality` when stable (default `true`). */
  readonly adaptiveQuality?: boolean
  /** Optional callback fired when adaptive quality switches the active rung (for telemetry / debugging). */
  readonly onAdaptiveQuality?: (quality: AdaptiveQualityLevel, reason: "down-rtt" | "down-queue" | "up-stable") => void
  /** Dependency overrides for deterministic unit tests (`null` explicitly disables). */
  readonly WebSocketCtor?: typeof WebSocket | null | undefined
  readonly VideoDecoderCtor?: typeof VideoDecoder | null | undefined
  readonly EncodedVideoChunkCtor?: typeof EncodedVideoChunk | null | undefined
  readonly createImageBitmapFn?: typeof createImageBitmap | null | undefined
  readonly now?: () => number
  readonly requestAnimationFrameFn?: ((cb: () => void) => number) | null | undefined
  readonly cancelAnimationFrameFn?: ((id: number) => void) | null | undefined
}

export interface VideoPlayerHandle {
  isConnected(): boolean
  sendPointer(phase: WsPointerPhase, x: number, y: number, edge?: number, immediate?: boolean): boolean
  sendMultiTouch?(phase: WsPointerPhase, x1: number, y1: number, x2: number, y2: number): boolean
  sendScroll?(dx: number, dy: number, x: number, y: number): boolean
  sendButton(name: WsButtonName): boolean
  sendKey(code: number): boolean
  sendText(text: string): boolean
  sendQuality?(quality: string): boolean
  setAdaptive?(enabled: boolean): void
  stop(): void
}

/** USB HID Usage Page 0x07 keycodes for common special & navigation keys. */
export const HID_KEY_CODES: Readonly<Record<string, number>> = {
  enter: 40,
  return: 40,
  escape: 41,
  esc: 41,
  backspace: 42,
  tab: 43,
  space: 44,
  spacebar: 44,
  delete: 76,
  forwarddelete: 76,
  right: 79,
  arrowright: 79,
  left: 80,
  arrowleft: 80,
  down: 81,
  arrowdown: 81,
  up: 82,
  arrowup: 82
}

/** Maps a named key (`enter`, `backspace`, `tab`, `escape`, `space`, arrows, etc.) to a USB HID keycode. */
export const keyNameToHidCode = (key: string): number | null => {
  const normalized = key.trim().toLowerCase().replace(/[\s_-]+/g, "")
  return HID_KEY_CODES[normalized] ?? null
}

const activeVideoPlayers = new Map<string, VideoPlayerHandle>()

/** Registers a mounted session's live video player for real-time WS input. */
export const registerVideoPlayer = (sessionId: string, handle: VideoPlayerHandle): () => void => {
  activeVideoPlayers.set(sessionId, handle)
  return () => {
    if (activeVideoPlayers.get(sessionId) === handle) {
      activeVideoPlayers.delete(sessionId)
    }
  }
}

export const isVideoWsInputReady = (sessionId: string): boolean =>
  activeVideoPlayers.get(sessionId)?.isConnected() ?? false

export const sendVideoWsPointer = (
  sessionId: string,
  phase: WsPointerPhase,
  x: number,
  y: number,
  edge?: number,
  immediate?: boolean
): boolean => activeVideoPlayers.get(sessionId)?.sendPointer(phase, x, y, edge, immediate) ?? false

export const sendVideoWsMultiTouch = (
  sessionId: string,
  phase: WsPointerPhase,
  x1: number,
  y1: number,
  x2: number,
  y2: number
): boolean => activeVideoPlayers.get(sessionId)?.sendMultiTouch?.(phase, x1, y1, x2, y2) ?? false

export const sendVideoWsScroll = (
  sessionId: string,
  dx: number,
  dy: number,
  x: number,
  y: number
): boolean => activeVideoPlayers.get(sessionId)?.sendScroll?.(dx, dy, x, y) ?? false

export const sendVideoWsButton = (sessionId: string, name: WsButtonName): boolean =>
  activeVideoPlayers.get(sessionId)?.sendButton(name) ?? false

export const sendVideoWsKey = (sessionId: string, code: number): boolean =>
  activeVideoPlayers.get(sessionId)?.sendKey(code) ?? false

export const sendVideoWsText = (sessionId: string, text: string): boolean =>
  activeVideoPlayers.get(sessionId)?.sendText(text) ?? false

export const sendVideoWsQuality = (sessionId: string, quality: string): boolean =>
  activeVideoPlayers.get(sessionId)?.sendQuality?.(quality) ?? false

export const setVideoWsAdaptive = (sessionId: string, enabled: boolean): void => {
  activeVideoPlayers.get(sessionId)?.setAdaptive?.(enabled)
}

export const DEFAULT_H264_CODEC = "avc1.42E01F"
export const MAX_DECODE_QUEUE_SIZE = 6
export const PING_INTERVAL_MS = 2_000
export const MAX_LATENCY_SAMPLES = 20
const KEYFRAME_REQUEST_COOLDOWN_MS = 500
const MIN_POINTER_MOVE_INTERVAL_MS = 8

export const ADAPTIVE_QUALITY_LADDER = ["540p", "720p", "1080p", "original"] as const
export type AdaptiveQualityLevel = (typeof ADAPTIVE_QUALITY_LADDER)[number]

const isAdaptiveQualityLevel = (value: string | null | undefined): value is AdaptiveQualityLevel =>
  typeof value === "string" && (ADAPTIVE_QUALITY_LADDER as ReadonlyArray<string>).includes(value)

export interface AdaptiveQualityDecision {
  readonly quality: AdaptiveQualityLevel
  readonly reason: "down-rtt" | "down-queue" | "up-stable"
}

export interface AdaptiveQualityOptions {
  readonly stepDownRttMs?: number
  readonly stepDownExtremeRttMs?: number
  readonly stepUpRttMs?: number
  readonly stepUpOriginalRttMs?: number
  readonly stepDownConsecutive?: number
  readonly stepUpConsecutive?: number
  readonly stepDownCooldownMs?: number
  readonly baseStepUpHoldMs?: number
  readonly maxStepUpHoldMs?: number
  readonly failedUpgradeWindowMs?: number
  readonly stableResetMs?: number
}

/**
 * Two-way adaptive quality controller:
 * - Steps DOWN 1 rung on decoder queue overflow or sustained high RTT
 * - Steps UP 1 rung all the way back to the user's chosen ceiling once RTT stabilizes
 * - Applies exponential hold backoff if a recent step-up immediately regresses,
 *   preventing oscillation on jittery Wi-Fi while always recovering best quality.
 */
export class AdaptiveQualityController {
  private ceiling: AdaptiveQualityLevel
  private current: AdaptiveQualityLevel
  private highRttStreak = 0
  private lowRttStreak = 0
  private lastSwitchAt = -Infinity
  private lastStepUpAt = -Infinity
  private lastQueueOverflowAt = -Infinity
  private stepUpHoldMs: number

  private readonly stepDownRttMs: number
  private readonly stepDownExtremeRttMs: number
  private readonly stepUpRttMs: number
  private readonly stepUpOriginalRttMs: number
  private readonly stepDownConsecutive: number
  private readonly stepUpConsecutive: number
  private readonly stepDownCooldownMs: number
  private readonly baseStepUpHoldMs: number
  private readonly maxStepUpHoldMs: number
  private readonly failedUpgradeWindowMs: number
  private readonly stableResetMs: number

  constructor(initialCeiling: AdaptiveQualityLevel = "1080p", options: AdaptiveQualityOptions = {}) {
    this.ceiling = initialCeiling
    this.current = initialCeiling
    this.stepDownRttMs = options.stepDownRttMs ?? 260
    this.stepDownExtremeRttMs = options.stepDownExtremeRttMs ?? 450
    this.stepUpRttMs = options.stepUpRttMs ?? 140
    this.stepUpOriginalRttMs = options.stepUpOriginalRttMs ?? 90
    this.stepDownConsecutive = options.stepDownConsecutive ?? 2
    this.stepUpConsecutive = options.stepUpConsecutive ?? 4
    this.stepDownCooldownMs = options.stepDownCooldownMs ?? 4_000
    this.baseStepUpHoldMs = options.baseStepUpHoldMs ?? 8_000
    this.maxStepUpHoldMs = options.maxStepUpHoldMs ?? 32_000
    this.failedUpgradeWindowMs = options.failedUpgradeWindowMs ?? 15_000
    this.stableResetMs = options.stableResetMs ?? 30_000
    this.stepUpHoldMs = this.baseStepUpHoldMs
  }

  getCurrent(): AdaptiveQualityLevel {
    return this.current
  }

  getCeiling(): AdaptiveQualityLevel {
    return this.ceiling
  }

  /** Resets ceiling and active quality to the user's explicit selection. */
  setCeiling(quality: AdaptiveQualityLevel, nowMs: number): void {
    this.ceiling = quality
    this.current = quality
    this.highRttStreak = 0
    this.lowRttStreak = 0
    this.stepUpHoldMs = this.baseStepUpHoldMs
    this.lastSwitchAt = nowMs
    this.lastStepUpAt = -Infinity
  }

  private stepDown(nowMs: number, reason: "down-rtt" | "down-queue"): AdaptiveQualityDecision | null {
    const idx = ADAPTIVE_QUALITY_LADDER.indexOf(this.current)
    if (idx <= 0) return null
    if (nowMs - this.lastSwitchAt < this.stepDownCooldownMs) return null
    if (this.lastStepUpAt > -Infinity && nowMs - this.lastStepUpAt <= this.failedUpgradeWindowMs) {
      this.stepUpHoldMs = Math.min(this.maxStepUpHoldMs, this.stepUpHoldMs * 2)
    }
    this.current = ADAPTIVE_QUALITY_LADDER[idx - 1]!
    this.lastSwitchAt = nowMs
    this.highRttStreak = 0
    this.lowRttStreak = 0
    return { quality: this.current, reason }
  }

  onQueueOverflow(nowMs: number): AdaptiveQualityDecision | null {
    this.lastQueueOverflowAt = nowMs
    this.lowRttStreak = 0
    return this.stepDown(nowMs, "down-queue")
  }

  onRttSample(rttMs: number, nowMs: number): AdaptiveQualityDecision | null {
    if (!Number.isFinite(rttMs) || rttMs < 0) return null
    if (nowMs - this.lastSwitchAt >= this.stableResetMs) {
      this.stepUpHoldMs = this.baseStepUpHoldMs
    }

    if (rttMs >= this.stepDownExtremeRttMs) {
      this.highRttStreak += 1
      this.lowRttStreak = 0
      return this.stepDown(nowMs, "down-rtt")
    }
    if (rttMs > this.stepDownRttMs) {
      this.highRttStreak += 1
      this.lowRttStreak = 0
      if (this.highRttStreak >= this.stepDownConsecutive) {
        return this.stepDown(nowMs, "down-rtt")
      }
      return null
    }

    this.highRttStreak = 0
    const curIdx = ADAPTIVE_QUALITY_LADDER.indexOf(this.current)
    const ceilIdx = ADAPTIVE_QUALITY_LADDER.indexOf(this.ceiling)
    if (curIdx >= ceilIdx) {
      this.lowRttStreak = 0
      return null
    }
    const nextQuality = ADAPTIVE_QUALITY_LADDER[curIdx + 1]!
    const requiredRtt = nextQuality === "original" ? this.stepUpOriginalRttMs : this.stepUpRttMs
    if (rttMs <= requiredRtt && nowMs - this.lastQueueOverflowAt >= this.stepUpHoldMs) {
      this.lowRttStreak += 1
      if (this.lowRttStreak >= this.stepUpConsecutive && nowMs - this.lastSwitchAt >= this.stepUpHoldMs) {
        this.current = nextQuality
        this.lastSwitchAt = nowMs
        this.lastStepUpAt = nowMs
        this.lowRttStreak = 0
        return { quality: nextQuality, reason: "up-stable" }
      }
    } else {
      this.lowRttStreak = 0
    }
    return null
  }
}

const hex2 = (value: number): string => value.toString(16).toUpperCase().padStart(2, "0")

/**
 * Scans an Annex-B H.264 payload for an SPS NAL (`nalType === 7`) and returns
 * the WebCodecs `avc1.PPCCLL` codec string, or `null` if no SPS is present.
 */
export const parseAvcCodecFromAnnexB = (payload: Uint8Array): string | null => {
  const len = payload.length
  let i = 0
  while (i + 4 < len) {
    let scLen = 0
    if (payload[i] === 0 && payload[i + 1] === 0 && payload[i + 2] === 1) {
      scLen = 3
    } else if (payload[i] === 0 && payload[i + 1] === 0 && payload[i + 2] === 0 && payload[i + 3] === 1) {
      scLen = 4
    }
    if (scLen > 0) {
      const nalStart = i + scLen
      if (nalStart + 3 < len && (payload[nalStart]! & 0x1f) === 7) {
        return `avc1.${hex2(payload[nalStart + 1]!)}${hex2(payload[nalStart + 2]!)}${hex2(payload[nalStart + 3]!)}`
      }
      i = nalStart + 1
    } else {
      i += 1
    }
  }
  return null
}

export const parseVideoConfig = (raw: string): VideoConfigFrame | null => {
  let parsed: unknown
  try {
    parsed = JSON.parse(raw)
  } catch {
    return null
  }
  if (!parsed || typeof parsed !== "object") return null
  const record = parsed as Record<string, unknown>
  if (record.type !== "config") return null
  if (record.codec !== "h264" && record.codec !== "jpeg") return null
  const width = typeof record.width === "number" && Number.isFinite(record.width) && record.width > 0
    ? Math.round(record.width)
    : 0
  const height = typeof record.height === "number" && Number.isFinite(record.height) && record.height > 0
    ? Math.round(record.height)
    : 0
  return { type: "config", codec: record.codec, width, height }
}

export const parseVideoPong = (raw: string): VideoPongFrame | null => {
  let parsed: unknown
  try {
    parsed = JSON.parse(raw)
  } catch {
    return null
  }
  if (!parsed || typeof parsed !== "object") return null
  const record = parsed as Record<string, unknown>
  if (record.type !== "pong") return null
  if (typeof record.t !== "number" || !Number.isFinite(record.t)) return null
  return { type: "pong", t: record.t }
}

const INTERACTION_KINDS = new Set<InteractionGeometry["kind"]>([
  "tap",
  "longpress",
  "fill",
  "type",
  "swipe",
  "scroll",
  "button",
  "open"
])

const parseRect = (raw: unknown): NormalizedRect | null => {
  if (!raw || typeof raw !== "object") return null
  const r = raw as Record<string, unknown>
  if (
    typeof r.x !== "number" || !Number.isFinite(r.x) ||
    typeof r.y !== "number" || !Number.isFinite(r.y) ||
    typeof r.w !== "number" || !Number.isFinite(r.w) ||
    typeof r.h !== "number" || !Number.isFinite(r.h)
  ) return null
  return { x: r.x, y: r.y, w: r.w, h: r.h }
}

const parseInteractionGeometry = (raw: unknown): InteractionGeometry | null => {
  if (!raw || typeof raw !== "object") return null
  const g = raw as Record<string, unknown>
  if (typeof g.kind !== "string" || !INTERACTION_KINDS.has(g.kind as InteractionGeometry["kind"])) return null
  const rect = parseRect(g.rect)
  return {
    kind: g.kind as InteractionGeometry["kind"],
    ...(typeof g.x === "number" && Number.isFinite(g.x) ? { x: g.x } : {}),
    ...(typeof g.y === "number" && Number.isFinite(g.y) ? { y: g.y } : {}),
    ...(typeof g.x2 === "number" && Number.isFinite(g.x2) ? { x2: g.x2 } : {}),
    ...(typeof g.y2 === "number" && Number.isFinite(g.y2) ? { y2: g.y2 } : {}),
    ...(rect !== null ? { rect } : {}),
    ...(typeof g.ref === "string" ? { ref: g.ref } : {}),
    ...(typeof g.label === "string" ? { label: g.label } : {}),
    ...(typeof g.text === "string" ? { text: g.text } : {}),
    ...(typeof g.direction === "string" ? { direction: g.direction } : {}),
    ...(typeof g.durationMs === "number" && Number.isFinite(g.durationMs) ? { durationMs: g.durationMs } : {})
  }
}

/** Parses a `{ type: "interaction", ts, action, summary, geometry? }` text frame. */
export const parseVideoInteraction = (raw: string): LiveInteractionEvent | null => {
  let parsed: unknown
  try {
    parsed = JSON.parse(raw)
  } catch {
    return null
  }
  if (!parsed || typeof parsed !== "object") return null
  const record = parsed as Record<string, unknown>
  if (record.type !== "interaction") return null
  if (typeof record.action !== "string" || typeof record.summary !== "string") return null
  if (typeof record.ts !== "number" || !Number.isFinite(record.ts)) return null
  const normalizedAction = record.action.trim().toLowerCase()
  const isFrameAction = normalizedAction === "snapshot" || normalizedAction === "screenshot"
  const geometry = record.geometry === undefined || record.geometry === null
    ? undefined
    : parseInteractionGeometry(record.geometry)
  if (geometry === null) return null
  if (geometry === undefined && !isFrameAction) return null
  return {
    type: "interaction",
    ts: record.ts,
    action: record.action,
    summary: record.summary,
    ...(geometry !== undefined ? { geometry } : {}),
    actor: typeof record.actor === "string" ? record.actor : "",
    actorId: typeof record.actorId === "string" ? record.actorId : ""
  }
}

/** Sliding 1-second frame rate tracker. */
export class FpsTracker {
  private timestamps: number[] = []

  record(nowMs: number): number {
    this.timestamps.push(nowMs)
    return this.current(nowMs)
  }

  current(nowMs: number): number {
    const cutoff = nowMs - 1000
    let drop = 0
    while (drop < this.timestamps.length && this.timestamps[drop]! <= cutoff) {
      drop += 1
    }
    if (drop > 0) this.timestamps = this.timestamps.slice(drop)
    return this.timestamps.length
  }

  reset(): void {
    this.timestamps = []
  }
}

export const createVideoStreamPlayer = (options: VideoPlayerOptions): VideoPlayerHandle => {
  const {
    canvas,
    url,
    onEvent,
    maxInitialFailures = 2,
    initialBackoffMs = 500,
    maxBackoffMs = 8_000,
    fpsIntervalMs = 500,
    pingIntervalMs = PING_INTERVAL_MS
  } = options
  const WebSocketCtor = options.WebSocketCtor === null
    ? undefined
    : (options.WebSocketCtor ?? (typeof WebSocket !== "undefined" ? WebSocket : undefined))
  const VideoDecoderCtor = options.VideoDecoderCtor === null
    ? undefined
    : (options.VideoDecoderCtor ?? (typeof VideoDecoder !== "undefined" ? VideoDecoder : undefined))
  const EncodedVideoChunkCtor = options.EncodedVideoChunkCtor === null
    ? undefined
    : (options.EncodedVideoChunkCtor ??
      (typeof EncodedVideoChunk !== "undefined" ? EncodedVideoChunk : undefined))
  const createImageBitmapFn = options.createImageBitmapFn === null
    ? undefined
    : (options.createImageBitmapFn ??
      (typeof createImageBitmap !== "undefined" ? createImageBitmap : undefined))
  const now = options.now ?? (() => (typeof performance !== "undefined" ? performance.now() : Date.now()))
  const rafFn = options.requestAnimationFrameFn === null
    ? undefined
    : (options.requestAnimationFrameFn ??
      (typeof requestAnimationFrame === "function" ? (cb: () => void) => requestAnimationFrame(cb) : undefined))
  const cancelRafFn = options.cancelAnimationFrameFn === null
    ? undefined
    : (options.cancelAnimationFrameFn ??
      (typeof cancelAnimationFrame === "function" ? (id: number) => cancelAnimationFrame(id) : undefined))
  const ctx = canvas.getContext("2d", { alpha: false, desynchronized: true }) ?? canvas.getContext("2d")
  if (!WebSocketCtor || !ctx) {
    onEvent({ _tag: "fallback" })
    return {
      isConnected: () => false,
      sendPointer: () => false,
      sendButton: () => false,
      sendKey: () => false,
      sendText: () => false,
      stop: () => undefined
    }
  }

  let stopped = false
  let socket: WebSocket | null = null
  let decoder: VideoDecoder | null = null
  let configuredCodec: string | null = null
  let hwAcceleration: HardwareAcceleration = "prefer-hardware"
  let activeCodec: VideoCodec | null = null
  let frameWidth = 0
  let frameHeight = 0
  let hasRenderedAny = false
  let waitingForKeyframe = true
  let lastKeyframeRequestAt = -KEYFRAME_REQUEST_COOLDOWN_MS
  let desiredQuality: string | null = options.initialQuality ?? null
  let adaptiveEnabled = options.adaptiveQuality !== false
  const adaptiveController = new AdaptiveQualityController(
    isAdaptiveQualityLevel(desiredQuality?.toLowerCase()) ? (desiredQuality!.toLowerCase() as AdaptiveQualityLevel) : "1080p"
  )
  let frameIndex = 0
  let consecutiveFailures = 0
  let backoffMs = initialBackoffMs
  let reconnectTimer: ReturnType<typeof setTimeout> | undefined
  let fpsTimer: ReturnType<typeof setInterval> | undefined
  let pingTimer: ReturnType<typeof setInterval> | undefined
  let lastReportedFps = -1
  let lastReportedCodec: VideoCodec | null = null
  let latencyMs: number | null = null
  let latencyHistory: ReadonlyArray<number> = []
  let lastReportedLatencyMs: number | null = null
  let lastReportedLatencyHistory: ReadonlyArray<number> = []
  let jpegBusy = false
  let pendingJpeg: ArrayBuffer | null = null
  let pendingMove: { readonly x: number; readonly y: number; readonly edge?: number } | null = null
  let lastMoveSentAt = -MIN_POINTER_MOVE_INTERVAL_MS
  let moveScheduleId: number | ReturnType<typeof setTimeout> | null = null
  let moveScheduledWithRaf = false
  const fpsTracker = new FpsTracker()

  const cancelPendingMove = (): void => {
    pendingMove = null
    if (moveScheduleId === null) return
    if (moveScheduledWithRaf && cancelRafFn) {
      cancelRafFn(moveScheduleId as number)
    } else {
      clearTimeout(moveScheduleId as ReturnType<typeof setTimeout>)
    }
    moveScheduleId = null
    moveScheduledWithRaf = false
  }

  const isCurrentSocketOpen = (): boolean => {
    if (stopped || !socket) return false
    const state = (socket as { readyState?: number }).readyState
    return (state === undefined || state === 1) && typeof socket.send === "function"
  }

  const sendJson = (payload: unknown): boolean => {
    if (!isCurrentSocketOpen() || !socket) return false
    try {
      socket.send(JSON.stringify(payload))
      return true
    } catch {
      return false
    }
  }

  const normalizeCoord = (value: number): number => {
    const clamped = Math.min(1, Math.max(0, value))
    return Math.round(clamped * 1e4) / 1e4
  }

  const normalizeDelta = (value: number): number => {
    if (!Number.isFinite(value)) return 0
    const clamped = Math.min(2, Math.max(-2, value))
    return Math.round(clamped * 1e4) / 1e4
  }

  const pointerPayload = (phase: WsPointerPhase, x: number, y: number, edge?: number) =>
    edge !== undefined && edge > 0
      ? { type: "pointer", phase, x, y, edge }
      : { type: "pointer", phase, x, y }

  const flushPendingMove = (): void => {
    moveScheduleId = null
    moveScheduledWithRaf = false
    const next = pendingMove
    pendingMove = null
    if (!next) return
    lastMoveSentAt = now()
    sendJson(pointerPayload("move", next.x, next.y, next.edge))
  }

  const scheduleMoveFlush = (): void => {
    if (moveScheduleId !== null) return
    if (rafFn) {
      moveScheduledWithRaf = true
      moveScheduleId = rafFn(flushPendingMove)
    } else {
      moveScheduledWithRaf = false
      moveScheduleId = setTimeout(flushPendingMove, 16)
    }
  }

  const clearPingTimer = (): void => {
    if (pingTimer === undefined) return
    clearInterval(pingTimer)
    pingTimer = undefined
  }
  const closeDecoder = (): void => {
    if (!decoder) return
    try {
      if (decoder.state !== "closed") decoder.close()
    } catch {
      // Already closed.
    }
    decoder = null
    configuredCodec = null
    waitingForKeyframe = true
  }

  const closeSocket = (): void => {
    clearPingTimer()
    cancelPendingMove()
    if (!socket) return
    const current = socket
    socket = null
    try {
      current.close()
    } catch {
      // Ignore.
    }
  }

  const triggerFallback = (): void => {
    if (stopped) return
    stopped = true
    if (reconnectTimer !== undefined) clearTimeout(reconnectTimer)
    if (fpsTimer !== undefined) clearInterval(fpsTimer)
    clearPingTimer()
    closeDecoder()
    closeSocket()
    onEvent({ _tag: "fallback" })
  }

  const emitLive = (force = false): void => {
    if (stopped || activeCodec === null || !hasRenderedAny) return
    const fps = fpsTracker.current(now())
    if (
      !force &&
      fps === lastReportedFps &&
      activeCodec === lastReportedCodec &&
      latencyMs === lastReportedLatencyMs &&
      latencyHistory === lastReportedLatencyHistory
    ) return
    lastReportedFps = fps
    lastReportedCodec = activeCodec
    lastReportedLatencyMs = latencyMs
    lastReportedLatencyHistory = latencyHistory
    onEvent({
      _tag: "live",
      codec: activeCodec,
      fps,
      width: frameWidth,
      height: frameHeight,
      latencyMs,
      latencyHistory
    })
  }

  const paintDrawable = (
    drawable: CanvasImageSource,
    width: number,
    height: number
  ): void => {
    if (stopped) return
    if (width > 0 && height > 0 && (canvas.width !== width || canvas.height !== height)) {
      canvas.width = width
      canvas.height = height
    }
    if (width > 0 && height > 0) {
      frameWidth = width
      frameHeight = height
    }
    ctx.drawImage(drawable, 0, 0)
    fpsTracker.record(now())
    const isFirst = !hasRenderedAny
    hasRenderedAny = true
    consecutiveFailures = 0
    backoffMs = initialBackoffMs
    if (isFirst) emitLive(true)
  }

  const requestServerKeyframe = (): void => {
    const t = now()
    if (t - lastKeyframeRequestAt < KEYFRAME_REQUEST_COOLDOWN_MS) return
    lastKeyframeRequestAt = t
    sendJson({ type: "keyframe" })
  }

  const flushDecoderQueue = (): void => {
    if (!decoder) return
    if (decoder.state === "configured" && typeof decoder.reset === "function") {
      try {
        decoder.reset()
        return
      } catch {
        // Fall through to full close if reset fails.
      }
    }
    closeDecoder()
  }

  const configureH264Decoder = (codecString: string, forceReset = false): boolean => {
    if (!VideoDecoderCtor || !EncodedVideoChunkCtor) return false
    if (decoder && decoder.state === "configured" && configuredCodec === codecString && !forceReset) {
      return true
    }
    if (decoder && decoder.state !== "closed" && typeof decoder.reset === "function") {
      try {
        if (decoder.state === "configured") decoder.reset()
        decoder.configure({
          codec: codecString,
          optimizeForLatency: true,
          optimizeFor: "latency",
          hardwareAcceleration: hwAcceleration
        } as VideoDecoderConfig)
        configuredCodec = codecString
        return true
      } catch {
        closeDecoder()
      }
    } else {
      closeDecoder()
    }
    try {
      decoder = new VideoDecoderCtor({
        output: (frame: VideoFrame) => {
          try {
            // During a burst catch-up, skip painting stale intermediate frames
            // while still closing every VideoFrame immediately so the hardware
            // decoder pool never stalls.
            if (decoder && decoder.decodeQueueSize > 2 && hasRenderedAny) {
              return
            }
            const w = frame.displayWidth || frame.codedWidth || frameWidth
            const h = frame.displayHeight || frame.codedHeight || frameHeight
            paintDrawable(frame, w, h)
          } finally {
            frame.close()
          }
        },
        error: () => {
          closeDecoder()
          requestServerKeyframe()
          if (hwAcceleration === "prefer-hardware") {
            hwAcceleration = "no-preference"
          } else if (!hasRenderedAny) {
            triggerFallback()
          }
        }
      })
      decoder.configure({
        codec: codecString,
        optimizeForLatency: true,
        optimizeFor: "latency",
        hardwareAcceleration: hwAcceleration
      } as VideoDecoderConfig)
      configuredCodec = codecString
      return true
    } catch {
      closeDecoder()
      if (hwAcceleration === "prefer-hardware") {
        hwAcceleration = "no-preference"
        return configureH264Decoder(codecString)
      }
      return false
    }
  }

  const handleH264Frame = (buffer: ArrayBuffer): void => {
    if (buffer.byteLength <= 1) return
    const view = new Uint8Array(buffer)
    const isKeyframe = (view[0]! & 1) !== 0
    const payload = view.subarray(1)
    if (payload.byteLength === 0) return

    if (waitingForKeyframe && !isKeyframe) return

    if (isKeyframe) {
      const codecString = parseAvcCodecFromAnnexB(payload) ?? configuredCodec ?? DEFAULT_H264_CODEC
      const queueBackedUp = decoder !== null &&
        decoder.state === "configured" &&
        decoder.decodeQueueSize > MAX_DECODE_QUEUE_SIZE
      if (!configureH264Decoder(codecString, queueBackedUp)) {
        triggerFallback()
        return
      }
      waitingForKeyframe = false
    }

    if (!decoder || decoder.state !== "configured" || !EncodedVideoChunkCtor) return

    // Flush & skip stale queued frames only if the decoder queue backs up
    // past MAX_DECODE_QUEUE_SIZE, and immediately ask the daemon for a fresh IDR keyframe.
    if (!isKeyframe && decoder.decodeQueueSize > MAX_DECODE_QUEUE_SIZE) {
      flushDecoderQueue()
      waitingForKeyframe = true
      requestServerKeyframe()
      if (adaptiveEnabled) {
        const decision = adaptiveController.onQueueOverflow(now())
        if (decision) {
          sendJson({ type: "quality", quality: decision.quality })
          options.onAdaptiveQuality?.(decision.quality, decision.reason)
        }
      }
      return
    }

    try {
      decoder.decode(
        new EncodedVideoChunkCtor({
          type: isKeyframe ? "key" : "delta",
          timestamp: frameIndex * 16_667,
          data: payload
        })
      )
      frameIndex += 1
    } catch {
      closeDecoder()
      waitingForKeyframe = true
      requestServerKeyframe()
    }
  }

  const pumpJpeg = async (buffer: ArrayBuffer): Promise<void> => {
    if (!createImageBitmapFn) {
      triggerFallback()
      return
    }
    jpegBusy = true
    let current: ArrayBuffer | null = buffer
    try {
      while (current !== null && !stopped) {
        const blob = new Blob([current], { type: "image/jpeg" })
        current = null
        try {
          const bitmap = await createImageBitmapFn(blob)
          try {
            if (!stopped) {
              paintDrawable(bitmap, bitmap.width, bitmap.height)
            }
          } finally {
            bitmap.close()
          }
        } catch {
          // Skip malformed frame.
        }
        if (pendingJpeg !== null) {
          current = pendingJpeg
          pendingJpeg = null
        }
      }
    } finally {
      jpegBusy = false
    }
  }

  const handleJpegFrame = (buffer: ArrayBuffer): void => {
    if (buffer.byteLength === 0) return
    if (jpegBusy) {
      pendingJpeg = buffer
      return
    }
    void pumpJpeg(buffer)
  }

  const scheduleReconnect = (): void => {
    if (stopped) return
    consecutiveFailures += 1
    if (!hasRenderedAny && consecutiveFailures >= maxInitialFailures) {
      triggerFallback()
      return
    }
    const delay = backoffMs
    backoffMs = Math.min(maxBackoffMs, backoffMs * 2)
    reconnectTimer = setTimeout(() => {
      reconnectTimer = undefined
      connect()
    }, delay)
  }

  const connect = (): void => {
    if (stopped) return
    closeSocket()
    waitingForKeyframe = true
    if (!hasRenderedAny) onEvent({ _tag: "connecting" })

    let ws: WebSocket
    try {
      ws = new WebSocketCtor(url)
    } catch {
      scheduleReconnect()
      return
    }
    ws.binaryType = "arraybuffer"
    socket = ws

    let handledClose = false
    const onDisconnect = (): void => {
      if (handledClose || socket !== ws) return
      handledClose = true
      socket = null
      clearPingTimer()
      closeDecoder()
      scheduleReconnect()
    }

    const isSocketOpen = (): boolean => {
      const state = (ws as { readyState?: number }).readyState
      return state === undefined || state === 1
    }
    let pingStarted = false
    const sendPing = (): void => {
      if (stopped || socket !== ws) return
      if (!isSocketOpen()) return
      if (typeof ws.send !== "function") return
      try {
        ws.send(JSON.stringify({ type: "ping", t: now() }))
      } catch {
        // Ignore transient send failures.
      }
    }
    const startPing = (): void => {
      if (stopped || socket !== ws || pingStarted) return
      pingStarted = true
      clearPingTimer()
      pingTimer = setInterval(sendPing, pingIntervalMs)
    }
    const onOpen = (): void => {
      startPing()
      sendPing()
      if (desiredQuality !== null) {
        sendJson({ type: "quality", quality: desiredQuality })
      }
    }
    ws.addEventListener("open", onOpen)
    if (isSocketOpen()) startPing()
    ws.addEventListener("message", (event: MessageEvent) => {
      if (stopped || socket !== ws) return
      if (typeof event.data === "string") {
        const config = parseVideoConfig(event.data)
        if (config) {
          activeCodec = config.codec
          if (config.width > 0 && config.height > 0) {
            frameWidth = config.width
            frameHeight = config.height
          }
          if (config.codec === "h264") {
            if (!VideoDecoderCtor || !EncodedVideoChunkCtor) {
              triggerFallback()
              return
            }
            closeDecoder()
          }
          return
        }
        const pong = parseVideoPong(event.data)
        if (pong) {
          const tNow = now()
          const rtt = Math.max(0, Math.round(tNow - pong.t))
          latencyMs = rtt
          latencyHistory = [...latencyHistory, rtt].slice(-MAX_LATENCY_SAMPLES)
          if (adaptiveEnabled && activeCodec === "h264") {
            const decision = adaptiveController.onRttSample(rtt, tNow)
            if (decision) {
              sendJson({ type: "quality", quality: decision.quality })
              options.onAdaptiveQuality?.(decision.quality, decision.reason)
            }
          }
          emitLive(true)
          return
        }
        const interaction = parseVideoInteraction(event.data)
        if (interaction) {
          options.onInteraction?.(interaction)
        }
        return
      }

      if (event.data instanceof ArrayBuffer) {
        if (activeCodec === "h264") handleH264Frame(event.data)
        else if (activeCodec === "jpeg") handleJpegFrame(event.data)
        return
      }

      if (typeof Blob !== "undefined" && event.data instanceof Blob) {
        void event.data.arrayBuffer().then((buf) => {
          if (stopped || socket !== ws) return
          if (activeCodec === "h264") handleH264Frame(buf)
          else if (activeCodec === "jpeg") handleJpegFrame(buf)
        })
      }
    })

    ws.addEventListener("error", onDisconnect)
    ws.addEventListener("close", onDisconnect)
  }

  fpsTimer = setInterval(() => {
    emitLive(false)
  }, fpsIntervalMs)

  connect()

  return {
    isConnected: () => isCurrentSocketOpen(),
    sendPointer: (phase, x, y, edge, immediate) => {
      if (!isCurrentSocketOpen()) return false
      const nx = normalizeCoord(x)
      const ny = normalizeCoord(y)
      const cleanEdge = edge !== undefined && Number.isInteger(edge) && edge > 0 && edge <= 4 ? edge : undefined
      if (phase === "move" && !immediate) {
        const t = now()
        if (pendingMove === null && t - lastMoveSentAt >= MIN_POINTER_MOVE_INTERVAL_MS) {
          lastMoveSentAt = t
          return sendJson(pointerPayload("move", nx, ny, cleanEdge))
        }
        pendingMove = cleanEdge !== undefined ? { x: nx, y: ny, edge: cleanEdge } : { x: nx, y: ny }
        scheduleMoveFlush()
        return true
      }
      cancelPendingMove()
      return sendJson(pointerPayload(phase, nx, ny, cleanEdge))
    },
    sendMultiTouch: (phase, x1, y1, x2, y2) => {
      if (!isCurrentSocketOpen()) return false
      return sendJson({
        type: "multitouch",
        phase,
        x1: normalizeCoord(x1),
        y1: normalizeCoord(y1),
        x2: normalizeCoord(x2),
        y2: normalizeCoord(y2)
      })
    },
    sendScroll: (dx, dy, x, y) => {
      if (!isCurrentSocketOpen()) return false
      const ndx = normalizeDelta(dx)
      const ndy = normalizeDelta(dy)
      if (ndx === 0 && ndy === 0) return false
      return sendJson({
        type: "scroll",
        dx: ndx,
        dy: ndy,
        x: normalizeCoord(x),
        y: normalizeCoord(y)
      })
    },
    sendButton: (name) => sendJson({ type: "button", name }),
    sendKey: (code) => {
      if (!Number.isInteger(code) || code < 0 || code > 0xffff) return false
      return sendJson({ type: "key", code })
    },
    sendText: (text) => {
      if (text.length === 0) return false
      return sendJson({ type: "text", text })
    },
    sendQuality: (quality) => {
      const trimmed = quality.trim().toLowerCase()
      if (trimmed.length === 0) return false
      desiredQuality = trimmed
      if (isAdaptiveQualityLevel(trimmed)) {
        adaptiveController.setCeiling(trimmed, now())
      }
      return sendJson({ type: "quality", quality: trimmed })
    },
    setAdaptive: (enabled) => {
      adaptiveEnabled = enabled
      const target = isAdaptiveQualityLevel(desiredQuality?.toLowerCase())
        ? (desiredQuality!.toLowerCase() as AdaptiveQualityLevel)
        : "1080p"
      adaptiveController.setCeiling(target, now())
      sendJson({ type: "quality", quality: target })
    },
    stop: () => {
      if (stopped) return
      stopped = true
      if (reconnectTimer !== undefined) clearTimeout(reconnectTimer)
      if (fpsTimer !== undefined) clearInterval(fpsTimer)
      clearPingTimer()
      cancelPendingMove()
      pendingJpeg = null
      closeDecoder()
      closeSocket()
    }
  }
}
