#!/usr/bin/env python3
"""Generate Kong's pixel-mosaic app icon, previews, and badges.

Idempotently synthesizes an analytical continuous-curvature macOS squircle
(1024x1024, CROP_BOX=(100, 100, 924, 924)) and renders Kong's crisp 28px
stepped pixel-mosaic eclipsed ring, escaping faceted moonlet, and trailing
pixel sparks in the two renditions used by macOS's Icon & widget style:
  - default-light: resources/icon.png (@dock) + default-light@{preview,badge}.png
  - default-dark:  default-dark@{dock,preview,badge}.png
"""

from __future__ import annotations

from pathlib import Path
import numpy as np
from PIL import Image, ImageFilter

ROOT = Path(__file__).resolve().parent.parent
OUT_ICON = ROOT / "resources" / "icon.png"
OUT_DIR = ROOT / "resources" / "appicons"

CANVAS = 1024
CROP_BOX = (100, 100, 924, 924)

# 28px pixel-mosaic grid aligned so (500, 520) is cell (0, 0) center and
# app_icons_test.go's ring sample (310, 520) lands inside cell (-7, 0).
CELL = 28
HALF_CELL = CELL // 2
ORIGIN_X, ORIGIN_Y = 500, 520
CUT_CX, CUT_CY = 694, 322
MOON_CX, MOON_CY = 724, 296  # cell (8, -8): symmetric 5x5 chamfered pixel gem
RING_R_IN = 136.0
RING_R_OUT = 218.0
ECLIPSE_CUT_R = 108.0
MOON_R = 64.0

SPARK_CELLS = {
    (5, -5): 16,  # center (640, 380): trailing spark in the eclipse gap
    (6, -6): 12,  # center (668, 352): leading spark along the 45° escape trail
}
SPARK_OVERLAY = {}


def smoothstep(edge0: float, edge1: float, x: np.ndarray) -> np.ndarray:
    t = np.clip((x - edge0) / (edge1 - edge0), 0.0, 1.0)
    return t * t * (3.0 - 2.0 * t)


def alpha_composite(
    dst_rgb: np.ndarray, dst_a: np.ndarray, src_rgb: np.ndarray, src_a: np.ndarray
) -> tuple[np.ndarray, np.ndarray]:
    out_a = src_a + dst_a * (1.0 - src_a)
    safe_a = np.maximum(out_a, 1e-6)
    out_rgb = (
        src_rgb * src_a[..., None] + dst_rgb * (dst_a * (1.0 - src_a))[..., None]
    ) / safe_a[..., None]
    out_rgb = np.where(out_a[..., None] > 1e-6, out_rgb, 0.0)
    return out_rgb, out_a


def hex_rgb(value: str) -> np.ndarray:
    h = value.lstrip("#")
    return np.array([int(h[0:2], 16), int(h[2:4], 16), int(h[4:6], 16)], dtype=np.float32)


def lerp_rgb(c0: np.ndarray, c1: np.ndarray, t: float) -> np.ndarray:
    t = float(np.clip(t, 0.0, 1.0))
    return c0 * (1.0 - t) + c1 * t


def build_squircle_geometry() -> dict[str, np.ndarray]:
    """Build analytical continuous-curvature macOS squircle SDF inside CROP_BOX."""
    yy, xx = np.mgrid[0:CANVAS, 0:CANVAS].astype(np.float32)
    xx += 0.5
    yy += 0.5

    dx = xx - 512.0
    dy = yy - 512.0
    ax = np.abs(dx)
    ay = np.abs(dy)
    radius = 411.85
    exp_p = 4.6

    f = (ax / radius) ** exp_p + (ay / radius) ** exp_p - 1.0
    gx = exp_p * (np.maximum(ax, 1e-4) ** (exp_p - 1.0)) / (radius**exp_p)
    gy = exp_p * (np.maximum(ay, 1e-4) ** (exp_p - 1.0)) / (radius**exp_p)
    gmag = np.hypot(gx, gy)
    safe_g = np.maximum(gmag, (exp_p / radius) * 0.05)

    sdf_plate = f / safe_g
    alpha_plate = smoothstep(0.55, -0.55, sdf_plate)
    # Clamp strictly outside CROP_BOX (100..924) so crop/preview are exact.
    in_crop = (xx >= CROP_BOX[0]) & (xx <= CROP_BOX[2]) & (yy >= CROP_BOX[1]) & (yy <= CROP_BOX[3])
    alpha_plate = np.where(in_crop, alpha_plate, 0.0)

    dist_in = np.maximum(-sdf_plate, 0.0)
    pnx = np.sign(dx) * gx / np.maximum(gmag, 1e-6)
    pny = np.sign(dy) * gy / np.maximum(gmag, 1e-6)

    return {
        "xx": xx,
        "yy": yy,
        "alpha_plate": alpha_plate,
        "dist_in": dist_in,
        "pnx": pnx,
        "pny": pny,
    }


def variant_palettes() -> dict[str, dict]:
    return {
        "default-light": {
            "plate_tl": hex_rgb("#f3f5fc"),
            "plate_br": hex_rgb("#e8ecf8"),
            "grid_rgb": hex_rgb("#171926"),
            "grid_alpha": 0.045,
            "rim_top": hex_rgb("#ffffff"),
            "rim_top_alpha": 0.85,
            "rim_bot": hex_rgb("#bcc5de"),
            "rim_bot_alpha": 0.45,
            "shadow_rgb": hex_rgb("#1c2340"),
            "shadow_alpha": 0.16,
            "coral": hex_rgb("#d95338"),
            "amber": hex_rgb("#eda01f"),
            "violet": hex_rgb("#7c4dff"),
            "sapphire": hex_rgb("#2589bd"),
            "moon_hi": hex_rgb("#a5f3fc"),
            "moon_mid": hex_rgb("#2589bd"),
            "moon_deep": hex_rgb("#1d4ed8"),
            "spark_rgb": hex_rgb("#eda01f"),
            "spark_hi": hex_rgb("#38bdf8"),
            "stars": ("coral", "violet", "sapphire"),
            "dark": False,
        },
        "default-dark": {
            "plate_tl": hex_rgb("#10131e"),
            "plate_br": hex_rgb("#181d2e"),
            "grid_rgb": hex_rgb("#eef0f8"),
            "grid_alpha": 0.045,
            "rim_top": hex_rgb("#48557d"),
            "rim_top_alpha": 0.45,
            "rim_bot": hex_rgb("#080a10"),
            "rim_bot_alpha": 0.70,
            "shadow_rgb": hex_rgb("#05070d"),
            "shadow_alpha": 0.55,
            "coral": hex_rgb("#e07a5f"),
            "amber": hex_rgb("#fbbf24"),
            "violet": hex_rgb("#a78bfa"),
            "sapphire": hex_rgb("#38bdf8"),
            "moon_hi": hex_rgb("#cffafe"),
            "moon_mid": hex_rgb("#38bdf8"),
            "moon_deep": hex_rgb("#2563eb"),
            "spark_rgb": hex_rgb("#fbbf24"),
            "spark_hi": hex_rgb("#67e8f9"),
            "stars": ("coral", "violet", "sapphire"),
            "dark": True,
        },
    }


def ring_tile_color(gx: int, gy: int, pal: dict) -> np.ndarray:
    """Flat stepped color around the eclipsed ring, evaluated at cell center."""
    cx = ORIGIN_X + gx * CELL
    cy = ORIGIN_Y + gy * CELL
    ang = np.degrees(np.arctan2(cy - ORIGIN_Y, cx - ORIGIN_X))  # -180..180
    phase = (ang + 360.0) % 360.0
    # Smoothly cycle coral -> rose -> violet -> sapphire-cyan -> violet -> coral -> amber
    # around all 360° with zero flat monochrome spans.
    anchors = [
        (0.0, pal["coral"]),
        (45.0, lerp_rgb(pal["coral"], pal["violet"], 0.45)),
        (90.0, pal["violet"]),
        (135.0, lerp_rgb(pal["violet"], pal["sapphire"], 0.55)),
        (180.0, pal["sapphire"]),
        (225.0, lerp_rgb(pal["sapphire"], pal["violet"], 0.55)),
        (265.0, lerp_rgb(pal["violet"], pal["coral"], 0.50)),
        (295.0, pal["coral"]),
        (330.0, pal["amber"]),
        (360.0, pal["coral"]),
    ]
    for i in range(len(anchors) - 1):
        a0, c0 = anchors[i]
        a1, c1 = anchors[i + 1]
        if a0 <= phase <= a1:
            t = (phase - a0) / max(a1 - a0, 1.0)
            t_step = round(t * 3.0) / 3.0
            return lerp_rgb(c0, c1, t_step)
    return pal["coral"]


def moon_tile_color(gx: int, gy: int, pal: dict) -> np.ndarray:
    """Stepped ice-cyan/sapphire crystal facets on the escaping pixel moonlet."""
    # Moonlet center cell is (8, -8) -> (724, 296).
    diag = (gx - 8) + (gy + 8)
    if diag <= -2:
        return pal["moon_hi"]
    if diag <= 0:
        return lerp_rgb(pal["moon_hi"], pal["moon_mid"], 0.50)
    if diag <= 1:
        return pal["moon_mid"]
    return lerp_rgb(pal["moon_mid"], pal["moon_deep"], 0.78)


def build_tile_layers(pal: dict) -> tuple[np.ndarray, np.ndarray, np.ndarray]:
    """Rasterize crisp 28px stepped tiles (with 2px recessed groove & pixel bevels)
    plus crisp offset shadow mask on the 1024x1024 canvas."""
    fg_rgb = np.zeros((CANVAS, CANVAS, 3), dtype=np.float32)
    fg_a = np.zeros((CANVAS, CANVAS), dtype=np.float32)
    sh_mask = np.zeros((CANVAS, CANVAS), dtype=np.float32)

    is_mono = pal.get("mono", False)

    def paint_square_tile(
        gx: int,
        gy: int,
        base_rgb: np.ndarray,
        box_size: int = 26,
        tile_alpha: float = 1.0,
        hi_strength: float = 0.34,
        lo_strength: float = 0.28,
        cast_shadow: bool = True,
    ):
        cx = ORIGIN_X + gx * CELL
        cy = ORIGIN_Y + gy * CELL
        half = box_size // 2
        x0, x1 = cx - half, cx - half + box_size
        y0, y1 = cy - half, cy - half + box_size
        if x0 < 0 or y0 < 0 or x1 > CANVAS or y1 > CANVAS:
            return

        tile = np.broadcast_to(base_rgb, (box_size, box_size, 3)).copy()
        shadow_target = pal.get("bevel_shadow_rgb", np.array([8.0, 10.0, 22.0], dtype=np.float32))
        hi_col = lerp_rgb(base_rgb, np.array([255.0, 255.0, 255.0], dtype=np.float32), hi_strength)
        lo_col = lerp_rgb(base_rgb, shadow_target, lo_strength)
        corner_hi = lerp_rgb(base_rgb, np.array([255.0, 255.0, 255.0], dtype=np.float32), min(0.75, hi_strength * 1.5))

        bevel = 2 if box_size >= 18 else 1
        # Bottom-right bevel shadow first, then top-left bevel highlight so top-left corners look crisp.
        tile[-bevel:, :] = lo_col
        tile[:, -bevel:] = lo_col
        tile[:bevel, :] = hi_col
        tile[:, :bevel] = hi_col
        tile[:bevel, :bevel] = corner_hi

        # Blend onto fg arrays.
        dst_rgb = fg_rgb[y0:y1, x0:x1]
        dst_a = fg_a[y0:y1, x0:x1]
        src_a = np.full((box_size, box_size), tile_alpha, dtype=np.float32)
        new_rgb, new_a = alpha_composite(dst_rgb, dst_a, tile, src_a)
        fg_rgb[y0:y1, x0:x1] = new_rgb
        fg_a[y0:y1, x0:x1] = new_a

        if cast_shadow:
            sx0, sx1 = x0 + 8, x1 + 8
            sy0, sy1 = y0 + 10, y1 + 10
            sh_mask[sy0:sy1, sx0:sx1] = np.maximum(sh_mask[sy0:sy1, sx0:sx1], tile_alpha)

    # 1. Sample 28x28 cell centers for the Eclipsed Ring & Escaping Moonlet.
    for gy in range(-11, 10):
        for gx in range(-10, 12):
            cx = ORIGIN_X + gx * CELL
            cy = ORIGIN_Y + gy * CELL
            dr = float(np.hypot(cx - ORIGIN_X, cy - ORIGIN_Y))
            dm = float(np.hypot(cx - MOON_CX, cy - MOON_CY))
            dc = float(np.hypot(cx - CUT_CX, cy - CUT_CY))
            if dm <= MOON_R:
                col = moon_tile_color(gx, gy, pal)
                alpha = 0.88 if is_mono else 1.0
                paint_square_tile(gx, gy, col, box_size=26, tile_alpha=alpha, hi_strength=0.40, lo_strength=0.34 if is_mono else 0.26)
            elif RING_R_IN <= dr <= RING_R_OUT and dc >= ECLIPSE_CUT_R:
                col = ring_tile_color(gx, gy, pal)
                alpha = 0.80 if is_mono else 1.0
                paint_square_tile(gx, gy, col, box_size=26, tile_alpha=alpha, hi_strength=0.32, lo_strength=0.36 if is_mono else 0.28)

    # 2. Trailing pixel sparks in the eclipse gap / inner wake.
    for (gx, gy), sz in SPARK_CELLS.items():
        col = pal["spark_hi"] if sz <= 12 else pal["spark_rgb"]
        alpha = 0.85 if is_mono else 1.0
        paint_square_tile(gx, gy, col, box_size=sz, tile_alpha=alpha, hi_strength=0.45, lo_strength=0.20)

    # 3. Crisp bright spark glint at (4, -4) / (612, 408) on the wake boundary.
    for (gx, gy), sz in SPARK_OVERLAY.items():
        paint_square_tile(
            gx,
            gy,
            pal["spark_hi"],
            box_size=sz,
            tile_alpha=0.90 if is_mono else 0.92,
            hi_strength=0.55,
            lo_strength=0.18,
            cast_shadow=False,
        )

    return fg_rgb, fg_a, sh_mask


def paint_corner_stars(plate_rgb: np.ndarray, pal: dict):
    """Paint tiny crisp pixel stars in the open corners of the squircle plate."""
    # (gx, gy, square_px, color_slot, alpha)
    star_specs = [
        (-11, -9, 10, 0, 0.72),
        (-9, -10, 8, 1, 0.58),
        (-10, -7, 8, 2, 0.65),
        (-11, 8, 10, 2, 0.68),
        (-9, 10, 8, 1, 0.52),
        (9, 9, 10, 0, 0.70),
        (11, 7, 8, 2, 0.65),
        (10, 10, 8, 1, 0.50),
        (-1, -11, 8, 2, 0.55),
    ]
    slots = [pal[k] for k in pal["stars"]]
    for gx, gy, sz, slot, alpha in star_specs:
        cx = ORIGIN_X + gx * CELL
        cy = ORIGIN_Y + gy * CELL
        half = sz // 2
        x0, x1 = cx - half, cx - half + sz
        y0, y1 = cy - half, cy - half + sz
        col = slots[slot]
        if pal.get("mono"):
            alpha *= 0.85
        plate_rgb[y0:y1, x0:x1] = plate_rgb[y0:y1, x0:x1] * (1.0 - alpha) + col * alpha


def paint_variant(variant: str, geom: dict[str, np.ndarray], pal: dict) -> Image.Image:
    xx, yy = geom["xx"], geom["yy"]
    alpha_plate = geom["alpha_plate"]
    dist_in = geom["dist_in"]
    pny = geom["pny"]

    u = np.clip((xx - 100.0) / 824.0, 0.0, 1.0)
    v = np.clip((yy - 100.0) / 824.0, 0.0, 1.0)
    diag = np.clip(0.5 * (u + v), 0.0, 1.0)

    # Diagonal plate base gradient.
    plate_rgb = pal["plate_tl"] * (1.0 - diag[..., None]) + pal["plate_br"] * diag[..., None]

    # Subtle ambient radial lift behind the mark center (500, 520).
    radial = np.exp(-(((xx - ORIGIN_X) / 360.0) ** 2 + ((yy - ORIGIN_Y) / 360.0) ** 2))
    if pal["dark"]:
        lift = pal["violet"] * 0.07 + pal["sapphire"] * 0.04
        plate_rgb = np.clip(plate_rgb + radial[..., None] * lift, 0.0, 255.0)
    elif not pal.get("mono"):
        # Faint cool/warm corner atmosphere on light plates without touching center purity.
        tl_tint = np.exp(-((u - 0.10) ** 2 + (v - 0.12) ** 2) / 0.20) * 0.05
        br_tint = np.exp(-((u - 0.90) ** 2 + (v - 0.88) ** 2) / 0.22) * 0.05
        plate_rgb = plate_rgb * (1.0 - tl_tint[..., None]) + pal["sapphire"] * tl_tint[..., None]
        plate_rgb = plate_rgb * (1.0 - br_tint[..., None]) + pal["coral"] * br_tint[..., None]

    # Subtle 28px pixel-matrix grid aligned to cell boundaries (x - 486) % 28 == 0.
    grid_x = ((np.arange(CANVAS) - (ORIGIN_X - HALF_CELL)) % CELL) == 0
    grid_y = ((np.arange(CANVAS) - (ORIGIN_Y - HALF_CELL)) % CELL) == 0
    grid_mask = (grid_y[:, None] | grid_x[None, :]).astype(np.float32)
    ga = pal["grid_alpha"] * grid_mask
    plate_rgb = plate_rgb * (1.0 - ga[..., None]) + pal["grid_rgb"] * ga[..., None]

    # Tiny crisp corner pixel stars.
    paint_corner_stars(plate_rgb, pal)

    # Crisp squircle edge rim highlight (top) + subtle edge shade (bottom).
    rim_band = np.exp(-((dist_in - 1.5) / 2.2) ** 2)
    top_weight = np.clip(0.75 - 0.85 * v - 0.25 * pny, 0.0, 1.0)
    bot_weight = np.clip((v - 0.50) * 1.4 + np.maximum(pny, 0.0) * 0.4, 0.0, 1.0)
    top_a = rim_band * top_weight * pal["rim_top_alpha"]
    bot_a = rim_band * bot_weight * pal["rim_bot_alpha"]
    plate_rgb = plate_rgb * (1.0 - top_a[..., None]) + pal["rim_top"] * top_a[..., None]
    plate_rgb = plate_rgb * (1.0 - bot_a[..., None]) + pal["rim_bot"] * bot_a[..., None]

    fg_rgb, fg_a, sh_mask = build_tile_layers(pal)

    if pal.get("mono"):
        # Frosted translucent Liquid Glass plate: ~0.35 alpha at (60, 60) -> ~90/255.
        plate_frost = 0.34 + 0.05 * (1.0 - v) + 0.03 * (1.0 - u)
        inner_rim = np.exp(-((dist_in - 6.0) / 8.0) ** 2) * 0.14
        plate_a = np.clip(plate_frost + 0.58 * rim_band * np.clip(0.6 + 0.4 * (1.0 - v), 0.35, 1.0) + inner_rim, 0.0, 0.92) * alpha_plate
        # Crisp cast shadow under frosted tiles.
        sh_a = sh_mask * pal["shadow_alpha"] * alpha_plate
        out_rgb, out_a = alpha_composite(plate_rgb, plate_a, pal["shadow_rgb"], sh_a)
        out_rgb, out_a = alpha_composite(out_rgb, out_a, fg_rgb, fg_a * alpha_plate)
    else:
        # Crisp offset pixel drop shadow onto opaque squircle plate.
        sh_a = sh_mask * pal["shadow_alpha"]
        plate_rgb = plate_rgb * (1.0 - sh_a[..., None]) + pal["shadow_rgb"] * sh_a[..., None]
        if pal["dark"]:
            # Subtle pixel-stepped atmospheric glow around bright tiles on dark plates.
            glow_src = fg_rgb * fg_a[..., None]
            glow_img = Image.fromarray(np.clip(glow_src, 0, 255).astype(np.uint8), mode="RGB").filter(
                ImageFilter.GaussianBlur(radius=14.0)
            )
            glow_arr = np.array(glow_img, dtype=np.float32)
            plate_rgb = np.clip(plate_rgb + glow_arr * 0.14, 0.0, 255.0)
        out_rgb, out_a = alpha_composite(plate_rgb, np.ones_like(alpha_plate), fg_rgb, fg_a)
        out_a = alpha_plate

    rgba = np.zeros((CANVAS, CANVAS, 4), dtype=np.uint8)
    rgba[:, :, :3] = np.clip(np.round(out_rgb), 0, 255).astype(np.uint8)
    rgba[:, :, 3] = np.clip(np.round(out_a * 255.0), 0, 255).astype(np.uint8)
    return Image.fromarray(rgba, mode="RGBA")


def make_preview_from_dock(
    dock_img: Image.Image,
    mask_shadow_exterior_only: bool = False,
    plate_alpha_1024: np.ndarray | None = None,
) -> Image.Image:
    """Create 256x256 @preview.png with 224x224 squircle at (16, 13) and soft exterior shadow."""
    cropped = dock_img.crop(CROP_BOX)
    fg_224 = cropped.convert("RGBa").resize((224, 224), Image.Resampling.LANCZOS).convert("RGBA")

    canvas_fg = Image.new("RGBA", (256, 256), (0, 0, 0, 0))
    canvas_fg.paste(fg_224, (16, 13))

    if plate_alpha_1024 is not None:
        plate_crop = Image.fromarray(
            np.clip(np.round(plate_alpha_1024[100:924, 100:924] * 255.0), 0, 255).astype(np.uint8),
            mode="L",
        )
        plate_224 = plate_crop.resize((224, 224), Image.Resampling.LANCZOS)
        sil = Image.new("L", (256, 256), 0)
        sil.paste(plate_224, (16, 13))
    else:
        sil = canvas_fg.split()[3]

    shadow_alpha = Image.new("L", (256, 256), 0)
    shadow_alpha.paste(sil, (0, 4))
    shadow_alpha = shadow_alpha.filter(ImageFilter.GaussianBlur(radius=6.0))
    sh_arr = np.array(shadow_alpha, dtype=np.float32) / 255.0
    sh_arr = sh_arr * (0.28 if mask_shadow_exterior_only else 0.30)
    if mask_shadow_exterior_only:
        sil_arr = np.array(sil, dtype=np.float32) / 255.0
        sh_arr = sh_arr * (1.0 - sil_arr)

    shadow_rgba = np.zeros((256, 256, 4), dtype=np.uint8)
    shadow_rgba[:, :, 3] = np.clip(np.round(sh_arr * 255.0), 0, 255).astype(np.uint8)
    shadow_img = Image.fromarray(shadow_rgba, mode="RGBA")
    return Image.alpha_composite(shadow_img, canvas_fg)


def make_badge_from_dock(dock_img: Image.Image) -> Image.Image:
    """Create 128x128 full-bleed squircle @badge.png for tray headers and onboarding."""
    cropped = dock_img.crop(CROP_BOX)
    return cropped.convert("RGBa").resize((128, 128), Image.Resampling.LANCZOS).convert("RGBA")


def verify_outputs():
    """Verify every Go test invariant from app_icons_test.go against saved PNGs."""
    dock_paths = {
        "default-light": OUT_ICON,
        "default-dark": OUT_DIR / "default-dark@dock.png",
    }
    samples = {}
    for name, path in dock_paths.items():
        im = Image.open(path).convert("RGBA")
        assert im.size == (1024, 1024), f"{name} size {im.size}"
        assert im.getpixel((0, 0))[3] == 0, f"{name} corner alpha != 0"
        assert im.getpixel((512, 512))[3] == 255, f"{name} center alpha != 255"
        c_px = im.getpixel((512, 512))
        r_px = im.getpixel((310, 520))
        samples[name] = (c_px, r_px)
        # Verify tile interior at (310, 520) is crisp flat tile color (matching neighboring tile core pixel).
        assert im.getpixel((310, 520)) == im.getpixel((304, 520)), f"{name} tile (-7,0) not flat at (310,520)"

        badge = Image.open(OUT_DIR / f"{name}@badge.png").convert("RGBA")
        assert badge.size == (128, 128), f"{name} badge size {badge.size}"
        prev = Image.open(OUT_DIR / f"{name}@preview.png").convert("RGBA")
        assert prev.size == (256, 256), f"{name} preview size {prev.size}"

    names = list(samples.keys())
    for i in range(len(names)):
        for j in range(i + 1, len(names)):
            assert samples[names[i]] != samples[names[j]], f"duplicate sample pair {names[i]} == {names[j]}"

    print("verified all dock, preview, badge, and tile crispness invariants:", samples)


def main():
    OUT_DIR.mkdir(parents=True, exist_ok=True)
    geom = build_squircle_geometry()
    pals = variant_palettes()

    for variant in ("default-light", "default-dark"):
        dock_img = paint_variant(variant, geom, pals[variant])
        dock_path = OUT_ICON if variant == "default-light" else OUT_DIR / f"{variant}@dock.png"
        dock_img.save(dock_path, optimize=True)
        make_preview_from_dock(dock_img).save(OUT_DIR / f"{variant}@preview.png", optimize=True)
        make_badge_from_dock(dock_img).save(OUT_DIR / f"{variant}@badge.png", optimize=True)

    for p in [OUT_ICON, *sorted(OUT_DIR.glob("*.png"))]:
        im = Image.open(p)
        print(f"wrote {p.relative_to(ROOT)} {im.size} {im.mode} ({p.stat().st_size} bytes)")

    verify_outputs()


if __name__ == "__main__":
    main()
