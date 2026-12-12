# testdata

回归样本按**格式分子目录**，不混放。根包测试直接以 `testdata/<格式>/...`
相对路径引用；语料类大文件（pdf.js 全集等）不入库，放本地临时目录
（位置由 tools/fetch-pdf-corpus.sh、fetch-ooxml-corpus.sh、
fetch-readability-pages.sh 的环境变量决定，缺省在 /tmp），完整性以
清单固定（tools/*.sha256，基线见 docs/benchmarks.md）。

```
testdata/
├── pdf/        # PDF 回归样本（加密、线性化、损坏等）
├── docx/       # DOCX 回归样本（Apache POI 小样本，datafile_test.go 断言）
├── xlsx/       # XLSX 回归样本（同上）
├── pptx/       # PPTX 回归样本（同上）
├── html/       # readability 移植同源基准小页（3 页 + expected-metadata）
├── markdown/   # CommonMark spec 全文（652 示例权威文本）
├── csv/ txt/   # RFC 4180 与中文段落小样本
└── onnx/       # OCR 的 ONNX 读取器合成夹具（tools/gen-onnx-fixtures.py 生成）
```

## 样本入库规则（新增权威样本时执行）

1. **许可核对**：只收许可明确允许再分发的样本（ECMA-376 附录样例、
   CommonMark spec、Apache POI test-data、项目自带 Apache/MIT 夹具
   等）；来源与许可登记进 NOTICE，每个样本记 SHA-256（design.md
   第十一章资产登记）。
2. **OOXML 全量对拍语料**不入库：Apache POI test-data 三类别
   （document/slideshow/spreadsheet），经 tools/fetch-ooxml-corpus.sh
   拉取到本地（.gitignore 已忽略），完整性按 tools/ooxml-corpus.sha256
   校验——与 pdf.js 语料同一模式。
3. **最小化**：优先小而专的样本（一个文件只覆盖一类行为），不入
   超大文件；二进制样本压缩收益低，不额外打包。
4. **命名**：`<来源或场景>-<特征>.<ext>`，如 `pdf-rc4.pdf`、
   `ecma376-styles.docx`；同一来源的系列样本共用来源前缀。
5. **测试锁定**：样本入库时同批加测试断言（至少解析成功 + 关键
   内容），防止样本只占目录不被使用。

## 候选权威来源（待各格式批次落地时逐项核对）

- PDF：pdf.js test/pdfs 精选（Apache-2.0，已在 /tmp 全量语料中）、
  pypdf 生成的加密样本（现有 pdf-rc4/pdf-aes 即此来源）。
- DOCX/XLSX/PPTX：ECMA-376 官方附录样例、OOXML 系列夹具。
- HTML：mozilla/readability 的测试页（Apache-2.0）。
- Markdown：CommonMark spec.json 452 例（MIT）。

## 入库样本清单（SHA-256，2026-12-11）

PDF 加密回归样本（testdata/pdf/）：

```
19e6370432a3f4edb77900afb3e8d8d6a71344fe0912854781c391a506668d0a  pdf/pdf-crypt-filters.pdf
0f020604762fe289eaed602bfb5f4e3d921fb04ffc0fd61ec5423933a03f1948  pdf/pdf-shortkey-rc4-1.pdf
247215f0ca711ec552289c3076cc7ee38f117c3e0d9c83bfc136ff99f2627216  pdf/pdf-shortkey-rc4-2.pdf
```

来源：pdf.js test/pdfs（crypt_filters 为 issue 手工构造样本；
shortkey-rc4 = issue19484_1/2，R=4/V=4 短密钥 RC4 + Fm0 三层同名
Form 链，Apache-2.0）。断言：backend_pdf_test.go。

来源：Apache POI test-data（NOTICE 第 8 项）。断言：datafile_test.go。

```
b5c30080ffe667ef27414302ffd3ccd01ef1c85d4a5a459761b9c82c3421a4e0  docx/poi-55733.docx
56147fba379742c9b73e98787ff171c7ed37b038e623ed26749dab6b90a009ab  docx/poi-60341.docx
2d3aedaf149375071e54c10a898c1900b343fb22a7b2db9261a32b1452ed7737  docx/poi-table.docx
64ef06e6d3869a8eea90ea28ddf35f20ff59578d09d04611343f32aa56ac196e  pptx/poi-49386-null-dates.pptx
0ce76411a6e2fe3a5b8acf42722b973131a91b93cb5c3118a5a9c481b063e386  pptx/poi-picture-transparency.pptx
997e89569a755137fe27ada119ab2850ed88b7ec1d2592e613567c3ad562de46  xlsx/poi-59021.xlsx
dc5ab675789c7a8e4381f6f805879c9d56f4ec184ca38dd5fbd4b1125e388ebb  xlsx/poi-jdbc.xlsx
```

### HTML/Markdown/CSV/TXT 入库样本（2026-12-11）

来源：mozilla/readability test-pages（NOTICE 第 9 项，Apache-2.0；
全量 130 页经 tools/fetch-readability-pages.sh 拉取不入库）与
commonmark-spec。断言：datafile_test.go 的 TestSampleHTML /
TestSampleMarkdown / TestSampleCSVAndTxt。

- html/005-unescape-html-entities（221B 实体转义）
- html/title-en-dash（1.2KB 标题形态）
- html/style-tags-removal（1.3KB style 清理）
- markdown/commonmark-spec.txt（206KB 权威规范全文）
- csv/rfc4180-sample.csv（引号内逗号不切分）
- txt/sample-zh.txt（中文段落）

### ONNX 读取器合成夹具（2026-12-12）

来源：本项目自生成（tools/gen-onnx-fixtures.py，onnx.helper 构造，无第三方
版权内容），断言 internal/ocr/onnx/decode_test.go。真实模型不入库（体积），
规模化实测走 OWL_S0B_MODELS 环境变量门控的 TestRealModels，期望值
（算子清单等）见测试内注释与 AGENTS.md 台账。

```
3c0697eb3f691bf2c91de5127887ffb8feeda359b2e01b8bd7781a7e1fb72943  onnx/conv_graph.onnx
aab5ae0ec622d6a81b7e1e4e4cddfc5959aee8e3b8fe9bcdae3af59594aca3f6  onnx/attr_graph.onnx
```
