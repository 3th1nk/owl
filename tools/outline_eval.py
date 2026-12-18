#!/usr/bin/env python3
"""Cross-check evaluation of bookmark-tree ground truth vs owl headings (first
quantitative criterion for heading-level direction).

Usage: outline_eval.py <ground-truth dir (outline_gt.py output)> <owl heading TSV (tools/headings output)>

Conventions and limits (first version):
- Matching: find owl headings on the **same page** as the ground-truth item;
  normalized (lowercase, collapsed whitespace) mutual containment counts as a
  hit; among multiple hits choose the highest similarity (common prefix length).
- Coverage (GT recall): fraction of ground-truth items hit by any owl heading.
  The bookmark tree is **sparse approximate ground truth** (for navigation,
  often skips deep subsections); an owl miss is not necessarily wrong, and extra
  owl headings cannot be counted as false positives -- hence this criterion
  reports only "ground-truth-side coverage" and "level agreement rate of hit
  items", not precision.
- Level agreement: compare owl.Level against ground-truth depth on hit items,
  report exact agreement and |delta| distribution; owl caps at 3 levels, also
  report agreement after truncating depth with min(depth,3) for reference.
- Precision (added after the word-boundary-space batch, for quantifying label
  noise in structure-tree tail batches): fraction of owl headings (limited to
  files with ground truth) matched by any ground-truth item under the same
  semantics, plus recall + F1. Under bookmark ground truth this number shares
  the anchoring mechanism (tautological), and has independent meaning only
  with document ground truth (DOCX source backtrack, all-zero pages).
- All-zero-page ground truth (DOCX source has no page concept) automatically
  switches to whole-document matching (no same-page restriction).
"""
import json
import re
import sys
import pathlib
from collections import Counter

# Bookmark entries that are clearly not document headings (navigation junk):
# empty-page placeholders, untitled pages, bare filenames/URLs.
# Conservatively filter only certain junk; others (including INDEX, TOC page
# headings) still count as ground truth.
_JUNK = {"blank page", "page vierge", "leere seite", "untitled", "untitled page", "cover page", "(untitled)"}
_FILENAME = re.compile(r"\.(html?|pdf|htm|txt|xml)$|^(https?://|www\.)", re.I)
_GENERIC = re.compile(r"^(page|slide|sheet|folha) ?\d+$", re.I)


def norm(s):
    # Matching is whitespace-insensitive: owl line assembly on tight bold text
    # can drop inter-word spaces; this criterion measures only structure
    # detection and levels, not spacing quality.
    return "".join(s.lower().split())


def is_junk(title):
    # Junk detection uses collapsed whitespace (the set literals contain spaces); matching uses whitespace-stripped text.
    t = " ".join(title.lower().split())
    return t in _JUNK or bool(_FILENAME.search(t)) or bool(_GENERIC.search(t))


def sim(a, b):
    n = 0
    for x, y in zip(a, b):
        if x != y:
            break
        n += 1
    return n


def load_heads(tsv):
    """Read heading TSV: file(stem) -> [(level, page, text)]; return (heads, error count)."""
    heads = {}
    errs = 0
    with open(tsv, encoding="utf-8") as f:
        for line in f:
            parts = line.rstrip("\n").split("\t")
            if len(parts) != 4:
                continue
            name, level, page, text = parts
            if text.startswith("ERROR:"):
                errs += 1
                continue
            heads.setdefault(pathlib.Path(name).stem, []).append(
                (int(level), int(page), text)
            )
    return heads, errs


def evaluate(gtdir, tsv, quiet=False):
    """Evaluate a single TSV against GT; return metrics dict. quiet=True suppresses
    miss details.

    All-zero-page ground truth (DOCX source backtrack: source has no page
    concept) automatically switches to whole-document matching -- no same-page
    restriction; also enables precision (fraction of owl headings matched by
    ground truth) and F1.
    """
    heads_map, errs = load_heads(tsv)

    # Preload GT (filtered), determine page mode: all-zero pages -> whole-document matching.
    gts = []
    for jf in sorted(gtdir.glob("*.json")):
        gt = json.loads(jf.read_text())
        items = []
        for it in gt["items"]:
            if not it["title"] or it["page"] <= 0 and "docx" not in str(gtdir):
                continue
            if is_junk(it["title"]):
                continue
            items.append(it)
        if items:
            gts.append((gt["file"], items))
    any_page = bool(gts) and all(
        it["page"] <= 0 for _, items in gts for it in items)

    total = matched = lv_exact = lv_cap = 0
    delta = Counter()
    miss = []
    for fname, items in gts:
        heads = heads_map.get(fname, [])
        for it in items:
            total += 1
            g = norm(it["title"])
            best = None
            for lv, pg, tx in heads:
                if not any_page and pg != it["page"]:
                    continue
                t = norm(tx)
                if g in t or t in g:
                    s = sim(g, t)
                    if best is None or s > best[0]:
                        best = (s, lv)
            if best is None:
                miss.append(f"{fname} p{it['page']} L{it['level']} {it['title'][:40]}")
                continue
            matched += 1
            d = best[1] - it["level"]
            delta[d] += 1
            if d == 0:
                lv_exact += 1
            if min(it["level"], 3) == best[1]:
                lv_cap += 1

    # Precision: owl headings (limited to files with ground truth) matched by any ground-truth item.
    gt_files = {f for f, _ in gts}
    owl_total = owl_matched = 0
    for f in gt_files:
        for lv, pg, tx in heads_map.get(f, []):
            owl_total += 1
            t = norm(tx)
            hit = False
            for it in dict(gts).get(f, []):
                g = norm(it["title"])
                if g in t or t in g:
                    hit = True
                    break
            if hit:
                owl_matched += 1
    precision = owl_matched / max(owl_total, 1) * 100
    recall = matched / max(total, 1) * 100
    f1 = 2 * precision * recall / max(precision + recall, 1e-9)

    if not quiet:
        print(f"GT items={total}(0 nav junk filtered) matched={matched} coverage={recall:.1f}%"
              + (" [DOCX full-document matching]" if any_page else ""))
        print(f"matched item levels: exact match={lv_exact/max(matched,1)*100:.1f}% capped-at-3 match={lv_cap/max(matched,1)*100:.1f}%")
        print("level delta distribution:", dict(sorted(delta.items())))
        print(f"owl headings={owl_total}(GT files only) matched GT={owl_matched} precision={precision:.1f}% "
              f"recall={recall:.1f}% F1={f1:.1f}"
              + ("(under bookmark GT, precision shares the anchoring mechanism; for reference only)" if not any_page else ""))
        print(f"parse-failed files={errs}  missed samples (first 15):")
        for m in miss[:15]:
            print("  MISS", m)
    return {
        "total": total, "matched": matched, "errs": errs,
        "coverage": recall, "exact": lv_exact / max(matched, 1) * 100,
        "delta": dict(delta), "miss": miss,
        "owl_total": owl_total, "owl_matched": owl_matched,
        "precision": precision, "f1": f1,
    }


def main():
    gtdir = pathlib.Path(sys.argv[1])
    tsvs = sys.argv[2:]
    if not tsvs:
        print("usage: outline_eval.py <ground-truth dir> <headings.tsv> [more.tsv ...]")
        raise SystemExit(2)
    if len(tsvs) == 1:
        evaluate(gtdir, tsvs[0])
        return
    # Multiple TSVs: comparison table under the same criterion (same filename column; source tool not required)
    print(f"{'tool/TSV':40s} {'GT':>6s} {'matched':>6s} {'coverage':>7s} {'level match':>8s} {'precision':>7s} {'parse fail':>8s}")
    for t in tsvs:
        m = evaluate(gtdir, t, quiet=True)
        print(f"{pathlib.Path(t).name:40s} {m['total']:6d} {m['matched']:6d} "
              f"{m['coverage']:6.1f}% {m['exact']:7.1f}% {m.get('precision', 0):7.1f}% {m['errs']:8d}")


if __name__ == "__main__":
    main()
