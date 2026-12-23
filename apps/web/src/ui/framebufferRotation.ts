import { type DeviceOrientation, isLandscapeOrientation } from "../domain.ts"

/**
 * Counter-rotates the live video or recording replay on runtimes that keep a
 * portrait framebuffer.
 *
 * iOS 27 swaps the frame to landscape when the device rotates, but older
 * runtimes (Xcode 26.x) keep drawing into a portrait frame with the content
 * rotated inside it. When the device is shown landscape and the frame itself is
 * still portrait, mark `.device` / `.player-video-frame` with
 * `data-fb="portrait"` so CSS can rotate the stream element upright (direction
 * comes from `data-orientation`).
 */
const FRAME_CONTAINER_SELECTOR = ".device, .player-video-frame"
const LANDSCAPE_SELECTOR = ".device.is-landscape, .player-video-frame.is-landscape"
const STREAM_SELECTOR = ".screen-stream, .player-video"
const POLL_MS = 400

export interface OrientationMarker {
  readonly t: number
  readonly kind?: string
  readonly label?: string
  readonly ok?: boolean
}

const normalizeExplicitOrientation = (raw: string): DeviceOrientation | null => {
  const token = raw.trim().toLowerCase().replace(/[\s_-]+/g, "")
  if (token === "portrait") return "portrait"
  if (token === "portraitupsidedown" || token === "upsidedown") return "portraitUpsideDown"
  if (token === "landscape" || token === "landscapeleft") return "landscapeLeft"
  if (token === "landscaperight") return "landscapeRight"
  return null
}

const stepOrientation = (current: DeviceOrientation, direction: "left" | "right"): DeviceOrientation => {
  const order: ReadonlyArray<DeviceOrientation> = [
    "portrait",
    "landscapeLeft",
    "portraitUpsideDown",
    "landscapeRight"
  ]
  const index = Math.max(0, order.indexOf(current))
  const delta = direction === "left" ? 1 : -1
  return order[(index + delta + order.length) % order.length]!
}

const toggleOrientation = (current: DeviceOrientation): DeviceOrientation =>
  isLandscapeOrientation(current) ? "portrait" : "landscapeLeft"

const applyRotateMarker = (
  current: DeviceOrientation,
  marker: OrientationMarker
): DeviceOrientation => {
  if (marker.ok === false) return current
  const kind = (marker.kind ?? "").trim().toLowerCase()
  const label = (marker.label ?? "").trim()
  const lower = label.toLowerCase()

  const overrideMatch = lower.match(/\borientation\s*[=:]\s*([a-z_-]+)/)
  if (overrideMatch?.[1] !== undefined) {
    return normalizeExplicitOrientation(overrideMatch[1]) ?? current
  }

  const isRotateKind = kind === "rotate"
  const isBareRotate = lower === "rotate" || lower === "button rotate"
  const rotateArgMatch = lower.match(/^(?:button\s+)?rotate\s+(.+)$/)

  if (!isRotateKind && !isBareRotate && rotateArgMatch === null) return current

  const arg = (rotateArgMatch?.[1] ?? (isRotateKind ? label : "")).trim()
  if (arg === "" || arg.toLowerCase() === "rotate") return toggleOrientation(current)

  const explicit = normalizeExplicitOrientation(arg)
  if (explicit !== null) return explicit

  const normalizedArg = arg.toLowerCase()
  if (normalizedArg === "left" || normalizedArg === "right") {
    return stepOrientation(current, normalizedArg)
  }

  return toggleOrientation(current)
}

/**
 * Resolves the active device orientation at playback timestamp `currentTimeSec`
 * (seconds, matching `RecordingMarker.t`) by folding successful `rotate` /
 * orientation markers up to that point from `initialOrientation`.
 */
export const resolvePlaybackOrientation = (
  markers: ReadonlyArray<OrientationMarker>,
  currentTimeSec: number,
  initialOrientation: DeviceOrientation = "portrait"
): DeviceOrientation => {
  if (!Number.isFinite(currentTimeSec) || markers.length === 0) return initialOrientation
  let orientation: DeviceOrientation = initialOrientation
  const ordered = markers
    .map((marker, index) => ({ marker, index }))
    .filter(({ marker }) => Number.isFinite(marker.t) && marker.t <= currentTimeSec)
    .toSorted((a, b) => a.marker.t - b.marker.t || a.index - b.index)
  for (const { marker } of ordered) {
    orientation = applyRotateMarker(orientation, marker)
  }
  return orientation
}

export const isPortraitFramebuffer = (width: number, height: number): boolean =>
  width > 0 && height > 0 && height > width

const frameSize = (el: Element): { readonly w: number; readonly h: number } | null => {
  if (el instanceof HTMLCanvasElement) return { w: el.width, h: el.height }
  if (el instanceof HTMLImageElement) return { w: el.naturalWidth, h: el.naturalHeight }
  if (el instanceof HTMLVideoElement) return { w: el.videoWidth, h: el.videoHeight }
  return null
}

export const syncFramebufferRotation = (root: ParentNode): void => {
  for (const device of Array.from(root.querySelectorAll<HTMLElement>(FRAME_CONTAINER_SELECTOR))) {
    const landscape = device.matches(LANDSCAPE_SELECTOR)
    const stream = landscape ? device.querySelector(STREAM_SELECTOR) : null
    const size = stream === null ? null : frameSize(stream)
    const portraitFrame = size !== null && isPortraitFramebuffer(size.w, size.h)
    if (portraitFrame) {
      if (device.getAttribute("data-fb") !== "portrait") device.setAttribute("data-fb", "portrait")
    } else if (device.hasAttribute("data-fb")) {
      device.removeAttribute("data-fb")
    }
  }
}

export const installFramebufferRotation = (root: ParentNode = document): (() => void) => {
  syncFramebufferRotation(root)
  const timer = window.setInterval(() => syncFramebufferRotation(root), POLL_MS)
  return () => window.clearInterval(timer)
}
