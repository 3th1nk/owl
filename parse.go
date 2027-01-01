package owl

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/3th1nk/owl/internal/detect"
	"github.com/3th1nk/owl/internal/ooxml/encrypt"
)

// parseOptions is the parse options alias shared by all backends (identical to options).
type parseOptions = options

// Parse reads and parses a document into the unified IR. The format is
// auto-detected; recognized formats without a backend return ErrUnsupported.
func Parse(ctx context.Context, src *Source, opts ...Option) (*Document, error) {
	if src == nil {
		return nil, ErrEmptySource
	}
	data, err := src.ReadAll()
	if err != nil {
		return nil, err
	}

	var o options
	for _, opt := range opts {
		opt(&o)
	}
	o.diags = &diagnosticSink{}
	// Media root (WithMediaDir): the library manages per-document isolated
	// subdirectories. An explicit WithResourceStore takes precedence (advanced
	// escape hatch; naming is the implementer's responsibility).
	if o.store == nil && o.mediaDir != "" {
		o.store = &DirStore{Dir: filepath.Join(o.mediaDir, mediaScope(src))}
	}

	if err := ctxErr(ctx); err != nil {
		return nil, err // canceled context: return immediately for all formats
	}
	return parseSniffed(ctx, src, data, o)
}

// prepareEncryptedOOXML decrypts a sealed encrypted OOXML compound container
// with the given password. Plain payloads pass through unchanged. It returns
// ErrPasswordRequired when the container is encrypted and no usable password
// was provided.
func prepareEncryptedOOXML(data []byte, password string) ([]byte, error) {
	if !detect.IsEncryptedOOXML(data) {
		return data, nil
	}
	if password == "" {
		return nil, ErrPasswordRequired
	}
	clear, err := encrypt.Decrypt(data, password)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPasswordRequired, err)
	}
	return clear, nil
}

// parseSniffed decrypts a sealed encrypted OOXML payload if needed, sniffs the
// plaintext, and dispatches to the format backend. Shared by Parse, ParseEntry,
// Archive.Parse, Attachments.Parse, recursive attachment parsing and the
// streaming entry points: callers build their own options (with a fresh
// diagnostic sink and the shared recursion state) and reuse the same dispatch.
func parseSniffed(ctx context.Context, src *Source, data []byte, o options) (*Document, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	clear, err := prepareEncryptedOOXML(data, o.password)
	if err != nil {
		return nil, err
	}
	data = clear

	doc := &Document{Schema: SchemaVersion, Root: 0}
	doc.Format = Format(detect.Sniff(src.Name, data))
	src.MIME = mimeOf(doc.Format)
	doc.Source = *src
	doc.newRoot()

	switch doc.Format {
	case FormatText:
		err = parseText(ctx, doc, data)
	case FormatCSV:
		err = parseCSV(ctx, doc, data)
	case FormatTSV:
		err = parseTSV(ctx, doc, data)
	case FormatXLSX, FormatXLSB:
		err = parseXLSX(ctx, doc, data)
	case FormatDOCX:
		err = parseDOCX(ctx, doc, data, o)
	case FormatPPTX:
		err = parsePPTX(ctx, doc, data, o)
	case FormatPDF:
		err = parsePDF(ctx, doc, data, o)
	case FormatMarkdown:
		err = parseMarkdown(ctx, doc, data)
	case FormatHTML:
		err = parseHTML(ctx, doc, data)
	case FormatImage:
		err = parseImage(ctx, doc, data, o)
	case FormatRTF:
		err = parseRTF(ctx, doc, data, o.store)
	case FormatMHTML:
		err = parseMHTML(ctx, doc, data, o)
	case FormatEML:
		err = parseEML(ctx, doc, data, o)
	case FormatEPUB:
		err = parseEPUB(ctx, doc, data, o)
	case FormatODT, FormatODS, FormatODP:
		err = parseODF(ctx, doc, data, doc.Format, o.store)
	case FormatOFD:
		err = parseOFD(ctx, doc, data, o.store)
	case FormatPPT:
		err = parsePPT(ctx, doc, data, o.password, o.store)
	case FormatDOC:
		err = parseDOC(ctx, doc, data, o.password, o.store)
	case FormatXLS:
		err = parseXLS(ctx, doc, data, o.password, o.store)
	case FormatMSG:
		err = parseMSG(ctx, doc, data, o)
	case FormatZIP:
		err = parseZIP(ctx, doc, data, o)
	case FormatTAR:
		err = parseTAR(ctx, doc, data, o)
	default:
		// Recognized format with no backend yet: report separately from unknown formats.
		if doc.Format != FormatUnknown {
			return nil, fmt.Errorf("%w: %s", ErrUnsupported, doc.Format)
		}
		return nil, fmt.Errorf("%w: %q", ErrUnknownFormat, src.Name)
	}
	if err != nil {
		return nil, err
	}
	// Append, not assign: recursive attachment merges may already have folded
	// child diagnostics into doc.Diagnostics.
	doc.Diagnostics = append(doc.Diagnostics, o.diags.list()...)
	return doc, nil
}

// ctxErr reports context cancellation: lightweight formats check at parse-loop
// boundaries (the PDF path checks inside the interpreter); design chapter 12,
// "all interfaces accept context".
func ctxErr(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("parse aborted: %w", err)
	}
	return nil
}

// alignStyle maps a source alignment token to the IR Align constant (empty
// when the value has no IR equivalent). OOXML w:jc and CSS / ODF
// fo:text-align share the left/right/center/start/end/justify vocabulary
// (w:jc spells justify as "both"), PPTX a:pPr uses l/ctr/r/just. Logical
// start/end map to left/right (LTR mainstream default; RTL documents are out
// of scope). Distributed alignment has no IR equivalent and is dropped.
func alignStyle(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "left", "start", "l":
		return AlignLeft
	case "center", "ctr":
		return AlignCenter
	case "right", "end", "r":
		return AlignRight
	case "justify", "both", "just":
		return AlignJustify
	}
	return ""
}

// newRoot creates the root virtual container node. The root's Parent points to
// itself to indicate no parent.
func (d *Document) newRoot() {
	d.Root = d.NewNode()
	root := d.Node(d.Root)
	root.Type = LabelGroup
	root.Group = &Group{Kind: GroupRoot}
	root.Parent = d.Root
}

// mimeOf returns the MIME type for a format.
func mimeOf(f Format) string {
	switch f {
	case FormatPDF:
		return "application/pdf"
	case FormatDOCX:
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case FormatXLSB:
		return "application/vnd.ms-excel.sheet.binary.macroEnabled.12"
	case FormatXLSX:
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case FormatPPTX:
		return "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	case FormatHTML:
		return "text/html"
	case FormatMarkdown:
		return "text/markdown"
	case FormatCSV:
		return "text/csv"
	case FormatTSV:
		return "text/tab-separated-values"
	case FormatRTF:
		return "application/rtf"
	case FormatMHTML:
		return "multipart/related"
	case FormatEML:
		return "message/rfc822"
	case FormatEPUB:
		return "application/epub+zip"
	case FormatODT:
		return "application/vnd.oasis.opendocument.text"
	case FormatODS:
		return "application/vnd.oasis.opendocument.spreadsheet"
	case FormatODP:
		return "application/vnd.oasis.opendocument.presentation"
	case FormatOFD:
		return "application/ofd"
	case FormatPPT:
		return "application/vnd.ms-powerpoint"
	case FormatDOC:
		return "application/msword"
	case FormatXLS:
		return "application/vnd.ms-excel"
	case FormatMSG:
		return "application/vnd.ms-outlook"
	case FormatZIP:
		return "application/zip"
	case FormatTAR:
		return "application/x-tar"
	case FormatImage:
		// MIME is refined to the concrete subformat; the image backend backfills
		// doc.Source.MIME after decoding.
		return ""
	default:
		return "text/plain"
	}
}
