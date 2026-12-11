#!/usr/bin/env python3
"""readability 同源基准评测：owl HTML 后端 vs 标注的 title 对照。

用法：python3 tools/readability-baseline.py <test-pages 目录>
  对每页 source.html 跑 owl（JSON 投影），统计 title 是否命中：
  - hit：标注 title 出现在 IR（标题节点或任意节点文本）
  - miss：未命中
  - no_title：标注无 title（跳过）
  同时统计正文抽取非空率。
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
    print(f"页面 {len(pages)} 个")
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
        print(f"title 命中率：{counts.get('hit',0)}/{titled} = {100.0*counts.get('hit',0)/titled:.1f}%")
    if misses:
        print("miss 清单（前 10）：")
        for name, title, extra in misses[:10]:
            print(f"  {name}: 期望 {title!r}")

if __name__ == "__main__":
    main(sys.argv[1])
