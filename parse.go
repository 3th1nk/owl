package owl

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/3th1nk/owl/internal/detect"
)

// parseOptions 为各后端共享的解析选项（与 options 同构）。
type parseOptions = options

// Parse 读入并解析一份文档，返回统一 IR。格式由探测自动确定；
// 已识别但尚无后端的格式返回 ErrUnsupported。
func Parse(ctx context.Context, src *Source, opts ...Option) (*Document, error) {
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
	// 媒体根目录（WithMediaDir）：库托管按文档隔离的子目录。显式的
	// WithResourceStore 优先（高级出口，命名由实现方负责）。
	if o.store == nil && o.mediaDir != "" {
		o.store = &DirStore{Dir: filepath.Join(o.mediaDir, mediaScope(src))}
	}

	if err := ctxErr(ctx); err != nil {
		return nil, err // 已取消的 context：所有格式立即返回
	}

	doc := &Document{Schema: SchemaVersion, Root: 0}
	doc.Format = Format(detect.Sniff(src.Name, data))
	src.MIME = mimeOf(doc.Format)
	doc.Source = *src
	doc.newRoot()

	switch doc.Format {
	case FormatText:
		err = parseText(ctx, doc, data)
	case FormatCSV:
		err = parseCSV(ctx, doc, data)
	case FormatTSV:
		err = parseTSV(ctx, doc, data)
	case FormatXLSX:
		err = parseXLSX(ctx, doc, data)
	case FormatDOCX:
		err = parseDOCX(ctx, doc, data, o)
	case FormatPPTX:
		err = parsePPTX(ctx, doc, data, o)
	case FormatPDF:
		err = parsePDF(ctx, doc, data, o)
	case FormatMarkdown:
		err = parseMarkdown(ctx, doc, data)
	case FormatHTML:
		err = parseHTML(ctx, doc, data)
	case FormatImage:
		err = parseImage(ctx, doc, data, o)
	case FormatRTF:
		err = parseRTF(ctx, doc, data, o.store)
	case FormatMHTML:
		err = parseMHTML(ctx, doc, data, o)
	case FormatEML:
		err = parseEML(ctx, doc, data)
	case FormatEPUB:
		err = parseEPUB(ctx, doc, data, o)
	case FormatODT, FormatODS, FormatODP:
		err = parseODF(ctx, doc, data, doc.Format, o.store)
	case FormatOFD:
		err = parseOFD(ctx, doc, data, o.store)
	case FormatPPT:
		err = parsePPT(ctx, doc, data, o.store)
	case FormatDOC:
		err = parseDOC(ctx, doc, data, o.store)
	case FormatXLS:
		err = parseXLS(ctx, doc, data, o.store)
	default:
		// 已识别但尚无后端的格式，与无法识别的格式区分报错。
		if doc.Format != FormatUnknown {
			return nil, fmt.Errorf("%w: %s", ErrUnsupported, doc.Format)
		}
		return nil, fmt.Errorf("%w: %q", ErrUnknownFormat, src.Name)
	}
	if err != nil {
		return nil, err
	}
	return doc, nil
}

// ctxErr 报告 context 取消：轻格式在解析循环边界检查（PDF 路径在
// 解释器内检查），设计十二章"全部接口接受 context"。
func ctxErr(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("parse aborted: %w", err)
	}
	return nil
}

// newRoot 创建根虚拟容器节点。根的 Parent 指向自身，表示无父节点。
func (d *Document) newRoot() {
	d.Root = d.NewNode()
	root := d.Node(d.Root)
	root.Type = LabelGroup
	root.Group = &Group{Kind: GroupRoot}
	root.Parent = d.Root
}

// mimeOf 返回格式对应的 MIME 类型。
func mimeOf(f Format) string {
	switch f {
	case FormatPDF:
		return "application/pdf"
	case FormatDOCX:
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case FormatXLSX:
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case FormatPPTX:
		return "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	case FormatHTML:
		return "text/html"
	case FormatMarkdown:
		return "text/markdown"
	case FormatCSV:
		return "text/csv"
	case FormatTSV:
		return "text/tab-separated-values"
	case FormatRTF:
		return "application/rtf"
	case FormatMHTML:
		return "multipart/related"
	case FormatEML:
		return "message/rfc822"
	case FormatEPUB:
		return "application/epub+zip"
	case FormatODT:
		return "application/vnd.oasis.opendocument.text"
	case FormatODS:
		return "application/vnd.oasis.opendocument.spreadsheet"
	case FormatODP:
		return "application/vnd.oasis.opendocument.presentation"
	case FormatOFD:
		return "application/ofd"
	case FormatPPT:
		return "application/vnd.ms-powerpoint"
	case FormatDOC:
		return "application/msword"
	case FormatXLS:
		return "application/vnd.ms-excel"
	case FormatImage:
		// MIME 细分到具体子格式，由图片后端解码后回填 doc.Source.MIME。
		return ""
	default:
		return "text/plain"
	}
}
