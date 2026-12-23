/**
 * Settings (`/app/settings`): host behavior persisted by `PATCH /api/config`
 * (recording resolution/FPS, warm simulator pool, retention, max concurrent
 * sessions, default idle timeout) and host info negotiated from `/api/health`.
 * Older daemons without the `config` capability show a read-only upgrade notice.
 */
import { Effect, Layer, Queue, Schema, Stream } from "effect"
import { AsyncResult } from "effect/reactivity"
import { Command, Component, Head, Subscription, UiSchema } from "effect/ui"
import { Html } from "effect/ui/html"
import { makeToggleGroup, Switch } from "effect/ui/kit"
import { PruneVideos, RecoverHost, RestartHost, SwitchHost, UpdateHostConfig, Wait } from "../api/commands.ts"
import {
  activeDomain,
  removeRemoteHost,
  renameRemoteHost,
  sameOriginHost,
  sameOriginLabel,
  setActiveHost
} from "../api/host.ts"
import { defaultClientLabel, getStoredClientLabel, setClientLabel } from "../api/clientIdentity.ts"
import { GetHost, GetHostConfig, GetRecordingStorage } from "../api/queries.ts"
import {
  getCloudToken,
  getStoredCloudUrl,
  setStoredCloudToken,
  setStoredCloudUrl
} from "../api/cloudReplay.ts"
import {
  DEFAULT_LOCAL_GRACE_PERIOD_SEC,
  DEFAULT_RECORDING_FPS,
  DEFAULT_RECORDING_RESOLUTION,
  DEFAULT_RECORDING_STORAGE_PREFIX,
  DEFAULT_RECORDING_STORAGE_REGION,
  DEFAULT_WARM_POOL_SIZE,
  formatBytes,
  hostCapabilities,
  type HostConfig,
  HostConnection,
  RecordingFps,
  RecordingResolution,
  RecordingStorageConfig,
  RecordingStorageType,
  RecordingUploadVariant,
  RECORDING_UPLOAD_VARIANTS
} from "../domain.ts"
import { trackEvent } from "../analytics.ts"
import { AppRoute } from "../routes.ts"
import {
  getThemePreference,
  setThemePreference,
  THEME_CHANGE_EVENT,
  type ThemeChangeDetail
} from "../theme.ts"
import { Icon, type IconName } from "../ui/icons.ts"
import { capabilityLabel, EntryFooter } from "../ui/parts.ts"
import { Stepper } from "../ui/stepper.ts"

export const ConfigField = Schema.Literals([
  "maxSessions",
  "recordingRetentionDays",
  "videoRetentionDays",
  "recordByDefault",
  "defaultIdleTimeoutSec",
  "recordingResolution",
  "recordingFps",
  "warmPoolSize",
  "recordingStorage"
])
export type ConfigField = typeof ConfigField.Type

export const StorageField = Schema.Literals([
  "endpoint",
  "region",
  "bucket",
  "prefix",
  "accessKeyId",
  "secretAccessKey",
  "publicUrl",
  "localGracePeriodSec"
])
export type StorageField = typeof StorageField.Type

export const RetentionPreset = Schema.Literals(["1", "3", "7", "14", "30", "forever"])
export type RetentionPreset = typeof RetentionPreset.Type

export const IdlePreset = Schema.Literals(["15m", "30m", "1h", "2h"])
export type IdlePreset = typeof IdlePreset.Type

export const FpsPreset = Schema.Literals(["24", "30", "60"])
export type FpsPreset = typeof FpsPreset.Type

export const WarmPoolPreset = Schema.Literals(["0", "1", "2"])
export type WarmPoolPreset = typeof WarmPoolPreset.Type

export const ThemePreset = Schema.Literals(["system", "light", "dark"])
export type ThemePreset = typeof ThemePreset.Type

const themePresets: ReadonlyArray<{
  readonly value: ThemePreset
  readonly label: string
  readonly icon: IconName
}> = [
  { value: "system", label: "System", icon: "monitor" },
  { value: "light", label: "Light", icon: "sun" },
  { value: "dark", label: "Dark", icon: "moon" }
]

const retentionPresets: ReadonlyArray<{
  readonly value: RetentionPreset
  readonly label: string
  readonly days: number
}> = [
  { value: "1", label: "1d", days: 1 },
  { value: "3", label: "3d", days: 3 },
  { value: "7", label: "7d", days: 7 },
  { value: "14", label: "14d", days: 14 },
  { value: "30", label: "30d", days: 30 },
  { value: "forever", label: "Forever", days: 0 }
]

const idlePresets: ReadonlyArray<{
  readonly value: IdlePreset
  readonly label: string
  readonly seconds: number
}> = [
  { value: "15m", label: "15m", seconds: 15 * 60 },
  { value: "30m", label: "30m", seconds: 30 * 60 },
  { value: "1h", label: "1h", seconds: 60 * 60 },
  { value: "2h", label: "2h", seconds: 2 * 60 * 60 }
]

const resolutionPresets: ReadonlyArray<{
  readonly value: RecordingResolution
  readonly label: string
}> = [
  { value: "540p", label: "540p" },
  { value: "720p", label: "720p" },
  { value: "1080p", label: "1080p" },
  { value: "original", label: "Source" }
]

const fpsPresets: ReadonlyArray<{
  readonly value: FpsPreset
  readonly label: string
  readonly fps: RecordingFps
}> = [
  { value: "24", label: "24 fps", fps: 24 },
  { value: "30", label: "30 fps", fps: 30 },
  { value: "60", label: "60 fps", fps: 60 }
]

const warmPoolPresets: ReadonlyArray<{
  readonly value: WarmPoolPreset
  readonly label: string
  readonly size: number
}> = [
  { value: "0", label: "Off (0)", size: 0 },
  { value: "1", label: "1", size: 1 },
  { value: "2", label: "2", size: 2 }
]
const isRemoteStorageType = (value: string | undefined): boolean => {
  const normalized = value?.trim().toLowerCase()
  return normalized === "s3" || normalized === "r2"
}

const storageTypePresets: ReadonlyArray<{
  readonly value: RecordingStorageType
  readonly label: string
}> = [
  { value: "local", label: "Local" },
  { value: "s3", label: "S3 / R2" }
]

const RetentionToggle = makeToggleGroup({ value: RetentionPreset })
const IdleToggle = makeToggleGroup({ value: IdlePreset })
const ResolutionToggle = makeToggleGroup({ value: RecordingResolution })
const FpsToggle = makeToggleGroup({ value: FpsPreset })
const WarmPoolToggle = makeToggleGroup({ value: WarmPoolPreset })
const ThemeToggle = makeToggleGroup({ value: ThemePreset })
const StorageTypeToggle = makeToggleGroup({ value: RecordingStorageType })
const UploadVariantsToggle = makeToggleGroup({ value: RecordingUploadVariant })
/** Orders picked variants largest first to match the daemon. */
const sortUploadVariants = (values: ReadonlyArray<RecordingUploadVariant>): Array<RecordingUploadVariant> =>
  RECORDING_UPLOAD_VARIANTS.filter((variant) => values.includes(variant))
export const SettingsMessage = UiSchema.TaggedEnum({
  PickedTheme: { preference: ThemePreset },
  SyncedTheme: { preference: ThemePreset },
  PickedRetention: { days: Schema.Number },
  UpdatedVideoRetentionDraft: { value: Schema.String },
  ClickedSaveVideoRetention: {},
  ClickedPruneVideos: {},
  SucceededPruneVideos: { prunedCount: Schema.Number, freedBytes: Schema.Number },
  FailedPruneVideos: { reason: Schema.String },
  ClickedRecoverHost: {},
  SucceededRecoverHost: {
    stoppedSessions: Schema.Number,
    reapedClones: Schema.Number,
    freedCacheBytes: Schema.Number
  },
  FailedRecoverHost: { reason: Schema.String },
  ClickedRestartHost: {},
  SucceededRestartHost: {},
  FailedRestartHost: { reason: Schema.String },
  AdjustedMaxSessions: { delta: Schema.Number },
  PickedIdleTimeout: { seconds: Schema.Number },
  ToggledRecordByDefault: { checked: Schema.Boolean },
  PickedRecordingResolution: { resolution: RecordingResolution },
  PickedRecordingFps: { fps: RecordingFps },
  PickedWarmPoolSize: { size: Schema.Number },
  PickedStorageType: { type: RecordingStorageType },
  UpdatedStorageField: { field: StorageField, value: Schema.String },
  ToggledDeleteLocalAfterUpload: { checked: Schema.Boolean },
  PickedUploadVariants: { variants: Schema.Array(RecordingUploadVariant) },
  ClickedSaveStorage: {},
  SucceededStorage: { storage: RecordingStorageConfig },
  SucceededConfig: {
    field: ConfigField,
    maxSessions: Schema.Number,
    recordingRetentionDays: Schema.Number,
    videoRetentionDays: Schema.Number,
    recordByDefault: Schema.Boolean,
    defaultIdleTimeoutSec: Schema.Number,
    recordingResolution: RecordingResolution,
    recordingFps: RecordingFps,
    warmPoolSize: Schema.Number
  },
  FailedConfig: { field: ConfigField, reason: Schema.String },
  ExpiredSavedFeedback: { seq: Schema.Number },
  ClickedDeleteHost: {},
  UpdatedHostNickname: { value: Schema.String },
  ClickedSaveHostNickname: {},
  UpdatedClientLabel: { value: Schema.String },
  ClickedSaveClientLabel: {},
  CanceledDeleteHost: {},
  ConfirmedDeleteHost: {},
  UpdatedCloudUrl: { value: Schema.String },
  UpdatedCloudToken: { value: Schema.String },
  ClickedSaveCloud: {},
  ExpiredCloudSavedFeedback: { seq: Schema.Number },
  ToggledCloudTokenVisibility: {},
  ToggledStorageSecretVisibility: {}
})
export type SettingsMessage = typeof SettingsMessage.Type

export const SettingsEvents = UiSchema.TaggedEnum({
  HostRemoved: { host: Schema.NullOr(HostConnection) }
})
export type SettingsEvents = typeof SettingsEvents.Type

const SettingsModel = Schema.Struct({
  themePreference: ThemePreset,
  maxSessionsOverride: Schema.NullOr(Schema.Number),
  retentionOverride: Schema.NullOr(Schema.Number),
  videoRetentionOverride: Schema.NullOr(Schema.Number),
  videoRetentionDraft: Schema.NullOr(Schema.String),
  pruningVideos: Schema.Boolean,
  pruneFeedback: Schema.NullOr(Schema.String),
  pruneError: Schema.NullOr(Schema.String),
  recoveringHost: Schema.Boolean,
  recoverFeedback: Schema.NullOr(Schema.String),
  recoverError: Schema.NullOr(Schema.String),
  restartingHost: Schema.Boolean,
  restartFeedback: Schema.NullOr(Schema.String),
  restartError: Schema.NullOr(Schema.String),
  recordByDefaultOverride: Schema.NullOr(Schema.Boolean),
  idleOverride: Schema.NullOr(Schema.Number),
  resolutionOverride: Schema.NullOr(RecordingResolution),
  fpsOverride: Schema.NullOr(RecordingFps),
  warmPoolOverride: Schema.NullOr(Schema.Number),
  storageTypeOverride: Schema.NullOr(RecordingStorageType),
  storageEndpointOverride: Schema.NullOr(Schema.String),
  storageRegionOverride: Schema.NullOr(Schema.String),
  storageBucketOverride: Schema.NullOr(Schema.String),
  storagePrefixOverride: Schema.NullOr(Schema.String),
  storageAccessKeyIdOverride: Schema.NullOr(Schema.String),
  storageSecretDraft: Schema.String,
  storagePublicUrlOverride: Schema.NullOr(Schema.String),
  storageDeleteLocalOverride: Schema.NullOr(Schema.Boolean),
  storageVariantsOverride: Schema.NullOr(Schema.Array(RecordingUploadVariant)),
  storageGraceSecOverride: Schema.NullOr(Schema.String),
  storageHasSecretOverride: Schema.NullOr(Schema.Boolean),
  savingField: Schema.NullOr(ConfigField),
  savedField: Schema.NullOr(ConfigField),
  savedSeq: Schema.Number,
  error: Schema.NullOr(Schema.String),
  errorField: Schema.NullOr(ConfigField),
  confirmingDeleteHost: Schema.Boolean,
  /** null = untouched (show the saved nickname). */
  hostNicknameDraft: Schema.NullOr(Schema.String),
  hostNicknameSaved: Schema.Boolean,
  clientLabel: Schema.String,
  clientLabelDraft: Schema.NullOr(Schema.String),
  clientLabelSaved: Schema.Boolean,
  cloudUrl: Schema.String,
  cloudToken: Schema.String,
  cloudSaved: Schema.Boolean,
  cloudSavedSeq: Schema.Number,
  showCloudToken: Schema.Boolean,
  showStorageSecret: Schema.Boolean
})
type Model = typeof SettingsModel.Type

const SAVED_FEEDBACK_MS = 2400

const succeededConfig = (field: ConfigField, updated: HostConfig): SettingsMessage =>
  SettingsMessage.SucceededConfig({
    field,
    maxSessions: updated.maxSessions,
    recordingRetentionDays: updated.recordingRetentionDays,
    videoRetentionDays: updated.videoRetentionDays,
    recordByDefault: updated.recordByDefault,
    defaultIdleTimeoutSec: updated.defaultIdleTimeoutSec,
    recordingResolution: updated.recordingResolution,
    recordingFps: updated.recordingFps,
    warmPoolSize: updated.warmPoolSize
  })

export const SettingsPageNoDeps = Html.component({
  name: "SettingsPage",
  model: SettingsModel,
  message: SettingsMessage,
  events: SettingsEvents,
  queries: {
    host: { query: GetHost, args: () => ({}) },
    config: { query: GetHostConfig, args: () => ({}) },
    storage: { query: GetRecordingStorage, args: () => ({}) }
  }
}).make({
  init: (): Model => ({
    themePreference: getThemePreference(),
    maxSessionsOverride: null,
    retentionOverride: null,
    videoRetentionOverride: null,
    videoRetentionDraft: null,
    pruningVideos: false,
    pruneFeedback: null,
    pruneError: null,
    recoveringHost: false,
    recoverFeedback: null,
    recoverError: null,
    restartingHost: false,
    restartFeedback: null,
    restartError: null,
    recordByDefaultOverride: null,
    idleOverride: null,
    resolutionOverride: null,
    fpsOverride: null,
    warmPoolOverride: null,
    storageTypeOverride: null,
    storageEndpointOverride: null,
    storageRegionOverride: null,
    storageBucketOverride: null,
    storagePrefixOverride: null,
    storageAccessKeyIdOverride: null,
    storageSecretDraft: "",
    storagePublicUrlOverride: null,
    storageDeleteLocalOverride: null,
    storageVariantsOverride: null,
    storageGraceSecOverride: null,
    storageHasSecretOverride: null,
    savingField: null,
    savedField: null,
    savedSeq: 0,
    error: null,
    errorField: null,
    confirmingDeleteHost: false,
    hostNicknameDraft: null,
    hostNicknameSaved: false,
    clientLabel: getStoredClientLabel(),
    clientLabelDraft: null,
    clientLabelSaved: false,
    cloudUrl: getStoredCloudUrl(),
    cloudToken: getCloudToken(),
    cloudSaved: false,
    cloudSavedSeq: 0,
    showCloudToken: false,
    showStorageSecret: false
  }),
  update: {
    PickedTheme: ($, { preference }) => {
      const resolved = setThemePreference(preference)
      trackEvent("toggle_theme", { path: "/app", target: preference, theme: resolved })
      return $.evolve({ themePreference: preference })
    },
    SyncedTheme: ($, { preference }) =>
      $.model.themePreference === preference ? $.model : $.evolve({ themePreference: preference }),
    PickedRetention: ($, { days }) => {
      if ($.model.savingField !== null) return $.model
      const config = AsyncResult.isSuccess($.queries.config) ? $.queries.config.value : null
      const current = $.model.retentionOverride ?? config?.recordingRetentionDays ?? 7
      if (current === days) return $.model
      return $.evolve({ savingField: "recordingRetentionDays", error: null }).run(
        UpdateHostConfig.make({ recordingRetentionDays: days }).pipe(
          Command.match({
            onSuccess: (updated) => succeededConfig("recordingRetentionDays", updated),
            onFailure: (error) =>
              SettingsMessage.FailedConfig({ field: "recordingRetentionDays", reason: error.reason })
          })
        )
      )
    },
    UpdatedVideoRetentionDraft: ($, { value }) =>
      $.evolve({ videoRetentionDraft: value }),
    ClickedSaveVideoRetention: ($) => {
      if ($.model.savingField !== null) return $.model
      const config = AsyncResult.isSuccess($.queries.config) ? $.queries.config.value : null
      const current = $.model.videoRetentionOverride ?? config?.videoRetentionDays ?? 0
      const raw = ($.model.videoRetentionDraft ?? String(current)).trim()
      const parsed = raw === "" ? 0 : Number.parseInt(raw, 10)
      const days = Number.isFinite(parsed) && parsed >= 0 ? parsed : 0
      return $.evolve({ savingField: "videoRetentionDays", error: null, videoRetentionDraft: String(days) }).run(
        UpdateHostConfig.make({ videoRetentionDays: days }).pipe(
          Command.match({
            onSuccess: (updated) => succeededConfig("videoRetentionDays", updated),
            onFailure: (error) =>
              SettingsMessage.FailedConfig({ field: "videoRetentionDays", reason: error.reason })
          })
        )
      )
    },
    ClickedPruneVideos: ($) => {
      if ($.model.pruningVideos) return $.model
      return $.evolve({ pruningVideos: true, pruneFeedback: null, pruneError: null }).run(
        PruneVideos.make({ olderThanDays: 0 }).pipe(
          Command.match({
            onSuccess: ({ prunedCount, freedBytes }) =>
              SettingsMessage.SucceededPruneVideos({ prunedCount, freedBytes }),
            onFailure: (error) =>
              SettingsMessage.FailedPruneVideos({ reason: error.reason })
          })
        )
      )
    },
    SucceededPruneVideos: ($, { prunedCount, freedBytes }) =>
      $.evolve({
        pruningVideos: false,
        pruneError: null,
        pruneFeedback: prunedCount === 0
          ? "No videos to prune"
          : `Pruned ${prunedCount} ${prunedCount === 1 ? "video" : "videos"} (${formatBytes(freedBytes)} freed)`
      }),
    FailedPruneVideos: ($, { reason }) =>
      $.evolve({ pruningVideos: false, pruneFeedback: null, pruneError: reason }),
    ClickedRecoverHost: ($) => {
      if ($.model.recoveringHost) return $.model
      return $.evolve({ recoveringHost: true, recoverFeedback: null, recoverError: null }).run(
        RecoverHost.make({ force: false, pruneBuildCache: true }).pipe(
          Command.match({
            onSuccess: ({ stoppedSessions, reapedClones, freedCacheBytes }) =>
              SettingsMessage.SucceededRecoverHost({ stoppedSessions, reapedClones, freedCacheBytes }),
            onFailure: (error) =>
              SettingsMessage.FailedRecoverHost({ reason: error.reason })
          })
        )
      )
    },
    SucceededRecoverHost: ($, { stoppedSessions, reapedClones, freedCacheBytes }) =>
      $.evolve({
        recoveringHost: false,
        recoverError: null,
        recoverFeedback: `Stopped ${stoppedSessions} ${stoppedSessions === 1 ? "session" : "sessions"} · Removed ${reapedClones} leftover ${reapedClones === 1 ? "simulator" : "simulators"} · Freed ${formatBytes(freedCacheBytes)}`
      }),
    FailedRecoverHost: ($, { reason }) =>
      $.evolve({ recoveringHost: false, recoverFeedback: null, recoverError: reason }),
    ClickedRestartHost: ($) => {
      if ($.model.restartingHost) return $.model
      return $.evolve({ restartingHost: true, restartFeedback: null, restartError: null }).run(
        RestartHost.make({}).pipe(
          Command.match({
            onSuccess: () => SettingsMessage.SucceededRestartHost(),
            onFailure: (error) => SettingsMessage.FailedRestartHost({ reason: error.reason })
          })
        )
      )
    },
    SucceededRestartHost: ($) =>
      $.evolve({
        restartingHost: false,
        restartError: null,
        restartFeedback: "Restarting daemon…"
      }),
    FailedRestartHost: ($, { reason }) =>
      $.evolve({ restartingHost: false, restartFeedback: null, restartError: reason }),
    AdjustedMaxSessions: ($, { delta }) => {
      if ($.model.savingField !== null) return $.model
      const config = AsyncResult.isSuccess($.queries.config) ? $.queries.config.value : null
      const current = $.model.maxSessionsOverride ?? config?.maxSessions ?? 4
      const next = Math.min(16, Math.max(1, current + delta))
      if (next === current) return $.model
      return $.evolve({ savingField: "maxSessions", error: null }).run(
        UpdateHostConfig.make({ maxSessions: next }).pipe(
          Command.match({
            onSuccess: (updated) => succeededConfig("maxSessions", updated),
            onFailure: (error) => SettingsMessage.FailedConfig({ field: "maxSessions", reason: error.reason })
          })
        )
      )
    },
    PickedIdleTimeout: ($, { seconds }) => {
      if ($.model.savingField !== null) return $.model
      const config = AsyncResult.isSuccess($.queries.config) ? $.queries.config.value : null
      const current = $.model.idleOverride ?? config?.defaultIdleTimeoutSec ?? 1800
      if (current === seconds) return $.model
      return $.evolve({ savingField: "defaultIdleTimeoutSec", error: null }).run(
        UpdateHostConfig.make({ defaultIdleTimeoutSec: seconds }).pipe(
          Command.match({
            onSuccess: (updated) => succeededConfig("defaultIdleTimeoutSec", updated),
            onFailure: (error) =>
              SettingsMessage.FailedConfig({ field: "defaultIdleTimeoutSec", reason: error.reason })
          })
        )
      )
    },
    ToggledRecordByDefault: ($, { checked }) => {
      if ($.model.savingField !== null) return $.model
      const config = AsyncResult.isSuccess($.queries.config) ? $.queries.config.value : null
      const current = $.model.recordByDefaultOverride ?? config?.recordByDefault ?? false
      if (current === checked) return $.model
      return $.evolve({ savingField: "recordByDefault", error: null }).run(
        UpdateHostConfig.make({ recordByDefault: checked }).pipe(
          Command.match({
            onSuccess: (updated) => succeededConfig("recordByDefault", updated),
            onFailure: (error) =>
              SettingsMessage.FailedConfig({ field: "recordByDefault", reason: error.reason })
          })
        )
      )
    },
    PickedRecordingResolution: ($, { resolution }) => {
      if ($.model.savingField !== null) return $.model
      const config = AsyncResult.isSuccess($.queries.config) ? $.queries.config.value : null
      const current = $.model.resolutionOverride ?? config?.recordingResolution ?? DEFAULT_RECORDING_RESOLUTION
      if (current === resolution) return $.model
      return $.evolve({ savingField: "recordingResolution", error: null }).run(
        UpdateHostConfig.make({ recordingResolution: resolution }).pipe(
          Command.match({
            onSuccess: (updated) => succeededConfig("recordingResolution", updated),
            onFailure: (error) =>
              SettingsMessage.FailedConfig({ field: "recordingResolution", reason: error.reason })
          })
        )
      )
    },
    PickedRecordingFps: ($, { fps }) => {
      if ($.model.savingField !== null) return $.model
      const config = AsyncResult.isSuccess($.queries.config) ? $.queries.config.value : null
      const current = $.model.fpsOverride ?? config?.recordingFps ?? DEFAULT_RECORDING_FPS
      if (current === fps) return $.model
      return $.evolve({ savingField: "recordingFps", error: null }).run(
        UpdateHostConfig.make({ recordingFps: fps }).pipe(
          Command.match({
            onSuccess: (updated) => succeededConfig("recordingFps", updated),
            onFailure: (error) =>
              SettingsMessage.FailedConfig({ field: "recordingFps", reason: error.reason })
          })
        )
      )
    },
    PickedWarmPoolSize: ($, { size }) => {
      if ($.model.savingField !== null) return $.model
      const config = AsyncResult.isSuccess($.queries.config) ? $.queries.config.value : null
      const current = $.model.warmPoolOverride ?? config?.warmPoolSize ?? DEFAULT_WARM_POOL_SIZE
      if (current === size) return $.model
      return $.evolve({ savingField: "warmPoolSize", error: null }).run(
        UpdateHostConfig.make({ warmPoolSize: size }).pipe(
          Command.match({
            onSuccess: (updated) => succeededConfig("warmPoolSize", updated),
            onFailure: (error) =>
              SettingsMessage.FailedConfig({ field: "warmPoolSize", reason: error.reason })
          })
        )
      )
    },
    PickedStorageType: ($, { type }) =>
      $.evolve({ storageTypeOverride: type, error: null, errorField: null }),
    UpdatedStorageField: ($, { field, value }) => {
      switch (field) {
        case "endpoint": return $.evolve({ storageEndpointOverride: value })
        case "region": return $.evolve({ storageRegionOverride: value })
        case "bucket": return $.evolve({ storageBucketOverride: value })
        case "prefix": return $.evolve({ storagePrefixOverride: value })
        case "accessKeyId": return $.evolve({ storageAccessKeyIdOverride: value })
        case "secretAccessKey": return $.evolve({ storageSecretDraft: value })
        case "publicUrl": return $.evolve({ storagePublicUrlOverride: value })
        case "localGracePeriodSec": return $.evolve({ storageGraceSecOverride: value })
      }
    },
    ToggledDeleteLocalAfterUpload: ($, { checked }) =>
      $.evolve({ storageDeleteLocalOverride: checked }),
    PickedUploadVariants: ($, { variants }) =>
      $.evolve({ storageVariantsOverride: sortUploadVariants(variants) }),
    ClickedSaveStorage: ($) => {
      if ($.model.savingField !== null) return $.model
      const config = AsyncResult.isSuccess($.queries.config) ? $.queries.config.value : null
      const stored = config?.recordingStorage
      const type: RecordingStorageType = $.model.storageTypeOverride ?? (isRemoteStorageType(stored?.type) ? "s3" : "local")
      const endpoint = ($.model.storageEndpointOverride ?? stored?.endpoint ?? "").trim()
      const region = (
        $.model.storageRegionOverride ??
        (stored?.region !== undefined && stored.region.trim() !== "" ? stored.region : DEFAULT_RECORDING_STORAGE_REGION)
      ).trim() || DEFAULT_RECORDING_STORAGE_REGION
      const bucket = ($.model.storageBucketOverride ?? stored?.bucket ?? "").trim()
      const prefix = (
        $.model.storagePrefixOverride ??
        (stored?.prefix !== undefined && stored.prefix.trim() !== "" ? stored.prefix : DEFAULT_RECORDING_STORAGE_PREFIX)
      ).trim() || DEFAULT_RECORDING_STORAGE_PREFIX
      const accessKeyId = ($.model.storageAccessKeyIdOverride ?? stored?.accessKeyId ?? "").trim()
      const publicUrl = ($.model.storagePublicUrlOverride ?? stored?.publicUrl ?? "").trim()
      const deleteLocalAfterUpload = $.model.storageDeleteLocalOverride ?? stored?.deleteLocalAfterUpload ?? false
      const uploadVariants = sortUploadVariants(
        $.model.storageVariantsOverride ?? stored?.uploadVariants ?? RECORDING_UPLOAD_VARIANTS
      )
      const rawGrace = (
        $.model.storageGraceSecOverride ??
        String(stored?.localGracePeriodSec ?? DEFAULT_LOCAL_GRACE_PERIOD_SEC)
      ).trim()
      const localGracePeriodSec = rawGrace === "" ? DEFAULT_LOCAL_GRACE_PERIOD_SEC : Number(rawGrace)
      if (!Number.isInteger(localGracePeriodSec) || localGracePeriodSec < 0) {
        return $.evolve({
          error: "Local grace period must be a non-negative integer.",
          errorField: "recordingStorage",
          savingField: null,
          savedField: null
        })
      }
      const secret = $.model.storageSecretDraft
      const patch = {
        type,
        endpoint,
        region,
        bucket,
        prefix,
        accessKeyId,
        ...(secret.trim() !== "" ? { secretAccessKey: secret } : {}),
        publicUrl,
        deleteLocalAfterUpload,
        localGracePeriodSec,
        uploadVariants
      }
      return $.evolve({ savingField: "recordingStorage", error: null, errorField: null }).run(
        UpdateHostConfig.make({ recordingStorage: patch }).pipe(
          Command.match({
            onSuccess: (updated) => SettingsMessage.SucceededStorage({
              storage: updated.recordingStorage ?? {
                ...patch,
                hasSecretAccessKey: secret.trim() !== "" || (stored?.hasSecretAccessKey ?? false)
              }
            }),
            onFailure: (error) =>
              SettingsMessage.FailedConfig({ field: "recordingStorage", reason: error.reason })
          })
        )
      )
    },
    SucceededStorage: ($, { storage }) => {
      const seq = $.model.savedSeq + 1
      const type: RecordingStorageType = isRemoteStorageType(storage.type) ? "s3" : "local"
      return $.evolve({
        storageTypeOverride: type,
        storageEndpointOverride: storage.endpoint ?? "",
        storageRegionOverride: storage.region ?? DEFAULT_RECORDING_STORAGE_REGION,
        storageBucketOverride: storage.bucket ?? "",
        storagePrefixOverride: storage.prefix ?? DEFAULT_RECORDING_STORAGE_PREFIX,
        storageAccessKeyIdOverride: storage.accessKeyId ?? "",
        storageSecretDraft: "",
        storagePublicUrlOverride: storage.publicUrl ?? "",
        storageDeleteLocalOverride: storage.deleteLocalAfterUpload ?? false,
        storageVariantsOverride: storage.uploadVariants ?? RECORDING_UPLOAD_VARIANTS,
        storageGraceSecOverride: String(storage.localGracePeriodSec ?? DEFAULT_LOCAL_GRACE_PERIOD_SEC),
        storageHasSecretOverride: storage.hasSecretAccessKey ?? ($.model.storageSecretDraft.trim() !== "" || $.model.storageHasSecretOverride === true),
        savingField: null,
        savedField: "recordingStorage",
        savedSeq: seq,
        error: null,
        errorField: null
      }).run(
        Wait.make({ ms: SAVED_FEEDBACK_MS }).pipe(
          Command.map(() => SettingsMessage.ExpiredSavedFeedback({ seq }))
        )
      )
    },
    SucceededConfig: ($, {
      field,
      maxSessions,
      recordingRetentionDays,
      videoRetentionDays,
      recordByDefault,
      defaultIdleTimeoutSec,
      recordingResolution,
      recordingFps,
      warmPoolSize
    }) => {
      const seq = $.model.savedSeq + 1
      return $.evolve({
        maxSessionsOverride: maxSessions,
        retentionOverride: recordingRetentionDays,
        videoRetentionOverride: videoRetentionDays,
        videoRetentionDraft: null,
        recordByDefaultOverride: recordByDefault,
        idleOverride: defaultIdleTimeoutSec,
        resolutionOverride: recordingResolution,
        fpsOverride: recordingFps,
        warmPoolOverride: warmPoolSize,
        savingField: null,
        savedField: field,
        savedSeq: seq,
        error: null,
        errorField: null
      }).run(
        Wait.make({ ms: SAVED_FEEDBACK_MS }).pipe(
          Command.map(() => SettingsMessage.ExpiredSavedFeedback({ seq }))
        )
      )
    },
    FailedConfig: ($, { field, reason }) =>
      $.evolve({ savingField: null, savedField: null, error: reason, errorField: field }),
    ExpiredSavedFeedback: ($, { seq }) =>
      $.model.savedSeq === seq ? $.evolve({ savedField: null }) : $.model,
    ClickedDeleteHost: ($) => {
      const hostInfo = AsyncResult.isSuccess($.queries.host) ? $.queries.host.value : null
      const connection = hostInfo?.connection ?? null
      if (connection === null || connection.url === "") return $.model
      return $.evolve({ confirmingDeleteHost: true })
    },
    CanceledDeleteHost: ($) => $.evolve({ confirmingDeleteHost: false }),
    UpdatedHostNickname: ($, { value }) => $.evolve({ hostNicknameDraft: value, hostNicknameSaved: false }),
    ClickedSaveHostNickname: ($) => {
      const hostInfo = AsyncResult.isSuccess($.queries.host) ? $.queries.host.value : null
      const connection = hostInfo?.connection ?? null
      const name = ($.model.hostNicknameDraft ?? "").trim()
      if (connection === null || connection.url === "" || name === "") return $.model
      const renamed = renameRemoteHost(connection.url, name).find((entry) => entry.url === connection.url) ??
        { ...connection, name }
      setActiveHost(renamed)
      return $.evolve({ hostNicknameDraft: null, hostNicknameSaved: true }).run(
        SwitchHost.make({ host: renamed }).pipe(Command.asNoop)
      )
    },
    UpdatedClientLabel: ($, { value }) => $.evolve({ clientLabelDraft: value, clientLabelSaved: false }),
    ClickedSaveClientLabel: ($) => {
      if ($.model.clientLabelDraft === null) return $.model
      setClientLabel($.model.clientLabelDraft)
      return $.evolve({ clientLabel: $.model.clientLabelDraft, clientLabelDraft: null, clientLabelSaved: true })
    },
    ConfirmedDeleteHost: ($) => {
      const hostInfo = AsyncResult.isSuccess($.queries.host) ? $.queries.host.value : null
      const connection = hostInfo?.connection ?? null
      if (connection === null || connection.url === "") return $.evolve({ confirmingDeleteHost: false })
      const remaining = removeRemoteHost(connection.url)
      const fallback = sameOriginHost() ?? remaining[0] ?? null
      setActiveHost(fallback)
      const switched = $.evolve({ confirmingDeleteHost: false }).run(
        SwitchHost.make({ host: fallback }).pipe(Command.asNoop)
      )
      return fallback === null
        ? switched.emit(SettingsEvents.HostRemoved({ host: fallback }))
        : switched
    },
    UpdatedCloudUrl: ($, { value }) => {
      setStoredCloudUrl(value)
      return $.evolve({ cloudUrl: value })
    },
    UpdatedCloudToken: ($, { value }) => {
      setStoredCloudToken(value)
      return $.evolve({ cloudToken: value })
    },
    ClickedSaveCloud: ($) => {
      setStoredCloudUrl($.model.cloudUrl)
      setStoredCloudToken($.model.cloudToken)
      const seq = $.model.cloudSavedSeq + 1
      return $.evolve({ cloudSaved: true, cloudSavedSeq: seq }).run(
        Wait.make({ ms: SAVED_FEEDBACK_MS }).pipe(
          Command.map(() => SettingsMessage.ExpiredCloudSavedFeedback({ seq }))
        )
      )
    },
    ExpiredCloudSavedFeedback: ($, { seq }) =>
      $.model.cloudSavedSeq === seq ? $.evolve({ cloudSaved: false }) : $.model,
    ToggledCloudTokenVisibility: ($) =>
      $.evolve({ showCloudToken: (show) => !show }),
    ToggledStorageSecretVisibility: ($) =>
      $.evolve({ showStorageSecret: (show) => !show })
  },
  subscriptions: () => [
    Subscription.make(
      "settings-theme-sync",
      Stream.callback<ReturnType<typeof SettingsMessage.SyncedTheme>>((queue) =>
        Effect.acquireRelease(
          Effect.sync(() => {
            if (typeof window === "undefined") return () => {}
            const onThemeChange = (event: Event) => {
              const detail = (event as CustomEvent<ThemeChangeDetail>).detail
              if (detail && (detail.preference === "system" || detail.preference === "light" || detail.preference === "dark")) {
                Queue.offerUnsafe(queue, SettingsMessage.SyncedTheme({ preference: detail.preference }))
              }
            }
            window.addEventListener(THEME_CHANGE_EVENT, onThemeChange)
            return () => window.removeEventListener(THEME_CHANGE_EVENT, onThemeChange)
          }),
          (cleanup) => Effect.sync(cleanup)
        )
      )
    )
  ],
  head: () => [Head.title("Settings")],
  view: (h, model) => {
    const hostInfo = AsyncResult.isSuccess(h.queries.host) ? h.queries.host.value : null
    const host = hostInfo?.health ?? null
    const connection = hostInfo?.connection ?? null
    const config = AsyncResult.isSuccess(h.queries.config) ? h.queries.config.value : null
    const configFailed = AsyncResult.isFailure(h.queries.config)
    const canEdit = host !== null && !configFailed

    const hostName = connection?.name ?? host?.host ?? "No host"
    const hostUrl = connection === null
      ? "Not connected"
      : connection.url === ""
      ? sameOriginLabel()
      : connection.url
    const canRemoveHost = connection !== null && connection.url !== ""

    const maxSessions = model.maxSessionsOverride ?? config?.maxSessions ?? host?.maxSessions ?? 4
    const retentionDays = model.retentionOverride ?? config?.recordingRetentionDays ?? 7
    const videoRetentionDays = model.videoRetentionOverride ?? config?.videoRetentionDays ?? 0
    const videoRetentionValue = model.videoRetentionDraft ?? String(videoRetentionDays)
    const storageStats = AsyncResult.isSuccess(h.queries.storage) ? h.queries.storage.value : null
    const recordByDefault = model.recordByDefaultOverride ?? config?.recordByDefault ?? false
    const idleTimeoutSec = model.idleOverride ?? config?.defaultIdleTimeoutSec ?? 1800
    const recordingResolution = model.resolutionOverride ?? config?.recordingResolution ?? DEFAULT_RECORDING_RESOLUTION
    const recordingFps = model.fpsOverride ?? config?.recordingFps ?? DEFAULT_RECORDING_FPS
    const warmPoolSize = model.warmPoolOverride ?? config?.warmPoolSize ?? DEFAULT_WARM_POOL_SIZE
    const stored = config?.recordingStorage
    const storageType: RecordingStorageType = model.storageTypeOverride ?? (isRemoteStorageType(stored?.type) ? "s3" : "local")
    const storageEndpoint = model.storageEndpointOverride ?? stored?.endpoint ?? ""
    const storageRegion = model.storageRegionOverride ??
      (stored?.region !== undefined && stored.region.trim() !== "" ? stored.region : DEFAULT_RECORDING_STORAGE_REGION)
    const storageBucket = model.storageBucketOverride ?? stored?.bucket ?? ""
    const storagePrefix = model.storagePrefixOverride ??
      (stored?.prefix !== undefined && stored.prefix.trim() !== "" ? stored.prefix : DEFAULT_RECORDING_STORAGE_PREFIX)
    const storageAccessKeyId = model.storageAccessKeyIdOverride ?? stored?.accessKeyId ?? ""
    const storagePublicUrl = model.storagePublicUrlOverride ?? stored?.publicUrl ?? ""
    const storageDeleteLocal = model.storageDeleteLocalOverride ?? stored?.deleteLocalAfterUpload ?? false
    const storageVariants = sortUploadVariants(
      model.storageVariantsOverride ?? stored?.uploadVariants ?? RECORDING_UPLOAD_VARIANTS
    )
    const storageGraceSec = model.storageGraceSecOverride ?? String(stored?.localGracePeriodSec ?? DEFAULT_LOCAL_GRACE_PERIOD_SEC)
    const storageHasSecret = model.storageHasSecretOverride ?? stored?.hasSecretAccessKey ?? false
    const storageSecretPlaceholder = storageHasSecret ? "•••••••• (saved)" : "Secret access key"
    const cloudUrlValue = model.cloudUrl || config?.cloudUrl || ""
    const cloudTokenPlaceholder = config?.hasCloudToken ? "•••••••• (saved)" : "MOTE_CLOUD_TOKEN"
    const retentionValue = retentionPresets.find((preset) => preset.days === retentionDays)?.value
    const idleValue = idlePresets.find((preset) => preset.seconds === idleTimeoutSec)?.value
    const fpsValue = fpsPresets.find((preset) => preset.fps === recordingFps)?.value
    const warmPoolValue = warmPoolPresets.find((preset) => preset.size === warmPoolSize)?.value
    const saving = model.savingField !== null

    const feedback = (field: ConfigField) =>
      model.savingField === field
        ? h.span.class("settings-feedback", "is-saving").attr("role", "status").children("Saving…")
        : model.savedField === field
        ? h.span.class("settings-feedback", "is-saved").attr("role", "status")
          .children(Icon(h, "check", 11), "Saved")
        : null

    const retentionToggle = RetentionToggle(h, {
      key: "retention-toggle",
      props: {
        value: retentionValue === undefined ? [] : [retentionValue],
        items: retentionPresets.map(({ value }) => ({ value, disabled: saving }))
      },
      onEmit: {
        Toggled: ({ value }) => {
          const preset = retentionPresets.find((entry) => entry.value === value[0])
          return preset === undefined || preset.days === retentionDays
            ? undefined
            : SettingsMessage.PickedRetention({ days: preset.days })
        }
      },
      view: (toggleGroup) =>
        toggleGroup.root(
          h.div.class("segmented", "settings-presets", "retention-presets")
            .attr("aria-label", "Video recording retention")
        ).children(
          retentionPresets.map(({ value, label }) =>
            toggleGroup.item({
              element: h.button.class("segment", retentionValue === value && "is-active"),
              value
            }).children(label)
          )
        )
    })

    const recordByDefaultSwitch = Switch(h, {
      props: { checked: recordByDefault, disabled: saving, name: "recordByDefault" },
      onToggle: ({ checked }) => SettingsMessage.ToggledRecordByDefault({ checked }),
      view: (parts) =>
        parts.root(
          h.button.class("switch-btn", recordByDefault && "is-on")
            .attr("aria-labelledby", "settings-record-by-default-label")
        ).children(parts.thumb(h.span.class("switch-thumb")))
    })

    const idleToggle = IdleToggle(h, {
      key: "idle-toggle",
      props: {
        value: idleValue === undefined ? [] : [idleValue],
        items: idlePresets.map(({ value }) => ({ value, disabled: saving }))
      },
      onEmit: {
        Toggled: ({ value }) => {
          const preset = idlePresets.find((entry) => entry.value === value[0])
          return preset === undefined || preset.seconds === idleTimeoutSec
            ? undefined
            : SettingsMessage.PickedIdleTimeout({ seconds: preset.seconds })
        }
      },
      view: (toggleGroup) =>
        toggleGroup.root(
          h.div.class("segmented", "settings-presets", "idle-presets").attr("aria-label", "Default idle timeout")
        ).children(
          idlePresets.map(({ value, label }) =>
            toggleGroup.item({
              element: h.button.class("segment", idleValue === value && "is-active"),
              value
            }).children(label)
          )
        )
    })

    const resolutionToggle = ResolutionToggle(h, {
      key: "resolution-toggle",
      props: {
        value: [recordingResolution],
        items: resolutionPresets.map(({ value }) => ({ value, disabled: saving }))
      },
      onEmit: {
        Toggled: ({ value }) => {
          const resolution = value[0]
          return resolution === undefined || resolution === recordingResolution
            ? undefined
            : SettingsMessage.PickedRecordingResolution({ resolution })
        }
      },
      view: (toggleGroup) =>
        toggleGroup.root(
          h.div.class("segmented", "settings-presets", "resolution-presets")
            .attr("aria-label", "Recording resolution")
        ).children(
          resolutionPresets.map(({ value, label }) =>
            toggleGroup.item({
              element: h.button.class("segment", recordingResolution === value && "is-active"),
              value
            }).children(label)
          )
        )
    })

    const fpsToggle = FpsToggle(h, {
      key: "fps-toggle",
      props: {
        value: fpsValue === undefined ? [] : [fpsValue],
        items: fpsPresets.map(({ value }) => ({ value, disabled: saving }))
      },
      onEmit: {
        Toggled: ({ value }) => {
          const preset = fpsPresets.find((entry) => entry.value === value[0])
          return preset === undefined || preset.fps === recordingFps
            ? undefined
            : SettingsMessage.PickedRecordingFps({ fps: preset.fps })
        }
      },
      view: (toggleGroup) =>
        toggleGroup.root(
          h.div.class("segmented", "settings-presets", "fps-presets").attr("aria-label", "Recording frame rate")
        ).children(
          fpsPresets.map(({ value, label }) =>
            toggleGroup.item({
              element: h.button.class("segment", fpsValue === value && "is-active"),
              value
            }).children(label)
          )
        )
    })

    const warmPoolToggle = WarmPoolToggle(h, {
      key: "warm-pool-toggle",
      props: {
        value: warmPoolValue === undefined ? [] : [warmPoolValue],
        items: warmPoolPresets.map(({ value }) => ({ value, disabled: saving }))
      },
      onEmit: {
        Toggled: ({ value }) => {
          const preset = warmPoolPresets.find((entry) => entry.value === value[0])
          return preset === undefined || preset.size === warmPoolSize
            ? undefined
            : SettingsMessage.PickedWarmPoolSize({ size: preset.size })
        }
      },
      view: (toggleGroup) =>
        toggleGroup.root(
          h.div.class("segmented", "settings-presets", "warm-pool-presets")
            .attr("aria-label", "Warm simulator pool")
        ).children(
          warmPoolPresets.map(({ value, label }) =>
            toggleGroup.item({
              element: h.button.class("segment", warmPoolValue === value && "is-active"),
              value
            }).children(label)
          )
        )
    })

    const storageTypeToggle = StorageTypeToggle(h, {
      key: "storage-type-toggle",
      props: {
        value: [storageType],
        items: storageTypePresets.map(({ value }) => ({ value, disabled: saving }))
      },
      onEmit: {
        Toggled: ({ value }) => {
          const next = value[0]
          return next === undefined || next === storageType
            ? undefined
            : SettingsMessage.PickedStorageType({ type: next })
        }
      },
      view: (toggleGroup) =>
        toggleGroup.root(
          h.div.class("segmented", "settings-presets", "storage-type-presets")
            .attr("aria-label", "Recording storage type")
        ).children(
          storageTypePresets.map(({ value, label }) =>
            toggleGroup.item({
              element: h.button.class("segment", storageType === value && "is-active"),
              value
            }).children(label)
          )
        )
    })

    const uploadVariantsToggle = UploadVariantsToggle(h, {
      key: "upload-variants-toggle",
      props: {
        value: storageVariants,
        multiple: true,
        items: RECORDING_UPLOAD_VARIANTS.map((value) => ({ value, disabled: saving }))
      },
      onEmit: {
        Toggled: ({ value }) => SettingsMessage.PickedUploadVariants({ variants: value })
      },
      view: (toggleGroup) =>
        toggleGroup.root(
          h.div.class("button-toggle-group").attr("aria-labelledby", "settings-upload-variants-label")
        ).children(
          h.span.class("button-toggle", "is-on", "is-locked").attr("title", "The source recording is always uploaded")
            .children(Icon(h, "lock", 11), "Source"),
          RECORDING_UPLOAD_VARIANTS.map((value) => {
            const on = storageVariants.includes(value)
            return toggleGroup.item({
              element: h.button.class("button-toggle", on && "is-on"),
              value
            }).children(on ? Icon(h, "check", 11) : h.span.class("button-toggle-box"), value)
          })
        )
    })

    const deleteLocalSwitch = Switch(h, {
      props: { checked: storageDeleteLocal, disabled: saving, name: "deleteLocalAfterUpload" },
      onToggle: ({ checked }) => SettingsMessage.ToggledDeleteLocalAfterUpload({ checked }),
      view: (parts) =>
        parts.root(
          h.button.class("switch-btn", storageDeleteLocal && "is-on")
            .attr("aria-labelledby", "settings-delete-local-label")
        ).children(parts.thumb(h.span.class("switch-thumb")))
    })

    const storageInput = (options: {
      readonly field: StorageField
      readonly label: string
      readonly value: string
      readonly placeholder: string
      readonly icon?: IconName
      readonly type?: string
      readonly mono?: boolean
      readonly inputMode?: string
      readonly min?: string
      readonly className?: string
      readonly reveal?: {
        readonly visible: boolean
        readonly onToggle: SettingsMessage
        readonly showLabel: string
        readonly hideLabel: string
      }
    }) =>
      h.label.class("settings-storage-field", options.className).children(
        h.span.class("settings-storage-label").children(options.label),
        h.div.class("settings-storage-control").children(
          options.icon === undefined ? null : Icon(h, options.icon, 13),
          h.input.class("settings-storage-input", options.reveal !== undefined && "settings-cloud-token-input", options.mono === true && "mono")
            .attrs({
              type: options.reveal !== undefined
                ? (options.reveal.visible ? "text" : "password")
                : (options.type ?? "text"),
              role: "textbox",
              placeholder: options.placeholder,
              "aria-label": options.label,
              autocomplete: "off",
              spellcheck: "false",
              ...(options.inputMode === undefined ? {} : { inputmode: options.inputMode }),
              ...(options.min === undefined ? {} : { min: options.min })
            })
            .value(options.value)
            .on("input", ({ value }) => SettingsMessage.UpdatedStorageField({ field: options.field, value })),
          options.reveal === undefined
            ? null
            : h.button.class("settings-cloud-reveal")
              .attrs({
                type: "button",
                "aria-label": options.reveal.visible ? options.reveal.hideLabel : options.reveal.showLabel,
                "aria-pressed": `${options.reveal.visible}`
              })
              .on("click", options.reveal.onToggle)
              .children(Icon(h, options.reveal.visible ? "eye" : "eyeOff", 14))
        )
      )

    const capabilities = hostCapabilities(host)
    const capabilityEntries: ReadonlyArray<readonly [string, boolean]> = [
      ["videoWs", capabilities.videoWs],
      ["wsInput", capabilities.wsInput],
      ["logs", capabilities.logs],
      ["logsWs", capabilities.logsWs],
      ["install", capabilities.install],
      ["config", capabilities.config],
      ["renameSession", capabilities.renameSession],
      ["recordings", capabilities.recordings],
      ["snapshot", capabilities.snapshot],
      ["wsRpc", capabilities.wsRpc],
      ["cloudShare", capabilities.cloudShare]
    ]

    const infoRow = (label: string, value: string) =>
      h.div.class("settings-row").children(
        h.div.class("settings-row-text").children(h.span.class("settings-row-label").children(label)),
        h.div.class("settings-row-control").children(h.span.class("settings-info-value", "mono").children(value))
      )

    const themeToggle = ThemeToggle(h, {
      key: "theme-toggle",
      props: {
        value: [model.themePreference],
        items: themePresets.map(({ value }) => ({ value }))
      },
      onEmit: {
        Toggled: ({ value }) => {
          const next = value[0]
          return next === undefined || next === model.themePreference
            ? undefined
            : SettingsMessage.PickedTheme({ preference: next })
        }
      },
      view: (toggleGroup) =>
        toggleGroup.root(
          h.div.class("segmented", "settings-presets", "theme-presets")
            .attr("aria-label", "Theme")
        ).children(
          themePresets.map(({ value, label, icon }) =>
            toggleGroup.item({
              element: h.button.class("segment", model.themePreference === value && "is-active"),
              value
            }).children(Icon(h, icon, 13), h.span.children(label))
          )
        )
    })

    return h.div.class("page", "settings-page").children(
      h.header.class("settings-header").children(
        h.div.class("settings-header-top").children(
          h.h1.class("page-title").children("Settings"),
          h.a.class("back-btn", "settings-back-btn").attrs({ href: AppRoute.Sessions.href({ params: { domain: activeDomain() } }), "aria-label": "Back to app" }).children(
            Icon(h, "arrowLeft", 14),
            "App"
          )
        ),
        h.p.class("page-sub").children("Host behavior, recording retention, and capabilities.")
      ),
      h.section.class("card", "settings-card").attr("aria-label", "Appearance").children(
        h.div.class("settings-card-head").children(
          h.div.class("settings-card-heading").children(
            h.h2.class("settings-card-title").children(Icon(h, "sun", 15), "Appearance"),
            h.p.class("settings-card-sub").children("Color theme for the viewer in this browser.")
          )
        ),
        h.div.class("settings-rows").children(
          h.div.class("settings-row").children(
            h.div.class("settings-row-text").children(
              h.span.class("settings-row-label").children("Theme"),
              h.p.class("settings-row-desc").children(
                "Match your operating system or force light or dark mode."
              )
            ),
            h.div.class("settings-row-control").children(themeToggle)
          )
        )
      ),
      h.section.class("card", "settings-card").attr("aria-label", "Sessions & Pool").children(
        h.div.class("settings-card-head").children(
          h.div.class("settings-card-heading").children(
            h.h2.class("settings-card-title").children(Icon(h, "layers", 15), "Sessions & Pool"),
            h.p.class("settings-card-sub").children(
              h.span.class("settings-host-name").children(hostName),
              h.span.class("sep").children(" · "),
              h.span.class("settings-host-url", "mono").children(hostUrl)
            )
          )
        ),
        !canEdit
          ? h.div.class("settings-notice").attr("role", "status").children(
            Icon(h, "server", 15),
            h.div.class("settings-notice-text").children(
              h.p.class("settings-notice-title").children(
                host === null ? "Host offline" : "Settings unavailable"
              ),
              h.p.class("settings-notice-body").children(
                host === null
                  ? "Connect to a mote host to manage its settings."
                  : "Could not load host settings. Check that the daemon is reachable and retry."
              )
            )
          )
          : [
            h.div.class("settings-rows").children(
              h.div.class("settings-row").children(
                h.div.class("settings-row-text").children(
                  h.span.class("settings-row-label").children("Max concurrent sessions"),
                  h.p.class("settings-row-desc").children(
                    "How many sessions can run on this host at once (1–16)."
                  )
                ),
                h.div.class("settings-row-control").children(
                  Stepper(h, {
                    label: "Maximum concurrent sessions",
                    value: `${maxSessions}`,
                    decrementLabel: "Decrease max sessions",
                    incrementLabel: "Increase max sessions",
                    decrementDisabled: saving || maxSessions <= 1,
                    incrementDisabled: saving || maxSessions >= 16,
                    onDecrement: SettingsMessage.AdjustedMaxSessions({ delta: -1 }),
                    onIncrement: SettingsMessage.AdjustedMaxSessions({ delta: 1 })
                  }),
                  feedback("maxSessions")
                )
              ),
              h.div.class("settings-row").children(
                h.div.class("settings-row-text").children(
                  h.span.class("settings-row-label").children("Default idle timeout"),
                  h.p.class("settings-row-desc").children(
                    "How long a new session can sit idle before it stops automatically."
                  )
                ),
                h.div.class("settings-row-control").children(
                  idleToggle,
                  feedback("defaultIdleTimeoutSec")
                )
              ),
              h.div.class("settings-row").children(
                h.div.class("settings-row-text").children(
                  h.span.class("settings-row-label").children("Warm simulator pool"),
                  h.p.class("settings-row-desc").children(
                    "Keep simulators booted in the background so new sessions start instantly (keep Off on laptops)"
                  )
                ),
                h.div.class("settings-row-control").children(
                  warmPoolToggle,
                  feedback("warmPoolSize")
                )
              )
            ),
            model.error === null || model.errorField === "recordingStorage"
              ? null
              : h.p.class("form-error", "settings-error").attr("role", "alert").children(model.error)
          ]
      ),
      canEdit
        ? h.section.class("card", "settings-card").attr("aria-label", "Recordings").children(
            h.div.class("settings-card-head").children(
              h.div.class("settings-card-heading").children(
                h.h2.class("settings-card-title").children(Icon(h, "film", 15), "Recordings"),
                h.p.class("settings-card-sub").children(
                  "Default capture quality and retention limits."
                )
              )
            ),
            h.div.class("settings-rows").children(
              h.div.class("settings-row").children(
                h.div.class("settings-row-text").children(
                  h.span.class("settings-row-label").attr("id", "settings-record-by-default-label")
                    .children("Record sessions by default"),
                  h.p.class("settings-row-desc").children(
                    "Start new sessions with MP4 video and an activity timeline enabled unless turned off."
                  )
                ),
                h.div.class("settings-row-control").children(
                  recordByDefaultSwitch,
                  feedback("recordByDefault")
                )
              ),
              h.div.class("settings-row").children(
                h.div.class("settings-row-text").children(
                  h.span.class("settings-row-label").children("Recording resolution"),
                  h.p.class("settings-row-desc").children(
                    "Resolution for recorded session videos. Original captures the device's native resolution."
                  )
                ),
                h.div.class("settings-row-control").children(
                  resolutionToggle,
                  feedback("recordingResolution")
                )
              ),
              h.div.class("settings-row").children(
                h.div.class("settings-row-text").children(
                  h.span.class("settings-row-label").children("Recording frame rate"),
                  h.p.class("settings-row-desc").children(
                    "Frames per second captured for recorded session videos."
                  )
                ),
                h.div.class("settings-row-control").children(
                  fpsToggle,
                  feedback("recordingFps")
                )
              ),
              h.div.class("settings-row").children(
                h.div.class("settings-row-text").children(
                  h.span.class("settings-row-label").attr("id", "settings-retention-label")
                    .children("Session retention"),
                  h.p.class("settings-row-desc").children(
                    "Screenshots and recordings older than this are deleted automatically. Choose Forever to keep everything."
                  )
                ),
                h.div.class("settings-row-control").children(
                  retentionToggle,
                  feedback("recordingRetentionDays")
                )
              ),
              h.div.class("settings-row").children(
                h.div.class("settings-row-text").children(
                  h.label.class("settings-row-label").attr("for", "settings-video-retention-input")
                    .children("Prune MP4s after (days)"),
                  h.p.class("settings-row-desc").children(
                    "Delete .mp4 videos after N days while keeping timeline, logs & thumbnails."
                  )
                ),
                h.div.class("settings-row-control").children(
                  h.div.class("settings-inline-input").style({ display: "flex", gap: "8px", alignItems: "center" }).children(
                    h.input.class("settings-number-input", "mono")
                      .attrs({
                        id: "settings-video-retention-input",
                        type: "number",
                        min: "0",
                        step: "1",
                        "aria-label": "Prune MP4s after (days)"
                      })
                      .style({ width: "76px" })
                      .prop("value", videoRetentionValue)
                      .disabled(saving)
                      .on("input", (event) =>
                        SettingsMessage.UpdatedVideoRetentionDraft({
                          value: event.value
                        })
                      ),
                    h.button.class("btn", "btn-outline")
                      .attrs({ type: "button" })
                      .disabled(saving)
                      .on("click", SettingsMessage.ClickedSaveVideoRetention())
                      .children("Save")
                  ),
                  feedback("videoRetentionDays")
                )
              )
            )
          )
        : null,
      host !== null
        ? h.section.class("card", "settings-card", "settings-storage-card").attr("aria-label", "Storage").children(
            h.div.class("settings-card-head").children(
              h.div.class("settings-card-heading").children(
                h.h2.class("settings-card-title").children(Icon(h, "database", 15), "Storage"),
                h.p.class("settings-card-sub").children(
                  "Local disk usage and optional S3-compatible object storage such as Cloudflare R2."
                )
              )
            ),
            h.div.class("settings-rows").children(
              storageStats !== null
                ? h.div.class("settings-row").attr("data-testid", "settings-storage-row").children(
                  h.div.class("settings-row-text").children(
                    h.span.class("settings-row-label").children("Local usage"),
                    h.p.class("settings-row-desc", "mono").children(
                      `${formatBytes(storageStats.videoBytes)} videos · ${formatBytes(storageStats.metadataBytes)} metadata`
                    )
                  ),
                  h.div.class("settings-row-control").children(
                    h.button.class("btn", "btn-outline")
                      .attrs({ type: "button", "aria-label": "Prune all videos" })
                      .disabled(model.pruningVideos || storageStats.videoCount === 0)
                      .on("click", SettingsMessage.ClickedPruneVideos())
                      .children(model.pruningVideos ? "Pruning…" : "Prune all videos"),
                    model.pruneFeedback !== null
                      ? h.span.class("settings-saved").attr("role", "status").children(model.pruneFeedback)
                      : null,
                    model.pruneError !== null
                      ? h.span.class("settings-error").attr("role", "alert").children(model.pruneError)
                      : null
                  )
                )
                : null,
              h.div.class("settings-row").children(
                h.div.class("settings-row-text").children(
                  h.span.class("settings-row-label").children("Storage backend"),
                  h.p.class("settings-row-desc").children(
                    "Keep recordings on this host, or upload completed MP4s and artifacts to S3 / R2."
                  )
                ),
                h.div.class("settings-row-control").children(storageTypeToggle)
              ),
              storageType === "s3"
                ? h.div.class("settings-storage-fields").children(
                  storageInput({
                    field: "endpoint",
                    label: "Endpoint",
                    value: storageEndpoint,
                    placeholder: "https://<account>.r2.cloudflarestorage.com",
                    icon: "globe",
                    mono: true,
                    className: "settings-storage-field-wide"
                  }),
                  storageInput({
                    field: "region",
                    label: "Region",
                    value: storageRegion,
                    placeholder: "auto",
                    icon: "mapPin",
                    mono: true
                  }),
                  storageInput({
                    field: "bucket",
                    label: "Bucket",
                    value: storageBucket,
                    placeholder: "mote-recordings",
                    icon: "database",
                    mono: true
                  }),
                  storageInput({
                    field: "prefix",
                    label: "Prefix",
                    value: storagePrefix,
                    placeholder: "recordings/",
                    icon: "folder",
                    mono: true
                  }),
                  storageInput({
                    field: "accessKeyId",
                    label: "Access key ID",
                    value: storageAccessKeyId,
                    placeholder: "Access key ID",
                    icon: "key",
                    mono: true
                  }),
                  storageInput({
                    field: "secretAccessKey",
                    label: "Secret access key",
                    value: model.storageSecretDraft,
                    placeholder: storageSecretPlaceholder,
                    icon: "lock",
                    mono: true,
                    reveal: {
                      visible: model.showStorageSecret,
                      onToggle: SettingsMessage.ToggledStorageSecretVisibility(),
                      showLabel: "Show secret access key",
                      hideLabel: "Hide secret access key"
                    }
                  }),
                  storageInput({
                    field: "publicUrl",
                    label: "Public URL (optional)",
                    value: storagePublicUrl,
                    placeholder: "https://pub-example.r2.dev",
                    icon: "link",
                    mono: true,
                    className: "settings-storage-field-wide"
                  }),
                  storageInput({
                    field: "localGracePeriodSec",
                    label: "Local grace period (seconds)",
                    value: storageGraceSec,
                    placeholder: "600",
                    icon: "clock",
                    type: "number",
                    mono: true,
                    inputMode: "numeric",
                    min: "0"
                  })
                )
                : h.p.class("settings-storage-local-note").children(
                  "Recordings stay on this host's disk. Choose S3 / R2 to upload finished recordings."
                ),
              h.div.class("settings-row").children(
                  h.div.class("settings-row-text").children(
                    h.span.class("settings-row-label").attr("id", "settings-upload-variants-label")
                      .children("Upload qualities"),
                    h.p.class("settings-row-desc").children(
                      "Copies made alongside the original for S3/R2 uploads and shared replays, so viewers can switch quality. Fewer means less storage."
                    )
                  ),
                  h.div.class("settings-row-control").children(uploadVariantsToggle)
                ),
              storageType === "s3"
                ? h.div.class("settings-row").children(
                  h.div.class("settings-row-text").children(
                    h.span.class("settings-row-label").attr("id", "settings-delete-local-label")
                      .children("Delete local files after upload"),
                    h.p.class("settings-row-desc").children(
                      "Remove local media once the upload succeeds. Local grace period controls how long files stay before cleanup."
                    )
                  ),
                  h.div.class("settings-row-control").children(deleteLocalSwitch)
                )
                : null,
              h.div.class("settings-storage-actions").children(
                h.button.class("btn", "btn-primary", "settings-storage-save")
                  .attrs({ type: "button" })
                  .disabled(saving)
                  .on("click", SettingsMessage.ClickedSaveStorage())
                  .children(Icon(h, "check", 13), saving ? "Saving…" : "Save storage"),
                feedback("recordingStorage")
              ),
              model.error !== null && model.errorField === "recordingStorage"
                ? h.p.class("form-error", "settings-error").attr("role", "alert").children(model.error)
                : null
            )
          )
        : null,
      h.section.class("card", "settings-card").attr("aria-label", "Host info").children(
        h.div.class("settings-card-head").children(
          h.div.class("settings-card-heading").children(
            h.h2.class("settings-card-title").children(Icon(h, "server", 15), "Host info"),
            h.p.class("settings-card-sub").children("Daemon version and negotiated API capabilities.")
          )
        ),
        h.div.class("settings-rows").children(
          infoRow("Host version", host === null ? "Not connected" : `v${host.version}`),
          infoRow("API version", host?.apiVersion === undefined ? "—" : `v${host.apiVersion}`),
          h.div.class("settings-row", "settings-capabilities-row").children(
            h.div.class("settings-row-text").children(
              h.span.class("settings-row-label").children("Capabilities")
            ),
            h.div.class("settings-row-control").children(
              h.div.class("cap-badges").children(
                capabilityEntries.map(([key, enabled]) => {
                  const label = capabilityLabel(key)
                  return h.span.key(key).class("cap-badge", enabled ? "is-on" : "is-off")
                    .attrs({ title: enabled ? `${label} supported` : `${label} not supported` })
                    .children(Icon(h, enabled ? "check" : "x", 10), label)
                })
              )
            )
          )
        )
      ),
      host !== null
        ? h.section.class("card", "settings-card").attr("aria-label", "Host Health & Recovery").children(
            h.div.class("settings-card-head").children(
              h.div.class("settings-card-heading").children(
                h.h2.class("settings-card-title").children(Icon(h, "activity", 15), "Host Health & Recovery"),
                h.p.class("settings-card-sub").children(
                  "Live resource vitals and remote recovery actions for the connected daemon."
                )
              )
            ),
            h.div.class("settings-rows").children(
              host.vitals !== undefined
                ? (() => {
                  const total = host.vitals.diskTotalBytes
                  const free = host.vitals.diskFreeBytes
                  const usedPct = total > 0 ? Math.min(100, Math.max(0, Math.round(((total - free) / total) * 100))) : 0
                  const diskTone = usedPct >= 90 ? "is-critical" : usedPct >= 75 ? "is-warn" : "is-normal"
                  const pressure = host.vitals.memoryPressure
                  const pressureTone = pressure === "critical"
                    ? "is-critical"
                    : pressure === "warn"
                    ? "is-warn"
                    : "is-normal"
                  return [
                    h.div.class("settings-row", "settings-disk-row").children(
                      h.div.class("settings-row-text").children(
                        h.span.class("settings-row-label").children("Disk free")
                      ),
                      h.div.class("settings-row-control", "settings-disk-control").children(
                        h.span.class("settings-info-value", "mono").children(
                          `${formatBytes(free)} of ${formatBytes(total)}`
                        ),
                        h.div.class("settings-disk-track").attrs({
                          role: "progressbar",
                          "aria-label": "Disk usage",
                          "aria-valuenow": `${usedPct}`,
                          "aria-valuemin": "0",
                          "aria-valuemax": "100"
                        }).children(
                          h.div.class("settings-disk-fill", diskTone).style({ width: `${usedPct}%` })
                        )
                      )
                    ),
                    h.div.class("settings-row").children(
                      h.div.class("settings-row-text").children(
                        h.span.class("settings-row-label").children("Memory pressure")
                      ),
                      h.div.class("settings-row-control").children(
                        h.span.class("settings-pressure-pill", pressureTone).children(pressure)
                      )
                    )
                  ]
                })()
                : null,
              h.div.class("settings-row").children(
                h.div.class("settings-row-text").children(
                  h.span.class("settings-row-label").children("Remote recovery"),
                  h.p.class("settings-row-desc").children(
                    "Reap stale clones and prune build cache, or restart the daemon process."
                  )
                ),
                h.div.class("settings-row-control", "settings-recovery-actions").children(
                  h.button.class("btn", "btn-outline", "settings-recovery-btn")
                    .attrs({ type: "button", "aria-label": "Recover host" })
                    .disabled(model.recoveringHost)
                    .on("click", SettingsMessage.ClickedRecoverHost())
                    .children(model.recoveringHost ? "Recovering…" : "Recover host"),
                  h.button.class("btn", "btn-outline", "settings-recovery-btn", "settings-recovery-btn-danger")
                    .attrs({ type: "button", "aria-label": "Restart daemon" })
                    .disabled(model.restartingHost)
                    .on("click", SettingsMessage.ClickedRestartHost())
                    .children(model.restartingHost ? "Restarting…" : "Restart daemon")
                )
              ),
              model.recoverFeedback !== null || model.recoverError !== null || model.restartFeedback !== null || model.restartError !== null
                ? h.div.class("settings-row").children(
                  h.div.class("settings-row-text").children(
                    model.recoverFeedback !== null
                      ? h.span.class("settings-feedback", "is-saved").attr("role", "status").children(model.recoverFeedback)
                      : null,
                    model.recoverError !== null
                      ? h.span.class("settings-error").attr("role", "alert").children(model.recoverError)
                      : null,
                    model.restartFeedback !== null
                      ? h.span.class("settings-feedback", "is-saving").attr("role", "status").children(model.restartFeedback)
                      : null,
                    model.restartError !== null
                      ? h.span.class("settings-error").attr("role", "alert").children(model.restartError)
                      : null
                  )
                )
                : null
            )
          )
        : null,
      h.section.class("card", "settings-card", "settings-storage-card").attr("aria-label", "Mote Cloud").children(
        h.div.class("settings-card-head").children(
          h.div.class("settings-card-heading").children(
            h.h2.class("settings-card-title").children(Icon(h, "globe", 15), "Mote Cloud"),
            h.p.class("settings-card-sub").children(
              capabilities.cloudShare
                ? "Configured on the host daemon. Optional browser overrides below."
                : [
                  "Optional self-hosted Cloudflare Worker for public ",
                  h.span.class("settings-cloud-code").children("/r/:id"),
                  " replay links."
                ]
            )
          ),
          capabilities.cloudShare
            ? h.span.class("settings-pressure-pill", "is-normal").children("Configured on host")
            : null
        ),
        h.div.class("settings-storage-fields").children(
          h.label.class("settings-storage-field").children(
            h.span.class("settings-storage-label").children("Cloud URL"),
            h.div.class("settings-storage-control").children(
              Icon(h, "globe", 13),
              h.input.class("settings-storage-input", "mono")
                .attrs({
                  type: "url",
                  placeholder: "https://cloud.mote.now",
                  "aria-label": "Cloud URL",
                  autocomplete: "off",
                  spellcheck: "false"
                })
                .value(cloudUrlValue)
                .on("input", ({ value }) => SettingsMessage.UpdatedCloudUrl({ value }))
            )
          ),
          h.label.class("settings-storage-field").children(
            h.span.class("settings-storage-label").children("Upload token"),
            h.div.class("settings-storage-control").children(
              Icon(h, "lock", 13),
              h.input.class("settings-storage-input", "mono")
                .attrs({
                  type: model.showCloudToken ? "text" : "password",
                  role: "textbox",
                  placeholder: cloudTokenPlaceholder,
                  "aria-label": "Upload token",
                  autocomplete: "off",
                  spellcheck: "false"
                })
                .value(model.cloudToken)
                .on("input", ({ value }) => SettingsMessage.UpdatedCloudToken({ value })),
              h.button.class("settings-cloud-reveal")
                .attrs({
                  type: "button",
                  "aria-label": model.showCloudToken ? "Hide upload token" : "Show upload token",
                  "aria-pressed": `${model.showCloudToken}`
                })
                .on("click", SettingsMessage.ToggledCloudTokenVisibility())
                .children(Icon(h, model.showCloudToken ? "eye" : "eyeOff", 14))
            )
          )
        ),
        h.div.class("settings-storage-actions").children(
          h.button.class("btn", "btn-primary", "settings-storage-save")
            .attrs({ type: "button" })
            .on("click", SettingsMessage.ClickedSaveCloud())
            .children(Icon(h, "check", 13), "Save cloud"),
          model.cloudSaved
            ? h.span.class("settings-feedback", "is-saved").attr("role", "status")
              .children(Icon(h, "check", 11), "Saved")
            : null
        )
      ),
      h.section.class("card", "settings-card").attr("aria-label", "This browser").children(
        h.div.class("settings-card-head").children(
          h.div.class("settings-card-heading").children(
            h.h2.class("settings-card-title").children(Icon(h, "globe", 15), "This browser"),
            h.p.class("settings-card-sub").children("Saved only in this browser.")
          )
        ),
        h.div.class("settings-rows").children(
          h.div.class("settings-row", "settings-identity-row").children(
            h.div.class("settings-row-text").children(
              h.label.class("settings-row-label").attr("for", "settings-host-nickname").children("Host nickname"),
              h.p.class("settings-row-desc").children(
                canRemoveHost ? `The name shown for ${hostUrl} in the host switcher.` : "Connect a remote host to name it."
              )
            ),
            h.div.class("settings-row-control", "settings-inline-form").children(
              h.div.class("settings-storage-control").children(Icon(h, "server", 13), h.input.class("settings-storage-input")
                .attrs({ id: "settings-host-nickname", type: "text", autocomplete: "off", spellcheck: "false", maxlength: "40" })
                .disabled(!canRemoveHost)
                .value(model.hostNicknameDraft ?? (canRemoveHost ? hostName : ""))
                .on("input", ({ value }) => SettingsMessage.UpdatedHostNickname({ value }))),
              h.button.class("btn", "btn-outline")
                .attrs({ type: "button", "aria-label": "Save host nickname" })
                .disabled(!canRemoveHost || model.hostNicknameDraft === null || model.hostNicknameDraft.trim() === "")
                .on("click", SettingsMessage.ClickedSaveHostNickname())
                .children("Save"),
              model.hostNicknameSaved
                ? h.span.class("settings-feedback", "is-saved").attr("role", "status").children(Icon(h, "check", 11), "Saved")
                : null
            )
          ),
          h.div.class("settings-row", "settings-identity-row").children(
            h.div.class("settings-row-text").children(
              h.label.class("settings-row-label").attr("for", "settings-client-label").children("Your name"),
              h.p.class("settings-row-desc").children(
                "Shown in session activity for your taps and typing, so you can tell people apart when several of you share a session."
              )
            ),
            h.div.class("settings-row-control", "settings-inline-form").children(
              h.div.class("settings-storage-control").children(Icon(h, "pencil", 13), h.input.class("settings-storage-input")
                .attrs({ id: "settings-client-label", type: "text", autocomplete: "off", maxlength: "40", placeholder: defaultClientLabel() })
                .value(model.clientLabelDraft ?? model.clientLabel)
                .on("input", ({ value }) => SettingsMessage.UpdatedClientLabel({ value }))),
              h.button.class("btn", "btn-outline")
                .attrs({ type: "button", "aria-label": "Save your name" })
                .disabled(model.clientLabelDraft === null)
                .on("click", SettingsMessage.ClickedSaveClientLabel())
                .children("Save"),
              model.clientLabelSaved
                ? h.span.class("settings-feedback", "is-saved").attr("role", "status").children(Icon(h, "check", 11), "Saved")
                : null
            )
          )
        )
      ),
      h.section.class("card", "settings-card", "settings-danger-card").attr("aria-label", "Danger zone").children(
        h.div.class("settings-card-head").children(
          h.div.class("settings-card-heading").children(
            h.h2.class("settings-card-title").children(Icon(h, "alertTriangle", 15), "Danger zone"),
            h.p.class("settings-card-sub").children("Remove this host from this browser. The daemon keeps running.")
          )
        ),
        h.div.class("settings-rows").children(
          h.div.class("settings-row", "settings-danger-row").children(
            h.div.class("settings-row-text").children(
              h.span.class("settings-row-label").children("Remove Host"),
              h.p.class("settings-row-desc").children(
                canRemoveHost
                  ? `Forget ${hostName} (${hostUrl}) and its saved token from this browser.`
                  : connection === null
                  ? "No host is currently selected."
                  : "The built-in localhost host can't be removed."
              )
            ),
            h.div.class("settings-row-control").children(
              model.confirmingDeleteHost && canRemoveHost
                ? h.div.class("settings-danger-confirm").children(
                  h.p.class("settings-danger-confirm-text").children(`Remove ${hostName}?`),
                  h.div.class("settings-danger-actions").children(
                    h.button.class("btn", "btn-outline")
                      .attrs({ type: "button" })
                      .on("click", SettingsMessage.CanceledDeleteHost())
                      .children("Cancel"),
                    h.button.class("btn", "btn-danger", "settings-danger-confirm-btn")
                      .attrs({ type: "button" })
                      .on("click", SettingsMessage.ConfirmedDeleteHost())
                      .children(Icon(h, "trash", 12), "Delete Host")
                  )
                )
                : h.button.class("btn", "btn-danger-soft", "settings-danger-btn")
                  .attrs({ type: "button", "aria-label": "Remove Host" })
                  .disabled(!canRemoveHost)
                  .on("click", SettingsMessage.ClickedDeleteHost())
                  .children(Icon(h, "trash", 13), "Remove Host")
            )
          )
        )
      ),
      EntryFooter(h)
    )
  }
})

/** The queries and Commands the settings page uses, over the `SimApi` from the App root. */
export const settingsPageLayer = Layer.mergeAll(
  GetHost.layer,
  GetHostConfig.layer,
  GetRecordingStorage.layer,
  UpdateHostConfig.layer,
  PruneVideos.layer,
  RecoverHost.layer,
  RestartHost.layer,
  SwitchHost.layer,
  Wait.layer
)

export const SettingsPage = SettingsPageNoDeps.pipe(Component.provide(settingsPageLayer))
