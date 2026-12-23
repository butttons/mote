/**
 * In-app full-screen screenshot lightbox & gallery viewer built on
 * `effect/ui/kit`'s `Dialog` primitive.
 *
 * Mount when a screenshot is selected and unmount on `RequestedClose`.
 */
import { Effect, Schema, Stream } from "effect"
import { Command, Component, Mount, UiSchema } from "effect/ui"
import { Html } from "effect/ui/html"
import { Dialog, DialogDismissReason } from "effect/ui/kit"
import { Icon } from "../ui/icons.ts"
import { PhoneLoadingScreen } from "../ui/phoneLoading.ts"
import { timeOfDay } from "../ui/parts.ts"

export const ScreenshotLightboxItem = Schema.Struct({
  id: Schema.String,
  name: Schema.String,
  url: Schema.String,
  thumbUrl: Schema.optional(Schema.String),
  at: Schema.Number,
  width: Schema.Number,
  height: Schema.Number
})
export type ScreenshotLightboxItem = typeof ScreenshotLightboxItem.Type

export const ScreenshotLightboxProps = Schema.Struct({
  items: Schema.Array(ScreenshotLightboxItem),
  initialId: Schema.String,
  platform: Schema.optional(Schema.Literals(["ios", "android"]))
})
type Props = typeof ScreenshotLightboxProps.Type

export const ScreenshotLightboxMessage = UiSchema.TaggedEnum({
  RequestedCloseDialog: { reason: DialogDismissReason },
  ClickedClose: {},
  ClickedPrev: {},
  ClickedNext: {},
  SelectedIndex: { index: Schema.Number },
  ToggledZoom: {},
  PressedKey: { key: Schema.String },
  ImageLoaded: { url: Schema.String },
  ImageFailed: { url: Schema.String },
  ClickedDownload: {},
  FinishedDownload: { ok: Schema.Boolean }
})
export type ScreenshotLightboxMessage = typeof ScreenshotLightboxMessage.Type

export const ScreenshotLightboxEvents = UiSchema.TaggedEnum({
  RequestedClose: {}
})

const ScreenshotLightboxModel = Schema.Struct({
  index: Schema.Number,
  zoomed: Schema.Boolean,
  downloading: Schema.Boolean,
  loadedUrls: Schema.Array(Schema.String)
})
type Model = typeof ScreenshotLightboxModel.Type

const filenameForItem = (item: ScreenshotLightboxItem): string => {
  const base = item.name.trim() || `screenshot-${item.id}`
  return /\.(?:png|jpe?g|webp|gif)$/i.test(base) ? base : `${base}.png`
}

const triggerAnchorDownload = (href: string, filename: string): void => {
  const a = document.createElement("a")
  a.href = href
  a.download = filename
  a.rel = "noreferrer"
  a.style.display = "none"
  document.body.appendChild(a)
  a.click()
  a.remove()
}

export class DownloadScreenshot extends Command.Service<DownloadScreenshot>()(
  "mote/DownloadScreenshot",
  {
    args: { url: Schema.String, filename: Schema.String },
    success: Schema.Boolean
  }
) {
  static readonly layer = this.toLayer(
    Effect.succeed(({ url, filename }: { readonly url: string; readonly filename: string }) =>
      Effect.tryPromise({
        try: async () => {
          const response = await fetch(url, { credentials: "omit" })
          if (!response.ok) throw new Error(`HTTP ${response.status}`)
          const blob = await response.blob()
          const objectUrl = URL.createObjectURL(blob)
          try {
            triggerAnchorDownload(objectUrl, filename)
          } finally {
            window.setTimeout(() => URL.revokeObjectURL(objectUrl), 1000)
          }
          return true
        },
        catch: () => false
      }).pipe(
        Effect.catch(() =>
          Effect.sync(() => {
            try {
              triggerAnchorDownload(url, filename)
              return true
            } catch {
              return false
            }
          })
        )
      )
    )
  )
}

const initialIndexFor = (items: ReadonlyArray<ScreenshotLightboxItem>, initialId: string): number => {
  const idx = items.findIndex((item) => item.id === initialId)
  return idx >= 0 ? idx : 0
}

const clampIndex = (index: number, length: number): number => {
  if (length <= 0) return 0
  return ((index % length) + length) % length
}

const formatItemMeta = (item: ScreenshotLightboxItem): string => {
  const parts = [timeOfDay(item.at, true)]
  if (item.width > 0 && item.height > 0) parts.push(`${item.width}×${item.height}`)
  return parts.join(" · ")
}

const ScrollActiveThumb = Mount.make(
  "ScrollActiveThumb",
  { args: { active: Schema.Boolean } },
  (el: HTMLElement, _args, changes) =>
    changes.pipe(
      Stream.runForEach(({ active }) =>
        Effect.sync(() => {
          if (!active || typeof el.scrollIntoView !== "function") return
          el.scrollIntoView({ block: "nearest", inline: "center", behavior: "smooth" })
        })
      ),
      Effect.as(Component.noop)
    )
)

const CheckImageReady = Mount.make(
  "CheckImageReady",
  { args: { url: Schema.String } },
  (node: HTMLImageElement) =>
    Effect.sync(() => node.complete && node.naturalWidth > 0)
)

export const ScreenshotLightboxNoDeps = Html.component({
  name: "ScreenshotLightbox",
  props: ScreenshotLightboxProps,
  model: ScreenshotLightboxModel,
  message: ScreenshotLightboxMessage,
  events: ScreenshotLightboxEvents
}).make({
  init: ($) => ({
    index: initialIndexFor($.props.items, $.props.initialId),
    zoomed: false,
    downloading: false,
    loadedUrls: []
  }),
  update: {
    RequestedCloseDialog: ($) => $.emit(ScreenshotLightboxEvents.RequestedClose()),
    ClickedClose: ($) => $.emit(ScreenshotLightboxEvents.RequestedClose()),
    ClickedPrev: ($) => {
      const len = $.props.items.length
      if (len <= 1) return $.model
      return $.evolve({ index: clampIndex($.model.index - 1, len), zoomed: false })
    },
    ClickedNext: ($) => {
      const len = $.props.items.length
      if (len <= 1) return $.model
      return $.evolve({ index: clampIndex($.model.index + 1, len), zoomed: false })
    },
    SelectedIndex: ($, { index }) => {
      const len = $.props.items.length
      if (len <= 0) return $.model
      const next = clampIndex(index, len)
      return next === $.model.index ? $.model : $.evolve({ index: next, zoomed: false })
    },
    ToggledZoom: ($) => $.evolve({ zoomed: !$.model.zoomed }),
    PressedKey: ($, { key }) => {
      const len = $.props.items.length
      if (key === "ArrowLeft" && len > 1) {
        return $.evolve({ index: clampIndex($.model.index - 1, len), zoomed: false })
      }
      if (key === "ArrowRight" && len > 1) {
        return $.evolve({ index: clampIndex($.model.index + 1, len), zoomed: false })
      }
      if (key === "z" || key === "Z") {
        return $.evolve({ zoomed: !$.model.zoomed })
      }
      return $.model
    },
    ClickedDownload: ($) => {
      const item = $.props.items[clampIndex($.model.index, $.props.items.length)]
      if (!item || $.model.downloading) return $.model
      return $.evolve({ downloading: true }).run(
        DownloadScreenshot.make({
          url: item.url,
          filename: filenameForItem(item)
        }).pipe(Command.map((ok) => ScreenshotLightboxMessage.FinishedDownload({ ok })))
      )
    },
    FinishedDownload: ($) => $.evolve({ downloading: false }),
    ImageLoaded: ($, { url }) =>
      $.model.loadedUrls.includes(url)
        ? $.model
        : $.evolve({ loadedUrls: [...$.model.loadedUrls, url] }),
    ImageFailed: ($, { url }) =>
      $.model.loadedUrls.includes(url)
        ? $.model
        : $.evolve({ loadedUrls: [...$.model.loadedUrls, url] })
  },
  view: (h, model) => {
    const props: Props = h.props
    const items = props.items
    const count = items.length
    const activeIndex = clampIndex(model.index, count)
    const current = items[activeIndex]
    const hasMany = count > 1

    if (!current) return h.div.class("lightbox-dialog-host").attr("hidden", "true")

    const meta = formatItemMeta(current)
    const imageLoading = !model.loadedUrls.includes(current.url)
    const aspectRatio = current.width > 0 && current.height > 0
      ? current.width / current.height
      : 9 / 19.5

    return h.div.class("lightbox-dialog-host").children(
      Dialog(h, {
        key: "screenshot-lightbox",
        props: { open: true, modal: true },
        onEmit: {
          RequestedOpen: () => undefined,
          RequestedClose: ({ reason }) => ScreenshotLightboxMessage.RequestedCloseDialog({ reason }),
          Settled: () => undefined
        },
        view: (dialog) =>
          h.div.class("lightbox-dialog-layer").children(
            dialog.portal(h.div)?.children(
              dialog.backdrop(h.div.class("lightbox-backdrop")),
              dialog.viewport(h.div.class("lightbox-viewport")).children(
                dialog.popup(
                  h.div
                    .class("lightbox-popup")
                    .attrs({ "aria-label": `Screenshot viewer: ${current.name}` })
                    .on("keydown", ({ key }) => {
                      if (key === "ArrowLeft" || key === "ArrowRight" || key === "z" || key === "Z") {
                        return ScreenshotLightboxMessage.PressedKey({ key })
                      }
                      return undefined
                    })
                ).children(
                  // ── Top chrome bar ──
                  h.header.class("lightbox-topbar").children(
                    h.div.class("lightbox-title-group").children(
                      dialog.title(h.h2.class("lightbox-title", "mono")).children(current.name),
                      dialog.description(h.p.class("lightbox-meta", "mono")).children(
                        hasMany
                          ? h.span.class("lightbox-counter").children(`${activeIndex + 1} / ${count}`)
                          : null,
                        h.span.class("lightbox-meta-text").children(meta)
                      )
                    ),
                    h.div.class("lightbox-actions").children(
                      h.button
                        .class("btn", "btn-outline", "lightbox-action-btn", model.zoomed && "is-active")
                        .attrs({
                          type: "button",
                          "aria-pressed": `${model.zoomed}`,
                          "aria-label": model.zoomed ? "Fit screenshot to viewport" : "Zoom screenshot 2×",
                          title: model.zoomed ? "Fit (Z)" : "Zoom 2× (Z)"
                        })
                        .on("click", ScreenshotLightboxMessage.ToggledZoom())
                        .children(
                          Icon(h, model.zoomed ? "minimize" : "maximize", 14),
                          h.span.class("lightbox-action-label").children(model.zoomed ? "Fit" : "2×")
                        ),
                      h.button
                        .class("btn", "btn-outline", "lightbox-action-btn")
                        .attrs({
                          type: "button",
                          disabled: model.downloading ? "" : undefined,
                          "aria-label": `Download ${filenameForItem(current)}`,
                          title: "Download screenshot"
                        })
                        .on("click", ScreenshotLightboxMessage.ClickedDownload())
                        .children(
                          Icon(h, "download", 14),
                          h.span.class("lightbox-action-label").children(model.downloading ? "Saving…" : "Download")
                        ),
                      dialog.close(
                        h.button
                          .class("icon-btn", "round", "lightbox-close-btn")
                          .attrs({
                            type: "button",
                            "aria-label": "Close screenshot viewer",
                            title: "Close (Esc)"
                          })
                      ).children(Icon(h, "x", 15))
                    )
                  ),

                  // ── Main stage ──
                  h.div
                    .class("lightbox-stage", model.zoomed && "is-zoomed")
                    .children(
                      h.div
                        .class("lightbox-stage-dismiss")
                        .attr("aria-hidden", "true")
                        .on("click", ScreenshotLightboxMessage.ClickedClose()),
                      hasMany
                        ? h.button
                          .class("icon-btn", "round", "lightbox-nav", "lightbox-nav-prev")
                          .attrs({
                            type: "button",
                            "aria-label": "Previous screenshot",
                            title: "Previous (←)"
                          })
                          .on("click", ScreenshotLightboxMessage.ClickedPrev())
                          .children(Icon(h, "chevronLeft", 18))
                        : null,
                      h.div
                        .class("lightbox-canvas-wrap", model.zoomed && "is-zoomed")
                        .children(
                          h.div
                            .class(
                              "lightbox-frame",
                              `device-${props.platform ?? "ios"}`,
                              model.zoomed && "is-zoomed",
                              imageLoading && "is-loading",
                              imageLoading && "player-skeleton-phone"
                            )
                            .style({ "--lightbox-ar": `${aspectRatio}` })
                            .attrs({
                              "data-platform": props.platform ?? "ios",
                              "aria-busy": imageLoading ? "true" : undefined
                            })
                            .children(
                              imageLoading ? PhoneLoadingScreen(h) : null,
                              h.img
                                .key(`lightbox-img-${current.id}`)
                                .class(
                                  "lightbox-image",
                                  model.zoomed && "is-zoomed",
                                  imageLoading && "is-loading"
                                )
                                .attrs({
                                  src: current.url,
                                  alt: current.name,
                                  draggable: "false",
                                  title: model.zoomed ? "Click to fit" : "Click to zoom 2×"
                                })
                                .on("load", ScreenshotLightboxMessage.ImageLoaded({ url: current.url }))
                                .on("error", ScreenshotLightboxMessage.ImageFailed({ url: current.url }))
                                .on("click", ScreenshotLightboxMessage.ToggledZoom())
                                .onMount(
                                  CheckImageReady({ url: current.url }).pipe(
                                    Mount.map((ready) =>
                                      ready
                                        ? ScreenshotLightboxMessage.ImageLoaded({ url: current.url })
                                        : Component.noop
                                    )
                                  )
                                )
                            )
                        ),
                      hasMany
                        ? h.button
                          .class("icon-btn", "round", "lightbox-nav", "lightbox-nav-next")
                          .attrs({
                            type: "button",
                            "aria-label": "Next screenshot",
                            title: "Next (→)"
                          })
                          .on("click", ScreenshotLightboxMessage.ClickedNext())
                          .children(Icon(h, "chevronRight", 18))
                        : null
                    ),

                  // ── Optional thumbnail strip ──
                  hasMany
                    ? h.nav
                      .class("lightbox-thumbs")
                      .attrs({ "aria-label": "Screenshot thumbnails" })
                      .children(
                        h.div.class("lightbox-thumbs-track").children(
                          items.map((item, idx) => {
                            const active = idx === activeIndex
                            return h.button
                              .key(`lb-thumb-${item.id}`)
                              .class("lightbox-thumb-btn", active && "is-active")
                              .attrs({
                                type: "button",
                                "aria-label": `View ${item.name} (${idx + 1} of ${count})`,
                                "aria-current": active ? "true" : undefined,
                                title: item.name
                              })
                              .on("click", ScreenshotLightboxMessage.SelectedIndex({ index: idx }))
                              .onMount(ScrollActiveThumb({ active }))
                              .children(
                                h.img.class("lightbox-thumb-img").attrs({
                                  src: item.thumbUrl ?? item.url,
                                  alt: "",
                                  loading: "lazy",
                                  decoding: "async",
                                  draggable: "false"
                                })
                              )
                          })
                        )
                      )
                    : null
                )
              )
            )
          )
      })
    )
  }
})

export const ScreenshotLightbox = ScreenshotLightboxNoDeps.pipe(
  Component.provide(DownloadScreenshot.layer)
)
