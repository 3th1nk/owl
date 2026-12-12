# onnxruntime 整模型基线：全核与单线程延迟。用法：python3 ort_bench.py <模型目录>
import sys, time
import numpy as np
import onnxruntime as ort

model_dir = sys.argv[1]
jobs = [
    ("det small  1248x1760", "PP-OCRv6_det_small.onnx", [1, 3, 1248, 1760], 5),
    ("det medium 1248x1760", "PP-OCRv6_det_medium.onnx", [1, 3, 1248, 1760], 3),
    ("rec small  b1 48x320", "PP-OCRv6_rec_small.onnx", [1, 3, 48, 320], 20),
    ("rec small  b6 48x640", "PP-OCRv6_rec_small.onnx", [6, 3, 48, 640], 10),
    ("rec medium b6 48x640", "PP-OCRv6_rec_medium.onnx", [6, 3, 48, 640], 5),
    ("cls x1_0   b6 80x160", "ch_PP-LCNet_x1_0_textline_ori_cls_server.onnx", [6, 3, 80, 160], 50),
]
print("onnxruntime %s | numpy %s | 物理输入形状的随机数据" % (ort.__version__, np.__version__))
print("%-24s %12s %12s" % ("模型", "全核 ms/次", "单线程 ms/次"))
for label, fname, shape, iters in jobs:
    try:
        sess = ort.InferenceSession("%s/%s" % (model_dir, fname), ort.SessionOptions(), providers=["CPUExecutionProvider"])
    except Exception as e:
        print("%-24s 跳过（%s）" % (label, str(e)[:70]))
        continue
    name = sess.get_inputs()[0].name
    x = np.random.RandomState(0).uniform(-1, 1, size=shape).astype(np.float32)
    sess.run(None, {name: x})
    sess.run(None, {name: x})
    t = time.perf_counter()
    for _ in range(iters):
        sess.run(None, {name: x})
    full = (time.perf_counter() - t) / iters * 1000
    so1 = ort.SessionOptions()
    so1.intra_op_num_threads = 1
    s1 = ort.InferenceSession("%s/%s" % (model_dir, fname), so1, providers=["CPUExecutionProvider"])
    s1.run(None, {name: x})
    t = time.perf_counter()
    for _ in range(iters):
        s1.run(None, {name: x})
    single = (time.perf_counter() - t) / iters * 1000
    print("%-24s %12.1f %12.1f" % (label, full, single))
