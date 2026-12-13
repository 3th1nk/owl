# ATTRIBUTION — 随库分发数据文件登记

owl（Apache-2.0）随库分发的每一个数据文件：来源、许可与 SHA-256。
代码移植项的来源与许可登记见 [NOTICE](NOTICE)；Go 模块依赖见 go.mod
（许可均须在本库依赖白名单内）。
本文件按 design.md 第十一章由登记数据手工维护；重新生成 SHA-256：

    shasum -a 256 internal/pdf/font/cmaps.bin ocr/weights/* testdata/pdf/* testdata/docx/* \
      testdata/pptx/* testdata/xlsx/* testdata/markdown/* testdata/csv/* \
      testdata/txt/* testdata/html/*/*.html testdata/html/*/*.json

## 运行时数据

| 文件 | 来源与派生 | 许可 | SHA-256 |
|---|---|---|---|
| `internal/pdf/font/cmaps.bin` | adobe-type-tools/cmap-resources（GBK-EUC-H、90ms-RKSJ-H、UniGB/UniJIS-UCS2-H 等）经 `tools/gen-cmaps.py` 派生为内嵌 code→CID / CID→Unicode 表（NOTICE 第 6 项） | BSD-3-Clause；内嵌 Adobe 版权声明 | `4cc96c63497eb5777dc6dc32d398d4b478d7388e64e3ebbd9f6223900257f6ba` |
| `ocr/weights/det.onnx` | PaddleOCR 官方 PP-OCRv6 文本检测 small 权重（Apache-2.0），经 RapidAI/RapidOCR v3.10.0 导出的 ONNX 版本（ModelScope 分发，SHA-256 与其 `default_models.yaml` 清单一致）（NOTICE 第 11 项） | Apache-2.0 | `090f04abcd9d9a7498bc4ebf677e4cb9bdce1fe4197ddb7e529f1ef44e1ff94f` |
| `ocr/weights/rec.onnx` | PaddleOCR 官方 PP-OCRv6 文本识别 small 权重（Apache-2.0），来源同上 | Apache-2.0 | `6f327246b50388f3c176ae304bd95767ea6dc0c9ae92153ef8cbe210b3c14884` |
| `ocr/weights/cls.onnx` | PaddleOCR 官方 ch_PP-LCNet_x1_0 文本行方向分类权重（Apache-2.0），来源同上 | Apache-2.0 | `7d3c02ef6c7da8ae08b4347cc7695b2081aae68c325d64375724ecf39c99e743` |
| `ocr/weights/dict.txt` | PP-OCRv6 识别字典（PaddleOCR 官方 `ppocrv6_dict.txt`，RapidOCR paddle 目录分发） | Apache-2.0 | `b5f2bfe2bdd9448429e3e82b51c789775d9b42f2403d082b00662eb77e401c5d` |
| `ocr/weights/table.onnx` | PaddleOCR 官方 SLANet-plus 表格结构识别权重（Apache-2.0），ModelScope RapidAI/RapidTable v2.0.0 分发的 ONNX 版本（SHA-256 与其 `default_models.yaml` 清单一致）；结构 token 词表（48 项）在模型 metadata 的 character 键内随模型分发，运行时读取 | Apache-2.0 | `d57a942af6a2f57d6a4a0372573c696a2379bf5857c45e2ac69993f3b334514b` |
| `internal/pdf/font/base14_widths.go` | Adobe Core 14 AFM 字符宽度（官方 AFM 文件）经 pdfminer.six `fontmetrics.py` 转换、`tools/gen-base14.py` 派生为 rune→width 内置表（NOTICE 第 13 项；AFM 随附许可原文保留于生成文件头） | AFM 数据为 Adobe 版权声明条款（原文见生成文件头）；pdfminer.six 为 MIT | `c7735c92006c8e57fccaad8055866e5759d7c3a92d8c968d113046f1de0196d4` |
| `internal/pdf/font/base14_symbol.go` | Symbol/ZapfDingbats 编码表与码位直查宽度表：pdf.js `encodings.js`（SymbolSetEncoding/ZapfDingbatsEncoding）+ pdf.js `glyphlist.js`（AGL 与 Dingbats 专属名 aNN→U+27xx）+ Adobe AFM 宽度（pdfminer.six 转换），`tools/gen-symbol.py` 派生（NOTICE 第 13 项） | pdf.js 为 Apache-2.0；AFM 数据为 Adobe 版权声明条款；pdfminer.six 为 MIT | `f4a14e335f636d88f7ff97160c402069b2584907707baafcad6510ecc0c53a30` |

## 品牌资产（docs/assets/）

| 文件 | 来源 | 许可 | SHA-256 |
|---|---|---|---|
| `lockup-horizontal.svg` | 本项目原创矢量设计（品牌标识 v1.0，owl 字标，非 Gopher 衍生） | 项目自有 | `1744263e679997970bbbb08a2c015f3ab614ea5733b055ef16a22a5c138512a0` |
| `lockup-vertical.svg` | 同上 | 项目自有 | `cbd87bdc6b3bc21d93a743eb1d59e4d293476e230ae34908538ef66eb643d2a7` |
| `lockup-horizontal.png` | 同上（由改版后 SVG 经 rsvg-convert 重渲 1320×392，README 头图） | 项目自有 | `b49c3247f5066fbe16aaa2521439b22723a684de1da6a8bb52072e07355f117c` |
| `mark-color.svg` | 同上 | 项目自有 | `8adc8d490f17ff4f371f8245d2b5f9ca92c0f8f568d0c3ffe872ad3dde75d9f3` |
| `mark-mono.svg` | 同上 | 项目自有 | `b643818d6dc4d094155217da229476b3985ccdac99f68d47114be5a46a51938f` |
| `mark-reverse.svg` | 同上 | 项目自有 | `9d9e8823f77b515229ff10ef3ce8b09860edc85b7e39e84b5770c87642572fe9` |
| `mark-512.png` | 同上（512 px 透明栅格导出） | 项目自有 | `a080e2e7a8b70e3c69adc79fb8fc871416be7facf67ccd8e863d89193a4efcc4` |

使用规范见 [docs/assets/README.md](docs/assets/README.md)。

## 测试样本（testdata/）

### PDF（testdata/pdf/）

| 文件 | 来源 | 许可 | SHA-256 |
|---|---|---|---|
| `pdf-rc4.pdf` | 本项目以 pypdf（MIT）生成：RC4-128 加密回归样本 | 项目自有 | `e4b9250dd311feba35ff7e9126570b77d6242bb6007b8d3b6807d2ac850da620` |
| `pdf-aes.pdf` | 本项目以 pypdf（MIT）生成：AES-128 加密回归样本 | 项目自有 | `8d1f81db05dab0d7abf195bad5995f2aedf57de0949b2e6266c90e051e5bf90a` |
| `pdf-crypt-filters.pdf` | pdf.js test/pdfs `crypt_filters.pdf`（/Crypt 滤镜与命名 crypt filter 组合） | Apache-2.0 | `19e6370432a3f4edb77900afb3e8d8d6a71344fe0912854781c391a506668d0a` |
| `pdf-shortkey-rc4-1.pdf` | pdf.js test/pdfs `issue19484_1.pdf`（R=4/V=4，40 位短密钥 RC4） | Apache-2.0 | `0f020604762fe289eaed602bfb5f4e3d921fb04ffc0fd61ec5423933a03f1948` |
| `pdf-shortkey-rc4-2.pdf` | pdf.js test/pdfs `issue19484_2.pdf`（同上，48 位变体） | Apache-2.0 | `247215f0ca711ec552289c3076cc7ee38f117c3e0d9c83bfc136ff99f2627216` |
| `pdfjs-issue10175-base14.pdf` | pdf.js test/pdfs `issue10175.pdf`（非嵌入 base14 标题 + 嵌入 Type1C charset 违例正文；base14 宽度兜底回归样本） | Apache-2.0 | `c9855ae258cde8aa5091026c445ba0b5bf0ac2a5f78c11383eadbb4cf59a8693` |

### OOXML（testdata/docx、pptx、xlsx/）

| 文件 | 来源 | 许可 | SHA-256 |
|---|---|---|---|
| `docx/poi-55733.docx` | Apache POI test-data | Apache-2.0 | `b5c30080ffe667ef27414302ffd3ccd01ef1c85d4a5a459761b9c82c3421a4e0` |
| `docx/poi-60341.docx` | Apache POI test-data | Apache-2.0 | `56147fba379742c9b73e98787ff171c7ed37b038e623ed26749dab6b90a009ab` |
| `docx/poi-table.docx` | Apache POI test-data（Bug66263 SDT 行） | Apache-2.0 | `2d3aedaf149375071e54c10a898c1900b343fb22a7b2db9261a32b1452ed7737` |
| `pptx/poi-49386-null-dates.pptx` | Apache POI test-data | Apache-2.0 | `64ef06e6d3869a8eea90ea28ddf35f20ff59578d09d04611343f32aa56ac196e` |
| `pptx/poi-picture-transparency.pptx` | Apache POI test-data | Apache-2.0 | `0ce76411a6e2fe3a5b8acf42722b973131a91b93cb5c3118a5a9c481b063e386` |
| `xlsx/poi-59021.xlsx` | Apache POI test-data | Apache-2.0 | `997e89569a755137fe27ada119ab2850ed88b7ec1d2592e613567c3ad562de46` |
| `xlsx/poi-jdbc.xlsx` | Apache POI test-data | Apache-2.0 | `dc5ab675789c7a8e4381f6f805879c9d56f4ec184ca38dd5fbd4b1125e388ebb` |

### HTML（testdata/html/）

| 文件 | 来源 | 许可 | SHA-256 |
|---|---|---|---|
| `005-unescape-html-entities/source.html` | mozilla/readability test-pages | Apache-2.0 | `9f7844f28df16128ac734a31ce2c141955e23d79c137097916850fe833a60be2` |
| `005-unescape-html-entities/expected-metadata.json` | mozilla/readability test-pages | Apache-2.0 | `39bc8d0679f5c6139905e5c1a92722869dde8b68a0f615501351439e1846c51e` |
| `style-tags-removal/source.html` | mozilla/readability test-pages | Apache-2.0 | `80ef5d20f8c9e2bf71562eb1b61ddcd27895869dceca7d4d73202b8f0058a5fb` |
| `style-tags-removal/expected-metadata.json` | mozilla/readability test-pages | Apache-2.0 | `f1e3aab8eb50c9208a52fa2564b68b916a50014dc870b785d1d111509efdd333` |
| `title-en-dash/source.html` | mozilla/readability test-pages | Apache-2.0 | `99cf60410a74f8cdc1cb3288640514a8dbab37532c3e253c18a6b9f95cbfccfe` |
| `title-en-dash/expected-metadata.json` | mozilla/readability test-pages | Apache-2.0 | `ad9a90254fdc506202d411c16e1ef57c0e17eca7214113fbf20a51db1de08370` |

### Markdown / CSV / TXT

| 文件 | 来源 | 许可 | SHA-256 |
|---|---|---|---|
| `markdown/commonmark-spec.txt` | commonmark/commonmark-spec 的 spec.txt（652 示例权威文本） | CC-BY-SA 4.0 | `695b4b2137292a32ab2bf1f009fc0ff2097687c7a8ce0b1b2ffebbd87caaccad` |
| `csv/rfc4180-sample.csv` | 本项目手工构造（RFC 4180 引号语义） | 项目自有 | `d005b579756d729588f0168b0442bdc5362a1635313a4c398bdd3959d11461b7` |
| `txt/sample-zh.txt` | 本项目手工构造（中文段落） | 项目自有 | `a066d618acfed742c0b566a2baff22e508c46898771fd0cf6224fdb9d3738f95` |

## 不随库分发的数据

全量对拍语料不入库（本地临时目录，拉取脚本与 SHA-256 清单随
`tools/`）：pdf.js 全量 1127 PDF（tools/fetch-pdf-corpus.sh）、
Apache POI test-data 582 件（tools/fetch-ooxml-corpus.sh）、
mozilla/readability 130 页（tools/fetch-readability-pages.sh）、
OmniDocBench 数据集（tools/fetch-omnidocbench.sh，需 OpenDataLab
账号）。许可同上表对应来源。
