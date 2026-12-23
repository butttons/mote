import type { Html } from "effect/ui/html"

/** Options for the shared − value + stepper (Settings max sessions, player zoom). */
export interface StepperOptions<M> {
  readonly label: string
  readonly value: string
  readonly decrementLabel: string
  readonly incrementLabel: string
  readonly decrementDisabled: boolean
  readonly incrementDisabled: boolean
  readonly onDecrement: M
  readonly onIncrement: M
  /** When set, the value is a button (e.g. reset zoom to 100%). */
  readonly onValue?: M | undefined
  /** Accessible name of the value button; `valueTitle` is its hover hint. */
  readonly valueLabel?: string | undefined
  readonly valueTitle?: string | undefined
}

export const Stepper = <M>(h: Html.H<M>, o: StepperOptions<M>) =>
  h.div.class("stepper").attrs({ role: "group", "aria-label": o.label }).children(
    h.button.class("stepper-btn")
      .attrs({ type: "button", "aria-label": o.decrementLabel, title: o.decrementLabel })
      .disabled(o.decrementDisabled)
      .on("click", o.onDecrement)
      .children("−"),
    o.onValue === undefined
      ? h.span.class("stepper-value", "mono").attrs({ "aria-live": "polite" }).children(o.value)
      : h.button.class("stepper-value", "stepper-value-btn", "mono")
        .attrs({ type: "button", "aria-label": o.valueLabel ?? o.value, title: o.valueTitle ?? o.valueLabel ?? o.value })
        .on("click", o.onValue)
        .children(o.value),
    h.button.class("stepper-btn")
      .attrs({ type: "button", "aria-label": o.incrementLabel, title: o.incrementLabel })
      .disabled(o.incrementDisabled)
      .on("click", o.onIncrement)
      .children("+")
  )
