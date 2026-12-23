/**
 * Reusable single-line copyable CLI command pill: muted `$` prompt, monospace
 * command, and a built-in Copy icon button with 1.5s check-mark feedback.
 */
import { Layer, Schema } from "effect"
import { Command, Component, UiSchema } from "effect/ui"
import { Html } from "effect/ui/html"
import { CopyText, Wait } from "../api/commands.ts"
import { Icon } from "../ui/icons.ts"

export const CopyableCommandProps = Schema.Struct({
  command: Schema.String,
  copyLabel: Schema.optional(Schema.String),
  codeLabel: Schema.optional(Schema.String)
})

export const CopyableCommandMessage = UiSchema.TaggedEnum({
  Clicked: {},
  Copied: { ok: Schema.Boolean, seq: Schema.Number },
  Expired: { seq: Schema.Number }
})

export const CopyableCommandNoDeps = Html.component({
  name: "CopyableCommand",
  props: CopyableCommandProps,
  model: Schema.Struct({ copied: Schema.Boolean, seq: Schema.Number }),
  message: CopyableCommandMessage
}).make({
  init: () => ({ copied: false, seq: 0 }),
  update: {
    Clicked: ($) => {
      const seq = $.model.seq + 1
      return $.run(
        CopyText.make({ text: $.props.command }).pipe(
          Command.map((ok) => CopyableCommandMessage.Copied({ ok, seq }))
        )
      )
    },
    Copied: ($, { ok, seq }) =>
      ok
        ? $.evolve({ copied: true, seq }).run(
          Wait.make({ ms: 1500 }).pipe(Command.map(() => CopyableCommandMessage.Expired({ seq })))
        )
        : $.evolve({ copied: false, seq }),
    Expired: ($, { seq }) => ($.model.seq === seq ? $.evolve({ copied: false }) : $.model)
  },
  view: (h, model) => {
    const label = model.copied ? "Copied" : h.props.copyLabel ?? "Copy command"
    return h.div.class("copyable-command", model.copied && "is-copied").children(
      h.span.class("copyable-command-prompt", "mono").attr("aria-hidden", "true").children("$"),
      h.code
        .class("copyable-command-text", "mono")
        .attrs(h.props.codeLabel === undefined ? {} : { "aria-label": h.props.codeLabel })
        .children(h.props.command),
      h.button
        .class("copyable-command-copy")
        .attrs({ type: "button", "aria-label": label, title: label })
        .on("click", CopyableCommandMessage.Clicked())
        .children(Icon(h, model.copied ? "check" : "copy", 13))
    )
  }
})

export const CopyableCommand = CopyableCommandNoDeps.pipe(
  Component.provide(Layer.mergeAll(CopyText.layer, Wait.layer))
)
