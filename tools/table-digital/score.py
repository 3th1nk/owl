#!/usr/bin/env python3
"""Digital-side table eval: greedy TEDS alignment + scoring.

Usage: score.py <gt.json> <pred.json> [--window N] [--threshold T]

The PDF side emits layout tables (LibreOffice struct trees) the DOCX ground
truth does not declare, so document-order index pairing misaligns everything
after the first extra table. Alignment here is greedy in document order: each
GT table pairs with the best-scoring unconsumed PDF table within a window of
the remaining candidates; pairs below the threshold count as detection misses
(GT) or extras (PDF).
"""
import json
import statistics
import sys

sys.path.insert(0, "/tmp/odb/OmniDocBench/src")
from metrics.table_metric import TEDS  # noqa: E402

wrap = "<html><body>%s</body></html>"


def main():
    gt = json.load(open(sys.argv[1]))
    pred = json.load(open(sys.argv[2]))
    window = 3
    threshold = 0.25
    args = sys.argv[3:]
    for i, a in enumerate(args):
        if a == "--window":
            window = int(args[i + 1])
        if a == "--threshold":
            threshold = float(args[i + 1])
    # Group by document.
    bydoc = {}
    for e in gt:
        bydoc.setdefault(e["pdf"], ([], []))[0].append(e)
    for e in pred:
        bydoc.setdefault(e["pdf"], ([], []))[1].append(e)

    t = TEDS(structure_only=True)
    tf = TEDS(structure_only=False)
    matched, miss, extra = 0, 0, 0
    full_vals, struct_vals, header_stats = [], [], {"gt_rows": 0, "pred_rows": 0}
    miss_samples, extra_samples = [], []

    for doc, (gts, preds) in sorted(bydoc.items()):
        pi = 0
        for g in gts:
            best, best_i, best_s = None, None, -1.0
            for j in range(pi, min(pi + window, len(preds))):
                s = t.evaluate(wrap % preds[j]["html"], wrap % g["html"])
                if s > best_s:
                    best, best_i, best_s = preds[j], j, s
            if best is not None and best_s >= threshold:
                matched += 1
                s_full = tf.evaluate(wrap % best["html"], wrap % g["html"])
                full_vals.append(s_full)
                struct_vals.append(best_s)
                header_stats["gt_rows"] += g.get("header_rows", 0)
                header_stats["pred_rows"] += best.get("header_rows", 0)
                pi = best_i + 1
            else:
                miss += 1
                if len(miss_samples) < 12:
                    miss_samples.append(f"{doc} #{g['anno_id']}: {g['html'][:70]!r}")

    extra = len(pred) - matched
    for e in pred:
        pass  # extras counted globally as len(pred) - matched
    print(f"GT tables={len(gt)}  PDF tables={len(pred)}  aligned={matched}  miss={miss}  extra={extra}")
    print(f"detection rate: {matched/max(len(gt),1)*100:.1f}%")
    if full_vals:
        print(f"TEDS(full) mean {statistics.mean(full_vals):.4f}  median {statistics.median(full_vals):.4f}")
        print(f"TEDS(struct) mean {statistics.mean(struct_vals):.4f}  median {statistics.median(struct_vals):.4f}")
        hi = sum(1 for v in full_vals if v >= 0.9)
        mid = sum(1 for v in full_vals if 0.5 <= v < 0.9)
        low = sum(1 for v in full_vals if v < 0.5)
        print(f"distribution: >=0.9 {hi} ({hi/len(full_vals)*100:.1f}%)  0.5-0.9 {mid} ({mid/len(full_vals)*100:.1f}%)  <0.5 {low} ({low/len(full_vals)*100:.1f}%)")
    print(f"header rows: GT {header_stats['gt_rows']}  pred {header_stats['pred_rows']}")
    for s in miss_samples:
        print("  MISS", s)


if __name__ == "__main__":
    main()
