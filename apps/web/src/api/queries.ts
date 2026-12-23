/**
 * Everything the viewer reads. Plain queries (`Query.Service`) for data that
 * changes rarely, stream queries (`Query.StreamService`) for sessions and
 * their activity, which follow the host's `/api/ws` pushes.
 */
import { Effect, Schedule, Schema, Stream } from "effect"
import { Query } from "effect/ui"
import {
  ActivityEntry,
  ApiError,
  DevicesTag,
  DeviceTemplate,
  HostConfig,
  type HostEvent,
  HostInfo,
  HostTag,
  RecordingDetail,
  RecordingMeta,
  RecordingStorageStats,
  RecordingsTag,
  Screenshot,
  ScreenshotsTag,
  Session,
  SessionApp,
  SessionsTag,
  VitalsSample
} from "../domain.ts"
import { SimApi } from "./SimApi.ts"

/** `/api/health`, polled so the header pill and onboarding follow the host. */
export class GetHost extends Query.Service<GetHost>()("mote/GetHost", {
  success: HostInfo,
  staleTime: "5 seconds",
  refetchInterval: "10 seconds",
  tags: [HostTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return () => api.host
  }))
}

/** `/api/config` — host settings such as max sessions, retention and idle timeout. */
export class GetHostConfig extends Query.Service<GetHostConfig>()("mote/GetHostConfig", {
  success: HostConfig,
  error: ApiError,
  staleTime: "5 seconds",
  tags: [HostTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return () => api.config
  }))
}

export class ListDevices extends Query.Service<ListDevices>()("mote/ListDevices", {
  success: Schema.Array(DeviceTemplate),
  error: ApiError,
  staleTime: "10 seconds",
  refetchInterval: "15 seconds",
  tags: [DevicesTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return () => api.devices
  }))
}

export const applySessionEvent = (
  sessions: ReadonlyArray<Session>,
  event: HostEvent
): ReadonlyArray<Session> => {
  switch (event.type) {
    case "session.updated": {
      const index = sessions.findIndex((s) => s.id === event.session.id)
      return index === -1
        ? [event.session, ...sessions]
        : sessions.map((s, i) => (i === index ? event.session : s))
    }
    case "session.removed":
      return sessions.filter((s) => s.id !== event.id)
    default:
      return sessions
  }
}

/**
 * Keep the last value on screen while the daemon is away (`waiting: true`),
 * and pick up again once it answers.
 */
const reconnect = <A>(stream: Stream.Stream<A, ApiError>): Stream.Stream<A> =>
  stream.pipe(
    Stream.tapError(() => Query.reconnecting),
    Stream.retry(Schedule.min([Schedule.exponential("1 second"), Schedule.spaced("10 seconds")])),
    Stream.orDie
  )

/** Every session on the host, live. One entry shared by every view. */
export class LiveSessions extends Query.StreamService<LiveSessions>()("mote/LiveSessions", {
  success: Schema.Array(Session),
  tags: [SessionsTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return () =>
      reconnect(
        Stream.fromEffect(api.sessions).pipe(
          Stream.flatMap((initial) => api.events.pipe(Stream.scan(() => initial, applySessionEvent)))
        )
      )
  }))
}

/** One session, live. Fails when the daemon doesn't know the id. */
export class LiveSession extends Query.StreamService<LiveSession>()("mote/LiveSession", {
  args: { id: Schema.String },
  success: Session,
  error: ApiError,
  tags: [SessionsTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id }) =>
      Stream.fromEffect(api.session(id)).pipe(
        Stream.flatMap((initial) =>
          api.events.pipe(
            Stream.scan(() => initial, (session, event) =>
              event.type === "session.updated" && event.session.id === id ? event.session : session)
          )
        )
      )
  }))
}

export const applyActivityEvent = (
  entries: ReadonlyArray<ActivityEntry>,
  event: HostEvent,
  sessionId: string
): ReadonlyArray<ActivityEntry> => {
  if (event.type !== "activity" || event.entry.sessionId !== sessionId) return entries
  const index = entries.findIndex((e) => e.id === event.entry.id)
  return index === -1
    ? [...entries, event.entry]
    : entries.map((e, i) => (i === index ? event.entry : e))
}

/** A session's commands, oldest first. */
export class LiveActivity extends Query.StreamService<LiveActivity>()("mote/LiveActivity", {
  args: { id: Schema.String },
  success: Schema.Array(ActivityEntry),
  error: ApiError,
  tags: [SessionsTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id }) =>
      Stream.fromEffect(api.activity(id)).pipe(
        Stream.flatMap((initial) =>
          api.events.pipe(Stream.scan(() => initial, (entries, event) => applyActivityEvent(entries, event, id)))
        )
      )
  }))
}

/** A session's screenshots, oldest first. */
export class LiveScreenshots extends Query.StreamService<LiveScreenshots>()("mote/LiveScreenshots", {
  args: { id: Schema.String },
  success: Schema.Array(Screenshot),
  error: ApiError,
  tags: [ScreenshotsTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id }) =>
      Stream.fromEffect(api.screenshots(id)).pipe(
        Stream.flatMap((initial) =>
          api.events.pipe(
            Stream.scan(() => initial, (shots, event) =>
              event.type === "screenshot" && event.screenshot.sessionId === id &&
                !shots.some((s) => s.id === event.screenshot.id)
                ? [...shots, event.screenshot]
                : shots)
          )
        )
      )
  }))
}

/** `GET /api/recordings` — saved session recordings on the host. */
export class ListRecordings extends Query.Service<ListRecordings>()("mote/ListRecordings", {
  success: Schema.Array(RecordingMeta),
  error: ApiError,
  staleTime: "5 seconds",
  tags: [RecordingsTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return () => api.recordings
  }))
}

/** `GET /api/recordings/:id` — one recording plus its timeline markers. */
export class GetRecording extends Query.Service<GetRecording>()("mote/GetRecording", {
  args: { id: Schema.String },
  success: RecordingDetail,
  error: ApiError,
  staleTime: "5 seconds",
  tags: [RecordingsTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id }) => api.recording(id)
  }))
}

/** `GET /api/recordings/storage` — video and metadata disk usage; `null` when unsupported (404). */
export class GetRecordingStorage extends Query.Service<GetRecordingStorage>()("mote/GetRecordingStorage", {
  success: Schema.NullOr(RecordingStorageStats),
  error: ApiError,
  staleTime: "5 seconds",
  tags: [RecordingsTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return () => api.recordingStorage
  }))
}

/** `GET /api/sessions/:id/vitals` — live CPU/memory history, polled while the Performance tab is in use. */
export class GetSessionVitals extends Query.Service<GetSessionVitals>()("mote/GetSessionVitals", {
  args: { id: Schema.String },
  success: Schema.Array(VitalsSample),
  error: ApiError,
  staleTime: "1 second",
  refetchInterval: "2 seconds",
  tags: [SessionsTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id }) => api.vitals(id)
  }))
}

/** `GET /api/sessions/:id/apps` — installed apps and the exact build (git commit, EAS build) each came from. */
export class GetSessionApps extends Query.Service<GetSessionApps>()("mote/GetSessionApps", {
  args: { id: Schema.String },
  success: Schema.Array(SessionApp),
  error: ApiError,
  staleTime: "10 seconds",
  tags: [SessionsTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id }) => api.apps(id)
  }))
}
