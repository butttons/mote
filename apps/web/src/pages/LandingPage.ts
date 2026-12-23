/**
 * The `/` landing route rendered inside the mote SPA. Mounts the landing
 * markup and wires up interactive setup tabs, clipboard copy, and the live
 * single-device viewer preview.
 */
import { Effect, Schema } from "effect"
import { Component, Mount, UiSchema } from "effect/ui"
import { BrowserHost, Html } from "effect/ui/html"
import landingHtml from "../landing.html?raw"
import "../landing-scoped.css"
import { setupLanding } from "../landing-script.ts"
import { SimulatorRail } from "../components/SimulatorRail.ts"
import { APP_VERSION } from "../changelog.ts"

const landingBody = landingHtml
  .replace(/^[\s\S]*?<body[^>]*>/i, "")
  .replace(/<\/body>[\s\S]*$/i, "")
  .replaceAll("{{APP_VERSION}}", `v${APP_VERSION}`)

const LandingRail = Html.component({
  name: "LandingRail",
  model: Schema.Struct({}),
  message: Schema.Never
}).make({
  init: () => ({}),
  update: ($) => $.model,
  view: (h) =>
    SimulatorRail(h, {
      props: { interactive: false },
      onEmit: {
        PickedMode: () => undefined,
        ClickedTool: () => undefined,
        ClickedZoom: () => undefined
      }
    })
})

const AttachLanding = Mount.make("AttachLanding", {}, (node: HTMLElement) =>
  Effect.gen(function*() {
    node.innerHTML = landingBody
    const cleanup = setupLanding(node)
    const railSlot = node.querySelector<HTMLElement>("[data-sim-rail-slot]")
    if (railSlot !== null) {
      yield* BrowserHost.mountEffect(LandingRail, {}, railSlot, { head: false, key: "landing-rail" })
    }
    return yield* Effect.acquireRelease(
      Effect.sync(() => cleanup),
      (cleanup) => Effect.sync(cleanup)
    ).pipe(Effect.as(Component.noop))
  })
)

const LandingPageMessage = UiSchema.TaggedEnum({ Mounted: {} })

export const LandingPageNoDeps = Html.component({
  name: "LandingPage",
  model: Schema.Struct({}),
  message: LandingPageMessage
}).make({
  init: () => ({}),
  update: {
    Mounted: ($) => $.model
  },
  view: (h) => h.div.class("landing").onMount(AttachLanding())
})

export const LandingPage = LandingPageNoDeps
