// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from "vitest"
import {
  AdaptiveQualityController,
  createVideoStreamPlayer,
  DEFAULT_H264_CODEC,
  FpsTracker,
  keyNameToHidCode,
  MAX_DECODE_QUEUE_SIZE,
  MAX_LATENCY_SAMPLES,
  parseAvcCodecFromAnnexB,
  parseVideoConfig,
  parseVideoInteraction,
  parseVideoPong,
  PING_INTERVAL_MS,
  type VideoPlayerEvent
} from "../src/api/videoPlayer.ts"
import type { LiveInteractionEvent } from "../src/domain.ts"

class FakeWebSocket {
  static instances: FakeWebSocket[] = []
  readonly url: string
  binaryType = "blob"
  closed = false
  readyState = 1
  readonly sent: string[] = []
  private listeners = new Map<string, Array<(event: unknown) => void>>()

  constructor(url: string) {
    this.url = url
    FakeWebSocket.instances.push(this)
  }

  addEventListener(type: string, listener: (event: unknown) => void): void {
    const list = this.listeners.get(type) ?? []
    list.push(listener)
    this.listeners.set(type, list)
  }

  emit(type: string, event: unknown): void {
    for (const listener of this.listeners.get(type) ?? []) {
      listener(event)
    }
  }

  send(data: unknown): void {
    this.sent.push(typeof data === "string" ? data : String(data))
  }

  close(): void {
    this.closed = true
    this.readyState = 3
  }
}

class FakeEncodedVideoChunk {
  readonly type: EncodedVideoChunkType
  readonly timestamp: number
  readonly data: Uint8Array

  constructor(init: EncodedVideoChunkInit) {
    this.type = init.type
    this.timestamp = init.timestamp
    this.data = init.data instanceof Uint8Array
      ? new Uint8Array(init.data)
      : new Uint8Array(init.data as ArrayBuffer)
  }
}

class FakeVideoDecoder {
  static instances: FakeVideoDecoder[] = []
  state: CodecState = "unconfigured"
  decodeQueueSize = 0
  configuredWith: VideoDecoderConfig[] = []
  decodedChunks: FakeEncodedVideoChunk[] = []
  resetCount = 0
  closed = false
  readonly output: VideoFrameOutputCallback
  readonly error: WebCodecsErrorCallback

  constructor(init: VideoDecoderInit) {
    this.output = init.output
    this.error = init.error
    FakeVideoDecoder.instances.push(this)
  }

  configure(config: VideoDecoderConfig): void {
    this.configuredWith.push(config)
    this.state = "configured"
  }

  decode(chunk: FakeEncodedVideoChunk): void {
    this.decodedChunks.push(chunk)
    const closedRef = { closed: false }
    const fakeFrame = {
      displayWidth: 1170,
      displayHeight: 2532,
      codedWidth: 1170,
      codedHeight: 2532,
      close: () => {
        closedRef.closed = true
      },
      _closedRef: closedRef
    }
    this.output(fakeFrame as unknown as VideoFrame)
    if (!closedRef.closed) {
      throw new Error("VideoFrame was not closed after drawImage")
    }
  }

  reset(): void {
    this.resetCount += 1
    this.decodeQueueSize = 0
    this.state = "unconfigured"
  }

  close(): void {
    this.state = "closed"
    this.closed = true
  }
}

const makeCanvas = () => {
  const drawn: Array<{ source: unknown; x: number; y: number }> = []
  const ctx = {
    drawImage: (source: unknown, x: number, y: number) => {
      drawn.push({ source, x, y })
    }
  }
  const canvas = {
    width: 0,
    height: 0,
    getContext: (kind: string) => (kind === "2d" ? ctx : null)
  } as unknown as HTMLCanvasElement
  return { canvas, drawn }
}

const makeH264Packet = (keyframe: boolean, payload: Uint8Array): ArrayBuffer => {
  const out = new Uint8Array(1 + payload.byteLength)
  out[0] = keyframe ? 1 : 0
  out.set(payload, 1)
  return out.buffer
}

afterEach(() => {
  FakeWebSocket.instances = []
  FakeVideoDecoder.instances = []
  vi.useRealTimers()
})

describe("videoPlayer utilities", () => {
  it("extracts avc1.PPCCLL codec string from 3-byte and 4-byte Annex-B SPS NAL units", () => {
    // 4-byte start code + SPS (0x67, profile=0x42, constraints=0xE0, level=0x32)
    const sps4 = new Uint8Array([0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xe0, 0x32, 0x96])
    expect(parseAvcCodecFromAnnexB(sps4)).toBe("avc1.42E032")

    // 3-byte start code + High profile Level 4.0 (0x64, 0x00, 0x28)
    const sps3 = new Uint8Array([0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x28, 0xac])
    expect(parseAvcCodecFromAnnexB(sps3)).toBe("avc1.640028")

    // Non-SPS payload returns null
    const idrOnly = new Uint8Array([0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x21])
    expect(parseAvcCodecFromAnnexB(idrOnly)).toBeNull()
  })

  it("validates config JSON frames", () => {
    expect(parseVideoConfig('{"type":"config","codec":"h264","width":1080,"height":2400}')).toEqual({
      type: "config",
      codec: "h264",
      width: 1080,
      height: 2400
    })
    expect(parseVideoConfig('{"type":"config","codec":"jpeg","width":1170,"height":2532}')).toEqual({
      type: "config",
      codec: "jpeg",
      width: 1170,
      height: 2532
    })
    expect(parseVideoConfig('{"type":"other"}')).toBeNull()
    expect(parseVideoConfig("not json")).toBeNull()
  })

  it("validates pong JSON frames", () => {
    expect(parseVideoPong('{"type":"pong","t":123.5}')).toEqual({ type: "pong", t: 123.5 })
    expect(parseVideoPong('{"type":"ping","t":123}')).toBeNull()
    expect(parseVideoPong('{"type":"pong"}')).toBeNull()
    expect(parseVideoPong("not json")).toBeNull()
  })

  it("validates interaction JSON text frames", () => {
    const frame = {
      type: "interaction",
      ts: 1_700_000_000_000,
      action: "tap",
      summary: "tap @e4 (Continue)",
      actor: "agent",
      actorId: "",
      geometry: {
        kind: "tap",
        x: 0.5,
        y: 0.25,
        rect: { x: 0.1, y: 0.2, w: 0.8, h: 0.1 },
        ref: "@e4",
        label: "Continue"
      }
    }
    expect(parseVideoInteraction(JSON.stringify(frame))).toEqual(frame)
    expect(parseVideoInteraction(JSON.stringify({ ...frame, type: "pong" }))).toBeNull()
    expect(parseVideoInteraction(JSON.stringify({ ...frame, geometry: { kind: "bogus" } }))).toBeNull()
    expect(parseVideoInteraction(JSON.stringify({ ...frame, ts: "now" }))).toBeNull()
    expect(parseVideoInteraction("not json")).toBeNull()

    const snapshotFrame: LiveInteractionEvent = {
      type: "interaction",
      ts: 1234567891,
      action: "snapshot",
      summary: "snapshot (12 elements)",
      actor: "agent",
      actorId: ""
    }
    const screenshotFrame: LiveInteractionEvent = {
      type: "interaction",
      ts: 1234567892,
      action: "screenshot",
      summary: "Screenshot captured (shot.png)",
      actor: "agent",
      actorId: ""
    }
    expect(parseVideoInteraction(JSON.stringify(snapshotFrame))).toEqual(snapshotFrame)
    expect(parseVideoInteraction(JSON.stringify(screenshotFrame))).toEqual(screenshotFrame)
    expect(parseVideoInteraction(JSON.stringify({ ...snapshotFrame, geometry: { kind: "bogus" } }))).toBeNull()
    expect(parseVideoInteraction(JSON.stringify({ ...snapshotFrame, action: "tap" }))).toBeNull()
  })

  it("tracks rolling 1-second FPS", () => {
    const tracker = new FpsTracker()
    expect(tracker.record(1000)).toBe(1)
    expect(tracker.record(1200)).toBe(2)
    expect(tracker.record(1800)).toBe(3)
    expect(tracker.current(2050)).toBe(2)
    expect(tracker.current(3000)).toBe(0)
  })
})

describe("createVideoStreamPlayer", () => {
  it("decodes H.264 keyframes & delta frames via WebCodecs, draws to canvas, and reports live FPS", () => {
    let clock = 1000
    const { canvas, drawn } = makeCanvas()
    const events: VideoPlayerEvent[] = []
    const player = createVideoStreamPlayer({
      canvas,
      url: "ws://localhost:6080/api/sessions/s1/video",
      onEvent: (event) => events.push(event),
      WebSocketCtor: FakeWebSocket as unknown as typeof WebSocket,
      VideoDecoderCtor: FakeVideoDecoder as unknown as typeof VideoDecoder,
      EncodedVideoChunkCtor: FakeEncodedVideoChunk as unknown as typeof EncodedVideoChunk,
      now: () => clock
    })

    const ws = FakeWebSocket.instances[0]!
    expect(ws.binaryType).toBe("arraybuffer")
    expect(events[0]).toEqual({ _tag: "connecting" })

    // Config frame arrives
    ws.emit("message", { data: JSON.stringify({ type: "config", codec: "h264", width: 1170, height: 2532 }) })

    // Delta frame before first keyframe must be ignored
    ws.emit("message", { data: makeH264Packet(false, new Uint8Array([0x00, 0x00, 0x00, 0x01, 0x41, 0x9a])) })
    expect(FakeVideoDecoder.instances).toHaveLength(0)

    // Keyframe with SPS (avc1.42E032) + IDR configures decoder and paints frame
    const keyPayload = new Uint8Array([
      0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xe0, 0x32, 0x96,
      0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84
    ])
    ws.emit("message", { data: makeH264Packet(true, keyPayload) })

    const decoder = FakeVideoDecoder.instances[0]!
    expect(decoder.configuredWith[0]).toEqual({
      codec: "avc1.42E032",
      optimizeForLatency: true,
      optimizeFor: "latency",
      hardwareAcceleration: "prefer-hardware"
    })
    expect(decoder.decodedChunks).toHaveLength(1)
    expect(decoder.decodedChunks[0]!.type).toBe("key")
    expect(canvas.width).toBe(1170)
    expect(canvas.height).toBe(2532)
    expect(drawn).toHaveLength(1)
    expect(events.at(-1)).toEqual({
      _tag: "live",
      codec: "h264",
      fps: 1,
      width: 1170,
      height: 2532,
      latencyMs: null,
      latencyHistory: []
    })

    // Subsequent delta frame decodes cleanly
    clock += 16
    ws.emit("message", { data: makeH264Packet(false, new Uint8Array([0x00, 0x00, 0x00, 0x01, 0x41, 0x9a])) })
    expect(decoder.decodedChunks).toHaveLength(2)
    expect(decoder.decodedChunks[1]!.type).toBe("delta")
    expect(drawn).toHaveLength(2)

    player.stop()
    expect(ws.closed).toBe(true)
    expect(decoder.closed).toBe(true)
  })

  it("falls back to DEFAULT_H264_CODEC when keyframe has no inline SPS", () => {
    const { canvas } = makeCanvas()
    const player = createVideoStreamPlayer({
      canvas,
      url: "ws://localhost:6080/api/sessions/s1/video",
      onEvent: () => undefined,
      WebSocketCtor: FakeWebSocket as unknown as typeof WebSocket,
      VideoDecoderCtor: FakeVideoDecoder as unknown as typeof VideoDecoder,
      EncodedVideoChunkCtor: FakeEncodedVideoChunk as unknown as typeof EncodedVideoChunk
    })
    const ws = FakeWebSocket.instances[0]!
    ws.emit("message", { data: JSON.stringify({ type: "config", codec: "h264", width: 1080, height: 2400 }) })
    ws.emit("message", { data: makeH264Packet(true, new Uint8Array([0x00, 0x00, 0x00, 0x01, 0x65, 0x88])) })
    expect(FakeVideoDecoder.instances[0]!.configuredWith[0]!.codec).toBe(DEFAULT_H264_CODEC)
    player.stop()
  })

  it("decodes binary JPEG frames with createImageBitmap and closes bitmaps", async () => {
    const { canvas, drawn } = makeCanvas()
    const events: VideoPlayerEvent[] = []
    let closedBitmaps = 0
    const fakeCreateImageBitmap = vi.fn(async () => ({
      width: 1206,
      height: 2622,
      close: () => {
        closedBitmaps += 1
      }
    }))

    const player = createVideoStreamPlayer({
      canvas,
      url: "ws://localhost:6080/api/sessions/s1/video",
      onEvent: (event) => events.push(event),
      WebSocketCtor: FakeWebSocket as unknown as typeof WebSocket,
      createImageBitmapFn: fakeCreateImageBitmap as unknown as typeof createImageBitmap
    })

    const ws = FakeWebSocket.instances[0]!
    ws.emit("message", { data: JSON.stringify({ type: "config", codec: "jpeg", width: 1206, height: 2622 }) })
    ws.emit("message", { data: new Uint8Array([0xff, 0xd8, 0xff, 0xd9]).buffer })

    await vi.waitFor(() => expect(drawn).toHaveLength(1))
    expect(canvas.width).toBe(1206)
    expect(canvas.height).toBe(2622)
    expect(closedBitmaps).toBe(1)
    expect(events.at(-1)).toEqual({
      _tag: "live",
      codec: "jpeg",
      fps: 1,
      width: 1206,
      height: 2622,
      latencyMs: null,
      latencyHistory: []
    })

    player.stop()
  })

  it("reconnects with exponential backoff after transient drop once live, and falls back to MJPEG on repeated initial failure", () => {
    vi.useFakeTimers()
    const { canvas } = makeCanvas()
    const events: VideoPlayerEvent[] = []

    // Case 1: Repeated initial failures -> automatic MJPEG fallback
    const failingPlayer = createVideoStreamPlayer({
      canvas,
      url: "ws://localhost:6080/api/sessions/s1/video",
      onEvent: (event) => events.push(event),
      maxInitialFailures: 2,
      initialBackoffMs: 200,
      WebSocketCtor: FakeWebSocket as unknown as typeof WebSocket
    })

    expect(FakeWebSocket.instances).toHaveLength(1)
    FakeWebSocket.instances[0]!.emit("close", {})
    vi.advanceTimersByTime(200)
    expect(FakeWebSocket.instances).toHaveLength(2)
    FakeWebSocket.instances[1]!.emit("close", {})
    expect(events.at(-1)).toEqual({ _tag: "fallback" })
    failingPlayer.stop()

    // Case 2: Drop after rendering live frames -> reconnects with exponential backoff (never falls back)
    FakeWebSocket.instances = []
    FakeVideoDecoder.instances = []
    const liveEvents: VideoPlayerEvent[] = []
    const livePlayer = createVideoStreamPlayer({
      canvas,
      url: "ws://localhost:6080/api/sessions/s1/video",
      onEvent: (event) => liveEvents.push(event),
      initialBackoffMs: 100,
      maxBackoffMs: 1000,
      WebSocketCtor: FakeWebSocket as unknown as typeof WebSocket,
      VideoDecoderCtor: FakeVideoDecoder as unknown as typeof VideoDecoder,
      EncodedVideoChunkCtor: FakeEncodedVideoChunk as unknown as typeof EncodedVideoChunk
    })
    const ws1 = FakeWebSocket.instances[0]!
    ws1.emit("message", { data: JSON.stringify({ type: "config", codec: "h264", width: 1080, height: 2400 }) })
    ws1.emit("message", { data: makeH264Packet(true, new Uint8Array([0x00, 0x00, 0x00, 0x01, 0x65, 0x88])) })
    expect(liveEvents.some((e) => e._tag === "live")).toBe(true)

    // Tunnel drops connection -> reconnects after 100ms, then 200ms
    ws1.emit("close", {})
    vi.advanceTimersByTime(100)
    expect(FakeWebSocket.instances).toHaveLength(2)
    FakeWebSocket.instances[1]!.emit("close", {})
    vi.advanceTimersByTime(199)
    expect(FakeWebSocket.instances).toHaveLength(2)
    vi.advanceTimersByTime(1)
    expect(FakeWebSocket.instances).toHaveLength(3)
    expect(liveEvents.some((e) => e._tag === "fallback")).toBe(false)

    livePlayer.stop()
  })

  it("sends periodic pings, tracks RTT on pong, and keeps the last 20 latency samples", () => {
    vi.useFakeTimers()
    let clock = 1_000
    const { canvas } = makeCanvas()
    const events: VideoPlayerEvent[] = []
    const player = createVideoStreamPlayer({
      canvas,
      url: "ws://localhost:6080/api/sessions/s1/video",
      onEvent: (event) => events.push(event),
      WebSocketCtor: FakeWebSocket as unknown as typeof WebSocket,
      VideoDecoderCtor: FakeVideoDecoder as unknown as typeof VideoDecoder,
      EncodedVideoChunkCtor: FakeEncodedVideoChunk as unknown as typeof EncodedVideoChunk,
      now: () => clock
    })
    const ws = FakeWebSocket.instances[0]!
    ws.emit("open", {})
    ws.emit("message", { data: JSON.stringify({ type: "config", codec: "h264", width: 1170, height: 2532 }) })
    ws.emit("message", { data: makeH264Packet(true, new Uint8Array([0x00, 0x00, 0x00, 0x01, 0x65, 0x88])) })
    expect(events.at(-1)).toMatchObject({ _tag: "live", latencyMs: null, latencyHistory: [] })

    // One ping fires immediately on open, then another after PING_INTERVAL_MS.
    expect(ws.sent).toHaveLength(1)
    vi.advanceTimersByTime(PING_INTERVAL_MS)
    expect(ws.sent).toHaveLength(2)
    const ping1 = JSON.parse(ws.sent[0]!) as { type: string; t: number }
    expect(ping1).toEqual({ type: "ping", t: 1_000 })

    clock = 1_038
    ws.emit("message", { data: JSON.stringify({ type: "pong", t: ping1.t }) })
    expect(events.at(-1)).toMatchObject({ _tag: "live", latencyMs: 38, latencyHistory: [38] })

    vi.advanceTimersByTime(PING_INTERVAL_MS)
    const ping2 = JSON.parse(ws.sent.at(-1)!) as { type: string; t: number }
    expect(ping2).toEqual({ type: "ping", t: 1_038 })
    clock = 1_080
    ws.emit("message", { data: JSON.stringify({ type: "pong", t: ping2.t }) })
    expect(events.at(-1)).toMatchObject({ _tag: "live", latencyMs: 42, latencyHistory: [38, 42] })

    // Only the last 20 samples are retained.
    for (let i = 0; i < 25; i += 1) {
      vi.advanceTimersByTime(PING_INTERVAL_MS)
      const ping = JSON.parse(ws.sent.at(-1)!) as { t: number }
      clock = ping.t + 50 + i
      ws.emit("message", { data: JSON.stringify({ type: "pong", t: ping.t }) })
    }
    const lastLive = events.at(-1)
    expect(lastLive?._tag).toBe("live")
    if (lastLive?._tag === "live") {
      expect(lastLive.latencyHistory).toHaveLength(MAX_LATENCY_SAMPLES)
      expect(lastLive.latencyHistory[0]).toBe(55)
      expect(lastLive.latencyHistory.at(-1)).toBe(74)
      expect(lastLive.latencyMs).toBe(74)
    }

    const sentBeforeStop = ws.sent.length
    player.stop()
    vi.advanceTimersByTime(PING_INTERVAL_MS * 2)
    expect(ws.sent).toHaveLength(sentBeforeStop)
  })

  it("falls back to MJPEG when VideoDecoder is unavailable for H.264", () => {
    const { canvas } = makeCanvas()
    const events: VideoPlayerEvent[] = []
    const player = createVideoStreamPlayer({
      canvas,
      url: "ws://localhost:6080/api/sessions/s1/video",
      onEvent: (event) => events.push(event),
      WebSocketCtor: FakeWebSocket as unknown as typeof WebSocket,
      VideoDecoderCtor: null,
      EncodedVideoChunkCtor: null
    })

    const ws = FakeWebSocket.instances[0]!
    ws.emit("message", { data: JSON.stringify({ type: "config", codec: "h264", width: 1080, height: 2400 }) })
    expect(events.at(-1)).toEqual({ _tag: "fallback" })
    expect(ws.closed).toBe(true)
    player.stop()
  })

  it("sends live pointer (rAF-throttled moves) and button messages over the open video WebSocket", () => {
    const { canvas } = makeCanvas()
    const rafQueue: Array<{ id: number; cb: () => void }> = []
    let nextRafId = 1
    const player = createVideoStreamPlayer({
      canvas,
      url: "ws://localhost:6080/api/sessions/s1/video",
      onEvent: () => undefined,
      WebSocketCtor: FakeWebSocket as unknown as typeof WebSocket,
      VideoDecoderCtor: FakeVideoDecoder as unknown as typeof VideoDecoder,
      EncodedVideoChunkCtor: FakeEncodedVideoChunk as unknown as typeof EncodedVideoChunk,
      requestAnimationFrameFn: (cb) => {
        const id = nextRafId++
        rafQueue.push({ id, cb })
        return id
      },
      cancelAnimationFrameFn: (id) => {
        const idx = rafQueue.findIndex((item) => item.id === id)
        if (idx !== -1) rafQueue.splice(idx, 1)
      }
    })

    const ws = FakeWebSocket.instances[0]!
    expect(player.isConnected()).toBe(true)
    expect(player.sendPointer("down", 0.25, 0.5)).toBe(true)
    // First move when idle dispatches immediately; subsequent moves inside the coalesce window batch to the next rAF.
    expect(player.sendPointer("move", 0.3, 0.55)).toBe(true)
    expect(player.sendPointer("move", 0.45, 0.6)).toBe(true)
    expect(rafQueue).toHaveLength(1)
    expect(ws.sent.map((raw) => JSON.parse(raw))).toEqual([
      { type: "pointer", phase: "down", x: 0.25, y: 0.5 },
      { type: "pointer", phase: "move", x: 0.3, y: 0.55 }
    ])

    rafQueue.shift()!.cb()
    expect(ws.sent.map((raw) => JSON.parse(raw))).toEqual([
      { type: "pointer", phase: "down", x: 0.25, y: 0.5 },
      { type: "pointer", phase: "move", x: 0.3, y: 0.55 },
      { type: "pointer", phase: "move", x: 0.45, y: 0.6 }
    ])

    // Pointer up cancels any un-flushed move and sends immediately.
    expect(player.sendPointer("move", 0.5, 0.65)).toBe(true)
    expect(rafQueue).toHaveLength(1)
    expect(player.sendPointer("up", 0.6, 0.7)).toBe(true)
    expect(rafQueue).toHaveLength(0)

    expect(player.sendButton("app_switcher")).toBe(true)
    expect(player.sendButton("home")).toBe(true)
    expect(player.sendKey(40)).toBe(true)
    expect(player.sendKey(-1)).toBe(false)
    expect(player.sendText("hello")).toBe(true)
    expect(player.sendText("")).toBe(false)

    expect(ws.sent.map((raw) => JSON.parse(raw))).toEqual([
      { type: "pointer", phase: "down", x: 0.25, y: 0.5 },
      { type: "pointer", phase: "move", x: 0.3, y: 0.55 },
      { type: "pointer", phase: "move", x: 0.45, y: 0.6 },
      { type: "pointer", phase: "up", x: 0.6, y: 0.7 },
      { type: "button", name: "app_switcher" },
      { type: "button", name: "home" },
      { type: "key", code: 40 },
      { type: "text", text: "hello" }
    ])

    expect(keyNameToHidCode("enter")).toBe(40)
    expect(keyNameToHidCode("backspace")).toBe(42)
    expect(keyNameToHidCode("tab")).toBe(43)
    expect(keyNameToHidCode("escape")).toBe(41)
    expect(keyNameToHidCode("space")).toBe(44)
    expect(keyNameToHidCode("up")).toBe(82)
    expect(keyNameToHidCode("unknown")).toBeNull()

    player.stop()
    expect(player.isConnected()).toBe(false)
    expect(player.sendPointer("down", 0.5, 0.5)).toBe(false)
    expect(player.sendButton("home")).toBe(false)
    expect(player.sendKey(40)).toBe(false)
    expect(player.sendText("hello")).toBe(false)
  })

  it("routes interaction JSON text frames to onInteraction without disrupting binary H.264 frames", () => {
    const { canvas, drawn } = makeCanvas()
    const interactions: LiveInteractionEvent[] = []
    const player = createVideoStreamPlayer({
      canvas,
      url: "ws://localhost:6080/api/sessions/s1/video",
      onEvent: () => undefined,
      onInteraction: (event) => interactions.push(event),
      WebSocketCtor: FakeWebSocket as unknown as typeof WebSocket,
      VideoDecoderCtor: FakeVideoDecoder as unknown as typeof VideoDecoder,
      EncodedVideoChunkCtor: FakeEncodedVideoChunk as unknown as typeof EncodedVideoChunk
    })

    const ws = FakeWebSocket.instances[0]!
    ws.emit("message", { data: JSON.stringify({ type: "config", codec: "h264", width: 1170, height: 2532 }) })
    const interaction = {
      type: "interaction",
      ts: 1_700_000_000_000,
      action: "fill",
      summary: 'fill @e3 "alice@example.com"',
      actor: "agent",
      actorId: "",
      geometry: {
        kind: "fill",
        x: 0.5,
        y: 0.3,
        rect: { x: 0.1, y: 0.25, w: 0.8, h: 0.08 },
        ref: "@e3",
        label: "Email input",
        text: "alice@example.com"
      }
    } as const
    ws.emit("message", { data: JSON.stringify(interaction) })
    expect(interactions).toEqual([interaction])
    // Malformed text frames are ignored without triggering fallback.
    ws.emit("message", { data: JSON.stringify({ type: "interaction" }) })
    ws.emit("message", { data: "not json" })
    expect(interactions).toHaveLength(1)

    // Binary H.264 frames continue decoding normally after text frames.
    const keyPayload = new Uint8Array([
      0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xe0, 0x32, 0x96,
      0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84
    ])
    ws.emit("message", { data: makeH264Packet(true, keyPayload) })
    expect(FakeVideoDecoder.instances).toHaveLength(1)
    expect(drawn).toHaveLength(1)
    player.stop()
  })

  it("flushes stale queued frames when decodeQueueSize exceeds threshold, requests a keyframe, and resumes cleanly", () => {
    const { canvas } = makeCanvas()
    const player = createVideoStreamPlayer({
      canvas,
      url: "ws://localhost:6080/api/sessions/s1/video",
      onEvent: () => undefined,
      WebSocketCtor: FakeWebSocket as unknown as typeof WebSocket,
      VideoDecoderCtor: FakeVideoDecoder as unknown as typeof VideoDecoder,
      EncodedVideoChunkCtor: FakeEncodedVideoChunk as unknown as typeof EncodedVideoChunk
    })

    const ws = FakeWebSocket.instances[0]!
    ws.emit("message", { data: JSON.stringify({ type: "config", codec: "h264", width: 1170, height: 2532 }) })

    const key = new Uint8Array([0x00, 0x00, 0x00, 0x01, 0x65, 0x88])
    const delta = new Uint8Array([0x00, 0x00, 0x00, 0x01, 0x41, 0x9a])

    // Initial keyframe decodes normally
    ws.emit("message", { data: makeH264Packet(true, key) })
    const decoder = FakeVideoDecoder.instances[0]!
    expect(decoder.decodedChunks).toHaveLength(1)
    expect(decoder.resetCount).toBe(0)

    // Small WAN TCP bursts (<= MAX_DECODE_QUEUE_SIZE) keep decoding without resetting
    decoder.decodeQueueSize = 4
    ws.emit("message", { data: makeH264Packet(false, delta) })
    expect(decoder.resetCount).toBe(0)
    expect(decoder.decodedChunks).toHaveLength(2)

    // Simulate queue backing up past threshold on a delta frame -> resets decoder, requests keyframe & skips delta
    decoder.decodeQueueSize = MAX_DECODE_QUEUE_SIZE + 1
    ws.emit("message", { data: makeH264Packet(false, delta) })
    expect(decoder.resetCount).toBe(1)
    expect(decoder.decodedChunks).toHaveLength(2)
    expect(ws.sent.map((raw) => JSON.parse(raw))).toContainEqual({ type: "keyframe" })

    // Subsequent delta while waiting for keyframe is skipped
    ws.emit("message", { data: makeH264Packet(false, delta) })
    expect(decoder.decodedChunks).toHaveLength(2)

    // Next keyframe reconfigures the existing decoder without reallocating and decodes immediately
    ws.emit("message", { data: makeH264Packet(true, key) })
    expect(FakeVideoDecoder.instances).toHaveLength(1)
    expect(decoder.decodedChunks).toHaveLength(3)

    // If a keyframe arrives while the decode queue is backed up, it flushes stale frames immediately
    decoder.decodeQueueSize = MAX_DECODE_QUEUE_SIZE + 2
    ws.emit("message", { data: makeH264Packet(true, key) })
    expect(decoder.resetCount).toBe(2)
    expect(decoder.decodedChunks).toHaveLength(4)

    player.stop()
  })

  it("supports immediate pointer moves with edge gestures, multi-touch, and scroll events", () => {
    const { canvas } = makeCanvas()
    const rafQueue: Array<{ id: number; cb: () => void }> = []
    let nextRafId = 1
    const player = createVideoStreamPlayer({
      canvas,
      url: "ws://localhost:6080/api/sessions/s1/video",
      onEvent: () => undefined,
      WebSocketCtor: FakeWebSocket as unknown as typeof WebSocket,
      VideoDecoderCtor: FakeVideoDecoder as unknown as typeof VideoDecoder,
      EncodedVideoChunkCtor: FakeEncodedVideoChunk as unknown as typeof EncodedVideoChunk,
      requestAnimationFrameFn: (cb) => {
        const id = nextRafId++
        rafQueue.push({ id, cb })
        return id
      },
      cancelAnimationFrameFn: (id) => {
        const idx = rafQueue.findIndex((item) => item.id === id)
        if (idx !== -1) rafQueue.splice(idx, 1)
      }
    })

    const ws = FakeWebSocket.instances[0]!
    expect(player.sendPointer("down", 0.5, 0.97, 3, true)).toBe(true)
    expect(player.sendPointer("move", 0.5, 0.72, 3, true)).toBe(true)
    expect(player.sendPointer("up", 0.5, 0.45, 3, true)).toBe(true)
    expect(rafQueue).toHaveLength(0)

    expect(player.sendMultiTouch?.("down", 0.3, 0.5, 0.7, 0.5)).toBe(true)
    expect(player.sendMultiTouch?.("move", 0.2, 0.5, 0.8, 0.5)).toBe(true)
    expect(player.sendMultiTouch?.("up", 0.2, 0.5, 0.8, 0.5)).toBe(true)

    expect(player.sendScroll?.(0, 0.15, 0.5, 0.5)).toBe(true)
    expect(player.sendScroll?.(0, 0, 0.5, 0.5)).toBe(false)
    expect(player.sendQuality?.("720p")).toBe(true)
    expect(player.sendQuality?.("")).toBe(false)

    expect(ws.sent.map((raw) => JSON.parse(raw))).toEqual([
      { type: "pointer", phase: "down", x: 0.5, y: 0.97, edge: 3 },
      { type: "pointer", phase: "move", x: 0.5, y: 0.72, edge: 3 },
      { type: "pointer", phase: "up", x: 0.5, y: 0.45, edge: 3 },
      { type: "multitouch", phase: "down", x1: 0.3, y1: 0.5, x2: 0.7, y2: 0.5 },
      { type: "multitouch", phase: "move", x1: 0.2, y1: 0.5, x2: 0.8, y2: 0.5 },
      { type: "multitouch", phase: "up", x1: 0.2, y1: 0.5, x2: 0.8, y2: 0.5 },
      { type: "scroll", dx: 0, dy: 0.15, x: 0.5, y: 0.5 },
      { type: "quality", quality: "720p" }
    ])

    player.stop()
  })

  it("sends initialQuality on WebSocket open", () => {
    const { canvas } = makeCanvas()
    const player = createVideoStreamPlayer({
      canvas,
      url: "ws://localhost:6080/api/sessions/s1/video",
      initialQuality: "original",
      onEvent: () => undefined,
      WebSocketCtor: FakeWebSocket as unknown as typeof WebSocket,
      VideoDecoderCtor: FakeVideoDecoder as unknown as typeof VideoDecoder,
      EncodedVideoChunkCtor: FakeEncodedVideoChunk as unknown as typeof EncodedVideoChunk
    })
    const ws = FakeWebSocket.instances[0]!
    ws.emit("open", {})
    expect(ws.sent.map((raw) => JSON.parse(raw))).toContainEqual({ type: "quality", quality: "original" })
    player.stop()
  })

  it("adapts quality down on congestion and climbs back up to the user's ceiling when stable", () => {
    const ctrl = new AdaptiveQualityController("original")
    expect(ctrl.getCurrent()).toBe("original")

    // Single moderate high RTT does not flap
    expect(ctrl.onRttSample(300, 1_000)).toBeNull()
    // Second consecutive high RTT steps down original -> 1080p
    expect(ctrl.onRttSample(310, 3_000)).toEqual({ quality: "1080p", reason: "down-rtt" })
    // Cooldown prevents instant double-drop
    expect(ctrl.onRttSample(500, 4_000)).toBeNull()
    // Extreme spike after cooldown steps down 1080p -> 720p
    expect(ctrl.onRttSample(500, 7_500)).toEqual({ quality: "720p", reason: "down-rtt" })
    // Queue overflow after cooldown steps down 720p -> 540p
    expect(ctrl.onQueueOverflow(12_000)).toEqual({ quality: "540p", reason: "down-queue" })
    // Never drops below 540p
    expect(ctrl.onQueueOverflow(20_000)).toBeNull()

    // Stable low RTT climbs back up 540p -> 720p (after >= 8s past last overflow at 20s)
    expect(ctrl.onRttSample(70, 28_500)).toBeNull()
    expect(ctrl.onRttSample(70, 30_500)).toBeNull()
    expect(ctrl.onRttSample(70, 32_500)).toBeNull()
    expect(ctrl.onRttSample(70, 34_500)).toEqual({ quality: "720p", reason: "up-stable" })

    // If a step-up immediately regresses, hold time backs off (8s -> 16s)
    expect(ctrl.onRttSample(500, 39_000)).toEqual({ quality: "540p", reason: "down-rtt" })
    expect(ctrl.onRttSample(60, 47_000)).toBeNull()
    expect(ctrl.onRttSample(60, 49_000)).toBeNull()
    expect(ctrl.onRttSample(60, 51_000)).toBeNull()
    expect(ctrl.onRttSample(60, 53_000)).toBeNull() // only 14s since drop, needs 16s
    expect(ctrl.onRttSample(60, 55_500)).toEqual({ quality: "720p", reason: "up-stable" })

    // Once stable, climbs 720p -> 1080p -> original
    expect(ctrl.onRttSample(60, 80_000)).toBeNull()
    expect(ctrl.onRttSample(60, 82_000)).toBeNull()
    expect(ctrl.onRttSample(60, 84_000)).toBeNull()
    expect(ctrl.onRttSample(60, 86_000)).toEqual({ quality: "1080p", reason: "up-stable" })

    // 1080p -> original requires <= 90ms
    expect(ctrl.onRttSample(120, 96_000)).toBeNull()
    expect(ctrl.onRttSample(65, 98_000)).toBeNull()
    expect(ctrl.onRttSample(65, 100_000)).toBeNull()
    expect(ctrl.onRttSample(65, 102_000)).toBeNull()
    expect(ctrl.onRttSample(65, 104_000)).toEqual({ quality: "original", reason: "up-stable" })

    // Respects explicit user ceiling (stays at 720p max)
    ctrl.setCeiling("720p", 110_000)
    expect(ctrl.getCurrent()).toBe("720p")
    expect(ctrl.onRttSample(20, 120_000)).toBeNull()
    expect(ctrl.onRttSample(20, 122_000)).toBeNull()
    expect(ctrl.onRttSample(20, 124_000)).toBeNull()
    expect(ctrl.onRttSample(20, 126_000)).toBeNull()
    expect(ctrl.getCurrent()).toBe("720p")
  })

  it("keeps low-latency decode queue budget and wires live adaptive toggle", () => {
    expect(MAX_DECODE_QUEUE_SIZE).toBeLessThanOrEqual(6)
    let clock = 1_000
    const { canvas } = makeCanvas()
    const adaptiveChanges: Array<{ q: string; reason: string }> = []
    const player = createVideoStreamPlayer({
      canvas,
      url: "ws://localhost:6080/api/sessions/s1/video",
      initialQuality: "1080p",
      adaptiveQuality: true,
      onAdaptiveQuality: (q, reason) => adaptiveChanges.push({ q, reason }),
      onEvent: () => undefined,
      WebSocketCtor: FakeWebSocket as unknown as typeof WebSocket,
      VideoDecoderCtor: FakeVideoDecoder as unknown as typeof VideoDecoder,
      EncodedVideoChunkCtor: FakeEncodedVideoChunk as unknown as typeof EncodedVideoChunk,
      now: () => clock
    })
    const ws = FakeWebSocket.instances[0]!
    ws.emit("open", {})
    ws.emit("message", { data: JSON.stringify({ type: "config", codec: "h264", width: 662, height: 1440 }) })

    // Extreme RTT pong triggers step-down to 720p
    ws.emit("message", { data: JSON.stringify({ type: "pong", t: 400 }) })
    expect(adaptiveChanges).toEqual([{ q: "720p", reason: "down-rtt" }])

    // Turning adaptive off immediately restores user ceiling (1080p)
    player.setAdaptive?.(false)
    expect(JSON.parse(ws.sent.at(-1)!)).toEqual({ type: "quality", quality: "1080p" })

    // While adaptive is off, extreme RTT does not switch quality
    clock = 10_000
    ws.emit("message", { data: JSON.stringify({ type: "pong", t: 100 }) })
    expect(adaptiveChanges).toHaveLength(1)
    player.stop()
  })
})
