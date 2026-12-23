import { assert, choice, expect, host, test, type Choice } from "@anomaly/tear/mbt"
import {
  ACTIVE_HOST_STORAGE_KEY,
  HOSTS_STORAGE_KEY,
  getActiveHost,
  listRemoteHosts,
  removeRemoteHost,
  renameRemoteHost,
  saveRemoteHost,
  setActiveHost
} from "./host.ts"
import { applyPairingHash, pairingLinkForHost } from "./pairing.ts"
import type { HostConnection } from "../domain.ts"

const canonicalOrigin = (raw: string): string => {
  try {
    const trimmed = raw.trim().replace(/\/+$/, "")
    const withScheme = /^[a-z][a-z0-9+.-]*:\/\//i.test(trimmed) ? trimmed : `https://${trimmed}`
    return new URL(withScheme).origin
  } catch {
    return raw.trim().toLowerCase().replace(/\/+$/, "")
  }
}

class MemoryStorage implements Storage {
  private map = new Map<string, string>()
  get length() {
    return this.map.size
  }
  clear() {
    this.map.clear()
  }
  getItem(key: string) {
    return this.map.get(key) ?? null
  }
  key(index: number) {
    return [...this.map.keys()][index] ?? null
  }
  removeItem(key: string) {
    this.map.delete(key)
  }
  setItem(key: string, value: string) {
    this.map.set(key, value)
  }
}

interface Env {
  store: MemoryStorage
  lastReplacedUrl: string | null
  lastActiveBeforeRemove: string | null
  removedActiveUrl: string | null
}

type Act =
  | { op: "save"; url: string; name: string; token: string }
  | { op: "remove"; url: string }
  | { op: "rename"; url: string; name: string }
  | { op: "setActive"; url: string | null }
  | { op: "pair"; url: string; name: string; token: string }

interface Snap {
  hosts: HostConnection[]
  active: HostConnection | null
  rawActiveKey: string | null
  rawHostsKey: string | null
  lastReplacedUrl: string | null
}

const URLS = [
  "https://sim.example.com",
  "https://SIM.EXAMPLE.COM",
  "https://sim.example.com:443",
  "https://other.example.com/",
  "http://localhost:6080",
  "http://localhost:6080/"
]

const hostRegistry = host<Env, Act, HostConnection | null, Snap>({
  open: () => {
    const store = new MemoryStorage()
    ;(globalThis as { localStorage?: Storage }).localStorage = store
    return {
      store,
      lastReplacedUrl: null,
      lastActiveBeforeRemove: null,
      removedActiveUrl: null
    }
  },
  act(env, a) {
    env.lastReplacedUrl = null
    switch (a.op) {
      case "save":
        saveRemoteHost({ name: a.name, url: a.url, token: a.token })
        return getActiveHost()
      case "remove":
        removeRemoteHost(a.url)
        return getActiveHost()
      case "rename":
        renameRemoteHost(a.url, a.name)
        return getActiveHost()
      case "setActive": {
        if (a.url === null) {
          setActiveHost(null)
        } else {
          setActiveHost({ name: "", url: a.url, token: "" })
        }
        return getActiveHost()
      }
      case "pair": {
        const link = pairingLinkForHost(
          { name: a.name, url: a.url, token: a.token },
          "https://mote.now"
        )
        const parsed = new URL(link)
        return applyPairingHash({
          location: {
            hash: parsed.hash,
            pathname: parsed.pathname,
            search: parsed.search
          },
          history: {
            replaceState: (_data, _unused, url) => {
              env.lastReplacedUrl = url === null || url === undefined ? null : String(url)
            }
          }
        })
      }
    }
  },
  observe: (env) => ({
    hosts: listRemoteHosts(),
    active: getActiveHost(),
    rawActiveKey: env.store.getItem(ACTIVE_HOST_STORAGE_KEY),
    rawHostsKey: env.store.getItem(HOSTS_STORAGE_KEY),
    lastReplacedUrl: env.lastReplacedUrl
  })
})

export default test<Act, {}, { registry: typeof hostRegistry }>({
  id: "host-pairing",
  maxSteps: 12,
  hosts: { registry: hostRegistry },
  state: () => ({}),
  choices(): Choice<Act>[] {
    const out: Choice<Act>[] = []
    for (const url of URLS) {
      out.push(choice({ op: "save", url, name: "Host", token: "tok" }, 2))
      out.push(choice({ op: "remove", url }))
      out.push(choice({ op: "rename", url, name: "Renamed" }))
      out.push(choice({ op: "setActive", url }))
      out.push(choice({ op: "pair", url, name: "Paired", token: "ptok" }))
    }
    out.push(choice({ op: "setActive", url: null }))
    return out
  },
  act(w, a) {
    w.hosts.registry.send(a)
  },
  check(w) {
    const snap = w.snapshots.registry
    // 1. No duplicate canonical origins in saved remote hosts.
    const seen = new Set<string>()
    for (const h of snap.hosts) {
      const origin = canonicalOrigin(h.url)
      assert(
        !seen.has(origin),
        "no-duplicate-canonical-hosts",
        `duplicate canonical origin ${origin} in ${JSON.stringify(snap.hosts.map((x) => x.url))}`
      )
      seen.add(origin)
    }

    // 2. If a stored active host key is set, it must still exist in the saved hosts list.
    if (snap.rawActiveKey !== null && snap.rawActiveKey !== "") {
      const activeOrigin = canonicalOrigin(snap.rawActiveKey)
      const exists = snap.hosts.some((h) => canonicalOrigin(h.url) === activeOrigin)
      assert(
        exists,
        "no-dangling-active-host-key",
        `rawActiveKey=${snap.rawActiveKey} not in hosts=${JSON.stringify(snap.hosts.map((x) => x.url))}`
      )
    }

    // 3. Pairing must strip #pair= from the replaced URL.
    if (snap.lastReplacedUrl !== null) {
      expect(snap.lastReplacedUrl.includes("#pair="), "pairing-strips-hash").toEqual(false)
    }
  }
})
