#!/usr/bin/env python3
"""生成整模型对拍参照：onnxruntime 前向的输入与输出，落盘为自定义二进制。

格式（input.bin / expect.bin 同构）：magic "OWLDMP1" + int32 ndim +
ndim×int32 dims（逻辑 NCHW）+ float32 数据（NCHW 顺序）。
Go 侧对拍测试读入：internal/ocr/build/build_test.go（OWL_S0B_DUMP 指向本目录）。

用法：python3 ort_dump.py <模型文件> <输入形状 N,C,H,W> <输出目录>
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
