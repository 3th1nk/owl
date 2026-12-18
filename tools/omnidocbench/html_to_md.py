#!/usr/bin/env python3
"""owl semantic HTML -> Markdown (omnidocbench-eval only accepts per-page .md).

owl HTML export has a limited tag set (h1-h6/p/ul/ol>li/pre>code/table/img), mechanically
transcribe: <hN> -> #N, <p> -> paragraph, <li> -> - / N. , <pre><code> -> fence, <table> kept as-is
(the evaluator html_table path consumes it directly, same form as md table_body),
<img> -> ![](src). Formulas $$..$$ pass through as-is.
Usage: html_to_md.py <pred-html dir> <output md dir>.
"""
import pathlib
import re
import sys
from bs4 import BeautifulSoup


def render(el):
    name = el.name if el.name else ""
    if name in ("h1", "h2", "h3", "h4", "h5", "h6"):
        return "#" * int(name[1]) + " " + el.get_text()
    if name == "p":
        return el.get_text().strip()
    if name in ("ul", "ol"):
        out = []
        for i, li in enumerate(el.find_all("li", recursive=False), 1):
            prefix = "%d. " % i if name == "ol" else "- "
            out.append(prefix + li.get_text().strip())
        return "\n\n".join(out)
    if name == "pre":
        code = el.code if el.code else el
        m = re.search(r"language-([\w+-]+)", code.get("class") and " ".join(code["class"]) or "")
        lang = m.group(1) if m else ""
        return "```%s\n%s\n```" % (lang, code.get_text().rstrip("\n"))
    if name == "table":
        return str(el)
    if name == "img":
        return "![](%s)" % el.get("src", "")
    return None


def convert(html_text):
    soup = BeautifulSoup(html_text, "html.parser")
    body = soup.body if soup.body else soup
    parts = []
    for el in body.children:
        if getattr(el, "name", None) is None:
            continue
        r = render(el)
        if r and r.strip():
            parts.append(r)
    return "\n\n".join(parts)


def main():
    src, dst = pathlib.Path(sys.argv[1]), pathlib.Path(sys.argv[2])
    dst.mkdir(parents=True, exist_ok=True)
    for hf in sorted(src.glob("*.html")):
        md = convert(hf.read_text(encoding="utf-8"))
        (dst / (hf.stem + ".md")).write_text(md + "\n", encoding="utf-8")


if __name__ == "__main__":
    main()
