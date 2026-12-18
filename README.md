<div align="center">
  <img src="docs/assets/lockup-horizontal.png" alt="owl · universal document parsing" width="440">
</div>

# owl

纯 Go 通用文档解析库：把主流文档格式解析为统一的树形结构化数据（IR），并提供 Markdown / JSON 等导出。

> 吉祥物：戴圆框眼镜与学位帽、系领结的猫头鹰，站在一行文档上（品牌资产见 [docs/assets](docs/assets)）。

## 特性

- 纯 Go、单二进制：`CGO_ENABLED=0`，无外部进程与服务依赖。
- 一个 import 即用全部内置格式，自动探测并分发。
- 统一 IR：导出、检索、分块等下游只需写一份代码。
- 内嵌纯 Go OCR 与表格结构识别权重（`ocr` 子包），支持 SIMD CPU 推理与可选 GPU 加速（macOS `mps`、Linux/Windows `cuda`，均为纯 Go 接入）。
- `Parse` 接受 `context` 响应取消；输入带资源上限（解析嵌套深度、流解压体积、内容流操作数、OOXML 条目与部件体积、XLSX 输出总量）；不执行文档内脚本与宏，不落盘。

## 状态

开发中，尚未发布。

- 轻格式与图片已可用：HTML（Readability 正文抽取与原树 DOM 溯源）、DOCX（含编号/修订/OMML 公式转 LaTeX/内容控件/脚注批注）、XLSX（含数值格式/字体样式/独立表格部件/超链接批注）、PPTX（含分组/图表/SmartArt）、TXT、CSV、Markdown，以及原生图片（JPEG 含 EXIF 方向 / PNG / GIF / BMP / 多帧 TIFF / WebP，接入 OCR 引擎）。
- 输入格式广度：另支持 TSV、RTF、MHTML、EML、EPUB（按 spine 阅读序）、ODF（ODT/ODS/ODP）、OFD 与旧版二进制 Office（.doc/.xls/.ppt）的文本/表格抽取。
- PDF 数字版文本路径已可用：加密（R2–R6）、容错解析、字体与预定义 CMap/Base-14 度量、两段式词界、Tagged PDF 结构树（标题/列表/表格/跨页续表/Alt 替代文本）、书签层级锚定与校正、线框表格（含合并单元格）与多栏阅读顺序。
- 扫描件 OCR（PP-OCRv6 small 三件套）与表格结构识别（SLANet-plus）随 `ocr` 子包提供：整页单图 PDF 与图片直接出文本（PDF 图文混排/多图页自动整页栅格化，缺省 200 DPI，`owl.WithRenderDPI`/CLI `-render-dpi` 可配），表格区域裁剪图出逻辑网格（行列跨度）与逐格文本。
- PDF 页面光栅化（OCR 级）：内嵌图像/内联图像（Flate/CCITT/JBIG2/JPEG 2000）、路径填充/描边/裁剪、16 种混合模式与软蒙版 `/SMask`、Form XObject 递归、渐变着色（轴向/径向/网格 4–7）与平铺/渐变图案、注释 `/AP` 外观流与常用无 `/AP` 注释默认外观、嵌入字体轮廓（TrueType/OpenType、CFF、Type 1、Type 3、Type0 嵌入式/预定义 CMap、seac）；非嵌入字体以内嵌 Droid Sans Fallback（Apache-2.0）替代出字；`/CropBox` 与 `/Rotate` 按显示方向渲染。公共 API `owl.RenderPage` 按页输出位图（`*image.RGBA`，编码格式由业务层选择；`WithRenderDPI` 控制分辨率）。
- 版面检测（PP-DocLayoutV2，Apache-2.0 官方 ONNX，204MB 不内嵌）随 `ocr` 子包可选提供：`owl.WithLayoutModelDir(dir)` + `owl.WithLayout(engine)` 注入后，扫描页按版面区域装配——标题区域升 `title`（doc_title L1 / paragraph_title L2）、页眉页脚页码进 `furniture` 层、区域阅读序双 key 排序；CLI 加 `-layout-model-dir` 启用。
- 渲染降级边界：ICC 色彩管理精确转换（按分量数近似设备空间）与无色彩空间的多分量 JPEG 2000 色块按 OCR 级保真边界降级；超大 JPX 自动降分辨率渲染。

对拍基线见 [docs/benchmarks.md](docs/benchmarks.md)，设计与里程碑见 [docs/design.md](docs/design.md)，外部模型与资源清单见 [docs/models.md](docs/models.md)。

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

把 PDF 页面渲染为位图（独立重新解析，页码 1 起始）：

```go
res, err := owl.RenderPage(ctx, pdfData, 1, owl.WithRenderDPI(150))
// res.Image 为 *image.RGBA；PNG/JPEG 等编码由业务层选择
```

## 许可证

本库以 **Apache-2.0** 发布，见 [LICENSE](LICENSE)。无强制复制义务的附加条款。
第三方代码与数据的来源、许可见 [NOTICE](NOTICE) 与 [ATTRIBUTION.md](ATTRIBUTION.md)。
