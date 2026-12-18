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
		t.Fatalf("Format = %q, want rtf", doc.Format)
	}
	nodes := bodyNodes(t, doc)
	if len(nodes) != 2 {
		t.Fatalf("node count = %d, want 2: %+v", len(nodes), nodes)
	}
	if nodes[0].Type != LabelText || nodes[0].Text != "Hello world" {
		t.Errorf("paragraph 1 mismatch: %+v", nodes[0])
	}
	if nodes[1].Text != "Second paragraph" {
		t.Errorf("paragraph 2 mismatch: %q", nodes[1].Text)
	}
}

func TestParseRTFHeadingAndStyle(t *testing.T) {
	data := `{\rtf1\ansi{\fonttbl{\f0\fnil Arial;}{\f1\fnil\fcharset0 Times New Roman;}}{\stylesheet{\s0 Normal;}{\s1\outlinelevel0\b heading 1;}}\pard\s1\f1\fs32 Heading One\par\pard\plain\s0 Body text\par}`
	doc := parseSource(t, "h.rtf", data)
	nodes := bodyNodes(t, doc)
	if len(nodes) != 2 {
		t.Fatalf("node count = %d, want 2: %+v", len(nodes), nodes)
	}
	h := nodes[0]
	if h.Type != LabelTitle || h.Level != 1 || h.Text != "Heading One" {
		t.Errorf("heading mismatch: %+v", h)
	}
	if h.Style == nil || !h.Style.Bold || h.Style.FontName != "Times New Roman" || h.Style.FontSize != 16 {
		t.Errorf("heading style mismatch: %+v", h.Style)
	}
	if nodes[1].Type != LabelText || nodes[1].Text != "Body text" {
		t.Errorf("body text mismatch: %+v", nodes[1])
	}
}

func TestParseRTFUnicodeAndCodepage(t *testing.T) {
	data := `{\rtf1\ansi\ansicpg936{\fonttbl{\f0\fnil\fcharset134 SimSun;}}\'c4\'e3\'ba\'c3\par \u20320?\u22909?\par}`
	doc := parseSource(t, "u.rtf", data)
	nodes := bodyNodes(t, doc)
	if len(nodes) != 2 {
		t.Fatalf("node count = %d, want 2: %+v", len(nodes), nodes)
	}
	if nodes[0].Text != "你好" || nodes[1].Text != "你好" {
		t.Errorf("codepage decoding mismatch: %q / %q", nodes[0].Text, nodes[1].Text)
	}
}

func TestParseRTFTable(t *testing.T) {
	data := `{\rtf1\ansi\ansicpg936{\fonttbl{\f0\fnil Arial;}}\trowd\clmgf\cellx1000\clmrg\cellx2000\pard\intbl \'ba\'cf\'b2\'a2\cell\pard\intbl\cell\row\trowd\cellx1000\cellx2000\pard\intbl A2\cell B2\cell\row\pard After\par}`
	doc := parseSource(t, "t.rtf", data)
	root := doc.Node(doc.Root)
	if len(root.Children) != 2 {
		t.Fatalf("top-level node count = %d, want 2", len(root.Children))
	}
	tbl := doc.Node(root.Children[0])
	if tbl.Type != LabelTable || tbl.Table == nil {
		t.Fatalf("first node should be a table: %+v", tbl)
	}
	td := tbl.Table
	if td.Rows != 2 || td.Cols != 2 {
		t.Fatalf("table size = %dx%d, want 2x2: %+v", td.Rows, td.Cols, td.Cells)
	}
	if td.Cells[0][0].Text != "合并" || td.Cells[0][0].ColSpan != 2 || len(td.Cells[0]) != 2 || td.Cells[0][1].Text != "" {
		t.Errorf("horizontal merge cell mismatch: %+v", td.Cells[0])
	}
	if td.Cells[1][0].Text != "A2" || td.Cells[1][1].Text != "B2" {
		t.Errorf("second row mismatch: %+v", td.Cells[1])
	}
	if after := doc.Node(root.Children[1]); after.Type != LabelText || after.Text != "After" {
		t.Errorf("paragraph after table mismatch: %+v", after)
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
		t.Fatal("table not found")
	}
	if td.Rows != 2 || td.Cols != 2 {
		t.Fatalf("table size = %dx%d: %+v", td.Rows, td.Cols, td.Cells)
	}
	if td.Cells[0][0].RowSpan != 2 || td.Cells[0][0].Text != "A" {
		t.Errorf("vertical merge first cell mismatch: %+v", td.Cells[0][0])
	}
	if td.Cells[1][0].Text != "" || td.Cells[1][1].Text != "C" {
		t.Errorf("vertical merge covered/adjacent cell mismatch: %+v", td.Cells[1])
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
		t.Errorf("body mismatch: %q", body)
	}
	if len(notes) != 1 || notes[0] != "Note text" {
		t.Errorf("footnote layer mismatch: %q", notes)
	}
	if len(furniture) != 1 || furniture[0] != "Head text" {
		t.Errorf("header/footer layer mismatch: %q", furniture)
	}
}

func TestParseRTFList(t *testing.T) {
	data := `{\rtf1\ansi{\listtext\tab \'b7}{\ls1\ilvl0 Item one\par}\pard{\listtext\tab \'b7}{\ls1\ilvl0 Item two\par}`
	doc := parseSource(t, "l.rtf", data)
	root := doc.Node(doc.Root)
	if len(root.Children) != 1 {
		t.Fatalf("top-level node count = %d, want 1: %+v", len(root.Children), root.Children)
	}
	g := doc.Node(root.Children[0])
	if g.Type != LabelGroup || g.Group.Kind != GroupList {
		t.Fatalf("list container mismatch: %+v", g)
	}
	if got := g.Attrs["rtf.ordered"]; got != false {
		t.Errorf("bullet list should be unordered: %v", got)
	}
	if len(g.Children) != 2 {
		t.Fatalf("list item count = %d, want 2", len(g.Children))
	}
	if it := doc.Node(g.Children[0]); it.Type != LabelListItem || !strings.Contains(it.Text, "Item one") {
		t.Errorf("list item mismatch: %+v", it)
	}
}

// TestParseRTFListNumbering checks that without \listtext, markers are generated
// from listtable/listoverridetable definitions (including \lfolevel start value
// override).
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
		t.Errorf("list markers = %q, want 1.,2.,5.", got)
	}
}

// TestParseRTFPictAndLink verifies RTF HYPERLINK fields (Node.Links) and \pict
// images (Media/ResourceStore and picture nodes).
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
			for _, l := range n.Links {
				if l == "https://example.com/rtf" {
					linkOK = true
				}
			}
		}
		return true
	})
	if !linkOK {
		t.Error("RTF HYPERLINK field link missing from Node.Links")
	}
	if len(doc.Media) != 1 || doc.Media[0].MIMEType != "image/png" || doc.Media[0].Name != "pict-0.png" {
		t.Fatalf("RTF picture media mismatch: %+v", doc.Media)
	}
	if store.written["pict-0.png"] == nil || len(store.written["pict-0.png"]) != len(png) {
		t.Errorf("RTF picture bytes not written to store: %d bytes", len(store.written["pict-0.png"]))
	}
	if pics != 1 {
		t.Errorf("RTF picture node count = %d, want 1", pics)
	}
}

// TestParseRTFMetadata verifies \info metadata (title/author/.../dates) goes to root attributes.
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
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if !strings.Contains(collectText(doc), "Body") {
		t.Error("metadata capture affected body paragraphs")
	}
}

// TestParseRTFMathAndObject verifies RTF Office Math (\mmath->OMML->LaTeX),
// pure formula paragraphs promoted to formula blocks, and \object \result
// cached text preserved.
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
		t.Fatalf("display formula node mismatch: %q", formulas)
	}
	txt := collectText(doc)
	if !strings.Contains(txt, `pre$x+\frac{1}{2}$post`) {
		t.Errorf("inline formula missing from paragraph text: %q", txt)
	}
	if !strings.Contains(txt, "cached text") {
		t.Errorf("\\object \\result cached text lost: %q", txt)
	}
}

// TestSampleRTFMath verifies a LibreOffice-exported \mmath formula fixture
// (including fallback pict; it must not leak as a picture when formula parsing
// succeeds).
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
		t.Fatalf("formula node mismatch: %q", formulas)
	}
	txt := collectText(doc)
	if !strings.Contains(txt, `$\begin{aligned}x \\ +\frac{1}{2}\end{aligned}$`) {
		t.Errorf("inline formula text mismatch: %q", txt)
	}
	if len(doc.Media) != 0 {
		t.Errorf("mmath fallback pict should not leak as a picture: %+v", doc.Media)
	}
}

// TestParseRTFNonShppictAndMathPictFallback verifies nonshppict does not
// extract duplicate pictures, and \mmath falls back to the pict inside the group
// when parsing fails.
func TestParseRTFNonShppictAndMathPictFallback(t *testing.T) {
	data := `{\rtf1\ansi {\*\shppict{\pict\pngblip 89504e47}}{\nonshppict{\pict\pngblip 89504e47}}\par` +
		`{\mmath {\pict\pngblip 89504e47}}\par}`
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("p.rtf", strings.NewReader(data)), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(doc.Media) != 2 {
		t.Fatalf("media count = %d, want 2 (one shppict + one formula fallback): %+v", len(doc.Media), doc.Media)
	}
	pics := 0
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pics++
		}
		return true
	})
	if pics != 2 {
		t.Errorf("picture node count = %d, want 2", pics)
	}
}
