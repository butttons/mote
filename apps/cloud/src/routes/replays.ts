import { Cause, Effect, Exit, Option } from "effect";
import type { Context, Hono } from "hono";
import type { Layer } from "effect";

import { isAuthorized } from "@/auth";
import type { Env } from "@/env";
import {
  type AppError,
  errorMessage,
  errorStatus,
  NotFoundError,
  StorageError,
  UnauthorizedError,
  ValidationError,
} from "@/errors";
import {
  parseMarkers,
  parseMetadata,
  type ReplayVisibility,
} from "@/schema";
import {
  type ArtifactUpload,
  MAX_ARTIFACT_BYTES,
  MAX_ARTIFACTS,
  type RangeRequest,
  ReplayService,
  type ReplayRecord,
  sanitizeArtifactFilename,
  type ThumbUpload,
  isValidArtifactFilename,
  type VideoFetchResult,
  type VideoVariantUpload,
  REPLAY_VIDEO_QUALITIES,
  isReplayVideoQuality,
} from "@/services/replays";

export type AppBindings = {
  Bindings: Env;
};

export type ReplayRoutesDeps = {
  serviceLayer: (env: Env) => Layer.Layer<ReplayService>;
};

export const toRecordingDto = (record: ReplayRecord) => ({
  id: record.id,
  name: record.name,
  platform: record.platform,
  device: record.device,
  agent: record.agent,
  durationSec: record.durationSec,
  markerCount: record.markerCount,
  sessionId: record.sessionId,
  visibility: record.visibility,
  videoSize: record.videoSize,
  thumbSize: record.thumbSize,
  createdAt: new Date(record.createdAt).toISOString(),
  expiresAt: new Date(record.expiresAt).toISOString(),
});

const json = (
  body: unknown,
  status: number,
  headers?: Record<string, string>,
): Response =>
  new Response(JSON.stringify(body), {
    status,
    headers: {
      "content-type": "application/json; charset=utf-8",
      ...headers,
    },
  });

const errorResponse = (error: AppError): Response =>
  json(
    {
      error: errorMessage(error),
      code: error._tag,
      ...(error._tag === "StorageError" ? { operation: error.operation } : {}),
    },
    errorStatus(error),
  );

const runEffect = async <A>(
  c: Context<AppBindings>,
  deps: ReplayRoutesDeps,
  effect: Effect.Effect<A, AppError, ReplayService>,
  onSuccess: (value: A) => Response,
): Promise<Response> => {
  const exit = await Effect.runPromiseExit(
    effect.pipe(Effect.provide(deps.serviceLayer(c.env))),
  );
  if (Exit.isSuccess(exit)) return onSuccess(exit.value);

  const failure = Cause.failureOption(exit.cause);
  if (Option.isSome(failure)) return errorResponse(failure.value);

  console.error("Unhandled replay route defect:", Cause.pretty(exit.cause));
  return json(
    { error: "Internal Server Error", code: "InternalError" },
    500,
  );
};

const requireToken = async (
  c: Context<AppBindings>,
): Promise<true | Response> => {
  if (!(await isAuthorized(c.req.raw, c.env))) {
    return errorResponse(
      new UnauthorizedError({
        message: "A valid MOTE_CLOUD_TOKEN bearer token is required",
      }),
    );
  }
  return true;
};

const assertVisible = (
  record: ReplayRecord,
  authorized: boolean,
): Effect.Effect<void, UnauthorizedError> => {
  if (record.visibility === "private" && !authorized) {
    return Effect.fail(
      new UnauthorizedError({
        message:
          "A valid MOTE_CLOUD_TOKEN bearer token is required to view a private replay",
      }),
    );
  }
  return Effect.void;
};

const findReplay = (id: string) =>
  Effect.gen(function* () {
    const replay = yield* ReplayService;
    const record = yield* replay.findById(id);
    if (!record) {
      return yield* Effect.fail(new NotFoundError({ resource: "Replay", id }));
    }
    return record;
  });

const asBlob = (value: unknown): Blob | null => {
  if (value !== null && typeof value === "object" && "arrayBuffer" in value) {
    return value as Blob;
  }
  return null;
};

const readBytes = (
  blob: Blob,
  field: string,
): Effect.Effect<Uint8Array, ValidationError> =>
  Effect.tryPromise({
    try: async () => new Uint8Array(await blob.arrayBuffer()),
    catch: (cause) =>
      new ValidationError({
        message: `Failed to read ${field} upload`,
        cause,
      }),
  });

const normalizeThumbContentType = (
  type: string,
): string | null => {
  if (!type) return "image/jpeg";
  if (type === "image/jpeg" || type === "image/jpg") return "image/jpeg";
  if (type === "image/png") return "image/png";
  return null;
};

const normalizeArtifactContentType = (
  type: string,
  filename: string,
): string | null => {
  const lower = type.toLowerCase();
  if (lower === "image/png") return "image/png";
  if (lower === "image/jpeg" || lower === "image/jpg") return "image/jpeg";
  if (lower === "image/webp") return "image/webp";
  if (lower) return null;
  const extension = filename.toLowerCase().split(".").pop();
  if (extension === "png") return "image/png";
  if (extension === "jpg" || extension === "jpeg") return "image/jpeg";
  if (extension === "webp") return "image/webp";
  return null;
};

export const parseRangeHeader = (
  header: string | null | undefined,
): RangeRequest | null => {
  if (!header) return null;
  const trimmed = header.trim();
  if (!trimmed.toLowerCase().startsWith("bytes=")) return null;

  const spec = trimmed.slice("bytes=".length).trim();
  if (spec.includes(",")) return null;

  const match = /^(\d*)-(\d*)$/.exec(spec);
  if (!match) return null;

  const startRaw = match[1] ?? "";
  const endRaw = match[2] ?? "";
  if (startRaw === "" && endRaw === "") return null;

  if (startRaw === "") {
    const suffix = Number(endRaw);
    return Number.isFinite(suffix) ? { type: "suffix", suffix } : null;
  }

  const start = Number(startRaw);
  if (!Number.isFinite(start)) return null;
  if (endRaw === "") return { type: "range", start };

  const end = Number(endRaw);
  if (!Number.isFinite(end) || end < start) return null;
  return { type: "range", start, end };
};

const buildVideoResponse = (result: VideoFetchResult): Response => {
  if (result.kind === "range_not_satisfiable") {
    return new Response(null, {
      status: 416,
      headers: {
        "Accept-Ranges": "bytes",
        "Content-Range": `bytes */${result.totalSize}`,
      },
    });
  }

  const { object } = result;
  const headers: Record<string, string> = {
    "Content-Type": object.contentType,
    "Content-Length": String(object.contentLength),
    "Accept-Ranges": "bytes",
    "Cache-Control": "public, max-age=31536000, immutable",
  };

  if (object.range) {
    headers["Content-Range"] =
      `bytes ${object.range.start}-${object.range.end}/${object.totalSize}`;
    return new Response(object.body as BodyInit, { status: 206, headers });
  }

  return new Response(object.body as BodyInit, { status: 200, headers });
};

export const registerReplayRoutes = (
  app: Hono<AppBindings>,
  deps: ReplayRoutesDeps,
): void => {
  app.get("/api/replays", async (c) => {
    const authorized = await requireToken(c);
    if (authorized instanceof Response) return authorized;

    return runEffect(
      c,
      deps,
      Effect.gen(function* () {
        const replay = yield* ReplayService;
        return yield* replay.list();
      }),
      (records) => json({ replays: records.map(toRecordingDto) }, 200),
    );
  });

  app.post("/api/replays", async (c) => {
    const authorized = await requireToken(c);
    if (authorized instanceof Response) return authorized;

    let form: FormData;
    try {
      form = await c.req.formData();
    } catch (cause) {
      return errorResponse(
        new ValidationError({
          message: "Expected a multipart/form-data body",
          cause,
        }),
      );
    }

    const videoEntry = form.get("video");
    const videoBlob = asBlob(videoEntry);
    if (!videoBlob) {
      return errorResponse(
        new ValidationError({ message: "video file is required" }),
      );
    }
    if (videoBlob.type && videoBlob.type !== "video/mp4") {
      return errorResponse(
        new ValidationError({ message: "video must be an MP4 file" }),
      );
    }

    const metadataEntry = form.get("metadata");
    const markersEntry = form.get("markers");
    const thumbEntry = form.get("thumb");
    const variantEntries = REPLAY_VIDEO_QUALITIES.map(
      (quality) => [quality, asBlob(form.get(`video_${quality}`))] as const,
    );
    const artifactEntries = [
      ...form.getAll("artifact"),
      ...form.getAll("artifacts"),
    ];

    const program = Effect.gen(function* () {
      const replay = yield* ReplayService;

      if (typeof metadataEntry !== "string") {
        return yield* Effect.fail(
          new ValidationError({ message: "metadata field is required" }),
        );
      }
      const metadata = yield* parseMetadata(metadataEntry);

      let markersRaw = "[]";
      if (markersEntry !== null) {
        if (typeof markersEntry !== "string") {
          return yield* Effect.fail(
            new ValidationError({
              message: "markers must be a JSON string",
            }),
          );
        }
        yield* parseMarkers(markersEntry);
        markersRaw = markersEntry;
      }

      const video = yield* readBytes(videoBlob, "video");

      const variants: VideoVariantUpload[] = [];
      for (const [quality, blob] of variantEntries) {
        if (!blob) continue;
        if (blob.type && blob.type !== "video/mp4") {
          return yield* Effect.fail(
            new ValidationError({ message: `video_${quality} must be an MP4 file` }),
          );
        }
        variants.push({ quality, data: yield* readBytes(blob, `video_${quality}`) });
      }

      let thumb: ThumbUpload | undefined;
      if (thumbEntry !== null) {
        const thumbBlob = asBlob(thumbEntry);
        if (!thumbBlob) {
          return yield* Effect.fail(
            new ValidationError({ message: "thumb must be an image file" }),
          );
        }
        const contentType = normalizeThumbContentType(thumbBlob.type);
        if (!contentType) {
          return yield* Effect.fail(
            new ValidationError({
              message: "thumb must be a JPEG or PNG image",
            }),
          );
        }
        const data = yield* readBytes(thumbBlob, "thumb");
        thumb = { data, contentType };
      }

      if (artifactEntries.length > MAX_ARTIFACTS) {
        return yield* Effect.fail(
          new ValidationError({
            message: `A replay can include at most ${MAX_ARTIFACTS} artifacts`,
          }),
        );
      }

      const artifacts: ArtifactUpload[] = [];
      const seenFilenames = new Set<string>();
      for (const entry of artifactEntries) {
        const artifactBlob = asBlob(entry);
        if (!artifactBlob) {
          return yield* Effect.fail(
            new ValidationError({
              message: "artifact must be an image file",
            }),
          );
        }
        const rawName =
          typeof (artifactBlob as unknown as { name?: unknown }).name ===
          "string"
            ? (artifactBlob as unknown as { name: string }).name
            : "";
        const filename = sanitizeArtifactFilename(rawName);
        if (!filename) {
          return yield* Effect.fail(
            new ValidationError({
              message: "artifact filename is invalid",
            }),
          );
        }
        if (seenFilenames.has(filename)) {
          return yield* Effect.fail(
            new ValidationError({
              message: `Duplicate artifact filename: ${filename}`,
            }),
          );
        }
        const contentType = normalizeArtifactContentType(
          artifactBlob.type,
          filename,
        );
        if (!contentType) {
          return yield* Effect.fail(
            new ValidationError({
              message: `Unsupported artifact type for ${filename}; expected PNG, JPEG or WebP`,
            }),
          );
        }
        if (artifactBlob.size > MAX_ARTIFACT_BYTES) {
          return yield* Effect.fail(
            new ValidationError({
              message: `Artifact ${filename} exceeds the 10 MB limit`,
            }),
          );
        }
        const data = yield* readBytes(artifactBlob, `artifact ${filename}`);
        seenFilenames.add(filename);
        artifacts.push({ filename, data, contentType });
      }

      return yield* replay.create({
        metadata,
        video,
        markers: markersRaw,
        thumb,
        artifacts,
        variants,
      });
    });

    return runEffect(c, deps, program, (record) => {
      const baseUrl = (
        c.env?.PUBLIC_BASE_URL ?? new URL(c.req.url).origin
      ).replace(/\/$/, "");
      return json(
        {
          id: record.id,
          // `/r/<this cloud's host>/<id>`: the viewer fetches the replay from that host, so any self-hosted cloud works.
          shareUrl: `${baseUrl}/r/${new URL(c.req.url).host}/${record.id}`,
          expiresAt: new Date(record.expiresAt).toISOString(),
        },
        201,
      );
    });
  });

  app.get("/api/replays/:id", async (c) => {
    const id = c.req.param("id");
    const authorized = await isAuthorized(c.req.raw, c.env);

    return runEffect(
      c,
      deps,
      Effect.gen(function* () {
        const replay = yield* ReplayService;
        const record = yield* findReplay(id);
        yield* assertVisible(record, authorized);

        const markersRaw = yield* replay.getMarkers(id);
        let markers: unknown = [];
        if (markersRaw !== null) {
          markers = yield* Effect.try({
            try: () => JSON.parse(markersRaw) as unknown,
            catch: (cause) =>
              new StorageError({ operation: "get-markers", cause }),
          });
        }

        const qualities = yield* replay.listQualities(id);
        return { record, markers, qualities };
      }),
      ({ record, markers, qualities }) => {
        const base = `/api/replays/${encodeURIComponent(record.id)}`;
        return json(
          {
            recording: toRecordingDto(record),
            markers,
            videoUrl: `${base}/video`,
            qualities,
            thumbnailUrl: `${base}/thumb`,
            artifacts: record.artifactFilenames.map((filename) => ({
              filename,
              url: `${base}/artifacts/${encodeURIComponent(filename)}`,
            })),
          },
          200,
        );
      },
    );
  });

  app.get("/api/replays/:id/video", async (c) => {
    const id = c.req.param("id");
    const authorized = await isAuthorized(c.req.raw, c.env);
    const range = parseRangeHeader(c.req.header("range"));

    return runEffect(
      c,
      deps,
      Effect.gen(function* () {
        const replay = yield* ReplayService;
        const record = yield* findReplay(id);
        yield* assertVisible(record, authorized);

        const res = c.req.query("res");
        const result = yield* replay.getVideo(
          id,
          range ?? undefined,
          isReplayVideoQuality(res) ? res : undefined,
        );
        if (!result) {
          return yield* Effect.fail(
            new NotFoundError({ resource: "Video", id }),
          );
        }
        return result;
      }),
      (result) => buildVideoResponse(result),
    );
  });

  app.get("/api/replays/:id/thumb", async (c) => {
    const id = c.req.param("id");
    const authorized = await isAuthorized(c.req.raw, c.env);

    return runEffect(
      c,
      deps,
      Effect.gen(function* () {
        const replay = yield* ReplayService;
        const record = yield* findReplay(id);
        yield* assertVisible(record, authorized);

        const object = yield* replay.getThumb(id);
        if (!object) {
          return yield* Effect.fail(
            new NotFoundError({ resource: "Thumbnail", id }),
          );
        }
        return object;
      }),
      (object) =>
        new Response(object.body as BodyInit, {
          status: 200,
          headers: {
            "Content-Type": object.contentType,
            "Content-Length": String(object.contentLength),
            "Cache-Control": "public, max-age=31536000, immutable",
          },
        }),
    );
  });

  app.get("/api/replays/:id/artifacts/:filename", async (c) => {
    const id = c.req.param("id");
    const filename = c.req.param("filename");
    const authorized = await isAuthorized(c.req.raw, c.env);

    return runEffect(
      c,
      deps,
      Effect.gen(function* () {
        const replay = yield* ReplayService;
        const record = yield* findReplay(id);
        yield* assertVisible(record, authorized);

        if (
          !isValidArtifactFilename(filename) ||
          !record.artifactFilenames.includes(filename)
        ) {
          return yield* Effect.fail(
            new NotFoundError({ resource: "Artifact", id: filename }),
          );
        }

        const object = yield* replay.getArtifact(id, filename);
        if (!object) {
          return yield* Effect.fail(
            new NotFoundError({ resource: "Artifact", id: filename }),
          );
        }
        return { object, visibility: record.visibility };
      }),
      ({ object, visibility }) =>
        new Response(object.body as BodyInit, {
          status: 200,
          headers: {
            "Content-Type": object.contentType,
            "Content-Length": String(object.contentLength),
            "Cache-Control":
              visibility === "private"
                ? "private, max-age=3600"
                : "public, max-age=31536000, immutable",
          },
        }),
    );
  });

  app.delete("/api/replays/:id", async (c) => {
    const id = c.req.param("id");
    const authorized = await requireToken(c);
    if (authorized instanceof Response) return authorized;

    return runEffect(
      c,
      deps,
      Effect.gen(function* () {
        const replay = yield* ReplayService;
        yield* findReplay(id);
        yield* replay.delete(id);
        return { id, deleted: true };
      }),
      (result) => json(result, 200),
    );
  });
};

export type { ReplayVisibility };
