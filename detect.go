package owl

import "github.com/3th1nk/owl/internal/detect"

// Format is a format identifier, the value type of Document.Format.
type Format = detect.Format

// Built-in format identifiers.
const (
	FormatPDF      = detect.PDF
	FormatDOCX     = detect.DOCX
	FormatXLSX     = detect.XLSX
	FormatXLSB     = detect.XLSB
	FormatPPTX     = detect.PPTX
	FormatHTML     = detect.HTML
	FormatMarkdown = detect.Markdown
	FormatText     = detect.Text
	FormatCSV      = detect.CSV
	FormatTSV      = detect.TSV
	FormatImage    = detect.Image
	FormatRTF      = detect.RTF
	FormatMHTML    = detect.MHTML
	FormatEML      = detect.EML
	FormatEPUB     = detect.EPUB
	FormatODT      = detect.ODT
	FormatODS      = detect.ODS
	FormatODP      = detect.ODP
	FormatOFD      = detect.OFD
	FormatDOC      = detect.DOC
	FormatXLS      = detect.XLS
	FormatPPT      = detect.PPT
	FormatMSG      = detect.MSG
	FormatZIP      = detect.ZIP
	FormatTAR      = detect.TAR
	FormatUnknown  = detect.Unknown
)
