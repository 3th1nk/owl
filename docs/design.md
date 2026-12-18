# owl 设计方案

纯 Go 通用文档解析库

**版本**: V1.0

**创建日期**: 2026-12-11

**状态**: 草案

**模块路径**: `github.com/3th1nk/owl`

**许可证**: Apache-2.0

---

## 一、目标与边界

### 1.1 定位

一套**纯 Go、单二进制、无外部进程与服务依赖**的文档解析库：把主流文档格式解析为统一的树形结构化数据（IR，中间表示），并提供 Markdown / HTML / content_list / IR JSON 投影导出；DOCX/EPUB/PDF 写出方向已交付（2026-12-15 所有者定夺立项，2026-12-17 PDF 导出二期收口，支撑解析→编辑→导出闭环，见 AGENTS.md）。公共 API 全部放在根包，除 OCR 外的格式一律内置，业务方引入一个包即可使用；实现按格式隔离在 `internal/` 下；重依赖能力（OCR）是唯一的可选子包，按需引入。

### 1.2 "纯 Go"的口径

"纯 Go"有三种理解，本方案按下表最严格的一档定义：

| 档 | 定义 | 示例 | 本方案态度 |
|---|---|---|---|
| L3 源码级纯 Go | 实现全部为 Go 源码，`CGO_ENABLED=0`，不内嵌二进制模块 | 手解 OOXML、移植 pdfminer | **目标** |
| L2 宿主纯 Go | 宿主为纯 Go，但内嵌 wasm 字节码 | wazero + PDFium | 仅作备选（见 7.4） |
| L1 免 cgo | 经 purego/dlopen 调用原生共享库 | purego + onnxruntime | 不采用 |

模型权重（ONNX 张量数据）属于数据文件，不计为二进制代码依赖。

### 1.3 目标

- **G1 统一 IR**：所有格式输出同一结构，下游（导出、检索、分块）写一份代码通吃；格式特有信息不丢失。
- **G2 格式覆盖**：一期为 PDF（数字版 + 扫描版）、DOCX、XLSX、PPTX、HTML、Markdown、TXT、CSV；二期（2026-12-17 输入侧广度批已交付）为旧版二进制 Office（.doc/.xls/.ppt）、RTF、MHTML、TSV、EML、EPUB、ODF（ODT/ODS/ODP）、OFD 与图片。
- **G3 质量对标**：数字版 PDF 对齐 docling-parse / pymupdf4llm；扫描件 OCR 对标 PaddleOCR 官方 PP-OCRv6 管线（验收细则见第八章）；Office 对齐 docling 对应后端。
- **G4 工程属性**：输出确定性（同输入同输出）、支持 `context` 取消、资源占用有上限、可 fuzz、交叉编译无障碍。
- **G5 可评测**：在公开基准上有可复现的分数，并维护回归样本集。

### 1.4 非目标

- 不做文档的生成、编辑、签名、格式转换。
- 不做像素级保真渲染，渲染只为 OCR 服务。
- 不内置任何依赖云端 API 的能力；大模型增强仅以可选接口存在。
- 一期不追求端到端视觉大模型式 OCR 的效果。
- 不做分块与向量化（属下游能力，不进核心包）。

---

## 二、调研结论（2026-12 核实）

### 2.1 Go 生态现状

| 观察 | 实测数据 |
|---|---|
| 通用文档解析类 Go 仓库 | GitHub 按 "document parsing" 检索共 131 个，最高 58★，均为专用格式（AsyncAPI、XBRL、KDL 等） |
| 最接近本方案的现成实现 | `unitedrhino/docling`：115★ / 26 fork，MIT，2026-09 创建（详见 2.3） |
| 纯 Go PDF | `pdfcpu` 8940★（Apache-2.0，v0.16.4，偏处理而非提取）；`ledongthuc/pdf` 634★（BSD-3，基础读取）；`coregx/gxpdf` 56★（v0.x，过新） |
| 纯 Go 商业库 | `unidoc/unipdf` 3139★，商业授权，证明该路线在商业上成立 |
| 纯 Go ONNX 推理 | `gonnx`（85★，MPL-2.0）2025-03 后无更新；`onnx-go`（909★，MIT）2024-09 后无更新 |
| 纯 Go OCR | 无成熟实现。`lib-x/ppocr-v6-go`（1★）自述 pure Go，实际经 purego 调用原生 onnxruntime |
| 纯 Go 推理框架 | `gomlx` 1709★（Apache-2.0，活跃），其 `go` backend 为纯 Go 实现，带 SIMD 微内核 |
| 邻近语言的同类实现 | Rust 侧有 PdfCraft（22876★）、hayro（913★）、craft-libs（640★），详见 2.2 |

### 2.2 其他语言中的纯实现先例

Rust 侧近两年出现了一组与本项目高度同构的纯实现，许可宽松，可作为移植参照：

| 项目 | 实测数据 | 与本项目的关系 |
|---|---|---|
| PdfCraft（`storytold/pdfcraft`） | 22876★ / 8013 fork，2026-09-30 创建，alpha | 纯 Rust 从零实现的 PDF 阅读器与编辑器，对标 Acrobat；引擎分层、容错方法论与许可治理可直接借鉴 |
| hayro（`LaurenzV/hayro`） | 913★，Apache-2.0，2025-04 创建，活跃 | PdfCraft 的底层引擎家族：语法、解释、字体、CMap、JBIG2、JPEG2000、CCITT、渲染，各自独立可裁剪；自述有 1600 余个 PDF 的视觉回归集 |
| craft-libs（`storytold/craft-libs`） | 640★，260 个库 | 纯 Rust 文档格式库集合：PDF、DOCX、旧版 DOC、PPTX、旧版 PPT、XLSX、旧版 XLS、ODF、RTF、EPUB、HTML、Markdown |
| ocrs（`robertknight/ocrs`） | 1932★，Apache-2.0，活跃 | 纯 Rust OCR 引擎，不依赖 ONNX 运行时 |

前三者的许可均为 MIT OR Apache-2.0。PdfCraft 自述为 clean-room 实现，行为来自 ISO 32000 规范与黑箱观测；在 pdf.js 语料的 983 个文件上 0 崩溃，其中 963 个可正常打开并渲染。它的不足是 OCR 以 Tesseract 为主、面向拉丁文字，且不含版面与表格模型。

### 2.3 直接相关项目：unitedrhino/docling

**事实**（仓库自述与依赖清单核实）：

- 格式覆盖广：PDF、.doc/.docx、.pptx、.xls/.xlsx、CSV、EPUB、CHM、HTML、Markdown、AsciiDoc、EML、图片、DWG/DXF、GLB、纯文本。
- 输出对齐 Docling Core 1.10 JSON 协议，并附带层级/混合分块器。
- 架构为**规则引擎 + 大模型钩子**（`OCRHook` / `PDFVisualHook`），不内置任何模型；高乱码页可回退到外部 `pdftotext`。
- PDF 部分基于 `ledongthuc/pdf` + `pdfcpu`，自研 `internal/pdfenc` 做 CJK 字体乱码恢复，用递归 XY-cut 定阅读顺序、用坐标网格恢复表格。
- 代码规模：53 个源文件 883KB，45 个测试文件 574KB；其中 43 个源文件（780KB）在根包；直接依赖 16 个。
- 项目方自述的性能优势明显，但未提供公开基准上的分数（性能数据为其自测，未独立验证）。

**对本方案的启示**：

1. 纯 Go 规则引擎路线已被验证可行，且速度是真实卖点。
2. 它明确不做、也因而留白的几项，正是本方案的差异化所在：进程内纯 Go OCR、页面渲染、Tagged PDF 利用、可选版面与表格模型、权威基准上的公开分数。
3. 它把全部后端放进根包，业务方一个 import 即用，代价是 16 个直接依赖全部进入依赖图。本方案采用同样的"根包内置"形态，但直接依赖只保留 goldmark 与 Go 官方子仓，见第六章。
4. 对齐 Docling Core JSON 协议是正确的生态位选择，本方案以"自有 IR + 适配器"的方式跟进。
5. 风险信号：项目仅 3 个月、单一维护者、无公开评测数据。不宜作为本方案的依赖，但应作为重要参照与潜在协作对象。

### 2.4 空位

- Go 生态尚无主流的通用文档解析库：最大的项目 115★，对照 Python docling 的 71787★。
- 已有的尝试把识别类能力交给外部模型，自身只做规则引擎。
- 尚未被占据的位置：**进程内纯 Go OCR 与模型推理、页面渲染、高保真 PDF 引擎、可复现的质量数据**。Rust 侧的 PdfCraft 与 hayro 表明这些能力可以用纯语言实现，并提供了许可宽松的移植参照。

---

## 三、参照系、许可与样本集

### 3.1 可移植或可参照的实现

| 领域 | 参照实现 | 许可 | 用法 |
|---|---|---|---|
| PDF 引擎分层、渲染、带阅读顺序的文本提取 | hayro（913★） | Apache-2.0 | **PDF 部分的首要移植参照**；库拆分可直接映射为 `internal/pdf/` 下的包 |
| PDF 引擎分层规则、容错方法、许可治理、Tagged PDF | PdfCraft（22876★） | MIT OR Apache-2.0 | 架构与工程方法的参照；`render`、`a11y`、`ocr` 等库可移植 |
| Office 及其他格式（DOCX、旧版 DOC、PPTX、XLSX、ODF、RTF、EPUB） | craft-libs（640★） | MIT OR Apache-2.0 | Office 部分的移植参照 |
| PDF 字体编码与版面规则 | pdfminer.six（7065★） | MIT | 字体编码与版面规则的补充参照；核心包 617KB，其中 glyphlist 与 fontmetrics 两张数据表占 244KB |
| PDF 容错恢复、字体回退、CMap、Tagged PDF | pdf.js（54271★，`src/core` 130 个文件） | Apache-2.0 | 参照移植；与"无原生库环境"同构 |
| 文本位置模型、算子处理器架构 | Apache PDFBox | Apache-2.0 | 参照 `TextPosition` 的接口形态 |
| 架构骨架与 IR | docling / docling-core（71787★） | MIT | 借鉴其分层思路 |
| PDF 事实提取的职责边界 | docling-parse（358★，C++） | MIT | 定位为"按坐标提取文本、路径、位图"，本方案沿用 |
| 表格线框与对齐策略 | pdfplumber（10957★）、camelot（3865★） | MIT | 移植 lattice 与 stream 两种策略 |
| OCR 模型与前后处理 | PaddleOCR、RapidOCR | Apache-2.0 | 权重与后处理移植 |
| OOXML 覆盖度标尺 | Apache POI、python-docx、python-pptx | Apache-2.0 / MIT | 参照边角情况 |
| 格式探测 | Apache Tika | Apache-2.0 | 参照魔数表 |

Rust 到 Go 的移植要点：所有权与生命周期交给垃圾回收，trait 改为接口，迭代器链展开为循环，带数据的枚举改为带标签的结构体，`Result` 改为 error 返回值。两边都是静态类型语言，结构可以逐模块对应。

### 3.2 只借鉴思路、不搬代码

PyMuPDF / pymupdf4llm、go-fitz、DocLayout-YOLO（AGPL 系）；`smalot/pdfparser`（LGPL-3.0）；`fumiama/go-docx`（AGPL-3.0）。

MinerU（2026-12-14 核对官方材料，最新开源 v4.4.6）：许可已变迁——3.0 及以前 AGPL-3.0（3.0 起移除 AGPL 模型 DocLayout-YOLO/MFD-YOLO 与 CC-BY-NC-SA 的 LayoutReader），3.1 起改为 "MinerU Open Source License"（Apache 2.0 基础 + 附加条款：合并口径 MAU > 1 亿或月收入 > 2000 万美元须另取商业授权）；本库对其维持"只借鉴思路、不搬代码"不变。三条对标事实更正：① **输入广度**——4.x 已覆盖 PDF/图片/doc(x)/ppt(x)/xls(x)/RTF/ODF/EPUB/OFD/HTML/MHTML/CSV/TSV（Office 等经 DocVortex 以 flash 档原生解析），"owl 独占全格式输入"不成立，owl 的差异化在解析深度（Office 编号/修订/批注/合并单元格/数值格式；PDF 字体解码/加密/损坏容错）；② **现役 pipeline 模型栈**——PP-DocLayoutV2（版面+阅读顺序）+ PP-OCRv6 + PP-FormulaNet（公式）+ RapidTable/TableStructureRec（表格），均为 PaddleOCR/RapidAI 系 Apache-2.0 权重，属本库可移植对象（OCR 章口径）；③ **档位形态**——flash（原生文本层）/basic（小模型，CPU 可跑）/standard/advanced（1.2B VLM）四档；VLM 路线 CPU 推理不可行（2026-12-13 已确认），owl 不设 VLM 档，档位=能力开关×模型档（O3）×执行后端（O5）。质量基准（OmniDocBench v1.6，官方榜单 vs owl 同基准自测）：MinerU-Pipeline 3.4.0 text Edit 0.055 / 阅读序 0.153 / table TEDS 81.88 / 公式 CDM 83.07，owl 0.3235 / 0.3899 / 0.0（版面模型未接）/ 无公式能力；标题层级 owl 反超（书签真值同口径命中条目层级精确一致 97.4% vs 37.4%，MinerU 两代后端 L2+ 标题全部压平）；数字见 docs/benchmarks.md。

### 3.3 可复用的底座与候选依赖

表中 Go 库可直接依赖，hayro 一行为 Rust 库，属移植对象。

| 底座 | 许可 | 实测状态 | 用途 |
|---|---|---|---|
| hayro | Apache-2.0 | 913★，活跃 | PDF 语法、解释、字体、CMap、JBIG2、JPEG2000、CCITT、渲染的移植来源 |
| pdfcpu v0.16.4 | Apache-2.0 | 8940★，2026-10 发版 | 对象层与加密的对照实现和测试参照；v0.x 无 API 稳定承诺，不进核心依赖 |
| ledongthuc/pdf | BSD-3-Clause | 634★，活跃 | 自有引擎完成前的事实层临时实现 |
| go-text/typesetting | Unlicense OR BSD-3-Clause | 165★，活跃 | SFNT/CFF/TTC/Type1 字体解析与字形轮廓 |
| golang.org/x/image | BSD-3-Clause | Go 官方子仓 | 图像解码、CCITT、`vector` 光栅化器 |
| golang.org/x/text | BSD-3-Clause | Go 官方子仓 | CJK 旧编码（GBK、Big5、Shift_JIS、EUC-KR） |
| golang.org/x/net/html | BSD-3-Clause | Go 官方子仓 | HTML 解析 |
| gomlx（`go` backend） | Apache-2.0 | 1709★，活跃 | 纯 Go 张量计算与推理 |
| goldmark | MIT | 5131★，活跃 | Markdown 解析 |
| excelize v2 | BSD-3-Clause | 21173★，仓库已迁至 qax-os/excelize | 不计划引入：自研最小 xlsx 读取器，保持根包轻量 |

### 3.4 样本集与基准

| 数据集 | 规模 | 许可 | 用途 |
|---|---|---|---|
| OmniDocBench | 1651 个 PDF 页面，10 种文档类型、5 种版面类型、5 种语言类型 | 仓库 Apache-2.0 | 端到端质量标尺 |
| olmOCR-Bench | 单页 PDF，检查式评测（约 1400 页 / 约 8400 条检查，以官方页面为准） | Apache-2.0 | 进 CI 的页面事实检查 |
| pdf.js `test/pdfs` | 1598 个文件，其中 1126 个 PDF，744 个的文件名即标注了 bug、加密、CMap、字体、CID 等场景 | Apache-2.0 | 容错语料 |
| pdfminer.six、pdfplumber 测试资源 | 小规模 | MIT | 字体与 CMap 边角组件 |
| DocLayNet | 约 8 万页人工标注，11 类 | 非 SPDX 标准许可，使用前核对 | 版面模型阶段 |
| PubTabNet、FinTabNet | 表格图像与结构标注 | 使用前核对 | 表格结构，指标为 TEDS |

OmniDocBench 的总分公式（取自其 README）：`Overall = ((1 − 文本编辑距离) × 100 + 表格 TEDS + 公式 CDM) / 3`。

---

## 四、总体架构

### 4.1 分层

```
业务方调用
   │
L5 导出层     Markdown / PlainText / HTML / content_list JSON / IR JSON
L4 增强层     标题归一、页眉页脚判定、阅读顺序、表格修补；可选的 OCR / 版面模型 / 大模型钩子
L3 结构层     IR：节点树 + 页面事实 + 媒体引用 + 格式扩展
L2 事实层     页面尺寸、字符与词与行框、字体、矢量路径、位图放置、单元格、DOM 节点
L1 格式后端   pdf / docx / xlsx / pptx / html / markdown / text
L0 输入层     格式探测（魔数优先）、Source 抽象、资源预算
```

### 4.2 四条架构原则

1. **事实与语义分离**：PDF 引擎只回答"页面上有什么、在哪里"，不解释"这是标题还是正文"。语义由上层规则或模型装配。docling-parse 的自我定位与此一致。
2. **IR 是中心，导出是投影**：Markdown 不是 IR，它是有损输出。
3. **识别类能力全部接口化**：OCR、版面模型、大模型增强都实现根包定义的接口，核心不绑定任何具体实现。
4. **增强不破坏**：任何可选增强失败或低置信时，回退到规则结果，绝不产出更差的输出。

### 4.3 PDF 数据流

```
PDF 字节 → 对象层 → 字体层 → 内容流解释器 → 页面事实 → 结构装配 → IR
                                              │
                              扫描页：页面渲染 → OCR ┘
```

---

## 五、IR 设计

### 5.1 设计原则

1. **核心取最小公分母**：只保留所有格式都能填的字段。
2. **格式特有信息进扩展槽**：不丢弃，也不进核心。
3. **空值有语义**：指针为 nil、切片为 nil 表示"该格式不具备此能力"；非 nil 的空集合表示"具备但本页恰好为空"。
4. **对未知透明**：无法识别的结构以 `unknown` 类型原样携带，不丢数据。
5. **带版本**：IR 是公共契约，`Schema` 字段自第一天起存在。

### 5.2 核心类型

```go
package owl

// SchemaVersion 为 IR 结构版本号，发生破坏性变更时递增。
const SchemaVersion = 1

// Node 为树上的通用节点：所有类型共用一组字段，类型专属内容放扩展字段。
type Node struct {
	ID       NodeID   `json:"id"`                // 节点池下标，文档内稳定
	Type     Label    `json:"type"`              // 开放枚举：title/section_header/text/list_item/table/picture/code/formula/group…
	Layer    Layer    `json:"layer"`             // 内容层：正文/页面家具/背景/隐藏文本/备注
	Parent   NodeID   `json:"parent,omitempty"`
	Children []NodeID `json:"children,omitempty"`

	Text   string       `json:"text,omitempty"`   // 文本类节点的纯文本
	Links  []string     `json:"links,omitempty"`  // 超链接目标（按文档序去重）
	Level  int          `json:"level,omitempty"`  // 标题层级，非标题为 0
	Group  *Group       `json:"group,omitempty"`  // 容器语义：list/sheet/slide/chapter
	Table  *TableData   `json:"table,omitempty"`  // 单元格网格，含行列跨度与表头标记
	Media  *MediaRef    `json:"media,omitempty"`  // 图片或附件的引用，二进制不入 IR
	Style  *Style       `json:"style,omitempty"`  // 排版样式，字段对齐标准规范
	Prov   []Provenance `json:"prov,omitempty"`   // 溯源，按后端能力填写
	Attrs  Attrs        `json:"attrs,omitempty"`  // 格式特有补充信息，键名带命名空间前缀
}
```

```go
// Document 为解析结果：节点树 + 页面事实 + 媒体索引 + 格式扩展。
type Document struct {
	Schema int     `json:"schema"`           // 取 SchemaVersion
	Source Source  `json:"source"`          // 文件名、MIME、大小、摘要
	Format string  `json:"format"`          // 实际使用的后端标识
	Root   NodeID  `json:"root"`            // 根节点，虚拟容器
	Nodes  []*Node `json:"nodes"`           // 节点池，下标即 NodeID
	Pages  []Page  `json:"pages,omitempty"` // 仅分页格式填写
	Media  []Media `json:"media,omitempty"` // 图片与附件的元数据
	Ext    Ext     `json:"ext,omitempty"`   // 格式专属扩展，仅对应后端填写
}
```

`Ext` 内按格式分槽（`PDF`、`Workbook`、`Slides`），只有对应后端填写对应槽。

**IR 字段的标准对齐（2026-12-17 对齐批）**：`Style` 与 `Cell` 等核心结构按
OOXML（`w:rPr`/`w:pPr`/`w:tcPr`/`w:numFmt`）、ODF（`text-properties`/
`paragraph-properties`/`table-cell`）、XLSX（font/alignment/border/fill）与
RTF 的公共词汇预先定义，尚未有后端填充的字段也先占位，避免后续实现反复
变更契约：

- `Style`：`FontName`/`FontSize`（pt）/`Bold`/`Italic`/`Underline`（线型字符串，
  对齐 OOXML `w:u@w:val` 与 ODF `text-underline-style`：`single`/`double`/`dotted`/
  `dashed`/`wave`/`none`）/`Strike`/`VertAlign`（对齐 OOXML `w:vertAlign`：
  `baseline`/`superscript`/`subscript`）/`Color`、`Highlight`（`#RRGGBB`）/
  `Align`（对齐 OOXML `w:jc` 与 ODF `fo:text-align`：`left`/`center`/`right`/
  `justify`/`distribute`/`start`/`end`）。零值或空串表示未提供/未指定。
- `Cell`：几何（`Text`/`RowSpan`/`ColSpan`/`Header`）+ `Style`（字体与水平对齐）+
  `VAlign`（`top`/`middle`/`bottom`）+ `Wrap` + `Background`（`#RRGGBB`）+
  `Borders`（四边与对角线，每边 `Border{Style,Width(pt),Color}`）+ 内容语义
  （`Formula`/`Value`/`NumberFormat`/`Links`/`Comment`/`CommentAuthor`）+
  `Attrs`/`NestedTables`。
- `Node.Links` 与 `Cell.Links` 统一承载超链接目标（原各格式散落的
  `*.links`/`*.link` Attrs 已迁移）；PPT 的 `underline`/`strike`/`baseline` 迁移到
  `Style`，XLS 批注迁移到 `Cell.Comment`/`CommentAuthor`，XLSX 的公式/原始值/
  超链接迁移到 `Cell.Formula`/`Value`/`Links`。格式特有信息仍放 `Attrs`。

### 5.3 能力矩阵与空值语义

| IR 字段 | PDF | DOCX | XLSX | PPTX | HTML | Markdown | TXT/CSV |
|---|---|---|---|---|---|---|---|
| 标题层级 | 推断（规则，或 Tagged PDF） | 精确（样式） | 不适用 | 精确（占位符） | 精确（标签） | 精确 | 启发式 |
| `Prov` 页内矩形 | 有 | 无 | 无 | 有 | 无 | 无 | 无 |
| `Prov` 格式内定位 | 无 | 书签、段落序号 | sheet 名 + 单元格范围 | 幻灯片号 | DOM 路径 | 行号 | 行号 |
| `Style` | 有 | 有 | 单元格级 | 有 | 仅标签语义 | 仅标记语法 | 无 |
| `Table` | 推断 | 精确，含合并 | 单元格即数据 | 精确 | 精确，含跨度 | 无跨度 | 仅 CSV |
| `Media` | 可切图（2026-12-15 交付：WithPDFMedia + ResourceStore，JPEG 透传/位图转 PNG） | 有 | 有 | 有 | 外链 | 外链 | 无 |
| 页眉页脚层 | 推断 | 有（专用部件） | 无 | 无 | 无 | 无 | 无 |
| 备注层 | 批注 | 批注 | 批注 | 演讲者备注 | 无 | 无 | 无 |

### 5.4 关键取舍

- **扁平节点池 + 下标树，而非接口多态**：序列化简单、遍历无需类型断言、JSON 可无损往返。节点 ID 一经分配不变，删除不回收下标。
- **开放枚举**：`Label` 是字符串枚举，内置常量之外允许自定义值，下游遇到不认识的类型按 `unknown` 处理。
- **溯源是异构的**：`Provenance` 同时容纳页码、矩形、文本偏移、格式内定位符，后端按能力填写。
- **媒体外置**：IR 只存引用与元数据，二进制经 `ResourceStore` 接口写入调用方指定位置。
- **内容层而非单独的树**：页眉页脚等"页面家具"留在树上的原位，用 `Layer` 标记。这样保留几何与顺序信息，下游一行过滤即可剔除。

### 5.5 与 Docling Core JSON 的互操作

Docling Core JSON 是当前事实上的文档交换格式。本方案 IR 自有，另设 `internal/docling` 适配器做双向转换并经根包方法暴露，用 docling 官方样例与 `unitedrhino/docling` 的输出做交叉验证。好处是可复用其下游工具链，而不必跟随其 schema 的快速演进。

---

## 六、仓库与包结构

### 6.1 业界实践

Go 社区里"一个库支持多种格式"有三种成熟做法：

| 模式 | 代表 | 做法 |
|---|---|---|
| 根包内置全部格式 | viper（格式实现放 `internal/encoding/`）、excelize、`unitedrhino/docling` | 一个 import 即全支持，实现下沉到 `internal/` |
| 模块化子包、显式装配 | koanf（`parsers/`、`providers/`）、goldmark（`extension/`）、tdewolff/parse（每种格式一个子包） | 只引入所需格式，装配靠显式传参 |
| 注册加空导入 | 标准库 `database/sql`、`image` | 驱动在 `init()` 中注册 |

Go 官方的模块布局指引（go.dev/doc/modules/layout）：根包放主 API；每个可导入的包占一个目录；"尽量把包放在 `internal/` 下"；命令放 `cmd/`。Google 的 Go 风格指引另有两处相关：避免 util、common、helper、model 这类无信息量的包名；接口由使用方定义。

### 6.2 选定方案：根包内置，实现下沉，OCR 可选

本库各格式的依赖都很轻（目前为 goldmark 与 Go 官方子仓 x/net，以 go.mod 为准），因此选"根包内置全部格式"，把易用性给到业务方；唯一依赖重的 OCR 做成可选子包。按格式隔离的目标没有放弃，而是下沉到了 `internal/`：每个格式仍是独立的包、独立的测试，可以单独重构。

```
owl/
├── go.mod  go.sum  LICENSE  README.md  NOTICE
│   ── 根包：全部公共 API，默认支持除 OCR 外的全部格式 ──
├── document.go node.go label.go table.go page.go media.go provenance.go   # IR
├── parse.go detect.go option.go source.go errors.go                       # 入口
├── backend_docx.go backend_pptx.go backend_xlsx.go backend_html.go …      # 各格式后端适配，只做接线
├── walk.go export_markdown.go export_text.go serialize.go                 # 遍历与导出
│
├── internal/                 # 实现细节，对外不可见
│   ├── detect/               #   魔数与扩展名表
│   ├── ooxml/                #   zip 容器、关系、XML 公共件
│   │   └── docx/  pptx/  xlsx/
│   ├── html/  markdown/  plaintext/
│   ├── pdf/                  #   拆分方式对应 hayro，见 7.1
│   │   ├── syntax/           #     对象、xref、内容流词法
│   │   ├── interpret/        #     内容流解释器
│   │   ├── font/  cmap/      #     字体与字符映射
│   │   ├── codec/            #     ccitt、jbig2、jpx 及基本过滤器
│   │   ├── raster/           #     光栅化
│   │   └── text/             #     字符事实与阅读顺序
│   ├── layout/               #   页面事实到结构的规则装配
│   ├── ocr/                  #   OCR 实现：onnx 读取、建图器、自写核、图像与几何算子、det/cls/rec 管线（见 8.2）
│   └── docling/              #   Docling Core JSON 适配
│
├── ocr/                      # 唯一的公开子包：纯 Go OCR，重依赖，按需引入（引擎构造、选项面、Capabilities）
├── cmd/owl/                  # CLI：解析、导出、调试
├── cmd/owlbench/             # olmOCR-Bench 评测运行器（Go 判定实现，math 类型不实现）
├── tools/                    # 维护脚本（拉取语料与模型），构建时忽略
└── testdata/                 # 自建回归样本
```

### 6.3 依赖策略

| 范围 | 第三方依赖 |
|---|---|
| 根包（含全部内置格式） | goldmark，以及 Go 官方子仓 x/net/html（以 go.mod 为准） |
| `ocr` 子包 | gomlx、compute（纯 Go 后端）；仅当该包被 import 时参与编译 |

xlsx 使用自研的最小读取器而不引入 excelize，目的是不让根包带上它的整条依赖链。

### 6.4 业务方接入方式

```go
import "github.com/3th1nk/owl"

// 一个 import 即可解析全部内置格式，自动探测并分发。
doc, err := owl.Parse(ctx, owl.NewSource("手册.pdf", f))
md := owl.Markdown(doc)
```

```go
import (
	"github.com/3th1nk/owl"
	"github.com/3th1nk/owl/ocr"
)

// 需要处理扫描件时再显式接入 OCR。缺省构造加载内嵌的 PP-OCRv6 small 三件套；
// 参数经函数式选项显式配置（缺省值取 PaddleOCR 官方缺省），非法值在 New 时报错。
engine, err := ocr.New(ocr.WithRecBatchSize(16))
if err != nil {
	// 选项非法值在这里返回错误。
}
doc, err := owl.Parse(ctx, src, owl.WithOCR(engine))
```

- 一期不开放第三方格式后端的注册，保持 API 面精简，确有需求时再增加。
- 日后若某个格式需要重依赖（例如旧版 Office 的外部解析库），把它提升为与 `ocr` 同级的公开可选子包，而不是加重根包。

### 6.5 没有选"模块化子包"的原因

koanf 那种做法适合单个格式的依赖很重的情况。本库若照搬，业务方要为每种格式各写一行 import，或者再造一个聚合包。如果日后某个格式的依赖显著变重，按 6.4 的规则把它提升为可选子包即可，不需要现在就拆。

### 6.6 模块与版本

- 单模块，`ocr/` 不单独 `go.mod`。Go 1.17 起的惰性加载已保证未被 import 的包不参与编译；拆成独立模块只会增加打 tag 与 replace 的负担。
- 主模块 Go 1.27（gomlx v0.28.x 的版本下限）；`ocr/` 未被 import 时 gomlx 不进业务方的依赖图。
- `v0.x` 阶段不承诺 IR 兼容；三种真实格式（PDF、DOCX、XLSX）驱动 IR 定稿后再发布 `v1.0` 冻结。

---

## 七、PDF 引擎

### 7.1 职责边界与主要参照

PDF 引擎的输出是**页面事实**，对单页包含：页面尺寸、字符（Unicode、字形、字体、字号、矩形、方向、渲染模式）、词与行、矢量路径、位图放置、表单域、链接。

**主要参照**是 hayro 与在其之上构建的 PdfCraft。hayro 的库拆分可以直接映射为 `internal/pdf/` 下的包：

| hayro 库 | 源码规模 | 职责 | 对应本库 |
|---|---|---|---|
| hayro-syntax | 434KB | 对象、xref、内容流词法 | `internal/pdf/syntax` |
| hayro-interpret | 329KB | 内容流解释器 | `internal/pdf/interpret` |
| hayro-font | 533KB | 字体解析与度量 | `internal/pdf/font` |
| hayro-cmap | 87KB | 字符映射 | `internal/pdf/cmap` |
| hayro-jbig2 | 294KB | JBIG2 解码 | `internal/pdf/codec/jbig2` |
| hayro-jpeg2000 | 284KB | JPEG2000 解码 | `internal/pdf/codec/jpx` |
| hayro-ccitt | 29KB | 传真编码解码 | `internal/pdf/codec/ccitt` |
| hayro | 88KB | 渲染入口 | `internal/pdf/raster` |

### 7.2 子模块

| 子模块 | 职责 | 参照实现 |
|---|---|---|
| 对象层 | xref 表、增量更新、对象流、间接对象、损坏修复、加密（RC4、AES-128/256） | hayro-syntax；pdfminer（psparser、pdfparser、pdftypes、pdfdocument）；pdf.js（parser、xref、crypto） |
| 过滤器 | Flate、LZW、ASCIIHex、ASCII85、RunLength、CCITT（2026-12-15 交付，pdf.js 码表谱系）、DCT；JBIG2/JPX 随渲染器批次交付（2026-12-18，纯 Go 第三方库 gobig2 / go-jpeg2000 接入） | hayro-ccitt、hayro-jbig2、hayro-jpeg2000；x/image |
| 字体层 | 简单字体编码、复合字体与 CMap、ToUnicode、Type1/CFF/TrueType 嵌入字体、度量 | hayro-font、hayro-cmap；pdfminer（pdffont、cmapdb、encodingdb 及两张数据表）；go-text/typesetting |
| 内容流解释器 | 词法、算子表、图形状态栈、Form XObject 递归、Type3 字形程序、异常恢复 | hayro-interpret；pdfminer（pdfinterp、converter）；pdf.js（evaluator、operator_list） |
| 几何 | 字符矩形、行与词聚合、书写方向、旋转页 | hayro；pdfminer（layout，LAParams 参数体系） |
| 矢量路径 | 路径算子转线段与矩形集合，供表格与分隔线检测 | hayro；pdfplumber |
| 结构装配 | 标题判定、阅读顺序、页眉页脚、列表、线框表格与对齐表格、跨页续表 | PdfCraft（text/order、reading）；camelot；docling；unitedrhino/docling |
| Tagged PDF | 读取结构树，存在时提供真实标题层级、列表、表格语义（2026-12-13 全部交付） | PdfCraft（a11y）；PDFBox；pdf.js（struct_tree） |
| 光栅化 | 路径填充与描边、字形渲染、图像绘制、裁剪、基本透明混合（2026-12-18 交付 `internal/pdf/raster`；长尾渐变/图案/混合模式等降级） | hayro；x/image/vector |

对象层以 hayro-syntax 为参照自研移植，不依赖 pdfcpu：pdfcpu 处于 v0.x，API 无稳定承诺，且解析需要对其内部结构的深度控制。pdfcpu 保留为对照实现与测试参照。

### 7.3 扫描件与页面渲染

扫描件的 OCR 输入是页面位图，因此需要渲染能力。

| 页面类型 | 处理 |
|---|---|
| 整页单图（扫描件最常见） | 解码嵌入图像并应用变换，无需完整光栅化 |
| 图文混排 | 需要光栅化器 |
| 矢量文字页 | 一般不走 OCR |

目标是**OCR 服务级保真**：文字清晰可辨即可，不追求像素一致。透明组、图案填充、ICC 色彩管理等长尾做降级处理并记录警告。默认输出 150 至 200 DPI，可配置。

渲染器以 hayro 为移植参照。hayro 自述有 1600 余个 PDF 的视觉回归测试集，明确不支持的只有 knockout 组、CMYK 混合、3D 内容等几乎仅 Acrobat 才支持的特性，与这里的保真边界一致。PdfCraft 在 pdf.js 语料 983 个文件上 0 崩溃、963 个可正常打开并渲染，可作本库容错验收的参照线。

**落地（2026-12-18 起步批）**：`internal/pdf/raster` 实现 OCR 级页面光栅化——缺省 200 DPI（`owl.WithRenderDPI` / CLI `-render-dpi` 可配）、`/CropBox` 与 `/Rotate` 按显示方向、路径填充/描边/裁剪与基本透明（ExtGState ca/CA、SMask）、图像 XObject 与内联图像（Flate/CCITT/JBIG2/JPEG 2000、Indexed、ImageMask、软蒙版）、Form XObject 递归、注释 `/AP` 外观流、字体轮廓（嵌入 TrueType/OpenType、裸 CFF Type2、Type 1、Type 3；非嵌入 base14 用 Go 字体替代）。OCR 接入：`Analyze` 判定单张整页图像时保留原生像素快路径（OmniDocBench 1651 页全部命中，基线不变）；多图/图文混排/Form 包裹/旋转裁切页整页渲染后 OCR。pdf.js 语料 1106 个可打开文件的首页渲染 1106/1106 成功（0 失败）。同日补全批（2026-12-18）补齐渐变着色 ShadingType 1/2/3 + FunctionType 0–4、平铺/渐变图案、16 种混合模式、ExtGState `/SMask` 软蒙版、无 `/AP` 注释默认外观、文本裁剪并集、Type0 嵌入式/预定义 CMap 与 Type1/Type2 seac；同日余项批补齐网格渐变 ShadingType 4–7（`internal/pdf/raster/mesh.go`：三角网共享边与 Coons/张量面片细分渲染）、透明组 isolated/knockout 语义（页面画布透明底 + 压平白底，Form /Group 离屏图层合成）、图像与滤镜容错（RunLength 字面量长度修复、TIFF Predictor 分量步进、JPX /SMaskInData 与 DeviceN 浮点分量解码、超大 JPX 降分辨率、截断 JPEG 补 EOI）与字体容错（CIDFontType0C 误嵌 OTTO/TrueType 兜底、CID Type1 内置 Encoding 映射、损坏 CFF 回退替代字体）及页面资源合并、Luminosity 软蒙版 /BC 缺省组色彩空间初始值。语料冒烟空白 129→94，Ghostscript 对照有内容差异 70→15 页。同日长尾收口批清偿该 15 页差异：非嵌入 Type0/CID 字体内嵌 Droid Sans Fallback 替代字形（Apache-2.0，GS/MuPDF 的 CIDFSubst 回退同款；CID→Unicode 走文本路径同源语义 font.AttachPredef/CIDToRune）、非嵌入 Symbol/ZapfDingbats 用 Droid + dingbats 字形名表（名后缀与码位无算术关系，gen-symbol.py 生成）、子集 TrueType 的 cmap 显式 GID0 命中绘制（issue8234）、流 /Length 截断按 endstream 扫描恢复（qpdf/GS 一致，issue6069 同族双修复）、Type3 字形流内颜色算子忽略（poppler/GS 一致口径，issue12705）。冒烟空白 94→61，GS 对照有内容差异 **15→0 页**（余下空白页 GS 亦无内容）；全页逐页渲染验证（pdf.js 语料 1106 文件全部页面）**1985 页 0 失败**。同日公共渲染 API `owl.RenderPage(ctx, data, page, opts...)` 公开（返回位图与 pt 元数据、编码由业务层选择；根包包装层不暴露对象层；独立重新解析，选项复用 WithRenderDPI/WithPassword；定位 OCR 级保真、色彩管理近似）。

### 7.4 路线对比

| 路线 | 口径 | 优势 | 代价 | 结论 |
|---|---|---|---|---|
| A 自研移植 | L3 | 完全掌控，许可干净，构成差异化；hayro 提供了逐模块的移植参照 | 工作量最大 | **目标路线** |
| B wazero + PDFium wasm | L2 | 渲染与文本提取一步到位，Chrome 同款引擎，BSD-3 | 内嵌约 4 至 5 MB（第三方数据，未验证）；Emscripten 模块在 wazero 上的宿主适配未验证；需 C++ 工具链 | 仅当渲染验证失败时启用 |
| C purego + 原生库 | L1 | 性能最好 | 部署带原生库 | 不采用；仅在 OCR 接口上保留插拔能力 |

### 7.5 扫描判定与隐藏文本层

每页按文本字符数、乱码比例、位图覆盖率判定走文本路径还是 OCR 路径。许多扫描件带有 OCR 软件写入的隐藏文本层（渲染模式为不可见），需比较隐藏层与自识别结果的可信度后择优，隐藏层内容归入 `LayerInvisible`。

---

## 八、OCR 与模型推理（S0-b，2026-12-12 定案）

S0-b 的可行性与选型已经过入场探测（引擎实测、权重来源闭环、官方管线规格逐段核实），决策记录在仓库 `AGENTS.md`「已定事项」S0-b 段（O1–O8），本章为方案的落地形态。

### 8.1 管线与对标口径

对标 PaddleOCR 3.8 官方管线（钉 PaddleX 3.8.x），缺省档 small（官方缺省为 medium；tiny/medium 经外部目录运行期可选）。RapidOCR 独有且官方无对应项的逻辑不作缺省，实测更优才改（O3）：

| 环节 | 方案 | 说明 |
|---|---|---|
| 模型 | PP-OCRv6 small 三件套：det（DBNet）+ rec + cls（文本行方向） | 权重取 ModelScope `RapidAI/RapidOCR` 的 `resolve/v3.10.0/onnx`（清单自带 SHA-256）；small 三件套合计约 36 MB 入库内嵌（O4），另提供外部目录选项加载其它档位。识别字典取 PaddleOCR 官方模型包（`ppocrv6_dict.txt` 18708 行，识别输出 18710 类 = 字典 + 空格 + blank） |
| 推理引擎 | gomlx 纯 Go 后端 + 自研轻量 ONNX 读取 + 布局感知建图器 + 自写深度卷积核 | 见 8.2 |
| 检测前处理 | limit_side_len 64、limit_type min、max_side_limit 4000；BGR 输入按 ImageNet 均值方差归一化；缩放后尺寸取整到 32 的倍数 | 参数对齐 PaddleOCR 3.8 官方缺省（O8） |
| 检测后处理（DB） | thresh 0.3、box_thresh 0.6、unclip_ratio 1.5、max_candidates 3000、不膨胀；findContours → minAreaRect → 框内均值过滤 → 多边形外扩 → 再取最小外接矩形；按左上角 y、x 排序，同行阈值 10 px | 阈值以 `OCR.yaml` 为准（它覆盖模型自带 inference.yml 的 0.2/0.45/1.4）；`max_candidates` 取模型级配置 |
| 裁剪与方向 | 最小外接矩形裁剪 + 透视变换；宽高比 ≥ 1.5 时转 90° 后送方向分类（80×160，argmax 决定旋转） | — |
| 识别 | 输入 `[3,48,320]`，批大小 6，批内按宽高比升序排序、补零到最宽（上限 3200）；`(px/255 − 0.5)/0.5`；CTC 贪心解码去重复去 blank 加字典，置信度取均值，score_thresh 0.0 | — |
| PDF 接入 | 整页单图保留原生像素快路径（JPEG/Flate；CCITT 已自 P3 拆出提前交付，2026-12-15）；2026-12-18 起图文混排/多图/Form 包裹/JBIG2/JPX/旋转裁切页经 `internal/pdf/raster` 整页渲染后 OCR | JBIG2/JPX 与图文混排随渲染器批次（P3）交付（O6 范围已扩展） |
| 验收 | 数值：det/rec/cls 整模型输出对 onnxruntime 最大绝对差 ≤ 1e-3、CTC 解码完全一致。管线（O7，2026-12-13 起为方案 B 容差口径）：IoU ≥ 0.5 配对，配对率 ≥ 0.95，配对框 IoU 均值 ≥ 0.84，行文本 ≤1 编辑距离占比 ≥ 0.95、平均 NED ≥ 0.96 | 管线验收细则为 O7，参照由同权重 onnxruntime 跑出；阈值取 gomlx 输出污染（根因见 8.2 darwin 条目）与并行归约非确定的波动下界（`e2e_test.go` 现行断言），上游修复并提供确定性执行后收紧至配对 ≥ 0.99 / IoU 均值 ≥ 0.9967 / ≤1 编辑距离 ≥ 0.99 / NED ≥ 0.995。原判据（IoU 均值 ≥ 0.99、完全一致率 ≥ 99.9%、未配对 < 0.1%）在污染修复前不可稳定测量，2026-12-13 仓库所有者确认改容差口径 |
| 表格结构 | SLANet-plus（`table.onnx`，约 7.6MB，O4 四件套之 table；ModelScope RapidAI/RapidTable v2.0.0，SHA 与其清单一致）：给定表格区域裁剪图输出 cell 结构（逻辑网格 + 行列跨度）与四角框，文本由调用方按 cell 匹配。encoder（CNN）截断编译走 gomlx，解码头是 ONNX Loop 自回归 GRU（注意力 + GRU 门 [r,z,n] + token/bbox 双头，EOS=49 终止，缓冲 501 步），静态图不可表达，按 Loop 载荷权重在 Go 侧手写解码；前后处理对齐 RapidTable（等比缩放 488 上限 + ImageNet 归一 + 补零方形；token→逻辑网格的跨度占用推进、行→cell 的 IoU+L1 匹配）。 | 数值对拍：整模型端到端对 onnxruntime bbox 最大差 2.4e-06、softmax 概率最大差 1.2e-06、token 逐步一致。结构验收：GT 定位裁剪的 OmniDocBench 表页（7×5 参数表）行列与全部 35 格文本与 GT 一致。引擎 API `Engine.RecognizeTable(区域图, 文本行)`；数字版 PDF 的接入见欠账（字形栅格化路线被实验证伪，见 AGENTS.md 表格识别批条目），扫描件的表格区域定位（layout 检测）属二期 |

### 8.2 推理引擎

- **不依赖通用纯 Go ONNX 引擎**：现成的两个已停更，且通用转换器按 NCHW 建图、不支持模型所需的全部算子（如 `MaxPool SAME_UPPER`、opset 9 `Slice`）。改为自研轻量 ONNX 读取（直接解析 protobuf 取权重张量与图结构）+ 按已知模型布局感知建图。2026-12-13 对 onnx-gomlx v0.5.45 复验（逐模型真实加载，tools/backend-poc 同口径）：det/rec 构图失败于 `MaxPool auto_pad=SAME_UPPER`（未实现）、cls 失败于 opset 9 属性式 Slice（其 Slice 仅支持 ≥3 输入新式）——三模型全部不可构图，该结论维持。
- **channels-last 布局**：gomlx 早期快速卷积只认 channels-last，建图器全图沿用 NHWC（compute v0.1.45 起 NCHW/NCHWc 也有快速核，建图器未切换，属后续可能收益）。
- **`GOEXPERIMENT=simd` 是性能前提**：gomlx 的 SIMD 核以 `goexperiment.simd && go1.27` 门控，不设置时被静默编译掉、无任何告警。非 SIMD 构建**缺省不报错**（任何平台都能构建，O5），`ocr.Capabilities()` 报告生效核级别，CLI 未启用 SIMD 时提示一次。
- **深度卷积路径**：建图器曾把 2D 深度卷积分解为"横向 1D 深度卷积 × 竖直相位累加"以触发 compute v0.1.41 的 1D 深度卷积 SIMD 核；compute v0.1.45 起已有原生 2D 深度卷积 NHWC/NCHW SIMD 核，引擎缺省改走通用分组卷积（`build.Options.DwGrouped=true`，单次 2D 卷积、免去 kh 个相位中间张量；mps 亦仅支持 2D 卷积）。2026-12-17 M4 实测：det 431→358ms、rec 81→76ms、cls 24→19ms、公式 encoder 155→151ms，两路径最大数值差 ≤1.2e-5；1D 展开保留作对照（`DwGrouped=false`）。
- **上游版本（2026-12-17 升级）**：compute v0.1.45、gomlx v0.28.52、go-darwinml v0.1.23。上游 #114/#115 带来 MAC 基准 1D 深度卷积并行、原生 2D 深度卷积 SIMD、NCHW/NCHWc 布局优化、activation arena、conv 后置算子融合等；owl 的 NHWC 建图直接受益为 2D 深度卷积路径（见上条）。回退对比：版面模型 421→403ms，det/rec/cls 走 1D 路径与旧版持平（~430ms/81ms/24ms），输出与旧版最大差在 1e-5~3e-3（归约顺序差异，tol 1e-2 内）。
- **性能事实（S0-b 探测实测）**：onnxruntime 在 x86 上的瓶颈是 1×1 标准卷积（占检测模型耗时 57%–79%，效率只有其 3×3 卷积的五分之一）；gomlx 同形状 1×1 卷积吞吐是它的 4–9 倍。深度卷积 gomlx 现有路径仅 0.4–0.5 GFLOP/s，自写核原型 10–13 GFLOP/s。"整页约快 2 倍"为微基准拼算的估算，未经整模型实测——M1 以整模型实测验收，性能验收线是检测 small @1248×1760 与识别 b6@640 在两台 Linux x86 测试机上不慢于同机 onnxruntime；不达标则逐算子分解定位后再继续。
- **引擎接口化**：OCR 引擎实现根包定义的识别接口，日后可替换实现而不影响上层。
- **darwin/arm64 输出不确定缺陷（gomlx/compute#108）——已修复（2026-12-14）**：gobackend 的 arm64 SME 汇编内核自 compute v0.1.26（上游 PR #63 引入 TPIDR_EL0 集群归属与 `AcquireSMEWithLimit(2,1)` 限流）起，同 Executable 同输入多次执行结果不同，深层 conv 网络放大为满幅错误、生产表现为检测框随机丢失与偶发 matmul panic；根因为竞争下 `AcquireSME*` 拿不到单元时全部 worker 提前退出、返回未写的池化 buffer。曾在部署侧随进程环境注入 `GOMLX_GO_SIMD_SME=false` 规避（仅禁用 SME 内核回落 NEON，卷积仍走 SIMD；该变量在上游包 init 时一次性读取，进程内 `os.Setenv` 无效）。**上游 v0.1.42 的 #109 修复**（保证 committedWorkers 活跃进度 + `AcquireSMEWithSpin` 自旋 + 大算子 WholeChip 获取），升级后复跑 `ocr/determinism_test.go`（未设环境变量、SIMD 构建，10 轮输出一致）通过，**部署侧环境变量与 CLI 警告已移除**；curated 语料指标逐位一致、全包测试绿。上游明示残余：单 Conv ~9e-7 的 F32 ULP 方差（FMOPA/NEON 混合执行的 FMA 累加序差）——管线 argmax 口径不受影响；`ocr/determinism_test.go` 保留作上游回归警报。mps 可选 GPU 后端按需保留作加速（见 8.3 后端说明）。

### 8.3 配置面（O8）

形式：`ocr.New(ocr.WithXxx(...))` 函数式选项，与根包 `owl.With*` 同风格；引擎经 `owl.WithOCR(engine)` 接入 `Parse`；CLI 每个选项对应一个 `-ocr-` 前缀标志。`New` 时校验，非法值返回错误，不静默纠正。开放参数取 PaddleOCR 3.8 `PaddleOCR()` 构造器与 PaddleX 检测模块预测接口所开放者，缺省值一律取官方缺省：

| 分组 | 选项 | PaddleOCR 官方参数 | 缺省值 |
|---|---|---|---|
| 模型 | `WithModelDir(目录)` | `text_detection_model_dir` 等三项 | 内嵌 small 三件套 |
| | `WithRecModelDir(目录)`（owl 扩展） | 仅换识别模型（多语种）；字符表取模型内嵌 `character` 元数据 | 内嵌 rec |
| | `WithTextlineOrientation(bool)` | `use_textline_orientation` | true |
| 检测 | `WithDetLimitSideLen(n)` | `text_det_limit_side_len` | 64 |
| | `WithDetLimitType(min\|max)` | `text_det_limit_type` | min |
| | `WithDetMaxSideLimit(n)` | `max_side_limit`（PaddleX 模块级） | 4000 |
| | `WithDetThresh(f)` | `text_det_thresh` | 0.3 |
| | `WithDetBoxThresh(f)` | `text_det_box_thresh` | 0.6 |
| | `WithDetUnclipRatio(f)` | `text_det_unclip_ratio` | 1.5 |
| | `WithDetMaxCandidates(n)` | `max_candidates`（模型级配置） | 3000 |
| | `WithDetDilate(bool)` | `dilated` | false |
| | `WithDetNormalize(均值, 方差)` | 前处理 NormalizeImage | ImageNet 统计值 |
| 识别 | `WithRecScoreThresh(f)` | `text_rec_score_thresh` | 0.0 |
| | `WithRecBatchSize(n)` | `text_recognition_batch_size` | 6 |
| | `WithClsBatchSize(n)` | `textline_orientation_batch_size` | 6 |
| 运行 | `WithThreads(n)` | `cpu_threads` | 不限，按物理核数 |
| | `WithBackend(name)` | —（引擎层选项，官方无对应） | `"go"`（gobackend CPU） |

不开放：`text_det_input_shape`、`text_rec_input_shape`（为 TensorRT 定长输入服务）、`return_word_box`（字级框不在 S0-b 范围）。外部模型目录约定放 `det.onnx`、`rec.onnx`、`cls.onnx`、`table.onnx`、`dict.txt`（table 为表格结构识别，`RecognizeTable` 首次调用时加载）。RapidOCR 独有且官方无对应项的逻辑不进公开 API，用包内开关做 O3 评测，评测后差异显著的维度才升为公开选项。

后端：`WithBackend("mps")` 在 darwin 上选择 Apple MPSGraph/Metal GPU 后端（`gomlx/go-darwinml` v0.1.23，Apache-2.0，依赖以 go.mod 为准；`ocr/backend_mps.go` 空白导入即注册；环境要求 macOS 13.3+、Apple Silicon、Xcode Command Line Tools；darwin 无 CGo 构建走 nocgo 桩运行时报错，非 darwin 平台报未知后端）。mps 与 gobackend CPU 路径完全独立，实测较关 SME 的 CPU 路径快 3.5–5 倍（M4，2026-12-13 仓库所有者实测）。

`WithBackend("cuda")` 在 Linux（amd64/arm64）与 Windows（amd64）上选择纯 Go CUDA 后端（`gomlx/compute-cuda` v0.1.10，Apache-2.0；`ocr/backend_cuda.go` 按平台空白导入即注册，构建加 `-tags nocuda` 可排除——内嵌 PTX 约 22MB，实测 linux/amd64 CLI 二进制 100MB vs 75MB）。`CGO_ENABLED=0` 纯 Go，purego 运行时加载 `libcuda`/`cuBLAS`，内嵌 compute_75 PTX 覆盖 sm_75–sm_120，cuDNN 可选（缺失回退内置核）；运行环境：NVIDIA 驱动 + cuBLAS（`libcublas.so.*` 或 Windows `cublas64_*.dll`），库目录可用 `GOMLX_CUDA_LIB_DIR` 指定；config 串选项 `device=0`、`tf32[=false]`、`streams=2`、`graph[=false]`、`cudnn[=false]`。上游 2026-12-17 称其 CUDA PR #10 已把 Go CUDA 后端置于 onnx:cuda 与 xla:cuda 之前（owl 未独立复验）；owl 侧接线已通过 linux/amd64+windows/amd64 交叉编译，GPU 机数值/性能验收待跑（`ocr/backend_cuda_test.go` 与 `tools/backend-poc/run.sh cuda-build|cuda-run` 已就绪，无 GPU 时自动跳过）。

深度卷积：compute v0.1.45 起原生 2D 深度卷积有 NHWC/NCHW SIMD 核，引擎所有后端统一走通用分组卷积（`build.Options.DwGrouped=true`），1D 展开快捷路径保留作对照。`WithThreads` 仅对 go 后端生效。#108 已于上游 v0.1.42 修复并移除部署侧规避（见 8.2），mps 按需保留作 GPU 加速。

该选项只通"同一引擎的执行后端"这一根轴：字符串整串交 compute 后端注册表，任何注册名均可传（未注册报清晰错误），API 不变。不同 OCR 方案（VLM 等）属另一根轴——引擎实现的替换——接入点是根包 `owl.OCR` 接口与各引擎自己的构造器（`owl.WithOCR` 注入），不经本选项；若业务侧需要"一个字符串选全套方案"，应在更高层（CLI/业务封装）做 dispatch。

---

## 九、其余格式后端

| 格式 | 实现 | 要点 |
|---|---|---|
| DOCX、PPTX | 手解 OOXML | 标题取样式大纲级别；编号、表格合并与嵌套、脚注尾注、批注、修订、内容控件；公式转 LaTeX；嵌入图片；页眉页脚归入页面家具层；PPTX 备注归入备注层并识别占位符层级 |
| XLSX | 自研最小读取器 | 每个 sheet 投影为容器加表格；合并单元格转跨度；保留单元格类型与公式缓存值；识别表头行 |
| HTML | x/net/html 加自研正文抽取 | 正文抽取（原 Go 移植 `go-readability` 已归档，需自行移植 Readability.js 的逻辑，Apache-2.0）；标题层级、表格跨度、代码块、链接；脚注/尾注语义元素（epub:type/role/class token）进 notes 层；归档图片支持 srcset/picture 回退 |
| Markdown | goldmark | 语法树转 IR |
| TXT、CSV、TSV | 标准库 | TXT 做段落切分与标题启发式；CSV/TSV 首行作表头（分隔符区分） |
| RTF | 自研 tokenizer（internal/rtf） | 控制字/代码页与 Unicode、字体与样式表（样式名识别标题）、列表（listtext；无 listtext 时按 listtable/listoverridetable 预解析生成编号标记，含 lfolevel 起始值覆盖）、表格与水平/垂直合并、按 \itap 深度的嵌套表（\nestcell/\nestrow/\nesttableprops → Cell.NestedTables）；脚注进 notes 层、页眉页脚进 furniture 层；`\pict` 图片接 Media/ResourceStore、HYPERLINK 字段 → rtf.links、`\info` 元数据进根 Attrs；Office Math `\mmath` → OMML → LaTeX（行内 `$...$` 与纯公式段 LabelFormula，解析失败回退组内 \pict）、`\object` 的 `\result` 缓存文本进正文（`\objdata` 跳过） |
| MHTML、EML | 标准库 MIME + 自研递归解析（backend_mime.go） | MHTML 按 related start/alternative 末选规则取主 HTML 部件走 HTML 后端（无 HTML 回退文本），归档图片按 base href + Content-Location/Content-ID（cid:）与 srcset 回退解析、经 HTML 媒体链路写入 ResourceStore；EML 头进根 Attrs、Subject 标题、HTML 优先纯文本兜底；附件不抽取 |
| EPUB | 自研 zip/OPF 读取（zipread.go + backend_epub.go） | mimetype/container.xml/OPF manifest+spine，按 spine 阅读序逐章走 HTML 后端，linear=no 跳过；章节图片按相对路径解析写入 ResourceStore；独立 SVG spine 提取 title/desc/text 与 image；epub:type 脚注/尾注进 notes 层 |
| ODF（ODT/ODS/ODP） | 自研 content.xml 读取（backend_odf.go） | ODT 段落/标题（含段落样式 parent-style-name 继承与 master-page 页眉页脚家具层）/列表/表格/超链接；MathML→LaTeX（行内/纯公式块/嵌入对象子文档，internal/mathml）、office:annotation 批注进 notes 层、表格内图片保留；ODT/ODP/ODS 单元格图表对象（draw:object 子文档 chart:chart 数据表按单元格引用范围裁剪 → 表格节点）；ODS 工作表/表格（重复列行、跨度、值类型，隐藏表过滤）；ODP 幻灯片标题/列表/备注（隐藏页过滤、段落样式与链接）；图片提取接 Media/ResourceStore、节点级/单元格富文本样式、脚注进 notes 层 |
| OFD | 自研 zip/XML 读取（backend_ofd.go、ofd_layout.go；XYCut 共用 internal/xycut） | OFD.xml→Document.xml→页面与模板页 Content.xml；TextObject 文本行（同行片段按 0.8 倍字高间隙拼接，避免跨栏误并）；PathObject 轴线段提取（AbbreviatedData 解析/CTM/描边线宽与填充细长矩形中心线/裁剪）；边框表格恢复（线轨道合并、连通分量、外框覆盖检查、逻辑格缺失边并查集合并与跨度、单元格文字认领 → TableData）；文本行/表格/图片统一按 XYCut++ 阅读序投影（投影空白递归切分 + 跨栏宽元素回插）；页尺寸 mm→pt；ImageObject + PublicRes/DocumentRes MultiMedia 图片接 Media/ResourceStore 与 Prov 包围盒；矢量页光栅化与字形级/旋转文本未做 |
| 旧版二进制 Office（.doc/.xls/.ppt） | 自研 CFB + 格式读取（internal/cfb、doc、xls、ppt；OfficeArt 图片共用 internal/officeart） | DOC 片段表 + 样式表 STSH（UPX 段落属性）/PAPX FKP 还原标题层级、CHPX FKP 字符样式（粗/斜体，隐藏/修订删除跳过）+ sprmCPicLocation 内联图片与 PlcfSpaMom/DggInfo 浮动图片（OfficeArt BLIP/BSE 解码；SPA Rca 矩形 + 节 SEPX 页边距 → 浮动 picture 节点 Prov.BBox，twips→pt）、HYPERLINK 域链接 + 表格（TDefTable 合并跨度/表头、tableDepth 递归嵌套表 → Cell.NestedTables）+ 页眉页脚/脚注尾注/列表 + Word6 fallback；XLS BIFF8/BIFF5（版本与代码页字节串、FONT/FORMAT/BOUNDSHEET 差异）SST/合并、XF/FONT 字体样式、HLINK 超链接、数值格式复用 XLSX 引擎（日期/百分比/货币）、内嵌图表工作表（chart substream BRAI 源范围解析含 PtgRef/PtgArea/3D 与 SUPBOOK/EXTERNSHEET、独立 chart sheet → 图表数据表节点，列锚点 xls.row/col）与 MSGraph/Excel.Chart 嵌入式图表数据表提取、NOTE+OBJ(0x19)+TXO 单元格批注（xls.comment/author）；MSODRAWINGGROUP BStore 图片 + MSODRAWING 形状锚点 + OBJ 绑定（图片/文本框/复选框，TXO 文本），形状级图片接 Media；PPT 持久化目录定位幻灯片、TextChars/TextBytes 与 SlideListWithText 回退、NotesAtom 绑定演讲者备注、StyleTextPropAtom 段落深度/bullet 与字符粗斜体/下划线/删除线/基线 + TextMasterStyleAtom 母版逐层默认值 + StyleTextProp9 自动编号、占位符/权威文本类型标题启发式与嵌套列表、InteractiveInfo/ExternalHyperlink 超链接、嵌入图表（ExOleObjStg 原始/zlib CFB 解压 + ExternalOleObjectAtom/ExObjRefAtom 绑定 → 图表数据表 + 预览图），形状级 OfficeArt 表格恢复（fIsTable 组边界聚类 + 跨度）与图片（Pictures 流/BSE）；深度语义简化边界见 AGENTS.md |

Office 格式的实现细节参照 craft-libs 对应库，源码规模：DOCX 约 1.4MB，旧版 DOC 约 1.7MB，PPTX 与 DrawingML 合计约 1.3MB，XLSX 与旧版 XLS 合计约 0.7MB。

---

## 十、评测体系

| 层 | 语料 | 指标 | 用途 |
|---|---|---|---|
| 端到端 | OmniDocBench | 文本编辑距离、表格 TEDS、公式 CDM 及总分 | 对外口径、版本对比 |
| 页面事实 | olmOCR-Bench | 检查通过率 | 进 CI，防回归 |
| 容错 | pdf.js `test/pdfs` 等 | 不崩溃率、与参照一致率 | 解析器健壮性 |
| 分层对齐 | pdf.js 语料数字版页 | 字符级事实与 poppler / docling-parse 输出逐字段比对 | 开发期定位问题层 |
| OCR | OmniDocBench（1651 页全部无文本层，端到端含 OCR）+ 官方管线同权重对拍集 | 按 O7 细则（框 IoU、文本一致率）；对标 PaddleOCR 官方管线，RapidOCR 作 O3 对照 | 推理正确性 |
| 版面与表格模型 | DocLayNet、PubTabNet、FinTabNet | mAP、TEDS | 后期模型选型 |

- OmniDocBench 官方评测脚本为 Python（Apache-2.0），一期直接使用，评测工具不进发布物；匹配逻辑（IoU 匹配、编辑距离、TEDS）后续移植为纯 Go，放入 `cmd/` 下的评测命令。
- 以权威样本集为主，自建样本墙为辅：线上失败样本入库并转成回归用例，用于防分布漂移。
- 每次发布记录各层基线分数。
- 对拍参照：文本层以 poppler 与 docling-parse 的输出为参照，渲染层以 hayro 的输出为参照，均为黑箱比对，只取行为不取代码。
- 语料按 commit 与 SHA-256 固定版本，由维护脚本拉取，不入库。

---

## 十一、许可合规

- **本库许可证**：Apache-2.0，与全部移植来源（MIT、Apache-2.0）兼容。
- **依赖准入**：只接受 MIT、BSD、Apache-2.0、Unlicense；不带许可证的仓库一律不依赖。
- **移植登记**：凡移植的代码保留原版权声明，并在 `NOTICE` 中逐项登记来源与许可；每个移植项同时登记移植基点（上游默认分支 commit 与日期），作为日后核对上游修复是否波及本库的快照锚点。上游更新不自动同步（快照式语义移植，见 7.4 路线 A 与风险登记 #9），以自有测试与对拍语料为准。
- **数据资源登记**：字形列表、核心字体度量、CMap 资源、Unicode 数据，逐项核对许可后登记。
- **模型权重登记**：核对权重自身的许可，不以训练框架的许可代替。
- **README 许可声明**：一句话写明本库许可，并指向 `LICENSE`、`NOTICE` 与 `ATTRIBUTION.md`，供企业用户评估；登记内容只在 `NOTICE` 与 `ATTRIBUTION.md` 维护，README 不另抄一份（抄一份就会过期）。
- **资产登记**：每个随库分发的数据文件（字体度量、CMap、测试样本、模型权重）登记来源、许可与 SHA-256，`ATTRIBUTION.md` 由登记文件生成。做法参照 PdfCraft。
- **依赖白名单**：新增依赖的许可必须先列入白名单，否则不引入。
- **Foxit 字体与 Adobe 字体度量**：hayro 与 PdfCraft 都随库携带这两类文件，各有独立的许可声明，移植时一并核对并保留声明。

---

## 十二、安全与资源约束

解析器处理的是不可信输入，以下为强制项：

- 解压上限，防御压缩炸弹。
- 递归深度上限：Form XObject、Type3 字形、嵌套容器。
- 页数、像素、内存上限；大对象惰性加载。
- 时间预算：全部接口接受 `context`。
- 不执行文档内的脚本与宏。
- 解包容器时不落盘，杜绝路径穿越。
- 对对象层、内容流词法、CMap 解析、ONNX 读取启用 Go 原生 fuzz。
- 页面级故障隔离：单页解析或渲染失败不影响整份文档，失败页降级并记录。

---

## 十三、里程碑与工作量

估算口径为单人全职人月，属粗估。

| 阶段 | 内容 | 出口判据 | 估算 |
|---|---|---|---|
| S0 技术验证 | 见下方验证项 | 各项给出明确的可行或不可行结论 | 1.5 至 2 |
| P0 骨架 | IR、解析入口、探测、导出、CI、评测夹具 | IR 评审通过，OmniDocBench 工具链跑通 | 0.5 至 1 |
| P1 轻格式 | DOCX、XLSX、PPTX、HTML、Markdown、TXT、CSV | 与 docling 对应后端在对照集上一致 | 2 至 3 |
| P2 PDF 文本路径 | 对象层、字体、内容流、规则装配、表格 | 数字版对齐 poppler / docling-parse | 5 至 7 |
| P3 渲染器 | OCR 级光栅化与编解码（2026-12-18 起步批已交付核心：`internal/pdf/raster` + JBIG2/JPX + OCR 接入） | pdf.js 语料渲染成功率达标（可打开 1106 文件首页 1106/1106 成功） | 5 至 8 |
| P4 OCR（S0-b） | PP-OCRv6 small 纯 Go 推理与管线闭环，细化里程碑见下 | 按 8.1 验收（数值与性能对齐 onnxruntime + O7 官方管线对拍） | 1.5 至 2.5 |

S0 与 P0 至 P2 已完成，P3 起步批核心已交付（余项见 `AGENTS.md` 欠账），进展明细见仓库 `AGENTS.md`「交接状态」。P4（S0-b）细化里程碑（2026-12-12 重订，S-b 探测已完成）：

| 里程碑 | 内容 | 出口判据 | 估算 |
|---|---|---|---|
| M0 模块落地 | 主模块升 Go 1.27，引入 gomlx、compute；建 `ocr/` 与 `internal/ocr/` 骨架；`tools/ocr-bench` 并回主模块；CI 工具链跟进 | 构建、测试、fuzz 作业全绿 | 0.5 周 |
| M1 建图器与整模型前向 | 自研 ONNX 读取 + channels-last 建图器 + 自写深度卷积核；det/rec/cls small 整模型前向 | 数值对 onnxruntime 最大绝对差 ≤ 1e-3、CTC 解码完全一致；性能不慢于同机 onnxruntime（不达标先逐算子分解定位，不带病进后续里程碑） | 2 至 3 周 |
| M2 管线闭环 | 前处理、DB 后处理、裁剪与排序、CTC 解码、方向分类；`ocr.New` 选项面与 `owl.WithOCR` 接入 | O7 对拍验收达标 | 1 至 2 周 |
| M3 PDF 接入 | 整页单图（JPEG/Flate）接入 `Parse`；深度卷积核寄存器分块等优化 | 扫描页端到端出文本；整页耗时达到或优于估算 | 1 至 2 周 |
| M4 评测与登记 | OmniDocBench 评测；O3 RapidOCR 对照；权重与依赖登记（NOTICE/ATTRIBUTION） | 出分并记录基线 | 1 周 |

- **数字版 PDF 加 Office 的可用版**（P0 至 P2）：8 至 11 人月。
- **含扫描件 OCR 的完整一期**：16 至 24 人月。

S0 技术验证项：

| 项 | 内容 | 周期 | 回答的问题 |
|---|---|---|---|
| S-a | 以 hayro-syntax 与 hayro-interpret 为参照，做内容流最小闭环：20 个数字版 PDF 的字符级提取，与 docling-parse 输出比对 | 2 周 | 对象层到事实层的移植路径是否顺畅 |
| S-b | gomlx 跑通 PP-OCR 识别模型，与 onnxruntime 结果比对并测延迟 | 2 周 | **已完成（2026-12-12）**：引擎可行，结论见 8.2 |
| S-c | 以 hayro 为参照做最小渲染器：一页纯扫描件加一页矢量文字页 | 3 周 | 路线 A 的渲染成本 |
| S-d | wazero 加载 PDFium wasm | 2 周，可选 | 路线 B 是否成立 |
| S-e | 评估 `unitedrhino/docling` 的 PDF 事实层能否充当 P2 之前的临时实现 | 1 周 | 能否提前交付 |

S-a 与 S-c 同时用来实测 Rust 到 Go 的移植速度，作为 P2、P3 估算的校准依据。

---

## 十四、风险登记

| # | 风险 | 等级 | 缓解 |
|---|---|---|---|
| 1 | 纯 Go OCR 精度对不齐官方管线 | 高 | 同权重对齐验收（8.1）；分模块比对中间张量；引擎接口化，保留替换余地 |
| 2 | 纯 Go 推理性能不达标 | 中 | S-b 已实测引擎可行（1×1 卷积 4–9 倍于 onnxruntime）；M1 整模型实测验收，不达标先逐算子分解定位；页级并行；必要时冻结为手写算子 |
| 3 | 渲染器长尾拖垮进度 | 高 | 明确 OCR 级保真目标；长尾降级并告警；路线 B 作备选 |
| 4 | PDF 容错长尾属十年打磨型工作 | 高 | 以 pdf.js 1126 个样本为底线；多家实现互为参照 |
| 5 | 小众依赖失维 | 中 | 引入前评估；关键件移植自维护 |
| 6 | IR 一期设计失误导致破坏性变更 | 中高 | v0 阶段不承诺兼容；以真实格式驱动定稿；JSON 往返测试 |
| 7 | 与 `unitedrhino/docling` 及 Python docling 的生态竞争 | 中 | 差异化在进程内 OCR 与可复现的质量数据；协议对齐降低使用方迁移成本 |
| 8 | 数据资源许可不清 | 中 | 第十一章的登记制度 |
| 9 | 参照项目仍在快速演进：PdfCraft 为 alpha，hayro 自述 API 尚在调整 | 中 | 按固定 commit 移植，只取算法与结构；以自有测试为准 |

---

## 十五、待决策事项

以下 D1–D5 已由仓库所有者按文档建议逐项确认（2026-12-11），S0-b 相关决策 O1–O8 亦已确认（2026-12-12，见仓库 `AGENTS.md`「已定事项」），均不再重新讨论：

| # | 决策 | 建议 |
|---|---|---|
| D1 | "纯 Go"按哪一档执行 | 按 L3 执行，L2 仅作渲染失败时的备选 |
| D2 | 与 `unitedrhino/docling` 的关系 | 自建为主，借鉴其实现，协议对齐；不作为依赖 |
| D3 | PDF 部分的首要参照 | 以 hayro 为逐模块移植参照，PdfCraft 为架构与方法参照，pdfminer.six 补字体编码与版面规则 |
| D4 | 包结构 | 根包内置全部格式，实现下沉 `internal/`，仅 `ocr` 为公开子包 |
| D5 | 首个里程碑是否包含扫描件 | 不包含，先交付数字版 PDF 加 Office |

---

## 十六、库名与吉祥物

- **库名**：`owl`。包名与仓库名一致，模块路径为 `github.com/3th1nk/owl`。
- **吉祥物**：戴眼镜的猫头鹰。猫头鹰是通用的阅读与学识符号，眼镜直接表达"读文档、看细节"；圆身大眼的造型在头像尺寸下也易辨认。
- **命名约定**：根包内的类型名不与包名重复，如 `owl.Document`、`owl.Node`，不设 `owl.Owl`。
- **消歧**：README 首屏注明本库与 W3C 的 OWL（Web Ontology Language）无关。

---

## 附录：待核实事项

以下事项在调研环境中无法核实，采用前需确认：

- pkg.go.dev 与 Go 模块索引不可达，已发布模块中的同名情况未核对。
- OCR 权重与管线规格已核实（2026-12-12）：权重取 ModelScope `RapidAI/RapidOCR` 的 `resolve/v3.10.0/onnx`（清单自带 SHA-256），管线规格以 PaddleX 3.8.0 源码逐段核实；权重自身许可在登记时（NOTICE/ATTRIBUTION）核对。
- OmniDocBench、olmOCR-Bench 的数据集许可以其托管页面为准，本文仅核对代码仓库许可。
- PDFium wasm 的体积数据来自第三方验证报告，未经本方案验证。
- olmOCR-Bench 的规模数字来自检索摘要，未从官方 README 提取成功。
- PdfCraft、hayro、craft-libs 只核对了仓库结构、依赖清单与自述，未逐文件评估代码质量；其容错数据（983 个文件 0 崩溃等）与测试集规模（1600 余个）均为项目方自述。
- hayro 对加密 PDF 的支持范围未核实，加密部分仍以 pdfminer.six 与 pdf.js 为参照。
- `unitedrhino/docling` 的性能数据为其项目方自测。
