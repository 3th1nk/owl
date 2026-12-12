# 验证只降 IR 版本的副本能通过 onnx 检查器，且在同一运行时下输出与原文件逐位一致。
# 用法：python3 lower_ir_check.py <原模型目录> <降版本后的目录>
import os
import sys

import numpy as np
import onnx
import onnxruntime as ort

src, dst = sys.argv[1], sys.argv[2]
so = ort.SessionOptions()
so.intra_op_num_threads = 2
so.log_severity_level = 3
for name in sorted(os.listdir(dst)):
    if not name.endswith(".onnx"):
        continue
    m = onnx.load(os.path.join(dst, name))
    onnx.checker.check_model(m, full_check=True)
    opsets = ",".join("%s%d" % (o.domain or "ai.onnx", o.version) for o in m.opset_import)
    a = ort.InferenceSession(os.path.join(src, name), so, providers=["CPUExecutionProvider"])
    b = ort.InferenceSession(os.path.join(dst, name), so, providers=["CPUExecutionProvider"])
    # 动态维：批维填 1，其余填 64（32 的倍数，检测模型的下采样要求）。
    shape = [d if isinstance(d, int) and d > 0 else (1 if i == 0 else 64) for i, d in enumerate(a.get_inputs()[0].shape)]
    x = np.random.RandomState(0).uniform(-1, 1, size=shape).astype(np.float32)
    same = all(np.array_equal(p, q) for p, q in zip(a.run(None, {a.get_inputs()[0].name: x}),
                                                   b.run(None, {b.get_inputs()[0].name: x})))
    print("%-48s IR %d | opset %-18s | 检查器通过 | 输出逐位一致: %s" % (name, m.ir_version, opsets, same))
