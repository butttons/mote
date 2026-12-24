/**
 * Expo-style Recorded Session Video Player (`/app/recordings/:id?t=<sec>`):
 * - Single-row 64px desktop header (`← Recordings`, divider, title, inline
 *   monochrome agent/device/GitHub badges, recorded timestamp + duration, and
 *   uniform muted expiry label)
 * - Portrait `<video>` stage with ZERO overlay controls
 * - Full-width custom scrubber below video with blue progress fill, white-ring
 *   playhead, clickable marker cluster pills (gray normal, red error, blue
 *   active) and tenths-timestamp hover/click popover on desktop
 * - Toolbar directly below scrubber: Play/Pause left; playback settings gear
 *   (speed, quality, overlays), `m:ss / m:ss`, Download `.mp4`, Copy timestamp
 *   link (`?t=`) right
 * - Synced Activity rail on desktop right sidebar (and compact synced list
 *   below on mobile) highlighting the current marker (`aria-current="true"`)
 *   and auto-scrolling during playback.
 */
import { Effect, Layer, Schema } from "effect"
import { AsyncResult } from "effect/reactivity"
import { Command, Component, Head, Mount, UiSchema } from "effect/ui"
import { Html, HtmlSubscription } from "effect/ui/html"
import { makeTabs, Popover, Toolbar } from "effect/ui/kit"
import { trackEvent, trackOnce } from "../analytics.ts"
import { CopyText, DeleteRecordingVideo, RetryRecordingUpload, Wait } from "../api/commands.ts"
import { ScreenshotLightbox, type ScreenshotLightboxItem } from "../components/ScreenshotLightbox.ts"
import {
  type CloudReplayData,
  cloudDomainOf,
  getCloudToken,
  getCloudUrl,
  GetCloudReplay,
  isCloudShareConfigured,
  clearStoredShare,
  DeleteShare,
  readStoredShare,
  ShareRecording,
  StoredShare,
  writeStoredShare
} from "../api/cloudReplay.ts"
import {
  activeDomain,
  artifactThumbnailUrl,
  getActiveHost,
  LOCALHOST_HOST,
  mediaUrl,
  normalizeHostUrl,
  recordingThumbnailUrl,
  recordingVideoUrl
} from "../api/host.ts"
import { GetHost, GetRecording, GetSessionVitals, LiveActivity, LiveScreenshots, LiveSession } from "../api/queries.ts"
import {
  activeMarkerIndex,
  AttachRecordingScrubber,
  AttachRecordingVideo,
  AutoScrollMarker,
  clusterMarkers,
  collapseMissedFindProbes,
  computeInstallSpans,
  computeThinkingSpans,
  reattributeViewerMarkers,
  controlRecordingVideo,
  formatThinkingDuration,
  groupActivityMarkers,
  type MarkerCluster
} from "../api/recordingPlayer.ts"
import { hostCapabilities, isLandscapeOrientation, isNotFoundApiError, isUnauthorizedApiError } from "../domain.ts"
import type {
  ActivityEntry,
  ApiError,
  HostConnection,
  RecordingDetail,
  RecordingMarker,
  RecordingMeta,
  Screenshot,
  Session,
  VitalsSample
} from "../domain.ts"
import { AppRoute } from "../routes.ts"
import { DESKTOP_DEFAULT_ZOOM } from "../viewport.ts"
import {
  activeRecordingOverlayItems,
  INTERACTION_OVERLAY_DURATION_MS,
  INTERACTION_OVERLAY_LEAD_IN_SEC,
  INTERACTION_OVERLAY_TRAIL_SEC,
  InteractionOverlay,
  StageStatusPills
} from "../components/InteractionOverlay.ts"
import {
  PLAYBACK_QUALITIES,
  PlaybackMenu,
  PlaybackQuality,
  readStoredQuality,
  storeQuality,
  withPlaybackQuality
} from "../components/PlaybackMenu.ts"
import { AgentBadge, DeviceBadge, GitBadge, StorageStateBadge } from "../ui/badges.ts"
import { Icon } from "../ui/icons.ts"
import { resolvePlaybackOrientation } from "../ui/framebufferRotation.ts"
import { PhoneLoadingScreen } from "../ui/phoneLoading.ts"
import { Stepper } from "../ui/stepper.ts"
import { VitalsPanel } from "../ui/vitalsChart.ts"
import { ActivityIcon, formatInteractionDuration, getInteractionLevel } from "../ui/activity.ts"
import {
  EmptyState,
  computeMarkerTiming,
  formatDelta,
  formatDurationClock,
  formatSpan,
  formatExpiry,
  formatRecordedAt,
  formatTenthsClock,
  isFoldableDeviceName,
  isTabletDeviceName,
  timeOfDay
} from "../ui/parts.ts"

export { getInteractionLevel } from "../ui/activity.ts"

export class ControlVideoCommand extends Command.Service<ControlVideoCommand>()("mote/ControlVideoCommand", {
  args: {
    recordingId: Schema.String,
    action: Schema.Literals(["play", "pause", "toggle", "seek", "rate", "smartSpeed"]),
    value: Schema.optional(Schema.Number),
    flag: Schema.optional(Schema.Boolean)
  },
  success: Schema.Boolean
}) {
  static readonly layer = this.toLayer(
    Effect.succeed(({ recordingId, action, value, flag }: {
      readonly recordingId: string
      readonly action: "play" | "pause" | "toggle" | "seek" | "rate" | "smartSpeed"
      readonly value?: number | undefined
      readonly flag?: boolean | undefined
    }) =>
      Effect.sync(() =>
        controlRecordingVideo(recordingId, (handle) => {
          if (action === "play") handle.play()
          else if (action === "pause") handle.pause()
          else if (action === "toggle") handle.togglePlay()
          else if (action === "seek" && value !== undefined) handle.seek(value)
          else if (action === "rate" && value !== undefined) handle.setRate(value)
          else if (action === "smartSpeed" && flag !== undefined) handle.setSmartSpeed(flag)
        })
      )
    )
  )
}

export const PlayerTab = Schema.Literals(["activity", "screenshots", "performance"])
export type PlayerTab = typeof PlayerTab.Type
const PlayerTabs = makeTabs({ value: PlayerTab })
export const ZOOM_MIN = 50
export const ZOOM_MAX = 150
export const ZOOM_STEP = 25

export const RecordingPlayerMessage = UiSchema.TaggedEnum({
  PickedTab: { tab: PlayerTab },
  VideoMetadata: { duration: Schema.Number },
  VideoTimeUpdate: { currentTime: Schema.Number, duration: Schema.Number, smartBoosting: Schema.Boolean },
  VideoBufferUpdate: { buffered: Schema.Number, duration: Schema.Number },
  VideoBuffering: { buffering: Schema.Boolean },
  VideoPlayed: {},
  VideoPaused: {},
  VideoEnded: { duration: Schema.Number },
  VideoError: {},
  ClickedPlayToggle: {},
  SeekedTo: { seconds: Schema.Number },
  ScrubStarted: { seconds: Schema.Number },
  ScrubMoved: { seconds: Schema.Number },
  ScrubEnded: {},
  ToggledSpeedMenu: {},
  ClosedSpeedMenu: {},
  PickedSpeed: { speed: Schema.Number },
  PickedQuality: { quality: PlaybackQuality },
  ToggledSmartSpeed: {},
  HoveredCluster: { clusterId: Schema.NullOr(Schema.String) },
  ClickedCluster: { clusterId: Schema.String, seconds: Schema.Number },
  ToggledFailedOnly: {},
  OpenedLightbox: { id: Schema.String },
  ClosedLightbox: {},
  ToggledFindGroup: { groupId: Schema.String },
  ClickedMarker: { index: Schema.Number, seconds: Schema.Number },
  ClickedCopyLink: {},
  CopiedLink: { ok: Schema.Boolean, label: Schema.String },
  ExpiredNotice: { seq: Schema.Number },
  ExpiredMarkerFlash: { seq: Schema.Number },
  ToggledOverlays: {},
  ClickedZoomIn: {},
  ClickedZoomOut: {},
  ClickedZoomReset: {},
  ControlledVideo: {},
  RequestedShareOpen: {},
  RequestedShareClose: {},
  ClickedCreateShare: {},
  ClickedCopyShare: {},
  CopiedShare: { ok: Schema.Boolean, seq: Schema.Number },
  ClickedDeleteVideo: {},
  ClickedRetryUpload: {},
  RetriedUpload: { error: Schema.NullOr(Schema.String) },
  SucceededDeleteVideo: { freedBytes: Schema.Number },
  FailedDeleteVideo: { reason: Schema.String },
  ShareSucceeded: { share: StoredShare },
  ShareFailed: { reason: Schema.String },
  ShareCopyReset: { seq: Schema.Number },
  ClickedDeleteShare: {},
  DeletedShare: {},
})
export type RecordingPlayerMessage = typeof RecordingPlayerMessage.Type

const Notice = Schema.Struct({ text: Schema.String, tone: Schema.Literals(["ok", "error"]), seq: Schema.Number })

export const RecordingPlayerMode = Schema.Literals(["host", "cloud"])
export type RecordingPlayerMode = typeof RecordingPlayerMode.Type

const RecordingPlayerProps = Schema.Struct({
  id: Schema.String,
  initialTime: Schema.NullOr(Schema.Number),
  mode: Schema.optional(RecordingPlayerMode),
  cloudUrl: Schema.optional(Schema.NullOr(Schema.String))
})

const RecordingPlayerModel = Schema.Struct({
  tab: PlayerTab,
  zoom: Schema.Number,
  playing: Schema.Boolean,
  currentTime: Schema.Number,
  duration: Schema.Number,
  buffered: Schema.Number,
  buffering: Schema.Boolean,
  speed: Schema.Number,
  smartSpeed: Schema.Boolean,
  smartBoosting: Schema.Boolean,
  speedMenuOpen: Schema.Boolean,
  quality: PlaybackQuality,
  scrubbing: Schema.Boolean,
  hoveredClusterId: Schema.NullOr(Schema.String),
  pinnedClusterId: Schema.NullOr(Schema.String),
  failedOnly: Schema.Boolean,
  expandedFindGroups: Schema.Array(Schema.String),
  overlaysEnabled: Schema.Boolean,
  markerFlash: Schema.NullOr(Schema.Struct({ index: Schema.Number, seq: Schema.Number })),
  videoError: Schema.Boolean,
  shareOpen: Schema.Boolean,
  shareStatus: Schema.Literals(["idle", "sharing"]),
  share: Schema.NullOr(StoredShare),
  shareError: Schema.NullOr(Schema.String),
  shareCopied: Schema.Boolean,
  shareConfirmDelete: Schema.Boolean,
  shareDeleting: Schema.Boolean,
  deletingVideo: Schema.Boolean,
  videoDeleted: Schema.Boolean,
  shareSeq: Schema.Number,
  notice: Schema.NullOr(Notice),
  lightboxShotId: Schema.NullOr(Schema.String)
})
type Model = typeof RecordingPlayerModel.Type

const markerAction = (marker: RecordingMarker): string => {
  const kind = marker.kind.trim().toLowerCase()
  if (kind === "snapshot" || kind === "session") {
    const verb = marker.label.trim().split(/\s+/)[0]?.toLowerCase()
    if (verb === "wait" || verb === "find" || verb === "diff") return verb
  }
  return marker.kind
}

const artifactFilename = (raw: string): string => {
  const withoutQuery = raw.trim().split(/[?#]/)[0] ?? ""
  const last = withoutQuery.split("/").filter((part) => part !== "").pop() ?? ""
  try {
    return decodeURIComponent(last)
  } catch {
    return last
  }
}

const screenshotForMarker = (
  marker: RecordingMarker,
  shots: ReadonlyArray<Screenshot>
): Screenshot | undefined => {
  if (marker.kind.trim().toLowerCase() !== "screenshot") return undefined
  const artifact = marker.artifact?.trim() ?? ""
  if (artifact !== "") {
    const filename = artifactFilename(artifact)
    const match = shots.find((shot) =>
      shot.name === filename || artifactFilename(shot.url ?? "") === filename
    )
    if (match !== undefined) return match
  }
  return shots.find((shot) => marker.label.includes(shot.name))
}
const resolvedDuration = (model: Model, detail: RecordingDetail | null): number => {
  if (model.duration > 0) return model.duration
  if (detail !== null && detail.recording.durationSec > 0) return detail.recording.durationSec
  return 0
}

export const activityTimelineMarkers = (
  activity: ReadonlyArray<ActivityEntry>,
  startedAt: number
): ReadonlyArray<RecordingMarker> =>
  activity
    .toSorted((a, b) => a.at - b.at)
    .map((entry) => {
      const summary = [entry.command, entry.ref, entry.args]
        .filter((part): part is string => part !== undefined && part !== "")
        .join(" ")
      const label = entry.command.trim().toLowerCase() === "find" && entry.detail.trim() !== ""
        ? entry.detail
        : summary
      return {
        t: Math.max(0, (entry.at - (Number.isFinite(startedAt) ? startedAt : entry.at)) / 1000),
        kind: entry.kind,
        label: label === "" ? entry.detail : label,
        ok: entry.status !== "failed" && entry.status !== "error",
        ...(entry.durationMs !== null ? { durationMs: entry.durationMs } : {}),
        ...(entry.error !== undefined ? { error: entry.error } : {}),
        ...(entry.geometry !== undefined ? { geometry: entry.geometry } : {})
      }
    })

export const fallbackSessionDetail = (
  session: Session,
  activity: ReadonlyArray<ActivityEntry>,
  vitals: ReadonlyArray<VitalsSample> = []
): RecordingDetail => {
  const markers = activityTimelineMarkers(activity, session.startedAt)
  const elapsedSec = session.endedAt === null ? 0 : Math.max(0, (session.endedAt - session.startedAt) / 1000)
  const durationSec = Math.max(elapsedSec, markers.reduce((max, marker) => Math.max(max, marker.t), 0))
  const recording: RecordingMeta = {
    id: session.id,
    sessionId: session.id,
    name: session.name,
    platform: session.platform,
    device: session.device.name,
    ...(session.agent !== undefined ? { agent: session.agent } : {}),
    ...(session.gitCommit !== undefined ? { gitCommit: session.gitCommit } : {}),
    ...(session.gitBranch !== undefined ? { gitBranch: session.gitBranch } : {}),
    ...(session.url !== undefined ? { url: session.url } : {}),
    recordedAt: session.startedAt,
    durationSec,
    expiresAt: null,
    markerCount: markers.length,
    hasVideo: false,
    hasThumbnail: false
  }
  // The host keeps an unrecorded session's samples in memory (absolute times); rebase onto the timeline.
  const rebased = vitals
    .filter((sample) => sample.t >= session.startedAt)
    .map((sample) => ({ ...sample, t: sample.t - session.startedAt }))
  return rebased.length > 0 ? { recording, markers, vitals: rebased } : { recording, markers }
}

type DetailQueryResults = {
  readonly recording: AsyncResult.AsyncResult<RecordingDetail, unknown>
  readonly session: AsyncResult.AsyncResult<Session, unknown>
  readonly activity: AsyncResult.AsyncResult<ReadonlyArray<ActivityEntry>, unknown>
  readonly vitals: AsyncResult.AsyncResult<ReadonlyArray<VitalsSample>, unknown>
  readonly cloudReplay: AsyncResult.AsyncResult<CloudReplayData, unknown>
}

const detailFromQueries = (queries: DetailQueryResults): RecordingDetail | null => {
  if (AsyncResult.isSuccess(queries.cloudReplay)) {
    return { recording: queries.cloudReplay.value.recording, markers: queries.cloudReplay.value.markers }
  }
  if (AsyncResult.isSuccess(queries.recording)) return queries.recording.value
  if (!AsyncResult.isSuccess(queries.session)) return null
  return fallbackSessionDetail(
    queries.session.value,
    AsyncResult.isSuccess(queries.activity) ? queries.activity.value : [],
    AsyncResult.isSuccess(queries.vitals) ? queries.vitals.value : []
  )
}

/** Scales wall-clock marker seconds onto a VFR-shortened video timeline. */
export const markerVideoTimeScale = (videoDuration: number, metaDurationSec: number): number =>
  videoDuration > 0 && metaDurationSec > 0 && Math.abs(videoDuration - metaDurationSec) > 0.5
    ? videoDuration / metaDurationSec
    : 1

export const scaleMarkersForVideo = (
  markers: ReadonlyArray<RecordingMarker>,
  scale: number
): ReadonlyArray<RecordingMarker> =>
  scale === 1
    ? markers
    : markers.map((marker) => ({
      ...marker,
      t: marker.t * scale,
      ...(typeof marker.durationMs === "number" ? { durationMs: marker.durationMs * scale } : {})
    }))


const flash = (model: Model, text: string, tone: "ok" | "error") => {
  const seq = (model.notice?.seq ?? 0) + 1
  return {
    notice: { text, tone, seq },
    wait: Wait.make({ ms: 2600 }).pipe(Command.map(() => RecordingPlayerMessage.ExpiredNotice({ seq })))
  }
}

export const buildTimestampLink = (id: string, seconds: number, origin?: string): string => {
  const t = Math.max(0, Math.round(seconds * 10) / 10)
  const path = AppRoute.Recording.href({ params: { domain: activeDomain(), id }, search: { t } })
  const base = origin ?? (typeof window === "undefined" ? "" : window.location.origin)
  return base === "" || base === "null" ? path : `${base}${path}`
}

export const buildSharedTimestampLink = (
  id: string,
  seconds: number,
  origin?: string,
  cloudUrl?: string | null
): string => {
  const t = Math.max(0, Math.round(seconds * 10) / 10)
  const path = AppRoute.SharedReplay.href({
    params: { domain: cloudDomainOf(cloudUrl ?? ""), id },
    search: { t }
  })
  const base = origin ?? (typeof window === "undefined" ? "" : window.location.origin)
  return base === "" || base === "null" ? path : `${base}${path}`
}

/** 2-column loading skeleton matching the player shell (zero layout shift). */
export const RecordingLoadingSkeleton = <M>(h: Html.H<M>) =>
  h.div.class("page", "player-page", "is-loading").attr("aria-busy", "true").attrs({
    role: "status",
    "aria-label": "Loading recording"
  }).children(
    h.header.class("player-header", "player-skeleton-header").children(
      h.div.class("player-header-left").children(
        h.span.class("skeleton-block", "sk-back"),
        h.div.class("player-skeleton-heading").children(
          h.span.class("skeleton-block", "sk-title"),
          h.span.class("skeleton-block", "sk-badges")
        )
      ),
      h.div.class("player-header-right", "player-skeleton-meta").children(
        h.span.class("skeleton-block", "sk-meta-wide"),
        h.span.class("skeleton-block", "sk-meta-short")
      )
    ),
    h.div.class("player-body", "player-skeleton-body").children(
      h.section.class("player-main").children(
        h.div.class("player-stage").children(
          h.div.class("player-video-frame", "player-skeleton-phone").children(
            PhoneLoadingScreen(h)
          )
        ),
        h.div.class("player-controls-dock", "player-skeleton-dock", "scrubber-skeleton").children(
          h.div.class("scrubber-markers", "player-skeleton-markers").children(
            h.span.class("skeleton-block", "sk-marker-dot"),
            h.span.class("skeleton-block", "sk-marker-dot"),
            h.span.class("skeleton-block", "sk-marker-dot")
          ),
          h.div.class("scrubber-track", "player-skeleton-track").children(
            h.div.class("scrubber-rail").children(
              h.span.class("skeleton-block", "player-skeleton-rail")
            )
          ),
          h.div.class("player-toolbar").children(
            h.div.class("player-toolbar-left").children(
              h.span.class("skeleton-block", "sk-play-btn"),
              h.span.class("skeleton-block", "sk-time")
            ),
            h.div.class("player-toolbar-right").children(
              h.span.class("skeleton-block", "sk-toolbar-btn"),
              h.span.class("skeleton-block", "sk-toolbar-btn"),
              h.span.class("skeleton-block", "sk-toolbar-btn")
            )
          )
        )
      ),
      h.aside.class("player-rail").attr("aria-label", "Inspector").children(
        h.div.class("inspector-tabs").children(
          h.div.class("tabs").children(
            h.span.class("skeleton-block", "sk-tab", "is-active"),
            h.span.class("skeleton-block", "sk-tab")
          ),
          h.div.class("inspector-panel").children(
            h.div.class("player-skeleton-rows").children(
              Array.from({ length: 8 }, (_, index) =>
                h.div.key(`skeleton-row-${index}`).class("player-skeleton-row").children(
                  h.span.class("skeleton-block", "sk-row-icon"),
                  h.div.class("player-skeleton-row-text").children(
                    h.span.class("skeleton-block", "sk-row-label", index % 3 === 0 && "is-short"),
                    h.span.class("skeleton-block", "sk-row-kind")
                  ),
                  h.span.class("skeleton-block", "sk-row-time")
                )
              )
            )
          )
        )
      )
    )
  )

const apiErrorOf = <A>(result: AsyncResult.AsyncResult<A, ApiError>): ApiError | null => {
  if (!AsyncResult.isFailure(result)) return null
  const error = AsyncResult.error(result)
  return error._tag === "Some" ? error.value : null
}

const recordingMissing = (result: AsyncResult.AsyncResult<RecordingDetail, ApiError>): boolean => {
  const error = apiErrorOf(result)
  return error !== null && isNotFoundApiError(error)
}

const RecordingErrorState = <M extends RecordingPlayerMessage>(
  h: Html.H<M>,
  options: {
    readonly title: string
    readonly body: string
    readonly cloud?: boolean
    readonly backPrimary?: boolean
  }
) =>
  h.div.class("page", "player-page").children(
    h.div.class("card", "empty-card", "error-card").attr("role", "alert").children(
      EmptyState(h, {
        icon: "film",
        title: options.title,
        body: options.body
      }),
      h.div.class("empty-actions").children(
        h.a.class("btn", options.backPrimary === true ? "btn-primary" : "btn-outline")
          .attrs({ href: AppRoute.Recordings.href({ params: { domain: activeDomain() } }) })
          .children(Icon(h, "arrowLeft", 14), "Back to Recordings"),
        options.cloud === true
          ? h.a.class("btn", "btn-outline").attrs({ href: AppRoute.Sessions.href({ params: { domain: activeDomain() } }) })
            .children(Icon(h, "arrowUpRight", 14), "Open Mote")
          : null
      )
    )
  )

const recordingErrorCopy = (id: string, hostName: string, error: ApiError | null) => {
  if (error !== null && isNotFoundApiError(error)) {
    return {
      title: "Recording not found",
      body: `Recording ${id} does not exist on ${hostName}, or it may have been deleted or expired.`,
      missing: true
    }
  }
  if (error !== null && isUnauthorizedApiError(error)) {
    return {
      title: "Host unauthorized",
      body: `The host ${hostName} rejected the saved credentials. Update the host token in the host switcher to view recording ${id}.`,
      missing: false
    }
  }
  if (error === null || error.status === undefined) {
    return {
      title: "Host unreachable",
      body: `Couldn't reach ${hostName} to load recording ${id}. Check that the host is running and try again.`,
      missing: false
    }
  }
  return {
    title: "Couldn't load recording",
    body: `The host ${hostName} could not load recording ${id}.`,
    missing: false
  }
}

export const RecordingPlayerPageNoDeps = Html.component({
  name: "RecordingPlayerPage",
  props: RecordingPlayerProps,
  model: RecordingPlayerModel,
  message: RecordingPlayerMessage,
  queries: {
    host: { query: GetHost, args: ({ props }) => props.mode === "cloud" ? undefined : {} },
    recording: { query: GetRecording, args: ({ props }) => props.mode === "cloud" ? undefined : { id: props.id } },
    session: {
      query: LiveSession,
      args: ({ props, queries }) =>
        props.mode !== "cloud" && recordingMissing(queries.recording) ? { id: props.id } : undefined
    },
    activity: {
      query: LiveActivity,
      args: ({ props, queries }) =>
        props.mode !== "cloud" && recordingMissing(queries.recording) && AsyncResult.isSuccess(queries.session)
          ? { id: props.id }
          : undefined
    },
    screenshots: {
      query: LiveScreenshots,
      args: ({ props, queries }) =>
        props.mode !== "cloud" && recordingMissing(queries.recording) && AsyncResult.isSuccess(queries.session)
          ? { id: props.id }
          : undefined
    },
    vitals: {
      query: GetSessionVitals,
      args: ({ props, queries }) =>
        props.mode !== "cloud" && recordingMissing(queries.recording) && AsyncResult.isSuccess(queries.session)
          ? { id: props.id }
          : undefined
    },
    cloudReplay: {
      query: GetCloudReplay,
      args: ({ props }) =>
        props.mode === "cloud"
          ? { id: props.id, cloudUrl: props.cloudUrl ?? "" }
          : undefined
    }
  }
}).make({
  init: ($): Model => ({
    tab: "activity",
    zoom: DESKTOP_DEFAULT_ZOOM, // The replay frame is sized to fit the viewport (CSS), so it starts at 100% everywhere.
    playing: false,
    currentTime: $.props.initialTime !== null && Number.isFinite($.props.initialTime) && $.props.initialTime > 0
      ? $.props.initialTime
      : 0,
    duration: 0,
    buffered: 0,
    buffering: false,
    speed: 1,
    smartSpeed: false,
    smartBoosting: false,
    speedMenuOpen: false,
    quality: readStoredQuality(),
    scrubbing: false,
    hoveredClusterId: null,
    pinnedClusterId: null,
    failedOnly: false,
    expandedFindGroups: [],
    overlaysEnabled: true,
    markerFlash: null,
    videoError: false,
    shareOpen: false,
    shareStatus: "idle",
    share: null,
    shareError: null,
    shareCopied: false,
    shareConfirmDelete: false,
    shareDeleting: false,
    deletingVideo: false,
    videoDeleted: false,
    shareSeq: 0,
    notice: null,
    lightboxShotId: null
  }),
  update: {
    PickedTab: ($, { tab }) => $.evolve({ tab }),
    VideoMetadata: ($, { duration }) =>
      $.evolve({
        duration,
        videoError: false,
        currentTime: (t) => (duration > 0 ? Math.min(duration, Math.max(0, t)) : t)
      }),
    VideoTimeUpdate: ($, { currentTime, duration, smartBoosting }) =>
      $.evolve({
        currentTime,
        duration: duration > 0 ? duration : $.model.duration,
        smartBoosting
      }),
    VideoBufferUpdate: ($, { buffered, duration }) =>
      $.evolve({
        buffered: duration > 0 ? Math.min(duration, Math.max(0, buffered)) : Math.max(0, buffered)
      }),
    VideoBuffering: ($, { buffering }) => $.evolve({ buffering }),
    VideoPlayed: ($) => {
      if ($.props.mode === "cloud") {
        trackOnce("replay_play:shared", "replay_play", { path: "/r", target: "shared" })
      }
      return $.evolve({ playing: true, pinnedClusterId: null, buffering: false })
    },
    VideoPaused: ($) => $.evolve({ playing: false, smartBoosting: false, buffering: false }),
    VideoEnded: ($, { duration }) =>
      $.evolve({
        playing: false,
        smartBoosting: false,
        buffering: false,
        currentTime: duration > 0 ? duration : $.model.currentTime
      }),
    VideoError: ($) => {
      if ($.model.quality !== "original") {
        storeQuality("original")
        const { notice, wait } = flash(
          $.model,
          "Only Source quality available for this recording",
          "error"
        )
        return $.evolve({
          quality: "original",
          videoError: false,
          buffering: false,
          notice
        }).run(wait)
      }
      return $.evolve({ videoError: true, playing: false, buffering: false })
    },
    ClickedPlayToggle: ($) =>
      $.evolve({ speedMenuOpen: false, pinnedClusterId: null }).run(
        ControlVideoCommand.make({ recordingId: $.props.id, action: "toggle" }).pipe(
          Command.map(() => RecordingPlayerMessage.ControlledVideo())
        )
      ),
    SeekedTo: ($, { seconds }) => {
      const detail = detailFromQueries($.queries)
      const dur = resolvedDuration($.model, detail)
      const clamped = dur > 0 ? Math.min(dur, Math.max(0, seconds)) : Math.max(0, seconds)
      return $.evolve({ currentTime: clamped, speedMenuOpen: false }).run(
        ControlVideoCommand.make({ recordingId: $.props.id, action: "seek", value: clamped }).pipe(
          Command.map(() => RecordingPlayerMessage.ControlledVideo())
        )
      )
    },
    ScrubStarted: ($, { seconds }) =>
      $.evolve({ scrubbing: true, currentTime: seconds, speedMenuOpen: false, pinnedClusterId: null }),
    ScrubMoved: ($, { seconds }) =>
      $.model.scrubbing ? $.evolve({ currentTime: seconds }) : $.model,
    ScrubEnded: ($) => $.evolve({ scrubbing: false }),
    ToggledSpeedMenu: ($) => $.evolve({ speedMenuOpen: (b) => !b }),
    ClosedSpeedMenu: ($) => $.evolve({ speedMenuOpen: false, pinnedClusterId: null }),
    PickedSpeed: ($, { speed }) =>
      $.evolve({ speed, speedMenuOpen: false }).run(
        ControlVideoCommand.make({ recordingId: $.props.id, action: "rate", value: speed }).pipe(
          Command.map(() => RecordingPlayerMessage.ControlledVideo())
        )
      ),
    PickedQuality: ($, { quality }) => {
      storeQuality(quality)
      return $.evolve({ quality, videoError: false, speedMenuOpen: false })
    },
    ToggledSmartSpeed: ($) => {
      const next = !$.model.smartSpeed
      return $.evolve({ smartSpeed: next }).run(
        ControlVideoCommand.make({ recordingId: $.props.id, action: "smartSpeed", flag: next }).pipe(
          Command.map(() => RecordingPlayerMessage.ControlledVideo())
        )
      )
    },
    HoveredCluster: ($, { clusterId }) => $.evolve({ hoveredClusterId: clusterId }),
    ClickedCluster: ($, { clusterId, seconds }) => {
      const detail = detailFromQueries($.queries)
      const dur = resolvedDuration($.model, detail)
      const clamped = dur > 0 ? Math.min(dur, Math.max(0, seconds)) : Math.max(0, seconds)
      return $.evolve({
        currentTime: clamped,
        pinnedClusterId: $.model.pinnedClusterId === clusterId ? null : clusterId,
        speedMenuOpen: false
      }).run(
        ControlVideoCommand.make({ recordingId: $.props.id, action: "seek", value: clamped }).pipe(
          Command.map(() => RecordingPlayerMessage.ControlledVideo())
        )
      )
    },
    ToggledFailedOnly: ($) => $.evolve({ failedOnly: (b) => !b }),
    OpenedLightbox: ($, { id }) => $.evolve({ lightboxShotId: id }),
    ClosedLightbox: ($) => $.evolve({ lightboxShotId: null }),
    ToggledFindGroup: ($, { groupId }) =>
      $.evolve({
        expandedFindGroups: (ids) =>
          ids.includes(groupId) ? ids.filter((id) => id !== groupId) : [...ids, groupId]
      }),
    ToggledOverlays: ($) => $.evolve({ overlaysEnabled: (b) => !b }),
    ClickedZoomIn: ($) => $.evolve({ zoom: Math.min(ZOOM_MAX, $.model.zoom + ZOOM_STEP) }),
    ClickedZoomOut: ($) => $.evolve({ zoom: Math.max(ZOOM_MIN, $.model.zoom - ZOOM_STEP) }),
    ClickedZoomReset: ($) => $.evolve({ zoom: 100 }),
    ClickedMarker: ($, { index, seconds }) => {
      const detail = detailFromQueries($.queries)
      const dur = resolvedDuration($.model, detail)
      const scale = detail === null ? 1 : markerVideoTimeScale($.model.duration, detail.recording.durationSec)
      const effective = seconds * scale
      const clamped = dur > 0 ? Math.min(dur, Math.max(0, effective)) : Math.max(0, effective)
      const seq = ($.model.markerFlash?.seq ?? 0) + 1
      return $.evolve({
        currentTime: clamped,
        speedMenuOpen: false,
        markerFlash: { index, seq }
      }).run(
        ControlVideoCommand.make({ recordingId: $.props.id, action: "seek", value: clamped }).pipe(
          Command.map(() => RecordingPlayerMessage.ControlledVideo())
        )
      ).run(
        Wait.make({ ms: INTERACTION_OVERLAY_DURATION_MS }).pipe(
          Command.map(() => RecordingPlayerMessage.ExpiredMarkerFlash({ seq }))
        )
      )
    },
    ExpiredMarkerFlash: ($, { seq }) =>
      $.model.markerFlash?.seq === seq ? $.evolve({ markerFlash: null }) : $.model,
    ClickedCopyLink: ($) => {
      const link = $.props.mode === "cloud"
        ? buildSharedTimestampLink($.props.id, $.model.currentTime, undefined, $.props.cloudUrl)
        : buildTimestampLink($.props.id, $.model.currentTime)
      const label = `link at ${formatTenthsClock($.model.currentTime)}`
      return $.run(
        CopyText.make({ text: link }).pipe(
          Command.map((ok) => RecordingPlayerMessage.CopiedLink({ ok, label }))
        )
      )
    },
    CopiedLink: ($, { ok, label }) => {
      const { notice, wait } = flash($.model, ok ? `Copied ${label}` : "Clipboard unavailable", ok ? "ok" : "error")
      return $.evolve({ notice }).run(wait)
    },
    ExpiredNotice: ($, { seq }) => ($.model.notice?.seq === seq ? $.evolve({ notice: null }) : $.model),
    RequestedShareOpen: ($) => {
      const hostInfo = AsyncResult.isSuccess($.queries.host) ? $.queries.host.value : null
      const host = hostInfo?.connection ?? getActiveHost() ?? LOCALHOST_HOST
      return $.evolve({
        shareOpen: true,
        shareError: null,
        share: $.model.share ?? readStoredShare(host.url, $.props.id)
      })
    },
    RequestedShareClose: ($) => $.evolve({ shareOpen: false, shareConfirmDelete: false }),
    ClickedDeleteShare: ($) => {
      const share = $.model.share
      if (share === null || $.model.shareDeleting) return $.model
      if (!$.model.shareConfirmDelete) return $.evolve({ shareConfirmDelete: true })
      const hostInfo = AsyncResult.isSuccess($.queries.host) ? $.queries.host.value : null
      const host = hostInfo?.connection ?? getActiveHost() ?? LOCALHOST_HOST
      return $.evolve({ shareDeleting: true, shareError: null }).run(
        DeleteShare.make({
          recordingId: $.props.id,
          replayId: share.id,
          host,
          cloudUrl: getCloudUrl(),
          token: getCloudToken(),
          hostCloudShare: hostCapabilities(hostInfo?.health ?? null).cloudShare
        }).pipe(
          Command.map((result): RecordingPlayerMessage => {
            if (result._tag === "Failed") return RecordingPlayerMessage.ShareFailed({ reason: result.reason })
            clearStoredShare(host.url, $.props.id)
            return RecordingPlayerMessage.DeletedShare()
          })
        )
      )
    },
    DeletedShare: ($) => $.evolve({ share: null, shareDeleting: false, shareConfirmDelete: false }),
    ClickedCreateShare: ($) => {
      if ($.model.shareStatus === "sharing") return $.model
      const hostInfo = AsyncResult.isSuccess($.queries.host) ? $.queries.host.value : null
      const host = hostInfo?.connection ?? getActiveHost() ?? LOCALHOST_HOST
      const hostCloudShare = hostCapabilities(hostInfo?.health ?? null).cloudShare
      return $.evolve({ shareStatus: "sharing", shareError: null }).run(
        ShareRecording.make({
          id: $.props.id,
          host,
          hostCloudShare,
          cloudUrl: getCloudUrl(),
          token: getCloudToken()
        }).pipe(
          Command.map((result): RecordingPlayerMessage => {
            if (result._tag === "Failed") return RecordingPlayerMessage.ShareFailed({ reason: result.reason })
            const share = { id: result.id, shareUrl: result.shareUrl, expiresAt: result.expiresAt, qualities: result.qualities }
            writeStoredShare(host.url, $.props.id, share)
            return RecordingPlayerMessage.ShareSucceeded({ share })
          })
        )
      )
    },
    ShareSucceeded: ($, { share }) => {
      trackEvent("replay_shared", { path: "/app", target: "full" })
      return $.evolve({ shareStatus: "idle", share, shareCopied: false })
    },
    ShareFailed: ($, { reason }) =>
      $.evolve({ shareStatus: "idle", shareDeleting: false, shareConfirmDelete: false, shareError: reason }),
    ClickedCopyShare: ($) => {
      const share = $.model.share
      if (share === null) return $.model
      const seq = $.model.shareSeq + 1
      return $.evolve({ shareSeq: seq }).run(
        CopyText.make({ text: share.shareUrl }).pipe(
          Command.map((ok) => RecordingPlayerMessage.CopiedShare({ ok, seq }))
        )
      )
    },
    CopiedShare: ($, { ok, seq }) => {
      if (!ok) return $.evolve({ shareError: "Clipboard blocked. Select the link and copy it manually." })
      return $.evolve({ shareCopied: true, shareError: null }).run(
        Wait.make({ ms: 2000 }).pipe(Command.map(() => RecordingPlayerMessage.ShareCopyReset({ seq })))
      )
    },
    ShareCopyReset: ($, { seq }) =>
      $.model.shareSeq === seq ? $.evolve({ shareCopied: false }) : $.model,
    ClickedDeleteVideo: ($) => {
      if ($.model.deletingVideo || $.model.videoDeleted) return $.model
      return $.evolve({ deletingVideo: true, notice: null }).run(
        DeleteRecordingVideo.make({ id: $.props.id }).pipe(
          Command.match({
            onSuccess: ({ freedBytes }) => RecordingPlayerMessage.SucceededDeleteVideo({ freedBytes }),
            onFailure: (error) => RecordingPlayerMessage.FailedDeleteVideo({ reason: error.reason })
          })
        )
      )
    },
    SucceededDeleteVideo: ($) => {
      const { notice, wait } = flash($.model, "Video removed to save space", "ok")
      return $.evolve({ deletingVideo: false, videoDeleted: true, playing: false, notice }).run(wait)
    },
    FailedDeleteVideo: ($, { reason }) => {
      const { notice, wait } = flash($.model, `Couldn't remove video: ${reason}`, "error")
      return $.evolve({ deletingVideo: false, notice }).run(wait)
    },
    ClickedRetryUpload: ($) =>
      $.run(
        RetryRecordingUpload.make({ id: $.props.id }).pipe(
          Command.match({
            onSuccess: () => RecordingPlayerMessage.RetriedUpload({ error: null }),
            onFailure: (error) => RecordingPlayerMessage.RetriedUpload({ error: error.reason })
          })
        )
      ),
    RetriedUpload: ($, { error }) => {
      const { notice, wait } = flash(
        $.model,
        error === null ? "Retrying upload…" : `Couldn't retry upload: ${error}`,
        error === null ? "ok" : "error"
      )
      return $.evolve({ notice }).run(wait)
    },
    ControlledVideo: ($) => $.model
  },
  subscriptions: ({ model, queries }) => {
    const detail = detailFromQueries(queries)
    const dur = resolvedDuration(model, detail)
    const hasVideo = detail !== null && detail.recording.hasVideo && !model.videoError
    return [
      HtmlSubscription.onDocument(
        "keydown",
        (payload) => {
          if (payload.defaultPrevented || payload.editable || payload.meta || payload.ctrl || payload.alt) {
            return undefined
          }
          if (model.lightboxShotId !== null) return undefined
          if (payload.key === "Escape" && (model.speedMenuOpen || model.pinnedClusterId !== null)) {
            return RecordingPlayerMessage.ClosedSpeedMenu()
          }
          if (!hasVideo) return undefined
          if (payload.key === " ") {
            return RecordingPlayerMessage.ClickedPlayToggle()
          }
          if (payload.key === "ArrowLeft") {
            return RecordingPlayerMessage.SeekedTo({ seconds: Math.max(0, model.currentTime - 5) })
          }
          if (payload.key === "ArrowRight") {
            return RecordingPlayerMessage.SeekedTo({ seconds: Math.min(dur || model.currentTime + 5, model.currentTime + 5) })
          }
          return undefined
        },
        { preventDefault: true }
      )
    ]
  },
  head: () => [Head.title("Recording")],
  view: (h, model) => {
    const cloudMode = h.props.mode === "cloud"
    const loading = () => RecordingLoadingSkeleton(h)
    if (cloudMode) {
      const cloudConnection: HostConnection = { name: "Mote Cloud", url: h.props.cloudUrl ?? "", token: "" }
      return AsyncResult.matchWithError(h.queries.cloudReplay, {
        onInitial: loading,
        onError: (error) =>
          isNotFoundApiError(error)
            ? RecordingErrorState(h, {
              title: "Recording not found",
              body: `Recording ${h.props.id} does not exist or the shared replay link has expired.`,
              cloud: true,
              backPrimary: true
            })
            : RecordingErrorState(h, {
              title: "Replay unavailable",
              body: error.reason,
              cloud: true
            }),
        onDefect: () =>
          RecordingErrorState(h, {
            title: "Replay unavailable",
            body: "This shared replay could not be loaded.",
            cloud: true
          }),
        onSuccess: ({ value }) =>
          PlayerView(
            h,
            model,
            { recording: value.recording, markers: value.markers },
            cloudConnection,
            h.props.initialTime,
            Date.now(),
            value.screenshots,
            true,
            {
              cloud: true,
              videoSrc: value.videoUrl,
              qualities: ["original", ...value.qualities.filter((q): q is PlaybackQuality =>
                (PLAYBACK_QUALITIES as ReadonlyArray<string>).includes(q))]
            }
          )
      })
    }
    const hostInfo = AsyncResult.isSuccess(h.queries.host) ? h.queries.host.value : null
    const connection = hostInfo?.connection ?? getActiveHost() ?? LOCALHOST_HOST
    // Where a share uploads to — explicit, never a hidden default. null = no Mote Cloud set up anywhere.
    const shareDestination = hostCapabilities(hostInfo?.health ?? null).cloudShare
      ? `Mote Cloud set up on ${connection.name.trim() !== "" ? connection.name.trim() : "this host"}`
      : isCloudShareConfigured()
      ? cloudDomainOf(getCloudUrl())
      : null
    const nowMs = hostInfo?.checkedAt ?? Date.now()
    const liveScreenshots = AsyncResult.isSuccess(h.queries.screenshots) ? h.queries.screenshots.value : []
    const hostName = connection.name.trim() !== ""
      ? connection.name.trim()
      : hostInfo?.health?.host ?? "the active host"
    const errorView = (error: ApiError | null) => {
      const copy = recordingErrorCopy(h.props.id, hostName, error)
      return RecordingErrorState(h, {
        title: copy.title,
        body: copy.body,
        backPrimary: copy.missing
      })
    }
    return AsyncResult.matchWithError(h.queries.recording, {
      onInitial: loading,
      onError: (error) => {
        if (!isNotFoundApiError(error)) return errorView(error)
        return AsyncResult.match(h.queries.session, {
          onInitial: loading,
          onFailure: () =>
            RecordingErrorState(h, {
              title: "Recording not found",
              body: `Recording ${h.props.id} does not exist on ${hostName}, or it may have been deleted or expired.`,
              backPrimary: true
            }),
          onSuccess: ({ value: session }) => {
            const activity = AsyncResult.isSuccess(h.queries.activity) ? h.queries.activity.value : []
            return PlayerView(
              h,
              model,
              fallbackSessionDetail(session, activity, AsyncResult.isSuccess(h.queries.vitals) ? h.queries.vitals.value : []),
              connection,
              h.props.initialTime,
              nowMs,
              liveScreenshots,
              false,
              { cloud: false, shareDestination }
            )
          }
        })
      },
      onDefect: () =>
        RecordingErrorState(h, {
          title: "Couldn't load recording",
          body: `Recording ${h.props.id} could not be loaded from ${hostName}.`,
          backPrimary: false
        }),
      onSuccess: ({ value: detail }) => {
        trackOnce(`recording_opened:${detail.recording.id}`, "recording_opened", {
          path: "/app",
          target: detail.recording.platform
        })
        return PlayerView(
          h,
          model,
          detail,
          connection,
          h.props.initialTime,
          nowMs,
          detail.screenshots ?? [],
          true,
          { cloud: false, shareDestination }
        )
      }
    })
  }
})

const formatShareExpiry = (expiresAt: string, nowMs: number): string => {
  const at = Date.parse(expiresAt)
  const days = Math.max(0, Math.ceil((at - nowMs) / 86_400_000))
  const date = new Date(at).toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric" })
  return `${date} · in ${days} day${days === 1 ? "" : "s"}`
}

const SharePopover = <M extends RecordingPlayerMessage>(
  h: Html.H<M>,
  model: Model,
  send: (message: RecordingPlayerMessage) => M,
  nowMs: number,
  destination: string | null
) => {
  const share = model.share
  const sharing = model.shareStatus === "sharing"
  const row = (label: string, value: string) =>
    h.div.class("share-pop-row").children(
      h.span.class("share-pop-row-label").children(label),
      h.span.class("share-pop-row-value").children(value)
    )
  return Popover(h, {
    key: "share-popover",
    props: { open: model.shareOpen, side: "top", align: "end", sideOffset: 8, collisionPadding: 12 },
    onEmit: {
      RequestedOpen: () => send(RecordingPlayerMessage.RequestedShareOpen()),
      RequestedClose: () => send(RecordingPlayerMessage.RequestedShareClose()),
      Settled: () => undefined
    },
    view: (popover) =>
      h.div.class("share-pop-host").children(
        popover.trigger({
          element: h.button.class("rail-btn", "share-btn", share !== null && "is-active")
            .attrs({ type: "button", "aria-label": share !== null ? "Shared · view link" : "Share", title: share !== null ? "Shared · view link" : "Share" })
        }).children(Icon(h, "share", 15)),
        popover.portal(h.div)?.children(
          popover.positioner(h.div.class("share-pop-positioner")).children(
            popover.popup(h.div.class("share-pop")).children(
              h.div.class("share-pop-head").children(
                popover.title(h.h2.class("share-pop-title")).children("Share replay"),
                popover.close(h.button.class("icon-btn", "round", "share-pop-close"))
                  .attrs({ "aria-label": "Close share" })
                  .children(Icon(h, "x", 13))
              ),
              share === null
                ? h.div.class("share-pop-body").children(
                  popover.description(h.p.class("share-pop-desc")).children(
                    destination === null
                      ? "No Mote Cloud is set up. Add a Mote Cloud URL and token in Settings › Cloud (or configure cloud sharing on the host) to create links."
                      : "Uploads this recording to Mote Cloud and creates an unlisted link. Anyone with the link can watch it."
                  ),
                  h.div.class("share-pop-rows").children(
                    row("Uploads to", destination ?? "Not set up"),
                    row("Visibility", "Unlisted · anyone with the link"),
                    row("Expires", "30 days after sharing"),
                    row("Includes", "Video in 4 qualities, activity, screenshots")
                  ),
                  h.button.class("btn", "btn-primary", "share-pop-create")
                    .attrs({ type: "button" })
                    .disabled(sharing || destination === null)
                    .on("click", send(RecordingPlayerMessage.ClickedCreateShare()))
                    .children(Icon(h, sharing ? "rotate" : "link", 13), sharing ? "Uploading…" : "Create link")
                )
                : h.div.class("share-pop-body").children(
                  popover.description(h.p.class("share-pop-desc")).children(
                    "Anyone with this link can watch the replay."
                  ),
                  h.div.class("share-pop-link").children(
                    h.input.class("share-pop-url", "mono")
                      .attrs({ type: "text", readonly: "", "aria-label": "Share link", value: share.shareUrl }),
                    h.button.class("btn", "btn-primary", "share-pop-copy", model.shareCopied && "is-copied")
                      .attrs({ type: "button" })
                      .on("click", send(RecordingPlayerMessage.ClickedCopyShare()))
                      .children(Icon(h, model.shareCopied ? "check" : "copy", 13), model.shareCopied ? "Copied" : "Copy")
                  ),
                  h.div.class("share-pop-rows").children(
                    row("Visibility", "Unlisted"),
                    row("Expires", formatShareExpiry(share.expiresAt, nowMs)),
                    row("Qualities", ["Source", ...share.qualities].join(" · "))
                  ),
                  h.div.class("share-pop-actions").children(
                    h.a.class("btn", "btn-outline")
                      .attrs({ href: share.shareUrl, target: "_blank", rel: "noopener" })
                      .children(Icon(h, "arrowUpRight", 13), "Open"),
                    h.button.class("btn", "btn-outline")
                      .attrs({ type: "button" })
                      .disabled(sharing)
                      .on("click", send(RecordingPlayerMessage.ClickedCreateShare()))
                      .children(Icon(h, "rotate", 13), sharing ? "Uploading…" : "New link")
                  ),
                  h.button.class("share-pop-delete", model.shareConfirmDelete && "is-confirming")
                    .attrs({ type: "button" })
                    .disabled(model.shareDeleting)
                    .on("click", send(RecordingPlayerMessage.ClickedDeleteShare()))
                    .children(
                      Icon(h, "trash", 12),
                      model.shareDeleting
                        ? "Deleting…"
                        : model.shareConfirmDelete
                        ? "Click again to delete this link"
                        : "Delete link"
                    )
                ),
              model.shareError === null
                ? null
                : h.p.class("share-pop-error").attr("role", "alert").children(model.shareError)
            )
          )
        )
      )
  })
}

const PlayerView = <M extends RecordingPlayerMessage>(
  h: Html.H<M>,
  model: Model,
  detail: RecordingDetail,
  connection: HostConnection,
  initialTime: number | null,
  nowMs: number,
  screenshots: ReadonlyArray<Screenshot>,
  hasRecording: boolean,
  options?: {
    readonly cloud?: boolean | undefined
    readonly videoSrc?: string | undefined
    readonly shareDestination?: string | null | undefined
    readonly qualities?: ReadonlyArray<PlaybackQuality> | undefined
  }
) => {
  const cloud = options?.cloud === true
  const shareDestination = options?.shareDestination ?? null
  const rec = detail.recording
  const markers = reattributeViewerMarkers(detail.markers, rec.agent)
  const showPerformance = !cloud || (detail.vitals?.length ?? 0) > 0
  const videoAvailable = rec.hasVideo && !model.videoDeleted
  const videoPlayable = videoAvailable && !model.videoError
  const thumbSrc = recordingThumbnailUrl(connection, rec.id)
  const duration = resolvedDuration(model, detail)
  const clampedTime = duration > 0 ? Math.min(duration, Math.max(0, model.currentTime)) : Math.max(0, model.currentTime)
  const progressRatio = duration > 0 ? Math.min(1, Math.max(0, clampedTime / duration)) : 0
  const progressPct = progressRatio * 100
  const bufferedRatio = duration > 0 ? Math.min(1, Math.max(0, model.buffered / duration)) : 0
  const markerScale = markerVideoTimeScale(model.duration, rec.durationSec)
  const effectiveMarkers = scaleMarkersForVideo(markers, markerScale)
  const hasAgentMarkers = effectiveMarkers.some((m) => m.actor === "agent")
  const effectiveAgent = rec.agent?.trim() ? rec.agent : (hasAgentMarkers ? "Agent" : rec.agent)
  const isManualOnly = !hasAgentMarkers && (!rec.agent || rec.agent.toLowerCase() === "manual")
  const thinkingSpans = isManualOnly ? [] : computeThinkingSpans(effectiveMarkers)
  const installSpans = computeInstallSpans(effectiveMarkers, duration)
  const activeThinkingSpan = thinkingSpans.find((span) => clampedTime >= span.start && clampedTime < span.end) ?? null
  const activeInstallSpan = installSpans.find((span) => clampedTime >= span.start && clampedTime < span.end) ?? null
  const agentThinkingSec = thinkingSpans.reduce((sum, span) => sum + span.duration, 0)
  const moteSec = markers.reduce((sum, marker) => {
    const ms = typeof marker.durationMs === "number" && Number.isFinite(marker.durationMs) ? Math.max(0, marker.durationMs) : 0
    return sum + ms
  }, 0) / 1000
  const activeIdx = activeMarkerIndex(effectiveMarkers, clampedTime)
  const collapsedMarkers = collapseMissedFindProbes(effectiveMarkers)
  const activeTimelineIdx = activeMarkerIndex(collapsedMarkers, clampedTime)
  const clusters = clusterMarkers(collapsedMarkers, duration)
  const baseVideoSrc = options?.videoSrc ?? recordingVideoUrl(connection, rec.id)
  const videoSrc = withPlaybackQuality(baseVideoSrc, model.quality)
  const expiryText = formatExpiry(rec.expiresAt, nowMs)
  const recordedText = formatRecordedAt(rec.recordedAt, nowMs)
  const totalDurationText = formatDurationClock(duration)
  const send = (message: RecordingPlayerMessage) => message as M
  const activePopoverId = model.hoveredClusterId ?? model.pinnedClusterId
  const playbackOrientation = resolvePlaybackOrientation(effectiveMarkers, clampedTime)
  const isLandscape = isLandscapeOrientation(playbackOrientation)
  const overlayItems = activeRecordingOverlayItems(effectiveMarkers, clampedTime, {
    highlightedIndex: model.markerFlash?.index ?? null,
    leadInSec: INTERACTION_OVERLAY_LEAD_IN_SEC,
    trailSec: INTERACTION_OVERLAY_TRAIL_SEC
  })
  const failedCount = markers.filter((m) => !m.ok).length
  const markerTiming = computeMarkerTiming(markers)
  const activityRows = groupActivityMarkers(markers, {
    include: (marker) => !model.failedOnly || !marker.ok
  })

  const renderMarkerItem = (marker: RecordingMarker, index: number) => {
    const isCurrent = index === activeIdx
    const level = getInteractionLevel(markerAction(marker), marker.ok ? "ok" : "error")
    const markerShot = screenshotForMarker(marker, screenshots)
    const timing = markerTiming.byIndex.get(index)
    const durationMs = typeof marker.durationMs === "number" && Number.isFinite(marker.durationMs) ? marker.durationMs : null
    const idleMs = timing?.idleMs ?? null
    const timingTitle = durationMs !== null
      ? `mote: ${formatInteractionDuration(durationMs)}${idleMs === null ? "" : ` · idle before step: ${formatSpan(idleMs)}`}`
      : timing === undefined ? undefined : `${formatSpan(timing.deltaMs)} since previous step (includes agent/idle time)`
    const geoLabel = marker.geometry?.label?.trim() ?? ""
    const displayLabel =
      geoLabel.length > 0 && !marker.label.toLowerCase().includes(geoLabel.toLowerCase())
        ? `${marker.label} · ${geoLabel}`
        : marker.label
    return h.li
      .key(`m-${index}-${marker.t}`)
      .class(
        "player-marker-item",
        `level-${level}`,
        isCurrent && "is-current",
        !marker.ok && "is-error"
      )
      .attrs(isCurrent ? { "aria-current": "true" } : {})
      .onMount(AutoScrollMarker({ active: isCurrent, playing: model.playing }))
      .children(
        idleMs !== null && idleMs >= 1000
          ? h.div.class("marker-idle-gap", "mono")
            .attr("title", `Idle / agent thinking before this step: ${formatSpan(idleMs)}`)
            .children(`${formatSpan(idleMs)} idle`)
          : null,
        h.button
          .class("player-marker-btn")
          .attrs({
            type: "button",
            "aria-label": `Jump to ${formatTenthsClock(marker.t)}: ${displayLabel}`
          })
          .on("click", send(RecordingPlayerMessage.ClickedMarker({ index, seconds: marker.t })))
          .children(
            ActivityIcon(h, {
              action: markerAction(marker),
              kind: marker.kind,
              detail: marker.label,
              status: marker.ok ? "ok" : "error",
              active: isCurrent,
              actor: marker.actor,
              className: "marker-icon"
            }),
            h.span.class("marker-body").children(
              h.span.class("marker-label", "mono").children(displayLabel),
              marker.error === undefined
                ? h.span.class("marker-kind").children(marker.kind)
                : h.span.class("marker-error", "mono").children(marker.error)
            ),
            h.span.class("marker-time", "mono").attrs(timingTitle === undefined ? {} : { title: timingTitle }).children(
              durationMs === null
                ? null
                : h.span.class("marker-duration").children(formatInteractionDuration(durationMs)),
              h.span.class("marker-at").children(formatTenthsClock(marker.t)),
              durationMs !== null || timing === undefined
                ? null
                : h.span.class("marker-delta").children(formatDelta(timing.deltaMs))
            )
          ),
        markerShot === undefined
          ? null
          : h.div.class("marker-shot").children(
            markerShot.url === undefined
              ? ShotThumb(h, markerShot, connection, "sm")
              : h.button
                .class("shot-trigger", "shot-trigger-sm")
                .attrs({
                  type: "button",
                  "aria-label": `Open screenshot ${markerShot.name}`
                })
                .on("click", send(RecordingPlayerMessage.OpenedLightbox({ id: markerShot.id })))
                .children(ShotThumb(h, markerShot, connection, "sm"))
          )
      )
  }
  return h.div.class("page", "player-page", cloud && "is-shared").children(
    // ── Single-row 64px header ──
    h.header.class("player-header").children(
      h.div.class("player-header-left").children(
        cloud
          ? null
          : h.a.class("back-btn", "player-back-btn")
            .attrs({ href: AppRoute.Recordings.href({ params: { domain: activeDomain() } }), "aria-label": "Back to recordings" })
            .children(
              Icon(h, "arrowLeft", 14),
              h.span.class("desk-only").children("Recordings")
            ),
        cloud ? null : h.span.class("v-divider", "desk-only"),
        h.div.class("player-title-wrap").children(
          h.h1.class("player-title").children(rec.name),
          h.div.class("player-badges").children(
            AgentBadge(h, effectiveAgent),
            DeviceBadge(h, rec.platform, rec.device),
            GitBadge(h, rec.gitCommit, rec.gitBranch, rec.url),
            StorageStateBadge(h, rec.storageState, rec.storageError),
            !cloud && rec.storageState === "failed"
              ? h.button.class("meta-badge", "storage-retry-btn")
                .attrs({ type: "button", title: "Retry uploading this recording" })
                .on("click", send(RecordingPlayerMessage.ClickedRetryUpload()))
                .children(Icon(h, "rotate", 11), "Retry")
              : null
          )
        )
      ),
      h.div.class("player-header-right").children(
        markers.length === 0
          ? null
          : h.span.class("player-split-chip", "mono").children(
            `Mote ${formatThinkingDuration(moteSec)} · Agent ${formatThinkingDuration(agentThinkingSec)}`
          ),
        h.span.class("player-recorded-meta", "mono").children(
          `Recorded ${recordedText} · ${totalDurationText}`
        ),
        hasRecording ? h.span.class("recording-expiry").children(expiryText) : null
      )
    ),

    // ── Body: Player stage + controls (left) & Synced Activity rail (right / below on mobile) ──
    h.div.class("player-body").children(
      h.section.class("player-main").attr("aria-label", "Recorded video player").children(
        // Portrait <video> stage — ZERO overlay controls
        h.div.class("player-stage", model.zoom > 100 && "is-zoomed").children(
          h.div.class("player-video-anchor").children(
            h.div.class(
              "player-video-frame",
              `device-${rec.platform}`,
              isFoldableDeviceName(rec.device) && "is-foldable",
              isTabletDeviceName(rec.device) && "is-tablet",
              isLandscape && "is-landscape",
              model.zoom !== 100 && "is-zoomed"
            )
              .style({ "--zoom": `${model.zoom / 100}` })
              .attrs(isLandscape ? { "data-orientation": playbackOrientation } : {})
              .children(
              !videoPlayable
                ? !videoAvailable && rec.hasThumbnail
                  ? h.div.class("player-video-wrap").children(
                    h.img
                      .class("player-video", "player-deleted-thumb")
                      .attrs({ src: thumbSrc, alt: `${rec.name} thumbnail` })
                  )
                  : h.div.class("screen-placeholder", "player-empty-video").children(
                    Icon(h, "film", 22)
                  )
                : h.div.class("player-video-wrap").children(
                  h.video
                    .key(`rec-video-${rec.id}`)
                    .class("player-video")
                    .attrs({
                      src: videoSrc,
                      muted: "true",
                      autoplay: "true",
                      playsinline: "true",
                      preload: "auto",
                      "aria-label": `${rec.name} recording video`
                    })
                    .on("click", send(RecordingPlayerMessage.ClickedPlayToggle()))
                    .onMount(
                      AttachRecordingVideo({
                        recordingId: rec.id,
                        src: videoSrc,
                        initialTime,
                        durationSec: rec.durationSec,
                        speed: model.speed,
                        smartSpeed: model.smartSpeed,
                        markers: [...markers]
                      }).pipe(
                        Mount.map((event): M => {
                          if (event._tag === "metadata") return send(RecordingPlayerMessage.VideoMetadata({ duration: event.duration }))
                          if (event._tag === "timeupdate") {
                            return send(RecordingPlayerMessage.VideoTimeUpdate({
                              currentTime: event.currentTime,
                              duration: event.duration,
                              smartBoosting: event.smartBoosting
                            }))
                          }
                          if (event._tag === "buffer") {
                            return send(RecordingPlayerMessage.VideoBufferUpdate({
                              buffered: event.buffered,
                              duration: event.duration
                            }))
                          }
                          if (event._tag === "buffering") {
                            return send(RecordingPlayerMessage.VideoBuffering({ buffering: event.buffering }))
                          }
                          if (event._tag === "play") return send(RecordingPlayerMessage.VideoPlayed())
                          if (event._tag === "pause") return send(RecordingPlayerMessage.VideoPaused())
                          if (event._tag === "ended") return send(RecordingPlayerMessage.VideoEnded({ duration: event.duration }))
                          return send(RecordingPlayerMessage.VideoError())
                        })
                      )
                    ),
                  InteractionOverlay(h, model.overlaysEnabled ? overlayItems : [])
                )
            ),
            videoPlayable
              ? StageStatusPills(h, {
                thinking: activeThinkingSpan === null
                  ? null
                  : {
                    elapsedSec: Math.min(
                      activeThinkingSpan.duration,
                      Math.max(0, clampedTime - activeThinkingSpan.start)
                    ),
                    durationSec: activeThinkingSpan.duration
                  },
                install: activeInstallSpan === null ? null : { label: "Installing app…" },
                buffering: model.buffering
              })
              : null
          ),
        ),
        !videoPlayable
          ? h.div.class("player-empty-notice").style({ textAlign: "center", padding: "10px 16px 14px" }).children(
            h.p.class("player-empty-title").children(
              model.videoError
                ? "Video could not be loaded"
                : model.videoDeleted || rec.videoDeletedAt !== undefined
                ? "Video removed to save space"
                : "No video recorded for this session"
            ),
            h.p.class("text-tertiary", "small").children("Activity and screenshots are still available.")
          )
          : null,

        // ── Full-width custom scrubber + toolbar directly below video ──
        videoPlayable
          ? h.div.class("player-controls-dock").children(
          // Marker cluster pills row above scrubber track
          h.div.class("scrubber-markers").attr("aria-label", "Timeline markers").children(
            clusters.map((cluster) =>
              MarkerClusterPill(
                h,
                cluster,
                cluster.indices.includes(activeTimelineIdx),
                activePopoverId === cluster.id,
                send
              )
            )
          ),
          // Scrubber track (rAF-throttled drag + GPU scaleX fill — zero layout thrash)
          h.div
            .class("scrubber-track", model.scrubbing && "is-scrubbing")
            .attrs({
              role: "slider",
              tabindex: "0",
              "aria-label": "Seek timeline",
              "aria-valuemin": "0",
              "aria-valuemax": `${Math.round(duration * 10) / 10}`,
              "aria-valuenow": `${Math.round(clampedTime * 10) / 10}`,
              "aria-valuetext": `${formatDurationClock(clampedTime)} of ${totalDurationText}`
            })
            .onMount(
              AttachRecordingScrubber({ recordingId: rec.id, duration }).pipe(
                Mount.map((event): M => {
                  if (event._tag === "start") return send(RecordingPlayerMessage.ScrubStarted({ seconds: event.seconds }))
                  if (event._tag === "move") return send(RecordingPlayerMessage.ScrubMoved({ seconds: event.seconds }))
                  return send(RecordingPlayerMessage.ScrubEnded())
                })
              )
            )
            .children(
              h.div.class("scrubber-rail").children(
                h.div.class("scrubber-buffered").style({ transform: `scaleX(${bufferedRatio})` }),
                h.div.class("scrubber-fill").style({ transform: `scaleX(${progressRatio})` }),
                duration > 0
                  ? thinkingSpans.map((span, index) => {
                    const leftPct = Math.min(100, Math.max(0, (span.start / duration) * 100))
                    const widthPct = Math.min(100 - leftPct, Math.max(0, (span.duration / duration) * 100))
                    return h.span.key(`think-${index}`).class("scrubber-thinking").style({
                      left: `${leftPct}%`,
                      width: `${widthPct}%`
                    })
                  })
                  : null,
                duration > 0
                  ? installSpans.map((span, index) => {
                    const leftPct = Math.min(100, Math.max(0, (span.start / duration) * 100))
                    const widthPct = Math.min(100 - leftPct, Math.max(0, (span.duration / duration) * 100))
                    return h.span.key(`install-${index}`).class("scrubber-install-span").style({
                      left: `${leftPct}%`,
                      width: `${widthPct}%`
                    })
                  })
                  : null
              ),
              h.div.class("scrubber-preview", isFoldableDeviceName(rec.device) && "is-foldable", isTabletDeviceName(rec.device) && "is-tablet").attrs({ "data-visible": "false", "aria-hidden": "true" }).children(
                h.div.class("scrubber-preview-frame").children(
                  h.video
                    .key(`rec-preview-${rec.id}`)
                    .class("scrubber-preview-video")
                    .attrs({
                      src: videoSrc,
                      muted: "true",
                      playsinline: "true",
                      preload: "metadata"
                    })
                ),
                h.span.class("scrubber-preview-time", "mono").children("0:00")
              ),
              h.span.class("scrubber-playhead").style({ left: `${progressPct}%` })
            ),

          // Time readout, then one cohesive toolbar (play, settings, zoom, actions) that never wraps.
          h.div.class("player-time-row").children(
            h.span.class("player-time", "mono").attr("aria-label", "Playback time").children(
              `${formatDurationClock(clampedTime)} / ${totalDurationText}`
            )
          ),
          Toolbar(h, {
            props: {
              orientation: "horizontal",
              items: [
                { value: "play", disabled: !rec.hasVideo || model.videoError, focusableWhenDisabled: false },
                { value: "delete-video", disabled: cloud || !videoAvailable || model.deletingVideo, focusableWhenDisabled: false },
                { value: "copy-link" }
              ]
            },
            view: (toolbar) =>
              toolbar.root(h.div.class("rail-housing", "player-bar").attr("aria-label", "Player controls")).children(
                toolbar.button({
                  element: h.button.class("rail-btn", "player-play-btn", model.playing && "is-active").attrs({
                    type: "button",
                    "aria-label": model.playing ? "Pause" : "Play",
                    title: model.playing ? "Pause" : "Play"
                  }),
                  value: "play"
                }).disabled(!rec.hasVideo || model.videoError)
                  .on("click", send(RecordingPlayerMessage.ClickedPlayToggle()))
                  .children(Icon(h, model.playing ? "pause" : "play", 15)),
                h.span.class("player-bar-sep").attr("aria-hidden", "true"),
                // Shared playback settings menu (speed, quality, overlays)
                PlaybackMenu(h, {
                  speed: model.speed,
                  quality: model.quality,
                  qualities: options?.qualities,
                  open: model.speedMenuOpen,
                  overlaysEnabled: model.overlaysEnabled,
                  smartBoosting: model.smartBoosting,
                  onToggle: () => send(RecordingPlayerMessage.ToggledSpeedMenu()),
                  onClose: () => send(RecordingPlayerMessage.ClosedSpeedMenu()),
                  onPickSpeed: (speed) => send(RecordingPlayerMessage.PickedSpeed({ speed })),
                  onPickQuality: (quality) => send(RecordingPlayerMessage.PickedQuality({ quality })),
                  onToggleOverlays: () => send(RecordingPlayerMessage.ToggledOverlays())
                }),
                h.span.class("player-bar-sep").attr("aria-hidden", "true"),
                Stepper(h, {
                  label: "Zoom",
                  value: `${model.zoom}%`,
                  decrementLabel: "Zoom out",
                  incrementLabel: "Zoom in",
                  decrementDisabled: model.zoom <= ZOOM_MIN,
                  incrementDisabled: model.zoom >= ZOOM_MAX,
                  onDecrement: send(RecordingPlayerMessage.ClickedZoomOut()),
                  onIncrement: send(RecordingPlayerMessage.ClickedZoomIn()),
                  onValue: send(RecordingPlayerMessage.ClickedZoomReset()),
                  valueLabel: "Reset zoom",
                  valueTitle: "Reset zoom to 100%"
                }),
                h.span.class("player-bar-sep").attr("aria-hidden", "true"),
                videoAvailable
                  ? h.a.class("rail-btn").attrs({
                    href: videoSrc,
                    download: `${rec.name.replace(/[^a-z0-9._-]+/gi, "-")}.mp4`,
                    "aria-label": "Download MP4",
                    title: "Download MP4"
                  }).children(Icon(h, "download", 15))
                  : null,
                !cloud && videoAvailable
                  ? toolbar.button({
                    element: h.button.class("rail-btn").attrs({
                      "aria-label": model.deletingVideo ? "Removing video…" : "Delete video",
                      title: "Delete video"
                    }),
                    value: "delete-video"
                  }).disabled(model.deletingVideo)
                    .on("click", send(RecordingPlayerMessage.ClickedDeleteVideo()))
                    .children(Icon(h, "trash", 15))
                  : null,
                toolbar.button({
                  element: h.button.class("rail-btn").attrs({
                    "aria-label": "Copy link at current timestamp",
                    title: "Copy link at current timestamp"
                  }),
                  value: "copy-link"
                }).on("click", send(RecordingPlayerMessage.ClickedCopyLink())).children(Icon(h, "link", 15)),
                !cloud && videoAvailable
                  ? SharePopover(h, model, send, nowMs, shareDestination)
                  : null
              )
          })
        )
          : null
      ),

      // ── Inspector rail (Activity | Screenshots) ──
      h.aside.class("player-rail").attr("aria-label", "Inspector").children(
        PlayerTabs(h, {
          props: {
            value: model.tab,
            tabs: showPerformance
              ? [{ value: "activity" }, { value: "screenshots" }, { value: "performance" }]
              : [{ value: "activity" }, { value: "screenshots" }]
          },
          onEmit: { Selected: ({ value }) => send(RecordingPlayerMessage.PickedTab({ tab: value })) },
          view: (tabs) =>
            tabs.root(h.div.class("inspector-tabs")).children(
              tabs.list(h.div.class("tabs").attr("aria-label", "Inspector")).children(
                (
                  [
                    ["activity", "Activity", "zap", markers.length],
                    ["screenshots", "Screenshots", "image", screenshots.length],
                    ...(showPerformance ? [["performance", "Performance", "activity", null] as const] : [])
                  ] as const
                ).map(([tab, label, icon, count]) =>
                  tabs.tab({
                    element: h.button.class("tab", model.tab === tab && "is-active").attr("aria-label", label).attr("title", label),
                    value: tab
                  }).children(
                    h.span.class("tab-icon").attr("aria-hidden", "true").children(Icon(h, icon, 15)),
                    h.span.class("tab-label").children(label),
                    count === null ? null : h.span.class("tab-count", "mono").children(`${count}`)
                  )
                )
              ),
              tabs.panel({ element: h.div.class("inspector-panel"), value: "activity" })?.children(
                markerTiming.summary === null
                  ? null
                  : h.div.class("player-timing-summary", "mono")
                    .attr("title", "Total time mote spent executing actions vs idle / agent thinking between them")
                    .children(
                      h.span.class("timing-mote").children(`mote ${formatSpan(markerTiming.summary.moteMs)}`),
                      " · ",
                      h.span.class("timing-idle").children(`idle ${formatSpan(markerTiming.summary.idleMs)}`)
                    ),
                failedCount > 0
                  ? h.div.class("player-rail-tools").children(
                    h.button.class("chip-outline", model.failedOnly && "is-active")
                      .attrs({ type: "button", "aria-pressed": `${model.failedOnly}` })
                      .on("click", send(RecordingPlayerMessage.ToggledFailedOnly()))
                      .children(Icon(h, "filter", 12), model.failedOnly ? "Failed only" : `Errors (${failedCount})`)
                  )
                  : null,
                activityRows.length === 0
                  ? h.div.class("rail-empty").children(
                    h.p.children(model.failedOnly ? "No failed actions." : "No recorded actions."),
                    model.failedOnly
                      ? null
                      : h.p.class("text-tertiary").children("Actions sent during the session appear here synced to the timeline.")
                  )
                  : h.ol.class("player-marker-list").children(
                    activityRows.map((row) => {
                      if (row._tag === "Marker") return renderMarkerItem(row.marker, row.index)
                      const count = row.markers.length
                      const expanded = model.expandedFindGroups.includes(row.id)
                      const isCurrent = row.indices.includes(activeIdx)
                      const timeLabel = row.startT === row.endT
                        ? formatTenthsClock(row.startT)
                        : `${formatTenthsClock(row.startT)}–${formatTenthsClock(row.endT)}`
                      const groupListId = `find-group-${row.id}`
                      return h.li
                        .key(row.id)
                        .class(
                          "player-marker-item",
                          "player-marker-group",
                          "level-pass",
                          isCurrent && "is-current"
                        )
                        .attrs(isCurrent ? { "aria-current": "true" } : {})
                        .onMount(AutoScrollMarker({ active: isCurrent, playing: model.playing }))
                        .children(
                          h.button
                            .class("player-marker-summary")
                            .attrs({
                              type: "button",
                              "aria-expanded": `${expanded}`,
                              "aria-controls": groupListId,
                              "aria-label": `${expanded ? "Collapse" : "Expand"} ${count} missed find probes (${count} find probes, 0 matched) at ${timeLabel}`
                            })
                            .on("click", send(RecordingPlayerMessage.ToggledFindGroup({ groupId: row.id })))
                            .children(
                              ActivityIcon(h, {
                                action: "find",
                                kind: row.markers[0]!.kind,
                                detail: row.markers[0]!.label,
                                status: "ok",
                                active: isCurrent,
                                className: "marker-icon"
                              }),
                              h.span.class("marker-body").children(
                                h.span.class("marker-label").children(`${count} missed find probes`),
                                h.span.class("marker-kind").children(`${count} find probes (0 matched)`)
                              ),
                              h.span.class("marker-time", "mono").children(
                                h.span.class("marker-at").children(timeLabel),
                                h.span.class("player-marker-group-chevron").children(Icon(h, "chevronDown", 12))
                              )
                            ),
                          expanded
                            ? h.ol
                                .attrs({ id: groupListId })
                                .class("player-marker-group-list")
                                .children(
                                  row.markers.map((marker, position) =>
                                    renderMarkerItem(marker, row.indices[position]!)
                                  )
                                )
                            : null
                        )
                    })
                  )
              ),
              tabs.panel({ element: h.div.class("inspector-panel"), value: "screenshots" })?.children(
                ScreenshotGallery(h, screenshots, connection, send)
              ),
              showPerformance
                ? tabs.panel({ element: h.div.class("inspector-panel"), value: "performance" })?.children(
                  VitalsPanel(h, detail.vitals ?? [], true, model.currentTime * 1000, duration * 1000)
                )
                : null
            )
        })
      )
    ),
    model.notice === null ? null : h.div.class("toast", `toast-${model.notice.tone}`).attr("role", "status")
      .children(Icon(h, model.notice.tone === "ok" ? "check" : "x", 13), model.notice.text),
    (() => {
      if (model.lightboxShotId === null) return null
      const lightboxItems: ReadonlyArray<ScreenshotLightboxItem> = screenshots.toReversed().flatMap((shot) =>
        shot.url === undefined
          ? []
          : [{
            id: shot.id,
            name: shot.name,
            url: mediaUrl(connection, shot.url),
            thumbUrl: artifactThumbnailUrl(connection, shot.url),
            at: shot.at,
            width: shot.width,
            height: shot.height
          }]
      )
      if (lightboxItems.length === 0) return null
      return ScreenshotLightbox(h, {
        key: `recording-lightbox-${model.lightboxShotId}`,
        props: { items: lightboxItems, initialId: model.lightboxShotId, platform: rec.platform },
        onEmit: { RequestedClose: () => send(RecordingPlayerMessage.ClosedLightbox()) }
      })
    })()
  )
}

const ShotThumb = <M>(
  h: Html.H<M>,
  shot: Screenshot,
  connection: HostConnection,
  size: "sm" | "md" = "md"
) =>
  shot.url !== undefined
    ? h.img.key(`shot-${shot.id}`).class("shot-img", `shot-${size}`).attrs({
      src: artifactThumbnailUrl(connection, shot.url),
      alt: shot.name,
      loading: "lazy",
      decoding: "async",
      draggable: "false"
    })
    : h.div.class("shot-mock", `shot-${size}`).attr("aria-hidden", "true").children(
      h.span.class("shot-mock-card"),
      h.span.class("shot-mock-dots"),
      h.span.class("shot-mock-sheet")
    )

const ScreenshotGallery = <M extends RecordingPlayerMessage>(
  h: Html.H<M>,
  shots: ReadonlyArray<Screenshot>,
  connection: HostConnection,
  send: (message: RecordingPlayerMessage) => M
) =>
  shots.length === 0
    ? h.div.class("rail-empty").children(
      h.p.children("No screenshots yet."),
      h.p.class("text-tertiary").children("Screenshots captured during this session appear here.")
    )
    : h.ul.class("gallery").children(shots.toReversed().map((shot) => {
      const meta = [
        timeOfDay(shot.at, true),
        shot.width > 0 && shot.height > 0 ? `${shot.width}×${shot.height}` : null
      ].filter((part): part is string => part !== null).join(" · ")
      return h.li.key(shot.id).class("gallery-item").children(
        shot.url === undefined
          ? ShotThumb(h, shot, connection)
          : h.button
            .class("shot-trigger")
            .attrs({ type: "button", "aria-label": `Open screenshot ${shot.name}` })
            .on("click", send(RecordingPlayerMessage.OpenedLightbox({ id: shot.id })))
            .children(ShotThumb(h, shot, connection)),
        h.p.class("gallery-name", "mono").children(shot.name),
        h.p.class("gallery-meta", "text-tertiary").children(meta)
      )
    }))

const MarkerClusterPill = <M extends RecordingPlayerMessage>(
  h: Html.H<M>,
  cluster: MarkerCluster,
  active: boolean,
  popoverOpen: boolean,
  send: (message: RecordingPlayerMessage) => M
) => {
  const count = cluster.markers.length
  const first = cluster.markers[0]!
  const toneClass = active ? "is-active" : cluster.hasError ? "is-error" : "is-normal"
  // Same actor split as the player's interaction animations: human = blue, agent = indigo, auto-dismissed = amber.
  const actorClass = first.actor === "agent" ? "actor-agent" : first.actor === "system" ? "actor-system" : "actor-human"
  const alignClass = cluster.pct < 16 ? "align-left" : cluster.pct > 84 ? "align-right" : "align-center"
  return h.div
    .key(cluster.id)
    .class("marker-cluster-wrap")
    // Pills span the event's duration (at least a dot wide), starting where the event starts.
    .style({ left: `${cluster.pct}%`, width: `${cluster.widthPct}%`, minWidth: "8px" })
    .on("pointerenter", send(RecordingPlayerMessage.HoveredCluster({ clusterId: cluster.id })))
    .on("pointerleave", send(RecordingPlayerMessage.HoveredCluster({ clusterId: null })))
    .children(
      h.button
        .class("marker-cluster-pill", toneClass, actorClass)
        .attrs({
          type: "button",
          "aria-label": count > 1
            ? `${count} actions at ${formatTenthsClock(cluster.t)}`
            : `${first.label} at ${formatTenthsClock(cluster.t)}`
        })
        .on("click", send(RecordingPlayerMessage.ClickedCluster({ clusterId: cluster.id, seconds: cluster.t }))),
      popoverOpen
        ? h.div.class("marker-popover", "desk-only", alignClass).attr("role", "tooltip").children(
          h.div.class("marker-popover-head", "mono").children(
            h.span.children(formatTenthsClock(cluster.t)),
            count > 1 ? h.span.class("text-tertiary").children(`${count} actions`) : null
          ),
          h.ul.class("marker-popover-list").children(
            cluster.markers.slice(0, 4).map((m, i) =>
              h.li.key(`${i}`).class("marker-popover-row", !m.ok && "is-error").children(
                h.span.class("mono", "marker-popover-t").children(formatTenthsClock(m.t)),
                h.span.class("marker-popover-label").children(m.label)
              )
            ),
            count > 4
              ? h.li.key("more").class("marker-popover-more").children(`+${count - 4} more`)
              : null
          )
        )
        : null
    )
}

export const recordingPlayerPageLayer = Layer.mergeAll(
  GetHost.layer,
  GetRecording.layer,
  LiveSession.layer,
  LiveActivity.layer,
  GetSessionVitals.layer,
  LiveScreenshots.layer,
  GetCloudReplay.layer,
  ShareRecording.layer,
  DeleteShare.layer,
  DeleteRecordingVideo.layer,
  RetryRecordingUpload.layer,
  ControlVideoCommand.layer,
  CopyText.layer,
  Wait.layer
)

export const RecordingPlayerPage = RecordingPlayerPageNoDeps.pipe(Component.provide(recordingPlayerPageLayer))
