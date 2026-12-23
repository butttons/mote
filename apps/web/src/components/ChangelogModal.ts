/**
 * Changelog modal opened from the topbar version pill. It shows the UI
 * release notes and compares the UI version with the connected daemon version.
 */
import { Schema } from "effect"
import { UiSchema } from "effect/ui"
import { Html } from "effect/ui/html"
import { Dialog } from "effect/ui/kit"
import { APP_VERSION, RELEASES } from "../changelog.ts"
import { Icon } from "../ui/icons.ts"
import { capabilityLabel } from "../ui/parts.ts"

export const ChangelogEvents = UiSchema.TaggedEnum({
  RequestedClose: {}
})

export const ChangelogProps = Schema.Struct({
  hostVersion: Schema.optional(Schema.NullOr(Schema.String)),
  hostStatus: Schema.optional(Schema.NullOr(Schema.String))
})
type Props = typeof ChangelogProps.Type

const ChangelogMessage = UiSchema.TaggedEnum({ RequestedClose: {} })

export const ChangelogModalNoDeps = Html.component({
  name: "ChangelogModal",
  props: ChangelogProps,
  model: Schema.Struct({}),
  message: ChangelogMessage,
  events: ChangelogEvents
}).make({
  init: () => ({}),
  update: {
    RequestedClose: ($) => $.emit(ChangelogEvents.RequestedClose())
  },
  view: (h) => {
    const props: Props = h.props
    const hostVersion = props.hostVersion ?? null
    const hostStatus = props.hostStatus ?? null
    const mismatch = hostVersion !== null && hostVersion !== APP_VERSION
    const connected = hostVersion !== null && hostStatus !== "offline"
    return h.div.class("changelog-dialog-host").children(
      Dialog(h, {
        key: "changelog-dialog",
        props: { open: true, modal: true },
        onEmit: {
          RequestedOpen: () => undefined,
          RequestedClose: () => ChangelogMessage.RequestedClose(),
          Settled: () => undefined
        },
        view: (dialog) =>
          h.div.class("changelog-dialog-layer").children(
            dialog.portal(h.div)?.children(
              dialog.backdrop(h.div.class("changelog-backdrop")),
              dialog.viewport(h.div.class("changelog-layer")).children(
                dialog.popup(h.div.class("changelog-modal")).children(
                  h.div.class("changelog-head").children(
                    h.div.children(
                      dialog.title(h.h2.class("changelog-title")).children("Changelog"),
                      dialog.description(h.p.class("changelog-sub")).children(
                        "mote viewer releases and connected host version."
                      )
                    ),
                    dialog.close(h.button.class("icon-btn", "round")).attrs({ "aria-label": "Close changelog" })
                      .children(Icon(h, "x", 14))
                  ),
                  h.div.class("changelog-versions").children(
                    h.div.class("changelog-version-row").children(
                      h.span.class("changelog-label").children("Viewer UI"),
                      h.span.class("changelog-value", "mono").children(`v${APP_VERSION}`)
                    ),
                    h.div.class("changelog-version-row").children(
                      h.span.class("changelog-label").children("Host daemon"),
                      h.span.class("changelog-value", "mono").children(
                        hostVersion === null ? "not connected" : `v${hostVersion}`
                      )
                    ),
                    mismatch
                      ? h.p.class("changelog-mismatch").attr("role", "status").children(
                        `Daemon v${hostVersion} differs from UI v${APP_VERSION}. Unsupported features stay hidden or fall back automatically.`
                      )
                      : null
                  ),
                  h.div.class("changelog-body").children(
                    RELEASES.map((release) =>
                      h.section.key(release.version).class("release").children(
                        h.div.class("release-head").children(
                          h.h3.class("release-version", "mono").children(`v${release.version}`),
                          h.span.class("release-date", "mono").children(release.date)
                        ),
                        release.capabilities && release.capabilities.length > 0
                          ? h.div.class("release-capabilities").attr("aria-label", "Added capabilities").children(
                            release.capabilities.map((cap) =>
                              h.span.key(cap).class("cap-badge", "is-on").attrs({ title: cap }).children(
                                Icon(h, "check", 10),
                                capabilityLabel(cap)
                              )
                            )
                          )
                          : null,
                        h.ul.class("release-notes").children(
                          release.highlights.map((note, index) =>
                            h.li.key(`${index}`).children(note)
                          )
                        )
                      )
                    ),
                    h.p.class("changelog-foot", "text-tertiary").children(
                      connected
                        ? "Connected host capabilities are negotiated from GET /api/health."
                        : "Connect a host to see its daemon version here."
                    )
                  )
                )
              )
            )
          )
      })
    )
  }
})

export const ChangelogModal = ChangelogModalNoDeps
