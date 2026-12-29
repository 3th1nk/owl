package owl

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// buildTestPptx builds a PPTX byte stream for end-to-end tests.
func buildTestPptx(t *testing.T) []byte {
	t.Helper()
	entries := map[string]string{
		"_rels/.rels":                     `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rP" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/></Relationships>`,
		"[Content_Types].xml":             `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"ppt/presentation.xml":            `<?xml version="1.0"?><p:presentation xmlns:p="urn:p" xmlns:r="urn:r"><p:sldIdLst><p:sldId id="256" r:id="rS1"/><p:sldId id="257" r:id="rS2"/></p:sldIdLst><p:sldSz cx="12192000" cy="6858000"/></p:presentation>`,
		"ppt/_rels/presentation.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/><Relationship Id="rS2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide2.xml"/></Relationships>`,
		"ppt/slides/slide1.xml": `<?xml version="1.0"?><p:sld xmlns:p="urn:p" xmlns:a="urn:a" xmlns:r="urn:r"><p:cSld><p:spTree>
<p:sp><p:nvSpPr><p:cNvPr name="Title"/><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:r><a:t>Project Review</a:t></a:r></a:p></p:txBody></p:sp>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="body"/></p:nvPr></p:nvSpPr><p:txBody>
<a:p><a:pPr><a:buChar/></a:pPr><a:r><a:t>Progress Summary</a:t></a:r></a:p>
<a:p><a:r><a:t>This page has no list.</a:t></a:r></a:p>
</p:txBody></p:sp>
</p:spTree></p:cSld></p:sld>`,
		"ppt/slides/_rels/slide1.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rN" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/notesSlide" Target="../notesSlides/notes1.xml"/></Relationships>`,
		"ppt/slides/slide2.xml": `<?xml version="1.0"?><p:sld xmlns:p="urn:p" xmlns:a="urn:a" xmlns:r="urn:r"><p:cSld><p:spTree>
<p:sp><p:nvSpPr><p:cNvPr name="Title 2"/><p:nvPr><p:ph type="ctrTitle"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:r><a:t>Second Slide Title</a:t></a:r></a:p></p:txBody></p:sp>
<p:graphicFrame><a:graphic><a:graphicData><a:tbl>
<a:tr><a:tc><a:txBody><a:p><a:r><a:t>Metric</a:t></a:r></a:p></a:txBody></a:tc><a:tc><a:txBody><a:p><a:r><a:t>Value</a:t></a:r></a:p></a:txBody></a:tc></a:tr>
<a:tr><a:tc><a:txBody><a:p><a:r><a:t>Coverage</a:t></a:r></a:p></a:txBody></a:tc><a:tc><a:txBody><a:p><a:r><a:t>82%</a:t></a:r></a:p></a:txBody></a:tc></a:tr>
</a:tbl></a:graphicData></a:graphic></p:graphicFrame>
</p:spTree></p:cSld></p:sld>`,
		"ppt/slides/_rels/slide2.xml.rels":      `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rN" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/notesSlide" Target="../notesSlides/notes1.xml"/></Relationships>`,
		"ppt/notesSlides/_rels/notes1.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"/>`,
		"ppt/notesSlides/notes1.xml": `<?xml version="1.0"?><p:notes xmlns:p="urn:p" xmlns:a="urn:a"><p:cSld><p:spTree>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="sldImg"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:t>Thumbnail</a:t></a:p></p:txBody></p:sp>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="body"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:t>Speaker details</a:t></a:p></p:txBody></p:sp>
</p:spTree></p:cSld></p:notes>`,
	}
	return buildZipGeneric(t, entries)
}

func TestParsePPTXProjection(t *testing.T) {
	doc := parseSourceBytes(t, "report.pptx", buildTestPptx(t))
	if doc.Format != FormatPPTX {
		t.Fatalf("format = %q, want pptx", doc.Format)
	}

	root := doc.Node(doc.Root)
	if len(root.Children) != 2 {
		t.Fatalf("slide count = %d, want 2", len(root.Children))
	}
	slide1 := doc.Node(root.Children[0])
	if slide1.Type != LabelGroup || slide1.Group.Kind != GroupSlide {
		t.Errorf("slide container mismatch: %+v", slide1.Group)
	}

	// Slide 1: title + list item + body; notes layer.
	var title, notes *Node
	listItems := 0
	Walk(doc, func(n *Node) bool {
		switch {
		case n.Type == LabelTitle && title == nil:
			title = n
		case n.Type == LabelListItem:
			listItems++
		case n.Layer == LayerNotes && notes == nil:
			notes = n
		}
		return true
	})
	if title == nil || title.Text != "Project Review" || title.Level != 1 {
		t.Errorf("title mismatch: %+v", title)
	}
	if listItems != 1 {
		t.Errorf("list item count = %d, want 1", listItems)
	}
	if notes == nil || notes.Text != "Speaker details" {
		t.Errorf("notes mismatch: %+v", notes)
	}

	// Slide 2: ctrTitle is also a title; table projection.
	var slide2Table *TableData
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable && doc.Node(n.Parent).Group.Label == "slide-2" {
			slide2Table = n.Table
			return false
		}
		return true
	})
	if slide2Table == nil {
		t.Fatal("slide 2 table missing")
	}
	if slide2Table.Cells[0][0].Text != "Metric" || slide2Table.Cells[1][1].Text != "82%" {
		t.Errorf("table content mismatch: %+v", slide2Table.Cells)
	}

	// Export checks.
	md := Markdown(doc)
	if !strings.Contains(md, "# Project Review") || !strings.Contains(md, "# Second Slide Title") {
		t.Errorf("Markdown export missing heading:\n%s", md)
	}
	if !strings.Contains(md, "<td>Metric</td>") || !strings.Contains(md, "<td>Value</td>") {
		t.Errorf("Markdown export missing table:\n%s", md)
	}
}

func TestPPTXJSONRoundTrip(t *testing.T) {
	doc := parseSourceBytes(t, "report.pptx", buildTestPptx(t))
	data, err := MarshalJSON(doc)
	if err != nil {
		t.Fatalf("MarshalJSON: %v", err)
	}
	got, err := UnmarshalJSON(data)
	if err != nil {
		t.Fatalf("UnmarshalJSON: %v", err)
	}
	if len(got.Nodes) != len(doc.Nodes) {
		t.Errorf("round-trip node count mismatch: %d vs %d", len(got.Nodes), len(doc.Nodes))
	}
}

// buildGroupPptx builds a PPTX with grpSp groups (nested) and pictures.
func buildGroupPptx(t *testing.T) []byte {
	t.Helper()
	entries := map[string]string{
		"_rels/.rels":                     `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rP" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/></Relationships>`,
		"[Content_Types].xml":             `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/><Default Extension="png" ContentType="image/png"/></Types>`,
		"ppt/presentation.xml":            `<?xml version="1.0"?><p:presentation xmlns:p="urn:p" xmlns:r="urn:r"><p:sldIdLst><p:sldId id="256" r:id="rS1"/></p:sldIdLst></p:presentation>`,
		"ppt/_rels/presentation.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/></Relationships>`,
		"ppt/media/img1.png":              "\x89PNG-fake-bytes",
		"ppt/slides/slide1.xml": `<?xml version="1.0"?><p:sld xmlns:p="urn:p" xmlns:a="urn:a" xmlns:r="urn:r"><p:cSld><p:spTree>
<p:grpSp><p:nvGrpSpPr><p:cNvPr name="Group One"/></p:nvGrpSpPr>
<p:sp><p:nvSpPr><p:cNvPr name="Group Text"/><p:nvPr/></p:nvSpPr><p:txBody><a:p><a:r><a:t>Grouped text</a:t></a:r></a:p></p:txBody></p:sp>
<p:grpSp><p:nvGrpSpPr><p:cNvPr name="Nested Group"/></p:nvGrpSpPr>
<p:pic><p:nvPicPr><p:cNvPr name="Group Picture"/></p:nvPicPr><p:blipFill><a:blip r:embed="rI"/></p:blipFill></p:pic>
</p:grpSp>
</p:grpSp>
<p:pic><p:nvPicPr><p:cNvPr name="Top Picture"/></p:nvPicPr><p:blipFill><a:blip r:embed="rI"/></p:blipFill></p:pic>
</p:spTree></p:cSld></p:sld>`,
		"ppt/slides/_rels/slide1.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rI" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="../media/img1.png"/></Relationships>`,
	}
	return buildZipGeneric(t, entries)
}

// memStore is an in-memory ResourceStore that records written content.
type memStore struct {
	ctx     context.Context
	written map[string][]byte
}

func newMemStore() *memStore {
	return &memStore{ctx: context.Background(), written: map[string][]byte{}}
}

func (s *memStore) Put(_ context.Context, name string, r ReadSeeker) (string, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	s.written[name] = data
	return "stored/" + name, nil
}

func TestPPTXResourceStoreAndGroup(t *testing.T) {
	data := buildGroupPptx(t)
	store := newMemStore()
	doc, err := Parse(context.Background(), NewSource("group.pptx", bytes.NewReader(data)), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	// grpSp recursion: group text, nested group picture, and top-level picture all flattened.
	var texts, pics int
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pics++
		}
		if n.Text == "Grouped text" {
			texts++
		}
		return true
	})
	if texts != 1 {
		t.Errorf("text nodes in group = %d, want 1", texts)
	}
	if pics != 2 {
		t.Errorf("picture nodes = %d, want 2 (nested group + top level)", pics)
	}

	// ResourceStore: image binary written, Ref and metadata filled in.
	if len(store.written) != 1 {
		t.Fatalf("store writes = %d, want 1", len(store.written))
	}
	b, ok := store.written["img1.png"]
	if !ok || string(b) != "\x89PNG-fake-bytes" {
		t.Errorf("store content mismatch: %v", store.written)
	}
	if len(doc.Media) != 1 {
		t.Fatalf("Media count = %d, want 1", len(doc.Media))
	}
	m := doc.Media[0]
	if m.Ref != "stored/img1.png" {
		t.Errorf("Ref = %q, want stored/img1.png", m.Ref)
	}
	if m.MIMEType != "image/png" || m.Size != int64(len("\x89PNG-fake-bytes")) {
		t.Errorf("metadata mismatch: %+v", m)
	}
	if m.SHA256 == "" {
		t.Errorf("SHA256 not filled in")
	}

	// Without a store, keep the package path.
	doc2, err := Parse(context.Background(), NewSource("group.pptx", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("Parse without store: %v", err)
	}
	if doc2.Media[0].Ref != "ppt/media/img1.png" {
		t.Errorf("Ref without store = %q, want package path", doc2.Media[0].Ref)
	}
}

func TestPPTXChartAndSmartArtEndToEnd(t *testing.T) {
	data := buildZipGeneric(t, map[string]string{
		"_rels/.rels":                     `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rP" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/></Relationships>`,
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
<c:title><c:tx><c:rich><a:p><a:r><a:t>Share Distribution</a:t></a:r></a:p></c:rich></c:tx></c:title>
<c:plotArea><c:pieChart><c:ser>
  <c:tx><c:v>Share</c:v></c:tx>
  <c:cat><c:strRef><c:strCache><c:pt idx="0"><c:v>A</c:v></c:pt><c:pt idx="1"><c:v>B</c:v></c:pt></c:strCache></c:strRef></c:cat>
  <c:val><c:numRef><c:numCache><c:pt idx="0"><c:v>60</c:v></c:pt><c:pt idx="1"><c:v>40</c:v></c:pt></c:numCache></c:numRef></c:val>
</c:ser></c:pieChart></c:plotArea></c:chart></c:chartSpace>`,
		"ppt/diagrams/data1.xml": `<?xml version="1.0"?><dgm:dataModel xmlns:dgm="urn:dgm" xmlns:a="urn:a"><dgm:ptLst>
  <dgm:pt modelId="d" type="doc"/>
  <dgm:pt modelId="1"><dgm:t><a:p><a:r><a:t>Input</a:t></a:r></a:p></dgm:t></dgm:pt>
  <dgm:pt modelId="2"><dgm:t><a:p><a:r><a:t>Output</a:t></a:r></a:p></dgm:t></dgm:pt>
</dgm:ptLst><dgm:cxnLst>
  <dgm:cxn srcId="d" destId="1" srcOrd="0"/>
  <dgm:cxn srcId="d" destId="2" srcOrd="1"/>
</dgm:cxnLst></dgm:dataModel>`,
	})

	doc := parseSourceBytes(t, "chart.pptx", data)
	md := Markdown(doc)
	for _, want := range []string{"Share Distribution", "<th></th><th>Share</th>", "<td>A</td><td>60</td>", "<td>B</td><td>40</td>", "- Input", "- Output"} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown missing %q:\n%s", want, md)
		}
	}
	var chartTitle, chartTbl bool
	Walk(doc, func(n *Node) bool {
		if n.Attrs["pptx.part"] == "chart.title" && n.Text == "Share Distribution" {
			chartTitle = true
		}
		if n.Attrs["pptx.part"] == "chart" && n.Type == LabelTable {
			chartTbl = true
		}
		return true
	})
	if !chartTitle || !chartTbl {
		t.Errorf("chart provenance markers missing: title=%v table=%v", chartTitle, chartTbl)
	}
}

// TestPPTXOrderedList: a:buAutoNum paragraphs project an ordered list container
// (pptx.ordered + canonical md.ordered), a following a:buChar run splits into an
// unordered container, and the ordered flag reaches the content_list sub_type.
func TestPPTXOrderedList(t *testing.T) {
	entries := map[string]string{
		"_rels/.rels":                     `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rP" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/></Relationships>`,
		"[Content_Types].xml":             `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"ppt/presentation.xml":            `<?xml version="1.0"?><p:presentation xmlns:p="urn:p" xmlns:r="urn:r"><p:sldIdLst><p:sldId id="256" r:id="rS1"/></p:sldIdLst></p:presentation>`,
		"ppt/_rels/presentation.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/></Relationships>`,
		"ppt/slides/slide1.xml": `<?xml version="1.0"?><p:sld xmlns:p="urn:p" xmlns:a="urn:a"><p:cSld><p:spTree>
<p:sp><p:nvSpPr><p:cNvPr name="Body"/><p:nvPr/></p:nvSpPr><p:txBody>
<a:p><a:pPr><a:buAutoNum type="arabicPeriod"/></a:pPr><a:r><a:t>numbered one</a:t></a:r></a:p>
<a:p><a:pPr><a:buAutoNum type="arabicPeriod"/></a:pPr><a:r><a:t>numbered two</a:t></a:r></a:p>
<a:p><a:pPr><a:buChar char="•"/></a:pPr><a:r><a:t>char item</a:t></a:r></a:p>
</p:txBody></p:sp>
</p:spTree></p:cSld></p:sld>`,
	}
	doc, err := Parse(context.Background(), NewSource("ordered.pptx", bytes.NewReader(buildZipGeneric(t, entries))))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var lists []*Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelGroup && n.Group != nil && n.Group.Kind == GroupList {
			lists = append(lists, n)
		}
		return true
	})
	if len(lists) != 2 {
		t.Fatalf("list containers = %d, want 2 (ordered run, then character run)", len(lists))
	}
	if v, _ := lists[0].Attrs["md.ordered"].(bool); !v {
		t.Errorf("first container md.ordered = %v, want true", lists[0].Attrs["md.ordered"])
	}
	if v, _ := lists[0].Attrs["pptx.ordered"].(bool); !v {
		t.Errorf("first container pptx.ordered = %v, want true", lists[0].Attrs["pptx.ordered"])
	}
	if v, _ := lists[1].Attrs["md.ordered"].(bool); v {
		t.Errorf("second container md.ordered = %v, want false", lists[1].Attrs["md.ordered"])
	}
	cl, err := ContentList(doc)
	if err != nil {
		t.Fatalf("ContentList: %v", err)
	}
	if !strings.Contains(string(cl), `"sub_type": "decimal"`) {
		t.Errorf("content_list missing ordered sub_type: %s", cl)
	}
}

// TestPPTXSlideGeometryPages: p:sldSz carries the slide canvas into doc.Pages
// (one entry per slide), and the exported PDF reflows onto the 16:9 page size
// instead of A4.
func TestPPTXSlideGeometryPages(t *testing.T) {
	doc := parseSourceBytes(t, "deck.pptx", buildTestPptx(t))
	if len(doc.Pages) != 2 || doc.Pages[0].Width != 960 || doc.Pages[0].Height != 540 {
		t.Fatalf("Pages = %+v, want two 960x540 entries", doc.Pages)
	}
	var buf bytes.Buffer
	if err := PDF(doc, &buf); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	sd, err := syntax.Open(buf.Bytes(), syntax.DefaultLimits())
	if err != nil {
		t.Fatalf("syntax open: %v", err)
	}
	pagesDict, ok := sd.Resolve(sd.Root().Get("Pages")).(*syntax.Dict)
	if !ok {
		t.Fatalf("missing page tree")
	}
	// MediaBox is written per page; take the first page's.
	kids, _ := sd.Resolve(pagesDict.Get("Kids")).(syntax.Array)
	if len(kids) == 0 {
		t.Fatalf("empty page tree")
	}
	pageDict, ok := sd.Resolve(kids[0]).(*syntax.Dict)
	if !ok {
		t.Fatalf("first page is not a dict")
	}
	mb, ok := sd.Resolve(pageDict.Get("MediaBox")).(syntax.Array)
	if !ok || len(mb) != 4 {
		t.Fatalf("MediaBox = %v", mb)
	}
	want := []float64{0, 0, 960, 540}
	for i, w := range want {
		v := 0.0
		switch n := sd.Resolve(mb[i]).(type) {
		case syntax.Int:
			v = float64(n)
		case syntax.Real:
			v = float64(n)
		}
		if v != w {
			t.Errorf("MediaBox[%d] = %v, want %v", i, v, w)
		}
	}
	// Reflow exports one page per slide (2-slide deck -> 2 pages), and each
	// slide's content lands on its own page.
	if got := pptxPDFPageCount(t, &buf); got != 2 {
		t.Fatalf("exported page count = %d, want one page per slide (2)", got)
	}
	back := parseSourceBytes(t, "out.pdf", buf.Bytes())
	if p := pptxBackPage(t, back, "Project Review"); p != 1 {
		t.Fatalf("slide 1 title landed on page %d, want 1", p)
	}
	if p := pptxBackPage(t, back, "Second Slide Title"); p != 2 {
		t.Fatalf("slide 2 title landed on page %d, want 2", p)
	}
}

// pptxPDFPageCount reads /Pages /Count from an exported PDF.
func pptxPDFPageCount(t *testing.T, buf *bytes.Buffer) int {
	t.Helper()
	sd, err := syntax.Open(buf.Bytes(), syntax.DefaultLimits())
	if err != nil {
		t.Fatalf("syntax open: %v", err)
	}
	pagesDict, ok := sd.Resolve(sd.Root().Get("Pages")).(*syntax.Dict)
	if !ok {
		t.Fatalf("missing page tree")
	}
	n, ok := sd.Resolve(pagesDict.Get("Count")).(syntax.Int)
	if !ok {
		t.Fatalf("missing page count")
	}
	return int(n)
}

// pptxBackPage round-trip parses an exported PDF and returns the page number
// the first node containing substr landed on (0 when absent).
func pptxBackPage(t *testing.T, doc *Document, substr string) int {
	t.Helper()
	page := 0
	Walk(doc, func(n *Node) bool {
		if page == 0 && strings.Contains(n.Text, substr) && len(n.Prov) > 0 && n.Prov[0].Page > 0 {
			page = n.Prov[0].Page
		}
		return true
	})
	return page
}

// TestPPTXReflowSlidePaginationOverflow: slide content taller than the slide
// page spills onto continuation pages (content preservation), and the next
// slide still starts on a fresh page instead of interleaving.
func TestPPTXReflowSlidePaginationOverflow(t *testing.T) {
	var bodyLines strings.Builder
	for i := 1; i <= 24; i++ {
		bodyLines.WriteString(`<a:p><a:r><a:t>overflow line `)
		bodyLines.WriteString(string([]byte{byte('0' + i/10), byte('0' + i%10)}))
		bodyLines.WriteString(`</a:t></a:r></a:p>`)
	}
	entries := map[string]string{
		"_rels/.rels":                     `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rP" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/></Relationships>`,
		"[Content_Types].xml":             `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"ppt/presentation.xml":            `<?xml version="1.0"?><p:presentation xmlns:p="urn:p" xmlns:r="urn:r"><p:sldIdLst><p:sldId id="256" r:id="rS1"/><p:sldId id="257" r:id="rS2"/></p:sldIdLst><p:sldSz cx="6400800" cy="5080000"/></p:presentation>`,
		"ppt/_rels/presentation.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/><Relationship Id="rS2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide2.xml"/></Relationships>`,
		"ppt/slides/slide1.xml": `<?xml version="1.0"?><p:sld xmlns:p="urn:p" xmlns:a="urn:a"><p:cSld><p:spTree>
<p:sp><p:nvSpPr><p:cNvPr name="Title"/><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:r><a:t>Long Slide</a:t></a:r></a:p></p:txBody></p:sp>
<p:sp><p:nvSpPr><p:nvPr/></p:nvSpPr><p:txBody>` + bodyLines.String() + `</p:txBody></p:sp>
</p:spTree></p:cSld></p:sld>`,
		"ppt/slides/slide2.xml": `<?xml version="1.0"?><p:sld xmlns:p="urn:p" xmlns:a="urn:a"><p:cSld><p:spTree>
<p:sp><p:nvSpPr><p:cNvPr name="Title 2"/><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:r><a:t>After Overflow</a:t></a:r></a:p></p:txBody></p:sp>
</p:spTree></p:cSld></p:sld>`,
	}
	doc := parseSourceBytes(t, "deck.pptx", buildZipGeneric(t, entries))
	var buf bytes.Buffer
	if err := PDF(doc, &buf); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	// 400pt-tall slide page: slide 1 (title + 24 lines) spills onto a second
	// page; slide 2 starts on page 3.
	if got := pptxPDFPageCount(t, &buf); got != 3 {
		t.Fatalf("page count = %d, want 3 (slide 1 spill + slide 2 fresh page)", got)
	}
	back := parseSourceBytes(t, "out.pdf", buf.Bytes())
	if p := pptxBackPage(t, back, "overflow line 24"); p != 2 {
		t.Fatalf("slide 1 last line landed on page %d, want 2", p)
	}
	if p := pptxBackPage(t, back, "After Overflow"); p != 3 {
		t.Fatalf("slide 2 title landed on page %d, want 3", p)
	}
}

// TestPPTXShapeProvBoxes: shape a:xfrm geometry lands in node Prov (page +
// bounding box) and reaches the content_list bbox projection.
func TestPPTXShapeProvBoxes(t *testing.T) {
	entries := map[string]string{
		"_rels/.rels":                     `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rP" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/></Relationships>`,
		"[Content_Types].xml":             `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"ppt/presentation.xml":            `<?xml version="1.0"?><p:presentation xmlns:p="urn:p" xmlns:r="urn:r"><p:sldIdLst><p:sldId id="256" r:id="rS1"/></p:sldIdLst><p:sldSz cx="12192000" cy="6858000"/></p:presentation>`,
		"ppt/_rels/presentation.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/></Relationships>`,
		"ppt/slides/slide1.xml": `<?xml version="1.0"?><p:sld xmlns:p="urn:p" xmlns:a="urn:a"><p:cSld><p:spTree>
<p:sp><p:nvSpPr><p:cNvPr name="Title"/><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr>
<p:spPr><a:xfrm><a:off x="1270000" y="1270000"/><a:ext cx="6096000" cy="3048000"/></a:xfrm></p:spPr>
<p:txBody><a:p><a:r><a:t>Deck Title</a:t></a:r></a:p></p:txBody></p:sp>
<p:sp><p:nvSpPr><p:cNvPr name="Body"/><p:nvPr/></p:nvSpPr>
<p:spPr><a:xfrm><a:off x="1270000" y="4826000"/><a:ext cx="6096000" cy="1524000"/></a:xfrm></p:spPr>
<p:txBody><a:p><a:pPr><a:buAutoNum type="arabicPeriod"/></a:pPr><a:r><a:t>point one</a:t></a:r></a:p></p:txBody></p:sp>
</p:spTree></p:cSld></p:sld>`,
	}
	doc, err := Parse(context.Background(), NewSource("boxes.pptx", bytes.NewReader(buildZipGeneric(t, entries))))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var title, list *Node
	Walk(doc, func(n *Node) bool {
		switch {
		case n.Type == LabelTitle && n.Text == "Deck Title":
			title = n
		case n.Type == LabelGroup && n.Group != nil && n.Group.Kind == GroupList:
			list = n
		}
		return true
	})
	if title == nil || list == nil {
		t.Fatalf("title or list node missing (title=%v list=%v)", title, list)
	}
	// 1270000 EMU = 100 pt; 6096000 = 480; 3048000 = 240; 1524000 = 120.
	if len(title.Prov) != 1 || title.Prov[0].Page != 1 || title.Prov[0].BBox == nil ||
		*title.Prov[0].BBox != (Rect{X0: 100, Y0: 100, X1: 580, Y1: 340}) {
		t.Errorf("title prov = %+v, want page 1 bbox 100,100..580,340", title.Prov)
	}
	if len(list.Prov) != 1 || list.Prov[0].BBox == nil ||
		*list.Prov[0].BBox != (Rect{X0: 100, Y0: 380, X1: 580, Y1: 500}) {
		t.Errorf("list prov = %+v, want bbox 100,380..580,500", list.Prov)
	}
	cl, err := ContentList(doc)
	if err != nil {
		t.Fatalf("ContentList: %v", err)
	}
	var blocks []map[string]any
	if err := json.Unmarshal(cl, &blocks); err != nil {
		t.Fatalf("content_list json: %v", err)
	}
	var titleBBox []any
	for _, b := range blocks {
		if b["text"] == "Deck Title" {
			titleBBox, _ = b["bbox"].([]any)
		}
	}
	if len(titleBBox) != 4 || titleBBox[0] != float64(100) || titleBBox[1] != float64(100) || titleBBox[2] != float64(580) || titleBBox[3] != float64(340) {
		t.Errorf("content_list title bbox = %v, want [100 100 580 340]", titleBBox)
	}
}

// TestPPTXHyperlinks: a:hlinkClick targets surface as node-level IR Links on
// the title, merged body text, list items and table cells, deduped in
// document order.
func TestPPTXHyperlinks(t *testing.T) {
	data := buildZipGeneric(t, map[string]string{
		"_rels/.rels":                     `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rP" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/></Relationships>`,
		"[Content_Types].xml":             `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"ppt/presentation.xml":            `<?xml version="1.0"?><p:presentation xmlns:p="urn:p" xmlns:r="urn:r"><p:sldIdLst><p:sldId id="256" r:id="rS1"/></p:sldIdLst></p:presentation>`,
		"ppt/_rels/presentation.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/></Relationships>`,
		"ppt/slides/slide1.xml": `<?xml version="1.0"?><p:sld xmlns:p="urn:p" xmlns:a="urn:a" xmlns:r="urn:r"><p:cSld><p:spTree>
<p:sp><p:nvSpPr><p:cNvPr name="Title"/><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:r><a:rPr><a:hlinkClick r:id="rHome"/></a:rPr><a:t>Project Home</a:t></a:r></a:p></p:txBody></p:sp>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="body"/></p:nvPr></p:nvSpPr><p:txBody>
<a:p><a:pPr><a:buChar/></a:pPr><a:r><a:rPr><a:hlinkClick r:id="rDocs"/></a:rPr><a:t>Read the docs</a:t></a:r></a:p>
<a:p><a:r><a:rPr><a:hlinkClick r:id="rHome"/></a:rPr><a:t>Visit </a:t></a:r><a:r><a:rPr><a:hlinkClick r:id="rDocs"/></a:rPr><a:t>the portal</a:t></a:r></a:p>
</p:txBody></p:sp>
<p:graphicFrame><a:graphic><a:graphicData><a:tbl>
<a:tr><a:tc><a:txBody><a:p><a:r><a:rPr><a:hlinkClick r:id="rDocs"/></a:rPr><a:t>Linked cell</a:t></a:r></a:p></a:txBody></a:tc><a:tc><a:txBody><a:p><a:r><a:t>Plain cell</a:t></a:r></a:p></a:txBody></a:tc></a:tr>
</a:tbl></a:graphicData></a:graphic></p:graphicFrame>
</p:spTree></p:cSld></p:sld>`,
		"ppt/slides/_rels/slide1.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rHome" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="https://example.com/" TargetMode="External"/><Relationship Id="rDocs" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="https://example.com/docs" TargetMode="External"/></Relationships>`,
	})
	doc := parseSourceBytes(t, "links.pptx", data)

	var title, body, item *Node
	var table *TableData
	Walk(doc, func(n *Node) bool {
		switch {
		case n.Type == LabelTitle && title == nil:
			title = n
		case n.Type == LabelListItem && item == nil:
			item = n
		case n.Type == LabelText && n.Layer == LayerBody && body == nil && strings.Contains(n.Text, "portal"):
			body = n
		case n.Type == LabelTable && table == nil:
			table = n.Table
		}
		return true
	})
	if title == nil || len(title.Links) != 1 || title.Links[0] != "https://example.com/" {
		t.Errorf("title links = %v, want [https://example.com/]", title.Links)
	}
	if item == nil || len(item.Links) != 1 || item.Links[0] != "https://example.com/docs" {
		t.Errorf("list item links = %v, want [https://example.com/docs]", item.Links)
	}
	// Joined body node: targets dedupe across the merged paragraphs.
	wantBody := []string{"https://example.com/", "https://example.com/docs"}
	if body == nil || len(body.Links) != len(wantBody) {
		t.Fatalf("body links = %v, want %v", body.Links, wantBody)
	}
	for i, w := range wantBody {
		if body.Links[i] != w {
			t.Errorf("body link %d = %q, want %q", i, body.Links[i], w)
		}
	}
	if table == nil || len(table.Cells[0][0].Links) != 1 || table.Cells[0][0].Links[0] != "https://example.com/docs" {
		t.Errorf("cell links = %v, want [https://example.com/docs]", table.Cells[0][0].Links)
	}
	if len(table.Cells[0][1].Links) != 0 {
		t.Errorf("plain cell should have no links: %v", table.Cells[0][1].Links)
	}
}
