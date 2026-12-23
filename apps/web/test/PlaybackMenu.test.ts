// @vitest-environment happy-dom
import { assert, beforeEach, describe, it } from "@effect/vitest"
import {
  DEFAULT_LIVE_QUALITY,
  LIVE_ADAPTIVE_STORAGE_KEY,
  LIVE_QUALITY_STORAGE_KEY,
  PLAYBACK_QUALITIES,
  QUALITY_STORAGE_KEY,
  liveQualityHint,
  playbackSettingsSummary,
  readStoredLiveAdaptive,
  readStoredLiveQuality,
  readStoredQuality,
  storeLiveAdaptive,
  storeLiveQuality,
  storeQuality,
  withPlaybackQuality
} from "../src/components/PlaybackMenu.ts"

beforeEach(() => {
  localStorage.clear()
})

describe("PlaybackMenu quality helpers", () => {
  it("exposes Paper quality presets and defaults to Original", () => {
    assert.deepStrictEqual([...PLAYBACK_QUALITIES], ["original", "1080p", "720p", "540p"])
    assert.strictEqual(readStoredQuality(), "original")
  })

  it("persists selected quality and ignores invalid stored values", () => {
    storeQuality("720p")
    assert.strictEqual(localStorage.getItem(QUALITY_STORAGE_KEY), "720p")
    assert.strictEqual(readStoredQuality(), "720p")
    localStorage.setItem(QUALITY_STORAGE_KEY, "invalid")
    assert.strictEqual(readStoredQuality(), "original")
  })

  it("appends res= only for non-Original streams while preserving existing query/hash", () => {
    assert.strictEqual(withPlaybackQuality("/api/recordings/r1/video", "original"), "/api/recordings/r1/video")
    assert.strictEqual(withPlaybackQuality("/api/recordings/r1/video", "720p"), "/api/recordings/r1/video?res=720p")
    assert.strictEqual(
      withPlaybackQuality("/api/recordings/r1/video?token=abc#frag", "1080p"),
      "/api/recordings/r1/video?token=abc&res=1080p#frag"
    )
  })

  it("summarizes only non-default speed and quality in the trigger badge", () => {
    assert.strictEqual(playbackSettingsSummary(1, "original"), null)
    assert.strictEqual(playbackSettingsSummary(2, "original"), "2x")
    assert.strictEqual(playbackSettingsSummary(1.5, "original"), "1.5x")
    assert.strictEqual(playbackSettingsSummary(1, "720p"), "720p")
    assert.strictEqual(playbackSettingsSummary(2, "1080p"), "2x · 1080p")
  })

  it("defaults live stream quality to 1080p and persists changes separately from recording quality", () => {
    assert.strictEqual(readStoredLiveQuality(), DEFAULT_LIVE_QUALITY)
    storeLiveQuality("720p")
    assert.strictEqual(localStorage.getItem(LIVE_QUALITY_STORAGE_KEY), "720p")
    assert.strictEqual(readStoredLiveQuality(), "720p")
    assert.strictEqual(readStoredQuality(), "original")
    localStorage.setItem(LIVE_QUALITY_STORAGE_KEY, "bogus")
    assert.strictEqual(readStoredLiveQuality(), DEFAULT_LIVE_QUALITY)
    assert.ok(liveQualityHint("original").length > 0)
    assert.ok(liveQualityHint("540p").length > 0)
  })

  it("defaults adaptive live quality to enabled and persists toggles", () => {
    assert.strictEqual(readStoredLiveAdaptive(), true)
    storeLiveAdaptive(false)
    assert.strictEqual(localStorage.getItem(LIVE_ADAPTIVE_STORAGE_KEY), "false")
    assert.strictEqual(readStoredLiveAdaptive(), false)
    storeLiveAdaptive(true)
    assert.strictEqual(localStorage.getItem(LIVE_ADAPTIVE_STORAGE_KEY), "true")
    assert.strictEqual(readStoredLiveAdaptive(), true)
  })
})
