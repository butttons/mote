# Benchmarks

Head-to-head end-to-end timing and reliability benchmarks comparing `mote` against `mobile-mcp`, `agent-device`, and `Maestro` across 6 real stock-app flows on iOS and Android.

**Result:** `mote` passed **6 of 6 flows** and posted the fastest end-to-end time on every flow — from simple Settings navigation to multi-app torture tests with permission alerts, form entry, panning, and Home Screen resets.

## Verified 6-Flow × 4-Tool Results

Measured on an **Apple M4 Mac mini (32 GB)** with **iOS 26.4 (`iPhone 17 Pro`)** and **Android API 36 (`Pixel 8`)**. Every tool was pre-warmed before `t = 0.0s` and ran identical stock-app flows with hard start, middle, and end state assertions.

> **Methodology note:** The table below reports the **exact single-run timings from the 6 recorded side-by-side videos** (`N=1` per video so every number matches its video frame-for-frame). The `--runs 3` flag in the reproduction snippet below is for collecting multi-run medians.

| # | Flow | `mote` (`0.1.0 · warm`) | `mobile-mcp` (`1.0.23`) | `agent-device` (`0.22.10`) | `Maestro` (`2.14.0`) |
|---|---|---:|---:|---:|---:|
| 1 | iOS Simple (Settings → General → About → Scroll → Shot → Home) | **4.79s** | 5.62s | 10.42s | 18.09s |
| 2 | iOS Complex (Contacts → Add → 3 fields verified → Scroll → Shot → Home) | **5.54s** | 9.68s | 13.22s | 24.43s |
| 3 | Android Simple (Settings → Network & internet → Scroll → Shot → Home) | **4.66s** | 5.77s | 6.70s | 13.28s |
| 4 | Android Complex (Contacts → Create → 3 fields verified → Scroll → Shot → Home) | **8.70s** | 9.86s | 12.46s | 32.83s |
| 5 | iOS Cross-App Torture (Maps alert + search + pan → Contacts → Settings → Home) | **17.12s** | Failed *(Maps search blocked)* | 40.25s | Failed *(Search Maps not found)* |
| 6 | Android Cross-App Torture (Clock → Contacts → Settings → Home) | **13.94s** | Failed *(Create contact not found)* | 16.35s | 60.97s |

### Reliability & Relative Speed Summary

| Tool | Flows passed | vs. `mote` (completed flows) |
|---|---:|---|
| `mote` (`0.1.0 · warm`) | **6 / 6** | Baseline (fastest on all 6 flows) |
| `agent-device` (`0.22.10`) | 6 / 6 | 1.17×–2.39× slower |
| `Maestro` (`2.14.0`) | 5 / 6 | 2.85×–4.41× slower (failed Flow 5) |
| `mobile-mcp` (`1.0.23`) | 4 / 6 | 1.13×–1.75× slower (failed Flows 5 & 6) |

### Notes on the 3 Failed Torture Runs

All 3 failures occurred on the multi-app torture flows where tools had to recover across app switches, system alerts, or dynamic UI transitions: Flow 5 encounters iOS's live Maps Location/Notifications prompts where `mote` uses built-in `autoDismissAlerts` and `agent-device` dismissed them, while `mobile-mcp` and `Maestro` stalled on the prompt or search label; Flow 6 hit a `Create contact` element lookup failure on `mobile-mcp`.

- **Flow 5 — iOS Cross-App Torture (`mobile-mcp 1.0.23`):** Failed because the Maps search bar remained blocked during the flow, preventing search and pan assertions from completing.
- **Flow 5 — iOS Cross-App Torture (`Maestro 2.14.0`):** Failed because the `Search Maps` element could not be found after launching Maps and handling the initial flow state.
- **Flow 6 — Android Cross-App Torture (`mobile-mcp 1.0.23`):** Failed because the `Create contact` button/element could not be found when transitioning from Clock into Contacts.

## iOS Simulator Slimming & Multi-Sim Density (`off` vs `slim` vs `auto`)

Cloned iOS simulators are slimmed pre-boot by default (`iosSlimMode: "slim"`, configurable via `PATCH /api/config` or `MOTE_IOS_SLIM_MODE=off|slim|auto`), with post-clone symlink/plist rebasing and transient cache hygiene.

### Apple M4 Mac mini (32 GB · macOS 27.3.1 · iOS 27.3 `iPhone 18 Pro`, cold `--no-pool`)

| Metric | Stock (`off`) | Slim (`slim`, default) | Auto (`auto`, on-demand) |
|---|---:|---:|---:|
| Cold `mote lease` | 20.89s | **13.02s (-38%)** | **13.35s (-36%)** |
| Total `lease → first snapshot` | 21.08s | **13.25s (-37%)** | **13.65s (-35%)** |
| Idle processes (`launchd_sim` tree) | 228 | **78 (-66%)** | **107 (-53%)** |
| Idle `phys_footprint` RAM | 1,804 MB | **632 MB (-65%)** | **766 MB (-58%)** |
| Post-app processes | 254 | **83 (-67%)** | **102 (-60%)** |
| Post-app `phys_footprint` RAM | 2,372 MB | **718 MB (-70%)** | **805 MB (-66%)** |
| Steady-state `snapshot` | 18 ms | **17 ms** | 21 ms |
| Steady-state `tap + settle` | 1,207 ms | **880 ms (-27%)** | **963 ms (-20%)** |
| Steady-state `screenshot` | 66 ms | 39 ms (-41%) | **33 ms (-50%)** |
| Stock Settings flow (`open → snap → tap → shot → home`) | 7.08s | **6.37s (-10%)** | **6.44s (-9%)** |
| 3× concurrent sims — total wall time | 55.80s | **30.64s (-45%)** | 45.77s (-18%) |
| 3× concurrent sims — total processes | 536 | **231 (-57%)** | **264 (-51%)** |
| 3× concurrent sims — total `phys_footprint` RAM | 5,183 MB *(1,728 MB/sim)* | **1,801 MB** *(**600 MB/sim**, -65%)* | **2,033 MB** *(**678 MB/sim**, -61%)* |
| Core ops (`open`, `snapshot`, `tap`, `screenshot`, `open URL`, `push`, `vitals`) | 7 / 7 | **7 / 7** | **7 / 7** |

> **Three concurrent slimmed iOS 27.3 simulators (1,801 MB total) use less RAM than a single stock iOS 27.3 simulator (1,804 MB idle / 2,372 MB post-app).**

### Note on macOS 27.2.x Unshared `dyld` Cache (`SharedCacheUnshared`)

On macOS 27.2.1 (`iOS 27.2`), macOS does not share `__DATA_CONST` across simulator processes (`sharingd` dirty `__DATA_CONST` = 89 MB vs 0.84 MB on macOS 27.3.1), causing a single stock simulator to consume **8,737 MB idle / 9,197 MB post-app**. Pre-boot slimming reduces that to **2,412 MB idle / 2,779 MB post-app (-72% / -6.3 GB per sim)** in `slim` mode and **2,819 MB idle / 3,226 MB post-app (-68%)** in `auto` mode. `mote doctor` (`ios-dyld-cache`) automatically detects both missing simulator dyld shared caches (printing the exact `xcrun simctl runtime dyld_shared_cache update <runtime>` fix) and unshared `__DATA_CONST` hosts.

## Hardware & Software Versions

| Component | Version / Spec |
|---|---|
| Host machine | Apple M4 Mac mini, 32 GB RAM |
| iOS simulator | iOS 26.4 · `iPhone 17 Pro` |
| Android emulator | Android API 36 · `Pixel 8` |
| `mote` | `0.1.0` (warm) |
| `mobile-mcp` | `1.0.23` |
| `agent-device` | `0.22.10` |
| `Maestro` | `2.14.0` |

## Fairness Methodology

Every benchmark run followed the same strict rules so the numbers reflect real end-to-end driving speed rather than startup noise or skipped checks:

1. **Pre-warmed before `t = 0.0s`:** Daemons, simulator/emulator sessions, and tool runners were initialized and warmed before the stopwatch started.
2. **Identical visible stock Home Screen:** Every flow began and ended on the same visible stock Home Screen for both iOS and Android.
3. **Hard start, middle, and end assertions:** Each flow verified real UI state at the start, during intermediate steps (e.g., all 3 entered Contact fields verified, Maps search/pan completed), and upon returning Home. A run only counts as passed if every assertion succeeds.
4. **Stock apps only:** Zero private apps, zero custom test harnesses injected into the target apps, and zero secrets or credentials required.

## Reproduce or Add New Flows

Check CLI/API/MCP parity before running live comparisons:

```bash
./motex conformance --check-parity
```

Run the comparison benchmark harness on your Mac:

```bash
python3 scripts/bench-compare.py --platform all --runs 3 --out /tmp/bench-results.json
```

Useful flags for `scripts/bench-compare.py`:

- `--platform ios|android|all` — select target platform(s)
- `--runs <n>` — number of sequential runs per tool per platform (default: `3`)
- `--tools <list>` — comma-separated subset of tools to benchmark
- `--mote-bin`, `--agent-device-bin`, `--mobile-mcp-bin`, `--maestro-bin` — override binary paths
- `--ios-device`, `--android-avd`, `--android-tap-label` — override target device/flow labels
- `--json` / `--out <path>` — print or write machine-readable JSON timings

Render a side-by-side comparison video from a `timings.json` artifact (enforcing that every tool recording starts on a visible, non-black frame):

```bash
python3 scripts/render-bench-video.py \
  --timings /path/to/timings.json \
  --out /tmp/bench-compare.mp4 \
  --title "iOS Agent Loop Benchmark" \
  --require-non-black-start
```

When adding a new flow:

1. Use only stock OS apps (Settings, Contacts, Maps, Clock, etc.) so anyone can reproduce the run without private builds or credentials.
2. Start and end on the visible stock Home Screen.
3. Include hard start, middle, and end state assertions so failed steps cannot silently pass.
4. Pre-warm every tool before `t = 0.0s` and render videos with `--require-non-black-start`.
