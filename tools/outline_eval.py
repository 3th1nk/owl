#!/usr/bin/env python3
"""书签树真值 vs owl 标题的对拍评测(标题层级方向的第一个量化口径)。

用法: outline_eval.py <真值目录( outline_gt.py 产物)> <owl 标题 TSV( tools/headings 产物)>

口径与限制(首版):
- 匹配:真值条目在**同一页**上找 owl 标题,归一化(小写、折叠空白)后互为包含即命中;
  命中多个取相似度最高(公共前缀长度)。
- 覆盖率(GT recall):真值条目被 owl 任一标题命中的比例。书签树是**稀疏近似真值**
  (导航用,常跳过深层小节),owl 未命中不一定是错,owl 多出的标题也不能算误报——
  因此本口径只算"真值侧覆盖"与"命中条目的层级一致率",不算精确率。
- 层级一致率:命中条目上 owl.Level 与真值深度的对比,报精确一致与 |Δ| 分布;
  owl 上限 3 档,另报按 min(depth,3) 截断后的一致率作参考。
- 精确率(词界空格批后新增,结构树尾部批的标签噪声量化用):owl 标题
  (限有真值文件的)被任一真值条目按相同语义命中的比例 + 召回 + F1。
  书签真值下该数与锚定机制同源(同义反复),仅文档真值(DOCX 源回溯,
  全零页)时有独立意义。
- 全零页真值(DOCX 源文档无页概念)自动切换为全文档匹配(不限同页)。
"""
import json
import re
import sys
import pathlib
from collections import Counter

# 明确不是文档标题的书签条目(导航性垃圾):空页占位、未命名页、纯文件名/URL。
# 保守起见只过滤铁定的垃圾;其余(含 INDEX、目录页标题)仍按真值计。
_JUNK = {"blank page", "page vierge", "leere seite", "untitled", "untitled page", "cover page", "(untitled)"}
_FILENAME = re.compile(r"\.(html?|pdf|htm|txt|xml)$|^(https?://|www\.)", re.I)
_GENERIC = re.compile(r"^(page|slide|sheet|folha) ?\d+$", re.I)


def norm(s):
    # 匹配与空白无关：owl 行装配在紧排粗体字上会丢词间空格（词界阈值
    # 欠账，独立批次处理），本口径只量结构检测与层级，不量空格质量。
    return "".join(s.lower().split())


def is_junk(title):
    # 垃圾判定用折叠空白（集合字面量含空格）；匹配口径才用去空白。
    t = " ".join(title.lower().split())
    return t in _JUNK or bool(_FILENAME.search(t)) or bool(_GENERIC.search(t))


def sim(a, b):
    n = 0
    for x, y in zip(a, b):
        if x != y:
            break
        n += 1
    return n


def load_heads(tsv):
    """读标题 TSV: file(stem) -> [(level, page, text)];返回 (heads, error 数)。"""
    heads = {}
    errs = 0
    with open(tsv, encoding="utf-8") as f:
        for line in f:
            parts = line.rstrip("\n").split("\t")
            if len(parts) != 4:
                continue
            name, level, page, text = parts
            if text.startswith("ERROR:"):
                errs += 1
                continue
            heads.setdefault(pathlib.Path(name).stem, []).append(
                (int(level), int(page), text)
            )
    return heads, errs


def evaluate(gtdir, tsv, quiet=False):
    """单一 TSV 对 GT 的评测;返回指标 dict。quiet=True 不打未命中明细。

    全零页真值(DOCX 源回溯:源文档无页概念)自动切换全文档匹配——
    不限同页;同时启用精确率(owl 标题被真值命中的比例)与 F1。
    """
    heads_map, errs = load_heads(tsv)

    # 预载 GT(过滤后),判定页模式:全零页 → 全文档匹配。
    gts = []
    for jf in sorted(gtdir.glob("*.json")):
        gt = json.loads(jf.read_text())
        items = []
        for it in gt["items"]:
            if not it["title"] or it["page"] <= 0 and "docx" not in str(gtdir):
                continue
            if is_junk(it["title"]):
                continue
            items.append(it)
        if items:
            gts.append((gt["file"], items))
    any_page = bool(gts) and all(
        it["page"] <= 0 for _, items in gts for it in items)

    total = matched = lv_exact = lv_cap = 0
    delta = Counter()
    miss = []
    for fname, items in gts:
        heads = heads_map.get(fname, [])
        for it in items:
            total += 1
            g = norm(it["title"])
            best = None
            for lv, pg, tx in heads:
                if not any_page and pg != it["page"]:
                    continue
                t = norm(tx)
                if g in t or t in g:
                    s = sim(g, t)
                    if best is None or s > best[0]:
                        best = (s, lv)
            if best is None:
                miss.append(f"{fname} p{it['page']} L{it['level']} {it['title'][:40]}")
                continue
            matched += 1
            d = best[1] - it["level"]
            delta[d] += 1
            if d == 0:
                lv_exact += 1
            if min(it["level"], 3) == best[1]:
                lv_cap += 1

    # 精确率:owl 标题(限有真值文件的)被任一真值条目命中。
    gt_files = {f for f, _ in gts}
    owl_total = owl_matched = 0
    for f in gt_files:
        for lv, pg, tx in heads_map.get(f, []):
            owl_total += 1
            t = norm(tx)
            hit = False
            for it in dict(gts).get(f, []):
                g = norm(it["title"])
                if g in t or t in g:
                    hit = True
                    break
            if hit:
                owl_matched += 1
    precision = owl_matched / max(owl_total, 1) * 100
    recall = matched / max(total, 1) * 100
    f1 = 2 * precision * recall / max(precision + recall, 1e-9)

    if not quiet:
        print(f"GT 条目={total}(另滤导航垃圾 0 条) 命中={matched} 覆盖率={recall:.1f}%"
              + (" [DOCX 全文档匹配]" if any_page else ""))
        print(f"命中条目层级: 精确一致={lv_exact/max(matched,1)*100:.1f}% 截断3档一致={lv_cap/max(matched,1)*100:.1f}%")
        print("层级差分布:", dict(sorted(delta.items())))
        print(f"owl 标题={owl_total}(限真值文件) 匹配真值={owl_matched} 精确率={precision:.1f}% "
              f"召回={recall:.1f}% F1={f1:.1f}"
              + ("(书签真值下精确率与锚定同源,仅参考)" if not any_page else ""))
        print(f"解析失败文件={errs}  未命中样例(前 15):")
        for m in miss[:15]:
            print("  MISS", m)
    return {
        "total": total, "matched": matched, "errs": errs,
        "coverage": recall, "exact": lv_exact / max(matched, 1) * 100,
        "delta": dict(delta), "miss": miss,
        "owl_total": owl_total, "owl_matched": owl_matched,
        "precision": precision, "f1": f1,
    }


def main():
    gtdir = pathlib.Path(sys.argv[1])
    tsvs = sys.argv[2:]
    if not tsvs:
        print("用法: outline_eval.py <真值目录> <标题.tsv> [更多.tsv ...]")
        raise SystemExit(2)
    if len(tsvs) == 1:
        evaluate(gtdir, tsvs[0])
        return
    # 多 TSV:同一口径出对比表(文件名列相同即可,不要求来源工具)
    print(f"{'工具/TSV':40s} {'GT':>6s} {'命中':>6s} {'覆盖率':>7s} {'层级一致':>8s} {'精确率':>7s} {'解析失败':>8s}")
    for t in tsvs:
        m = evaluate(gtdir, t, quiet=True)
        print(f"{pathlib.Path(t).name:40s} {m['total']:6d} {m['matched']:6d} "
              f"{m['coverage']:6.1f}% {m['exact']:7.1f}% {m.get('precision', 0):7.1f}% {m['errs']:8d}")


if __name__ == "__main__":
    main()
