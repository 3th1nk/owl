#!/usr/bin/env python3
"""P1 口径对齐：对 owl 文本（owlcmp -dump 产出）与 docling 参照文本
应用同一组口径归一化规则，产出两侧孪生目录——指标用 owlcmp 计算
（指标实现零漂移）：

  owlcmp -refdir <归一化参照目录> -ext .txt <归一化 owl 目录> [-full]

口径规则（两侧同规则）：
  1. 去行首列表符号（"- " / "* " / "• "）：docling 文本导出给无序列
     表加前缀，owl 纯文本投影不加；
  2. 含制表符的行按单元格处理：去空单元格、合并连续重复值——docling
     对合并单元格逐格重复文本，owl 左上格持值 + 覆盖格留空。
（owlcmp 的 normalize 已做空白压缩，两侧无条件应用，无需在此重复。）

用法：
  python3 -I tools/p1-align.py <owl 文本目录> <参照目录> <归一 owl 目录> <归一 参照目录>
"""

import os
import sys
from concurrent.futures import ThreadPoolExecutor

SUFFIXES = [".txt", ".xlsx", ".xlsm", ".docx", ".pptx", ".md", ".markdown", ".html", ".csv"]


def key(fn):
    """文件名基键：逐级剥掉已知扩展名（dump 的 xxx.xlsx.txt 与参照的
    xxx.txt 归一）。"""
    low = fn.lower()
    changed = True
    while changed:
        changed = False
        for suf in SUFFIXES:
            if low.endswith(suf):
                low = low[: -len(suf)]
                changed = True
    return low


def collect(root):
    out = {}
    for dp, _, fns in os.walk(root):
        for fn in fns:
            if fn.endswith(".txt"):
                out[key(fn)] = os.path.join(dp, fn)
    return out


def align_line(line):
    for marker in ("- ", "* ", "• "):
        if line.startswith(marker):
            line = line[len(marker):]
            break
    if "\t" in line:
        cells = [c for c in line.split("\t") if c != ""]
        dedup = []
        for c in cells:
            if not dedup or dedup[-1] != c:
                dedup.append(c)
        line = "\t".join(dedup)
    return line


def main():
    if len(sys.argv) != 5:
        print(__doc__)
        return 2
    owl_dir, ref_dir, out_owl, out_ref = sys.argv[1:5]

    owl_files = collect(owl_dir)
    ref_files = collect(ref_dir)
    common = set(owl_files) & set(ref_files)

    os.makedirs(out_owl, exist_ok=True)
    os.makedirs(out_ref, exist_ok=True)

    def one(rel):
        for src_root, dst_root, src in (
            (owl_dir, out_owl, owl_files[rel]),
            (ref_dir, out_ref, ref_files[rel]),
        ):
            dst = os.path.join(dst_root, rel + ".txt")
            os.makedirs(os.path.dirname(dst) or dst_root, exist_ok=True)
            with open(src, encoding="utf-8", errors="replace") as f:
                lines = [align_line(ln) for ln in f.read().splitlines()]
            with open(dst, "w", encoding="utf-8") as f:
                f.write("\n".join(lines))

    with ThreadPoolExecutor(max_workers=12) as ex:
        list(ex.map(one, sorted(common)))
    print(f"共同样本 {len(common)}（owl 有而参照无 {len(set(owl_files) - set(ref_files))}），"
          f"归一化产出 {out_owl} 与 {out_ref}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
