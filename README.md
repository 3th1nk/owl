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
- `Parse` 接受 `context`：PDF 路径响应取消；输入带资源上限（解析嵌套深度、内容流操作数数量、OOXML 条目与部件体积、XLSX 输出总量）；不执行文档内脚本与宏，不落盘。

## 状态

开发中，尚未发布。

- 轻格式已可用：HTML（Readability 正文抽取）、DOCX、XLSX、PPTX、TXT、CSV、Markdown。
- PDF 数字版文本路径已可用：加密（R2–R6）、容错解析、字体编码、标题推断、列表、线框表格与多栏阅读顺序。
- 扫描件 OCR（PP-OCRv6 small 三件套）与表格结构识别（SLANet-plus）随 `ocr` 子包提供：整页图像出文本行，表格区域裁剪图出逻辑网格（行列跨度）与逐格文本。
- 未做：DOCX 修订/公式转 LaTeX、PPTX 图表与 SmartArt；PDF 页面渲染（图文混排扫描页的栅格化）属后续批次。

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
第三方代码与数据的来源、许可见 [NOTICE](NOTICE) 与 [ATTRIBUTION.md](ATTRIBUTION.md)。
