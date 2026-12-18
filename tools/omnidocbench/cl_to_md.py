#!/usr/bin/env python3
"""owl content_list JSON -> Markdown (omnidocbench-eval only accepts per-page .md).

Renders per MinerU content_list v1 semantics (same criterion verified branch-by-branch for owl exports):
text (text_level -> heading)/table (caption+table_body+footnote)/
image (alt+caption)/equation ($$..$$)/list (item prefix)/code (fence).
Usage: cl_to_md.py <pred-cl dir> <output md dir>.
"""
import json
import pathlib
import sys


def render(block):
    t = block.get("type")
    if t == "text":
        lvl = block.get("text_level")
        text = block.get("text", "")
        return ("#" * lvl + " " + text) if lvl else text
    if t == "table":
        parts = [str(c) for c in (block.get("table_caption") or [])]
        parts.append(block.get("table_body", ""))
        parts.extend(str(f) for f in (block.get("table_footnote") or []))
        return "\n\n".join(p for p in parts if p)
    if t == "image":
        parts = []
        if block.get("img_path"):
            parts.append("![](%s)" % block["img_path"])
        parts.extend(str(c) for c in (block.get("image_caption") or []))
        parts.extend(str(f) for f in (block.get("image_footnote") or []))
        return "\n\n".join(p for p in parts if p)
    if t == "equation":
        return "$$\n%s\n$$" % block.get("text", "")
    if t == "list":
        ordered = (block.get("sub_type") or "") == "decimal"
        out = []
        for i, item in enumerate(block.get("list_items") or [], 1):
            prefix = "%d. " % i if ordered else "- "
            out.append(prefix + str(item))
        return "\n\n".join(out)
    if t == "code":
        return "```\n%s\n```" % (block.get("code_body") or "")
    return block.get("text", "")


def main():
    src, dst = pathlib.Path(sys.argv[1]), pathlib.Path(sys.argv[2])
    dst.mkdir(parents=True, exist_ok=True)
    for jf in sorted(src.glob("*.json")):
        try:
            blocks = json.loads(jf.read_text(encoding="utf-8"))
        except Exception as e:
            print(f"skip {jf.name}: {e}")
            continue
        md = "\n\n".join(
            p for p in (render(b) for b in blocks) if p and p.strip()
        )
        (dst / (jf.stem + ".md")).write_text(md + "\n", encoding="utf-8")


if __name__ == "__main__":
    main()
