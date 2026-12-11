#!/bin/sh
# 拉取 S0-a 对拍语料：pdf.js test/pdfs 的 20 个文本型样本（2026-12-11 名单，
# 文件名与 SHA 以拉取当日的仓库 master 为准），存放到 /tmp/pdf-corpus/。
# 语料不入库；对拍基线记录见 docs/benchmarks.md。
# 语料基点：mozilla/pdf.js@361b4734bd74b343241a034195da6857265b1e13
# （2026-12-11 当日 master head；文件级 SHA-256 固定为欠账）。
set -e
DEST="${PDF_CORPUS:-/tmp/pdf-corpus}"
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
