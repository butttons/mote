#!/usr/bin/env python3
"""Render a 1920x1080 30fps side-by-side mobile agent benchmark video with animated timeline.

Follows Mote's Paper benchmark layout (dark canvas, rounded device bezels with optional
completion glow, live per-device step/timer pills, unified 4-track semantic-colored timeline
with sweeping playhead, and Geist / Geist Mono typography).

Zero hardcoded personal paths or secrets. Requires `ffmpeg` on PATH and Python `Pillow`.

Example:
    python3 scripts/render-bench-video.py \
        --timings ./clean-raw/timings.json \
        --out ./mote-4way-ios-bench.mp4 \
        --title "iOS Agent Loop Benchmark" \
        --subtitle "Apple M4 · iPhone 17 Pro · iOS 26.4 · Settings flow" \
        --caption "Reproducible via scripts/bench-compare.py"
"""
from __future__ import annotations

import argparse
import json
import math
import os
import shutil
import subprocess
import sys
import tempfile
from dataclasses import dataclass
from typing import Any

try:
    from PIL import Image, ImageDraw, ImageFilter, ImageFont
except ImportError:
    sys.exit("Missing dependency: Pillow. Install with `python3 -m pip install pillow`.")

# Exact Paper Palette
C_CANVAS = (11, 13, 18, 255)           # #0B0D12
C_HEADER = (14, 16, 21, 255)           # #0E1015
C_PANEL = (19, 22, 30, 255)            # #13161E
C_HAIRLINE = (31, 36, 48, 255)         # #1F2430
C_BEZEL = (22, 24, 29, 255)            # #16181D
C_BEZEL_BORDER = (42, 46, 55, 255)     # #2A2E37
C_TEXT_PRIMARY = (237, 238, 240, 255)  # #EDEEF0
C_TEXT_SECONDARY = (139, 145, 158, 255)# #8B919E
C_TEXT_TRACK = (176, 180, 186, 255)    # #B0B4BA
C_TEXT_QUIET = (92, 98, 112, 255)      # #5C6270
C_MOTE_BLUE = (0, 144, 255, 255)       # #0090FF
C_GREEN_TEXT = (61, 214, 140, 255)     # #3DD68C
C_GREEN_SOLID = (48, 164, 108, 255)    # #30A46C
C_GREEN_FILL = (48, 164, 108, 31)      # #30A46C @ 12%
C_GREEN_BORDER = (48, 164, 108, 102)   # #30A46C @ 40%
C_RED_TEXT = (248, 113, 113, 255)      # #F87171
C_RED_SOLID = (239, 68, 68, 255)       # #EF4444
C_RED_FILL = (239, 68, 68, 31)         # #EF4444 @ 12%
C_RED_BORDER = (239, 68, 68, 132)      # #EF4444 @ 52%
C_RED_GLOW = (239, 68, 68, 150)        # #EF4444 glow

# Shared Semantic Step Palette (fill, label)
STEP_OPEN = ((43, 58, 85, 255), (185, 198, 222, 255))     # #2B3A55 / #B9C6DE
STEP_SNAP = ((15, 90, 128, 255), (168, 225, 255, 255))   # #0F5A80 / #A8E1FF
STEP_TAP = ((58, 51, 99, 255), (201, 194, 240, 255))     # #3A3363 / #C9C2F0
STEP_FILL = ((110, 71, 43, 255), (242, 198, 160, 255))   # #6E472B / #F2C6A0
STEP_SCROLL = ((35, 70, 63, 255), (169, 213, 200, 255))  # #23463F / #A9D5C8
STEP_SHOT = ((74, 65, 48, 255), (176, 149, 96, 255))     # #4A4130 (no label)
STEP_HOME = ((58, 63, 74, 255), (195, 200, 210, 255))    # #3A3F4A / #C3C8D2
STEP_YAML = ((42, 49, 64, 255), (195, 200, 210, 255))    # #2A3140 / #C3C8D2

LEGEND_ITEMS = [
    ("Open", (91, 123, 176, 255)),       # #5B7BB0
    ("Snapshot", (47, 168, 224, 255)),   # #2FA8E0
    ("Tap", (132, 120, 208, 255)),       # #8478D0
    ("Fill", (212, 138, 84, 255)),       # #D48A54
    ("Scroll", (78, 154, 135, 255)),     # #4E9A87
    ("Shot", (176, 149, 96, 255)),       # #B09560
    ("Home", (125, 132, 148, 255)),      # #7D8494
    ("YAML flow", (90, 100, 120, 255)),  # #5A6478
]

DEFAULT_DISPLAY_NAMES = {
    "mote": ("mote", "0.1.0 · warm"),
    "mobile-mcp": ("mobile-mcp", "1.0.23"),
    "agent-device": ("agent-device", "0.22.10"),
    "maestro": ("Maestro", "2.14.0"),
}

W, H = 1920, 1080
HDR_H = 64
STAGE_Y0 = 64
STAGE_PAD_X = 48
PHONE_W = 260
PHONE_H = 540
PHONE_PAD = 6
PHONE_OUTER_R = 44
PHONE_INNER_R = 38
SCREEN_W = PHONE_W - PHONE_PAD * 2  # 248
SCREEN_H = PHONE_H - PHONE_PAD * 2  # 528

TOOL_HDR_Y = 104
TOOL_HDR_H = 28
PHONE_Y = TOOL_HDR_Y + TOOL_HDR_H + 20  # 152
PILL_Y = PHONE_Y + PHONE_H + 20         # 712
PILL_H = 36

TL_Y0 = 780
TL_X0 = 192
TL_X1 = 1872
TL_W = TL_X1 - TL_X0  # 1680
TRACK_YS = [TL_Y0 + 60, TL_Y0 + 110, TL_Y0 + 160, TL_Y0 + 210]
TRACK_H = 36

@dataclass
class Segment:
    start: float
    end: float
    short_label: str
    live_label: str
    fill: tuple[int, int, int, int]
    text_color: tuple[int, int, int, int]
    show_label: bool = True
    min_px: float = 0.0


@dataclass(frozen=True)
class FrameSpec:
    platform: str
    phone_w: int
    phone_h: int
    pad: int
    screen_w: int
    screen_h: int
    outer_r: int
    inner_r: int
    fill: tuple[int, int, int, int]
    border: tuple[int, int, int, int]
    border_w: float
    shadow: tuple[int, int, int] | None = None  # (dy, blur, alpha)


def require_fonts(fonts_dir: str) -> dict[str, str]:
    required = {
        "geist_reg": "Geist-Regular.ttf",
        "geist_med": "Geist-Medium.ttf",
        "geist_semi": "Geist-SemiBold.ttf",
        "mono_reg": "GeistMono-Regular.ttf",
        "mono_med": "GeistMono-Medium.ttf",
    }
    paths: dict[str, str] = {}
    missing: list[str] = []
    for k, fname in required.items():
        p = os.path.join(fonts_dir, fname)
        if not os.path.isfile(p):
            missing.append(fname)
        paths[k] = p
    if missing:
        sys.exit(
            f"Missing Geist font files in {fonts_dir}: {', '.join(missing)}\n"
            "Fetch them with:\n"
            "  mkdir -p /tmp/geist-fonts && cd /tmp/geist-fonts && npm pack geist && "
            "tar -xzf geist-*.tgz && find package -name '*.ttf' -exec cp {} . \\; && rm -rf package geist-*.tgz"
        )
    return paths


def render_mote_orbit_mark(size: int = 24) -> Image.Image:
    """Render supersampled anti-aliased Mote Remote Orbit mark."""
    s = 4
    n = 160 * s
    img = Image.new("RGBA", (n, n), (0, 0, 0, 0))
    grad = Image.new("RGBA", (n, n), (0, 0, 0, 0))
    gd = ImageDraw.Draw(grad)
    c0 = (43, 163, 255)
    c1 = (0, 112, 224)
    for y in range(n):
        t = y / float(n - 1)
        gd.line(
            [(0, y), (n, y)],
            fill=(
                int(round(c0[0] + (c1[0] - c0[0]) * t)),
                int(round(c0[1] + (c1[1] - c0[1]) * t)),
                int(round(c0[2] + (c1[2] - c0[2]) * t)),
                255,
            ),
        )
    mask = Image.new("L", (n, n), 0)
    ImageDraw.Draw(mask).rounded_rectangle([0, 0, n - 1, n - 1], radius=36 * s, fill=255)
    img.paste(grad, (0, 0), mask)

    d = ImageDraw.Draw(img)
    cx, cy, rad, sw = 80 * s, 80 * s, 32 * s, 9 * s
    d.arc([cx - rad, cy - rad, cx + rad, cy + rad], start=0, end=270, fill=(255, 255, 255, 255), width=sw)
    cr = sw // 2
    for px, py in ((80 * s, 48 * s), (112 * s, 80 * s)):
        d.ellipse([px - cr, py - cr, px + cr, py + cr], fill=(255, 255, 255, 255))
    d.ellipse([cx - 12 * s, cy - 12 * s, cx + 12 * s, cy + 12 * s], fill=(255, 255, 255, 255))
    ox, oy, orad = 104 * s, 56 * s, 8 * s
    d.ellipse([ox - orad, oy - orad, ox + orad, oy + orad], fill=(255, 255, 255, 255))
    return img.resize((size, size), resample=Image.Resampling.LANCZOS)


def draw_checkmark(d: ImageDraw.ImageDraw, cx: float, cy: float, size: float, color: tuple[int, ...], width: int = 2) -> None:
    d.line(
        [(cx - size * 0.42, cy + size * 0.02), (cx - size * 0.12, cy + size * 0.34), (cx + size * 0.46, cy - size * 0.30)],
        fill=color,
        width=width,
        joint="curve",
    )

def draw_x_mark(d: ImageDraw.ImageDraw, cx: float, cy: float, size: float, color: tuple[int, ...], width: int = 2) -> None:
    r = size * 0.34
    d.line([(cx - r, cy - r), (cx + r, cy + r)], fill=color, width=width)
    d.line([(cx + r, cy - r), (cx - r, cy + r)], fill=color, width=width)


def row_status(row: dict[str, Any]) -> str:
    return "failed" if str(row.get("status", "passed")).strip().lower() == "failed" else "passed"


def row_fail_reason(row: dict[str, Any]) -> str:
    return str(row.get("failReason") or "").strip()


def fit_text(d: ImageDraw.ImageDraw, text: str, font: ImageFont.FreeTypeFont, max_w: float) -> str:
    if max_w <= 0:
        return ""
    def tw(t: str) -> float:
        b = d.textbbox((0, 0), t, font=font)
        return float(b[2] - b[0])
    if tw(text) <= max_w:
        return text
    if tw("…") > max_w:
        return ""
    out = text
    while out and tw(out + "…") > max_w:
        out = out[:-1]
    return out + "…" if out else "…"


def draw_failed_badge(
    d: ImageDraw.ImageDraw,
    cx: float,
    cy: float,
    max_w: float,
    font: ImageFont.FreeTypeFont,
    reason: str,
    height: float = 22,
) -> None:
    text = f"FAILED · {reason}" if reason else "FAILED"
    pad_l, mark_w, gap, pad_r = 12.0, 12.0, 6.0, 12.0
    text = fit_text(d, text, font, max_w - (pad_l + mark_w + gap + pad_r))
    b = d.textbbox((0, 0), text, font=font)
    tw = b[2] - b[0]
    pw = pad_l + mark_w + gap + tw + pad_r
    x0 = cx - pw / 2.0
    y0 = cy - height / 2.0
    d.rounded_rectangle([x0, y0, x0 + pw, y0 + height], radius=height / 2.0, fill=C_RED_FILL, outline=C_RED_BORDER, width=1)
    draw_x_mark(d, x0 + pad_l + mark_w / 2.0, cy, 10, C_RED_TEXT, width=2)
    draw_vcentered_text(d, x0 + pad_l + mark_w + gap, cy, text, font, C_RED_TEXT, "left")


def draw_vcentered_text(
    d: ImageDraw.ImageDraw,
    x: float,
    cy: float,
    text: str,
    font: ImageFont.FreeTypeFont,
    fill: tuple[int, ...],
    align: str = "left",
) -> float:
    bbox = d.textbbox((0, 0), text, font=font)
    tw = bbox[2] - bbox[0]
    th = bbox[3] - bbox[1]
    tx = x if align == "left" else (x - tw / 2.0 if align == "center" else x - tw)
    ty = cy - th / 2.0 - bbox[1]
    d.text((tx, ty), text, font=font, fill=fill)
    return tw


def make_bezel_frame(
    w: int,
    h: int,
    pad: int,
    outer_r: int,
    inner_r: int,
    border_color: tuple[int, int, int, int],
    glow: bool = False,
    fill_color: tuple[int, int, int, int] = C_BEZEL,
    border_w: float = 1.5,
    shadow: tuple[int, int, int] | None = None,
    glow_color: tuple[int, int, int, int] = (48, 164, 108, 140),
) -> tuple[Image.Image, int]:
    """Render supersampled anti-aliased phone bezel with transparent rounded inner screen hole.

    Returns the RGBA image plus its outer margin (used to place it at the phone origin).
    """
    s = 4
    if glow:
        margin = 18
    elif shadow is not None:
        margin = max(2, int(abs(shadow[0]) + shadow[1]))
    else:
        margin = 2
    cw, ch = w + margin * 2, h + margin * 2
    canvas = Image.new("RGBA", (cw * s, ch * s), (0, 0, 0, 0))
    if shadow is not None and not glow:
        dy, blur, alpha = shadow
        shadow_layer = Image.new("RGBA", (cw, ch), (0, 0, 0, 0))
        ImageDraw.Draw(shadow_layer).rounded_rectangle(
            [margin, margin + dy, margin + w, margin + h + dy],
            radius=outer_r,
            fill=(0, 0, 0, alpha),
        )
        shadow_layer = shadow_layer.filter(ImageFilter.GaussianBlur(radius=blur / 2.0))
        canvas = Image.alpha_composite(canvas, shadow_layer.resize((cw * s, ch * s), Image.Resampling.BILINEAR))
    if glow:
        glow_layer = Image.new("RGBA", (cw, ch), (0, 0, 0, 0))
        ImageDraw.Draw(glow_layer).rounded_rectangle(
            [margin - 2, margin - 2, margin + w + 2, margin + h + 2],
            radius=outer_r + 2,
            outline=glow_color,
            width=5,
        )
        glow_layer = glow_layer.filter(ImageFilter.GaussianBlur(radius=7))
        canvas = Image.alpha_composite(canvas, glow_layer.resize((cw * s, ch * s), Image.Resampling.BILINEAR))

    d = ImageDraw.Draw(canvas)
    d.rounded_rectangle(
        [margin * s, margin * s, (margin + w) * s, (margin + h) * s],
        radius=outer_r * s,
        fill=fill_color,
        outline=border_color,
        width=max(1, int(round(border_w * s))),
    )

    hole = Image.new("L", (cw * s, ch * s), 255)
    ImageDraw.Draw(hole).rounded_rectangle(
        [(margin + pad) * s, (margin + pad) * s, (margin + w - pad) * s, (margin + h - pad) * s],
        radius=inner_r * s,
        fill=0,
    )
    r, g, b, a = canvas.split()
    a = Image.composite(a, Image.new("L", a.size, 0), hole)
    return Image.merge("RGBA", (r, g, b, a)).resize((cw, ch), resample=Image.Resampling.LANCZOS), margin


def build_segments(row: dict[str, Any]) -> list[Segment]:
    """Derive exact wall-clock step segments from a timings.json tool entry."""
    # Support explicit custom segments array if provided
    if isinstance(row.get("segments"), list):
        out: list[Segment] = []
        for s in row["segments"]:
            kind = str(s.get("kind", "yaml")).lower()
            pal = {
                "open": STEP_OPEN,
                "snapshot": STEP_SNAP,
                "snap": STEP_SNAP,
                "tap": STEP_TAP,
                "fill": STEP_FILL,
                "type": STEP_FILL,
                "scroll": STEP_SCROLL,
                "shot": STEP_SHOT,
                "screenshot": STEP_SHOT,
                "home": STEP_HOME,
            }.get(kind, STEP_YAML)
            out.append(
                Segment(
                    float(s["start"]),
                    float(s["end"]),
                    str(s.get("short_label", kind.title())),
                    str(s.get("live_label", kind.title())),
                    pal[0],
                    pal[1],
                    show_label=bool(s.get("show_label", kind not in ("shot", "screenshot"))),
                    min_px=4.0 if kind in ("snapshot", "snap") else (3.0 if kind in ("shot", "screenshot") else 0.0),
                )
            )
        return out

    key = str(row["tool"])
    t_done = float(row["t_done"])
    steps = row.get("steps_ms") or {}

    if "flow" in steps or key == "maestro":
        return [Segment(0.0, t_done, f"YAML flow · {t_done:.1f}s", "Running YAML flow…", STEP_YAML[0], STEP_YAML[1], True, 0.0)]

    t = 0.0
    segs: list[Segment] = []
    if "open" in steps:
        dur = float(steps["open"]) / 1000.0 + 0.5
        segs.append(Segment(t, t + dur, "Open", "Open Settings", STEP_OPEN[0], STEP_OPEN[1], True, 0.0))
        t += dur
    if "snapshot" in steps:
        dur = float(steps["snapshot"]) / 1000.0
        segs.append(Segment(t, t + dur, "Snap", "Snapshot", STEP_SNAP[0], STEP_SNAP[1], True, 4.0))
        t += dur
    if "tap1" in steps:
        dur = float(steps["tap1"]) / 1000.0
        segs.append(Segment(t, t + dur, "Gen", "Tap General", STEP_TAP[0], STEP_TAP[1], True, 0.0))
        t += dur
    # Attribute any residual between tap1 and tap2 (e.g. mobile-mcp re-snapshot + settle)
    rem_known = sum(float(steps[k]) / 1000.0 for k in ("tap2", "scroll", "screenshot", "home") if k in steps)
    resnap_s = max(0.0, t_done - (t + rem_known))
    if resnap_s > 0.15 and "tap2" in steps:
        segs.append(Segment(t, t + resnap_s, "Snap", "Re-snapshot", STEP_SNAP[0], STEP_SNAP[1], True, 4.0))
        t += resnap_s
    if "tap2" in steps:
        dur = float(steps["tap2"]) / 1000.0
        segs.append(Segment(t, t + dur, "About", "Tap About", STEP_TAP[0], STEP_TAP[1], True, 0.0))
        t += dur
    if "scroll" in steps:
        dur = float(steps["scroll"]) / 1000.0
        segs.append(Segment(t, t + dur, "Scroll", "Scroll down", STEP_SCROLL[0], STEP_SCROLL[1], True, 0.0))
        t += dur
    if "screenshot" in steps:
        dur = float(steps["screenshot"]) / 1000.0
        segs.append(Segment(t, t + dur, "Shot", "Screenshot", STEP_SHOT[0], STEP_SHOT[1], False, 3.0))
        t += dur
    if "home" in steps:
        dur = float(steps["home"]) / 1000.0
        segs.append(Segment(t, t + dur, "Home", "Home", STEP_HOME[0], STEP_HOME[1], True, 0.0))
        t += dur
    if segs:
        segs[-1].end = t_done
    else:
        segs.append(Segment(0.0, t_done, f"Run · {t_done:.1f}s", "Running…", STEP_YAML[0], STEP_YAML[1], True, 0.0))
    return segs


def resolve_video_path(row: dict[str, Any], timings_dir: str) -> str:
    raw = str(row.get("video", ""))
    if raw and os.path.isfile(raw):
        return raw
    candidate = os.path.join(timings_dir, os.path.basename(raw) if raw else f"{row['tool']}.mp4")
    if os.path.isfile(candidate):
        return candidate
    fallback = os.path.join(timings_dir, f"{row['tool']}.mp4")
    if os.path.isfile(fallback):
        return fallback
    raise FileNotFoundError(f"Could not find video file for tool '{row['tool']}' (checked '{raw}' and '{timings_dir}')")


def probe_video_size(path: str) -> tuple[int | None, int | None]:
    ffprobe = shutil.which("ffprobe")
    if not ffprobe:
        return None, None
    try:
        out = subprocess.check_output(
            [
                ffprobe,
                "-v", "error",
                "-select_streams", "v:0",
                "-show_entries", "stream=width,height",
                "-of", "csv=p=0:s=x",
                path,
            ],
            text=True,
        ).strip()
        w_s, h_s = out.splitlines()[0].split("x")[:2]
        return int(w_s), int(h_s)
    except Exception:
        return None, None


def detect_row_platform(row: dict[str, Any], video_path: str, explicit: str) -> str:
    """Resolve ios/android from an explicit flag, row metadata, path, or video aspect ratio."""
    if explicit in ("ios", "android"):
        return explicit
    for field in ("platform", "os"):
        val = str(row.get(field, "")).strip().lower()
        if val in ("ios", "android"):
            return val
    meta = " ".join(
        str(row.get(k, ""))
        for k in ("device", "deviceName", "deviceModel", "model", "udid", "serial", "runtime", "name")
    ).lower()
    if any(tok in meta for tok in ("android", "pixel", "emulator", "sdk_gphone", "sm-")):
        return "android"
    if any(tok in meta for tok in ("iphone", "ipad", "ios")):
        return "ios"
    vp = video_path.lower()
    if any(tok in vp for tok in ("android", "pixel", "emulator")):
        return "android"
    if any(tok in vp for tok in ("iphone", "ipad", "ios")):
        return "ios"
    w, h = probe_video_size(video_path)
    if w and h and (w / float(h)) < 0.455:
        return "android"
    return "ios"


def _even_dim(val: float, max_val: int) -> int:
    """Round a positive dimension to the nearest even integer within [2, max_val]."""
    max_even = max(2, max_val - (max_val % 2))
    n = int(round(val / 2.0)) * 2
    return max(2, min(max_even, n))


def frame_spec_for(platform: str, video_path: str, max_screen_w: int = 320, max_screen_h: int | None = None) -> FrameSpec:
    """Mirror apps/web .player-video-frame styling sized tightly to the actual video aspect ratio.

    CSS source: --phone-bezel-pad 6px + 1px border (7px screen inset),
    outer radius 40px (iOS) / 26px (Android), screen radius 33px / 19px,
    background #17191F, border #343844, box-shadow 0 28px 70px rgba(0,0,0,0.65).
    No notch / Dynamic Island / punch-hole.

    The inner screen window (screen_w, screen_h) is derived directly from the probed
    input video dimensions so the clip fills the bezel 100% pixel-flush with zero
    black bars and zero cropping.
    """
    # 6px padding + 1px border inside the outer border-box.
    pad = 7
    if max_screen_h is None:
        max_screen_h = PHONE_H - 2 * pad
    vw, vh = probe_video_size(video_path)
    if vw and vh and vw > 0 and vh > 0:
        aspect = float(vw) / float(vh)
    else:
        aspect = (9.0 / 20.0) if platform == "android" else (9.0 / 19.5)

    if aspect <= float(max_screen_w) / float(max_screen_h):
        screen_h = _even_dim(float(max_screen_h), max_screen_h)
        screen_w = _even_dim(screen_h * aspect, max_screen_w)
    else:
        screen_w = _even_dim(float(max_screen_w), max_screen_w)
        screen_h = _even_dim(screen_w / aspect, max_screen_h)

    phone_w = screen_w + 2 * pad
    phone_h = screen_h + 2 * pad
    outer_r, inner_r = (26, 19) if platform == "android" else (40, 33)
    return FrameSpec(
        platform=platform,
        phone_w=phone_w,
        phone_h=phone_h,
        pad=pad,
        screen_w=screen_w,
        screen_h=screen_h,
        outer_r=outer_r,
        inner_r=inner_r,
        fill=(23, 25, 31, 255),      # #17191F
        border=(52, 56, 68, 255),    # #343844 --border-strong
        border_w=1.0,
        shadow=(28, 70, 166),        # 0 28px 70px rgba(0,0,0,0.65)
    )


def verify_mp4(path: str) -> None:
    """Validate the rendered MP4 with ffprobe and a full ffmpeg decode pass."""
    ffprobe = shutil.which("ffprobe")
    ffmpeg = shutil.which("ffmpeg")
    if not ffprobe or not ffmpeg:
        raise RuntimeError("ffprobe and ffmpeg are required to validate rendered MP4 output")
    probe = subprocess.run(
        [
            ffprobe,
            "-v", "error",
            "-select_streams", "v:0",
            "-show_entries", "stream=codec_name,width,height,pix_fmt",
            "-of", "json",
            path,
        ],
        capture_output=True,
        text=True,
    )
    if probe.returncode != 0 or probe.stderr.strip():
        raise RuntimeError(f"ffprobe validation failed for {path}: {probe.stderr.strip()}")
    try:
        streams = json.loads(probe.stdout).get("streams") or []
    except json.JSONDecodeError as exc:
        raise RuntimeError(f"ffprobe returned invalid JSON for {path}: {exc}") from exc
    if not streams:
        raise RuntimeError(f"ffprobe found no video stream in {path}")
    stream = streams[0]
    if stream.get("codec_name") != "h264" or stream.get("pix_fmt") != "yuv420p":
        raise RuntimeError(f"unexpected video stream in {path}: {stream}")
    decode = subprocess.run(
        [ffmpeg, "-v", "error", "-i", path, "-f", "null", "-"],
        capture_output=True,
        text=True,
    )
    if decode.returncode != 0 or decode.stderr.strip():
        raise RuntimeError(f"ffmpeg decode validation failed for {path}: {decode.stderr.strip()}")


def frame_mean_luminance(path: str, at_s: float = 0.0) -> float | None:
    """Return mean Rec.709 luminance (0-255) of a single frame, or None if unavailable."""
    ffmpeg = shutil.which("ffmpeg")
    if not ffmpeg:
        return None
    try:
        raw = subprocess.check_output(
            [
                ffmpeg, "-v", "error", "-ss", f"{at_s:.3f}", "-i", path,
                "-frames:v", "1", "-vf", "scale=64:64", "-f", "rawvideo", "-pix_fmt", "rgb24", "-",
            ],
            stderr=subprocess.DEVNULL,
        )
    except Exception:
        return None
    n = len(raw) // 3
    if n <= 0:
        return None
    total = 0.0
    for i in range(n):
        total += 0.2126 * raw[i * 3] + 0.7152 * raw[i * 3 + 1] + 0.0722 * raw[i * 3 + 2]
    return total / n


def parse_args() -> argparse.Namespace:
    p = argparse.ArgumentParser(
        description="Render a 1920x1080 30fps side-by-side mobile agent benchmark video with animated timeline."
    )
    p.add_argument("--timings", required=True, help="Path to timings.json (list of tool timing records).")
    p.add_argument("--out", required=True, help="Output MP4 file path.")
    p.add_argument("--title", default="iOS Agent Loop Benchmark", help="Header title text.")
    p.add_argument(
        "--subtitle",
        default="Apple M4 · iPhone 17 Pro · iOS 26.4 · Settings flow",
        help="Right-aligned header metadata text.",
    )
    p.add_argument(
        "--caption",
        default="Reproducible via scripts/bench-compare.py",
        help="Bottom-right timeline caption text.",
    )
    p.add_argument(
        "--platform",
        choices=("auto", "ios", "android"),
        default="auto",
        help="Force device frame platform, or auto-detect per tool from metadata/video aspect (default: auto).",
    )
    p.add_argument(
        "--fonts-dir",
        default="/tmp/geist-fonts",
        help="Directory containing Geist-*.ttf and GeistMono-*.ttf (default: /tmp/geist-fonts).",
    )
    p.add_argument("--fps", type=int, default=30, help="Output framerate (default: 30).")
    p.add_argument("--end-hold", type=float, default=2.5, help="Seconds to hold final frame after slowest tool (default: 2.5).")
    p.add_argument("--crf", type=int, default=19, help="x264 CRF quality (default: 19).")
    p.add_argument(
        "--require-non-black-start",
        action="store_true",
        help="Abort if any input clip's t=0.0s frame has mean luminance < 60 (always warns by default).",
    )
    return p.parse_args()


def main() -> None:
    args = parse_args()
    if not shutil.which("ffmpeg"):
        sys.exit("Missing dependency: ffmpeg is not on PATH.")
    font_paths = require_fonts(args.fonts_dir)

    timings_path = os.path.abspath(args.timings)
    timings_dir = os.path.dirname(timings_path)
    with open(timings_path, "r", encoding="utf-8") as f:
        loaded = json.load(f)
    if isinstance(loaded, dict) and "tools" in loaded:
        rows = list(loaded["tools"])
    elif isinstance(loaded, list):
        rows = loaded
    else:
        sys.exit("timings.json must be a JSON array of tool records (or an object with a 'tools' array).")
    if not rows:
        sys.exit("timings.json contains no tool records.")

    # Up to 4 phones side by side
    rows = rows[:4]
    n_tools = len(rows)
    col_w = (W - STAGE_PAD_X * 2) // n_tools

    timings_by_key = {str(r["tool"]): r for r in rows}
    segs_by_key = {str(r["tool"]): build_segments(r) for r in rows}
    video_by_key = {str(r["tool"]): resolve_video_path(r, timings_dir) for r in rows}

    black_starts: list[tuple[str, float]] = []
    for row in rows:
        key = str(row["tool"])
        mean_lum = frame_mean_luminance(video_by_key[key], 0.0)
        if mean_lum is None:
            continue
        if mean_lum < 60.0:
            black_starts.append((key, mean_lum))
            print(
                f"WARNING: input clip for '{key}' has a near-black frame at t=0.0s "
                f"(mean luminance {mean_lum:.1f} < 60): {video_by_key[key]}",
                file=sys.stderr,
            )
    if black_starts and args.require_non_black_start:
        names = ", ".join(f"{k} (lum {v:.1f})" for k, v in black_starts)
        sys.exit(f"ERROR: --require-non-black-start: black start frame detected for {names}")

    # Timeline rows always follow the exact left-to-right phone column order.
    track_rows = list(rows)

    max_done = max(float(r["t_done"]) for r in rows)
    axis_max_s = float(max(5, int(math.ceil(max_done / 5.0) * 5)))
    total_dur = round(max_done + args.end_hold, 2)
    n_frames = int(round(total_dur * args.fps))
    print(f"Rendering {n_tools} tools · max_done={max_done:.2f}s · axis={axis_max_s:.0f}s · total={total_dur:.2f}s ({n_frames} frames)")

    # Fonts
    f_hdr_title = ImageFont.truetype(font_paths["geist_semi"], 20)
    f_hdr_meta = ImageFont.truetype(font_paths["mono_reg"], 15)
    f_tool = ImageFont.truetype(font_paths["geist_semi"], 20)
    f_ver = ImageFont.truetype(font_paths["mono_reg"], 13)
    f_pill_step = ImageFont.truetype(font_paths["geist_med"], 15)
    f_pill_time = ImageFont.truetype(font_paths["mono_med"], 15)
    f_axis = ImageFont.truetype(font_paths["mono_reg"], 13)
    f_track_primary = ImageFont.truetype(font_paths["geist_semi"], 15)
    f_track_other = ImageFont.truetype(font_paths["geist_med"], 15)
    f_seg = ImageFont.truetype(font_paths["geist_med"], 12)
    f_ph = ImageFont.truetype(font_paths["mono_med"], 12)
    f_legend = ImageFont.truetype(font_paths["geist_reg"], 13)
    f_quiet = ImageFont.truetype(font_paths["mono_reg"], 12)

    # Static overlay base (transparent inside rounded screen windows)
    static = Image.new("RGBA", (W, H), (0, 0, 0, 0))
    sd = ImageDraw.Draw(static)

    # Header bar
    sd.rectangle([0, 0, W, HDR_H], fill=C_HEADER)
    sd.line([(0, HDR_H - 1), (W, HDR_H - 1)], fill=C_HAIRLINE, width=1)
    static.alpha_composite(render_mote_orbit_mark(24), (48, 20))
    draw_vcentered_text(sd, 48 + 24 + 12, HDR_H / 2.0, args.title, f_hdr_title, C_TEXT_PRIMARY, "left")
    draw_vcentered_text(sd, 1872, HDR_H / 2.0, args.subtitle, f_hdr_meta, C_TEXT_SECONDARY, "right")

    # Stage background
    sd.rectangle([0, STAGE_Y0, W, TL_Y0], fill=C_CANVAS)

    col_centers: dict[str, int] = {}
    phone_pos: dict[str, tuple[int, int]] = {}
    screen_pos: dict[str, tuple[int, int]] = {}
    frame_specs: dict[str, FrameSpec] = {}
    frame_assets: dict[str, tuple[Image.Image, int, Image.Image | None, int | None]] = {}

    max_screen_w = max(120, col_w - 24 - 14)
    for row in rows:
        key = str(row["tool"])
        platform = detect_row_platform(row, video_by_key[key], args.platform)
        spec = frame_spec_for(platform, video_by_key[key], max_screen_w=max_screen_w)
        frame_specs[key] = spec
        neutral, neutral_margin = make_bezel_frame(
            spec.phone_w,
            spec.phone_h,
            spec.pad,
            spec.outer_r,
            spec.inner_r,
            spec.border,
            glow=False,
            fill_color=spec.fill,
            border_w=spec.border_w,
            shadow=spec.shadow,
        )
        done: Image.Image | None = None
        done_margin: int | None = None
        if row_status(row) == "failed":
            done, done_margin = make_bezel_frame(
                spec.phone_w,
                spec.phone_h,
                spec.pad,
                spec.outer_r,
                spec.inner_r,
                C_RED_SOLID,
                glow=True,
                fill_color=spec.fill,
                border_w=spec.border_w,
                glow_color=C_RED_GLOW,
            )
        elif key == "mote":
            done, done_margin = make_bezel_frame(
                spec.phone_w,
                spec.phone_h,
                spec.pad,
                spec.outer_r,
                spec.inner_r,
                C_GREEN_SOLID,
                glow=True,
                fill_color=spec.fill,
                border_w=spec.border_w,
            )
        frame_assets[key] = (neutral, neutral_margin, done, done_margin)

    for idx, row in enumerate(rows):
        key = str(row["tool"])
        is_mote = key == "mote"
        default_title, default_ver = DEFAULT_DISPLAY_NAMES.get(key, (key, str(row.get("version", ""))))
        display_name = str(row.get("displayName", default_title))
        version_label = str(row.get("version", default_ver))
        spec = frame_specs[key]

        cx = STAGE_PAD_X + idx * col_w + col_w // 2
        px = cx - spec.phone_w // 2
        py = PHONE_Y + (PHONE_H - spec.phone_h) // 2
        col_centers[key] = cx
        phone_pos[key] = (px, py)
        screen_pos[key] = (px + spec.pad, py + spec.pad)

        dot_w = 16 if is_mote else 0
        tw = sd.textbbox((0, 0), display_name, font=f_tool)[2]
        vw = sd.textbbox((0, 0), version_label, font=f_ver)[2] if version_label else 0
        vpill_w = vw + 14 if version_label else 0
        vpill_h = 22
        total_hw = dot_w + tw + (10 + vpill_w if version_label else 0)
        hx = cx - total_hw / 2.0
        hcy = TOOL_HDR_Y + TOOL_HDR_H / 2.0

        if is_mote:
            sd.ellipse([hx, hcy - 4, hx + 8, hcy + 4], fill=C_MOTE_BLUE)
            hx += dot_w
        draw_vcentered_text(sd, hx, hcy, display_name, f_tool, C_TEXT_PRIMARY, "left")
        if version_label:
            hx += tw + 10
            vp_y0 = hcy - vpill_h / 2.0
            sd.rounded_rectangle([hx, vp_y0, hx + vpill_w, vp_y0 + vpill_h], radius=6, outline=C_HAIRLINE, width=1)
            draw_vcentered_text(sd, hx + vpill_w / 2.0, hcy, version_label, f_ver, C_TEXT_SECONDARY, "center")

        # Punch rounded screen window through stage background
        sx, sy = screen_pos[key]
        s = 4
        hole = Image.new("L", (spec.screen_w * s, spec.screen_h * s), 255)
        ImageDraw.Draw(hole).rounded_rectangle(
            [0, 0, spec.screen_w * s - 1, spec.screen_h * s - 1], radius=spec.inner_r * s, fill=0
        )
        hole_1x = hole.resize((spec.screen_w, spec.screen_h), Image.Resampling.LANCZOS)
        region = static.crop((sx, sy, sx + spec.screen_w, sy + spec.screen_h))
        rr, rg, rb, ra = region.split()
        ra = Image.composite(ra, Image.new("L", ra.size, 0), hole_1x)
        static.paste(Image.merge("RGBA", (rr, rg, rb, ra)), (sx, sy))
        neutral, neutral_margin, _, _ = frame_assets[key]
        static.alpha_composite(neutral, (px - neutral_margin, py - neutral_margin))

    # Timeline panel
    sd.rectangle([0, TL_Y0, W, H], fill=C_PANEL)
    sd.line([(0, TL_Y0), (W, TL_Y0)], fill=C_HAIRLINE, width=1)

    for sec in range(0, int(axis_max_s) + 1, 5):
        gx = int(round(TL_X0 + (sec / axis_max_s) * TL_W))
        sd.line([(gx, TL_Y0 + 52), (gx, TL_Y0 + 52 + 208)], fill=C_HAIRLINE, width=1)

    for r, row in enumerate(track_rows):
        key = str(row["tool"])
        is_mote = key == "mote"
        display_name = str(row.get("displayName", DEFAULT_DISPLAY_NAMES.get(key, (key, ""))[0]))
        ty = TRACK_YS[r]
        tcy = ty + TRACK_H / 2.0
        lx = 48
        if is_mote:
            sd.ellipse([lx, tcy - 4, lx + 8, tcy + 4], fill=C_MOTE_BLUE)
            lx += 16
        draw_vcentered_text(sd, lx, tcy, display_name, f_track_primary if is_mote else f_track_other, C_TEXT_PRIMARY if is_mote else C_TEXT_TRACK, "left")

    # Bottom-left step legend & bottom-right caption (same baseline: panel y=272)
    leg_y = TL_Y0 + 272
    leg_x = 48
    for lbl, dot_col in LEGEND_ITEMS:
        sd.ellipse([leg_x, leg_y - 3, leg_x + 6, leg_y + 3], fill=dot_col)
        leg_x += 12
        tw = draw_vcentered_text(sd, leg_x, leg_y, lbl, f_legend, C_TEXT_SECONDARY, "left")
        leg_x += tw + 16
    draw_vcentered_text(sd, 1872, leg_y, args.caption, f_quiet, C_TEXT_QUIET, "right")

    # Build ffmpeg pipeline
    ff_inputs: list[str] = []
    fc: list[str] = [f"color=c=#0B0D12:s={W}x{H}:r={args.fps}:d={total_dur:.2f}[bg]"]
    cur = "bg"
    for idx, row in enumerate(rows):
        key = str(row["tool"])
        spec = frame_specs[key]
        lead_in = float(row.get("lead_in_s", 0.0))
        ff_inputs.extend(["-ss", f"{lead_in:.3f}", "-i", video_by_key[key]])
        sx, sy = screen_pos[key]
        v = f"v{idx}"
        # Exact aspect-matched screen window: zero black bars, zero cropping.
        vf = (
            f"[{idx}:v]scale={spec.screen_w}:{spec.screen_h}:flags=lanczos,"
            f"fps={args.fps},"
        )
        fc.append(
            vf
            + f"tpad=stop_mode=clone:stop_duration={total_dur + 10:.2f},"
            f"trim=0:{total_dur:.2f},setpts=PTS-STARTPTS[{v}]"
        )
        ov = f"ov{idx}"
        fc.append(f"[{cur}][{v}]overlay=x={sx}:y={sy}:eof_action=repeat[{ov}]")
        cur = ov

    ff_inputs.extend(["-f", "rawvideo", "-pix_fmt", "rgba", "-s", f"{W}x{H}", "-r", str(args.fps), "-i", "pipe:0"])
    fc.append(f"[{cur}][{n_tools}:v]overlay=0:0:eof_action=repeat[outv]")

    out_path = os.path.abspath(args.out)
    out_dir = os.path.dirname(out_path)
    os.makedirs(out_dir, exist_ok=True)
    fd, tmp_path = tempfile.mkstemp(prefix=".render-bench-", suffix=".mp4", dir=out_dir)
    os.close(fd)
    cmd = [
        "ffmpeg", "-y",
        *ff_inputs,
        "-filter_complex", ";".join(fc),
        "-map", "[outv]",
        "-t", f"{total_dur:.2f}",
        "-c:v", "libx264",
        "-profile:v", "high",
        "-level", "4.1",
        "-preset", "medium",
        "-crf", str(args.crf),
        "-pix_fmt", "yuv420p",
        "-movflags", "+faststart",
        tmp_path,
    ]

    proc = subprocess.Popen(cmd, stdin=subprocess.PIPE)
    assert proc.stdin is not None

    for frame_idx in range(n_frames):
        t_cur = frame_idx / float(args.fps)
        t_axis = min(t_cur, axis_max_s)
        img = static.copy()
        d = ImageDraw.Draw(img)

        # Per-phone live status pills
        for row in rows:
            key = str(row["tool"])
            is_mote = key == "mote"
            t_done = float(timings_by_key[key]["t_done"])
            cx = col_centers[key]
            px, py = phone_pos[key]
            pcy = PILL_Y + PILL_H / 2.0

            if t_cur >= t_done:
                is_failed = row_status(row) == "failed"
                fail_reason = row_fail_reason(row)
                if is_failed:
                    _, _, fail_img, fail_margin = frame_assets[key]
                    if fail_img is not None and fail_margin is not None:
                        img.alpha_composite(fail_img, (px - fail_margin, py - fail_margin))
                    txt_str = f"{fail_reason} · {t_done:.1f}s" if fail_reason else f"FAILED · {t_done:.1f}s"
                    txt_str = fit_text(d, txt_str, f_pill_time, (col_w - 24) - (16 + 14 + 6 + 16))
                    tw = d.textbbox((0, 0), txt_str, font=f_pill_time)[2]
                    pw = 16 + 14 + 6 + tw + 16
                    x0 = cx - pw / 2.0
                    d.rounded_rectangle([x0, PILL_Y, x0 + pw, PILL_Y + PILL_H], radius=18, fill=C_RED_FILL, outline=C_RED_BORDER, width=1)
                    draw_x_mark(d, x0 + 23, pcy, 12, C_RED_TEXT, width=2)
                    draw_vcentered_text(d, x0 + 36, pcy, txt_str, f_pill_time, C_RED_TEXT, "left")
                elif is_mote:
                    _, _, done_img, done_margin = frame_assets[key]
                    if done_img is not None and done_margin is not None:
                        img.alpha_composite(done_img, (px - done_margin, py - done_margin))
                    txt_str = f"DONE · {t_done:.1f}s"
                    tw = d.textbbox((0, 0), txt_str, font=f_pill_time)[2]
                    pw = 16 + 14 + 6 + tw + 16
                    x0 = cx - pw / 2.0
                    d.rounded_rectangle([x0, PILL_Y, x0 + pw, PILL_Y + PILL_H], radius=18, fill=C_GREEN_FILL, outline=C_GREEN_BORDER, width=1)
                    draw_checkmark(d, x0 + 23, pcy, 12, C_GREEN_TEXT, width=2)
                    draw_vcentered_text(d, x0 + 36, pcy, txt_str, f_pill_time, C_GREEN_TEXT, "left")
                else:
                    txt_str = f"DONE · {t_done:.1f}s"
                    tw = d.textbbox((0, 0), txt_str, font=f_pill_time)[2]
                    pw = 32 + tw
                    x0 = cx - pw / 2.0
                    d.rounded_rectangle([x0, PILL_Y, x0 + pw, PILL_Y + PILL_H], radius=18, fill=C_PANEL, outline=C_BEZEL_BORDER, width=1)
                    draw_vcentered_text(d, cx, pcy, txt_str, f_pill_time, STEP_HOME[1], "center")
            else:
                active_live = segs_by_key[key][-1].live_label
                for s in segs_by_key[key]:
                    if s.start <= t_cur <= s.end:
                        active_live = s.live_label
                        break
                sep = " · "
                t_str = f"{t_cur:.1f}s"
                w_step = d.textbbox((0, 0), active_live, font=f_pill_step)[2]
                w_sep = d.textbbox((0, 0), sep, font=f_pill_step)[2]
                w_time = d.textbbox((0, 0), t_str, font=f_pill_time)[2]
                pw = 32 + w_step + w_sep + w_time
                x0 = cx - pw / 2.0
                d.rounded_rectangle([x0, PILL_Y, x0 + pw, PILL_Y + PILL_H], radius=18, fill=C_PANEL, outline=C_HAIRLINE, width=1)
                tx = x0 + 16
                draw_vcentered_text(d, tx, pcy, active_live, f_pill_step, C_TEXT_PRIMARY, "left")
                tx += w_step
                draw_vcentered_text(d, tx, pcy, sep, f_pill_step, C_TEXT_SECONDARY, "left")
                tx += w_sep
                draw_vcentered_text(d, tx, pcy, t_str, f_pill_time, C_TEXT_SECONDARY, "left")

        # Timeline tracks
        end_caps: list[tuple[int, int, float, bool, str]] = []
        for r, row in enumerate(track_rows):
            key = str(row["tool"])
            t_done = float(timings_by_key[key]["t_done"])
            ty = TRACK_YS[r]
            ty1 = ty + TRACK_H

            for s_idx, s in enumerate(segs_by_key[key]):
                if t_cur <= s.start:
                    break
                sx0_f = TL_X0 + (s.start / axis_max_s) * TL_W + (1.0 if s_idx > 0 else 0.0)
                sx1_full = max(sx0_f + s.min_px, TL_X0 + (s.end / axis_max_s) * TL_W - 1.0)
                sx1_cur = TL_X0 + (min(t_cur, s.end) / axis_max_s) * TL_W - (1.0 if t_cur >= s.end else 0.0)
                if t_cur >= s.end and s.min_px > 0:
                    sx1_cur = max(sx1_cur, sx0_f + s.min_px)
                if sx1_cur <= sx0_f + 0.5:
                    continue
                seg_full_w = sx1_full - sx0_f
                seg_cur_w = sx1_cur - sx0_f
                rad = 2 if seg_full_w <= 5 else 6
                if seg_cur_w < rad * 2:
                    d.rectangle([int(round(sx0_f)), ty, int(round(sx1_cur)), ty1], fill=s.fill)
                else:
                    d.rounded_rectangle([int(round(sx0_f)), ty, int(round(sx1_cur)), ty1], radius=rad, fill=s.fill)

                if s.show_label and seg_full_w >= 44:
                    lb = d.textbbox((0, 0), s.short_label, font=f_seg)
                    lw = lb[2] - lb[0]
                    if seg_cur_w >= 10 + lw + 6:
                        draw_vcentered_text(d, sx0_f + 10, (ty + ty1) / 2.0, s.short_label, f_seg, s.text_color, "left")

            if t_cur >= t_done:
                end_caps.append((int(round(TL_X0 + (t_done / axis_max_s) * TL_W)), ty, t_done, key == "mote", row_status(row)))

        # Sweeping playhead + axis labels
        ph_x = int(round(TL_X0 + (t_axis / axis_max_s) * TL_W))
        ph_pill_w = 56
        ph_pill_h = 22
        ph_px0 = max(TL_X0, min(TL_X1 - ph_pill_w, ph_x - ph_pill_w // 2))
        ph_py0 = TL_Y0 + 16
        ph_cx = ph_px0 + ph_pill_w / 2.0

        for sec in range(0, int(axis_max_s) + 1, 5):
            gx = int(round(TL_X0 + (sec / axis_max_s) * TL_W))
            if abs(gx - ph_cx) > 44:
                draw_vcentered_text(d, gx, TL_Y0 + 28, f"{sec}s", f_axis, C_TEXT_SECONDARY, "center")

        d.line([(ph_x, TL_Y0 + 44), (ph_x, TL_Y0 + 44 + 220)], fill=C_TEXT_PRIMARY, width=1)
        d.rounded_rectangle([ph_px0, ph_py0, ph_px0 + ph_pill_w, ph_py0 + ph_pill_h], radius=5, fill=C_TEXT_PRIMARY)
        draw_vcentered_text(d, ph_cx, ph_py0 + ph_pill_h / 2.0, f"{t_axis:.1f}s", f_ph, C_CANVAS, "center")

        # End time pills drawn on top of playhead
        for ex, ty, t_done, is_mote, status in end_caps:
            cy = ty + TRACK_H / 2.0
            if status == "failed":
                # Subtle red cap at the end of the bar marks exactly where it failed.
                d.rounded_rectangle([ex - 2, ty - 1, ex + 2, ty + TRACK_H + 1], radius=2, fill=C_RED_SOLID)
                txt = f"FAILED {t_done:.1f}s"
                tw = d.textbbox((0, 0), txt, font=f_ph)[2]
                cw = 10 + 11 + 5 + tw + 10
                ch = 24
                cx0 = ex + 10 if ex + 10 + cw <= TL_X1 else max(TL_X0, ex - 10 - cw)
                cy0 = cy - ch / 2.0
                d.rounded_rectangle([cx0, cy0, cx0 + cw, cy0 + ch], radius=6, fill=C_RED_FILL, outline=C_RED_BORDER, width=1)
                draw_x_mark(d, cx0 + 15, cy, 10, C_RED_TEXT, width=2)
                draw_vcentered_text(d, cx0 + 25, cy, txt, f_ph, C_RED_TEXT, "left")
            elif is_mote:
                txt = f"DONE {t_done:.1f}s"
                tw = d.textbbox((0, 0), txt, font=f_ph)[2]
                cw = 10 + 11 + 5 + tw + 10
                ch = 24
                cx0 = ex + 10
                cy0 = cy - ch / 2.0
                d.rounded_rectangle([cx0, cy0, cx0 + cw, cy0 + ch], radius=6, fill=C_GREEN_FILL, outline=C_GREEN_BORDER, width=1)
                draw_checkmark(d, cx0 + 15, cy, 10, C_GREEN_TEXT, width=2)
                draw_vcentered_text(d, cx0 + 25, cy, txt, f_ph, C_GREEN_TEXT, "left")
            else:
                txt = f"{t_done:.1f}s"
                tw = d.textbbox((0, 0), txt, font=f_ph)[2]
                if ex + 10 + tw <= TL_X1:
                    draw_vcentered_text(d, ex + 10, cy, txt, f_ph, C_TEXT_SECONDARY, "left")
                else:
                    draw_vcentered_text(d, ex - 10, cy, txt, f_ph, C_TEXT_PRIMARY, "right")

        try:
            proc.stdin.write(img.tobytes())
        except BrokenPipeError as exc:
            raise RuntimeError("ffmpeg closed its input pipe before rendering completed") from exc
        if frame_idx % 150 == 0:
            print(f"  frame {frame_idx}/{n_frames} (t={t_cur:.1f}s)", flush=True)

    try:
        proc.stdin.close()
        rc = proc.wait()
        if rc != 0:
            raise RuntimeError(f"ffmpeg exited with code {rc}")
        verify_mp4(tmp_path)
        os.replace(tmp_path, out_path)
    except BaseException:
        if proc.poll() is None:
            proc.kill()
            proc.wait()
        if os.path.exists(tmp_path):
            os.remove(tmp_path)
        raise
    print(f"DONE: {out_path}")


if __name__ == "__main__":
    main()
