#!/usr/bin/env python3
"""生成 internal/pdf/font/cmaps.bin：预定义 CMap 全量压缩表（v2）。

数据源：adobe-type-tools/cmap-resources 全仓库（BSD-3-Clause，Adobe
版权声明须随分发保留，见 NOTICE）。遍历全部 CMap 文件：
  - 每个 CMap 生成一张 code→CID 表（键 = 文件名，即 /Encoding 名），
    usecmap 引用按父表解析合并（子表未定义的码回退父表）；
  - 各 collection 的 cid2code.txt 生成 Ordering 全表（CID→Unicode，
    键 = GB1/CNS1/Japan1/Korea1）。UCS2 列优先（BMP 内，与
    UniXX-UCS2-H 同源），缺格取 UTF16-H 列（BMP 外代理对与新增
    supplement 字符）；同一 CID 多码位取第一个非垂直码。UniXX-UCS2-H
    反转口径废弃：其 CMap 不含 supplement 拉丁区（Japan1 CID 1-230
    等），openoffice 类 Ordering=Japan1 装 Latin 文本的文档解不出
    （poppler-data 同为全表口径，CID 53='T' 可对拍验证）。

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

# cid2code.txt 所在 collection 目录（前缀匹配，目录名带修订号）。
CID2CODE = {"Adobe-Japan1": "Japan1", "Adobe-GB1": "GB1",
            "Adobe-CNS1": "CNS1", "Adobe-Korea1": "Korea1"}
# 列定义行：`# o Column 18: Character codes for the "UniJIS-UCS2-H" and ...`
COL_RE = re.compile(r'Column\s+(\d+):\s+Character codes for the "([\w.-]+)"')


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


# 字形变体区：康熙部首/部首补充（2E80-2FDF）、CJK 兼容表意（F900-FAFF）、
# 兼容形式（FE10-FE4F）。多码位 CID 优先取常规码位——部首/兼容形是
# 字形呈现，文本提取应取规范拼写（poppler-data 手工表同倾向；实测
# 四表全量对拍残余差异 0.40%，其中 GB1 竖排兼容形式、PUA 等反而
# 本口径更正确）。
VARIANT_RANGES = ((0x2E80, 0x2FDF), (0xF900, 0xFAFF),
                  (0xFE10, 0xFE19), (0xFE30, 0xFE4F))


def pick_code(cell):
    """cid2code 单元格取 Unicode 码点：逗号分隔多码位先剔垂直码
    （v 后缀为 -V CMap 的书写码）与字形变体区码位，取首个常规项；
    全为变体/垂直码时取首项。4 位为 BMP 码点，8 位为 UTF-16 代理对
    连写（如 d863dcdd → U+18CDD）。无值（*）返回 0。"""
    cell = cell.strip()
    if cell in ("", "*"):
        return 0

    def val(p):
        v = int(p, 16)
        if v > 0xFFFF:  # 8 位 UTF-16 代理对
            return 0x10000 + ((v >> 16) - 0xD800) * 0x400 + (v & 0xFFFF) - 0xDC00
        return v

    pool = [p.rstrip("v") for p in cell.split(",") if p]
    nonv = [p for p, raw in zip(pool, cell.split(",")) if not raw.endswith("v")]
    if nonv:
        pool = nonv
    good = [p for p in pool
            if not any(lo <= val(p) <= hi for lo, hi in VARIANT_RANGES)]
    if good:
        pool = good
    return val(pool[0])


def parse_cid2code(path):
    """解析 collection 的 cid2code.txt，返回 [(cid, rune)]。按注释列
    定义定位 UniXX-UCS2-H 列（优先）与 UniXX-UTF16-H 列（补缺）。"""
    text = open(path, encoding="latin1").read()
    cols = {}
    for n, name in COL_RE.findall(text):
        cols.setdefault(int(n), name)
    ucs2 = next((n for n, c in sorted(cols.items()) if c.endswith("-UCS2-H")), None)
    if ucs2 is None:
        raise ValueError(f"{path}: 无 UCS2-H 列定义")
    utf16 = next((n for n, c in sorted(cols.items()) if c.endswith("-UTF16-H")), None)
    out = []
    for line in text.splitlines():
        if not line or line.startswith("#"):
            continue
        f = line.split("\t")
        if len(f) < ucs2 or not f[0].isdigit():  # "CID" 表头行
            continue
        cid = int(f[0])
        r = pick_code(f[ucs2 - 1])
        if r == 0 and utf16 is not None and len(f) >= utf16:
            r = pick_code(f[utf16 - 1])
        if r:
            out.append((cid, r))
    return out


def points_to_ranges(pts):
    """CID 点列表合并为线性递增区间 [(lo, hi, dst)]。"""
    pts.sort()
    out = []
    for cid, r in pts:
        if out and cid == out[-1][1] + 1 and r == out[-1][2] + 1:
            out[-1][1] = cid
        else:
            out.append([cid, cid, r])
    return [(lo, hi, dst) for lo, hi, dst in out]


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

    # Ordering 全表：各 collection 的 cid2code.txt（CID 全量含 supplement）。
    for coll, ordering in CID2CODE.items():
        hits = [p for p in os.listdir(srcdir) if p.startswith(coll + "-")]
        if not hits:
            print(f"警告: 缺 {coll} collection 目录")
            continue
        pts = parse_cid2code(os.path.join(srcdir, hits[0], "cid2code.txt"))
        uni = points_to_ranges(pts)
        tb = bytearray(struct.pack("<BB", 1, 0))
        tb += struct.pack("<I", 0)
        tb += struct.pack("<I", len(uni))
        prevLo, prevDst = 0, 0
        for lo, hi, dst in uni:
            varint(tb, lo - prevLo)
            varint(tb, hi - lo)
            varint(tb, zigzag(dst - prevDst))
            prevLo, prevDst = lo, dst
        entries.append((ordering, 1, 0, bytes(tb)))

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
    nCode = sum(1 for _, kind, _, _ in entries if kind == 0)
    print(f"表 {len(entries)} 张（code→CID {nCode} + Ordering {len(entries) - nCode}），"
          f"原始范围 {total_ranges} 条，"
          f"原始 {len(raw)}B → 压缩 {len(comp)}B")


if __name__ == "__main__":
    if len(sys.argv) != 3:
        print(__doc__)
        sys.exit(1)
    main(sys.argv[1], sys.argv[2])
