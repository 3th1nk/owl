package owl

// Incremental OFD page streaming: walks the OFD package structure once and
// yields one standalone single-page IR document per readable page in document
// order. Input bytes are still read in full (Source contract).

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/3th1nk/owl/internal/detect"
)

// OFDPage is one page emitted by StreamOFD. Number is the 1-based page number
// in document order; Document is a standalone single-page IR document whose
// Pages holds the page's own size fact.
type OFDPage struct {
	Number   int       `json:"number"`
	Width    float64   `json:"width"`
	Height   float64   `json:"height"`
	Document *Document `json:"document"`
}

// StreamOFD parses an OFD document page by page, calling yield for each
// readable page in document order with a standalone single-page IR document.
// Returning a non-nil error from yield stops the stream and is returned
// unchanged. Only OFD input is supported; other formats return ErrUnsupported.
// Options (media store) behave as in Parse.
func StreamOFD(ctx context.Context, src *Source, yield func(OFDPage) error, opts ...Option) error {
	if src == nil {
		return ErrEmptySource
	}
	if yield == nil {
		return fmt.Errorf("owl: StreamOFD: nil yield callback")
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
	if Format(detect.Sniff(src.Name, data)) != FormatOFD {
		return fmt.Errorf("%w: StreamOFD supports OFD input only", ErrUnsupported)
	}
	src.MIME = mimeOf(FormatOFD)
	return walkOFDPages(ctx, data, func(pg *ofdPageData) error {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		doc := &Document{Schema: SchemaVersion, Root: 0, Format: FormatOFD}
		doc.Source = *src
		doc.newRoot()
		doc.Pages = []Page{pg.size}
		ofdProjectPage(doc, ctx, o.store, pg.z, map[string]int{}, pg.resources, pg.pageNo, pg.items, pg.images, pg.axisLines)
		if err := ctxErr(ctx); err != nil {
			return err
		}
		return yield(OFDPage{Number: pg.pageNo, Width: pg.size.Width, Height: pg.size.Height, Document: doc})
	})
}
