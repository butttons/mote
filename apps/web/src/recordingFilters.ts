/**
 * Pure filtering + sorting for the Recordings gallery. Everything derives from
 * fields already on `RecordingMeta`; no daemon changes needed.
 */
import type { RecordingMeta } from "./domain.ts"

export type PlatformValue = "all" | "ios" | "android"
export type RangeValue = "any" | "today" | "7d" | "30d"
export type DurationValue = "any" | "short" | "medium" | "long"
export type SortValue = "newest" | "oldest" | "longest" | "steps"

/** `"any"` = no constraint, `"manual"` = recordings with no agent, otherwise an agent name. */
export interface RecordingFilters {
  readonly query: string
  readonly platform: PlatformValue
  readonly range: RangeValue
  readonly source: string
  readonly device: string
  readonly duration: DurationValue
  readonly sort: SortValue
}

export const DEFAULT_FILTERS: RecordingFilters = {
  query: "",
  platform: "all",
  range: "any",
  source: "any",
  device: "any",
  duration: "any",
  sort: "newest"
}

export const RANGE_OPTIONS: ReadonlyArray<{ readonly value: RangeValue; readonly label: string }> = [
  { value: "any", label: "Any time" },
  { value: "today", label: "Today" },
  { value: "7d", label: "7 days" },
  { value: "30d", label: "30 days" }
]

export const DURATION_OPTIONS: ReadonlyArray<{ readonly value: DurationValue; readonly label: string }> = [
  { value: "any", label: "Any" },
  { value: "short", label: "< 30s" },
  { value: "medium", label: "30s – 2m" },
  { value: "long", label: "> 2m" }
]

export const SORT_OPTIONS: ReadonlyArray<{ readonly value: SortValue; readonly label: string }> = [
  { value: "newest", label: "Newest" },
  { value: "oldest", label: "Oldest" },
  { value: "longest", label: "Longest" },
  { value: "steps", label: "Most steps" }
]

const DAY_MS = 86_400_000

export const toMs = (value: string | number): number => {
  if (typeof value === "number") return value < 1e12 ? value * 1000 : value
  const parsed = Date.parse(value)
  return Number.isNaN(parsed) ? 0 : parsed
}

const startOfDay = (ms: number): number => {
  const d = new Date(ms)
  d.setHours(0, 0, 0, 0)
  return d.getTime()
}

const inRange = (rec: RecordingMeta, range: RangeValue, nowMs: number): boolean => {
  if (range === "any") return true
  const at = toMs(rec.recordedAt)
  if (range === "today") return at >= startOfDay(nowMs)
  return at >= nowMs - (range === "7d" ? 7 : 30) * DAY_MS
}

const inDuration = (sec: number, duration: DurationValue): boolean => {
  switch (duration) {
    case "any":
      return true
    case "short":
      return sec < 30
    case "medium":
      return sec >= 30 && sec <= 120
    case "long":
      return sec > 120
  }
}

export const filterRecordings = (
  recordings: ReadonlyArray<RecordingMeta>,
  filters: Partial<RecordingFilters>,
  nowMs: number = Date.now()
): ReadonlyArray<RecordingMeta> => {
  const f = { ...DEFAULT_FILTERS, ...filters }
  const needle = f.query.trim().toLowerCase()
  const sorters: Record<SortValue, (a: RecordingMeta, b: RecordingMeta) => number> = {
    newest: (a, b) => toMs(b.recordedAt) - toMs(a.recordedAt),
    oldest: (a, b) => toMs(a.recordedAt) - toMs(b.recordedAt),
    longest: (a, b) => b.durationSec - a.durationSec,
    steps: (a, b) => b.markerCount - a.markerCount
  }
  return recordings
    .filter((r) => f.platform === "all" || r.platform === f.platform)
    .filter((r) => inRange(r, f.range, nowMs))
    .filter((r) =>
      f.source === "any" ||
      (f.source === "manual" ? !r.agent : r.agent === f.source)
    )
    .filter((r) => f.device === "any" || r.device === f.device)
    .filter((r) => inDuration(r.durationSec, f.duration))
    .filter((r) => {
      if (needle === "") return true
      const hay = [r.name, r.device, r.agent ?? "", r.gitBranch ?? "", r.gitCommit ?? "", r.id]
        .join(" ")
        .toLowerCase()
      return hay.includes(needle)
    })
    .toSorted((a, b) => sorters[f.sort](a, b) || toMs(b.recordedAt) - toMs(a.recordedAt))
}

/** Distinct, sorted agents + devices present in the data, for the option lists. */
export const filterChoices = (recordings: ReadonlyArray<RecordingMeta>) => ({
  agents: [...new Set(recordings.flatMap((r) => (r.agent ? [r.agent] : [])))].toSorted(),
  hasManual: recordings.some((r) => !r.agent),
  devices: [...new Set(recordings.map((r) => r.device).filter((d) => d !== ""))].toSorted()
})

/** Count of non-default filter dimensions (search text and sort excluded). */
export const activeFilterCount = (f: RecordingFilters): number =>
  [f.platform !== "all", f.range !== "any", f.source !== "any", f.device !== "any", f.duration !== "any"]
    .filter(Boolean).length

export const isDefaultView = (f: RecordingFilters): boolean =>
  f.query.trim() === "" && activeFilterCount(f) === 0 && f.sort === "newest"

/** Removable chips for each active filter. */
export const activeChips = (
  f: RecordingFilters
): ReadonlyArray<{ readonly key: keyof RecordingFilters; readonly label: string }> => {
  const out: Array<{ key: keyof RecordingFilters; label: string }> = []
  if (f.platform !== "all") out.push({ key: "platform", label: f.platform === "ios" ? "iOS" : "Android" })
  if (f.range !== "any") out.push({ key: "range", label: RANGE_OPTIONS.find((o) => o.value === f.range)!.label })
  if (f.source !== "any") out.push({ key: "source", label: f.source === "manual" ? "Manual" : f.source })
  if (f.device !== "any") out.push({ key: "device", label: f.device })
  if (f.duration !== "any") out.push({ key: "duration", label: DURATION_OPTIONS.find((o) => o.value === f.duration)!.label })
  return out
}
