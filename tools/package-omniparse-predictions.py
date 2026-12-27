#!/usr/bin/env python3
"""Package owl text output as OmniParseBench predictions for grading.

Turns raw `owl -format text` outputs into the prediction JSONs the official
scorer expects: predictions/<page_id>.json = {"pages":[{"html":
"<pre>escaped text</pre>"}]}, one file per gold page id. Text files are
located under any of the naming conventions the 221 extraction runs produced:
<page_id>.pdf.txt, <page_id>.png.txt or <page_id>.txt -- the 2026-12-25
refetch wrote the third pattern for 1074 pages and the packaging missed them,
grading 460 pages as empty (the published 49.5 became 54.1 after repackaging).

Usage:
  python3 tools/package-omniparse-predictions.py <pages-list> <txt-dir> <out-dir>

<pages-list> is the fetched pages.list (paths like pages/<name>.pdf); page id
= file name minus extension. Missing text becomes an empty prediction so
grading still covers every row (use `opb grade --partial` semantics with care:
a missing run is a broken run, not a zero).
"""
import json
import os
import sys


def main():
    if len(sys.argv) != 4:
        print(__doc__)
        sys.exit(2)
    pages_list, txt_dir, out_dir = sys.argv[1], sys.argv[2], sys.argv[3]
    os.makedirs(out_dir, exist_ok=True)
    made = 0
    with open(pages_list) as f:
        for line in f:
            base = os.path.basename(line.strip())
            if not base:
                continue
            page_id = os.path.splitext(base)[0]
            text = ""
            for cand in (page_id + ".pdf.txt", page_id + ".png.txt", page_id + ".txt"):
                path = os.path.join(txt_dir, cand)
                if os.path.exists(path):
                    with open(path, encoding="utf-8", errors="replace") as t:
                        text = t.read()
                    break
            esc = text.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")
            with open(os.path.join(out_dir, page_id + ".json"), "w") as out:
                json.dump({"pages": [{"html": "<pre>" + esc + "</pre>"}]}, out)
            made += 1
    print(f"wrote {made} predictions to {out_dir}")


if __name__ == "__main__":
    main()
