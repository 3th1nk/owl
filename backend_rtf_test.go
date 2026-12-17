package owl

import (
	"encoding/hex"
	"strings"
	"testing"
)

func TestParseRTFParagraphs(t *testing.T) {
	data := `{\rtf1\ansi\deff0{\fonttbl{\f0\fnil\fcharset0 Arial;}}Hello world\par Second paragraph\par}`
	doc := parseSource(t, "a.rtf", data)
	if doc.Format != FormatRTF {
		t.Fatalf("Format = %q, 期望 rtf", doc.Format)
	}
	nodes := bodyNodes(t, doc)
	if len(nodes) != 2 {
		t.Fatalf("节点数 = %d, 期望 2: %+v", len(nodes), nodes)
	}
	if nodes[0].Type != LabelText || nodes[0].Text != "Hello world" {
		t.Errorf("段落 1 不符: %+v", nodes[0])
	}
	if nodes[1].Text != "Second paragraph" {
		t.Errorf("段落 2 不符: %q", nodes[1].Text)
	}
}

func TestParseRTFHeadingAndStyle(t *testing.T) {
	data := `{\rtf1\ansi{\fonttbl{\f0\fnil Arial;}{\f1\fnil\fcharset0 Times New Roman;}}{\stylesheet{\s0 Normal;}{\s1\outlinelevel0\b heading 1;}}\pard\s1\f1\fs32 Heading One\par\pard\plain\s0 Body text\par}`
	doc := parseSource(t, "h.rtf", data)
	nodes := bodyNodes(t, doc)
	if len(nodes) != 2 {
		t.Fatalf("节点数 = %d, 期望 2: %+v", len(nodes), nodes)
	}
	h := nodes[0]
	if h.Type != LabelTitle || h.Level != 1 || h.Text != "Heading One" {
		t.Errorf("标题不符: %+v", h)
	}
	if h.Style == nil || !h.Style.Bold || h.Style.FontName != "Times New Roman" || h.Style.FontSize != 16 {
		t.Errorf("标题样式不符: %+v", h.Style)
	}
	if nodes[1].Type != LabelText || nodes[1].Text != "Body text" {
		t.Errorf("正文不符: %+v", nodes[1])
	}
}

func TestParseRTFUnicodeAndCodepage(t *testing.T) {
	data := `{\rtf1\ansi\ansicpg936{\fonttbl{\f0\fnil\fcharset134 SimSun;}}\'c4\'e3\'ba\'c3\par \u20320?\u22909?\par}`
	doc := parseSource(t, "u.rtf", data)
	nodes := bodyNodes(t, doc)
	if len(nodes) != 2 {
		t.Fatalf("节点数 = %d, 期望 2: %+v", len(nodes), nodes)
	}
	if nodes[0].Text != "你好" || nodes[1].Text != "你好" {
		t.Errorf("编码解码不符: %q / %q", nodes[0].Text, nodes[1].Text)
	}
}

func TestParseRTFTable(t *testing.T) {
	data := `{\rtf1\ansi\ansicpg936{\fonttbl{\f0\fnil Arial;}}\trowd\clmgf\cellx1000\clmrg\cellx2000\pard\intbl \'ba\'cf\'b2\'a2\cell\pard\intbl\cell\row\trowd\cellx1000\cellx2000\pard\intbl A2\cell B2\cell\row\pard After\par}`
	doc := parseSource(t, "t.rtf", data)
	root := doc.Node(doc.Root)
	if len(root.Children) != 2 {
		t.Fatalf("顶层节点数 = %d, 期望 2", len(root.Children))
	}
	tbl := doc.Node(root.Children[0])
	if tbl.Type != LabelTable || tbl.Table == nil {
		t.Fatalf("首个节点应为表格: %+v", tbl)
	}
	td := tbl.Table
	if td.Rows != 2 || td.Cols != 2 {
		t.Fatalf("表格规模 = %dx%d, 期望 2x2: %+v", td.Rows, td.Cols, td.Cells)
	}
	if td.Cells[0][0].Text != "合并" || td.Cells[0][0].ColSpan != 2 || len(td.Cells[0]) != 2 || td.Cells[0][1].Text != "" {
		t.Errorf("水平合并格不符: %+v", td.Cells[0])
	}
	if td.Cells[1][0].Text != "A2" || td.Cells[1][1].Text != "B2" {
		t.Errorf("第二行不符: %+v", td.Cells[1])
	}
	if after := doc.Node(root.Children[1]); after.Type != LabelText || after.Text != "After" {
		t.Errorf("表后段落不符: %+v", after)
	}
}

func TestParseRTFVerticalMerge(t *testing.T) {
	data := `{\rtf1\ansi\trowd\clvmgf\cellx1000\cellx2000\pard\intbl A\cell B\cell\row\trowd\clvmrg\cellx1000\cellx2000\pard\intbl\cell C\cell\row\pard End\par}`
	doc := parseSource(t, "v.rtf", data)
	var td *TableData
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			td = n.Table
			return false
		}
		return true
	})
	if td == nil {
		t.Fatal("未找到表格")
	}
	if td.Rows != 2 || td.Cols != 2 {
		t.Fatalf("表格规模 = %dx%d: %+v", td.Rows, td.Cols, td.Cells)
	}
	if td.Cells[0][0].RowSpan != 2 || td.Cells[0][0].Text != "A" {
		t.Errorf("垂直合并首格不符: %+v", td.Cells[0][0])
	}
	if td.Cells[1][0].Text != "" || td.Cells[1][1].Text != "C" {
		t.Errorf("垂直合并覆盖格/邻格不符: %+v", td.Cells[1])
	}
}

func TestParseRTFLayers(t *testing.T) {
	data := `{\rtf1\ansi Body\par{\footnote Note text}\par{\header Head text}\par More\par}`
	doc := parseSource(t, "l.rtf", data)
	var body, notes, furniture []string
	Walk(doc, func(n *Node) bool {
		if n.Text == "" {
			return true
		}
		switch n.Layer {
		case LayerNotes:
			notes = append(notes, n.Text)
		case LayerFurniture:
			furniture = append(furniture, n.Text)
		default:
			body = append(body, n.Text)
		}
		return true
	})
	if len(body) != 2 || body[len(body)-1] != "More" || body[0] != "Body" {
		t.Errorf("正文不符: %q", body)
	}
	if len(notes) != 1 || notes[0] != "Note text" {
		t.Errorf("脚注层不符: %q", notes)
	}
	if len(furniture) != 1 || furniture[0] != "Head text" {
		t.Errorf("页眉页脚层不符: %q", furniture)
	}
}

func TestParseRTFList(t *testing.T) {
	data := `{\rtf1\ansi{\listtext\tab \'b7}{\ls1\ilvl0 Item one\par}\pard{\listtext\tab \'b7}{\ls1\ilvl0 Item two\par}`
	doc := parseSource(t, "l.rtf", data)
	root := doc.Node(doc.Root)
	if len(root.Children) != 1 {
		t.Fatalf("顶层节点数 = %d, 期望 1: %+v", len(root.Children), root.Children)
	}
	g := doc.Node(root.Children[0])
	if g.Type != LabelGroup || g.Group.Kind != GroupList {
		t.Fatalf("列表容器不符: %+v", g)
	}
	if got := g.Attrs["rtf.ordered"]; got != false {
		t.Errorf("项目符号列表应为无序: %v", got)
	}
	if len(g.Children) != 2 {
		t.Fatalf("列表项数 = %d, 期望 2", len(g.Children))
	}
	if it := doc.Node(g.Children[0]); it.Type != LabelListItem || !strings.Contains(it.Text, "Item one") {
		t.Errorf("列表项不符: %+v", it)
	}
}

// TestParseRTFListNumbering 无 \listtext 时按 listtable/listoverridetable
// 定义生成编号标记（含 \lfolevel 起始值覆盖）。
func TestParseRTFListNumbering(t *testing.T) {
	data := `{\rtf1\ansi{\*\listtable{\list\listid123\listtemplateid1{\listlevel\levelnfc0\levelstartat1}{\listlevel\levelnfc23\levelstartat1}}}` +
		`{\*\listoverridetable{\listoverride\listid123\ls1\listoverridecount0}` +
		`{\listoverride\listid123\ls2\listoverridecount1{\lfolevel\listoverrideformat0\levelnfc0\levelstartat5}}}` +
		`\pard\ls1\ilvl0 First\par\pard\ls1\ilvl0 Second\par\pard\ls2\ilvl0 Fifth\par}`
	doc := parseSource(t, "ln.rtf", data)
	var markers []string
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelListItem {
			if m, _ := n.Attrs["rtf.marker"].(string); m != "" {
				markers = append(markers, m)
			}
		}
		return true
	})
	got := strings.Join(markers, ",")
	if got != "1.,2.,5." {
		t.Errorf("列表标记 = %q, 期望 1.,2.,5.", got)
	}
}

// TestParseRTFPictAndLink 验证 RTF HYPERLINK 域（rtf.links）与 \pict
// 图片（Media/ResourceStore 与 picture 节点）。
func TestParseRTFPictAndLink(t *testing.T) {
	png := testPNG(t)
	hexStr := hex.EncodeToString(png)
	data := `{\rtf1\ansi See {\field{\*\fldinst{HYPERLINK "https://example.com/rtf"}}{\fldrslt{link text}}} done.\par Pic: {\pict\pngblip ` + hexStr + `}\par}`
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("p.rtf", strings.NewReader(data)), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var linkOK bool
	pics := 0
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pics++
		}
		if strings.Contains(n.Text, "See link text done.") {
			if links, ok := n.Attrs["rtf.links"].([]string); ok {
				for _, l := range links {
					if l == "https://example.com/rtf" {
						linkOK = true
					}
				}
			}
		}
		return true
	})
	if !linkOK {
		t.Error("RTF HYPERLINK 域链接未落到 rtf.links")
	}
	if len(doc.Media) != 1 || doc.Media[0].MIMEType != "image/png" || doc.Media[0].Name != "pict-0.png" {
		t.Fatalf("RTF 图片媒体不符: %+v", doc.Media)
	}
	if store.written["pict-0.png"] == nil || len(store.written["pict-0.png"]) != len(png) {
		t.Errorf("RTF 图片字节未写入存储: %d 字节", len(store.written["pict-0.png"]))
	}
	if pics != 1 {
		t.Errorf("RTF picture 节点数 = %d, 期望 1", pics)
	}
}

// TestParseRTFMetadata 验证 \info 元数据（title/author/.../日期）进根属性。
func TestParseRTFMetadata(t *testing.T) {
	data := `{\rtf1\ansi{\info{\title My Title}{\author Alice}{\subject Subject}{\keywords k1;k2}{\doccomm A note}{\company ACME}{\creatim\yr2024\mo3\dy5\hr10\min20\sec30}{\revtim\yr2024\mo4\dy6}}Body\par}`
	doc := parseSource(t, "meta.rtf", data)
	root := doc.Node(doc.Root)
	want := map[string]string{
		"rtf.title":    "My Title",
		"rtf.author":   "Alice",
		"rtf.subject":  "Subject",
		"rtf.keywords": "k1;k2",
		"rtf.comment":  "A note",
		"rtf.company":  "ACME",
		"rtf.created":  "2024-03-05T10:20:30",
		"rtf.modified": "2024-04-06",
	}
	for k, v := range want {
		if got, _ := root.Attrs[k].(string); got != v {
			t.Errorf("%s = %q, 期望 %q", k, got, v)
		}
	}
	if !strings.Contains(collectText(doc), "Body") {
		t.Error("元数据捕获影响正文段落")
	}
}

// TestParseRTFMathAndObject 验证 RTF Office Math（\mmath→OMML→LaTeX）、
// 纯公式段提升为公式块与 \object \result 缓存文本保留。
func TestParseRTFMathAndObject(t *testing.T) {
	data := `{\rtf1\ansi pre{\mmath {\*\moMath {\mr{\mt x}}{\mr +}{\mf {\mnum {\mr 1}}{\mden {\mr 2}}}}}post\par` +
		`{\mmath {\*\moMathPara {\moMath {\mr{\mt y}}}}}` +
		`{\object\objemb{\*\objclass Equation.3}{\*\objdata 0105000002000000}{\result {\rtf1 cached text}}}\par}`
	doc := parseSource(t, "math.rtf", data)
	var formulas []string
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelFormula {
			formulas = append(formulas, n.Text)
		}
		return true
	})
	if len(formulas) != 1 || !strings.Contains(formulas[0], `y`) {
		t.Fatalf("行间公式节点不符: %q", formulas)
	}
	txt := collectText(doc)
	if !strings.Contains(txt, `pre$x+\frac{1}{2}$post`) {
		t.Errorf("行内公式未进入段落文本: %q", txt)
	}
	if !strings.Contains(txt, "cached text") {
		t.Errorf("\\object \\result 缓存文本丢失: %q", txt)
	}
}

// TestSampleRTFMath 验证 LibreOffice 导出的 \mmath 公式夹具（含 fallback pict，
// 公式解析成功时不应泄漏为图片）。
func TestSampleRTFMath(t *testing.T) {
	doc := parseFile(t, "testdata/rtf/sample-rtf-math.rtf")
	var formulas []string
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelFormula {
			formulas = append(formulas, n.Text)
		}
		return true
	})
	if len(formulas) != 1 || !strings.Contains(formulas[0], `\sqrt{a}`) {
		t.Fatalf("公式节点不符: %q", formulas)
	}
	txt := collectText(doc)
	if !strings.Contains(txt, `$\begin{aligned}x \\ +\frac{1}{2}\end{aligned}$`) {
		t.Errorf("行内公式文本不符: %q", txt)
	}
	if len(doc.Media) != 0 {
		t.Errorf("mmath fallback pict 不应泄漏为图片: %+v", doc.Media)
	}
}

// TestParseRTFNonShppictAndMathPictFallback 验证 nonshppict 不重复提图，
// 以及 \mmath 解析失败时回退组内 pict。
func TestParseRTFNonShppictAndMathPictFallback(t *testing.T) {
	data := `{\rtf1\ansi {\*\shppict{\pict\pngblip 89504e47}}{\nonshppict{\pict\pngblip 89504e47}}\par` +
		`{\mmath {\pict\pngblip 89504e47}}\par}`
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("p.rtf", strings.NewReader(data)), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(doc.Media) != 2 {
		t.Fatalf("媒体数 = %d, 期望 2（shppict 一张 + 公式失败 fallback 一张）: %+v", len(doc.Media), doc.Media)
	}
	pics := 0
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pics++
		}
		return true
	})
	if pics != 2 {
		t.Errorf("picture 节点数 = %d, 期望 2", pics)
	}
}
