// Package owl parses mainstream document formats into a unified, tree-shaped
// intermediate representation (IR) and exports it to Markdown, HTML, plain text,
// ContentList JSON, DOCX, EPUB and PDF.
//
// Parse detects the input format automatically and returns a *Document holding a
// node pool, page facts, media metadata and format extensions. Format-specific
// implementations live under internal/; the optional ocr subpackage provides
// pure-Go OCR, table structure, layout and formula recognition engines.
//
// PDF pages can be rasterized with RenderPage, independently of Parse.
package owl
