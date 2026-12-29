#!/usr/bin/env python3
"""Failure anatomy for a suite via the official scorer ops: for each failing
`present`/`order` test, how far it is from passing (edit budgets), with samples.

Usage: analyze_anatomy.py <suite-prefix> <run-dir>

<run-dir> is an opb grade output directory (predictions/ + unit_tests/).
Requires the omni_parse_bench package (the scorer venv).
"""

import collections
import json
import os
import sys

from omni_parse_bench.scorers.unit_tests import ops
from omni_parse_bench.scorers.unit_tests.schema import Text
from omni_parse_bench.reading import views


def main():
    suite, run = sys.argv[1], sys.argv[2]
    cat = collections.Counter()
    samples = collections.defaultdict(list)
    details = os.path.join(run, "unit_tests", "details")
    preds = os.path.join(run, "predictions")
    for f in sorted(os.listdir(details)):
        if not f.startswith(suite):
            continue
        pid = f[:-6]
        html = json.load(open(os.path.join(preds, pid + ".json")))["pages"][0]["html"]
        v = views.html(html)
        for dl in open(os.path.join(details, f)):
            d = json.loads(dl)
            if d["result"] == "pass":
                continue
            tt = d["test_type"]
            if tt == "present":
                arg = d["args"]["content"]
                if arg.get("text") is None:
                    continue
                base = arg.get("max_diffs", 0)
                for b in (0, 1, 2, 3, 6, 12):
                    ok, _ = ops.found(Text(text=arg["text"], max_diffs=b,
                                            exact_case=arg.get("exact_case", False)), v)
                    if ok:
                        if b <= base:
                            cat["pass@base (scorer disagreement!)"] += 1
                        else:
                            cat[f"present near +{b - base} edits"] += 1
                            if b > base and len(samples[f"present +{b - base}"]) < 4:
                                samples[f"present +{b - base}"].append((pid, arg["text"]))
                        break
                else:
                    cat["present far (>" + str(base) + " edits)"] += 1
                    if len(samples["present far"]) < 8:
                        samples["present far"].append((pid, arg["text"]))
            elif tt == "order":
                res = []
                for side in ("before", "after"):
                    arg = d["args"][side]
                    budget = arg.get("max_diffs", 0)
                    ok = False
                    for b in range(budget, budget + 4):
                        ok, _ = ops.found(Text(text=arg["text"], max_diffs=b,
                                                exact_case=arg.get("exact_case", False)), v)
                        if ok:
                            break
                    res.append(ok)
                key = "order: " + ("both near" if all(res)
                                   else ("one far" if any(res) else "both far"))
                cat[key] += 1
                if "far" in key and len(samples[key]) < 4:
                    samples[key].append((pid, d["args"]["before"]["text"][:60]))
    print(f"== {suite} failure anatomy:")
    for k, c in cat.most_common():
        print(f"  {c:5d}  {k}")
    for k, ss in samples.items():
        print(f"-- {k} samples:")
        for pid, s in ss:
            print(f"   {pid.split('-', 1)[1][:32]} | {s[:70]}")


if __name__ == "__main__":
    main()
