#!/usr/bin/env python3
"""Trigram-similarity A/B of two owl builds against a pdftotext reference on a
page list from the pdf.js corpus (byte-identical inputs required for A/B).

Usage: sim_ab.py <base-bin> <new-bin> <pdftotext> <page-list> [corpus-root]

<page-list> entries are corpus names ("<stem>.pdf") or packaged text names
("<stem>.pdf.txt" / "<stem>.txt", the ".txt" suffix is stripped first).
An empty pdftotext reference is counted as an error, not a 1.0 match.
"""

import subprocess
import sys


def trigrams(s):
    s = "".join(s.split())
    return set(s[i:i + 3] for i in range(len(s) - 2)) if len(s) >= 3 else ({s} if s else set())


def sim(a, b):
    ta, tb = trigrams(a), trigrams(b)
    if not ta and not tb:
        return 1.0
    if not ta or not tb:
        return 0.0
    return len(ta & tb) / len(ta | tb)


def main():
    base, new, pdftext = sys.argv[1], sys.argv[2], sys.argv[3]
    files = [l.strip() for l in open(sys.argv[4]) if l.strip()]
    corpus = sys.argv[5] if len(sys.argv) > 5 else "/tmp/pdf-corpus-full/test/pdfs"
    imp = reg = same = 0
    rows = []
    for name in files:
        stem = name[:-4] if name.endswith(".txt") else name
        if stem.endswith(".pdf"):
            stem = stem[:-4]
        path = corpus + "/" + stem + ".pdf"
        try:
            ref = subprocess.run([pdftext, path, "-"], capture_output=True, text=True,
                                 timeout=120).stdout
            if not ref.strip():
                print(f"{name} ERROR empty pdftotext reference")
                continue
            a = subprocess.run([base, "-format", "text", path], capture_output=True,
                               text=True, timeout=300).stdout
            b = subprocess.run([new, "-format", "text", path], capture_output=True,
                               text=True, timeout=300).stdout
        except Exception as e:
            print(f"{name} ERROR {e}")
            continue
        sa, sb = sim(a, ref), sim(b, ref)
        d = sb - sa
        if d > 0.005:
            imp += 1
        elif d < -0.005:
            reg += 1
        else:
            same += 1
        rows.append((d, name, sa, sb))
    rows.sort()
    print(f"improved={imp} regressed={reg} flat={same}")
    print("-- worst 12:")
    for d, n, sa, sb in rows[:12]:
        print(f"  {sa:.3f}->{sb:.3f} {n}")
    print("-- best 8:")
    for d, n, sa, sb in rows[-8:]:
        print(f"  {sa:.3f}->{sb:.3f} {n}")


if __name__ == "__main__":
    main()
