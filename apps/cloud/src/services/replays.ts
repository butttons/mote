import { Context, Effect, Layer } from "effect";
import { desc, eq } from "drizzle-orm";
import { drizzle } from "drizzle-orm/d1";

import type { ReplayRow } from "@/db/schema";
import * as schema from "@/db/schema";
import { REPLAY_TTL_MS, type Env } from "@/env";
import { StorageError } from "@/errors";
import type { ReplayMetadata, ReplayVisibility } from "@/schema";

export type ReplayRecord = {
  id: string;
  name: string;
  platform: string;
  device: string;
  agent: string;
  durationSec: number;
  markerCount: number;
  sessionId: string;
  visibility: ReplayVisibility;
  videoSize: number | null;
  thumbSize: number | null;
  artifactFilenames: string[];
  createdAt: number;
  expiresAt: number;
};

export type ThumbUpload = {
  data: Uint8Array;
  contentType: string;
};

export type ArtifactUpload = {
  filename: string;
  data: Uint8Array;
  contentType: string;
};

export type CreateReplayInput = {
  metadata: ReplayMetadata;
  video: Uint8Array;
  markers: string;
  thumb?: ThumbUpload;
  artifacts?: ArtifactUpload[];
  variants?: VideoVariantUpload[];
};

/** Downscaled copies uploaded alongside the original so viewers can switch quality. */
export const REPLAY_VIDEO_QUALITIES = ["1080p", "720p", "540p"] as const;
export type ReplayVideoQuality = (typeof REPLAY_VIDEO_QUALITIES)[number];
export const isReplayVideoQuality = (value: unknown): value is ReplayVideoQuality =>
  typeof value === "string" &&
  (REPLAY_VIDEO_QUALITIES as ReadonlyArray<string>).includes(value);

export type VideoVariantUpload = {
  quality: ReplayVideoQuality;
  data: Uint8Array;
};

export type RangeRequest =
  | { type: "range"; start: number; end?: number }
  | { type: "suffix"; suffix: number };

export type ResolvedRange = {
  start: number;
  end: number;
};

export type ReplayObject = {
  body: ReadableStream<Uint8Array> | Uint8Array;
  totalSize: number;
  contentLength: number;
  contentType: string;
  range?: ResolvedRange;
};

export type VideoFetchResult =
  | { kind: "ok"; object: ReplayObject }
  | { kind: "range_not_satisfiable"; totalSize: number };

export interface ReplayServiceShape {
  readonly create: (
    input: CreateReplayInput,
  ) => Effect.Effect<ReplayRecord, StorageError>;
  readonly list: () => Effect.Effect<ReplayRecord[], StorageError>;
  readonly findById: (
    id: string,
  ) => Effect.Effect<ReplayRecord | null, StorageError>;
  readonly getMarkers: (
    id: string,
  ) => Effect.Effect<string | null, StorageError>;
  readonly getVideo: (
    id: string,
    range?: RangeRequest,
    quality?: ReplayVideoQuality,
  ) => Effect.Effect<VideoFetchResult | null, StorageError>;
  readonly listQualities: (
    id: string,
  ) => Effect.Effect<ReplayVideoQuality[], StorageError>;
  readonly getThumb: (
    id: string,
  ) => Effect.Effect<ReplayObject | null, StorageError>;
  readonly getArtifact: (
    id: string,
    filename: string,
  ) => Effect.Effect<ReplayObject | null, StorageError>;
  readonly delete: (id: string) => Effect.Effect<void, StorageError>;
}

export class ReplayService extends Context.Tag("ReplayService")<
  ReplayService,
  ReplayServiceShape
>() {}

export const MAX_ARTIFACTS = 50;
export const MAX_ARTIFACT_BYTES = 10 * 1024 * 1024;

export const replayStorageKeys = (id: string) => ({
  video: `replays/${id}/video.mp4`,
  markers: `replays/${id}/markers.json`,
  thumb: `replays/${id}/thumb.jpg`,
});

export const replayVariantKey = (id: string, quality: ReplayVideoQuality) =>
  `replays/${id}/video-${quality}.mp4`;

export const replayArtifactsPrefix = (id: string) =>
  `replays/${id}/artifacts/`;

export const replayArtifactKey = (id: string, filename: string) =>
  `${replayArtifactsPrefix(id)}${filename}`;

export const isValidArtifactFilename = (filename: string): boolean =>
  filename.length > 0 &&
  filename.length <= 200 &&
  /^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(filename) &&
  !filename.includes("..");

export const sanitizeArtifactFilename = (input: string): string | null => {
  const basename = input.trim().split(/[\\/]/).pop() ?? "";
  const sanitized = basename
    .replace(/[\u0000-\u001f\u007f]/g, "")
    .replace(/[^A-Za-z0-9._-]+/g, "_")
    .replace(/^[._]+/, "")
    .slice(0, 200);
  if (!sanitized || !isValidArtifactFilename(sanitized)) return null;
  return sanitized;
};

const parseArtifactFilenames = (
  raw: string | null | undefined,
): string[] => {
  if (!raw) return [];
  try {
    const parsed = JSON.parse(raw) as unknown;
    if (!Array.isArray(parsed)) return [];
    return parsed.filter(
      (value): value is string =>
        typeof value === "string" && isValidArtifactFilename(value),
    );
  } catch {
    return [];
  }
};

/**
 * Resolve a parsed HTTP Range request against an object of `totalSize` bytes.
 * Returns `null` when no range was requested, `"not_satisfiable"` for an
 * unsatisfiable range (HTTP 416), or inclusive start/end offsets.
 */
export const resolveRange = (
  range: RangeRequest | undefined,
  totalSize: number,
): ResolvedRange | "not_satisfiable" | null => {
  if (!range) return null;
  if (totalSize <= 0) return "not_satisfiable";

  if (range.type === "suffix") {
    if (!Number.isFinite(range.suffix) || range.suffix <= 0) {
      return "not_satisfiable";
    }
    const start = Math.max(0, totalSize - Math.floor(range.suffix));
    return { start, end: totalSize - 1 };
  }

  if (
    !Number.isFinite(range.start) ||
    range.start < 0 ||
    !Number.isInteger(range.start)
  ) {
    return "not_satisfiable";
  }
  if (range.start >= totalSize) return "not_satisfiable";

  const end =
    range.end === undefined
      ? totalSize - 1
      : Math.min(Math.floor(range.end), totalSize - 1);

  if (!Number.isFinite(end) || end < range.start) return "not_satisfiable";
  return { start: range.start, end };
};

const attempt = <A>(
  operation: string,
  run: () => Promise<A>,
): Effect.Effect<A, StorageError> =>
  Effect.tryPromise({
    try: run,
    catch: (cause) => new StorageError({ operation, cause }),
  });

const rowToRecord = (row: ReplayRow): ReplayRecord => ({
  id: row.id,
  name: row.name,
  platform: row.platform,
  device: row.device,
  agent: row.agent,
  durationSec: row.durationSec,
  markerCount: row.markerCount,
  sessionId: row.sessionId,
  visibility: row.visibility as ReplayVisibility,
  videoSize: row.videoSize,
  thumbSize: row.thumbSize,
  artifactFilenames: parseArtifactFilenames(row.artifactFilenames),
  createdAt: row.createdAt,
  expiresAt: row.expiresAt,
});

export const makeReplayServiceLive = (
  env: Pick<Env, "DB" | "REPLAYS_BUCKET">,
): ReplayServiceShape => {
  const db = drizzle(env.DB, { schema });
  const bucket = env.REPLAYS_BUCKET;

  const create = (input: CreateReplayInput) =>
    Effect.gen(function* () {
      const id = crypto.randomUUID();
      const now = Date.now();
      const expiresAt = now + REPLAY_TTL_MS;
      const keys = replayStorageKeys(id);
      const videoSize = input.video.byteLength;
      const thumbSize = input.thumb?.data.byteLength ?? null;
      const thumb = input.thumb;
      const artifacts = input.artifacts ?? [];

      yield* attempt("put-video", () =>
        bucket.put(keys.video, input.video, {
          httpMetadata: { contentType: "video/mp4" },
        }),
      );
      const variants = input.variants ?? [];
      for (const variant of variants) {
        yield* attempt("put-video-variant", () =>
          bucket.put(replayVariantKey(id, variant.quality), variant.data, {
            httpMetadata: { contentType: "video/mp4" },
          }),
        );
      }
      yield* attempt("put-markers", () =>
        bucket.put(keys.markers, input.markers, {
          httpMetadata: { contentType: "application/json" },
        }),
      );
      if (thumb) {
        yield* attempt("put-thumb", () =>
          bucket.put(keys.thumb, thumb.data, {
            httpMetadata: { contentType: thumb.contentType },
          }),
        );
      }
      for (const artifact of artifacts) {
        yield* attempt("put-artifact", () =>
          bucket.put(
            replayArtifactKey(id, artifact.filename),
            artifact.data,
            { httpMetadata: { contentType: artifact.contentType } },
          ),
        );
      }

      const record: ReplayRecord = {
        id,
        name: input.metadata.name,
        platform: input.metadata.platform,
        device: input.metadata.device,
        agent: input.metadata.agent,
        durationSec: input.metadata.durationSec,
        markerCount: input.metadata.markerCount,
        sessionId: input.metadata.sessionId,
        visibility: input.metadata.visibility,
        videoSize,
        thumbSize,
        artifactFilenames: artifacts.map((artifact) => artifact.filename),
        createdAt: now,
        expiresAt,
      };

      yield* attempt("insert-replay", async () => {
        await db
          .insert(schema.replays)
          .values({
            id,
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
            artifactFilenames: JSON.stringify(record.artifactFilenames),
            createdAt: record.createdAt,
            expiresAt: record.expiresAt,
          })
          .run();
      }).pipe(
        Effect.catchAll((error) =>
          Effect.gen(function* () {
            const deleteKeys = [
              keys.video,
              keys.markers,
              keys.thumb,
              ...variants.map((variant) => replayVariantKey(id, variant.quality)),
              ...artifacts.map((artifact) =>
                replayArtifactKey(id, artifact.filename),
              ),
            ];
            yield* Effect.ignore(
              attempt("cleanup-replay-objects", () =>
                bucket.delete(deleteKeys),
              ),
            );
            return yield* Effect.fail(error);
          }),
        ),
      );

      return record;
    });

  const list = () =>
    attempt("list-replays", async () => {
      const rows = await db
        .select()
        .from(schema.replays)
        .orderBy(desc(schema.replays.createdAt))
        .all();
      return rows.map(rowToRecord);
    });

  const findById = (id: string) =>
    attempt("find-replay", async () => {
      const rows = await db
        .select()
        .from(schema.replays)
        .where(eq(schema.replays.id, id))
        .limit(1)
        .all();
      const row = rows[0];
      return row ? rowToRecord(row) : null;
    });

  const getMarkers = (id: string) =>
    attempt("get-markers", async () => {
      const object = await bucket.get(replayStorageKeys(id).markers);
      if (!object) return null;
      return await object.text();
    });

  const getVideo = (
    id: string,
    range?: RangeRequest,
    quality?: ReplayVideoQuality,
  ) =>
    attempt("get-video", async (): Promise<VideoFetchResult | null> => {
      const key = quality ? replayVariantKey(id, quality) : replayStorageKeys(id).video;
      const head = await bucket.head(key);
      if (!head) return null;

      const totalSize = head.size;
      const resolved = resolveRange(range, totalSize);
      if (resolved === "not_satisfiable") {
        return { kind: "range_not_satisfiable", totalSize };
      }

      const contentType = head.httpMetadata?.contentType ?? "video/mp4";

      if (resolved) {
        const contentLength = resolved.end - resolved.start + 1;
        const object = await bucket.get(key, {
          range: { offset: resolved.start, length: contentLength },
        });
        if (!object) return null;
        return {
          kind: "ok",
          object: {
            body: object.body,
            totalSize,
            contentLength,
            contentType,
            range: resolved,
          },
        };
      }

      const object = await bucket.get(key);
      if (!object) return null;
      return {
        kind: "ok",
        object: {
          body: object.body,
          totalSize,
          contentLength: totalSize,
          contentType,
        },
      };
    });

  const listQualities = (id: string) =>
    attempt("list-qualities", async () => {
      const found: ReplayVideoQuality[] = [];
      for (const quality of REPLAY_VIDEO_QUALITIES) {
        if (await bucket.head(replayVariantKey(id, quality))) found.push(quality);
      }
      return found;
    });

  const getThumb = (id: string) =>
    attempt("get-thumb", async () => {
      const object = await bucket.get(replayStorageKeys(id).thumb);
      if (!object) return null;
      return {
        body: object.body,
        totalSize: object.size,
        contentLength: object.size,
        contentType: object.httpMetadata?.contentType ?? "image/jpeg",
      } satisfies ReplayObject;
    });

  const getArtifact = (id: string, filename: string) =>
    attempt("get-artifact", async () => {
      if (!isValidArtifactFilename(filename)) return null;
      const object = await bucket.get(replayArtifactKey(id, filename));
      if (!object) return null;
      return {
        body: object.body,
        totalSize: object.size,
        contentLength: object.size,
        contentType:
          object.httpMetadata?.contentType ?? "application/octet-stream",
      } satisfies ReplayObject;
    });

  const listArtifactKeys = async (id: string): Promise<string[]> => {
    const prefix = replayArtifactsPrefix(id);
    const keys: string[] = [];
    let cursor: string | undefined;
    while (true) {
      const listing = await bucket.list(
        cursor ? { prefix, cursor } : { prefix },
      );
      for (const object of listing.objects) keys.push(object.key);
      if (!listing.truncated || !listing.cursor) break;
      cursor = listing.cursor;
    }
    return keys;
  };

  const remove = (id: string) =>
    Effect.gen(function* () {
      const keys = replayStorageKeys(id);
      const artifactKeys = yield* attempt("list-replay-artifacts", () =>
        listArtifactKeys(id),
      );
      yield* attempt("delete-replay-objects", () =>
        bucket.delete([
          keys.video,
          keys.markers,
          keys.thumb,
          ...REPLAY_VIDEO_QUALITIES.map((quality) => replayVariantKey(id, quality)),
          ...artifactKeys,
        ]),
      );
      yield* attempt("delete-replay-row", async () => {
        await db
          .delete(schema.replays)
          .where(eq(schema.replays.id, id))
          .run();
      });
    });

  return {
    create,
    list,
    findById,
    getMarkers,
    getVideo,
    listQualities,
    getThumb,
    getArtifact,
    delete: remove,
  };
};

export const ReplayServiceLive = (
  env: Pick<Env, "DB" | "REPLAYS_BUCKET">,
): Layer.Layer<ReplayService> =>
  Layer.succeed(ReplayService, makeReplayServiceLive(env));

export type StoredReplayObject = {
  data: Uint8Array;
  contentType: string;
};

export type ReplayTestStore = {
  records: Map<string, ReplayRecord>;
  objects: Map<string, StoredReplayObject>;
};

export const makeReplayTestStore = (): ReplayTestStore => ({
  records: new Map(),
  objects: new Map(),
});

export const makeReplayServiceTest = (
  store: ReplayTestStore = makeReplayTestStore(),
): ReplayServiceShape => {
  const create = (input: CreateReplayInput) =>
    Effect.sync(() => {
      const id = crypto.randomUUID();
      const now = Date.now();
      const artifacts = input.artifacts ?? [];
      const record: ReplayRecord = {
        id,
        name: input.metadata.name,
        platform: input.metadata.platform,
        device: input.metadata.device,
        agent: input.metadata.agent,
        durationSec: input.metadata.durationSec,
        markerCount: input.metadata.markerCount,
        sessionId: input.metadata.sessionId,
        visibility: input.metadata.visibility,
        videoSize: input.video.byteLength,
        thumbSize: input.thumb?.data.byteLength ?? null,
        artifactFilenames: artifacts.map((artifact) => artifact.filename),
        createdAt: now,
        expiresAt: now + REPLAY_TTL_MS,
      };

      const keys = replayStorageKeys(id);
      store.records.set(id, record);
      store.objects.set(keys.video, {
        data: input.video.slice(),
        contentType: "video/mp4",
      });
      store.objects.set(keys.markers, {
        data: new TextEncoder().encode(input.markers),
        contentType: "application/json",
      });
      if (input.thumb) {
        store.objects.set(keys.thumb, {
          data: input.thumb.data.slice(),
          contentType: input.thumb.contentType,
        });
      }
      for (const variant of input.variants ?? []) {
        store.objects.set(replayVariantKey(id, variant.quality), {
          data: variant.data.slice(),
          contentType: "video/mp4",
        });
      }
      for (const artifact of artifacts) {
        store.objects.set(replayArtifactKey(id, artifact.filename), {
          data: artifact.data.slice(),
          contentType: artifact.contentType,
        });
      }
      return record;
    });

  const list = () =>
    Effect.sync(() =>
      [...store.records.values()].sort((a, b) => b.createdAt - a.createdAt),
    );

  const findById = (id: string) =>
    Effect.sync(() => store.records.get(id) ?? null);

  const getMarkers = (id: string) =>
    Effect.sync(() => {
      const object = store.objects.get(replayStorageKeys(id).markers);
      return object ? new TextDecoder().decode(object.data) : null;
    });

  const getVideo = (
    id: string,
    range?: RangeRequest,
    quality?: ReplayVideoQuality,
  ) =>
    Effect.sync((): VideoFetchResult | null => {
      const object = store.objects.get(
        quality ? replayVariantKey(id, quality) : replayStorageKeys(id).video,
      );
      if (!object) return null;

      const totalSize = object.data.byteLength;
      const resolved = resolveRange(range, totalSize);
      if (resolved === "not_satisfiable") {
        return { kind: "range_not_satisfiable", totalSize };
      }
      if (resolved) {
        const data = object.data.slice(resolved.start, resolved.end + 1);
        return {
          kind: "ok",
          object: {
            body: data,
            totalSize,
            contentLength: data.byteLength,
            contentType: object.contentType,
            range: resolved,
          },
        };
      }
      return {
        kind: "ok",
        object: {
          body: object.data,
          totalSize,
          contentLength: totalSize,
          contentType: object.contentType,
        },
      };
    });

  const listQualities = (id: string) =>
    Effect.sync(() =>
      REPLAY_VIDEO_QUALITIES.filter((quality) =>
        store.objects.has(replayVariantKey(id, quality)),
      ),
    );

  const getThumb = (id: string) =>
    Effect.sync((): ReplayObject | null => {
      const object = store.objects.get(replayStorageKeys(id).thumb);
      if (!object) return null;
      return {
        body: object.data,
        totalSize: object.data.byteLength,
        contentLength: object.data.byteLength,
        contentType: object.contentType,
      };
    });

  const getArtifact = (id: string, filename: string) =>
    Effect.sync((): ReplayObject | null => {
      if (!isValidArtifactFilename(filename)) return null;
      const object = store.objects.get(replayArtifactKey(id, filename));
      if (!object) return null;
      return {
        body: object.data,
        totalSize: object.data.byteLength,
        contentLength: object.data.byteLength,
        contentType: object.contentType,
      };
    });

  const remove = (id: string) =>
    Effect.sync(() => {
      const prefix = `replays/${id}/`;
      store.records.delete(id);
      for (const key of [...store.objects.keys()]) {
        if (key.startsWith(prefix)) store.objects.delete(key);
      }
    });

  return {
    create,
    list,
    findById,
    getMarkers,
    getVideo,
    listQualities,
    getThumb,
    getArtifact,
    delete: remove,
  };
};

export const makeReplayServiceTestLayer = (
  store: ReplayTestStore = makeReplayTestStore(),
): Layer.Layer<ReplayService> =>
  Layer.succeed(ReplayService, makeReplayServiceTest(store));
