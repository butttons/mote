interface AnalyticsEngineDataset {
  writeDataPoint(point: { indexes?: string[]; blobs?: string[]; doubles?: number[] }): void;
}

export interface Env {
  TELEMETRY: AnalyticsEngineDataset;
  WEB_ANALYTICS: AnalyticsEngineDataset;
}

type Event = "cmd" | "crash";
type TelemetryEvent = {
  install_id: string; event: Event; cmd?: string; platform?: string;
  os: string; arch: string; version: string; ok?: boolean; ci?: boolean;
  duration_ms?: number; error_kind?: string; stack?: string;
};

type WebEventName =
  | "pageview"
  | "copy_install"
  | "click_cta"
  | "switch_tab"
  | "toggle_theme"
  | "replay_play"
  | "host_connected"
  | "session_created"
  | "session_opened"
  | "session_interact"
  | "app_uploaded"
  | "tool_opened"
  | "recording_opened"
  | "replay_shared";

type WebPath = "/" | "/app" | "/r" | "/terms" | "/privacy" | "/other";
type WebViewport = "mobile" | "tablet" | "desktop";
type WebTheme = "dark" | "light";

type WebAnalyticsEvent = {
  visit_id: string;
  event: WebEventName;
  path: WebPath;
  target: string;
  referrer_host: string;
  viewport: WebViewport;
  theme: WebTheme;
  utm_source: string;
  version: string;
  seq: number;
  elapsed_s: number;
  screen_w: number;
};

const MAX_BODY_BYTES = 4096;
const MAX_WEB_BODY_BYTES = 2048;
const WEB_CORS_ORIGIN = "https://mote.now";
const WEB_CORS_HEADERS: Record<string, string> = {
  "Access-Control-Allow-Origin": WEB_CORS_ORIGIN,
  "Access-Control-Allow-Methods": "POST, OPTIONS",
  "Access-Control-Allow-Headers": "Content-Type",
  "Access-Control-Max-Age": "86400",
  Vary: "Origin",
};

const WEB_EVENTS = new Set<WebEventName>([
  "pageview",
  "copy_install",
  "click_cta",
  "switch_tab",
  "toggle_theme",
  "replay_play",
  "host_connected",
  "session_created",
  "session_opened",
  "session_interact",
  "app_uploaded",
  "tool_opened",
  "recording_opened",
  "replay_shared",
]);
const WEB_PATHS = new Set<WebPath>(["/", "/app", "/r", "/terms", "/privacy", "/other"]);
const WEB_VIEWPORTS = new Set<WebViewport>(["mobile", "tablet", "desktop"]);
const WEB_THEMES = new Set<WebTheme>(["dark", "light"]);
const VISIT_ID_RE = /^[A-Za-z0-9_-]{1,64}$/;
const SLUG_48_RE = /^[a-z0-9_-]{0,48}$/;
const SLUG_32_RE = /^[a-z0-9_-]{0,32}$/;

const isStr = (v: unknown): v is string => typeof v === "string";
const isOptStr = (v: unknown) => v === undefined || isStr(v);
const isOptBool = (v: unknown) => v === undefined || typeof v === "boolean";
const isValidEvent = (v: unknown): v is TelemetryEvent => {
  if (!v || typeof v !== "object") return false;
  const e = v as Record<string, unknown>;
  return (
    isStr(e.install_id) && e.install_id.length > 0 &&
    (e.event === "cmd" || e.event === "crash") &&
    isStr(e.os) && isStr(e.arch) && isStr(e.version) &&
    isOptStr(e.cmd) && isOptStr(e.platform) && isOptStr(e.error_kind) &&
    isOptStr(e.stack) && isOptBool(e.ok) && isOptBool(e.ci) &&
    (e.duration_ms === undefined ||
      (typeof e.duration_ms === "number" && Number.isFinite(e.duration_ms)))
  );
};

const normalizeReferrerHost = (raw: string): string => {
  let host = raw.trim().toLowerCase();
  if (!host) return "";
  try {
    const withScheme = /^[a-z][a-z0-9+.-]*:\/\//i.test(host) ? host : `https://${host}`;
    host = new URL(withScheme).hostname.toLowerCase();
  } catch {
    host = host.replace(/^[a-z][a-z0-9+.-]*:\/\//i, "").split(/[/?#:]/)[0]?.toLowerCase() ?? "";
  }
  host = host.replace(/\.+$/, "");
  if (!host || host === "mote.now" || host === "www.mote.now") return "";
  return host.slice(0, 128);
};

const parseWebEvent = (v: unknown): WebAnalyticsEvent | null => {
  if (!v || typeof v !== "object") return null;
  const e = v as Record<string, unknown>;

  if (!isStr(e.visit_id) || !VISIT_ID_RE.test(e.visit_id)) return null;
  if (!isStr(e.event) || !WEB_EVENTS.has(e.event as WebEventName)) return null;
  if (!isStr(e.path) || !WEB_PATHS.has(e.path as WebPath)) return null;
  if (!isStr(e.viewport) || !WEB_VIEWPORTS.has(e.viewport as WebViewport)) return null;
  if (!isStr(e.theme) || !WEB_THEMES.has(e.theme as WebTheme)) return null;
  if (!isStr(e.version) || e.version.length > 32) return null;

  const target = e.target === undefined ? "" : e.target;
  if (!isStr(target) || !SLUG_48_RE.test(target)) return null;

  const utmSource = e.utm_source === undefined ? "" : e.utm_source;
  if (!isStr(utmSource) || !SLUG_32_RE.test(utmSource)) return null;

  if (e.referrer_host !== undefined && !isStr(e.referrer_host)) return null;
  const referrerHost = e.referrer_host === undefined ? "" : normalizeReferrerHost(e.referrer_host);

  if (typeof e.seq !== "number" || !Number.isInteger(e.seq) || e.seq < 1 || e.seq > 10000) {
    return null;
  }
  if (typeof e.elapsed_s !== "number" || !Number.isFinite(e.elapsed_s) || e.elapsed_s < 0) {
    return null;
  }
  if (typeof e.screen_w !== "number" || !Number.isFinite(e.screen_w) || e.screen_w < 0) {
    return null;
  }

  return {
    visit_id: e.visit_id,
    event: e.event as WebEventName,
    path: e.path as WebPath,
    target,
    referrer_host: referrerHost,
    viewport: e.viewport as WebViewport,
    theme: e.theme as WebTheme,
    utm_source: utmSource,
    version: e.version,
    seq: e.seq,
    elapsed_s: Math.min(86400, e.elapsed_s),
    screen_w: Math.min(10000, e.screen_w),
  };
};

const readJsonBody = async (
  request: Request,
  maxBytes: number,
  allowedTypes: ReadonlyArray<string>,
  headers: Record<string, string> = {},
): Promise<{ data: unknown } | { response: Response }> => {
  const type = (request.headers.get("content-type") ?? "")
    .split(";")[0]?.trim().toLowerCase();
  if (!allowedTypes.includes(type)) {
    return { response: new Response("Unsupported Media Type", { status: 415, headers }) };
  }
  const declared = Number(request.headers.get("content-length") ?? "");
  if (Number.isFinite(declared) && declared > maxBytes) {
    return { response: new Response("Payload Too Large", { status: 413, headers }) };
  }
  const body = await request.arrayBuffer();
  if (body.byteLength > maxBytes) {
    return { response: new Response("Payload Too Large", { status: 413, headers }) };
  }
  try {
    return { data: JSON.parse(new TextDecoder().decode(body)) };
  } catch {
    return { response: new Response("Bad Request", { status: 400, headers }) };
  }
};

export default {
  async fetch(request: Request, env: Env): Promise<Response> {
    const { pathname } = new URL(request.url);
    if (pathname === "/health" && request.method === "GET") {
      return Response.json({ ok: true, service: "mote-telemetry" });
    }

    if (pathname === "/v1/web") {
      if (request.method === "OPTIONS") {
        return new Response(null, { status: 204, headers: WEB_CORS_HEADERS });
      }
      if (request.method !== "POST") {
        return new Response("Not Found", { status: 404 });
      }
      const parsed = await readJsonBody(
        request,
        MAX_WEB_BODY_BYTES,
        ["application/json", "text/plain"],
        WEB_CORS_HEADERS,
      );
      if ("response" in parsed) return parsed.response;

      const event = parseWebEvent(parsed.data);
      if (!event) {
        return new Response("Bad Request", { status: 400, headers: WEB_CORS_HEADERS });
      }

      const country = (request as Request & { cf?: { country?: string } }).cf?.country ?? "";
      env.WEB_ANALYTICS.writeDataPoint({
        indexes: [event.visit_id],
        blobs: [
          event.event,
          event.path,
          event.target,
          event.referrer_host,
          country,
          event.viewport,
          event.theme,
          event.utm_source,
          event.version,
        ],
        doubles: [
          event.event === "pageview" ? 1 : 0,
          event.viewport === "mobile" ? 1 : 0,
          event.screen_w,
          event.seq,
          event.elapsed_s,
        ],
      });
      return new Response(null, { status: 204, headers: WEB_CORS_HEADERS });
    }

    if (pathname !== "/v1/events" || request.method !== "POST") {
      return new Response("Not Found", { status: 404 });
    }

    const parsed = await readJsonBody(request, MAX_BODY_BYTES, ["application/json"]);
    if ("response" in parsed) return parsed.response;

    const data = parsed.data;
    if (!isValidEvent(data)) return new Response("Bad Request", { status: 400 });

    env.TELEMETRY.writeDataPoint({
      indexes: [data.install_id.slice(0, 64)],
      blobs: [
        data.event, data.cmd ?? "", data.platform ?? "", data.os,
        data.arch, data.version, data.error_kind ?? "",
        (data.stack ?? "").slice(0, 2048),
      ],
      doubles: [data.ok ? 1 : 0, data.ci ? 1 : 0, data.duration_ms || 0],
    });
    return new Response(null, { status: 204 });
  },
};
