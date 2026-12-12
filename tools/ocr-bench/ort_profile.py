# onnxruntime 按算子类别的耗时分解：开内置 profiling 跑若干次，按类别汇总节点耗时；卷积类另算有效算力。
# 用法：python3 ort_profile.py <模型文件> <输入形状，如 1,3,1248,1760> [线程数，缺省不限]
import collections
import json
import os
import sys
import tempfile

import numpy as np
import onnxruntime as ort

model = sys.argv[1]
shape = [int(v) for v in sys.argv[2].split(",")]
threads = int(sys.argv[3]) if len(sys.argv) > 3 else 0
iters = 5
so = ort.SessionOptions()
so.enable_profiling = True
# profiling 结果缺省写到当前目录；改写到临时目录，读完即删，不在工作目录里留文件。
tmp = tempfile.TemporaryDirectory()
so.profile_file_prefix = os.path.join(tmp.name, "ort_profile")
so.log_severity_level = 3
if threads:
    so.intra_op_num_threads = threads
sess = ort.InferenceSession(model, so, providers=["CPUExecutionProvider"])
name = sess.get_inputs()[0].name
x = np.random.RandomState(0).uniform(-1, 1, size=shape).astype(np.float32)
for _ in range(iters):
    sess.run(None, {name: x})
events = json.load(open(sess.end_profiling()))
tmp.cleanup()


def dims(t):
    # 类型与形状的表示形如 {"float": [1, 3, 1248, 1760]}
    try:
        return list(list(t.values())[0])
    except Exception:
        return []


spent = collections.defaultdict(float)  # 类别 -> 累计微秒
flops = collections.defaultdict(float)  # 类别 -> 单次前向的浮点运算次数
layers = collections.Counter()  # 类别 -> 层数
runs = 0
run_us = 0.0
for e in events:
    if e.get("name") == "model_run" and "dur" in e:
        runs += 1
        run_us += e["dur"]
        continue
    if e.get("cat") != "Node":
        continue
    a = e.get("args") or {}
    op = a.get("op_name", "?")
    # onnxruntime 的图优化把卷积与其后的激活融合成 FusedConv，两者都按卷积归类
    conv = op in ("Conv", "FusedConv")
    ins = [dims(t) for t in a.get("input_type_shape") or []]
    outs = [dims(t) for t in a.get("output_type_shape") or []]
    cat = op
    if conv and len(ins) >= 2 and len(ins[1]) == 4 and outs and len(outs[0]) == 4:
        w, o = ins[1], outs[0]
        kind = "深度卷积" if w[1] == 1 and w[0] > 1 and w[0] == o[1] and w[2] * w[3] > 1 else "标准卷积"
        cat = "%s %dx%d" % (kind, w[2], w[3])
        flops[cat] += o[1] * o[2] * o[3] * w[1] * w[2] * w[3] * 2
    spent[cat] += e["dur"]
    layers[cat] += 1

n = runs or iters
all_us = sum(spent.values())
print("%s | %s | onnxruntime %s | 输入 %s | 线程 %s" % (model.rsplit("/", 1)[-1], "全核" if not threads else threads,
      ort.__version__, shape, "不限" if not threads else threads))
print("%-20s %5s %9s %7s %10s" % ("类别", "层数", "ms/次", "占比", "GFLOP/s"))
for cat, us in sorted(spent.items(), key=lambda kv: -kv[1])[:14]:
    ms = us / n / 1000
    f = flops.get(cat, 0) / n / 1e9
    print("%-20s %5d %9.1f %6.1f%% %10s" % (cat, layers[cat] / n, ms, 100 * us / all_us,
                                      "%.1f" % (f / (ms / 1000)) if f and ms else "-"))
print("节点合计 %.1f ms/次；卷积合计 %.1f GFLOP（深度卷积 %.2f）" % (
    all_us / n / 1000, sum(flops.values()) / n / 1e9,
    sum(v for k, v in flops.items() if k.startswith("深度")) / n / 1e9))
