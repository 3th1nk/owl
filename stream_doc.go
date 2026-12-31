package owl

// Incremental legacy DOC (Word 97-2003 / Word 6-95) block streaming: parses
// the WordDocument/table/Data streams once and yields one standalone
// single-block IR document per body block, then furniture and note nodes.
// Input bytes are still read in full (Source contract).

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/3th1nk/owl/internal/detect"
	docbin "github.com/3th1nk/owl/internal/doc"
)

// DOCBlock is one block emitted by StreamDOC. Number is the 1-based emission
// order; Document is a standalone IR document holding the projected nodes of
// one body block (consecutive list items share one GroupList container
// document, matching Parse) or a trailing furniture/note node.
type DOCBlock struct {
	Number   int       `json:"number"`
	Document *Document `json:"document"`
}

// StreamDOC parses a legacy DOC document block by block in document order,
// calling yield with a standalone single-block IR document per body block,
// followed by header/footer/comment-like note nodes (footnotes, endnotes and
// tracked-change spans). Returning a non-nil error from yield stops the stream
// and is returned unchanged. Only DOC input (Word 97-2003 and Word 6/95,
// including password-protected files via WithPassword) is supported; other
// formats return ErrUnsupported. Each block document carries its own Media
// slice; Options (media store, password) behave as in Parse.
func StreamDOC(ctx context.Context, src *Source, yield func(DOCBlock) error, opts ...Option) error {
	if src == nil {
		return ErrEmptySource
	}
	if yield == nil {
		return fmt.Errorf("owl: StreamDOC: nil yield callback")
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
	if Format(detect.Sniff(src.Name, data)) != FormatDOC {
		return fmt.Errorf("%w: StreamDOC supports DOC input only", ErrUnsupported)
	}
	wd, table, dataStream, simple, err := openDOCStreams(data, o.password)
	if err != nil {
		return err
	}
	src.MIME = mimeOf(FormatDOC)
	em := &docStreamEmitter{ctx: ctx, src: src, store: o.store, yield: yield}
	if simple {
		return docbin.StreamSimple(ctx, wd, em.project)
	}
	streamer, meta, err := docbin.NewStreamer(ctx, wd, table, dataStream)
	if err != nil {
		return err
	}
	em.meta = meta
	if err := streamer.Run(em.project); err != nil {
		return err
	}
	if err := em.flushList(); err != nil {
		return err
	}
	return em.emitAux(meta)
}

// docStreamEmitter projects streamed DOC blocks into standalone documents.
type docStreamEmitter struct {
	ctx      context.Context
	src      *Source
	store    ResourceStore
	yield    func(DOCBlock) error
	meta     *docbin.Result
	num      int
	blockSeq int
	mediaSeq int

	listDoc     *Document
	listProj    *docProjector
	listOrdered bool
}

func (em *docStreamEmitter) newBlockDoc() *Document {
	doc := &Document{Schema: SchemaVersion, Format: FormatDOC}
	doc.Source = *em.src
	doc.newRoot()
	if em.meta != nil {
		setDOCRevisionAttrs(doc, em.meta.Revisions)
	}
	return doc
}

func (em *docStreamEmitter) newProjector(doc *Document) *docProjector {
	return &docProjector{ctx: em.ctx, doc: doc, store: em.store, blockSeq: em.blockSeq, mediaBase: em.mediaSeq}
}

// project receives one streamed DOC body block.
func (em *docStreamEmitter) project(b docbin.Block) error {
	if err := ctxErr(em.ctx); err != nil {
		return err
	}
	if b.List != nil {
		ordered := b.List.Ordered
		if em.listProj != nil && em.listOrdered != ordered {
			if err := em.flushList(); err != nil {
				return err
			}
		}
		if em.listProj == nil {
			doc := em.newBlockDoc()
			pj := em.newProjector(doc)
			if err := pj.projectBlock(b); err != nil {
				return err
			}
			em.listDoc, em.listProj, em.listOrdered = doc, pj, ordered
			em.blockSeq = pj.blockSeq
			return nil
		}
		if err := em.listProj.projectBlock(b); err != nil {
			return err
		}
		em.blockSeq = em.listProj.blockSeq
		return nil
	}
	if err := em.flushList(); err != nil {
		return err
	}
	doc := em.newBlockDoc()
	pj := em.newProjector(doc)
	if err := pj.projectBlock(b); err != nil {
		return err
	}
	if len(doc.Node(doc.Root).Children) == 0 {
		return nil
	}
	em.blockSeq = pj.blockSeq
	em.mediaSeq += len(doc.Media)
	return em.emit(doc)
}

func (em *docStreamEmitter) flushList() error {
	if em.listProj == nil {
		return nil
	}
	doc := em.listDoc
	em.listDoc, em.listProj = nil, nil
	em.mediaSeq += len(doc.Media)
	return em.emit(doc)
}

func (em *docStreamEmitter) emit(doc *Document) error {
	if err := ctxErr(em.ctx); err != nil {
		return err
	}
	em.num++
	return em.yield(DOCBlock{Number: em.num, Document: doc})
}

func (em *docStreamEmitter) emitAux(meta *docbin.Result) error {
	for _, text := range meta.Headers {
		doc := em.newBlockDoc()
		docFurniture(doc, text, "header")
		if err := em.emit(doc); err != nil {
			return err
		}
	}
	for _, text := range meta.Footers {
		doc := em.newBlockDoc()
		docFurniture(doc, text, "footer")
		if err := em.emit(doc); err != nil {
			return err
		}
	}
	for _, text := range meta.Footnotes {
		doc := em.newBlockDoc()
		pj := em.newProjector(doc)
		pj.footnote(text)
		em.blockSeq = pj.blockSeq
		if err := em.emit(doc); err != nil {
			return err
		}
	}
	for _, r := range meta.Revisions {
		doc := em.newBlockDoc()
		addDOCRevisionNodes(doc, []docbin.RevisionSpan{r})
		if err := em.emit(doc); err != nil {
			return err
		}
	}
	return nil
}
