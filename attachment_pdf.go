package owl

// PDF embedded-file discovery shared by Inspect, OpenAttachments and opt-in
// recursive parsing: the /Names/EmbeddedFiles name tree lists file
// specifications whose /EF stream holds the decoded payload.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// pdfEmbeddedFile is one /Names/EmbeddedFiles entry: listing metadata plus the
// embedded-file stream (nil when the file specification has no /EF stream).
type pdfEmbeddedFile struct {
	info AttachmentInfo
	stm  *syntax.Stream
}

// pdfEmbeddedFileList walks the /Names/EmbeddedFiles name tree in name order.
// Payloads are not decoded here.
func pdfEmbeddedFileList(pdf *syntax.Document) []pdfEmbeddedFile {
	if pdf == nil || pdf.Root() == nil {
		return nil
	}
	names, ok := pdf.Resolve(pdf.Root().Get("Names")).(*syntax.Dict)
	if !ok {
		return nil
	}
	tree, ok := pdf.Resolve(names.Get("EmbeddedFiles")).(*syntax.Dict)
	if !ok {
		return nil
	}
	var out []pdfEmbeddedFile
	var walk func(node *syntax.Dict, depth int)
	walk = func(node *syntax.Dict, depth int) {
		if node == nil || depth > 32 || len(out) >= 1000 {
			return
		}
		if kids, ok := pdf.Resolve(node.Get("Kids")).(syntax.Array); ok {
			for _, k := range kids {
				if kid, ok := pdf.Resolve(k).(*syntax.Dict); ok {
					walk(kid, depth+1)
				}
			}
			return
		}
		arr, ok := pdf.Resolve(node.Get("Names")).(syntax.Array)
		if !ok {
			return
		}
		for i := 0; i+1 < len(arr); i += 2 {
			if len(out) >= 1000 {
				return
			}
			key := pdfEmbeddedText(pdf, arr[i])
			name := key
			var stm *syntax.Stream
			if spec, ok := pdf.Resolve(arr[i+1]).(*syntax.Dict); ok {
				if v := pdfEmbeddedText(pdf, spec.Get("UF")); v != "" {
					name = v
				} else if v := pdfEmbeddedText(pdf, spec.Get("F")); v != "" {
					name = v
				}
				if ef, ok := pdf.Resolve(spec.Get("EF")).(*syntax.Dict); ok {
					for _, k := range []string{"UF", "F"} {
						if s, ok := pdf.Resolve(ef.Get(k)).(*syntax.Stream); ok && s != nil {
							stm = s
							break
						}
					}
				}
			} else if name == "" {
				continue
			}
			if name == "" {
				name = fmt.Sprintf("attachment-%d.bin", len(out)+1)
			}
			mime := ""
			if stm != nil && stm.Dict != nil {
				if n, ok := pdf.Resolve(stm.Dict.Get("Subtype")).(syntax.Name); ok {
					mime = string(n)
				}
			}
			if mime == "" {
				mime = mimeByExt(name)
			}
			out = append(out, pdfEmbeddedFile{
				info: AttachmentInfo{
					ID:       len(out) + 1,
					Name:     name,
					MIMEType: mime,
					Size:     pdfEmbeddedSize(pdf, stm),
				},
				stm: stm,
			})
		}
	}
	walk(tree, 0)
	return out
}

// pdfEmbeddedInfos projects the embedded-file listing metadata.
func pdfEmbeddedInfos(pdf *syntax.Document) []AttachmentInfo {
	files := pdfEmbeddedFileList(pdf)
	if len(files) == 0 {
		return nil
	}
	out := make([]AttachmentInfo, len(files))
	for i := range files {
		out[i] = files[i].info
	}
	return out
}

// pdfEmbeddedText decodes a PDF text-string object (or returns "").
func pdfEmbeddedText(pdf *syntax.Document, v syntax.Object) string {
	if s, ok := pdf.Resolve(v).(syntax.String); ok {
		return syntax.TextString(s)
	}
	return ""
}

// pdfEmbeddedSize reads the stated payload size (preferring /Params /Size,
// then /DL, then the encoded /Length).
func pdfEmbeddedSize(pdf *syntax.Document, stm *syntax.Stream) int64 {
	if stm == nil || stm.Dict == nil {
		return 0
	}
	if params, ok := pdf.Resolve(stm.Dict.Get("Params")).(*syntax.Dict); ok {
		if n, ok := pdfEmbeddedInt(pdf, params.Get("Size")); ok && n >= 0 {
			return n
		}
	}
	for _, key := range []string{"DL", "Length"} {
		if n, ok := pdfEmbeddedInt(pdf, stm.Dict.Get(key)); ok && n >= 0 {
			return n
		}
	}
	return 0
}

func pdfEmbeddedInt(pdf *syntax.Document, v syntax.Object) (int64, bool) {
	switch x := pdf.Resolve(v).(type) {
	case syntax.Int:
		return int64(x), true
	case syntax.Real:
		return int64(x), true
	}
	return 0, false
}

var (
	errAttachmentEntryCap = fmt.Errorf("%w: entry exceeds size cap", ErrAttachmentLimit)
	errAttachmentsReadCap = fmt.Errorf("%w: cumulative read cap exceeded", ErrAttachmentLimit)
	errAttachmentCountCap = fmt.Errorf("%w: file count cap exceeded", ErrAttachmentLimit)
)

// attachmentBudget bounds lazily decoded embedded attachments (PDF streams
// and Office package parts) for both the on-demand Attachments path and the
// recursive parse path: per-entry cap, cumulative decoded cap, and (for
// recursion) a file-count cap. The stated payload size
// is checked before decoding so oversized attachments are rejected without
// materializing them, but it is only a producer hint: /Params /Size and /DL
// are decoded sizes, /Length is the encoded size, and any of them may be
// missing or wrong. The real bound is the decode-layer stream cap, which the
// document must open one byte above entryCap so an over-cap stream surfaces as
// an over-cap length here instead of a silent truncation to exactly the cap.
// In the recursive path the budget is seeded from the task-wide recursion
// state and never written back: only bytes of attachments that are actually
// parsed are counted there, so bytes that are decoded but stay media are
// bounded by this per-document budget only.
type attachmentBudget struct {
	entryCap int64
	totalCap int64
	maxFiles int
	read     int64
	files    int
}

func (b *attachmentBudget) readPDF(pdf *syntax.Document, f pdfEmbeddedFile) ([]byte, error) {
	if f.stm == nil {
		return nil, fmt.Errorf("attachment %q has no embedded file stream", f.info.Name)
	}
	if b.maxFiles > 0 && b.files >= b.maxFiles {
		return nil, fmt.Errorf("%w (%d files)", errAttachmentCountCap, b.maxFiles)
	}
	if b.totalCap > 0 && b.read >= b.totalCap {
		return nil, fmt.Errorf("%w (%d bytes)", errAttachmentsReadCap, b.totalCap)
	}
	stated := pdfEmbeddedSize(pdf, f.stm)
	if b.entryCap > 0 && stated > b.entryCap {
		return nil, fmt.Errorf("%w %d bytes", errAttachmentEntryCap, b.entryCap)
	}
	if b.totalCap > 0 && stated > 0 && b.read+stated > b.totalCap {
		return nil, fmt.Errorf("%w (%d bytes)", errAttachmentsReadCap, b.totalCap)
	}
	data := pdf.ReadStreamData(f.stm)
	if data == nil {
		return nil, fmt.Errorf("pdf: attachment stream unreadable: %s", f.info.Name)
	}
	if b.entryCap > 0 && int64(len(data)) > b.entryCap {
		return nil, fmt.Errorf("%w %d bytes", errAttachmentEntryCap, b.entryCap)
	}
	if b.totalCap > 0 && b.read+int64(len(data)) > b.totalCap {
		return nil, fmt.Errorf("%w (%d bytes)", errAttachmentsReadCap, b.totalCap)
	}
	b.read += int64(len(data))
	b.files++
	return data, nil
}

// projectPDFAttachments surfaces embedded files as notes-layer attachment
// nodes and folds their parsed content in under attachment groups (opt-in
// recursion). Payload decoding shares the per-entry/cumulative/file-count
// budget model with on-demand attachment access. Every listed file leaves a
// node: a file that is over budget or cannot be decoded keeps a payload-less
// node marked in pdf.attachment, with a diagnostic.
func projectPDFAttachments(ctx context.Context, doc *Document, pdf *syntax.Document, opts parseOptions) error {
	budget := attachmentBudget{
		entryCap: attachmentEntryReadCap,
		totalCap: maxAttachmentBytes,
		maxFiles: maxAttachmentFiles,
	}
	if rs := opts.recursion; rs != nil {
		budget.read = rs.bytes
		budget.files = rs.files
	}
	for _, f := range pdfEmbeddedFileList(pdf) {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		name := f.info.Name
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerNotes
		n.Type = LabelText
		n.Text = name
		n.Attrs = Attrs{"pdf.part": "attachment"}
		n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: "attachment:" + name}}}}
		doc.AddChild(doc.Root, id)
		data, derr := budget.readPDF(pdf, f)
		if derr != nil {
			if errors.Is(derr, ErrAttachmentLimit) {
				opts.diags.add("container.limit_exceeded", SeverityWarning, 0,
					"pdf attachment over budget, skipped: "+name+": "+derr.Error())
				n.Attrs["pdf.attachment"] = "over_budget"
			} else {
				opts.diags.add("container.attachment_failed", SeverityWarning, 0,
					"pdf attachment stream unreadable: "+name)
				n.Attrs["pdf.attachment"] = "unreadable"
			}
			continue
		}
		m := Media{Name: name, MIMEType: f.info.MIMEType}
		if len(data) > 0 {
			sum := sha256.Sum256(data)
			m.SHA256 = hex.EncodeToString(sum[:])
			m.Size = int64(len(data))
		}
		ref := fmt.Sprintf("pdf-attachment-%d/%s", len(doc.Media)+1, emlRefName(name))
		storeMedia(ctx, opts.store, &m, ref, data)
		idx := len(doc.Media)
		doc.Media = append(doc.Media, m)
		n.Media = &MediaRef{Index: idx}
		parseAttachmentDocument(ctx, doc, doc.Root, name, data, opts)
	}
	return nil
}
