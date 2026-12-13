#!/usr/bin/env python3
"""从源 DOCX 抽取标题层级真值（精确率口径的真值源，与 outline_gt.py
的书签真值并列）。

用法: docx_outline_gt.py <docx 目录> <输出目录>
每份含标题的 DOCX 在输出目录写同名 .json，结构与 outline_gt.py 一致
（{"file": 名, "items": [{"title", "level", "page"}]}；page 恒为 0——
源文档无页概念，outline_eval 对全零页真值自动按全文档匹配）。

真值基础（独立实现，不经过 owl 的 DOCX 路径，避免循环）：直读
OOXML——标题判定与层级取 outlineLvl（样式或段落直标，Word 导航窗格
所见即此），无 outlineLvl 时回退样式名编号（"heading N"）。
依赖标准库（zipfile + XML），无第三方包。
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
    """styleId → (样式名, outlineLvl 或 None)。"""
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
    """段落 → (层级, 文本) 或 None。层级：段落直标 outlineLvl 优先，
    其次样式 outlineLvl，最后样式名编号。"""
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
            print(f"{p.name}: 跳过（{e}）", file=sys.stderr)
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
    print(f"scanned 目录={docx_dir} 含标题={n_docs} 条目={n_items}")


if __name__ == "__main__":
    if len(sys.argv) != 3:
        sys.exit("用法: docx_outline_gt.py <docx 目录> <输出目录>")
    main(sys.argv[1], sys.argv[2])
