import { describe, expect, it } from "vitest";

import { type Env, SERVICE_VERSION } from "@/env";
import { createApp } from "@/index";
import {
  makeReplayServiceTestLayer,
  makeReplayTestStore,
} from "@/services/replays";

const VIDEO_BYTES = new Uint8Array(
  Array.from({ length: 1024 }, (_, index) => index % 256),
);
const THUMB_BYTES = new Uint8Array([0xff, 0xd8, 0xff, 0xe0, 1, 2, 3, 4]);
const ARTIFACT_PNG = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 1, 2, 3, 4]);
const ARTIFACT_WEBP = new Uint8Array([0x52, 0x49, 0x46, 0x46, 5, 6, 7, 8]);
const MARKERS = [
  { t: 1.5, type: "tap", label: "Login" },
  { t: 3.0, type: "wait" },
];

const AUTH_TOKEN = "test-secret-token";

const testEnv = {
  MOTE_CLOUD_TOKEN: AUTH_TOKEN,
  PUBLIC_BASE_URL: "https://mote.test",
  CORS_ORIGINS: "http://localhost:3333",
} as unknown as Env;

type TestArtifact = {
  filename: string;
  bytes?: Uint8Array;
  type?: string;
  field?: "artifact" | "artifacts";
};

const makeHarness = () => {
  const store = makeReplayTestStore();
  const layer = makeReplayServiceTestLayer(store);
  const app = createApp({ serviceLayer: () => layer });
  return { app, store };
};

const authHeaders = { Authorization: `Bearer ${AUTH_TOKEN}` };
const wrongAuthHeaders = { Authorization: "Bearer wrong-token" };

const makeBlob = (bytes: Uint8Array, type: string) =>
  new Blob([bytes as unknown as ArrayBuffer], { type });

const buildUpload = (
  options: {
    visibility?: string;
    name?: string;
    metadata?: Record<string, unknown>;
    withThumb?: boolean;
    video?: Uint8Array;
    markers?: unknown;
    artifacts?: TestArtifact[];
  } = {},
) => {
  const form = new FormData();
  const video = options.video ?? VIDEO_BYTES;
  form.append("video", makeBlob(video, "video/mp4"), "video.mp4");

  form.append(
    "metadata",
    JSON.stringify({
      name: options.name ?? "Login flow",
      platform: "ios",
      device: "iPhone 16 Pro",
      agent: "Polish",
      durationSec: 12.5,
      markerCount: MARKERS.length,
      sessionId: "session-123",
      visibility: options.visibility ?? "unlisted",
      ...options.metadata,
    }),
  );
  form.append("markers", JSON.stringify(options.markers ?? MARKERS));

  if (options.withThumb ?? true) {
    form.append("thumb", makeBlob(THUMB_BYTES, "image/jpeg"), "thumb.jpg");
  }

  for (const artifact of options.artifacts ?? []) {
    form.append(
      artifact.field ?? "artifact",
      makeBlob(artifact.bytes ?? ARTIFACT_PNG, artifact.type ?? "image/png"),
      artifact.filename,
    );
  }

  return form;
};

const request = (
  app: ReturnType<typeof makeHarness>["app"],
  path: string,
  init?: RequestInit,
  env: Env = testEnv,
) => app.request(path, init, env);

const uploadReplay = async (
  app: ReturnType<typeof makeHarness>["app"],
  options: Parameters<typeof buildUpload>[0] = {},
) => {
  const response = await request(app, "/api/replays", {
    method: "POST",
    headers: authHeaders,
    body: buildUpload(options) as unknown as BodyInit,
  });
  expect(response.status).toBe(201);
  return (await response.json()) as {
    id: string;
    shareUrl: string;
    expiresAt: string;
  };
};

describe("@mote/cloud", () => {
  it("serves health", async () => {
    const { app } = makeHarness();
    const response = await request(app, "/health");
    expect(response.status).toBe(200);
    expect(await response.json()).toEqual({
      ok: true,
      service: "mote-cloud",
      version: SERVICE_VERSION,
    });
  });

  describe("POST /api/replays", () => {
    it("requires a valid MOTE_CLOUD_TOKEN bearer token", async () => {
      const { app } = makeHarness();
      let response = await request(app, "/api/replays", {
        method: "POST",
        body: buildUpload() as unknown as BodyInit,
      });
      expect(response.status).toBe(401);

      response = await request(app, "/api/replays", {
        method: "POST",
        headers: wrongAuthHeaders,
        body: buildUpload() as unknown as BodyInit,
      });
      expect(response.status).toBe(401);
    });

    it("uploads video, markers and thumb to the store", async () => {
      const { app, store } = makeHarness();
      const uploaded = await uploadReplay(app);

      expect(uploaded.id).toBeTruthy();
      expect(uploaded.shareUrl).toBe(
        `https://mote.test/r/localhost/${uploaded.id}`,
      );
      expect(Number.isNaN(Date.parse(uploaded.expiresAt))).toBe(false);

      const record = store.records.get(uploaded.id);
      expect(record).toBeDefined();
      expect(record?.videoSize).toBe(VIDEO_BYTES.byteLength);
      expect(record?.thumbSize).toBe(THUMB_BYTES.byteLength);

      expect(
        store.objects.get(`replays/${uploaded.id}/video.mp4`)?.data,
      ).toEqual(VIDEO_BYTES);
      expect(
        store.objects.get(`replays/${uploaded.id}/markers.json`),
      ).toBeDefined();
      expect(
        store.objects.get(`replays/${uploaded.id}/thumb.jpg`)?.data,
      ).toEqual(THUMB_BYTES);
    });

    it("rejects missing video, bad metadata and unsupported thumb types", async () => {
      const { app } = makeHarness();

      const noVideo = new FormData();
      noVideo.append(
        "metadata",
        JSON.stringify({ name: "x", platform: "ios", durationSec: 1 }),
      );
      let response = await request(app, "/api/replays", {
        method: "POST",
        headers: authHeaders,
        body: noVideo as unknown as BodyInit,
      });
      expect(response.status).toBe(400);

      response = await request(app, "/api/replays", {
        method: "POST",
        headers: authHeaders,
        body: buildUpload({
          metadata: { visibility: "world" },
        }) as unknown as BodyInit,
      });
      expect(response.status).toBe(400);

      response = await request(app, "/api/replays", {
        method: "POST",
        headers: authHeaders,
        body: buildUpload({
          metadata: { durationSec: "slow" },
        }) as unknown as BodyInit,
      });
      expect(response.status).toBe(400);

      const badThumb = buildUpload();
      badThumb.set(
        "thumb",
        makeBlob(new Uint8Array([1, 2, 3]), "image/gif"),
        "thumb.gif",
      );
      response = await request(app, "/api/replays", {
        method: "POST",
        headers: authHeaders,
        body: badThumb as unknown as BodyInit,
      });
      expect(response.status).toBe(400);

      response = await request(app, "/api/replays", {
        method: "POST",
        headers: authHeaders,
        body: buildUpload({
          markers: { not: "an array" },
        }) as unknown as BodyInit,
      });
      expect(response.status).toBe(400);
    });
  });

  describe("GET /api/replays", () => {
    it("lists all uploaded replays for an authorized caller", async () => {
      const { app } = makeHarness();
      await uploadReplay(app, { name: "First" });
      await uploadReplay(app, { name: "Second" });

      const response = await request(app, "/api/replays", {
        headers: authHeaders,
      });
      expect(response.status).toBe(200);
      const body = (await response.json()) as {
        replays: Array<{ name: string; ownerId?: string }>;
      };
      expect(body.replays).toHaveLength(2);
      expect(body.replays.map((replay) => replay.name).sort()).toEqual([
        "First",
        "Second",
      ]);
      expect(body.replays[0]?.ownerId).toBeUndefined();

      expect((await request(app, "/api/replays")).status).toBe(401);
      expect(
        (
          await request(app, "/api/replays", {
            headers: wrongAuthHeaders,
          })
        ).status,
      ).toBe(401);
    });
  });

  describe("GET /api/replays/:id", () => {
    it("returns public details for unlisted and public replays", async () => {
      const { app } = makeHarness();
      for (const visibility of ["unlisted", "public"] as const) {
        const uploaded = await uploadReplay(app, { visibility });
        const response = await request(app, `/api/replays/${uploaded.id}`);
        expect(response.status).toBe(200);
        const body = (await response.json()) as {
          recording: Record<string, unknown>;
          markers: unknown[];
          videoUrl: string;
          thumbnailUrl: string;
          artifacts: unknown[];
        };
        expect(body.recording).toMatchObject({
          id: uploaded.id,
          name: "Login flow",
          platform: "ios",
          device: "iPhone 16 Pro",
          agent: "Polish",
          durationSec: 12.5,
          markerCount: MARKERS.length,
          sessionId: "session-123",
          visibility,
        });
        expect(body.markers).toEqual(MARKERS);
        expect(body.videoUrl).toBe(`/api/replays/${uploaded.id}/video`);
        expect(body.thumbnailUrl).toBe(`/api/replays/${uploaded.id}/thumb`);
        expect(body.artifacts).toEqual([]);
      }
    });

    it("returns 404 for unknown replays", async () => {
      const { app } = makeHarness();
      const response = await request(app, "/api/replays/missing");
      expect(response.status).toBe(404);
    });

    it("requires the token for private replays", async () => {
      const { app } = makeHarness();
      const uploaded = await uploadReplay(app, { visibility: "private" });

      expect((await request(app, `/api/replays/${uploaded.id}`)).status).toBe(
        401,
      );
      expect(
        (
          await request(app, `/api/replays/${uploaded.id}`, {
            headers: wrongAuthHeaders,
          })
        ).status,
      ).toBe(401);
      expect(
        (await request(app, `/api/replays/${uploaded.id}/video`)).status,
      ).toBe(401);
      expect(
        (await request(app, `/api/replays/${uploaded.id}/thumb`)).status,
      ).toBe(401);

      const authorized = await request(app, `/api/replays/${uploaded.id}`, {
        headers: authHeaders,
      });
      expect(authorized.status).toBe(200);
    });
  });

  describe("GET /api/replays/:id/video", () => {
    it("serves uploaded quality variants and 404s missing ones", async () => {
      const { app } = makeHarness();
      const form = buildUpload();
      const variant = new Uint8Array([7, 7, 7]);
      form.append("video_720p", makeBlob(variant, "video/mp4"), "video-720p.mp4");
      const created = await request(app, "/api/replays", {
        method: "POST",
        headers: authHeaders,
        body: form as unknown as BodyInit,
      });
      const { id } = (await created.json()) as { id: string };

      const detail = (await (await request(app, `/api/replays/${id}`)).json()) as {
        qualities: string[];
      };
      expect(detail.qualities).toEqual(["720p"]);

      const v720 = await request(app, `/api/replays/${id}/video?res=720p`);
      expect(new Uint8Array(await v720.arrayBuffer())).toEqual(variant);
      const v540 = await request(app, `/api/replays/${id}/video?res=540p`);
      expect(v540.status).toBe(404);
    });

    it("streams the full video with immutable caching", async () => {
      const { app } = makeHarness();
      const uploaded = await uploadReplay(app);

      const response = await request(app, `/api/replays/${uploaded.id}/video`);
      expect(response.status).toBe(200);
      expect(response.headers.get("content-type")).toBe("video/mp4");
      expect(response.headers.get("accept-ranges")).toBe("bytes");
      expect(response.headers.get("cache-control")).toBe(
        "public, max-age=31536000, immutable",
      );
      expect(response.headers.get("content-length")).toBe(
        String(VIDEO_BYTES.byteLength),
      );
      expect(new Uint8Array(await response.arrayBuffer())).toEqual(VIDEO_BYTES);
    });

    it("supports byte ranges with 206 Partial Content", async () => {
      const { app } = makeHarness();
      const uploaded = await uploadReplay(app);
      const url = `/api/replays/${uploaded.id}/video`;

      let response = await request(app, url, {
        headers: { Range: "bytes=0-99" },
      });
      expect(response.status).toBe(206);
      expect(response.headers.get("accept-ranges")).toBe("bytes");
      expect(response.headers.get("content-range")).toBe(
        `bytes 0-99/${VIDEO_BYTES.byteLength}`,
      );
      expect(response.headers.get("content-length")).toBe("100");
      expect(response.headers.get("cache-control")).toBe(
        "public, max-age=31536000, immutable",
      );
      expect(new Uint8Array(await response.arrayBuffer())).toEqual(
        VIDEO_BYTES.slice(0, 100),
      );

      response = await request(app, url, {
        headers: { Range: "bytes=100-" },
      });
      expect(response.status).toBe(206);
      expect(response.headers.get("content-range")).toBe(
        `bytes 100-1023/${VIDEO_BYTES.byteLength}`,
      );
      expect(new Uint8Array(await response.arrayBuffer())).toEqual(
        VIDEO_BYTES.slice(100),
      );

      response = await request(app, url, {
        headers: { Range: "bytes=-64" },
      });
      expect(response.status).toBe(206);
      expect(response.headers.get("content-range")).toBe(
        `bytes 960-1023/${VIDEO_BYTES.byteLength}`,
      );
      expect(new Uint8Array(await response.arrayBuffer())).toEqual(
        VIDEO_BYTES.slice(-64),
      );

      response = await request(app, url, {
        headers: { Range: "bytes=5000-" },
      });
      expect(response.status).toBe(416);
      expect(response.headers.get("content-range")).toBe(
        `bytes */${VIDEO_BYTES.byteLength}`,
      );
    });

    it("returns 404 when the video object is missing", async () => {
      const { app, store } = makeHarness();
      const uploaded = await uploadReplay(app);
      store.objects.delete(`replays/${uploaded.id}/video.mp4`);

      const response = await request(app, `/api/replays/${uploaded.id}/video`);
      expect(response.status).toBe(404);
    });
  });

  describe("GET /api/replays/:id/thumb", () => {
    it("streams the thumbnail with immutable caching", async () => {
      const { app } = makeHarness();
      const uploaded = await uploadReplay(app);

      const response = await request(app, `/api/replays/${uploaded.id}/thumb`);
      expect(response.status).toBe(200);
      expect(response.headers.get("content-type")).toBe("image/jpeg");
      expect(response.headers.get("cache-control")).toBe(
        "public, max-age=31536000, immutable",
      );
      expect(new Uint8Array(await response.arrayBuffer())).toEqual(THUMB_BYTES);
    });

    it("returns 404 when no thumbnail was uploaded", async () => {
      const { app } = makeHarness();
      const uploaded = await uploadReplay(app, { withThumb: false });

      const response = await request(app, `/api/replays/${uploaded.id}/thumb`);
      expect(response.status).toBe(404);
    });
  });

  describe("DELETE /api/replays/:id", () => {
    it("requires the token and removes the row and all objects", async () => {
      const { app, store } = makeHarness();
      const uploaded = await uploadReplay(app);

      let response = await request(app, `/api/replays/${uploaded.id}`, {
        method: "DELETE",
      });
      expect(response.status).toBe(401);

      response = await request(app, `/api/replays/${uploaded.id}`, {
        method: "DELETE",
        headers: wrongAuthHeaders,
      });
      expect(response.status).toBe(401);

      response = await request(app, `/api/replays/${uploaded.id}`, {
        method: "DELETE",
        headers: authHeaders,
      });
      expect(response.status).toBe(200);
      expect(await response.json()).toEqual({ id: uploaded.id, deleted: true });

      expect(store.records.has(uploaded.id)).toBe(false);
      expect(store.objects.size).toBe(0);

      response = await request(app, `/api/replays/${uploaded.id}`);
      expect(response.status).toBe(404);
    });

    it("returns 404 for unknown replay ids", async () => {
      const { app } = makeHarness();
      const response = await request(app, "/api/replays/does-not-exist", {
        method: "DELETE",
        headers: authHeaders,
      });
      expect(response.status).toBe(404);
    });
  });

  describe("artifacts", () => {
    it("uploads screenshot artifacts and exposes them in replay details", async () => {
      const { app, store } = makeHarness();
      const uploaded = await uploadReplay(app, {
        artifacts: [
          {
            filename: "../shots/Home Screen.png",
            bytes: ARTIFACT_PNG,
            type: "image/png",
            field: "artifact",
          },
          {
            filename: "checkout.webp",
            bytes: ARTIFACT_WEBP,
            type: "image/webp",
            field: "artifacts",
          },
        ],
      });

      expect(store.records.get(uploaded.id)?.artifactFilenames).toEqual([
        "Home_Screen.png",
        "checkout.webp",
      ]);
      expect(
        store.objects.get(
          `replays/${uploaded.id}/artifacts/checkout.webp`,
        )?.contentType,
      ).toBe("image/webp");

      const details = await request(app, `/api/replays/${uploaded.id}`);
      expect(details.status).toBe(200);
      const body = (await details.json()) as {
        artifacts: Array<{ filename: string; url: string }>;
      };
      expect(body.artifacts).toEqual([
        {
          filename: "Home_Screen.png",
          url: `/api/replays/${uploaded.id}/artifacts/Home_Screen.png`,
        },
        {
          filename: "checkout.webp",
          url: `/api/replays/${uploaded.id}/artifacts/checkout.webp`,
        },
      ]);

      const artifactResponse = await request(
        app,
        `/api/replays/${uploaded.id}/artifacts/Home_Screen.png`,
      );
      expect(artifactResponse.status).toBe(200);
      expect(artifactResponse.headers.get("content-type")).toBe("image/png");
      expect(artifactResponse.headers.get("cache-control")).toBe(
        "public, max-age=31536000, immutable",
      );
      expect(new Uint8Array(await artifactResponse.arrayBuffer())).toEqual(
        ARTIFACT_PNG,
      );
    });

    it("requires the token for private artifacts and sets private caching", async () => {
      const { app } = makeHarness();
      const uploaded = await uploadReplay(app, {
        visibility: "private",
        artifacts: [
          {
            filename: "shot.jpg",
            bytes: ARTIFACT_PNG,
            type: "image/jpeg",
          },
        ],
      });
      const url = `/api/replays/${uploaded.id}/artifacts/shot.jpg`;

      expect((await request(app, url)).status).toBe(401);
      expect(
        (await request(app, url, { headers: wrongAuthHeaders })).status,
      ).toBe(401);

      const authorized = await request(app, url, {
        headers: authHeaders,
      });
      expect(authorized.status).toBe(200);
      expect(authorized.headers.get("content-type")).toBe("image/jpeg");
      expect(authorized.headers.get("cache-control")).toBe(
        "private, max-age=3600",
      );
    });

    it("returns 404 for missing and invalid artifact filenames", async () => {
      const { app, store } = makeHarness();
      const uploaded = await uploadReplay(app, {
        artifacts: [
          { filename: "shot.png", bytes: ARTIFACT_PNG, type: "image/png" },
        ],
      });
      const base = `/api/replays/${uploaded.id}/artifacts`;

      expect((await request(app, `${base}/missing.png`)).status).toBe(404);
      expect((await request(app, `${base}/..%2Fvideo.mp4`)).status).toBe(404);
      expect((await request(app, `${base}/..%5Cvideo.mp4`)).status).toBe(404);
      expect((await request(app, `${base}/bad%20name.png`)).status).toBe(404);

      store.objects.delete(`replays/${uploaded.id}/artifacts/shot.png`);
      expect((await request(app, `${base}/shot.png`)).status).toBe(404);
    });

    it("deletes all artifact objects when the replay is deleted", async () => {
      const { app, store } = makeHarness();
      const uploaded = await uploadReplay(app, {
        artifacts: [
          { filename: "a.png", bytes: ARTIFACT_PNG, type: "image/png" },
          { filename: "b.webp", bytes: ARTIFACT_WEBP, type: "image/webp" },
        ],
      });
      expect(
        store.objects.has(`replays/${uploaded.id}/artifacts/a.png`),
      ).toBe(true);
      expect(
        store.objects.has(`replays/${uploaded.id}/artifacts/b.webp`),
      ).toBe(true);

      const response = await request(app, `/api/replays/${uploaded.id}`, {
        method: "DELETE",
        headers: authHeaders,
      });
      expect(response.status).toBe(200);
      expect(store.objects.size).toBe(0);
      expect(
        (await request(app, `/api/replays/${uploaded.id}/artifacts/a.png`))
          .status,
      ).toBe(404);
    });

    it("rejects unsupported types, oversized files and too many artifacts", async () => {
      const { app } = makeHarness();
      const post = (form: FormData) =>
        request(app, "/api/replays", {
          method: "POST",
          headers: authHeaders,
          body: form as unknown as BodyInit,
        });

      let response = await post(
        buildUpload({
          artifacts: [
            { filename: "anim.gif", bytes: ARTIFACT_PNG, type: "image/gif" },
          ],
        }),
      );
      expect(response.status).toBe(400);

      response = await post(
        buildUpload({
          artifacts: [
            {
              filename: "huge.png",
              bytes: new Uint8Array(10 * 1024 * 1024 + 1),
              type: "image/png",
            },
          ],
        }),
      );
      expect(response.status).toBe(400);

      const tooMany = Array.from({ length: 51 }, (_, index) => ({
        filename: `shot-${index}.png`,
        bytes: ARTIFACT_PNG,
        type: "image/png",
      }));
      response = await post(buildUpload({ artifacts: tooMany }));
      expect(response.status).toBe(400);
    });
  });
});
