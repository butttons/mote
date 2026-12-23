import type { Env } from "@/env";

const encoder = new TextEncoder();

const sha256 = async (value: string): Promise<Uint8Array> =>
  new Uint8Array(await crypto.subtle.digest("SHA-256", encoder.encode(value)));

/** Constant-time equality over fixed-length SHA-256 digests. */
const timingSafeEqual = (left: Uint8Array, right: Uint8Array): boolean => {
  if (left.length !== right.length) return false;
  let diff = 0;
  for (let index = 0; index < left.length; index += 1) {
    diff |= (left[index] ?? 0) ^ (right[index] ?? 0);
  }
  return diff === 0;
};

/**
 * Check `Authorization: Bearer <MOTE_CLOUD_TOKEN>` using a timing-safe
 * comparison. Returns false when the server token is not configured.
 */
export const isAuthorized = async (
  request: Request,
  env: Pick<Env, "MOTE_CLOUD_TOKEN">,
): Promise<boolean> => {
  const expected = env.MOTE_CLOUD_TOKEN;
  if (!expected) return false;
  const header = request.headers.get("authorization");
  if (!header?.toLowerCase().startsWith("bearer ")) return false;
  const provided = header.slice("bearer ".length).trim();
  if (!provided) return false;
  const [providedDigest, expectedDigest] = await Promise.all([
    sha256(provided),
    sha256(expected),
  ]);
  return timingSafeEqual(providedDigest, expectedDigest);
};
