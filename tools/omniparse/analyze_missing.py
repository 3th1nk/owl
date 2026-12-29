#!/usr/bin/env python3
"""Present-fail anatomy: spacing-only flexible hits, hyphen/line-break joins,
word-prefix divergence vs truly missing text.

Usage: analyze_missing.py <suite-prefix> <run-dir> [show]

<run-dir> is an opb grade output directory (predictions/ + unit_tests/).
"""

import collections
import json
import os
import re
import sys


def norm(s):
    return re.sub(r"\s+", " ", s).strip()


def prefix_match(text, exp):
    """Return (matched word-prefix length, owl continuation) for the longest
    common word prefix of the expectation in the prediction text."""
    words = exp.split()
    for k in range(len(words), 0, -1):
        pat = re.compile(r"\s*".join(map(re.escape, words[:k])))
        m = pat.search(text)
        if m:
            return k, text[m.end():m.end() + 80]
    return 0, ""


def main():
    suite, run = sys.argv[1], sys.argv[2]
    show = int(sys.argv[3]) if len(sys.argv) > 3 else 6
    cat = collections.Counter()
    shown = 0
    details = os.path.join(run, "unit_tests", "details")
    preds = os.path.join(run, "predictions")
    for f in sorted(os.listdir(details)):
        if not f.startswith(suite):
            continue
        pred = json.load(open(os.path.join(preds, f[:-6] + ".json")))["pages"][0]["html"]
        text = norm(re.sub(r"<[^>]+>", "", pred))
        squashed = re.sub(r"[\s\-–—]+", "", text)
        for dl in open(os.path.join(details, f)):
            d = json.loads(dl)
            if d["result"] == "pass" or d["test_type"] != "present":
                continue
            e = norm(d["args"]["content"].get("text", ""))
            if not e:
                continue
            if re.search(r"\s*".join(map(re.escape, e.split())), text):
                cat["flexible-hit (spacing only)"] += 1
                continue
            esq = re.sub(r"[\s\-–—]+", "", e)
            if esq in squashed:
                cat["squash-hit (hyphen/line-break join)"] += 1
                if shown < show:
                    print(f"  [hyphen] {e[:70]}")
                    shown += 1
                continue
            k, cont = prefix_match(text, e)
            if k >= 3:
                cat[f"prefix{k} then diverges"] += 1
                if shown < show:
                    print(f"  [diverge@w{k}] ...{e[:50]} => owl continues: {cont[:60]!r}")
                    shown += 1
            else:
                cat["no prefix at all"] += 1
                if shown < show:
                    print(f"  [noprefix] {e[:70]}")
                    shown += 1
    print(f"\n== {suite} present-fail anatomy:")
    for k, v in cat.most_common():
        print(f"  {v:5d}  {k}")


if __name__ == "__main__":
    main()
