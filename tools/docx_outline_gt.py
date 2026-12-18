#!/usr/bin/env python3
"""Extract heading-level ground truth from source DOCX files (precision
ground-truth source, alongside the bookmark ground truth from outline_gt.py).

Usage: docx_outline_gt.py <docx dir> <output dir>
Each DOCX with headings gets a same-named .json in the output dir with the
same structure as outline_gt.py ({"file": name, "items": [{"title", "level", "page"}]};
page is always 0 -- the source document has no page concept, and outline_eval
matches all-zero-page ground truth across the whole document).

Ground-truth basis (independent implementation, not going through owl's DOCX
path to avoid circularity): read OOXML directly -- heading detection and level
come from outlineLvl (style or paragraph direct property, same as Word
navigation pane), falling back to the style name number ("heading N") when
outlineLvl is absent. Standard library only (zipfile + XML), no third-party
packages.
"""
import json
import re
import sys
import pathlib
import zipfile
import xml.etree.ElementTree as ET

W = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
HEAD_NAME_RE = re.compile(r"heading\s*(\d+)", re.I)


def qn(tag):
    return f"{{{W}}}{tag}"


def load_styles(z):
    """styleId -> (style name, outlineLvl or None)."""
    styles = {}
    try:
        root = ET.fromstring(z.read("word/styles.xml"))
    except KeyError:
        return styles
    for st in root.iter(qn("style")):
        sid = st.get(qn("styleId"))
        if not sid:
            continue
        name = ""
        nm = st.find(qn("name"))
        if nm is not None:
            name = nm.get(qn("val"), "")
        lvl = None
        ppr = st.find(qn("pPr"))
        if ppr is not None:
            ol = ppr.find(qn("outlineLvl"))
            if ol is not None:
                try:
                    lvl = int(ol.get(qn("val")))
                except (TypeError, ValueError):
                    pass
        styles[sid] = (name, lvl)
    return styles


def para_heading(p, styles):
    """paragraph -> (level, text) or None. Level precedence: paragraph
    outlineLvl, then style outlineLvl, then style name number."""
    ppr = p.find(qn("pPr"))
    sid = ""
    para_lvl = None
    if ppr is not None:
        ps = ppr.find(qn("pStyle"))
        if ps is not None:
            sid = ps.get(qn("val"), "")
        ol = ppr.find(qn("outlineLvl"))
        if ol is not None:
            try:
                para_lvl = int(ol.get(qn("val")))
            except (TypeError, ValueError):
                pass
    name, style_lvl = styles.get(sid, ("", None))
    text = "".join(t.text or "" for t in p.iter(qn("t"))).strip()
    if not text:
        return None
    if para_lvl is not None:
        return para_lvl + 1, text
    if style_lvl is not None:
        return style_lvl + 1, text
    m = HEAD_NAME_RE.search(name)
    if m:
        return int(m.group(1)), text
    return None


def main(docx_dir, out_dir):
    out = pathlib.Path(out_dir)
    out.mkdir(parents=True, exist_ok=True)
    n_docs = n_items = 0
    for p in sorted(pathlib.Path(docx_dir).glob("*.docx")):
        try:
            z = zipfile.ZipFile(p)
            styles = load_styles(z)
            body = ET.fromstring(z.read("word/document.xml"))
        except Exception as e:
            print(f"{p.name}: skipped ({e})", file=sys.stderr)
            continue
        items = []
        for para in body.iter(qn("p")):
            hit = para_heading(para, styles)
            if hit:
                items.append({"title": hit[1], "level": hit[0], "page": 0})
        if not items:
            continue
        n_docs += 1
        n_items += len(items)
        out.joinpath(p.stem + ".json").write_text(
            json.dumps({"file": p.stem, "items": items}, ensure_ascii=False),
            encoding="utf-8")
    print(f"scanned dir={docx_dir} with_headings={n_docs} items={n_items}")


if __name__ == "__main__":
    if len(sys.argv) != 3:
        sys.exit("usage: docx_outline_gt.py <docx dir> <output dir>")
    main(sys.argv[1], sys.argv[2])
