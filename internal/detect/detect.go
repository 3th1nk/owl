// Package detect 按魔数优先、扩展名回退的次序识别文档格式。
package detect

import (
	"archive/zip"
	"bytes"
	"path"
	"strings"

	"github.com/3th1nk/owl/internal/cfb"
)

// Format 为格式标识，取值与根包 owl.Format 一致。
type Format string

// 内置格式标识。
const (
	PDF      Format = "pdf"
	DOCX     Format = "docx"
	XLSX     Format = "xlsx"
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
	Unknown  Format = "unknown"
)

// Sniff 依据文件名与全部内容识别格式。魔数优先于扩展名；
// 无法识别时回退为纯文本。
func Sniff(name string, data []byte) Format {
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	if f := byMagic(data); f != Unknown {
		return f
	}
	switch ext {
	case "pdf", "docx", "xlsx", "pptx", "html", "htm", "xhtml", "md", "markdown", "csv", "tsv", "txt",
		"jpg", "jpeg", "png", "gif", "bmp", "tif", "tiff", "webp",
		"rtf", "mht", "mhtml", "eml", "epub", "odt", "ods", "odp", "ofd", "doc", "xls", "ppt":
		return byExt(ext)
	}
	// 无魔数且扩展名不认识：MIME 头（MHTML/EML）→ HTML → 纯文本。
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

// isText 采样开头 8KB 判断内容是否形如文本：含 NUL 字节即视为二进制，
// 与 file(1) 等通行做法一致。
func isText(data []byte) bool {
	if len(data) > 8192 {
		data = data[:8192]
	}
	return !bytes.ContainsRune(data, 0)
}

// byMagic 依据魔数识别格式。zip 容器（OOXML）需查看内部结构区分 DOCX、XLSX、PPTX；
// BMP 魔数仅 2 字节，须加文件长度场合理性校验，防止以 "BM" 开头的纯文本误判。
func byMagic(data []byte) Format {
	switch {
	case bytes.HasPrefix(data, []byte("%PDF-")):
		return PDF
	case bytes.HasPrefix(data, []byte("PK\x03\x04")):
		return sniffZip(data)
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

// bmpSizePlausible 校验 BMP 头部的文件长度场（offset 2 的 LE u32）：为 0
// 或不超过实际长度才算图像。纯文本偶然以 "BM" 开头时该字段是后续字符，
// 几乎必然远超文件长度。
func bmpSizePlausible(data []byte, n int) bool {
	size := uint32(data[2]) | uint32(data[3])<<8 | uint32(data[4])<<16 | uint32(data[5])<<24
	return size == 0 || int64(size) <= int64(n)
}

// byExt 把扩展名映射为格式，仅处理 Sniff 已枚举的取值。
func byExt(ext string) Format {
	switch ext {
	case "pdf":
		return PDF
	case "docx":
		return DOCX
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

// sniffZip 打开 zip 容器，按 OOXML 部件目录或 OCF 的 mimetype 条目
// 区分格式；EPUB/ODF 以 mimetype 为准（OCF 规范要求首条目明文存储），
// OFD 以 OFD.xml 存在为准，EPUB 兜底识别 META-INF/container.xml。
func sniffZip(data []byte) Format {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return Unknown
	}
	hasContainer, hasOFD := false, false
	for _, f := range zr.File {
		name := path.Clean(strings.TrimPrefix(f.Name, "/"))
		switch {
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
	return Unknown
}

// readZipHead 读 zip 条目开头最多 n 字节并裁剪空白。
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

// looksLikeRTF 判断内容是否为 RTF：跳过 BOM 与空白后以 {\rtf 开头。
func looksLikeRTF(data []byte) bool {
	b := bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	b = bytes.TrimLeft(b, " \t\r\n")
	return bytes.HasPrefix(b, []byte("{\\rtf"))
}

// sniffCFB 依据复合文档流名区分旧版 Office 三格式。
func sniffCFB(data []byte) Format {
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

// looksLikeMIME 识别 MIME 头（MHTML 与 EML）：MIME-Version 或
// multipart Content-Type 是可靠信号；含多封邮件常见头时保守归 EML。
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
			continue // 折叠续行忽略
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

// looksLikeHTML 判断内容开头是否形如 HTML 文档，跳过 BOM 与空白后
// 匹配 doctype、注释或 html 标签。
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
