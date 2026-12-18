# Verify that IR-lowered copies pass the onnx checker and give bit-identical outputs to the originals under the same runtime.
# Usage: python3 lower_ir_check.py <original model dir> <lowered dir>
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
    # Dynamic dims: batch dim 1, others 64 (multiple of 32, detection model downsampling requirement).
    shape = [d if isinstance(d, int) and d > 0 else (1 if i == 0 else 64) for i, d in enumerate(a.get_inputs()[0].shape)]
    x = np.random.RandomState(0).uniform(-1, 1, size=shape).astype(np.float32)
    same = all(np.array_equal(p, q) for p, q in zip(a.run(None, {a.get_inputs()[0].name: x}),
                                                   b.run(None, {b.get_inputs()[0].name: x})))
    print("%-48s IR %d | opset %-18s | checker passed | bit-identical output: %s" % (name, m.ir_version, opsets, same))
