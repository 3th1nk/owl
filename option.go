package owl

import (
	"context"
	"io"
	"os"
	"path/filepath"
)

// Option is an option for Parse.
type Option func(*options)

// RTL dst order handling: for one-code-point ToUnicode dst entries (multiple
// strings) such as Arabic ligatures, PDF generators follow two conventions
// that cannot be determined statically.
type options struct {
	ocr        OCR
	layout     LayoutEngine      // layout detection engine (scanned-page region routing and reading order)
	formula    FormulaRecognizer // formula recognition engine (layout display_formula regions)
	password   string            // password for encrypted documents
	rtlDstMode string            // RTL ligature dst order: "visual" (default) | "logical"; empty string means default
	store      ResourceStore     // external storage for media binaries; when nil, Media.Ref keeps the package-internal path
	noAltText  bool              // disable body-text projection of Tagged PDF /Alt alt text (enabled by default)
	pdfMedia   bool              // extract PDF embedded images (requires store; disabled by default)
	mediaDir   string            // media root: library-managed per-document isolated subdirectories
	pages      string            // PDF page selection expression ("1,3-5"; empty = all pages)
	renderDPI  float64           // render DPI for rasterizing PDF scanned pages for OCR (0 = default 200)

	diags *diagnosticSink // parse-event sink, wired by Parse into Document.Diagnostics
	debug *debugTrace     // optional layout-geometry trace for the debug view (nil = no collection)

	recursion *recursionState // attachment recursive-parse state shared across nested parses; nil = disabled (attachments stay media)

	mediaSource        func(ref string) ([]byte, error) // export direction: fetch media bytes by Media.Ref; nil = read from disk path
	pdfFontPath        string                           // CJK embedded font for PDF export (TrueType path)
	pdfFontBoldPath    string                           // CJK bold variant for PDF export (empty = bold CJK falls back to the regular font)
	gfmTables          bool                             // export direction: Markdown simple tables render as GFM pipe tables (default: HTML-in-Markdown)
	noPDFRepeatHeaders bool                             // PDF reflow: disable repeating table header rows across page breaks (default: repeat)
}

// WithGFMTables renders Markdown tables as GFM pipe tables when the table is
// plain (no spans, no nested tables); complex tables keep the HTML-in-Markdown
// form. Off by default: pipe tables force a synthetic header on headerless
// tables and escape cell text, which measurably lowers table TEDS against the
// HTML convention; opt in when Markdown readability outweighs fidelity.
func WithGFMTables(enabled bool) Option {
	return func(o *options) { o.gfmTables = enabled }
}

// LayoutRegion is a region detected by the layout model. Box is in source-image
// pixel coordinates (x1,y1,x2,y2); OrderA/OrderB are the dual reading-order keys
// (A ascending, B descending lexicographic). Poly holds the quadrilateral
// corners for models that predict quads (same coordinate system as Box; Box is
// its AABB); the zero value means the model predicts axis-aligned boxes.
type LayoutRegion struct {
	Class  string
	Score  float64
	Box    [4]float64
	OrderA float64
	OrderB float64
	Poly   [4][2]float64
}

// LayoutEngine is the layout detection engine interface, implemented by the
// optional ocr subpackage (PP-DocLayoutV2 by default; the loaded generation
// follows the manifest in the model directory). When injected together with
// OCR (owl.WithLayout), scanned pages are assembled by region.
type LayoutEngine interface {
	// RecognizeLayoutPage detects layout regions of a full-page image. rgb is
	// 8-bit RGB, row-major H*W*3; coordinates use the same pixel coordinate
	// system as w/h. ctx may be nil; when canceled, the engine returns a
	// context error instead of running the inference.
	RecognizeLayoutPage(ctx context.Context, w, h int, rgb []uint8) ([]LayoutRegion, error)
}

// WithLayout injects the layout detection engine (scanned-page region routing,
// heading signals, and reading order).
func WithLayout(le LayoutEngine) Option {
	return func(o *options) { o.layout = le }
}

// LayoutTableCell is a logical cell recognized from a layout table region
// (0-based origin, span >= 1).
type LayoutTableCell struct {
	Row, Col         int
	RowSpan, ColSpan int
	Text             string
}

// TableRecognizer is the optional table structure recognition capability:
// after the layout model bounds a table region, the cropped region image goes
// to the table structure model (SLANet) to produce a logical grid. lines are
// OCR lines falling inside the region (image pixel coordinates), used for cell
// text matching. Implemented by ocr.Engine; the parse pipeline asserts this
// optional interface.
type TableRecognizer interface {
	RecognizeTableRegion(w, h int, rgb []uint8, box [4]float64, lines []OCRLine) ([]LayoutTableCell, error)
}

// FormulaRecognizer is the optional formula recognition capability: after the
// layout model bounds a display_formula region, the cropped region image goes
// to the formula recognition model (PP-FormulaNet) to produce LaTeX. Implemented
// by ocr.Engine (configured via owl.WithFormulaModelDir); the parse pipeline
// asserts this optional interface. rgb is 8-bit RGB, row-major H*W*3; box is the
// region's pixel coordinates in the original image.
type FormulaRecognizer interface {
	RecognizeFormulaRegion(w, h int, rgb []uint8, box [4]float64) (string, error)
}

// TextRegionRecognizer is the optional region text recognition capability:
// after the layout model bounds an inline_formula region, the region is
// recognized for text again to locate the character range of the formula in
// the line text (replacing that span with the formula LaTeX). Implemented by
// ocr.Engine; the parse pipeline asserts this optional interface -- when not
// injected, inline formulas degrade to no replacement (original OCR text kept).
// rgb and box follow FormulaRecognizer.
type TextRegionRecognizer interface {
	RecognizeTextRegion(w, h int, rgb []uint8, box [4]float64) (string, error)
}

// WithFormula injects the formula recognition engine (layout display_formula
// region -> LaTeX).
func WithFormula(fr FormulaRecognizer) Option {
	return func(o *options) { o.formula = fr }
}

// RTL dst order mode constants for WithRTLDstOrder.
const (
	// RTLDstVisual is the default mode: dst is processed in visual order; when
	// an RTL line is reversed, characters inside a dst span are reversed too
	// (following poppler).
	RTLDstVisual = "visual"
	// RTLDstLogical outputs dst spans directly in logical order (following
	// PDFBox/Docling and the normative convention of ISO 32000 9.10.3; fixes
	// reversed lam-alef ligatures).
	RTLDstLogical = "logical"
)

// WithRTLDstOrder specifies the ordering convention for one-code-point
// ToUnicode dst entries such as RTL ligatures. Generator divergence cannot be
// determined statically from the document: mainstream renderers
// (poppler/MuPDF/PDFium/pdf.js) reverse in visual order, while PDFBox/Docling
// output dst directly (normative logical order). Default is visual.
func WithRTLDstOrder(mode string) Option {
	return func(o *options) { o.rtlDstMode = mode }
}

// WithResourceStore sets external storage for media binaries: DOCX/PPTX image
// parts are written to store, then Media.Ref is backfilled with the reference
// name returned by store (and Name/MIME/Size/SHA256 are filled in); when unset,
// Media.Ref keeps the package-internal part path. This is an advanced escape
// hatch: naming and multi-document isolation are the implementer's
// responsibility (concurrently parsing multiple documents sharing one store
// must bucket by document or use content addressing). In most cases
// WithMediaDir suffices; the library manages subdirectories.
func WithResourceStore(store ResourceStore) Option {
	return func(o *options) { o.store = store }
}

// WithPDFRepeatTableHeaders controls whether PDF reflow repeats a table's
// header rows at the top of each continuation page when the table splits
// across pages. Enabled by default, matching document engines (Word tblHeader,
// HTML thead printing, Typst/pdfmake); disable for strict single-pass layout.
func WithPDFRepeatTableHeaders(enabled bool) Option {
	return func(o *options) { o.noPDFRepeatHeaders = !enabled }
}

// WithPDFFont sets the CJK embedded font for PDF export (a single TrueType
// font file path): required when the document contains non-Latin text,
// otherwise export fails. Export embeds a dense subset of the used glyphs
// (including composite glyph dependencies, rebuilding cmap/metrics; fonts
// without a glyf table fall back to full-font embedding). Latin text uses
// base14 standard fonts with zero embedding.
func WithPDFFont(path string) Option {
	return func(o *options) { o.pdfFontPath = path }
}

// WithPDFFontBold sets the CJK bold variant for PDF export (a TrueType font
// file path): bold CJK text (headings, emphasized runs) uses this font as a
// separate subset (/F5). Width measurement stays on the regular font (same
// family variants share advance widths); without this option bold CJK falls
// back to the regular font.
func WithPDFFontBold(path string) Option {
	return func(o *options) { o.pdfFontBoldPath = path }
}

// WithMediaSource sets the media byte source for the export direction
// (EPUB/DOCX/PDF export): returns content by Media.Ref. Default reads from
// disk paths (in WithMediaDir mode Ref is the file path); custom storage
// (S3, etc.) injects this function.
func WithMediaSource(fn func(ref string) ([]byte, error)) Option {
	return func(o *options) { o.mediaSource = fn }
}

// WithPages sets PDF page selection (PDF backend only): "1,3-5" (1-based
// original document page numbers, comma-separated, ranges hyphenated). Selected
// pages are parsed fully; unselected pages are skipped along with OCR
// inference; IR page numbers keep original document page numbers without
// renumbering (RAG provenance criterion), and outline/structure-tree page
// locations are unaffected. Invalid expressions return an error.
func WithPages(spec string) Option {
	return func(o *options) { o.pages = spec }
}

// WithRenderDPI sets the OCR resolution for PDF scanned-page rasterization
// (mixed text/image or multi-image pages), in DPI; default 200 (OCR range
// 150-200 DPI). Only applies to pages needing full-page rendering -- clean
// single full-page images still use their original pixels.
func WithRenderDPI(dpi int) Option {
	return func(o *options) {
		if dpi > 0 {
			o.renderDPI = float64(dpi)
		}
	}
}

// WithMediaDir sets the media root directory (friendly mode): under it the
// library manages per-document subdirectories
// "<root>/<sanitized-document-name>-<first 8 hex of content digest>/" --
// concurrent parsing of multiple documents does not interfere, and repeated
// parses of the same file land in the same subdirectory (idempotent). When set
// together with WithResourceStore, the latter takes precedence (clearer
// intent). PDF image extraction (WithPDFMedia) and DOCX/PPTX image persistence
// both go through this directory.
// WithRecursion enables opt-in recursive parsing of container attachments
// (EML/MSG/ZIP/TAR/MHTML, PDF embedded files and Office embedded packages):
// attachments whose detected format has a backend are parsed into child IRs
// merged under attachment group subtrees. depth bounds nesting (0 disables);
// file count and cumulative expanded bytes are capped task-wide, and the
// shared context/time budget applies to nested parses.
func WithRecursion(depth int) Option {
	return func(o *options) {
		if depth > 0 {
			o.recursion = &recursionState{depth: depth}
		}
	}
}

func WithMediaDir(root string) Option {
	return func(o *options) { o.mediaDir = root }
}

// WithPassword sets the password for encrypted documents: PDF encryption,
// password-protected OOXML (agile and ECMA-376 standard encryption; other
// schemes fail) and legacy Office RC4 CryptoAPI encryption (XLS also XOR
// obfuscation and RC4; DOC/PPT schemes older than CryptoAPI fail). Pass an
// empty string for empty-password documents to handle them automatically.
func WithPassword(password string) Option {
	return func(o *options) { o.password = password }
}

// WithOCR sets the scanned-page text recognition engine: when a PDF page has no
// text layer and contains a full-page image, OCR runs on the page image and the
// recognized text lines are emitted as page body content (digital pages are
// unaffected). The engine is implemented by the ocr subpackage's Engine.
func WithOCR(engine OCR) Option {
	return func(o *options) { o.ocr = engine }
}

// WithAltText controls whether Tagged PDF /Alt alternate text (readable
// descriptions of images/formulas, e.g. formula images exported by Word) is
// emitted as body text: enabled by default -- plain-text tools like pdftotext
// do not extract alternate text, but it is the target content for RAG
// retrieval; downstream consumers sensitive to text fidelity can disable it.
func WithAltText(enabled bool) Option {
	return func(o *options) { o.noAltText = !enabled }
}

// WithPDFMedia controls extraction of PDF embedded images (disabled by
// default): image XObjects are persisted through ResourceStore (JPEG bytes
// passed through; other decoded-filter bitmaps converted to PNG), emitted as
// image nodes at their placement positions in reading order, and body lines
// directly below are associated as caption text (Attrs pdf.caption, read by
// content_list's image_caption). Must be injected together with
// WithResourceStore; without a store, nothing is extracted. Aligns with
// MinerU's img_path form (content_list image block).
func WithPDFMedia(enabled bool) Option {
	return func(o *options) { o.pdfMedia = enabled }
}

// DirStore is a directory-based ResourceStore: Put writes content to
// <dir>/<name> (using the base name of name to prevent path traversal) and
// returns that path as the reference name.
type DirStore struct {
	Dir string
}

// Put implements ResourceStore: writes content to a file in the directory.
func (s *DirStore) Put(ctx context.Context, name string, r ReadSeeker) (string, error) {
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(s.Dir, filepath.Base(name))
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := io.Copy(f, r); err != nil {
		return "", err
	}
	return path, nil
}

// OCRLine is a line of text recognized by OCR. Poly is the four corner points
// (source-image pixel coordinates); Text is the line text.
type OCRLine struct {
	Poly [4][2]float64
	Text string
}

// OCR is the scanned-page text recognition engine interface, implemented by the
// optional ocr subpackage; the core package binds no concrete implementation.
type OCR interface {
	// RecognizePage recognizes a full-page image and returns text lines in
	// reading order. rgb is 8-bit RGB, row-major H*W*3; coordinates use the
	// same pixel coordinate system as w/h. ctx may be nil; when canceled, the
	// engine stops between pipeline stages (the bound is one in-flight
	// inference, typically detection) and returns a context error.
	RecognizePage(ctx context.Context, w, h int, rgb []uint8) ([]OCRLine, error)
}
