<div align="center">
  <img src="docs/assets/lockup-horizontal.png" alt="owl · universal document parsing" width="440">
</div>

# owl

纯 Go 通用文档解析库：把主流文档格式解析为统一的树形结构化数据（IR），并提供 Markdown / JSON 等导出。

> 消歧：本库与 W3C 的 OWL（Web Ontology Language）无关。吉祥物：戴圆框眼镜与学位帽、系领结的猫头鹰，站在一行文档上（品牌资产见 [docs/assets](docs/assets)）。

## 特性

- 纯 Go、单二进制：`CGO_ENABLED=0`，无外部进程与服务依赖。
- 一个 import 即用全部内置格式，自动探测并分发。
- 统一 IR：导出、检索、分块等下游只需写一份代码。
- `Parse` 接受 `context`：PDF 路径响应取消；输入带资源上限（解析嵌套深度、内容流操作数数量、OOXML 条目与部件体积、XLSX 输出总量）。

## 状态

开发中，尚未发布。

- 轻格式已可用：HTML（Readability 正文抽取）、DOCX、XLSX、PPTX、TXT、CSV、Markdown。
- PDF 数字版文本路径已可用：加密（R2–R6）、容错解析、字体编码、标题推断、列表、线框表格与多栏阅读顺序。
- 未做：扫描件渲染与 OCR、Tagged PDF 结构树、DOCX 修订/公式/编号格式还原、PPTX 图表与 SmartArt。

对拍基线见 [docs/benchmarks.md](docs/benchmarks.md)，设计与里程碑见 [docs/design.md](docs/design.md)。

## 安装

```sh
go get github.com/3th1nk/owl
```

## 使用

```go
import "github.com/3th1nk/owl"

// 一个 import 即可解析全部内置格式，自动探测并分发。
doc, err := owl.Parse(ctx, owl.NewSource("手册.txt", f))
md := owl.Markdown(doc)
```

## 许可证

本库以 **Apache-2.0** 发布，见 [LICENSE](LICENSE)。无强制复制义务的附加条款。

### 许可全景

owl 为零第三方运行时依赖的自包含库——构建只依赖 Go 标准库与以下两个
白名单内模块（准入规则：MIT / BSD / Apache-2.0 / Unlicense）：

| 模块 | 版本 | 许可 | 用途 |
|---|---|---|---|
| github.com/yuin/goldmark | v1.8.7 | MIT | Markdown 解析 |
| golang.org/x/net | v0.43.0 | BSD-3-Clause | HTML DOM（Readability 移植的适配层） |

实现以**语义移植**为主（未复制代码，逐项登记见
[NOTICE](NOTICE)），移植来源与许可全景：

| 来源 | 许可 | 范围 |
|---|---|---|
| mozilla/readability | Apache-2.0 | HTML 正文抽取算法（internal/html） |
| storytold/craft-libs | MIT OR Apache-2.0 | OPC 容器与 DOCX/PPTX/XLSX 读取器语义 |
| LaurenzV/hayro | Apache-2.0 | PDF 对象层/解释器/字体的模块参照 |
| pdf.js（mozilla/pdf.js） | Apache-2.0 | CFF 标准字符串表、字体编码核对 |
| docling（docling-project/docling） | MIT | DOCX 编号格式语义 |
| adobe-type-tools/cmap-resources | BSD-3-Clause + Adobe 声明 | 预定义 CMap 数据（派生为 cmaps.bin） |
| Adobe Glyph List | Adobe 版权声明条款 | 字形名 → Unicode 映射 |
| Apache POI | Apache-2.0 | OOXML 测试样本 |
| commonmark-spec | CC-BY-SA 4.0 | Markdown 规范文本（测试夹具） |

**随库分发的每个数据文件**（内嵌 CMap 表、测试样本）的来源、许可与
SHA-256 逐项登记于 [ATTRIBUTION.md](ATTRIBUTION.md)。文档解析不执行
文档内脚本与宏，不落盘。
