# OmniDocBench 评测夹具（预埋，评测未跑通）

权威基准：[opendatalab/OmniDocBench](https://github.com/opendatalab/OmniDocBench)
（CVPR 2025，Apache-2.0；完整 1651 页在 HuggingFace/OpenDataLab，
网络不可达时用本目录的 demo 子集——GitHub 直达的 18 页标注）。

## 现状

- `OmniDocBench_demo.json`：18 页人工标注（layout_dets 块级 28 类
  + 4 个 span 级；含文本/LaTeX/HTML 表格标注与阅读顺序）。
- **评测器不要求被测工具输入页面图像**（2026-12-12 核实上游默认
  分支 `ae0617a6`）：`configs/end2end.yaml` 的预测输入是"每页一个
  Markdown 的文件夹"加标注 json，数字版 PDF 页不需要渲染器与 OCR
  即可评——此前"输入形态为页面图像、需 S0-b 就绪"的记录有误。
- **真正的卡点是源 PDF**：上游 GitHub 仓库不含任何 PDF 文件，demo
  子集只有 18 张页面图与 18 份示例 Markdown 预测；源 PDF 只在完整
  数据集里。HuggingFace 不可达，opendatalab.com 可达（2026-12-12
  实测），取数待办。
- PDF 文本路径的质量目前由 owlcmp 量化：poppler 参照 + docling-parse
  参照（tools/docling-ref.py，基线见 docs/benchmarks.md）。

## 取到源 PDF 后的评测流程（规划）

1. owl 解析 PDF → 每页导出一个 Markdown（文件名与页面图同名、
   扩展名换 `.md`）
2. `python -m OmniDocBench.run` 按 `configs/end2end.yaml` 评
   Normalized Edit Distance / TEDS / CDM
3. 与 owlcmp 的 trigram/反向覆盖/相似度互补（前者是权威榜单口径，
   后者是可随时复跑的回归口径）

扫描页子集仍需 S0-b（渲染 + PP-OCR）就绪后再评。
