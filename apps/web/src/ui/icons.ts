/**
 * Icons as view functions of `h`. Stroke icons follow `currentColor`, so the
 * caller's text color tints them.
 */
import type { Html } from "effect/ui/html"

export type IconName =
  | "search"
  | "filter"
  | "plus"
  | "minus"
  | "eye"
  | "layers"
  | "terminal"
  | "image"
  | "arrowLeft"
  | "arrowRight"
  | "camera"
  | "home"
  | "appSwitcher"
  | "undo"
  | "rotate"
  | "maximize"
  | "minimize"
  | "pointer"
  | "scan"
  | "x"
  | "arrowUpRight"
  | "copy"
  | "check"
  | "keyboard"
  | "swipe"
  | "chevronUp"
  | "server"
  | "pencil"
  | "pin"
  | "settings"
  | "play"
  | "pause"
  | "download"
  | "share"
  | "link"
  | "trash"
  | "zap"
  | "chevronDown"
  | "chevronLeft"
  | "chevronRight"
  | "film"
  | "stop"
  | "type"
  | "clock"
  | "bell"
  | "mouse"
  | "mousePointerClick"
  | "diff"
  | "listChecks"
  | "activity"
  | "install"
  | "globe"
  | "eyeOff"
  | "moreHorizontal"
  | "database"
  | "folder"
  | "key"
  | "lock"
  | "mapPin"
  | "alertTriangle"
  | "sliders"
  | "refresh"
  | "vibrate"
  | "sun"
  | "moon"
  | "monitor"
const strokes: Record<IconName, ReadonlyArray<string>> = {
  search: ["M11 18a7 7 0 1 0 0-14 7 7 0 0 0 0 14z", "m20 20-3.5-3.5"],
  filter: ["M3 6h18M7 12h10M10 18h4"],
  plus: ["M5 12h14M12 5v14"],
  minus: ["M5 12h14"],
  eye: [
    "M2.06 12.35a1 1 0 0 1 0-.7 10.75 10.75 0 0 1 19.88 0 1 1 0 0 1 0 .7 10.75 10.75 0 0 1-19.88 0",
    "M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6z"
  ],
  layers: [
    "M12.83 2.18a2 2 0 0 0-1.66 0L2.6 6.08a1 1 0 0 0 0 1.83l8.58 3.91a2 2 0 0 0 1.66 0l8.58-3.9a1 1 0 0 0 0-1.83z",
    "m22 12.18-9.17 4.16a2 2 0 0 1-1.66 0L2 12.18",
    "m22 17.18-9.17 4.16a2 2 0 0 1-1.66 0L2 17.18"
  ],
  terminal: ["m4 17 6-6-6-6M12 19h8"],
  image: [
    "M5 3h14a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2z",
    "M9 11a2 2 0 1 0 0-4 2 2 0 0 0 0 4z",
    "m21 15-3.1-3.1a2 2 0 0 0-2.8 0L6 21"
  ],
  arrowLeft: ["M19 12H5M12 19l-7-7 7-7"],
  arrowRight: ["M5 12h14M12 5l7 7-7 7"],
  chevronUp: ["m18 15-6-6-6 6"],
  chevronLeft: ["m15 18-6-6 6-6"],
  chevronRight: ["m9 18 6-6-6-6"],
  camera: [
    "M14.5 4h-5L7 7H4a2 2 0 0 0-2 2v9a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2V9a2 2 0 0 0-2-2h-3l-2.5-3z",
    "M12 16a3 3 0 1 0 0-6 3 3 0 0 0 0 6z"
  ],
  home: ["M3 10.5 12 3l9 7.5V20a1 1 0 0 1-1 1h-5v-6H9v6H4a1 1 0 0 1-1-1z"],
  appSwitcher: ["M7 6h10a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2zM8.5 3h7"],
  undo: ["M9 14 4 9l5-5", "M4 9h10.5a5.5 5.5 0 0 1 0 11H11"],
  rotate: ["M21 12a9 9 0 1 1-9-9c2.52 0 4.93 1 6.74 2.74L21 8", "M21 3v5h-5"],
  maximize: ["M8 3H5a2 2 0 0 0-2 2v3M21 8V5a2 2 0 0 0-2-2h-3M3 16v3a2 2 0 0 0 2 2h3M16 21h3a2 2 0 0 0 2-2v-3"],
  minimize: ["M8 3v3a2 2 0 0 1-2 2H3M21 8h-3a2 2 0 0 1-2-2V3M3 16h3a2 2 0 0 1 2 2v3M16 21v-3a2 2 0 0 1 2-2h3"],
  pointer: ["M4.04 4.65a.5.5 0 0 1 .61-.61l15.5 5.5a.5.5 0 0 1-.02.95l-6.4 1.9a1 1 0 0 0-.67.67l-1.9 6.4a.5.5 0 0 1-.95.02z"],
  scan: ["M3 7V5a2 2 0 0 1 2-2h2M17 3h2a2 2 0 0 1 2 2v2M21 17v2a2 2 0 0 1-2 2h-2M7 21H5a2 2 0 0 1-2-2v-2", "M7 12h10"],
  x: ["M18 6 6 18M6 6l12 12"],
  arrowUpRight: ["M7 17 17 7M7 7h10v10"],
  copy: [
    "M10 8h9a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2h-9a2 2 0 0 1-2-2v-9a2 2 0 0 1 2-2z",
    "M4 16c-1.1 0-2-.9-2-2V5c0-1.1.9-2 2-2h9c1.1 0 2 .9 2 2"
  ],
  check: ["M20 6 9 17l-5-5"],
  keyboard: ["M4 6h16a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2z", "M6 10h.01M10 10h.01M14 10h.01M18 10h.01M8 14h8"],
  swipe: ["M12 19V5M5 12l7-7 7 7"],
  server: ["M4 3h16a1 1 0 0 1 1 1v6a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1zM4 13h16a1 1 0 0 1 1 1v6a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1v-6a1 1 0 0 1 1-1z", "M7 7h.01M7 17h.01"],
  pencil: ["M12 20h9", "M16.5 3.5a2.12 2.12 0 0 1 3 3L7 19l-4 1 1-4L16.5 3.5z"],
  settings: [
    "M12.22 2h-.44a2 2 0 0 0-2 2v.18a2 2 0 0 1-1 1.73l-.43.25a2 2 0 0 1-2 0l-.15-.08a2 2 0 0 0-2.73.73l-.22.38a2 2 0 0 0 .73 2.73l.15.1a2 2 0 0 1 1 1.72v.51a2 2 0 0 1-1 1.74l-.15.09a2 2 0 0 0-.73 2.73l.22.38a2 2 0 0 0 2.73.73l.15-.08a2 2 0 0 1 2 0l.43.25a2 2 0 0 1 1 1.73V20a2 2 0 0 0 2 2h.44a2 2 0 0 0 2-2v-.18a2 2 0 0 1 1-1.73l.43-.25a2 2 0 0 1 2 0l.15.08a2 2 0 0 0 2.73-.73l.22-.39a2 2 0 0 0-.73-2.73l-.15-.08a2 2 0 0 1-1-1.74v-.5a2 2 0 0 1 1-1.74l.15-.09a2 2 0 0 0 .73-2.73l-.22-.38a2 2 0 0 0-2.73-.73l-.15.08a2 2 0 0 1-2 0l-.43-.25a2 2 0 0 1-1-1.73V4a2 2 0 0 0-2-2z",
    "M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6z"
  ],
  play: ["M6 4l14 8-14 8V4z"],
  pause: ["M6 4h4v16H6z", "M14 4h4v16h-4z"],
  download: ["M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4", "m7 10 5 5 5-5", "M12 15V3"],
  share: ["M4 12v7a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-7", "m16 6-4-4-4 4", "M12 2v13"],
  link: [
    "M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71",
    "M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71"
  ],
  trash: [
    "M3 6h18",
    "M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6",
    "M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"
  ],
  zap: ["M13 2 3 14h9l-1 8 10-12h-9l1-8z"],
  moreHorizontal: ["M5 12h.01M12 12h.01M19 12h.01"],
  chevronDown: ["m6 9 6 6 6-6"],
  film: [
    "M4 4h16a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2z",
    "M7 4v16",
    "M17 4v16",
    "M2 9h5",
    "M2 15h5",
    "M17 9h5",
    "M17 15h5"
  ],
  stop: ["M6 6h12v12H6z"],
  pin: ["M9 4h6l-1 5 3 3v1H7v-1l3-3-1-5z", "M12 13v7"],
  type: ["M4 6h16a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2z", "M8 14h8"],
  clock: ["M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z", "M12 7v5l3 2"],
  bell: [
    "M10.268 21a2 2 0 0 0 3.464 0",
    "M3.262 15.326A1 1 0 0 0 4 17h16a1 1 0 0 0 .74-1.673C19.41 13.956 18 12.499 18 8A6 6 0 0 0 6 8c0 4.499-1.411 5.956-2.738 7.326"
  ],
  mouse: ["M12 2a7 7 0 0 0-7 7v6a7 7 0 0 0 14 0V9a7 7 0 0 0-7-7z", "M12 6v4"],
  mousePointerClick: [
    "M14 4.1 12 6",
    "m5.1 8-2.9-.8",
    "m6 12-1.9 2",
    "M7.2 2.2 8 5.1",
    "M9.037 9.69a.498.498 0 0 1 .653-.653l11 4.5a.5.5 0 0 1-.074.949l-4.349 1.041a1 1 0 0 0-.74.739l-1.04 4.35a.5.5 0 0 1-.95.074z"
  ],
  diff: ["M12 3v14", "M5 10h14", "M5 21h14"],
  listChecks: ["m3 17 2 2 4-4", "m3 7 2 2 4-4", "M13 6h8", "M13 12h8", "M13 18h8"],
  activity: ["M22 12h-4l-3 9L9 3l-3 9H2"],
  install: ["M4 12v7a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-7", "m16 6-4-4-4 4", "M12 2v13"],
  globe: [
    "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z",
    "M3 12h18M12 3c2.5 2.4 3.8 5.4 3.8 9S14.5 18.6 12 21M12 3c-2.5 2.4-3.8 5.4-3.8 9s1.3 6.6 3.8 9"
  ],
  eyeOff: [
    "M10.7 5.1A10.4 10.4 0 0 1 12 5c5 0 8.7 4.1 10 7a13.2 13.2 0 0 1-2.2 3.2M6.6 6.6A13.3 13.3 0 0 0 2 12c1.3 2.9 5 7 10 7 1.9 0 3.6-.6 5.1-1.5",
    "M9.9 9.9a3 3 0 0 0 4.2 4.2M2 2l20 20"
  ],
  database: [
    "M12 5c4.97 0 9 1.34 9 3s-4.03 3-9 3-9-1.34-9-3 4.03-3 9-3z",
    "M3 8v8c0 1.66 4.03 3 9 3s9-1.34 9-3V8",
    "M3 12c0 1.66 4.03 3 9 3s9-1.34 9-3"
  ],
  folder: [
    "M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2z"
  ],
  key: [
    "M15.5 7.5a4 4 0 1 0-5.4 5.4L3 20v2h3v-2h2v-2h2l2.1-2.1a4 4 0 0 0 3.4-8.4z",
    "M16.5 7.5h.01"
  ],
  lock: [
    "M5 11h14a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-7a2 2 0 0 1 2-2z",
    "M7 11V7a5 5 0 0 1 10 0v4"
  ],
  mapPin: [
    "M20 10c0 6-8 12-8 12s-8-6-8-12a8 8 0 0 1 16 0z",
    "M12 13a3 3 0 1 0 0-6 3 3 0 0 0 0 6z"
  ],
  alertTriangle: [
    "m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3z",
    "M12 9v4",
    "M12 17h.01"
  ],
  sliders: [
    "M4 21v-7",
    "M4 10V3",
    "M12 21v-9",
    "M12 8V3",
    "M20 21v-5",
    "M20 12V3",
    "M2 14h4",
    "M10 8h4",
    "M18 16h4"
  ],
  refresh: [
    "M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16",
    "M8 16H3v5",
    "M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8",
    "M16 3h5v5"
  ],
  vibrate: [
    "M2 8v8",
    "M22 8v8",
    "M6 5v14",
    "M18 5v14",
    "M10 5h4a1 1 0 0 1 1 1v12a1 1 0 0 1-1 1h-4a1 1 0 0 1-1-1V6a1 1 0 0 1 1-1z"
  ],
  sun: [
    "M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8z",
    "M12 2v2",
    "M12 20v2",
    "m4.93 4.93 1.41 1.41",
    "m17.66 17.66 1.41 1.41",
    "M2 12h2",
    "M20 12h2",
    "m6.34 17.66-1.41 1.41",
    "m19.07 4.93-1.41 1.41"
  ],
  moon: ["M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9z"],
  monitor: [
    "M4 3h16a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2z",
    "M8 21h8",
    "M12 17v4"
  ]
}

export const Icon = <M>(h: Html.H<M>, name: IconName, size = 14) =>
  h.svg
    .class("icon")
    .attrs({
      viewBox: "0 0 24 24",
      width: `${size}`,
      height: `${size}`,
      fill: "none",
      stroke: "currentColor",
      "stroke-width": "2",
      "stroke-linecap": "round",
      "stroke-linejoin": "round",
      "aria-hidden": "true"
    })
    .children(...strokes[name].map((d) => h.path.attr("d", d)))

/** The Remote Orbit mark shared with the mote landing page. */
export const OrbitLogo = <M>(h: Html.H<M>, size = 22) =>
  h.svg.class("icon", "orbit-logo").attrs({
    viewBox: "0 0 24 24",
    width: `${size}`,
    height: `${size}`,
    "aria-hidden": "true"
  }).children(
    h.path.attrs({
      d: "M12 4A8 8 0 1 0 20 12",
      fill: "none",
      stroke: "currentColor",
      "stroke-width": "1.75",
      "stroke-linecap": "round"
    }),
    h.circle.attrs({ cx: "12", cy: "12", r: "2.75", fill: "currentColor" }),
    h.circle.class("orbit-speck").attrs({ cx: "18", cy: "6", r: "2", fill: "#F05A28" })
  )

const applePath =
  "M12.152 6.896c-.948 0-2.415-1.078-3.96-1.04-2.04.027-3.91 1.183-4.961 3.014-2.117 3.675-.546 9.103 1.519 12.09 1.013 1.454 2.208 3.09 3.792 3.039 1.52-.065 2.09-.987 3.935-.987 1.831 0 2.35.987 3.96.948 1.637-.026 2.676-1.48 3.676-2.948 1.156-1.688 1.636-3.325 1.662-3.415-.039-.013-3.182-1.221-3.22-4.857-.026-3.04 2.48-4.494 2.597-4.559-1.429-2.09-3.623-2.324-4.39-2.376-2-.156-3.675 1.09-4.61 1.09zM15.53 3.83c.843-1.012 1.4-2.427 1.245-3.83-1.207.052-2.662.805-3.532 1.818-.78.896-1.454 2.338-1.273 3.714 1.338.104 2.715-.688 3.559-1.701"

/** The platform glyph. `tone` "brand" paints Android green, as in the pool strip. */
export const PlatformIcon = <M>(
  h: Html.H<M>,
  platform: "ios" | "android",
  size = 14,
  tone: "mono" | "brand" | "muted" = "mono"
) => {
  const color = tone === "muted" ? "var(--text-tertiary)" : tone === "brand" && platform === "android" ? "#3DDC84" : "currentColor"
  return platform === "ios"
    ? h.svg
      .class("icon")
      .attrs({ viewBox: "0 0 24 24", width: `${size}`, height: `${size}`, "aria-hidden": "true" })
      .children(h.path.attrs({ d: applePath, fill: color }))
    : h.svg
      .class("icon")
      .attrs({ viewBox: "0 0 24 24", width: `${size}`, height: `${size}`, "aria-hidden": "true" })
      .children(
        h.path.attrs({ d: "M2 18a10 10 0 0 1 20 0z", fill: color }),
        h.path.attrs({
          d: "M6.5 6.5 8.4 9.6M17.5 6.5l-1.9 3.1",
          fill: "none",
          stroke: color,
          "stroke-width": "1.8",
          "stroke-linecap": "round"
        }),
        h.circle.attrs({ cx: "8", cy: "14", r: "1.2", fill: "var(--bg-surface)" }),
        h.circle.attrs({ cx: "16", cy: "14", r: "1.2", fill: "var(--bg-surface)" })
      )
}
