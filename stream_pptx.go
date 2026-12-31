package owl

// Incremental PPTX slide streaming: opens the package once and projects one
// slide at a time into a standalone single-slide IR document, yielding it
// before the next slide is read. Slides are independent parts, so per-slide
// output matches Parse's slide subtree exactly (shared notesSlide dedup state
// is kept across slides). Input bytes are still read in full (Source contract).

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/3th1nk/owl/internal/detect"
	"github.com/3th1nk/owl/internal/ooxml"
	"github.com/3th1nk/owl/internal/ooxml/encrypt"
	"github.com/3th1nk/owl/internal/ooxml/pptx"
)

// PPTXSlide is one slide emitted by StreamPPTX. Number is the 1-based slide
// number; Document is a standalone single-slide IR document whose root holds
// the slide's GroupSlide node (matching Parse's slide subtree) and whose Pages
// carries the slide canvas size when p:sldSz is present.
type PPTXSlide struct {
	Number   int       `json:"number"`
	Width    float64   `json:"width,omitempty"`
	Height   float64   `json:"height,omitempty"`
	Document *Document `json:"document"`
}

// StreamPPTX parses a presentation slide by slide, calling yield for each
// slide in presentation order with a standalone single-slide IR document.
// Returning a non-nil error from yield stops the stream and is returned
// unchanged. Only PPTX input (including password-encrypted OOXML) is
// supported; other formats return ErrUnsupported. Options (media store,
// password) behave as in Parse.
func StreamPPTX(ctx context.Context, src *Source, yield func(PPTXSlide) error, opts ...Option) error {
	if src == nil {
		return ErrEmptySource
	}
	if yield == nil {
		return fmt.Errorf("owl: StreamPPTX: nil yield callback")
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
	if detect.IsEncryptedOOXML(data) {
		if o.password == "" {
			return ErrPasswordRequired
		}
		var clear []byte
		if clear, err = encrypt.Decrypt(data, o.password); err != nil {
			return fmt.Errorf("%w: %v", ErrPasswordRequired, err)
		}
		data = clear
	}
	if Format(detect.Sniff(src.Name, data)) != FormatPPTX {
		return fmt.Errorf("%w: StreamPPTX supports PPTX input only", ErrUnsupported)
	}
	pkg, err := ooxml.Open(data, ooxml.DefaultLimits())
	if err != nil {
		return err
	}
	paths, err := pptx.Read(pkg)
	if err != nil {
		return err
	}
	w, h, hasSize := pptx.SlideSize(pkg)
	src.MIME = mimeOf(FormatPPTX)
	seenNotes := map[string]bool{}
	for i, path := range paths {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		doc := &Document{Schema: SchemaVersion, Root: 0, Format: FormatPPTX}
		doc.Source = *src
		doc.newRoot()
		if hasSize {
			doc.Pages = []Page{{Width: w, Height: h}}
		}
		if err := projectPPTXSlide(ctx, doc, pkg, path, i+1, o, seenNotes); err != nil {
			return err
		}
		if err := ctxErr(ctx); err != nil {
			return err
		}
		slide := PPTXSlide{Number: i + 1, Document: doc}
		if hasSize {
			slide.Width, slide.Height = w, h
		}
		if err := yield(slide); err != nil {
			return err
		}
	}
	return nil
}
