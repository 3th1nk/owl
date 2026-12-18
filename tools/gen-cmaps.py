#!/usr/bin/env python3
"""Generate internal/pdf/font/cmaps.bin: predefined CMap full compressed tables (v2).

Data source: the whole adobe-type-tools/cmap-resources repository (BSD-3-Clause;
Adobe copyright notice must be retained on distribution, see NOTICE). Walk all
CMap files:
  - Each CMap produces a code->CID table (key = file name, i.e. /Encoding name);
    usecmap references are resolved and merged into the parent table (codes
    undefined in the child fall back to the parent);
  - Each collection's cid2code.txt produces the full Ordering table (CID->Unicode,
    key = GB1/CNS1/Japan1/Korea1). Prefer the UCS2 column (within BMP, same source
    as UniXX-UCS2-H), filling gaps from UTF16-H (surrogate pairs outside BMP and
    new supplement characters); multiple code points for the same CID take the
    first non-vertical code. The old UniXX-UCS2-H reversed convention is
    discarded: its CMap lacks the supplement Latin area (Japan1 CID 1-230 etc.),
    so openoffice-like Ordering=Japan1 documents carrying Latin text fail to
    decode (poppler-data uses the same full-table convention, CID 53='T' can be
    cross-checked).

Usage: after unpacking the cmap-resources tarball:
  python3 tools/gen-cmaps.py /tmp/cmaps-full/cmap-resources-master \
      internal/pdf/font/cmaps.bin

Format (whole zlib; parsed lazily at runtime): uint32 table count; directory
nTables x {uint8 name length, name, uint32 offset, uint32 length}; then each
table blob: uint8 kind (0=code->CID, 1=CID->Unicode) + uint8 code width
(1/2/0=mixed) + uint32 spaces count + [lo,hi uint32] + uint32 range count +
[lo,hi,dst uint32] (ascending by lo). All little-endian.
"""
import os
import re
import struct
import sys
import zlib

# Collection directories holding cid2code.txt (prefix match; directory names include revision numbers).
CID2CODE = {"Adobe-Japan1": "Japan1", "Adobe-GB1": "GB1",
            "Adobe-CNS1": "CNS1", "Adobe-Korea1": "Korea1"}
# Column definition line: `# o Column 18: Character codes for the "UniJIS-UCS2-H" and ...`
COL_RE = re.compile(r'Column\s+(\d+):\s+Character codes for the "([\w.-]+)"')


def varint(b, v):
    while v >= 0x80:
        b += bytes((0x80 | (v & 0x7F),))
        v >>= 7
    b += bytes((v,))


def zigzag(v):
    return v * 2 if v >= 0 else -v * 2 - 1


def parse_cmap(path):
    """Parse a CMap; return (CMapName, usecmap, spaces, ranges)."""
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


# Glyph variant ranges: Kangxi radicals/radicals supplement (2E80-2FDF), CJK
# compatibility ideographs (F900-FAFF), compatibility forms (FE10-FE4F). For
# multi-code-point CIDs prefer the regular code point -- radicals/compatibility
# forms are glyph presentation, text extraction should use canonical spelling
# (poppler-data hand tables lean the same way; measured full cross-check of the
# four tables leaves 0.40% difference, where GB1 vertical compatibility forms,
# PUA etc. are actually more correct under this convention).
VARIANT_RANGES = ((0x2E80, 0x2FDF), (0xF900, 0xFAFF),
                  (0xFE10, 0xFE19), (0xFE30, 0xFE4F))


def pick_code(cell):
    """Pick a Unicode code point from a cid2code cell: for comma-separated multiple
    code points first drop vertical codes (v suffix = writing code for -V CMaps)
    and glyph variant range code points, then take the first regular entry; if all
    are variants/vertical codes take the first entry. 4 hex digits = BMP code
    point, 8 hex digits = UTF-16 surrogate pair concatenation (e.g. d863dcdd ->
    U+18CDD). No value (*) returns 0."""
    cell = cell.strip()
    if cell in ("", "*"):
        return 0

    def val(p):
        v = int(p, 16)
        if v > 0xFFFF:  # 8-digit UTF-16 surrogate pair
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
    """Parse a collection's cid2code.txt, return [(cid, rune)]. Locate the
    UniXX-UCS2-H column (preferred) and UniXX-UTF16-H column (fill gaps) via
    comment column definitions."""
    text = open(path, encoding="latin1").read()
    cols = {}
    for n, name in COL_RE.findall(text):
        cols.setdefault(int(n), name)
    ucs2 = next((n for n, c in sorted(cols.items()) if c.endswith("-UCS2-H")), None)
    if ucs2 is None:
        raise ValueError(f"{path}: no UCS2-H column definition")
    utf16 = next((n for n, c in sorted(cols.items()) if c.endswith("-UTF16-H")), None)
    out = []
    for line in text.splitlines():
        if not line or line.startswith("#"):
            continue
        f = line.split("\t")
        if len(f) < ucs2 or not f[0].isdigit():  # "CID" header line
            continue
        cid = int(f[0])
        r = pick_code(f[ucs2 - 1])
        if r == 0 and utf16 is not None and len(f) >= utf16:
            r = pick_code(f[utf16 - 1])
        if r:
            out.append((cid, r))
    return out


def points_to_ranges(pts):
    """Merge a CID point list into linear ascending ranges [(lo, hi, dst)]."""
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
            continue  # skip deprecated revisions (Japan2/Hojo etc.)
        for fn in files:
            path = os.path.join(root, fn)
            try:
                cname, usecmap, spaces, ranges = parse_cmap(path)
            except Exception as e:
                print(f"skip {fn}: {e}")
                continue
            tables[fn] = {"name": cname, "usecmap": usecmap,
                          "spaces": spaces, "ranges": ranges}
    print(f"{len(tables)} CMaps")

    # usecmap resolution: codes undefined in the child fall back to the parent (iterate to fixed point).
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
            varint(b, lo - prevLo)       # lo ascending, non-negative delta
            varint(b, hi - lo)           # span
            varint(b, zigzag(dst - prevDst))
            prevLo, prevDst = lo, dst
        return b

    entries = []
    for key in sorted(tables):
        t = tables[key]
        # Drop identity tables: tables where all ranges have dst==lo
        # (Identity-H/Adobe-Identity-0 etc.) carry no information; including them
        # makes Identity-H fonts take the predef path and poisons the otherwise
        # correct CID identity fallback into FFFD (measured on corpus).
        if t["ranges"] and all(dst == lo for lo, _, dst in t["ranges"]):
            continue
        widths = set()
        for lo, hi in t["spaces"]:
            w = len(struct.pack(">Q", lo).lstrip(b"\x00")) or 1
            widths.add(w)
            widths.add(len(struct.pack(">Q", hi).lstrip(b"\x00")) or 1)
        width = 0 if (not widths or 1 in widths or len(widths) > 1) else widths.pop()
        entries.append((key, 0, width, blob(key, 0, width, t)))

    # Full Ordering tables: each collection's cid2code.txt (all CIDs including supplements).
    for coll, ordering in CID2CODE.items():
        hits = [p for p in os.listdir(srcdir) if p.startswith(coll + "-")]
        if not hits:
            print(f"warning: missing {coll} collection directory")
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

    # Directory (offsets back-filled in bytearray) + blobs concatenated in order.
    # Blob offsets are relative to the payload start: payload_start = 4 + total directory record size.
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
    print(f"{len(entries)} tables (code->CID {nCode} + Ordering {len(entries) - nCode}), "
          f"{total_ranges} raw ranges, "
          f"raw {len(raw)}B -> compressed {len(comp)}B")


if __name__ == "__main__":
    if len(sys.argv) != 3:
        print(__doc__)
        sys.exit(1)
    main(sys.argv[1], sys.argv[2])
