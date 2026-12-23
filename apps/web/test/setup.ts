// Keep happy-dom tests offline: the app checks /version.json on boot, and an
// unstubbed relative fetch would try to connect to localhost.
if (typeof window !== "undefined" && typeof globalThis.fetch === "function") {
  globalThis.fetch = (async () => ({
    ok: false,
    status: 404,
    json: async () => null
  }) as Response)
}
