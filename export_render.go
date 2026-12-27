package owl

// Public page rendering: rasterizes PDF pages to bitmaps (wrapper around
// internal/pdf/raster; object-layer types are not exposed). Rendered at
// OCR-grade fidelity -- content stays complete and readable (text, graphics,
// images, gradients, annotations; zero failures across pdf.js full-page corpus
// renders), with calibrated color management (CIE-based dictionaries and ICC
// matrix/TRC profiles convert through Bradford-adapted sRGB; other ICC classes
// map by component count). Input is re-parsed independently of the Document returned
// by Parse (does not extend its memory lifetime). Rendering returns pixels only;
// the encoding format (PNG/JPEG/WebP...) is chosen by the caller.

import (
	"context"
	"fmt"
	"image"

	"github.com/3th1nk/owl/internal/pdf/raster"
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// RenderPageResult is the single-page render result.
type RenderPageResult struct {
	// Image is an opaque white-background bitmap (top-left origin).
	Image *image.RGBA
	// PageW/PageH are the displayed page dimensions in pt (after /CropBox
	// clipping and /Rotate normalization); pixel-to-pt conversion =
	// px * PageW / Image bounds width.
	PageW float64
	PageH float64
	// Rotate is the displayed page rotation (0/90/180/270), already applied to Image.
	Rotate int
}

// RenderPage rasterizes the given page (1-based) of a PDF document to a bitmap.
// data is the full PDF file bytes; resolution is controlled by WithRenderDPI
// (default 200); encrypted documents use WithPassword. Rendering has two steps,
// parse and rasterize, with time growing linearly with page complexity and DPI.
func RenderPage(ctx context.Context, data []byte, page int, opts ...Option) (*RenderPageResult, error) {
	if len(data) == 0 {
		return nil, ErrEmptySource
	}
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	pdf, err := syntax.OpenWithContext(ctx, data, syntax.DefaultLimits(), o.password)
	if err != nil {
		return nil, err
	}
	root := pdf.Root()
	if root == nil {
		return nil, fmt.Errorf("render: missing document catalog")
	}
	pagesDict, ok := pdf.Resolve(root.Get("Pages")).(*syntax.Dict)
	if !ok {
		return nil, fmt.Errorf("render: missing page tree")
	}
	pages := collectPages(pdf, pagesDict, 0)
	if page < 1 || page > len(pages) {
		return nil, fmt.Errorf("render: page %d out of range (document has %d pages)", page, len(pages))
	}
	pg, err := raster.RenderPage(pdf, pages[page-1], raster.Options{
		DPI:     o.renderDPI,
		Context: pdf.Context(),
	})
	if err != nil {
		return nil, err
	}
	if pg == nil || pg.Image == nil {
		return nil, fmt.Errorf("render: page produced no bitmap")
	}
	return &RenderPageResult{
		Image:  pg.Image,
		PageW:  pg.PageW,
		PageH:  pg.PageH,
		Rotate: pg.Rotate,
	}, nil
}
