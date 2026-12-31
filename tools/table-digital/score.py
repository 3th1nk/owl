#!/usr/bin/env python3
"""Digital-side table eval: greedy TEDS alignment + scoring.

Usage: score.py <gt.json> <pred.json> [--window N] [--threshold T]
       [--omnidocbench <OmniDocBench/src>]  (or env OMNIDOCBENCH_SRC)

The PDF side emits layout tables (LibreOffice struct trees) the DOCX ground
truth does not declare, so document-order index pairing misaligns everything
after the first extra table. Alignment here is greedy in document order: each
GT table pairs with the best-scoring unconsumed PDF table within a window of
the remaining candidates; pairs below the threshold count as detection misses
(GT) or extras (PDF).
"""
import json
import os
import re
import statistics
import sys


def load_teds(src_path):
    if not src_path:
        sys.exit(
            "error: OmniDocBench metrics module not found; pass "
            "--omnidocbench <path-to-OmniDocBench/src> or set OMNIDOCBENCH_SRC"
        )
    sys.path.insert(0, src_path)
    try:
        from metrics.table_metric import TEDS  # noqa: E402
    except ImportError as exc:
        sys.exit(
            f"error: cannot import metrics.table_metric.TEDS from {src_path}: {exc}; "
            "pass --omnidocbench <path-to-OmniDocBench/src> or set OMNIDOCBENCH_SRC"
        )
    return TEDS

wrap = "<html><body>%s</body></html>"


def cell_tokens(entry):
    text = re.sub(r"<[^>]+>", " ", entry["html"]).lower()
    return re.findall(r"\w+", text)


def text_dice(a, b):
    ta, tb = cell_tokens(a), cell_tokens(b)
    if not ta or not tb:
        return 0.0
    ca, cb = {}, {}
    for x in ta:
        ca[x] = ca.get(x, 0) + 1
    for x in tb:
        cb[x] = cb.get(x, 0) + 1
    common = sum(min(ca.get(k, 0), cb.get(k, 0)) for k in ca)
    return 2.0 * common / (len(ta) + len(tb))


def fast_similarity(a, b):
    """Cheap token-dice + shape score used when TEDS would be too slow."""
    dice = text_dice(a, b)
    ra, rb = a.get("rows", 0), b.get("rows", 0)
    shape = min(ra, rb) / max(ra, rb) if max(ra, rb) else 0.0
    return 0.7 * dice + 0.3 * shape


def new_stats(gt, pred):
    return {
        "gt": len(gt), "pred": len(pred), "matched": 0, "miss": 0, "extra": 0,
        "full_vals": [], "struct_vals": [], "skipped_large": 0,
        "header": {"gt_rows": 0, "pred_rows": 0, "gt_tables": 0, "pred_tables": 0, "exact": 0},
        "misses": [], "extras": [],
    }


def add_header(stats, g, p):
    h = stats["header"]
    gh, ph = g.get("header_rows", 0), p.get("header_rows", 0)
    h["gt_rows"] += gh
    h["pred_rows"] += ph
    h["gt_tables"] += 1 if gh else 0
    h["pred_tables"] += 1 if ph else 0
    h["exact"] += 1 if gh == ph else 0


def print_result(title, r, show_details):
    print(f"## {title}")
    print(f"GT tables={r['gt']}  PDF tables={r['pred']}  aligned={r['matched']}  miss={r['miss']}  extra={r['extra']}")
    print(f"detection rate: {r['matched']/max(r['gt'],1)*100:.1f}%")
    if r["full_vals"]:
        fv, sv = r["full_vals"], r["struct_vals"]
        print(f"TEDS(full) mean {statistics.mean(fv):.4f}  median {statistics.median(fv):.4f}  n={len(fv)}")
        print(f"TEDS(struct) mean {statistics.mean(sv):.4f}  median {statistics.median(sv):.4f}")
        hi = sum(1 for v in fv if v >= 0.9)
        mid = sum(1 for v in fv if 0.5 <= v < 0.9)
        low = sum(1 for v in fv if v < 0.5)
        print(f"distribution: >=0.9 {hi} ({hi/len(fv)*100:.1f}%)  0.5-0.9 {mid} ({mid/len(fv)*100:.1f}%)  <0.5 {low} ({low/len(fv)*100:.1f}%)")
    if r["skipped_large"]:
        print(f"TEDS skipped (too large): {r['skipped_large']}")
    h = r["header"]
    print(f"header rows: GT {h['gt_rows']}  pred {h['pred_rows']}  tables-with-header GT {h['gt_tables']}  pred {h['pred_tables']}  exact-count {h['exact']}/{r['matched']}")
    if show_details:
        for s in r["misses"]:
            print("  MISS", s)
        for s in r["extras"]:
            print("  EXTRA", s)


def main():
    gt = json.load(open(sys.argv[1]))
    pred = json.load(open(sys.argv[2]))
    window = 3
    threshold = 0.25
    min_dice = 0.25
    max_teds_rows = 200
    omnidocbench = os.environ.get("OMNIDOCBENCH_SRC", "")
    args = sys.argv[3:]
    for i, a in enumerate(args):
        if a == "--window":
            window = int(args[i + 1])
        if a == "--threshold":
            threshold = float(args[i + 1])
        if a == "--min-dice":
            min_dice = float(args[i + 1])
        if a == "--max-teds-rows":
            max_teds_rows = int(args[i + 1])
        if a == "--omnidocbench":
            omnidocbench = args[i + 1]

    TEDS = load_teds(omnidocbench)

    def large(e):
        return e.get("rows", 0) > max_teds_rows

    t = TEDS(structure_only=True)
    tf = TEDS(structure_only=False)
    bydoc = {}
    for e in gt:
        bydoc.setdefault(e["pdf"], ([], []))[0].append(e)
    for e in pred:
        bydoc.setdefault(e["pdf"], ([], []))[1].append(e)
    content_gt_count = sum(1 for e in gt if not e.get("layout_like"))
    content_pred_count = sum(1 for e in pred if not e.get("layout_like"))
    raw = new_stats(gt, pred)
    content = new_stats(
        [e for e in gt if not e.get("layout_like")],
        [e for e in pred if not e.get("layout_like")],
    )

    for doc, (gts, preds) in sorted(bydoc.items()):
        pi = 0
        used = set()
        for g in gts:
            best, best_i, best_s = None, None, -1.0
            for j in range(pi, min(pi + window, len(preds))):
                p = preds[j]
                if text_dice(g, p) < min_dice:
                    continue
                if large(g) or large(p):
                    s = fast_similarity(g, p)
                else:
                    s = tf.evaluate(wrap % p["html"], wrap % g["html"])
                if s > best_s:
                    best, best_i, best_s = p, j, s
            matched = best is not None and best_s >= threshold
            if matched:
                used.add(best_i)
                pi = best_i + 1
                raw["matched"] += 1
                add_header(raw, g, best)
                is_content = not g.get("layout_like") and not best.get("layout_like")
                if is_content:
                    content["matched"] += 1
                    add_header(content, g, best)
                if large(g) or large(best):
                    raw["skipped_large"] += 1
                    if is_content:
                        content["skipped_large"] += 1
                else:
                    s_struct = t.evaluate(wrap % best["html"], wrap % g["html"])
                    raw["full_vals"].append(best_s)
                    raw["struct_vals"].append(s_struct)
                    if is_content:
                        content["full_vals"].append(best_s)
                        content["struct_vals"].append(s_struct)
            else:
                raw["miss"] += 1
                raw["misses"].append(f"{doc} #{g['anno_id']} ({g.get('rows','?')}x{g.get('cols','?')} layout={int(bool(g.get('layout_like')))}): {g['html'][:80]!r}")
                if not g.get("layout_like"):
                    content["miss"] += 1
        for j, e in enumerate(preds):
            if j not in used:
                raw["extra"] += 1
                raw["extras"].append(f"{doc} #{e['anno_id']} ({e.get('rows','?')}x{e.get('cols','?')} layout={int(bool(e.get('layout_like')))}): {e['html'][:80]!r}")
                if not e.get("layout_like"):
                    content["extra"] += 1
    content["gt"] = content_gt_count
    content["pred"] = content_pred_count
    print_result("All tables", raw, True)
    print_result("Content tables (layout-like boxes excluded)", content, False)


if __name__ == "__main__":
    main()
