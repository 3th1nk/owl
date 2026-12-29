#!/usr/bin/env python3
"""List failed `present` tests for a suite and the first missing expected strings.

Usage: analyze_present.py <suite-prefix> <run-dir> [limit]

<run-dir> is an opb grade output directory (predictions/ + unit_tests/).
Gold JSONs resolve from OMNI_GOLD (corpus dir from fetch-omniparse-bench.sh)
or the HF cache snapshot of omni_parse_bench.
"""

import glob
import json
import os
import re
import sys


def gold_root():
    env = os.environ.get("OMNI_GOLD")
    if env:
        return env
    snaps = glob.glob(os.path.expanduser(
        "~/.cache/huggingface/hub/datasets--datalab-to--omni_parse_bench/snapshots/*"))
    return sorted(snaps)[-1]


def norm(s):
    return re.sub(r"\s+", " ", s).strip()


def main():
    suite, run = sys.argv[1], sys.argv[2]
    limit = int(sys.argv[3]) if len(sys.argv) > 3 else 8
    gold = gold_root()
    pages = sorted(f[:-6] for f in os.listdir(os.path.join(run, "unit_tests", "details"))
                   if f.startswith(suite))[:limit]
    for pid in pages:
        g = json.load(open(os.path.join(gold, "gold", pid + ".json")))
        pred = json.load(open(os.path.join(run, "predictions", pid + ".json")))["pages"][0]["html"]
        text = norm(re.sub(r"<[^>]+>", "", pred))
        miss = []
        have = 0
        for t in g["tests"]:
            if t["test_type"] != "present":
                continue
            exp = norm(t["args"]["content"].get("text", ""))
            if not exp:
                continue
            if exp in text:
                have += 1
            else:
                miss.append(exp)
        print(f"== {pid}: present-pass {have}, missing {len(miss)}")
        for m in miss[:5]:
            print("   miss:", m[:90])


if __name__ == "__main__":
    main()
