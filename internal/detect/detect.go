// Package detect identifies document formats by magic number first, falling back to extension.
package detect

import (
	"archive/zip"
	"bytes"
	"path"
	"strings"

	"github.com/3th1nk/owl/internal/archive"
	"github.com/3th1nk/owl/internal/cfb"
	"github.com/3th1nk/owl/internal/msg"
)

// Format is a format identifier matching root package owl.Format values.
type Format string

// Built-in format identifiers.
const (
	PDF      Format = "pdf"
	DOCX     Format = "docx"
	XLSX     Format = "xlsx"
	XLSB     Format = "xlsb"
	PPTX     Format = "pptx"
	HTML     Format = "html"
	Markdown Format = "markdown"
	Text     Format = "text"
	CSV      Format = "csv"
	TSV      Format = "tsv"
	Image    Format = "image"
	RTF      Format = "rtf"
	MHTML    Format = "mhtml"
	EML      Format = "eml"
	EPUB     Format = "epub"
	ODT      Format = "odt"
	ODS      Format = "ods"
	ODP      Format = "odp"
	OFD      Format = "ofd"
	DOC      Format = "doc"
	XLS      Format = "xls"
	PPT      Format = "ppt"
	MSG      Format = "msg"
	ZIP      Format = "zip"
	TAR      Format = "tar"
	Unknown  Format = "unknown"
)

// Sniff identifies the format from the filename and full content. Magic number
// takes priority over extension; unrecognized content falls back to plain text.
func Sniff(name string, data []byte) Format {
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	if f := byMagic(data); f != Unknown {
		return f
	}
	switch ext {
	case "pdf", "docx", "xlsx", "xlsb", "pptx", "html", "htm", "xhtml", "md", "markdown", "csv", "tsv", "txt",
		"jpg", "jpeg", "png", "gif", "bmp", "tif", "tiff", "webp",
		"rtf", "mht", "mhtml", "eml", "epub", "odt", "ods", "odp", "ofd", "doc", "xls", "ppt",
		"msg", "zip":
		return byExt(ext)
	}
	// No magic and unknown extension: MIME headers (MHTML/EML) -> HTML -> plain text.
	if f := looksLikeMIME(data); f != Unknown {
		return f
	}
	if looksLikeHTML(data) {
		return HTML
	}
	if !isText(data) {
		return Unknown
	}
	return Text
}

// isText samples the first 8KB to decide whether content looks like text: any
// NUL byte means binary, matching the common convention of file(1) and similar tools.
func isText(data []byte) bool {
	if len(data) > 8192 {
		data = data[:8192]
	}
	return !bytes.ContainsRune(data, 0)
}

// byMagic identifies the format by magic number. Zip containers (OOXML) need
// internal inspection to distinguish DOCX/XLSX/PPTX; the BMP magic is only 2
// bytes, so the file-size field is plausibility-checked to avoid misclassifying
// plain text starting with "BM".
func byMagic(data []byte) Format {
	switch {
	case bytes.HasPrefix(data, []byte("%PDF-")):
		return PDF
	case bytes.HasPrefix(data, []byte("PK\x03\x04")):
		return sniffZip(data)
	case isTarContainer(data):
		return TAR
	case looksLikeRTF(data):
		return RTF
	case bytes.HasPrefix(data, []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1")):
		return sniffCFB(data)
	case bytes.HasPrefix(data, []byte("\xff\xd8\xff")):
		return Image // JPEG
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return Image // PNG
	case bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a")):
		return Image // GIF
	case len(data) >= 6 && data[0] == 'B' && data[1] == 'M' && bmpSizePlausible(data, len(data)):
		return Image // BMP
	case len(data) >= 8 && (bytes.HasPrefix(data, []byte("II*\x00")) || bytes.HasPrefix(data, []byte("MM\x00*"))):
		return Image // TIFF
	case len(data) >= 12 && bytes.HasPrefix(data, []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return Image // WebP
	case looksLikeHTML(data):
		return HTML
	}
	return Unknown
}

// bmpSizePlausible checks the BMP header file-size field (LE u32 at offset 2):
// 0 or at most the actual length counts as an image. When plain text happens to
// start with "BM", that field is following characters and almost certainly far
// exceeds the file length.
func bmpSizePlausible(data []byte, n int) bool {
	size := uint32(data[2]) | uint32(data[3])<<8 | uint32(data[4])<<16 | uint32(data[5])<<24
	return size == 0 || int64(size) <= int64(n)
}

// byExt maps an extension to a format, handling only values enumerated by Sniff.
func byExt(ext string) Format {
	switch ext {
	case "pdf":
		return PDF
	case "docx":
		return DOCX
	case "xlsb":
		return XLSB
	case "xlsx":
		return XLSX
	case "pptx":
		return PPTX
	case "html", "htm", "xhtml":
		return HTML
	case "md", "markdown":
		return Markdown
	case "csv":
		return CSV
	case "tsv":
		return TSV
	case "jpg", "jpeg", "png", "gif", "bmp", "tif", "tiff", "webp":
		return Image
	case "rtf":
		return RTF
	case "mht", "mhtml":
		return MHTML
	case "eml":
		return EML
	case "epub":
		return EPUB
	case "odt":
		return ODT
	case "ods":
		return ODS
	case "odp":
		return ODP
	case "ofd":
		return OFD
	case "doc":
		return DOC
	case "xls":
		return XLS
	case "ppt":
		return PPT
	default:
		return Text
	}
}

// sniffZip opens the zip container and distinguishes formats by OOXML part
// directories or the OCF mimetype entry; EPUB/ODF are decided by mimetype
// (the OCF spec requires the first entry stored uncompressed), OFD by the
// presence of OFD.xml, and EPUB falls back to META-INF/container.xml.
func sniffZip(data []byte) Format {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return Unknown
	}
	hasContainer, hasOFD := false, false
	for _, f := range zr.File {
		name := path.Clean(strings.TrimPrefix(f.Name, "/"))
		switch {
		case strings.EqualFold(name, "xl/workbook.bin"):
			return XLSB
		case name == "mimetype":
			if m := readZipHead(f, 128); m != "" {
				switch {
				case m == "application/epub+zip":
					return EPUB
				case strings.HasPrefix(m, "application/vnd.oasis.opendocument."):
					switch strings.TrimPrefix(m, "application/vnd.oasis.opendocument.") {
					case "text", "text-template":
						return ODT
					case "spreadsheet", "spreadsheet-template":
						return ODS
					case "presentation", "presentation-template":
						return ODP
					}
				}
			}
		case strings.EqualFold(name, "OFD.xml"):
			hasOFD = true
		case strings.EqualFold(name, "META-INF/container.xml"):
			hasContainer = true
		}
	}
	for _, f := range zr.File {
		name := path.Clean(strings.TrimPrefix(f.Name, "/"))
		switch {
		case strings.HasPrefix(name, "word/"):
			return DOCX
		case strings.HasPrefix(name, "xl/"):
			return XLSX
		case strings.HasPrefix(name, "ppt/"):
			return PPTX
		}
	}
	if hasOFD {
		return OFD
	}
	if hasContainer {
		return EPUB
	}
	// Any other well-formed zip container is a generic ZIP archive.
	return ZIP
}

// readZipHead reads up to n leading bytes of a zip entry and trims whitespace.
func readZipHead(f *zip.File, n int) string {
	rc, err := f.Open()
	if err != nil {
		return ""
	}
	defer rc.Close()
	buf := make([]byte, n)
	m, _ := rc.Read(buf)
	return strings.TrimSpace(string(buf[:m]))
}

// isTarContainer reports a tar archive, plain or gzip/bzip2-compressed (the
// container sniff peeks one decompressed block of a compressed stream, so a
// compressed single file is not mistaken for one).
func isTarContainer(data []byte) bool {
	kind, ok := archive.Sniff(data)
	return ok && kind.IsTar()
}

// looksLikeRTF reports whether content is RTF: after skipping a BOM and
// whitespace, it starts with {\rtf.
func looksLikeRTF(data []byte) bool {
	b := bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	b = bytes.TrimLeft(b, " \t\r\n")
	return bytes.HasPrefix(b, []byte("{\\rtf"))
}

// sniffCFB distinguishes the three legacy Office formats by compound document stream names.
func sniffCFB(data []byte) Format {
	if msg.IsMSG(data) {
		return MSG
	}
	switch cfb.Kind(data) {
	case "doc":
		return DOC
	case "xls":
		return XLS
	case "ppt":
		return PPT
	}
	return Unknown
}

// IsEncryptedOOXML reports whether a compound file binary carries the two
// streams of a password-protected OOXML package (MS-OFFCRYPTO). The legacy
// binary formats use other protection records and are not affected.
func IsEncryptedOOXML(data []byte) bool {
	if len(data) < 8 || !bytes.Equal(data[:8], []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1")) {
		return false
	}
	f, err := cfb.Open(data)
	return err == nil && f.Has("EncryptionInfo") && f.Has("EncryptedPackage")
}

// looksLikeMIME recognizes MIME headers (MHTML and EML): MIME-Version or a
// multipart Content-Type is a reliable signal; common mail headers conservatively
// classify as EML.
func looksLikeMIME(data []byte) Format {
	head := data
	if len(head) > 8192 {
		head = head[:8192]
	}
	if i := bytes.Index(head, []byte("\r\n\r\n")); i >= 0 {
		head = head[:i]
	} else if i := bytes.Index(head, []byte("\n\n")); i >= 0 {
		head = head[:i]
	} else {
		return Unknown
	}
	lines := strings.Split(strings.ReplaceAll(string(head), "\r\n", "\n"), "\n")
	if len(lines) == 0 {
		return Unknown
	}
	ct, mimeVersion, mailHeaders := "", false, 0
	for _, ln := range lines {
		if ln == "" || (ln[0] == ' ' || ln[0] == '\t') {
			continue // ignore folded continuation lines
		}
		i := strings.IndexByte(ln, ':')
		if i <= 0 {
			return Unknown
		}
		key := strings.ToLower(strings.TrimSpace(ln[:i]))
		val := strings.TrimSpace(ln[i+1:])
		switch key {
		case "content-type":
			ct = strings.ToLower(val)
		case "mime-version":
			mimeVersion = true
			mailHeaders++
		case "from", "to", "subject", "date", "message-id", "reply-to", "cc", "return-path", "received":
			mailHeaders++
		}
	}
	if strings.HasPrefix(ct, "multipart/related") {
		return MHTML
	}
	if mimeVersion || mailHeaders >= 2 {
		return EML
	}
	return Unknown
}

// looksLikeHTML reports whether the content starts like an HTML document:
// after skipping a BOM and whitespace, match a doctype, a comment, or an html tag.
func looksLikeHTML(data []byte) bool {
	s := strings.TrimLeft(string(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))), " \t\r\n")
	if len(s) < 9 {
		return false
	}
	lower := strings.ToLower(s[:min(len(s), 256)])
	for _, prefix := range []string{"<!doctype html", "<html", "<!--"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}
