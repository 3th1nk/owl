// owl 命令行工具：解析文档并导出文本、Markdown 或 JSON。
// 用法：owl [-format text|md|json] [-password 密码] [-o 输出文件] <输入文件>
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/3th1nk/owl"
	"github.com/3th1nk/owl/ocr"
)

func main() {
	format := flag.String("format", "text", "导出格式：text | md | json")
	out := flag.String("o", "", "输出文件（缺省为标准输出）")
	password := flag.String("password", "", "加密文档的密码")
	rtlDst := flag.String("rtl-dst", "visual", "RTL 连字 dst 序：visual（跟随 poppler 反转）| logical（规范逻辑序直出，修复 lam-alef 颠倒）")
	useOCR := flag.Bool("ocr", false, "启用扫描页 OCR（无文本层的整页图像页）")
	ocrModelDir := flag.String("ocr-model-dir", "", "OCR 模型目录（含 det.onnx/rec.onnx/cls.onnx/dict.txt；缺省用内嵌 small 权重）")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "owl：纯 Go 通用文档解析库的命令行工具\n\n用法：owl [-format text|md|json] [-password 密码] [-rtl-dst visual|logical] [-ocr] [-o 输出文件] <输入文件>\n\n格式：\n  text  纯文本投影（缺省）\n  md    Markdown 投影\n  json  IR 序列化\n")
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

	opts := []owl.Option{owl.WithPassword(*password)}
	if *useOCR {
		engOpts := []ocr.Option{}
		if *ocrModelDir != "" {
			engOpts = append(engOpts, ocr.WithModelDir(*ocrModelDir))
		}
		engine, err := ocr.New(engOpts...)
		if err != nil {
			fmt.Fprintf(os.Stderr, "owl: OCR 引擎初始化失败: %v\n", err)
			os.Exit(1)
		}
		opts = append(opts, owl.WithOCR(engine))
	}
	if *rtlDst == "logical" {
		opts = append(opts, owl.WithRTLDstOrder(owl.RTLDstLogical))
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
		fmt.Fprintf(os.Stderr, "owl: 未知格式 %q（可选 text|md|json）\n", *format)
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
