package owl

// DOCX export: IR -> WordprocessingML (OOXML) package. Content fidelity:
// headings (both pStyle HeadingN + outlineLvl, the reader accepts either),
// paragraphs, lists (real numbering in numbering.xml, one numId per container,
// nested groups ilvl+1), tables (gridSpan/vMerge/tblHeader, span occupancy same
// convention as tableHTML), images (inline drawing, width/height from Prov
// bbox converted to EMU), page break at paginated-format page boundaries,
// formulas embedded as OMML (parse failure falls back to a text paragraph).
// Output is byte-deterministic (fixed timestamp, stable rId allocation).
// Verified by round-trip: owl's own DOCX reader parses the exported output and
// cross-checks.

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode"

	"github.com/3th1nk/owl/internal/ooxml/docx"
)

// docxEpoch is the fixed timestamp (byte-deterministic export, same convention as EPUB).
var docxEpoch = epubEpoch

// docxRel is a relationship entry in document.xml.rels.
type docxRel struct {
	id     string // rIdN
	typ    string // relationship type tail (styles/numbering/image/hyperlink)
	target string
}

// DOCX projects the document to a DOCX package written to w. Media is read via
// WithMediaSource (defaulting to disk paths); images that fail to read fall
// back to alt-text paragraphs.
func DOCX(doc *Document, w io.Writer, opts ...Option) error {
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

	c := &docxCtx{
		doc:       doc,
		readMedia: readMedia,
		imgRel:    map[int]int{}, // doc.Media index -> image sequence number (1-based)
		degraded:  map[int]bool{},
	}
	c.prepassBookmarks(doc)
	// Pre-collect media: read and assign rIds (failed reads are not embedded and marked degraded).
	var used []int
	seen := map[int]bool{}
	Walk(doc, func(n *Node) bool {
		switch n.Layer {
		case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
			return false
		}
		if n.Type == LabelPicture && n.Media != nil {
			mi := n.Media.Index
			if mi >= 0 && mi < len(doc.Media) && !seen[mi] {
				seen[mi] = true
				used = append(used, mi)
			}
		}
		return true
	})
	for _, mi := range used {
		m := doc.Media[mi]
		data, err := readMedia(m.Ref)
		if err != nil || len(data) == 0 {
			c.degraded[mi] = true
			continue
		}
		mime := m.MIMEType
		if mime == "" {
			mime = mimeByExt(m.Ref)
		}
		c.imgRel[mi] = len(c.media) + 1
		c.media = append(c.media, docxMedia{mi: mi, data: data, mime: mime})
	}

	// Body document.xml.
	var b strings.Builder
	b.WriteString(xmlDecl)
	b.WriteString(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" ` +
		`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" ` +
		`xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing" ` +
		`xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" ` +
		`xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture" ` +
		`xmlns:m="http://schemas.openxmlformats.org/officeDocument/2006/math">` + "\n<w:body>\n")
	docxBody(c, doc.Root, &b)
	b.WriteString(`</w:body>
</w:document>
`)
	document := b.String()

	// Image relationship entries (start at rId3; rId1/2 are styles/numbering).
	rels := []docxRel{
		{"rId1", "styles", "styles.xml"},
		{"rId2", "numbering", "numbering.xml"},
	}
	images := []docxRel{}
	for i, m := range c.media {
		ext := docxExt(m.mime)
		images = append(images, docxRel{
			id:     "rId" + strconv.Itoa(3+i),
			typ:    "image",
			target: "media/image" + strconv.Itoa(i+1) + "." + ext,
		})
	}
	rels = append(rels, images...)
	rels = append(rels, c.linkRels...)

	zw := zip.NewWriter(w)
	files := []struct{ name, data string }{
		{"[Content_Types].xml", docxContentTypes(images)},
		{"_rels/.rels", docxPackageRels()},
		{"word/document.xml", document},
		{"word/_rels/document.xml.rels", docxDocumentRels(rels)},
		{"word/styles.xml", docxStyles()},
		{"word/numbering.xml", docxNumbering(c.nums)},
	}
	for _, f := range files {
		if err := zipWrite(zw, f.name, f.data); err != nil {
			return err
		}
	}
	for i, m := range c.media {
		if err := zipWrite(zw, "word/media/image"+strconv.Itoa(i+1)+"."+docxExt(m.mime), string(m.data)); err != nil {
			return err
		}
	}
	return zw.Close()
}

func zipWrite(zw *zip.Writer, name, data string) error {
	fh := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: docxEpoch}
	fw, err := zw.CreateHeader(fh)
	if err != nil {
		return err
	}
	_, err = io.WriteString(fw, data)
	return err
}

const xmlDecl = `<?xml version="1.0" encoding="utf-8" standalone="yes"?>
`

// docxExt infers the media extension from MIME.
func docxExt(mime string) string {
	switch mime {
	case "image/jpeg":
		return "jpeg"
	case "image/png":
		return "png"
	case "image/gif":
		return "gif"
	case "image/bmp":
		return "bmp"
	case "image/webp":
		return "webp"
	}
	return "bin"
}

// docxContentTypes builds [Content_Types].xml (image extensions registered as needed).
func docxContentTypes(images []docxRel) string {
	exts := map[string]bool{}
	for _, r := range images {
		if i := strings.LastIndex(r.target, "."); i >= 0 {
			exts[strings.ToLower(r.target[i+1:])] = true
		}
	}
	var b strings.Builder
	b.WriteString(xmlDecl)
	b.WriteString(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` + "\n")
	b.WriteString(`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` + "\n")
	b.WriteString(`<Default Extension="xml" ContentType="application/xml"/>` + "\n")
	for _, ext := range []string{"png", "jpeg", "jpg", "gif", "bmp", "webp", "bin"} {
		if exts[ext] {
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
	b.WriteString(`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` + "\n")
	b.WriteString(`<Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>` + "\n")
	b.WriteString(`<Override PartName="/word/numbering.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml"/>` + "\n")
	b.WriteString(`</Types>` + "\n")
	return b.String()
}

// docxPackageRels builds the package root relationships (officeDocument main part).
func docxPackageRels() string {
	return xmlDecl + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + "\n" +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>` + "\n" +
		`</Relationships>` + "\n"
}

// docxDocumentRels builds word/_rels/document.xml.rels.
func docxDocumentRels(rels []docxRel) string {
	var b strings.Builder
	b.WriteString(xmlDecl)
	b.WriteString(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + "\n")
	for _, r := range rels {
		mode := ""
		if r.typ == "hyperlink" {
			mode = ` TargetMode="External"`
		}
		fmt.Fprintf(&b, `<Relationship Id="%s" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/%s" Target="%s"%s/>`+"\n", r.id, r.typ, escapeHTML(r.target), mode)
	}
	b.WriteString(`</Relationships>` + "\n")
	return b.String()
}

// docxStyles builds a minimal style sheet: Normal + Heading1-6 (both styleId
// and built-in name, outlineLvl matching reader detection) + TableGrid borders.
func docxStyles() string {
	var b strings.Builder
	b.WriteString(xmlDecl)
	b.WriteString(`<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` + "\n")
	fmt.Fprintf(&b, `<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/><w:qFormat/></w:style>`+"\n")
	sizes := []string{"32", "28", "26", "24", "22", "22"} // half-points (16/14/13/12/11/11pt)
	for i := 1; i <= 6; i++ {
		fmt.Fprintf(&b, `<w:style w:type="paragraph" w:styleId="Heading%d"><w:name w:val="heading %d"/><w:basedOn w:val="Normal"/><w:qFormat/><w:pPr><w:keepNext/><w:outlineLvl w:val="%d"/></w:pPr><w:rPr><w:b/><w:sz w:val="%s"/></w:rPr></w:style>`+"\n",
			i, i, i-1, sizes[i-1])
	}
	b.WriteString(`<w:style w:type="table" w:styleId="TableGrid"><w:name w:val="Table Grid"/><w:tblPr><w:tblBorders>` +
		`<w:top w:val="single" w:sz="4" w:color="999999"/><w:left w:val="single" w:sz="4" w:color="999999"/>` +
		`<w:bottom w:val="single" w:sz="4" w:color="999999"/><w:right w:val="single" w:sz="4" w:color="999999"/>` +
		`<w:insideH w:val="single" w:sz="4" w:color="999999"/><w:insideV w:val="single" w:sz="4" w:color="999999"/>` +
		`</w:tblBorders></w:tblPr></w:style>` + "\n")
	b.WriteString(`</w:styles>` + "\n")
	return b.String()
}

// docxNumbering builds numbering definitions: abstract 0 = bullet (•),
// abstract 1 = decimal (%1.), 9 levels each; num instances are allocated per
// container by the body writer.
func docxNumbering(nums []docxNum) string {
	var b strings.Builder
	b.WriteString(xmlDecl)
	b.WriteString(`<w:numbering xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` + "\n")
	for id, fmtv := range []struct{ fmt, text string }{{"bullet", "•"}, {"decimal", "%1."}} {
		fmt.Fprintf(&b, `<w:abstractNum w:abstractNumId="%d">`+"\n", id)
		for lvl := 0; lvl < 9; lvl++ {
			fmt.Fprintf(&b, `<w:lvl w:ilvl="%d"><w:start w:val="1"/><w:numFmt w:val="%s"/><w:lvlText w:val="%s"/><w:lvlJc w:val="left"/><w:pPr><w:ind w:left="%d" w:hanging="360"/></w:pPr></w:lvl>`+"\n",
				lvl, fmtv.fmt, fmtv.text, 360*(lvl+1))
		}
		b.WriteString(`</w:abstractNum>` + "\n")
	}
	for _, n := range nums {
		fmt.Fprintf(&b, `<w:num w:numId="%d"><w:abstractNumId w:val="%d"/></w:num>`+"\n", n.numID, n.abstract)
	}
	b.WriteString(`</w:numbering>` + "\n")
	return b.String()
}

// docxNum is the numbering instance for one list container.
type docxNum struct {
	numID    int
	abstract int // 0 = bullet, 1 = decimal
}

// docxMedia is an embedded media entry.
type docxMedia struct {
	mi   int
	data []byte
	mime string
}

// docxCtx is the export state.
type docxCtx struct {
	doc              *Document
	readMedia        func(string) ([]byte, error)
	imgRel           map[int]int // doc.Media index -> image sequence number (1-based, 0 = not embedded)
	media            []docxMedia
	degraded         map[int]bool
	nums             []docxNum
	numID            int // allocated numId count (numId starts at 1)
	curPage          int // page break tracking (page of previous block)
	linkRel          map[string]string
	linkRels         []docxRel
	bookmarkSeq      int
	bookmarkIDs      map[string]int
	headingBookmarks map[NodeID]string
	anchorNames      map[string]bool
}

// docxBookmarkBase converts heading text to a Word-valid bookmark base name:
// lowercase letters/digits/underscore, '_' separators, and a letter (h_)
// prefix when the text starts with a digit. Truncated to Word's 40-rune limit.
func docxBookmarkBase(s string) string {
	var b strings.Builder
	sep := false
	for _, r := range strings.ToLower(s) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_':
			b.WriteRune(r)
			sep = false
		case r == ' ' || r == '\t' || r == '\n' || r == '-':
			if !sep && b.Len() > 0 {
				b.WriteByte('_')
				sep = true
			}
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		out = "section"
	}
	rs := []rune(out)
	if len(rs) == 0 || !unicode.IsLetter(rs[0]) {
		out = "h_" + out
		rs = []rune(out)
	}
	if len(rs) > 40 {
		out = string(rs[:40])
	}
	return out
}

// bookmarkName returns a unique Word bookmark name for a heading.
func (c *docxCtx) bookmarkName(text string) string {
	base := docxBookmarkBase(text)
	name := base
	if c.bookmarkIDs == nil {
		c.bookmarkIDs = map[string]int{}
	}
	for i := 2; c.bookmarkIDs[name] > 0; i++ {
		suffix := fmt.Sprintf("_%d", i)
		trimmed := base
		if rs := []rune(trimmed); len(rs)+len(suffix) > 40 {
			trimmed = string(rs[:40-len(suffix)])
		}
		name = trimmed + suffix
	}
	c.bookmarkIDs[name]++
	return name
}

// prepassBookmarks allocates heading bookmarks before body generation so
// #fragment links can validate their anchor target.
func (c *docxCtx) prepassBookmarks(doc *Document) {
	c.headingBookmarks = map[NodeID]string{}
	c.anchorNames = map[string]bool{}
	Walk(doc, func(n *Node) bool {
		switch n.Layer {
		case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
			return false
		}
		if (n.Type == LabelTitle || n.Type == LabelSectionHeader) && strings.TrimSpace(n.Text) != "" {
			name := c.bookmarkName(n.Text)
			c.headingBookmarks[n.ID] = name
			c.anchorNames[name] = true
		}
		return true
	})
}

// anchorName returns the internal bookmark name for a fragment: an existing
// heading bookmark (exact or normalized) when available, otherwise the raw
// fragment, preserving internal-reference semantics.
func (c *docxCtx) anchorName(fragment string) string {
	if c.anchorNames[fragment] {
		return fragment
	}
	if base := docxBookmarkBase(fragment); c.anchorNames[base] {
		return base
	}
	return fragment
}

// hyperlinkID allocates an external relationship id for a link target.
func (c *docxCtx) hyperlinkID(url string) string {
	if id, ok := c.linkRel[url]; ok {
		return id
	}
	if c.linkRel == nil {
		c.linkRel = map[string]string{}
	}
	id := "rId" + strconv.Itoa(3+len(c.media)+len(c.linkRels))
	c.linkRels = append(c.linkRels, docxRel{id: id, typ: "hyperlink", target: url})
	c.linkRel[url] = id
	return id
}

// writeRuns writes one text run, wrapped in w:hyperlink for a single link
// target: #fragment targets stay internal w:anchor links, others use an
// external relationship.
func (c *docxCtx) writeRuns(b *strings.Builder, text string, links []string, rpr string) {
	if len(links) == 1 && links[0] != "" {
		url := links[0]
		if strings.HasPrefix(url, "#") {
			if len(url) == 1 {
				b.WriteString(`<w:r>` + rpr + `<w:t xml:space="preserve">` + escapeHTML(text) + `</w:t></w:r>`)
				return
			}
			anchor := c.anchorName(url[1:])
			b.WriteString(`<w:hyperlink w:anchor="` + escapeHTML(anchor) + `"><w:r>` + rpr + `<w:t xml:space="preserve">` + escapeHTML(text) + `</w:t></w:r></w:hyperlink>`)
			return
		}
		id := c.hyperlinkID(url)
		b.WriteString(`<w:hyperlink r:id="` + id + `"><w:r>` + rpr + `<w:t xml:space="preserve">` + escapeHTML(text) + `</w:t></w:r></w:hyperlink>`)
		return
	}
	b.WriteString(`<w:r>` + rpr + `<w:t xml:space="preserve">` + escapeHTML(text) + `</w:t></w:r>`)
}

// docxRun emits one w:r/w:t (preserving whitespace).
func docxRun(b *strings.Builder, text string) {
	b.WriteString(`<w:r><w:t xml:space="preserve">` + escapeHTML(text) + `</w:t></w:r>`)
}

// docxAlignVal maps an IR Align constant back to the OOXML w:jc val ("" when
// unset; left is the default and needs no declaration).
func docxAlignVal(align string) string {
	switch align {
	case AlignCenter:
		return "center"
	case AlignRight:
		return "right"
	case AlignJustify:
		return "both"
	}
	return ""
}

// docxAlignPPr returns the w:jc pPr fragment for a node's alignment (empty for
// default alignment).
func docxAlignPPr(n *Node) string {
	if n == nil || n.Style == nil {
		return ""
	}
	if v := docxAlignVal(n.Style.Align); v != "" {
		return `<w:jc w:val="` + v + `"/>`
	}
	return ""
}

// docxParagraph emits a normal paragraph (optional style and font).
func docxParagraph(b *strings.Builder, style, font, text string) {
	ppr := ""
	if style != "" {
		ppr = `<w:pPr><w:pStyle w:val="` + style + `"/></w:pPr>`
	}
	rpr := ""
	if font != "" {
		rpr = `<w:rPr><w:rFonts w:ascii="` + font + `" w:hAnsi="` + font + `"/></w:rPr>`
	}
	b.WriteString("<w:p>" + ppr + "<w:r>" + rpr + `<w:t xml:space="preserve">` + escapeHTML(text) + `</w:t></w:r></w:p>` + "\n")
}

// docxParagraphAlign emits a normal paragraph with a raw pPr fragment
// (alignment); used by the alignment projection.
func (c *docxCtx) docxParagraphAlign(b *strings.Builder, style, font, text string, links []string, alignPPr string) {
	ppr := ""
	if style != "" || alignPPr != "" {
		ppr = "<w:pPr>"
		if style != "" {
			ppr += `<w:pStyle w:val="` + style + `"/>`
		}
		ppr += alignPPr + "</w:pPr>"
	}
	rpr := ""
	if font != "" {
		rpr = `<w:rPr><w:rFonts w:ascii="` + font + `" w:hAnsi="` + font + `"/></w:rPr>`
	}
	b.WriteString("<w:p>" + ppr)
	c.writeRuns(b, text, links, rpr)
	b.WriteString("</w:p>\n")
}

// docxBody recursively generates body blocks.
func docxBody(c *docxCtx, id NodeID, b *strings.Builder) {
	c.body(c.doc.Node(id), b)
}

// body is the method form of docxBody (passes state through recursion).
func (c *docxCtx) body(n *Node, b *strings.Builder) {
	if n == nil {
		return
	}
	switch n.Layer {
	case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
		return
	}

	// Paginated formats: insert a page break when the block's page changes (page number from the first Prov entry).
	if len(c.doc.Pages) > 0 && len(n.Prov) > 0 && n.Prov[0].Page > 0 {
		if c.curPage > 0 && n.Prov[0].Page != c.curPage {
			b.WriteString(`<w:p><w:r><w:br w:type="page"/></w:r></w:p>` + "\n")
		}
		c.curPage = n.Prov[0].Page
	}

	switch n.Type {
	case LabelTitle, LabelSectionHeader:
		lvl := n.Level
		if lvl < 1 {
			lvl = 1
		}
		if lvl > 6 {
			lvl = 6
		}
		fmt.Fprintf(b, `<w:p><w:pPr><w:pStyle w:val="Heading%d"/><w:outlineLvl w:val="%d"/>%s</w:pPr>`, lvl, lvl-1, docxAlignPPr(n))
		bmID := 0
		if name := c.headingBookmarks[n.ID]; name != "" {
			c.bookmarkSeq++
			bmID = c.bookmarkSeq
			fmt.Fprintf(b, `<w:bookmarkStart w:id="%d" w:name="%s"/>`, bmID, escapeHTML(name))
		}
		c.writeRuns(b, n.Text, n.Links, "")
		if bmID != 0 {
			fmt.Fprintf(b, `<w:bookmarkEnd w:id="%d"/>`, bmID)
		}
		b.WriteString("</w:p>\n")
	case LabelText, LabelUnknown:
		if n.Text != "" {
			c.docxParagraphAlign(b, "", "", n.Text, n.Links, docxAlignPPr(n))
		}
	case LabelListItem:
		if parent := c.doc.Node(n.Parent); parent == nil || parent.Group == nil || parent.Group.Kind != GroupList {
			if n.Text != "" {
				c.docxParagraphAlign(b, "", "", n.Text, n.Links, docxAlignPPr(n))
			}
		}
	case LabelCode:
		// Code block: monospace shaded paragraph with w:br between lines.
		b.WriteString(`<w:p><w:pPr><w:shd w:val="clear" w:color="auto" w:fill="F6F8FA"/></w:pPr><w:r><w:rPr><w:rFonts w:ascii="Consolas" w:hAnsi="Consolas"/></w:rPr>`)
		lines := strings.Split(strings.TrimRight(n.Text, "\n"), "\n")
		for i, line := range lines {
			if i > 0 {
				b.WriteString(`<w:br/>`)
			}
			if line != "" {
				b.WriteString(`<w:t xml:space="preserve">` + escapeHTML(line) + `</w:t>`)
			}
		}
		b.WriteString("</w:r></w:p>\n")
	case LabelTable:
		c.table(n, b)
	case LabelPicture:
		c.picture(n, b)
	case LabelFormula:
		// Formula: embedded latex->OMML (mirrors the read-direction omml.go);
		// parse failure falls back to a latex text paragraph.
		if omml := docx.LatexToOMML(n.Text); omml != "" {
			// m:oMathPara is a body-level element sibling to w:p (ECMA-376 §22.1.1.1;
			// this is how Word displays formulas) and must not be nested inside w:p --
			// the read direction only scans direct children of body.
			b.WriteString(`<m:oMathPara xmlns:m="http://schemas.openxmlformats.org/officeDocument/2006/math"><m:oMath>` +
				omml + `</m:oMath></m:oMathPara>` + "\n")
		} else if n.Text != "" {
			b.WriteString(`<w:p><w:pPr><w:jc w:val="center"/></w:pPr><w:r><w:rPr><w:i/></w:rPr><w:t xml:space="preserve">$$` + escapeHTML(n.Text) + `$$</w:t></w:r></w:p>` + "\n")
		}
	case LabelGroup:
		if n.Group != nil && n.Group.Kind == GroupList {
			ordered, _ := n.Attrs["md.ordered"].(bool)
			abstract := 0
			if ordered {
				abstract = 1
			}
			c.numID++
			c.nums = append(c.nums, docxNum{numID: c.numID, abstract: abstract})
			for _, item := range n.Children {
				c.listItem(c.doc.Node(item), n, c.numID, b)
			}
			return // list items already consumed
		}
	}

	for _, ch := range n.Children {
		c.body(c.doc.Node(ch), b)
	}
}

// listItem emits a list item paragraph (numPr); the level comes from the
// shared listItemLevel helper.
func (c *docxCtx) listItem(n *Node, parent *Node, numID int, b *strings.Builder) {
	if n == nil {
		return
	}
	ilvl := listItemLevel(c.doc, n)
	if ilvl > 8 {
		ilvl = 8
	}
	fmt.Fprintf(b, `<w:p><w:pPr><w:numPr><w:ilvl w:val="%d"/><w:numId w:val="%d"/></w:numPr></w:pPr>`, ilvl, numID)
	if n.Text != "" {
		if marker, _ := n.Attrs["docx.marker"].(string); marker != "" {
			docxRun(b, marker+" ")
		}
		c.writeRuns(b, n.Text, n.Links, "")
	}
	b.WriteString("</w:p>\n")
	// Nested list groups: child numbering, depth +1 (capped at 8).
	for _, ch := range n.Children {
		cn := c.doc.Node(ch)
		if cn == nil || cn.Type != LabelGroup || cn.Group == nil || cn.Group.Kind != GroupList {
			continue
		}
		ordered, _ := cn.Attrs["md.ordered"].(bool)
		abstract := 0
		if ordered {
			abstract = 1
		}
		c.numID++
		c.nums = append(c.nums, docxNum{numID: c.numID, abstract: abstract})
		for _, item := range cn.Children {
			c.listItem(c.doc.Node(item), cn, c.numID, b)
		}
	}
}

// table emits a table: w:tblGrid + rows; span occupancy uses the same convention
// as tableHTML (holder at top-left, covered cells zeroed; colspan skips covered
// cells, rowspan covered cells emit empty vMerge continue cells).
func (c *docxCtx) table(n *Node, b *strings.Builder) {
	td := n.Table
	if td == nil || len(td.Cells) == 0 {
		return
	}
	cols := td.Cols
	if cols <= 0 {
		for _, row := range td.Cells {
			if len(row) > cols {
				cols = len(row)
			}
		}
	}
	if cols <= 0 {
		return
	}
	head := 0
	for head < len(td.Cells) && rowHasHeader(td.Cells[head]) {
		head++
	}
	occupied := map[[2]int]bool{}
	b.WriteString(`<w:tbl><w:tblPr><w:tblStyle w:val="TableGrid"/><w:tblW w:w="0" w:type="auto"/></w:tblPr>` + "\n")
	b.WriteString("<w:tblGrid>")
	for i := 0; i < cols; i++ {
		b.WriteString(`<w:gridCol w:w="3000"/>`)
	}
	b.WriteString("</w:tblGrid>\n")

	emitRow := func(rows [][]Cell, firstRow int, header bool) {
		for r, row := range rows {
			rowIdx := firstRow + r
			trPr := ""
			if header {
				trPr = `<w:trPr><w:tblHeader/></w:trPr>`
			}
			b.WriteString("<w:tr>" + trPr)
			for ci := 0; ci < cols; ci++ {
				var cell Cell
				if ci < len(row) {
					cell = row[ci]
				}
				if occupied[[2]int{rowIdx, ci}] {
					// vMerge covered cell: emit a placeholder cell (Word requires a tc for every cell position in a row).
					b.WriteString(`<w:tc><w:tcPr><w:vMerge/></w:tcPr><w:p/></w:tc>`)
					continue
				}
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
							occupied[[2]int{rowIdx + i, ci + j}] = true
						}
					}
				}
				tcPr := ""
				if rs > 1 {
					tcPr += `<w:vMerge w:val="restart"/>`
				}
				if cs > 1 {
					tcPr += fmt.Sprintf(`<w:gridSpan w:val="%d"/>`, cs)
				}
				if header || cell.Header {
					tcPr += `<w:shd w:val="clear" w:color="auto" w:fill="F2F2F2"/>`
				}
				if tcPr != "" {
					tcPr = `<w:tcPr>` + tcPr + `</w:tcPr>`
				}
				cellAlign := ""
				if cell.Style != nil {
					cellAlign = docxAlignVal(cell.Style.Align)
				}
				b.WriteString("<w:tc>" + tcPr + "<w:p>")
				if cellAlign != "" {
					b.WriteString(`<w:pPr><w:jc w:val="` + cellAlign + `"/></w:pPr>`)
				}
				if cell.Text != "" {
					lines := strings.Split(cell.Text, "\n")
					for i, line := range lines {
						if i > 0 {
							b.WriteString(`<w:br/>`)
						}
						if line != "" {
							c.writeRuns(b, line, cell.Links, "")
						}
					}
				}
				b.WriteString("</w:p>")
				for _, nt := range cell.NestedTables { // real nesting: nested table inside a cell (Word native form)
					b.WriteString(docxNestedTableXML(nt))
				}
				b.WriteString("</w:tc>")
			}
			b.WriteString("</w:tr>\n")
		}
	}
	emitRow(td.Cells[:head], 0, head > 0)
	if head < len(td.Cells) {
		emitRow(td.Cells[head:], head, false)
	}
	b.WriteString("</w:tbl>\n")
	// Add an empty paragraph after the table (adjacent Word tables merge).
	b.WriteString("<w:p/>\n")
}

// docxNestedTableXML renders a nested TableData as a cell-level w:tbl (recursively including deeper nesting).
func docxNestedTableXML(td *TableData) string {
	cols := td.Cols
	if cols <= 0 {
		for _, row := range td.Cells {
			if len(row) > cols {
				cols = len(row)
			}
		}
	}
	if cols <= 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<w:tbl><w:tblPr><w:tblStyle w:val="TableGrid"/><w:tblW w:w="0" w:type="auto"/></w:tblPr>`)
	b.WriteString("<w:tblGrid>")
	for i := 0; i < cols; i++ {
		b.WriteString(`<w:gridCol w:w="3000"/>`)
	}
	b.WriteString("</w:tblGrid>")
	for _, row := range td.Cells {
		b.WriteString("<w:tr>")
		for ci := 0; ci < cols; ci++ {
			var cell Cell
			if ci < len(row) {
				cell = row[ci]
			}
			rs, cs := cell.RowSpan, cell.ColSpan
			if rs < 1 {
				rs = 1
			}
			if cs < 1 {
				cs = 1
			}
			tcPr := ""
			if rs > 1 {
				tcPr += fmt.Sprintf(`<w:vMerge w:val="restart"/>`)
			}
			if cs > 1 {
				tcPr += fmt.Sprintf(`<w:gridSpan w:val="%d"/>`, cs)
			}
			if tcPr != "" {
				tcPr = "<w:tcPr>" + tcPr + "</w:tcPr>"
			}
			b.WriteString("<w:tc>" + tcPr + "<w:p>")
			if cell.Style != nil {
				if a := docxAlignVal(cell.Style.Align); a != "" {
					b.WriteString(`<w:pPr><w:jc w:val="` + a + `"/></w:pPr>`)
				}
			}
			if cell.Text != "" {
				for i, line := range strings.Split(cell.Text, "\n") {
					if i > 0 {
						b.WriteString(`<w:br/>`)
					}
					if line != "" {
						b.WriteString(`<w:r><w:t xml:space="preserve">` + escapeHTML(line) + `</w:t></w:r>`)
					}
				}
			}
			b.WriteString("</w:p>")
			for _, nt := range cell.NestedTables {
				b.WriteString(docxNestedTableXML(nt))
			}
			b.WriteString("</w:tc>")
		}
		b.WriteString("</w:tr>\n")
	}
	b.WriteString("</w:tbl><w:p/>\n")
	return b.String()
}

// picture emits an inline image (width/height from Prov bbox pt->EMU, default
// 320x240pt); images not embedded fall back to alt-text paragraphs.
func (c *docxCtx) picture(n *Node, b *strings.Builder) {
	if n.Media == nil {
		return
	}
	mi := n.Media.Index
	if c.degraded[mi] || mi < 0 || mi >= len(c.doc.Media) {
		if n.Media.Desc != "" {
			docxParagraph(b, "", "", n.Media.Desc)
		}
		return
	}
	seq := c.imgRel[mi]
	if seq == 0 {
		return
	}
	wPt, hPt := 320.0, 240.0
	if len(n.Prov) > 0 && n.Prov[0].BBox != nil {
		if w := n.Prov[0].BBox.X1 - n.Prov[0].BBox.X0; w > 4 {
			wPt = w
		}
		if h := n.Prov[0].BBox.Y1 - n.Prov[0].BBox.Y0; h > 4 {
			hPt = h
		}
	}
	cx, cy := int(wPt*12700), int(hPt*12700)
	rid := "rId" + strconv.Itoa(2+seq) // rId1/2 are styles/numbering
	fmt.Fprintf(b, `<w:p><w:r><w:drawing><wp:inline distT="0" distB="0" distL="0" distR="0">`+
		`<wp:extent cx="%d" cy="%d"/><wp:docPr id="%d" name="image %d"/>`+
		`<a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture">`+
		`<pic:pic><pic:nvPicPr><pic:cNvPr id="%d" name="image %d"/><pic:cNvPicPr/></pic:nvPicPr>`+
		`<pic:blipFill><a:blip r:embed="%s"/><a:stretch><a:fillRect/></a:stretch></pic:blipFill>`+
		`<pic:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="%d" cy="%d"/></a:xfrm>`+
		`<a:prstGeom prst="rect"><a:avLst/></a:prstGeom></pic:spPr>`+
		`</pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>`+"\n",
		cx, cy, seq, seq, seq, seq, rid, cx, cy)
}
