# Read large 1x1 convolution data dumped by the Go side, recompute with numpy (system BLAS) and compare elementwise; also reports numpy throughput.
# Usage: python bigcheck.py <data dir>
import glob
import os
import re
import sys
import time

import numpy as np

d = sys.argv[1]
for p in sorted(glob.glob(os.path.join(d, "out_*.f32"))):
    m = re.match(r"out_n(\d+)_h(\d+)_w(\d+)_c(\d+)\.f32", os.path.basename(p))
    n, h, w, c = map(int, m.groups())
    tag = "n%d_h%d_w%d_c%d" % (n, h, w, c)
    inp = np.fromfile(os.path.join(d, "in_" + tag + ".f32"), dtype=np.float32).reshape(n * h * w, c)
    k = np.fromfile(os.path.join(d, "k_" + tag + ".f32"), dtype=np.float32).reshape(c, c)
    out = np.fromfile(p, dtype=np.float32).reshape(n * h * w, c)
    ref = inp @ k
    diff = np.abs(ref - out)
    gflop = n * h * w * c * c * 2 / 1e9
    inp @ k
    t = time.perf_counter()
    for _ in range(10):
        inp @ k
    dt = (time.perf_counter() - t) / 10
    print("%s: %.2f GFLOP | elements %d | max|diff| %.2e (output magnitude %.1f) | %s | numpy matmul %.2f ms = %.0f GFLOP/s" % (
        tag, gflop, out.size, diff.max(), np.abs(ref).max(),
        "elementwise match" if diff.max() < 1e-2 * np.abs(ref).max() and diff.max() < 2e-2 else "out of tolerance",
        dt * 1000, gflop / dt))
