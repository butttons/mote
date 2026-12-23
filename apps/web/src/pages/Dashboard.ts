/**
 * Sessions Dashboard (`/app`): page header with filters and `+ New Session`,
 * the Device Pool strip, and one card per session. Desktop shows split rows,
 * mobile stacked cards with a floating `+ New` button (see `styles.css`).
 *
 * When the daemon can't be reached it shows how to start it, and when the
 * host has no sessions or devices yet it shows how to create them.
 */
import { SkeletonCard, SkeletonText } from "../ui/skeleton.ts"
import { markInteractOnOpen } from "../interactOnOpen.ts"
import { Clock, Layer, Schema, Stream } from "effect"
import { AsyncResult } from "effect/reactivity"
import { Command, Component, Head, Subscription, UiSchema } from "effect/ui"
import { Html, HtmlCommand, HtmlSubscription } from "effect/ui/html"
import { makeTabs, makeToggleGroup } from "effect/ui/kit"
import { CopyText, StopSession, SwitchHost, UpdateHostConfig, Wait } from "../api/commands.ts"
import {
  activeDomain,
  getActiveHost,
  isValidHostUrl,
  LOCALHOST_HOST,
  LOCALHOST_PRESET_URL,
  normalizeHostUrl,
  saveRemoteHost,
  sessionThumbnailUrl,
  setActiveHost
} from "../api/host.ts"
import { GetHost, GetHostConfig, ListDevices, ListRecordings, LiveSessions } from "../api/queries.ts"
import { CopyableCommand } from "../components/CopyableCommand.ts"
import { NewSessionDialog } from "../components/NewSessionDialog.ts"
import { HostConnection, type DeviceTemplate, type HostConfig, type HostHealth, type RecordingMeta, type Session } from "../domain.ts"
import { AppNavigation, AppRoute } from "../routes.ts"
import { AgentBadge, GitBadge } from "../ui/badges.ts"
import { Icon, PlatformIcon } from "../ui/icons.ts"
import {
  ago,
  attachSnippet,
  clock,
  DashboardViewTabs,
  deviceLabel,
  DeviceSilhouette,
  duration,
  EmptyState,
  EntryFooter,
  idleRemaining,
  isToday,
  PlatformMenu,
  poolSummary,
  StatusPill,
  timeOfDay
} from "../ui/parts.ts"

export const StatusFilter = Schema.Literals(["all", "running", "idle", "stopped"])
export type StatusFilter = typeof StatusFilter.Type
export const PlatformFilter = Schema.Literals(["all", "ios", "android"])
export type PlatformFilter = typeof PlatformFilter.Type
export const PoolView = Schema.Literals(["pinned", "all"])
export type PoolView = typeof PoolView.Type

export const SetupTab = Schema.Literals(["connect", "setup"])
export type SetupTab = typeof SetupTab.Type

const StatusFilterToggle = makeToggleGroup({ value: StatusFilter })
const SetupTabs = makeTabs({ value: SetupTab })
export const DashboardMessage = UiSchema.TaggedEnum({
  Ticked: { now: Schema.Number },
  UpdatedQuery: { query: Schema.String },
  PickedStatus: { status: StatusFilter },
  PickedPlatform: { platform: PlatformFilter },
  ToggledPlatformMenu: {},
  ClosedPlatformMenu: {},
  PickedViewTab: { tab: Schema.Literals(["sessions", "recordings"]) },
  ClickedClearFilters: {},
  PressedSlash: {},
  FocusedSearch: {},
  ClickedNewSession: {},
  ClickedLease: { templateId: Schema.String },
  ClosedNewSession: {},
  StartedSession: { id: Schema.String },
  ClickedStop: { id: Schema.String },
  SucceededStopSession: { id: Schema.String },
  FailedStopSession: { id: Schema.String, reason: Schema.String },
  FailedThumb: { id: Schema.String },
  ClickedCopy: { text: Schema.String, label: Schema.String },
  CopiedText: { ok: Schema.Boolean, label: Schema.String },
  ExpiredNotice: { seq: Schema.Number },
  ClickedShowAll: {},
  PickedPoolView: { view: PoolView },
  ToggledPinnedDevice: { id: Schema.String },
  SucceededPinnedDevices: { pinnedDevices: Schema.Array(Schema.String) },
  FailedPinnedDevices: { reason: Schema.String },
  StartedDeviceRename: { id: Schema.String, label: Schema.String },
  UpdatedDeviceLabelDraft: { value: Schema.String },
  SubmittedDeviceLabel: { id: Schema.String },
  CanceledDeviceRename: {},
  SucceededDeviceLabel: { deviceLabels: Schema.Record(Schema.String, Schema.String) },
  FailedDeviceLabel: { reason: Schema.String },
  UpdatedHostUrl: { url: Schema.String },
  UpdatedHostName: { name: Schema.String },
  UpdatedHostToken: { token: Schema.String },
  ClickedLocalhostPreset: {},
  SubmittedHostForm: {},
  PickedSetupTab: { tab: SetupTab },
  ClickedSwitchHost: {}
})
export type DashboardMessage = typeof DashboardMessage.Type

export const DashboardEvents = UiSchema.TaggedEnum({
  RequestedSwitchHost: {},
  SwitchedHost: { host: Schema.NullOr(HostConnection) }
})

const Notice = Schema.Struct({ text: Schema.String, tone: Schema.Literals(["ok", "error"]), seq: Schema.Number })

const DashboardModel = Schema.Struct({
  now: Schema.Number,
  query: Schema.String,
  status: StatusFilter,
  platform: PlatformFilter,
  platformMenuOpen: Schema.Boolean,
  /** The New Session dialog while it's open; `seq` keys a fresh instance. */
  dialog: Schema.NullOr(Schema.Struct({ templateId: Schema.NullOr(Schema.String), seq: Schema.Number })),
  stopping: Schema.Array(Schema.String),
  failedThumbs: Schema.Array(Schema.String),
  notice: Schema.NullOr(Notice),
  showAll: Schema.Boolean,
  poolView: Schema.NullOr(PoolView),
  pinnedOverride: Schema.NullOr(Schema.Array(Schema.String)),
  deviceLabelsOverride: Schema.NullOr(Schema.Record(Schema.String, Schema.String)),
  editingDeviceId: Schema.NullOr(Schema.String),
  deviceLabelDraft: Schema.String,
  hostUrl: Schema.String,
  hostName: Schema.String,
  hostToken: Schema.String,
  hostError: Schema.NullOr(Schema.String),
  setupTab: SetupTab
})
type Model = typeof DashboardModel.Type

/** Sessions that pass the search, status and platform filters, most recent first. */
export const filterSessions = (
  sessions: ReadonlyArray<Session>,
  filters: { readonly query: string; readonly status: StatusFilter; readonly platform: PlatformFilter }
) => {
  const needle = filters.query.trim().toLowerCase()
  return sessions
    .filter((s) => filters.status === "all" || s.status === filters.status || (filters.status === "running" && s.status === "booting"))
    .filter((s) => filters.platform === "all" || s.platform === filters.platform)
    .filter((s) => needle === "" || s.name.toLowerCase().includes(needle) || s.id.startsWith(needle))
    .toSorted((a, b) => {
      const live = (s: Session) => (s.status === "stopped" ? 1 : 0)
      return live(a) - live(b) || b.lastActivityAt - a.lastActivityAt
    })
}

/** True when a stopped session has screenshots or recorded agent activity worth opening as a timeline. */
export const sessionHasTimeline = (session: Session): boolean =>
  session.artifacts > 0 || session.lastCommand !== null || session.failedCommands > 0

/** Recording id for a session, cross-checking the recordings list (stopped sessions clear `session.recording`). */
export const recordingIdForSession = (
  session: Session,
  recordings: ReadonlyArray<RecordingMeta> | null
): string | null => {
  const match = recordings?.find((recording) => recording.sessionId === session.id || recording.id === session.id)
  if (match !== undefined) return match.id
  return session.recording === true ? session.id : null
}
const SearchField = Html.ref("DashboardSearch", "input")
const PAGE = 4
const FLAGSHIP_TEMPLATES = ["iPhone 17 Pro", "iPhone 17", "Pixel_8_API_36"] as const
const deviceKey = (value: string) => value.toLowerCase().replace(/[^a-z0-9]+/g, "")

/**
 * Device pool order: warm/booting first, then flagship phones, then other
 * phones, with iPads/tablets last. Ties keep the daemon's order.
 */
export const prioritizeDevices = (devices: ReadonlyArray<DeviceTemplate>) => {
  const activeRank = (d: DeviceTemplate) => (d.warm > 0 || d.booting > 0 ? 0 : 1)
  const modelRank = (d: DeviceTemplate) => {
    const keys = [deviceKey(d.id), deviceKey(d.name)]
    const flagship = FLAGSHIP_TEMPLATES.findIndex((name) => keys.includes(deviceKey(name)))
    if (flagship !== -1) return flagship
    return /ipad|tablet/i.test(`${d.id} ${d.name}`) ? FLAGSHIP_TEMPLATES.length + 1 : FLAGSHIP_TEMPLATES.length
  }
  return devices.toSorted((a, b) => activeRank(a) - activeRank(b) || modelRank(a) - modelRank(b))
}

/** Default pins: warm devices plus the first iPhone and first Android template. */
export const defaultPinnedDevices = (devices: ReadonlyArray<DeviceTemplate>): ReadonlyArray<string> => {
  const keys = new Set<string>()
  for (const d of devices) if (d.warm > 0) keys.add(d.id)
  const firstIos = devices.find((d) => d.platform === "ios" && /iphone/i.test(`${d.name} ${d.id}`))
    ?? devices.find((d) => d.platform === "ios")
  if (firstIos !== undefined) keys.add(firstIos.id)
  const firstAndroid = devices.find((d) => d.platform === "android")
  if (firstAndroid !== undefined) keys.add(firstAndroid.id)
  return devices.filter((d) => keys.has(d.id)).map((d) => d.id)
}

/** Cleans AVD-style names like `Pixel_8_API_36` into `Pixel 8`. */
export const formatDeviceName = (name: string): string => {
  const cleaned = name
    .replace(/(?:[_\s-]+API[_\s-]*\d+.*)$/i, "")
    .replace(/_+/g, " ")
    .replace(/\s+/g, " ")
    .trim()
  return cleaned.length > 0 ? cleaned : name.replace(/_+/g, " ").replace(/\s+/g, " ").trim()
}

/** Extracts an `API 36` token from an AVD name, when present. */
export const deviceApiLevel = (name: string): string | null => {
  const match = name.match(/\bAPI[_\s-]*(\d+)/i)
  return match?.[1] === undefined ? null : `API ${match[1]}`
}

const flash = ($: { readonly model: Model }, text: string, tone: "ok" | "error") => {
  const seq = ($.model.notice?.seq ?? 0) + 1
  return {
    notice: { text, tone, seq },
    wait: Wait.make({ ms: 2600 }).pipe(Command.map(() => DashboardMessage.ExpiredNotice({ seq })))
  }
}

export const DashboardNoDeps = Html.component({
  name: "Dashboard",
  model: DashboardModel,
  message: DashboardMessage,
  events: DashboardEvents,
  queries: {
    host: { query: GetHost, args: () => ({}) },
    sessions: { query: LiveSessions, args: () => ({}) },
    recordings: { query: ListRecordings, args: () => ({}) },
    devices: { query: ListDevices, args: () => ({}) },
    config: { query: GetHostConfig, args: () => ({}) }
  }
}).make({
  init: () => ({
    now: 0,
    query: "",
    status: "all",
    platform: "all",
    platformMenuOpen: false,
    dialog: null,
    stopping: [],
    failedThumbs: [],
    notice: null,
    showAll: false,
    poolView: null,
    pinnedOverride: null,
    deviceLabelsOverride: null,
    editingDeviceId: null,
    deviceLabelDraft: "",
    hostUrl: "",
    hostName: "",
    hostToken: "",
    hostError: null,
    setupTab: "connect"
  }),
  update: {
    Ticked: ($, { now }) => $.evolve({ now }),
    UpdatedQuery: ($, { query }) => $.evolve({ query }),
    PickedStatus: ($, { status }) => $.evolve({ status }),
    PickedPlatform: ($, { platform }) => $.evolve({ platform, platformMenuOpen: false }),
    ToggledPlatformMenu: ($) => $.evolve({ platformMenuOpen: (open) => !open }),
    ClosedPlatformMenu: ($) => $.evolve({ platformMenuOpen: false }),
    PickedViewTab: ($, { tab }) =>
      tab === "recordings"
        ? $.run(AppNavigation.Recordings.push({ params: { domain: activeDomain() } }).pipe(Command.asNoop))
        : $.model,
    ClickedClearFilters: ($) => $.evolve({ query: "", status: "all", platform: "all", platformMenuOpen: false }),
    PressedSlash: ($) => $.run(HtmlCommand.focus(SearchField, () => DashboardMessage.FocusedSearch())),
    FocusedSearch: ($) => $.model,
    ClickedNewSession: ($) =>
      $.evolve({ dialog: { templateId: null, seq: ($.model.dialog?.seq ?? 0) + 1 } }),
    ClickedLease: ($, { templateId }) =>
      $.evolve({ dialog: { templateId, seq: ($.model.dialog?.seq ?? 0) + 1 } }),
    ClosedNewSession: ($) => $.evolve({ dialog: null }),
    StartedSession: ($, { id }) =>
      $.evolve({ dialog: null }).run(AppNavigation.Session.push({ params: { domain: activeDomain(), id } }).pipe(Command.asNoop)),
    ClickedStop: ($, { id }) =>
      $.model.stopping.includes(id)
        ? $.model
        : $.evolve({ stopping: (ids) => [...ids, id] }).run(
          StopSession.make({ id }).pipe(Command.match({
            onSuccess: () => DashboardMessage.SucceededStopSession({ id }),
            onFailure: (error) => DashboardMessage.FailedStopSession({ id, reason: error.reason })
          }))
        ),
    SucceededStopSession: ($, { id }) => {
      const { notice, wait } = flash($, "Session stopped", "ok")
      return $.evolve({ stopping: (ids) => ids.filter((x) => x !== id), notice }).run(wait)
    },
    FailedStopSession: ($, { id, reason }) => {
      const { notice, wait } = flash($, `Couldn't stop: ${reason}`, "error")
      return $.evolve({ stopping: (ids) => ids.filter((x) => x !== id), notice }).run(wait)
    },
    FailedThumb: ($, { id }) =>
      $.model.failedThumbs.includes(id)
        ? $.model
        : $.evolve({ failedThumbs: (ids) => [...ids, id] }),
    ClickedCopy: ($, { text, label }) =>
      $.run(CopyText.make({ text }).pipe(Command.map((ok) => DashboardMessage.CopiedText({ ok, label })))),
    CopiedText: ($, { ok, label }) => {
      const { notice, wait } = flash($, ok ? `Copied ${label}` : "Clipboard unavailable", ok ? "ok" : "error")
      return $.evolve({ notice }).run(wait)
    },
    ExpiredNotice: ($, { seq }) => ($.model.notice?.seq === seq ? $.evolve({ notice: null }) : $.model),
    ClickedShowAll: ($) => $.evolve({ showAll: (b) => !b }),
    PickedPoolView: ($, { view }) => $.evolve({ poolView: view }),
    ToggledPinnedDevice: ($, { id }) => {
      const config = AsyncResult.isSuccess($.queries.config) ? $.queries.config.value : null
      const devices = AsyncResult.isSuccess($.queries.devices) ? $.queries.devices.value : null
      const current = $.model.pinnedOverride ?? config?.pinnedDevices ?? defaultPinnedDevices(devices ?? [])
      const next = current.includes(id) ? current.filter((key) => key !== id) : [...current, id]
      return $.run(
        UpdateHostConfig.make({ pinnedDevices: next }).pipe(
          Command.match({
            onSuccess: (updated) =>
              DashboardMessage.SucceededPinnedDevices({ pinnedDevices: updated.pinnedDevices ?? next }),
            onFailure: (error) => DashboardMessage.FailedPinnedDevices({ reason: error.reason })
          })
        )
      )
    },
    SucceededPinnedDevices: ($, { pinnedDevices }) =>
      $.evolve({ poolView: $.model.poolView ?? "all", pinnedOverride: pinnedDevices }),
    FailedPinnedDevices: ($, { reason }) => {
      const { notice, wait } = flash($, `Couldn't save pinned devices: ${reason}`, "error")
      return $.evolve({ notice }).run(wait)
    },
    StartedDeviceRename: ($, { id, label }) => $.evolve({ editingDeviceId: id, deviceLabelDraft: label }),
    UpdatedDeviceLabelDraft: ($, { value }) => $.evolve({ deviceLabelDraft: value }),
    CanceledDeviceRename: ($) => $.evolve({ editingDeviceId: null, deviceLabelDraft: "" }),
    SubmittedDeviceLabel: ($, { id }) => {
      const config = AsyncResult.isSuccess($.queries.config) ? $.queries.config.value : null
      const next: Record<string, string> = { ...($.model.deviceLabelsOverride ?? config?.deviceLabels ?? {}) }
      const trimmed = $.model.deviceLabelDraft.trim()
      if (trimmed === "") delete next[id]
      else next[id] = trimmed
      return $.run(
        UpdateHostConfig.make({ deviceLabels: next }).pipe(
          Command.match({
            onSuccess: (updated) =>
              DashboardMessage.SucceededDeviceLabel({ deviceLabels: updated.deviceLabels ?? next }),
            onFailure: (error) => DashboardMessage.FailedDeviceLabel({ reason: error.reason })
          })
        )
      )
    },
    SucceededDeviceLabel: ($, { deviceLabels }) =>
      $.evolve({ deviceLabelsOverride: deviceLabels, editingDeviceId: null, deviceLabelDraft: "" }),
    FailedDeviceLabel: ($, { reason }) => {
      const { notice, wait } = flash($, `Couldn't save label: ${reason}`, "error")
      return $.evolve({ notice }).run(wait)
    },
    UpdatedHostUrl: ($, { url }) => $.evolve({ hostUrl: url, hostError: null }),
    UpdatedHostName: ($, { name }) => $.evolve({ hostName: name }),
    UpdatedHostToken: ($, { token }) => $.evolve({ hostToken: token }),
    ClickedLocalhostPreset: ($) => {
      const hosts = saveRemoteHost({ name: "", url: LOCALHOST_PRESET_URL, token: "" })
      const saved = hosts.find((entry) => entry.url === LOCALHOST_PRESET_URL) ?? {
        name: "localhost:6080",
        url: LOCALHOST_PRESET_URL,
        token: ""
      }
      setActiveHost(saved)
      return $.evolve({ hostError: null })
        .run(SwitchHost.make({ host: saved }).pipe(Command.asNoop))
        .emit(DashboardEvents.SwitchedHost({ host: saved }))
    },
    SubmittedHostForm: ($) => {
      const url = normalizeHostUrl($.model.hostUrl)
      if (!isValidHostUrl(url)) return $.evolve({ hostError: "Enter a full http(s) URL." })
      const u = new URL(url)
      if (u.protocol !== "http:" && u.protocol !== "https:") {
        return $.evolve({ hostError: "Only http:// and https:// hosts are supported." })
      }
      const host: HostConnection = {
        name: $.model.hostName.trim() === "" ? u.host : $.model.hostName.trim(),
        url,
        token: $.model.hostToken.trim()
      }
      const hosts = saveRemoteHost(host)
      const saved = hosts.find((entry) => entry.url === url) ?? host
      setActiveHost(saved)
      return $.evolve({ hostUrl: "", hostName: "", hostToken: "", hostError: null })
        .run(SwitchHost.make({ host: saved }).pipe(Command.asNoop))
        .emit(DashboardEvents.SwitchedHost({ host: saved }))
    },
    PickedSetupTab: ($, { tab }) => $.evolve({ setupTab: tab }),
    ClickedSwitchHost: ($) => $.emit(DashboardEvents.RequestedSwitchHost())
  },
  subscriptions: ({ model }) => [
    Subscription.make(
      "clock",
      Stream.tick("1 second").pipe(
        Stream.mapEffect(() => Clock.currentTimeMillis),
        Stream.map((now) => DashboardMessage.Ticked({ now }))
      )
    ),
    HtmlSubscription.onDocument(
      "keydown",
      ({ key, editable, meta, ctrl }) => {
        if (key === "Escape" && model.platformMenuOpen) return DashboardMessage.ClosedPlatformMenu()
        return key === "/" && !editable && !meta && !ctrl ? DashboardMessage.PressedSlash() : undefined
      },
      { preventDefault: true }
    )
  ],
  head: () => [Head.title("Sessions")],
  view: (h, model) => {
    const host = AsyncResult.isSuccess(h.queries.host) ? h.queries.host.value : null
    const health = host?.health ?? null
    const activeConnection = host?.connection ?? getActiveHost() ?? null
    const noHost = host !== null && activeConnection === null
    const connection = activeConnection ?? LOCALHOST_HOST
    const offline = host !== null && !noHost && health === null
    const sessions = AsyncResult.isSuccess(h.queries.sessions) ? h.queries.sessions.value : null
    const recordings = AsyncResult.isSuccess(h.queries.recordings) ? h.queries.recordings.value : null
    const devices = AsyncResult.isSuccess(h.queries.devices) ? h.queries.devices.value : null
    const config = AsyncResult.isSuccess(h.queries.config) ? h.queries.config.value : null
    const now = model.now
    const running = sessions?.filter((s) => s.status === "running" || s.status === "booting").length ?? 0
    const idle = sessions?.filter((s) => s.status === "idle").length ?? 0
    const today = sessions?.filter((s) => now === 0 || isToday(s.startedAt, now)).length ?? 0
    const visible = sessions === null ? [] : filterSessions(sessions, model)
    const shown = model.showAll ? visible : visible.slice(0, PAGE)
    const filtering = model.query !== "" || model.status !== "all" || model.platform !== "all"

    const statusTabs = StatusFilterToggle(h, {
      props: {
        value: [model.status],
        items: StatusFilter.literals.map((value) => ({ value }))
      },
      onEmit: {
        Toggled: ({ value }) => {
          const status = value[0]
          return status === undefined ? undefined : DashboardMessage.PickedStatus({ status })
        }
      },
      view: (toggleGroup) =>
        toggleGroup.root(h.div.class("segmented", "status-filter").attr("aria-label", "Status")).children(
          StatusFilter.literals.map((status) =>
            toggleGroup.item({
              element: h.button.class("segment", model.status === status && "is-active"),
              value: status
            }).children(status === "all" ? "All" : status[0]!.toUpperCase() + status.slice(1))
          )
        )
    })

    return h.div.class("page", "dashboard").children(
      h.header.class("page-header").children(
        h.p.class("page-sub", "page-eyebrow").children(
          sessions === null
            ? noHost
              ? "No host connected"
              : offline
              ? "Waiting for the host"
              : SkeletonText(h, "Loading sessions", 140)
            : [
              h.span.class("text-success", "strong").children(`${running} running`),
              ` · ${idle} idle`,
              h.span.class("desk-only").children(` · ${today} sessions today`)
            ]
        ),
        h.div.class("page-header-bar").children(
          h.h1.class("page-title").children("Sessions"),
          DashboardViewTabs(h, "sessions", (tab) => DashboardMessage.PickedViewTab({ tab })),
          h.label.class("search", "desk-only").children(
            Icon(h, "search", 14),
            h.input.ref(SearchField).class("search-input")
              .attrs({ type: "search", placeholder: "Filter by session name", "aria-label": "Filter by session name" })
              .value(model.query)
              .on("input", ({ value }) => DashboardMessage.UpdatedQuery({ query: value })),
            h.kbd.class("kbd").attr("aria-hidden", "true").children("/")
          ),
          statusTabs,
          PlatformMenu(h, {
            value: model.platform,
            open: model.platformMenuOpen,
            className: "desk-only",
            onToggle: () => DashboardMessage.ToggledPlatformMenu(),
            onClose: () => DashboardMessage.ClosedPlatformMenu(),
            onPick: (platform) => DashboardMessage.PickedPlatform({ platform })
          }),
          h.button.class("btn", "btn-primary", "page-header-new", "desk-only")
            .attr("type", "button")
            .disabled(offline || noHost)
            .on("click", DashboardMessage.ClickedNewSession())
            .children(Icon(h, "plus", 14), "New Session"),
          offline || noHost
            ? null
            : h.button.class("btn", "btn-primary", "mob-new-btn", "mob-only")
              .attrs({ type: "button", "aria-label": "New session" })
              .on("click", DashboardMessage.ClickedNewSession())
              .children(Icon(h, "plus", 14), "New")
        )
      ),
      noHost
        ? ConnectHostOnboarding(h, model)
        : offline
        ? Onboarding(h)
        : [
          DevicePool(h, devices, AsyncResult.isFailure(h.queries.devices), config, model),
          h.section.class("session-list").attr("aria-label", "Sessions").children(
            h.div.class("list-header").children(
              h.h2.class("eyebrow").children("Active & recent"),
              h.p.class("list-sort", "desk-only").children(
                "Sorted by ",
                h.span.class("text-secondary").children("last activity")
              )
            ),
            sessions === null
              ? SkeletonCard(h, "Loading sessions")
              : sessions.length === 0
              ? FirstSession(h)
              : visible.length === 0
              ? h.div.class("card", "empty-card").children(
                EmptyState(h, {
                  icon: "search",
                  title: "No sessions match",
                  body: "Try another name, status or platform."
                }),
                h.button.class("btn", "btn-outline").attr("type", "button")
                  .on("click", DashboardMessage.ClickedClearFilters())
                  .children("Clear filters")
              )
              : h.ul.class("cards").children(
                shown.map((session) =>
                  h.li.key(session.id).children(
                    SessionCard(
                      h,
                      session,
                      now,
                      model.stopping.includes(session.id),
                      model.failedThumbs,
                      health,
                      connection,
                      recordings
                    )
                  )
                )
              ),
            sessions === null || visible.length === 0 ? null : h.div.class("list-footer").children(
              h.p.class("text-tertiary").children(
                `Showing ${shown.length} of ${visible.length}${filtering ? " matching" : ""} session${visible.length === 1 ? "" : "s"}`
              ),
              visible.length > PAGE
                ? h.button.class("link-btn").attr("type", "button")
                  .on("click", DashboardMessage.ClickedShowAll())
                  .children(model.showAll ? "Show fewer" : "View all history →")
                : null
            )
          )
        ],
      EntryFooter(h),
      model.notice === null ? null : h.div.class("toast", `toast-${model.notice.tone}`).attr("role", "status")
        .children(Icon(h, model.notice.tone === "ok" ? "check" : "x", 13), model.notice.text),
      model.dialog === null ? null : NewSessionDialog(h, {
        key: `new-${model.dialog.seq}`,
        props: {
          devices: devices ?? [],
          health,
          templateId: model.dialog.templateId,
          ...(config === null ? {} : { recordByDefault: config.recordByDefault })
        },
        onEmit: {
          RequestedClose: () => DashboardMessage.ClosedNewSession(),
          Started: ({ id }) => {
            markInteractOnOpen(id)
            return DashboardMessage.StartedSession({ id })
          }
        }
      })
    )
  }
})

const DevicePool = <M extends DashboardMessage>(
  h: Html.H<M>,
  devices: ReadonlyArray<DeviceTemplate> | null,
  failed: boolean,
  config: HostConfig | null,
  model: Model
) => {
  const summary = devices === null ? null : poolSummary(devices)
  const ordered = prioritizeDevices(devices ?? [])
  const pinnedDevices = model.pinnedOverride ?? config?.pinnedDevices ?? defaultPinnedDevices(devices ?? [])
  const pinnedSet = new Set(pinnedDevices)
  const deviceLabels = model.deviceLabelsOverride ?? config?.deviceLabels ?? {}
  const activePoolView: PoolView = model.poolView ?? (pinnedDevices.length > 0 ? "pinned" : "all")
  const listed = activePoolView === "pinned"
    ? ordered.filter((d) => pinnedSet.has(d.id))
    : ordered
  const displayName = (d: DeviceTemplate) => {
    const custom = deviceLabels[d.id]?.trim()
    return custom !== undefined && custom !== "" ? custom : formatDeviceName(d.name)
  }
  const stateFor = (d: DeviceTemplate) => {
    if (d.warm > 0) return `${d.warm} warm`
    return d.booting > 0 ? `booting · ~${d.bootEtaSec ?? 30}s` : `Cold · ~${d.bootEtaSec ?? 30}s`
  }
  const metaFor = (d: DeviceTemplate) => {
    const api = deviceApiLevel(d.name)
    const runtime = api === null || d.runtime.toLowerCase().includes(api.toLowerCase())
      ? d.runtime
      : `${d.runtime} · ${api}`
    if (d.warm > 0) return `${runtime} · ×${d.warm} warm`
    return `${runtime} · ${stateFor(d)}`
  }
  const deviceTitle = (d: DeviceTemplate, name: string) => `${name} · ${d.runtime} · ${stateFor(d)}`
  return h.section.class("pool").attrs({ id: "device-pool", "aria-label": "Device pool" }).children(
    h.div.class("pool-summary").children(
      h.h2.class("eyebrow").children("Device pool"),
      h.p.class("pool-counts").children(
        summary === null
          ? failed ? "Unavailable" : SkeletonText(h, "Loading device pool", 110)
          : [h.span.class("text-strong").children(`${summary.warm} warm`), ` · ${summary.booting} booting`]
      ),
      devices !== null && devices.length > 0
        ? h.div.class("segmented", "pool-view-toggle").attrs({ role: "group", "aria-label": "Device pool view" }).children(
          h.button.class("segment", activePoolView === "pinned" && "is-active")
            .attrs({ type: "button", "aria-pressed": `${activePoolView === "pinned"}` })
            .on("click", DashboardMessage.PickedPoolView({ view: "pinned" }) as M)
            .children("Pinned"),
          h.button.class("segment", activePoolView === "all" && "is-active")
            .attrs({ type: "button", "aria-pressed": `${activePoolView === "all"}` })
            .on("click", DashboardMessage.PickedPoolView({ view: "all" }) as M)
            .children(`All (${devices.length})`)
        )
        : null
    ),
    h.div.class("pool-templates").children(
      devices !== null && devices.length === 0
        ? h.p.class("pool-empty").children(
          "No devices yet. Start the host with ",
          h.code.class("mono").children("mote host start"),
          " to detect Xcode simulators and Android AVDs."
        )
        : listed.length === 0
        ? h.p.class("pool-empty").children(
          activePoolView === "pinned"
            ? "No pinned devices yet. Switch to All and pin the devices you use."
            : "No devices available."
        )
        : listed.map((d) => {
          const name = displayName(d)
          const warm = d.warm > 0
          const isEditing = model.editingDeviceId === d.id
          const pinned = pinnedSet.has(d.id)
          return h.div.key(d.id).class(
            "pool-item",
            !warm && (d.booting > 0 ? "is-booting" : "is-cold")
          ).children(
            PlatformIcon(h, d.platform, 16, warm ? "brand" : "muted"),
            h.div.class("pool-item-text").children(
              isEditing
                ? h.form.class("pool-rename-form")
                  .on("submit", DashboardMessage.SubmittedDeviceLabel({ id: d.id }) as M)
                  .children(
                    h.input.class("pool-rename-input")
                      .attrs({
                        type: "text",
                        "aria-label": `Device label for ${name}`,
                        placeholder: formatDeviceName(d.name),
                        autocomplete: "off",
                        spellcheck: "false"
                      })
                      .value(model.deviceLabelDraft)
                      .on("input", ({ value }) => DashboardMessage.UpdatedDeviceLabelDraft({ value }) as M),
                    h.button.class("icon-btn", "pool-rename-btn")
                      .attrs({ type: "submit", "aria-label": "Save device label", title: "Save device label" })
                      .children(Icon(h, "check", 12)),
                    h.button.class("icon-btn", "pool-rename-btn")
                      .attrs({ type: "button", "aria-label": "Cancel device rename", title: "Cancel device rename" })
                      .on("click", DashboardMessage.CanceledDeviceRename() as M)
                      .children(Icon(h, "x", 12))
                  )
                : h.span.class("pool-item-name", !warm && "text-secondary")
                  .attrs({ title: name })
                  .children(name),
              h.span.class(
                "pool-item-meta",
                "mono",
                !warm ? (d.booting > 0 ? "text-warning" : "text-secondary") : undefined
              ).attrs({ title: deviceTitle(d, name) }).children(metaFor(d))
            ),
            activePoolView === "all" && !isEditing
              ? h.button.class("icon-btn", "pool-icon-btn", pinned && "is-active")
                .attrs({
                  type: "button",
                  title: pinned ? "Unpin device" : "Pin device",
                  "aria-label": pinned ? `Unpin ${name}` : `Pin ${name}`,
                  "aria-pressed": `${pinned}`
                })
                .on("click", DashboardMessage.ToggledPinnedDevice({ id: d.id }) as M)
                .children(Icon(h, "pin", 13))
              : null,
            activePoolView === "all" && !isEditing
              ? h.button.class("icon-btn", "pool-icon-btn")
                .attrs({ type: "button", title: "Rename device", "aria-label": `Rename ${name}` })
                .on(
                  "click",
                  DashboardMessage.StartedDeviceRename({
                    id: d.id,
                    label: deviceLabels[d.id] ?? formatDeviceName(d.name)
                  }) as M
                )
                .children(Icon(h, "pencil", 13))
              : null,
            !isEditing
              ? h.button.class("chip-btn").attrs({ type: "button", title: `Start a session on ${name}`, "aria-label": `Start a session on ${name}` })
                .on("click", DashboardMessage.ClickedLease({ templateId: d.id }) as M)
                .children("Start")
              : null
          )
        })
    )
  )
}

const SessionCard = <M extends DashboardMessage>(
  h: Html.H<M>,
  session: Session,
  now: number,
  stopping: boolean,
  failedThumbs: ReadonlyArray<string>,
  health: HostHealth | null,
  connection: HostConnection,
  recordings: ReadonlyArray<RecordingMeta> | null
) => {
  const ended = session.status === "stopped"
  const thumbSrc = sessionThumbnailUrl(connection, session.id)
  const thumbFailed = failedThumbs.includes(thumbSrc)
  const elapsed = (session.endedAt ?? now) - session.startedAt
  const remaining = now === 0 ? null : idleRemaining(session, now)
  const lastCommand = session.failedCommands > 0 && ended
    ? h.span.class("cmd-chip", "is-failed", "mono").children(
      `✕ ${session.failedCommands} failed command${session.failedCommands === 1 ? "" : "s"}`
    )
    : session.lastCommand === null
    ? null
    : h.span.class("cmd-chip", "mono").children(
      `› ${session.lastCommand}`,
      now === 0 ? null : h.span.class("desk-only").children(` · ${ago(now - session.lastActivityAt)}`)
    )
  const watchHref = AppRoute.Session.href({ params: { domain: activeDomain(), id: session.id } })
  const recordingId = ended ? recordingIdForSession(session, recordings) : null
  const hasReplay = recordingId !== null
  const showTimeline = ended && !hasReplay && sessionHasTimeline(session)
  const replayHref = AppRoute.Recording.href({ params: { domain: activeDomain(), id: recordingId ?? session.id } })
  const copy = DashboardMessage.ClickedCopy({ text: attachSnippet(health, session.id), label: "CLI env" }) as M
  const idleSummary = ended
    ? `Ended ${session.endedAt === null ? "" : timeOfDay(session.endedAt)}`
    : remaining === null
    ? session.idleTimeoutSec === null ? "No idle timeout" : null
    : `Idle stop in ${duration(remaining)}`
  const elapsedLabel = ended ? duration(elapsed) : now === 0 ? "--:--" : clock(elapsed)

  return h.article
    .class("session-card", `is-${session.status}`)
    .attr("aria-label", session.name)
    .children(
      h.a.class("card-preview").attrs({ href: watchHref, tabindex: "-1", "aria-hidden": "true" }).children(
        thumbFailed
          ? DeviceSilhouette(h, session.platform, { ended })
          : h.img
            .key(`thumb-${session.id}`)
            .class("card-thumb-img", ended && "is-ended")
            .attrs({
              src: thumbSrc,
              alt: "",
              loading: "lazy",
              decoding: "async",
              draggable: "false"
            })
            .on("error", DashboardMessage.FailedThumb({ id: thumbSrc }) as M)
      ),
      h.div.class("card-info").children(
        h.div.class("card-title-row").children(
          h.h3.class("card-title").children(h.a.attr("href", watchHref).children(session.name)),
          h.span.class("card-pill-row").children(
            StatusPill(h, session.status),
            session.persist === true
              ? h.span.class("cap-badge", "is-on", "mono").attr("aria-label", "Persisted session").children(
                session.resumed === true ? "Resumed" : "Persisted"
              )
              : null,
            session.recording === true && !ended
              ? h.span.class("rec-pill", "mono").attr("aria-label", "Recording active").children(
                h.span.class("rec-dot"),
                "REC"
              )
              : null
          )
        ),
        h.div.class("card-meta-row").children(
          h.span.class("card-device-inline").children(
            PlatformIcon(h, session.platform, 12, "muted"),
            deviceLabel(session)
          ),
          h.span.class("sep", "desk-only").children("·"),
          h.span.class("card-meta-id", "mono", "desk-only").children(session.id.slice(0, 8)),
          h.span.class("sep", "mob-only").children("·"),
          h.span.class("card-elapsed-inline", "mob-only", "mono").children(elapsedLabel)
        ),
        h.div.class("card-badges").children(
          AgentBadge(h, session.agent),
          GitBadge(h, session.gitCommit, session.gitBranch, session.url),
          lastCommand
        )
      ),
      h.div.class("card-timing", "desk-only").children(
        h.p.class("elapsed-calm", "mono", ended && "is-ended").children(elapsedLabel),
        idleSummary === null
          ? null
          : h.p.class("idle-label-muted").children(idleSummary)
      ),
      ended
        ? hasReplay
          ? h.div.class("card-actions", "has-replay", "is-single").children(
            h.a.class("btn", "btn-light", "btn-replay").attr("href", replayHref).children(Icon(h, "play", 12), "Replay")
          )
          : showTimeline
          ? h.div.class("card-actions", "is-single").children(
            h.a.class("btn", "btn-outline", "btn-grow", "btn-timeline").attr("href", replayHref)
              .children(Icon(h, "film", 14), "Timeline")
          )
          : null
        : h.div.class("card-actions").children(
          h.a.class("btn", "btn-light", "btn-grow").attr("href", watchHref).children(Icon(h, "eye", 14), "Watch"),
          h.button.class("btn", "btn-outline", "btn-cli").attrs({ type: "button", "aria-label": `Copy CLI for ${session.name}` })
            .on("click", copy)
            .children(Icon(h, "terminal", 13), h.span.class("desk-only").children("Copy CLI")),
          h.button.class("btn", "btn-danger-soft", "btn-stop")
            .attrs({ type: "button", "aria-label": `Stop ${session.name}` })
            .disabled(stopping)
            .on("click", DashboardMessage.ClickedStop({ id: session.id }) as M)
            .children(Icon(h, "stop", 11), stopping ? "Stopping…" : "Stop")
        )
    )
}

const ConnectHostOnboarding = <M extends DashboardMessage>(h: Html.H<M>, model: Model) => {
  const step = (n: number, title: string, body: string, command: string) =>
    h.li.key(`connect-${n}`).class("onboard-step").children(
      h.span.class("onboard-num", "mono").children(`${n}`),
      h.div.class("onboard-text").children(
        h.p.class("onboard-title").children(title),
        h.p.class("onboard-body").children(body),
        CopyableCommand(h, {
          key: `connect-command-${n}`,
          props: { command, copyLabel: `Copy ${command}` }
        })
      )
    )
  return h.section.class("card", "onboarding", "onboarding-connect").attr("aria-label", "Connect a mote host").children(
    EmptyState(h, {
      icon: "server",
      title: "Connect a mote host",
      body: "Connect to a running host or set up a Mac to stream simulators and browse recordings."
    }),
    SetupTabs(h, {
      props: {
        value: model.setupTab,
        tabs: [{ value: "connect" }, { value: "setup" }]
      },
      onEmit: { Selected: ({ value }) => DashboardMessage.PickedSetupTab({ tab: value }) as M },
      view: (tabs) =>
        tabs.root(h.div.class("onboarding-tabs-root")).children(
          tabs.list(h.div.class("segmented", "onboarding-tabs").attr("aria-label", "Setup options")).children(
            tabs.tab({
              element: h.button.class("seg", "onboarding-tab", model.setupTab === "connect" && "is-active").attr("type", "button"),
              value: "connect"
            }).children("Connect host"),
            tabs.tab({
              element: h.button.class("seg", "onboarding-tab", model.setupTab === "setup" && "is-active").attr("type", "button"),
              value: "setup"
            }).children("Set up a Mac")
          ),
          tabs.panel({ element: h.div.class("onboarding-panel"), value: "connect" })?.children(
            h.form.class("host-form", "onboarding-host-form")
              .on("submit", DashboardMessage.SubmittedHostForm() as M)
              .children(
                h.label.class("host-field").children(
                  h.span.class("field-label").children("Host URL"),
                  h.input.class("text-input", "mono")
                    .attrs({
                      type: "text",
                      inputmode: "url",
                      placeholder: "https://sim.example.com or http://localhost:6080",
                      autocomplete: "off",
                      spellcheck: "false"
                    })
                    .value(model.hostUrl)
                    .on("input", ({ value }) => DashboardMessage.UpdatedHostUrl({ url: value }) as M)
                ),
                h.button.class("btn", "btn-outline", "host-preset-btn").attrs({ type: "button" })
                  .on("click", DashboardMessage.ClickedLocalhostPreset() as M)
                  .children(Icon(h, "plus", 14), "Use localhost:6080"),
                h.label.class("host-field").children(
                  h.span.class("field-label").children(
                    "Name ",
                    h.span.class("text-tertiary").children("· optional")
                  ),
                  h.input.class("text-input")
                    .attrs({ type: "text", placeholder: "Mac Mini", autocomplete: "off", spellcheck: "false" })
                    .value(model.hostName)
                    .on("input", ({ value }) => DashboardMessage.UpdatedHostName({ name: value }) as M)
                ),
                h.label.class("host-field").children(
                  h.span.class("field-label").children(
                    "Auth token ",
                    h.span.class("text-tertiary").children("· optional")
                  ),
                  h.input.class("text-input", "mono")
                    .attrs({
                      type: "password",
                      placeholder: "Bearer token from ~/.config/mote/auth-token",
                      autocomplete: "off",
                      spellcheck: "false"
                    })
                    .value(model.hostToken)
                    .on("input", ({ value }) => DashboardMessage.UpdatedHostToken({ token: value }) as M)
                ),
                model.hostError === null
                  ? null
                  : h.p.class("form-error").attr("role", "alert").children(model.hostError),
                h.button.class("btn", "btn-primary", "host-submit").attr("type", "submit")
                  .children("Connect host")
              )
          ),
          tabs.panel({ element: h.div.class("onboarding-panel", "onboard-quickstart"), value: "setup" })?.children(
            h.ol.class("onboard-steps").children(
              step(1, "Install Mote", "Install mote on the Mac that runs your simulators.", "curl -fsSL https://mote.now/install.sh | sh"),
              step(2, "Start the host", "On that Mac, open mote.now/app/localhost/sessions and it connects automatically. For other devices, add --tunnel and open the pairing link it prints.", "mote host start")
            )
          )
        )
    })
  )
}

const Onboarding = <M extends DashboardMessage>(h: Html.H<M>) => {
  const step = (n: number, title: string, body: string, command: string | null) =>
    h.li.key(`${n}`).class("onboard-step").children(
      h.span.class("onboard-num", "mono").children(`${n}`),
      h.div.class("onboard-text").children(
        h.p.class("onboard-title").children(title),
        h.p.class("onboard-body").children(body),
        command === null ? null : CopyableCommand(h, {
          key: `onboard-command-${n}`,
          props: { command, copyLabel: `Copy ${command}` }
        })
      )
    )
  return h.section.class("card", "onboarding").attr("aria-label", "Get started").children(
    EmptyState(h, {
      icon: "server",
      title: "Start your mote host",
      body: "The viewer can't reach a mote daemon here. Run `mote host start` on the Mac that runs your simulators; this page reconnects on its own and needs no token on that Mac."
    }),
    h.ol.class("onboard-steps").children(
      step(1, "Install", "Install mote on the Mac that runs your simulators.", "curl -fsSL https://mote.now/install.sh | sh"),
      step(2, "Start the host", "Starts the daemon. On that Mac, open mote.now/app/localhost/sessions (or http://localhost:6080) and it connects automatically, with no token.", "mote host start"),
      step(3, "Reach it from other devices", "Add a tunnel for remote agents and phones, then open the pairing link or QR code it prints (once per browser).", "mote host start --tunnel")
    ),
    h.div.class("onboard-actions").children(
      h.button.class("btn", "btn-outline").attr("type", "button")
        .on("click", DashboardMessage.ClickedSwitchHost() as M)
        .children("Switch or add host")
    ),
    h.p.class("onboard-foot", "text-tertiary").children(
      h.span.class("dot", "dot-warn", "pulse"),
      "Waiting for ",
      h.code.class("mono").children("/api/health"),
      " …"
    )
  )
}

const FirstSession = <M extends DashboardMessage>(h: Html.H<M>) =>
  h.div.class("card", "empty-card").children(
    EmptyState(h, {
      icon: "pointer",
      title: "No sessions yet",
      body: "Start a simulator in about a second, then watch your agent drive it live, or take over in Interact mode."
    }),
    h.div.class("empty-actions").children(
      h.button.class("btn", "btn-primary").attr("type", "button")
        .on("click", DashboardMessage.ClickedNewSession() as M)
        .children(Icon(h, "plus", 14), "New Session"),
      CopyableCommand(h, {
        key: "copy-start-command",
        props: { command: "mote lease --platform ios --idle 30m", copyLabel: "Copy start command" }
      })
    )
  )

/** The queries and Commands the dashboard uses, over the `SimApi` from the App root. */
export const dashboardLayer = Layer.mergeAll(
  GetHost.layer,
  GetHostConfig.layer,
  LiveSessions.layer,
  ListRecordings.layer,
  ListDevices.layer,
  StopSession.layer,
  SwitchHost.layer,
  UpdateHostConfig.layer,
  CopyText.layer,
  Wait.layer
)

export const Dashboard = DashboardNoDeps.pipe(Component.provide(dashboardLayer))

