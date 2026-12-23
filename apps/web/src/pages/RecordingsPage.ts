/**
 * Recordings Gallery (`/app/recordings`): desktop card grid and mobile
 * single-column list of recorded simulator sessions with real thumbnails,
 * duration pills, monochrome agent + GitHub badges, uniform muted expiry
 * labels, search/platform filters, and delete action.
 *
 * Gracefully shows an upgrade state if the host does not advertise
 * `capabilities.recordings`.
 */
import { markInteractOnOpen } from "../interactOnOpen.ts"
import { SkeletonCard, SkeletonText } from "../ui/skeleton.ts"
import { Layer, Schema } from "effect"
import { AsyncResult } from "effect/reactivity"
import { Command, Component, Head, UiSchema } from "effect/ui"
import { Html, HtmlCommand, HtmlSubscription } from "effect/ui/html"
import { CopyText, DeleteRecording, DeleteRecordingVideo, Wait } from "../api/commands.ts"
import { activeDomain, getActiveHost, LOCALHOST_HOST, recordingThumbnailUrl } from "../api/host.ts"
import { GetHost, ListDevices, ListRecordings } from "../api/queries.ts"
import { CopyableCommand } from "../components/CopyableCommand.ts"
import { NewSessionDialog } from "../components/NewSessionDialog.ts"
import { hostCapabilities, type HostConnection, type RecordingMeta } from "../domain.ts"
import { AppNavigation, AppRoute } from "../routes.ts"
import { AgentBadge, GitBadge, StorageStateBadge } from "../ui/badges.ts"
import { Icon, PlatformIcon } from "../ui/icons.ts"
import {
  DashboardViewTabs,
  DeviceSilhouette,
  EmptyState,
  EntryFooter,
  formatDurationClock,
  formatExpiry,
  formatRecordedAt,
  RecordingFiltersMenu,
  type FilterKey
} from "../ui/parts.ts"
import {
  activeChips,
  activeFilterCount,
  DEFAULT_FILTERS,
  filterChoices,
  filterRecordings,
  type RecordingFilters
} from "../recordingFilters.ts"

export const RecordingsPlatformFilter = Schema.Literals(["all", "ios", "android"])
export type RecordingsPlatformFilter = typeof RecordingsPlatformFilter.Type

export const RecordingsMessage = UiSchema.TaggedEnum({
  UpdatedQuery: { query: Schema.String },
  PickedFilter: {
    key: Schema.Literals(["platform", "range", "source", "device", "duration", "sort"]),
    value: Schema.String
  },
  ClearedFilter: { key: Schema.Literals(["platform", "range", "source", "device", "duration", "sort"]) },
  ToggledFilters: {},
  PickedPage: { page: Schema.Number },
  ClosedFilters: {},
  PickedViewTab: { tab: Schema.Literals(["sessions", "recordings"]) },
  ClickedClearFilters: {},
  PressedSlash: {},
  FocusedSearch: {},
  ClickedNewSession: {},
  ClosedNewSession: {},
  StartedSession: { id: Schema.String },
  ClickedDelete: { id: Schema.String, name: Schema.String },
  SucceededDelete: { id: Schema.String, name: Schema.String },
  FailedDelete: { id: Schema.String, reason: Schema.String },
  ClickedDeleteVideo: { id: Schema.String, name: Schema.String },
  SucceededDeleteVideo: { id: Schema.String, name: Schema.String, freedBytes: Schema.Number },
  FailedDeleteVideo: { id: Schema.String, reason: Schema.String },
  ToggledActionsMenu: { id: Schema.String },
  ClosedActionsMenu: {},
  FailedThumb: { id: Schema.String },
  ClickedCopy: { text: Schema.String, label: Schema.String },
  CopiedText: { ok: Schema.Boolean, label: Schema.String },
  ExpiredNotice: { seq: Schema.Number },
  ClickedConnectHost: {}
})
export type RecordingsMessage = typeof RecordingsMessage.Type

export const RecordingsEvents = UiSchema.TaggedEnum({
  RequestedSwitchHost: {}
})

const Notice = Schema.Struct({ text: Schema.String, tone: Schema.Literals(["ok", "error"]), seq: Schema.Number })

const RecordingsModel = Schema.Struct({
  query: Schema.String,
  platform: RecordingsPlatformFilter,
  range: Schema.Literals(["any", "today", "7d", "30d"]),
  source: Schema.String,
  device: Schema.String,
  duration: Schema.Literals(["any", "short", "medium", "long"]),
  sort: Schema.Literals(["newest", "oldest", "longest", "steps"]),
  filtersOpen: Schema.Boolean,
  page: Schema.Number,
  openMenuId: Schema.NullOr(Schema.String),
  deleting: Schema.Array(Schema.String),
  deletingVideos: Schema.Array(Schema.String),
  videoDeletedIds: Schema.Array(Schema.String),
  failedThumbs: Schema.Array(Schema.String),
  dialogSeq: Schema.NullOr(Schema.Number),
  notice: Schema.NullOr(Notice)
})
type Model = typeof RecordingsModel.Type

const SearchField = Html.ref("RecordingsSearch", "input")

export { filterRecordings }

/** Recordings shown per page. */
export const RECORDINGS_PAGE_SIZE = 12

const flash = ($: { readonly model: Model }, text: string, tone: "ok" | "error") => {
  const seq = ($.model.notice?.seq ?? 0) + 1
  return {
    notice: { text, tone, seq },
    wait: Wait.make({ ms: 2600 }).pipe(Command.map(() => RecordingsMessage.ExpiredNotice({ seq })))
  }
}

export const RecordingsPageNoDeps = Html.component({
  name: "RecordingsPage",
  model: RecordingsModel,
  message: RecordingsMessage,
  events: RecordingsEvents,
  queries: {
    host: { query: GetHost, args: () => ({}) },
    recordings: { query: ListRecordings, args: () => ({}) },
    devices: { query: ListDevices, args: () => ({}) }
  }
}).make({
  init: (): Model => ({
    query: "",
    platform: "all",
    range: "any",
    source: "any",
    device: "any",
    duration: "any",
    sort: "newest",
    filtersOpen: false,
    page: 0,
    openMenuId: null,
    deleting: [],
    deletingVideos: [],
    videoDeletedIds: [],
    failedThumbs: [],
    dialogSeq: null,
    notice: null
  }),
  update: {
    UpdatedQuery: ($, { query }) => $.evolve({ query, page: 0 }),
    PickedPage: ($, { page }) => $.evolve({ page: Math.max(0, page) }),
    PickedFilter: ($, { key, value }) => $.evolve({ [key]: value, page: 0 } as Partial<Model>),
    ClearedFilter: ($, { key }) => $.evolve({ [key]: DEFAULT_FILTERS[key], page: 0 } as Partial<Model>),
    ToggledFilters: ($) => $.evolve({ filtersOpen: (open) => !open, openMenuId: null }),
    ClosedFilters: ($) => $.evolve({ filtersOpen: false }),
    ToggledActionsMenu: ($, { id }) => $.evolve({ openMenuId: (cur) => (cur === id ? null : id), filtersOpen: false }),
    ClosedActionsMenu: ($) => $.evolve({ openMenuId: null }),
    PickedViewTab: ($, { tab }) =>
      tab === "sessions"
        ? $.run(AppNavigation.Sessions.push({ params: { domain: activeDomain() } }).pipe(Command.asNoop))
        : $.model,
    ClickedClearFilters: ($) => $.evolve({ ...DEFAULT_FILTERS, filtersOpen: false, page: 0 }),
    PressedSlash: ($) => $.run(HtmlCommand.focus(SearchField, () => RecordingsMessage.FocusedSearch())),
    FocusedSearch: ($) => $.model,
    ClickedNewSession: ($) => $.evolve({ dialogSeq: ($.model.dialogSeq ?? 0) + 1 }),
    ClosedNewSession: ($) => $.evolve({ dialogSeq: null }),
    StartedSession: ($, { id }) =>
      $.evolve({ dialogSeq: null }).run(AppNavigation.Session.push({ params: { domain: activeDomain(), id } }).pipe(Command.asNoop)),
    ClickedDelete: ($, { id, name }) =>
      $.model.deleting.includes(id)
        ? $.evolve({ openMenuId: null })
        : $.evolve({ openMenuId: null, deleting: (ids) => [...ids, id] }).run(
          DeleteRecording.make({ id }).pipe(
            Command.match({
              onSuccess: () => RecordingsMessage.SucceededDelete({ id, name }),
              onFailure: (error) => RecordingsMessage.FailedDelete({ id, reason: error.reason })
            })
          )
        ),
    SucceededDelete: ($, { id, name }) => {
      const { notice, wait } = flash($, `Deleted ${name}`, "ok")
      return $.evolve({ deleting: (ids) => ids.filter((x) => x !== id), notice }).run(wait)
    },
    FailedDelete: ($, { id, reason }) => {
      const { notice, wait } = flash($, `Couldn't delete: ${reason}`, "error")
      return $.evolve({ deleting: (ids) => ids.filter((x) => x !== id), notice }).run(wait)
    },
    ClickedDeleteVideo: ($, { id, name }) =>
      $.model.deletingVideos.includes(id)
        ? $.evolve({ openMenuId: null })
        : $.evolve({ openMenuId: null, deletingVideos: (ids) => [...ids, id] }).run(
          DeleteRecordingVideo.make({ id }).pipe(
            Command.match({
              onSuccess: ({ freedBytes }) => RecordingsMessage.SucceededDeleteVideo({ id, name, freedBytes }),
              onFailure: (error) => RecordingsMessage.FailedDeleteVideo({ id, reason: error.reason })
            })
          )
        ),
    SucceededDeleteVideo: ($, { id, name }) => {
      const { notice, wait } = flash($, `Removed video for ${name}`, "ok")
      return $.evolve({
        deletingVideos: (ids) => ids.filter((x) => x !== id),
        videoDeletedIds: (ids) => (ids.includes(id) ? ids : [...ids, id]),
        notice
      }).run(wait)
    },
    FailedDeleteVideo: ($, { id, reason }) => {
      const { notice, wait } = flash($, `Couldn't remove video: ${reason}`, "error")
      return $.evolve({ deletingVideos: (ids) => ids.filter((x) => x !== id), notice }).run(wait)
    },
    FailedThumb: ($, { id }) =>
      $.model.failedThumbs.includes(id)
        ? $.model
        : $.evolve({ failedThumbs: (ids) => [...ids, id] }),
    ClickedCopy: ($, { text, label }) =>
      $.run(CopyText.make({ text }).pipe(Command.map((ok) => RecordingsMessage.CopiedText({ ok, label })))),
    CopiedText: ($, { ok, label }) => {
      const { notice, wait } = flash($, ok ? `Copied ${label}` : "Clipboard unavailable", ok ? "ok" : "error")
      return $.evolve({ notice }).run(wait)
    },
    ExpiredNotice: ($, { seq }) => ($.model.notice?.seq === seq ? $.evolve({ notice: null }) : $.model),
    ClickedConnectHost: ($) => $.emit(RecordingsEvents.RequestedSwitchHost())
  },
  subscriptions: ({ model }) => [
    HtmlSubscription.onDocument(
      "keydown",
      ({ key, editable, meta, ctrl }) => {
        if (key === "Escape" && model.openMenuId !== null) return RecordingsMessage.ClosedActionsMenu()
        if (key === "Escape" && model.filtersOpen) return RecordingsMessage.ClosedFilters()
        return key === "/" && !editable && !meta && !ctrl ? RecordingsMessage.PressedSlash() : undefined
      },
      { preventDefault: true }
    )
  ],
  head: () => [Head.title("Recordings")],
  view: (h, model) => {
    const host = AsyncResult.isSuccess(h.queries.host) ? h.queries.host.value : null
    const health = host?.health ?? null
    const activeConnection = host?.connection ?? getActiveHost() ?? null
    const noHost = host !== null && activeConnection === null
    const connection = activeConnection ?? LOCALHOST_HOST
    const offline = host !== null && !noHost && health === null
    const recordings = AsyncResult.isSuccess(h.queries.recordings) ? h.queries.recordings.value : null
    const devices = AsyncResult.isSuccess(h.queries.devices) ? h.queries.devices.value : []
    const visible = recordings === null ? [] : filterRecordings(recordings, model, host?.checkedAt ?? Date.now())
    const nowMs = host?.checkedAt ?? Date.now()
    const choices = filterChoices(recordings ?? [])
    const chips = activeChips(model as RecordingFilters)
    const totalCount = recordings?.length ?? 0
    const pageCount = Math.max(1, Math.ceil(visible.length / RECORDINGS_PAGE_SIZE))
    const page = Math.min(model.page, pageCount - 1)
    const pageItems = visible.slice(page * RECORDINGS_PAGE_SIZE, (page + 1) * RECORDINGS_PAGE_SIZE)

    return h.div.class("page", "recordings-page").children(
      h.header.class("page-header").children(
        h.p.class("page-sub", "page-eyebrow").children(
          noHost
            ? "No host connected"
            : offline
            ? "Waiting for the host"
            : recordings === null
            ? SkeletonText(h, "Loading recordings", 140)
            : `${totalCount} saved recording${totalCount === 1 ? "" : "s"}`
        ),
        h.div.class("page-header-bar").children(
          h.h1.class("page-title").children("Recordings"),
          DashboardViewTabs(h, "recordings", (tab) => RecordingsMessage.PickedViewTab({ tab })),
          h.label.class("search", "recordings-search").children(
            Icon(h, "search", 14),
            h.input.ref(SearchField).class("search-input")
              .attrs({
                type: "search",
                placeholder: "Filter recordings…",
                "aria-label": "Filter recordings"
              })
              .value(model.query)
              .on("input", ({ value }) => RecordingsMessage.UpdatedQuery({ query: value })),
            h.kbd.class("kbd", "desk-only").attr("aria-hidden", "true").children("/")
          ),
          RecordingFiltersMenu(h, {
            filters: model as RecordingFilters,
            choices,
            open: model.filtersOpen,
            count: activeFilterCount(model as RecordingFilters),
            resultCount: visible.length,
            onToggle: () => RecordingsMessage.ToggledFilters(),
            onClose: () => RecordingsMessage.ClosedFilters(),
            onPick: (key: FilterKey, value: string) => RecordingsMessage.PickedFilter({ key, value }),
            onReset: () => RecordingsMessage.ClickedClearFilters()
          }),
          h.button.class("btn", "btn-primary", "page-header-new", "desk-only")
            .attr("type", "button")
            .disabled(offline || noHost)
            .on("click", RecordingsMessage.ClickedNewSession())
            .children(Icon(h, "plus", 14), "New Session"),
          offline || noHost
            ? null
            : h.button.class("btn", "btn-primary", "mob-new-btn", "mob-only")
              .attrs({ type: "button", "aria-label": "New session" })
              .on("click", RecordingsMessage.ClickedNewSession())
              .children(Icon(h, "plus", 14), "New")
        ),
        chips.length === 0
          ? null
          : h.div.class("filter-chips").attr("aria-label", "Applied filters").children(
            chips.map((chip) =>
              h.button.key(chip.key).class("filter-chip")
                .attrs({ type: "button", "aria-label": `Remove filter ${chip.label}` })
                .on("click", RecordingsMessage.ClearedFilter({ key: chip.key as "platform" }))
                .children(chip.label, Icon(h, "x", 11))
            ),
            h.button.class("filter-chip-clear").attr("type", "button")
              .on("click", RecordingsMessage.ClickedClearFilters())
              .children("Clear all")
          )
      ),
      noHost
        ? h.div.class("card", "empty-card").children(
          EmptyState(h, {
            icon: "server",
            title: "No host connected",
            body: "Connect a mote host to browse saved session recordings."
          }),
          h.button.class("btn", "btn-primary").attr("type", "button")
            .on("click", RecordingsMessage.ClickedConnectHost())
            .children("Connect a host")
        )
        : offline
        ? h.div.class("card", "empty-card").children(
          EmptyState(h, {
            icon: "server",
            title: "Host offline",
            body: "Connect to a mote host to browse saved session recordings."
          }),
          h.a.class("btn", "btn-outline").attr("href", AppRoute.Sessions.href({ params: { domain: activeDomain() } })).children(
            Icon(h, "arrowLeft", 14),
            "Back to sessions"
          )
        )
        : recordings === null
        ? SkeletonCard(h, "Loading recordings")
        : recordings.length === 0
        ? h.div.class("card", "empty-card").children(
          EmptyState(h, {
            icon: "film",
            title: "No recordings yet",
            body: "Enable Record session when starting a simulator, or pass --record from the CLI to capture video and synced activity timelines."
          }),
          h.div.class("empty-actions").children(
            h.button.class("btn", "btn-primary").attr("type", "button")
              .on("click", RecordingsMessage.ClickedNewSession())
              .children(Icon(h, "plus", 14), "New Session"),
            CopyableCommand(h, {
              key: "copy-record-command",
              props: {
                command: "mote lease --platform ios --record",
                copyLabel: "Copy record command"
              }
            })
          )
        )
        : visible.length === 0
        ? h.div.class("card", "empty-card").children(
          EmptyState(h, {
            icon: "search",
            title: "No recordings match",
            body: "Try another name, agent, branch, or relax the filters."
          }),
          h.button.class("btn", "btn-outline").attr("type", "button")
            .on("click", RecordingsMessage.ClickedClearFilters())
            .children("Clear filters")
        )
        : h.ul.class("recordings-grid").attr("aria-label", "Recordings").children(
          pageItems.map((rec) =>
            h.li.key(rec.id).children(
              RecordingCard(
                h,
                rec,
                connection,
                nowMs,
                model.deleting.includes(rec.id),
                model.deletingVideos.includes(rec.id),
                rec.hasVideo && !model.videoDeletedIds.includes(rec.id),
                model.openMenuId === rec.id,
                model.failedThumbs
              )
            )
          )
        ),
      visible.length > RECORDINGS_PAGE_SIZE
        ? h.nav.class("recordings-pager").attr("aria-label", "Recordings pages").children(
          h.span.class("recordings-pager-range", "mono").children(
            `${page * RECORDINGS_PAGE_SIZE + 1}–${Math.min(visible.length, (page + 1) * RECORDINGS_PAGE_SIZE)} of ${visible.length}`
          ),
          h.div.class("recordings-pager-buttons").children(
            h.button.class("btn", "btn-outline")
              .attrs({ type: "button", "aria-label": "Previous page" })
              .disabled(page === 0)
              .on("click", RecordingsMessage.PickedPage({ page: page - 1 }))
              .children(Icon(h, "arrowLeft", 14), "Previous"),
            h.span.class("recordings-pager-page", "mono").children(`${page + 1} / ${pageCount}`),
            h.button.class("btn", "btn-outline")
              .attrs({ type: "button", "aria-label": "Next page" })
              .disabled(page >= pageCount - 1)
              .on("click", RecordingsMessage.PickedPage({ page: page + 1 }))
              .children("Next", Icon(h, "arrowRight", 14))
          )
        )
        : null,
      EntryFooter(h),
      model.notice === null ? null : h.div.class("toast", `toast-${model.notice.tone}`).attr("role", "status")
        .children(Icon(h, model.notice.tone === "ok" ? "check" : "x", 13), model.notice.text),
      model.dialogSeq === null ? null : NewSessionDialog(h, {
        key: `rec-new-${model.dialogSeq}`,
        props: { devices, health, templateId: null },
        onEmit: {
          RequestedClose: () => RecordingsMessage.ClosedNewSession(),
          Started: ({ id }) => {
            markInteractOnOpen(id)
            return RecordingsMessage.StartedSession({ id })
          }
        }
      })
    )
  }
})

const RecordingCard = <M extends RecordingsMessage>(
  h: Html.H<M>,
  rec: RecordingMeta,
  connection: HostConnection,
  nowMs: number,
  deleting: boolean,
  deletingVideo: boolean,
  hasVideo: boolean,
  menuOpen: boolean,
  failedThumbs: ReadonlyArray<string>
) => {
  const playerHref = AppRoute.Recording.href({ params: { domain: activeDomain(), id: rec.id } })
  const durationText = formatDurationClock(rec.durationSec)
  const expiryText = formatExpiry(rec.expiresAt, nowMs)
  const recordedText = formatRecordedAt(rec.recordedAt, nowMs)
  const thumbSrc = recordingThumbnailUrl(connection, rec.id)
  const useFallbackThumb = !rec.hasThumbnail || failedThumbs.includes(thumbSrc)
  return h.article.class("recording-card").attr("aria-label", rec.name).children(
    h.a.class("recording-thumb-link").attrs({ href: playerHref, "aria-label": `Play ${rec.name}` }).children(
      useFallbackThumb
        ? DeviceSilhouette(h, rec.platform, { size: "md" })
        : h.img
          .key(`rec-thumb-${rec.id}`)
          .class("recording-thumb-img")
          .attrs({
            src: thumbSrc,
            alt: "",
            loading: "lazy",
            decoding: "async",
            draggable: "false"
          })
          .on("error", RecordingsMessage.FailedThumb({ id: thumbSrc }) as M),
      h.span.class("duration-pill", "mono").children(durationText)
    ),
    h.div.class("recording-card-body").children(
      h.div.class("recording-card-head").children(
        h.h3.class("recording-card-title").children(
          h.a.attr("href", playerHref).children(rec.name)
        ),
        h.div.class("recording-actions-wrap").children(
          h.button.class("icon-btn", "recording-actions-trigger")
            .attrs({
              type: "button",
              "aria-label": "Recording actions",
              "aria-haspopup": "menu",
              "aria-expanded": menuOpen ? "true" : "false",
              title: "Recording actions"
            })
            .disabled(deleting)
            .on("click", RecordingsMessage.ToggledActionsMenu({ id: rec.id }) as M)
            .children(Icon(h, "moreHorizontal", 15)),
          menuOpen
            ? h.div.class("recording-menu-layer").children(
              h.div.class("recording-menu-backdrop")
                .on("click", RecordingsMessage.ClosedActionsMenu() as M),
              h.div.class("recording-menu-popover")
                .attrs({ role: "menu", "aria-label": "Recording actions" })
                .children(
                  hasVideo
                    ? h.button.class("recording-menu-item")
                      .attrs({ type: "button", role: "menuitem" })
                      .disabled(deletingVideo || deleting)
                      .on("click", RecordingsMessage.ClickedDeleteVideo({ id: rec.id, name: rec.name }) as M)
                      .children(
                        h.span.class("recording-menu-item-text").children(
                          h.span.class("recording-menu-item-label").children(deletingVideo ? "Removing…" : "Delete video only"),
                          h.span.class("recording-menu-item-sub").children("Keep timeline & logs")
                        )
                      )
                    : null,
                  h.button.class("recording-menu-item", "is-danger")
                    .attrs({ type: "button", role: "menuitem" })
                    .disabled(deleting)
                    .on("click", RecordingsMessage.ClickedDelete({ id: rec.id, name: rec.name }) as M)
                    .children(
                      Icon(h, "trash", 14),
                      h.span.class("recording-menu-item-label").children("Delete recording")
                    )
                )
            )
            : null
        )
      ),
      h.p.class("recording-device").children(
        PlatformIcon(h, rec.platform, 12, "muted"),
        h.span.children(rec.device)
      ),
      h.div.class("recording-badges").children(
        AgentBadge(h, rec.agent),
        GitBadge(h, rec.gitCommit, rec.gitBranch, rec.url),
        StorageStateBadge(h, rec.storageState, rec.storageError)
      ),
      h.div.class("recording-meta-foot").children(
        h.span.class("recording-meta-left").children(
          recordedText,
          rec.markerCount > 0 ? ` · ${rec.markerCount} step${rec.markerCount === 1 ? "" : "s"}` : ""
        ),
        h.span.class("recording-expiry").children(expiryText)
      )
    )
  )
}

export const recordingsPageLayer = Layer.mergeAll(
  GetHost.layer,
  ListRecordings.layer,
  ListDevices.layer,
  DeleteRecording.layer,
  DeleteRecordingVideo.layer,
  CopyText.layer,
  Wait.layer
)

export const RecordingsPage = RecordingsPageNoDeps.pipe(Component.provide(recordingsPageLayer))
