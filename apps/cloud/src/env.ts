export interface Env {
  DB: D1Database;
  REPLAYS_BUCKET: R2Bucket;

  /** Single self-hosted bearer token for uploads, listing, deletes and private replays. */
  MOTE_CLOUD_TOKEN?: string;

  PUBLIC_BASE_URL?: string;
  CORS_ORIGINS?: string;
}

export const SERVICE_NAME = "mote-cloud";
export const SERVICE_VERSION = "0.1.2";

/** How long a hosted replay remains available after upload. */
export const REPLAY_TTL_MS = 30 * 24 * 60 * 60 * 1000;

export const DEFAULT_CORS_ORIGINS = [
  "https://mote.now",
  "https://cloud.mote.now",
  "http://localhost:3333",
  "http://localhost:5173",
];
