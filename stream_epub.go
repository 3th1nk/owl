package owl

// Incremental EPUB chapter streaming: parses container/OPF once and projects
// one spine chapter at a time into a standalone single-chapter IR document.
// The first chapter carries the book title node (matching Parse's reading
// order); every chapter document carries epub.title on its root attrs. Input
// bytes are still read in full (Source contract).

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/3th1nk/owl/internal/detect"
)

// EPUBChapter is one chapter emitted by StreamEPUB. Number is the 1-based
// reading-order chapter number; ID is the spine item idref, Path the chapter's
// package path. Document is a standalone IR document whose root holds the
// chapter's GroupChapter container (matching Parse's chapter subtree) and any
// chapter notes; the first chapter also carries the book title node, matching
// the leading title node of Parse.
type EPUBChapter struct {
	Number   int       `json:"number"`
	ID       string    `json:"id,omitempty"`
	Path     string    `json:"path,omitempty"`
	Document *Document `json:"document"`
}

// StreamEPUB parses an EPUB book chapter by chapter in reading order,
// calling yield for each readable spine chapter with a standalone IR
// document. Returning a non-nil error from yield stops the stream and is
// returned unchanged. Only EPUB input is supported; other formats return
// ErrUnsupported. Options (media store) behave as in Parse.
func StreamEPUB(ctx context.Context, src *Source, yield func(EPUBChapter) error, opts ...Option) error {
	if src == nil {
		return ErrEmptySource
	}
	if yield == nil {
		return fmt.Errorf("owl: StreamEPUB: nil yield callback")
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
	if Format(detect.Sniff(src.Name, data)) != FormatEPUB {
		return fmt.Errorf("%w: StreamEPUB supports EPUB input only", ErrUnsupported)
	}
	book, err := openEPUBBook(data)
	if err != nil {
		return err
	}
	src.MIME = mimeOf(FormatEPUB)
	chapterNo := 0
	err = book.forEachChapter(ctx, func(ch *epubChapterData) error {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		chapterNo++
		doc := &Document{Schema: SchemaVersion, Root: 0, Format: FormatEPUB}
		doc.Source = *src
		doc.newRoot()
		if title := book.pkg.Title; title != "" {
			root := doc.Node(doc.Root)
			root.Attrs = Attrs{"epub.title": title}
			if chapterNo == 1 {
				id := doc.NewNode()
				n := doc.Node(id)
				n.Layer = LayerBody
				n.Type = LabelTitle
				n.Level = 1
				n.Text = title
				doc.AddChild(doc.Root, id)
			}
		}
		groupID := doc.NewNode()
		g := doc.Node(groupID)
		g.Layer = LayerBody
		g.Type = LabelGroup
		g.Group = &Group{Kind: GroupChapter, Label: epubChapterLabel(ch)}
		doc.AddChild(doc.Root, groupID)
		if err := projectEPUBChapter(ctx, doc, book, ch, o, groupID); err != nil {
			return err
		}
		if err := ctxErr(ctx); err != nil {
			return err
		}
		return yield(EPUBChapter{Number: chapterNo, ID: ch.id, Path: ch.path, Document: doc})
	})
	if err != nil {
		return err
	}
	return nil
}
