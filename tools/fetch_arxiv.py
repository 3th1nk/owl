#!/usr/bin/env python3
"""拉取 arXiv 近期论文 PDF 作为标题层级校准语料(书签树由 hyperref 从 LaTeX 源生成,
层级权威;与 tools/outline_gt.py 配套)。

用法: fetch_arxiv.py <数量> <输出目录>
- Atom API 取近期提交 ID(混合六个类目),逐篇下载 https://arxiv.org/pdf/<id>;
- 断点续跑:已存在的文件跳过;SHA-256 清单写 <输出目录>.sha256(固定样本用);
- arXiv API 限速宽松,下载并发 4;本脚本是取样器不是全量清单,样本扩容时重跑并更新清单。

依赖:仅标准库(urllib),不需要 venv。
"""
import hashlib
import pathlib
import re
import sys
import time
import urllib.request
from concurrent.futures import ThreadPoolExecutor

# 类目混合:语言/机器学习、数学、计算物理,覆盖不同排版风格
CATEGORIES = ["cs.LG", "cs.CL", "math.NA", "math.CO", "stat.ML", "physics.comp-ph"]
UA = "owl-heading-eval/0.1 (document parsing research)"


def list_ids(n):
    q = "+OR+".join(f"cat:{c}" for c in CATEGORIES)
    url = (f"https://export.arxiv.org/api/query?search_query={q}"
           f"&start=0&max_results={n}&sortBy=submittedDate&sortOrder=descending")
    req = urllib.request.Request(url, headers={"User-Agent": UA})
    for attempt in range(3):
        try:
            with urllib.request.urlopen(req, timeout=30) as r:
                body = r.read().decode("utf-8", "replace")
            break
        except Exception:
            if attempt == 2:
                raise
            time.sleep(3)
    return re.findall(r"<id>http://arxiv\.org/abs/([^<]+)</id>", body)


def fetch_one(pid, outdir):
    dest = outdir / f"{pid}.pdf"
    if dest.exists() and dest.stat().st_size > 20_000:
        return "skip"
    url = f"https://arxiv.org/pdf/{pid}"
    for attempt in range(3):
        try:
            req = urllib.request.Request(url, headers={"User-Agent": UA})
            with urllib.request.urlopen(req, timeout=60) as r:
                data = r.read()
            if not data.startswith(b"%PDF"):
                raise ValueError(f"非 PDF 内容 ({len(data)}B)")
            dest.write_bytes(data)
            return "ok" if len(data) > 20_000 else "tiny"
        except Exception as e:
            if attempt == 2:
                print(f"FAIL {pid}: {type(e).__name__}", flush=True)
                return "fail"
            time.sleep(2 * (attempt + 1))
    return "fail"


def main():
    n, outdir = int(sys.argv[1]), pathlib.Path(sys.argv[2])
    outdir.mkdir(parents=True, exist_ok=True)
    ids = list_ids(n)
    print(f"listed={len(ids)}", flush=True)
    stat = {"ok": 0, "skip": 0, "fail": 0, "tiny": 0}
    with ThreadPoolExecutor(max_workers=4) as ex:
        for s in ex.map(lambda p: fetch_one(p, outdir), ids):
            stat[s] += 1
    print(f"downloaded={stat['ok']} kept={stat['skip']} tiny={stat['tiny']} fail={stat['fail']}")
    # 清单:按文件名排序的 SHA-256,格式与 tools/*.sha256 一致
    lines = []
    for f in sorted(outdir.glob("*.pdf")):
        lines.append(f"{hashlib.sha256(f.read_bytes()).hexdigest()}  {f.name}")
    (pathlib.Path(str(outdir) + ".sha256")).write_text("\n".join(lines) + "\n")
    print(f"manifest={outdir}.sha256 ({len(lines)} 项)")


if __name__ == "__main__":
    main()
