#!/usr/bin/env python3
"""OOXML/light-format baseline evaluation: parse success rate and content
statistics for owl across the full corpus.

Usage: python3 tools/ooxml-baseline.py <corpus root>...
  Each corpus root dispatches by extension to the matching format parser, counting:
  - ok: parse succeeded and output has non-whitespace characters
  - empty: parse succeeded but output is empty (empty documents/graphic samples, valid)
  - fail: parse error (including panic)
  - per-category total character count (content coverage reference)
Summary printed to stdout (for recording in docs/benchmarks.md).
"""
import subprocess
import sys
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

EXTS = {".docx", ".pptx", ".xlsx", ".xlsm", ".html", ".md", ".markdown", ".csv", ".txt"}

def run_one(path):
    try:
        r = subprocess.run(
            [OWL_BIN, str(path)],
            capture_output=True, timeout=60,
        )
        out = r.stdout.decode("utf-8", "replace")
        if r.returncode != 0:
            return (path, "fail", 0, r.stderr.decode("utf-8", "replace")[:120])
        if out.strip():
            return (path, "ok", len(out), "")
        return (path, "empty", 0, "")
    except subprocess.TimeoutExpired:
        return (path, "fail", 0, "timeout")

REPO = str(Path(__file__).resolve().parent.parent)
OWL_BIN = str(Path(REPO) / "owl-bench")  # prebuilt binary (go build -o owl-bench ./cmd/owl)

def main(roots):
    files = []
    for root in roots:
        p = Path(root)
        files += [f for f in p.rglob("*") if f.suffix.lower() in EXTS and f.is_file()]
    files = sorted(set(files))
    print(f"corpus {len(files)} files")
    stats = {}
    fails = []
    with ThreadPoolExecutor(max_workers=12) as ex:
        for path, status, size, err in ex.map(run_one, files):
            cat = path.suffix.lower()
            s = stats.setdefault(cat, {"ok": 0, "empty": 0, "fail": 0, "chars": 0})
            s[status] += 1
            s["chars"] += size
            if status == "fail":
                fails.append((path.name, err))
    total_ok = total = 0
    print(f"{'category':<8} {'ok':>5} {'empty':>6} {'fail':>5} {'chars':>10}")
    for cat in sorted(stats):
        s = stats[cat]
        n = s["ok"] + s["empty"] + s["fail"]
        total_ok += s["ok"] + s["empty"]
        total += n
        print(f"{cat:<8} {s['ok']:>5} {s['empty']:>6} {s['fail']:>5} {s['chars']:>10}")
    print(f"total    {sum(s['ok'] for s in stats.values()):>5} "
          f"{sum(s['empty'] for s in stats.values()):>6} "
          f"{sum(s['fail'] for s in stats.values()):>5}")
    if total:
        print(f"parse success rate (including valid empty documents): {total_ok}/{total} = {100.0*total_ok/total:.1f}%")
    if fails:
        print(f"failure list (first 10):")
        for name, err in fails[:10]:
            print(f"  {name}: {err}")

if __name__ == "__main__":
    # Pass the argument list: main iterates roots; a single string would be
    # treated per character as a path (first char "/" would rglob from root).
    main(sys.argv[1:])
