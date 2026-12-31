package owl

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"path"
	"strings"

	"github.com/3th1nk/owl/internal/archive"
	"github.com/3th1nk/owl/internal/ooxml"
)

// parseEPUB parses EPUB input: container.xml -> OPF manifest/spine -> each
// chapter in reading order goes through the HTML backend (chapter <title> is
// not emitted again). The book metadata title is placed first as a level-1
// heading and stored in root attr epub.title; chapter images are read by
// package-relative path and stored via the HTML media pipeline into ResourceStore.
func parseEPUB(ctx context.Context, doc *Document, data []byte, opts parseOptions) error {
	book, err := openEPUBBook(data)
	if err != nil {
		return err
	}
	if book.pkg.Title != "" {
		root := doc.Node(doc.Root)
		if root.Attrs == nil {
			root.Attrs = Attrs{}
		}
		root.Attrs["epub.title"] = book.pkg.Title
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelTitle
		n.Level = 1
		n.Text = book.pkg.Title
		doc.AddChild(doc.Root, id)
	}
	return book.forEachChapter(ctx, func(ch *epubChapterData) error {
		groupID := doc.NewNode()
		g := doc.Node(groupID)
		g.Layer = LayerBody
		g.Type = LabelGroup
		g.Group = &Group{Kind: GroupChapter, Label: epubChapterLabel(ch)}
		doc.AddChild(doc.Root, groupID)
		return projectEPUBChapter(ctx, doc, book, ch, opts, groupID)
	})
}

// epubChapterLabel returns the chapter's stable label (spine idref, falling
// back to its package path).
func epubChapterLabel(ch *epubChapterData) string {
	if ch.id != "" {
		return ch.id
	}
	return ch.path
}

// epubBook is the opened EPUB container: package document, reading-order
// spine and manifest MIME map. Shared by parseEPUB and StreamEPUB.
type epubBook struct {
	z         *archive.Package
	pkg       *opfPackage
	opfDir    string
	itemTypes map[string]string
}

// epubChapterData is one readable spine chapter part.
type epubChapterData struct {
	id   string
	path string
	data []byte
	svg  bool
}

func openEPUBBook(data []byte) (*epubBook, error) {
	z, err := archive.OpenPackage(data, 20000, 256<<20, 512<<20)
	if err != nil {
		return nil, err
	}
	containerPath := "META-INF/container.xml"
	container, err := z.Read(containerPath)
	if err != nil {
		return nil, fmt.Errorf("epub: missing %s: %w", containerPath, err)
	}
	opfPath, err := epubRootfile(decodeXMLCharset(container))
	if err != nil {
		return nil, err
	}
	opfData, err := z.Read(opfPath)
	if err != nil {
		return nil, fmt.Errorf("epub: read OPF: %w", err)
	}
	pkg, err := parseOPF(decodeXMLCharset(opfData))
	if err != nil {
		return nil, err
	}
	opfDir := path.Dir(opfPath)
	if opfDir == "." {
		opfDir = ""
	}
	// manifest package path -> MIME (for archive image metadata backfill).
	itemTypes := map[string]string{}
	for _, it := range pkg.Items {
		if it.Href == "" || it.MediaType == "" {
			continue
		}
		h := it.Href
		if i := strings.IndexAny(h, "#?"); i >= 0 {
			h = h[:i]
		}
		if u, err := url.PathUnescape(h); err == nil {
			h = u
		}
		itemTypes[archive.NormalizeName(path.Join(opfDir, strings.TrimPrefix(h, "/")))] = it.MediaType
	}
	return &epubBook{z: z, pkg: pkg, opfDir: opfDir, itemTypes: itemTypes}, nil
}

// forEachChapter walks the spine in reading order, skipping linear=no items,
// unsupported media types and missing chapter parts (matching parseEPUB).
func (b *epubBook) forEachChapter(ctx context.Context, fn func(*epubChapterData) error) error {
	for _, ref := range b.pkg.Spine {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		if strings.EqualFold(ref.Linear, "no") {
			continue
		}
		item, ok := b.pkg.Items[ref.IDRef]
		if !ok || item.Href == "" {
			continue
		}
		mt := strings.ToLower(item.MediaType)
		if mt != "" && mt != "application/xhtml+xml" && mt != "text/html" && mt != "application/xml" && mt != "image/svg+xml" {
			continue
		}
		href := item.Href
		if i := strings.IndexAny(href, "#?"); i >= 0 {
			href = href[:i]
		}
		if u, err := url.PathUnescape(href); err == nil {
			href = u
		}
		full := path.Clean(path.Join(b.opfDir, strings.TrimPrefix(href, "/")))
		chapter, err := b.z.Read(full)
		if err != nil {
			continue // a missing chapter does not fail the whole book
		}
		svg := mt == "image/svg+xml" || (mt == "" && strings.HasSuffix(strings.ToLower(full), ".svg"))
		if err := fn(&epubChapterData{id: ref.IDRef, path: full, data: chapter, svg: svg}); err != nil {
			return err
		}
	}
	return nil
}

// projectEPUBChapter projects one chapter part into doc under parent through
// the HTML (or standalone SVG) backend with package-relative image resolution.
func projectEPUBChapter(ctx context.Context, doc *Document, b *epubBook, ch *epubChapterData, opts parseOptions, parent NodeID) error {
	chapterDir := path.Dir(ch.path)
	media := &htmlMedia{ctx: ctx, store: opts.store, resolve: func(src string) (string, []byte, string, bool) {
		href := strings.TrimSpace(src)
		if href == "" {
			return "", nil, "", false
		}
		if i := strings.IndexAny(href, "#?"); i >= 0 {
			href = href[:i]
		}
		if u, err := url.PathUnescape(href); err == nil {
			href = u
		}
		var ref string
		if strings.HasPrefix(href, "/") {
			ref = archive.NormalizeName(strings.TrimPrefix(href, "/"))
		} else {
			ref = archive.NormalizeName(path.Join(chapterDir, href))
		}
		img, err := b.z.Read(ref)
		if err != nil {
			return "", nil, "", false
		}
		return ref, img, b.itemTypes[ref], true
	}}
	if ch.svg {
		parseEPUBSVGSpine(doc, ch.data, media, parent)
		return nil
	}
	return parseHTMLWith(ctx, doc, decodeXMLCharset(ch.data), parent, false, media)
}

// parseEPUBSVGSpine projects a standalone SVG spine item (minimal counterpart of
// DocVortex convert_svg_spine): extracts title/desc/text content and static image refs.
func parseEPUBSVGSpine(doc *Document, data []byte, media *htmlMedia, parent NodeID) {
	tree, _ := ooxml.ParseTree(decodeXMLCharset(data))
	if tree == nil {
		return
	}
	emitText := func(s string) {
		s = strings.Join(strings.Fields(s), " ")
		if s == "" {
			return
		}
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelText
		n.Text = s
		doc.AddChild(parent, id)
	}
	var walk func(n *ooxml.TreeNode)
	walk = func(n *ooxml.TreeNode) {
		for _, c := range n.Children {
			switch c.Name {
			case "text", "title", "desc":
				emitText(svgNodeText(c))
			case "image":
				if href := strings.TrimSpace(c.Attr("href")); href != "" {
					addSVGPicture(doc, media, href, parent)
				}
			case "defs", "style", "script", "clipPath", "mask", "pattern", "symbol":
				// skip invisible definition subtrees
			default:
				walk(c)
			}
		}
	}
	walk(tree)
}

// svgNodeText recursively concatenates mixed text content of an SVG element.
func svgNodeText(n *ooxml.TreeNode) string {
	var b strings.Builder
	var walk func(*ooxml.TreeNode)
	walk = func(p *ooxml.TreeNode) {
		for _, seg := range p.Content {
			if seg.Node == nil {
				b.WriteString(seg.Text)
			} else {
				walk(seg.Node)
			}
		}
	}
	walk(n)
	return b.String()
}

// addSVGPicture registers an SVG image reference as media and creates a picture node.
func addSVGPicture(doc *Document, media *htmlMedia, href string, parent NodeID) {
	m := Media{Ref: href}
	if media != nil && media.resolve != nil {
		if ref, data, mime, ok := media.resolve(href); ok {
			if ref != "" {
				m.Ref = ref
			}
			if mime != "" {
				m.MIMEType = mime
			}
			storeMedia(media.ctx, media.store, &m, m.Ref, data)
		}
	}
	idx := len(doc.Media)
	doc.Media = append(doc.Media, m)
	id := doc.NewNode()
	n := doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelPicture
	n.Media = &MediaRef{Index: idx}
	doc.AddChild(parent, id)
}

// epubRootfile returns the full-path of the first rootfile in container.xml.
func epubRootfile(data []byte) (string, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("epub: parse container.xml: %w", err)
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "rootfile" {
			if p := xmlAttr(se, "full-path"); p != "" {
				return archive.NormalizeName(p), nil
			}
		}
	}
	return "", fmt.Errorf("epub: container.xml has no rootfile")
}

type opfItem struct {
	Href      string
	MediaType string
}

type opfSpineRef struct {
	IDRef  string
	Linear string
}

type opfPackage struct {
	Title   string
	Items   map[string]opfItem
	Spine   []opfSpineRef
	Version string
}

// parseOPF reads OPF metadata title, manifest, and spine.
func parseOPF(data []byte) (*opfPackage, error) {
	p := &opfPackage{Items: map[string]opfItem{}}
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	var stack []string
	var titleBuf strings.Builder
	inTitle := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("epub: parse OPF: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := t.Name.Local
			stack = append(stack, local)
			switch local {
			case "package":
				p.Version = xmlAttr(t, "version")
			case "title":
				if nodeAt(stack, "metadata") {
					inTitle = true
					titleBuf.Reset()
				}
			case "item":
				if nodeAt(stack, "manifest") {
					id := xmlAttr(t, "id")
					if id != "" {
						p.Items[id] = opfItem{Href: xmlAttr(t, "href"), MediaType: xmlAttr(t, "media-type")}
					}
				}
			case "itemref":
				if nodeAt(stack, "spine") {
					p.Spine = append(p.Spine, opfSpineRef{IDRef: xmlAttr(t, "idref"), Linear: xmlAttr(t, "linear")})
				}
			}
		case xml.EndElement:
			if t.Name.Local == "title" && inTitle {
				inTitle = false
				if p.Title == "" {
					p.Title = strings.TrimSpace(titleBuf.String())
				}
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if inTitle {
				titleBuf.Write(t)
			}
		}
	}
	return p, nil
}

// nodeAt reports whether the stack contains the given element name.
func nodeAt(stack []string, name string) bool {
	for _, s := range stack {
		if s == name {
			return true
		}
	}
	return false
}

// xmlAttr returns the attribute value of an XML start element (matched by Local name).
func xmlAttr(se xml.StartElement, name string) string {
	for _, a := range se.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}
