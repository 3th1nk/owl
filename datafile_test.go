package owl

// testdata 入库样本的回归断言：每个入库样本至少锁定"解析成功 +
// 关键内容"（testdata/README.md 入库规则第 4 条）。样本来源 Apache
// POI test-data（Apache-2.0），见 NOTICE。

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
)

func parseFile(t *testing.T, name string) *Document {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	doc, err := Parse(context.Background(), NewSource(name, bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("%s: Parse: %v", name, err)
	}
	return doc
}

func TestSamplePOIDocx(t *testing.T) {
	doc := parseFile(t, "testdata/docx/poi-table.docx")
	// SDT 行穿透：表格单元格文本（POI Bug66263 SDT row test）。
	found := ""
	Walk(doc, func(n *Node) bool {
		if n.Table != nil {
			for _, row := range n.Table.Cells {
				for _, c := range row {
					found += c.Text + "|"
				}
			}
		}
		return true
	})
	if !strings.Contains(found, "SDT Cell 1") || !strings.Contains(found, "SDT Cell 2") {
		t.Errorf("SDT 表格穿透 = %q", found)
	}

	doc2 := parseFile(t, "testdata/docx/poi-55733.docx")
	text2 := ""
	Walk(doc2, func(n *Node) bool {
		if n.Text != "" {
			text2 += n.Text
		}
		return true
	})
	if text2 == "" {
		t.Errorf("poi-55733.docx 无文本")
	}
}

func TestSamplePOIPptx(t *testing.T) {
	doc := parseFile(t, "testdata/pptx/poi-49386-null-dates.pptx")
	hasTitle := false
	Walk(doc, func(n *Node) bool {
		if n.Text == "Title" {
			hasTitle = true
		}
		return true
	})
	if !hasTitle {
		t.Errorf("poi-49386 缺 Title")
	}
	// 纯图片样本：解析成功且含图片节点。
	doc2 := parseFile(t, "testdata/pptx/poi-picture-transparency.pptx")
	pics := 0
	Walk(doc2, func(n *Node) bool {
		if n.Type == LabelPicture {
			pics++
		}
		return true
	})
	if pics == 0 {
		t.Errorf("poi-picture-transparency 无图片节点")
	}
}

func TestSamplePOIXlsx(t *testing.T) {
	doc := parseFile(t, "testdata/xlsx/poi-59021.xlsx")
	found := ""
	Walk(doc, func(n *Node) bool {
		if n.Table != nil {
			for _, row := range n.Table.Cells {
				for _, c := range row {
					found += c.Text
				}
			}
		}
		return true
	})
	if !strings.Contains(found, "Destination") || !strings.Contains(found, "Abkhazia") {
		t.Errorf("poi-59021 表头/数据缺失: %q", found)
	}
}
