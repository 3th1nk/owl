package owl

import (
	"strings"
	"testing"
)

// 输入侧广度批的入库样本断言：LibreOffice 由自写内容导出的
// DOC/RTF/ODT/ODS/ODP/XLS 与 POI 小样本、ofdrw OFD 样本。

func collectText(doc *Document) string {
	var b strings.Builder
	Walk(doc, func(n *Node) bool {
		if n.Text != "" {
			b.WriteString(n.Text)
			b.WriteByte('\n')
		}
		if n.Table != nil {
			for _, row := range n.Table.Cells {
				for _, c := range row {
					if c.Text != "" {
						b.WriteString(c.Text)
						b.WriteByte('\n')
					}
				}
			}
		}
		return true
	})
	return b.String()
}

func TestSampleRTF(t *testing.T) {
	doc := parseFile(t, "testdata/rtf/sample-rtf.rtf")
	if doc.Format != FormatRTF {
		t.Fatalf("Format = %q", doc.Format)
	}
	txt := collectText(doc)
	for _, want := range []string{"标题一", "这是第一段正文。", "小节一", "项目甲", "列A", "甲1"} {
		if !strings.Contains(txt, want) {
			t.Errorf("RTF 缺少 %q:\n%s", want, txt)
		}
	}
	// LO 导出的标题样式应识别为 heading 1/2。
	var titles, sections int
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTitle && n.Level == 1 {
			titles++
		}
		if n.Type == LabelSectionHeader && n.Level == 2 {
			sections++
		}
		return true
	})
	if titles == 0 || sections == 0 {
		t.Errorf("RTF 标题识别不足: title=%d section=%d", titles, sections)
	}
}

func TestSampleODT(t *testing.T) {
	doc := parseFile(t, "testdata/odt/sample-odt.odt")
	if doc.Format != FormatODT {
		t.Fatalf("Format = %q", doc.Format)
	}
	txt := collectText(doc)
	for _, want := range []string{"标题一", "这是第一段正文。", "小节一", "项目甲", "列A", "甲1", "乙2"} {
		if !strings.Contains(txt, want) {
			t.Errorf("ODT 缺少 %q:\n%s", want, txt)
		}
	}
	foundTable := false
	var h1, h2 bool
	Walk(doc, func(n *Node) bool {
		if n.Table != nil && n.Table.Rows == 3 && n.Table.Cols == 2 {
			foundTable = true
		}
		if n.Type == LabelTitle && n.Level == 1 && n.Text == "标题一" {
			h1 = true
		}
		if n.Type == LabelSectionHeader && n.Level == 2 && n.Text == "小节一" {
			h2 = true
		}
		return true
	})
	if !foundTable {
		t.Error("ODT 应解析出 3x2 表格")
	}
	// P1 段落样式经 parent-style-name=Heading_20_1 继承识别为标题。
	if !h1 || !h2 {
		t.Errorf("ODT 标题层级不符: h1=%v h2=%v", h1, h2)
	}
}

func TestSampleODS(t *testing.T) {
	doc := parseFile(t, "testdata/ods/sample-ods.ods")
	if doc.Format != FormatODS {
		t.Fatalf("Format = %q", doc.Format)
	}
	root := doc.Node(doc.Root)
	if len(root.Children) != 1 {
		t.Fatalf("sheet 数 = %d", len(root.Children))
	}
	g := doc.Node(root.Children[0])
	if g.Group == nil || g.Group.Kind != GroupSheet || g.Group.Label != "ERIS Rates & Codes" {
		t.Errorf("sheet 容器不符: %+v", g.Group)
	}
	txt := collectText(doc)
	for _, want := range []string{"Destination", "Rate (USD)", "Abkhazia - Fixed", "0.1345", "10/02/2016"} {
		if !strings.Contains(txt, want) {
			t.Errorf("ODS 缺少 %q:\n%s", want, txt)
		}
	}
}

func TestSampleODP(t *testing.T) {
	doc := parseFile(t, "testdata/odp/sample-odp.odp")
	if doc.Format != FormatODP {
		t.Fatalf("Format = %q", doc.Format)
	}
	root := doc.Node(doc.Root)
	if len(root.Children) != 1 {
		t.Fatalf("slide 数 = %d", len(root.Children))
	}
	if g := doc.Node(root.Children[0]); g.Group == nil || g.Group.Kind != GroupSlide {
		t.Errorf("slide 容器不符: %+v", g)
	}
	if txt := collectText(doc); !strings.Contains(txt, "Title") {
		t.Errorf("ODP 正文缺失: %q", txt)
	}
}

func TestSampleDOC(t *testing.T) {
	doc := parseFile(t, "testdata/doc/sample-doc.doc")
	if doc.Format != FormatDOC {
		t.Fatalf("Format = %q", doc.Format)
	}
	txt := collectText(doc)
	for _, want := range []string{"标题一", "这是第一段正文。", "小节一", "项目甲", "列A", "甲1"} {
		if !strings.Contains(txt, want) {
			t.Errorf("DOC 缺少 %q:\n%s", want, txt)
		}
	}
	// 样式表 + PAPX FKP 标题层级：Heading 1 → Title L1、Heading 2 → SectionHeader L2。
	var h1, h2 bool
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTitle && n.Level == 1 && n.Text == "标题一" {
			h1 = true
		}
		if n.Type == LabelSectionHeader && n.Level == 2 && n.Text == "小节一" {
			h2 = true
		}
		return true
	})
	if !h1 || !h2 {
		t.Errorf("DOC 标题层级未识别: h1=%v h2=%v", h1, h2)
	}
}

func TestSampleXLS(t *testing.T) {
	doc := parseFile(t, "testdata/xls/sample-xls.xls")
	if doc.Format != FormatXLS {
		t.Fatalf("Format = %q", doc.Format)
	}
	root := doc.Node(doc.Root)
	if len(root.Children) != 1 {
		t.Fatalf("sheet 数 = %d", len(root.Children))
	}
	g := doc.Node(root.Children[0])
	if g.Group == nil || g.Group.Kind != GroupSheet || g.Group.Label != "ERIS Rates & Codes" {
		t.Errorf("sheet 容器不符: %+v", g.Group)
	}
	txt := collectText(doc)
	for _, want := range []string{"Destination", "Rate (USD)", "Abkhazia - Fixed", "0.1345", "10/02/2016"} {
		if !strings.Contains(txt, want) {
			t.Errorf("XLS 缺少 %q:\n%s", want, txt)
		}
	}

	// 日期格式转换（1900 日期窗口）：序列 1 → 2000-01-01（内部计算）。
	doc2 := parseFile(t, "testdata/xls/poi-1900-date.xls")
	if txt2 := collectText(doc2); !strings.Contains(txt2, "2000-01-01") {
		t.Errorf("XLS 日期格式转换不符: %q", txt2)
	}
}

func TestSamplePPT(t *testing.T) {
	doc := parseFile(t, "testdata/ppt/poi-49648.ppt")
	if doc.Format != FormatPPT {
		t.Fatalf("Format = %q", doc.Format)
	}
	root := doc.Node(doc.Root)
	if len(root.Children) == 0 {
		t.Fatal("无幻灯片节点")
	}
	for _, id := range root.Children {
		if g := doc.Node(id); g.Group == nil || g.Group.Kind != GroupSlide {
			t.Errorf("slide 容器不符: %+v", g)
		}
	}
	txt := collectText(doc)
	if !strings.Contains(txt, "Test {txtTot}") || !strings.Contains(txt, "Another {txtTot}") {
		t.Errorf("PPT 文本缺失: %q", txt)
	}

	// 文本仅存于 SlideListWithText（Slide 容器无文本原子）的回退路径。
	doc2 := parseFile(t, "testdata/ppt/poi-45537-footer.ppt")
	txt2 := collectText(doc2)
	if !strings.Contains(txt2, "Power Point") || !strings.Contains(txt2, "Header Footer") {
		t.Errorf("PPT SlideListWithText 文本缺失: %q", txt2)
	}
}

func TestSampleOFD(t *testing.T) {
	doc := parseFile(t, "testdata/ofd/ofdrw-helloworld.ofd")
	if doc.Format != FormatOFD {
		t.Fatalf("Format = %q", doc.Format)
	}
	if txt := collectText(doc); !strings.Contains(txt, "你好呀，OFD Reader&Writer！") {
		t.Errorf("OFD 文本缺失: %q", txt)
	}
	if len(doc.Pages) != 1 {
		t.Errorf("Pages = %d, 期望 1", len(doc.Pages))
	}
}
