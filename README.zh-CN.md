<div align="center">
  <img src="docs/assets/lockup-horizontal.png" alt="owl · universal document parsing" width="440">
</div>

# owl

**纯 Go 通用文档解析库。** 将主流文档格式解析为统一的树形中间表示（IR），再投影或导出为
Markdown、HTML、JSON、DOCX、XLSX、EPUB 与 PDF——内置纯 Go OCR 管线处理扫描件。

[![Go Reference](https://pkg.go.dev/badge/github.com/3th1nk/owl.svg)](https://pkg.go.dev/github.com/3th1nk/owl)
[![Go Version](https://img.shields.io/badge/go-1.27%2B-00ADD8?logo=go)](go.mod)
[![CI](https://github.com/3th1nk/owl/actions/workflows/ci.yml/badge.svg)](https://github.com/3th1nk/owl/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)

[English](README.md) | 简体中文

## 为什么选 owl

- **纯 Go、单二进制**：`CGO_ENABLED=0`，无外部进程、服务或网络依赖，交叉编译无障碍。
- **一个 import 即用全部内置格式**：`import "github.com/3th1nk/owl"` 即可解析 PDF、
  Office、OpenDocument、HTML、纯文本、电子书、邮件、图片等格式，自动探测分发；
  逐格式的完整列表见下方「支持的格式」。
- **统一 IR**：标题、段落、列表、表格（跨度与嵌套表）、公式、图片、内容层（正文/页眉页脚/备注）
  与溯源信息在所有格式间共用一套结构，下游检索、分块与导出代码只需写一份。
- **内置 OCR 与模型**：可选 `ocr` 子包内嵌 PP-OCRv6 small + SLANet-plus 权重（纯 Go 推理，
  支持 SIMD CPU 加速与可选纯 Go `mps`/`cuda` 后端）；版面、公式与多语言识别模型可按需经选项接入。
- **解析 → 编辑 → 导出闭环**：Markdown、HTML、MinerU 兼容 `content_list` JSON、IR JSON，
  以及确定性输出的 DOCX、XLSX、EPUB 3、PDF 写出器与逐页 PDF 渲染。
- **安全默认**：支持 `context` 取消；对嵌套深度、解压体积、内容流操作数、归档体积设硬上限；
  不执行文档内脚本与宏；未提供媒体存储时不落盘。

## 安装

**npm**（预构建二进制；每个安装只下载本平台包，约 55-70MB——OCR 模型内嵌其中）：

```sh
npm install -g @3th1nk/owl   # 或免安装直接运行：npx @3th1nk/owl
```

若 PATH 上已有其他 `owl`（例如 `go install` 所装），全局安装会因同名 bin 冲突（EEXIST）失败；请改用 `npx`，或二选一保留。

每个 GitHub Release 也附有预构建的 CLI 二进制（linux、macOS、Windows；amd64，linux/macOS
另有 arm64）：`owl-<tag>-<os>-<arch>.tar.gz`（Windows 为 `.zip`），并附 `SHA256SUMS`
校验清单——解压后把 `owl` 放进 PATH 即可。源码安装：

```sh
go get github.com/3th1nk/owl
```

要求 Go 1.27 或更高版本。OCR 子包依赖 gomlx v0.28，因此模块最低工具链为 Go 1.27；
使用 Go 1.21+ 且保持默认 `GOTOOLCHAIN=auto` 时，旧版本本地工具链会自动下载所需版本。

## 快速开始

### 解析文档为 Markdown 或 JSON

```go
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/3th1nk/owl"
)

func main() {
	ctx := context.Background()
	f, err := os.Open("report.pdf")
	if err != nil {
		panic(err)
	}
	defer f.Close()

	doc, err := owl.Parse(ctx, owl.NewSource("report.pdf", f))
	if err != nil {
		panic(err)
	}

	// 另提供 owl.HTML(doc)、owl.Text(doc)、owl.ContentList(doc)，
	// 以及完整 IR 的 owl.MarshalJSON(doc)。
	fmt.Print(owl.Markdown(doc))
}
```

### 扫描件 PDF 与图片 OCR

```go
ctx := context.Background()
eng, err := ocr.New() // 加载内嵌的 PP-OCRv6 small 与表格权重
if err != nil {
	panic(err)
}
defer eng.Close()

doc, err := owl.Parse(ctx, owl.NewSource("scan.pdf", f), owl.WithOCR(eng))
```

通过下载好的模型目录启用可选版面检测与公式识别（见 [docs/models.md](docs/models.md)）：

```go
eng, err := ocr.New(
	ocr.WithLayoutModelDir("/path/to/layout"),
	ocr.WithFormulaModelDir("/path/to/formula"),
)
if err != nil {
	panic(err)
}
defer eng.Close()

doc, err := owl.Parse(ctx, src,
	owl.WithOCR(eng),
	owl.WithLayout(eng),
	owl.WithFormula(eng),
)
```

从 v0.1.0 升级：引擎的页面、图片与版面识别直调入口以及 `owl.OCR` / `owl.LayoutEngine` 接口改为 `context.Context` 首参——`ocr.Engine.RecognizeImage(ctx, img)`、`RecognizePage(ctx, w, h, rgb)`、`RecognizeLayout(ctx, w, h, rgb)`、`RecognizeLayoutPage(ctx, w, h, rgb)`，接口方法 `RecognizePage(ctx, ...)` / `RecognizeLayoutPage(ctx, ...)`。传入 context（或 `context.Background()`）即可取消长推理；引擎在管线阶段之间停止，至多等待一次在飞推理。

### 把 PDF 页面渲染为位图

```go
data, err := os.ReadFile("report.pdf")
if err != nil {
	panic(err)
}
res, err := owl.RenderPage(ctx, data, 1, owl.WithRenderDPI(150))
if err != nil {
	panic(err)
}
// res.Image 为 *image.RGBA；res.PageW/res.PageH 单位为 pt；res.Rotate 为角度。
// PNG/JPEG/WebP 编码由业务层用标准库或任意编码器完成。
```

### 文档分片与懒加载

工作簿、幻灯片、固定版式分页文档和 EPUB 电子书天然按独立单元拆分,可以把大文件切出单一负载之外:`owl.Manifest(doc)` 描述分片布局(每个工作表、每张幻灯片、PDF/OFD 每页或 EPUB 每章一个条目;其他流式文档只报告一个分片),`owl.SliceJSON(doc, i)` 把第 i 片编码为自包含的 IR 文档——全新节点池、媒体索引重映射、幻灯片与页面分片携带页面尺寸。每个负载使用同一 schema 编组,可经 `owl.UnmarshalJSON` 无损回读,查看端可以按需拉取条目。`owl.StreamSlices(ctx, src, yield, opts...)` 直接从流式后端(行流、幻灯片、页面、章节、块流)生成同样的清单与负载,不构建整文档 IR;无流式后端的格式回退到 `Parse`。

```go
m := owl.Manifest(doc)          // m.Entries: ID / Label / 幻灯片 Width+Height
for i := range m.Entries {
	data, err := owl.SliceJSON(doc, i) // 第 i 个条目的自包含 IR JSON
	// 交付或存储 data;m.Entries[i] 描述该条目(File/Bytes 由调用方填写)
}

// 也可以直接流式生成分片:
m, err := owl.StreamSlices(ctx, src, func(entry owl.SliceEntry, doc *owl.Document) error {
	data, err := owl.MarshalJSON(doc) // 自包含分片负载
	// 交付或存储 data;返回的清单中补填 File/Bytes
	return err
})
```

CLI 封装同一 API:`owl -format json-slices -o outdir input.xlsx` 生成 `outdir/manifest.json` 与 `slice-<i>.json`,可直接以 HTTP 服务(可用时走流式切片路径)。

### 并发

`Parse`、`RenderPage` 与各导出器是包级函数,没有共享可变状态:对不同文档的并发调用是安全的(有 `-race` 测试覆盖)。`*Document` 在 `Parse` 返回后只读——同一文档的并发导出已在 `-race` 下验证。OCR 引擎是唯一有状态的对象:用 `ocr.New` 构造一次、跨文档复用,必要时可从多个 goroutine 调用(默认 CPU 后端已验证;峰值内存随在途调用数增长,GPU 后端未做并发验证)。用完 `Close`。

### 导出为 DOCX、XLSX、EPUB 或 PDF

```go
var buf bytes.Buffer
if err := owl.DOCX(doc, &buf); err != nil { // 内容保真 DOCX
	panic(err)
}

if err := owl.XLSX(doc, &buf); err != nil { // 表格分表导出,单元格图片一并入格
	panic(err)
}

if err := owl.EPUB(doc, &buf); err != nil { // 合法 EPUB 3 容器
	panic(err)
}

if err := owl.PDF(doc, &buf, owl.WithPDFFont("NotoSansSC-Regular.ttf")); err != nil {
	panic(err) // 中文需提供 TrueType 字体；西文走 base14 零嵌入
}
```

### 命令行

```sh
# OCR 性能依赖 SIMD 内核；不带该实验变量也能构建，但 OCR 推理会慢 1-2 个数量级。
GOEXPERIMENT=simd go install github.com/3th1nk/owl/cmd/owl@latest

owl -format md report.pdf > report.md
owl -format content_list -ocr -layout-model-dir ./layout scan.pdf > blocks.json
owl -format docx -o book.docx document.epub

owl models ls                                # 列出可用模型档位
owl models download layout-v4 rec-korean     # 下载并做 SHA-256 校验，落入 ~/.owl/models/
owl models use layout-v4                     # 在 ~/.owl/config.json 中登记为默认
owl upgrade                                  # 自更新到最新 GitHub release
```

常用 flag：`-format text|md|html|epub|docx|xlsx|pdf|content_list|json|json-slices|jsonl|csv|tsv|info|debug|chunks`、
`-ocr`、`-layout-model-dir`、`-formula-model-dir`、`-ocr-rec-model-dir`、
`-ocr-rec-model-root`（按页面/行自动路由多语种识别模型包）、
`-render-dpi`、`-pages`、`-password`、`-entry`（按 ID 或路径选择归档条目）、
`-recurse-depth`（附件递归深度）、`-media-dir`、`-pdf-font`、
`-pdf-repeat-table-headers`（PDF reflow 跨页重复表头，默认开启）、`-deskew`、
`-gfm-tables`（Markdown 简单表格输出 GFM 管道表）、`-region page:x0,y0,x1,y1`
（pt,左上原点;只导出与该页面区域相交的内容）、`-chunk-budget` 与 `-chunk-overlap`（`-format chunks` 的检索片段预算与回看重叠;
每块自带标题路径与源溯源,表格渲染为 GFM,`owl.SectionText` 可把命中块扩展回整节）。`-format info` 不解析正文,
只报告格式、元数据、加密状态、页/表/片计数与附件清单（EML/MSG 附件、PDF 嵌入文件与 Office 嵌入文档的 ID、名称、MIME 与声明大小）;`owl.OpenAttachments` 提供同一清单,并通过 `Attachments.Read` / `Parse` 按 ID 访问单个附件而无需提取其余内容;`-format debug` 生成自包含的
HTML 调试视图（页面位图叠加内容块、阅读顺序与表格网格,附诊断信息）。

模型目录与推理后端可在 `$OWL_HOME/config.json`（默认 `~/.owl/config.json`，Windows 为
`%USERPROFILE%\.owl\config.json`）中持久配置；显式 flag 始终优先于配置文件，配置生效的
每个值都会在 stderr 上提示。`owl models`（下载、登记、列出、移除档位）是唯一会写这个
文件的命令。

## 支持格式

| 输入 | 格式 |
|---|---|
| PDF | 数字版文本路径（加密 R2–R6、xref 修复、字体/CMap、Tagged 结构树、表格、多栏阅读序）；扫描页走 OCR；`StreamPDF` 逐页流式输出单页 IR 文档；`OpenAttachments` 列出/按需读取 PDF 嵌入文件，`WithRecursion` 递归解析嵌入文件 |
| Office（OOXML） | DOCX、XLSX、XLSB（公式缓存值）、PPTX；加密 OOXML 经 `-password` / `WithPassword` 解密；`StreamXLSX`（XLSX/XLSB 行流）、`StreamPPTX`（单页幻灯片 IR 文档）与 `StreamDOCX`（单块 IR 文档）流式读取；`word/embeddings/`、`xl/embeddings/`、`ppt/embeddings/` 下的嵌入文档可通过 `Inspect`、`OpenAttachments` 与 `WithRecursion` 访问 |
| Office（旧版二进制） | DOC、XLS（BIFF5/BIFF8）、PPT（`StreamPPT` 按幻灯片、`StreamDOC` 按块、`StreamXLS` 按行流式输出）；口令保护文件经 `-password` / `WithPassword` 解密 |
| OpenDocument | ODT、ODS、ODP；`StreamODT` 按块流式输出，`StreamODS` 按行流式输出 |
| 标记 / 文本 | HTML（Readability + DOM 兜底）、Markdown、TXT、CSV、TSV、RTF；`StreamCSV` / `StreamTSV` 按记录流式读取 |
| 电子书 / 邮件 | EPUB（`StreamEPUB` 按章节流式输出）、MHTML、EML、Outlook MSG |
| 归档容器 | ZIP 与 TAR 容器（tar、tar.gz/tgz、tar.bz2；附件可经 `WithRecursion` / `-recurse-depth` 递归解析；单条目访问：`Inspect` 列出条目含 ID，`ParseEntry` / `-entry <id|路径>` 只解析选中条目（ZIP 只读该条目；压缩 tar 解压到该条目为止），`OpenArchive` 复用已列出的清单提供 `Entries` / `ReadEntry` / `Parse`） |
| 中文 OFD | OFD；`StreamOFD` 按页流式输出单页 IR 文档 |
| 图片 | JPEG、PNG、GIF、BMP、TIFF、WebP（走 OCR） |

| 输出 | 格式 |
|---|---|
| 投影 | Markdown（表格为 HTML-in-Markdown）、HTML、纯文本、MinerU 兼容 `content_list` JSON、IR JSON |
| 文档 | DOCX、XLSX、EPUB 3、PDF（按版面保真或 reflow）、PDF 页面渲染（`RenderPage`） |

各格式的详细能力与明确边界见 [docs/formats.md](docs/formats.md)。

## 架构

```
输入字节 ─► 格式探测 ─► 格式后端 ─► 页面/元素事实 ─► 结构装配 ─► IR
                              │                              │
                              └─ 可选模型（OCR / 版面 /      └─► 导出：
                                 表格 / 公式）                    Markdown · HTML · Text
                                                                   ContentList · IR JSON
                                                                   DOCX · XLSX · EPUB · PDF · RenderPage
```

根包承载全部公共 API；格式实现下沉在 `internal/`，包括
`internal/pdf/{syntax,font,interpret,assemble,raster}`、`internal/ocr/*` 与各格式读取器。
`ocr` 是唯一的公开可选子包，也是唯一带较重依赖（经 gomlx 的纯 Go ONNX 推理）的包。
完整设计见 [docs/architecture.md](docs/architecture.md)。

## 模型与资源

默认 OCR/表格模型内嵌在二进制中，零配置可用。版面检测（扫描页推荐 PP-DocLayoutV4，V2/V3
经清单同样支持）、公式识别（PP-FormulaNet_plus-M）与多语言 PP-OCRv5 识别模型需另行下载，
清单记录了 SHA-256 校验值。用 CLI 的 `owl models download <profile>` 可校验下载到
`~/.owl/models/`。来源、约定文件名与加载选项见 [docs/models.md](docs/models.md)。

## 基准

| 领域 | 结果 |
|---|---|
| PDF 文本路径（pdf.js 语料 1134 文件） | 不崩溃率 98.3%；双侧有文本 417 文件相对 poppler trigram 覆盖 94.3% / 相似度 84.2% |
| 标题层级（arXiv 150 篇） | 覆盖率 76.4%，命中层级精确一致 98.8% |
| OOXML 解析（POI test-data 582 件） | 成功率 93.6%（失败全部为损坏 ZIP） |
| OmniDocBench v1.6（1651 页，content_list，PP-DocLayoutV4） | text Edit 0.0720 · 读序 0.1771 · 表 TEDS 0.7529（结构 0.8427）· 公式 CDM 34.89 |
| OmniDocBench v1.6（可选公式模型） | 公式 CDM 90.15 · text Edit 0.0691 · 读序 0.1694 · Overall 85.5 |
| PDF 渲染（pdf.js 语料） | 可打开文件 1109/1112 全部渲染成功，零失败 |

口径、各语料细节与复现命令见 [docs/benchmarks.md](docs/benchmarks.md)。

## 状态与边界

owl 目前**处于 1.0 前阶段**：v0.x 版本为预览版，公共 API 与带版本号的 IR（`SchemaVersion`）在版本间可能变化，v1.0 前不提供迁移说明。当前边界（OCR 语种覆盖、可选模型要求、旧版 Office 缺口、PDF 导出与渲染近似等）见 [docs/formats.md](docs/formats.md#deliberate-boundaries)。

## 文档

- [架构](docs/architecture.md)
- [IR 模式参考](docs/ir-schema.md)
- [路线图](ROADMAP.md)
- [支持格式与边界](docs/formats.md)
- [外部模型与资源](docs/models.md)
- [基准与验证](docs/benchmarks.md)
- [贡献指南](CONTRIBUTING.md) · [安全策略](SECURITY.md)
- API 参考：<https://pkg.go.dev/github.com/3th1nk/owl>

## 许可证

以 **Apache License 2.0** 发布（[LICENSE](LICENSE)）。第三方代码、数据与模型溯源登记在
[NOTICE](NOTICE) 与 [ATTRIBUTION.md](ATTRIBUTION.md)。
