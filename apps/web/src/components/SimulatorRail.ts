/**
 * The shared left simulator rail used by both the landing preview and the live
 * session page. Keeping one Effect-UI component + one set of classes guarantees
 * the two rails stay visually identical.
 */
import { Schema } from "effect"
import { Component, UiSchema } from "effect/ui"
import type { View } from "effect/ui"
import { Html } from "effect/ui/html"
import { makeToggleGroup, Toolbar, Tooltip } from "effect/ui/kit"
import { Icon, type IconName } from "../ui/icons.ts"

export const RailMode = Schema.Literals(["view", "interact"])
export type RailMode = typeof RailMode.Type

export const RailToolId = Schema.Literals([
  "overlays",
  "home",
  "app_switcher",
  "back",
  "rotate",
  "lock",
  "controls",
  "screenshot",
  "keyboard",
  "fullscreen"
])
export type RailToolId = typeof RailToolId.Type

export const RailZoomAction = Schema.Literals(["in", "out", "reset"])
export type RailZoomAction = typeof RailZoomAction.Type

export const SimulatorRailProps = Schema.Struct({
  interactive: Schema.optional(Schema.Boolean),
  mode: Schema.optional(RailMode),
  zoom: Schema.optional(Schema.Number),
  zoomInDisabled: Schema.optional(Schema.Boolean),
  zoomOutDisabled: Schema.optional(Schema.Boolean),
  ended: Schema.optional(Schema.Boolean),
  capturing: Schema.optional(Schema.Boolean),
  fullscreen: Schema.optional(Schema.Boolean),
  textBarOpen: Schema.optional(Schema.Boolean),
  overlaysEnabled: Schema.optional(Schema.Boolean),
  showDeviceControls: Schema.optional(Schema.Boolean),
  deviceControlsOpen: Schema.optional(Schema.Boolean)
})
type Props = typeof SimulatorRailProps.Type

type ResolvedProps = {
  readonly interactive: boolean
  readonly mode: RailMode
  readonly zoom: number
  readonly zoomInDisabled: boolean
  readonly zoomOutDisabled: boolean
  readonly ended: boolean
  readonly capturing: boolean
  readonly fullscreen: boolean
  readonly textBarOpen: boolean
  readonly overlaysEnabled: boolean
  readonly showDeviceControls: boolean
  readonly deviceControlsOpen: boolean
}

const resolveProps = (props: Props): ResolvedProps => ({
  interactive: props.interactive ?? false,
  mode: props.mode ?? "view",
  zoom: props.zoom ?? 100,
  zoomInDisabled: props.zoomInDisabled ?? false,
  zoomOutDisabled: props.zoomOutDisabled ?? false,
  ended: props.ended ?? false,
  capturing: props.capturing ?? false,
  fullscreen: props.fullscreen ?? false,
  textBarOpen: props.textBarOpen ?? false,
  overlaysEnabled: props.overlaysEnabled ?? true,
  showDeviceControls: props.showDeviceControls ?? false,
  deviceControlsOpen: props.deviceControlsOpen ?? false
})

export const SimulatorRailEvents = UiSchema.TaggedEnum({
  PickedMode: { mode: RailMode },
  ClickedTool: { tool: RailToolId },
  ClickedZoom: { action: RailZoomAction }
})

const SimulatorRailMessage = UiSchema.TaggedEnum({
  PickedMode: { mode: RailMode },
  ClickedTool: { tool: RailToolId },
  ClickedZoom: { action: RailZoomAction },
  OpenedTooltip: { id: Schema.String },
  ClosedTooltip: { id: Schema.String }
})

const RailModeToggle = makeToggleGroup({ value: RailMode })

type RailTool = {
  readonly id: RailToolId
  readonly label: string
  readonly title?: string
  readonly icon: IconName
  readonly disabled: boolean
  readonly active: boolean
  readonly pressed?: boolean
}

const railTools = (props: ResolvedProps): ReadonlyArray<RailTool> => {
  const overlaysLabel = `Interaction overlays: ${props.overlaysEnabled ? "On" : "Off"}`
  return [
    {
      id: "overlays",
      label: overlaysLabel,
      title: overlaysLabel,
      icon: "layers",
      disabled: false,
      active: props.overlaysEnabled,
      pressed: props.overlaysEnabled
    },
    { id: "home", label: "Home", icon: "home", disabled: props.ended, active: false },
    { id: "app_switcher", label: "App switcher", icon: "appSwitcher", disabled: props.ended, active: false },
    { id: "back", label: "Back", icon: "undo", disabled: props.ended, active: false },
    { id: "rotate", label: "Rotate", icon: "rotate", disabled: props.ended, active: false },
    { id: "lock", label: "Lock", icon: "lock", disabled: props.ended, active: false },
    ...(props.showDeviceControls
      ? [{
        id: "controls" as const,
        label: "Device controls",
        icon: "sliders" as const,
        disabled: false,
        active: props.deviceControlsOpen,
        pressed: props.deviceControlsOpen
      }]
      : []),
    { id: "screenshot", label: "Screenshot", icon: "camera", disabled: props.ended || props.capturing, active: false },
    {
      id: "keyboard",
      label: "Keyboard input",
      icon: "keyboard",
      disabled: props.ended,
      active: props.textBarOpen,
      pressed: props.textBarOpen
    },
    {
      id: "fullscreen",
      label: props.fullscreen ? "Exit fullscreen" : "Fullscreen",
      icon: props.fullscreen ? "minimize" : "maximize",
      disabled: false,
      active: false
    }
  ]
}

export const SimulatorRail = Html.component({
  name: "SimulatorRail",
  props: SimulatorRailProps,
  model: Schema.Struct({ tooltip: Schema.NullOr(Schema.String) }),
  message: SimulatorRailMessage,
  events: SimulatorRailEvents
}).make({
  init: () => ({ tooltip: null }),
  update: {
    PickedMode: ($, { mode }) => $.emit(SimulatorRailEvents.PickedMode({ mode })),
    ClickedTool: ($, { tool }) => $.emit(SimulatorRailEvents.ClickedTool({ tool })),
    ClickedZoom: ($, { action }) => $.emit(SimulatorRailEvents.ClickedZoom({ action })),
    OpenedTooltip: ($, { id }) => $.evolve({ tooltip: id }),
    ClosedTooltip: ($, { id }) => ($.model.tooltip === id ? $.evolve({ tooltip: null }) : $.model)
  },
  view: (h, model) => {
    const props = resolveProps(h.props)
    const tools = railTools(props)
    if (!props.interactive) {
      return h.div.class("tool-rail").attr("aria-hidden", "true").children(
        h.div.class("rail-housing").children(
          h.div.class("rail-btn", "is-active").children(Icon(h, "eye", 15)),
          h.div.class("rail-btn").children(Icon(h, "pointer", 15))
        ),
        h.div.class("rail-sep"),
        h.div.class("rail-tools").children(
          tools.map((tool) => h.div.key(tool.id).class("rail-btn").children(Icon(h, tool.icon, 15)))
        ),
        h.div.class("rail-sep"),
        h.div.class("rail-housing", "rail-zoom").children(
          h.div.class("rail-btn", "rail-btn-sm").children(Icon(h, "plus", 13)),
          h.span.class("rail-zoom-pct").children(`${props.zoom}%`),
          h.div.class("rail-btn", "rail-btn-sm").children(Icon(h, "minus", 13))
        )
      )
    }

    const toolbarItems = [
      { value: "view" },
      { value: "interact", disabled: props.ended, focusableWhenDisabled: false },
      ...tools.map((tool) => ({
        value: tool.id,
        disabled: tool.disabled,
        focusableWhenDisabled: false
      })),
      { value: "zoom-in", disabled: props.zoomInDisabled, focusableWhenDisabled: false, group: "zoom" },
      { value: "zoom-reset", focusableWhenDisabled: false, group: "zoom" },
      { value: "zoom-out", disabled: props.zoomOutDisabled, focusableWhenDisabled: false, group: "zoom" }
    ] as const

    type TipTrigger = View.Part<"a" | "button", [], never>
    const railTooltip = (
      value: string,
      label: string,
      render: (trigger: TipTrigger) => View.Content<typeof SimulatorRailMessage.Type>
    ) =>
      Tooltip(h, {
        key: `tip-${value}`,
        props: {
          open: model.tooltip === value,
          delay: 150,
          side: "right",
          sideOffset: 8,
          disableHoverablePopup: true
        },
        onEmit: {
          RequestedOpen: () => SimulatorRailMessage.OpenedTooltip({ id: value }),
          RequestedClose: () => SimulatorRailMessage.ClosedTooltip({ id: value })
        },
        view: (tip) =>
          h.div.class("tool-tip-wrap").children(
            render(tip.trigger),
            tip.positioner(h.div.class("tip-positioner")).children(
              tip.popup(h.div.class("tip")).children(label)
            )
          )
      })

    return Toolbar(h, {
      props: {
        orientation: "vertical",
        items: toolbarItems,
        groups: [{ value: "zoom" }]
      },
      view: (toolbar) =>
        toolbar.root(h.div.class("tool-rail").attr("aria-label", "Device controls")).children(
          RailModeToggle(h, {
            props: {
              value: [props.mode],
              orientation: "vertical",
              items: RailMode.literals.map((value) => ({
                value,
                disabled: value === "interact" && props.ended
              }))
            },
            onEmit: {
              Toggled: ({ value }) =>
                SimulatorRailMessage.PickedMode({ mode: value.includes("interact") ? "interact" : "view" })
            },
            view: (toggleGroup) =>
              toggleGroup.root(h.div.class("rail-housing").attr("aria-label", "Mode")).children(
                railTooltip("view", "View only", (trigger) =>
                  trigger(
                    toolbar.button({
                      element: toggleGroup.item({
                        element: h.button.class("rail-btn", "mode-view", props.mode === "view" && "is-active")
                          .attr("aria-label", "View only"),
                        value: "view"
                      }),
                      value: "view"
                    })
                  ).children(Icon(h, "eye", 15))),
                railTooltip("interact", "Interact", (trigger) =>
                  trigger(
                    toolbar.button({
                      element: toggleGroup.item({
                        element: h.button.class("rail-btn", "mode-interact", props.mode === "interact" && "is-active")
                          .attr("aria-label", "Interact"),
                        value: "interact"
                      }),
                      value: "interact"
                    })
                  ).children(Icon(h, "pointer", 15)))
              )
          }),
          toolbar.separator(h.div.class("rail-sep")),
          h.div.class("rail-tools").children(
            tools.map((tool) =>
              railTooltip(tool.id, tool.label, (trigger) =>
                trigger(
                  toolbar.button({
                    element: h.button
                      .class("rail-btn", "tool", tool.id === "overlays" && "rail-overlays-toggle", tool.active && "is-active")
                      .attrs({
                        "aria-label": tool.label,
                        ...(tool.pressed === undefined ? {} : { "aria-pressed": `${tool.pressed}` }),
                        ...(tool.title === undefined ? {} : { title: tool.title })
                      }),
                    value: tool.id
                  })
                ).on("click", SimulatorRailMessage.ClickedTool({ tool: tool.id })).children(Icon(h, tool.icon, 15))
              )
            )
          ),
          toolbar.separator(h.div.class("rail-sep")),
          toolbar.group({ element: h.div.class("rail-housing", "rail-zoom").attr("aria-label", "Zoom"), value: "zoom" })
            .children(
              railTooltip("zoom-in", "Zoom in", (trigger) =>
                trigger(
                  toolbar.button({
                    element: h.button.class("rail-btn", "rail-btn-sm").attr("aria-label", "Zoom in"),
                    value: "zoom-in"
                  })
                ).on("click", SimulatorRailMessage.ClickedZoom({ action: "in" })).children(Icon(h, "plus", 13))),
              railTooltip("zoom-reset", "Reset zoom to 100%", (trigger) =>
                trigger(
                  toolbar.button({
                    element: h.button.class("rail-zoom-pct").attr("aria-label", "Reset zoom"),
                    value: "zoom-reset"
                  })
                ).on("click", SimulatorRailMessage.ClickedZoom({ action: "reset" })).children(`${props.zoom}%`)),
              railTooltip("zoom-out", "Zoom out", (trigger) =>
                trigger(
                  toolbar.button({
                    element: h.button.class("rail-btn", "rail-btn-sm").attr("aria-label", "Zoom out"),
                    value: "zoom-out"
                  })
                ).on("click", SimulatorRailMessage.ClickedZoom({ action: "out" })).children(Icon(h, "minus", 13)))
            )
        )
    })
  }
})
