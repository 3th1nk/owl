# 读取 Go 侧落盘的大尺寸 1x1 卷积数据，用 numpy（系统 BLAS）重算并逐元素比对；顺带报 numpy 自己的吞吐。
# 用法：python bigcheck.py <数据目录>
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
    print("%s：%.2f GFLOP | 元素数 %d | max|diff| %.2e（输出量级 %.1f）| %s | numpy 矩阵乘 %.2f ms = %.0f GFLOP/s" % (
        tag, gflop, out.size, diff.max(), np.abs(ref).max(),
        "逐元素一致" if diff.max() < 1e-2 * np.abs(ref).max() and diff.max() < 2e-2 else "超出容差",
        dt * 1000, gflop / dt))
