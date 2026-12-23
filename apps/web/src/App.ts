/**
 * The mote app root: holds the route, draws the viewer shell (top bar) for
 * /app routes, and renders the landing page at /. It owns the one `SimApi`
 * (one host connection) for the whole app.
 */
import { cloudOriginFromDomain } from "./api/cloudReplay.ts"
import { trackEvent, trackOnce, trackPageview } from "./analytics.ts"
import { didPairFromHash } from "./api/pairing.ts"
import { SkeletonCard } from "./ui/skeleton.ts"
import { Effect, Layer, Schema, Stream } from "effect"
import { AsyncResult } from "effect/reactivity"
import { Command, Component, Head, Router, Subscription, UiSchema } from "effect/ui"
import { Html, HtmlHead, HtmlSubscription } from "effect/ui/html"
import { Tooltip } from "effect/ui/kit"
import { RefreshHost, SwitchHost } from "./api/commands.ts"
import { activateDomain, activeDomain, getActiveHost, hostDomain, resolveHostByDomain } from "./api/host.ts"
import { GetHost } from "./api/queries.ts"
import { SimApi } from "./api/SimApi.ts"
import { fetchVersionManifest, isUpdateAvailable } from "./api/versionCheck.ts"
import { APP_VERSION } from "./changelog.ts"
import { HostConnection } from "./domain.ts"
import { Dashboard } from "./pages/Dashboard.ts"
import { SessionPage } from "./pages/SessionPage.ts"
import { AppNavigation, AppRoute, hostDomainOf } from "./routes.ts"
import { initThemeListener } from "./theme.ts"
import { Icon } from "./ui/icons.ts"
import { HostPill, Wordmark } from "./ui/parts.ts"

const ChangelogModal = Component.lazy("ChangelogModal", () =>
  import("./components/ChangelogModal.ts").then((m) => m.ChangelogModal)
)
const HostSwitcher = Component.lazy("HostSwitcher", () =>
  import("./components/HostSwitcher.ts").then((m) => m.HostSwitcher)
)

const LandingPage = Component.lazy("LandingPage", () =>
  import("./pages/LandingPage.ts").then((m) => m.LandingPage)
)
const LegalPage = Component.lazy("LegalPage", () =>
  import("./pages/LegalPage.ts").then((m) => m.LegalPage)
)
const RecordingsPage = Component.lazy("RecordingsPage", () =>
  import("./pages/RecordingsPage.ts").then((m) => m.RecordingsPage)
)
const RecordingPlayerPage = Component.lazy("RecordingPlayerPage", () =>
  import("./pages/RecordingPlayerPage.ts").then((m) => m.RecordingPlayerPage)
)
const SettingsPage = Component.lazy("SettingsPage", () =>
  import("./pages/SettingsPage.ts").then((m) => m.SettingsPage)
)

export const UPDATE_AVAILABLE_TOOLTIP = "Update available. Click to refresh"

export const AppMessage = UiSchema.TaggedEnum({
  ChangedRoute: { route: AppRoute },
  ClickedHome: {},
  ClickedSwitchHost: {},
  ClosedHostSwitcher: {},
  SwitchedHost: { host: Schema.NullOr(HostConnection) },
  ClickedSettings: {},
  OpenedSettingsTip: {},
  ClosedSettingsTip: {},
  OpenedVersionTip: {},
  ClosedVersionTip: {},
  ClickedChangelog: {},
  ClosedChangelog: {},
  VersionChecked: { buildId: Schema.NullOr(Schema.String) },
  ChangedTabVisibility: { visible: Schema.Boolean }
})

const CheckVersion = Command.make("mote/CheckVersion", {}, () =>
  Effect.map(Effect.promise(() => fetchVersionManifest()), (manifest) =>
    AppMessage.VersionChecked({ buildId: manifest?.buildId ?? null })
  )
)

const ReloadPage = Command.make("mote/ReloadPage", {}, () =>
  Effect.sync(() => {
    window.location.reload()
  })
)

const isSharedReplayRoute = (route: AppRoute): boolean => route._tag === "SharedReplay"

/** `/app` has no host in it: forward to the active host's sessions (`localhost` when none is saved). */
const forwardEntry = (route: AppRoute) =>
  route._tag === "Entry"
    ? AppNavigation.Sessions.replace({ params: { domain: activeDomain() } }).pipe(Command.asNoop)
    : null

/** Makes the host named in the URL the active one. Returns the host to switch the API to, if it changed. */
const hostForRoute = (route: AppRoute) => {
  const domain = hostDomainOf(route)
  if (domain === null) return undefined
  const target = resolveHostByDomain(domain)
  const active = getActiveHost()
  if (target === null || (active !== null && active.url === target.url && active.token === target.token)) {
    return undefined
  }
  return activateDomain(domain) ?? undefined
}

let hostConnectSource: "pair_link" | "manual" | "saved" = "saved"

export const AppNoDeps = Html.component({
  name: "App",
  props: Schema.Struct({ route: AppRoute }),
  model: Schema.Struct({
    route: AppRoute,
    switcherOpen: Schema.Boolean,
    changelogOpen: Schema.Boolean,
    settingsTipOpen: Schema.Boolean,
    versionTipOpen: Schema.Boolean,
    updateAvailable: Schema.Boolean,
    tabVisible: Schema.Boolean
  }),
  message: AppMessage,
  queries: {
    host: { query: GetHost, args: ({ model }) => isSharedReplayRoute(model.route) ? undefined : ({}) }
  }
}).make({
  init: ($) => {
    if (didPairFromHash()) hostConnectSource = "pair_link"
    trackPageview($.props.route)
    const forward = forwardEntry($.props.route)
    const base = $.set({
      route: $.props.route,
      switcherOpen: false,
      changelogOpen: false,
      settingsTipOpen: false,
      versionTipOpen: false,
      updateAvailable: false,
      tabVisible: true
    }).run(CheckVersion.make({}))
    return forward === null ? base : base.run(forward)
  },
  update: {
    ChangedRoute: ($, { route }) => {
      if (AppRoute.printPath(route) !== AppRoute.printPath($.model.route)) {
        trackPageview(route)
      }
      const next = $.evolve({ route })
      const host = hostForRoute(route)
      const switched = host === undefined ? next : next.run(SwitchHost.make({ host }).pipe(Command.asNoop))
      const forward = forwardEntry(route)
      return forward === null ? switched : switched.run(forward)
    },
    ClickedHome: ($) =>
      $.run(AppNavigation.Sessions.push({ params: { domain: activeDomain() } }).pipe(Command.asNoop)),
    ClickedSwitchHost: ($) => $.evolve({ switcherOpen: true }),
    ClosedHostSwitcher: ($) => $.evolve({ switcherOpen: false }),
    SwitchedHost: ($, { host }) => {
      if (host !== null) hostConnectSource = "manual"
      return $.evolve({ switcherOpen: false })
        .run(SwitchHost.make({ host }).pipe(Command.asNoop))
        .run(AppNavigation.Sessions.push({ params: { domain: hostDomain(host) } }).pipe(Command.asNoop))
    },
    ClickedSettings: ($) =>
      $.evolve({ settingsTipOpen: false }).run(
        AppNavigation.Settings.push({ params: { domain: activeDomain() } }).pipe(Command.asNoop)
      ),
    OpenedSettingsTip: ($) => $.evolve({ settingsTipOpen: true }),
    ClosedSettingsTip: ($) => $.evolve({ settingsTipOpen: false }),
    OpenedVersionTip: ($) => $.evolve({ versionTipOpen: true }),
    ClosedVersionTip: ($) => $.evolve({ versionTipOpen: false }),
    ClickedChangelog: ($) =>
      $.model.updateAvailable
        ? $.evolve({ versionTipOpen: false }).run(ReloadPage.make({}).pipe(Command.asNoop))
        : $.evolve({ versionTipOpen: false, changelogOpen: true }),
    ClosedChangelog: ($) => $.evolve({ changelogOpen: false }),
    VersionChecked: ($, { buildId }) =>
      isUpdateAvailable(buildId) ? $.evolve({ updateAvailable: true }) : $.model,
    ChangedTabVisibility: ($, { visible }) => {
      const next = $.evolve({ tabVisible: visible })
      return visible ? next.run(CheckVersion.make({})) : next
    }
  },
  subscriptions: ({ model }) => [
    Router.subscription(AppRoute, model.route, (route) => AppMessage.ChangedRoute({ route })),
    HtmlSubscription.onVisibility((visible) =>
      visible === model.tabVisible ? undefined : AppMessage.ChangedTabVisibility({ visible })
    ),
    Subscription.make(
      "theme-sync",
      Stream.callback<never>(() =>
        Effect.acquireRelease(
          Effect.sync(() => (typeof window === "undefined" ? () => {} : initThemeListener())),
          (cleanup) => Effect.sync(cleanup)
        )
      )
    )
  ],
  head: () => [Head.titleTemplate((title) => `${title} · mote`), HtmlHead.lang("en")],
  view: (h, model) => {
    const { route } = model
    if (route._tag === "Landing") {
      return h.div.class("app", "route-landing").children(
        LandingPage(h, {
          key: "landing",
          fallback: (result) =>
            result._tag === "Failure"
              ? h.div.class("page").children(
                h.div.class("card", "empty-card").children(
                  h.h1.class("empty-title").children("Couldn't load page"),
                  h.button.class("btn", "btn-outline").attr("type", "button")
                    .on("click", AppMessage.ClickedHome())
                    .children("Open app")
                )
              )
              : h.div.class("page").children(
                SkeletonCard(h, "Loading")
              )
        })
      )
    }
    const routeFallback = (label: string) => (result: { readonly _tag: "Initial" | "Failure" }) =>
      result._tag === "Failure"
        ? h.section.class("page").children(
          h.div.class("card", "empty-card").children(
            h.h1.class("empty-title").children(`Couldn't load ${label}`),
            h.button.class("btn", "btn-outline").attr("type", "button")
              .on("click", AppMessage.ClickedHome())
              .children("Back to sessions")
          )
        )
        : h.section.class("page").children(
          SkeletonCard(h, `Loading ${label}`)
        )
    const sharedReplayFallback = (result: { readonly _tag: "Initial" | "Failure" }) =>
      result._tag === "Failure"
        ? h.section.class("page").children(
          h.div.class("card", "empty-card").children(
            h.h1.class("empty-title").children("Couldn't load replay"),
            h.a.class("btn", "btn-outline").attrs({ href: AppRoute.Sessions.href({ params: { domain: activeDomain() } }) }).children("Open Mote")
          )
        )
        : h.section.class("page").children(
          SkeletonCard(h, "Loading replay")
        )
    if (route._tag === "Terms" || route._tag === "Privacy") {
      return h.div.class("app", "route-legal").children(
        LegalPage(h, {
          key: route._tag,
          props: { kind: route._tag === "Terms" ? "terms" : "privacy" },
          fallback: (result) =>
            result._tag === "Failure"
              ? h.div.class("page").children(
                h.div.class("card", "empty-card").children(
                  h.h1.class("empty-title").children("Couldn't load page"),
                  h.button.class("btn", "btn-outline").attr("type", "button")
                    .on("click", AppMessage.ClickedHome())
                    .children("Back to home")
                )
              )
              : h.div.class("page").children(
                SkeletonCard(h, "Loading")
              )
        })
      )
    }
    const routeDomain = hostDomainOf(route)
    const unknownHost = routeDomain !== null && resolveHostByDomain(routeDomain) === null
    const sharedReplay = isSharedReplayRoute(route)
    const host = sharedReplay
      ? null
      : AsyncResult.isSuccess(h.queries.host)
      ? h.queries.host.value
      : null
    const connection = host?.connection ?? null
    const health = host?.health ?? null
    if (!sharedReplay && health !== null) {
      trackOnce("host_connected", "host_connected", { path: "/app", target: hostConnectSource })
    }
    return h.div.class("app", `route-${route._tag.toLowerCase()}`).children(
      h.header.class("topbar").children(
        h.div.class("topbar-left").children(Wordmark(h, "/app")),
        sharedReplay
          ? h.div.class("topbar-right", "topbar-shared").children(
            h.span.class("shared-replay-badge").children("Shared Replay"),
            h.a.class("btn", "btn-outline", "shared-open-link")
              .attrs({ href: AppRoute.Sessions.href({ params: { domain: activeDomain() } }) })
              .on("click", () => {
                trackEvent("click_cta", { path: "/r", target: "open_mote_replay" })
                return undefined
              })
              .children("Open Mote")
          )
          : h.div.class("topbar-right").children(
            h.button.class("host-switch-btn")
              .attrs({
                type: "button",
                "aria-label": "Switch host",
                "aria-haspopup": "dialog",
                "aria-expanded": `${model.switcherOpen}`
              })
              .on("click", AppMessage.ClickedSwitchHost())
              .children(HostPill(h, host, false, host?.connection)),
            Tooltip(h, {
              key: "settings-tip",
              props: {
                open: model.settingsTipOpen,
                delay: 150,
                side: "bottom",
                sideOffset: 8,
                disableHoverablePopup: true
              },
              onEmit: {
                RequestedOpen: () => AppMessage.OpenedSettingsTip(),
                RequestedClose: () => AppMessage.ClosedSettingsTip()
              },
              view: (tooltip) =>
                h.div.class("tool-tip-wrap").children(
                  tooltip.trigger(
                    h.button.class("topbar-icon-btn", route._tag === "Settings" && "is-active")
                      .attrs({ type: "button", "aria-label": "Settings" })
                      .on("click", AppMessage.ClickedSettings())
                  ).children(Icon(h, "settings", 15)),
                  tooltip.positioner(h.div.class("tip-positioner")).children(
                    tooltip.popup(h.div.class("tip")).children("Settings")
                  )
                )
            }),
            Tooltip(h, {
              key: "version-tip",
              props: {
                open: model.versionTipOpen,
                delay: 150,
                side: "bottom",
                align: "end",
                sideOffset: 8,
                disableHoverablePopup: true
              },
              onEmit: {
                RequestedOpen: () => AppMessage.OpenedVersionTip(),
                RequestedClose: () => AppMessage.ClosedVersionTip()
              },
              view: (tooltip) =>
                h.div.class("tool-tip-wrap").children(
                  tooltip.trigger(
                    h.button.class("version-pill", "mono", model.updateAvailable && "has-update")
                      .attrs({
                        type: "button",
                        "aria-label": model.updateAvailable ? UPDATE_AVAILABLE_TOOLTIP : "Changelog",
                        "aria-haspopup": model.updateAvailable ? undefined : "dialog",
                        "aria-expanded": model.updateAvailable ? undefined : `${model.changelogOpen}`,
                        title: model.updateAvailable ? UPDATE_AVAILABLE_TOOLTIP : undefined
                      })
                      .on("click", AppMessage.ClickedChangelog())
                  ).children(
                    model.updateAvailable
                      ? h.span.class("version-update-dot").attr("aria-hidden", "true")
                      : null,
                    `v${APP_VERSION}`
                  ),
                  tooltip.positioner(h.div.class("tip-positioner")).children(
                    tooltip.popup(h.div.class("tip", model.updateAvailable && "tip-update")).children(
                      model.updateAvailable ? UPDATE_AVAILABLE_TOOLTIP : "Release notes"
                    )
                  )
                )
            })
          )
      ),
      h.main.class("main").children(
        unknownHost
          ? h.section.class("page").children(
            h.div.class("card", "empty-card").children(
              h.h1.class("empty-title").children(`Unknown host ${routeDomain}`),
              h.button.class("btn", "btn-outline").attr("type", "button")
                .on("click", AppMessage.ClickedSwitchHost())
                .children("Switch host")
            )
          )
          : AppRoute.match(route, {
          Landing: () => null,
          Terms: () => null,
          Privacy: () => null,
          Entry: (r) =>
            Dashboard(h, {
              key: AppRoute.printPath(r),
              onEmit: {
                RequestedSwitchHost: () => AppMessage.ClickedSwitchHost(),
                SwitchedHost: ({ host }) => AppMessage.SwitchedHost({ host })
              }
            }),
          Sessions: (r) =>
            Dashboard(h, {
              key: AppRoute.printPath(r),
              onEmit: {
                RequestedSwitchHost: () => AppMessage.ClickedSwitchHost(),
                SwitchedHost: ({ host }) => AppMessage.SwitchedHost({ host })
              }
            }),
          Recordings: (r) =>
            RecordingsPage(h, {
              key: AppRoute.printPath(r),
              fallback: routeFallback("recordings"),
              onEmit: {
                RequestedSwitchHost: () => AppMessage.ClickedSwitchHost()
              }
            }),
          Recording: (r) =>
            RecordingPlayerPage(h, {
              key: AppRoute.printPath(r),
              props: { id: r.params.id, initialTime: r.search.t ?? null },
              fallback: routeFallback("recording")
            }),
          SharedReplay: (r) =>
            RecordingPlayerPage(h, {
              key: AppRoute.printPath(r),
              props: {
                id: r.params.id,
                initialTime: r.search.t ?? null,
                mode: "cloud",
                cloudUrl: cloudOriginFromDomain(r.params.domain)
              },
              fallback: sharedReplayFallback
            }),
          Session: (r) => SessionPage(h, { key: AppRoute.printPath(r), props: { id: r.params.id } }),
          Settings: (r) =>
            SettingsPage(h, {
              key: `${AppRoute.printPath(r)}:${connection?.url ?? "local"}`,
              fallback: routeFallback("settings"),
              onEmit: {
                HostRemoved: ({ host }) => AppMessage.SwitchedHost({ host })
              }
            }),
          NotFound: () =>
            h.section.class("page").children(
              h.div.class("card", "empty-card").children(
                h.h1.class("empty-title").children("Page not found"),
                h.button.class("btn", "btn-outline").attr("type", "button")
                  .on("click", AppMessage.ClickedHome())
                  .children("Back to sessions")
              )
            )
        })
      ),
      model.switcherOpen
        ? HostSwitcher(h, {
          key: "host-switcher",
          props: { active: connection, health },
          onEmit: {
            RequestedClose: () => AppMessage.ClosedHostSwitcher(),
            Switched: ({ host }) => AppMessage.SwitchedHost({ host })
          }
        })
        : null,
      model.changelogOpen
        ? ChangelogModal(h, {
          key: "changelog",
          props: { hostVersion: health?.version ?? null, hostStatus: health?.status ?? null },
          onEmit: { RequestedClose: () => AppMessage.ClosedChangelog() }
        })
        : null
    )
  }
})

/** The domain wiring every page shares: one `SimApi`, the host query, and host controls. */
export const appLayer = Layer.mergeAll(
  GetHost.layer,
  SwitchHost.layer,
  RefreshHost.layer
).pipe(Layer.provideMerge(SimApi.layer))

export const App = AppNoDeps.pipe(Component.provide(appLayer))
