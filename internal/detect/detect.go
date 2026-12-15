// Package detect 按魔数优先、扩展名回退的次序识别文档格式。
package detect

import (
	"archive/zip"
	"bytes"
	"path"
	"strings"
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
	Image    Format = "image"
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
	case "pdf", "docx", "xlsx", "pptx", "html", "htm", "xhtml", "md", "markdown", "csv", "txt",
		"jpg", "jpeg", "png", "gif", "bmp", "tif", "tiff", "webp":
		return byExt(ext)
	}
	// 无魔数且扩展名不认识：若内容形如 HTML 仍识别为 HTML；
	// 含 NUL 字节的二进制流报无法识别；其余按纯文本。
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
	case "jpg", "jpeg", "png", "gif", "bmp", "tif", "tiff", "webp":
		return Image
	default:
		return Text
	}
}

// sniffZip 打开 zip 容器，按 OOXML 各部件的所在目录区分格式。
func sniffZip(data []byte) Format {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return Unknown
	}
	for _, f := range zr.File {
		name := path.Clean(f.Name)
		switch {
		case strings.HasPrefix(name, "word/"):
			return DOCX
		case strings.HasPrefix(name, "xl/"):
			return XLSX
		case strings.HasPrefix(name, "ppt/"):
			return PPTX
		}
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
