package owl

// Office embedded-document discovery shared by Inspect, OpenAttachments and
// opt-in recursive parsing: OOXML package parts under word|xl|ppt/embeddings/
// (direct packages and OLE compound objects) and ODF embedded subdocuments
// stored in Object N/ directories.

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/3th1nk/owl/internal/archive"
	"github.com/3th1nk/owl/internal/cfb"
	"github.com/3th1nk/owl/internal/ooxml"
)

// officeAttachment is one embedded Office document entry. Payloads are read
// lazily from the owning package: an OOXML part name, or an ODF object
// directory repackaged into a standalone ODF package.
type officeAttachment struct {
	info    AttachmentInfo
	part    string // OOXML package part name
	odfDir  string // ODF object directory (e.g. "Object 1"), empty for OOXML
	odfMime string // synthetic mimetype written first in the repackaged ODF zip
}

// ooxmlEmbeddedAttachments lists embedded parts (word|xl|ppt/embeddings/...)
// in package order without decoding them.
func ooxmlEmbeddedAttachments(pkg *ooxml.Package) []officeAttachment {
	if pkg == nil {
		return nil
	}
	var out []officeAttachment
	for _, raw := range pkg.Names() {
		name := strings.TrimPrefix(strings.ReplaceAll(raw, "\\", "/"), "/")
		if name == "" || strings.HasSuffix(name, "/") {
			continue
		}
		norm := strings.ToLower(name)
		if !strings.HasPrefix(norm, "word/embeddings/") &&
			!strings.HasPrefix(norm, "xl/embeddings/") &&
			!strings.HasPrefix(norm, "ppt/embeddings/") {
			continue
		}
		size, _ := pkg.PartSize(name)
		mime := pkg.ContentTypeOf(name)
		if mime == "" {
			mime = officePartMIME(name)
		}
		out = append(out, officeAttachment{
			info: AttachmentInfo{ID: len(out) + 1, Name: name, MIMEType: mime, Size: size},
			part: name,
		})
	}
	return out
}

// officePartMIME maps common embedded-file extensions to MIME types when the
// package declares no content type.
func officePartMIME(name string) string {
	switch strings.ToLower(strings.TrimPrefix(path.Ext(name), ".")) {
	case "docx":
		return mimeOf(FormatDOCX)
	case "xlsx":
		return mimeOf(FormatXLSX)
	case "xlsb":
		return mimeOf(FormatXLSB)
	case "pptx":
		return mimeOf(FormatPPTX)
	case "doc":
		return mimeOf(FormatDOC)
	case "xls":
		return mimeOf(FormatXLS)
	case "ppt":
		return mimeOf(FormatPPT)
	case "pdf":
		return mimeOf(FormatPDF)
	case "odt":
		return mimeOf(FormatODT)
	case "ods":
		return mimeOf(FormatODS)
	case "odp":
		return mimeOf(FormatODP)
	case "zip":
		return "application/zip"
	case "eml":
		return mimeOf(FormatEML)
	case "mhtml", "mht":
		return mimeOf(FormatMHTML)
	case "epub":
		return mimeOf(FormatEPUB)
	case "ofd":
		return mimeOf(FormatOFD)
	case "rtf":
		return mimeOf(FormatRTF)
	case "html", "htm":
		return mimeOf(FormatHTML)
	case "md", "markdown":
		return mimeOf(FormatMarkdown)
	case "csv":
		return mimeOf(FormatCSV)
	case "tsv":
		return mimeOf(FormatTSV)
	case "txt":
		return "text/plain"
	}
	return ""
}

// ooxmlEmbeddedInfos projects the embedded-part listing metadata for Inspect.
func ooxmlEmbeddedInfos(pkg *ooxml.Package) []AttachmentInfo {
	atts := ooxmlEmbeddedAttachments(pkg)
	if len(atts) == 0 {
		return nil
	}
	out := make([]AttachmentInfo, len(atts))
	for i := range atts {
		out[i] = atts[i].info
	}
	return out
}

// isODFObjectDir reports whether a top-level ODF package directory segment is
// an embedded object directory ("Object 1", "Object 2", ...).
func isODFObjectDir(seg string) bool {
	const prefix = "Object "
	if !strings.HasPrefix(seg, prefix) {
		return false
	}
	rest := seg[len(prefix):]
	if rest == "" {
		return false
	}
	for _, r := range rest {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// odfManifestMediaTypes reads META-INF/manifest.xml and maps embedded object
// directories ("Object 1") to their declared media types.
func odfManifestMediaTypes(z *archive.Package) map[string]string {
	out := map[string]string{}
	data, err := z.Read("META-INF/manifest.xml")
	if err != nil {
		return out
	}
	tree, err := ooxml.ParseTree(decodeXMLCharset(data))
	if err != nil || tree == nil {
		return out
	}
	for _, fe := range tree.Descendants("file-entry") {
		full := strings.TrimSpace(fe.Attr("full-path"))
		mime := strings.TrimSpace(fe.Attr("media-type"))
		if full == "" || mime == "" {
			continue
		}
		full = strings.TrimPrefix(strings.ReplaceAll(full, "\\", "/"), "/")
		if !strings.HasSuffix(full, "/") {
			continue
		}
		dir := archive.NormalizeName(strings.TrimSuffix(full, "/"))
		if dir != "" {
			out[dir] = mime
		}
	}
	return out
}

// odfEmbeddedFormat maps an ODF media type to the embedded document format;
// chart/formula subdocuments and other object types are not documents (charts
// and formulas are projected inline by the ODF backend).
func odfEmbeddedFormat(mime string) Format {
	m := strings.ToLower(strings.TrimSpace(strings.Split(mime, ";")[0]))
	switch m {
	case "application/vnd.oasis.opendocument.text", "application/vnd.oasis.opendocument.text-template":
		return FormatODT
	case "application/vnd.oasis.opendocument.spreadsheet", "application/vnd.oasis.opendocument.spreadsheet-template":
		return FormatODS
	case "application/vnd.oasis.opendocument.presentation", "application/vnd.oasis.opendocument.presentation-template":
		return FormatODP
	}
	return FormatUnknown
}

// odfObjectFormatByContent peeks at an object's content.xml body to classify
// embedded documents whose manifest media type is missing.
func odfObjectFormatByContent(z *archive.Package, dir string) Format {
	data, err := z.Read(dir + "/content.xml")
	if err != nil {
		return FormatUnknown
	}
	tree, err := ooxml.ParseTree(decodeXMLCharset(data))
	if err != nil || tree == nil {
		return FormatUnknown
	}
	body := findODFElement(tree, "body")
	if body == nil {
		return FormatUnknown
	}
	for _, c := range body.Children {
		switch c.Name {
		case "text":
			return FormatODT
		case "spreadsheet":
			return FormatODS
		case "presentation":
			return FormatODP
		}
	}
	return FormatUnknown
}

// odfEmbeddedAttachments lists ODF embedded documents (Object N/ directories
// whose media type or content is a text/spreadsheet/presentation document).
func odfEmbeddedAttachments(z *archive.Package) []officeAttachment {
	if z == nil {
		return nil
	}
	medias := odfManifestMediaTypes(z)
	var dirs []string
	seen := map[string]bool{}
	for _, name := range z.Names() {
		segs := strings.Split(name, "/")
		if len(segs) < 2 || !isODFObjectDir(segs[0]) {
			continue
		}
		if !seen[segs[0]] {
			seen[segs[0]] = true
			dirs = append(dirs, segs[0])
		}
	}
	var out []officeAttachment
	for _, dir := range dirs {
		prefix := dir + "/"
		var size int64
		hasContent := false
		for _, name := range z.Names() {
			if !strings.HasPrefix(name, prefix) || strings.HasSuffix(name, "/") || name == prefix {
				continue
			}
			if sz, ok := z.Size(name); ok {
				size += sz
			}
			if strings.EqualFold(name, prefix+"content.xml") {
				hasContent = true
			}
		}
		if !hasContent {
			continue
		}
		mime := medias[dir]
		sub := odfEmbeddedFormat(mime)
		if sub == FormatUnknown {
			if mime != "" {
				continue // declared non-document object (chart, formula, ...)
			}
			sub = odfObjectFormatByContent(z, dir)
			if sub == FormatUnknown {
				continue
			}
		}
		out = append(out, officeAttachment{
			info: AttachmentInfo{
				ID:       len(out) + 1,
				Name:     dir,
				MIMEType: mimeOf(sub),
				Size:     size,
			},
			odfDir:  dir,
			odfMime: mimeOf(sub),
		})
	}
	return out
}

// odfEmbeddedInfos projects the embedded-document listing metadata for Inspect.
func odfEmbeddedInfos(z *archive.Package) []AttachmentInfo {
	atts := odfEmbeddedAttachments(z)
	if len(atts) == 0 {
		return nil
	}
	out := make([]AttachmentInfo, len(atts))
	for i := range atts {
		out[i] = atts[i].info
	}
	return out
}

// ooxmlAttachmentPayload extracts the embedded document bytes from an
// embeddings/ part. Direct package parts (zip/PDF/legacy Office) pass through;
// an OLE compound object unwraps the original file from its \x01Ole10Native
// OLE Package stream or its Package stream, and a compound file that itself is
// a legacy Office document stays as-is.
func ooxmlAttachmentPayload(part []byte) []byte {
	if len(part) < 8 || !bytes.Equal(part[:8], []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}) {
		return part
	}
	f, err := cfb.Open(part)
	if err != nil {
		return part
	}
	if f.Has("\x01Ole10Native") {
		if raw, serr := f.Stream("\x01Ole10Native"); serr == nil {
			if payload := ole10NativePayload(raw); len(payload) > 0 {
				return payload
			}
		}
	}
	if f.Has("Package") {
		if raw, serr := f.Stream("Package"); serr == nil && len(raw) > 0 {
			return raw
		}
	}
	return part
}

// ole10NativePayload extracts the embedded payload from an OLE Package native
// stream (MS-OLEDS 2.3.6): an optional leading native-data size dword, a type
// word, filename / source path / temp path zero-terminated strings with two
// dwords between the last two, then the payload size and bytes.
func ole10NativePayload(raw []byte) []byte {
	if p := parseOle10Native(raw, true); p != nil {
		return p
	}
	return parseOle10Native(raw, false)
}

func parseOle10Native(b []byte, leadingSize bool) []byte {
	off := 0
	readU16 := func() (uint16, bool) {
		if off+2 > len(b) {
			return 0, false
		}
		v := binary.LittleEndian.Uint16(b[off:])
		off += 2
		return v, true
	}
	readU32 := func() (uint32, bool) {
		if off+4 > len(b) {
			return 0, false
		}
		v := binary.LittleEndian.Uint32(b[off:])
		off += 4
		return v, true
	}
	skipCStr := func() bool {
		i := bytes.IndexByte(b[off:], 0)
		if i < 0 {
			return false
		}
		off += i + 1
		return true
	}
	if leadingSize {
		if _, ok := readU32(); !ok {
			return nil
		}
	}
	if _, ok := readU16(); !ok { // type word
		return nil
	}
	if !skipCStr() || !skipCStr() { // filename, source path
		return nil
	}
	if _, ok := readU32(); !ok { // unknown long 1
		return nil
	}
	if _, ok := readU32(); !ok { // unknown long 2
		return nil
	}
	if !skipCStr() { // temp path
		return nil
	}
	size, ok := readU32()
	if !ok || size == 0 || uint64(off)+uint64(size) > uint64(len(b)) {
		return nil
	}
	return b[off : off+int(size)]
}

// buildODFObjectPayload repackages an ODF embedded object directory into a
// standalone ODF package: the synthetic mimetype entry first, then every part
// under Object N/ with its prefix stripped (nested objects stay nested).
func buildODFObjectPayload(z *archive.Package, dir, mime string) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	if err != nil {
		return nil, err
	}
	if _, err := w.Write([]byte(mime)); err != nil {
		return nil, err
	}
	prefix := dir + "/"
	for _, name := range z.Names() {
		if !strings.HasPrefix(name, prefix) || name == prefix || strings.HasSuffix(name, "/") {
			continue
		}
		data, err := z.Read(name)
		if err != nil {
			return nil, err
		}
		w, err := zw.CreateHeader(&zip.FileHeader{Name: strings.TrimPrefix(name, prefix), Method: zip.Deflate})
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(data); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// precheck applies the per-entry / cumulative / file-count caps against a
// stated size before any payload is read.
func (b *attachmentBudget) precheck(stated int64) error {
	if b.maxFiles > 0 && b.files >= b.maxFiles {
		return fmt.Errorf("%w (%d files)", errAttachmentCountCap, b.maxFiles)
	}
	if b.totalCap > 0 && b.read >= b.totalCap {
		return fmt.Errorf("%w (%d bytes)", errAttachmentsReadCap, b.totalCap)
	}
	if b.entryCap > 0 && stated > b.entryCap {
		return fmt.Errorf("%w %d bytes", errAttachmentEntryCap, b.entryCap)
	}
	if b.totalCap > 0 && stated > 0 && b.read+stated > b.totalCap {
		return fmt.Errorf("%w (%d bytes)", errAttachmentsReadCap, b.totalCap)
	}
	return nil
}

// postcheck validates the decoded payload length and records it against the
// budget (only successful reads count).
func (b *attachmentBudget) postcheck(n int64) error {
	if b.entryCap > 0 && n > b.entryCap {
		return fmt.Errorf("%w %d bytes", errAttachmentEntryCap, b.entryCap)
	}
	if b.totalCap > 0 && b.read+n > b.totalCap {
		return fmt.Errorf("%w (%d bytes)", errAttachmentsReadCap, b.totalCap)
	}
	b.read += n
	b.files++
	return nil
}

// readOOXMLAttachment reads and unwraps one embedded OOXML part under budget.
func readOOXMLAttachment(pkg *ooxml.Package, ent *attachmentEntry, budget *attachmentBudget) ([]byte, error) {
	if err := budget.precheck(ent.info.Size); err != nil {
		return nil, err
	}
	part, err := pkg.Part(ent.part)
	if err != nil {
		if errors.Is(err, ooxml.ErrSizeCap) {
			return nil, fmt.Errorf("%w: %v", errAttachmentEntryCap, err)
		}
		return nil, err
	}
	payload := ooxmlAttachmentPayload(part)
	if err := budget.postcheck(int64(len(payload))); err != nil {
		return nil, err
	}
	return payload, nil
}

// readODFAttachment builds and returns the repackaged standalone package of
// one ODF embedded document under budget.
func readODFAttachment(z *archive.Package, ent *attachmentEntry, budget *attachmentBudget) ([]byte, error) {
	if err := budget.precheck(ent.info.Size); err != nil {
		return nil, err
	}
	payload, err := buildODFObjectPayload(z, ent.odfDir, ent.odfMime)
	if err != nil {
		if errors.Is(err, archive.ErrEntryTooLarge) || errors.Is(err, ErrSizeCap) {
			return nil, fmt.Errorf("%w: %v", errAttachmentEntryCap, err)
		}
		return nil, err
	}
	if err := budget.postcheck(int64(len(payload))); err != nil {
		return nil, err
	}
	return payload, nil
}

// projectOOXMLAttachments surfaces an OOXML package's embedded documents as
// notes-layer attachment nodes and folds their parsed content in under
// attachment groups (opt-in recursion), sharing the PDF embedded-file budget
// model. Every listed file leaves a node; an over-budget or unreadable payload
// keeps a payload-less node marked in <prefix>.attachment with a diagnostic.
func projectOOXMLAttachments(ctx context.Context, doc *Document, pkg *ooxml.Package, prefix string, opts parseOptions) error {
	return emitOfficeAttachments(ctx, doc, ooxmlEmbeddedAttachments(pkg), prefix, opts,
		func(att officeAttachment, b *attachmentBudget) ([]byte, error) {
			ent := attachmentEntry{info: att.info, part: att.part}
			return readOOXMLAttachment(pkg, &ent, b)
		})
}

// projectODFAttachments is the ODF counterpart of projectOOXMLAttachments.
func projectODFAttachments(ctx context.Context, doc *Document, z *archive.Package, opts parseOptions) error {
	return emitOfficeAttachments(ctx, doc, odfEmbeddedAttachments(z), "odf", opts,
		func(att officeAttachment, b *attachmentBudget) ([]byte, error) {
			ent := attachmentEntry{info: att.info, odfDir: att.odfDir, odfMime: att.odfMime}
			return readODFAttachment(z, &ent, b)
		})
}

func emitOfficeAttachments(ctx context.Context, doc *Document, atts []officeAttachment, prefix string, opts parseOptions, read func(officeAttachment, *attachmentBudget) ([]byte, error)) error {
	budget := attachmentBudget{
		entryCap: attachmentEntryReadCap,
		totalCap: maxAttachmentBytes,
		maxFiles: maxAttachmentFiles,
	}
	if rs := opts.recursion; rs != nil {
		budget.read = rs.bytes
		budget.files = rs.files
	}
	for _, att := range atts {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		name := att.info.Name
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerNotes
		n.Type = LabelText
		n.Text = name
		n.Attrs = Attrs{prefix + ".part": "attachment"}
		n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: "attachment:" + name}}}}
		doc.AddChild(doc.Root, id)
		data, derr := read(att, &budget)
		if derr != nil {
			if errors.Is(derr, ErrAttachmentLimit) {
				opts.diags.add("container.limit_exceeded", SeverityWarning, 0,
					fmt.Sprintf("%s attachment over budget, skipped: %s: %v", prefix, name, derr))
				n.Attrs[prefix+".attachment"] = "over_budget"
			} else {
				opts.diags.add("container.attachment_failed", SeverityWarning, 0,
					fmt.Sprintf("%s attachment unreadable: %s: %v", prefix, name, derr))
				n.Attrs[prefix+".attachment"] = "unreadable"
			}
			continue
		}
		m := Media{Name: name, MIMEType: att.info.MIMEType}
		if len(data) > 0 {
			sum := sha256.Sum256(data)
			m.SHA256 = hex.EncodeToString(sum[:])
			m.Size = int64(len(data))
		}
		ref := fmt.Sprintf("%s-attachment-%d/%s", prefix, len(doc.Media)+1, emlRefName(name))
		storeMedia(ctx, opts.store, &m, ref, data)
		idx := len(doc.Media)
		doc.Media = append(doc.Media, m)
		n.Media = &MediaRef{Index: idx}
		parseAttachmentDocument(ctx, doc, doc.Root, name, data, opts)
	}
	return nil
}
