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
		return nil, fmt.Errorf("ocr: 内嵌权重 %s: %w", name, err)
	}
	return data, nil
}
