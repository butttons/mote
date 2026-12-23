/**
 * The New Session modal: platform, device template, name, idle timeout, a
 * live CLI preview and the Start Session CTA.
 *
 * A self-contained workflow, so it's always open while mounted: the parent
 * mounts it to open it and unmounts it on `RequestedClose` or `Started`.
 */
import { Layer, Schema } from "effect"
import { Command, Component, UiSchema } from "effect/ui"
import { Html } from "effect/ui/html"
import { Dialog, DialogDismissReason } from "effect/ui/kit"
import { trackEvent } from "../analytics.ts"
import { CopyText, StartSession } from "../api/commands.ts"
import { CopyableCommand } from "./CopyableCommand.ts"
import {
  DeviceTemplate,
  HostHealth,
  IdleTimeout,
  idleTimeoutSeconds,
  Platform
} from "../domain.ts"
import { Icon, PlatformIcon } from "../ui/icons.ts"
import { startCommand } from "../ui/parts.ts"

export const NewSessionMessage = UiSchema.TaggedEnum({
  RequestedCloseDialog: { reason: DialogDismissReason },
  ClickedCancel: {},
  PickedPlatform: { platform: Platform },
  PickedTemplate: { id: Schema.String },
  UpdatedName: { name: Schema.String },
  PickedIdle: { idle: IdleTimeout },
  ToggledRecord: {},
  ToggledPersist: {},
  SubmittedForm: {},
  SucceededStartSession: { id: Schema.String },
  FailedStartSession: { reason: Schema.String },
  ClickedCopyCommand: {},
  CopiedCommand: { ok: Schema.Boolean }
})
export type NewSessionMessage = typeof NewSessionMessage.Type

export const NewSessionEvents = UiSchema.TaggedEnum({
  RequestedClose: {},
  Started: { id: Schema.String }
})

export const NewSessionProps = Schema.Struct({
  devices: Schema.Array(DeviceTemplate),
  health: Schema.NullOr(HostHealth),
  /** Pre-select a template, e.g. from a pool strip "Lease" button. */
  templateId: Schema.NullOr(Schema.String),
  /** Host setting: start new sessions recording unless the user toggles it off. */
  recordByDefault: Schema.optional(Schema.Boolean)
})
type Props = typeof NewSessionProps.Type

const NewSessionModel = Schema.Struct({
  platform: Platform,
  templateId: Schema.NullOr(Schema.String),
  name: Schema.String,
  idle: IdleTimeout,
  /** Set once the user flips the switch; until then the form follows the host's `recordByDefault` setting. */
  record: Schema.NullOr(Schema.Boolean),
  persist: Schema.Boolean,
  starting: Schema.Boolean,
  error: Schema.NullOr(Schema.String),
  copied: Schema.Boolean
})
type Model = typeof NewSessionModel.Type

/** The best template to pre-select: warm first, then any. */
export const defaultTemplate = (devices: ReadonlyArray<DeviceTemplate>, platform: Platform) => {
  const candidates = devices.filter((d) => d.platform === platform)
  return (candidates.find((d) => d.warm > 0) ?? candidates[0])?.id ?? null
}

const selected = (props: Props, model: Model) =>
  props.devices.find((d) => d.id === model.templateId && d.platform === model.platform) ?? null

const readiness = (device: DeviceTemplate | null) =>
  device === null
    ? { tone: "muted", label: "Pick a device" }
    : device.warm > 0
    ? { tone: "live", label: `${device.warm} warm · instant` }
    : device.booting > 0
    ? { tone: "warn", label: `booting · ~${device.bootEtaSec ?? 30}s` }
    : { tone: "muted", label: `cold boot ~${device.bootEtaSec ?? 30}s` }

const freeSlots = (health: HostHealth | null) =>
  health === null ? 0 : Math.max(0, health.maxSessions - health.activeSessions)

/** Only send an explicit `record` when it differs from the host default. */
/** What the Record switch shows: the user's choice, else the live host setting. */
const effectiveRecord = (model: Model, props: { readonly recordByDefault?: boolean | undefined }): boolean =>
  model.record ?? props.recordByDefault ?? false

const recordOverride = (record: boolean, recordByDefault: boolean): boolean | undefined =>
  record ? true : recordByDefault ? false : undefined

const idleOptions: ReadonlyArray<readonly [IdleTimeout, string]> = [["10m", "10m"], ["30m", "30m"], ["1h", "1h"], [
  "off",
  "Off"
]]

export const NewSessionDialogNoDeps = Html.component({
  name: "NewSessionDialog",
  props: NewSessionProps,
  model: NewSessionModel,
  message: NewSessionMessage,
  events: NewSessionEvents
}).make({
  init: ($) => {
    const preset = $.props.devices.find((d) => d.id === $.props.templateId)
    const platform = preset?.platform ?? (
      $.props.devices.some((d) => d.platform === "ios") || $.props.devices.length === 0 ? "ios" : "android"
    )
    return {
      platform,
      templateId: preset?.id ?? defaultTemplate($.props.devices, platform),
      name: "",
      idle: "30m",
      record: null,
      persist: false,
      starting: false,
      error: null,
      copied: false
    }
  },
  update: {
    // A press outside keeps a half-filled form open; Escape and Cancel close.
    RequestedCloseDialog: ($, { reason }) =>
      $.model.starting || (reason === "outside-press" && $.model.name !== "")
        ? $.model
        : $.emit(NewSessionEvents.RequestedClose()),
    ClickedCancel: ($) => $.emit(NewSessionEvents.RequestedClose()),
    PickedPlatform: ($, { platform }) =>
      platform === $.model.platform
        ? $.model
        : $.evolve({
          platform,
          templateId: defaultTemplate($.props.devices, platform),
          error: null
        }),
    PickedTemplate: ($, { id }) => $.evolve({ templateId: id, error: null }),
    UpdatedName: ($, { name }) => $.evolve({ name, error: null }),
    PickedIdle: ($, { idle }) => $.evolve({ idle }),
    ToggledRecord: ($) => $.evolve({ record: !effectiveRecord($.model, $.props) }),
    ToggledPersist: ($) => $.evolve({ persist: !$.model.persist, error: null }),
    SubmittedForm: ($) => {
      const device = selected($.props, $.model)
      if ($.model.starting) return $.model
      if (device === null) return $.evolve({ error: "Pick a device first." })
      if ($.props.health === null) return $.evolve({ error: "The host is offline. Run `mote host start`." })
      const trimmedName = $.model.name.trim()
      if ($.model.persist && trimmedName === "") {
        return $.evolve({ error: "Session name is required when persisting state." })
      }
      // Always send the toggle's value: the dialog's copy of the host default may be stale or unloaded.
      return $.evolve({ starting: true, error: null }).run(
        StartSession.make({
          request: {
            platform: $.model.platform,
            templateId: device.id,
            name: trimmedName === "" ? null : trimmedName,
            idleTimeoutSec: idleTimeoutSeconds($.model.idle),
            record: effectiveRecord($.model, $.props),
            ...( $.model.persist ? { persist: true } : {} ),
            // Don't hold the dialog open for the boot: the session page shows progress.
            async: true
          }
        }).pipe(Command.match({
          onSuccess: (session) => NewSessionMessage.SucceededStartSession({ id: session.id }),
          onFailure: (error) => NewSessionMessage.FailedStartSession({ reason: error.reason })
        }))
      )
    },
    SucceededStartSession: ($, { id }) => {
      trackEvent("session_created", { path: "/app", target: $.model.platform })
      return $.evolve({ starting: false }).emit(NewSessionEvents.Started({ id }))
    },
    FailedStartSession: ($, { reason }) => $.evolve({ starting: false, error: reason }),
    ClickedCopyCommand: ($) =>
      $.run(
        CopyText.make({
          text: startCommand({
            platform: $.model.platform,
            device: selected($.props, $.model)?.name ?? null,
            idle: $.model.idle,
            name: $.model.name,
            record: recordOverride(effectiveRecord($.model, $.props), $.props.recordByDefault ?? false),
            persist: $.model.persist
          })
        }).pipe(Command.map((ok) => NewSessionMessage.CopiedCommand({ ok })))
      ),
    CopiedCommand: ($, { ok }) => $.evolve({ copied: ok })
  },
  view: (h, model) => {
    const props = h.props
    const device = selected(props, model)
    const templates = props.devices.filter((d) => d.platform === model.platform)
    const slots = freeSlots(props.health)
    const command = startCommand({
      platform: model.platform,
      device: device?.name ?? null,
      idle: model.idle,
      name: model.name,
      record: recordOverride(effectiveRecord(model, props), props.recordByDefault ?? false),
      persist: model.persist
    })
    const platformCard = (platform: Platform, label: string, tool: string) => {
      const rows = props.devices.filter((d) => d.platform === platform)
      const warm = rows.reduce((n, d) => n + d.warm, 0)
      const booting = rows.reduce((n, d) => n + d.booting, 0)
      const active = model.platform === platform
      return h.button
        .key(platform)
        .class("platform-card", active && "is-selected")
        .attrs({ type: "button", role: "radio", "aria-checked": `${active}`, "aria-label": label })
        .on("click", NewSessionMessage.PickedPlatform({ platform }))
        .children(
          h.span.class("platform-glyph", `glyph-${platform}`).children(PlatformIcon(h, platform, 20, "brand")),
          h.span.class("platform-text").children(
            h.span.class("platform-name").children(label),
            h.span.class("platform-meta", "mono").children(
              rows.length === 0
                ? `${tool} · no templates`
                : `${tool} · ${warm} warm${booting > 0 ? `, ${booting} booting` : ""}`
            )
          ),
          h.span.class("radio-mark", active && "is-on").children(active ? Icon(h, "check", 12) : null)
        )
    }
    return Dialog(h, {
      props: { open: true },
      onEmit: {
        RequestedOpen: () => undefined,
        RequestedClose: ({ reason }) => NewSessionMessage.RequestedCloseDialog({ reason }),
        Settled: () => undefined
      },
      view: (dialog) =>
        h.div.class("dialog-host").children(dialog.portal(h.div)?.children(
          dialog.backdrop(h.div.class("modal-backdrop")),
          dialog.viewport(h.div.class("modal-viewport")).children(
            dialog.popup(h.div.class("modal")).children(
              h.form.class("modal-form").on("submit", NewSessionMessage.SubmittedForm())
                .on(
                  "keydown",
                  ({ key, meta, ctrl }) =>
                    key === "Enter" && (meta || ctrl) ? NewSessionMessage.SubmittedForm() : undefined,
                  { preventDefault: true }
                )
                .children(
                  h.div.class("modal-head").children(
                    h.div.children(
                      dialog.title(h.h2.class("modal-title")).children("New session"),
                      dialog.description(h.p.class("modal-sub")).children(
                        "Start a simulator on ",
                        h.span.class("mono", "text-strong").children(props.health?.host ?? "your host"),
                        ` · ${slots} of ${props.health?.maxSessions ?? 0} slots free`
                      )
                    ),
                    dialog.close(h.button.class("icon-btn", "round")).attrs({ type: "button", "aria-label": "Close" })
                      .children(Icon(h, "x", 14))
                  ),
                  h.div.class("modal-body").children(
                    h.div.class("field-label").attr("id", "ns-platform").children("Platform"),
                    h.div.class("platform-grid").attrs({ role: "radiogroup", "aria-labelledby": "ns-platform" })
                      .children(
                        platformCard("ios", "iOS", "simctl"),
                        platformCard("android", "Android", "adb")
                      ),
                    h.div.class("field-row").children(
                      h.div.class("field-label").attr("id", "ns-template").children("Device"),
                      h.div.class("field-hint", "mono").children(
                        model.platform === "ios" ? "from xcrun simctl list" : "from emulator -list-avds"
                      )
                    ),
                    templates.length === 0
                      ? h.div.class("template-empty").children(
                        h.p.children(
                          `No ${model.platform === "ios" ? "iOS simulator" : "Android emulator"} templates yet.`
                        ),
                        h.code.class("mono").children("mote host init")
                      )
                      : h.div.class("template-list-wrap", templates.length > 4 && "is-scrollable").children(
                        h.div.class("template-list").attrs({ role: "radiogroup", "aria-labelledby": "ns-template" })
                          .children(templates.map((t) => {
                            const on = t.id === model.templateId
                            const ready = readiness(t)
                            return h.button
                              .key(t.id)
                              .class("template-row", on && "is-selected")
                              .attrs({ type: "button", role: "radio", "aria-checked": `${on}`, "aria-label": t.name })
                              .on("click", NewSessionMessage.PickedTemplate({ id: t.id }))
                              .children(
                                h.span.class("radio", on && "is-on"),
                                h.span.class("template-text").children(
                                  h.span.class("template-name").children(t.name),
                                  h.span.class("template-meta", "mono").children(`${t.runtime} · ${t.resolution}`)
                                ),
                                h.span.class("readiness", `tone-${ready.tone}`).children(
                                  h.span.class("dot", `dot-${ready.tone}`),
                                  ready.label
                                )
                              )
                          }))
                      ),
                    h.div.class("field-split").children(
                      h.label.class("field").children(
                        h.span.class("field-label").children(
                          "Session name ",
                          h.span.class("text-tertiary").children(model.persist ? "· required" : "· optional")
                        ),
                        h.input.class("text-input", "mono")
                          .attrs({ type: "text", placeholder: "pr-123-checkout", autocomplete: "off", spellcheck: "false" })
                          .value(model.name)
                          .on("input", ({ value }) => NewSessionMessage.UpdatedName({ name: value }))
                      ),
                      h.div.class("field").children(
                        h.span.class("field-label").attr("id", "ns-idle").children("Idle timeout"),
                        h.div.class("segmented", "mono").attrs({ role: "radiogroup", "aria-labelledby": "ns-idle" })
                          .children(idleOptions.map(([idle, label]) =>
                            h.button
                              .key(idle)
                              .class("segment", model.idle === idle && "is-active")
                              .attrs({
                                type: "button",
                                role: "radio",
                                "aria-checked": `${model.idle === idle}`,
                                "aria-label": `Idle timeout ${label}`
                              })
                              .on("click", NewSessionMessage.PickedIdle({ idle }))
                              .children(label)
                          ))
                      )
                    ),
                    h.div.class("record-toggle-row").children(
                      h.div.class("record-toggle-text").children(
                        h.span.class("field-label").attr("id", "ns-record").children("Record session"),
                        h.span.class("record-toggle-hint").children("Save MP4 video and synced activity timeline")
                      ),
                      h.button
                        .class("switch-btn", effectiveRecord(model, props) && "is-on")
                        .attrs({
                          type: "button",
                          role: "switch",
                          "aria-checked": `${effectiveRecord(model, props)}`,
                          "aria-labelledby": "ns-record"
                        })
                        .on("click", NewSessionMessage.ToggledRecord())
                        .children(h.span.class("switch-thumb"))
                    ),
                    h.div.class("record-toggle-row").children(
                      h.div.class("record-toggle-text").children(
                        h.span.class("field-label").attr("id", "ns-persist").children("Persist session"),
                        h.span.class("record-toggle-hint").children(
                          model.platform === "ios"
                            ? "Keep simulator clone on stop and resume by name"
                            : "Keep writable AVD clone on stop and resume by name"
                        )
                      ),
                      h.button
                        .class("switch-btn", model.persist && "is-on")
                        .attrs({
                          type: "button",
                          role: "switch",
                          "aria-checked": `${model.persist}`,
                          "aria-labelledby": "ns-persist"
                        })
                        .on("click", NewSessionMessage.ToggledPersist())
                        .children(h.span.class("switch-thumb"))
                    )
                  ),
                  h.div.class("modal-foot").children(
                    CopyableCommand(h, {
                      key: "cli-equivalent",
                      props: { command, codeLabel: "CLI equivalent", copyLabel: "Copy command" }
                    }),
                    model.error === null
                      ? null
                      : h.p.class("form-error").attr("role", "alert").children(model.error),
                    h.div.class("modal-actions").children(
                      h.p.class("ready-hint").children(
                        device === null
                          ? "Pick a device to continue"
                          : device.warm > 0
                          ? ["Ready in ", h.span.class("text-success").children("~1s"), " (already booted)"]
                          : `Cold boot ~${device.bootEtaSec ?? 30}s`
                      ),
                      h.div.class("modal-buttons").children(
                        h.button.class("btn", "btn-ghost").attr("type", "button")
                          .on("click", NewSessionMessage.ClickedCancel())
                          .children("Cancel"),
                        h.button.class("btn", "btn-primary").attr("type", "submit")
                          .disabled(model.starting || device === null)
                          .children(
                            model.starting ? "Creating…" : "Create session",
                            h.kbd.class("kbd").attr("aria-hidden", "true").children("⌘↵")
                          )
                      )
                    )
                  )
                )
            )
          )
        ))
    })
  }
})

// `SimApi` comes from the App root, which owns the one host connection.
export const NewSessionDialog = NewSessionDialogNoDeps.pipe(
  Component.provide(Layer.mergeAll(StartSession.layer, CopyText.layer))
)
