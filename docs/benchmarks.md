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
