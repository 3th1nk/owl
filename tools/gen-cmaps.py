#!/usr/bin/env python3
"""生成 internal/pdf/font/cmaps.bin：预定义 CMap 压缩表。

数据源：adobe-type-tools/cmap-resources（BSD-3-Clause，Adobe 版权声明
须随分发保留，见 NOTICE）。本批语料驱动的四个表：
  code→CID（/Encoding 名）：GBK-EUC-H、90ms-RKSJ-H
  CID→Unicode（CIDSystemInfo Ordering 反转自 UniXX-UCS2-H）：
      GB1（UniGB-UCS2-H）、Japan1（UniJIS-UCS2-H）

用法：先取源文件（gh api raw 或 git clone），再运行：
  python3 tools/gen-cmaps.py /tmp/cmap-src internal/pdf/font/cmaps.bin

格式（未压缩，整体 zlib）：uint32 表数；每表 uint8 名长 + 名 +
  uint8 kind（0=code→CID，1=CID→Unicode）+ uint8 码宽（1/2/0=混合）+ uint32 codespace 数 + [lo,hi uint32]×n +
  uint32 range 数 + [lo,hi,dst uint32]×n（按 lo 升序）。全部小端。
"""
import re
import struct
import sys
import zlib

# 表清单：输出名 → (源文件, 方向)
TABLES = {
    "GBK-EUC-H": ("GBK-EUC-H", "code2cid"),
    "90ms-RKSJ-H": ("90ms-RKSJ-H", "code2cid"),
    "GB1": ("UniGB-UCS2-H", "uni2cid"),
    "Japan1": ("UniJIS-UCS2-H", "uni2cid"),
}


def parse_cmap(path):
    """解析 PostScript CMap：返回 (codespaces, ranges)。
    ranges = [(lo, hi, dst)] 有序；uni2cid 方向的 dst 为 CID，
    由调用方反转。"""
    text = open(path, encoding="latin1").read()
    spaces = []
    m = re.search(r"begincodespacerange(.*?)endcodespacerange", text, re.S)
    if m:
        for lo, hi in re.findall(r"<([0-9A-Fa-f]+)>\s*<([0-9A-Fa-f]+)>", m.group(1)):
            spaces.append((int(lo, 16), int(hi, 16)))
    ranges = []
    for blk in re.findall(r"begincidrange(.*?)endcidrange", text, re.S):
        for lo, hi, dst in re.findall(r"<([0-9A-Fa-f]+)>\s*<([0-9A-Fa-f]+)>\s*(\d+)", blk):
            ranges.append((int(lo, 16), int(hi, 16), int(dst)))
    for blk in re.findall(r"begincidchar(.*?)endcidchar", text, re.S):
        for code, dst in re.findall(r"<([0-9A-Fa-f]+)>\s*(\d+)", blk):
            v = int(code, 16)
            ranges.append((v, v, int(dst)))
    ranges.sort()
    return spaces, ranges


def invert(ranges):
    """UCS2→CID 反转为 CID→Unicode：dst 侧是 CID，code 侧是 Unicode。"""
    out = []
    for code_lo, code_hi, cid_lo in ranges:
        span = code_hi - code_lo
        out.append((cid_lo, cid_lo + span, code_lo))
    out.sort()
    return out


def merge_adjacent(ranges):
    """合并可拼接的相邻范围（dst 连续且范围相接）。"""
    out = []
    for lo, hi, dst in ranges:
        if out and lo == out[-1][1] + 1 and dst == out[-1][2] + (lo - out[-1][0]):
            out[-1] = (out[-1][0], hi, dst)
        else:
            out.append((lo, hi, dst))
    return out


def code_width(spaces, ranges):
    widths = set()
    for lo, hi in spaces:
        widths.add(len(struct.pack(">Q", lo).lstrip(b"\x00")) or 1)
    if 1 in widths:
        return 0  # 混合（如 Shift-JIS 1+2 字节）
    return max(widths) if widths else 2


def main(srcdir, outpath):
    payload = b""
    names = sorted(TABLES)
    payload += struct.pack("<I", len(names))
    for name in names:
        path, direction = TABLES[name]
        spaces, ranges = parse_cmap(f"{srcdir}/{path}")
        if direction == "uni2cid":
            ranges = invert(ranges)
        ranges = merge_adjacent(ranges)
        width = code_width(spaces, ranges)
        nb = name.encode()
        payload += struct.pack("<B", len(nb)) + nb
        kind = 0 if direction == "code2cid" else 1
        payload += struct.pack("<BB", kind, width)
        payload += struct.pack("<I", len(spaces))
        for lo, hi in spaces:
            payload += struct.pack("<II", lo, hi)
        payload += struct.pack("<I", len(ranges))
        for lo, hi, dst in ranges:
            payload += struct.pack("<III", lo, hi, dst)
        print(f"{name}: {len(ranges)} ranges, width={width or '混合'}, "
              f"spaces={spaces[:3]}{'...' if len(spaces) > 3 else ''}")
    comp = zlib.compress(payload, 9)
    open(outpath, "wb").write(comp)
    print(f"写出 {outpath}: 原始 {len(payload)}B → 压缩 {len(comp)}B")


if __name__ == "__main__":
    if len(sys.argv) != 3:
        print(__doc__)
        sys.exit(1)
    main(sys.argv[1], sys.argv[2])
