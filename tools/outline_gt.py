#!/usr/bin/env python3
"""从 PDF 书签树(/Outlines)抽取标题层级真值,供标题评测( tools/outline_eval.py )使用。

用法: outline_gt.py <语料目录> <输出目录>
每份带非空书签的 PDF 在输出目录写同名 .json,结构:
  {"file": 名, "items": [{"title": str, "level": 1 基深度, "page": 1 基页码}]}
书签目标不可解析时 page 记 0。依赖 pypdf(离线轮子安装,见 AGENTS.md 调研环境备注)。

书签树是近似真值:可能有漏标/非标题条目,评测口径见 outline_eval.py 头注。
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
            pass  # 命名目标失效/目标对象损坏:记 0,评测时跳过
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
            continue  # 打不开/加密失败:无真值,评测侧自然缺席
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
