#!/usr/bin/env python3
"""生成 internal/pdf/font/cmaps.bin：预定义 CMap 全量压缩表（v2）。

数据源：adobe-type-tools/cmap-resources 全仓库（BSD-3-Clause，Adobe
版权声明须随分发保留，见 NOTICE）。遍历全部 CMap 文件：
  - 每个 CMap 生成一张 code→CID 表（键 = 文件名，即 /Encoding 名），
    usecmap 引用按父表解析合并（子表未定义的码回退父表）；
  - Uni{GB,CNS,Japan,KS}-UCS2-H 额外反转为 Ordering 表（CID→Unicode，
    键 = GB1/CNS1/Japan1/Korea1；UCS2 的 code 即 Unicode，反转即得）。

用法：解包 cmap-resources tarball 后运行：
  python3 tools/gen-cmaps.py /tmp/cmaps-full/cmap-resources-master \
      internal/pdf/font/cmaps.bin

格式（整体 zlib；运行时惰性解析）：uint32 表数；目录 nTables ×
  {uint8 名长, 名, uint32 offset, uint32 length}；随后各表 blob：
  uint8 kind（0=code→CID，1=CID→Unicode）+ uint8 码宽（1/2/0=混合）
  + uint32 spaces 数 + [lo,hi uint32] + uint32 range 数 +
  [lo,hi,dst uint32]（按 lo 升序）。全部小端。
"""
import os
import re
import struct
import sys
import zlib

ORDERING = {"UniGB": "GB1", "UniCNS": "CNS1", "UniJIS": "Japan1", "UniKS": "Korea1"}


def varint(b, v):
    while v >= 0x80:
        b += bytes((0x80 | (v & 0x7F),))
        v >>= 7
    b += bytes((v,))


def zigzag(v):
    return v * 2 if v >= 0 else -v * 2 - 1


def parse_cmap(path):
    """解析 CMap：返回 (CMapName, usecmap, spaces, ranges)。"""
    text = open(path, encoding="latin1").read()
    name = None
    m = re.search(r"/CMapName\s*/([\w.+-]+)", text)
    if m:
        name = m.group(1)
    usecmap = None
    m = re.search(r"([A-Za-z0-9._-]+)\s+usecmap", text)
    if m:
        usecmap = m.group(1)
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
    return name, usecmap, spaces, ranges


def invert(ranges):
    """UCS2→CID 反转为 CID→Unicode（UCS2 code 即 Unicode）。"""
    out = []
    for code_lo, code_hi, cid_lo in ranges:
        out.append((cid_lo, cid_lo + (code_hi - code_lo), code_lo))
    out.sort()
    return out


def merge_adjacent(ranges):
    out = []
    for lo, hi, dst in ranges:
        if out and lo == out[-1][1] + 1 and dst == out[-1][2] + (lo - out[-1][0]):
            out[-1] = (out[-1][0], hi, dst)
        else:
            out.append((lo, hi, dst))
    return out


def main(srcdir, outpath):
    tables = {}
    for root, _, files in os.walk(srcdir):
        if os.sep + "deprecated" in root:
            continue  # 废弃修订（Japan2/Hojo 等）不入库
        for fn in files:
            path = os.path.join(root, fn)
            try:
                cname, usecmap, spaces, ranges = parse_cmap(path)
            except Exception as e:
                print(f"跳过 {fn}: {e}")
                continue
            tables[fn] = {"name": cname, "usecmap": usecmap,
                          "spaces": spaces, "ranges": ranges}
    print(f"共 {len(tables)} 个 CMap")

    # usecmap 解析：子表未定义的码回退父表（迭代至不动点）。
    for _ in range(4):
        changed = False
        for key, t in tables.items():
            p = t["usecmap"]
            if p and p in tables and not t.get("_extended"):
                parent = tables[p]
                seen = set((lo, hi) for lo, hi, _ in t["ranges"])
                for lo, hi, dst in parent["ranges"]:
                    if (lo, hi) not in seen:
                        t["ranges"].append((lo, hi, dst))
                t["ranges"].sort()
                if not t["spaces"]:
                    t["spaces"] = parent["spaces"]
                t["_extended"] = True
                changed = True
        if not changed:
            break

    def blob(key, kind, width, t):
        b = bytearray(struct.pack("<BB", kind, width))
        b += struct.pack("<I", len(t["spaces"]))
        for lo, hi in t["spaces"]:
            b += struct.pack("<II", lo, hi)
        b += struct.pack("<I", len(t["ranges"]))
        prevLo = prevDst = 0
        for lo, hi, dst in t["ranges"]:
            varint(b, lo - prevLo)       # lo 升序，差值非负
            varint(b, hi - lo)           # span
            varint(b, zigzag(dst - prevDst))
            prevLo, prevDst = lo, dst
        return b

    entries = []
    for key in sorted(tables):
        t = tables[key]
        # 恒等表剔除：全部范围 dst==lo 的表（Identity-H/Adobe-Identity-0
        # 等）没有信息量，入库反而让 Identity-H 字体走 predef 路径，
        # 把本会正确的 CID 恒等回退毒化成 FFFD（语料实测）。
        if t["ranges"] and all(dst == lo for lo, _, dst in t["ranges"]):
            continue
        widths = set()
        for lo, hi in t["spaces"]:
            w = len(struct.pack(">Q", lo).lstrip(b"\x00")) or 1
            widths.add(w)
            widths.add(len(struct.pack(">Q", hi).lstrip(b"\x00")) or 1)
        width = 0 if (not widths or 1 in widths or len(widths) > 1) else widths.pop()
        entries.append((key, 0, width, blob(key, 0, width, t)))
        base = key.split("-")[0]
        if base in ORDERING and key.endswith("-UCS2-H"):
            uni = merge_adjacent(invert(t["ranges"]))
            tb = bytearray(struct.pack("<BB", 1, 0))
            tb += struct.pack("<I", 0)
            tb += struct.pack("<I", len(uni))
            prevLo, prevDst = 0, 0
            for lo, hi, dst in uni:
                varint(tb, lo - prevLo)
                varint(tb, hi - lo)
                varint(tb, zigzag(dst - prevDst))
                prevLo, prevDst = lo, dst
            entries.append((ORDERING[base], 1, 0, bytes(tb)))

    # 目录（bytearray 可回填 offset）+ blob 顺序拼接。blob offset
    # 从 payload 起点计：payload_start = 4 + 全部目录记录长。
    dirlist = [struct.pack("<I", len(entries))]
    dir_size = 4
    for k, _, _, _ in entries:
        dir_size += 1 + len(k.encode("latin1")) + 8
    body = b""
    payload_start = dir_size
    for k, kind, width, data in entries:
        kb = k.encode("latin1")
        dirlist.append(struct.pack("<B", len(kb)) + kb +
                       struct.pack("<II", payload_start + len(body), len(data)))
        body += data
    directory = b"".join(dirlist)
    raw = directory + body
    comp = zlib.compress(raw, 9)
    open(outpath, "wb").write(comp)
    total_ranges = sum(len(t["ranges"]) for t in tables.values())
    print(f"表 {len(entries)} 张（code→CID {len(tables)} + Ordering "
          f"{len(entries) - len(tables)}），原始范围 {total_ranges} 条，"
          f"原始 {len(raw)}B → 压缩 {len(comp)}B")


if __name__ == "__main__":
    if len(sys.argv) != 3:
        print(__doc__)
        sys.exit(1)
    main(sys.argv[1], sys.argv[2])
