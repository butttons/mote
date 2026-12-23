// @vitest-environment happy-dom
import { getClientId, getClientLabel } from "../src/api/clientIdentity.ts"
import { beforeEach, describe, expect, it } from "vitest"
import {
  apiUrl,
  artifactThumbnailUrl,
  authHeaders,
  getActiveHost,
  isLocalOrigin,
  isValidHostUrl,
  listHosts,
  listRemoteHosts,
  LOCALHOST_HOST,
  logsWsUrl,
  mediaUrl,
  normalizeHostUrl,
  removeRemoteHost,
  saveRemoteHost,
  setActiveHost,
  videoWsUrl,
  wsUrl
} from "../src/api/host.ts"

const remote = { name: "mac-mini", url: "https://sim.example.com", token: "secret-token" }

const setUrl = (url: string) => {
  ;(window as unknown as { happyDOM: { setURL(value: string): void } }).happyDOM.setURL(url)
}

beforeEach(() => {
  localStorage.clear()
  setUrl("http://localhost:3000/")
})

/** Viewer identity params every video socket carries (see api/clientIdentity.ts). */
const ident = () => new URLSearchParams({ clientId: getClientId(), clientLabel: getClientLabel() }).toString()

describe("host storage", () => {
  it("defaults to Localhost same-origin only on localhost/127.0.0.1 origins", () => {
    expect(isLocalOrigin()).toBe(true)
    expect(getActiveHost()).toEqual(LOCALHOST_HOST)
    expect(LOCALHOST_HOST.name).toBe("Localhost")
    expect(listHosts()).toEqual([LOCALHOST_HOST])

    setUrl("http://127.0.0.1:5173/")
    expect(isLocalOrigin()).toBe(true)
    expect(listHosts()).toEqual([LOCALHOST_HOST])

    setUrl("https://mote.example.com/")
    expect(isLocalOrigin()).toBe(false)
    expect(listHosts()).toEqual([])
    expect(getActiveHost()).toBeNull()
  })

  it("saves, selects, and removes remote hosts on a remote origin", () => {
    setUrl("https://mote.example.com/")
    const hosts = saveRemoteHost({ name: "mac-mini", url: "https://sim.example.com/", token: "secret" })
    expect(hosts).toEqual([{ name: "mac-mini", url: "https://sim.example.com", token: "secret" }])
    expect(listRemoteHosts()).toEqual(hosts)
    expect(listHosts()).toEqual(hosts)
    expect(getActiveHost()).toEqual(hosts[0])

    setActiveHost(hosts[0]!)
    expect(getActiveHost()).toEqual(hosts[0])

    removeRemoteHost("https://sim.example.com")
    expect(listRemoteHosts()).toEqual([])
    expect(listHosts()).toEqual([])
    expect(getActiveHost()).toBeNull()
  })

  it("saves, selects, and removes remote hosts", () => {
    const hosts = saveRemoteHost({ name: "mac-mini", url: "https://sim.example.com/", token: "secret" })
    expect(hosts).toEqual([{ name: "mac-mini", url: "https://sim.example.com", token: "secret" }])
    expect(listRemoteHosts()).toEqual(hosts)

    setActiveHost(hosts[0]!)
    expect(getActiveHost()).toEqual(hosts[0])

    removeRemoteHost("https://sim.example.com")
    expect(listRemoteHosts()).toEqual([])
    expect(getActiveHost()).toEqual(LOCALHOST_HOST)
  })

  it("derives a name from the URL and ignores invalid stored entries", () => {
    const hosts = saveRemoteHost({ name: "  ", url: "https://sim.example.com", token: "" })
    expect(hosts[0]!.name).toBe("sim.example.com")

    localStorage.setItem("mote.hosts", JSON.stringify([
      { name: "bad", url: "ftp://nope.example.com", token: "" },
      { name: "good", url: "https://sim.example.com", token: "t" }
    ]))
    expect(listRemoteHosts()).toEqual([{ name: "good", url: "https://sim.example.com", token: "t" }])
  })

  it("normalizes scheme-less hosts", () => {
    expect(normalizeHostUrl("sim.example.com/")).toBe("https://sim.example.com")
    expect(normalizeHostUrl("127.0.0.1:6080")).toBe("http://127.0.0.1:6080")
    expect(isValidHostUrl("sim.example.com")).toBe(true)
    expect(isValidHostUrl("ftp://sim.example.com")).toBe(false)
    expect(isValidHostUrl("")).toBe(false)
  })
})

describe("host URL builders", () => {
  it("keeps same-origin paths relative", () => {
    expect(apiUrl(LOCALHOST_HOST, "/api/sessions")).toBe("/api/sessions")
    expect(mediaUrl(LOCALHOST_HOST, "/api/sessions/s1/stream")).toBe("/api/sessions/s1/stream")
    expect(authHeaders(LOCALHOST_HOST)).toEqual({})
    expect(wsUrl(LOCALHOST_HOST, "http://127.0.0.1:6080/")).toBe("ws://127.0.0.1:6080/api/ws")
    expect(wsUrl(LOCALHOST_HOST, "https://mote.example.com/")).toBe("wss://mote.example.com/api/ws")
    expect(videoWsUrl(LOCALHOST_HOST, "sess_1", "http://127.0.0.1:6080/")).toBe(
      `ws://127.0.0.1:6080/api/sessions/sess_1/video?${ident()}`
    )
    expect(videoWsUrl(LOCALHOST_HOST, "sess_1", "https://mote.example.com/")).toBe(
      `wss://mote.example.com/api/sessions/sess_1/video?${ident()}`
    )
    expect(logsWsUrl(LOCALHOST_HOST, "sess_1", "http://127.0.0.1:6080/")).toBe(
      "ws://127.0.0.1:6080/api/sessions/sess_1/logs"
    )
    expect(logsWsUrl(LOCALHOST_HOST, "sess_1", "https://mote.example.com/")).toBe(
      "wss://mote.example.com/api/sessions/sess_1/logs"
    )
  })

  it("prefixes remote hosts and attaches bearer tokens", () => {
    expect(apiUrl(remote, "/api/sessions")).toBe("https://sim.example.com/api/sessions")
    expect(apiUrl(remote, "api/health")).toBe("https://sim.example.com/api/health")
    expect(authHeaders(remote)).toEqual({ Authorization: "Bearer secret-token" })
    expect(mediaUrl(remote, "/api/sessions/s1/stream")).toBe(
      "https://sim.example.com/api/sessions/s1/stream?token=secret-token"
    )
    expect(mediaUrl(remote, "/api/artifacts/shot.png")).toBe(
      "https://sim.example.com/api/artifacts/shot.png?token=secret-token"
    )
    expect(wsUrl(remote, "http://localhost/")).toBe("wss://sim.example.com/api/ws?token=secret-token")
    expect(wsUrl({ ...remote, url: "http://sim.example.com:6080" }, "http://localhost/")).toBe(
      "ws://sim.example.com:6080/api/ws?token=secret-token"
    )
    expect(videoWsUrl(remote, "sess_42", "http://localhost/")).toBe(
      `wss://sim.example.com/api/sessions/sess_42/video?token=secret-token&${ident()}`
    )
    expect(logsWsUrl(remote, "sess_42", "http://localhost/")).toBe(
      "wss://sim.example.com/api/sessions/sess_42/logs?token=secret-token"
    )
  })

  it("adds ?thumb=1 to artifact preview URLs without touching full-resolution media URLs", () => {
    const open = { name: "lan", url: "http://192.168.1.20:6080", token: "" }
    expect(artifactThumbnailUrl(LOCALHOST_HOST, "/api/artifacts/shot.png")).toBe("/api/artifacts/shot.png?thumb=1")
    expect(artifactThumbnailUrl(open, "/api/artifacts/shot.png")).toBe(
      "http://192.168.1.20:6080/api/artifacts/shot.png?thumb=1"
    )
    expect(artifactThumbnailUrl(remote, "/api/artifacts/shot.png")).toBe(
      "https://sim.example.com/api/artifacts/shot.png?token=secret-token&thumb=1"
    )
    expect(artifactThumbnailUrl(remote, "/api/artifacts/shot.png?v=2#preview")).toBe(
      "https://sim.example.com/api/artifacts/shot.png?v=2&token=secret-token&thumb=1#preview"
    )
    expect(mediaUrl(remote, "/api/artifacts/shot.png")).toBe(
      "https://sim.example.com/api/artifacts/shot.png?token=secret-token"
    )
  })

  it("omits tokens when a host has none", () => {
    const open = { name: "lan", url: "http://192.168.1.20:6080", token: "" }
    expect(apiUrl(open, "/api/health")).toBe("http://192.168.1.20:6080/api/health")
    expect(mediaUrl(open, "/api/artifacts/shot.png")).toBe("http://192.168.1.20:6080/api/artifacts/shot.png")
    expect(authHeaders(open)).toEqual({})
    expect(wsUrl(open, "http://localhost/")).toBe("ws://192.168.1.20:6080/api/ws")
  })
})
