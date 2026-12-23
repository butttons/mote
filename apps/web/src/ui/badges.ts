/**
 * Agent glossary and unified monochrome metadata badges (agent + GitHub/git).
 *
 * Every badge shares one restrained pill style (`rgba(255,255,255,0.06)` fill,
 * `1px solid rgba(255,255,255,0.1)` border, muted text) so cards and headers
 * stay calm and near-monochrome.
 */
import type { Html } from "effect/ui/html"
import type { RecordingStorageState } from "../domain.ts"
import { PlatformIcon } from "./icons.ts"

export type KnownAgentId =
  | "claude"
  | "codex"
  | "gemini"
  | "cursor"
  | "deepseek"
  | "windsurf"
  | "aider"
  | "opencode"
  | "pi"
  | "amp"
  | "manual"

export interface AgentDescriptor {
  readonly id: KnownAgentId | "custom"
  readonly label: string
}

const KNOWN_AGENTS: Record<KnownAgentId, string> = {
  claude: "Claude",
  codex: "Codex",
  gemini: "Gemini",
  cursor: "Cursor",
  deepseek: "DeepSeek",
  windsurf: "Windsurf",
  aider: "Aider",
  opencode: "OpenCode",
  pi: "Pi",
  amp: "Amp",
  manual: "Manual"
}

const ALIASES: ReadonlyArray<readonly [KnownAgentId, ReadonlyArray<string>]> = [
  ["claude", ["claude", "anthropic"]],
  ["codex", ["codex", "openai"]],
  ["gemini", ["gemini", "antigravity", "neon"]],
  ["cursor", ["cursor"]],
  ["deepseek", ["deepseek"]],
  ["windsurf", ["windsurf", "codeium"]],
  ["aider", ["aider"]],
  ["opencode", ["opencode", "open-code", "open_code"]],
  ["pi", ["pi"]],
  ["amp", ["amp"]],
  ["manual", ["manual", "human", "user", "unclaimed"]]
]

const escapeRegExp = (value: string): string => value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")

/** Matches a token on word boundaries so short aliases like `pi` and `amp` stay precise. */
const matchesAgentToken = (lower: string, token: string): boolean =>
  new RegExp(`(?:^|[^a-z0-9])${escapeRegExp(token)}(?:$|[^a-z0-9])`).test(lower)

/** Normalizes any raw daemon `agent` string into a canonical glossary entry. */
export const resolveAgent = (raw: string | null | undefined): AgentDescriptor => {
  const trimmed = raw?.trim() ?? ""
  if (trimmed === "") return { id: "manual", label: KNOWN_AGENTS.manual }
  const lower = trimmed.toLowerCase()
  for (const [id, tokens] of ALIASES) {
    if (tokens.some((token) => matchesAgentToken(lower, token))) {
      return { id, label: KNOWN_AGENTS[id] }
    }
  }
  return { id: "custom", label: trimmed }
}

/** Official monochrome brand marks (24x24 viewBox, tinted through `currentColor`). */
const BRAND_PATHS = {
  // Anthropic Claude starburst
  claude: "m4.7144 15.9555 4.7174-2.6471.079-.2307-.079-.1275h-.2307l-.7893-.0486-2.6956-.0729-2.3375-.0971-2.2646-.1214-.5707-.1215-.5343-.7042.0546-.3522.4797-.3218.686.0608 1.5179.1032 2.2767.1578 1.6514.0972 2.4468.255h.3886l.0546-.1579-.1336-.0971-.1032-.0972L6.973 9.8356l-2.55-1.6879-1.3356-.9714-.7225-.4918-.3643-.4614-.1578-1.0078.6557-.7225.8803.0607.2246.0607.8925.686 1.9064 1.4754 2.4893 1.8336.3643.3035.1457-.1032.0182-.0728-.164-.2733-1.3539-2.4467-1.445-2.4893-.6435-1.032-.17-.6194c-.0607-.255-.1032-.4674-.1032-.7285L6.287.1335 6.6997 0l.9957.1336.419.3642.6192 1.4147 1.0018 2.2282 1.5543 3.0296.4553.8985.2429.8318.091.255h.1579v-.1457l.1275-1.706.2368-2.0947.2307-2.6957.0789-.7589.3764-.9107.7468-.4918.5828.2793.4797.686-.0668.4433-.2853 1.8517-.5586 2.9021-.3643 1.9429h.2125l.2429-.2429.9835-1.3053 1.6514-2.0643.7286-.8196.85-.9046.5464-.4311h1.0321l.759 1.1293-.34 1.1657-1.0625 1.3478-.8804 1.1414-1.2628 1.7-.7893 1.36.0729.1093.1882-.0183 2.8535-.607 1.5421-.2794 1.8396-.3157.8318.3886.091.3946-.3278.8075-1.967.4857-2.3072.4614-3.4364.8136-.0425.0304.0486.0607 1.5482.1457.6618.0364h1.621l3.0175.2247.7892.522.4736.6376-.079.4857-1.2142.6193-1.6393-.3886-3.825-.9107-1.3113-.3279h-.1822v.1093l1.0929 1.0686 2.0035 1.8092 2.5075 2.3314.1275.5768-.3218.4554-.34-.0486-2.2039-1.6575-.85-.7468-1.9246-1.621h-.1275v.17l.4432.6496 2.3436 3.5214.1214 1.0807-.17.3521-.6071.2125-.6679-.1214-1.3721-1.9246L14.38 17.959l-1.1414-1.9428-.1397.079-.674 7.2552-.3156.3703-.7286.2793-.6071-.4614-.3218-.7468.3218-1.4753.3886-1.9246.3157-1.53.2853-1.9004.17-.6314-.0121-.0425-.1397.0182-1.4328 1.9672-2.1796 2.9446-1.7243 1.8456-.4128.164-.7164-.3704.0667-.6618.4008-.5889 2.386-3.0357 1.4389-1.882.929-1.0868-.0062-.1579h-.0546l-6.3385 4.1164-1.1293.1457-.4857-.4554.0608-.7467.2307-.2429 1.9064-1.3114Z",
  // OpenAI / Codex knot
  codex: "M22.2819 9.8211a5.9847 5.9847 0 0 0-.5157-4.9108 6.0462 6.0462 0 0 0-6.5098-2.9A6.0651 6.0651 0 0 0 4.9807 4.1818a5.9847 5.9847 0 0 0-3.9977 2.9 6.0462 6.0462 0 0 0 .7427 7.0966 5.98 5.98 0 0 0 .511 4.9107 6.051 6.051 0 0 0 6.5146 2.9001A5.9847 5.9847 0 0 0 13.2599 24a6.0557 6.0557 0 0 0 5.7718-4.2058 5.9894 5.9894 0 0 0 3.9977-2.9001 6.0557 6.0557 0 0 0-.7475-7.0729zm-9.022 12.6081a4.4755 4.4755 0 0 1-2.8764-1.0408l.1419-.0804 4.7783-2.7582a.7948.7948 0 0 0 .3927-.6813v-6.7369l2.02 1.1686a.071.071 0 0 1 .038.052v5.5826a4.504 4.504 0 0 1-4.4945 4.4944zm-9.6607-4.1254a4.4708 4.4708 0 0 1-.5346-3.0137l.142.0852 4.783 2.7582a.7712.7712 0 0 0 .7806 0l5.8428-3.3685v2.3324a.0804.0804 0 0 1-.0332.0615L9.74 19.9502a4.4992 4.4992 0 0 1-6.1408-1.6464zM2.3408 7.8956a4.485 4.485 0 0 1 2.3655-1.9728V11.6a.7664.7664 0 0 0 .3879.6765l5.8144 3.3543-2.0201 1.1685a.0757.0757 0 0 1-.071 0l-4.8303-2.7865A4.504 4.504 0 0 1 2.3408 7.872zm16.5963 3.8558L13.1038 8.364 15.1192 7.2a.0757.0757 0 0 1 .071 0l4.8303 2.7913a4.4944 4.4944 0 0 1-.6765 8.1042v-5.6772a.79.79 0 0 0-.407-.667zm2.0107-3.0231l-.142-.0852-4.7735-2.7818a.7759.7759 0 0 0-.7854 0L9.409 9.2297V6.8974a.0662.0662 0 0 1 .0284-.0615l4.8303-2.7866a4.4992 4.4992 0 0 1 6.6802 4.66zM8.3065 12.863l-2.02-1.1638a.0804.0804 0 0 1-.038-.0567V6.0742a4.4992 4.4992 0 0 1 7.3757-3.4537l-.142.0805L8.704 5.459a.7948.7948 0 0 0-.3927.6813zm1.0976-2.3654l2.602-1.4998 2.6069 1.4998v2.9994l-2.5974 1.4997-2.6067-1.4997Z",
  // Google Gemini 4-point star
  gemini: "M11.04 19.32Q12 21.51 12 24q0-2.49.93-4.68.96-2.19 2.58-3.81t3.81-2.55Q21.51 12 24 12q-2.49 0-4.68-.93a12.3 12.3 0 0 1-3.81-2.58 12.3 12.3 0 0 1-2.58-3.81Q12 2.49 12 0q0 2.49-.96 4.68-.93 2.19-2.55 3.81a12.3 12.3 0 0 1-3.81 2.58Q2.49 12 0 12q2.49 0 4.68.96 2.19.93 3.81 2.55t2.55 3.81",
  // Cursor cube / pointer mark
  cursor: "M11.503.131 1.891 5.678a.84.84 0 0 0-.42.726v11.188c0 .3.162.575.42.724l9.609 5.55a1 1 0 0 0 .998 0l9.61-5.55a.84.84 0 0 0 .42-.724V6.404a.84.84 0 0 0-.42-.726L12.497.131a1.01 1.01 0 0 0-.996 0M2.657 6.338h18.55c.263 0 .43.287.297.515L12.23 22.918c-.062.107-.229.064-.229-.06V12.335a.59.59 0 0 0-.295-.51l-9.11-5.257c-.109-.063-.064-.23.061-.23",
  // DeepSeek whale mark
  deepseek: "M23.748 4.651c-.254-.124-.364.113-.512.233-.051.04-.094.09-.137.137-.372.397-.806.657-1.373.626-.829-.046-1.537.214-2.163.848-.133-.782-.575-1.248-1.247-1.548-.352-.155-.708-.311-.955-.65-.172-.24-.219-.509-.305-.774-.055-.16-.11-.323-.293-.35-.2-.031-.278.136-.356.276-.313.572-.434 1.202-.422 1.84.027 1.436.633 2.58 1.838 3.393.137.094.172.187.129.323-.082.28-.18.553-.266.833-.055.179-.137.218-.328.14a5.5 5.5 0 0 1-1.737-1.179c-.857-.828-1.631-1.743-2.597-2.46a12 12 0 0 0-.689-.47c-.985-.957.13-1.743.387-1.836.27-.098.094-.433-.778-.428-.872.003-1.67.295-2.687.685a3 3 0 0 1-.465.136 9.6 9.6 0 0 0-2.883-.101c-1.885.21-3.39 1.1-4.497 2.622C.082 8.776-.231 10.854.152 13.02c.403 2.284 1.568 4.175 3.36 5.653 1.857 1.533 3.997 2.284 6.438 2.14 1.482-.085 3.132-.284 4.994-1.86.47.234.962.328 1.78.398.629.058 1.235-.031 1.705-.129.735-.155.684-.836.418-.961-2.155-1.004-1.682-.595-2.112-.926 1.095-1.295 2.768-3.598 3.284-6.733.05-.346.115-.834.108-1.114-.004-.171.035-.238.23-.257a4.2 4.2 0 0 0 1.545-.475c1.397-.763 1.96-2.016 2.093-3.517.02-.23-.004-.467-.247-.588M11.58 18.168c-2.088-1.642-3.101-2.183-3.52-2.16-.39.024-.32.472-.234.763.09.288.207.487.371.74.114.167.192.416-.113.603-.673.416-1.842-.14-1.897-.168-1.361-.801-2.5-1.86-3.301-3.306-.775-1.393-1.225-2.888-1.299-4.482-.02-.385.094-.522.477-.592a4.7 4.7 0 0 1 1.53-.038c2.131.311 3.946 1.264 5.467 2.774.868.86 1.525 1.887 2.202 2.89.72 1.066 1.494 2.082 2.48 2.915.348.291.626.513.892.677-.802.09-2.14.109-3.055-.615zm1.001-6.44a.306.306 0 0 1 .415-.287.3.3 0 0 1 .113.074.3.3 0 0 1 .086.214c0 .17-.136.307-.308.307a.303.303 0 0 1-.306-.307m3.11 1.596c-.2.081-.4.151-.591.16a1.25 1.25 0 0 1-.798-.254c-.274-.23-.47-.358-.551-.758a1.7 1.7 0 0 1 .015-.588c.07-.327-.007-.537-.238-.727-.188-.156-.426-.199-.689-.199a.6.6 0 0 1-.254-.078.253.253 0 0 1-.114-.358 1 1 0 0 1 .192-.21c.356-.202.767-.136 1.146.016.352.144.618.408 1.001.782.392.451.462.576.685.915.176.264.336.536.446.848.066.194-.02.353-.25.45",
  // Windsurf wave mark
  windsurf: "M23.55 5.067c-1.2038-.002-2.1806.973-2.1806 2.1765v4.8676c0 .972-.8035 1.7594-1.7597 1.7594-.568 0-1.1352-.286-1.4718-.7659l-4.9713-7.1003c-.4125-.5896-1.0837-.941-1.8103-.941-1.1334 0-2.1533.9635-2.1533 2.153v4.8957c0 .972-.7969 1.7594-1.7596 1.7594-.57 0-1.1363-.286-1.4728-.7658L.4076 5.1598C.2822 4.9798 0 5.0688 0 5.2882v4.2452c0 .2147.0656.4228.1884.599l5.4748 7.8183c.3234.462.8006.8052 1.3509.9298 1.3771.313 2.6446-.747 2.6446-2.0977v-4.893c0-.972.7875-1.7593 1.7596-1.7593h.003a1.798 1.798 0 0 1 1.4718.7658l4.9723 7.0994c.4135.5905 1.05.941 1.8093.941 1.1587 0 2.1515-.9645 2.1515-2.153v-4.8948c0-.972.7875-1.7594 1.7596-1.7594h.194a.22.22 0 0 0 .2204-.2202v-4.622a.22.22 0 0 0-.2203-.2203Z",
  // OpenCode terminal frame mark
  opencode: "M22 24H2V0h20zM17 4.8H7v14.4h10z",
  // Amp triangle bolt mark
  amp: "M12 2 2.6 21h5.5l1.4-3h5l1.4 3h5.5L12 2Zm0 7.4 1.7 3.8h-3.4L12 9.4Z",
  // Official Pi (pi.dev) geometric block glyph
  pi: "M4.9587 4.9587H15.5208V12H12V8.4795H4.9587Z M4.9587 8.4795H8.4795V12H12V15.5208H8.4795V19.0416H4.9587Z M15.5208 12H19.0416V19.0416H15.5208Z"
} as const

const filledIconAttrs = (size: number, evenOdd = false) => ({
  viewBox: "0 0 24 24",
  width: `${size}`,
  height: `${size}`,
  fill: "currentColor",
  stroke: "none",
  "aria-hidden": "true",
  ...(evenOdd ? { "fill-rule": "evenodd" } : {})
} as const)

const strokeIconAttrs = (size: number) => ({
  viewBox: "0 0 24 24",
  width: `${size}`,
  height: `${size}`,
  fill: "none",
  stroke: "currentColor",
  "stroke-width": "1.75",
  "stroke-linecap": "round",
  "stroke-linejoin": "round",
  "aria-hidden": "true"
} as const)

/** Monochrome SVG icon for a known coding agent (or Manual / generic agent). */
export const AgentIcon = <M>(h: Html.H<M>, id: AgentDescriptor["id"], size = 14) => {
  const filled = (d: string, evenOdd = false) =>
    h.svg.class("icon", "agent-icon").attrs(filledIconAttrs(size, evenOdd)).children(h.path.attr("d", d))
  const stroked = () => h.svg.class("icon", "agent-icon").attrs(strokeIconAttrs(size))
  switch (id) {
    case "claude": return filled(BRAND_PATHS.claude)
    case "codex": return filled(BRAND_PATHS.codex)
    case "gemini": return filled(BRAND_PATHS.gemini)
    case "cursor": return filled(BRAND_PATHS.cursor)
    case "deepseek": return filled(BRAND_PATHS.deepseek)
    case "windsurf": return filled(BRAND_PATHS.windsurf)
    case "opencode": return filled(BRAND_PATHS.opencode)
    case "amp": return filled(BRAND_PATHS.amp, true)
    case "pi": return filled(BRAND_PATHS.pi)
    case "aider":
      // Aider terminal chevron + pair mark
      return stroked().children(
        h.path.attr("d", "M4 7 10 12 4 17"),
        h.path.attr("d", "M13 17h7"),
        h.path.attr("d", "M14 7l5 5")
      )
    case "manual":
      // Human / manual user mark
      return stroked().children(
        h.circle.attrs({ cx: "12", cy: "7.5", r: "3.5" }),
        h.path.attr("d", "M4 20c1-4 4-5.8 8-5.8s7 1.8 8 5.8")
      )
    case "custom":
      // Generic coding agent terminal mark
      return stroked().children(
        h.rect.attrs({ x: "3.5", y: "4", width: "17", height: "16", rx: "3" }),
        h.path.attr("d", "M8 10l3 2.5L8 15M13.5 15H17")
      )
  }
}

/** Monochrome GitHub/git-branch mark. */
export const GitIcon = <M>(h: Html.H<M>, size = 12) =>
  h.svg.class("icon", "git-icon").attrs({
    viewBox: "0 0 16 16",
    width: `${size}`,
    height: `${size}`,
    fill: "none",
    stroke: "currentColor",
    "stroke-width": "1.5",
    "stroke-linecap": "round",
    "stroke-linejoin": "round",
    "aria-hidden": "true"
  }).children(
    h.circle.attrs({ cx: "4.5", cy: "3.5", r: "1.6" }),
    h.circle.attrs({ cx: "4.5", cy: "12.5", r: "1.6" }),
    h.circle.attrs({ cx: "11.5", cy: "5.5", r: "1.6" }),
    h.path.attr("d", "M4.5 5.1v5.8"),
    h.path.attr("d", "M11.5 7.1c0 2.6-2.3 3.2-7 3.2")
  )

/** Compact monochrome pill for the controlling agent (or `Manual` when unclaimed). */
export const AgentBadge = <M>(h: Html.H<M>, agent: string | null | undefined) => {
  const resolved = resolveAgent(agent)
  return h.span.class("meta-badge", `meta-agent-${resolved.id}`)
    .attrs({ "data-agent": resolved.id })
    .children(
      AgentIcon(h, resolved.id, 14),
      h.span.class("meta-badge-text").children(resolved.label)
    )
}

/** Formats branch + short commit into one compact string, or `null` when both are absent. */
export const formatGitMeta = (
  gitCommit?: string | null,
  gitBranch?: string | null
): string | null => {
  const branch = gitBranch?.trim() ?? ""
  const commit = gitCommit?.trim() ?? ""
  const shortCommit = commit === "" ? "" : commit.slice(0, 7)
  if (branch !== "" && shortCommit !== "") return `${branch} · ${shortCommit}`
  if (branch !== "") return branch
  if (shortCommit !== "") return shortCommit
  return null
}

/** Compact monochrome pill for GitHub/git metadata (`gitBranch` / `gitCommit`). */
export const GitBadge = <M>(
  h: Html.H<M>,
  gitCommit?: string | null,
  gitBranch?: string | null,
  url?: string | null
) => {
  const text = formatGitMeta(gitCommit, gitBranch)
  if (text === null) return null
  const safeHref = url !== undefined && url !== null && /^https?:\/\//i.test(url.trim()) ? url.trim() : null
  const content = [
    GitIcon(h, 12),
    h.span.class("meta-badge-text", "mono").children(text)
  ]
  return safeHref === null
    ? h.span.class("meta-badge", "meta-git").attrs({ title: text }).children(...content)
    : h.a.class("meta-badge", "meta-git", "is-link")
      .attrs({ href: safeHref, target: "_blank", rel: "noreferrer", title: text })
      .children(...content)
}

/** Compact monochrome pill for platform + device (e.g. player header). */
export const DeviceBadge = <M>(h: Html.H<M>, platform: "ios" | "android", label: string) =>
  h.span.class("meta-badge", "meta-device").children(
    PlatformIcon(h, platform, 12, "mono"),
    h.span.class("meta-badge-text").children(label)
  )

/**
 * Subtle storage-state pill for recordings backed by S3/R2 object storage.
 * Older daemons omit `storageState`; local recordings and absent states render
 * nothing so cards and headers stay unchanged.
 */
export const StorageStateBadge = <M>(
  h: Html.H<M>,
  state?: RecordingStorageState | null,
  error?: string | null
) => {
  if (state === undefined || state === null || state === "local") return null
  if (state === "uploading") {
    return h.span.class("meta-badge", "storage-state-badge", "is-uploading")
      .attrs({ title: "Uploading recording to object storage" })
      .children("Uploading…")
  }
  if (state === "remote") {
    return h.span.class("meta-badge", "storage-state-badge", "is-remote")
      .attrs({ title: "Stored in S3 / R2 object storage" })
      .children("R2")
  }
  const detail = error?.trim() ?? ""
  const reason = /\b403\b|AccessDenied/.test(detail)
    ? "access denied"
    : /\b(?:401|SignatureDoesNotMatch|InvalidAccessKeyId)\b/.test(detail)
      ? "bad credentials"
      : /NoSuchBucket/.test(detail)
        ? "bucket not found"
        : ""
  return h.span.class("meta-badge", "storage-state-badge", "is-failed")
    .attrs({ title: detail === "" ? "Upload failed" : detail })
    .children(reason === "" ? "Upload failed" : `Upload failed: ${reason}`)
}
