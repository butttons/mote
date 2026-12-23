/**
 * Legal routes (`/terms`, `/privacy`): static prose pages that share the
 * landing page's dark visual language, 56px header, and back-to-home link.
 */
import { Effect, Queue, Schema, Stream } from "effect"
import { Head, Subscription, UiSchema } from "effect/ui"
import { Html } from "effect/ui/html"
import { trackEvent } from "../analytics.ts"
import { APP_VERSION } from "../changelog.ts"
import {
  THEME_CHANGE_EVENT,
  resolveTheme,
  toggleResolvedTheme,
  type ThemeChangeDetail
} from "../theme.ts"
import { Icon, OrbitLogo } from "../ui/icons.ts"
import "../legal.css"

const GITHUB_REPO = "https://github.com/butttons/mote"
const GITHUB_ISSUES = "https://github.com/butttons/mote/issues"

export const LegalKind = Schema.Literals(["terms", "privacy"])
export type LegalKind = typeof LegalKind.Type

const ResolvedThemeSchema = Schema.Literals(["light", "dark"])

const LegalMessage = UiSchema.TaggedEnum({
  ToggledTheme: {},
  SyncedTheme: { resolved: ResolvedThemeSchema }
})
type LegalMessage = typeof LegalMessage.Type

const ExternalLink = <M>(h: Html.H<M>, href: string, label: string) =>
  h.a.class("legal-link").attrs({ href, target: "_blank", rel: "noopener noreferrer" }).children(label)

const Header = (h: Html.H<LegalMessage>, resolved: "light" | "dark") => {
  const themeLabel = resolved === "dark" ? "Switch to light mode" : "Switch to dark mode"
  return h.header.class("legal-header").children(
    h.div.class("legal-header-inner").children(
      h.a.class("legal-brand").attrs({ href: "/", "aria-label": "mote home" }).children(
        OrbitLogo(h, 22),
        h.span.class("legal-wordmark").children("mote"),
        h.span.class("legal-badge").children(`v${APP_VERSION}`)
      ),
      h.div.class("legal-actions").children(
        h.button.class("legal-theme-toggle")
          .attrs({
            type: "button",
            "aria-label": themeLabel,
            title: themeLabel
          })
          .on("click", () => LegalMessage.ToggledTheme())
          .children(Icon(h, resolved === "dark" ? "sun" : "moon", 15)),
        h.a.class("legal-back").attrs({ href: "/" }).children(
          Icon(h, "arrowLeft", 14),
          "Back to home"
        )
      )
    )
  )
}

/** Same footer as the landing page (`landing.html`), for all static pages. */
const Footer = <M>(h: Html.H<M>) => {
  const ext = { target: "_blank", rel: "noopener noreferrer" }
  return h.footer.class("legal-footer").children(
    h.div.class("legal-footer-inner").children(
      h.div.class("legal-foot-brand").children(
        OrbitLogo(h, 20),
        h.span.children("Built by ", h.a.attrs({ href: "https://butttons.dev", ...ext }).children("Yash")),
        h.span.attr("aria-hidden", "true").children("·"),
        h.span.class("legal-foot-version").children(`v${APP_VERSION}`)
      ),
      h.nav.class("legal-foot-nav").attrs({ "aria-label": "Footer" }).children(
        h.a.attrs({ href: `${GITHUB_REPO}#readme`, ...ext }).children("Docs"),
        h.a.attrs({ href: "/llms.txt" }).children("llms.txt"),
        h.a.attrs({ href: `${GITHUB_REPO}/releases`, ...ext }).children("Releases"),
        h.a.attrs({ href: "/terms" }).children("Terms"),
        h.a.attrs({ href: "/privacy" }).children("Privacy"),
        h.a.attrs({ href: GITHUB_REPO, ...ext }).children("GitHub")
      )
    )
  )
}

const PrivacyView = <M>(h: Html.H<M>) =>
  h.article.class("legal-prose").children(
    h.p.class("legal-eyebrow").children("Legal"),
    h.h1.children("Privacy Policy"),
    h.p.class("legal-lead").children(
      "mote is an open-source project maintained by @butttons. This policy describes how ",
      h.code.children("mote.now"),
      " and the ",
      h.code.children("mote"),
      " CLI handle your data."
    ),
    h.section.children(
      h.h2.children("A static, client-side app"),
      h.p.children(
        h.code.children("mote.now"),
        " is a static client-side single-page app. It does not host or proxy your simulator sessions."
      )
    ),
    h.section.children(
      h.h2.children("Direct connections to your own host"),
      h.p.children(
        "It connects directly from your browser to whichever self-hosted ",
        h.code.children("mote"),
        " daemon you configure. Simulator video streams, screenshots, logs, and recordings never pass through or get stored on Mote's servers."
      )
    ),
    h.section.children(
      h.h2.children("Data stored in your browser"),
      h.p.children(
        "Host URLs, nicknames, and auth tokens are stored only in your browser's ",
        h.code.children("localStorage"),
        ". You can clear them at any time from Settings or by clearing site data in your browser."
      )
    ),
    h.section.children(
      h.h2.children("Analytics"),
      h.p.children(
        h.code.children("mote.now"),
        " sends anonymous, cookie-free pageview and feature-usage events to ",
        h.code.children("t.mote.now"),
        " (open source in ",
        ExternalLink(h, `${GITHUB_REPO}/tree/main/apps/telemetry`, "apps/telemetry"),
        "). Each tab visit uses an ephemeral in-memory UUID that is never written to cookies, ",
        h.code.children("localStorage"),
        ", or ",
        h.code.children("sessionStorage"),
        ". We never send or store IP addresses, User-Agents, hostnames, session IDs, pairing tokens, or query strings, and we honor browser ",
        h.code.children("Do Not Track"),
        " (",
        h.code.children("DNT: 1"),
        ")."
      )
    ),
    h.section.children(
      h.h2.children("CLI telemetry"),
      h.p.children(
        "The ",
        h.code.children("mote"),
        " CLI sends anonymous usage and crash telemetry to ",
        h.code.children("t.mote.now"),
        ", so we can see which commands are used and fix crashes. It prints a one-time notice the first time it runs."
      ),
      h.p.children(
        "Each command sends one event containing only: a random install ID (a UUID generated on your machine, not tied to your hardware, account, or email), the command name (never its arguments or flags), the target platform (",
        h.code.children("ios"),
        " or ",
        h.code.children("android"),
        "), your OS and CPU architecture, the mote version, whether the command succeeded, how long it took, and whether it ran in CI. Crash events add the error kind and a stack trace with your home directory and absolute paths removed, capped at 2 KB."
      ),
      h.p.children(
        "We never send hostnames, usernames, file paths, bundle IDs, app or screen content, text you type, selectors, environment variables, or auth tokens. The collector does not store IP addresses, cookies, or request headers, and keeps no logs. Events are written only to Cloudflare Workers Analytics Engine as aggregate data points and expire under Cloudflare's retention limits. The collector is open source in ",
        ExternalLink(h, `${GITHUB_REPO}/tree/main/apps/telemetry`, "apps/telemetry"),
        "."
      ),
      h.p.children(
        "To opt out, run ",
        h.code.children("mote telemetry off"),
        ", or set ",
        h.code.children("DO_NOT_TRACK=1"),
        " or ",
        h.code.children("MOTE_NO_TELEMETRY=1"),
        ". When opted out, the CLI makes no telemetry network calls at all. ",
        h.code.children("mote telemetry status"),
        " shows the current setting, and the install ID lives in ",
        h.code.children("~/.mote/config.json"),
        " if you want to delete it."
      )
    ),
    h.section.children(
      h.h2.children("Contact"),
      h.p.children(
        "Questions or concerns? Open an issue at ",
        ExternalLink(h, GITHUB_ISSUES, GITHUB_ISSUES),
        "."
      )
    )
  )

const TermsView = <M>(h: Html.H<M>) =>
  h.article.class("legal-prose").children(
    h.p.class("legal-eyebrow").children("Legal"),
    h.h1.children("Terms of Service"),
    h.p.class("legal-lead").children(
      "mote is an open-source project maintained by @butttons. By using ",
      h.code.children("mote.now"),
      " or the mote software, you agree to these terms."
    ),
    h.section.children(
      h.h2.children("License (MIT)"),
      h.p.children(
        "mote is distributed under the MIT License. See the LICENSE file in the repository. The software is provided \"as is\", without warranty of any kind, express or implied, including but not limited to the warranties of merchantability, fitness for a particular purpose, and noninfringement."
      ),
      h.p.children(
        "In no event shall the authors or copyright holders be liable for any claim, damages, or other liability arising from, out of, or in connection with the software or the use or other dealings in the software."
      )
    ),
    h.section.children(
      h.h2.children("Your responsibility"),
      h.p.children(
        "You are solely responsible for the simulators, devices, apps, and network tunnels you connect to the viewer, and for ensuring you have the rights and permissions to access and control them."
      ),
      h.p.children(
        "You are also responsible for complying with applicable laws and third-party terms, and for the security of your host and network configuration."
      )
    ),
    h.section.children(
      h.h2.children("Questions & reports"),
      h.p.children(
        "For questions about these terms, bug reports, or security concerns, open an issue at ",
        ExternalLink(h, GITHUB_ISSUES, GITHUB_ISSUES),
        "."
      )
    )
  )

export const LegalPage = Html.component({
  name: "LegalPage",
  props: Schema.Struct({ kind: LegalKind }),
  model: Schema.Struct({ resolved: ResolvedThemeSchema }),
  message: LegalMessage
}).make({
  init: () => ({ resolved: resolveTheme() }),
  update: {
    ToggledTheme: ($) => {
      const resolved = toggleResolvedTheme()
      trackEvent("toggle_theme", {
        path: $.props.kind === "terms" ? "/terms" : "/privacy",
        target: resolved,
        theme: resolved
      })
      return $.evolve({ resolved })
    },
    SyncedTheme: ($, { resolved }) => $.evolve({ resolved })
  },
  subscriptions: () => [
    Subscription.make(
      "legal-theme-sync",
      Stream.callback<ReturnType<typeof LegalMessage.SyncedTheme>>((queue) =>
        Effect.acquireRelease(
          Effect.sync(() => {
            if (typeof window === "undefined") return () => {}
            const onThemeChange = (event: Event) => {
              const detail = (event as CustomEvent<ThemeChangeDetail>).detail
              const resolved = detail?.resolved ?? resolveTheme()
              Queue.offerUnsafe(queue, LegalMessage.SyncedTheme({ resolved }))
            }
            window.addEventListener(THEME_CHANGE_EVENT, onThemeChange)
            return () => window.removeEventListener(THEME_CHANGE_EVENT, onThemeChange)
          }),
          (cleanup) => Effect.sync(cleanup)
        )
      )
    )
  ],
  head: ({ props }) => [
    Head.title(props.kind === "terms" ? "Terms of Service" : "Privacy Policy")
  ],
  view: (h, model) =>
    h.div.class("legal").children(
      Header(h, model.resolved),
      h.main.class("legal-main").children(
        h.props.kind === "terms" ? TermsView(h) : PrivacyView(h)
      ),
      Footer(h)
    )
})
