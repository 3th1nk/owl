#!/bin/sh
# 生成 Tagged PDF 评测语料（结构树标题批次，2026-12-13）。
#
# 语料是"生成"而非"拉取"：LibreOffice（Word 导出等价物，首要场景）、
# Microsoft Edge（Chromium 打印管线）、typst（现代 LaTeX 替代）三族
# 生成器，从 Apache POI test-data 的 docx 与本脚本内嵌的源文档产出。
# 生成器输出含时间戳等易变字段，不做字节级复现校验——以源文档
# （tools/ooxml-corpus.sha256）与工具版本锚定，入库小样本的 SHA-256
# 固定在 testdata/README.md。
#
# 依赖：
#   LibreOffice ≥ 26.8（SOFFICE 环境变量指定 soffice 可执行文件）
#   Microsoft Edge 或 Chrome（BROWSER 环境变量，headless 打印）
#   typst ≥ 0.15（TYPST 环境变量；缺省编译即产出 tagged PDF）
#   Apache POI docx 语料（先跑 tools/fetch-ooxml-corpus.sh）
# 产物：${TAGGED_CORPUS:-/tmp/tagged-corpus}/lo|edge|typst/
# 评测：outline_gt.py（书签真值）+ headings + outline_eval.py，见
# docs/benchmarks.md 结构树批次节。
set -e
DEST="${TAGGED_CORPUS:-/tmp/tagged-corpus}"
OOXML="${OOXML_CORPUS:-/tmp/ooxml-corpus/poi/document}"
SOFFICE="${SOFFICE:-/tmp/tagged-corpus-src/LibreOffice.app/Contents/MacOS/soffice}"
BROWSER="${BROWSER:-/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge}"
TYPST="${TYPST:-/tmp/tagged-corpus-src/typst-aarch64-apple-darwin/typst}"

# --- LibreOffice 批量：POI docx → tagged PDF（全部 111 个可转换样本
# 均带结构树；书签仅来自 Heading 样式，约 1/5 样本有）。
mkdir -p "$DEST/lo"
"$SOFFICE" --headless -env:UserInstallation=file:///tmp/lo-tagged-profile \
	--convert-to pdf --outdir "$DEST/lo" "$OOXML"/*.docx || true
echo "LibreOffice: $(ls "$DEST/lo" | wc -l | tr -d ' ') 个 PDF"

# --- Edge/Chrome：headless 打印 H1–H6 富标题 HTML（真值=源 HTML 的
# h1..h6；书签需另行注入或以源文档为准）。
mkdir -p "$DEST/edge"
cat > "$DEST/edge/rich.html" <<'HTML'
<!DOCTYPE html><html><head><meta charset="utf-8"><title>Rich Headings</title></head><body>
<h1>Getting Started</h1><p>Intro paragraph of the getting started guide.</p>
<h2>Installation</h2><p>How to install the software.</p>
<h3>Prerequisites</h3><p>Things you need first.</p>
<h3>Setup Steps</h3><p>Step by step instructions.</p>
<h2>Configuration</h2><p>Config file reference.</p>
<h3>Basic Options</h3><p>Common options described.</p>
<h4>Advanced Options</h4><p>Rarely used options.</p>
<h5>Experimental Flags</h5><p>Flags under development.</p>
<h6>Internal Knobs</h6><p>Do not touch these.</p>
<h2>Troubleshooting</h2><p>Common problems and fixes.</p>
</body></html>
HTML
"$BROWSER" --headless --disable-gpu --no-pdf-header-footer \
	--print-to-pdf="$DEST/edge/rich.pdf" "$DEST/edge/rich.html"
echo "Edge: $(ls "$DEST/edge"/*.pdf | wc -l | tr -d ' ') 个 PDF"

# --- typst：H1–H6 六级标题（缺省编译即 tagged + 书签双全）。
mkdir -p "$DEST/typst"
cat > "$DEST/typst/doc.typ" <<'TYPST'
= Level One Heading
Intro paragraph text for the first section.

== Level Two Heading
Body content here.

=== Level Three Heading
More body content.

==== Level Four Heading
Deeper content.

===== Level Five Heading
Fifth level content.

====== Level Six Heading
Deepest level content.
TYPST
"$TYPST" compile "$DEST/typst/doc.typ" "$DEST/typst/doc.pdf"
echo "typst: $(ls "$DEST/typst"/*.pdf | wc -l | tr -d ' ') 个 PDF"
echo "完成：生成器输出在 $DEST（含时间戳不复现校验，源锚定见脚本头注）"
