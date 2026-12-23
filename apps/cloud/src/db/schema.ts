import { index, integer, real, sqliteTable, text } from "drizzle-orm/sqlite-core";

/**
 * Hosted replays metadata. Blobs live in R2 under `replays/<id>/...`.
 */
export const replays = sqliteTable(
  "replays",
  {
    id: text("id").primaryKey(),
    name: text("name").notNull(),
    platform: text("platform").notNull(),
    device: text("device").notNull().default(""),
    agent: text("agent").notNull().default(""),
    durationSec: real("duration_sec").notNull().default(0),
    markerCount: integer("marker_count").notNull().default(0),
    sessionId: text("session_id").notNull().default(""),
    visibility: text("visibility").notNull().default("unlisted"),
    videoSize: integer("video_size"),
    thumbSize: integer("thumb_size"),
    artifactFilenames: text("artifact_filenames").notNull().default("[]"),
    createdAt: integer("created_at").notNull(),
    expiresAt: integer("expires_at").notNull(),
  },
  (table) => [index("idx_replays_created").on(table.createdAt)],
);

export type ReplayRow = typeof replays.$inferSelect;
export type NewReplayRow = typeof replays.$inferInsert;
