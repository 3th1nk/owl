// owl 命令行工具：解析文档并导出文本、Markdown、HTML、content_list 或 JSON。
// 用法：owl [-format text|md|html|content_list|json] [-password 密码] [-o 输出文件] <输入文件>
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/3th1nk/owl"
	"github.com/3th1nk/owl/ocr"
)

func main() {
	format := flag.String("format", "text", "导出格式：text | md | html | epub | docx | pdf | content_list | json")
	out := flag.String("o", "", "输出文件（缺省为标准输出）")
	password := flag.String("password", "", "加密文档的密码")
	rtlDst := flag.String("rtl-dst", "visual", "RTL 连字 dst 序：visual（跟随 poppler 反转）| logical（规范逻辑序直出，修复 lam-alef 颠倒）")
	useOCR := flag.Bool("ocr", false, "启用扫描页 OCR（无文本层的扫描页；单张整页图用原始像素，图文混排/多图页整页渲染）")
	renderDPI := flag.Int("render-dpi", 0, "PDF 扫描页栅格化 OCR 分辨率（DPI，缺省 200；仅图文混排/多图页需整页渲染时生效）")
	ocrModelDir := flag.String("ocr-model-dir", "", "OCR 模型目录（含 det.onnx/rec.onnx/cls.onnx/dict.txt；缺省用内嵌 small 权重）")
	ocrRecModelDir := flag.String("ocr-rec-model-dir", "", "识别模型目录（含 rec.onnx；多语种识别用，优先于 -ocr-model-dir 的 rec.onnx；模型自带字符表，无需另备 dict.txt；检测与方向分类沿用内嵌权重）")
	ocrBackend := flag.String("ocr-backend", "", "OCR 推理后端（compute 注册名，如 mps、cuda；缺省 go=gobackend CPU）")
	layoutModelDir := flag.String("layout-model-dir", "", "版面模型目录（含 layout.onnx，PP-DocLayoutV2 官方 ONNX；设置后扫描页/图片按版面区域装配：区域路由、标题升级、阅读序）")
	formulaModelDir := flag.String("formula-model-dir", "", "公式识别模型目录（含 formula.onnx 与 tokenizer.json，PP-FormulaNet_plus-M；须配 -layout-model-dir，display_formula 区域出 LaTeX 块、inline_formula 区域写回行文本）")
	altText := flag.Bool("alt", true, "Tagged PDF /Alt 替代文本（图像/公式的可读描述）作为正文产出")
	mediaDir := flag.String("media-dir", "", "媒体根目录（设置后启用 PDF 图片提取；库托管 <root>/<文档名>-<摘要前8>/ 子目录隔离多文档）")
	deskew := flag.Bool("deskew", false, "扫描页小角度倾斜矫正（投影法，±5° 内检测，达 0.3° 才旋转）")
	pages := flag.String("pages", "", "PDF 页码选择（1,3-5 形式，1 基原文档页码；只解析选中页，IR 页码不重排）")
	pdfFont := flag.String("pdf-font", "", "PDF 导出的 CJK 嵌入字体（TrueType 路径；文档含非拉丁文本时必须提供；导出时按用到字形子集嵌入）")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "owl：纯 Go 通用文档解析库的命令行工具\n\n用法：owl [-format text|md|html|epub|docx|pdf|content_list|json] [-password 密码] [-rtl-dst visual|logical] [-ocr] [-o 输出文件] <输入文件>\n\n格式：\n  text          纯文本投影（缺省）\n  md            Markdown 投影\n  html          语义 HTML 投影\n  epub          EPUB 3 容器（媒体内嵌，配合 -media-dir 使用）\n  docx          DOCX 内容保真导出（标题/列表/表格/图片，公式为 latex 文本）\n  pdf           PDF 导出（带版面几何按原位排版，否则 reflow 自动分页；西文 base14 零嵌入；CJK 需 -pdf-font）\n  content_list  MinerU 兼容块级 JSON（type+bbox）\n  json          IR 序列化\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	input := flag.Arg(0)

	f, err := os.Open(input)
	if err != nil {
		fmt.Fprintf(os.Stderr, "owl: 打开输入失败: %v\n", err)
		os.Exit(1)
	}
	defer f.Close()

	opts := []owl.Option{owl.WithPassword(*password), owl.WithAltText(*altText)}
	if *useOCR {
		engOpts := []ocr.Option{}
		if *ocrModelDir != "" {
			engOpts = append(engOpts, ocr.WithModelDir(*ocrModelDir))
		}
		if *ocrRecModelDir != "" {
			engOpts = append(engOpts, ocr.WithRecModelDir(*ocrRecModelDir))
		}
		if *ocrBackend != "" {
			engOpts = append(engOpts, ocr.WithBackend(*ocrBackend))
		}
		if *layoutModelDir != "" {
			engOpts = append(engOpts, ocr.WithLayoutModelDir(*layoutModelDir))
		}
		if *deskew {
			engOpts = append(engOpts, ocr.WithDeskew(true))
		}
		if *formulaModelDir != "" {
			engOpts = append(engOpts, ocr.WithFormulaModelDir(*formulaModelDir))
		}
		engine, err := ocr.New(engOpts...)
		if err != nil {
			fmt.Fprintf(os.Stderr, "owl: OCR 引擎初始化失败: %v\n", err)
			os.Exit(1)
		}
		hintRuntime()
		opts = append(opts, owl.WithOCR(engine))
		if *layoutModelDir != "" {
			opts = append(opts, owl.WithLayout(engine))
		}
		if *formulaModelDir != "" {
			opts = append(opts, owl.WithFormula(engine))
		}
	}
	if *rtlDst == "logical" {
		opts = append(opts, owl.WithRTLDstOrder(owl.RTLDstLogical))
	}
	if *mediaDir != "" {
		opts = append(opts, owl.WithMediaDir(*mediaDir), owl.WithPDFMedia(true))
	}
	if *pages != "" {
		opts = append(opts, owl.WithPages(*pages))
	}
	if *renderDPI > 0 {
		opts = append(opts, owl.WithRenderDPI(*renderDPI))
	}
	if *pdfFont != "" {
		opts = append(opts, owl.WithPDFFont(*pdfFont))
	}
	doc, err := owl.Parse(context.Background(), owl.NewSource(input, f), opts...)
	if err != nil {
		fmt.Fprintf(os.Stderr, "owl: 解析失败: %v\n", err)
		os.Exit(1)
	}

	var data []byte
	switch *format {
	case "text":
		data = []byte(owl.Text(doc))
	case "md":
		data = []byte(owl.Markdown(doc))
	case "html":
		data = []byte(owl.HTML(doc))
	case "pdf":
		var buf bytes.Buffer
		if err := owl.PDF(doc, &buf, opts...); err != nil {
			fmt.Fprintf(os.Stderr, "owl: PDF 导出失败: %v\n", err)
			os.Exit(1)
		}
		data = buf.Bytes()
	case "docx":
		var buf bytes.Buffer
		if err := owl.DOCX(doc, &buf); err != nil {
			fmt.Fprintf(os.Stderr, "owl: DOCX 导出失败: %v\n", err)
			os.Exit(1)
		}
		data = buf.Bytes()
	case "epub":
		var buf bytes.Buffer
		if err := owl.EPUB(doc, &buf); err != nil {
			fmt.Fprintf(os.Stderr, "owl: EPUB 导出失败: %v\n", err)
			os.Exit(1)
		}
		data = buf.Bytes()
	case "content_list":
		data, err = owl.ContentList(doc)
		if err != nil {
			fmt.Fprintf(os.Stderr, "owl: content_list 序列化失败: %v\n", err)
			os.Exit(1)
		}
	case "json":
		data, err = owl.MarshalJSON(doc)
		if err != nil {
			fmt.Fprintf(os.Stderr, "owl: JSON 序列化失败: %v\n", err)
			os.Exit(1)
		}
		// JSON 以行为单位阅读时换行美化。
		var pretty map[string]any
		if json.Unmarshal(data, &pretty) == nil {
			if pretty2, e := json.MarshalIndent(pretty, "", "  "); e == nil {
				data = pretty2
			}
		}
	default:
		fmt.Fprintf(os.Stderr, "owl: 未知格式 %q（可选 text|md|html|epub|docx|pdf|content_list|json）\n", *format)
		os.Exit(2)
	}

	if *out == "" {
		os.Stdout.Write(data)
		fmt.Println()
		return
	}
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "owl: 写出失败: %v\n", err)
		os.Exit(1)
	}
}

// hintRuntime 打印一次性运行时提示(设计 8.2/O5):非 SIMD 构建慢一到两个
// 数量级。历史上 darwin/arm64 + SIMD 的 gobackend SME 内核存在输出不确定
// 缺陷(gomlx/compute#108),曾要求部署侧注入 GOMLX_GO_SIMD_SME=false;
// 上游 v0.1.42(#109)修复并在修复版本复跑通过(2026-12-14),提示移除,
// ocr/determinism_test.go 保留作上游回归警报。
func hintRuntime() {
	if !ocr.Capabilities().SIMD {
		fmt.Fprintln(os.Stderr, "owl: 提示:当前构建未启用 GOEXPERIMENT=simd,OCR 推理慢一到两个数量级(构建时设置 GOEXPERIMENT=simd 可启用 SIMD 核)")
	}
}
