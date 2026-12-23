/**
 * All of the viewer's I/O goes through `SimApi`. Queries and Commands capture
 * it, so no component names HTTP or WebSockets.
 *
 * `SimApi.layer` talks to the selected mote host over `/api/*` and `/api/ws`,
 * defaulting to the same origin and optionally prefixing a remote host from
 * `localStorage` with a bearer token. When the daemon can't be reached,
 * `host` reports `health: null` and the UI renders onboarding instead of
 * failing. Tests provide their own in-memory implementation.
 */
import { Cause, Clock, Context, Effect, Layer, PubSub, Queue, Schedule, Schema, Stream } from "effect"
import { HttpClient, HttpClientRequest, HttpClientResponse } from "effect/http"
import { HtmlFiles } from "effect/ui/html"
import {
  ActivityEntry,
  ApiError,
  DeleteRecordingVideoResult,
  DeviceOverridesPatch,
  DeviceOverridesResponse,
  DeviceSettingsResponse,
  DeviceTemplate,
  DisplayInfoResponse,
  type DeviceInput,
  HostConfig,
  type HostConfigPatch,
  HostHealth,
  type HostConnection,
  type HostEvent,
  type HostInfo,
  type HostRecoverOptions,
  HostRecoverResult,
  HostRestartResult,
  InstallAppResult,
  PruneVideosResult,
  RecordingDetail,
  type RecordingMeta,
  RecordingsList,
  RecordingStorageStats,
  RotateResponse,
  Screenshot,
  Session,
  SessionApp,
  SessionLogs,
  ShakeResponse,
  type StartSessionRequest,
  StatusBarOverride,
  StatusBarResponse,
  VitalsSample
} from "../domain.ts"
import { apiUrl, getActiveHost, wsUrl } from "./host.ts"
import { getClientId, getClientLabel } from "./clientIdentity.ts"
import { applyPairingHash } from "./pairing.ts"

export interface SimApiShape {
  readonly host: Effect.Effect<HostInfo>
  readonly devices: Effect.Effect<ReadonlyArray<DeviceTemplate>, ApiError>
  readonly sessions: Effect.Effect<ReadonlyArray<Session>, ApiError>
  readonly config: Effect.Effect<HostConfig, ApiError>
  readonly recordings: Effect.Effect<ReadonlyArray<RecordingMeta>, ApiError>
  readonly recordingStorage: Effect.Effect<RecordingStorageStats | null, ApiError>
  recording(id: string): Effect.Effect<RecordingDetail, ApiError>
  deleteRecording(id: string): Effect.Effect<void, ApiError>
  deleteRecordingVideo(id: string): Effect.Effect<DeleteRecordingVideoResult, ApiError>
  retryRecordingUpload(id: string): Effect.Effect<void, ApiError>
  pruneVideos(olderThanDays: number): Effect.Effect<PruneVideosResult, ApiError>
  session(id: string): Effect.Effect<Session, ApiError>
  activity(id: string): Effect.Effect<ReadonlyArray<ActivityEntry>, ApiError>
  screenshots(id: string): Effect.Effect<ReadonlyArray<Screenshot>, ApiError>
  /** Installed user apps with versions and the EAS build each came from (`[]` on older hosts). */
  apps(id: string): Effect.Effect<ReadonlyArray<SessionApp>, ApiError>
  /** Recent CPU/memory samples of the session's simulator (`[]` on older hosts). */
  vitals(id: string): Effect.Effect<ReadonlyArray<VitalsSample>, ApiError>
  logs(id: string, lines?: number): Effect.Effect<SessionLogs, ApiError>
  start(request: StartSessionRequest): Effect.Effect<Session, ApiError>
  stop(id: string): Effect.Effect<Session, ApiError>
  renameSession(id: string, name: string): Effect.Effect<Session, ApiError>
  setSessionPersist(id: string, persist: boolean): Effect.Effect<Session, ApiError>
  updateConfig(patch: HostConfigPatch | number): Effect.Effect<HostConfig, ApiError>
  recoverHost(options?: HostRecoverOptions): Effect.Effect<HostRecoverResult, ApiError>
  restartHost(): Effect.Effect<HostRestartResult, ApiError>
  input(id: string, input: DeviceInput): Effect.Effect<void, ApiError>
  screenshot(id: string): Effect.Effect<Screenshot, ApiError>
  deviceSettings(id: string): Effect.Effect<DeviceSettingsResponse, ApiError>
  applyDeviceOverrides(id: string, patch: DeviceOverridesPatch): Effect.Effect<DeviceOverridesResponse, ApiError>
  rotate(id: string, target?: string): Effect.Effect<RotateResponse, ApiError>
  shake(id: string): Effect.Effect<ShakeResponse, ApiError>
  statusBarOverride(id: string, body: StatusBarOverride): Effect.Effect<StatusBarResponse, ApiError>
  clearStatusBar(id: string): Effect.Effect<StatusBarResponse, ApiError>
  displayInfo(id: string): Effect.Effect<DisplayInfoResponse, ApiError>
  installAppUrl(id: string, url: string, launch?: boolean): Effect.Effect<InstallAppResult, ApiError>
  installAppFile(id: string, file: File, launch?: boolean): Effect.Effect<InstallAppResult, ApiError>
  /** Points the API at another host connection, reconnecting `/api/ws` when the endpoint changes. */
  setHost(host: HostConnection | null): Effect.Effect<void>
  /** Every frame the host pushes. Never fails: the socket reconnects on its own. */
  readonly events: Stream.Stream<HostEvent>
}

export class SimApi extends Context.Service<SimApi, SimApiShape>()("mote/SimApi") {
  /**
   * The daemon over HTTP. Needs an `HttpClient` (the entry module provides
   * `FetchHttpClient`). One shared `/api/ws` connection feeds every stream
   * query for as long as the app is mounted; `setHost` swaps it in place
   * without reloading the page.
   */
  static readonly layer = Layer.effect(
    SimApi,
    Effect.gen(function*() {
      const http = yield* HttpClient.HttpClient
      const initialHost = applyPairingHash() ?? getActiveHost()
      let currentHost: HostConnection | null = initialHost
      const hub = yield* PubSub.unbounded<HostEvent>()
      const hostChanges = yield* Queue.unbounded<HostConnection | null>()
      yield* Stream.concat(Stream.make(initialHost), Stream.fromQueue(hostChanges)).pipe(
        Stream.switchMap((host) => host === null ? Stream.empty : hostEvents(host)),
        Stream.runForEach((event) => PubSub.publish(hub, event)),
        Effect.forkScoped
      )
      const setHost = (nextHost: HostConnection | null): Effect.Effect<void> =>
        Effect.gen(function*() {
          const previous = currentHost
          currentHost = nextHost
          const endpointChanged = previous === null
            ? nextHost !== null
            : nextHost === null || previous.url !== nextHost.url || previous.token !== nextHost.token
          if (endpointChanged) yield* Queue.offer(hostChanges, nextHost)
        })
      return makeHttpApi(http, Stream.fromPubSub(hub), () => currentHost, setHost)
    })
  )
}

const unconnectedError = (): ApiError =>
  new ApiError({ reason: "No host connected. Add or choose a host to connect the viewer." })

const statusFromError = (error: unknown): number | undefined => {
  if (typeof error !== "object" || error === null) return undefined
  const response = (error as { readonly response?: { readonly status?: unknown } }).response
  if (typeof response?.status === "number") return response.status
  const reason = (error as { readonly reason?: unknown }).reason
  if (typeof reason === "object" && reason !== null) {
    const nested = (reason as { readonly response?: { readonly status?: unknown } }).response
    if (typeof nested?.status === "number") return nested.status
  }
  return undefined
}

const toApiError = (error: unknown): ApiError => {
  const status = statusFromError(error)
  const reason = typeof error === "object" && error !== null &&
      "message" in error && typeof (error as { readonly message?: unknown }).message === "string"
    ? (error as { readonly message: string }).message
    : String(error)
  return new ApiError({ reason, ...(status === undefined ? {} : { status }) })
}

export const makeHttpApi = (
  http: HttpClient.HttpClient,
  events: Stream.Stream<HostEvent>,
  getHost: () => HostConnection | null,
  setHost: (host: HostConnection | null) => Effect.Effect<void>
): SimApiShape => {
  const clientFor = (host: HostConnection) => {
    const base = http.pipe(
      HttpClient.mapRequest((request) => {
        let next = HttpClientRequest.updateUrl(request, (url) => apiUrl(host, url))
        if (host.token !== "") next = HttpClientRequest.bearerToken(next, host.token)
        return next
      }),
      // CORS allows Authorization + Content-Type only; keep tracing headers off
      // browser requests so remote hosts don't reject the preflight.
      HttpClient.transformResponse((effect) =>
        Effect.provideService(effect, HttpClient.TracerPropagationEnabled, false)
      )
    )
    return { base, client: base.pipe(HttpClient.filterStatusOk), host }
  }
  const seg = (id: string) => encodeURIComponent(id)

  const withHost = <A, E, R>(
    run: (clients: {
      readonly base: HttpClient.HttpClient
      readonly client: HttpClient.HttpClient
      readonly host: HostConnection
    }) => Effect.Effect<A, E, R>
  ): Effect.Effect<A, E | ApiError, R> =>
    Effect.suspend((): Effect.Effect<A, E | ApiError, R> => {
      const host = getHost()
      if (host === null) return Effect.fail(unconnectedError())
      return run(clientFor(host))
    })

  const getJson = <S extends Schema.Top>(path: string, schema: S) =>
    withHost(({ base }) =>
      base.get(path).pipe(
        Effect.flatMap((response): Effect.Effect<S["Type"], ApiError, S["DecodingServices"]> => {
          if (response.status === 404) {
            return Effect.fail(new ApiError({ reason: `Not found: ${path}`, status: 404 }))
          }
          if (response.status === 401 || response.status === 403) {
            return Effect.fail(new ApiError({ reason: `Unauthorized: ${path}`, status: response.status }))
          }
          return HttpClientResponse.filterStatusOk(response).pipe(
            Effect.flatMap(HttpClientResponse.schemaBodyJson(schema)),
            Effect.mapError(toApiError)
          )
        }),
        Effect.mapError((error) => error instanceof ApiError ? error : toApiError(error))
      )
    )

  const postJson = <S extends Schema.Top>(path: string, body: unknown, schema: S) =>
    withHost(({ client }) =>
      HttpClientRequest.post(path).pipe(
        HttpClientRequest.bodyJsonUnsafe(body),
        client.execute,
        Effect.flatMap(HttpClientResponse.schemaBodyJson(schema)),
        Effect.mapError(toApiError)
      )
    )

  const patchJson = <S extends Schema.Top>(path: string, body: unknown, schema: S) =>
    withHost(({ client }) =>
      HttpClientRequest.patch(path).pipe(
        HttpClientRequest.bodyJsonUnsafe(body),
        client.execute,
        Effect.flatMap(HttpClientResponse.schemaBodyJson(schema)),
        Effect.mapError(toApiError)
      )
    )

  const ActivityResponse = Schema.Struct({ activity: Schema.Array(ActivityEntry) })

  // Optional endpoints: a daemon without them shows an empty list.
  const optionalList = <S extends Schema.Top>(path: string, schema: S) =>
    withHost(({ base }) =>
      base.get(path).pipe(
        Effect.flatMap((response) =>
          response.status === 404
            ? Effect.succeed([] as ReadonlyArray<S["Type"]>)
            : HttpClientResponse.filterStatusOk(response).pipe(
              Effect.flatMap(HttpClientResponse.schemaBodyJson(Schema.Array(schema)))
            )
        ),
        Effect.mapError(toApiError)
      )
    )

  return {
    host: Effect.suspend((): Effect.Effect<HostInfo> => {
      const host = getHost()
      if (host === null) {
        return Clock.currentTimeMillis.pipe(Effect.map((now) => ({ health: null, checkedAt: now })))
      }
      const { client } = clientFor(host)
      return Effect.gen(function*() {
        const health = yield* client.get("/api/health").pipe(
          Effect.flatMap(HttpClientResponse.schemaBodyJson(HostHealth)),
          Effect.mapError(toApiError),
          Effect.timeout("3 seconds"),
          Effect.orElseSucceed(() => null)
        )
        return { health, checkedAt: yield* Clock.currentTimeMillis, connection: host }
      })
    }),
    devices: getJson("/api/devices", Schema.Array(DeviceTemplate)),
    sessions: getJson("/api/sessions", Schema.Array(Session)),
    config: getJson("/api/config", HostConfig),
    recordings: withHost(({ base }) =>
      base.get("/api/recordings").pipe(
        Effect.flatMap((response) =>
          response.status === 404 || response.status === 501
            ? Effect.succeed([] as ReadonlyArray<RecordingMeta>)
            : HttpClientResponse.filterStatusOk(response).pipe(
              Effect.flatMap(HttpClientResponse.schemaBodyJson(RecordingsList)),
              Effect.map((payload) => payload.recordings)
            )
        ),
        Effect.mapError(toApiError)
      )
    ),
    recordingStorage: withHost(({ base }) =>
      base.get("/api/recordings/storage").pipe(
        Effect.flatMap(HttpClientResponse.filterStatusOk),
        Effect.flatMap(HttpClientResponse.schemaBodyJson(RecordingStorageStats)),
        Effect.mapError(toApiError)
      )
    ),
    recording: (id) => getJson(`/api/recordings/${seg(id)}`, RecordingDetail),
    deleteRecording: (id) =>
      withHost(({ client }) =>
        HttpClientRequest.delete(`/api/recordings/${seg(id)}`).pipe(
          client.execute,
          Effect.asVoid,
          Effect.mapError(toApiError)
        )
      ),
    deleteRecordingVideo: (id) =>
      withHost(({ client }) =>
        HttpClientRequest.delete(`/api/recordings/${seg(id)}/video`).pipe(
          client.execute,
          Effect.flatMap(HttpClientResponse.schemaBodyJson(DeleteRecordingVideoResult)),
          Effect.mapError(toApiError)
        )
      ),
    retryRecordingUpload: (id) =>
      withHost(({ client }) =>
        HttpClientRequest.post(`/api/recordings/${seg(id)}/upload`).pipe(
          client.execute,
          Effect.flatMap(HttpClientResponse.filterStatusOk),
          Effect.asVoid,
          Effect.mapError(toApiError)
        )
      ),
    pruneVideos: (olderThanDays) =>
      postJson("/api/recordings/prune-videos", { olderThanDays }, PruneVideosResult),
    session: (id) => getJson(`/api/sessions/${seg(id)}`, Session),
    activity: (id) =>
      withHost(({ base }) =>
        base.get(`/api/sessions/${seg(id)}/activity`).pipe(
          Effect.flatMap((response) =>
            response.status === 404
              ? Effect.succeed([] as ReadonlyArray<ActivityEntry>)
              : HttpClientResponse.filterStatusOk(response).pipe(
                Effect.flatMap(HttpClientResponse.schemaBodyJson(ActivityResponse)),
                Effect.map((payload) => payload.activity)
              )
          ),
          Effect.mapError(toApiError)
        )
      ),
    screenshots: (id) => optionalList(`/api/sessions/${seg(id)}/screenshots`, Screenshot),
    vitals: (id) =>
      withHost(({ base }) =>
        base.get(`/api/sessions/${seg(id)}/vitals`).pipe(
          Effect.flatMap((response) =>
            response.status === 404
              ? Effect.succeed({ samples: [] as ReadonlyArray<VitalsSample> })
              : HttpClientResponse.filterStatusOk(response).pipe(
                Effect.flatMap(HttpClientResponse.schemaBodyJson(Schema.Struct({ samples: Schema.Array(VitalsSample) })))
              )
          ),
          Effect.map((payload) => payload.samples),
          Effect.mapError(toApiError)
        )
      ),
    apps: (id) =>
      withHost(({ base }) =>
        base.get(`/api/sessions/${seg(id)}/apps`).pipe(
          Effect.flatMap((response) =>
            response.status === 404
              ? Effect.succeed({ apps: [] as ReadonlyArray<SessionApp> })
              : HttpClientResponse.filterStatusOk(response).pipe(
                Effect.flatMap(HttpClientResponse.schemaBodyJson(Schema.Struct({ apps: Schema.Array(SessionApp) })))
              )
          ),
          Effect.map((payload) => payload.apps),
          Effect.mapError(toApiError)
        )
      ),
    logs: (id, lines = 200) => {
      const bounded = Math.min(500, Math.max(1, Math.floor(Number.isFinite(lines) ? lines : 200)))
      return withHost(({ base }) =>
        base.get(`/api/sessions/${seg(id)}/logs?lines=${bounded}`).pipe(
          Effect.flatMap((response) => {
            if (response.status === 404 || response.status === 501) {
              return Effect.fail(new ApiError({ reason: "LOGS_UNAVAILABLE" }))
            }
            return HttpClientResponse.filterStatusOk(response).pipe(
              Effect.flatMap(HttpClientResponse.schemaBodyJson(SessionLogs)),
              Effect.mapError(toApiError)
            )
          }),
          Effect.catch((error) => Effect.fail(error instanceof ApiError ? error : toApiError(error)))
        )
      )
    },
    start: (request) => postJson("/api/sessions", request, Session),
    stop: (id) => postJson(`/api/sessions/${seg(id)}/stop`, {}, Session),
    renameSession: (id, name) => patchJson(`/api/sessions/${seg(id)}`, { name }, Session),
    setSessionPersist: (id, persist) => patchJson(`/api/sessions/${seg(id)}`, { persist }, Session),
    updateConfig: (patch) =>
      patchJson("/api/config", typeof patch === "number" ? { maxSessions: patch } : patch, HostConfig),
    recoverHost: (options = {}) =>
      postJson("/api/host/recover", options, HostRecoverResult),
    restartHost: () =>
      postJson("/api/host/restart", {}, HostRestartResult),
    input: (id, input) =>
      withHost(({ client }) =>
        HttpClientRequest.post(`/api/sessions/${seg(id)}/input`).pipe(
          // The viewer is a human: tag the input so it isn't recorded as an agent action.
          HttpClientRequest.bodyJsonUnsafe({
            ...input,
            actor: "human",
            clientId: getClientId(),
            clientLabel: getClientLabel()
          }),
          client.execute,
          Effect.asVoid,
          Effect.mapError(toApiError)
        )
      ),
    screenshot: (id) => postJson(`/api/sessions/${seg(id)}/screenshot`, {}, Screenshot),
    deviceSettings: (id) => getJson(`/api/sessions/${seg(id)}/device`, DeviceSettingsResponse),
    applyDeviceOverrides: (id, patch) => postJson(`/api/sessions/${seg(id)}/device`, patch, DeviceOverridesResponse),
    rotate: (id, target) => {
      const trimmed = target?.trim() ?? ""
      const body = trimmed === ""
        ? {}
        : trimmed === "left" || trimmed === "right"
        ? { direction: trimmed }
        : { orientation: trimmed }
      return postJson(`/api/sessions/${seg(id)}/rotate`, body, RotateResponse)
    },
    shake: (id) => postJson(`/api/sessions/${seg(id)}/shake`, {}, ShakeResponse),
    statusBarOverride: (id, body) =>
      postJson(`/api/sessions/${seg(id)}/status-bar`, { action: "override", ...body }, StatusBarResponse),
    clearStatusBar: (id) =>
      withHost(({ client }) =>
        HttpClientRequest.delete(`/api/sessions/${seg(id)}/status-bar`).pipe(
          client.execute,
          Effect.flatMap(HttpClientResponse.schemaBodyJson(StatusBarResponse)),
          Effect.mapError(toApiError)
        )
      ),
    displayInfo: (id) => getJson(`/api/sessions/${seg(id)}/display-info`, DisplayInfoResponse),
    installAppUrl: (id, url, launch = true) =>
      withHost(({ base }) =>
        HttpClientRequest.post(`/api/sessions/${seg(id)}/install`).pipe(
          HttpClientRequest.bodyJsonUnsafe({ url, launch }),
          base.execute,
          Effect.mapError(toApiError),
          Effect.flatMap((response) => {
            if (response.status >= 200 && response.status < 300) {
              return HttpClientResponse.schemaBodyJson(InstallAppResult)(response).pipe(
                Effect.mapError(toApiError)
              )
            }
            return response.json.pipe(
              Effect.orElseSucceed(() => null),
              Effect.flatMap((body) => {
                const message =
                  body && typeof body === "object" && "error" in body && typeof (body as { error?: unknown }).error === "string"
                    ? (body as { error: string }).error
                    : `Install failed (HTTP ${response.status})`
                return Effect.fail(new ApiError({ reason: message }))
              })
            )
          })
        )
      ),
    installAppFile: (id, file, launch = true) =>
      withHost(({ base }) =>
        HtmlFiles.readAsBytes(file).pipe(
          Effect.mapError(() => new ApiError({ reason: `Could not read ${file.name}` })),
          Effect.flatMap((bytes) => {
            const query = launch ? "?launch=true" : ""
            return HttpClientRequest.post(`/api/sessions/${seg(id)}/install${query}`).pipe(
              HttpClientRequest.setHeader("X-Filename", file.name),
              HttpClientRequest.bodyUint8Array(bytes, "application/octet-stream"),
              base.execute,
              Effect.mapError(toApiError),
              Effect.flatMap((response) => {
                if (response.status >= 200 && response.status < 300) {
                  return HttpClientResponse.schemaBodyJson(InstallAppResult)(response).pipe(
                    Effect.mapError(toApiError)
                  )
                }
                return response.json.pipe(
                  Effect.orElseSucceed(() => null),
                  Effect.flatMap((body) => {
                    const message =
                      body && typeof body === "object" && "error" in body && typeof (body as { error?: unknown }).error === "string"
                        ? (body as { error: string }).error
                        : `Install failed (HTTP ${response.status})`
                    return Effect.fail(new ApiError({ reason: message }))
                  })
                )
              })
            )
          })
        )
      ),
    setHost,
    events
  }
}

const decodeEvent = (raw: unknown): HostEvent | undefined => {
  if (typeof raw !== "object" || raw === null || !("type" in raw)) return undefined
  const frame = raw as Record<string, unknown>
  switch (frame.type) {
    case "session.updated": {
      const session = Schema.decodeUnknownOption(Session)(frame.session)
      return session._tag === "Some" ? { type: "session.updated", session: session.value } : undefined
    }
    case "session.removed":
      return typeof frame.id === "string" ? { type: "session.removed", id: frame.id } : undefined
    case "activity": {
      const entry = Schema.decodeUnknownOption(ActivityEntry)(frame.entry)
      return entry._tag === "Some" ? { type: "activity", entry: entry.value } : undefined
    }
    case "screenshot": {
      const shot = Schema.decodeUnknownOption(Screenshot)(frame.screenshot)
      return shot._tag === "Some" ? { type: "screenshot", screenshot: shot.value } : undefined
    }
    case "devices.changed":
      return { type: "devices.changed" }
    default:
      return undefined
  }
}

class SocketClosed extends Schema.TaggedError<SocketClosed>()("SocketClosed", {}) {}

/** `/api/ws` as a Stream that reconnects with backoff and never fails. */
const hostEvents = (host: HostConnection): Stream.Stream<HostEvent> =>
  Stream.callback<HostEvent, SocketClosed>((queue) =>
    Effect.acquireRelease(
      Effect.sync(() => {
        const socket = new WebSocket(wsUrl(host))
        socket.addEventListener("message", (message) => {
          try {
            const event = decodeEvent(JSON.parse(String(message.data)))
            if (event !== undefined) Queue.offerUnsafe(queue, event)
          } catch {
            // Ignore frames that aren't JSON.
          }
        })
        socket.addEventListener("close", () => {
          Queue.failCauseUnsafe(queue, Cause.fail(new SocketClosed()))
        })
        return socket
      }),
      (socket) => Effect.sync(() => socket.close())
    )
  ).pipe(
    // Back off from 1 second up to 15, and never give up.
    Stream.retry(Schedule.min([Schedule.exponential("1 second"), Schedule.spaced("15 seconds")])),
    Stream.orDie
  )
