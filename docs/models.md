# 外部模型与资源溯源

owl 是纯 Go 库，但若干**可选能力**依赖不随库分发的模型权重；本文件是这些
外部资源的权威清单（来源、版本、SHA-256、约定文件名、加载方式），供部署
文档与复现引用。

- 随库分发（内嵌）的权重与数据：见 [ATTRIBUTION.md](../ATTRIBUTION.md) 与
  [NOTICE](../NOTICE)
- Go 模块依赖：一律以 `go.mod` 为准（本文件不罗列）
- 数据记录日期：2026-12-17（SHA-256 为当日本地计算值）

## 一、外部模型（不内嵌，按需提供）

`ocr` 子包内嵌一套小的 PP-OCRv6 权重，零配置可用；其余能力为 opt-in：
权重从上游下载后放到本地目录，按**约定文件名**经选项/CLI 旗加载。

### 1. 版面检测 — PP-DocLayoutV2

| 项 | 值 |
|---|---|
| 约定文件名 | `layout.onnx`（上游原名 `inference.onnx`） |
| 大小 | 213,963,712 B（204 MiB） |
| SHA-256 | `cd540dc296ff3115fe78efa65b68501e6a8dc74b198acc9834a725ffaa095aac` |
| 上游 | `PaddlePaddle/PP-DocLayoutV2_onnx` @ `7d44592493df02e28110d99de8ca4b1fbc7309bd` 的 `inference.onnx` |
| 同源分发 | 亦为 MinerU ONNX 模型包 `opendatalab/MinerU-4_models_onnx` 的 `Layout/PP-DocLayoutV2/inference.onnx`（SHA-256 一致） |
| 许可 | Apache-2.0 |
| 加载 | `ocr.WithLayoutModelDir(dir)`（+ `owl.WithLayout(engine)`）；CLI `-layout-model-dir` |

### 2. 公式识别 — PP-FormulaNet_plus-M

| 项 | 值 |
|---|---|
| 约定文件名 | `formula.onnx` + `tokenizer.json`（同目录） |
| `formula.onnx` | 591,263,297 B；SHA-256 `20a32595c2b30282dcd069e6295e9fad96115697beb66acb9b681b814006d193`；上游原名 `PP-FormulaNet_plus-M.onnx` |
| `tokenizer.json` | 914,219 B；SHA-256 `dc324c3ee0fdc0c2b619627ec76c9fc830a519d5b366d991c6ffda79c9d5b326`；**派生文件**：由 `PP-FormulaNet_plus-M_inference.yml` 经 `tools/gen-formula-tokenizer.py` 生成（只导出 `PostProcess.character_dict.fast_tokenizer_file` 的 BPE 词表） |
| 上游（ONNX） | `opendatalab/MinerU-4_models_onnx`（HF）`MFR/pp_formulanet_plus_m/PP-FormulaNet_plus-M.onnx`；转换自 `opendatalab/MinerU-4_models_torch` @ `2b3afb86f4d23fa623f6b2f4b2279ed4ef93a89d` 的 `MFR/pp_formulanet_plus_m/PP-FormulaNet_plus-M.pth`（SHA-256 `bd9d40fd9c7759805e93cb54f14f5e91448a80b14aadc2bfb25c4c948b2974e8`），转换脚本 `scripts/export_formula_onnx.py` |
| 上游（inference.yml） | `jinzhenj/PP-FormulaNet_plus-M_onnx` @ `9eb491f62e52f45571fbf88f4d0335e4eb36f9b9` 的 `inference.yml`（2,244,564 B；SHA-256 `87b5f3d7f2b2fe553627d77b37f496608ca150ebd0ef62d362591edca47b5538`）；RapidAI/RapidDoc v1.0.0（ModelScope）与 MinerU ONNX 仓库内的同名文件亦可（SHA 同） |
| 许可 | 权重上游为 PaddleOCR 系 PP-FormulaNet（Apache-2.0，见 design.md 3.2）；ONNX 转换件随 MinerU 模型仓库分发（该仓库许可说明见 design.md 3.2 许可变迁注记） |
| 加载 | `ocr.WithFormulaModelDir(dir)`（+ `owl.WithFormula`）；CLI `-formula-model-dir`（须配 `-layout-model-dir`） |

### 3. 多语言 OCR 识别 — PP-OCRv5 rec（13 个）

内嵌识别字典不含谚文/西里尔/阿拉伯/泰文/天城文等（内嵌字典实测：汉字 15565 /
假名 180 / 拉丁扩展A 128 / ASCII 94 / 希腊 76，其余为 0）。换用 PaddleOCR
PP-OCRv5 多语种识别模型即可覆盖（实测韩/西里尔/阿拉伯/泰 4 语种样本逐字精确，
见 benchmarks.md「2026-12-17 · 多语言 OCR 批」节）。

| 项 | 值 |
|---|---|
| 来源 | ModelScope 仓库 `RapidAI/RapidOCR`，目录 `onnx/PP-OCRv5/rec/`（master，2026-12-17 拉取；LatestCommitter ShortId `7d078161`） |
| URL 模板 | `https://www.modelscope.cn/models/RapidAI/RapidOCR/resolve/master/onnx/PP-OCRv5/rec/<文件名>` |
| 约定文件名 | 每语种一个目录，文件改名 `rec.onnx` |
| 加载 | `ocr.WithRecModelDir(dir)` / CLI `-ocr-rec-model-dir`（只换识别模型；det/cls 沿用内嵌；字符表取模型内嵌 `character` 元数据，无需另配 dict.txt） |
| 许可 | Apache-2.0（PaddleOCR / RapidOCR） |

13 个文件全集（大小与 SHA-256 为下载时本地实测）：

| 语种 | 文件 | 大小 (B) | SHA-256 |
|---|---|---:|---|
| 中文 mobile | `ch_PP-OCRv5_rec_mobile.onnx` | 16,631,306 | `5825fc7ebf84ae7a412be049820b4d86d77620f204a041697b0494669b1742c5` |
| 中文 server | `ch_PP-OCRv5_rec_server.onnx` | 84,577,022 | `e09385400eaaaef34ceff54aeb7c4f0f1fe014c27fa8b9905d4709b65746562a` |
| 英文 | `en_PP-OCRv5_rec_mobile.onnx` | 7,872,351 | `c3461add59bb4323ecba96a492ab75e06dda42467c9e3d0c18db5d1d21924be8` |
| 拉丁语系 | `latin_PP-OCRv5_rec_mobile.onnx` | 7,904,513 | `b20bd37c168a570f583afbc8cd7925603890efbcdc000a59e22c269d160b5f5a` |
| 西里尔 | `cyrillic_PP-OCRv5_rec_mobile.onnx` | 8,074,092 | `90f761b4bfcce0c8c561c0cb5c887b0971d3ec01c32164bdf7374a35b0982711` |
| 阿拉伯 | `arabic_PP-OCRv5_rec_mobile.onnx` | 8,023,828 | `c1192e632d0baa9146ae5b756a0e635e3dc63c1733737ebfd1629e87144e9295` |
| 泰 | `th_PP-OCRv5_rec_mobile.onnx` | 7,915,294 | `de541dd83161c241ff426f7ecfd602a0ba77d686cf3ab9a6c255ea82fd08006e` |
| 韩 | `korean_PP-OCRv5_rec_mobile.onnx` | 13,488,748 | `cd6e2ea50f6943ca7271eb8c56a877a5a90720b7047fe9c41a2e541a25773c9b` |
| 希腊 | `el_PP-OCRv5_rec_mobile.onnx` | 7,832,350 | `b4368bccd557123c702b7549fee6cd1e94b581337d1c9b65310f109131542b7f` |
| 东斯拉夫 | `eslav_PP-OCRv5_rec_mobile.onnx` | 7,911,802 | `08705d6721849b1347d26187f15a5e362c431963a2a62bfff4feac578c489aab` |
| 天城文 | `devanagari_PP-OCRv5_rec_mobile.onnx` | 7,940,361 | `d6f0a906580e3fa6b324a318718f1f31f268b6ea8ef985f91c2012a37f52c91e` |
| 泰米尔 | `ta_PP-OCRv5_rec_mobile.onnx` | 7,909,926 | `a42448808b7dea87597336f12438935f40353f1949e8360acd9e06b4da21bfe1` |
| 泰卢固 | `te_PP-OCRv5_rec_mobile.onnx` | 7,923,102 | `a3690451b50028a09a3316a1274f7c05728151ea3f8fd392696397a7fefcbd92` |

### 4. PP-OCRv6 其它档位（`WithModelDir`）

内嵌的是 small 三件套（det/rec/cls）+ dict。换档用 `ocr.WithModelDir(dir)`
（整目录覆盖，约定文件名 `det.onnx` / `rec.onnx` / `cls.onnx` / `dict.txt`，
四者须同档配套）。上游同为 ModelScope `RapidAI/RapidOCR`，版本已在基准
脚本中钉死 `resolve/v3.10.0/onnx`：

- `PP-OCRv6/det/`：tiny / small / medium
- `PP-OCRv6/rec/`：tiny / small / medium
- `PP-OCRv5/cls/`：`ch_PP-LCNet_x0_25_textline_ori_cls_mobile.onnx` / `ch_PP-LCNet_x1_0_textline_ori_cls_server.onnx`
- 字典：`paddle/PP-OCRv6/rec/PP-OCRv6_rec_small/ppocrv6_dict.txt`

现成拉取脚本（基准用，直接下载到当前机器）：`tools/ocr-bench/fetch_models.sh`
（拉 det/rec 的 small 与 medium、cls 与 dict）。外部模型 SHA-256 与上游清单
（RapidOCR 的 `default_models.yaml`）核对一致的口径见 NOTICE 第 11 项。

## 二、评测语料（不随库分发）

| 语料 | 拉取 | 完整性校验 | 基点 |
|---|---|---|---|
| pdf.js test/pdfs（1127 PDF） | `tools/fetch-pdf-corpus.sh` | `tools/pdfjs-corpus.sha256` | `mozilla/pdf.js@361b4734` |
| Apache POI test-data（582 件） | `tools/fetch-ooxml-corpus.sh`（`--verify`） | `tools/ooxml-corpus.sha256` | `apache/poi test-data@trunk` |
| mozilla/readability test-pages（130 页） | `tools/fetch-readability-pages.sh`（`--verify`） | `tools/readability-pages.sha256` | `mozilla/readability@test-pages@main`（2026-12-11） |
| olmOCR-Bench（1403 PDF + 7 jsonl） | `tools/fetch-olmocr-bench.sh`（`--verify`） | `tools/olmocr-bench.sha256` | HF `allenai/olmOCR-bench`（ModelScope 镜像） |
| OmniDocBench v1.6（1651 页 + 标注） | `tools/fetch-omnidocbench.sh`（需 OpenDataLab 凭据） | 无本地 SHA 清单 | v1.6 |
| arXiv 标题语料（取样器，150 篇） | `tools/fetch_arxiv.py` | 脚本输出 `<目录>.sha256`（不入库） | 取样，非固定清单 |
| Tagged PDF 语料（LO/Edge/typst 三族） | `tools/fetch-tagged-corpus.sh`（本地生成） | 源文档锚 `ooxml-corpus.sha256` + 工具版本 | 生成物含时间戳，不做字节级复现 |

评测器：`omnidocbench-eval` 1.6.0（Python 包，评测 OmniDocBench）。

## 三、验证工具链（非运行时依赖）

只在开发/验收阶段用于对拍与外部校验，部署 owl 不需要：

| 工具 | 用途 | 记录版本 |
|---|---|---|
| poppler-utils（pdftotext / pdfimages） | PDF 文本对拍参照 | 26.03.0（另 26.10.0 已核实） |
| qpdf | PDF 对象考古 / 拼页 | — |
| docling / docling-parse | 轻格式与 PDF 参照 | 2.158.0 / 7.29.1 |
| MinerU | 标题层级对标 | 2.5.4 |
| onnxruntime | 模型数值对拍参照 | 见 benchmarks.md 各批节 |
| Pillow / tokenizers | 公式前处理与词表参照 | Pillow 13 / tokenizers 0.23.3 |
| EPUBCheck + JDK | EPUB 外部校验 | 5.2.1 / JDK 21（Corretto） |
| LibreOffice | DOCX/PDF 导出打开验证 | 26.8.3 |

## 四、约定

- **文件命名**：外部模型一律按各节「约定文件名」改名（`layout.onnx` /
  `formula.onnx` + `tokenizer.json` / `rec.onnx`）；选项只接受目录，不接受
  任意的文件名。
- **SHA-256 为准**：上游仓库可能有更新；下载后核对本文件的 SHA-256 再上线。
- **许可**：外部模型的许可归属上游项目；随库分发内容的许可登记在 NOTICE
  与 ATTRIBUTION。新增外部模型时，先核对权重自身的许可，再补本文件与
  对应选项文档（见 design.md 第十一章）。
