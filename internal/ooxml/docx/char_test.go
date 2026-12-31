package docx

import "testing"

// charDoc builds a package with the given document XML and shared styles sheet
// carrying a paragraph style with rPr (Emph) and a character style chain
// (Strong -> StrongEmph).
func charDoc(t *testing.T, document string) *Document {
	t.Helper()
	p := buildDocx(t, map[string]string{
		"_rels/.rels":         relsXML,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"word/document.xml":   document,
		"word/styles.xml": `<?xml version="1.0"?><styles xmlns:w="urn:test">
<w:style w:type="paragraph" w:styleId="Normal"/>
<w:style w:type="paragraph" w:styleId="Emph"><w:basedOn w:val="Normal"/><w:rPr><w:b/><w:color w:val="0000FF"/></w:rPr></w:style>
<w:style w:type="character" w:styleId="Strong"><w:rPr><w:b/></w:rPr></w:style>
<w:style w:type="character" w:styleId="StrongEmph"><w:basedOn w:val="Strong"/><w:rPr><w:i/></w:rPr></w:style>
</styles>`,
	})
	doc, _, err := Read(nil, p)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	return doc
}

// boldRun is shorthand for a bold text run.
const boldRun = `<w:r><w:rPr><w:b/></w:rPr><w:t>Bold text</w:t></w:r>`

// TestCharUniformDirect: direct run formatting lifts when every text-bearing
// run agrees, and drops on any disagreement (explicit val="0" counts as a
// declaration).
func TestCharUniformDirect(t *testing.T) {
	doc := charDoc(t, `<?xml version="1.0"?><doc xmlns:w="urn:test"><w:body>
<w:p><w:r><w:rPr><w:b/><w:i/><w:sz w:val="28"/><w:color w:val="FF0000"/><w:u w:val="single"/><w:strike/><w:rFonts w:ascii="Arial"/></w:rPr><w:t>Full styling</w:t></w:r></w:p>
<w:p>`+boldRun+`<w:r><w:t>plain</w:t></w:r></w:p>
<w:p>`+boldRun+`<w:r><w:rPr><w:b/></w:rPr><w:t>also bold</w:t></w:r></w:p>
<w:p><w:r><w:rPr><w:b w:val="0"/></w:rPr><w:t>explicit off</w:t></w:r><w:r><w:t>plain</w:t></w:r></w:p>
<w:p><w:r><w:rPr><w:highlight w:val="yellow"/></w:rPr><w:t>marked</w:t></w:r></w:p>
<w:p><w:r><w:rPr><w:shd w:val="clear" w:fill="00FF00"/></w:rPr><w:t>shaded</w:t></w:r></w:p>
<w:p><w:r><w:rPr><w:vertAlign w:val="superscript"/></w:rPr><w:t>pow</w:t></w:r></w:p>
<w:p><w:r><w:tab/><w:t>tab only participates via its text</w:t></w:r></w:p>
</w:body></doc>`)

	var ps [8]*Para
	{
		i := 0
		for _, b := range doc.Blocks {
			if b.Para != nil && i < len(ps) {
				ps[i] = b.Para
				i++
			}
		}
	}

	// Single fully-styled run: everything lifts.
	c := ps[0].Char
	if c == nil || c.FontName != "Arial" || c.FontSize != 14 || c.Color != "FF0000" ||
		c.Underline != "single" || c.Bold == nil || !*c.Bold || c.Italic == nil || !*c.Italic ||
		c.Strike == nil || !*c.Strike {
		t.Errorf("full-styling para char = %+v", c)
	}
	// Bold run + plain run: mixed, dropped.
	if ps[1].Char != nil {
		t.Errorf("mixed bold/plain should drop: %+v", ps[1].Char)
	}
	// Both runs bold: lifts.
	if ps[2].Char == nil || ps[2].Char.Bold == nil || !*ps[2].Char.Bold {
		t.Errorf("all-bold para should lift: %+v", ps[2].Char)
	}
	// Explicit b val="0" vs undeclared: strict mismatch, dropped.
	if ps[3].Char != nil {
		t.Errorf("declared-off vs undeclared should drop: %+v", ps[3].Char)
	}
	// Named highlight color maps to the spec hex.
	if ps[4].Char == nil || ps[4].Char.Highlight != "FFFF00" {
		t.Errorf("highlight para char = %+v", ps[4].Char)
	}
	// Clear-pattern shd fill maps to hex.
	if ps[5].Char == nil || ps[5].Char.Highlight != "00FF00" {
		t.Errorf("shading para char = %+v", ps[5].Char)
	}
	// vertAlign passes through raw; unknown u vals drop at the projector.
	if ps[6].Char == nil || ps[6].Char.VertAlign != "superscript" {
		t.Errorf("vertAlign para char = %+v", ps[6].Char)
	}
	// Runs with no text (tab-only) do not join the comparison.
	if ps[7].Char != nil {
		t.Errorf("tab-only run should not affect uniformity: %+v", ps[7].Char)
	}
}

// TestCharStyleChain: paragraph style rPr applies to every run of the style;
// w:rStyle resolves over the character-style basedOn chain; direct rPr wins.
func TestCharStyleChain(t *testing.T) {
	doc := charDoc(t, `<?xml version="1.0"?><doc xmlns:w="urn:test"><w:body>
<w:p><w:pPr><w:pStyle w:val="Emph"/></w:pPr><w:r><w:t>chain styled</w:t></w:r></w:p>
<w:p><w:r><w:rPr><w:rStyle w:val="StrongEmph"/></w:rPr><w:t>char style</w:t></w:r></w:p>
<w:p><w:pPr><w:pStyle w:val="Emph"/></w:pPr><w:r><w:rPr><w:color w:val="00FF00"/></w:rPr><w:t>direct override</w:t></w:r></w:p>
</w:body></doc>`)

	var ps [3]*Para
	{
		i := 0
		for _, b := range doc.Blocks {
			if b.Para != nil && i < len(ps) {
				ps[i] = b.Para
				i++
			}
		}
	}

	// Emph paragraph style: bold + blue on the only run.
	c := ps[0].Char
	if c == nil || c.Bold == nil || !*c.Bold || c.Color != "0000FF" {
		t.Errorf("paragraph-style chain char = %+v", c)
	}
	// Character style chain StrongEmph -> Strong: bold + italic.
	c = ps[1].Char
	if c == nil || c.Bold == nil || !*c.Bold || c.Italic == nil || !*c.Italic {
		t.Errorf("character-style chain char = %+v", c)
	}
	// Direct rPr color overrides the chain color; chain bold survives.
	c = ps[2].Char
	if c == nil || c.Bold == nil || !*c.Bold || c.Color != "00FF00" {
		t.Errorf("direct override char = %+v", c)
	}
}

// TestCharCellUniform: a cell keeps the character formatting common to all its
// paragraphs; any disagreement (including declared-vs-undeclared) clears it.
func TestCharCellUniform(t *testing.T) {
	doc := charDoc(t, `<?xml version="1.0"?><doc xmlns:w="urn:test"><w:body>
<w:tbl><w:tr>
<w:tc><w:p>`+boldRun+`</w:p><w:p>`+boldRun+`</w:p></w:tc>
<w:tc><w:p>`+boldRun+`</w:p><w:p><w:r><w:t>plain</w:t></w:r></w:p></w:tc>
<w:tc><w:p><w:r><w:rPr><w:i/></w:rPr><w:t>a</w:t></w:r></w:p><w:p><w:r><w:rPr><w:b/></w:rPr><w:t>b</w:t></w:r></w:p></w:tc>
</w:tr></w:tbl>
</w:body></doc>`)

	var tbl *Table
	for _, b := range doc.Blocks {
		if b.Table != nil {
			tbl = b.Table
		}
	}
	if tbl == nil || len(tbl.Rows) != 1 || len(tbl.Rows[0].Cells) != 3 {
		t.Fatalf("table shape mismatch: %+v", tbl)
	}
	cells := tbl.Rows[0].Cells
	if cells[0].Char == nil || cells[0].Char.Bold == nil || !*cells[0].Char.Bold {
		t.Errorf("all-bold cell should keep bold: %+v", cells[0].Char)
	}
	if cells[1].Char != nil {
		t.Errorf("bold + undeclared cell should clear: %+v", cells[1].Char)
	}
	if cells[2].Char != nil {
		t.Errorf("italic + bold cell should clear: %+v", cells[2].Char)
	}
}
