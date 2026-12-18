package owl

// EPUB 3 export: IR to ZIP container.
// Minimal valid structure: mimetype (first entry, STORED uncompressed),
// META-INF/container.xml, OEBPS/content.opf (metadata/manifest/spine),
// OEBPS/nav.xhtml (level-1 heading anchor TOC), OEBPS/content.xhtml
// (single content file), OEBPS/styles.css, OEBPS/images/*. Output bytes
// are deterministic (uuid derived from content, dcterms:modified fixed);
// repeated exports of the same document are byte-identical. Projection
// follows Markdown/HTML: page furniture, background, hidden text, and
// notes layer are not emitted; formula latex is escaped (XHTML strictness
// requires & alignment characters not be written raw).

import (
	"archive/zip"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// epubEpoch is a fixed timestamp for deterministic export bytes (repeated
// exports of the same document are byte-identical, friendly to batch
// byte-diff discipline); EPUB's semantic modification time is carried by
// dcterms:modified (also a fixed value).
var epubEpoch = time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

// epubZeroTime is the zero timestamp for ZIP entries: archive/zip writes
// the extended timestamp extra field (0x5455) only when Modified is
// non-zero, while OCF forbids the mimetype entry from carrying an extra
// field (epubcheck PKG-005). A zero timestamp on the mimetype entry yields
// no extra field and keeps export bytes deterministic.
var epubZeroTime = time.Time{}

// epubUUID returns a deterministic UUID (v4 format bits) derived from node
// count, file name, and content digest.
func epubUUID(doc *Document) string {
	h := sha256.New()
	fmt.Fprintf(h, "%d|%s|%s", len(doc.Nodes), doc.Source.Name, doc.Source.SHA256)
	s := fmt.Sprintf("%x", h.Sum(nil))
	return s[:8] + "-" + s[8:12] + "-4" + s[13:16] + "-8" + s[17:20] + "-" + s[20:32]
}

// epubExt infers the media extension from MIME type (returns bin if unknown).
func epubExt(mime string) string {
	switch mime {
	case "image/jpeg":
		return "jpg"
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

// epubMedia is an embedded media entry: idx is the doc.Media index (file
// name and dedup key), href is the relative path under OEBPS, seq is the
// manifest sequence number (1-based).
type epubMedia struct {
	idx  int
	href string
	seq  int
	data []byte
	mime string
}

// EPUB projects the document into an EPUB 3 container written to w. Media
// bytes are fetched by Media.Ref through the reader source injected by
// WithMediaSource (defaults to reading from disk); images that fail to read
// degrade to alt-text paragraphs. Cover/chapter splitting and style
// customization are not provided.
func EPUB(doc *Document, w io.Writer, opts ...Option) error {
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

	// Collect media used in the body (deduplicated in first-reference order), reading each once.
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
	mediaBy := map[int]int{} // doc.Media index -> manifest seq (1-based, 0 = not embedded)
	degraded := map[int]bool{}
	var media []epubMedia
	for _, mi := range used {
		m := doc.Media[mi]
		data, err := readMedia(m.Ref)
		if err != nil || len(data) == 0 {
			degraded[mi] = true // read failed: image degrades to node alt text
			continue
		}
		mime := m.MIMEType
		if mime == "" {
			mime = mimeByExt(m.Ref)
		}
		media = append(media, epubMedia{
			idx:  mi,
			href: "images/img-" + strconv.Itoa(mi) + "." + epubExt(mime),
			seq:  len(media) + 1,
			data: data,
			mime: mime,
		})
		mediaBy[mi] = len(media)
	}

	// Content XHTML: single file; level-1 headings get anchors for nav references.
	var body strings.Builder
	anchor := 0
	epubBody(doc, doc.Root, &body, mediaBy, degraded, &anchor)
	title := firstTitle(doc)
	content := epubWrapXHTML(title, `<link rel="stylesheet" type="text/css" href="styles.css"/>`, body.String())
	nav := epubWrapXHTML("Navigation", "", fmt.Sprintf(`<nav epub:type="toc" id="toc"><h2>Contents</h2><ol>%s</ol></nav>`, epubNavItems(doc)))
	opf := epubOPF(doc, title, media)
	container := `<?xml version="1.0" encoding="utf-8"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles>
    <rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/>
  </rootfiles>
</container>
`
	css := `body { font-family: serif; margin: 1em; }
h1, h2, h3, h4, h5, h6 { font-family: sans-serif; }
table { border-collapse: collapse; margin: 1em 0; }
td, th { border: 1px solid #999; padding: 2pt 6pt; }
figure { margin: 1em 0; text-align: center; }
p.formula { text-align: center; }
`

	zw := zip.NewWriter(w)
	// mimetype must be the first entry, stored uncompressed, and without an
	// extra field (EPUB/OCF spec; epubcheck PKG-005) -- a zero timestamp
	// keeps archive/zip from writing the extended timestamp field.
	mh := &zip.FileHeader{Name: "mimetype", Method: zip.Store, Modified: epubZeroTime}
	mf, err := zw.CreateHeader(mh)
	if err != nil {
		return err
	}
	if _, err := mf.Write([]byte("application/epub+zip")); err != nil {
		return err
	}
	files := []struct{ name, data string }{
		{"META-INF/container.xml", container},
		{"OEBPS/content.opf", opf},
		{"OEBPS/nav.xhtml", nav},
		{"OEBPS/content.xhtml", content},
		{"OEBPS/styles.css", css},
	}
	for _, f := range files {
		fh := &zip.FileHeader{Name: f.name, Method: zip.Deflate, Modified: epubEpoch}
		fw, err := zw.CreateHeader(fh)
		if err != nil {
			return err
		}
		if _, err := io.WriteString(fw, f.data); err != nil {
			return err
		}
	}
	for _, em := range media {
		fh := &zip.FileHeader{Name: "OEBPS/" + em.href, Method: zip.Deflate, Modified: epubEpoch}
		fw, err := zw.CreateHeader(fh)
		if err != nil {
			return err
		}
		if _, err := fw.Write(em.data); err != nil {
			return err
		}
	}
	return zw.Close()
}

// epubNavItems collects level-1 heading anchor entries; with no level-1
// headings it falls back to a single full-text link.
func epubNavItems(doc *Document) string {
	var items strings.Builder
	id := 0
	Walk(doc, func(n *Node) bool {
		switch n.Layer {
		case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
			return false
		}
		if n.Type == LabelTitle && n.Level <= 1 && n.Text != "" {
			id++
			items.WriteString(fmt.Sprintf(`<li><a href="content.xhtml#h-%d">%s</a></li>`, id, escapeHTML(n.Text)))
		}
		return true
	})
	if id == 0 {
		return `<li><a href="content.xhtml">Full text</a></li>`
	}
	return items.String()
}

// epubWrapXHTML wraps an XHTML shell (shared by EPUB 3 content and nav).
func epubWrapXHTML(title, headExtra, body string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n")
	b.WriteString("<!DOCTYPE html>\n")
	b.WriteString(`<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops">` + "\n<head>\n")
	b.WriteString("<title>" + escapeHTML(title) + "</title>\n")
	if headExtra != "" {
		b.WriteString(headExtra + "\n")
	}
	b.WriteString("</head>\n<body>\n" + body + "\n</body>\n</html>\n")
	return b.String()
}

// epubBody recursively emits the XHTML body. Differences from HTML
// projection: formula escaping (XHTML strictness), image src rewritten to
// OEBPS-relative paths, failed images degraded to alt text, level-1
// headings get anchor ids.
func epubBody(doc *Document, id NodeID, b *strings.Builder, mediaBy map[int]int, degraded map[int]bool, anchor *int) {
	n := doc.Node(id)
	if n == nil {
		return
	}
	switch n.Layer {
	case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
		return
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
		t := strconv.Itoa(lvl)
		open := "<h" + t + ">"
		if n.Type == LabelTitle && n.Level <= 1 {
			*anchor++
			open = fmt.Sprintf(`<h%d id="h-%d">`, lvl, *anchor)
		}
		b.WriteString(open + escapeHTML(n.Text) + "</h" + t + ">\n")
	case LabelText, LabelUnknown:
		if n.Text != "" {
			b.WriteString("<p>" + escapeHTML(n.Text) + "</p>\n")
		}
	case LabelListItem:
		if parent := doc.Node(n.Parent); parent == nil || parent.Group == nil || parent.Group.Kind != GroupList {
			if n.Text != "" {
				b.WriteString("<p>" + escapeHTML(n.Text) + "</p>\n")
			}
		}
	case LabelCode:
		lang, _ := n.Attrs["md.lang"].(string)
		cls := ""
		if lang != "" {
			cls = ` class="language-` + escapeHTML(lang) + `"`
		}
		b.WriteString("<pre><code" + cls + ">" + escapeHTML(strings.TrimRight(n.Text, "\n")) + "</code></pre>\n")
	case LabelTable:
		b.WriteString(tableHTML(n.Table))
	case LabelPicture:
		if n.Media == nil {
			return
		}
		mi := n.Media.Index
		if degraded[mi] || mi < 0 || mi >= len(doc.Media) {
			// Media read failed: degrade to the node's alt-text paragraph.
			if n.Media.Desc != "" {
				b.WriteString("<p>" + escapeHTML(n.Media.Desc) + "</p>\n")
			}
			return
		}
		seq := mediaBy[mi]
		if seq == 0 {
			return // not embedded (invalid reference)
		}
		href := "images/img-" + strconv.Itoa(mi) + "." + epubExt(doc.Media[mi].MIMEType)
		alt := ""
		if n.Media.Desc != "" {
			alt = ` alt="` + escapeHTML(n.Media.Desc) + `"`
		}
		b.WriteString(`<p><img src="` + href + `"` + alt + `/></p>` + "\n")
	case LabelFormula:
		// Formula: MathML display (allowed in EPUB 3; the fragment carries its
		// own xmlns declaration); on parse failure fall back to escaped latex text.
		if mml := latexToMathML(n.Text); mml != "" {
			b.WriteString(`<p class="formula">` + mml + `</p>` + "\n")
		} else if n.Text != "" {
			b.WriteString(`<p class="formula">$$` + escapeHTML(n.Text) + `$$</p>` + "\n")
		}
	case LabelGroup:
		if n.Group != nil && n.Group.Kind == GroupList {
			tag := "ul"
			if ordered, _ := n.Attrs["md.ordered"].(bool); ordered {
				tag = "ol"
			}
			b.WriteString("<" + tag + ">\n")
			for _, c := range n.Children {
				cn := doc.Node(c)
				if cn == nil || (cn.Text == "" && len(cn.Children) == 0) {
					continue
				}
				text := cn.Text
				if marker, _ := cn.Attrs["docx.marker"].(string); marker != "" {
					text = marker + " " + text
				}
				b.WriteString("<li>" + escapeHTML(text))
				for _, gc := range cn.Children {
					epubBody(doc, gc, b, mediaBy, degraded, anchor)
				}
				b.WriteString("</li>\n")
			}
			b.WriteString("</" + tag + ">\n")
			return // list items already consumed
		}
	}

	for _, c := range n.Children {
		epubBody(doc, c, b, mediaBy, degraded, anchor)
	}
}

// epubOPF builds the package document (metadata/manifest/spine).
func epubOPF(doc *Document, title string, media []epubMedia) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n")
	b.WriteString(`<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="bookid">` + "\n")
	b.WriteString(`  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">` + "\n")
	fmt.Fprintf(&b, "    <dc:identifier id=\"bookid\">urn:uuid:%s</dc:identifier>\n", epubUUID(doc))
	fmt.Fprintf(&b, "    <dc:title>%s</dc:title>\n", escapeHTML(title))
	b.WriteString("    <dc:language>und</dc:language>\n")
	b.WriteString("    <meta property=\"dcterms:modified\">2026-12-15T00:00:00Z</meta>\n")
	b.WriteString("  </metadata>\n  <manifest>\n")
	b.WriteString(`    <item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>` + "\n")
	b.WriteString(`    <item id="content" href="content.xhtml" media-type="application/xhtml+xml"/>` + "\n")
	b.WriteString(`    <item id="css" href="styles.css" media-type="text/css"/>` + "\n")
	for _, em := range media {
		fmt.Fprintf(&b, "    <item id=\"img-%d\" href=\"%s\" media-type=\"%s\"/>\n", em.seq, em.href, em.mime)
	}
	b.WriteString("  </manifest>\n  <spine>\n")
	b.WriteString(`    <itemref idref="nav"/>` + "\n")
	b.WriteString(`    <itemref idref="content"/>` + "\n")
	b.WriteString("  </spine>\n</package>\n")
	return b.String()
}
