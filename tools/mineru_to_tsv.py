#!/usr/bin/env python3
"""把 MinerU 2.x 的 content_list.json 转成标题 TSV,进 outline_eval.py 与 owl 同口径对拍。

用法: mineru_to_tsv.py <mineru 输出目录> <输出.tsv>
MinerU 2.x 管线输出 <输出目录>/<pdf名>/<method>/<pdf名>_content_list.json。
TSV 行格式与 tools/headings 一致: 文件名 \t 层级 \t 页码(1 基) \t 文本。
"""
import json
import sys
import pathlib


def main():
    root, out = pathlib.Path(sys.argv[1]), sys.argv[2]
    lines = []
    for cl in sorted(root.rglob("*_content_list.json")):
        # 带回 .pdf 后缀:arXiv 名含点(2612.16727v1),裸 stem 会被
        # pathlib 当扩展名截掉(实测坍缩成 "2612");与 tools/headings
        # 的整路径输出保持同一 stem 语义。
        name = cl.name[:-len("_content_list.json")] + ".pdf"
        try:
            blocks = json.loads(cl.read_text())
        except Exception as e:
            lines.append(f"{name}\t0\t0\tERROR: {type(e).__name__}")
            continue
        for b in blocks:
            # 2.5 实测:标题块是 type=text + text_level(无 type=title),
            # 以 text_level 存在与否为准。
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
