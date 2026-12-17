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

	// 演讲者备注（NotesAtom.slideIdRef 绑定，notes 层）。
	doc3 := parseFile(t, "testdata/ppt/poi-basic.ppt")
	txt3 := collectText(doc3)
	if !strings.Contains(txt3, "These are the notes for page 1") || !strings.Contains(txt3, "These are the notes on page two") {
		t.Errorf("PPT 备注文本缺失: %q", txt3)
	}
	noteNodes := 0
	Walk(doc3, func(n *Node) bool {
		if n.Layer == LayerNotes && n.Attrs["ppt.notes"] == true {
			noteNodes++
		}
		return true
	})
	if noteNodes < 2 {
		t.Errorf("PPT 备注节点数 = %d, 期望 ≥2", noteNodes)
	}
}

// TestSampleXLSFontAndLink 验证 XLS 的 XF 字体样式（name/size）与 HLINK 超链接。
func TestSampleXLSFontAndLink(t *testing.T) {
	doc := parseFile(t, "testdata/xls/poi-with-hyperlink.xls")
	if doc.Format != FormatXLS {
		t.Fatalf("Format = %q", doc.Format)
	}
	var linkOK, fontOK bool
	Walk(doc, func(n *Node) bool {
		if n.Table == nil {
			return true
		}
		for _, row := range n.Table.Cells {
			for _, c := range row {
				if c.Text == "Foo" && c.Attrs != nil && c.Attrs["xls.link"] == "http://poi.apache.org/" {
					linkOK = true
				}
				if c.Style != nil && c.Style.FontName == "Arial" && c.Style.FontSize == 10 {
					fontOK = true
				}
			}
		}
		return true
	})
	if !linkOK {
		t.Error("XLS HLINK 超链接未落到 xls.link")
	}
	if !fontOK {
		t.Error("XLS XF 字体样式（Arial 10）未落到 Cell.Style")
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

// TestSampleDOCRich 验证 DOC 富样本：标题、表格（表头/跨列/跨行网格占位）、
// 页眉页脚（家具层）、脚注（备注层）与无序列表。
func TestSampleDOCRich(t *testing.T) {
	doc := parseFile(t, "testdata/doc/sample-doc-rich.doc")
	if doc.Format != FormatDOC {
		t.Fatalf("Format = %q", doc.Format)
	}
	var (
		tables         []*TableData
		header, footer string
		footnote       bool
		endnoteOK      bool
		linkOK         bool
		listItems      int
	)
	Walk(doc, func(n *Node) bool {
		if n.Table != nil {
			tables = append(tables, n.Table)
		}
		if n.Layer == LayerFurniture && n.Attrs["doc.part"] == "header" && n.Text == "页眉文字" {
			header = n.Text
		}
		if n.Layer == LayerFurniture && n.Attrs["doc.part"] == "footer" && n.Text == "页脚文字" {
			footer = n.Text
		}
		if n.Layer == LayerNotes && n.Attrs["doc.part"] == "footnote" {
			if n.Text == "脚注文字" {
				footnote = true
			}
			if n.Text == "尾注文字" {
				endnoteOK = true
			}
		}
		if n.Text == "访问示例链接并见尾注。" {
			if links, ok := n.Attrs["doc.links"].([]string); ok {
				for _, l := range links {
					if l == "https://example.com/doc" {
						linkOK = true
					}
				}
			}
		}
		if n.Type == LabelListItem {
			listItems++
		}
		return true
	})
	if header == "" || footer == "" {
		t.Errorf("页眉页脚缺失: header=%q footer=%q", header, footer)
	}
	if !footnote || !endnoteOK {
		t.Errorf("脚注/尾注缺失: footnote=%v endnote=%v", footnote, endnoteOK)
	}
	if !linkOK {
		t.Error("HYPERLINK 域链接未落到 doc.links")
	}
	if len(tables) != 2 {
		t.Fatalf("表格数 = %d, 期望 2", len(tables))
	}
	td := tables[0]
	if td.Rows != 3 || td.Cols != 3 || td.Cells[0][0].Text != "列A" || !td.Cells[0][0].Header || td.Cells[1][0].Text != "甲1" || td.Cells[1][0].Header {
		t.Errorf("表头表格不符: %+v", td.Cells)
	}
	mt := tables[1]
	if mt.Rows != 3 || mt.Cols != 3 {
		t.Fatalf("合并表规模 = %dx%d", mt.Rows, mt.Cols)
	}
	if mt.Cells[0][0].Text != "横跨两列" || mt.Cells[0][0].ColSpan != 2 || mt.Cells[0][1].Text != "" || mt.Cells[0][2].Text != "右" {
		t.Errorf("跨列网格不符: %+v", mt.Cells[0])
	}
	if mt.Cells[1][0].Text != "纵跨两行" || mt.Cells[1][0].RowSpan != 2 || mt.Cells[2][0].Text != "" {
		t.Errorf("跨行网格不符: %+v / %+v", mt.Cells[1], mt.Cells[2])
	}
	// 无序项甲/乙 + 有序项一/二（LO 导出为同一列表类型时的字段完整性）。
	txt := collectText(doc)
	for _, want := range []string{"标题一", "粗斜正文结束", "无序项甲", "有序项一", "文档尾", "表间段落"} {
		if !strings.Contains(txt, want) {
			t.Errorf("DOC 缺少 %q", want)
		}
	}
	if listItems < 4 {
		t.Errorf("列表项数 = %d, 期望 ≥4", listItems)
	}
}

// TestSampleDOCLists 验证 DOC 有序/无序列表容器、marker 与层级信息。
func TestSampleDOCLists(t *testing.T) {
	doc := parseFile(t, "testdata/doc/sample-doc-lists.doc")
	if doc.Format != FormatDOC {
		t.Fatalf("Format = %q", doc.Format)
	}
	var orderedItems, bulletItems []string
	var orderedMarkers []string
	Walk(doc, func(n *Node) bool {
		if n.Type != LabelListItem {
			return true
		}
		parent := doc.Node(n.Parent)
		if parent == nil || parent.Group == nil || parent.Group.Kind != GroupList {
			return true
		}
		if ordered, _ := parent.Attrs["md.ordered"].(bool); ordered {
			orderedItems = append(orderedItems, n.Text)
			if m, _ := n.Attrs["docx.marker"].(string); m != "" {
				orderedMarkers = append(orderedMarkers, m)
			}
		} else {
			bulletItems = append(bulletItems, n.Text)
		}
		return true
	})
	if strings.Join(orderedItems, ",") != "one,two,three" {
		t.Errorf("有序列表项 = %v", orderedItems)
	}
	if strings.Join(orderedMarkers, ",") != "1.,2.,3." {
		t.Errorf("有序列表 marker = %v", orderedMarkers)
	}
	if strings.Join(bulletItems, ",") != "alpha,beta" {
		t.Errorf("无序列表项 = %v", bulletItems)
	}
}

// TestSampleDOCCharStyle 验证 DOC CHPX 字符样式（粗体/斜体）落到 Node.Style。
func TestSampleDOCCharStyle(t *testing.T) {
	doc := parseFile(t, "testdata/doc/sample-doc-charstyle.doc")
	if doc.Format != FormatDOC {
		t.Fatalf("Format = %q", doc.Format)
	}
	var boldOK, italicOK, plainOK bool
	Walk(doc, func(n *Node) bool {
		switch n.Text {
		case "粗体文本":
			boldOK = n.Style != nil && n.Style.Bold && !n.Style.Italic
		case "斜体文本":
			italicOK = n.Style != nil && n.Style.Italic && !n.Style.Bold
		case "普通文本":
			plainOK = n.Style == nil || (!n.Style.Bold && !n.Style.Italic)
		}
		return true
	})
	if !boldOK || !italicOK || !plainOK {
		t.Errorf("DOC 字符样式不符: bold=%v italic=%v plain=%v", boldOK, italicOK, plainOK)
	}
}
