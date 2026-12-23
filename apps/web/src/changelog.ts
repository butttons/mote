import releasesJson from "../../../releases.json"

export interface ReleaseNote {
  readonly version: string
  readonly date: string
  readonly capabilities?: ReadonlyArray<string>
  readonly highlights: ReadonlyArray<string>
}

const releases = releasesJson as unknown as readonly [ReleaseNote, ...ReadonlyArray<ReleaseNote>]

export const RELEASES: ReadonlyArray<ReleaseNote> = releases
export const APP_VERSION = releases[0].version
