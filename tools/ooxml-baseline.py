#!/usr/bin/env python3
"""OOXML/轻格式基准评测：owl 解析全量语料的成功率与内容统计。

用法：python3 tools/ooxml-baseline.py <语料根目录>...
  每个语料根下按扩展名分发到对应格式解析，统计：
  - ok：解析成功且输出含非空白字符
  - empty：解析成功但输出为空（空文档/图形类样本，合法）
  - fail：解析报错（含 panic）
  - 每类别的字符量合计（内容覆盖参考）
输出汇总到 stdout（记录 docs/benchmarks.md 用）。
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
OWL_BIN = str(Path(REPO) / "owl-bench")  # 预编译二进制（go build -o owl-bench ./cmd/owl）

def main(roots):
    files = []
    for root in roots:
        p = Path(root)
        files += [f for f in p.rglob("*") if f.suffix.lower() in EXTS and f.is_file()]
    files = sorted(set(files))
    print(f"语料 {len(files)} 个文件")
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
    print(f"{'类别':<8} {'ok':>5} {'empty':>6} {'fail':>5} {'字符量':>10}")
    for cat in sorted(stats):
        s = stats[cat]
        n = s["ok"] + s["empty"] + s["fail"]
        total_ok += s["ok"] + s["empty"]
        total += n
        print(f"{cat:<8} {s['ok']:>5} {s['empty']:>6} {s['fail']:>5} {s['chars']:>10}")
    print(f"合计     {sum(s['ok'] for s in stats.values()):>5} "
          f"{sum(s['empty'] for s in stats.values()):>6} "
          f"{sum(s['fail'] for s in stats.values()):>5}")
    if total:
        print(f"解析成功率（含合法空文档）：{total_ok}/{total} = {100.0*total_ok/total:.1f}%")
    if fails:
        print(f"失败清单（前 10）：")
        for name, err in fails[:10]:
            print(f"  {name}: {err}")

if __name__ == "__main__":
    # 传参数列表：main 按根目录逐个遍历，传单个字符串会被逐字符当成路径
    # （首字符 "/" 即从根目录 rglob 全盘）。
    main(sys.argv[1:])
