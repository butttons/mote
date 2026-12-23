import { describe, expect, it } from "vitest"
import { createLogStreamClient, parseLogStreamFrame, type LogStreamEvent } from "../src/api/logStream.ts"

class FakeWebSocket {
  static instances: FakeWebSocket[] = []
  readonly listeners = new Map<string, Array<(event: any) => void>>()
  closedWith: { code: number | undefined; reason: string | undefined } | null = null

  constructor(readonly url: string) {
    FakeWebSocket.instances.push(this)
  }

  addEventListener(type: string, listener: (event: any) => void): void {
    const list = this.listeners.get(type) ?? []
    list.push(listener)
    this.listeners.set(type, list)
  }

  emit(type: string, event: any = {}): void {
    for (const listener of this.listeners.get(type) ?? []) {
      listener(event)
    }
  }

  close(code?: number, reason?: string): void {
    this.closedWith = { code, reason }
  }
}

describe("logStream", () => {
  it("parses valid structured log frames and ignores invalid payloads", () => {
    expect(
      parseLogStreamFrame(JSON.stringify({
        ts: "2026-12-17 14:00:01.000",
        level: "error",
        tag: "MyApp",
        message: "Boom"
      }))
    ).toEqual({
      ts: "2026-12-17 14:00:01.000",
      level: "error",
      tag: "MyApp",
      message: "Boom"
    })
    expect(parseLogStreamFrame("not json")).toBeNull()
    expect(parseLogStreamFrame(JSON.stringify({ ts: "t", level: "nope", tag: "a", message: "b" }))).toBeNull()
    expect(parseLogStreamFrame(123)).toBeNull()
  })

  it("streams entries over WebSocket and closes cleanly on stop()", () => {
    FakeWebSocket.instances = []
    const events: LogStreamEvent[] = []
    const handle = createLogStreamClient({
      url: "ws://localhost:6080/api/sessions/s1/logs",
      onEvent: (event) => events.push(event),
      WebSocketImpl: FakeWebSocket as unknown as typeof WebSocket
    })

    expect(events).toEqual([{ _tag: "connecting" }])
    const ws = FakeWebSocket.instances[0]!
    expect(ws.url).toBe("ws://localhost:6080/api/sessions/s1/logs")

    ws.emit("open")
    ws.emit("message", {
      data: JSON.stringify({ ts: "14:00:00", level: "warn", tag: "Net", message: "Slow request" })
    })
    ws.emit("message", { data: "malformed" })

    expect(events).toEqual([
      { _tag: "connecting" },
      { _tag: "connected" },
      {
        _tag: "entry",
        entry: { ts: "14:00:00", level: "warn", tag: "Net", message: "Slow request" }
      }
    ])

    handle.stop()
    expect(ws.closedWith).toEqual({ code: 1000, reason: "closed" })
  })

  it("emits fallback when WebSocket fails before opening", () => {
    FakeWebSocket.instances = []
    const events: LogStreamEvent[] = []
    createLogStreamClient({
      url: "ws://localhost:6080/api/sessions/s1/logs",
      onEvent: (event) => events.push(event),
      WebSocketImpl: FakeWebSocket as unknown as typeof WebSocket
    })

    const ws = FakeWebSocket.instances[0]!
    ws.emit("error")
    ws.emit("close", { code: 1006 })

    expect(events).toEqual([
      { _tag: "connecting" },
      { _tag: "fallback", reason: "WebSocket log stream unavailable" }
    ])
  })
})
