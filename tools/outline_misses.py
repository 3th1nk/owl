#!/usr/bin/env python3
"""Bucket unmatched ground-truth headings by recall-failure mode.

Usage: outline_misses.py <ground-truth dir> <owl headings.tsv> [--samples N]

Reuses outline_eval's matching semantics (normalization, junk filter,
containment hit, page mode) so the buckets align with the published
evaluation. Each unmatched GT item falls into the first bucket that fits:

- page_mismatch  an owl heading containing the title exists on a DIFFERENT
                 page (same file): bookmark /Dest page diverges from the page
                 the heading renders on. (Page mode only.)
- wrapped        a same-page owl heading is a prefix of the title or vice
                 versa without full containment: the heading wraps over
                 several lines and owl emitted fragments.
- numbered       the GT title starts with a section-number pattern: numbered
                 headings that did not survive the candidate gates (body
                 size, regular font).
- oversized      the normalized title exceeds owl's 120-rune candidate cap.
- no_trace       nothing matches anywhere on the page: no static signal,
                 furniture/table consumption, or style invisible to the
                 classifier (needs PDF-level inspection to split further).

Prints bucket counts, per-file miss concentration, and samples.
"""
import argparse
import json
import pathlib
import re
import sys
from collections import Counter

sys.path.insert(0, str(pathlib.Path(__file__).parent))
from outline_eval import is_junk, load_heads, norm, sim  # noqa: E402

_NUM = re.compile(r"^\d{1,3}(?:\.\d{1,3})*\.?\s+\S")
_CAP = 120


def load_gt(gtdir):
    """GT items per file, filtered exactly like outline_eval."""
    gts = []
    for jf in sorted(gtdir.glob("*.json")):
        gt = json.loads(jf.read_text())
        items = []
        for it in gt["items"]:
            if not it["title"] or (it["page"] <= 0 and "docx" not in str(gtdir)):
                continue
            if is_junk(it["title"]):
                continue
            items.append(it)
        if items:
            gts.append((gt["file"], items))
    return gts


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("gtdir", type=pathlib.Path)
    ap.add_argument("tsv")
    ap.add_argument("--samples", type=int, default=20)
    args = ap.parse_args()

    heads_map, errs = load_heads(args.tsv)
    gts = load_gt(args.gtdir)
    any_page = bool(gts) and all(it["page"] <= 0 for _, items in gts for it in items)

    buckets = Counter()
    samples = {b: [] for b in ("page_mismatch", "wrapped", "numbered", "oversized", "no_trace")}
    per_file = Counter()
    total = 0

    for fname, items in gts:
        heads = heads_map.get(fname, [])
        for it in items:
            total += 1
            g = norm(it["title"])
            page = it["page"]

            hit_same = hit_other = wrap_same = False
            for _, pg, tx in heads:
                t = norm(tx)
                if not t:
                    continue
                on_page = any_page or pg == page
                contained = g in t or t in g
                if contained and on_page:
                    hit_same = True
                elif contained:
                    hit_other = True
                if on_page and len(t) >= 4 and (g.startswith(t) or t.startswith(g)):
                    wrap_same = True
            if hit_same:
                continue  # containment on the matching page: not a miss

            if hit_other:
                b = "page_mismatch"
            elif wrap_same:
                b = "wrapped"
            elif _NUM.match(it["title"]):
                b = "numbered"
            elif len(g) > _CAP:
                b = "oversized"
            else:
                b = "no_trace"
            buckets[b] += 1
            per_file[fname] += 1
            if len(samples[b]) < args.samples:
                samples[b].append(f"{fname} p{page} L{it['level']} {it['title'][:60]}")

    print(f"GT items={total} misses={sum(buckets.values())} parse-failed files={errs}")
    if any_page:
        print("[DOCX full-document matching: page_mismatch inactive]")
    print("\nmiss buckets:")
    for b in ("no_trace", "wrapped", "numbered", "page_mismatch", "oversized"):
        print(f"  {b:14s} {buckets[b]:5d}")
    print("\nfiles with most misses:")
    for f, n in per_file.most_common(10):
        print(f"  {n:4d}  {f}")
    for b, ss in samples.items():
        if ss:
            print(f"\n{b} samples:")
            for s in ss:
                print("  ", s)


if __name__ == "__main__":
    main()
