# OmniDocBench 评测夹具（预埋，待 OCR 就绪）

权威基准：[opendatalab/OmniDocBench](https://github.com/opendatalab/OmniDocBench)
（CVPR 2025，Apache-2.0；完整 1651 页在 HuggingFace/OpenDataLab，
网络不可达时用本目录的 demo 子集——GitHub 直达的 18 页标注）。

## 现状

- `OmniDocBench_demo.json`：18 页人工标注（layout_dets 块级 28 类
  + 4 个 span 级；含文本/LaTeX/HTML 表格标注与阅读顺序）。
- **输入形态为页面图像（渲染图）**——owl 当前无渲染器与 OCR，
  端到端评测需 S0-b（渲染 + PP-OCR）就绪后运行。PDF 文本路径
  的质量继续由 tools/ 下 owlcmp（poppler 对拍）量化。

## OCR 就绪后的评测流程（规划）

1. owl 渲染页面 → 输入 OCR → 产出 markdown（对齐标注的 mds 形态）
2. `python -m OmniDocBench.run` 按 config/end2end.yaml 评
   Normalized Edit Distance / TEDS / CDM
3. 与仓库内 owlcmp 的 trigram/相似度双口径互补（前者是权威
   榜单口径，后者是 poppler 参照的迭代回归口径）
