package pptx

import (
	"archive/zip"
	"bytes"
	"testing"

	"github.com/3th1nk/owl/internal/ooxml"
)

func buildPptx(t *testing.T, entries map[string]string) *ooxml.Package {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip.Create: %v", err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	p, err := ooxml.Open(buf.Bytes(), ooxml.DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return p
}

const testEntries = `<?xml version="1.0"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rP" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/>
<Relationship Id="rT" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/thumbnail" Target="docProps/thumbnail.jpeg" TargetMode="External"/>
</Relationships>`

const slide1XML = `<?xml version="1.0"?><sld xmlns="p"><cSld><spTree>
<p:sp><p:nvSpPr><p:cNvPr name="Title"/><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr>
<p:txBody><a:p><a:r><a:t>Quarterly Report</a:t></a:r></a:p></p:txBody></p:sp>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="body"/></p:nvPr></p:nvSpPr>
<p:txBody><a:p><a:pPr lvl="1"><a:buChar char="•"/></a:pPr><a:r><a:t>Point One</a:t></a:r></a:p>
<a:p><a:r><a:t>Regular note text</a:t></a:r></a:p>
<a:p><a:pPr><a:buNone/></a:pPr><a:r><a:t>Explicit non-list</a:t></a:r></a:p></p:txBody></p:sp>
<p:pic><p:nvPicPr><p:cNvPr name="Logo"/></p:nvPicPr><p:blipFill><a:blip r:embed="rImg"/></p:blipFill></p:pic>
<p:graphicFrame><a:graphic><a:graphicData><tbl>
<a:tr><tc gridSpan="2"><txBody><a:p><a:r><a:t>Wide header</a:t></a:r></a:p></txBody></tc><tc hMerge="1"/></a:tr>
<a:tr><tc><txBody><a:p><a:r><a:t>A</a:t></a:r></a:p></txBody></tc><tc vMerge="0"/></a:tr>
</tbl></a:graphicData></a:graphic></p:graphicFrame>
</spTree></cSld></sld>`

const slide2XML = `<?xml version="1.0"?><sld xmlns="p"><cSld><spTree>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="sldImg"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:r><a:t>Thumbnail</a:t></a:r></a:p></p:txBody></p:sp>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="body"/></p:nvPr></p:nvSpPr>
<p:txBody><a:p><a:r><a:t>Second page notes body</a:t></a:r></a:p></p:txBody></p:sp>
</spTree></cSld></sld>`

// notes1 is shared with slide1; slide2 references notes2.
func testPackage(t *testing.T) *ooxml.Package {
	return buildPptx(t, map[string]string{
		"_rels/.rels":                      testEntries,
		"[Content_Types].xml":              `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"ppt/presentation.xml":             `<?xml version="1.0"?><presentation xmlns="p" xmlns:r="r"><sldIdLst><sldId id="256" r:id="rS1"/><sldId id="257" r:id="rS2"/><sldId id="258" r:id="rS1"/></sldIdLst></presentation>`,
		"ppt/_rels/presentation.xml.rels":  `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/><Relationship Id="rS2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide2.xml"/></Relationships>`,
		"ppt/slides/slide1.xml":            slide1XML,
		"ppt/slides/slide2.xml":            slide2XML,
		"ppt/slides/_rels/slide1.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rImg" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="../media/image1.png"/><Relationship Id="rN1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/notesSlide" Target="../notesSlides/notes1.xml"/></Relationships>`,
		"ppt/slides/_rels/slide2.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rN2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/notesSlide" Target="../notesSlides/notes2.xml"/></Relationships>`,
		"ppt/media/image1.png":             "PNGDATA",
		"ppt/notesSlides/notes1.xml": `<?xml version="1.0"?><notes xmlns="p"><cSld><spTree>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="sldImg"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:t>Thumbnail placeholder</a:t></a:p></p:txBody></p:sp>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="body"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:t>First page notes</a:t></a:p></p:txBody></p:sp>
</spTree></cSld></notes>`,
		"ppt/notesSlides/notes2.xml": `<?xml version="1.0"?><notes xmlns="p"><cSld><spTree>
<p:sp><p:txBody><a:p><a:t>Notes without placeholder</a:t></a:p></p:txBody></p:sp>
</spTree></cSld></notes>`,
	})
}

func TestReadPageOrder(t *testing.T) {
	p := testPackage(t)
	paths, err := Read(p)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	// Duplicate reference to rS1 (third item) should be deduplicated, keeping 2 slides.
	if len(paths) != 2 || paths[0] != "ppt/slides/slide1.xml" || paths[1] != "ppt/slides/slide2.xml" {
		t.Errorf("page order mismatch: %v", paths)
	}
}

func TestReadSlideShapes(t *testing.T) {
	p := testPackage(t)
	s := ReadSlide(p, "ppt/slides/slide1.xml")
	if len(s.Shapes) != 4 {
		t.Fatalf("shape count = %d, want 4", len(s.Shapes))
	}
	title := s.Shapes[0]
	if !title.IsTitle() || len(title.Paras) != 1 || title.Paras[0].Text != "Quarterly Report" {
		t.Errorf("title placeholder mismatch: %+v", title)
	}
	body := s.Shapes[1]
	if len(body.Paras) != 3 {
		t.Fatalf("body paragraph count = %d, want 3", len(body.Paras))
	}
	if !body.Paras[0].Bullet || body.Paras[0].Level != 1 {
		t.Errorf("Point One should be a level-2 list item: %+v", body.Paras[0])
	}
	if body.Paras[1].Bullet {
		t.Errorf("regular paragraph should not be a list item: %+v", body.Paras[1])
	}
	if body.Paras[2].Bullet {
		t.Errorf("buNone should explicitly disable the list: %+v", body.Paras[2])
	}
	if got := s.Shapes[2].Image; got != "ppt/media/image1.png" {
		t.Errorf("image path = %q, want ppt/media/image1.png", got)
	}
	tb := s.Shapes[3].Table
	if tb == nil || len(tb.Rows) != 2 {
		t.Fatalf("table mismatch: %+v", s.Shapes[3].Table)
	}
	if tb.Rows[0].Cells[0].Span != 2 || tb.Rows[0].Cells[0].Text != "Wide header" || !tb.Rows[0].Cells[1].HMerge {
		t.Errorf("table merge mismatch: %+v", tb.Rows[0].Cells)
	}
}

// TestReadParagraphsHyperlinks: a:hlinkClick r:id resolves through the slide
// rels (TargetMode="External" holds the URL), targets dedupe in document
// order, and action-only links without r:id are skipped; table cells collect
// their paragraphs' targets.
func TestReadParagraphsHyperlinks(t *testing.T) {
	slideXML := `<?xml version="1.0"?><sld xmlns="p"><cSld><spTree>
<p:sp><p:txBody><a:p><a:r><a:rPr><a:hlinkClick r:id="rL1"/></a:rPr><a:t>Linked site and </a:t></a:r><a:r><a:rPr><a:hlinkClick r:id="rL2"/></a:rPr><a:t>docs</a:t></a:r><a:r><a:rPr><a:hlinkClick r:id="rL1"/></a:rPr><a:t> again</a:t></a:r></a:p>
<a:p><a:r><a:rPr><a:hlinkClick action="ppaction://hlinksldjump" r:id="rSld"/></a:rPr><a:t>jump</a:t></a:r></a:p>
<a:p><a:r><a:rPr><a:hlinkClick action="ppaction://noaction"/></a:rPr><a:t>action only</a:t></a:r></a:p></p:txBody></p:sp>
<p:graphicFrame><a:graphic><a:graphicData><tbl>
<a:tr><tc><txBody><a:p><a:r><a:rPr><a:hlinkClick r:id="rL1"/></a:rPr><a:t>cell link</a:t></a:r></a:p></txBody></tc></a:tr>
</tbl></a:graphicData></a:graphic></p:graphicFrame>
</spTree></cSld></sld>`
	relsXML := `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rL1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="https://example.com/" TargetMode="External"/>` +
		`<Relationship Id="rL2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="https://example.com/docs" TargetMode="External"/>` +
		`<Relationship Id="rSld" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slide2.xml"/></Relationships>`
	p := buildPptx(t, map[string]string{
		"_rels/.rels":                      testEntries,
		"[Content_Types].xml":              `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"ppt/presentation.xml":             `<?xml version="1.0"?><presentation xmlns="p" xmlns:r="r"><sldIdLst><sldId id="256" r:id="rS1"/></sldIdLst></presentation>`,
		"ppt/_rels/presentation.xml.rels":  `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/></Relationships>`,
		"ppt/slides/slide1.xml":            slideXML,
		"ppt/slides/_rels/slide1.xml.rels": relsXML,
	})
	s := ReadSlide(p, "ppt/slides/slide1.xml")
	if len(s.Shapes) != 2 {
		t.Fatalf("shape count = %d, want 2", len(s.Shapes))
	}
	paras := s.Shapes[0].Paras
	if len(paras) != 3 {
		t.Fatalf("paragraph count = %d, want 3", len(paras))
	}
	want := [][]string{
		{"https://example.com/", "https://example.com/docs"}, // duplicates removed, order kept
		{"ppt/slides/slide2.xml"},                            // internal target resolved to its package path
		nil,                                                  // action without r:id has no target
	}
	for i, w := range want {
		if len(paras[i].Links) != len(w) {
			t.Fatalf("para %d links = %v, want %v", i, paras[i].Links, w)
		}
		for j := range w {
			if paras[i].Links[j] != w[j] {
				t.Errorf("para %d link %d = %q, want %q", i, j, paras[i].Links[j], w[j])
			}
		}
	}
	cell := s.Shapes[1].Table.Rows[0].Cells[0]
	if len(cell.Links) != 1 || cell.Links[0] != "https://example.com/" {
		t.Errorf("cell links = %v, want [https://example.com/]", cell.Links)
	}
}

// TestReadParagraphsBulletType: a:buAutoNum marks an ordered (auto-numbered)
// bullet, a:buChar an unordered character bullet, a:buNone neither.
func TestReadParagraphsBulletType(t *testing.T) {
	txBody := `<txBody xmlns="a"><a:p><a:pPr><a:buChar char="•"/></a:pPr><a:r><a:t>char bullet</a:t></a:r></a:p>` +
		`<a:p><a:pPr><a:buAutoNum type="arabicPeriod"/></a:pPr><a:r><a:t>auto num</a:t></a:r></a:p>` +
		`<a:p><a:pPr><a:buAutoNum type="arabicPeriod"/><a:buNone/></a:pPr><a:r><a:t>disabled</a:t></a:r></a:p>` +
		`<a:p><a:r><a:t>plain</a:t></a:r></a:p></txBody>`
	tree, err := ooxml.ParseTree([]byte(txBody))
	if err != nil {
		t.Fatalf("ParseTree: %v", err)
	}
	paras := readParagraphs(tree, ooxml.Rels{}, nil)
	if len(paras) != 4 {
		t.Fatalf("paragraph count = %d, want 4", len(paras))
	}
	cases := []struct {
		text    string
		bullet  bool
		ordered bool
	}{{"char bullet", true, false}, {"auto num", true, true}, {"disabled", false, false}, {"plain", false, false}}
	for i, w := range cases {
		p := paras[i]
		if p.Text != w.text || p.Bullet != w.bullet || p.Ordered != w.ordered {
			t.Errorf("para %d = %+v, want %q bullet=%v ordered=%v", i, p, w.text, w.bullet, w.ordered)
		}
	}
}

func TestReadNotes(t *testing.T) {
	p := testPackage(t)
	if got := ReadSlide(p, "ppt/slides/slide1.xml").Notes; got != "First page notes" {
		t.Errorf("notes should only take body placeholder: %q", got)
	}
	// Shapes with a placeholder without type are also included.
	if got := ReadSlide(p, "ppt/slides/slide2.xml").Notes; got != "Notes without placeholder" {
		t.Errorf("notes without placeholder mismatch: %q", got)
	}
}

func TestReadChartAndSmartArt(t *testing.T) {
	p := buildPptx(t, map[string]string{
		"_rels/.rels":                     testEntries,
		"[Content_Types].xml":             `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"ppt/presentation.xml":            `<?xml version="1.0"?><p:presentation xmlns:p="urn:p" xmlns:r="urn:r"><p:sldIdLst><p:sldId id="256" r:id="rS1"/></p:sldIdLst></p:presentation>`,
		"ppt/_rels/presentation.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/></Relationships>`,
		"ppt/slides/slide1.xml": `<?xml version="1.0"?><p:sld xmlns:p="urn:p" xmlns:a="urn:a" xmlns:c="urn:c" xmlns:dgm="urn:dgm" xmlns:r="urn:r"><p:cSld><p:spTree>
<p:graphicFrame><a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/chart"><c:chart r:id="rC1"/></a:graphicData></a:graphic></p:graphicFrame>
<p:graphicFrame><a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/diagram"><dgm:relIds r:dm="rD1"/></a:graphicData></a:graphic></p:graphicFrame>
</p:spTree></p:cSld></p:sld>`,
		"ppt/slides/_rels/slide1.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rC1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/chart" Target="../charts/chart1.xml"/>
<Relationship Id="rD1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/diagramData" Target="../diagrams/data1.xml"/>
</Relationships>`,
		"ppt/charts/chart1.xml": `<?xml version="1.0"?><c:chartSpace xmlns:c="urn:c" xmlns:a="urn:a"><c:chart>
<c:title><c:tx><c:rich><a:p><a:r><a:t>Quarterly Revenue</a:t></a:r></a:p></c:rich></c:tx></c:title>
<c:plotArea><c:barChart>
<c:ser>
  <c:tx><c:strRef><c:strCache><c:pt idx="0"><c:v>2025</c:v></c:pt></c:strCache></c:strRef></c:tx>
  <c:cat><c:strRef><c:strCache><c:pt idx="0"><c:v>Q1</c:v></c:pt><c:pt idx="1"><c:v>Q2</c:v></c:pt></c:strCache></c:strRef></c:cat>
  <c:val><c:numRef><c:numCache><c:pt idx="0"><c:v>100</c:v></c:pt><c:pt idx="1"><c:v>150</c:v></c:pt></c:numCache></c:numRef></c:val>
</c:ser>
<c:ser>
  <c:tx><c:v>2026</c:v></c:tx>
  <c:cat><c:strRef><c:strCache><c:pt idx="0"><c:v>Q1</c:v></c:pt><c:pt idx="1"><c:v>Q2</c:v></c:pt></c:strCache></c:strRef></c:cat>
  <c:val><c:numRef><c:numCache><c:pt idx="0"><c:v>120</c:v></c:pt><c:pt idx="1"><c:v>180</c:v></c:pt></c:numCache></c:numRef></c:val>
</c:ser>
</c:barChart></c:plotArea></c:chart></c:chartSpace>`,
		"ppt/diagrams/data1.xml": `<?xml version="1.0"?><dgm:dataModel xmlns:dgm="urn:dgm" xmlns:a="urn:a">
<dgm:ptLst>
  <dgm:pt modelId="doc0" type="doc"/>
  <dgm:pt modelId="n2"><dgm:t><a:p><a:r><a:t>Stage 2</a:t></a:r></a:p></dgm:t></dgm:pt>
  <dgm:pt modelId="n1"><dgm:t><a:p><a:r><a:t>Stage 1</a:t></a:r></a:p></dgm:t></dgm:pt>
  <dgm:pt modelId="n1a"><dgm:t><a:p><a:r><a:t>Subtask A</a:t></a:r></a:p></dgm:t></dgm:pt>
  <dgm:pt modelId="p1" type="pres"><dgm:t><a:p><a:r><a:t>Stage 1</a:t></a:r></a:p></dgm:t></dgm:pt>
</dgm:ptLst>
<dgm:cxnLst>
  <dgm:cxn srcId="doc0" destId="n2" srcOrd="1"/>
  <dgm:cxn srcId="doc0" destId="n1" srcOrd="0"/>
  <dgm:cxn srcId="n1" destId="n1a" srcOrd="0"/>
  <dgm:cxn type="presOf" srcId="n1" destId="p1" srcOrd="0"/>
</dgm:cxnLst>
</dgm:dataModel>`,
	})

	s := ReadSlide(p, "ppt/slides/slide1.xml")
	if len(s.Shapes) != 2 {
		t.Fatalf("shape count = %d, want 2 (chart + SmartArt)", len(s.Shapes))
	}
	ch := s.Shapes[0].Chart
	if ch == nil || ch.Title != "Quarterly Revenue" || ch.Table == nil || len(ch.Table.Rows) != 3 {
		t.Fatalf("chart parse mismatch: %+v", ch)
	}
	if ch.Table.Rows[0].Cells[1].Text != "2025" || ch.Table.Rows[0].Cells[2].Text != "2026" {
		t.Errorf("chart header mismatch: %+v", ch.Table.Rows[0].Cells)
	}
	if ch.Table.Rows[2].Cells[0].Text != "Q2" || ch.Table.Rows[2].Cells[1].Text != "150" || ch.Table.Rows[2].Cells[2].Text != "180" {
		t.Errorf("chart last row mismatch: %+v", ch.Table.Rows[2].Cells)
	}

	// SmartArt: sorted by srcOrd with indentation levels; skips pres presentation copies to avoid duplication.
	paras := s.Shapes[1].Paras
	if len(paras) != 3 {
		t.Fatalf("SmartArt paragraph count = %d, want 3: %+v", len(paras), paras)
	}
	want := []struct {
		text  string
		level int
	}{
		{"Stage 1", 0},
		{"Subtask A", 1},
		{"Stage 2", 0},
	}
	for i, w := range want {
		if paras[i].Text != w.text || paras[i].Level != w.level || !paras[i].Bullet {
			t.Errorf("SmartArt[%d] = %+v, want %+v", i, paras[i], w)
		}
	}
}

// TestSlideSize verifies p:sldSz parsing (EMU -> pt) and the implausible /
// absent fallbacks.
func TestSlideSize(t *testing.T) {
	base := map[string]string{
		"_rels/.rels":         testEntries,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
	}
	mk := func(t *testing.T, sldSz string) *ooxml.Package {
		t.Helper()
		pres := `<?xml version="1.0"?><presentation xmlns="p" xmlns:r="r"><sldIdLst/></presentation>`
		if sldSz != "" {
			pres = `<?xml version="1.0"?><presentation xmlns="p" xmlns:r="r"><sldIdLst/>` + sldSz + `</presentation>`
		}
		e := map[string]string{}
		for k, v := range base {
			e[k] = v
		}
		e["ppt/presentation.xml"] = pres
		return buildPptx(t, e)
	}
	// Standard 16:9: 12192000x6858000 EMU = 960x540 pt.
	w, h, ok := SlideSize(mk(t, `<sldSz cx="12192000" cy="6858000"/>`))
	if !ok || w != 960 || h != 540 {
		t.Errorf("16:9 size = %v %v %v, want 960 540 true", w, h, ok)
	}
	// Missing element.
	if _, _, ok := SlideSize(mk(t, "")); ok {
		t.Error("missing sldSz should not report ok")
	}
	// Garbage and implausible values.
	for _, bad := range []string{
		`<sldSz cx="abc" cy="6858000"/>`,
		`<sldSz cx="0" cy="0"/>`,
		`<sldSz cx="-1" cy="6858000"/>`,
		`<sldSz cx="99999999" cy="6858000"/>`,
	} {
		if _, _, ok := SlideSize(mk(t, bad)); ok {
			t.Errorf("implausible %s should not report ok", bad)
		}
	}
	// 4:3: 9144000x6858000 EMU = 720x540 pt.
	w, h, ok = SlideSize(mk(t, `<sldSz cx="9144000" cy="6858000"/>`))
	if !ok || w != 720 || h != 540 {
		t.Errorf("4:3 size = %v %v %v, want 720 540 true", w, h, ok)
	}
}

// TestShapeGeometry verifies a:xfrm parsing (EMU -> pt) for text shapes,
// pictures and tables, the nil fallback for shapes without geometry, and the
// group child-space mapping (chOff/chExt scaling).
func TestShapeGeometry(t *testing.T) {
	const slide = `<?xml version="1.0"?><p:sld xmlns:p="urn:p" xmlns:a="urn:a"><p:cSld><p:spTree>
<p:sp><p:nvSpPr><p:cNvPr name="Box"/><p:nvPr/></p:nvSpPr>
<p:spPr><a:xfrm><a:off x="381000" y="254000"/><a:ext cx="4572000" cy="2286000"/></a:xfrm></p:spPr>
<p:txBody><a:p><a:r><a:t>positioned</a:t></a:r></a:p></p:txBody></p:sp>
<p:sp><p:nvSpPr><p:cNvPr name="NoGeom"/><p:nvPr/></p:nvSpPr><p:txBody><a:p><a:r><a:t>plain</a:t></a:r></a:p></p:txBody></p:sp>
<p:pic><p:nvPicPr><p:cNvPr name="Img"/></p:nvPicPr>
<p:spPr><a:xfrm><a:off x="7620000" y="254000"/><a:ext cx="2286000" cy="2286000"/></a:xfrm></p:spPr>
<p:blipFill><a:blip r:embed="rI"/></p:blipFill></p:pic>
<p:graphicFrame><p:nvGraphicFramePr><p:cNvPr name="H"/></p:nvGraphicFramePr><p:xfrm><a:off x="0" y="5080000"/><a:ext cx="4572000" cy="1524000"/></p:xfrm>
<a:graphic><a:graphicData><tbl><a:tr><a:tc><a:txBody><a:p><a:r><a:t>H</a:t></a:r></a:p></a:tc></a:tr></tbl></a:graphicData></a:graphic></p:graphicFrame>
<p:grpSp><p:nvGrpSpPr><p:cNvPr name="G"/></p:nvGrpSpPr>
<p:grpSpPr><a:xfrm><a:off x="1270000" y="254000"/><a:ext cx="4572000" cy="2286000"/><a:chOff x="0" y="0"/><a:chExt cx="9144000" cy="4572000"/></a:xfrm></p:grpSpPr>
<p:sp><p:nvSpPr><p:cNvPr name="Child"/><p:nvPr/></p:nvSpPr>
<p:spPr><a:xfrm><a:off x="914400" y="914400"/><a:ext cx="1828800" cy="914400"/></a:xfrm></p:spPr>
<p:txBody><a:p><a:r><a:t>child</a:t></a:r></a:p></p:txBody></p:sp>
</p:grpSp>
</p:spTree></p:cSld></p:sld>`
	e := map[string]string{
		"_rels/.rels":                      testEntries,
		"[Content_Types].xml":              `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"ppt/presentation.xml":             `<?xml version="1.0"?><presentation xmlns="p" xmlns:r="r"><sldIdLst/></presentation>`,
		"ppt/slides/slide1.xml":            slide,
		"ppt/slides/_rels/slide1.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rI" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="../media/i.png"/></Relationships>`,
		"ppt/media/i.png":                  "PNG",
	}
	s := ReadSlide(buildPptx(t, e), "ppt/slides/slide1.xml")
	if len(s.Shapes) != 5 {
		t.Fatalf("shapes = %d, want 5", len(s.Shapes))
	}
	cases := []struct {
		name string
		box  *Geom
	}{{"Box", &Geom{30, 20, 360, 180}}, {"NoGeom", nil}, {"Img", &Geom{600, 20, 180, 180}}, {"H", &Geom{0, 400, 360, 120}}, {"Child", &Geom{136, 56, 72, 36}}}
	for i, w := range cases {
		sh := s.Shapes[i]
		if sh.Name != w.name {
			t.Errorf("shape %d name = %q, want %q", i, sh.Name, w.name)
		}
		if (sh.Box == nil) != (w.box == nil) {
			t.Errorf("shape %q box = %+v, want %+v", w.name, sh.Box, w.box)
			continue
		}
		if w.box != nil && (*sh.Box != *w.box) {
			t.Errorf("shape %q box = %+v, want %+v", w.name, *sh.Box, *w.box)
		}
	}
}
