#!/usr/bin/env python3
"""Convert MinerU 2.x content_list.json to heading TSV for same-convention
cross-check between outline_eval.py and owl.

Usage: mineru_to_tsv.py <mineru output dir> <output.tsv>
MinerU 2.x pipeline outputs <output dir>/<pdf name>/<method>/<pdf name>_content_list.json.
TSV row format matches tools/headings: filename \t level \t page (1-based) \t text.
"""
import json
import sys
import pathlib


def main():
    root, out = pathlib.Path(sys.argv[1]), sys.argv[2]
    lines = []
    for cl in sorted(root.rglob("*_content_list.json")):
        # Keep the .pdf suffix: arXiv names contain dots (2612.16727v1), and a
        # bare stem gets truncated as an extension by pathlib (measured
        # collapsing to "2612"); keep the same stem semantics as tools/headings'
        # full-path output.
        name = cl.name[:-len("_content_list.json")] + ".pdf"
        try:
            blocks = json.loads(cl.read_text())
        except Exception as e:
            lines.append(f"{name}\t0\t0\tERROR: {type(e).__name__}")
            continue
        for b in blocks:
            # Measured on 2.5: heading blocks are type=text + text_level (no
            # type=title), so use presence of text_level as the criterion.
            if not isinstance(b, dict) or "text_level" not in b:
                continue
            text = " ".join(str(b.get("text", "")).split())
            if not text:
                continue
            level = int(b.get("text_level", 1))
            page = int(b.get("page_idx", -1)) + 1
            lines.append(f"{name}\t{level}\t{page}\t{text}")
    with open(out, "w", encoding="utf-8") as f:
        f.write("\n".join(lines) + ("\n" if lines else ""))
    print(f"files={len(list(root.rglob('*_content_list.json')))} headings={len(lines)}")


if __name__ == "__main__":
    main()
