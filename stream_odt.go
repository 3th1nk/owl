package owl

// Incremental ODT block streaming: walks content.xml token by token, projects
// one top-level office:text block at a time into a standalone single-block IR
// document, and follows with master-page furniture and notes. Input bytes are
// still read in full (Source contract).

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"path/filepath"

	"github.com/3th1nk/owl/internal/archive"
	"github.com/3th1nk/owl/internal/detect"
	"github.com/3th1nk/owl/internal/ooxml"
)

// ODTBlock is one block emitted by StreamODT. Number is the 1-based emission
// order; Document is a standalone IR document holding the projected nodes of
// one top-level source block (a container wrapper such as text:section may
// project several root children). Trailing master-page furniture and note
// nodes each arrive as one block.
type ODTBlock struct {
	Number   int       `json:"number"`
	Document *Document `json:"document"`
}

// StreamODT parses an ODT document block by block in document order, calling
// yield with a standalone single-block IR document per top-level block,
// followed by master-page header/footer furniture and footnote/annotation
// notes. Returning a non-nil error from yield stops the stream and is returned
// unchanged. Only ODT input is supported; other formats return ErrUnsupported.
// Each block document carries its own Media slice and the document page-size
// fact when declared. Options (media store) behave as in Parse.
func StreamODT(ctx context.Context, src *Source, yield func(ODTBlock) error, opts ...Option) error {
	if src == nil {
		return ErrEmptySource
	}
	if yield == nil {
		return fmt.Errorf("owl: StreamODT: nil yield callback")
	}
	data, err := src.ReadAll()
	if err != nil {
		return err
	}
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	if o.store == nil && o.mediaDir != "" {
		o.store = &DirStore{Dir: filepath.Join(o.mediaDir, mediaScope(src))}
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if Format(detect.Sniff(src.Name, data)) != FormatODT {
		return fmt.Errorf("%w: StreamODT supports ODT input only", ErrUnsupported)
	}
	z, err := archive.OpenPackage(data, 20000, 256<<20, 512<<20)
	if err != nil {
		return err
	}
	stylesTree, err := readODFStylesTree(ctx, z)
	if err != nil {
		return err
	}
	rc, err := openODFContentStream(z)
	if err != nil {
		return err
	}
	defer rc.Close()
	src.MIME = mimeOf(FormatODT)

	listStyles := map[string]bool{}
	styleParents := map[string]string{}
	styles := newODFStyles()
	contentLayouts := map[string]Page{}
	pageLayouts := map[string]Page{}

	em := &odtBlockEmitter{ctx: ctx, src: src, yield: yield}
	op := &odfParse{
		ctx:        ctx,
		z:          z,
		store:      o.store,
		styles:     styles,
		listStyles: listStyles,
		media:      map[string]int{},
	}
	dec := ooxml.NewXMLDecoder(rc)
	// Head: collect style definitions before the body (same precedence as
	// parseODF: content.xml first, styles.xml overrides).
	head := &ooxml.TreeNode{}
	bodyStart, err := streamODFHead(ctx, dec, head)
	if err != nil {
		return err
	}
	if bodyStart == nil {
		return fmt.Errorf("odt: no office:text body")
	}
	collectODFListStyles(head, listStyles)
	collectODFStyleParents(head, styleParents)
	collectODFStyles(head, styles)
	collectODFPageLayouts(head, contentLayouts)
	if stylesTree != nil {
		collectODFListStyles(stylesTree, listStyles)
		collectODFStyleParents(stylesTree, styleParents)
		collectODFStyles(stylesTree, styles)
	}
	// Page layouts: styles.xml wins, content automatic styles fill missing.
	collectODFPageLayouts(stylesTree, pageLayouts)
	for name, pg := range contentLayouts {
		if pageLayouts[name].Width == 0 {
			pageLayouts[name] = pg
		}
	}
	var masters []odfMasterPage
	if stylesTree != nil {
		collectODFMasterPages(stylesTree, pageLayouts, &masters)
	}
	op.masters = masters
	op.styleLevels = resolveODFStyleLevels(styleParents)
	if len(masters) > 0 && masters[0].page.Width > 0 {
		em.pages = []Page{masters[0].page}
	}
	textStart, err := streamODFFindChild(ctx, dec, "text")
	if err != nil {
		return err
	}
	if textStart == nil {
		return fmt.Errorf("odt: no office:text body")
	}
	var pendingNotes []*Node
	err = streamODFChildren(ctx, dec, func(sub *ooxml.TreeNode) error {
		inlineODFEmbeddedMath(z, sub)
		pendingNotes = append(pendingNotes, odfCollectNotes(sub)...)
		doc := newODFBlockDoc(src, FormatODT, em.pages)
		op.doc = doc
		op.media = map[string]int{}
		wrap := &ooxml.TreeNode{Children: []*ooxml.TreeNode{sub}}
		op.odtBlocks(wrap, doc.Root)
		if cerr := ctxErr(ctx); cerr != nil {
			return cerr
		}
		if len(doc.Node(doc.Root).Children) == 0 {
			return nil
		}
		return em.emit(doc)
	})
	if err != nil {
		return err
	}
	// Master-page header/footer furniture (from styles.xml), then notes.
	if stylesTree != nil {
		tmp := &Document{Schema: SchemaVersion}
		tmp.newRoot()
		collectODFMasterAux(tmp, stylesTree)
		for _, id := range tmp.Node(tmp.Root).Children {
			if err := em.emitNode(tmp.Node(id)); err != nil {
				return err
			}
		}
	}
	for _, n := range pendingNotes {
		if err := em.emitNode(n); err != nil {
			return err
		}
	}
	return nil
}

// odtBlockEmitter emits standalone block documents for StreamODT.
type odtBlockEmitter struct {
	ctx   context.Context
	src   *Source
	yield func(ODTBlock) error
	num   int
	pages []Page
}

func newODFBlockDoc(src *Source, format Format, pages []Page) *Document {
	doc := &Document{Schema: SchemaVersion, Format: format}
	doc.Source = *src
	if len(pages) > 0 {
		doc.Pages = append([]Page(nil), pages...)
	}
	doc.newRoot()
	return doc
}

func (em *odtBlockEmitter) emit(doc *Document) error {
	if err := ctxErr(em.ctx); err != nil {
		return err
	}
	em.num++
	return em.yield(ODTBlock{Number: em.num, Document: doc})
}

// emitNode wraps one standalone node (furniture/note) in a block document.
func (em *odtBlockEmitter) emitNode(proto *Node) error {
	doc := newODFBlockDoc(em.src, FormatODT, em.pages)
	id := doc.NewNode()
	doc.AddChild(doc.Root, id)
	copyNodeContent(doc.Node(id), proto)
	return em.emit(doc)
}

// copyNodeContent copies one node's content fields (without identity/links).
func copyNodeContent(dst, src *Node) {
	dst.Type = src.Type
	dst.Layer = src.Layer
	dst.Text = src.Text
	dst.Links = append([]string(nil), src.Links...)
	dst.Level = src.Level
	if src.Group != nil {
		g := *src.Group
		dst.Group = &g
	}
	dst.Table = cloneTable(src.Table)
	if src.Media != nil {
		m := *src.Media
		dst.Media = &m
	}
	if src.Style != nil {
		st := *src.Style
		dst.Style = &st
	}
	dst.Prov = cloneProv(src.Prov)
	dst.Attrs = cloneAttrs(src.Attrs)
}

// readODFStylesTree reads and parses styles.xml when present.
func readODFStylesTree(ctx context.Context, z *archive.Package) (*ooxml.TreeNode, error) {
	stylesData, err := z.Read("styles.xml")
	if err != nil {
		return nil, nil
	}
	st, _ := ooxml.ParseTreeCtx(ctx, decodeXMLCharset(stylesData))
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	return st, nil
}

// odfCollectNotes extracts note/annotation nodes from a subtree in document
// order (matching parseODF's trailing appendODFNotes).
func odfCollectNotes(sub *ooxml.TreeNode) []*Node {
	tmp := &Document{Schema: SchemaVersion}
	tmp.newRoot()
	appendODFNotes(tmp, &ooxml.TreeNode{Children: []*ooxml.TreeNode{sub}})
	out := make([]*Node, 0, len(tmp.Nodes)-1)
	for _, n := range tmp.Nodes[1:] {
		out = append(out, n)
	}
	return out
}

// streamODFHead consumes document-content head elements into head until the
// office:body start element is reached, returning that element.
func streamODFHead(ctx context.Context, dec *xml.Decoder, head *ooxml.TreeNode) (*xml.StartElement, error) {
	depth := 0 // 0 before root start, 1 inside the document root
	for {
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		tok, err := dec.Token()
		if err != nil {
			if cerr := ctxErr(ctx); cerr != nil {
				return nil, cerr
			}
			if isStreamSizeCapError(err) {
				return nil, err
			}
			return nil, nil // tolerate truncation: no body found
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if depth == 0 {
				depth = 1 // document root element
				continue
			}
			if t.Name.Local == "body" {
				return &t, nil
			}
			node, err := ooxml.ReadSubtreeCtx(ctx, dec, t)
			if err != nil {
				if cerr := ctxErr(ctx); cerr != nil {
					return nil, cerr
				}
				if isStreamSizeCapError(err) {
					return nil, err
				}
				return nil, nil
			}
			head.Children = append(head.Children, node)
		case xml.EndElement:
			if depth == 1 {
				return nil, nil
			}
		}
	}
}

// streamODFFindChild scans tokens until a direct child of the current element
// with the given local name starts (skipping sibling subtrees).
func streamODFFindChild(ctx context.Context, dec *xml.Decoder, name string) (*xml.StartElement, error) {
	for {
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		tok, err := dec.Token()
		if err != nil {
			if cerr := ctxErr(ctx); cerr != nil {
				return nil, cerr
			}
			if isStreamSizeCapError(err) {
				return nil, err
			}
			return nil, nil
		}
		switch t := tok.(type) {
		case xml.EndElement:
			return nil, nil
		case xml.StartElement:
			if t.Name.Local == name {
				return &t, nil
			}
			if _, err := ooxml.ReadSubtreeCtx(ctx, dec, t); err != nil {
				if cerr := ctxErr(ctx); cerr != nil {
					return nil, cerr
				}
				if isStreamSizeCapError(err) {
					return nil, err
				}
				return nil, nil
			}
		}
	}
}

// streamODFChildren streams direct children of the current element (already
// entered) to fn until its end element.
func streamODFChildren(ctx context.Context, dec *xml.Decoder, fn func(*ooxml.TreeNode) error) error {
	for {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		tok, err := dec.Token()
		if err != nil {
			if cerr := ctxErr(ctx); cerr != nil {
				return cerr
			}
			if isStreamSizeCapError(err) {
				return err
			}
			return nil // tolerate truncation like ParseTreeCtx
		}
		switch t := tok.(type) {
		case xml.EndElement:
			return nil
		case xml.StartElement:
			sub, readErr := ooxml.ReadSubtreeCtx(ctx, dec, t)
			if readErr != nil {
				if cerr := ctxErr(ctx); cerr != nil {
					return cerr
				}
				if isStreamSizeCapError(readErr) {
					return readErr
				}
			}
			if err := fn(sub); err != nil {
				return err
			}
			if readErr != nil {
				return nil // truncated subtree: stop like a partial tree
			}
		}
	}
}

// openODFContentStream opens content.xml as a streaming reader, stripping a
// UTF-8 BOM and falling back to full decode for UTF-16 input.
func openODFContentStream(z *archive.Package) (io.ReadCloser, error) {
	rc, err := z.OpenPart("content.xml")
	if err != nil {
		return nil, fmt.Errorf("odf: read content.xml: %w", err)
	}
	br := bufio.NewReader(rc)
	head, _ := br.Peek(3)
	if len(head) >= 2 && ((head[0] == 0xFF && head[1] == 0xFE) || (head[0] == 0xFE && head[1] == 0xFF)) {
		rc.Close()
		data, err := z.Read("content.xml")
		if err != nil {
			return nil, fmt.Errorf("odf: read content.xml: %w", err)
		}
		return io.NopCloser(bytes.NewReader(decodeXMLCharset(data))), nil
	}
	if len(head) == 3 && head[0] == 0xEF && head[1] == 0xBB && head[2] == 0xBF {
		if _, err := br.Discard(3); err != nil {
			rc.Close()
			return nil, err
		}
	}
	return &odfStreamReader{Reader: br, Closer: rc}, nil
}

type odfStreamReader struct {
	io.Reader
	io.Closer
}
