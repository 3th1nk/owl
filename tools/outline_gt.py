#!/usr/bin/env python3
"""Extract heading-level ground truth from PDF bookmark trees (/Outlines) for
heading evaluation (tools/outline_eval.py).

Usage: outline_gt.py <corpus dir> <output dir>
Each PDF with a non-empty bookmark tree gets a same-named .json in the output
dir with structure:
  {"file": name, "items": [{"title": str, "level": 1-based depth, "page": 1-based page}]}
page is 0 when the bookmark destination is unparseable. Requires pypdf.

The bookmark tree is approximate ground truth: may have missing marks or
non-heading entries; evaluation conventions in outline_eval.py header.
"""
import json
import sys
import pathlib
from pypdf import PdfReader


def collect(reader, outline, depth, items):
    for it in outline:
        if isinstance(it, list):
            collect(reader, it, depth + 1, items)
            continue
        title = (it.title or "").strip()
        if not title:
            continue
        page = 0
        try:
            page = reader.get_destination_page_number(it) + 1
        except Exception:
            pass  # named destination invalid/destination object corrupt: record 0, skipped during evaluation
        items.append({"title": title, "level": depth, "page": page})


def main():
    corpus, outdir = pathlib.Path(sys.argv[1]), pathlib.Path(sys.argv[2])
    outdir.mkdir(parents=True, exist_ok=True)
    n_files = n_written = n_items = 0
    for f in sorted(corpus.glob("*.pdf")):
        n_files += 1
        try:
            reader = PdfReader(str(f))
            outline = reader.outline
        except Exception:
            continue  # cannot open/encryption failed: no ground truth, naturally absent on evaluation side
        items = []
        collect(reader, outline, 1, items)
        if not items:
            continue
        (outdir / (f.stem + ".json")).write_text(
            json.dumps({"file": f.stem, "items": items}, ensure_ascii=False)
        )
        n_written += 1
        n_items += len(items)
    print(f"scanned={n_files} with_outline={n_written} items={n_items}")


if __name__ == "__main__":
    main()
