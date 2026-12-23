# PR Replays & Trimmed Share Links

Record clean simulator runs with timeline bookmarks, trim out boot and login dead air, and attach fast-loading `https://mote.now/r/...` replay links directly to GitHub PRs.

## 1. Record a session with metadata

Recording produces an `.mp4` video plus `markers.json`, logs, and vitals. Control it per host (`recordByDefault` in host config / `MOTE_RECORD_BY_DEFAULT`) or per lease (`--record` / `--no-record` always win over the host default).

```bash
SHA="$(git rev-parse HEAD)"
BRANCH="$(git branch --show-current)"

SESSION_ID="$(mote lease \
  --platform ios \
  --name "pr-42-ios" \
  --idle 30m \
  --record \
  --auto-screenshots on-action \
  --git-branch "$BRANCH" \
  --git-commit "$SHA" \
  --json | jq -r '.sessionId')"
```

Optional `--auto-screenshots` values: `off`, `on-error`, `on-action`.

## 2. Drop timeline bookmarks with `mote mark`

Mark the exact start and end of the feature you want reviewers to watch so trimming is instant and accurate:

```bash
mote ensure "$SESSION_ID"
# Perform setup / login / navigation here (outside the highlight window)

mote mark "$SESSION_ID" "checkout start"
mote tap "$SESSION_ID" "label=Add to cart" --settle
mote tap "$SESSION_ID" "label=Checkout" --settle
mote wait "$SESSION_ID" text "Order confirmed" --timeout 10000
mote screenshot "$SESSION_ID" --out /tmp/pr-42-confirmed.png
mote mark "$SESSION_ID" "checkout complete"
```

Every `agent` / `human` / `system` action and every auto-dismissed alert is already recorded in `markers.json`; `mote mark` adds explicit reviewer-friendly bookmarks.

## 3. Finalize the recording (`mote stop`)

Recordings are **not finalized until the session stops**:

```bash
mote stop "$SESSION_ID"
```

Confirm the recording is finalized (and check `hasVideo` / `storageState` if using S3 storage):

```bash
mote recordings list --json
```

Local recordings live under `MOTE_RECORDINGS_DIR` (default `~/.local/share/mote/recordings`) and are kept for `recordingRetentionDays` days (default `7`; `0` = keep forever).

## 4. Inspect timestamps with `mote inspect`

Read the finalized timeline, errors, slowest steps, and exact marker timestamps before trimming:

```bash
mote inspect "$SESSION_ID"                 # human-readable summary
mote inspect "$SESSION_ID" --errors        # highlight failures/errors
mote inspect "$SESSION_ID" --logs --lines 80
mote inspect "$SESSION_ID" --json          # exact marker timestamps for cropping
```

## 5. Crop dead air & publish with `mote share`

Trim out simulator boot, install, and login using `--from` / `--to` (aliases `--start` / `--end`). Accepted timestamp formats: seconds (`45`), `MM:SS` (`1:12`), `HH:MM:SS` (`01:02:03`), or duration (`1m12s`).

```bash
mote share "$SESSION_ID" --from 1:12 --to 1:48 --json
```

`mote share` trims the video **and rebases `markers.json`, vitals, and logs** to the clip window before uploading multi-quality (`1080p` / `720p` / `540p`) variants to Mote Cloud. It returns a public replay link:

```text
https://mote.now/r/cloud.mote.now/<recording-id>
```

> **Tip:** Always trim multi-minute recordings. Uploading an untrimmed full recording can hit reverse-proxy timeouts (`502`/`524`); if `mote share` reports a timeout or gateway error, retry with a tighter `--from` / `--to` window.

For internal team viewing without uploading publicly, link directly to the host viewer recording URL:

```text
https://mote.now/app/<host>/recordings/<session-id>
```

## 6. Attach to a GitHub PR

Include the trimmed replay link (and platform/device info) in the PR description or comment so reviewers can verify the behavior in seconds without checking out the branch:

```markdown
## QA Replay

- **iOS (`iPhone 17 Pro · iOS 26.4`):** [Watch 36s replay](https://mote.now/r/cloud.mote.now/<id>)
- **Android (`Pixel 8 · Android API 36`):** [Watch 29s replay](https://mote.now/r/cloud.mote.now/<id>)
- Verified against commit `<short-sha>`.
```

## 7. Managing recording storage

```bash
mote recordings list --json
mote recordings delete <recordingId> --video-only    # keep markers/logs, remove MP4
mote recordings prune --older-than-days 7
```

Recording resolution (`540p`, `720p`, `1080p`, `original`) and frame rate (`24`, `30`, `60`) are configurable via `PATCH /api/config` (`recordingResolution`, `recordingFps`) or `MOTE_RECORDING_RESOLUTION` / `MOTE_RECORDING_FPS`.
