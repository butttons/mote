/**
 * The browser entry. It provides platform Layers only: the browser Router
 * and `fetch`. Everything else is wired by the components themselves.
 * In `vite dev`, `DevToolsVite.plugin` attaches the Effect UI DevTools.
 */
import { Effect, Layer } from "effect"
import { FetchHttpClient } from "effect/http"
import { Router } from "effect/ui"
import { BrowserHost, BrowserRouter } from "effect/ui/html"
import { App } from "./App.ts"
import { activateDomain } from "./api/host.ts"
import { applyPairingHash } from "./api/pairing.ts"
import { AppRoute } from "./routes.ts"
import { installFramebufferRotation } from "./ui/framebufferRotation.ts"
import { installSegmentedIndicators } from "./ui/segmentedIndicator.ts"

// Consume `#pair=...` before the SimApi layer resolves the active host.
applyPairingHash()
// `/app/<domain>/...` names the host to talk to; make it active before the API layer reads it.
const domainInPath = /^\/app\/([^/]+)\/(?:sessions|recordings|settings)(?:\/|$)/.exec(window.location.pathname)
if (domainInPath !== null) activateDomain(decodeURIComponent(domainInPath[1]!))

const Main = Layer.suspend(() =>
  BrowserHost.mount(App, Router.props(AppRoute), document.getElementById("app")!)
).pipe(
  Layer.provide([BrowserRouter.layer({ routes: AppRoute }), FetchHttpClient.layer])
)

installSegmentedIndicators(document.body)
installFramebufferRotation(document.body)
Layer.launch(Main).pipe(Effect.runFork)
