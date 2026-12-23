#!/usr/bin/env python3
"""End-to-end streaming, recording cleanliness, and marker-sync benchmark for mote.

Zero-setup usage for any contributor:
  # Local daemon (http://127.0.0.1:6080):
  python3 scripts/e2e-stream-bench.py

  # Remote host configured in ~/.config/mote/hosts.json (by name or URL):
  python3 scripts/e2e-stream-bench.py --host-name my-mac
  python3 scripts/e2e-stream-bench.py --url https://sim.example.com

  # Single platform, JSON output, or skip recording/ffprobe checks:
  python3 scripts/e2e-stream-bench.py --platform ios --json
  python3 scripts/e2e-stream-bench.py --no-record

Environment variables:
  MOTE_URL         Target daemon URL (default: http://127.0.0.1:6080)
  MOTE_AUTH_TOKEN  Bearer token (falls back to ~/.config/mote/hosts.json or auth-token)

Exit code 0 = all budgets passed; non-zero = regression detected.
"""
from __future__ import annotations

import argparse
import base64
import json
import os
import shutil
import socket
import ssl
import struct
import subprocess
import sys
import tempfile
import time
import urllib.parse
import urllib.request
from pathlib import Path
from typing import Any

# Committed regression budgets for loopback (127.0.0.1).
# Remote URLs still report every metric and verify MP4 cleanliness + marker sync,
# while relaxing transport RTT/first-frame budgets that depend on network hops.
BUDGETS: dict[str, dict[str, Any]] = {
    "ios": {
        "ping_p50_ms": 2.0,
        "scroll_total_kb": 400,
        "peak_bytes": 40_000,
        "first_motion_ms": 400,
        "sync_median_min_ms": -100,
        "sync_median_max_ms": 250,
    },
    "android": {
        "ping_p50_ms": 2.0,
        "scroll_total_kb": 500,
        "peak_bytes": 90_000,
        "first_motion_ms": 400,
        "sync_median_min_ms": -50,
        "sync_median_max_ms": 380,
    },
}


def _tool(name: str) -> str | None:
    found = shutil.which(name)
    if found:
        return found
    for candidate in (f"/opt/homebrew/bin/{name}", f"/usr/local/bin/{name}"):
        if os.path.isfile(candidate) and os.access(candidate, os.X_OK):
            return candidate
    return None


def _is_loopback(host: str) -> bool:
    return host in ("127.0.0.1", "localhost", "::1")


def resolve_target(args: argparse.Namespace) -> tuple[str, str | None]:
    config_dir = Path(os.environ.get("MOTE_CONFIG_DIR") or (Path.home() / ".config" / "mote"))
    hosts_file = config_dir / "hosts.json"
    token = Path(args.token_file).read_text().strip() if args.token_file else os.environ.get("MOTE_AUTH_TOKEN")
    url = args.url or os.environ.get("MOTE_URL")

    hosts: list[dict[str, Any]] = []
    if hosts_file.is_file():
        try:
            loaded = json.loads(hosts_file.read_text())
            if isinstance(loaded, list):
                hosts = loaded
        except Exception:
            pass

    if args.host_name:
        match = next((h for h in hosts if h.get("name") == args.host_name or h.get("url") == args.host_name), None)
        if not match:
            raise SystemExit(f"Host {args.host_name!r} not found in {hosts_file}")
        url = match["url"]
        token = token or match.get("token")
    elif not url:
        url = f"http://{args.host}:{args.port}"
        local_token_file = config_dir / "auth-token"
        if _is_loopback(args.host) and not token and local_token_file.is_file():
            token = local_token_file.read_text().strip()
        elif not _is_loopback(args.host) and hosts:
            match = next((h for h in hosts if args.host in str(h.get("url", ""))), None)
            if match:
                token = token or match.get("token")
    elif not token and hosts:
        match = next((h for h in hosts if str(h.get("url", "")).rstrip("/") == url.rstrip("/")), None)
        if match:
            token = match.get("token")

    return url.rstrip("/"), token


def http_json(base: str, method: str, path: str, body: dict | None = None, token: str | None = None) -> Any:
    headers = {"Content-Type": "application/json", "User-Agent": "mote-bench/0.1"}
    if token:
        headers["Authorization"] = f"Bearer {token}"
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(f"{base}{path}", data=data, headers=headers, method=method)
    with urllib.request.urlopen(req, timeout=60) as resp:
        raw = resp.read()
        return json.loads(raw) if raw else {}


def http_bytes(base: str, path: str, token: str | None = None) -> bytes:
    headers = {"User-Agent": "mote-bench/0.1"}
    if token:
        headers["Authorization"] = f"Bearer {token}"
    req = urllib.request.Request(f"{base}{path}", headers=headers)
    with urllib.request.urlopen(req, timeout=60) as resp:
        return resp.read()


class SimpleWS:
    def __init__(self, base_url: str, path: str, timeout: float = 10.0):
        parsed = urllib.parse.urlparse(base_url)
        use_tls = parsed.scheme == "https"
        host = parsed.hostname or "127.0.0.1"
        port = parsed.port or (443 if use_tls else 80)
        raw_sock = socket.create_connection((host, port), timeout=timeout)
        raw_sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
        if use_tls:
            ctx = ssl.create_default_context()
            self.sock: socket.socket = ctx.wrap_socket(raw_sock, server_hostname=host)
        else:
            self.sock = raw_sock
        key = base64.b64encode(os.urandom(16)).decode()
        host_hdr = f"{host}:{port}" if parsed.port else host
        req = (
            f"GET {path} HTTP/1.1\r\n"
            f"Host: {host_hdr}\r\n"
            f"User-Agent: mote-bench/0.1\r\n"
            f"Upgrade: websocket\r\n"
            f"Connection: Upgrade\r\n"
            f"Sec-WebSocket-Key: {key}\r\n"
            f"Sec-WebSocket-Version: 13\r\n\r\n"
        )
        self.sock.sendall(req.encode())
        resp = b""
        while b"\r\n\r\n" not in resp:
            chunk = self.sock.recv(4096)
            if not chunk:
                raise RuntimeError("WebSocket handshake EOF")
            resp += chunk
        if b"101 " not in resp.splitlines()[0]:
            raise RuntimeError(f"Unexpected WS handshake: {resp.splitlines()[0]!r}")
        self.buf = bytearray()

    def send_json(self, obj: dict) -> None:
        data = json.dumps(obj).encode()
        mask = os.urandom(4)
        hdr = bytearray([0x81])
        n = len(data)
        if n < 126:
            hdr.append(0x80 | n)
        elif n <= 0xFFFF:
            hdr.extend([0x80 | 126, (n >> 8) & 255, n & 255])
        else:
            hdr.extend([0x80 | 127] + list(struct.pack(">Q", n)))
        hdr.extend(mask)
        hdr.extend(bytes(b ^ mask[i % 4] for i, b in enumerate(data)))
        self.sock.sendall(hdr)

    def recv(self) -> tuple[int, bytes]:
        while True:
            while len(self.buf) < 2:
                chunk = self.sock.recv(65536)
                if not chunk:
                    raise EOFError("WebSocket closed")
                self.buf.extend(chunk)
            op = self.buf[0] & 0x0F
            n = self.buf[1] & 0x7F
            off = 2
            if n == 126:
                while len(self.buf) < 4:
                    self.buf.extend(self.sock.recv(65536))
                n = struct.unpack(">H", self.buf[2:4])[0]
                off = 4
            elif n == 127:
                while len(self.buf) < 10:
                    self.buf.extend(self.sock.recv(65536))
                n = struct.unpack(">Q", self.buf[2:10])[0]
                off = 10
            while len(self.buf) < off + n:
                self.buf.extend(self.sock.recv(65536))
            payload = bytes(self.buf[off : off + n])
            del self.buf[: off + n]
            if op == 9:
                continue
            return op, payload

    def drain(self, ms: int = 350) -> None:
        self.sock.settimeout(0.01)
        end = time.perf_counter() + ms / 1000.0
        while time.perf_counter() < end:
            try:
                self.recv()
            except socket.timeout:
                pass

    def close(self) -> None:
        try:
            self.sock.close()
        except OSError:
            pass


def verify_mp4_and_sync(mp4_path: Path, markers: list[dict], platform: str) -> tuple[dict, list[str]]:
    ffprobe = _tool("ffprobe")
    ffmpeg = _tool("ffmpeg")
    if not ffprobe or not ffmpeg:
        return {"skipped": "ffmpeg/ffprobe not found"}, []
    failures: list[str] = []
    probe = json.loads(
        subprocess.check_output(
            [
                ffprobe, "-v", "error", "-select_streams", "v:0",
                "-show_entries", "stream=width,height,nb_frames,duration",
                "-of", "json", str(mp4_path),
            ],
            text=True,
        )
    )["streams"][0]

    pkts = subprocess.check_output(
        [
            ffprobe, "-v", "error", "-select_streams", "v:0",
            "-show_entries", "packet=pts_time,dts_time",
            "-of", "csv=p=0", str(mp4_path),
        ],
        text=True,
    ).strip().splitlines()
    dts = [float(line.split(",")[1]) for line in pkts if line.strip()]
    non_mono = sum(1 for i in range(1, len(dts)) if dts[i] <= dts[i - 1])
    if non_mono > 0:
        failures.append(f"{platform}: MP4 has {non_mono} non-monotonic DTS packets")

    decode_proc = subprocess.run(
        [ffmpeg, "-v", "warning", "-i", str(mp4_path), "-f", "null", "-"],
        capture_output=True,
        text=True,
    )
    bad_lines = [
        line
        for line in decode_proc.stderr.splitlines()
        if any(tok in line for tok in ("missing picture", "corrupted macroblock", "Decoding error", "Invalid level prefix"))
    ]
    if bad_lines:
        failures.append(f"{platform}: MP4 decode errors ({len(bad_lines)}): {bad_lines[0][:120]}")

    W, H = 32, 64
    frame_pts = [
        float(x)
        for x in subprocess.check_output(
            [ffprobe, "-v", "error", "-select_streams", "v:0", "-show_entries", "frame=pts_time", "-of", "csv=p=0", str(mp4_path)],
            text=True,
        ).strip().splitlines()
        if x.strip()
    ]
    raw = subprocess.check_output(
        [ffmpeg, "-v", "error", "-i", str(mp4_path), "-vf", f"scale={W}:{H},format=gray", "-fps_mode", "passthrough", "-f", "rawvideo", "-"],
        stderr=subprocess.DEVNULL,
    )
    fs = W * H
    n = min(len(frame_pts), len(raw) // fs)
    deltas: list[float] = []
    for m in (m for m in markers if m.get("kind") in ("tap", "swipe")):
        mt = float(m["t"])
        base_idx = 0
        for i in range(n):
            if frame_pts[i] <= mt:
                base_idx = i
            else:
                break
        prev = raw[base_idx * fs : (base_idx + 1) * fs]
        for i in range(base_idx + 1, n):
            t = frame_pts[i]
            if t > mt + 1.2:
                break
            cur = raw[i * fs : (i + 1) * fs]
            changed = sum(1 for a, b in zip(prev, cur) if abs(a - b) > 12)
            if changed / fs * 100.0 > 1.5:
                deltas.append((t - mt) * 1000.0)
                break
            prev = cur

    sync_med = round(sorted(deltas)[len(deltas) // 2], 1) if deltas else None
    b = BUDGETS[platform]
    if sync_med is not None and not (b["sync_median_min_ms"] <= sync_med <= b["sync_median_max_ms"]):
        failures.append(
            f"{platform}: median marker sync {sync_med:+.0f}ms outside [{b['sync_median_min_ms']}, {b['sync_median_max_ms']}]ms"
        )

    return {
        "stream": probe,
        "packets": len(dts),
        "non_mono": non_mono,
        "decode_errors": len(bad_lines),
        "sync_samples": len(deltas),
        "sync_median_ms": sync_med,
    }, failures


def bench_platform(base: str, platform: str, token: str | None, record: bool, check_budgets: bool) -> tuple[dict, list[str]]:
    failures: list[str] = []
    settings_app = "com.apple.Preferences" if platform == "ios" else "com.android.settings"
    session = http_json(
        base,
        "POST",
        "/api/sessions",
        {"platform": platform, "name": f"e2e-bench-{platform}-{int(time.time())}", "idleTimeoutSec": 300, "record": record},
        token,
    )
    sid = session["id"]
    actual_recording = bool(session.get("recording"))
    if record and not actual_recording:
        failures.append(f"{platform}: requested record=true but session.recording={actual_recording} (check host disk >= 25 GiB)")
    result: dict[str, Any] = {"sessionId": sid, "platform": platform, "recording": actual_recording}
    try:
        http_json(base, "POST", f"/api/sessions/{sid}/open", {"app": settings_app}, token)
        time.sleep(1.5)

        ws_path = f"/api/sessions/{sid}/video"
        if token:
            ws_path += f"?token={urllib.parse.quote(token, safe='')}"
        ws = SimpleWS(base, ws_path)
        try:
            ws.drain(400)
            ws.sock.settimeout(3.0)
            rtts = []
            for _ in range(8):
                tp = time.perf_counter() * 1000.0
                ws.send_json({"type": "ping", "t": tp})
                while True:
                    op, payload = ws.recv()
                    if op == 1:
                        msg = json.loads(payload)
                        if msg.get("type") == "pong":
                            rtts.append(round(time.perf_counter() * 1000.0 - msg["t"], 2))
                            break
            ping_p50 = sorted(rtts)[len(rtts) // 2]
            result["ping_p50_ms"] = ping_p50
            b = BUDGETS[platform]
            if check_budgets and ping_p50 > b["ping_p50_ms"]:
                failures.append(f"{platform}: ping_p50={ping_p50}ms > {b['ping_p50_ms']}ms")

            # Exercise mid-recording adaptive quality switch (must lock resolution/SPS)
            ws.send_json({"type": "quality", "quality": "540p"})
            ws.drain(400)
            ws.send_json({"type": "quality", "quality": "1080p"})
            ws.drain(400)

            presets: dict[str, Any] = {}
            for name, y1, y2 in [("scroll-down", 0.74, 0.28), ("scroll-up", 0.28, 0.74)]:
                ws.drain(350)
                t0 = time.perf_counter()
                ws.send_json({"type": "pointer", "phase": "down", "x": 0.5, "y": y1})
                ev: list[tuple[float, int]] = []
                ws.sock.settimeout(0.01)
                for i in range(1, 13):
                    time.sleep(0.015)
                    ws.send_json({"type": "pointer", "phase": "move", "x": 0.5, "y": round(y1 + (y2 - y1) * (i / 12), 4)})
                    while True:
                        try:
                            op, p = ws.recv()
                            if op == 2 and (p[0] & 1) == 0:
                                ev.append(((time.perf_counter() - t0) * 1000.0, len(p)))
                        except socket.timeout:
                            break
                ws.send_json({"type": "pointer", "phase": "up", "x": 0.5, "y": y2})
                end = t0 + 0.7
                while time.perf_counter() < end:
                    try:
                        op, p = ws.recv()
                        if op == 2 and (p[0] & 1) == 0:
                            ev.append(((time.perf_counter() - t0) * 1000.0, len(p)))
                    except socket.timeout:
                        pass
                total_kb = round(sum(s for _, s in ev) / 1024.0, 1)
                peak_b = max((s for _, s in ev), default=0)
                avg_b = round(sum(s for _, s in ev) / len(ev)) if ev else 0
                first_ms = round(ev[0][0], 1) if ev else None
                presets[name] = {"frames": len(ev), "total_kb": total_kb, "avg_bytes": avg_b, "peak_bytes": peak_b, "first_ms": first_ms}
                if check_budgets:
                    if total_kb > b["scroll_total_kb"]:
                        failures.append(f"{platform} {name}: total_kb={total_kb} > {b['scroll_total_kb']}")
                    if peak_b > b["peak_bytes"]:
                        failures.append(f"{platform} {name}: peak_bytes={peak_b} > {b['peak_bytes']}")
                    if first_ms is None or first_ms > b["first_motion_ms"]:
                        failures.append(f"{platform} {name}: first_ms={first_ms} > {b['first_motion_ms']}")
            result["scroll"] = presets

            time.sleep(0.8)
            http_json(base, "POST", f"/api/sessions/{sid}/input", {"_tag": "tap", "x": 0.5, "y": 0.48}, token)
            time.sleep(0.8)
        finally:
            ws.close()
    finally:
        try:
            http_json(base, "DELETE", f"/api/sessions/{sid}", None, token)
        except Exception as e:
            failures.append(f"{platform}: failed to stop session {sid}: {e}")

    if actual_recording:
        time.sleep(2.0)
        with tempfile.TemporaryDirectory(prefix="mote-e2e-") as td:
            mp4 = Path(td) / f"{sid}.mp4"
            mp4.write_bytes(http_bytes(base, f"/api/recordings/{sid}/video", token))
            markers_resp = http_json(base, "GET", f"/api/recordings/{sid}", None, token)
            mp4_report, mp4_fails = verify_mp4_and_sync(mp4, markers_resp.get("markers", []), platform)
            result["mp4"] = mp4_report
            failures.extend(mp4_fails)

    return result, failures


def print_summary(report: dict[str, Any]) -> None:
    print(f"mote stream benchmark — target={report['target']} (loopback_budgets={report['loopbackBudgets']})")
    print(f"{'PLATFORM':<8} {'PING':>8} {'SCROLL1_1ST':>11} {'SCROLL1_KB':>11} {'PEAK_B':>8} {'NON_MONO':>8} {'DEC_ERR':>7} {'SYNC_MED':>9}")
    for plat, r in report["platforms"].items():
        sd = r.get("scroll", {}).get("scroll-down", {})
        mp4 = r.get("mp4", {})
        ping = f"{r.get('ping_p50_ms', '-')}ms"
        first = f"{sd.get('first_ms', '-')}ms" if sd.get("first_ms") is not None else "-"
        kb = f"{sd.get('total_kb', '-')}KB"
        peak = str(sd.get("peak_bytes", "-"))
        nm = str(mp4.get("non_mono", "-"))
        de = str(mp4.get("decode_errors", "-"))
        sync = f"{mp4['sync_median_ms']:+.0f}ms" if mp4.get("sync_median_ms") is not None else "-"
        print(f"{plat:<8} {ping:>8} {first:>11} {kb:>11} {peak:>8} {nm:>8} {de:>7} {sync:>9}")
    if report["failures"]:
        print("\nFAILURES:")
        for f in report["failures"]:
            print(f"  - {f}")
    else:
        print("\nPASS — all checked budgets satisfied.")


def main() -> int:
    ap = argparse.ArgumentParser(description="mote streaming, recording, and marker-sync E2E benchmark")
    ap.add_argument("--url", default=None, help="Full daemon URL (e.g. https://sim.example.com)")
    ap.add_argument("--host-name", default=None, help="Host nickname from ~/.config/mote/hosts.json")
    ap.add_argument("--host", default="127.0.0.1")
    ap.add_argument("--port", type=int, default=6080)
    ap.add_argument("--platform", action="append", choices=["ios", "android"], default=[])
    ap.add_argument("--token-file", default=None)
    ap.add_argument("--no-record", action="store_true", help="Skip MP4 recording & marker sync checks")
    ap.add_argument("--json", action="store_true", help="Emit raw JSON report")
    args = ap.parse_args()

    base, token = resolve_target(args)
    parsed = urllib.parse.urlparse(base)
    check_budgets = _is_loopback(parsed.hostname or "")
    platforms = args.platform or ["ios", "android"]

    report: dict[str, Any] = {"target": base, "loopbackBudgets": check_budgets, "platforms": {}}
    all_failures: list[str] = []
    for p in platforms:
        res, fails = bench_platform(base, p, token, record=not args.no_record, check_budgets=check_budgets)
        report["platforms"][p] = res
        all_failures.extend(fails)
    report["failures"] = all_failures

    if args.json:
        print(json.dumps(report, indent=2))
    else:
        print_summary(report)
    return 1 if all_failures else 0


if __name__ == "__main__":
    sys.exit(main())
