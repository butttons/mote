import { Effect, Schema } from "effect";

import { ValidationError } from "@/errors";

export const ReplayVisibilitySchema = Schema.Literal(
  "unlisted",
  "public",
  "private",
);

export type ReplayVisibility = Schema.Schema.Type<
  typeof ReplayVisibilitySchema
>;

export const ReplayMetadataSchema = Schema.Struct({
  name: Schema.NonEmptyString,
  platform: Schema.NonEmptyString,
  device: Schema.optionalWith(Schema.String, { default: () => "" }),
  agent: Schema.optionalWith(Schema.String, { default: () => "" }),
  durationSec: Schema.Number,
  markerCount: Schema.optionalWith(Schema.Number, { default: () => 0 }),
  sessionId: Schema.optionalWith(Schema.String, { default: () => "" }),
  visibility: Schema.optionalWith(ReplayVisibilitySchema, {
    default: () => "unlisted" as const,
  }),
});

export type ReplayMetadata = Schema.Schema.Type<typeof ReplayMetadataSchema>;

export const MarkersSchema = Schema.Array(Schema.Unknown);

export type Markers = Schema.Schema.Type<typeof MarkersSchema>;

export const decodeJson = (
  raw: string,
  label = "JSON",
): Effect.Effect<unknown, ValidationError> =>
  Effect.try({
    try: () => JSON.parse(raw) as unknown,
    catch: (cause) =>
      new ValidationError({ message: `Invalid ${label}`, cause }),
  });

export const decodeReplayMetadata = (
  raw: unknown,
): Effect.Effect<ReplayMetadata, ValidationError> =>
  Schema.decodeUnknown(ReplayMetadataSchema)(raw).pipe(
    Effect.mapError(
      (cause) =>
        new ValidationError({
          message: `Invalid replay metadata: ${String(cause.message)}`,
          cause,
        }),
    ),
  );

export const decodeMarkers = (
  raw: unknown,
): Effect.Effect<Markers, ValidationError> =>
  Schema.decodeUnknown(MarkersSchema)(raw).pipe(
    Effect.mapError(
      (cause) =>
        new ValidationError({
          message: `Invalid markers: ${String(cause.message)}`,
          cause,
        }),
    ),
  );

export const parseMetadata = (
  raw: string,
): Effect.Effect<ReplayMetadata, ValidationError> =>
  decodeJson(raw, "metadata JSON").pipe(
    Effect.flatMap((value) => decodeReplayMetadata(value)),
  );

export const parseMarkers = (
  raw: string,
): Effect.Effect<Markers, ValidationError> =>
  decodeJson(raw, "markers JSON").pipe(
    Effect.flatMap((value) => decodeMarkers(value)),
  );
