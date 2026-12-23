-- Mote Cloud initial schema: hosted replays metadata.
-- Blobs live in R2 under replays/<id>/.

CREATE TABLE IF NOT EXISTS `replays` (
  `id` text PRIMARY KEY NOT NULL,
  `name` text NOT NULL,
  `platform` text NOT NULL,
  `device` text NOT NULL DEFAULT '',
  `agent` text NOT NULL DEFAULT '',
  `duration_sec` real NOT NULL DEFAULT 0,
  `marker_count` integer NOT NULL DEFAULT 0,
  `session_id` text NOT NULL DEFAULT '',
  `visibility` text NOT NULL DEFAULT 'unlisted',
  `video_size` integer,
  `thumb_size` integer,
  `artifact_filenames` text NOT NULL DEFAULT '[]',
  `created_at` integer NOT NULL,
  `expires_at` integer NOT NULL
);
CREATE INDEX IF NOT EXISTS `idx_replays_created`
  ON `replays` (`created_at`);
