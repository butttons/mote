import { test } from "node:test";
import assert from "node:assert/strict";

import worker from "./index.ts";

const makeEnv = () => {
  const points = [];
  const webPoints = [];
  return {
    points,
    webPoints,
    env: {
      TELEMETRY: {
        writeDataPoint(point) {
          points.push(point);
        },
      },
      WEB_ANALYTICS: {
        writeDataPoint(point) {
          webPoints.push(point);
        },
      },
    },
  };
};

const postWeb = (body, headers = {}, cf = undefined) => {
  const req = new Request("https://t.mote.now/v1/web", {
    method: "POST",
    headers: { "content-type": "application/json", ...headers },
    body,
  });
  if (cf) {
    Object.defineProperty(req, "cf", { value: cf });
  }
  return req;
};

const validWebEvent = {
  visit_id: "visit_abc-123",
  event: "pageview",
  path: "/",
  target: "landing",
  referrer_host: "https://news.ycombinator.com/item?id=12345",
  viewport: "desktop",
  theme: "dark",
  utm_source: "hn",
  version: "0.3.0",
  seq: 1,
  elapsed_s: 0.4,
  screen_w: 1440,
};

const post = (body, headers = {}) =>
  new Request("https://t.mote.now/v1/events", {
    method: "POST",
    headers: { "content-type": "application/json", ...headers },
    body,
  });

test("GET /health returns ok", async () => {
  const { env } = makeEnv();
  const response = await worker.fetch(
    new Request("https://t.mote.now/health"),
    env,
  );
  assert.equal(response.status, 200);
  assert.deepEqual(await response.json(), {
    ok: true,
    service: "mote-telemetry",
  });
});

test("POST /v1/events validates and writes one data point", async () => {
  const { env, points } = makeEnv();
  const stack = "x".repeat(3000);
  const installId = "i".repeat(80);
  const response = await worker.fetch(
    post(
      JSON.stringify({
        install_id: installId,
        event: "crash",
        cmd: "lease",
        platform: "ios",
        os: "darwin",
        arch: "arm64",
        version: "0.3.0",
        ok: false,
        ci: true,
        duration_ms: 42.5,
        error_kind: "timeout",
        stack,
      }),
    ),
    env,
  );

  assert.equal(response.status, 204);
  assert.equal(points.length, 1);
  assert.deepEqual(points[0], {
    indexes: [installId.slice(0, 64)],
    blobs: [
      "crash",
      "lease",
      "ios",
      "darwin",
      "arm64",
      "0.3.0",
      "timeout",
      stack.slice(0, 2048),
    ],
    doubles: [0, 1, 42.5],
  });
});

test("POST /v1/events defaults optional fields", async () => {
  const { env, points } = makeEnv();
  const response = await worker.fetch(
    post(
      JSON.stringify({
        install_id: "abc",
        event: "cmd",
        os: "linux",
        arch: "x64",
        version: "0.3.0",
      }),
    ),
    env,
  );

  assert.equal(response.status, 204);
  assert.deepEqual(points[0], {
    indexes: ["abc"],
    blobs: ["cmd", "", "", "linux", "x64", "0.3.0", "", ""],
    doubles: [0, 0, 0],
  });
});

test("rejects bad content type, oversized bodies and invalid schemas", async () => {
  const { env, points } = makeEnv();

  let response = await worker.fetch(
    post("{}", { "content-type": "text/plain" }),
    env,
  );
  assert.equal(response.status, 415);

  const valid = {
    install_id: "abc",
    event: "cmd",
    os: "darwin",
    arch: "arm64",
    version: "0.3.0",
  };

  response = await worker.fetch(
    post(JSON.stringify({ ...valid, stack: "x".repeat(4096) })),
    env,
  );
  assert.equal(response.status, 413);

  response = await worker.fetch(post("{not json"), env);
  assert.equal(response.status, 400);

  response = await worker.fetch(post(JSON.stringify({ ...valid, event: "x" })), env);
  assert.equal(response.status, 400);

  response = await worker.fetch(
    post(JSON.stringify({ ...valid, install_id: "" })),
    env,
  );
  assert.equal(response.status, 400);

  response = await worker.fetch(
    post(JSON.stringify({ ...valid, duration_ms: "slow" })),
    env,
  );
  assert.equal(response.status, 400);

  assert.equal(points.length, 0);
  assert.equal(
    (await worker.fetch(new Request("https://t.mote.now/nope"), env))
      .status,
    404,
  );
});

test("OPTIONS /v1/web returns CORS headers for https://mote.now", async () => {
  const { env } = makeEnv();
  const response = await worker.fetch(
    new Request("https://t.mote.now/v1/web", { method: "OPTIONS" }),
    env,
  );
  assert.equal(response.status, 204);
  assert.equal(response.headers.get("access-control-allow-origin"), "https://mote.now");
  assert.equal(response.headers.get("access-control-allow-methods"), "POST, OPTIONS");
});

test("POST /v1/web accepts application/json and writes mote_web_analytics datapoint", async () => {
  const { env, webPoints } = makeEnv();
  const response = await worker.fetch(
    postWeb(JSON.stringify(validWebEvent), {}, { country: "US" }),
    env,
  );

  assert.equal(response.status, 204);
  assert.equal(response.headers.get("access-control-allow-origin"), "https://mote.now");
  assert.equal(webPoints.length, 1);
  assert.deepEqual(webPoints[0], {
    indexes: ["visit_abc-123"],
    blobs: [
      "pageview",
      "/",
      "landing",
      "news.ycombinator.com",
      "US",
      "desktop",
      "dark",
      "hn",
      "0.3.0",
    ],
    doubles: [1, 0, 1440, 1, 0.4],
  });
});

test("POST /v1/web accepts text/plain (sendBeacon) and strips self-referrer", async () => {
  const { env, webPoints } = makeEnv();
  const response = await worker.fetch(
    postWeb(
      JSON.stringify({
        ...validWebEvent,
        event: "copy_install",
        path: "/",
        target: "hero",
        referrer_host: "https://www.mote.now/privacy?foo=bar",
        viewport: "mobile",
        screen_w: 390,
        seq: 2,
        elapsed_s: 90000,
      }),
      { "content-type": "text/plain;charset=UTF-8" },
    ),
    env,
  );

  assert.equal(response.status, 204);
  assert.equal(webPoints.length, 1);
  assert.deepEqual(webPoints[0], {
    indexes: ["visit_abc-123"],
    blobs: ["copy_install", "/", "hero", "", "", "mobile", "dark", "hn", "0.3.0"],
    doubles: [0, 1, 390, 2, 86400],
  });

  // Also strips bare mote.now self-referrer
  const res2 = await worker.fetch(
    postWeb(
      JSON.stringify({
        ...validWebEvent,
        event: "session_opened",
        path: "/app",
        target: "ios",
        referrer_host: "mote.now",
      }),
    ),
    env,
  );
  assert.equal(res2.status, 204);
  assert.equal(webPoints[1].blobs[3], "");
});

test("POST /v1/web rejects invalid events, paths, content types, and oversized bodies", async () => {
  const { env, webPoints } = makeEnv();

  let res = await worker.fetch(
    postWeb(JSON.stringify(validWebEvent), { "content-type": "text/html" }),
    env,
  );
  assert.equal(res.status, 415);

  res = await worker.fetch(
    postWeb(JSON.stringify({ ...validWebEvent, target: "a".repeat(2048) })),
    env,
  );
  assert.equal(res.status, 413);

  res = await worker.fetch(
    postWeb(JSON.stringify({ ...validWebEvent, event: "unknown_event" })),
    env,
  );
  assert.equal(res.status, 400);

  res = await worker.fetch(
    postWeb(JSON.stringify({ ...validWebEvent, path: "/secret/path" })),
    env,
  );
  assert.equal(res.status, 400);

  res = await worker.fetch(
    postWeb(JSON.stringify({ ...validWebEvent, visit_id: "bad id!" })),
    env,
  );
  assert.equal(res.status, 400);

  res = await worker.fetch(
    postWeb(JSON.stringify({ ...validWebEvent, seq: 0 })),
    env,
  );
  assert.equal(res.status, 400);

  res = await worker.fetch(
    postWeb(JSON.stringify({ ...validWebEvent, viewport: "tv" })),
    env,
  );
  assert.equal(res.status, 400);

  assert.equal(webPoints.length, 0);
});
