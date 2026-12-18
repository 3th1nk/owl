#!/usr/bin/env python3
"""P1 criterion alignment: apply the same normalization rules to owl text
(owlcmp -dump output) and docling reference text, producing twin directories --
metrics are computed by owlcmp (zero metric implementation drift):

  owlcmp -refdir <normalized reference dir> -ext .txt <normalized owl dir> [-full]

Criterion rules (same on both sides):
  1. Strip leading list markers ("- " / "* " / "• "): the docling text export
     prefixes unordered lists, owl's plain-text projection does not;
  2. Lines containing tabs are treated as cells: drop empty cells and merge
     consecutive duplicate values -- docling repeats text per merged cell, owl
     puts the value in the top-left cell and leaves covered cells empty.
(owlcmp's normalize already collapses whitespace, applied unconditionally on
both sides, no need to repeat here.)

Usage:
  python3 -I tools/p1-align.py <owl text dir> <reference dir> <normalized owl dir> <normalized reference dir>
"""

import os
import sys
from concurrent.futures import ThreadPoolExecutor

SUFFIXES = [".txt", ".xlsx", ".xlsm", ".docx", ".pptx", ".md", ".markdown", ".html", ".csv"]


def key(fn):
    """Filename base key: strip known extensions repeatedly (dump's xxx.xlsx.txt
    and reference's xxx.txt normalize together)."""
    low = fn.lower()
    changed = True
    while changed:
        changed = False
        for suf in SUFFIXES:
            if low.endswith(suf):
                low = low[: -len(suf)]
                changed = True
    return low


def collect(root):
    out = {}
    for dp, _, fns in os.walk(root):
        for fn in fns:
            if fn.endswith(".txt"):
                out[key(fn)] = os.path.join(dp, fn)
    return out


def align_line(line):
    for marker in ("- ", "* ", "• "):
        if line.startswith(marker):
            line = line[len(marker):]
            break
    if "\t" in line:
        cells = [c for c in line.split("\t") if c != ""]
        dedup = []
        for c in cells:
            if not dedup or dedup[-1] != c:
                dedup.append(c)
        line = "\t".join(dedup)
    return line


def main():
    if len(sys.argv) != 5:
        print(__doc__)
        return 2
    owl_dir, ref_dir, out_owl, out_ref = sys.argv[1:5]

    owl_files = collect(owl_dir)
    ref_files = collect(ref_dir)
    common = set(owl_files) & set(ref_files)

    os.makedirs(out_owl, exist_ok=True)
    os.makedirs(out_ref, exist_ok=True)

    def one(rel):
        for src_root, dst_root, src in (
            (owl_dir, out_owl, owl_files[rel]),
            (ref_dir, out_ref, ref_files[rel]),
        ):
            dst = os.path.join(dst_root, rel + ".txt")
            os.makedirs(os.path.dirname(dst) or dst_root, exist_ok=True)
            with open(src, encoding="utf-8", errors="replace") as f:
                lines = [align_line(ln) for ln in f.read().splitlines()]
            with open(dst, "w", encoding="utf-8") as f:
                f.write("\n".join(lines))

    with ThreadPoolExecutor(max_workers=12) as ex:
        list(ex.map(one, sorted(common)))
    print(f"common samples {len(common)} (in owl but not reference: {len(set(owl_files) - set(ref_files))}), "
          f"normalized output {out_owl} and {out_ref}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
