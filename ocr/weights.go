package ocr

// 内嵌 PP-OCRv6 small 三件套权重与识别字典（O4）。来源与许可登记见
// NOTICE 与 ATTRIBUTION.md；外部目录加载其它档位用 WithModelDir。

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
)

//go:embed weights/det.onnx weights/rec.onnx weights/cls.onnx weights/table.onnx weights/dict.txt
var weightsFS embed.FS

// readModel 按约定名取模型文件：外部目录（WithModelDir）优先，缺省
// 走内嵌权重。
func readModel(dir, name string) ([]byte, error) {
	if dir != "" {
		return os.ReadFile(filepath.Join(dir, name))
	}
	data, err := weightsFS.ReadFile("weights/" + name)
	if err != nil {
		return nil, fmt.Errorf("ocr: embedded weight %s: %w", name, err)
	}
	return data, nil
}

// recDir 返回识别模型来源目录：多语种专用的 RecModelDir 优先于全量的
// ModelDir；两者都缺省时为空（走内嵌权重）。
func (o *Options) recDir() string {
	if o.RecModelDir != "" {
		return o.RecModelDir
	}
	return o.ModelDir
}

// readDict 取识别字典：外部识别目录的 dict.txt 优先，其次 ModelDir，
// 最后内嵌。仅当识别模型未自带字符表时用到。
func (o *Options) readDict() ([]byte, error) {
	if o.RecModelDir != "" {
		if data, err := os.ReadFile(filepath.Join(o.RecModelDir, "dict.txt")); err == nil {
			return data, nil
		}
	}
	return readModel(o.ModelDir, "dict.txt")
}
