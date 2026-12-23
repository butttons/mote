/**
 * Shared skeleton loaders. Never render bare loading text: use these so
 * every loading state has a consistent shimmering placeholder.
 */
import type { Html } from "effect/ui/html"

/** Inline shimmering bar standing in for a line of text (e.g. a page subtitle or counter). */
export const SkeletonText = <M>(h: Html.H<M>, label: string, widthPx = 120) =>
  h.span.class("skeleton-block", "skeleton-text")
    .attrs({ role: "status", "aria-label": label, "aria-busy": "true" })
    .style({ width: `${widthPx}px` })

/** Card-shaped placeholder with a title bar and a few text lines. */
export const SkeletonCard = <M>(h: Html.H<M>, label: string, rows = 3) =>
  h.div.class("card", "card-loading", "skeleton-card")
    .attrs({ role: "status", "aria-label": label, "aria-busy": "true" })
    .children(
      h.span.class("skeleton-block", "is-title"),
      ...Array.from({ length: rows }, (_, i) =>
        h.span.key(`row-${i}`).class("skeleton-block", "skeleton-row").style({ width: `${[92, 78, 64, 84][i % 4]}%` }))
    )
