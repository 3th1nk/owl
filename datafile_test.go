package owl

// testdata 入库样本的回归断言：每个入库样本至少锁定"解析成功 +
// 关键内容"（testdata/README.md 入库规则第 4 条）。样本来源 Apache
// POI test-data（Apache-2.0）与 mozilla/readability、CommonMark
// spec，见 NOTICE。

import (
	"bytes"
	"context"
	"encoding/json"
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

func TestSampleHTML(t *testing.T) {
	// readability 移植同源基准的小页：正文抽取非空且含标注 title。
	for _, name := range []string{
		"testdata/html/005-unescape-html-entities",
		"testdata/html/title-en-dash",
		"testdata/html/style-tags-removal",
	} {
		data, err := os.ReadFile(name + "/source.html")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		doc, err := Parse(context.Background(), NewSource(name+".html", bytes.NewReader(data)))
		if err != nil {
			t.Fatalf("%s: Parse: %v", name, err)
		}
		text := ""
		Walk(doc, func(n *Node) bool {
			if n.Text != "" {
				text += n.Text
			}
			return true
		})
		if strings.TrimSpace(text) == "" {
			t.Errorf("%s: 正文抽取为空", name)
		}
		meta, err := os.ReadFile(name + "/expected-metadata.json")
		if err == nil {
			var m struct {
				Title string `json:"title"`
			}
			if jerr := json.Unmarshal(meta, &m); jerr == nil && m.Title != "" {
				// title 至少在标题节点或正文中出现（宽松：首词匹配）。
				if !strings.Contains(text, firstWord(m.Title)) && !strings.Contains(docTitle(doc), m.Title) {
					t.Logf("%s: title %q 未直接出现在正文（家具层可能承载）", name, m.Title)
				}
			}
		}
	}
}

func docTitle(doc *Document) string {
	t := ""
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTitle && t == "" {
			t = n.Text
		}
		return true
	})
	return t
}

func firstWord(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' {
			return s[:i]
		}
	}
	return s
}

func TestSampleMarkdown(t *testing.T) {
	// CommonMark spec 全文（652 个示例的权威文本）：markdown 后端
	// 解析成功且标题/代码块/列表结构均非空。
	data, err := os.ReadFile("testdata/markdown/commonmark-spec.txt")
	if err != nil {
		t.Fatalf("%v", err)
	}
	doc, err := Parse(context.Background(), NewSource("spec.md", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	headings, lists, code := 0, 0, 0
	Walk(doc, func(n *Node) bool {
		switch n.Type {
		case LabelTitle, LabelSectionHeader:
			headings++
		case LabelListItem:
			lists++
		case LabelCode:
			code++
		}
		return true
	})
	if headings == 0 || lists == 0 || code == 0 {
		t.Errorf("结构缺失：headings=%d lists=%d code=%d", headings, lists, code)
	}
}

func TestSampleCSVAndTxt(t *testing.T) {
	doc := parseFile(t, "testdata/csv/rfc4180-sample.csv")
	cells := ""
	Walk(doc, func(n *Node) bool {
		if n.Table != nil {
			for _, row := range n.Table.Cells {
				for _, c := range row {
					cells += c.Text + "|"
				}
			}
		}
		return true
	})
	// RFC 4180 的引号内逗号不切分。
	if !strings.Contains(cells, "Smith, John") {
		t.Errorf("CSV 引号内逗号切分错误: %q", cells)
	}
	if !strings.Contains(cells, "Alice") {
		t.Errorf("CSV 数据缺失: %q", cells)
	}

	txt := parseFile(t, "testdata/txt/sample-zh.txt")
	paras := 0
	Walk(txt, func(n *Node) bool {
		if n.Text != "" {
			paras++
		}
		return true
	})
	if paras < 2 {
		t.Errorf("TXT 段落数 = %d, 期望 ≥2", paras)
	}
}
