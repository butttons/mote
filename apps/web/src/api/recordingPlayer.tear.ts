import { assert, choice, expect, host, test, type Choice } from "@anomaly/tear/mbt"
import {
  collapseMissedFindProbes,
  groupActivityMarkers,
  isZeroMatchFindProbe
} from "./recordingPlayer.ts"
import type { RecordingMarker } from "../domain.ts"

interface App {
  markers: RecordingMarker[]
  includeFailedOnly: boolean
}

type Act =
  | { op: "push"; kind: string; label: string; ok: boolean; t: number }
  | { op: "pop" }
  | { op: "toggleFilter" }
  | { op: "clear" }

interface Snap {
  markers: RecordingMarker[]
  includeFailedOnly: boolean
}

const playerHost = host<App, Act, number, Snap>({
  open: () => ({ markers: [], includeFailedOnly: false }),
  act(app, a) {
    switch (a.op) {
      case "push":
        app.markers.push({ kind: a.kind, label: a.label, ok: a.ok, t: a.t })
        break
      case "pop":
        app.markers.pop()
        break
      case "toggleFilter":
        app.includeFailedOnly = !app.includeFailedOnly
        break
      case "clear":
        app.markers = []
        break
    }
    return app.markers.length
  },
  observe: (app) => ({
    markers: [...app.markers],
    includeFailedOnly: app.includeFailedOnly
  })
})

export default test<Act, {}, { player: typeof playerHost }>({
  id: "recording-player-markers",
  maxSteps: 14,
  hosts: { player: playerHost },
  state: () => ({}),
  choices(w): Choice<Act>[] {
    const t = w.step * 0.5
    return [
      choice({ op: "push", kind: "find", label: "find btn (0 matched)", ok: true, t }, 3),
      choice({ op: "push", kind: "find", label: "find btn (1 matched)", ok: true, t }, 1),
      choice({ op: "push", kind: "find", label: "find btn (0 matched)", ok: false, t }, 1),
      choice({ op: "push", kind: "tap", label: "tap @e1", ok: true, t }, 2),
      choice({ op: "push", kind: "tap", label: "tap @e2", ok: false, t }, 1),
      choice({ op: "pop" }, 1),
      choice({ op: "toggleFilter" }, 1),
      choice({ op: "clear" }, 1)
    ]
  },
  act(w, a) {
    w.hosts.player.send(a)
  },
  check(w) {
    const { markers, includeFailedOnly } = w.snapshots.player
    const include = includeFailedOnly ? (m: RecordingMarker) => !m.ok : undefined
    const rows = groupActivityMarkers(markers, include ? { include } : undefined)

    // 1. Every included marker index appears exactly once across rows.
    const seenIndices: number[] = []
    for (const row of rows) {
      if (row._tag === "Marker") {
        seenIndices.push(row.index)
      } else {
        assert(
          row.markers.length >= 2,
          "group-has-at-least-two",
          `MissedFindGroup has length ${row.markers.length}`
        )
        assert(
          row.indices.length === row.markers.length,
          "group-indices-match-markers",
          `indices.length=${row.indices.length} markers.length=${row.markers.length}`
        )
        for (const m of row.markers) {
          assert(isZeroMatchFindProbe(m), "group-only-zero-match-finds", `non-probe in group: ${m.label}`)
        }
        expect(row.startT, "group-startT").toEqual(row.markers[0]!.t)
        expect(row.endT, "group-endT").toEqual(row.markers[row.markers.length - 1]!.t)
        seenIndices.push(...row.indices)
      }
    }

    const expectedIndices = markers
      .map((m, i) => ({ m, i }))
      .filter(({ m }) => !include || include(m))
      .map(({ i }) => i)

    expect(seenIndices, "all-included-indices-preserved").toEqual(expectedIndices)

    // 2. collapseMissedFindProbes length matches unfiltered groupActivityMarkers length.
    const collapsed = collapseMissedFindProbes(markers)
    const unfilteredRows = groupActivityMarkers(markers)
    expect(collapsed.length, "collapse-length-matches-groups").toEqual(unfilteredRows.length)
  }
})
