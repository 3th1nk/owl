# OmniDocBench 评测夹具（评测器工具链已跑通；数据集已到手，评测卡点 = S0-b OCR）

权威基准：[opendatalab/OmniDocBench](https://github.com/opendatalab/OmniDocBench)
（CVPR 2025，Apache-2.0，评测器 v1.6.0）。本目录存 demo 标注子集
（18 页）与 demo 评测配置。

## 现状（2026-12-12 实测，数据集已到手后核实）

- **评测器工具链已跑通**（P0 出口判据的"评测工具链跑通"项）：
  评测器是标准 pip 包（`omnidocbench-eval` 1.6.0，Python
  ≥3.10,<3.12，纯 Python 依赖），demo 夹具端到端出分（18 页全匹配，
  text Edit 0.336 / table TEDS 81.4 / reading_order 0.224——demo
  预测样例的分数，意义是评测器本身工作正常）；又用 v1.6 全量标注
  json 的前 100 页 + owl 空预测验证了全格式管线规模化运行（空预测
  得 text Edit 1.0 / TEDS 0.0，符合预期）。
- **数据集已到手**（经 OpenDataLab 官方渠道，`openxlab` SDK +
  账号 AK/SK，取数脚本 `tools/fetch-omnidocbench.sh`）：
  `/pdfs.zip` 1.27G（1651 个单页 PDF）+ `/OmniDocBench.json`
  40.25M（v1.6 全量标注）+ `/images.zip` 1.25G。ModelScope 的
  `OpenDataLab/OmniDocBench` 镜像有 json 与页面图（匿名可下）但无
  PDF；PDF 只在 OpenDataLab。
- **关键事实更正（以数据实测为准，推翻此前两轮的推断）**：
  pdfs.zip 的 1651 页**全部无文本层**——抽样 poppler pdftotext
  24/24 为空，pdfimages 证实每页是单张全覆盖图像；pdfs.zip 即
  README 所述 images 经 `image_to_pdf.py` 转出的产物（供"只吃 PDF"
  的端到端工具用）。**OmniDocBench 是端到端（含 OCR）基准，不存在
  可跳过 OCR 的"数字版子集"**。此前记录"评测器只吃 Markdown+json
  不需 OCR"（评测器输入格式，属实）被错误延伸为"数字版 PDF 页无需
  OCR 即可评"（基准内容判断，错误）——当时未见过数据包，推断未
  经实证。**对 owl 的可评性 = S0-b（OCR）之后**；owl 现状在此基准
  上全页为空预测（实测 100 页 text Edit 1.0 / TEDS 0.0）。
- owl 文本路径的质量由 owlcmp 量化：poppler 参照 + docling-parse
  参照（tools/docling-ref.py，基线见 docs/benchmarks.md）。

## 数据集获取（tools/fetch-omnidocbench.sh）

```sh
# 需 OpenDataLab 账号：凭据写 ~/.openxlab/config.json（json 格式
# {"ak": "...", "sk": "..."}；注意不是 api.key 文件），或
# openxlab login。
sh tools/fetch-omnidocbench.sh          # 缺省落 ${ODB_DATA:-/tmp/odb/data}
```

注意：zip 内中文文件名为 **GBK 编码**（无 UTF-8 标志），macOS unzip
会 "Illegal byte sequence"——脚本用 Python zipfile 按 GBK 解名解包；
解名后 PDF 基名与标注 `image_path` 基名 **1651/1651 一一对应**。

## 评测器安装与验证

```sh
gh repo clone opendatalab/OmniDocBench /tmp/odb/OmniDocBench -- --depth 1
uv venv --python 3.12 /tmp/odb/venv
# pyproject 把 lxml 钉在 4.9.1（本机编译失败），放宽为轮子版安装：
uv pip install --python /tmp/odb/venv/bin/python --no-deps -e /tmp/odb/OmniDocBench
uv pip install --python /tmp/odb/venv/bin/python \
  apted==1.0.3 beautifulsoup4 evaluate func-timeout Levenshtein loguru \
  lxml matplotlib nltk numpy pandas Pillow pylatexenc PyYAML scipy tabulate tqdm
# demo 验证（本目录的 end2end-demo.yaml 去掉了 CDM 公式渲染指标：
# 本机无 TeX；文本/表格/阅读序不受影响）：
cd /tmp/odb/OmniDocBench
/tmp/odb/venv/bin/python pdf_validation.py --config <config.yaml>
```

结果落 `result/<save_name>_run_summary.json`（含
notebook_metric_summary）。CDM（公式渲染相似度）需要 TeX 环境。

## S0-b 就绪后的评测流程

预测文件命名规则（end2end_dataset.py 的 `_resolve_prediction_path`）：
按 GT 每页 `page_info.image_path` 基名（如 `page-<uuid>`）找
`<基名>.md`，找不到按空页计。

1. owl + OCR 解析每个单页 PDF → 每页导出 Markdown 到预测目录
   （参考生成器：owl 预测按 `<image_path 基名>.pdf` → `<基名>.md`，
   见本会话的 predict.py 模式）；
2. config：`ground_truth.data_path` 指 v1.6 json、`prediction`
   指 owl 输出目录（本目录 end2end-demo.yaml 改两行即可）；
3. `pdf_validation.py --config <config>` 出分，与 owlcmp 的
   trigram/相似度互补（权威榜单口径 vs 可复跑回归口径）。
