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

### Tagged PDF 结构树样本（2026-12-13）

三族生成器的 tagged PDF（结构树标题批次的回归与评测样本；生成器
输出含时间戳不做字节复现，以本清单固定入库副本；批量生成走
tools/fetch-tagged-corpus.sh，语料不入库）。断言
backend_pdf_struct_test.go 的 TestPDFStructTreeSamples。

- tagged-lo-heading123.pdf：Apache POI heading123.docx 经 LibreOffice
  26.8.3 导出（来源即 NOTICE 第 8 项的 POI test-data；书签/结构树
  双全，覆盖 Heading 1–3 与 LO 的整段 H3 标签怪癖）
- tagged-edge-h1toh6.pdf：Microsoft Edge headless 打印本仓库自写
  HTML（内容为本项目原创，工具管线无版权主张），H1–H6 全六档
- tagged-typst-h1toh6.pdf：typst 0.15.1 编译本项目自写 .typ（同上，
  原创内容），H1–H6 全六档
- tagged-form-mcr.pdf：pdf.js test/pdfs 的 structure_form_xobject_mcid
  （NOTICE 第 1 项，Apache-2.0），MCR /Stm 指向 Form XObject 的
  独立 MCID 命名空间

```
9ca841a196cb628c1118b481da85bb6d8e237e4b78bc0691e12e60e20298db89  pdf/tagged-lo-heading123.pdf
e8762d273f6df07c12e865bc6b1a8ec5f71dad595eea611c0d57544cdaf44756  pdf/tagged-edge-h1toh6.pdf
4047affb48fb88fd96b16f483cbd441fe2227baadcc84388abcb736a69dc0c41  pdf/tagged-typst-h1toh6.pdf
85f26df0cb472297e4c008f9d4224acf335c3e724a1fdf38f8f172d6f1e32131  pdf/tagged-form-mcr.pdf
```

### 合并单元格线框表格样本（2026-12-14）

来源：本项目自写 OOXML（手工 zip 构造的 gridSpan+vMerge 表格 docx，
内容为本项目原创）经 LibreOffice 26.8.3 导出（UseTaggedPDF=false，
线框路径单变量验证——tagged 版本会走结构树表格认领而非线框检测）。
断言 backend_pdf_span_table_test.go 的 TestPDFSpanTable（4×4 物理网格、
colspan 2/rowspan 2 与字形归格）。

```
4bb38f97d2d5deef7dbfdbed029e168e0d1beb1796c7fbaddf35d373b404f6e3  pdf/span-table.pdf
```

### base14 宽度兜底样本（2026-12-13）

来源：pdf.js test/pdfs 的 issue10175（NOTICE 第 1 项，Apache-2.0）。
该样本即本批次根因样本：标题用非嵌入 Helvetica-Bold（无 /Widths，
base14 宽度兜底的直接受益路径），正文用嵌入 Type1C 且 charset 违例
（声明 ISOAdobe 恒等而真实字形序是压缩子集序，文本层错位两边一致，
与宽度无关）。断言 backend_pdf_test.go 的 TestParsePDFCFFBuiltinEncoding。

```
c9855ae258cde8aa5091026c445ba0b5bf0ac2a5f78c11383eadbb4cf59a8693  pdf/pdfjs-issue10175-base14.pdf
```

### 输入侧广度样本（2026-12-17）

来源：`rtf/sample-rtf.rtf`、`odt/sample-odt.odt`、`ods/sample-ods.ods`、
`odp/sample-odp.odp`、`doc/sample-doc.doc`、`xls/sample-xls.xls` 均由
本项目自写 HTML/XLSX/PPTX（后三者源自 Apache POI test-data，NOTICE
第 8 项，Apache-2.0）经 LibreOffice 26.8.3 转换得到；`ppt/poi-49648.ppt`、
`ppt/poi-45537-footer.ppt`、`xls/poi-1900-date.xls` 直接来自 Apache POI
test-data（Apache-2.0，NOTICE 第 8 项），分别覆盖幻灯片文本、
SlideListWithText 文本回退与 1900 日期窗口；`ofd/ofdrw-helloworld.ofd`
来自 ofdrw 仓库测试资源（MIT，NOTICE 第 16 项）。断言
backend_input_breadth_test.go（另见 backend_ofd_test.go 的合成模板/行排序
用例与 backend_{rtf,mime,odf,epub}_test.go 的合成用例）。

```
7c2bdfb092b2370402ac36c2b6643f2c7b64946955beeb98fe5c4d30786bd3d3  rtf/sample-rtf.rtf
d7cc53e9bdf7a0cf8bcef54c140844e4d8b513213e913f842d74caa42a408fb6  odt/sample-odt.odt
c0bc8fe7075761e9e2526008f4bf37f5e706b003df7286f5b177772ad11f802e  ods/sample-ods.ods
1772ecb0d9742ff4c93d17c005647bf6b52648b72e2b022ad322066e43343b9b  odp/sample-odp.odp
ed9f36351c1ffa94a2900e20ab670cfc7e61c958df447930c1251cf3ddbbd44a  doc/sample-doc.doc
47b19dcb8f040ea88f92f64495e6843fe23a6ecdc1be7e2025599306bbaeeaa9  xls/sample-xls.xls
7fe0d8901353b8846e8e0543b893eea4283008bc89ae971674b8a9b480fcd15c  xls/poi-1900-date.xls
bcee8a39557549fd58a4bef87ed87280ff039134df40a885cdee433c42322baa  ppt/poi-49648.ppt
89d579ec321c5436e4ad5a0220e22cae2c0133ee10c6d8718fffe8f661eeaf0d  ppt/poi-45537-footer.ppt
a7b6f9eceb7ca4eafc73a318ac06f5476af6010d0dbcc99337912049748e141e  ofd/ofdrw-helloworld.ofd
```

### 输入侧深度第一批样本（2026-12-17）

来源：`doc/sample-doc-rich.doc` 由本项目手写 ODT（含标题/粗体与行内 span/
脚注/尾注/超链接/无序列表/图片/带表头表格/合并表格/页眉页脚，内容原创，
内嵌 1×1 PNG 亦为本项目构造）经 LibreOffice 26.8.3 转 DOC；
`doc/sample-doc-lists.doc` 由本项目自写 HTML（`<ol>`/`<ul>`）经
LibreOffice 26.8.3 转 ODT→DOC；`odt/sample-odt-rich.odt` 为上述手写 ODT
（含段落样式 P1、字符样式 T1、text:note 脚注与 Pictures/logo.png）；
`doc/sample-doc-charstyle.doc` 由本项目自写 HTML（粗体/斜体/正文三段）经
LibreOffice 26.8.3 转 ODT→DOC；`ppt/poi-basic.ppt` 与
`xls/poi-with-hyperlink.xls` 直接来自 Apache POI
test-data（Apache-2.0，NOTICE 第 8 项），分别覆盖演讲者备注
（NotesAtom.slideIdRef 绑定）与 XLS HLINK 超链接 + XF 字体样式。断言
backend_input_breadth_test.go 的 TestSampleDOCRich/TestSampleDOCLists/
TestSampleDOCCharStyle/TestSamplePPT（备注）/TestSampleXLSFontAndLink 与
backend_odf_test.go 的 TestSampleODTRich（另见同文件的合成 span 样式/隐藏表/
ODP 图片与隐藏页/MathML 与批注用例、backend_{epub,mime,rtf,ofd}_test.go 的
归档图片/SVG spine/脚注/pict/元数据/OFD 图片合成用例）。

```
aa3b4dd4a1e37b403e59adc84884fc15101645442eb1d1a562410ee07514e807  odt/sample-odt-rich.odt
1d7544c6921cde687995e80a7f8c493fe5be7cab35a1061fdfefa0fd81dbd568  doc/sample-doc-rich.doc
2be75f59e530b5ad4e457de941cdef0c4bc2aa8af59d424e9a89aac24d056505  doc/sample-doc-lists.doc
7e0476691ac94050432b7a67a42b5cc86f74c3aaa2b3c67abe5d98abea52c9de  doc/sample-doc-charstyle.doc
e8fd4c38ad72ce3735acbca0b60dd5870fb60f819c169e3947d166f4f1bcc79d  ppt/poi-basic.ppt
c85cc593fc2fdb5bb4f0e35b0f150c7f79d9772b13dac2fa3f25ec162d2cfd5a  xls/poi-with-hyperlink.xls
```

### 输入侧深度第二批样本（2026-12-17）

来源：`doc/sample-doc-image-inline.doc` 与 `doc/sample-doc-image-float.doc`
由本项目自写 HTML（段落含 20×12 PNG 图片、两层嵌套表格）经 LibreOffice
26.8.3 转 ODT（图片写入 Pictures/pic.png；float 版 draw:frame
`text:anchor-type="page"`）再转 DOC，分别覆盖 PICF/Data 流内联图片与
PlcfSpaMom/DggInfo 浮动图片；`rtf/sample-rtf-nested.rtf` 由同一 ODT 经
LibreOffice 26.8.3 转 RTF（覆盖 \itap2 嵌套表与 \pict）；样本内图片
均为本项目构造的 79 字节 PNG。`ppt/sample-ppt-table-image.ppt` 由本项目
自写 ODP（标题文本框、图片框、2×2 表格）经 LibreOffice 26.8.3 转 PPT，
覆盖形状级表格恢复（fIsTable 组）与图片（Pictures 流 + BStore）。
断言 backend_input_depth_test.go 的 TestSampleDOCImages /
TestSampleRTFNestedTable / TestParseODFChart / TestSamplePPTTableImage
（另见 internal/officeart 的 BLIP/BSE 合成单测）。

```
397a7577561fe5eac4e46f011da10435d616cd224e3fea267f603978f2b864d3  doc/sample-doc-image-inline.doc
ce177c03f5a36b8ac6c8c81b397c88e4594f0541ec730f765cc32e972fe9b6fe  doc/sample-doc-image-float.doc
6b62e7e056be1eddf8b9a183178104b5054537617686617d03baa7351e144234  rtf/sample-rtf-nested.rtf
588505626c31844765178f19e0f34934c258d0a42472c08e0ee2ed9892d123fc  ppt/sample-ppt-table-image.ppt
```

### 输入侧深度第三批样本（2026-12-17）

来源：DOC 嵌套表复用 `doc/sample-doc-image-inline.doc`（同一 ODT 的
两层嵌套表格，断言嵌套 2×2 恢复）；`xls/sample-xls-biff5.xls` 为本项目
手写最小 CFB 容器 + BIFF5 Workbook 流（BOF 0x0500、CODEPAGE 1252、
FONT/FORMAT/XF、BIFF5 BOUNDSHEET 单字节表名、LABEL/NUMBER/RK 与 EOF；
含 cp1252 "café"、数值 1234.5 与 RK 整数 42），覆盖 BIFF5 解析路径。
断言 backend_input_depth_test.go 的 TestSampleDOCNestedTable /
TestSampleXLSBIFF5 与 backend_rtf_test.go 的合成 TestParseRTFListNumbering
（listtable/listoverridetable 无 listtext 编号）。

```
5fe2466e268bd15be063549cec719cab0a388d2530c0c15c76381817a3cc5ca5  xls/sample-xls-biff5.xls
```

### 输入侧深度第四批样本（2026-12-17）

来源：`rtf/sample-rtf-math.rtf` 由本项目手写 ODT（段落 "前文 [Math 对象
x+1/2] 后文" 与独立 Math 对象 sqrt(a) 段落，内容原创）经 LibreOffice
26.8.3 转 RTF，覆盖 \mmath 组（含 \meqArr/\mrad 与 fallback pict）解析；
`ppt/sample-ppt-style-list.ppt` 由本项目手写 ODP（标题占位符、outline
列表含二级嵌套与超链接）经 LibreOffice 26.8.3 转 PPT，覆盖
StyleTextPropAtom 段落 bullet/depth、InteractiveInfo/ExternalHyperlink
超链接、下划线与嵌套列表投影；`xls/sample-xls-image.xls` 由本项目手写
ODS（两列表格 + 单元格内 PNG 图片 + table:shapes 文本框）经 LibreOffice
26.8.3 转 XLS，覆盖 MSODRAWINGGROUP BStore 图片 + MSODRAWING 形状锚点 +
OBJ 绑定（LO 导出的 XLS 保留图片而丢弃文本框，文本框/复选框由
internal/xls 合成单测覆盖）。断言 backend_input_depth_test.go 的
TestSamplePPTStyleListLinks / TestSampleXLSImage / TestParseODSCellChart，
backend_rtf_test.go 的 TestSampleRTFMath，internal/ppt 的
TestParseStyleText/TestParseMasterStyle/TestSlideElementsPlaceholderTitle/
TestStyleText9Numbering，internal/xls 的 TestParseXLSObject/
TestReadXLSTxoText/TestBindXLSObjects/TestDecodeExcelBStore。

```
0eef79e1272683e2e9791a6564585c6de2ea30e9e6dd9878334aa73dcc02d797  rtf/sample-rtf-math.rtf
f1bd5df0c8d4151d0bab5b2a1607a8136ee6a9f1a0b4b1094ea191cdd6c49469  ppt/sample-ppt-style-list.ppt
240889dea00067ac9f1baf0d0caa93be5914027142c8b4e6380308c1557818a3  xls/sample-xls-image.xls
```

### 输入侧深度第六批样本（2026-12-17）

来源：`xls/sample-xls-chart.xls` 由本项目用 openpyxl 生成 XLSX（工作表
Data：Name/Value、A/10、B/20，BarChart 引用 B1:B3 锚定 D2）经
LibreOffice 26.8.3 转 XLS，覆盖工作表内嵌 chart substream（BIFF CHART
0x0020）+ BRAI 源范围裁剪 → 图表数据表（锚点 D2 = row1/col3）；`xls/
sample-xls-comment.xls` 由 openpyxl 生成 XLSX（A1="Hello" 带批注
"这是批注"/作者 Alice，B2=5）经 LibreOffice 26.8.3 转 XLS，覆盖
NOTE + OBJ(0x19) + TXO 批注绑定。XLS 独立 chart sheet 与 MSGraph chart
datasheet、PPT 嵌入图表（ExOleObjStg 解压 + ExObjRefAtom 绑定，夹具复用
sample-xls-chart.xls 的 CFB 字节）由 internal/xls、internal/ppt 合成单测
覆盖（LO 导出 PPT 的图表 OLE 为 ODF chart package，与 DocVortex 一致不支持）。
断言 backend_input_depth_test.go 的 TestSampleXLSChartAndComment、
internal/xls 的 TestChartSourceSelection/TestParseChartSheetSynthetic/
TestExtractGraphChartTable、internal/ppt 的 TestSlideElementsChart/
TestPPTChartMap。

```
eca36ade6aded153fd90d83b35ba39f3d6eb370d3fa5cc626b6346ce3d23e4a1  xls/sample-xls-chart.xls
0ae3cda977bd806b4b9a3079882e58a902aaa24fb0741dff5cde98eb4691248c  xls/sample-xls-comment.xls
```

### P3 渲染长尾收口样本（2026-12-18）

来源：pdf.js test/pdfs 语料（Apache-2.0），各样本对应一个渲染容错
根因，断言 internal/pdf/raster/fallback_test.go：

- `pdf/pdfjs-issue11555-noembedcid.pdf`：非嵌入 Type0（90ms-RKSJ-V +
  Japan1，无 FontFile）——Droid 替代字形链路锚点。
- `pdf/pdfjs-issue12705-type3color.pdf`：Type3（iSQP 生成器，希伯来
  内容），字形流内 rg 白色覆盖调用色——Type3 颜色锁锚点。
- `pdf/pdfjs-issue15716-dingbats.pdf`：平铺图案内容流内非嵌入
  ZapfDingbats（/Differences a109-a112）——dingbats 名表锚点。
- `pdf/pdfjs-issue8234-gid0.pdf`：子集 TrueType（Symbol-only cmap）
  把空格码映射到含轮廓的 GID0——GID0 显式命中锚点。
- `pdf/pdfjs-issue6069-truncstream.pdf`：/Length 截断于字符串中间
  （无 startxref）——流长度恢复锚点（syntax 层另有单测）。

```
41f4ecbf71f0ad13f558ce11e34e41d64a0a5347e225c8e6bdae20263f83a173  pdf/pdfjs-issue11555-noembedcid.pdf
440945a5ac7e97d15a706b290b5f46bf7745f342477efe4437f0bd6e8a00cdec  pdf/pdfjs-issue12705-type3color.pdf
81d7216e1c1bafc3b728a056edcf21c9f3de76e043e218dfc81618486a8035a8  pdf/pdfjs-issue15716-dingbats.pdf
40a5a310ed3abff8c69b1c0d6a2bb4bcf66cae563b2ec7e71a3e212184f4e25e  pdf/pdfjs-issue6069-truncstream.pdf
5c0f01979272d8d690f13232b66c77ee3b27eb8d5b96807cd46f390b02b5f2e8  pdf/pdfjs-issue8234-gid0.pdf
```
