package owl

import (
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
