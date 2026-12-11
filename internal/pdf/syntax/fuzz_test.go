package syntax

import (
	"os"
	"path/filepath"
	"testing"
)

// FuzzParse 对象层模糊测试（设计十二章强制项：对象层启用原生 fuzz）。
// 覆盖 xref 解析/修复、对象图解析、滤镜链与标准加密派生。种子取
// testdata/pdf 的小样本（入库样本是天然语料）。
func FuzzParse(f *testing.F) {
	seeds, _ := filepath.Glob("../../testdata/pdf/*.pdf")
	for _, p := range seeds {
		if data, err := os.ReadFile(p); err == nil && len(data) < 200<<10 {
			f.Add(data)
		}
	}
	f.Add([]byte("%PDF-1.4\n1 0 obj << /Type /Catalog >> endobj\ntrailer << /Root 1 0 R >>\n%%EOF"))
	f.Add([]byte("not a pdf"))

	f.Fuzz(func(t *testing.T, data []byte) {
		doc, err := Open(data, Limits{MaxObjects: 4096, MaxStream: 1 << 20, MaxDepth: 32, MaxTotalData: 8 << 20})
		if err != nil {
			return
		}
		// 触发目录/页树/对象解析与流读取。
		if root := doc.Root(); root != nil {
			_ = doc.Resolve(root.Get("Pages"))
		}
		for num := 1; num <= 32; num++ {
			if d := doc.DictNum(num); d != nil {
				_ = doc.Resolve(d.Get("Contents"))
			}
		}
	})
}
