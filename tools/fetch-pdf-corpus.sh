#!/bin/sh
# 拉取 S0-a 对拍语料：pdf.js test/pdfs 的 20 个文本型样本（2026-12-11 名单，
# 文件名与 SHA 以拉取当日的仓库 master 为准），存放到 /tmp/pdf-corpus/。
# 语料不入库；对拍基线记录见 docs/benchmarks.md。
# 语料基点：mozilla/pdf.js@361b4734bd74b343241a034195da6857265b1e13
# （2026-12-11 当日 master head；完整性按 tools/pdfjs-corpus.sha256 固定）。
#
# FULL=1 时逐文件拉取全量 test/pdfs（容错层语料，1127 个 PDF，见
# docs/benchmarks.md 全量基线节）到 ${PDF_CORPUS_FULL:-/tmp/pdf-corpus-full}/test/pdfs/。
# 不用 sparse clone：批量 blob 单流在部分网络下反复停滞（20/45MB 两度
# 卡死）；逐文件小传输可靠但慢（单流 ~40-80KB/s，全量 149MB）。网络
# 不便时更快的替代：手动下载 pdf.js-master.zip 后只解出
# pdf.js-master/test/pdfs/*.pdf 到 $DEST——当前基线语料即来自
# 2026-12-11 手动下载的 zip，完整性按 tools/pdfjs-corpus.sha256 校验。
set -e
DEST="${PDF_CORPUS:-/tmp/pdf-corpus}"

if [ "${FULL:-0}" = "1" ]; then
  DEST="${PDF_CORPUS_FULL:-/tmp/pdf-corpus-full}/test/pdfs"
  mkdir -p "$DEST"
  # 名单用 git trees API 枚举（3 次调用拿全，权威无分页歧义；
  # contents API 的 per_page 翻页曾给出 6000+ 的重复假象）。
  test_tree=$(gh api repos/mozilla/pdf.js/git/trees/master --jq '.tree[] | select(.path == "test") | .sha')
  pdfs_tree=$(gh api "repos/mozilla/pdf.js/git/trees/$test_tree" --jq '.tree[] | select(.path == "pdfs") | .sha')
  pdfs=$(gh api "repos/mozilla/pdf.js/git/trees/$pdfs_tree" --jq '.tree[].path | select(endswith(".pdf"))' | sort)
  echo "全量名单 $(printf '%s\n' "$pdfs" | wc -l | tr -d ' ') 个 PDF"
  # 12 路并行（到 GitHub 单流约 40-80KB/s 时可数倍提速）。
  printf '%s\n' "$pdfs" | xargs -P 12 -n 1 sh -c '
    dest="$0/$1"
    [ -s "$dest" ] && head -c 5 "$dest" | grep -q "%PDF-" && exit 0
    if gh api "repos/mozilla/pdf.js/contents/test/pdfs/$1" \
        -H "Accept: application/vnd.github.raw" > "$dest" 2>/dev/null \
       && head -c 5 "$dest" | grep -q "%PDF-"; then
      :
    else
      rm -f "$dest"
      echo "失败 $1"
    fi
  ' "$DEST"
  missing=0
  for name in $pdfs; do
    [ -s "$DEST/$name" ] || { echo "缺失 $name"; missing=$((missing+1)); }
  done
  echo "完成：落盘 $(ls "$DEST" | wc -l | tr -d ' ')，缺失 $missing，目录 $DEST"
  echo "语料基点：mozilla/pdf.js@$(gh api repos/mozilla/pdf.js/commits/master --jq .sha)"
  exit 0
fi
mkdir -p "$DEST"

CORPUS='
Embedded_font.pdf
ShowText-ShadingPattern.pdf
annotation-freetext.pdf
annotation-link-text-popup.pdf
annotation-text-widget.pdf
annotation-text-without-popup.pdf
arial_unicode_ab_cidfont.pdf
arial_unicode_en_cidfont.pdf
bug1947248_text.pdf
chrome-text-selection-markedContent.pdf
cidfont_cmap_overflow.pdf
complex_ttf_font.pdf
font_ascent_descent.pdf
freetext_no_appearance.pdf
freetexts.pdf
issue1002.pdf
issue10084_reduced.pdf
issue10175.pdf
issue10301.pdf
issue10402.pdf
issue1045.pdf
gradientfill.pdf
'

ok=0; fail=0
for name in $CORPUS; do
  dest="$DEST/$name"
  if [ -s "$dest" ] && head -c 5 "$dest" | grep -q "%PDF-"; then
    echo "已有 $name"
    ok=$((ok+1))
    continue
  fi
  if gh api "repos/mozilla/pdf.js/contents/test/pdfs/$name" \
      -H "Accept: application/vnd.github.raw" > "$dest" 2>/dev/null \
     && head -c 5 "$dest" | grep -q "%PDF-"; then
    echo "拉取 $name"
    ok=$((ok+1))
  else
    echo "失败 $name"
    rm -f "$dest"
    fail=$((fail+1))
  fi
done
echo "完成：成功 $ok，失败 $fail，目录 $DEST"
