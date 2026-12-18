#!/usr/bin/env python3
"""Generate full-model cross-check references: onnxruntime forward inputs and outputs, dumped as a custom binary.

Format (input.bin / expect.bin identical): magic "OWLDMP1" + int32 ndim +
ndim x int32 dims (logical NCHW) + float32 data (NCHW order).
Read by the Go cross-check test: internal/ocr/build/build_test.go (OWL_S0B_DUMP points to this dir).

Usage: python3 ort_dump.py <model file> <input shape N,C,H,W> <output dir>
"""
import struct
import sys

import numpy as np
import onnxruntime as ort


def write_tensor(path, arr):
    arr = np.ascontiguousarray(arr, dtype=np.float32)
    with open(path, "wb") as f:
        f.write(b"OWLDMP1")
        f.write(struct.pack("<i", arr.ndim))
        f.write(struct.pack(f"<{arr.ndim}i", *arr.shape))
        f.write(arr.tobytes())


def main():
    model, shape_str, outdir = sys.argv[1], sys.argv[2], sys.argv[3]
    shape = [int(v) for v in shape_str.split(",")]
    sess = ort.InferenceSession(model, providers=["CPUExecutionProvider"])
    name = sess.get_inputs()[0].name
    x = np.random.default_rng(42).standard_normal(shape, dtype=np.float32)
    out = sess.run(None, {name: x})[0]
    write_tensor(f"{outdir}/input.bin", x)
    write_tensor(f"{outdir}/expect.bin", out)
    print(f"{model}: in {x.shape} -> out {out.shape}, written to {outdir}")


if __name__ == "__main__":
    main()
