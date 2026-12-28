package owl

// Style.Align producer and consumer tests: the shared token mapping, DOCX
// w:jc (direct + basedOn style chain), PPTX a:pPr algn (joined-paragraph
// consistency), ODF fo:text-align (parent chain), HTML inline style and
// legacy align attribute, and PDF reflow alignment rendering.

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
)

func TestAlignStyleTokens(t *testing.T) {
	cases := map[string]string{
		"both":       AlignJustify, // OOXML w:jc
		"justify":    AlignJustify, // CSS / ODF / PPTX-adjacent
		"just":       AlignJustify, // PPTX
		"ctr":        AlignCenter,  // PPTX
		"center":     AlignCenter,  // CSS / ODF / OOXML
		"left":       AlignLeft,    // shared
		"start":      AlignLeft,    // logical (LTR default)
		"end":        AlignRight,   // logical (LTR default)
		"right":      AlignRight,   // shared
		"l":          AlignLeft,    // PPTX
		"r":          AlignRight,   // PPTX
		"distribute": "",           // no IR equivalent
		"dist":       "",
		"inherit":    "",
		"":           "",
	}
	for in, want := range cases {
		if got := alignStyle(in); got != want {
			t.Errorf("alignStyle(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDOCXAlign(t *testing.T) {
	entries := map[string]string{
		"_rels/.rels":         `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"word/document.xml": `<?xml version="1.0"?><w:document xmlns:w="urn:test"><w:body>
<w:p><w:pPr><w:jc w:val="both"/></w:pPr><w:r><w:t>Direct justified paragraph.</w:t></w:r></w:p>
<w:p><w:pPr><w:pStyle w:val="Inner"/></w:pPr><w:r><w:t>Chain inherited paragraph.</w:t></w:r></w:p>
<w:p><w:pPr><w:jc w:val="center"/></w:pPr><w:r><w:t>Centered text.</w:t></w:r></w:p>
<w:p><w:r><w:t>Unaligned paragraph.</w:t></w:r></w:p>
</w:body></w:document>`,
		"word/styles.xml": `<?xml version="1.0"?><w:styles xmlns:w="urn:test"><w:style w:type="paragraph" w:styleId="Inner"><w:basedOn w:val="Outer"/></w:style><w:style w:type="paragraph" w:styleId="Outer"><w:pPr><w:jc w:val="right"/></w:pPr></w:style></w:styles>`,
	}
	doc := parseSourceBytes(t, "align.docx", buildZipGeneric(t, entries))
	var direct, chained, centered, plain *Node
	Walk(doc, func(n *Node) bool {
		switch {
		case strings.HasPrefix(n.Text, "Direct"):
			direct = n
		case strings.HasPrefix(n.Text, "Chain"):
			chained = n
		case strings.HasPrefix(n.Text, "Centered"):
			centered = n
		case strings.HasPrefix(n.Text, "Unaligned"):
			plain = n
		}
		return true
	})
	checkAlign := func(n *Node, want string) {
		t.Helper()
		if n == nil {
			t.Fatalf("node not found")
		}
		got := ""
		if n.Style != nil {
			got = n.Style.Align
		}
		if got != want {
			t.Errorf("%q align = %q, want %q", n.Text, got, want)
		}
	}
	checkAlign(direct, AlignJustify) // direct w:jc val="both"
	checkAlign(chained, AlignRight)  // inherited through Inner -> Outer
	checkAlign(centered, AlignCenter)
	checkAlign(plain, "") // no w:jc anywhere
}

func TestPPTXAlign(t *testing.T) {
	entries := map[string]string{
		"_rels/.rels":                     `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rP" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/></Relationships>`,
		"[Content_Types].xml":             `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"ppt/presentation.xml":            `<?xml version="1.0"?><p:presentation xmlns:p="urn:p" xmlns:r="urn:r"><p:sldIdLst><p:sldId id="256" r:id="rS1"/></p:sldIdLst></p:presentation>`,
		"ppt/_rels/presentation.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/></Relationships>`,
		"ppt/slides/slide1.xml": `<?xml version="1.0"?><p:sld xmlns:p="urn:p" xmlns:a="urn:a" xmlns:r="urn:r"><p:cSld><p:spTree>
<p:sp><p:nvSpPr><p:cNvPr name="Title"/><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:pPr algn="ctr"/><a:r><a:t>Centered Title</a:t></a:r></a:p></p:txBody></p:sp>
<p:sp><p:nvSpPr><p:nvPr/></p:nvSpPr><p:txBody>
<a:p><a:pPr algn="just"/><a:r><a:t>Justified line one.</a:t></a:r></a:p>
<a:p><a:pPr algn="just"/><a:r><a:t>Justified line two.</a:t></a:r></a:p>
</p:txBody></p:sp>
<p:sp><p:nvSpPr><p:nvPr/></p:nvSpPr><p:txBody>
<a:p><a:pPr algn="l"/><a:r><a:t>Left line.</a:t></a:r></a:p>
<a:p><a:pPr algn="r"/><a:r><a:t>Right line.</a:t></a:r></a:p>
</p:txBody></p:sp>
</p:spTree></p:cSld></p:sld>`,
	}
	doc := parseSourceBytes(t, "align.pptx", buildZipGeneric(t, entries))
	var title, uniform, mixed *Node
	Walk(doc, func(n *Node) bool {
		switch {
		case n.Type == LabelTitle:
			title = n
		case strings.HasPrefix(n.Text, "Justified"):
			uniform = n
		case strings.HasPrefix(n.Text, "Left line"):
			mixed = n
		}
		return true
	})
	if title == nil || title.Style == nil || title.Style.Align != AlignCenter {
		t.Errorf("title align = %+v, want center", title.Style)
	}
	if uniform == nil || uniform.Style == nil || uniform.Style.Align != AlignJustify {
		t.Errorf("uniform justified body align = %+v, want justify", uniform.Style)
	}
	if mixed != nil && mixed.Style != nil && mixed.Style.Align != "" {
		t.Errorf("mixed alignment body must not carry Align, got %q", mixed.Style.Align)
	}
}

func TestODFAlign(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:style="urn:oasis:names:tc:opendocument:xmlns:style:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:fo="urn:oasis:names:tc:opendocument:xmlns:xsl-fo-compatible:1.0">
<office:automatic-styles>
 <style:style style:name="Pj" style:family="paragraph"><style:paragraph-properties fo:text-align="justify"/></style:style>
 <style:style style:name="Pc" style:family="paragraph"><style:paragraph-properties fo:text-align="center"/></style:style>
</office:automatic-styles>
<office:body><office:text>
 <text:p text:style-name="Pj">Justified body paragraph.</text:p>
 <text:p text:style-name="Pc">Centered body paragraph.</text:p>
 <text:p>Plain paragraph.</text:p>
</office:text></office:body></office:document-content>`
	doc := parseSourceBytes(t, "align.odt", buildODFZip(t, "application/vnd.oasis.opendocument.text", content))
	var just, center, plain *Node
	Walk(doc, func(n *Node) bool {
		switch {
		case strings.HasPrefix(n.Text, "Justified"):
			just = n
		case strings.HasPrefix(n.Text, "Centered"):
			center = n
		case strings.HasPrefix(n.Text, "Plain"):
			plain = n
		}
		return true
	})
	if just == nil || just.Style == nil || just.Style.Align != AlignJustify {
		t.Errorf("ODF justified align = %+v, want justify", just.Style)
	}
	if center == nil || center.Style == nil || center.Style.Align != AlignCenter {
		t.Errorf("ODF centered align = %+v, want center", center.Style)
	}
	if plain != nil && plain.Style != nil && plain.Style.Align != "" {
		t.Errorf("ODF plain align must be empty, got %q", plain.Style.Align)
	}
}

func TestHTMLAlign(t *testing.T) {
	html := `<html><body>
<p style="text-align: justify">Justified inline style.</p>
<p style="TEXT-ALIGN:right">Right inline style.</p>
<p align="center">Legacy align attribute.</p>
<p>Plain paragraph.</p>
<h2 style="text-align:center">Centered heading</h2>
</body></html>`
	doc := parseSourceBytes(t, "align.html", []byte(html))
	var just, right, legacy, plain, heading *Node
	Walk(doc, func(n *Node) bool {
		switch {
		case strings.HasPrefix(n.Text, "Justified"):
			just = n
		case strings.HasPrefix(n.Text, "Right"):
			right = n
		case strings.HasPrefix(n.Text, "Legacy"):
			legacy = n
		case strings.HasPrefix(n.Text, "Plain"):
			plain = n
		case n.Type == LabelSectionHeader:
			heading = n
		}
		return true
	})
	if just == nil || just.Style == nil || just.Style.Align != AlignJustify {
		t.Errorf("HTML justify = %+v, want justify", just.Style)
	}
	if right == nil || right.Style == nil || right.Style.Align != AlignRight {
		t.Errorf("HTML right = %+v, want right", right.Style)
	}
	if legacy == nil || legacy.Style == nil || legacy.Style.Align != AlignCenter {
		t.Errorf("HTML legacy align attr = %+v, want center", legacy.Style)
	}
	if plain != nil && plain.Style != nil && plain.Style.Align != "" {
		t.Errorf("HTML plain align must be empty, got %q", plain.Style.Align)
	}
	if heading == nil || heading.Style == nil || heading.Style.Align != AlignCenter {
		t.Errorf("HTML centered heading = %+v, want center", heading.Style)
	}
}

// TestPDFExportAlignReflow: center/right shift the line's Td x, justify splits
// non-last lines into per-word positioned segments while the last line stays
// one segment.
func TestPDFExportAlignReflow(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Pages = []Page{{Width: 320, Height: 600}}
	add := func(text string, align string) {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, LabelText, text
		if align != "" {
			n.Style = &Style{Align: align}
		}
		doc.AddChild(doc.Root, id)
	}
	add("Left aligned body line.", "")
	add("Center aligned body line.", AlignCenter)
	add("Right aligned body line.", AlignRight)
	add("A justified paragraph long enough to wrap across several lines on the narrow page here.", AlignJustify)

	var buf bytes.Buffer
	if err := PDF(doc, &buf); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	streams := pdfTestStreams(t, buf.Bytes())
	// Placement lines look like: BT /F1 11.00 Tf <x> <y> Td <hex> Tj ET.
	re := regexp.MustCompile(`Tf ([0-9.]+) ([0-9.]+) Td <([0-9A-F]+)>`)
	placed := map[string][]string{} // hex -> x positions
	for _, m := range re.FindAllStringSubmatch(streams, -1) {
		placed[m[3]] = append(placed[m[3]], m[1])
	}
	checkX := func(text, want string) {
		t.Helper()
		hex := winAnsiHexForTest(t, text)
		xs := placed[hex]
		if len(xs) == 0 {
			t.Fatalf("%q not placed in content streams", text)
		}
		if xs[0] != want {
			t.Errorf("%q placed at x=%s, want %s", text, xs[0], want)
		}
	}
	checkX("Left aligned body line.", "56.00")
	checkX("Center aligned body line.", "99.16") // centered in 208pt content width
	checkX("Right aligned body line.", "149.67") // right edge on the margin
	// Justify: the wrapped non-last lines are split into per-word positioned
	// segments; the last line is one segment at the left margin.
	if placed[winAnsiHexForTest(t, "A")][0] != "56.00" || len(placed[winAnsiHexForTest(t, "justified")]) != 1 {
		t.Errorf("justify first line segments = %v", placed[winAnsiHexForTest(t, "justified")])
	}
	checkX("wrap", "221.81") // last word of the first justified line, stretched
}

// winAnsiHexForTest encodes ASCII text as the WinAnsi byte hex used by
// placeText (for content-stream assertions).
func winAnsiHexForTest(t *testing.T, s string) string {
	t.Helper()
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r > 0x7E {
			t.Fatalf("non-WinAnsi rune %q in test helper", r)
		}
		const hex = "0123456789ABCDEF"
		b.WriteByte(hex[r>>4])
		b.WriteByte(hex[r&0xF])
	}
	return b.String()
}
