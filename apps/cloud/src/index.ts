import { Hono } from "hono";
import type { Context } from "hono";

import {
  DEFAULT_CORS_ORIGINS,
  type Env,
  SERVICE_NAME,
  SERVICE_VERSION,
} from "@/env";
import {
  type AppBindings,
  type ReplayRoutesDeps,
  registerReplayRoutes,
} from "@/routes/replays";
import { ReplayServiceLive } from "@/services/replays";

export type AppDependencies = ReplayRoutesDeps;

const cors = async (
  c: Context<AppBindings>,
  next: () => Promise<void>,
): Promise<Response | void> => {
  const origin = c.req.header("origin");
  const configured = c.env?.CORS_ORIGINS
    ? c.env.CORS_ORIGINS.split(",")
        .map((value) => value.trim())
        .filter(Boolean)
    : DEFAULT_CORS_ORIGINS;

  const allowed =
    origin !== undefined &&
    origin !== "" &&
    (configured.includes("*") || configured.includes(origin));
  const corsHeaders: Record<string, string> = allowed
    ? {
        "Access-Control-Allow-Origin": origin,
        Vary: "Origin",
        "Access-Control-Allow-Credentials": "true",
        "Access-Control-Allow-Headers": "Content-Type, Authorization",
        "Access-Control-Allow-Methods": "GET, POST, DELETE, OPTIONS",
        "Access-Control-Expose-Headers":
          "Content-Length, Content-Range, Accept-Ranges",
      }
    : {};

  if (c.req.method === "OPTIONS") {
    for (const [key, value] of Object.entries(corsHeaders)) c.header(key, value);
    return c.body(null, 204);
  }

  await next();

  // Routes often return raw `new Response(...)`, which drops headers set via
  // `c.header()`, so stamp CORS onto the final response instead.
  if (!allowed) return;
  try {
    for (const [key, value] of Object.entries(corsHeaders)) c.res.headers.set(key, value);
  } catch {
    const headers = new Headers(c.res.headers);
    for (const [key, value] of Object.entries(corsHeaders)) headers.set(key, value);
    c.res = new Response(c.res.body, { status: c.res.status, statusText: c.res.statusText, headers });
  }
};

export const createApp = (deps: AppDependencies) => {
  const app = new Hono<AppBindings>();

  app.use("*", cors);

  app.get("/health", () =>
    new Response(
      JSON.stringify({
        ok: true,
        service: SERVICE_NAME,
        version: SERVICE_VERSION,
      }),
      {
        status: 200,
        headers: { "content-type": "application/json; charset=utf-8" },
      },
    ),
  );

  registerReplayRoutes(app, deps);

  return app;
};

const productionApp = createApp({
  serviceLayer: (env) => ReplayServiceLive(env),
});

export default {
  fetch: productionApp.fetch,
} satisfies ExportedHandler<Env>;
