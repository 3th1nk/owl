"""表格 TEDS 汇总:GT 清单 × owl 预测 JSON → TEDS 分布。

用法: python3 table_eval_teds.py <清单.json> <预测.json> [--structure-only]
配对: 按 (pdf 基名, anno_id) 复合键——anno_id 是页内编号跨页不唯一。
TEDS 输入两侧包 <html><body>。
缺省同时输出结构口径（structure-only）：结构高而全文低 = 文本 OCR 问题；
两者都低 = 结构问题。
"""
import json
import statistics
import sys

sys.path.insert(0, "/tmp/odb/OmniDocBench/src")
from metrics.table_metric import TEDS  # noqa: E402

list_path, pred_path = sys.argv[1], sys.argv[2]
structure_only = "--structure-only" in sys.argv

items = json.load(open(list_path))
raw_pred = json.load(open(pred_path))
key = lambda pdf, aid: (str(pdf).split("/")[-1].removesuffix(".pdf"), str(aid))
preds = {key(p.get("pdf", ""), p["anno_id"]): p for p in (raw_pred if isinstance(raw_pred, list) else [raw_pred[k] for k in raw_pred])}

# 配对
pairs = []  # (anno, gt_html, pred_html)
missing, empty_pred = 0, 0
for it in items:
    p = preds.get(key(it["pdf"], it["anno_id"]))
    if p is None:
        missing += 1
        continue
    html = (p.get("html") or "").strip()
    if not html:
        empty_pred += 1
        continue
    pairs.append((str(it["anno_id"]), it["html"], html))

wrap = "<html><body>%s</body></html>"
t = TEDS(structure_only=structure_only)
t2 = None if structure_only else TEDS(structure_only=True)
scores, svals = [], []
for anno, gt, pred in pairs:
    try:
        scores.append((anno, t.evaluate(wrap % pred, wrap % gt)))
        if t2 is not None:
            svals.append(t2.evaluate(wrap % pred, wrap % gt))
    except Exception as e:
        print("eval err", anno, e)

if svals:
    print(f"结构口径（structure-only）: 均值 {statistics.mean(svals):.4f}  中位 {statistics.median(svals):.4f}")
vals = [s for _, s in scores]
if vals:
    hi = sum(1 for v in vals if v >= 0.9)
    mid = sum(1 for v in vals if 0.5 <= v < 0.9)
    low = sum(1 for v in vals if v < 0.5)
    print(f"评出 {len(vals)} / GT {len(items)}  (缺预测 {missing} / 空预测 {empty_pred})")
    print(f"TEDS 均值 {statistics.mean(vals):.4f}  中位 {statistics.median(vals):.4f}")
    print(f"分布: >=0.9 {hi} ({hi/len(vals)*100:.1f}%)  0.5-0.9 {mid} ({mid/len(vals)*100:.1f}%)  <0.5 {low} ({low/len(vals)*100:.1f}%)")
    worst = sorted(scores, key=lambda x: x[1])[:10]
    print("最差 10:", [(k, round(v, 3)) for k, v in worst])
