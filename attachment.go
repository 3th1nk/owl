package owl

// On-demand attachment access for containers with embedded files: EML/MSG
// attachments, PDF /Names/EmbeddedFiles entries and Office embedded packages
// (OOXML DOCX/XLSX/XLSB/PPTX parts under word|xl|ppt/embeddings/, ODF
// Object N/ subdocuments). OpenAttachments parses only the container
// structure; Attachments.Read/Parse extract one selected attachment without
// parsing the rest.

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/3th1nk/owl/internal/archive"
	"github.com/3th1nk/owl/internal/detect"
	"github.com/3th1nk/owl/internal/msg"
	"github.com/3th1nk/owl/internal/ooxml"
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// Attachment read budgets for lazily decoded embedded files (PDF streams and
// Office embedded documents; mirroring the ZIP Archive's per-entry and
// cumulative caps).
const (
	attachmentEntryReadCap = 256 << 20
	attachmentsReadCap     = 512 << 20
)

// Attachments is a reusable view over the embedded attachments of a container
// (EML, MSG, PDF embedded files, or Office embedded packages): attachment
// listing metadata is collected once at OpenAttachments, and Read/Parse
// extract one selected attachment by its 1-based ID. List is safe for
// concurrent use; Read and Parse are safe for concurrent use on independent
// IDs (lazy package/stream reads are serialized).
type Attachments struct {
	format  Format
	entries []attachmentEntry
	pdf     *syntax.Document
	streams []*syntax.Stream
	oxml    *ooxml.Package
	odf     *archive.Package
	mu      sync.Mutex
	budget  attachmentBudget
}

type attachmentEntry struct {
	info    AttachmentInfo
	payload []byte
	part    string // OOXML package part name (lazy read)
	odfDir  string // ODF object directory, e.g. "Object 1" (lazy repackage)
	odfMime string // synthetic mimetype for the repackaged ODF package
}

// OpenAttachments opens the embedded attachment list of an EML, MSG, PDF or
// Office package source without extracting payloads eagerly (PDF streams and
// Office package parts stay lazy). Options use the password for PDF
// decryption and encrypted OOXML containers. Other formats return
// ErrUnsupported.
func OpenAttachments(ctx context.Context, src *Source, opts ...Option) (*Attachments, error) {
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
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	data, err = prepareEncryptedOOXML(data, o.password)
	if err != nil {
		return nil, err
	}
	format := Format(detect.Sniff(src.Name, data))
	switch format {
	case FormatEML:
		ent, perr := parseMIME(data)
		if perr != nil {
			return nil, perr
		}
		atts := emlAttachmentList(ent)
		a := &Attachments{format: format, entries: make([]attachmentEntry, 0, len(atts))}
		for i, att := range atts {
			a.entries = append(a.entries, attachmentEntry{
				info: AttachmentInfo{
					ID:       i + 1,
					Name:     att.name,
					MIMEType: att.mime,
					Size:     int64(len(att.body)),
				},
				payload: att.body,
			})
		}
		return a, nil
	case FormatMSG:
		m, perr := msg.Parse(data)
		if perr != nil {
			return nil, perr
		}
		a := &Attachments{format: format, entries: make([]attachmentEntry, 0, len(m.Attachments))}
		for i, att := range m.Attachments {
			a.entries = append(a.entries, attachmentEntry{
				info: AttachmentInfo{
					ID:       i + 1,
					Name:     att.Name,
					MIMEType: att.MIME,
					Size:     int64(len(att.Data)),
				},
				payload: att.Data,
			})
		}
		return a, nil
	case FormatPDF:
		// One byte above the attachment entry cap so a stream that expands past
		// the cap is observable as an over-cap length instead of being silently
		// truncated to exactly the cap by the filter layer.
		limits := syntax.DefaultLimits()
		limits.MaxStream = attachmentEntryReadCap + 1
		pdf, perr := syntax.OpenWithContext(ctx, data, limits, o.password)
		if perr != nil {
			return nil, perr
		}
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		files := pdfEmbeddedFileList(pdf)
		a := &Attachments{
			format:  format,
			entries: make([]attachmentEntry, 0, len(files)),
			pdf:     pdf,
			streams: make([]*syntax.Stream, 0, len(files)),
			budget: attachmentBudget{
				entryCap: attachmentEntryReadCap,
				totalCap: attachmentsReadCap,
			},
		}
		for i := range files {
			a.entries = append(a.entries, attachmentEntry{info: files[i].info})
			a.streams = append(a.streams, files[i].stm)
		}
		return a, nil
	case FormatDOCX, FormatXLSX, FormatXLSB, FormatPPTX:
		limits := ooxml.DefaultLimits()
		limits.MaxPart = attachmentEntryReadCap + 1
		limits.MaxTotal = attachmentEntryReadCap + attachmentsReadCap + 1
		pkg, perr := ooxml.Open(data, limits)
		if perr != nil {
			return nil, perr
		}
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		atts := ooxmlEmbeddedAttachments(pkg)
		a := &Attachments{
			format:  format,
			entries: make([]attachmentEntry, 0, len(atts)),
			oxml:    pkg,
			budget: attachmentBudget{
				entryCap: attachmentEntryReadCap,
				totalCap: attachmentsReadCap,
			},
		}
		for i := range atts {
			a.entries = append(a.entries, attachmentEntry{info: atts[i].info, part: atts[i].part})
		}
		return a, nil
	case FormatODT, FormatODS, FormatODP:
		z, perr := archive.OpenPackage(data, 20000, attachmentEntryReadCap+1, attachmentEntryReadCap+attachmentsReadCap+1)
		if perr != nil {
			return nil, perr
		}
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		atts := odfEmbeddedAttachments(z)
		a := &Attachments{
			format:  format,
			entries: make([]attachmentEntry, 0, len(atts)),
			odf:     z,
			budget: attachmentBudget{
				entryCap: attachmentEntryReadCap,
				totalCap: attachmentsReadCap,
			},
		}
		for i := range atts {
			a.entries = append(a.entries, attachmentEntry{
				info:    atts[i].info,
				odfDir:  atts[i].odfDir,
				odfMime: atts[i].odfMime,
			})
		}
		return a, nil
	default:
		return nil, fmt.Errorf("%w: OpenAttachments supports EML/MSG/PDF/Office package input only", ErrUnsupported)
	}
}

// List returns a copy of the attachment listing in container order. IDs are
// 1-based and address Read/Parse.
func (a *Attachments) List() []AttachmentInfo {
	if a == nil {
		return nil
	}
	out := make([]AttachmentInfo, len(a.entries))
	for i := range a.entries {
		out[i] = a.entries[i].info
	}
	return out
}

// Read returns the raw bytes of the selected attachment (1-based ID). A PDF
// embedded stream and an Office embedded package part are decoded lazily under
// per-entry (256 MiB) and cumulative (512 MiB) budgets; an OLE compound part
// returns its unwrapped original-document payload.
func (a *Attachments) Read(ctx context.Context, id int) ([]byte, error) {
	if a == nil {
		return nil, ErrEmptySource
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if id < 1 || id > len(a.entries) {
		return nil, fmt.Errorf("attachment id %d out of range (1..%d)", id, len(a.entries))
	}
	if a.pdf == nil && a.oxml == nil && a.odf == nil {
		payload := a.entries[id-1].payload
		out := make([]byte, len(payload))
		copy(out, payload)
		return out, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	var (
		data []byte
		err  error
	)
	switch {
	case a.pdf != nil:
		data, err = a.budget.readPDF(a.pdf, pdfEmbeddedFile{
			info: a.entries[id-1].info,
			stm:  a.streams[id-1],
		})
	case a.oxml != nil:
		data, err = readOOXMLAttachment(a.oxml, &a.entries[id-1], &a.budget)
	default:
		data, err = readODFAttachment(a.odf, &a.entries[id-1], &a.budget)
	}
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(data))
	copy(out, data)
	return out, nil
}

// Parse parses the selected attachment (1-based ID) into a standalone IR
// document, as if the attachment bytes were parsed directly (options behave as
// in Parse: recursion, media store, password). The selected attachment name
// is used for format sniffing.
func (a *Attachments) Parse(ctx context.Context, id int, opts ...Option) (*Document, error) {
	if a == nil {
		return nil, ErrEmptySource
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if id < 1 || id > len(a.entries) {
		return nil, fmt.Errorf("attachment id %d out of range (1..%d)", id, len(a.entries))
	}
	payload, err := a.Read(ctx, id)
	if err != nil {
		return nil, err
	}
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	name := a.entries[id-1].info.Name
	childSrc := &Source{Name: name}
	if o.store == nil && o.mediaDir != "" {
		o.store = &DirStore{Dir: filepath.Join(o.mediaDir, mediaScope(childSrc))}
	}
	o.diags = &diagnosticSink{}
	if len(payload) == 0 {
		return nil, ErrEmptySource
	}
	return parseSniffed(ctx, childSrc, payload, o)
}
