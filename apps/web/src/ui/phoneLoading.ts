import type { Html } from "effect/ui/html"

/**
 * The shared phone-screen loading shimmer used inside the device frame by the
 * live session viewer, recording player and screenshot lightbox.
 */
export const PhoneLoadingScreen = <M>(h: Html.H<M>) =>
  h.div.class("player-video-wrap").children(
    h.span.class("skeleton-block", "player-skeleton-screen").attr("aria-hidden", "true")
  )
