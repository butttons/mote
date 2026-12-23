#!/usr/bin/env python3
"""Self-contained, zero-dependency multi-tool mobile automation benchmark.

Compares mote (warm pool & cold clone), agent-device, @mobilenext/mobile-mcp,
and Maestro head-to-head on built-in Settings apps (com.apple.Preferences on iOS,
com.android.settings on Android) with zero secrets and zero private apps.

Python 3 standard library only.

Usage:
  python3 scripts/bench-compare.py --platform all --runs 3
  python3 scripts/bench-compare.py --platform ios --runs 1 --tools mote-warm,mote-cold
  python3 scripts/bench-compare.py --platform all --runs 3 --mote-url http://127.0.0.1:6080 --json --out /tmp/bench-compare-results.json
"""
from __future__ import annotations

import argparse
import json
import os
import platform
import re
import shutil
import statistics
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
from datetime import datetime, timezone
from typing import Any

DEFAULT_TOOLS = ["mote-warm", "mote-cold", "agent-device", "mobile-mcp", "maestro"]
IOS_APP = "com.apple.Preferences"
ANDROID_APP = "com.android.settings"


def run_cmd(
    cmd: list[str],
    timeout: int = 180,
    env: dict[str, str] | None = None,
    check: bool = True,
    cwd: str | None = None,
) -> tuple[float, subprocess.CompletedProcess[str]]:
    t0 = time.perf_counter()
    proc = subprocess.run(
        cmd,
        capture_output=True,
        text=True,
        timeout=timeout,
        env=env,
        cwd=cwd,
    )
    elapsed_ms = (time.perf_counter() - t0) * 1000.0
    if check and proc.returncode != 0:
        raise RuntimeError(
            f"command failed ({proc.returncode}): {' '.join(cmd)}\n"
            f"stdout: {proc.stdout.strip()[:600]}\n"
            f"stderr: {proc.stderr.strip()[:600]}"
        )
    return elapsed_ms, proc


def fmt_ms(ms: float | None) -> str:
    if ms is None:
        return "—"
    if ms >= 1000.0:
        return f"{ms / 1000.0:.2f}s"
    return f"{ms:.0f}ms"


def summarize_values(values: list[float]) -> dict[str, float] | None:
    if not values:
        return None
    return {
        "n": len(values),
        "median": round(statistics.median(values), 1),
        "min": round(min(values), 1),
        "max": round(max(values), 1),
    }


def fmt_stat(stat: dict[str, float] | None) -> str:
    if not stat:
        return "—"
    med = fmt_ms(stat["median"])
    if stat["n"] <= 1:
        return f"**{med}**"
    return f"**{med}** ({fmt_ms(stat['min'])}–{fmt_ms(stat['max'])})"


def fmt_bytes(b: int | None) -> str:
    if b is None or b <= 0:
        return "—"
    if b >= 1024:
        return f"{b / 1024:.1f} KB"
    return f"{b} B"


def resolve_tool_bin(name: str, explicit: str | None, extra_paths: list[str]) -> str | None:
    if explicit:
        return explicit if os.path.isfile(explicit) and os.access(explicit, os.X_OK) else None
    found = shutil.which(name)
    if found:
        return found
    for p in extra_paths:
        if os.path.isfile(p) and os.access(p, os.X_OK):
            return p
    return None


def probe_version(cmd: list[str]) -> str | None:
    try:
        _, proc = run_cmd(cmd, timeout=20, check=False)
        out = (proc.stdout or proc.stderr or "").strip()
        if out:
            return out.splitlines()[0].strip()
    except Exception:
        pass
    return None


def detect_ios_target(preferred: str | None = None) -> tuple[str | None, str | None, str | None]:
    """Return (device_name, udid, runtime_label) excluding mote warm/template devices."""
    try:
        _, r_proc = run_cmd(["xcrun", "simctl", "list", "runtimes", "available", "-j"], timeout=20)
        runtimes = json.loads(r_proc.stdout).get("runtimes", [])
        ios_runtimes = [r for r in runtimes if "iOS" in r.get("name", "")]
        runtime_label = None
        runtime_id = None
        if ios_runtimes:
            rt = ios_runtimes[-1]
            runtime_label = f"{rt.get('name')} ({rt.get('buildversion', '')})".strip()
            runtime_id = rt.get("identifier")

        _, d_proc = run_cmd(["xcrun", "simctl", "list", "devices", "available", "-j"], timeout=20)
        devices_by_rt = json.loads(d_proc.stdout).get("devices", {})
        candidates: list[dict[str, Any]] = []
        if runtime_id and runtime_id in devices_by_rt:
            candidates = devices_by_rt[runtime_id]
        else:
            for dlist in devices_by_rt.values():
                candidates.extend(dlist)

        filtered = [
            d for d in candidates
            if d.get("isAvailable", True)
            and not str(d.get("name", "")).startswith("mote-warm")
            and not str(d.get("name", "")).startswith("mote-template")
            and "iPhone" in str(d.get("name", ""))
        ]
        if preferred:
            for d in filtered:
                if d.get("name") == preferred or d.get("udid") == preferred:
                    return d.get("name"), d.get("udid"), runtime_label
        for d in filtered:
            if d.get("name") == "iPhone 17 Pro":
                return d.get("name"), d.get("udid"), runtime_label
        if filtered:
            d = filtered[0]
            return d.get("name"), d.get("udid"), runtime_label
    except Exception:
        pass
    return None, None, None


def detect_android_target(preferred: str | None = None) -> tuple[str | None, str | None]:
    """Return (avd_name, api_label)."""
    if not shutil.which("emulator"):
        return None, None
    try:
        _, proc = run_cmd(["emulator", "-list-avds"], timeout=20)
        avds = [line.strip() for line in proc.stdout.splitlines() if line.strip()]
        if not avds:
            return None, None
        avd = preferred if preferred and preferred in avds else avds[0]
        api_label = None
        cfg_path = os.path.expanduser(f"~/.android/avd/{avd}.avd/config.ini")
        if os.path.isfile(cfg_path):
            with open(cfg_path, "r", encoding="utf-8", errors="replace") as f:
                for line in f:
                    if line.startswith("image.sysdir.1="):
                        val = line.split("=", 1)[1].strip()
                        m = re.search(r"android-(\d+)", val)
                        if m:
                            api_label = f"API {m.group(1)}"
                        break
        return avd, api_label
    except Exception:
        return None, None


def list_booted_mote_warm_sims() -> list[str]:
    try:
        _, proc = run_cmd(["xcrun", "simctl", "list", "devices", "booted", "-j"], timeout=20, check=False)
        data = json.loads(proc.stdout)
        found: list[str] = []
        for dlist in data.get("devices", {}).values():
            for d in dlist:
                if str(d.get("name", "")).startswith("mote-warm"):
                    found.append(str(d.get("udid", "")))
        return found
    except Exception:
        return []


def wait_for_warm_pool(mote_url: str | None = None, platform_name: str = "ios", timeout_s: int = 90) -> bool:
    deadline = time.time() + timeout_s
    while time.time() < deadline:
        if mote_url:
            health = check_mote_health(mote_url)
            if isinstance(health, dict):
                warm_sims = health.get("warmSims")
                if isinstance(warm_sims, list) and any(
                    isinstance(w, dict) and w.get("platform") == platform_name for w in warm_sims
                ):
                    return True
        elif list_booted_mote_warm_sims():
            return True
        time.sleep(1.0)
    return False


def wait_for_ios_shutdown(udid: str, timeout_s: int = 30) -> None:
    run_cmd(["xcrun", "simctl", "shutdown", udid], timeout=30, check=False)
    deadline = time.time() + timeout_s
    while time.time() < deadline:
        try:
            _, proc = run_cmd(["xcrun", "simctl", "list", "devices", "booted", "-j"], timeout=15, check=False)
            data = json.loads(proc.stdout)
            booted = any(
                d.get("udid") == udid
                for dlist in data.get("devices", {}).values()
                for d in dlist
            )
            if not booted:
                return
        except Exception:
            return
        time.sleep(0.5)


def boot_ios_sim(udid: str, timeout_s: int = 120) -> float:
    t0 = time.perf_counter()
    run_cmd(["xcrun", "simctl", "boot", udid], timeout=60, check=False)
    run_cmd(["xcrun", "simctl", "bootstatus", udid, "-b"], timeout=timeout_s)
    return (time.perf_counter() - t0) * 1000.0


def list_android_emulators() -> list[str]:
    _, proc = run_cmd(["adb", "devices"], timeout=15, check=False)
    serials: list[str] = []
    for line in proc.stdout.splitlines()[1:]:
        parts = line.strip().split()
        if len(parts) >= 2 and parts[0].startswith("emulator-") and parts[1] == "device":
            serials.append(parts[0])
    return serials


def list_all_android_emu_serials() -> list[str]:
    _, proc = run_cmd(["adb", "devices"], timeout=15, check=False)
    serials: list[str] = []
    for line in proc.stdout.splitlines()[1:]:
        parts = line.strip().split()
        if len(parts) >= 1 and parts[0].startswith("emulator-"):
            serials.append(parts[0])
    return serials


def stop_android_emulators(serial: str | None = None, timeout_s: int = 30) -> None:
    targets = [serial] if serial else list_all_android_emu_serials()
    for s in targets:
        if s:
            run_cmd(["adb", "-s", s, "emu", "kill"], timeout=15, check=False)
    deadline = time.time() + timeout_s
    while time.time() < deadline:
        remaining = list_all_android_emu_serials()
        if serial:
            if serial not in remaining:
                time.sleep(2.0)
                return
        elif not remaining:
            time.sleep(2.0)
            return
        time.sleep(0.5)


def boot_android_emu(avd: str, timeout_s: int = 210) -> tuple[float, str, subprocess.Popen[str]]:
    before = set(list_all_android_emu_serials())
    err_log = tempfile.NamedTemporaryFile(prefix="mote-bench-emu-", suffix=".log", delete=False)
    err_path = err_log.name
    t0 = time.perf_counter()
    proc = subprocess.Popen(
        [
            "emulator",
            "-avd", avd,
            "-no-window",
            "-no-audio",
            "-no-boot-anim",
            "-no-snapshot-save",
            "-gpu", "swiftshader_indirect",
        ],
        stdout=subprocess.DEVNULL,
        stderr=err_log,
        text=True,
    )
    deadline = time.time() + timeout_s
    serial: str | None = None
    while time.time() < deadline:
        if proc.poll() is not None:
            err_log.close()
            try:
                detail = open(err_path, "r", encoding="utf-8", errors="replace").read().strip()[-500:]
            except Exception:
                detail = ""
            raise RuntimeError(f"Android emulator exited early with code {proc.returncode}: {detail}")
        current = [s for s in list_android_emulators() if s not in before]
        if current:
            serial = current[0]
            _, p = run_cmd(["adb", "-s", serial, "shell", "getprop", "sys.boot_completed"], timeout=10, check=False)
            if p.stdout.strip() == "1":
                _, p2 = run_cmd(["adb", "-s", serial, "shell", "getprop", "init.svc.bootanim"], timeout=10, check=False)
                if p2.stdout.strip() in ("stopped", ""):
                    err_log.close()
                    try:
                        os.unlink(err_path)
                    except OSError:
                        pass
                    elapsed_ms = (time.perf_counter() - t0) * 1000.0
                    return elapsed_ms, serial, proc
        time.sleep(1.0)
    err_log.close()
    try:
        detail = open(err_path, "r", encoding="utf-8", errors="replace").read().strip()[-500:]
        os.unlink(err_path)
    except Exception:
        detail = ""
    try:
        proc.terminate()
    except Exception:
        pass
    raise RuntimeError(f"Timed out waiting for Android emulator {avd} to boot (serial={serial}, stderr={detail})")


def check_mote_health(mote_url: str) -> dict[str, Any] | None:
    url = mote_url.rstrip("/") + "/api/health"
    try:
        req = urllib.request.Request(url, method="GET")
        with urllib.request.urlopen(req, timeout=5) as resp:
            return json.loads(resp.read().decode("utf-8"))
    except (urllib.error.URLError, json.JSONDecodeError, TimeoutError):
        return None


def make_mote_env(mote_url: str) -> dict[str, str]:
    env = os.environ.copy()
    env["MOTE_URL"] = mote_url
    return env


def run_mote_once(
    mote_bin: str,
    mote_url: str,
    plat: str,
    warm: bool,
    android_tap_label: str,
    run_idx: int,
    tmpdir: str,
) -> dict[str, Any]:
    env = make_mote_env(mote_url)
    app_id = IOS_APP if plat == "ios" else ANDROID_APP
    steps: dict[str, float] = {}
    session_id = ""
    warm_hit: bool | None = None
    snapshot_bytes: int | None = None
    screenshot_bytes: int | None = None
    run_t0 = time.perf_counter()

    if warm:
        wait_for_warm_pool(mote_url=mote_url, platform_name=plat, timeout_s=90)

    def mrun(args: list[str], timeout: int = 180) -> tuple[float, dict[str, Any], str]:
        w, proc = run_cmd([mote_bin] + args, timeout=timeout, env=env)
        raw = proc.stdout.strip()
        data: dict[str, Any] = {}
        if raw:
            try:
                parsed = json.loads(raw)
                if isinstance(parsed, dict):
                    data = parsed
            except json.JSONDecodeError:
                pass
        return w, data, raw

    try:
        run_name = f"bench-{'warm' if warm else 'cold'}-{plat}-{int(time.time())}-{run_idx}"
        lease_args = ["lease", "--platform", plat, "--name", run_name, "--no-record", "--json"]
        if not warm:
            lease_args.insert(-1, "--no-pool")
        w, lease_data, _ = mrun(lease_args, timeout=240)
        steps["boot"] = round(w, 1)
        session_id = str(lease_data.get("sessionId") or lease_data.get("id") or "")
        if not session_id:
            raise RuntimeError(f"lease returned no sessionId: {lease_data}")
        if warm:
            if "poolHit" in lease_data:
                warm_hit = bool(lease_data.get("poolHit"))
            elif "fromWarmPool" in lease_data:
                warm_hit = bool(lease_data.get("fromWarmPool"))
            else:
                warm_hit = bool(lease_data.get("resumed") or lease_data.get("warmPool"))

        w, _, _ = mrun(["open", session_id, app_id, "--json"], timeout=60)
        steps["open"] = round(w, 1)

        # Wait briefly for app UI to render before snapshot
        time.sleep(0.5 if plat == "ios" else 1.0)

        w, _, raw_snap = mrun(["snapshot", session_id, "--json"], timeout=60)
        steps["snapshot"] = round(w, 1)
        snapshot_bytes = len(raw_snap.encode("utf-8"))

        if plat == "ios":
            w, _, _ = mrun(["tap", session_id, "General", "--settle", "--json"], timeout=60)
            steps["tap1"] = round(w, 1)
            w, _, _ = mrun(["tap", session_id, "About", "--settle", "--json"], timeout=60)
            steps["tap2"] = round(w, 1)
        else:
            w, _, _ = mrun(["tap", session_id, android_tap_label, "--settle", "--json"], timeout=60)
            steps["tap1"] = round(w, 1)

        w, _, _ = mrun(["scroll", session_id, "down", "--json"], timeout=60)
        steps["scroll"] = round(w, 1)

        shot_path = os.path.join(tmpdir, f"mote-{'warm' if warm else 'cold'}-{plat}-{run_idx}.png")
        w, _, _ = mrun(["screenshot", session_id, "--out", shot_path, "--json"], timeout=60)
        steps["screenshot"] = round(w, 1)
        if os.path.isfile(shot_path):
            screenshot_bytes = os.path.getsize(shot_path)

        w, _, _ = mrun(["home", session_id, "--json"], timeout=30)
        steps["home"] = round(w, 1)
    finally:
        if session_id:
            try:
                w, _, _ = mrun(["stop", session_id, "--json"], timeout=90)
                steps["teardown"] = round(w, 1)
            except Exception as exc:
                print(f"  warning: failed to stop {session_id}: {exc}", file=sys.stderr)

    active_keys = [k for k in ("open", "snapshot", "tap1", "tap2", "scroll", "screenshot", "home") if k in steps]
    total_ms = (time.perf_counter() - run_t0) * 1000.0
    out: dict[str, Any] = {
        "steps_ms": steps,
        "active_ms": round(sum(steps[k] for k in active_keys), 1),
        "total_ms": round(total_ms, 1),
        "snapshot_bytes": snapshot_bytes,
        "screenshot_bytes": screenshot_bytes,
    }
    if warm_hit is not None:
        out["warm_pool_hit"] = warm_hit
    return out


def run_agent_device_once(
    ad_bin: str,
    plat: str,
    ios_udid: str | None,
    ios_name: str | None,
    android_avd: str | None,
    android_tap_label: str,
    run_idx: int,
    tmpdir: str,
) -> dict[str, Any]:
    app_id = IOS_APP if plat == "ios" else ANDROID_APP
    steps: dict[str, float] = {}
    snapshot_bytes: int | None = None
    screenshot_bytes: int | None = None
    run_t0 = time.perf_counter()
    emu_proc: subprocess.Popen[str] | None = None
    emu_serial: str | None = None

    def ad_run(args: list[str], timeout: int = 120, check: bool = True) -> tuple[float, subprocess.CompletedProcess[str]]:
        return run_cmd([ad_bin] + args, timeout=timeout, check=check)

    try:
        # Boot cleanly ourselves for Android or iOS? Using explicit target keeps us away from mote-warm sims!
        if plat == "ios":
            assert ios_udid
            steps["boot"] = round(boot_ios_sim(ios_udid, timeout_s=150), 1)
            device_args = ["--platform", "ios", "--udid", ios_udid]
        else:
            assert android_avd
            boot_ms, emu_serial, emu_proc = boot_android_emu(android_avd, timeout_s=180)
            steps["boot"] = round(boot_ms, 1)
            device_args = ["--platform", "android", "--serial", emu_serial]

        w, _ = ad_run(["open", app_id, "--no-snapshot"] + device_args, timeout=90)
        steps["open"] = round(w, 1)
        time.sleep(0.5 if plat == "ios" else 1.0)

        w, snap_proc = ad_run(["snapshot", "--json"], timeout=90)
        steps["snapshot"] = round(w, 1)
        snapshot_bytes = len(snap_proc.stdout.encode("utf-8"))

        if plat == "ios":
            w, _ = ad_run(["press", 'label="General"', "--settle"], timeout=60)
            steps["tap1"] = round(w, 1)
            w, _ = ad_run(["press", 'label="About"', "--settle"], timeout=60)
            steps["tap2"] = round(w, 1)
        else:
            w, _ = ad_run(["press", f'text="{android_tap_label}"', "--settle"], timeout=60)
            steps["tap1"] = round(w, 1)

        w, _ = ad_run(["scroll", "down"], timeout=60)
        steps["scroll"] = round(w, 1)

        shot_path = os.path.join(tmpdir, f"agent-device-{plat}-{run_idx}.png")
        w, _ = ad_run(["screenshot", "--out", shot_path], timeout=60)
        steps["screenshot"] = round(w, 1)
        if os.path.isfile(shot_path):
            screenshot_bytes = os.path.getsize(shot_path)

        w, _ = ad_run(["home"], timeout=30)
        steps["home"] = round(w, 1)
    finally:
        td_t0 = time.perf_counter()
        try:
            ad_run(["close", "--shutdown"], timeout=60, check=False)
        except Exception:
            pass
        if plat == "ios" and ios_udid:
            wait_for_ios_shutdown(ios_udid, timeout_s=30)
        elif plat == "android":
            stop_android_emulators(emu_serial, timeout_s=30)
            if emu_proc and emu_proc.poll() is None:
                try:
                    emu_proc.terminate()
                    emu_proc.wait(timeout=5)
                except Exception:
                    pass
        steps["teardown"] = round((time.perf_counter() - td_t0) * 1000.0, 1)

    active_keys = [k for k in ("open", "snapshot", "tap1", "tap2", "scroll", "screenshot", "home") if k in steps]
    total_ms = (time.perf_counter() - run_t0) * 1000.0
    return {
        "steps_ms": steps,
        "active_ms": round(sum(steps[k] for k in active_keys), 1),
        "total_ms": round(total_ms, 1),
        "snapshot_bytes": snapshot_bytes,
        "screenshot_bytes": screenshot_bytes,
    }


class McpStdioClient:
    """Minimal stdio JSON-RPC 2.0 client for MCP servers."""

    def __init__(self, cmd: list[str]):
        self.proc = subprocess.Popen(
            cmd,
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
        )
        self._id = 0

    def _send(self, obj: dict[str, Any]) -> None:
        assert self.proc.stdin is not None
        self.proc.stdin.write(json.dumps(obj) + "\n")
        self.proc.stdin.flush()

    def _recv_for_id(self, want_id: int, timeout: float = 90.0) -> dict[str, Any]:
        assert self.proc.stdout is not None
        deadline = time.time() + timeout
        while time.time() < deadline:
            line = self.proc.stdout.readline()
            if not line:
                err = ""
                if self.proc.stderr is not None:
                    err = self.proc.stderr.read()[:500]
                raise RuntimeError(f"MCP server closed stdout unexpectedly. stderr: {err}")
            line = line.strip()
            if not line:
                continue
            try:
                msg = json.loads(line)
            except json.JSONDecodeError:
                continue
            if msg.get("id") == want_id:
                return msg
        raise RuntimeError(f"Timed out waiting for MCP response id={want_id}")

    def initialize(self) -> dict[str, Any]:
        self._id += 1
        req_id = self._id
        self._send({
            "jsonrpc": "2.0",
            "id": req_id,
            "method": "initialize",
            "params": {
                "protocolVersion": "2024-11-05",
                "capabilities": {},
                "clientInfo": {"name": "mote-bench-compare", "version": "1.0"},
            },
        })
        resp = self._recv_for_id(req_id, timeout=30.0)
        self._send({"jsonrpc": "2.0", "method": "notifications/initialized"})
        return resp

    def call_tool(self, name: str, arguments: dict[str, Any], timeout: float = 90.0) -> tuple[float, dict[str, Any], str]:
        self._id += 1
        req_id = self._id
        t0 = time.perf_counter()
        self._send({
            "jsonrpc": "2.0",
            "id": req_id,
            "method": "tools/call",
            "params": {"name": name, "arguments": arguments},
        })
        resp = self._recv_for_id(req_id, timeout=timeout)
        elapsed_ms = (time.perf_counter() - t0) * 1000.0
        if "error" in resp:
            raise RuntimeError(f"MCP tool {name} RPC error: {resp['error']}")
        result = resp.get("result") or {}
        texts = [
            str(c.get("text", ""))
            for c in (result.get("content") or [])
            if isinstance(c, dict) and c.get("type") == "text"
        ]
        joined = "\n".join(texts)
        if result.get("isError"):
            raise RuntimeError(f"MCP tool {name} returned error: {joined[:500]}")
        return elapsed_ms, result, joined

    def close(self) -> None:
        try:
            self.proc.terminate()
            self.proc.wait(timeout=5)
        except Exception:
            try:
                self.proc.kill()
            except Exception:
                pass


def find_mobile_mcp_target(elements_text: str, label: str) -> tuple[int | None, int | None, str | None]:
    """Find (x, y, ref) matching label from mobile_list_elements_on_screen text output."""
    target_lower = label.lower()
    # Format may be JSON array/dict or lines with ref/label/text/coordinates
    try:
        parsed = json.loads(elements_text)
        items = parsed if isinstance(parsed, list) else parsed.get("elements", [])
        if isinstance(items, list):
            for el in items:
                if not isinstance(el, dict):
                    continue
                hay = " ".join(str(el.get(k, "")) for k in ("label", "text", "name", "value", "identifier")).lower()
                if target_lower in hay:
                    ref = str(el["ref"]) if el.get("ref") else None
                    coords = el.get("coordinates") or el.get("frame") or el.get("rect")
                    if isinstance(coords, dict):
                        x = coords.get("x")
                        y = coords.get("y")
                        w = coords.get("width", 0) or 0
                        h = coords.get("height", 0) or 0
                        if isinstance(x, (int, float)) and isinstance(y, (int, float)):
                            return int(x + w / 2), int(y + h / 2), ref
                    return None, None, ref
    except Exception:
        pass

    # Fallback: parse line-by-line (e.g. "- @e3 Button \"General\" (x: 10, y: 20, w: 300, h: 44)" or YAML/text)
    for line in elements_text.splitlines():
        if target_lower not in line.lower():
            continue
        m_ref = re.search(r"(@?e\d+)", line)
        ref = m_ref.group(1) if m_ref else None
        m_xywh = re.search(r"x[:=]\s*(\d+)[,\s]+y[:=]\s*(\d+)(?:[,\s]+(?:w|width)[:=]\s*(\d+)[,\s]+(?:h|height)[:=]\s*(\d+))?", line)
        if m_xywh:
            x = int(m_xywh.group(1))
            y = int(m_xywh.group(2))
            w = int(m_xywh.group(3) or 0)
            h = int(m_xywh.group(4) or 0)
            return x + w // 2, y + h // 2, ref
        m_pair = re.search(r"\((\d+)\s*,\s*(\d+)\)", line)
        if m_pair:
            return int(m_pair.group(1)), int(m_pair.group(2)), ref
        if ref:
            return None, None, ref
    return None, None, None


def run_mobile_mcp_once(
    mcp_bin: str,
    plat: str,
    ios_udid: str | None,
    android_avd: str | None,
    android_tap_label: str,
    run_idx: int,
    tmpdir: str,
) -> dict[str, Any]:
    app_id = IOS_APP if plat == "ios" else ANDROID_APP
    steps: dict[str, float] = {}
    snapshot_bytes: int | None = None
    screenshot_bytes: int | None = None
    run_t0 = time.perf_counter()
    emu_proc: subprocess.Popen[str] | None = None
    emu_serial: str | None = None
    client: McpStdioClient | None = None

    try:
        if plat == "ios":
            assert ios_udid
            steps["boot"] = round(boot_ios_sim(ios_udid, timeout_s=150), 1)
            device_id = ios_udid
        else:
            assert android_avd
            boot_ms, emu_serial, emu_proc = boot_android_emu(android_avd, timeout_s=180)
            steps["boot"] = round(boot_ms, 1)
            device_id = emu_serial

        client = McpStdioClient([mcp_bin])
        client.initialize()

        # Resolve the exact device id mobile-mcp expects (retry briefly after boot)
        resolved_device_id = device_id
        if plat == "android":
            discover_deadline = time.time() + 15.0
            found_id: str | None = None
            while time.time() < discover_deadline:
                try:
                    _, _, dev_text = client.call_tool("mobile_list_available_devices", {})
                    dev_data = json.loads(dev_text)
                    devices = dev_data.get("devices") if isinstance(dev_data, dict) else []
                    for d in devices:
                        if d.get("platform") == "android" and d.get("state") == "online":
                            if d.get("id") == device_id or d.get("name") == android_avd:
                                found_id = str(d.get("id"))
                                break
                    if not found_id:
                        for d in devices:
                            if d.get("platform") == "android" and d.get("state") == "online":
                                found_id = str(d.get("id"))
                                break
                    if found_id:
                        break
                except Exception:
                    pass
                time.sleep(1.0)
            if found_id:
                resolved_device_id = found_id

        device_id = resolved_device_id

        w, _, _ = client.call_tool("mobile_launch_app", {"device": device_id, "packageName": app_id})
        steps["open"] = round(w, 1)
        time.sleep(0.5 if plat == "ios" else 1.0)

        w, _, elems_text = client.call_tool("mobile_list_elements_on_screen", {"device": device_id})
        steps["snapshot"] = round(w, 1)
        snapshot_bytes = len(elems_text.encode("utf-8"))

        def tap_label(lbl: str, current_text: str) -> tuple[float, str]:
            x, y, ref = find_mobile_mcp_target(current_text, lbl)
            if ref is None and x is None:
                raise RuntimeError(f"mobile-mcp: could not find '{lbl}' in snapshot ({len(current_text)} chars): {current_text[:300]}")
            args: dict[str, Any] = {"device": device_id}
            if x is not None and y is not None:
                args["x"] = x
                args["y"] = y
            if ref is not None:
                args["ref"] = ref
            tw, _, _ = client.call_tool("mobile_click_on_screen_at_coordinates", args)
            return tw, current_text

        if plat == "ios":
            w, _ = tap_label("General", elems_text)
            steps["tap1"] = round(w, 1)
            time.sleep(0.5)
            _, _, elems2 = client.call_tool("mobile_list_elements_on_screen", {"device": device_id})
            w, _ = tap_label("About", elems2)
            steps["tap2"] = round(w, 1)
        else:
            w, _ = tap_label(android_tap_label, elems_text)
            steps["tap1"] = round(w, 1)

        w, _, _ = client.call_tool("mobile_swipe_on_screen", {"device": device_id, "direction": "up"})
        steps["scroll"] = round(w, 1)

        shot_path = os.path.join(tmpdir, f"mobile-mcp-{plat}-{run_idx}.png")
        w, _, _ = client.call_tool("mobile_save_screenshot", {"device": device_id, "saveTo": shot_path})
        steps["screenshot"] = round(w, 1)
        if os.path.isfile(shot_path):
            screenshot_bytes = os.path.getsize(shot_path)

        w, _, _ = client.call_tool("mobile_press_button", {"device": device_id, "button": "HOME"})
        steps["home"] = round(w, 1)
    finally:
        td_t0 = time.perf_counter()
        if client is not None:
            client.close()
        if plat == "ios" and ios_udid:
            wait_for_ios_shutdown(ios_udid, timeout_s=30)
        elif plat == "android":
            stop_android_emulators(emu_serial, timeout_s=30)
            if emu_proc and emu_proc.poll() is None:
                try:
                    emu_proc.terminate()
                    emu_proc.wait(timeout=5)
                except Exception:
                    pass
        steps["teardown"] = round((time.perf_counter() - td_t0) * 1000.0, 1)

    active_keys = [k for k in ("open", "snapshot", "tap1", "tap2", "scroll", "screenshot", "home") if k in steps]
    total_ms = (time.perf_counter() - run_t0) * 1000.0
    return {
        "steps_ms": steps,
        "active_ms": round(sum(steps[k] for k in active_keys), 1),
        "total_ms": round(total_ms, 1),
        "snapshot_bytes": snapshot_bytes,
        "screenshot_bytes": screenshot_bytes,
    }


def run_maestro_once(
    maestro_bin: str,
    plat: str,
    ios_udid: str | None,
    android_avd: str | None,
    android_tap_label: str,
    run_idx: int,
    tmpdir: str,
) -> dict[str, Any]:
    app_id = IOS_APP if plat == "ios" else ANDROID_APP
    steps: dict[str, float] = {}
    screenshot_bytes: int | None = None
    run_t0 = time.perf_counter()
    emu_proc: subprocess.Popen[str] | None = None
    emu_serial: str | None = None

    try:
        if plat == "ios":
            assert ios_udid
            steps["boot"] = round(boot_ios_sim(ios_udid, timeout_s=150), 1)
            device_id = ios_udid
        else:
            assert android_avd
            boot_ms, emu_serial, emu_proc = boot_android_emu(android_avd, timeout_s=180)
            steps["boot"] = round(boot_ms, 1)
            device_id = emu_serial

        shot_name = f"maestro-{plat}-{run_idx}"
        shot_base = os.path.join(tmpdir, shot_name)
        if plat == "ios":
            flow = "\n".join([
                f"appId: {app_id}",
                "---",
                "- launchApp",
                '- tapOn: "General"',
                '- tapOn: "About"',
                "- scroll",
                f"- takeScreenshot: {shot_name}",
                "- pressKey: Home",
                "",
            ])
        else:
            flow = "\n".join([
                f"appId: {app_id}",
                "---",
                "- launchApp",
                f'- tapOn: "{android_tap_label}"',
                "- scroll",
                f"- takeScreenshot: {shot_name}",
                "- pressKey: Home",
                "",
            ])
        flow_path = os.path.join(tmpdir, f"flow-{plat}-{run_idx}.yaml")
        with open(flow_path, "w", encoding="utf-8") as f:
            f.write(flow)

        w, _ = run_cmd([maestro_bin, "--device", device_id, "test", flow_path], timeout=180, cwd=tmpdir)
        steps["flow"] = round(w, 1)

        if os.path.isfile(shot_base + ".png"):
            screenshot_bytes = os.path.getsize(shot_base + ".png")
        elif os.path.isfile(shot_base):
            screenshot_bytes = os.path.getsize(shot_base)
    finally:
        td_t0 = time.perf_counter()
        if plat == "ios" and ios_udid:
            wait_for_ios_shutdown(ios_udid, timeout_s=30)
        elif plat == "android":
            stop_android_emulators(emu_serial, timeout_s=30)
            if emu_proc and emu_proc.poll() is None:
                try:
                    emu_proc.terminate()
                    emu_proc.wait(timeout=5)
                except Exception:
                    pass
        steps["teardown"] = round((time.perf_counter() - td_t0) * 1000.0, 1)

    total_ms = (time.perf_counter() - run_t0) * 1000.0
    return {
        "steps_ms": steps,
        "active_ms": round(steps.get("flow", 0.0), 1),
        "total_ms": round(total_ms, 1),
        "snapshot_bytes": None,
        "screenshot_bytes": screenshot_bytes,
    }


def aggregate_tool_runs(runs: list[dict[str, Any]], plat: str) -> dict[str, Any]:
    ok_runs = [r for r in runs if r.get("status") == "ok"]
    fail_runs = [r for r in runs if r.get("status") != "ok"]
    step_keys = ["boot", "open", "snapshot", "tap1", "tap2", "scroll", "screenshot", "home", "flow", "teardown"]
    steps_summary: dict[str, Any] = {}
    for k in step_keys:
        vals = [float(r["steps_ms"][k]) for r in ok_runs if k in r.get("steps_ms", {})]
        if vals:
            steps_summary[k] = summarize_values(vals)

    snap_vals = [int(r["snapshot_bytes"]) for r in ok_runs if r.get("snapshot_bytes") is not None]
    warm_hits = [bool(r["warm_pool_hit"]) for r in ok_runs if "warm_pool_hit" in r]
    return {
        "platform": plat,
        "passed": len(ok_runs),
        "failed": len(fail_runs),
        "runs": runs,
        "steps": steps_summary,
        "active_ms": summarize_values([float(r["active_ms"]) for r in ok_runs]),
        "total_ms": summarize_values([float(r["total_ms"]) for r in ok_runs]),
        "snapshot_bytes_median": int(statistics.median(snap_vals)) if snap_vals else None,
        "warm_pool_hits": f"{sum(warm_hits)}/{len(warm_hits)}" if warm_hits else None,
    }


def render_markdown_table(plat: str, plat_results: dict[str, Any], meta: dict[str, Any]) -> str:
    lines: list[str] = []
    if plat == "ios":
        lines.append(f"### iOS (`{IOS_APP}` — {meta.get('iosDevice', 'iPhone')}, {meta.get('iosRuntime', 'iOS')})")
        lines.append("")
        lines.append("| Tool | Pass | Boot/Lease | Open | Snapshot | Snap Bytes | Tap General | Tap About | Scroll | Screenshot | Home | Active Total | Teardown | Full Wall |")
        lines.append("|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|")
    else:
        lbl = meta.get("androidTapLabel", "Network & internet")
        lines.append(f"### Android (`{ANDROID_APP}` — {meta.get('androidAvd', 'AVD')}, {meta.get('androidApi', 'Android')})")
        lines.append("")
        lines.append(f"| Tool | Pass | Boot/Lease | Open | Snapshot | Snap Bytes | Tap {lbl} | Scroll | Screenshot | Home | Active Total | Teardown | Full Wall |")
        lines.append("|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|")

    for tool, data in plat_results.items():
        if data.get("skipped"):
            cols = 14 if plat == "ios" else 13
            lines.append(f"| `{tool}` | skipped | — |" + " — |" * (cols - 3))
            continue
        st = data.get("steps", {})
        passed = f"{data['passed']}/{data['passed'] + data['failed']}"
        if tool == "maestro" and "flow" in st:
            flow_str = fmt_stat(st.get("flow"))
            if plat == "ios":
                lines.append(
                    f"| `{tool}` | {passed} | {fmt_stat(st.get('boot'))} | *(flow)* | *(flow)* | — | *(flow)* | *(flow)* | *(flow)* | *(flow)* | *(flow)* | {flow_str} | {fmt_stat(st.get('teardown'))} | {fmt_stat(data.get('total_ms'))} |"
                )
            else:
                lines.append(
                    f"| `{tool}` | {passed} | {fmt_stat(st.get('boot'))} | *(flow)* | *(flow)* | — | *(flow)* | *(flow)* | *(flow)* | *(flow)* | {flow_str} | {fmt_stat(st.get('teardown'))} | {fmt_stat(data.get('total_ms'))} |"
                )
            continue
        name_cell = f"`{tool}`"
        if data.get("warm_pool_hits"):
            name_cell += f" (hit {data['warm_pool_hits']})"
        if plat == "ios":
            lines.append(
                f"| {name_cell} | {passed} | {fmt_stat(st.get('boot'))} | {fmt_stat(st.get('open'))} | "
                f"{fmt_stat(st.get('snapshot'))} | {fmt_bytes(data.get('snapshot_bytes_median'))} | "
                f"{fmt_stat(st.get('tap1'))} | {fmt_stat(st.get('tap2'))} | {fmt_stat(st.get('scroll'))} | "
                f"{fmt_stat(st.get('screenshot'))} | {fmt_stat(st.get('home'))} | {fmt_stat(data.get('active_ms'))} | "
                f"{fmt_stat(st.get('teardown'))} | {fmt_stat(data.get('total_ms'))} |"
            )
        else:
            lines.append(
                f"| {name_cell} | {passed} | {fmt_stat(st.get('boot'))} | {fmt_stat(st.get('open'))} | "
                f"{fmt_stat(st.get('snapshot'))} | {fmt_bytes(data.get('snapshot_bytes_median'))} | "
                f"{fmt_stat(st.get('tap1'))} | {fmt_stat(st.get('scroll'))} | "
                f"{fmt_stat(st.get('screenshot'))} | {fmt_stat(st.get('home'))} | {fmt_stat(data.get('active_ms'))} | "
                f"{fmt_stat(st.get('teardown'))} | {fmt_stat(data.get('total_ms'))} |"
            )
    return "\n".join(lines)


def main() -> int:
    parser = argparse.ArgumentParser(description="Multi-tool iOS & Android mobile automation benchmark.")
    parser.add_argument("--platform", choices=("ios", "android", "all"), default="all")
    parser.add_argument("--runs", type=int, default=3, help="Clean sequential runs per tool per platform (default: 3)")
    parser.add_argument("--tools", default=",".join(DEFAULT_TOOLS), help="Comma-separated tools to benchmark")
    parser.add_argument("--mote-bin", default=None, help="Path to mote binary")
    parser.add_argument("--mote-url", default="http://127.0.0.1:6080", help="Mote daemon URL")
    parser.add_argument("--agent-device-bin", default=None, help="Path to agent-device binary")
    parser.add_argument("--mobile-mcp-bin", default=None, help="Path to mcp-server-mobile binary")
    parser.add_argument("--maestro-bin", default=None, help="Path to maestro binary")
    parser.add_argument("--ios-device", default=None, help="Preferred iOS simulator name or UDID")
    parser.add_argument("--android-avd", default=None, help="Preferred Android AVD name")
    parser.add_argument("--android-tap-label", default="Network & internet", help="Top-level Android Settings item to tap")
    parser.add_argument("--json", action="store_true", help="Print JSON output to stdout")
    parser.add_argument("--out", default=None, help="Write JSON results to this file path")
    args = parser.parse_args()

    selected_tools = [t.strip() for t in args.tools.split(",") if t.strip()]
    platforms = ["ios", "android"] if args.platform == "all" else [args.platform]

    # Resolve binaries (without npx download overhead)
    mote_bin = resolve_tool_bin("mote", args.mote_bin, [os.path.expanduser("~/.local/bin/mote")])
    ad_bin = resolve_tool_bin(
        "agent-device",
        args.agent_device_bin,
        ["/tmp/bench-tools/node_modules/.bin/agent-device"],
    )
    mcp_bin = resolve_tool_bin(
        "mcp-server-mobile",
        args.mobile_mcp_bin,
        ["/tmp/bench-tools/node_modules/.bin/mcp-server-mobile"],
    )
    maestro_bin = resolve_tool_bin(
        "maestro",
        args.maestro_bin,
        [os.path.expanduser("~/.local/bin/maestro"), os.path.expanduser("~/.maestro/bin/maestro")],
    )

    # Detect mobile-mcp package version
    mcp_version = None
    if mcp_bin:
        pkg_candidate = os.path.join(os.path.dirname(mcp_bin), "..", "@mobilenext", "mobile-mcp", "package.json")
        if os.path.isfile(pkg_candidate):
            try:
                with open(pkg_candidate, "r", encoding="utf-8") as f:
                    mcp_version = json.load(f).get("version")
            except Exception:
                pass
        if not mcp_version:
            try:
                c = McpStdioClient([mcp_bin])
                init = c.initialize()
                mcp_version = init.get("result", {}).get("serverInfo", {}).get("version")
                c.close()
            except Exception:
                pass

    # Detect hardware / OS / devices
    cpu_brand = probe_version(["sysctl", "-n", "machdep.cpu.brand_string"]) or platform.processor() or "unknown"
    macos_ver = probe_version(["sw_vers", "-productVersion"]) or platform.release()
    ios_name, ios_udid, ios_runtime = detect_ios_target(args.ios_device)
    android_avd, android_api = detect_android_target(args.android_avd)
    mote_health = check_mote_health(args.mote_url) if mote_bin else None

    meta: dict[str, Any] = {
        "timestamp": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "hardware": cpu_brand,
        "macosVersion": macos_ver,
        "arch": platform.machine(),
        "runs": args.runs,
        "moteUrl": args.mote_url,
        "iosDevice": ios_name,
        "iosUdid": ios_udid,
        "iosRuntime": ios_runtime,
        "androidAvd": android_avd,
        "androidApi": android_api,
        "androidTapLabel": args.android_tap_label,
        "toolVersions": {
            "mote": probe_version([mote_bin, "--version"]) if mote_bin else None,
            "agent-device": probe_version([ad_bin, "--version"]) if ad_bin else None,
            "@mobilenext/mobile-mcp": mcp_version,
            "maestro": probe_version([maestro_bin, "--version"]) if maestro_bin else None,
            "node": probe_version(["node", "--version"]),
        },
    }

    results: dict[str, dict[str, Any]] = {}
    notes: list[str] = []

    with tempfile.TemporaryDirectory(prefix="mote-bench-compare-") as tmpdir:
        for plat in platforms:
            plat_results: dict[str, Any] = {}
            for tool in selected_tools:
                skip_reason: str | None = None
                if tool == "mote-warm" and plat != "ios":
                    skip_reason = "warm pool is iOS-only"
                elif tool in ("mote-warm", "mote-cold"):
                    if not mote_bin:
                        skip_reason = "mote binary not found"
                    elif not mote_health:
                        skip_reason = f"mote daemon unreachable at {args.mote_url}"
                elif tool == "agent-device" and not ad_bin:
                    skip_reason = "agent-device binary not found"
                elif tool == "mobile-mcp" and not mcp_bin:
                    skip_reason = "mcp-server-mobile binary not found"
                elif tool == "maestro" and not maestro_bin:
                    skip_reason = "maestro binary not found"

                if not skip_reason:
                    if plat == "ios" and not ios_udid and tool not in ("mote-warm", "mote-cold"):
                        skip_reason = "no available non-mote iOS simulator found"
                    if plat == "android" and not android_avd and tool not in ("mote-warm", "mote-cold"):
                        skip_reason = "no Android AVD found"

                if skip_reason:
                    print(f"[{plat}] {tool}: SKIPPED ({skip_reason})", file=sys.stderr, flush=True)
                    plat_results[tool] = {"skipped": True, "reason": skip_reason}
                    notes.append(f"{plat}/{tool}: skipped ({skip_reason})")
                    continue

                print(f"[{plat}] {tool}: starting {args.runs} run(s)...", file=sys.stderr, flush=True)
                runs: list[dict[str, Any]] = []
                for r in range(1, args.runs + 1):
                    print(f"  [{plat}] {tool} run {r}/{args.runs}...", file=sys.stderr, flush=True)
                    try:
                        if tool == "mote-warm":
                            res = run_mote_once(mote_bin, args.mote_url, plat, True, args.android_tap_label, r, tmpdir)  # type: ignore[arg-type]
                        elif tool == "mote-cold":
                            res = run_mote_once(mote_bin, args.mote_url, plat, False, args.android_tap_label, r, tmpdir)  # type: ignore[arg-type]
                        elif tool == "agent-device":
                            res = run_agent_device_once(ad_bin, plat, ios_udid, ios_name, android_avd, args.android_tap_label, r, tmpdir)  # type: ignore[arg-type]
                        elif tool == "mobile-mcp":
                            res = run_mobile_mcp_once(mcp_bin, plat, ios_udid, android_avd, args.android_tap_label, r, tmpdir)  # type: ignore[arg-type]
                        elif tool == "maestro":
                            res = run_maestro_once(maestro_bin, plat, ios_udid, android_avd, args.android_tap_label, r, tmpdir)  # type: ignore[arg-type]
                        else:
                            raise RuntimeError(f"unknown tool: {tool}")
                        res["run"] = r
                        res["status"] = "ok"
                        runs.append(res)
                        print(
                            f"    ok: active={fmt_ms(res['active_ms'])}, boot={fmt_ms(res['steps_ms'].get('boot'))}, total={fmt_ms(res['total_ms'])}",
                            file=sys.stderr,
                            flush=True,
                        )
                    except Exception as exc:
                        err_msg = str(exc)
                        print(f"    FAILED: {err_msg[:300]}", file=sys.stderr, flush=True)
                        runs.append({"run": r, "status": "error", "error": err_msg})
                        notes.append(f"{plat}/{tool} run {r} failed: {err_msg.splitlines()[0][:180]}")

                plat_results[tool] = aggregate_tool_runs(runs, plat)
            results[plat] = plat_results

    payload = {"meta": meta, "results": results, "notes": notes}
    if args.out:
        with open(args.out, "w", encoding="utf-8") as f:
            json.dump(payload, f, indent=2)

    if args.json:
        print(json.dumps(payload, indent=2))
        return 0

    print(f"## Multi-Tool Mobile Automation Benchmark ({meta['timestamp']})")
    print()
    print(f"- **Hardware:** `{meta['hardware']}` ({meta['arch']}) · macOS `{meta['macosVersion']}` · Runs/tool: `{args.runs}`")
    v_str = ", ".join(f"`{k}` {v}" for k, v in meta["toolVersions"].items() if v)
    print(f"- **Versions:** {v_str}")
    print()
    for plat in platforms:
        print(render_markdown_table(plat, results[plat], meta))
        print()
    if notes:
        print("### Notes & Caveats")
        for n in notes:
            print(f"- {n}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
