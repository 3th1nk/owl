# owl

纯 Go 通用文档解析库：把主流文档格式解析为统一的树形结构化数据（IR），并提供 Markdown / JSON 等导出。

> 消歧：本库与 W3C 的 OWL（Web Ontology Language）无关。

## 特性

- 纯 Go、单二进制：`CGO_ENABLED=0`，无外部进程与服务依赖。
- 一个 import 即用全部内置格式，自动探测并分发。
- 统一 IR：导出、检索、分块等下游只需写一份代码。
- 全部接口接受 `context`，可取消、有资源上限。

## 状态

开发中。P1 轻格式全部交付（HTML、DOCX、XLSX、PPTX、TXT、CSV、Markdown）；PDF 数字版文本路径已可用（S0-a 最小闭环，标题推断、表格装配与 OCR 属 P2/P4 后续），见 [docs/design.md](docs/design.md)。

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

Apache-2.0，见 [LICENSE](LICENSE)。
