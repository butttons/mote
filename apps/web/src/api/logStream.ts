/**
 * WebSocket client for `WS /api/sessions/:id/logs`.
 *
 * Streams live structured device log entries `{ ts, level, tag, message }` and
 * falls back cleanly to HTTP polling if the WebSocket upgrade is unavailable.
 */
import { Schema } from "effect"
import { DeviceLogEntry } from "../domain.ts"

export type LogStreamEvent =
  | { readonly _tag: "connecting" }
  | { readonly _tag: "connected" }
  | { readonly _tag: "entry"; readonly entry: DeviceLogEntry }
  | { readonly _tag: "fallback"; readonly reason: string }

export interface LogStreamHandle {
  stop(): void
}

export interface LogStreamOptions {
  readonly url: string
  readonly onEvent: (event: LogStreamEvent) => void
  readonly WebSocketImpl?: typeof WebSocket
}

const decodeLogEntry = Schema.decodeUnknownOption(DeviceLogEntry)

export const parseLogStreamFrame = (raw: unknown): DeviceLogEntry | null => {
  if (typeof raw !== "string") return null
  let parsed: unknown
  try {
    parsed = JSON.parse(raw)
  } catch {
    return null
  }
  const decoded = decodeLogEntry(parsed)
  return decoded._tag === "Some" ? decoded.value : null
}

export const createLogStreamClient = (options: LogStreamOptions): LogStreamHandle => {
  const WS = options.WebSocketImpl ?? globalThis.WebSocket
  let stopped = false
  let opened = false
  let socket: WebSocket | null = null

  const fallback = (reason: string): void => {
    if (stopped) return
    stopped = true
    options.onEvent({ _tag: "fallback", reason })
  }

  if (typeof WS !== "function") {
    fallback("WebSocket unavailable")
    return { stop: () => undefined }
  }

  options.onEvent({ _tag: "connecting" })
  try {
    socket = new WS(options.url)
  } catch (error) {
    fallback(error instanceof Error ? error.message : String(error))
    return { stop: () => undefined }
  }

  socket.addEventListener("open", () => {
    if (stopped) return
    opened = true
    options.onEvent({ _tag: "connected" })
  })

  socket.addEventListener("message", (event) => {
    if (stopped) return
    const entry = parseLogStreamFrame(typeof event.data === "string" ? event.data : String(event.data))
    if (entry !== null) {
      options.onEvent({ _tag: "entry", entry })
    }
  })

  socket.addEventListener("error", () => {
    if (stopped) return
    if (!opened) {
      fallback("WebSocket log stream unavailable")
    }
  })

  socket.addEventListener("close", (event) => {
    if (stopped) return
    if (!opened) {
      fallback("WebSocket log stream closed before opening")
      return
    }
    if (event.code !== 1000 && event.code !== 1001) {
      fallback(`WebSocket log stream closed (${event.code})`)
    }
  })

  return {
    stop: () => {
      if (stopped) return
      stopped = true
      try {
        socket?.close(1000, "closed")
      } catch {
        // Ignore close errors.
      }
      socket = null
    }
  }
}
