/**
 * Live Device Controls popover (desktop) / bottom sheet (mobile).
 *
 * Uses `effect/ui/kit` headless primitives (`Popover`, `makeToggleGroup`, `Switch`)
 * so keyboard navigation, Escape dismissal, and ARIA semantics are handled cleanly.
 */
import { Schema } from "effect"
import type { Html } from "effect/ui/html"
import { makeToggleGroup, Popover, Switch } from "effect/ui/kit"
import {
  ColorFilter,
  DeviceOrientation,
  type DeviceSettings,
  FoldablePosture,
  type Platform
} from "../domain.ts"
import { Icon } from "../ui/icons.ts"

const AppearanceMode = Schema.Literals(["light", "dark"])
const OrientationToggle = makeToggleGroup({ value: DeviceOrientation })
const PostureToggle = makeToggleGroup({ value: FoldablePosture })
const AppearanceToggle = makeToggleGroup({ value: AppearanceMode })
const ColorFilterToggle = makeToggleGroup({ value: ColorFilter })

const POSTURE_ITEMS: ReadonlyArray<{ readonly value: FoldablePosture; readonly label: string }> = [
  { value: "closed", label: "Closed" },
  { value: "partially-open", label: "Half" },
  { value: "open", label: "Open" }
]

const IOS_TEXT_SIZES: ReadonlyArray<{ readonly value: string; readonly label: string }> = [
  { value: "extraSmall", label: "Extra Small (XS)" },
  { value: "small", label: "Small (S)" },
  { value: "medium", label: "Medium (M)" },
  { value: "large", label: "Large (Default)" },
  { value: "extraLarge", label: "Extra Large (XL)" },
  { value: "extraExtraLarge", label: "XXL" },
  { value: "extraExtraExtraLarge", label: "XXXL" },
  { value: "accessibilityMedium", label: "AX Medium" },
  { value: "accessibilityLarge", label: "AX Large" },
  { value: "accessibilityExtraLarge", label: "AX XL" },
  { value: "accessibilityExtraExtraLarge", label: "AX XXL" },
  { value: "accessibilityExtraExtraExtraLarge", label: "AX XXXL" }
]

const ANDROID_TEXT_SIZES: ReadonlyArray<{ readonly value: string; readonly label: string }> = [
  { value: "xs", label: "XS (0.8×)" },
  { value: "s", label: "S (0.9×)" },
  { value: "m", label: "M (1.0×)" },
  { value: "l", label: "L (1.1×)" },
  { value: "xl", label: "XL (1.25×)" },
  { value: "xxl", label: "XXL (1.4×)" },
  { value: "xxxl", label: "XXXL (1.6×)" }
]

const TEXT_SIZE_ALIASES: Readonly<Record<string, string>> = {
  xs: "extraSmall",
  "extra-small": "extraSmall",
  s: "small",
  m: "medium",
  l: "large",
  xl: "extraLarge",
  "extra-large": "extraLarge",
  xxl: "extraExtraLarge",
  "extra-extra-large": "extraExtraLarge",
  xxxl: "extraExtraExtraLarge",
  "extra-extra-extra-large": "extraExtraExtraLarge",
  "ax-m": "accessibilityMedium",
  "accessibility-medium": "accessibilityMedium",
  "ax-l": "accessibilityLarge",
  "accessibility-large": "accessibilityLarge",
  "ax-xl": "accessibilityExtraLarge",
  "accessibility-extra-large": "accessibilityExtraLarge",
  "ax-xxl": "accessibilityExtraExtraLarge",
  "accessibility-extra-extra-large": "accessibilityExtraExtraLarge",
  "ax-xxxl": "accessibilityExtraExtraExtraLarge",
  "accessibility-extra-extra-extra-large": "accessibilityExtraExtraExtraLarge"
}

export const normalizeTextSizeForSelect = (raw: string | undefined, platform: Platform): string => {
  if (raw === undefined || raw.trim() === "") return platform === "ios" ? "large" : "m"
  const trimmed = raw.trim()
  if (platform === "android") return trimmed
  return TEXT_SIZE_ALIASES[trimmed.toLowerCase()] ?? trimmed
}

const ORIENTATION_ITEMS: ReadonlyArray<{ readonly value: DeviceOrientation; readonly label: string }> = [
  { value: "portrait", label: "Portrait" },
  { value: "landscapeLeft", label: "Left" },
  { value: "landscapeRight", label: "Right" }
]

const COLOR_FILTER_ITEMS: ReadonlyArray<{ readonly value: ColorFilter; readonly label: string }> = [
  { value: "off", label: "Off" },
  { value: "grayscale", label: "Gray" },
  { value: "deuteranopia", label: "Deut" },
  { value: "protanopia", label: "Prot" },
  { value: "tritanopia", label: "Trit" }
]

const extractDisplayChips = (info: Readonly<Record<string, unknown>> | null): ReadonlyArray<string> => {
  if (info === null) return []
  const chips: Array<string> = []
  const num = (key: string): number | undefined => {
    const v = info[key]
    return typeof v === "number" && Number.isFinite(v) ? v : undefined
  }
  const str = (key: string): string | undefined => {
    const v = info[key]
    return typeof v === "string" && v.trim() !== "" ? v.trim() : undefined
  }
  const w = num("width") ?? num("pixelWidth")
  const h = num("height") ?? num("pixelHeight")
  if (w !== undefined && h !== undefined) chips.push(`${Math.round(w)}×${Math.round(h)}`)
  const scale = num("scale") ?? num("displayScale")
  if (scale !== undefined) chips.push(`@${scale}x`)
  const fps = num("refreshRate") ?? num("maxFPS") ?? num("framesPerSecond")
  if (fps !== undefined) chips.push(`${Math.round(fps)} Hz`)
  const orient = str("orientation") ?? str("currentOrientation")
  if (orient !== undefined) chips.push(orient)
  if (chips.length === 0) {
    for (const [k, v] of Object.entries(info).slice(0, 4)) {
      if (typeof v === "string" || typeof v === "number" || typeof v === "boolean") {
        chips.push(`${k}: ${String(v)}`)
      }
    }
  }
  return chips
}

export interface DeviceControlsPopoverProps {
  readonly open: boolean
  readonly platform: Platform
  readonly runtime: string
  readonly ended: boolean
  readonly loading: boolean
  /** The simulator is still booting; settings load automatically once it is running. */
  readonly waiting: boolean
  readonly applying: boolean
  readonly error: string | null
  readonly settings: DeviceSettings
  readonly displayInfo: Readonly<Record<string, unknown>> | null
  readonly foldable?: boolean
  readonly hingeAngleDraft?: number
  readonly liquidGlassDraft: number
  readonly statusBarTime: string
  readonly statusBarBattery: string
  readonly statusBarWifi: string
  readonly locationDraft: string
  readonly onClose: () => unknown
  readonly onRefresh: () => unknown
  readonly onRotate: (orientation?: DeviceOrientation) => unknown
  readonly onShake: () => unknown
  readonly onPosture?: (posture: FoldablePosture) => unknown
  readonly onHingeAngleInput?: (angle: number) => unknown
  readonly onHingeAngleCommit?: (angle: number) => unknown
  readonly onAppearance: (appearance: "light" | "dark") => unknown
  readonly onTextSize: (size: string) => unknown
  readonly onLiquidGlassInput: (value: number) => unknown
  readonly onLiquidGlassCommit: (value: number) => unknown
  readonly onColorFilter: (filter: ColorFilter) => unknown
  readonly onToggle: (
    field: "largerA11ySizes" | "increaseContrast" | "reduceMotion" | "reduceTransparency" | "showBorders" | "voiceOver",
    on: boolean
  ) => unknown
  readonly onStatusBarTime: (value: string) => unknown
  readonly onStatusBarBattery: (value: string) => unknown
  readonly onStatusBarWifi: (value: string) => unknown
  readonly onStatusBarPreset: () => unknown
  readonly onStatusBarApply: () => unknown
  readonly onStatusBarClear: () => unknown
  readonly onLocationDraft: (value: string) => unknown
  readonly onLocationApply: () => unknown
  readonly onLocationClear: () => unknown
}

export const DeviceControlsPopover = <M>(h: Html.H<M>, props: DeviceControlsPopoverProps) => {
  const isIos = props.platform === "ios"
  const disabled = props.ended || props.applying || props.waiting
  const currentOrientation = props.settings.orientation as DeviceOrientation | undefined
  const currentPosture = (
    props.settings.posture === "open" || props.settings.posture === "partially-open" || props.settings.posture === "closed"
      ? props.settings.posture
      : "closed"
  ) as FoldablePosture
  const isFoldable = props.foldable === true || props.settings.foldable === true
  const hingeAngle = props.hingeAngleDraft ?? props.settings.hingeAngle ?? 0
  const currentAppearance = props.settings.appearance === "dark" ? "dark" : "light"
  const currentColorFilter = (
    COLOR_FILTER_ITEMS.some((i) => i.value === props.settings.colorFilter)
      ? props.settings.colorFilter
      : "off"
  ) as ColorFilter
  const textOptions = isIos ? IOS_TEXT_SIZES : ANDROID_TEXT_SIZES
  const currentTextSize = normalizeTextSizeForSelect(props.settings.textSize, props.platform)
  const pct = Math.round(Math.max(0, Math.min(1, props.liquidGlassDraft)) * 100)
  const infoChips = extractDisplayChips(props.displayInfo)
  // Liquid glass, color filters and most accessibility toggles need CoreDevice services that only exist on iOS 27+.
  const iosMajor = Number.parseInt(/(\d+)/.exec(props.runtime)?.[1] ?? "", 10)
  const advancedIos = isIos && !(Number.isFinite(iosMajor) && iosMajor < 27)
  const platformBadge = props.runtime.trim() !== "" ? props.runtime : isIos ? "iOS" : "Android"

  const switchRow = (
    id: string,
    label: string,
    field: "largerA11ySizes" | "increaseContrast" | "reduceMotion" | "reduceTransparency" | "showBorders" | "voiceOver",
    checked: boolean
  ) =>
    h.div.key(field).class("device-row").children(
      h.span.class("device-row-label").attr("id", `dc-label-${id}`).children(label),
      Switch(h, {
        props: { checked, disabled, name: field },
        onToggle: ({ checked: next }) => props.onToggle(field, next) as M,
        view: (parts) =>
          parts.root(
            h.button.class("switch-btn", "device-switch", checked && "is-on")
              .attr("aria-labelledby", `dc-label-${id}`)
          ).children(parts.thumb(h.span.class("switch-thumb")))
      })
    )

  return Popover(h, {
    key: "device-controls-popover",
    props: {
      open: props.open,
      side: "right",
      align: "center",
      sideOffset: 12,
      collisionPadding: 12
    },
    onEmit: {
      RequestedOpen: () => undefined,
      RequestedClose: () => props.onClose() as M,
      Settled: () => undefined
    },
    view: (popover) =>
      props.open
        ? h.div.class("device-pop-layer").children(
          h.div.class("device-backdrop").attr("aria-hidden", "true").on("click", props.onClose() as M),
          popover.popup(h.div.class("device-pop").attr("aria-label", "Device controls")).children(
            h.div.class("device-grabber").attr("aria-hidden", "true").children(h.span.class("device-grabber-bar")),
            h.div.class("device-pop-head").children(
              h.div.class("device-pop-title-wrap").children(
                popover.title(h.h2.class("device-pop-title")).children("Device controls"),
                h.span.class("device-platform-pill", "mono").children(platformBadge)
              ),
              h.div.class("device-pop-actions").children(
                h.button.class("icon-btn", "device-head-btn")
                  .attrs({
                    type: "button",
                    "aria-label": "Refresh device settings",
                    title: "Refresh"
                  })
                  .disabled(props.loading)
                  .on("click", props.onRefresh() as M)
                  .children(Icon(h, "refresh", 13)),
                popover.close(h.button.class("icon-btn", "device-head-btn"))
                  .attrs({ type: "button", "aria-label": "Close device controls" })
                  .children(Icon(h, "x", 13))
              )
            ),
            h.div.class("device-pop-body").children(
              props.waiting
                ? h.div.class("device-waiting").attr("role", "status").children(
                  h.span.class("device-waiting-dot").attr("aria-hidden", "true"),
                  "Waiting for the simulator to finish booting…"
                )
                : null,
              props.error === null
                ? null
                : h.div.class("device-error").attr("role", "alert").children(props.error),

              // Foldable hinge & posture (iPhone Duo)
              isFoldable
                ? h.section.class("device-section").children(
                  h.div.class("device-section-head").children(
                    h.span.class("device-section-label").children("Foldable display"),
                    h.span.class("device-row-value", "mono").children(
                      props.settings.activeDisplay === "inner" ? "Inner" : "Outer"
                    )
                  ),
                  PostureToggle(h, {
                    key: "dc-posture",
                    props: {
                      value: [currentPosture],
                      items: POSTURE_ITEMS.map(({ value }) => ({ value, disabled }))
                    },
                    onEmit: {
                      Toggled: ({ value }) => {
                        const next = value[0]
                        return next === undefined || props.onPosture === undefined ? undefined : props.onPosture(next) as M
                      }
                    },
                    view: (tg) =>
                      tg.root(h.div.class("segmented", "device-seg").attr("aria-label", "Foldable posture")).children(
                        POSTURE_ITEMS.map(({ value, label }) =>
                          tg.item({
                            element: h.button.class("segment", currentPosture === value && "is-active"),
                            value
                          }).children(label)
                        )
                      )
                  }),
                  h.div.class("device-row").children(
                    h.span.class("device-row-label").children("Hinge angle"),
                    h.span.class("device-row-value", "mono").children(`${Math.round(hingeAngle)}°`)
                  ),
                  h.input.class("device-range")
                    .attrs({
                      type: "range",
                      min: "0",
                      max: "180",
                      step: "1",
                      value: `${Math.round(hingeAngle)}`,
                      "aria-label": "Hinge angle"
                    })
                    .disabled(disabled)
                    .value(`${Math.round(hingeAngle)}`)
                    .on("input", ({ value }) => {
                      const v = Number(value)
                      return Number.isFinite(v) && props.onHingeAngleInput !== undefined
                        ? props.onHingeAngleInput(v) as M
                        : undefined
                    })
                    .on("change", ({ value }) => {
                      const v = Number(value)
                      return Number.isFinite(v) && props.onHingeAngleCommit !== undefined
                        ? props.onHingeAngleCommit(v) as M
                        : undefined
                    }),
                  (props.settings.outerResolution !== undefined || props.settings.innerResolution !== undefined)
                    ? h.div.class("device-row").children(
                      h.span.class("device-row-label", "mono").children(
                        `${props.settings.outerResolution ?? "1398×2034"} · ${props.settings.innerResolution ?? "2853×2007"}`
                      )
                    )
                    : null
                )
                : null,

              // Orientation & motion
              h.section.class("device-section").children(
                h.div.class("device-section-head").children(
                  h.span.class("device-section-label").children("Orientation"),
                  isIos
                    ? h.button.class("device-mini-btn")
                      .attr("type", "button")
                      .disabled(disabled)
                      .on("click", props.onShake() as M)
                      .children(Icon(h, "vibrate", 11), "Shake")
                    : null
                ),
                isIos
                  ? OrientationToggle(h, {
                    key: "dc-orientation",
                    props: {
                      value: currentOrientation && ORIENTATION_ITEMS.some((i) => i.value === currentOrientation)
                        ? [currentOrientation]
                        : ["portrait"],
                      items: ORIENTATION_ITEMS.map(({ value }) => ({ value, disabled }))
                    },
                    onEmit: {
                      Toggled: ({ value }) => {
                        const next = value[0]
                        return next === undefined ? undefined : props.onRotate(next) as M
                      }
                    },
                    view: (tg) =>
                      tg.root(h.div.class("segmented", "device-seg").attr("aria-label", "Orientation")).children(
                        ORIENTATION_ITEMS.map(({ value, label }) =>
                          tg.item({
                            element: h.button.class("segment", (currentOrientation ?? "portrait") === value && "is-active"),
                            value
                          }).children(label)
                        )
                      )
                  })
                  : h.button.class("btn", "btn-secondary", "device-full-btn")
                    .attr("type", "button")
                    .disabled(disabled)
                    .on("click", props.onRotate() as M)
                    .children(Icon(h, "rotate", 13), "Rotate screen")
              ),

              // Display
              h.section.class("device-section").children(
                h.span.class("device-section-label").children("Display"),
                h.div.class("device-row").children(
                  h.span.class("device-row-label").children("Appearance"),
                  AppearanceToggle(h, {
                    key: "dc-appearance",
                    props: {
                      value: [currentAppearance],
                      items: [
                        { value: "light", disabled },
                        { value: "dark", disabled }
                      ]
                    },
                    onEmit: {
                      Toggled: ({ value }) => {
                        const next = value[0]
                        return next === undefined ? undefined : props.onAppearance(next) as M
                      }
                    },
                    view: (tg) =>
                      tg.root(h.div.class("segmented", "device-seg", "device-seg-compact").attr("aria-label", "Appearance"))
                        .children(
                          tg.item({
                            element: h.button.class("segment", currentAppearance === "light" && "is-active"),
                            value: "light"
                          }).children("Light"),
                          tg.item({
                            element: h.button.class("segment", currentAppearance === "dark" && "is-active"),
                            value: "dark"
                          }).children("Dark")
                        )
                  })
                ),
                h.div.class("device-row").children(
                  h.label.class("device-row-label").attr("for", "dc-text-size").children("Text size"),
                  h.select.class("device-select")
                    .attr("id", "dc-text-size")
                    .disabled(disabled)
                    .value(currentTextSize)
                    .on("change", ({ value }) => props.onTextSize(value) as M)
                    .children(
                      textOptions.map((opt) =>
                        h.option.key(opt.value).attr("value", opt.value).children(opt.label)
                      )
                    )
                ),
                advancedIos
                  ? h.div.class("device-slider-wrap").children(
                    h.div.class("device-row").children(
                      h.label.class("device-row-label").attr("for", "dc-liquid-glass").children("Liquid glass"),
                      h.span.class("device-slider-val", "mono").children(`${pct}%`)
                    ),
                    h.input.class("device-slider")
                      .attrs({
                        id: "dc-liquid-glass",
                        type: "range",
                        min: "0",
                        max: "1",
                        step: "0.05"
                      })
                      .disabled(disabled)
                      .value(`${props.liquidGlassDraft}`)
                      .on("input", ({ value }) => props.onLiquidGlassInput(Number(value)) as M)
                      .on("change", ({ value }) => props.onLiquidGlassCommit(Number(value)) as M)
                  )
                  : null,
                advancedIos
                  ? h.div.class("device-field-stack").children(
                    h.span.class("device-row-label").children("Color filter"),
                    ColorFilterToggle(h, {
                      key: "dc-color-filter",
                      props: {
                        value: [currentColorFilter],
                        items: COLOR_FILTER_ITEMS.map(({ value }) => ({ value, disabled }))
                      },
                      onEmit: {
                        Toggled: ({ value }) => {
                          const next = value[0]
                          return next === undefined ? undefined : props.onColorFilter(next) as M
                        }
                      },
                      view: (tg) =>
                        tg.root(h.div.class("segmented", "device-seg", "device-seg-xs").attr("aria-label", "Color filter"))
                          .children(
                            COLOR_FILTER_ITEMS.map(({ value, label }) =>
                              tg.item({
                                element: h.button.class("segment", currentColorFilter === value && "is-active"),
                                value
                              }).children(label)
                            )
                          )
                    })
                  )
                  : null
              ),

              // Accessibility
              h.section.class("device-section").children(
                h.span.class("device-section-label").children("Accessibility"),
                switchRow("contrast", "Increase contrast", "increaseContrast", props.settings.increaseContrast === true),
                switchRow("motion", "Reduce motion", "reduceMotion", props.settings.reduceMotion === true),
                advancedIos
                  ? switchRow("transparency", "Reduce transparency", "reduceTransparency", props.settings.reduceTransparency === true)
                  : null,
                advancedIos
                  ? switchRow("borders", "Show borders", "showBorders", props.settings.showBorders === true)
                  : null,
                advancedIos
                  ? switchRow("larger-a11y", "Larger A11y sizes", "largerA11ySizes", props.settings.largerA11ySizes === true)
                  : null,
                advancedIos
                  ? switchRow("voiceover", "VoiceOver", "voiceOver", props.settings.voiceOver === true)
                  : null
              ),

              // Status bar (iOS only)
              isIos
                ? h.section.class("device-section").children(
                  h.div.class("device-section-head").children(
                    h.span.class("device-section-label").children("Status bar"),
                    h.button.class("device-link-btn")
                      .attr("type", "button")
                      .disabled(disabled)
                      .on("click", props.onStatusBarClear() as M)
                      .children("Reset")
                  ),
                  h.button.class("device-preset-btn", "mono")
                    .attr("type", "button")
                    .disabled(disabled)
                    .on("click", props.onStatusBarPreset() as M)
                    .children("9:41 · 100% · Wi-Fi"),
                  h.div.class("device-inline-grid").children(
                    h.input.class("device-input", "mono")
                      .attrs({ type: "text", placeholder: "9:41", "aria-label": "Status bar time" })
                      .disabled(disabled)
                      .value(props.statusBarTime)
                      .on("input", ({ value }) => props.onStatusBarTime(value) as M),
                    h.input.class("device-input", "mono")
                      .attrs({ type: "text", placeholder: "100", "aria-label": "Battery level" })
                      .disabled(disabled)
                      .value(props.statusBarBattery)
                      .on("input", ({ value }) => props.onStatusBarBattery(value) as M),
                    h.input.class("device-input", "mono")
                      .attrs({ type: "text", placeholder: "3", "aria-label": "Wi-Fi bars" })
                      .disabled(disabled)
                      .value(props.statusBarWifi)
                      .on("input", ({ value }) => props.onStatusBarWifi(value) as M),
                    h.button.class("device-mini-btn")
                      .attr("type", "button")
                      .disabled(disabled)
                      .on("click", props.onStatusBarApply() as M)
                      .children("Apply")
                  )
                )
                : null,

              // Location
              h.section.class("device-section").children(
                h.div.class("device-section-head").children(
                  h.span.class("device-section-label").children("Location"),
                  isIos
                    ? h.button.class("device-link-btn")
                      .attr("type", "button")
                      .disabled(disabled)
                      .on("click", props.onLocationClear() as M)
                      .children("Clear")
                    : null
                ),
                h.div.class("device-loc-row").children(
                  h.input.class("device-input", "mono")
                    .attrs({ type: "text", placeholder: "37.7749,-122.4194", "aria-label": "Latitude, longitude" })
                    .disabled(disabled)
                    .value(props.locationDraft)
                    .on("input", ({ value }) => props.onLocationDraft(value) as M),
                  h.button.class("device-mini-btn")
                    .attr("type", "button")
                    .disabled(disabled)
                    .on("click", props.onLocationApply() as M)
                    .children("Set")
                )
              ),

              // Display info (iOS read-only)
              isIos && infoChips.length > 0
                ? h.div.class("device-info-grid").children(
                  infoChips.map((chip) =>
                    h.span.key(chip).class("device-info-chip", "mono").children(chip)
                  )
                )
                : null
            )
          )
        )
        : h.span.style({ display: "none" })
  })
}
