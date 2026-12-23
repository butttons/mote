import { expect, test } from "@playwright/test"
import fs from "node:fs"
import os from "node:os"
import path from "node:path"

interface HostEntry {
  readonly name?: string
  readonly url: string
  readonly token?: string
}

function resolveHost(): { url: string; token?: string; viewerUrl: string; platform: "ios" | "android" } {
  const configDir = process.env.MOTE_CONFIG_DIR || path.join(os.homedir(), ".config", "mote")
  const hostsPath = path.join(configDir, "hosts.json")
  let hosts: HostEntry[] = []
  try {
    if (fs.existsSync(hostsPath)) {
      const parsed = JSON.parse(fs.readFileSync(hostsPath, "utf8"))
      if (Array.isArray(parsed)) hosts = parsed
    }
  } catch {
    // Ignore malformed local hosts file.
  }

  let url = process.env.MOTE_E2E_HOST_URL || process.env.MOTE_URL || ""
  let token = process.env.MOTE_E2E_TOKEN || process.env.MOTE_AUTH_TOKEN || ""
  const hostName = process.env.MOTE_E2E_HOST_NAME || ""
  if (hostName) {
    const match = hosts.find((h) => h.name === hostName || h.url === hostName)
    if (!match) throw new Error(`Host "${hostName}" not found in ${hostsPath}`)
    url = match.url
    if (!token && match.token) token = match.token
  } else if (!url) {
    if (hosts.length > 0) {
      url = hosts[0]!.url
      if (!token && hosts[0]!.token) token = hosts[0]!.token
    } else {
      url = "http://127.0.0.1:6080"
      const tokenFile = path.join(configDir, "auth-token")
      if (!token && fs.existsSync(tokenFile)) {
        token = fs.readFileSync(tokenFile, "utf8").trim()
      }
    }
  } else if (!token) {
    const match = hosts.find((h) => h.url.replace(/\/+$/, "") === url.replace(/\/+$/, ""))
    if (match?.token) token = match.token
  }

  const viewerUrl = (process.env.MOTE_E2E_VIEWER_URL || "https://mote.now").replace(/\/+$/, "")
  const platform = process.env.MOTE_E2E_PLATFORM === "android" ? "android" : "ios"
  return { url: url.replace(/\/+$/, ""), ...(token ? { token } : {}), viewerUrl, platform }
}

async function apiJson<T>(base: string, method: string, apiPath: string, body?: unknown, token?: string): Promise<T> {
  const headers: Record<string, string> = { "Content-Type": "application/json" }
  if (token) headers.Authorization = `Bearer ${token}`
  const res = await fetch(`${base}${apiPath}`, {
    method,
    headers,
    ...(body !== undefined ? { body: JSON.stringify(body) } : {})
  })
  if (!res.ok) throw new Error(`${method} ${apiPath} -> HTTP ${res.status}`)
  return (await res.json()) as T
}

function pairUrl(viewerUrl: string, hostUrl: string, token?: string): string {
  const payload = JSON.stringify({ url: hostUrl, ...(token ? { token } : {}) })
  const encoded = Buffer.from(payload, "utf8").toString("base64url")
  return `${viewerUrl}/app#pair=${encoded}`
}

test("live stream renders, Adaptive toggle persists, and scroll latency/bytes are measured", async ({ page }) => {
  const { url, token, viewerUrl, platform } = resolveHost()
  const settingsApp = platform === "ios" ? "com.apple.Preferences" : "com.android.settings"

  const session = await apiJson<{ id: string }>(
    url,
    "POST",
    "/api/sessions",
    { platform, name: `pw-bench-${platform}-${Date.now()}`, idleTimeoutSec: 300, record: false },
    token
  )

  try {
    await apiJson(url, "POST", `/api/sessions/${session.id}/open`, { app: settingsApp }, token)

    // Inject telemetry hooks before navigating so every WS ping and VideoDecoder chunk is timed.
    await page.addInitScript(() => {
      const perf = { pongs: [] as number[], decIn: [] as Array<{ t: number; bytes: number; q: number }> }
      ;(window as unknown as { __motePerf: typeof perf }).__motePerf = perf
      const origSend = WebSocket.prototype.send
      const attached = new WeakSet<WebSocket>()
      WebSocket.prototype.send = function (data) {
        if (!attached.has(this)) {
          attached.add(this)
          this.addEventListener("message", (ev) => {
            if (typeof ev.data !== "string") return
            try {
              const msg = JSON.parse(ev.data) as { type?: string; t?: number }
              if (msg.type === "pong" && typeof msg.t === "number") {
                perf.pongs.push(Math.max(0, Math.round((performance.now() - msg.t) * 10) / 10))
              }
            } catch {
              // Ignore non-JSON frames.
            }
          })
        }
        return origSend.call(this, data)
      }
      if (typeof VideoDecoder !== "undefined") {
        const origDecode = VideoDecoder.prototype.decode
        VideoDecoder.prototype.decode = function (chunk) {
          perf.decIn.push({ t: performance.now(), bytes: chunk.byteLength, q: this.decodeQueueSize })
          if (perf.decIn.length > 600) perf.decIn.shift()
          return origDecode.call(this, chunk)
        }
      }
    })

    // Pair host in viewer without logging any token.
    await page.goto(pairUrl(viewerUrl, url, token), { waitUntil: "domcontentloaded" })
    const hostDomain = new URL(url).host
    await page.goto(`${viewerUrl}/app/${hostDomain}/sessions/${session.id}`, { waitUntil: "domcontentloaded" })

    const canvas = page.locator("canvas.screen-stream").first()
    await expect(canvas).toBeVisible({ timeout: 20_000 })
    await page.waitForFunction(
      () => {
        const c = document.querySelector<HTMLCanvasElement>("canvas.screen-stream")
        return Boolean(c && c.width > 0 && c.height > 0)
      },
      undefined,
      { timeout: 20_000 }
    )

    // Verify Adaptive quality switch inside Stream quality popover.
    const qualityBtn = page.locator('button[aria-label^="Stream quality"]').filter({ visible: true }).first()
    await qualityBtn.click()
    const adaptiveSwitch = page.locator('button[aria-label="Adaptive quality"]').filter({ visible: true }).first()
    await expect(adaptiveSwitch).toBeVisible()
    await expect(adaptiveSwitch).toHaveAttribute("aria-checked", "true")
    await adaptiveSwitch.click()
    await expect(adaptiveSwitch).toHaveAttribute("aria-checked", "false")
    expect(await page.evaluate(() => localStorage.getItem("mote_live_stream_adaptive"))).toBe("false")
    await adaptiveSwitch.click()
    await expect(adaptiveSwitch).toHaveAttribute("aria-checked", "true")
    await page.locator(".playback-menu-backdrop").filter({ visible: true }).first().click({ position: { x: 10, y: 10 } })

    // Switch to Interact and benchmark a real scroll gesture.
    await page.getByRole("button", { name: "Interact", exact: true }).click()
    await page.waitForTimeout(600)

    const metrics = await page.evaluate(async () => {
      const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))
      const liveCanvas = document.querySelector<HTMLCanvasElement>("canvas.screen-stream")!
      const rect = liveCanvas.getBoundingClientRect()
      const target = document.elementFromPoint(rect.left + rect.width * 0.5, rect.top + rect.height * 0.5) || liveCanvas
      const perf = (window as unknown as { __motePerf: { pongs: number[]; decIn: Array<{ t: number; bytes: number; q: number }> } }).__motePerf

      const off = document.createElement("canvas")
      off.width = 48
      off.height = 96
      const octx = off.getContext("2d", { willReadFrequently: true })!
      const sample = () => {
        octx.drawImage(liveCanvas, 0, 0, 48, 96)
        return octx.getImageData(0, 0, 48, 96).data
      }
      const diffPct = (a: Uint8ClampedArray, b: Uint8ClampedArray) => {
        let changed = 0
        for (let i = 0; i < a.length; i += 4) {
          if (Math.abs(a[i]! - b[i]!) + Math.abs(a[i + 1]! - b[i + 1]!) + Math.abs(a[i + 2]! - b[i + 2]!) > 18) changed += 1
        }
        return (changed / (48 * 96)) * 100
      }

      const base = sample()
      const dStart = perf.decIn.length
      const x = rect.left + rect.width * 0.5
      const y1 = rect.top + rect.height * 0.72
      const y2 = rect.top + rect.height * 0.30
      const mk = (type: string, y: number, buttons: number) =>
        new PointerEvent(type, {
          bubbles: true, cancelable: true, composed: true,
          pointerId: 1, pointerType: "mouse", isPrimary: true,
          clientX: x, clientY: y, button: 0, buttons
        })

      let firstVisMs: number | null = null
      let uniqueVis = 0
      let prev = base
      let done = false
      const tDown = performance.now()
      const watcher = (async () => {
        while (!done && performance.now() - tDown < 2_000) {
          await new Promise(requestAnimationFrame)
          const cur = sample()
          if (firstVisMs === null && diffPct(base, cur) > 0.5) firstVisMs = Math.round((performance.now() - tDown) * 10) / 10
          if (diffPct(prev, cur) > 0.5) uniqueVis += 1
          prev = cur
        }
      })()

      target.dispatchEvent(mk("pointerdown", y1, 1))
      for (let i = 1; i <= 12; i += 1) {
        await sleep(16)
        target.dispatchEvent(mk("pointermove", y1 + (y2 - y1) * (i / 12), 1))
      }
      target.dispatchEvent(mk("pointerup", y2, 0))
      await watcher
      done = true

      const decs = perf.decIn.slice(dStart).filter((d) => d.t >= tDown)
      const totalBytes = decs.reduce((sum, d) => sum + d.bytes, 0)
      return {
        canvasSize: [liveCanvas.width, liveCanvas.height],
        pongs: perf.pongs,
        firstVisMs,
        uniqueVis,
        decCount: decs.length,
        totalKB: Math.round((totalBytes / 1024) * 10) / 10,
        avgBytes: decs.length > 0 ? Math.round(totalBytes / decs.length) : 0,
        peakBytes: decs.length > 0 ? Math.max(...decs.map((d) => d.bytes)) : 0
      }
    })

    console.log(`[pw-bench:${platform}]`, JSON.stringify(metrics))
    expect(metrics.decCount).toBeGreaterThan(0)
    expect(metrics.uniqueVis).toBeGreaterThan(0)
    expect(metrics.firstVisMs).not.toBeNull()
  } finally {
    await apiJson(url, "DELETE", `/api/sessions/${session.id}`, undefined, token).catch(() => undefined)
  }
})
