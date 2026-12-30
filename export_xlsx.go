package owl

// XLSX export: document tables -> SpreadsheetML (OOXML) package, one sheet per
// table (data layer, the same scope as the CSV/TSV projection: cell text kept
// verbatim as inline strings, span merges emitted as mergeCells, nested tables
// not serialized). Multi-line cells get a wrapText style; no other styling is
// emitted. Cell.Media images (ruled PDF tables) are embedded as oneCellAnchor
// drawings anchored to the holder cell at natural pixel size. Output is
// byte-deterministic (fixed timestamp, stable rId allocation). Verified by
// round-trip: owl's own XLSX reader parses the exported output.

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	"io"
	"os"
	"strconv"
	"strings"
)

const xlsxEmuPerPixel = 9525 // OOXML DrawingML EMU per pixel (96 dpi)

// XLSX projects the document's tables to an XLSX package written to w. Media
// is read via WithMediaSource (defaulting to disk paths); images that fail to
// read are skipped.
func XLSX(doc *Document, w io.Writer, opts ...Option) error {
	if doc == nil {
		return ErrEmptySource
	}
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	readMedia := func(ref string) ([]byte, error) {
		if o.mediaSource != nil {
			return o.mediaSource(ref)
		}
		return os.ReadFile(ref)
	}

	tables := Tables(doc)
	if len(tables) == 0 {
		return fmt.Errorf("owl: document has no tables to export")
	}

	// Collect cell-referenced media: read once per media index (failed reads
	// drop the image from the anchor list).
	type xlsxImage struct {
		data          []byte
		ext           string
		width, height int
	}
	images := map[int]*xlsxImage{}
	imageOf := func(mi int) *xlsxImage {
		if img, ok := images[mi]; ok {
			return img
		}
		if mi < 0 || mi >= len(doc.Media) {
			return nil
		}
		m := doc.Media[mi]
		data, err := readMedia(m.Ref)
		if err != nil || len(data) == 0 {
			return nil
		}
		mime := m.MIMEType
		if mime == "" {
			mime = mimeByExt(m.Ref)
		}
		img := &xlsxImage{data: data, ext: docxExt(mime), width: 200, height: 150}
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil && cfg.Width > 0 && cfg.Height > 0 {
			img.width, img.height = cfg.Width, cfg.Height
		}
		images[mi] = img
		return img
	}

	// Build worksheets: sheetData rows (inline strings, span occupancy like the
	// DOCX table emitter), mergeCells, and per-sheet image anchors.
	hasWrap := false
	type anchor struct{ col, row, mi int }
	type sheet struct {
		rows    []string
		merges  []string
		anchors []anchor
	}
	sheets := make([]sheet, len(tables))
	for si, td := range tables {
		s := &sheets[si]
		cols := td.Cols
		if cols <= 0 {
			for _, row := range td.Cells {
				if len(row) > cols {
					cols = len(row)
				}
			}
		}
		if cols <= 0 {
			continue
		}
		occupied := map[[2]int]bool{}
		for r, row := range td.Cells {
			var b strings.Builder
			b.WriteString(`<row r="` + strconv.Itoa(r+1) + `">`)
			for ci := 0; ci < cols && ci < len(row); ci++ {
				if occupied[[2]int{r, ci}] {
					continue // covered by a merge: no cell entry inside the region
				}
				cell := row[ci]
				rs, cs := cell.RowSpan, cell.ColSpan
				if rs < 1 {
					rs = 1
				}
				if cs < 1 {
					cs = 1
				}
				for i := 0; i < rs; i++ {
					for j := 0; j < cs; j++ {
						if i+j > 0 {
							occupied[[2]int{r + i, ci + j}] = true
						}
					}
				}
				if rs > 1 || cs > 1 {
					s.merges = append(s.merges, xlsxColRef(ci)+strconv.Itoa(r+1)+":"+xlsxColRef(ci+cs-1)+strconv.Itoa(r+rs))
				}
				style := ""
				if strings.Contains(cell.Text, "\n") {
					style = ` s="1"`
					hasWrap = true
				}
				var media []int
				for _, mi := range cell.Media {
					if imageOf(mi) != nil {
						media = append(media, mi)
					}
				}
				if cell.Text == "" && len(media) == 0 {
					continue // empty cell: no entry
				}
				b.WriteString(`<c r="` + xlsxColRef(ci) + strconv.Itoa(r+1) + `" t="inlineStr"` + style + `>`)
				if cell.Text != "" {
					b.WriteString(`<is><t xml:space="preserve">` + escapeHTML(cell.Text) + `</t></is>`)
				}
				b.WriteString(`</c>`)
				for _, mi := range media {
					s.anchors = append(s.anchors, anchor{col: ci, row: r, mi: mi})
				}
			}
			b.WriteString(`</row>`)
			s.rows = append(s.rows, b.String())
		}
	}

	// Package assembly. Sheet rIds come first (rId1..rIdN), styles last.
	zw := zip.NewWriter(w)
	writeFile := func(name, data string) error { return zipWrite(zw, name, data) }

	var b strings.Builder
	b.WriteString(xmlDecl)
	b.WriteString(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` + "\n")
	b.WriteString(`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` + "\n")
	b.WriteString(`<Default Extension="xml" ContentType="application/xml"/>` + "\n")
	mediaExts := map[string]bool{}
	for _, img := range images {
		mediaExts[img.ext] = true
	}
	for _, ext := range []string{"png", "jpeg", "jpg", "gif", "bmp", "webp", "bin"} {
		if mediaExts[ext] {
			mime := "image/" + ext
			if ext == "jpg" {
				mime = "image/jpeg"
			}
			if ext == "bin" {
				mime = "application/octet-stream"
			}
			fmt.Fprintf(&b, `<Default Extension="%s" ContentType="%s"/>`+"\n", ext, mime)
		}
	}
	b.WriteString(`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` + "\n")
	b.WriteString(`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>` + "\n")
	drawn := 0
	for si := range sheets {
		fmt.Fprintf(&b, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`+"\n", si+1)
		if len(sheets[si].anchors) > 0 {
			drawn++
			fmt.Fprintf(&b, `<Override PartName="/xl/drawings/drawing%d.xml" ContentType="application/vnd.openxmlformats-officedocument.drawing+xml"/>`+"\n", drawn)
		}
	}
	b.WriteString(`</Types>` + "\n")
	if err := writeFile("[Content_Types].xml", b.String()); err != nil {
		return err
	}

	if err := writeFile("_rels/.rels", xmlDecl+
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`+"\n"+
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>`+"\n"+
		`</Relationships>`+"\n"); err != nil {
		return err
	}

	b.Reset()
	b.WriteString(xmlDecl)
	b.WriteString(`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` + "\n<sheets>\n")
	for si := range sheets {
		fmt.Fprintf(&b, `<sheet name="Sheet%d" sheetId="%d" r:id="rId%d"/>`+"\n", si+1, si+1, si+1)
	}
	b.WriteString("</sheets>\n</workbook>\n")
	if err := writeFile("xl/workbook.xml", b.String()); err != nil {
		return err
	}

	b.Reset()
	b.WriteString(xmlDecl)
	b.WriteString(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + "\n")
	for si := range sheets {
		fmt.Fprintf(&b, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet%d.xml"/>`+"\n", si+1, si+1)
	}
	fmt.Fprintf(&b, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>`+"\n", len(sheets)+1)
	b.WriteString(`</Relationships>` + "\n")
	if err := writeFile("xl/_rels/workbook.xml.rels", b.String()); err != nil {
		return err
	}
	if err := writeFile("xl/styles.xml", xlsxStyles(hasWrap)); err != nil {
		return err
	}

	// Worksheets + drawings + media in stable order.
	seq := 0 // drawing sequence across sheets
	for si := range sheets {
		s := &sheets[si]
		b.Reset()
		b.WriteString(xmlDecl)
		b.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` + "\n")
		b.WriteString("<sheetData>\n")
		for _, row := range s.rows {
			b.WriteString(row + "\n")
		}
		b.WriteString("</sheetData>\n")
		if len(s.merges) > 0 {
			fmt.Fprintf(&b, `<mergeCells count="%d">`+"\n", len(s.merges))
			for _, ref := range s.merges {
				b.WriteString(`<mergeCell ref="` + ref + `"/>` + "\n")
			}
			b.WriteString("</mergeCells>\n")
		}
		if len(s.anchors) > 0 {
			seq++
			fmt.Fprintf(&b, `<drawing r:id="rId%d"/>`+"\n", seq)
		}
		b.WriteString("</worksheet>\n")
		if err := writeFile("xl/worksheets/sheet"+strconv.Itoa(si+1)+".xml", b.String()); err != nil {
			return err
		}
		if len(s.anchors) == 0 {
			continue
		}
		// Sheet -> drawing relationship (rId numbering continues the workbook-wide
		// sequence so sheet XML can reference it without per-sheet rel collision).
		if err := writeFile("xl/worksheets/_rels/sheet"+strconv.Itoa(si+1)+".xml.rels", xmlDecl+
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`+"\n"+
			fmt.Sprintf(`<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/drawing" Target="../drawings/drawing%d.xml"/>`, seq, seq)+"\n"+
			`</Relationships>`+"\n"); err != nil {
			return err
		}
		// Drawing: one oneCellAnchor per image occurrence; rels dedupe media per sheet.
		rid := map[int]int{} // media index -> 1-based rel number within this drawing
		var rels strings.Builder
		b.Reset()
		b.WriteString(xmlDecl)
		b.WriteString(`<xdr:wsDr xmlns:xdr="http://schemas.openxmlformats.org/drawingml/2006/spreadsheetDrawing" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` + "\n")
		picID := 0
		for _, an := range s.anchors {
			img := images[an.mi]
			rel := rid[an.mi]
			if rel == 0 {
				rel = len(rid) + 1
				rid[an.mi] = rel
				fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="../media/image%d.%s"/>`+"\n",
					rel, an.mi+1, img.ext)
			}
			picID++
			cx, cy := img.width*xlsxEmuPerPixel, img.height*xlsxEmuPerPixel
			fmt.Fprintf(&b, `<xdr:oneCellAnchor><xdr:from><xdr:col>%d</xdr:col><xdr:colOff>0</xdr:colOff><xdr:row>%d</xdr:row><xdr:rowOff>0</xdr:rowOff></xdr:from>`+
				`<xdr:ext cx="%d" cy="%d"/>`+
				`<xdr:pic><xdr:nvPicPr><xdr:cNvPr id="%d" name="Image %d"/><xdr:cNvPicPr/></xdr:nvPicPr>`+
				`<xdr:blipFill><a:blip r:embed="rId%d"/><a:stretch><a:fillRect/></a:stretch></xdr:blipFill>`+
				`<xdr:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></xdr:spPr></xdr:pic>`+
				`<xdr:clientData/></xdr:oneCellAnchor>`+"\n",
				an.col, an.row, cx, cy, picID, picID, rel, cx, cy)
		}
		b.WriteString("</xdr:wsDr>\n")
		if err := writeFile(fmt.Sprintf("xl/drawings/drawing%d.xml", seq), b.String()); err != nil {
			return err
		}
		if err := writeFile(fmt.Sprintf("xl/drawings/_rels/drawing%d.xml.rels", seq), xmlDecl+
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`+"\n"+
			rels.String()+`</Relationships>`+"\n"); err != nil {
			return err
		}
	}
	// Media files, named by 1-based Document.Media index for stable refs.
	for mi, img := range images {
		if err := writeFile("xl/media/image"+strconv.Itoa(mi+1)+"."+img.ext, string(img.data)); err != nil {
			return err
		}
	}
	return zw.Close()
}

// xlsxStyles builds a minimal style sheet: xf 0 default, xf 1 wrapText + top
// alignment (applied to cells containing newlines). Fills carry the two
// conventional entries (none + gray125) that readers expect.
func xlsxStyles(hasWrap bool) string {
	xfs := `<xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>`
	if hasWrap {
		xfs += `<xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0" applyAlignment="1"><alignment wrapText="1" vertical="top"/></xf>`
	}
	return xmlDecl + `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` + "\n" +
		`<fonts count="1"><font><sz val="11"/><name val="Calibri"/></font></fonts>` + "\n" +
		`<fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills>` + "\n" +
		`<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>` + "\n" +
		`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` + "\n" +
		`<cellXfs count="` + strconv.Itoa(1+boolCount(hasWrap)) + `">` + xfs + `</cellXfs>` + "\n" +
		`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles>` + "\n" +
		`</styleSheet>` + "\n"
}

func boolCount(b bool) int {
	if b {
		return 1
	}
	return 0
}

// xlsxColRef converts a 0-based column index to its spreadsheet letters (A..Z, AA..).
func xlsxColRef(c int) string {
	var b []byte
	c++
	for c > 0 {
		b = append([]byte{byte('A' + (c-1)%26)}, b...)
		c = (c - 1) / 26
	}
	return string(b)
}
