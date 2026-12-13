package owl

import "github.com/3th1nk/owl/internal/detect"

// Format 为格式标识，即 Document.Format 的取值。
type Format = detect.Format

// 内置格式标识。
const (
	FormatPDF      = detect.PDF
	FormatDOCX     = detect.DOCX
	FormatXLSX     = detect.XLSX
	FormatPPTX     = detect.PPTX
	FormatHTML     = detect.HTML
	FormatMarkdown = detect.Markdown
	FormatText     = detect.Text
	FormatCSV      = detect.CSV
	FormatImage    = detect.Image
	FormatUnknown  = detect.Unknown
)
