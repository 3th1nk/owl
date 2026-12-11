# 对拍基线记录

按 design.md 第十章：每次发布记录各层基线分数。本文件记录 PDF 文本层
对 poppler（pdftotext 26.03.0）的首版基线。

## 2026-12-11 · S0-a 首版基线

- **语料**：pdf.js `test/pdfs` 22 个文本型样本（名单见 `tools/fetch-corpus.sh`，
  拉取自仓库 master 当日版本）
- **命令**：`go run ./cmd/owlcmp /tmp/pdf-corpus/`
- **指标**：trigram 覆盖率 = 参照（poppler）侧字符三元组在 owl 侧
  归一化文本中出现的比例（O(n) 近似；编辑距离精确对拍为后续批次）
- **结果**：均值 48.0%（22 样本）

| 样本 | owl 字符 | poppler 字符 | 覆盖 |
|---|---|---|---|
| Embedded_font.pdf | 1 | 1 | 100.0% |
| ShowText-ShadingPattern.pdf | 165 | 157 | 98.7% |
| annotation-freetext.pdf | 8 | 25 | 52.2% |
| annotation-link-text-popup.pdf | 23 | 21 | 78.9% |
| annotation-text-widget.pdf | 159 | 793 | 23.8% |
| annotation-text-without-popup.pdf | 30 | 0 | — |
| arial_unicode_ab_cidfont.pdf | 4 | 4 | 0.0% |
| arial_unicode_en_cidfont.pdf | 47 | 45 | 0.0% |
| bug1020226.pdf | 解析错误（深度损坏样本，容错路径） | | |
| bug1947248_text.pdf | 18 | 18 | 100.0% |
| chrome-text-selection-markedContent.pdf | 4513 | 4442 | 95.6% |
| cidfont_cmap_overflow.pdf | 12 | 12 | 100.0% |
| complex_ttf_font.pdf | 662 | 521 | 0.0% |
| font_ascent_descent.pdf | 297 | 104 | 0.0% |
| freetext_no_appearance.pdf | 0 | 13 | 0.0% |
| freetexts.pdf | 0 | 159 | 0.0% |
| gradientfill.pdf | 0 | 0 | — |
| issue1002.pdf | 496 | 499 | 96.6% |
| issue10084_reduced.pdf | 7 | 7 | 100.0% |
| issue10175.pdf | 1197 | 1173 | 7.3% |
| issue10301.pdf | 17 | 19 | 35.3% |
| issue10402.pdf | 5 | 5 | 100.0% |
| issue1045.pdf | 13 | 11 | 66.7% |

## 短板归类（下一批修复目标）

1. **注释层文本**（annotation 系列、freetexts）：FreeText 等注释的
   文本位于 /Annots 注释对象，不在页面内容流——owl 尚未提取注释。
2. **嵌入字体解码**（complex_ttf_font、font_ascent_descent、
   arial_unicode）：嵌入 TTF/ CID 字体无 ToUnicode 或解码错乱，
   需要字体 cmap 解析兜底。
3. **解码错乱**（issue10175 覆盖 7.3% 但字符数接近）：待排查字体
   类型与编码路径。
4. 已修复：xref stream 的 /Predictor 12（PNG Up）解码缺失——本批
   补齐 PNG/TIFF 预测器后，annotation 系列 7 个样本的"缺少文档
   目录"错误清零。
