package owl

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/3th1nk/owl/internal/archive"
	"github.com/3th1nk/owl/internal/cfb"
	"github.com/3th1nk/owl/internal/detect"
	"github.com/3th1nk/owl/internal/ooxml"
	"github.com/3th1nk/owl/internal/ooxml/encrypt"
	"github.com/3th1nk/owl/internal/ooxml/pptx"
	"github.com/3th1nk/owl/internal/ooxml/xlsx"
	"github.com/3th1nk/owl/internal/pdf/syntax"
	"github.com/3th1nk/owl/internal/ppt"
	"github.com/3th1nk/owl/internal/xls"
)

// DocInfo is the lightweight Inspect result: what a file is, without parsing
// its content. Counts and metadata are reported per format capability (0/empty
// when the format does not provide them cheaply); legacy binary Office
// metadata (OLE summary property sets) and DOC/DOCX page counts are not
// reported yet.
type DocInfo struct {
	Format       Format           `json:"format"`                  // detected format (unknown for sealed encrypted OOXML)
	Encrypted    bool             `json:"encrypted,omitempty"`     // encryption state at container level
	Title        string           `json:"title,omitempty"`         // document title
	Author       string           `json:"author,omitempty"`        // author / creator
	Subject      string           `json:"subject,omitempty"`       // subject
	Created      string           `json:"created,omitempty"`       // creation time (best-effort ISO form)
	Modified     string           `json:"modified,omitempty"`      // last modification time
	Producer     string           `json:"producer,omitempty"`      // producing application / generator
	PageCount    int              `json:"page_count,omitempty"`    // PDF pages
	SheetCount   int              `json:"sheet_count,omitempty"`   // XLSX/XLS worksheets
	SlideCount   int              `json:"slide_count,omitempty"`   // PPTX slides
	ChapterCount int              `json:"chapter_count,omitempty"` // EPUB spine entries
	Attachments  []AttachmentInfo `json:"attachments,omitempty"`   // EML/MSG attachments, PDF embedded files, Office embedded documents
	Entries      []ArchiveEntry   `json:"entries,omitempty"`       // archive entry listing (ZIP, TAR); ParseEntry selects by ID
}

// AttachmentInfo names one embedded file without extracting it. ID is the
// 1-based attachment address accepted by OpenAttachments / Attachments.Read
// and Attachments.Parse.
type AttachmentInfo struct {
	ID       int    `json:"id,omitempty"`
	Name     string `json:"name"`
	MIMEType string `json:"mime,omitempty"`
	Size     int64  `json:"size,omitempty"` // bytes, when the container states it
}

// Inspect reports a document's format, metadata, encryption state, attachment
// names and page/sheet/slide counts without full parsing: only container
// structures (PDF xref/trailer, zip central directory, CFB directory, MIME
// headers) and small metadata parts are read. OCR never runs. Password is the
// only option used; encrypted OOXML with a password decrypts before probing.
func Inspect(ctx context.Context, src *Source, opts ...Option) (*DocInfo, error) {
	if src == nil {
		return nil, ErrEmptySource
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := src.ReadAll()
	if err != nil {
		return nil, err
	}
	var o options
	for _, opt := range opts {
		opt(&o)
	}

	info := &DocInfo{}
	// Sealed encrypted OOXML: the container is a CFB whose format is only
	// known after decryption (same convention as Parse).
	if detect.IsEncryptedOOXML(data) {
		info.Encrypted = true
		if o.password == "" {
			return info, nil
		}
		clear, derr := encrypt.Decrypt(data, o.password)
		if derr != nil {
			return nil, fmt.Errorf("%w: %v", ErrPasswordRequired, derr)
		}
		data = clear
		info.Encrypted = false // decrypted with the given password
	}
	info.Format = Format(detect.Sniff(src.Name, data))

	var ierr error
	switch info.Format {
	case FormatPDF:
		ierr = inspectPDF(ctx, data, o.password, info)
	case FormatDOCX, FormatXLSX, FormatXLSB, FormatPPTX:
		ierr = inspectOOXML(data, info)
	case FormatDOC, FormatXLS, FormatPPT:
		ierr = inspectCFB(data, info)
	case FormatODT, FormatODS, FormatODP:
		ierr = inspectODF(data, info)
	case FormatEPUB:
		ierr = inspectEPUB(data, info)
	case FormatEML:
		ierr = inspectEML(data, info)
	case FormatMSG:
		ierr = inspectMSG(data, info)
	case FormatZIP, FormatTAR:
		ierr = inspectArchive(ctx, data, info)
	}
	if ierr != nil {
		return nil, ierr
	}
	return info, nil
}

// inspectPDF reads trailer-level facts: /Info metadata, page count, embedded
// files. Full content parsing never runs (object parsing stays lazy).
func inspectPDF(ctx context.Context, data []byte, password string, info *DocInfo) error {
	pdf, err := syntax.OpenWithContext(ctx, data, syntax.DefaultLimits(), password)
	if err != nil {
		if errors.Is(err, syntax.ErrWrongPassword) {
			info.Encrypted = true
			return nil
		}
		return err
	}
	info.Encrypted = pdf.Encrypted()
	if infoDict, ok := pdf.Resolve(pdf.Trailer().Get("Info")).(*syntax.Dict); ok {
		info.Title = syntaxString(infoDict.Get("Title"), pdf)
		info.Author = syntaxString(infoDict.Get("Author"), pdf)
		info.Subject = syntaxString(infoDict.Get("Subject"), pdf)
		info.Producer = syntaxString(infoDict.Get("Producer"), pdf)
		info.Created = pdfInfoDate(syntaxString(infoDict.Get("CreationDate"), pdf))
		info.Modified = pdfInfoDate(syntaxString(infoDict.Get("ModDate"), pdf))
	}
	if pagesDict, ok := pdf.Resolve(pdf.Root().Get("Pages")).(*syntax.Dict); ok {
		info.PageCount = len(collectPages(pdf, pagesDict, 0))
	}
	info.Attachments = pdfEmbeddedInfos(pdf)
	return nil
}

// syntaxString resolves an object (through the document) and returns its string value.
func syntaxString(v syntax.Object, pdf *syntax.Document) string {
	if s, ok := pdf.Resolve(v).(syntax.String); ok {
		return string(s)
	}
	return ""
}

// pdfInfoDate normalizes a PDF date ("D:YYYYMMDDHHmmSS...") to ISO form,
// returning the raw string when it does not parse.
func pdfInfoDate(s string) string {
	raw := strings.TrimPrefix(strings.TrimSpace(s), "D:")
	var m = regexp.MustCompile(`^(\d{4})(\d{2})?(\d{2})?(\d{2})?(\d{2})?(\d{2})?`).FindStringSubmatch(raw)
	if m == nil {
		return s
	}
	pad := func(i int) string {
		if i < len(m) && m[i] != "" {
			return m[i]
		}
		return "01"
	}
	out := m[1] + "-" + pad(2) + "-" + pad(3)
	if len(m) > 4 && m[4] != "" {
		out += " " + m[4] + ":" + pad(5)
		if len(m) > 5 && m[5] != "" {
			out += ":" + m[6]
		}
	}
	return out
}

// pdfEmbeddedFiles is replaced by pdfEmbeddedFileList/pdfEmbeddedInfos in
// attachment_pdf.go (shared by Inspect, OpenAttachments and recursive parsing).

// inspectOOXML reads docProps (core/app) and workbook/slide-list counts.
func inspectOOXML(data []byte, info *DocInfo) error {
	pkg, err := ooxml.Open(data, ooxml.DefaultLimits())
	if err != nil {
		return err
	}
	if core, err := pkg.Part("docProps/core.xml"); err == nil {
		get := map[string]*string{
			"title":    &info.Title,
			"creator":  &info.Author,
			"subject":  &info.Subject,
			"created":  &info.Created,
			"modified": &info.Modified,
		}
		xmlLocalText(core, get)
	}
	if app, err := pkg.Part("docProps/app.xml"); err == nil {
		get := map[string]*string{
			"Application": &info.Producer,
			"Pages":       new(string),
			"Slides":      new(string),
		}
		xmlLocalText(app, get)
		if n, err := strconv.Atoi(strings.TrimSpace(*get["Pages"])); err == nil && info.Format == FormatDOCX {
			info.PageCount = n
		}
		if n, err := strconv.Atoi(strings.TrimSpace(*get["Slides"])); err == nil && info.Format == FormatPPTX {
			info.SlideCount = n
		}
	}
	switch info.Format {
	case FormatXLSX, FormatXLSB:
		if wb, err := xlsx.Read(pkg); err == nil {
			info.SheetCount = len(wb.Sheets)
		}
	case FormatPPTX:
		if slides, err := pptx.Read(pkg); err == nil {
			info.SlideCount = len(slides)
		}
	}
	info.Attachments = ooxmlEmbeddedInfos(pkg)
	return nil
}

// inspectCFB probes legacy binary Office containers: DOC FIB encryption flags,
// XLS Workbook-stream probe (encryption + sheet count), PPT decrypt probe.
// OLE summary property sets are not read yet.
func inspectCFB(data []byte, info *DocInfo) error {
	f, err := cfb.Open(data)
	if err != nil {
		return err
	}
	switch info.Format {
	case FormatDOC:
		if wd, err := f.Stream("WordDocument"); err == nil && len(wd) >= 0x0C {
			w := binary.LittleEndian.Uint16(wd)
			if (w == 0xA5EC || w == 0xA5DC) && binary.LittleEndian.Uint16(wd[0x0A:])&0x0100 != 0 {
				info.Encrypted = true
			}
		}
	case FormatXLS:
		stream, serr := f.Stream("Workbook")
		if serr != nil {
			if stream, serr = f.Stream("Book"); serr != nil {
				return nil // no workbook stream: report format only
			}
		}
		enc, sheets := xls.Probe(stream)
		info.Encrypted = enc
		info.SheetCount = sheets
	case FormatPPT:
		stream, serr := f.Stream("PowerPoint Document")
		if serr != nil {
			return nil
		}
		if user, uerr := f.Stream("Current User"); uerr == nil {
			if _, _, derr := ppt.DecryptStreams(stream, user, ""); derr != nil && errors.Is(derr, ppt.ErrPasswordRequired) {
				info.Encrypted = true
			}
		}
	}
	return nil
}

// inspectODF reads meta.xml metadata and embedded-document listings (counts
// are not reported yet).
func inspectODF(data []byte, info *DocInfo) error {
	z, err := archive.OpenPackage(data, 20000, 256<<20, 512<<20)
	if err != nil {
		return err
	}
	info.Attachments = odfEmbeddedInfos(z)
	if meta, err := z.Read("meta.xml"); err == nil {
		get := map[string]*string{
			"title":         &info.Title,
			"creator":       &info.Author,
			"subject":       &info.Subject,
			"creation-date": &info.Created,
			"date":          &info.Modified,
			"generator":     &info.Producer,
		}
		xmlLocalText(meta, get)
	}
	return nil
}

// inspectEPUB reads the OPF title and spine length.
func inspectEPUB(data []byte, info *DocInfo) error {
	z, err := archive.OpenPackage(data, 20000, 256<<20, 512<<20)
	if err != nil {
		return err
	}
	container, err := z.Read("META-INF/container.xml")
	if err != nil {
		return err
	}
	opfPath, err := epubRootfile(decodeXMLCharset(container))
	if err != nil {
		return err
	}
	opfData, err := z.Read(opfPath)
	if err != nil {
		return err
	}
	pkg, err := parseOPF(decodeXMLCharset(opfData))
	if err != nil {
		return err
	}
	info.Title = pkg.Title
	info.ChapterCount = len(pkg.Spine)
	return nil
}

// inspectEML reads RFC 5322 headers and lists attachments (payload metadata
// only; bodies are hashed by size here, not stored).
func inspectEML(data []byte, info *DocInfo) error {
	e, err := parseMIME(data)
	if err != nil {
		return err
	}
	if v := e.Header.Get("Subject"); v != "" {
		info.Title = mimeDecodeHeader(v)
	}
	if v := e.Header.Get("From"); v != "" {
		info.Author = mimeDecodeHeader(v)
	}
	if v := e.Header.Get("Date"); v != "" {
		info.Created = strings.TrimSpace(v)
	}
	for i, att := range emlAttachmentList(e) {
		info.Attachments = append(info.Attachments, AttachmentInfo{
			ID:       i + 1,
			Name:     att.name,
			MIMEType: att.mime,
			Size:     int64(len(att.body)),
		})
	}
	return nil
}

// xmlLocalText fills target strings keyed by XML local element name (the
// first occurrence wins; namespace prefixes are ignored).
func xmlLocalText(data []byte, targets map[string]*string) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	var cur string
	var buf strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			return
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := t.Name.Local
			if _, ok := targets[local]; ok && cur == "" {
				cur = local
				buf.Reset()
			}
		case xml.CharData:
			if cur != "" {
				buf.Write(t)
			}
		case xml.EndElement:
			if t.Name.Local == cur {
				*targets[cur] = strings.TrimSpace(buf.String())
				cur = ""
			}
		}
	}
}

// inspectMSG lists MSG attachments and reads the subject without full content
// parsing (property streams only).
func inspectMSG(data []byte, info *DocInfo) error {
	f, err := cfb.Open(data)
	if err != nil {
		return err
	}
	readStr := func(path, tag string) string {
		for _, suffix := range []string{"001F", "001E"} {
			if raw, err := f.StorageStream(path, "__substg1.0_"+tag+suffix); err == nil {
				return decodeMSGString(raw, suffix)
			}
		}
		return ""
	}
	if s := readStr("", "0037"); s != "" {
		info.Title = s
		info.Subject = s
	}
	if s := readStr("", "0042"); s != "" && info.Author == "" {
		info.Author = s
	}
	entries, err := f.Entries("__attach_version1.0_#00000000")
	if err != nil {
		return nil
	}
	for _, e := range entries {
		if !e.IsStorage {
			continue
		}
		path := "__attach_version1.0_#00000000/" + e.Name
		name := readStr(path, "3707")
		if name == "" {
			name = readStr(path, "3704")
		}
		raw, dataErr := f.StorageStream(path, "__substg1.0_37010102")
		if name == "" && dataErr != nil {
			continue
		}
		if name == "" {
			name = fmt.Sprintf("attachment-%d.bin", len(info.Attachments)+1)
		}
		info.Attachments = append(info.Attachments, AttachmentInfo{
			ID:       len(info.Attachments) + 1,
			Name:     name,
			MIMEType: readStr(path, "370E"),
			Size:     int64(len(raw)),
		})
	}
	return nil
}

// decodeMSGString decodes an MSG string property: Unicode (001F) or
// codepage-encoded (001E, best-effort Windows-1252).
func decodeMSGString(raw []byte, suffix string) string {
	if suffix == "001F" {
		var u []uint16
		for i := 0; i+1 < len(raw); i += 2 {
			u = append(u, uint16(raw[i])|uint16(raw[i+1])<<8)
		}
		return strings.TrimRight(string(utf16.Decode(u)), "\x00")
	}
	return strings.TrimRight(string(raw), "\x00")
}

// inspectArchive lists the full entry listing of a generic container (IDs,
// decoded names, stated sizes): zip reads no payload, while a compressed tar
// needs one decompression pass to reach every header. Unlike the parse-path
// text listing, the listing is not capped at 200: ParseEntry addresses
// entries by ID beyond it.
func inspectArchive(ctx context.Context, data []byte, info *DocInfo) error {
	entries, err := archiveEntries(ctx, data)
	if err != nil {
		return err
	}
	info.Entries = entries
	return nil
}
