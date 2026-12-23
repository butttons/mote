/**
 * Commands shared by several components. Each returns its own result and
 * keeps its typed error, so every caller maps it to its own messages with
 * `Command.match` / `Command.map`.
 */
import { Effect, Schema } from "effect"
import { Command } from "effect/ui"
import {
  ApiError,
  DeleteRecordingVideoResult,
  DeviceInput,
  DeviceOverridesPatch,
  DeviceOverridesResponse,
  DeviceSettingsResponse,
  DevicesTag,
  DisplayInfoResponse,
  HostConfig,
  HostConnection,
  HostRecoverResult,
  HostRestartResult,
  HostTag,
  InstallAppResult,
  PruneVideosResult,
  RecordingsTag,
  RecordingFps,
  RecordingResolution,
  RecordingStoragePatch,
  RotateResponse,
  Screenshot,
  ScreenshotsTag,
  Session,
  SessionLogs,
  SessionsTag,
  ShakeResponse,
  StartSessionRequest,
  StatusBarOverride,
  StatusBarResponse
} from "../domain.ts"
import { SimApi } from "./SimApi.ts"
import { sendVideoWsButton, sendVideoWsKey, sendVideoWsPointer, sendVideoWsText } from "./videoPlayer.ts"

export class StartSession extends Command.Service<StartSession>()("mote/StartSession", {
  args: { request: StartSessionRequest },
  success: Session,
  error: ApiError,
  invalidates: () => [SessionsTag, DevicesTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ request }) => api.start(request)
  }))
}

export class StopSession extends Command.Service<StopSession>()("mote/StopSession", {
  args: { id: Schema.String },
  success: Session,
  error: ApiError,
  invalidates: () => [SessionsTag, DevicesTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id }) => api.stop(id)
  }))
}

export class SendInput extends Command.Service<SendInput>()("mote/SendInput", {
  args: { id: Schema.String, input: DeviceInput },
  success: Schema.Boolean,
  error: ApiError
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id, input }) => Effect.as(api.input(id, input), true)
  }))
}

/** Sends a live pointer phase directly over the session's open video WebSocket. */
export class SendWsPointer extends Command.Service<SendWsPointer>()("mote/SendWsPointer", {
  args: {
    id: Schema.String,
    phase: Schema.Literals(["down", "move", "up"]),
    x: Schema.Number,
    y: Schema.Number
  },
  success: Schema.Boolean
}) {
  static readonly layer = this.toLayer(
    Effect.succeed(({ id, phase, x, y }: {
      readonly id: string
      readonly phase: "down" | "move" | "up"
      readonly x: number
      readonly y: number
    }) => Effect.sync(() => sendVideoWsPointer(id, phase, x, y)))
  )
}

/** Sends a hardware button directly over the session's open video WebSocket. */
export class SendWsButton extends Command.Service<SendWsButton>()("mote/SendWsButton", {
  args: {
    id: Schema.String,
    name: Schema.Literals(["home", "back", "app_switcher"])
  },
  success: Schema.Boolean
}) {
  static readonly layer = this.toLayer(
    Effect.succeed(({ id, name }: {
      readonly id: string
      readonly name: "home" | "back" | "app_switcher"
    }) => Effect.sync(() => sendVideoWsButton(id, name)))
  )
}

/** Sends a USB HID keycode directly over the session's open video WebSocket. */
export class SendWsKey extends Command.Service<SendWsKey>()("mote/SendWsKey", {
  args: {
    id: Schema.String,
    code: Schema.Number
  },
  success: Schema.Boolean
}) {
  static readonly layer = this.toLayer(
    Effect.succeed(({ id, code }: {
      readonly id: string
      readonly code: number
    }) => Effect.sync(() => sendVideoWsKey(id, code)))
  )
}

/** Sends a text string directly over the session's open video WebSocket. */
export class SendWsText extends Command.Service<SendWsText>()("mote/SendWsText", {
  args: {
    id: Schema.String,
    text: Schema.String
  },
  success: Schema.Boolean
}) {
  static readonly layer = this.toLayer(
    Effect.succeed(({ id, text }: {
      readonly id: string
      readonly text: string
    }) => Effect.sync(() => sendVideoWsText(id, text)))
  )
}

export class TakeScreenshot extends Command.Service<TakeScreenshot>()("mote/TakeScreenshot", {
  args: { id: Schema.String },
  success: Screenshot,
  error: ApiError,
  invalidates: () => [ScreenshotsTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id }) => api.screenshot(id)
  }))
}

/** Fetches recent device log lines for a session. */
export class FetchSessionLogs extends Command.Service<FetchSessionLogs>()("mote/FetchSessionLogs", {
  args: { id: Schema.String, lines: Schema.Number },
  success: SessionLogs,
  error: ApiError
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id, lines }) => api.logs(id, lines)
  }))
}

/** Installs an app build on a session from an HTTP(S) URL. */
export class InstallAppUrl extends Command.Service<InstallAppUrl>()("mote/InstallAppUrl", {
  args: { id: Schema.String, url: Schema.String, launch: Schema.optional(Schema.Boolean) },
  success: InstallAppResult,
  error: ApiError
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id, url, launch }) => api.installAppUrl(id, url, launch)
  }))
}

/** Uploads and installs a local `.apk`, `.tar.gz`, or `.zip` app build on a session. */
export class InstallAppFile extends Command.Service<InstallAppFile>()("mote/InstallAppFile", {
  args: { id: Schema.String, file: Schema.instanceOf(File), launch: Schema.optional(Schema.Boolean) },
  success: InstallAppResult,
  error: ApiError
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id, file, launch }) => api.installAppFile(id, file, launch)
  }))
}

/** Copies text to the clipboard. Succeeds with `false` when the browser refuses. */
export class CopyText extends Command.Service<CopyText>()("mote/CopyText", {
  args: { text: Schema.String },
  success: Schema.Boolean
}) {
  static readonly layer = this.toLayer(Effect.succeed(({ text }: { readonly text: string }) =>
    Effect.tryPromise(() => globalThis.navigator.clipboard.writeText(text)).pipe(
      Effect.as(true),
      Effect.orElseSucceed(() => false)
    )
  ))
}

/** Waits, then succeeds with the delay. Used to expire notices. */
export class Wait extends Command.Service<Wait>()("mote/Wait", {
  args: { ms: Schema.Number },
  success: Schema.Number
}) {
  static readonly layer = this.toLayer(Effect.succeed(({ ms }: { readonly ms: number }) =>
    Effect.as(Effect.sleep(`${ms} millis`), ms)
  ))
}

/** Updates host settings (`PATCH /api/config`): retention, defaults, recording mode, warm pool, storage, or pinned devices. */
export class UpdateHostConfig extends Command.Service<UpdateHostConfig>()("mote/UpdateHostConfig", {
  args: {
    maxSessions: Schema.optional(Schema.Number),
    recordingRetentionDays: Schema.optional(Schema.Number),
    videoRetentionDays: Schema.optional(Schema.Number),
    recordByDefault: Schema.optional(Schema.Boolean),
    defaultIdleTimeoutSec: Schema.optional(Schema.Number),
    recordingResolution: Schema.optional(RecordingResolution),
    recordingFps: Schema.optional(RecordingFps),
    warmPoolSize: Schema.optional(Schema.Number),
    pinnedDevices: Schema.optional(Schema.Array(Schema.String)),
    deviceLabels: Schema.optional(Schema.Record(Schema.String, Schema.String)),
    recordingStorage: Schema.optional(RecordingStoragePatch)
  },
  success: HostConfig,
  error: ApiError,
  invalidates: () => [HostTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return (patch) => api.updateConfig(patch)
  }))
}
/** Probe whether the host has finished writing a session recording. */
export class CheckRecordingReady extends Command.Service<CheckRecordingReady>()("mote/CheckRecordingReady", {
  args: { id: Schema.String },
  success: Schema.Boolean
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id }) =>
      Effect.match(api.recording(id), {
        onSuccess: () => true,
        onFailure: () => false
      })
  }))
}
export class RenameSession extends Command.Service<RenameSession>()("mote/RenameSession", {
  args: { id: Schema.String, name: Schema.String },
  success: Session,
  error: ApiError,
  invalidates: () => [SessionsTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id, name }) => api.renameSession(id, name)
  }))
}

/** Toggles whether an iOS session keeps its simulator clone on stop (`PATCH /api/sessions/:id`). */
export class SetSessionPersist extends Command.Service<SetSessionPersist>()("mote/SetSessionPersist", {
  args: { id: Schema.String, persist: Schema.Boolean },
  success: Session,
  error: ApiError,
  invalidates: () => [SessionsTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id, persist }) => api.setSessionPersist(id, persist)
  }))
}

/** Deletes a saved recording (`DELETE /api/recordings/:id`). */
export class DeleteRecording extends Command.Service<DeleteRecording>()("mote/DeleteRecording", {
  args: { id: Schema.String },
  success: Schema.Boolean,
  error: ApiError,
  invalidates: () => [RecordingsTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id }) => Effect.as(api.deleteRecording(id), true)
  }))
}

/** Deletes only the `.mp4` video for a recording (`DELETE /api/recordings/:id/video`). */
export class DeleteRecordingVideo extends Command.Service<DeleteRecordingVideo>()("mote/DeleteRecordingVideo", {
  args: { id: Schema.String },
  success: DeleteRecordingVideoResult,
  error: ApiError,
  invalidates: () => [RecordingsTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id }) => api.deleteRecordingVideo(id)
  }))
}

/** Re-queues a failed recording upload to S3 / R2 (`POST /api/recordings/:id/upload`). */
export class RetryRecordingUpload extends Command.Service<RetryRecordingUpload>()("mote/RetryRecordingUpload", {
  args: { id: Schema.String },
  success: Schema.Void,
  error: ApiError,
  invalidates: () => [RecordingsTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id }) => api.retryRecordingUpload(id)
  }))
}

/** Bulk-prunes `.mp4` videos older than `olderThanDays` (`POST /api/recordings/prune-videos`). */
export class PruneVideos extends Command.Service<PruneVideos>()("mote/PruneVideos", {
  args: { olderThanDays: Schema.Number },
  success: PruneVideosResult,
  error: ApiError,
  invalidates: () => [RecordingsTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ olderThanDays }) => api.pruneVideos(olderThanDays)
  }))
}

/** Switches the active host connection and refreshes every host-scoped query. */
export class SwitchHost extends Command.Service<SwitchHost>()("mote/SwitchHost", {
  args: { host: Schema.NullOr(HostConnection) },
  invalidates: () => [HostTag, SessionsTag, DevicesTag, ScreenshotsTag, RecordingsTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ host }) => api.setHost(host)
  }))
}

/** Refreshes the host after an in-place rename without touching session queries. */
export class RefreshHost extends Command.Service<RefreshHost>()("mote/RefreshHost", {
  args: { host: Schema.NullOr(HostConnection) },
  invalidates: () => [HostTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ host }) => host === null ? Effect.void : api.setHost(host)
  }))
}

/** Reaps stale clones, optionally resets simulator services and prunes build cache (`POST /api/host/recover`). */
export class RecoverHost extends Command.Service<RecoverHost>()("mote/RecoverHost", {
  args: {
    force: Schema.optional(Schema.Boolean),
    resetSimService: Schema.optional(Schema.Boolean),
    pruneBuildCache: Schema.optional(Schema.Boolean)
  },
  success: HostRecoverResult,
  error: ApiError,
  invalidates: () => [HostTag, SessionsTag, DevicesTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return (options) => api.recoverHost(options)
  }))
}

/** Requests a remote daemon restart (`POST /api/host/restart`). */
export class RestartHost extends Command.Service<RestartHost>()("mote/RestartHost", {
  args: {},
  success: HostRestartResult,
  error: ApiError,
  invalidates: () => [HostTag]
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return () => api.restartHost()
  }))
}

/** Reads live device settings (`GET /api/sessions/:id/device`). */
export class GetDeviceSettings extends Command.Service<GetDeviceSettings>()("mote/GetDeviceSettings", {
  args: { id: Schema.String },
  success: DeviceSettingsResponse,
  error: ApiError
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id }) => api.deviceSettings(id)
  }))
}

/** Applies live device overrides (`POST /api/sessions/:id/device`). */
export class ApplyDeviceOverrides extends Command.Service<ApplyDeviceOverrides>()("mote/ApplyDeviceOverrides", {
  args: { id: Schema.String, patch: DeviceOverridesPatch },
  success: DeviceOverridesResponse,
  error: ApiError
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id, patch }) => api.applyDeviceOverrides(id, patch)
  }))
}

/** Rotates a session device explicitly or toggles (`POST /api/sessions/:id/rotate`). */
export class RotateDevice extends Command.Service<RotateDevice>()("mote/RotateDevice", {
  args: { id: Schema.String, target: Schema.optional(Schema.String) },
  success: RotateResponse,
  error: ApiError
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id, target }) => api.rotate(id, target)
  }))
}

/** Triggers a shake gesture on an iOS simulator (`POST /api/sessions/:id/shake`). */
export class ShakeDevice extends Command.Service<ShakeDevice>()("mote/ShakeDevice", {
  args: { id: Schema.String },
  success: ShakeResponse,
  error: ApiError
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id }) => api.shake(id)
  }))
}

/** Applies status bar overrides on an iOS simulator (`POST /api/sessions/:id/status-bar`). */
export class OverrideStatusBar extends Command.Service<OverrideStatusBar>()("mote/OverrideStatusBar", {
  args: { id: Schema.String, body: StatusBarOverride },
  success: StatusBarResponse,
  error: ApiError
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id, body }) => api.statusBarOverride(id, body)
  }))
}

/** Clears status bar overrides on an iOS simulator (`DELETE /api/sessions/:id/status-bar`). */
export class ClearStatusBar extends Command.Service<ClearStatusBar>()("mote/ClearStatusBar", {
  args: { id: Schema.String },
  success: StatusBarResponse,
  error: ApiError
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id }) => api.clearStatusBar(id)
  }))
}

/** Reads iOS display info (`GET /api/sessions/:id/display-info`). */
export class GetDisplayInfo extends Command.Service<GetDisplayInfo>()("mote/GetDisplayInfo", {
  args: { id: Schema.String },
  success: DisplayInfoResponse,
  error: ApiError
}) {
  static readonly layer = this.toLayer(Effect.gen(function*() {
    const api = yield* SimApi
    return ({ id }) => api.displayInfo(id)
  }))
}
