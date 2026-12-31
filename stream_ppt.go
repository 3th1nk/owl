package owl

// Incremental legacy PowerPoint (PPT 97-2003) slide streaming: opens the CFB,
// parses slides once, then projects one slide at a time into a standalone
// single-slide IR document. Input bytes are still read in full (Source
// contract).

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/3th1nk/owl/internal/detect"
)

// PPTSlide is one slide emitted by StreamPPT. Number is the 1-based slide
// number; Document is a standalone single-slide IR document whose root holds
// the slide's GroupSlide node matching Parse's slide subtree.
type PPTSlide struct {
	Number   int       `json:"number"`
	Document *Document `json:"document"`
}

// StreamPPT parses a legacy PPT presentation slide by slide, calling yield for
// each slide in presentation order with a standalone single-slide IR document.
// Returning a non-nil error from yield stops the stream and is returned
// unchanged. Only PPT (97-2003 binary, including password-protected files via
// WithPassword) is supported; other formats return ErrUnsupported. Options
// (media store, password) behave as in Parse.
func StreamPPT(ctx context.Context, src *Source, yield func(PPTSlide) error, opts ...Option) error {
	if src == nil {
		return ErrEmptySource
	}
	if yield == nil {
		return fmt.Errorf("owl: StreamPPT: nil yield callback")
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
	if Format(detect.Sniff(src.Name, data)) != FormatPPT {
		return fmt.Errorf("%w: StreamPPT supports PPT input only", ErrUnsupported)
	}
	src.MIME = mimeOf(FormatPPT)
	slides, err := parsePPTSlides(ctx, data, o.password)
	if err != nil {
		return err
	}
	for i, sl := range slides {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		doc := &Document{Schema: SchemaVersion, Root: 0, Format: FormatPPT}
		doc.Source = *src
		doc.newRoot()
		pj := &pptProjector{doc: doc, ctx: ctx, store: o.store}
		if err := pj.projectSlide(i+1, sl); err != nil {
			return err
		}
		if err := ctxErr(ctx); err != nil {
			return err
		}
		if err := yield(PPTSlide{Number: i + 1, Document: doc}); err != nil {
			return err
		}
	}
	return nil
}
