/**
 * The Host Switcher popover opened from the top-bar host pill. Lists the
 * same-origin daemon plus saved remote hosts and lets you add a new
 * `{ name, url, token }` host, rename nicknames, and pair a phone.
 */
import { Effect, Schema } from "effect"
import { Command, Component, UiSchema } from "effect/ui"
import { Html } from "effect/ui/html"
import { Dialog } from "effect/ui/kit"
import { CopyText } from "../api/commands.ts"
import {
  isValidHostUrl,
  listHosts,
  LOCALHOST_HOST,
  LOCALHOST_PRESET_URL,
  normalizeHostUrl,
  sameOriginHost,
  sameOriginLabel,
  saveRemoteHost,
  setActiveHost
} from "../api/host.ts"
import { currentOrigin, pairingLinkForHost } from "../api/pairing.ts"
import { HostConnection, HostHealth } from "../domain.ts"
import { APP_VERSION } from "../changelog.ts"
import { Icon } from "../ui/icons.ts"

export const HostSwitcherMessage = UiSchema.TaggedEnum({
  UpdatedName: { name: Schema.String },
  UpdatedUrl: { url: Schema.String },
  UpdatedToken: { token: Schema.String },
  SubmittedForm: {},
  PickedHost: { url: Schema.String },
  ClickedLocalhostPreset: {},
  RequestedClose: {},
  ClickedPairDevice: {},
  GeneratedPairQr: { svg: Schema.String },
  FailedPairQr: { reason: Schema.String },
  ClosedPairDevice: {},
  ClickedCopyPairLink: {},
  CopiedPairLink: { ok: Schema.Boolean },
  ClickedCopyCliCommand: {},
  CopiedCliCommand: { ok: Schema.Boolean }
})
export type HostSwitcherMessage = typeof HostSwitcherMessage.Type

export const HostSwitcherEvents = UiSchema.TaggedEnum({
  RequestedClose: {},
  Switched: { host: Schema.NullOr(HostConnection) }
})

export const HostSwitcherProps = Schema.Struct({
  active: Schema.NullOr(HostConnection),
  health: Schema.optional(Schema.NullOr(HostHealth))
})
type Props = typeof HostSwitcherProps.Type
const HostSwitcherModel = Schema.Struct({
  hosts: Schema.Array(HostConnection),
  name: Schema.String,
  url: Schema.String,
  token: Schema.String,
  error: Schema.NullOr(Schema.String),
  pairOpen: Schema.Boolean,
  pairLink: Schema.String,
  pairSvg: Schema.NullOr(Schema.String),
  pairError: Schema.NullOr(Schema.String),
  pairCopied: Schema.Boolean,
  cliCopied: Schema.Boolean
})
type Model = typeof HostSwitcherModel.Type

const hostForUrl = (hosts: ReadonlyArray<HostConnection>, url: string): HostConnection | null =>
  url === "" ? LOCALHOST_HOST : hosts.find((host) => host.url === url) ?? null

const activeMeta = (host: HostConnection, origin: string) => host.url === "" ? origin : host.url

const svgDataUrl = (svg: string): string => `data:image/svg+xml;charset=utf-8,${encodeURIComponent(svg)}`

export const cliAddSnippet = (host: HostConnection): string =>
  `mote host add ${host.url} --name ${host.name} --token "$MOTE_AUTH_TOKEN"`

export const GeneratePairQr = Command.make(
  "GeneratePairQr",
  { args: { text: Schema.String } },
  ({ text }) =>
    Effect.tryPromise({
      try: async () => {
        const QRCode = await import("qrcode")
        return QRCode.toString(text, { type: "svg", margin: 1, width: 240 })
      },
      catch: (error) => (error instanceof Error ? error : new Error(String(error)))
    }).pipe(
      Effect.match({
        onSuccess: (svg) => HostSwitcherMessage.GeneratedPairQr({ svg }),
        onFailure: (error) => HostSwitcherMessage.FailedPairQr({ reason: error.message })
      })
    )
)

export const HostSwitcherNoDeps = Html.component({
  name: "HostSwitcher",
  props: HostSwitcherProps,
  model: HostSwitcherModel,
  message: HostSwitcherMessage,
  events: HostSwitcherEvents
}).make({
  init: (): Model => ({
    hosts: listHosts(),
    name: "",
    url: "",
    token: "",
    error: null,
    pairOpen: false,
    pairLink: "",
    pairSvg: null,
    pairError: null,
    pairCopied: false,
    cliCopied: false
  }),
  update: {
    UpdatedName: ($, { name }) => $.evolve({ name }),
    UpdatedUrl: ($, { url }) => $.evolve({ url, error: null }),
    UpdatedToken: ($, { token }) => $.evolve({ token }),
    SubmittedForm: ($) => {
      const url = normalizeHostUrl($.model.url)
      if (!isValidHostUrl(url)) return $.evolve({ error: "Enter a full http(s) URL." })
      const u = new URL(url)
      if (u.protocol !== "http:" && u.protocol !== "https:") {
        return $.evolve({ error: "Only http:// and https:// hosts are supported." })
      }
      const host: HostConnection = {
        name: $.model.name.trim() === "" ? u.host : $.model.name.trim(),
        url,
        token: $.model.token.trim()
      }
      const hosts = saveRemoteHost(host)
      const saved = hosts.find((entry) => entry.url === url) ?? host
      setActiveHost(saved)
      return $.evolve({ hosts, name: "", url: "", token: "", error: null })
        .emit(HostSwitcherEvents.Switched({ host: saved }))
    },
    PickedHost: ($, { url }) => {
      if (url === $.props.active?.url) return $.emit(HostSwitcherEvents.RequestedClose())
      const host = hostForUrl($.model.hosts, url)
      if (host === null) return $.model
      setActiveHost(host)
      return $.emit(HostSwitcherEvents.Switched({ host }))
    },
    ClickedLocalhostPreset: ($) => {
      const hosts = saveRemoteHost({ name: "", url: LOCALHOST_PRESET_URL, token: "" })
      const saved = hosts.find((entry) => entry.url === LOCALHOST_PRESET_URL) ?? {
        name: "localhost:6080",
        url: LOCALHOST_PRESET_URL,
        token: ""
      }
      setActiveHost(saved)
      return $.evolve({ hosts, error: null }).emit(HostSwitcherEvents.Switched({ host: saved }))
    },
    RequestedClose: ($) => $.emit(HostSwitcherEvents.RequestedClose()),
    ClickedPairDevice: ($) => {
      const active = $.props.active
      if (active === null || active.url === "") return $.model
      const link = pairingLinkForHost(active, currentOrigin())
      return $.evolve({ pairOpen: true, pairLink: link, pairSvg: null, pairError: null, pairCopied: false, cliCopied: false })
        .run(GeneratePairQr.make({ text: link }))
    },
    GeneratedPairQr: ($, { svg }) => $.evolve({ pairSvg: svg, pairError: null }),
    FailedPairQr: ($, { reason }) => $.evolve({ pairError: reason }),
    ClosedPairDevice: ($) => $.evolve({ pairOpen: false, pairSvg: null, pairError: null, pairCopied: false, cliCopied: false }),
    ClickedCopyPairLink: ($) =>
      $.run(
        CopyText.make({ text: $.model.pairLink }).pipe(
          Command.map((ok) => HostSwitcherMessage.CopiedPairLink({ ok }))
        )
      ),
    CopiedPairLink: ($, { ok }) => $.evolve({ pairCopied: ok }),
    ClickedCopyCliCommand: ($) => {
      const active = $.props.active
      if (active === null || active.url === "") return $.model
      return $.run(
        CopyText.make({ text: cliAddSnippet(active) }).pipe(
          Command.map((ok) => HostSwitcherMessage.CopiedCliCommand({ ok }))
        )
      )
    },
    CopiedCliCommand: ($, { ok }) => $.evolve({ cliCopied: ok }),

  },
  view: (h, model) => {
    const props: Props = h.props
    const origin = sameOriginLabel()
    const health = props.health ?? null
    const activeHost = props.active
    return h.div.class("host-dialog-host").children(
      Dialog(h, {
        key: "host-dialog",
        props: { open: true, modal: true },
        onEmit: {
          RequestedOpen: () => undefined,
          RequestedClose: () => HostSwitcherMessage.RequestedClose(),
          Settled: () => undefined
        },
        view: (dialog) =>
          h.div.class("host-dialog-layer").children(
            dialog.portal(h.div)?.children(
              dialog.backdrop(h.div.class("host-backdrop")),
              dialog.viewport(h.div.class("host-layer")).children(
                dialog.popup(h.div.class("host-popover")).children(
                  h.div.class("host-popover-head").children(
                    h.div.children(
                      dialog.title(h.h2.class("host-popover-title")).children("Hosts"),
                      dialog.description(h.p.class("host-popover-sub")).children("Switch or add a mote host.")
                    ),
                    dialog.close(h.button.class("icon-btn", "round")).attrs({ "aria-label": "Close" })
                      .children(Icon(h, "x", 14))
                  ),
                  h.div.class("host-list").attr("role", "list").children(
                    model.hosts.map((host) => {
                      const active = props.active !== null && host.url === props.active.url
                      const key = host.url === "" ? "localhost" : host.url
                      return h.div.key(key).class("host-row", active && "is-active").attr("role", "listitem").children(
                        h.button.class("host-option")
                          .attrs({ type: "button", "aria-pressed": `${active}` })
                          .on("click", HostSwitcherMessage.PickedHost({ url: host.url }))
                          .children(
                            h.span.class("host-radio", active && "is-on"),
                            h.span.class("host-option-text").children(
                              h.span.class("host-option-name").children(host.name),
                              h.span.class("host-option-url", "mono").children(activeMeta(host, origin)),
                              active && health !== null && health.version !== APP_VERSION
                                ? h.span.class("host-version-mismatch", "mono")
                                  .attr("title", `Daemon v${health.version} differs from UI v${APP_VERSION}`)
                                  .children(`daemon v${health.version}`)
                                : null
                            ),
                            active ? h.span.class("host-check").children(Icon(h, "check", 13)) : null
                          )
                      )
                    })
                  ),
                  model.hosts.length === 0
                    ? h.div.class("host-empty").attrs({ role: "status" }).children(
                      h.p.class("host-empty-title").children("No host connected"),
                      h.p.class("host-empty-body").children("Add a host below to connect the viewer to your mote daemon.")
                    )
                    : null,
                  props.active === null || props.active.url === ""
                    ? null
                    : h.div.class("host-pair-row").children(
                      h.button.class("btn", "btn-outline", "host-pair-btn")
                        .attrs({ type: "button" })
                        .on("click", HostSwitcherMessage.ClickedPairDevice())
                        .children(Icon(h, "scan", 14), "Pair device (QR)")
                    ),
                  h.form.class("host-form").on("submit", HostSwitcherMessage.SubmittedForm()).children(
                    h.p.class("host-form-title").children("Add remote host"),
                    h.label.class("host-field").children(
                      h.span.class("field-label").children("Name"),
                      h.input.class("text-input")
                        .attrs({ type: "text", placeholder: "my-mac-mini", autocomplete: "off", spellcheck: "false" })
                        .value(model.name)
                        .on("input", ({ value }) => HostSwitcherMessage.UpdatedName({ name: value }))
                    ),
                    h.label.class("host-field").children(
                      h.span.class("field-label").children("URL"),
                      h.input.class("text-input", "mono")
                        .attrs({
                          type: "text",
                          inputmode: "url",
                          placeholder: "https://sim.example.com",
                          autocomplete: "off",
                          spellcheck: "false"
                        })
                        .value(model.url)
                        .on("input", ({ value }) => HostSwitcherMessage.UpdatedUrl({ url: value }))
                    ),
                    h.label.class("host-field").children(
                      h.span.class("field-label").children(
                        "Token ",
                        h.span.class("text-tertiary").children("· optional")
                      ),
                      h.input.class("text-input", "mono")
                        .attrs({ type: "password", placeholder: "<token>", autocomplete: "off", spellcheck: "false" })
                        .value(model.token)
                        .on("input", ({ value }) => HostSwitcherMessage.UpdatedToken({ token: value }))
                    ),
                    model.error === null
                      ? null
                      : h.p.class("form-error").attr("role", "alert").children(model.error),
                    h.button.class("btn", "btn-outline", "host-preset-btn").attrs({ type: "button" })
                      .on("click", HostSwitcherMessage.ClickedLocalhostPreset())
                      .children(Icon(h, "plus", 14), "Add localhost:6080"),
                    h.button.class("btn", "btn-primary", "host-submit").attr("type", "submit")
                      .children(Icon(h, "plus", 14), "Add & connect")
                  )
                )
              )
            ),
            activeHost === null
              ? null
              : Dialog(h, {
                key: "pair-dialog",
                props: { open: model.pairOpen, modal: true, forceRenderBackdrop: true },
                onEmit: {
                  RequestedOpen: () => undefined,
                  RequestedClose: () => HostSwitcherMessage.ClosedPairDevice(),
                  Settled: () => undefined
                },
                view: (pair) =>
                  h.div.class("pair-dialog-layer").children(
                    pair.portal(h.div)?.children(
                      pair.backdrop(h.div.class("pair-backdrop")),
                      pair.viewport(h.div.class("pair-layer")).children(
                        pair.popup(h.div.class("pair-modal")).children(
                          h.div.class("pair-head").children(
                            h.div.children(
                              pair.title(h.h2.class("pair-title")).children("Pair device"),
                              pair.description(h.p.class("pair-sub")).children(`Connect a phone to ${activeHost.name}.`)
                            ),
                            pair.close(h.button.class("icon-btn", "round")).attrs({ "aria-label": "Close pair dialog" })
                              .children(Icon(h, "x", 14))
                          ),
                          h.div.class("pair-body").children(
                            model.pairError !== null
                              ? h.p.class("form-error").attr("role", "alert").children(model.pairError)
                              : model.pairSvg === null
                              ? h.div.class("pair-qr", "pair-qr-loading").attrs({ "aria-busy": "true" })
                                .children("Generating QR code…")
                              : h.div.class("pair-qr").children(
                                h.img.class("pair-qr-img").attrs({
                                  src: svgDataUrl(model.pairSvg),
                                  alt: "Pairing QR code",
                                  width: "240",
                                  height: "240"
                                })
                              ),
                            h.p.class("pair-note").children(
                              "Scan with your phone camera to connect instantly. The token stays in the URL hash and never leaves your browser."
                            ),
                            h.div.class("pair-link-row").children(
                              h.code.class("pair-link-text", "mono").children(model.pairLink),
                              h.button.class("btn", "btn-primary", "pair-copy").attrs({ type: "button" })
                                .on("click", HostSwitcherMessage.ClickedCopyPairLink())
                                .children(Icon(h, "copy", 13), "Copy pairing link")
                            ),
                            model.pairCopied
                              ? h.p.class("pair-copied").attr("role", "status").children("Pairing link copied.")
                              : null,
                            h.div.class("pair-cli-section").children(
                              h.span.class("field-label").children("CLI / MCP (colleagues)"),
                              h.div.class("pair-link-row").children(
                                h.code.class("pair-link-text", "mono").children(cliAddSnippet(activeHost)),
                                h.button.class("btn", "btn-outline", "pair-copy").attrs({ type: "button" })
                                  .on("click", HostSwitcherMessage.ClickedCopyCliCommand())
                                  .children(Icon(h, "copy", 13), "Copy CLI command")
                              ),
                              model.cliCopied
                                ? h.p.class("pair-copied").attr("role", "status").children("CLI command copied.")
                                : null
                            )
                          )
                        )
                      )
                    )
                  )
              })
          )
      })
    )
  }
})

export const HostSwitcher = HostSwitcherNoDeps.pipe(
  Component.provide(CopyText.layer)
)
