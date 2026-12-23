/**
 * An in-memory `SimApi` for tests: seeded rows, real writes, and pushed
 * events over a PubSub, as the daemon's `/api/ws` would push them.
 */
import { Effect, Layer, PubSub, Stream } from "effect"
import { LOCALHOST_HOST } from "../src/api/host.ts"
import { SimApi } from "../src/api/SimApi.ts"
import {
  type ActivityEntry,
  ApiError,
  type DeviceInput,
  type DeviceOverridesPatch,
  type DeviceSettings,
  type DeviceTemplate,
  type HostConfig,
  type HostConnection,
  type HostEvent,
  type HostHealth,
  type HostRecoverOptions,
  type HostRecoverResult,
  type HostRestartResult,
  type InstallAppResult,
  type RecordingDetail,
  type RecordingMarker,
  type RecordingMeta,
  type RecordingStorageConfig,
  type RecordingStorageStats,
  type RotateResponse,
  type Screenshot,
  type SessionApp,
  type ShakeResponse,
  type StatusBarOverride,
  type StatusBarResponse,
  type VitalsSample,
  type Session
} from "../src/domain.ts"

export const T0 = Date.UTC(2026, 11, 17, 14, 0, 0)

export const health: HostHealth = {
  host: "test-host",
  status: "online",
  version: "0.1.0",
  apiVersion: 1,
  capabilities: {
    videoWs: true,
    wsInput: true,
    logs: true,
    logsWs: true,
    install: true,
    config: true,
    renameSession: true,
    persistSessions: true,
    recordings: true,
    snapshot: true,
    wsRpc: true,
    deviceOverrides: true,
    deviceControl: true
  },
  activeSessions: 2,
  maxSessions: 4
}

export const device = (overrides: Partial<DeviceTemplate> & Pick<DeviceTemplate, "id" | "platform" | "name">): DeviceTemplate => ({
  runtime: overrides.platform === "ios" ? "iOS 26.4" : "Android 16",
  resolution: "1080×2400",
  warm: 1,
  booting: 0,
  bootEtaSec: null,
  ...overrides
})

export const session = (overrides: Partial<Session> & Pick<Session, "id" | "name" | "platform" | "status">): Session => ({
  device: { templateId: "t", name: "Test Device", runtime: "iOS 26.4" },
  createdBy: "test-agent",
  startedAt: T0,
  endedAt: overrides.status === "stopped" ? T0 + 60_000 : null,
  lastActivityAt: T0,
  idleTimeoutSec: 1800,
  lastCommand: null,
  failedCommands: 0,
  artifacts: 0,
  ...overrides
})

export const recording = (
  overrides: Partial<RecordingMeta> & Pick<RecordingMeta, "id" | "name" | "platform">
): RecordingMeta => ({
  sessionId: overrides.sessionId ?? overrides.id,
  device: overrides.platform === "ios" ? "iPhone 17 Pro" : "Pixel 8 API 36",
  recordedAt: new Date(T0).toISOString(),
  durationSec: 84,
  expiresAt: new Date(T0 + 5 * 86_400_000).toISOString(),
  markerCount: 3,
  hasVideo: true,
  hasThumbnail: true,
  ...overrides
})

export const screenshot = (overrides: Partial<Screenshot> & Pick<Screenshot, "id" | "sessionId">): Screenshot => ({
  name: `${overrides.id}.png`,
  at: T0,
  width: 1206,
  height: 2622,
  ...overrides
})

export const activityEntry = (
  overrides: Partial<ActivityEntry> & Pick<ActivityEntry, "id" | "sessionId" | "kind" | "command">
): ActivityEntry => ({
  at: T0,
  detail: overrides.command,
  status: "ok",
  durationMs: 120,
  ...overrides
})

export const memorySimApi = (seed: {
  readonly sessions: ReadonlyArray<Session>
  readonly devices: ReadonlyArray<DeviceTemplate>
  readonly recordings?: ReadonlyArray<RecordingMeta>
  readonly recordingMarkers?: Readonly<Record<string, ReadonlyArray<RecordingMarker>>>
  readonly recordingStorage?: RecordingStorageStats | null
  readonly activity?: ReadonlyArray<ActivityEntry> | ((id: string) => ReadonlyArray<ActivityEntry>)
  readonly screenshots?: ReadonlyArray<Screenshot> | ((id: string) => ReadonlyArray<Screenshot>)
  readonly apps?: ReadonlyArray<SessionApp>
  readonly vitals?: ReadonlyArray<VitalsSample>
  readonly health?: HostHealth | null
  readonly config?: Omit<Partial<HostConfig>, "recordingStorage"> & {
    readonly recordingStorage?: Partial<RecordingStorageConfig>
  }
  readonly connection?: HostConnection | null
  readonly logs?: ReadonlyArray<string> | ((id: string, lines: number) => ReadonlyArray<string>)
  readonly deviceSettings?: DeviceSettings
  readonly displayInfo?: Record<string, unknown> | null
  readonly onInput?: (id: string, input: DeviceInput) => void
  readonly onDeviceOverride?: (id: string, patch: DeviceOverridesPatch) => void | ApiError
  readonly onRotate?: (id: string, target?: string) => RotateResponse | ApiError
  readonly onShake?: (id: string) => ShakeResponse | ApiError
  readonly onStatusBar?: (id: string, body: StatusBarOverride | "clear") => StatusBarResponse | ApiError
  readonly onInstallUrl?: (id: string, url: string, launch: boolean) => InstallAppResult | ApiError
  readonly onInstallFile?: (id: string, file: File, launch: boolean) => InstallAppResult | ApiError
  readonly onHost?: () => void
  readonly onSessions?: () => void
  readonly onSession?: (id: string) => void
  readonly onRecording?: (id: string) => void
  readonly onActivity?: (id: string) => void
  readonly onScreenshots?: (id: string) => void
  readonly onConfig?: (patch: unknown) => void
  readonly onRecoverHost?: (options: HostRecoverOptions) => HostRecoverResult | ApiError
  readonly onRestartHost?: () => HostRestartResult | ApiError
}) =>
  Layer.effect(
    SimApi,
    Effect.gen(function*() {
      const sessions = new Map(seed.sessions.map((s) => [s.id, s]))
      const recordings = new Map((seed.recordings ?? []).map((r) => [r.id, r]))
      const recordingMarkers = seed.recordingMarkers ?? {}
      const hub = yield* PubSub.unbounded<HostEvent>()
      const seedConfig = seed.config ?? {}
      let config: HostConfig = {
        maxSessions: 4,
        recordingRetentionDays: 7,
        videoRetentionDays: 0,
        recordByDefault: false,
        defaultIdleTimeoutSec: 1800,
        recordingResolution: "720p",
        recordingFps: 30,
        warmPoolSize: 0,
        ...seedConfig,
        recordingStorage: {
          type: "local",
          endpoint: "",
          region: "auto",
          bucket: "",
          prefix: "recordings/",
          accessKeyId: "",
          publicUrl: "",
          deleteLocalAfterUpload: false,
          localGracePeriodSec: 600,
          hasSecretAccessKey: false,
          ...(seedConfig.recordingStorage ?? {})
        }
      }
      let connection: HostConnection | null = seed.connection === undefined ? LOCALHOST_HOST : seed.connection
      let next = 0
      const find = (id: string) =>
        Effect.suspend(() => {
          seed.onSession?.(id)
          const found = sessions.get(id)
          return found === undefined
            ? Effect.fail(new ApiError({ reason: `No session ${id}`, status: 404 }))
            : Effect.succeed(found)
        })
      const put = (s: Session) =>
        Effect.as(PubSub.publish(hub, { type: "session.updated", session: s }), s).pipe(
          Effect.tap(() => Effect.sync(() => sessions.set(s.id, s)))
        )
      return SimApi.of({
        host: Effect.sync(() => {
          seed.onHost?.()
          return {
            health: seed.health === undefined ? health : seed.health,
            checkedAt: T0,
            ...(connection === null ? {} : { connection })
          }
        }),
        devices: Effect.succeed(seed.devices),
        sessions: Effect.sync(() => {
          seed.onSessions?.()
          return [...sessions.values()]
        }),
        config: Effect.sync(() => ({ ...config })),
        recordings: Effect.sync(() => [...recordings.values()]),
        recordingStorage: Effect.suspend(() => {
          if (seed.recordingStorage === null) return Effect.succeed(null)
          if (seed.recordingStorage !== undefined) return Effect.succeed(seed.recordingStorage)
          const list = [...recordings.values()]
          const videoCount = list.filter((r) => r.hasVideo).length
          return Effect.succeed({
            videoBytes: videoCount * 10 * 1024 * 1024,
            metadataBytes: list.length * 1024 * 1024,
            videoCount,
            totalCount: list.length
          })
        }),
        recording: (id) =>
          Effect.suspend(() => {
            seed.onRecording?.(id)
            const found = recordings.get(id)
            if (found === undefined) {
              return Effect.fail(new ApiError({ reason: `No recording ${id}`, status: 404 }))
            }
            const shots = typeof seed.screenshots === "function"
              ? seed.screenshots(id)
              : (seed.screenshots ?? []).filter((shot) =>
                shot.sessionId === id || shot.sessionId === found.sessionId || shot.sessionId === found.id
              )
            const detail: RecordingDetail = {
              recording: found,
              markers: [...(recordingMarkers[id] ?? [])],
              ...(seed.screenshots === undefined ? {} : { screenshots: [...shots] })
            }
            return Effect.succeed(detail)
          }),
        deleteRecording: (id) =>
          Effect.suspend(() => {
            if (!recordings.has(id)) return Effect.fail(new ApiError({ reason: `No recording ${id}`, status: 404 }))
            recordings.delete(id)
            return Effect.void
          }),
        deleteRecordingVideo: (id) =>
          Effect.suspend(() => {
            const found = recordings.get(id)
            if (found === undefined) return Effect.fail(new ApiError({ reason: `No recording ${id}`, status: 404 }))
            const freedBytes = found.hasVideo ? 10 * 1024 * 1024 : 0
            recordings.set(id, { ...found, hasVideo: false, videoDeletedAt: new Date(T0).toISOString() })
            return Effect.succeed({ ok: true, id, freedBytes })
          }),
        retryRecordingUpload: (id) =>
          Effect.suspend(() => {
            const found = recordings.get(id)
            if (found === undefined) return Effect.fail(new ApiError({ reason: `No recording ${id}`, status: 404 }))
            recordings.set(id, { ...found, storageState: "uploading" })
            return Effect.void
          }),
        pruneVideos: (_olderThanDays) =>
          Effect.sync(() => {
            let prunedCount = 0
            for (const [id, rec] of recordings.entries()) {
              if (rec.hasVideo) {
                recordings.set(id, { ...rec, hasVideo: false, videoDeletedAt: new Date(T0).toISOString() })
                prunedCount++
              }
            }
            return { ok: true, prunedCount, freedBytes: prunedCount * 10 * 1024 * 1024 }
          }),
        session: find,
        activity: (id) =>
          Effect.sync(() => {
            seed.onActivity?.(id)
            return typeof seed.activity === "function" ? seed.activity(id) : seed.activity ?? []
          }),
        apps: () => Effect.succeed(seed.apps ?? []),
        vitals: () => Effect.succeed(seed.vitals ?? []),
        screenshots: (id) =>
          Effect.sync(() => {
            seed.onScreenshots?.(id)
            return typeof seed.screenshots === "function" ? seed.screenshots(id) : seed.screenshots ?? []
          }),
        logs: (id, lines = 200) =>
          Effect.flatMap(find(id), () => {
            const source = typeof seed.logs === "function" ? seed.logs(id, lines) : seed.logs ?? []
            return Effect.succeed({ lines: source.slice(-lines), updatedAt: T0 })
          }),
        start: (request) =>
          Effect.suspend(() => {
            const template = seed.devices.find((d) => d.id === request.templateId)
            if (template === undefined) return Effect.fail(new ApiError({ reason: "Unknown template" }))
            const id = `new${++next}`
            return put(session({
              id,
              name: request.name ?? `session-${id}`,
              platform: request.platform,
              status: "running",
              idleTimeoutSec: request.idleTimeoutSec,
              ...(request.record ? { recording: true } : {}),
              ...(request.persist ? { persist: true } : {}),
              device: { templateId: template.id, name: template.name, runtime: template.runtime }
            }))
          }),
        stop: (id) => Effect.flatMap(find(id), (s) => put({ ...s, status: "stopped", endedAt: T0 + 120_000 })),
        renameSession: (id, name) => Effect.flatMap(find(id), (s) => put({ ...s, name: name.trim() })),
        setSessionPersist: (id, persist) => Effect.flatMap(find(id), (s) => put({ ...s, persist })),
        updateConfig: (patch) =>
          Effect.sync(() => {
            seed.onConfig?.(patch)
            const update = typeof patch === "number" ? { maxSessions: patch } : patch
            const next = { ...config }
            if (update.maxSessions !== undefined) {
              next.maxSessions = Math.min(16, Math.max(1, Math.round(update.maxSessions)))
            }
            if (update.recordingRetentionDays !== undefined) {
              next.recordingRetentionDays = Math.max(0, Math.round(update.recordingRetentionDays))
            }
            if (update.videoRetentionDays !== undefined) {
              next.videoRetentionDays = Math.max(0, Math.round(update.videoRetentionDays))
            }
            if (update.recordByDefault !== undefined) {
              next.recordByDefault = update.recordByDefault
            }
            if (update.defaultIdleTimeoutSec !== undefined) {
              next.defaultIdleTimeoutSec = Math.max(1, Math.round(update.defaultIdleTimeoutSec))
            }
            if (update.recordingResolution !== undefined) {
              next.recordingResolution = update.recordingResolution
            }
            if (update.recordingFps !== undefined) {
              next.recordingFps = update.recordingFps
            }
            if (update.warmPoolSize !== undefined) {
              next.warmPoolSize = Math.max(0, Math.round(update.warmPoolSize))
            }
            if (update.pinnedDevices !== undefined) {
              next.pinnedDevices = [...update.pinnedDevices]
            }
            if (update.deviceLabels !== undefined) {
              next.deviceLabels = { ...update.deviceLabels }
            }
            if (update.recordingStorage !== undefined) {
              const currentStorage = next.recordingStorage ?? {}
              const { secretAccessKey, ...rest } = update.recordingStorage
              const hasNewSecret = secretAccessKey !== undefined && secretAccessKey !== ""
              const mergedStorage: RecordingStorageConfig = {
                ...currentStorage,
                ...rest,
                hasSecretAccessKey: hasNewSecret || (currentStorage.hasSecretAccessKey ?? false)
              }
              next.recordingStorage = mergedStorage
            }
            config = next
            return {
              ...config,
              ...(config.recordingStorage === undefined ? {} : { recordingStorage: { ...config.recordingStorage } })
            }
          }),
        recoverHost: (options = {}) =>
          Effect.suspend(() => {
            const outcome = seed.onRecoverHost?.(options)
            if (outcome instanceof ApiError) return Effect.fail(outcome)
            return Effect.succeed(outcome ?? {
              ok: true,
              stoppedSessions: 0,
              reapedClones: 2,
              freedCacheBytes: 120 * 1024 * 1024,
              simServiceReset: false
            })
          }),
        restartHost: () =>
          Effect.suspend(() => {
            const outcome = seed.onRestartHost?.()
            if (outcome instanceof ApiError) return Effect.fail(outcome)
            return Effect.succeed(outcome ?? { ok: true, restarting: true })
          }),
        input: (id, input) =>
          Effect.flatMap(find(id), () =>
            Effect.sync(() => {
              seed.onInput?.(id, input)
            })
          ),
        screenshot: (id) =>
          Effect.map(find(id), (s) => ({ id: `${id}-shot`, sessionId: s.id, name: "00.png", at: T0, width: 1, height: 2 })),
        deviceSettings: (id) =>
          Effect.map(find(id), (s) => ({
            ok: true,
            sessionId: s.id,
            platform: s.platform,
            settings: seed.deviceSettings ?? { appearance: "light", textSize: "large", orientation: "portrait", liquidGlassOpacity: 0.5 }
          })),
        applyDeviceOverrides: (id, patch) =>
          Effect.flatMap(find(id), (s) => {
            const outcome = seed.onDeviceOverride?.(id, patch)
            if (outcome instanceof ApiError) return Effect.fail(outcome)
            return Effect.succeed({ ok: true, sessionId: s.id, platform: s.platform, overrides: Object.keys(patch) })
          }),
        rotate: (id, target) =>
          Effect.flatMap(find(id), (s) => {
            const outcome = seed.onRotate?.(id, target)
            if (outcome instanceof ApiError) return Effect.fail(outcome)
            return Effect.succeed(outcome ?? {
              ok: true,
              sessionId: s.id,
              platform: s.platform,
              orientation: target === "left" ? "landscapeLeft" : target === "right" ? "landscapeRight" : target ?? "landscapeRight"
            })
          }),
        shake: (id) =>
          Effect.flatMap(find(id), (s) => {
            const outcome = seed.onShake?.(id)
            if (outcome instanceof ApiError) return Effect.fail(outcome)
            return Effect.succeed(outcome ?? { ok: true, sessionId: s.id, platform: s.platform })
          }),
        statusBarOverride: (id, body) =>
          Effect.flatMap(find(id), (s) => {
            const outcome = seed.onStatusBar?.(id, body)
            if (outcome instanceof ApiError) return Effect.fail(outcome)
            return Effect.succeed(outcome ?? { ok: true, sessionId: s.id, action: "override", output: "" })
          }),
        clearStatusBar: (id) =>
          Effect.flatMap(find(id), (s) => {
            const outcome = seed.onStatusBar?.(id, "clear")
            if (outcome instanceof ApiError) return Effect.fail(outcome)
            return Effect.succeed(outcome ?? { ok: true, sessionId: s.id, action: "clear", output: "" })
          }),
        displayInfo: (id) =>
          Effect.map(find(id), (s) => ({
            ok: true,
            sessionId: s.id,
            platform: s.platform,
            displayInfo: seed.displayInfo ?? { width: 1206, height: 2622, scale: 3, refreshRate: 60, orientation: "portrait" }
          })),
        installAppUrl: (id, url, launch = true) =>
          Effect.flatMap(find(id), () => {
            const outcome = seed.onInstallUrl?.(id, url, launch)
            if (outcome instanceof ApiError) return Effect.fail(outcome)
            return Effect.succeed(outcome ?? { ok: true, bundleId: "com.example.app" })
          }),
        installAppFile: (id, file, launch = true) =>
          Effect.flatMap(find(id), () => {
            const outcome = seed.onInstallFile?.(id, file, launch)
            if (outcome instanceof ApiError) return Effect.fail(outcome)
            return Effect.succeed(outcome ?? { ok: true, bundleId: "com.example.uploaded" })
          }),
        setHost: (host) =>
          Effect.sync(() => {
            connection = host
          }),
        events: Stream.fromPubSub(hub)
      })
    })
  )
