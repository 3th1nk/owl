package owl

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

// buildTestDocx builds a DOCX byte stream for end-to-end tests.
func buildTestDocx(t *testing.T) []byte {
	t.Helper()
	entries := map[string]string{
		"_rels/.rels":         `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"word/document.xml": `<?xml version="1.0"?><w:document xmlns:w="urn:test"><w:body>
<w:p><w:pPr><w:pStyle w:val="H1"/></w:pPr><w:r><w:t>User Manual</w:t></w:r></w:p>
<w:p><w:r><w:t>This manual describes installation and usage.</w:t></w:r></w:p>
<w:p><w:pPr><w:pStyle w:val="H2"/></w:pPr><w:r><w:t>Installation Steps</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>Download the installer</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>Run the installer</w:t></w:r></w:p>
<w:tbl><w:tr><w:tc><w:p><w:r><w:t>Key</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>Value</w:t></w:r></w:p></w:tc></w:tr><w:tr><w:tc><w:p><w:r><w:t>os</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>linux</w:t></w:r></w:p></w:tc></w:tr></w:tbl>
<w:sectPr><w:footerReference w:type="default" r:id="rF1"/></w:sectPr>
</w:body></w:document>`,
		"word/_rels/document.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rF1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/footer" Target="footer1.xml"/></Relationships>`,
		"word/styles.xml":              `<?xml version="1.0"?><w:styles xmlns:w="urn:test"><w:style w:type="paragraph" w:styleId="H1"><w:name w:val="heading 1"/></w:style><w:style w:type="paragraph" w:styleId="H2"><w:name w:val="heading 2"/></w:style></w:styles>`,
		"word/footer1.xml":             `<?xml version="1.0"?><w:ftr xmlns:w="urn:test"><w:p><w:r><w:t>Page 1</w:t></w:r></w:p></w:ftr>`,
	}
	return buildZipGeneric(t, entries)
}

// buildZipGeneric builds a generic zip (shared by docx/pptx tests).
func buildZipGeneric(t *testing.T, entries map[string]string) []byte {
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
	return buf.Bytes()
}

func TestParseDOCXProjection(t *testing.T) {
	doc := parseSourceBytes(t, "manual.docx", buildTestDocx(t))
	if doc.Format != FormatDOCX {
		t.Fatalf("format = %q, want docx", doc.Format)
	}

	// Heading levels: H1 -> title, H2 -> section_header.
	var title, section, footer *Node
	listItems, tableFound := 0, false
	Walk(doc, func(n *Node) bool {
		switch n.Type {
		case LabelTitle:
			if title == nil {
				title = n
			}
		case LabelSectionHeader:
			if section == nil {
				section = n
			}
		case LabelListItem:
			listItems++
		case LabelTable:
			tableFound = true
		case LabelText:
			if n.Layer == LayerFurniture {
				footer = n
			}
		}
		return true
	})
	if title == nil || title.Text != "User Manual" || title.Level != 1 {
		t.Errorf("title node = %+v", title)
	}
	if section == nil || section.Text != "Installation Steps" || section.Level != 2 {
		t.Errorf("section header node = %+v", section)
	}
	if listItems != 2 {
		t.Errorf("list item count = %d, want 2", listItems)
	}
	if !tableFound {
		t.Error("table missing")
	}
	if footer == nil || footer.Text != "Page 1" {
		t.Errorf("footer furniture node = %+v", footer)
	}
	_ = doc

	// Export: furniture layer does not enter the Markdown projection.
	md := Markdown(doc)
	if !strings.Contains(md, "# User Manual") || !strings.Contains(md, "## Installation Steps") {
		t.Errorf("Markdown missing headings:\n%s", md)
	}
	if strings.Contains(md, "Page 1") {
		t.Error("footer should not enter Markdown output")
	}
}

func TestDOCXJSONRoundTrip(t *testing.T) {
	doc := parseSourceBytes(t, "manual.docx", buildTestDocx(t))
	data, err := MarshalJSON(doc)
	if err != nil {
		t.Fatalf("MarshalJSON: %v", err)
	}
	got, err := UnmarshalJSON(data)
	if err != nil {
		t.Fatalf("UnmarshalJSON: %v", err)
	}
	if len(got.Nodes) != len(doc.Nodes) {
		t.Errorf("round-trip node count = %d, want %d", len(got.Nodes), len(doc.Nodes))
	}
}

// TestDOCXNumbering end-to-end numbering restoration: multilevel template labels,
// numbered headings merged into text, Markdown ordered export uses real labels
// instead of synthetic counts.
func TestDOCXNumbering(t *testing.T) {
	data := buildZipGeneric(t, map[string]string{
		"_rels/.rels":         `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"word/document.xml": `<?xml version="1.0"?><w:document xmlns:w="urn:test"><w:body>
<w:p><w:pPr><w:pStyle w:val="H1"/><w:numPr><w:numId w:val="2"/></w:numPr></w:pPr><w:r><w:t>General</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>Download</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:ilvl w:val="1"/><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>Checksum</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:ilvl w:val="1"/><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>Signature</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>Install</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:numId w:val="3"/></w:numPr></w:pPr><w:r><w:t>Key points</w:t></w:r></w:p>
</w:body></w:document>`,
		"word/_rels/document.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rN" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/numbering" Target="numbering.xml"/></Relationships>`,
		"word/numbering.xml": `<?xml version="1.0"?><w:numbering xmlns:w="urn:test">
<w:abstractNum w:abstractNumId="0">
<w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1."/></w:lvl>
<w:lvl w:ilvl="1"><w:start w:val="1"/><w:numFmt w:val="lowerLetter"/><w:lvlText w:val="%2)"/></w:lvl>
</w:abstractNum>
<w:abstractNum w:abstractNumId="1">
<w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1."/></w:lvl>
<w:lvl w:ilvl="1"><w:start w:val="1"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1.%2."/></w:lvl>
</w:abstractNum>
<w:abstractNum w:abstractNumId="2">
<w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="bullet"/></w:lvl>
</w:abstractNum>
<w:num w:numId="1"><w:abstractNumId w:val="0"/></w:num>
<w:num w:numId="2"><w:abstractNumId w:val="1"/></w:num>
<w:num w:numId="3"><w:abstractNumId w:val="2"/></w:num>
</w:numbering>`,
		"word/styles.xml": `<?xml version="1.0"?><w:styles xmlns:w="urn:test"><w:style w:type="paragraph" w:styleId="H1"><w:name w:val="heading 1"/></w:style></w:styles>`,
	})
	doc := parseSourceBytes(t, "numbering.docx", data)
	out := Text(doc)
	for _, want := range []string{
		"1. General", // numbered heading merged into text
		"1. Download",
		"a) Checksum", // counts from start after deeper level resets
		"b) Signature",
		"2. Install",
		"Key points", // bullet: no label
	} {
		if !strings.Contains(out, want) {
			t.Errorf("plain text missing %q:\n%s", want, out)
		}
	}
	md := Markdown(doc)
	for _, want := range []string{"# 1. General", "\n1. Download\n", "\n    a) Checksum\n", "\n    b) Signature\n", "\n2. Install\n", "\n- Key points\n"} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown missing %q:\n%s", want, md)
		}
	}
}

// TestDOCXRevisionsEndToEnd accepted-revision view: deleted/moved text, line
// breaks, images, links, text boxes and deleted table rows do not enter the
// final output; insertions/moves are kept.
func TestDOCXRevisionsEndToEnd(t *testing.T) {
	data := buildZipGeneric(t, map[string]string{
		"_rels/.rels":                  `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"[Content_Types].xml":          `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"word/_rels/document.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rImg" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/del.png"/></Relationships>`,
		"word/media/del.png":           "\x89PNG",
		"word/document.xml": `<?xml version="1.0"?><w:document xmlns:w="urn:test" xmlns:r="urn:r"><w:body>
	<w:p><w:r><w:t>Intro</w:t></w:r><w:del><w:r><w:delText>OldWord</w:delText><w:br/><w:drawing><a:blip r:embed="rImg"/></w:drawing></w:r></w:del><w:ins><w:r><w:t>NewWord</w:t></w:r></w:ins></w:p>
	<w:p><w:moveFrom><w:r><w:t>MovedSource</w:t></w:r><w:r><w:drawing><wps:txbx><w:txbxContent><w:p><w:r><w:t>MovedBox</w:t></w:r></w:p></w:txbxContent></wps:txbx></w:drawing></w:r></w:moveFrom><w:moveTo><w:r><w:t>TargetSpot</w:t></w:r></w:moveTo></w:p>
	<w:tbl>
	<w:tr><w:trPr><w:del/></w:trPr><w:tc><w:p><w:r><w:t>DeletedRow</w:t></w:r></w:p></w:tc></w:tr>
	<w:ins><w:tr><w:tc><w:p><w:r><w:t>InsertedRow</w:t></w:r></w:p></w:tc></w:tr></w:ins>
	</w:tbl>
	</w:body></w:document>`,
	})
	doc := parseSourceBytes(t, "revisions.docx", data)
	out := Text(doc)
	for _, want := range []string{"IntroNewWord", "TargetSpot", "InsertedRow"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing expected text %q:\n%s", want, out)
		}
	}
	for _, bad := range []string{"OldWord", "MovedSource", "MovedBox", "DeletedRow"} {
		if strings.Contains(out, bad) {
			t.Errorf("deleted/moved content leaked %q:\n%s", bad, out)
		}
	}
	if len(doc.Media) != 0 {
		t.Errorf("image inside w:del should not be collected: Media=%d", len(doc.Media))
	}
}

// TestDOCXTableGridBeforeAndVMerge table logical column alignment: with leading
// gridSpan and row-leading gridBefore, vMerge still computes RowSpan accurately
// on logical columns and clears continuation cells.
func TestDOCXTableGridBeforeAndVMerge(t *testing.T) {
	data := buildZipGeneric(t, map[string]string{
		"_rels/.rels":         `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"word/document.xml": `<?xml version="1.0"?><w:document xmlns:w="urn:test"><w:body>
	<w:tbl>
	<w:tr>
	  <w:tc><w:tcPr><w:gridSpan w:val="2"/></w:tcPr><w:p><w:r><w:t>MergedHead</w:t></w:r></w:p></w:tc>
	  <w:tc><w:tcPr><w:vMerge w:val="restart"/></w:tcPr><w:p><w:r><w:t>RightVert</w:t></w:r></w:p></w:tc>
	</w:tr>
	<w:tr>
	  <w:trPr><w:gridBefore w:val="1"/></w:trPr>
	  <w:tc><w:p><w:r><w:t>MidLow</w:t></w:r></w:p></w:tc>
	  <w:tc><w:tcPr><w:vMerge/></w:tcPr><w:p><w:r><w:t>Noise1</w:t></w:r></w:p></w:tc>
	</w:tr>
	<w:tr>
	  <w:tc><w:p><w:r><w:t>LeftLow</w:t></w:r></w:p></w:tc>
	  <w:tc><w:p><w:r><w:t>MidBottom</w:t></w:r></w:p></w:tc>
	  <w:tc><w:tcPr><w:vMerge w:val="continue"/></w:tcPr><w:p><w:r><w:t>Noise2</w:t></w:r></w:p></w:tc>
	</w:tr>
	</w:tbl>
	</w:body></w:document>`,
	})
	doc := parseSourceBytes(t, "merged.docx", data)
	var td *TableData
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			td = n.Table
			return false
		}
		return true
	})
	if td == nil || len(td.Cells) != 3 {
		t.Fatalf("table = %+v", td)
	}
	// Row 0: merged header cell (ColSpan=2), right vertical cell (RowSpan=3).
	if td.Cells[0][0].ColSpan != 2 || td.Cells[0][1].Text != "RightVert" || td.Cells[0][1].RowSpan != 3 {
		t.Errorf("row 0 cells/spans = %+v", td.Cells[0])
	}
	// Row 1: leading gap + middle-lower cell + cleared continuation cell.
	if len(td.Cells[1]) != 3 || td.Cells[1][0].Text != "" || td.Cells[1][1].Text != "MidLow" || td.Cells[1][2].Text != "" {
		t.Errorf("row 1 cells (gridBefore and continuation) = %+v", td.Cells[1])
	}
	// Row 2: lower-left cell + middle-bottom cell + cleared continuation cell.
	if len(td.Cells[2]) != 3 || td.Cells[2][0].Text != "LeftLow" || td.Cells[2][1].Text != "MidBottom" || td.Cells[2][2].Text != "" {
		t.Errorf("row 2 cells = %+v", td.Cells[2])
	}
}

// TestDOCXOMMLFormulas end-to-end DOCX OMML formula checks: block formulas
// project as LabelFormula (Markdown $$...$$), inline formulas embed as $...$ in
// text, cell formulas convert correctly, formulas in deleted revisions are skipped.
func TestDOCXOMMLFormulas(t *testing.T) {
	data := buildZipGeneric(t, map[string]string{
		"_rels/.rels":         `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"word/document.xml": `<?xml version="1.0"?><w:document xmlns:w="urn:test" xmlns:m="urn:m"><w:body>
<w:p><w:r><w:t>Inline energy formula </w:t></w:r><m:oMath><m:r><m:t>E=m</m:t></m:r><m:sSup><m:e><m:r><m:t>c</m:t></m:r></m:e><m:sup><m:r><m:t>2</m:t></m:r></m:sup></m:sSup></m:oMath><w:r><w:t> holds.</w:t></w:r></w:p>
<w:p><m:oMathPara><m:oMath><m:f><m:num><m:r><m:t>a+b</m:t></m:r></m:num><m:den><m:r><m:t>2</m:t></m:r></m:den></m:f></m:oMath></m:oMathPara></w:p>
<w:p><w:del><m:oMath><m:r><m:t>del=1</m:t></m:r></m:oMath></w:del></w:p>
<w:tbl><w:tr><w:tc><w:p><m:oMath><m:rad><m:e><m:r><m:t>x</m:t></m:r></m:e></m:rad></m:oMath></w:p></w:tc></w:tr></w:tbl>
</w:body></w:document>`,
	})
	doc := parseSourceBytes(t, "formula.docx", data)
	var formula *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelFormula {
			formula = n
		}
		return true
	})
	if formula == nil || formula.Text != `\frac{a+b}{2}` {
		t.Fatalf("block formula node = %+v", formula)
	}
	md := Markdown(doc)
	for _, want := range []string{`Inline energy formula $E=mc^{2}$ holds.`, `$$\frac{a+b}{2}$$`, `<td>$\sqrt{x}$</td>`} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown missing %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "del=1") {
		t.Errorf("formula inside w:del should not be emitted:\n%s", md)
	}
}

// TestDOCXCharStyleProjection: uniform run formatting lifts into node-level IR
// Style (typography fields mapped from the raw OOXML vocabulary), headings and
// list items included; mixed runs stay unstyled; table cells carry the common
// formatting of their paragraphs.
func TestDOCXCharStyleProjection(t *testing.T) {
	data := buildZipGeneric(t, map[string]string{
		"_rels/.rels":         `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"word/document.xml": `<?xml version="1.0"?><w:document xmlns:w="urn:test"><w:body>
<w:p><w:pPr><w:pStyle w:val="H1"/></w:pPr><w:r><w:t>Styled Manual</w:t></w:r></w:p>
<w:p><w:pPr><w:jc w:val="center"/></w:pPr><w:r><w:rPr><w:b/><w:i/><w:sz w:val="28"/><w:color w:val="FF0000"/><w:u w:val="single"/><w:rFonts w:ascii="Arial"/></w:rPr><w:t>Centered emphasis</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:rPr><w:b/></w:rPr><w:t>Bold step</w:t></w:r></w:p>
<w:p><w:r><w:t>plain </w:t></w:r><w:r><w:rPr><w:b/></w:rPr><w:t>mixed</w:t></w:r></w:p>
<w:p><w:r><w:rPr><w:u w:val="dottedHeavy"/><w:vertAlign w:val="superscript"/><w:highlight w:val="yellow"/></w:rPr><w:t>exotic</w:t></w:r></w:p>
<w:tbl><w:tr><w:tc><w:p><w:r><w:rPr><w:b/></w:rPr><w:t>Key</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>Value</w:t></w:r></w:p></w:tc></w:tr><w:tr><w:tc><w:p><w:r><w:t>os</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>linux</w:t></w:r></w:p></w:tc></w:tr></w:tbl>
</w:body></w:document>`,
		"word/styles.xml": `<?xml version="1.0"?><w:styles xmlns:w="urn:test"><w:style w:type="paragraph" w:styleId="H1"><w:name w:val="heading 1"/><w:rPr><w:b/><w:sz w:val="32"/></w:rPr></w:style></w:styles>`,
	})
	doc := parseSourceBytes(t, "styled.docx", data)

	var title, styled, mixed, exotic, item *Node
	var table *TableData
	Walk(doc, func(n *Node) bool {
		switch {
		case n.Type == LabelTitle && title == nil:
			title = n
		case n.Type == LabelText && n.Layer == LayerBody:
			switch {
			case strings.HasPrefix(n.Text, "Centered"):
				styled = n
			case strings.Contains(n.Text, "mixed"):
				mixed = n
			case strings.HasPrefix(n.Text, "exotic"):
				exotic = n
			}
		case n.Type == LabelListItem && item == nil:
			item = n
		case n.Type == LabelTable && table == nil:
			table = n.Table
		}
		return true
	})

	// Heading lifts its style-chain rPr (bold, 16pt).
	if title == nil || title.Style == nil || !title.Style.Bold || title.Style.FontSize != 16 {
		t.Errorf("title style = %+v, want bold 16pt", title.Style)
	}
	// Direct formatting + alignment combine into one style.
	st := styled.Style
	if st == nil || !st.Bold || !st.Italic || st.FontSize != 14 || st.FontName != "Arial" ||
		st.Color != "#FF0000" || st.Underline != "single" || st.Align != "center" {
		t.Errorf("styled text = %+v, want bold italic 14pt Arial #FF0000 single center", st)
	}
	// List item lifts its uniform run formatting.
	if item == nil || item.Style == nil || !item.Style.Bold {
		t.Errorf("list item style = %+v, want bold", item.Style)
	}
	// Mixed runs: no style.
	if mixed == nil || mixed.Style != nil {
		t.Errorf("mixed paragraph style = %+v, want nil", mixed.Style)
	}
	// Unknown underline vocabulary drops; superscript and named highlight map.
	st = exotic.Style
	if st == nil || st.VertAlign != "superscript" || st.Highlight != "#FFFF00" || st.Underline != "" {
		t.Errorf("exotic style = %+v, want superscript + #FFFF00 highlight, no underline", st)
	}
	// Cell: bold header cell keeps bold; plain cell stays unstyled.
	if got := table.Cells[0][0].Style; got == nil || !got.Bold {
		t.Errorf("header cell style = %+v, want bold", got)
	}
	if got := table.Cells[0][1].Style; got != nil {
		t.Errorf("plain cell style = %+v, want nil", got)
	}
}

// TestDOCXCellLinks: hyperlinks inside table cells surface as Cell.Links
// (reader collects them from the cell's paragraphs; the projector must carry
// them into the IR grid).
func TestDOCXCellLinks(t *testing.T) {
	data := buildZipGeneric(t, map[string]string{
		"_rels/.rels":         `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"word/document.xml": `<?xml version="1.0"?><w:document xmlns:w="urn:test" xmlns:r="urn:r"><w:body>
<w:tbl><w:tr>
<w:tc><w:p><w:hyperlink r:id="rHelp"><w:r><w:t>Help center</w:t></w:r></w:hyperlink></w:p></w:tc>
<w:tc><w:p><w:r><w:t>Plain cell</w:t></w:r></w:p></w:tc>
</w:tr></w:tbl>
</w:body></w:document>`,
		"word/_rels/document.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rHelp" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="https://example.com/help" TargetMode="External"/></Relationships>`,
	})
	doc := parseSourceBytes(t, "cell-links.docx", data)
	var table *TableData
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			table = n.Table
			return false
		}
		return true
	})
	if table == nil {
		t.Fatal("table missing")
	}
	if len(table.Cells[0][0].Links) != 1 || table.Cells[0][0].Links[0] != "https://example.com/help" {
		t.Errorf("linked cell = %+v, want one help-center link", table.Cells[0][0])
	}
	if len(table.Cells[0][1].Links) != 0 {
		t.Errorf("plain cell should have no links: %+v", table.Cells[0][1].Links)
	}
}
