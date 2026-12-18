#!/usr/bin/env python3
"""Generate per-stage reference dumps of the formula preprocessing chain (cross-checked by Go formula_pre_test.go).

Usage: <venv-python> tools/gen-formula-ref.py <output dir>
      (script depends on Pillow and numpy; use a Python interpreter with both installed)

Processor logic is inlined from MinerU mineru/model/mfr/pp_formulanet/processors.py
(Apache-2.0), behavior unchanged: crop_margin -> short-side resize(BILINEAR) ->
thumbnail (default BICUBIC + reducing_gap=2) -> center pad -> normalize ->
grayscale (0.114R+0.587G+0.299B) -> pad to multiple of 16.

Output: <dir>/case<N>/{stage0..3.bin, final.bin, meta.json}; run Go tests with
OWL_FORMULA_PRE_REF=<dir>.
"""

import json
import math
import os
import sys

import numpy as np
from PIL import Image, ImageOps


def crop_margin(img):
    data = np.array(img.convert("L")).astype(np.uint8)
    max_val, min_val = data.max(), data.min()
    if max_val == min_val:
        return img
    data = (data - min_val) / (max_val - min_val) * 255
    gray = 255 * (data < 200).astype(np.uint8)
    ys, xs = np.nonzero(gray)
    if xs.size == 0:
        return img.crop((0, 0, 0, 0))
    return img.crop((int(xs.min()), int(ys.min()), int(xs.max()) + 1, int(ys.max()) + 1))


def _resized(w, h, size):
    short, long = (w, h) if w <= h else (h, w)
    new_short, new_long = size, int(size * long / short)
    new_w, new_h = (new_short, new_long) if w <= h else (new_long, new_short)
    return new_h, new_w


def transform(img):
    mean = np.array([0.7931] * 3, dtype="float32").reshape(1, 1, 3)
    std = np.array([0.1738] * 3, dtype="float32").reshape(1, 1, 3)
    x = (img.astype("float32") * (1 / 255.0) - mean) / std
    # gray_image(img, color_order='bgr') on RGB-ordered array = ch0*0.114+ch1*0.587+ch2*0.299
    gray = x[:, :, 0] * 0.114 + x[:, :, 1] * 0.587 + x[:, :, 2] * 0.299
    return np.stack([gray] * 3, axis=2)


def format16(img):
    im_h, im_w = img.shape[:2]
    dh = int(np.ceil(im_h / 16)) * 16
    dw = int(np.ceil(im_w / 16)) * 16
    g = img[:, :, 0]
    return np.pad(g, ((0, dh - im_h), (0, dw - im_w)), constant_values=1)


def synth_formula(rng, w, h):
    """Synthesize a formula sample: black stroke segments on white background."""
    img = np.full((h, w, 3), 255, dtype=np.uint8)
    for _ in range(max(w * h // 30, 200)):
        y0 = rng.integers(0, h - 6)
        x0 = rng.integers(0, w - 20)
        img[y0:y0 + rng.integers(2, 6), x0:x0 + rng.integers(4, 18)] = 0
    return img


def main() -> None:
    py, out_root = sys.argv[1], sys.argv[2] if len(sys.argv) >= 3 else "/tmp/fml-pre-ref"
    os.makedirs(out_root, exist_ok=True)
    rng = np.random.default_rng(20261215)
    sizes = [(1600, 400), (600, 500), (120, 90)]
    for k, (w, h) in enumerate(sizes):
        img = synth_formula(rng, w, h)
        case = os.path.join(out_root, f"case{k}")
        os.makedirs(case, exist_ok=True)
        img.tofile(os.path.join(case, "stage0.bin"))
        c0 = crop_margin(Image.fromarray(img).convert("RGB"))
        np.array(c0).tofile(os.path.join(case, "stage1.bin"))
        meta = {"w": w, "h": h, "crop_w": c0.width, "crop_h": c0.height}
        if c0.width and c0.height:
            c1 = c0.resize(
                tuple(_resized(c0.width, c0.height, 384)[::-1]), resample=Image.BILINEAR
            )
            np.array(c1).tofile(os.path.join(case, "stage2.bin"))
            meta.update({"rs_w": c1.width, "rs_h": c1.height})
            c1.thumbnail((384, 384))
            np.array(c1).tofile(os.path.join(case, "stage3.bin"))
            meta.update({"th_w": c1.width, "th_h": c1.height})
            # center pad (img_decode tail) -> transform -> format16
            dw, dh = 384 - c1.width, 384 - c1.height
            pw, ph = dw // 2, dh // 2
            dec = np.array(ImageOps.expand(c1, (pw, ph, dw - pw, dh - ph)))
            out = format16(transform(dec)).astype("<f4")
            out.tofile(os.path.join(case, "final.bin"))
            meta["final_h"], meta["final_w"] = out.shape
        with open(os.path.join(case, "meta.json"), "w") as f:
            json.dump(meta, f)
    print(f"written: {out_root}/case0..{len(sizes)-1}")


if __name__ == "__main__":
    main()
