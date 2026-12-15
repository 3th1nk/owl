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

## 表格 TEDS 评测（GT 定位裁剪，2026-12-14）

SLANet 表格结构识别的单变量量化：不做版面定位，直接用 GT 的表格
poly 裁剪页图像后走 owl 全管线（OCR 行 + RecognizeTable），与 GT 的
表格 html 算 TEDS。页面图像为 OmniDocBench 单页 PDF 内嵌的整页图像
（pdfimages 提取，保原始分辨率）。

```sh
# 1. 清单（ignore=false 的表格标注，665 表 / 458 页）
python3 table_eval_prepare.py <OmniDocBench.json> <pdfs 目录> /tmp/odb/table-eval-list.json
# 2. 页图像（pdfimages 26.10 无 -singlefile，输出 <base>-000.png 后改名）
while read -r f; do b=$(basename "$f" .pdf)
  pdfimages -png "$f" "/tmp/odb/table-pages/$b"
  mv "/tmp/odb/table-pages/$b-000.png" "/tmp/odb/table-pages/$b.png"; done < table-pdfs.txt
# 3. 预测（GOEXPERIMENT=simd 构建；并行 workers=CPU/2）
go build -o /tmp/owl-table ./cmd/owl-table
/tmp/owl-table -list /tmp/odb/table-eval-list.json -pages /tmp/odb/table-pages -out /tmp/odb/table-pred.json
# 4. TEDS（依赖 /tmp/odb/OmniDocBench/src 的 table_metric，apted+lxml）
python3 table_eval_teds.py /tmp/odb/table-eval-list.json /tmp/odb/table-pred.json
```

口径说明：GT poly 在页面标注系（page_info.width/height，非 pt），换算
比例 = 页图像尺寸 / 标注尺寸；一页多表各评各的（同页表格互不干扰）；
TEDS 直接调用评测器的 table_metric.TEDS（与 omnidocbench-eval 同源）。

## content_list / HTML 口径进官方评测（2026-12-16）

官方评测器只吃每页 `.md`（end2end_dataset 的
`_resolve_prediction_path` 仅 .md/.mmd，上游 main 已核实）。两导出
格式的进评测路径 = 全量预测（`-ocr -layout-model-dir`，与 md 口径同
管线）→ 转每页 md → omnidocbench-eval：

```sh
# 1. 预测（每页 <GT image_path 基名>.json / .html，断点续跑式跳过已有）
owl-cli -ocr -layout-model-dir <模型目录> -format content_list <页.pdf> > pred-cl/<基名>.json
owl-cli -ocr -layout-model-dir <模型目录> -format html        <页.pdf> > pred-html/<基名>.html
# 2. 转每页 md（cl_to_md.py 仅标准库；html_to_md.py 依赖 bs4，评测 venv 自带）
python3 cl_to_md.py  pred-cl   pred-cl-md
python3 html_to_md.py pred-html pred-html-md
# 3. 评测（config 的 prediction.data_path 指向转换后目录；空载跑）
omnidocbench-eval --config config-cl.yaml
```

转换语义：cl_to_md.py 按 MinerU content_list v1 渲染规则（text_level
→ #、table = caption+table_body+footnote、equation → $$..$$、list 项
前缀、code 围栏）；html_to_md.py 对 owl 有限标签集（h1-h6/p/ul/ol/
pre>code/table/img）机械转写，`<table>` 原样保留供评测器 html_table
路径直通消费。两转换器产出与 owl 自身 md 导出逐行 diff 仅空行差异。

口径结论与逐表归因见 docs/benchmarks.md「2026-12-16」节：两导出格式
全轴优于 md 口径（表 TEDS 0.695→0.733、表 Edit 0.599→0.174），md
口径表格被管道表渲染压低（官方口径改进候选：md 导出表格 HTML-in-md）。
