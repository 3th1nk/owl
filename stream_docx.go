package owl

// Incremental DOCX block streaming: walks word/document.xml token by token,
// materializes one top-level body block at a time and projects it into a
// standalone single-block IR document. Consecutive list items share one list
// container (matching Parse); furniture and note parts follow the body blocks.
// Input bytes are still read in full (Source contract).

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/3th1nk/owl/internal/detect"
	"github.com/3th1nk/owl/internal/ooxml"
	"github.com/3th1nk/owl/internal/ooxml/docx"
)

// DOCXBlock is one block emitted by StreamDOCX. Number is the 1-based emission
// order; Document is a standalone IR document whose root holds the block's
// projected nodes (a paragraph, table or list container; trailing furniture
// and note nodes each arrive as one block). Consecutive list items are grouped
// in one GroupList container document, matching Parse's root child.
type DOCXBlock struct {
	Number   int       `json:"number"`
	Document *Document `json:"document"`
}

// StreamDOCX parses a DOCX document block by block in document order, calling
// yield with a standalone single-block IR document per body block, followed
// by header/footer/comment/footnote nodes. One block is held back so a
// terminal truncation diagnostic can attach to the last document: each yield
// receives the previous block, the final block is delivered when the stream
// ends, and an error returned by yield surfaces while the next block is
// produced or at the final flush; it stops the stream and is returned
// unchanged. Only DOCX input (including password-encrypted OOXML) is
// supported; other formats return ErrUnsupported.
// Each block document carries its own Media slice (repeated images in
// different blocks are not deduplicated across documents). Options (media
// store, password) behave as in Parse.
func StreamDOCX(ctx context.Context, src *Source, yield func(DOCXBlock) error, opts ...Option) error {
	if src == nil {
		return ErrEmptySource
	}
	if yield == nil {
		return fmt.Errorf("owl: StreamDOCX: nil yield callback")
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
	data, err = prepareEncryptedOOXML(data, o.password)
	if err != nil {
		return err
	}
	if Format(detect.Sniff(src.Name, data)) != FormatDOCX {
		return fmt.Errorf("%w: StreamDOCX supports DOCX input only", ErrUnsupported)
	}
	pkg, err := ooxml.Open(data, ooxml.DefaultLimits())
	if err != nil {
		return err
	}
	src.MIME = mimeOf(FormatDOCX)

	em := &docxBlockEmitter{ctx: ctx, src: src, store: o.store, pkg: pkg, yield: yield}
	meta, _, err := docx.ReadStream(ctx, pkg, func(index int, b docx.Block, styles *docx.Styles) error {
		return em.bodyBlock(index, b, styles)
	})
	if err != nil {
		return err
	}
	if err := em.flushList(); err != nil {
		return err
	}
	for _, text := range meta.Headers {
		if err := em.auxNode("header", text); err != nil {
			return err
		}
	}
	for _, text := range meta.Footers {
		if err := em.auxNode("footer", text); err != nil {
			return err
		}
	}
	for _, text := range meta.Comments {
		if err := em.auxNode("comment", text); err != nil {
			return err
		}
	}
	for _, text := range meta.Footnotes {
		if err := em.auxNode("footnote", text); err != nil {
			return err
		}
	}
	return em.finish(meta.Truncated)
}

// docxBlockEmitter projects streamed DOCX blocks into standalone documents and
// buffers consecutive list items so they share one GroupList container. One
// block is held pending so a terminal truncation diagnostic can attach to the
// last emitted document without a separate diagnostic-only block.
type docxBlockEmitter struct {
	ctx   context.Context
	src   *Source
	store ResourceStore
	pkg   *ooxml.Package
	yield func(DOCXBlock) error
	num   int

	listProj    *docxProjector
	listOrdered bool
	pending     *Document
}

// newBlockDoc creates an empty standalone IR document for one block.
func (em *docxBlockEmitter) newBlockDoc() *Document {
	doc := &Document{Schema: SchemaVersion, Format: FormatDOCX}
	doc.Source = *em.src
	doc.newRoot()
	return doc
}

func (em *docxBlockEmitter) newProjector(doc *Document) *docxProjector {
	return &docxProjector{doc: doc, ctx: em.ctx, store: em.store, pkg: em.pkg, media: map[string]int{}}
}

// isListPara mirrors docxProjector.para's dispatch to determine whether the
// paragraph projects into a list container.
func isListPara(p *docx.Para, styles *docx.Styles) bool {
	text := strings.TrimSpace(p.Text)
	if text == "" && len(p.Images) == 0 {
		return false
	}
	if styles.OutlineLevel(p.StyleID) >= 0 {
		return false
	}
	return p.IsListItem()
}

// bodyBlock projects one streamed body block, grouping consecutive list items.
func (em *docxBlockEmitter) bodyBlock(index int, b docx.Block, styles *docx.Styles) error {
	if err := ctxErr(em.ctx); err != nil {
		return err
	}
	if b.Para != nil && isListPara(b.Para, styles) {
		ordered := b.Para.Marker != ""
		if em.listProj != nil && em.listOrdered != ordered {
			if err := em.flushList(); err != nil {
				return err
			}
		}
		if em.listProj == nil {
			doc := em.newBlockDoc()
			em.listProj = &docxProjector{doc: doc, styles: styles, ctx: em.ctx, store: em.store, pkg: em.pkg, media: map[string]int{}}
			em.listProj.para(b.Para, index)
			em.listOrdered = ordered
			return nil
		}
		em.listProj.para(b.Para, index)
		return nil
	}
	if err := em.flushList(); err != nil {
		return err
	}
	doc := em.newBlockDoc()
	pj := &docxProjector{doc: doc, styles: styles, ctx: em.ctx, store: em.store, pkg: em.pkg, media: map[string]int{}}
	switch {
	case b.Para != nil:
		pj.para(b.Para, index)
	case b.Table != nil:
		pj.table(b.Table, index)
	}
	if len(doc.Node(doc.Root).Children) == 0 {
		return nil // skipped empty block
	}
	return em.emit(doc)
}

// flushList emits the buffered list container document, if any.
func (em *docxBlockEmitter) flushList() error {
	if em.listProj == nil {
		return nil
	}
	doc := em.listProj.doc
	em.listProj = nil
	return em.emit(doc)
}

// auxNode emits one header/footer/comment/footnote node as a block document.
func (em *docxBlockEmitter) auxNode(kind, text string) error {
	doc := em.newBlockDoc()
	pj := em.newProjector(doc)
	switch kind {
	case "header", "footer":
		pj.furniture([]string{text}, kind)
	default:
		pj.notes([]string{text}, kind)
	}
	return em.emit(doc)
}

func (em *docxBlockEmitter) emit(doc *Document) error {
	if err := em.yieldPending(); err != nil {
		return err
	}
	em.pending = doc
	return nil
}

func (em *docxBlockEmitter) yieldPending() error {
	if em.pending == nil {
		return nil
	}
	doc := em.pending
	em.pending = nil
	if err := ctxErr(em.ctx); err != nil {
		return err
	}
	em.num++
	return em.yield(DOCXBlock{Number: em.num, Document: doc})
}

// finish flushes the pending block and attaches the truncation diagnostic to
// it when malformed/truncated XML stopped the walk early.
func (em *docxBlockEmitter) finish(truncated bool) error {
	if truncated && em.pending != nil {
		em.pending.Diagnostics = append(em.pending.Diagnostics, Diagnostic{
			Code:     "docx.truncated",
			Severity: SeverityWarning,
			Message:  "word/document.xml truncated; later blocks were skipped",
		})
	}
	return em.yieldPending()
}
