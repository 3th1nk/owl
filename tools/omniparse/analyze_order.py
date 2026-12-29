#!/usr/bin/env python3
"""Failing-test split for a suite: pure-ordering failures vs extraction misses,
and whether failed present/repeat expectations are truly missing.

Usage: analyze_order.py <suite-prefix> <run-dir>

<run-dir> is an opb grade output directory (predictions/ + unit_tests/).
"""

import collections
import json
import os
import re
import sys


def norm(s):
    return re.sub(r"\s+", " ", s).strip()


def flexible(text, exp):
    return re.search(r"\s*".join(map(re.escape, exp.split())), text) is not None


def main():
    suite, run = sys.argv[1], sys.argv[2]
    stat = collections.Counter()
    miss_samples = []
    details = os.path.join(run, "unit_tests", "details")
    preds = os.path.join(run, "predictions")
    for f in sorted(os.listdir(details)):
        if not f.startswith(suite):
            continue
        pid = f[:-6]
        pred = json.load(open(os.path.join(preds, pid + ".json")))["pages"][0]["html"]
        text = norm(re.sub(r"<[^>]+>", "", pred))
        for dl in open(os.path.join(details, f)):
            d = json.loads(dl)
            if d["result"] == "pass" or d["test_type"] not in ("order", "present", "repeat"):
                continue
            if d["test_type"] == "order":
                b = norm(d["args"]["before"]["text"])
                a = norm(d["args"]["after"]["text"])
                hb = flexible(text, b)
                ha = flexible(text, a)
                if hb and ha:
                    stat["order both-present (pure ordering)"] += 1
                elif hb or ha:
                    stat["order one-missing (extraction)"] += 1
                    miss_samples.append((pid, b if not hb else a))
                else:
                    stat["order both-missing (extraction)"] += 1
            elif d["test_type"] == "present":
                e = norm(d["args"]["content"].get("text", ""))
                stat["present fail " + ("flexible-hit (spacing/interleave)"
                                        if flexible(text, e) else "truly missing")] += 1
            elif d["test_type"] == "repeat":
                e = norm(d["args"]["content"].get("number") or d["args"]["content"].get("text", ""))
                stat["repeat fail " + ("flexible-hit" if flexible(text, e)
                                       else "truly missing")] += 1
    print(f"== {suite} failing-test split:")
    for k, v in stat.most_common():
        print(f"  {v:5d}  {k}")
    for pid, s in miss_samples[:5]:
        print("  sample one-missing:", pid.split('-', 1)[1][:30], "|", s[:60])


if __name__ == "__main__":
    main()
