package owl

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

// Sample assertions for the input breadth batch: DOC/RTF/ODT/ODS/ODP/XLS exported
// by LibreOffice from our own content, POI small samples, and an ofdrw OFD sample.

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
			t.Errorf("RTF missing %q:\n%s", want, txt)
		}
	}
	// Heading styles exported by LO should be recognized as heading 1/2.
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
		t.Errorf("RTF heading detection: title=%d section=%d", titles, sections)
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
			t.Errorf("ODT missing %q:\n%s", want, txt)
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
		t.Error("ODT should parse a 3x2 table")
	}
	// Paragraph style P1 is recognized as a heading via parent-style-name=Heading_20_1 inheritance.
	if !h1 || !h2 {
		t.Errorf("ODT heading level mismatch: h1=%v h2=%v", h1, h2)
	}
}

func TestSampleODS(t *testing.T) {
	doc := parseFile(t, "testdata/ods/sample-ods.ods")
	if doc.Format != FormatODS {
		t.Fatalf("Format = %q", doc.Format)
	}
	root := doc.Node(doc.Root)
	if len(root.Children) != 1 {
		t.Fatalf("sheet count = %d", len(root.Children))
	}
	g := doc.Node(root.Children[0])
	if g.Group == nil || g.Group.Kind != GroupSheet || g.Group.Label != "ERIS Rates & Codes" {
		t.Errorf("sheet container mismatch: %+v", g.Group)
	}
	txt := collectText(doc)
	for _, want := range []string{"Destination", "Rate (USD)", "Abkhazia - Fixed", "0.1345", "10/02/2016"} {
		if !strings.Contains(txt, want) {
			t.Errorf("ODS missing %q:\n%s", want, txt)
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
		t.Fatalf("slide count = %d", len(root.Children))
	}
	if g := doc.Node(root.Children[0]); g.Group == nil || g.Group.Kind != GroupSlide {
		t.Errorf("slide container mismatch: %+v", g)
	}
	if txt := collectText(doc); !strings.Contains(txt, "Title") {
		t.Errorf("ODP body text missing: %q", txt)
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
			t.Errorf("DOC missing %q:\n%s", want, txt)
		}
	}
	// Style sheet + PAPX FKP heading levels: Heading 1 -> Title L1, Heading 2 -> SectionHeader L2.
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
		t.Errorf("DOC heading levels not recognized: h1=%v h2=%v", h1, h2)
	}
}

func TestSampleXLS(t *testing.T) {
	doc := parseFile(t, "testdata/xls/sample-xls.xls")
	if doc.Format != FormatXLS {
		t.Fatalf("Format = %q", doc.Format)
	}
	root := doc.Node(doc.Root)
	if len(root.Children) != 1 {
		t.Fatalf("sheet count = %d", len(root.Children))
	}
	g := doc.Node(root.Children[0])
	if g.Group == nil || g.Group.Kind != GroupSheet || g.Group.Label != "ERIS Rates & Codes" {
		t.Errorf("sheet container mismatch: %+v", g.Group)
	}
	txt := collectText(doc)
	for _, want := range []string{"Destination", "Rate (USD)", "Abkhazia - Fixed", "0.1345", "10/02/2016"} {
		if !strings.Contains(txt, want) {
			t.Errorf("XLS missing %q:\n%s", want, txt)
		}
	}

	// Date format conversion (1900 date window): serial 1 -> 2000-01-01 (internal calculation).
	doc2 := parseFile(t, "testdata/xls/poi-1900-date.xls")
	if txt2 := collectText(doc2); !strings.Contains(txt2, "2000-01-01") {
		t.Errorf("XLS date format conversion mismatch: %q", txt2)
	}
}

func TestSamplePPT(t *testing.T) {
	doc := parseFile(t, "testdata/ppt/poi-49648.ppt")
	if doc.Format != FormatPPT {
		t.Fatalf("Format = %q", doc.Format)
	}
	root := doc.Node(doc.Root)
	if len(root.Children) == 0 {
		t.Fatal("no slide nodes")
	}
	for _, id := range root.Children {
		if g := doc.Node(id); g.Group == nil || g.Group.Kind != GroupSlide {
			t.Errorf("slide container mismatch: %+v", g)
		}
	}
	txt := collectText(doc)
	if !strings.Contains(txt, "Test {txtTot}") || !strings.Contains(txt, "Another {txtTot}") {
		t.Errorf("PPT text missing: %q", txt)
	}

	// Fallback path where text is stored only in SlideListWithText (the Slide container has no text atoms).
	doc2 := parseFile(t, "testdata/ppt/poi-45537-footer.ppt")
	txt2 := collectText(doc2)
	if !strings.Contains(txt2, "Power Point") || !strings.Contains(txt2, "Header Footer") {
		t.Errorf("PPT SlideListWithText text missing: %q", txt2)
	}

	// Speaker notes (bound via NotesAtom.slideIdRef, notes layer).
	doc3 := parseFile(t, "testdata/ppt/poi-basic.ppt")
	txt3 := collectText(doc3)
	if !strings.Contains(txt3, "These are the notes for page 1") || !strings.Contains(txt3, "These are the notes on page two") {
		t.Errorf("PPT notes text missing: %q", txt3)
	}
	noteNodes := 0
	Walk(doc3, func(n *Node) bool {
		if n.Layer == LayerNotes && n.Attrs["ppt.notes"] == true {
			noteNodes++
		}
		return true
	})
	if noteNodes < 2 {
		t.Errorf("PPT note nodes = %d, want >= 2", noteNodes)
	}
}

// TestSampleXLSFontAndLink verifies XLS XF font styles (name/size) and HLINK hyperlinks.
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
				if c.Text == "Foo" && len(c.Links) == 1 && c.Links[0] == "http://poi.apache.org/" {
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
		t.Error("XLS HLINK hyperlink not stored in Cell.Links")
	}
	if !fontOK {
		t.Error("XLS XF font style (Arial 10) not stored in Cell.Style")
	}
}

func TestSampleOFD(t *testing.T) {
	doc := parseFile(t, "testdata/ofd/ofdrw-helloworld.ofd")
	if doc.Format != FormatOFD {
		t.Fatalf("Format = %q", doc.Format)
	}
	if txt := collectText(doc); !strings.Contains(txt, "你好呀，OFD Reader&Writer！") {
		t.Errorf("OFD text missing: %q", txt)
	}
	if len(doc.Pages) != 1 {
		t.Errorf("Pages = %d, want 1", len(doc.Pages))
	}
	// TextCode-level extraction surfaces the declared font (SimSun, 3 mm in
	// pt) as node style.
	Walk(doc, func(n *Node) bool {
		if n.Text == "" {
			return true
		}
		if n.Style == nil || n.Style.FontName != "宋体" || absF(n.Style.FontSize-8.50394) > 0.01 {
			t.Errorf("OFD text style = %+v, want 宋体 8.50394pt", n.Style)
		}
		return true
	})
}

func absF(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// TestOFDMultiTextCode checks a TextObject holding two TextCode lines at
// different baselines: each TextCode becomes its own reading-order line with
// its own glyph-level box (handwritten fixture).
func TestOFDMultiTextCode(t *testing.T) {
	files := map[string]string{
		"OFD.xml":                        `<?xml version="1.0" encoding="UTF-8"?><ofd:OFD xmlns:ofd="http://www.ofdspec.org/2016" DocType="OFD"><ofd:DocBody><ofd:DocInfo><ofd:DocID>44fd7b52</ofd:DocID></ofd:DocInfo><ofd:DocRoot>Doc_0/Document.xml</ofd:DocRoot></ofd:DocBody></ofd:OFD>`,
		"Doc_0/Document.xml":             `<?xml version="1.0" encoding="UTF-8"?><ofd:Document xmlns:ofd="http://www.ofdspec.org/2016"><ofd:CommonData><ofd:PageArea><ofd:PhysicalBox>0 0 210 297</ofd:PhysicalBox></ofd:PageArea><ofd:PublicRes>PublicRes.xml</ofd:PublicRes></ofd:CommonData><ofd:Pages><ofd:Page ID="1" BaseLoc="Pages/Page_0/Content.xml"/></ofd:Pages></ofd:Document>`,
		"Doc_0/PublicRes.xml":            `<?xml version="1.0" encoding="UTF-8"?><ofd:Res xmlns:ofd="http://www.ofdspec.org/2016" BaseLoc="Res"><ofd:Fonts><ofd:Font FontName="SimSun" ID="1"/></ofd:Fonts></ofd:Res>`,
		"Doc_0/Res/Font_1.xml":           `<?xml version="1.0" encoding="UTF-8"?><ofd:Font xmlns:ofd="http://www.ofdspec.org/2016" ID="1" FontName="SimSun"/>`,
		"Doc_0/Pages/Page_0/Content.xml": `<?xml version="1.0" encoding="UTF-8"?><ofd:Page xmlns:ofd="http://www.ofdspec.org/2016"><ofd:Content><ofd:Layer><ofd:TextObject ID="1" Boundary="20 20 80 20" Font="1" Size="4"><ofd:TextCode X="0" Y="4">first line on this object</ofd:TextCode><ofd:TextCode X="10" Y="14">second line below it</ofd:TextCode></ofd:TextObject></ofd:Layer></ofd:Content></ofd:Page>`,
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		fw, _ := zw.Create(name)
		fw.Write([]byte(data))
	}
	zw.Close()
	doc := parseSourceBytes(t, "multitext.ofd", buf.Bytes())

	var lines []string
	Walk(doc, func(n *Node) bool {
		if n.Layer == LayerBody && n.Type == LabelText && n.Text != "" {
			lines = append(lines, n.Text)
		}
		return true
	})
	if len(lines) != 2 {
		t.Fatalf("text lines = %d, want 2 (per TextCode): %q", len(lines), lines)
	}
	if !strings.Contains(lines[0], "first line") || !strings.Contains(lines[1], "second line") {
		t.Errorf("reading order wrong: %q / %q", lines[0], lines[1])
	}
	for _, n := range []struct {
		i int
	}{} {
		_ = n
	}
}

// TestOFDFontFamilyFallback: a Font element without the required FontName
// falls back to its optional FamilyName (OFD 11.1), so the text style keeps a
// font name (handwritten fixture).
func TestOFDFontFamilyFallback(t *testing.T) {
	files := map[string]string{
		"OFD.xml":                        `<?xml version="1.0" encoding="UTF-8"?><ofd:OFD xmlns:ofd="http://www.ofdspec.org/2016" DocType="OFD"><ofd:DocBody><ofd:DocInfo><ofd:DocID>44fd7b52</ofd:DocID></ofd:DocInfo><ofd:DocRoot>Doc_0/Document.xml</ofd:DocRoot></ofd:DocBody></ofd:OFD>`,
		"Doc_0/Document.xml":             `<?xml version="1.0" encoding="UTF-8"?><ofd:Document xmlns:ofd="http://www.ofdspec.org/2016"><ofd:CommonData><ofd:PageArea><ofd:PhysicalBox>0 0 210 297</ofd:PhysicalBox></ofd:PageArea><ofd:PublicRes>PublicRes.xml</ofd:PublicRes></ofd:CommonData><ofd:Pages><ofd:Page ID="1" BaseLoc="Pages/Page_0/Content.xml"/></ofd:Pages></ofd:Document>`,
		"Doc_0/PublicRes.xml":            `<?xml version="1.0" encoding="UTF-8"?><ofd:Res xmlns:ofd="http://www.ofdspec.org/2016" BaseLoc="Res"><ofd:Fonts><ofd:Font FontName="SimSun" ID="1"/><ofd:Font FamilyName="KaiTi" ID="2"/></ofd:Fonts></ofd:Res>`,
		"Doc_0/Pages/Page_0/Content.xml": `<?xml version="1.0" encoding="UTF-8"?><ofd:Page xmlns:ofd="http://www.ofdspec.org/2016"><ofd:Content><ofd:Layer><ofd:TextObject ID="1" Boundary="20 20 80 20" Font="1" Size="4"><ofd:TextCode X="0" Y="4">named font</ofd:TextCode></ofd:TextObject><ofd:TextObject ID="2" Boundary="20 50 80 20" Font="2" Size="4"><ofd:TextCode X="0" Y="4">family only</ofd:TextCode></ofd:TextObject></ofd:Layer></ofd:Content></ofd:Page>`,
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		fw, _ := zw.Create(name)
		fw.Write([]byte(data))
	}
	zw.Close()
	doc := parseSourceBytes(t, "fontfamily.ofd", buf.Bytes())

	got := map[string]string{}
	Walk(doc, func(n *Node) bool {
		if n.Layer == LayerBody && n.Type == LabelText && n.Text != "" {
			name := ""
			if n.Style != nil {
				name = n.Style.FontName
			}
			got[n.Text] = name
		}
		return true
	})
	if got["named font"] != "SimSun" {
		t.Errorf("FontName font = %q, want SimSun", got["named font"])
	}
	if got["family only"] != "KaiTi" {
		t.Errorf("FamilyName fallback = %q, want KaiTi", got["family only"])
	}
}

// TestOFDFontStyleFlags: the optional Bold/Italic font attributes (OFD 11.1)
// land in Style.Bold/Style.Italic; explicit false values set nothing
// (handwritten fixture).
func TestOFDFontStyleFlags(t *testing.T) {
	files := map[string]string{
		"OFD.xml":            `<?xml version="1.0" encoding="UTF-8"?><ofd:OFD xmlns:ofd="http://www.ofdspec.org/2016" DocType="OFD"><ofd:DocBody><ofd:DocInfo><ofd:DocID>44fd7b52</ofd:DocID></ofd:DocInfo><ofd:DocRoot>Doc_0/Document.xml</ofd:DocRoot></ofd:DocBody></ofd:OFD>`,
		"Doc_0/Document.xml": `<?xml version="1.0" encoding="UTF-8"?><ofd:Document xmlns:ofd="http://www.ofdspec.org/2016"><ofd:CommonData><ofd:PageArea><ofd:PhysicalBox>0 0 210 297</ofd:PhysicalBox></ofd:PageArea><ofd:PublicRes>PublicRes.xml</ofd:PublicRes></ofd:CommonData><ofd:Pages><ofd:Page ID="1" BaseLoc="Pages/Page_0/Content.xml"/></ofd:Pages></ofd:Document>`,
		"Doc_0/PublicRes.xml": `<?xml version="1.0" encoding="UTF-8"?><ofd:Res xmlns:ofd="http://www.ofdspec.org/2016" BaseLoc="Res"><ofd:Fonts>` +
			`<ofd:Font FontName="SimSun" ID="1"/><ofd:Font FontName="HeiTi" Bold="true" ID="2"/>` +
			`<ofd:Font FontName="KaiTi" Italic="true" ID="3"/><ofd:Font FontName="FangSong" Bold="false" Italic="0" ID="4"/>` +
			`</ofd:Fonts></ofd:Res>`,
		"Doc_0/Pages/Page_0/Content.xml": `<?xml version="1.0" encoding="UTF-8"?><ofd:Page xmlns:ofd="http://www.ofdspec.org/2016"><ofd:Content><ofd:Layer>` +
			`<ofd:TextObject ID="1" Boundary="20 20 80 10" Font="1" Size="4"><ofd:TextCode X="0" Y="4">plain</ofd:TextCode></ofd:TextObject>` +
			`<ofd:TextObject ID="2" Boundary="20 40 80 10" Font="2" Size="4"><ofd:TextCode X="0" Y="4">bold</ofd:TextCode></ofd:TextObject>` +
			`<ofd:TextObject ID="3" Boundary="20 60 80 10" Font="3" Size="4"><ofd:TextCode X="0" Y="4">italic</ofd:TextCode></ofd:TextObject>` +
			`<ofd:TextObject ID="4" Boundary="20 80 80 10" Font="4" Size="4"><ofd:TextCode X="0" Y="4">explicit false</ofd:TextCode></ofd:TextObject>` +
			`</ofd:Layer></ofd:Content></ofd:Page>`,
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		fw, _ := zw.Create(name)
		fw.Write([]byte(data))
	}
	zw.Close()
	doc := parseSourceBytes(t, "fontflags.ofd", buf.Bytes())

	got := map[string]*Style{}
	Walk(doc, func(n *Node) bool {
		if n.Layer == LayerBody && n.Type == LabelText && n.Text != "" {
			got[n.Text] = n.Style
		}
		return true
	})
	check := func(text, wantFont string, wantBold, wantItalic bool) {
		st := got[text]
		if st == nil || st.FontName != wantFont || st.Bold != wantBold || st.Italic != wantItalic {
			t.Errorf("%q style = %+v, want %s bold=%v italic=%v", text, st, wantFont, wantBold, wantItalic)
		}
	}
	check("plain", "SimSun", false, false)
	check("bold", "HeiTi", true, false)
	check("italic", "KaiTi", false, true)
	check("explicit false", "FangSong", false, false)
}

// TestSampleDOCRich verifies the rich DOC sample: headings, tables
// (header/column-span/row-span grid placeholders), header/footer (furniture
// layer), footnotes (notes layer), and unordered lists.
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
			for _, l := range n.Links {
				if l == "https://example.com/doc" {
					linkOK = true
				}
			}
		}
		if n.Type == LabelListItem {
			listItems++
		}
		return true
	})
	if header == "" || footer == "" {
		t.Errorf("header/footer missing: header=%q footer=%q", header, footer)
	}
	if !footnote || !endnoteOK {
		t.Errorf("footnote/endnote missing: footnote=%v endnote=%v", footnote, endnoteOK)
	}
	if !linkOK {
		t.Error("HYPERLINK field link not stored in Node.Links")
	}
	if len(tables) != 2 {
		t.Fatalf("table count = %d, want 2", len(tables))
	}
	td := tables[0]
	if td.Rows != 3 || td.Cols != 3 || td.Cells[0][0].Text != "列A" || !td.Cells[0][0].Header || td.Cells[1][0].Text != "甲1" || td.Cells[1][0].Header {
		t.Errorf("header table mismatch: %+v", td.Cells)
	}
	mt := tables[1]
	if mt.Rows != 3 || mt.Cols != 3 {
		t.Fatalf("merged table size = %dx%d", mt.Rows, mt.Cols)
	}
	if mt.Cells[0][0].Text != "横跨两列" || mt.Cells[0][0].ColSpan != 2 || mt.Cells[0][1].Text != "" || mt.Cells[0][2].Text != "右" {
		t.Errorf("colspan grid mismatch: %+v", mt.Cells[0])
	}
	if mt.Cells[1][0].Text != "纵跨两行" || mt.Cells[1][0].RowSpan != 2 || mt.Cells[2][0].Text != "" {
		t.Errorf("rowspan grid mismatch: %+v / %+v", mt.Cells[1], mt.Cells[2])
	}
	// Unordered items (A/B) + ordered items (1/2) (field completeness when LO exports them as the same list type).
	txt := collectText(doc)
	for _, want := range []string{"标题一", "粗斜正文结束", "无序项甲", "有序项一", "文档尾", "表间段落"} {
		if !strings.Contains(txt, want) {
			t.Errorf("DOC missing %q", want)
		}
	}
	if listItems < 4 {
		t.Errorf("list items = %d, want >= 4", listItems)
	}
}

// TestSampleDOCLists verifies DOC ordered/unordered list containers, markers, and level info.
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
		t.Errorf("ordered items = %v", orderedItems)
	}
	if strings.Join(orderedMarkers, ",") != "1.,2.,3." {
		t.Errorf("ordered markers = %v", orderedMarkers)
	}
	if strings.Join(bulletItems, ",") != "alpha,beta" {
		t.Errorf("bullet items = %v", bulletItems)
	}
}

// TestSampleDOCCharStyle verifies DOC CHPX character styles (bold/italic) land on Node.Style.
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
		t.Errorf("DOC character styles mismatch: bold=%v italic=%v plain=%v", boldOK, italicOK, plainOK)
	}
}

func TestSampleDOCRevisions(t *testing.T) {
	doc := parseFile(t, "testdata/doc/sample-doc-revisions.doc")
	if doc.Format != FormatDOC {
		t.Fatalf("Format = %q", doc.Format)
	}
	root := doc.Node(doc.Root)
	if root.Attrs["doc.revision.authors"] != "Alice, Bob" || root.Attrs["doc.revision.count"] != 2 {
		t.Errorf("root attrs = %v / %v", root.Attrs["doc.revision.authors"], root.Attrs["doc.revision.count"])
	}
	var revs []*Node
	Walk(doc, func(n *Node) bool {
		if n.Attrs != nil && n.Attrs["doc.part"] == "revision" {
			revs = append(revs, n)
		}
		return true
	})
	if len(revs) != 2 {
		t.Fatalf("revision notes = %d, want 2", len(revs))
	}
	if revs[0].Attrs["doc.revision.action"] != "insert" || revs[0].Text != "" ||
		revs[0].Attrs["doc.revision.author"] != "Alice" || revs[0].Attrs["doc.revision.date"] != "2026-01-15 10:30" {
		t.Errorf("insert note = %+v text %q", revs[0].Attrs, revs[0].Text)
	}
	if revs[1].Attrs["doc.revision.action"] != "delete" || !strings.Contains(revs[1].Text, "Deleted sentence by Bob.") ||
		revs[1].Attrs["doc.revision.author"] != "Bob" {
		t.Errorf("delete note = %+v text %q", revs[1].Attrs, revs[1].Text)
	}
	// Deletion text is recovered only in the notes layer; the body keeps the
	// inserted text and drops the deleted text.
	var bodyHasInserted, bodyHasDeleted bool
	Walk(doc, func(n *Node) bool {
		if n.Layer == LayerBody && n.Text != "" {
			if strings.Contains(n.Text, "Inserted sentence by Alice.") {
				bodyHasInserted = true
			}
			if strings.Contains(n.Text, "Deleted sentence by Bob.") {
				bodyHasDeleted = true
			}
		}
		return true
	})
	if !bodyHasInserted || bodyHasDeleted {
		t.Errorf("body revision handling wrong: inserted=%v deleted=%v", bodyHasInserted, bodyHasDeleted)
	}
}
