"""从 OmniDocBench 标注 json 提取表格评测清单。

用法: python3 table_eval_prepare.py <OmniDocBench.json> <PDF 目录> <输出清单.json>
输出: [{pdf, page_image(占位，由 pdfimages 生成), anno_id, poly(标注系),
        anno_w, anno_h, html}, ...]
只收 ignore=false 的表格；一页多表各占一条。
"""
import json
import os
import sys

json_path, pdf_dir, out_path = sys.argv[1], sys.argv[2], sys.argv[3]

data = json.load(open(json_path))
items = []
pages = set()
for item in data:
    pi = item.get("page_info", {})
    img = pi.get("image_path", "")
    aw, ah = pi.get("width"), pi.get("height")
    for d in item.get("layout_dets", []):
        if d.get("category_type") != "table" or d.get("ignore"):
            continue
        html = d.get("html") or ""
        if not html:
            continue
        # 页 PDF 与标注 image_path 基名一一对应（取数脚本已核实 1651/1651）
        base = os.path.splitext(img)[0]
        items.append({
            "pdf": os.path.join(pdf_dir, base + ".pdf"),
            "anno_id": d.get("anno_id"),
            "poly": d["poly"],
            "anno_w": aw,
            "anno_h": ah,
            "html": html,
        })
        pages.add(base)

# 落地顺序稳定（按 pdf 名 + poly）
items.sort(key=lambda x: (x["pdf"], x["poly"]))
json.dump(items, open(out_path, "w"), ensure_ascii=False)
print(f"表格 {len(items)} 个 / 页面 {len(pages)} 个 → {out_path}")
