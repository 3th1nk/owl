#!/usr/bin/env python3
"""Same-origin readability baseline evaluation: owl HTML backend vs annotated title.

Usage: python3 tools/readability-baseline.py <test-pages dir>
  Run owl (JSON projection) on each page's source.html and check whether the
  annotated title is hit:
  - hit: annotated title appears in the IR (heading node or any node text)
  - miss: not hit
  - no_title: no annotated title (skipped)
  Also count the non-empty body extraction rate.
"""
import json
import subprocess
import sys
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

REPO = str(Path(__file__).resolve().parent.parent)

def run_page(page):
    src = page / "source.html"
    meta = page / "expected-metadata.json"
    if not src.is_file():
        return (page.name, "no_src", "", "")
    try:
        expected = json.loads(meta.read_text()) if meta.is_file() else {}
    except Exception:
        expected = {}
    title = (expected.get("title") or "").strip()
    try:
        r = subprocess.run(
            ["go", "run", "./cmd/owl", "-format", "json", str(src)],
            capture_output=True, cwd=REPO, timeout=60,
        )
        if r.returncode != 0:
            return (page.name, "fail", title, r.stderr.decode("utf-8", "replace")[:100])
        doc = json.loads(r.stdout.decode("utf-8", "replace"))
    except Exception as e:
        return (page.name, "fail", title, str(e)[:100])
    texts = []
    def walk(n):
        if not isinstance(n, dict):
            return
        if n.get("text"):
            texts.append(n["text"])
        for c in n.get("children", []) or []:
            walk(c)
    for n in doc.get("nodes", []):
        walk(n)
    all_text = "\n".join(texts)
    if not all_text.strip():
        return (page.name, "empty", title, "")
    if not title:
        return (page.name, "no_title", "", all_text[:50])
    if title in all_text or title in json.dumps(doc, ensure_ascii=False):
        return (page.name, "hit", title, "")
    return (page.name, "miss", title, all_text[:60])

def main(root):
    pages = sorted(Path(root).iterdir())
    pages = [p for p in pages if p.is_dir()]
    print(f"{len(pages)} pages")
    counts = {}
    misses = []
    with ThreadPoolExecutor(max_workers=12) as ex:
        for name, status, title, extra in ex.map(run_page, pages):
            counts[status] = counts.get(status, 0) + 1
            if status == "miss":
                misses.append((name, title, extra))
    for k in ["hit", "miss", "no_title", "empty", "fail"]:
        if k in counts:
            print(f"  {k}: {counts[k]}")
    titled = counts.get("hit", 0) + counts.get("miss", 0)
    if titled:
        print(f"title hit rate: {counts.get('hit',0)}/{titled} = {100.0*counts.get('hit',0)/titled:.1f}%")
    if misses:
        print("miss list (first 10):")
        for name, title, extra in misses[:10]:
            print(f"  {name}: expected {title!r}")

if __name__ == "__main__":
    main(sys.argv[1])
