/** Mobile phone viewport helpers shared by the live viewer and replay pages. */

export const MOBILE_VIEWPORT_QUERY = "(max-width: 768px)"
export const MOBILE_VIEWPORT_MAX_WIDTH = 768
export const DESKTOP_DEFAULT_ZOOM = 100
export const MOBILE_DEFAULT_ZOOM = 125

/** Default device-frame zoom for a phone (125%) vs desktop (100%). */
export const defaultZoomForViewport = (isMobile: boolean): number =>
  isMobile ? MOBILE_DEFAULT_ZOOM : DESKTOP_DEFAULT_ZOOM

/** True on phone-sized viewports, preferring matchMedia and falling back to innerWidth. */
export const isMobileViewport = (): boolean => {
  if (typeof window === "undefined") return false
  if (typeof window.matchMedia === "function") {
    return window.matchMedia(MOBILE_VIEWPORT_QUERY).matches
  }
  return typeof window.innerWidth === "number" && window.innerWidth <= MOBILE_VIEWPORT_MAX_WIDTH
}

/** Default viewer zoom for the current viewport. */
export const defaultViewerZoom = (): number => defaultZoomForViewport(isMobileViewport())
