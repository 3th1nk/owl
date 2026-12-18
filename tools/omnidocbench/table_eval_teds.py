"""Table TEDS summary: GT manifest x owl prediction JSON -> TEDS distribution.

Usage: python3 table_eval_teds.py <manifest.json> <prediction.json> [--structure-only]
Pairing: by (pdf basename, anno_id) composite key -- anno_id is a per-page number, not unique across pages.
TEDS wraps both sides in <html><body>.
By default also outputs the structure-only criterion: high structure + low full = text OCR issue;
both low = structure issue.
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

# Pair up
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
    print(f"structure-only criterion: mean {statistics.mean(svals):.4f}  median {statistics.median(svals):.4f}")
vals = [s for _, s in scores]
if vals:
    hi = sum(1 for v in vals if v >= 0.9)
    mid = sum(1 for v in vals if 0.5 <= v < 0.9)
    low = sum(1 for v in vals if v < 0.5)
    print(f"evaluated {len(vals)} / GT {len(items)}  (missing predictions {missing} / empty predictions {empty_pred})")
    print(f"TEDS mean {statistics.mean(vals):.4f}  median {statistics.median(vals):.4f}")
    print(f"distribution: >=0.9 {hi} ({hi/len(vals)*100:.1f}%)  0.5-0.9 {mid} ({mid/len(vals)*100:.1f}%)  <0.5 {low} ({low/len(vals)*100:.1f}%)")
    worst = sorted(scores, key=lambda x: x[1])[:10]
    print("worst 10:", [(k, round(v, 3)) for k, v in worst])
