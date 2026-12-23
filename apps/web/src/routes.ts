import { Schema } from "effect"
import { Route, Router } from "effect/ui"

/** mote's URLs. Build links with `AppRoute.X.href(...)`, never by hand. */
export const AppRoute = Route.union({
  Landing: Route.make("/"),
  /** `/app`: entry point; forwards to the active host's sessions. */
  Entry: Route.make("/app"),
  /** Every viewer page lives under `/app/<host domain>/`, e.g. `/app/sim.example.com/sessions`. */
  Sessions: Route.make("/app/:domain/sessions", { params: { domain: Schema.String } }),
  Session: Route.make("/app/:domain/sessions/:id", {
    params: { domain: Schema.String, id: Schema.String }
  }),
  Recordings: Route.make("/app/:domain/recordings", { params: { domain: Schema.String } }),
  Recording: Route.make("/app/:domain/recordings/:id", {
    params: { domain: Schema.String, id: Schema.String },
    search: { t: Schema.optional(Schema.Number) }
  }),
  Settings: Route.make("/app/:domain/settings", { params: { domain: Schema.String } }),
  /** `/r/<cloud host>/<replay id>`, e.g. `/r/cloud.mote.now/22d0…`. */
  SharedReplay: Route.make("/r/:domain/:id", {
    params: { domain: Schema.String, id: Schema.String },
    search: { t: Schema.optional(Schema.Number) }
  }),
  Terms: Route.make("/terms"),
  Privacy: Route.make("/privacy"),
  NotFound: Route.make("/*")
})
export const hostDomainOf = (route: AppRoute): string | null =>
  "params" in route && typeof (route.params as { domain?: unknown }).domain === "string" &&
    route._tag !== "SharedReplay"
    ? (route.params as { domain: string }).domain
    : null
export type AppRoute = typeof AppRoute.Type

/** `push` / `replace` Commands for pages that navigate. */
export const AppNavigation = Router.navigable(AppRoute)
