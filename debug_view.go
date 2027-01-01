package owl

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"html"
	"image/png"
	"io"
	"strings"

	"github.com/3th1nk/owl/internal/detect"
	"github.com/3th1nk/owl/internal/pdf/raster"
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// debugTableGrid is one recognized table's geometry in display pt (top-left
// origin, y down), captured at projection time for the debug view. Grids
// exist for ruled/stream/OCR table detection and for visibly ruled
// structure-tree tables; unruled structure-tree tables carry only their
// bounding box.
type debugTableGrid struct {
	page       int
	rect       Rect
	rowY       []float64 // row boundaries, ascending top-down
	colX       []float64 // column boundaries, ascending left-right
	rows, cols int
}

// debugTrace collects layout geometry during parsing. Enabled only by
// DebugView; regular parses never pay the cost.
type debugTrace struct {
	grids []debugTableGrid
}

// addTableGrid flips user-space row boundaries (descending, y up) into
// display pt (ascending, y down).
func (t *debugTrace) addTableGrid(page int, rect Rect, rowYUser []float64, colX []float64, pageH float64, rows, cols int) {
	rowY := make([]float64, len(rowYUser))
	for i, y := range rowYUser {
		rowY[i] = pageH - y
	}
	colX = append([]float64(nil), colX...)
	t.grids = append(t.grids, debugTableGrid{page: page, rect: rect, rowY: rowY, colX: colX, rows: rows, cols: cols})
}

// debugRenderedPage is one rasterized page plus its bitmap pixel size.
type debugRenderedPage struct {
	num           int
	png           []byte
	width, height int
}

// debugBlock is one body-layer node drawn over the rendered page.
type debugBlock struct {
	order   int
	page    int
	rect    Rect
	label   string // node type label (tables: "table R×C")
	text    string // content snippet
	isTable bool
	caption string // associated caption text, if any
}

// DebugView renders a self-contained offline HTML debug view of a PDF: each
// parsed page shows the rendered bitmap with overlays for body-content block
// boundaries (numbered in reading order), recognized table grids, caption
// associations, and the page's parse diagnostics. It re-parses the input with
// an internal geometry trace, renders every parsed page through the raster
// pipeline, and writes one standalone file (images embedded as data URLs, no
// external assets, no JavaScript). Page selection (WithPages), password and
// render DPI apply as in Parse.
//
// The overlay coordinate mapping uses the IR page facts (the same page-local
// pt rectangles the provenance carries); heavily cropped or rotated pages may
// drift slightly.
func DebugView(ctx context.Context, data []byte, w io.Writer, opts ...Option) error {
	// Content sniff: a bare name keeps the extension fallback out, but PDFs
	// with leading junk bytes (a damaged-file class the parser recovers) must
	// still pass when %PDF- appears near the start.
	head := data
	if len(head) > 1024 {
		head = head[:1024]
	}
	if Format(detect.Sniff("", data)) != FormatPDF && !bytes.Contains(head, []byte("%PDF-")) {
		return fmt.Errorf("PDF input required")
	}
	trace := &debugTrace{}
	all := append(append([]Option{}, opts...), Option(func(o *options) { o.debug = trace }))
	doc, err := Parse(ctx, NewSource("debug-view.pdf", bytes.NewReader(data)), all...)
	if err != nil {
		return err
	}
	var o options
	for _, opt := range all {
		opt(&o)
	}

	// Render exactly the pages the parse kept, carrying their original page
	// numbers (WithPages selection does not renumber IR provenance).
	pdf, err := syntax.OpenWithContext(ctx, data, syntax.DefaultLimits(), o.password)
	if err != nil {
		return err
	}
	pages, origNums, err := debugPageDicts(pdf, o.pages)
	if err != nil {
		return err
	}
	if len(pages) != len(doc.Pages) {
		return fmt.Errorf("debug view: page facts (%d) do not match rendered pages (%d)", len(doc.Pages), len(pages))
	}

	rendered := make([]debugRenderedPage, len(pages))
	for i, pd := range pages {
		if err := ctx.Err(); err != nil {
			return err
		}
		pg, rerr := raster.RenderPage(pdf, pd, raster.Options{DPI: debugDPI(o.renderDPI), Context: ctx})
		if rerr != nil || pg == nil || pg.Image == nil {
			return fmt.Errorf("debug view: render page %d: %v", origNums[i], rerr)
		}
		var buf bytes.Buffer
		if perr := png.Encode(&buf, pg.Image); perr != nil {
			return fmt.Errorf("debug view: encode page %d: %v", origNums[i], perr)
		}
		rendered[i] = debugRenderedPage{num: origNums[i], png: buf.Bytes(), width: pg.Width, height: pg.Height}
	}

	return writeDebugHTML(w, doc, rendered, debugBlocks(doc), trace.grids)
}

// debugPageDicts walks the page tree applying the WithPages selection, and
// returns the selected page dictionaries with their original 1-based numbers.
func debugPageDicts(pdf *syntax.Document, spec string) ([]*syntax.Dict, []int, error) {
	root := pdf.Root()
	if root == nil {
		return nil, nil, fmt.Errorf("pdf: missing document catalog")
	}
	pagesDict, ok := pdf.Resolve(root.Get("Pages")).(*syntax.Dict)
	if !ok {
		return nil, nil, fmt.Errorf("pdf: missing page tree")
	}
	pages := collectPages(pdf, pagesDict, 0)
	if spec == "" {
		nums := make([]int, len(pages))
		for i := range nums {
			nums[i] = i + 1
		}
		return pages, nums, nil
	}
	sel, err := parsePageSpec(spec)
	if err != nil {
		return nil, nil, err
	}
	var filtered []*syntax.Dict
	var nums []int
	for i, pd := range pages {
		if sel[i+1] {
			filtered = append(filtered, pd)
			nums = append(nums, i+1)
		}
	}
	return filtered, nums, nil
}

// debugDPI resolves the effective rasterization DPI.
func debugDPI(d float64) float64 {
	if d <= 0 {
		return raster.DefaultDPI
	}
	return d
}

// debugBlocks collects body-layer blocks with page-local geometry in pool
// (document/reading) order; a node contributes its first located page.
func debugBlocks(doc *Document) []debugBlock {
	var out []debugBlock
	order := 0
	for _, n := range doc.Nodes {
		if n == nil {
			continue
		}
		switch n.Layer {
		case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
			continue
		}
		for _, p := range n.Prov {
			if p.Page <= 0 || p.BBox == nil {
				continue
			}
			order++
			b := debugBlock{order: order, page: p.Page, rect: *p.BBox, label: string(n.Type), text: debugSnippet(n.Text, 90)}
			if n.Type == LabelTable && n.Table != nil {
				b.isTable = true
				b.label = fmt.Sprintf("table %d×%d", n.Table.Rows, n.Table.Cols)
			}
			if cap, _ := n.Attrs["pdf.caption"].(string); cap != "" {
				b.caption = cap
				b.label += " +caption"
			}
			if cap, _ := n.Attrs["pdf.table_caption"].(string); cap != "" {
				b.caption = cap
				b.label += " +caption"
			}
			out = append(out, b)
			break
		}
	}
	return out
}

// debugSnippet truncates s to at most n runes on one line.
func debugSnippet(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// debugColor picks the overlay stroke color per block label.
func debugColor(label string) string {
	switch {
	case strings.HasPrefix(label, "title"), strings.HasPrefix(label, "section_header"):
		return "#d9534f"
	case strings.HasPrefix(label, "table"):
		return "#0d6efd"
	case strings.HasPrefix(label, "picture"), strings.HasPrefix(label, "image"):
		return "#f0ad4e"
	case strings.HasPrefix(label, "formula"):
		return "#6f42c1"
	case strings.HasPrefix(label, "list_item"):
		return "#20c997"
	default:
		return "#198754"
	}
}

// writeDebugHTML emits the standalone document.
func writeDebugHTML(w io.Writer, doc *Document, rendered []debugRenderedPage, blocks []debugBlock, grids []debugTableGrid) error {
	var b strings.Builder
	b.WriteString(`<!DOCTYPE html><html><head><meta charset="utf-8"><title>owl debug view</title><style>
body{font-family:system-ui,sans-serif;margin:16px;background:#f5f5f5}
section.page{background:#fff;border:1px solid #ccc;border-radius:6px;padding:12px;margin-bottom:24px}
.canvas{position:relative;display:inline-block}
.canvas img{display:block;border:1px solid #999}
.canvas svg{position:absolute;left:0;top:0;pointer-events:none}
.blocks{font-size:12px;max-height:320px;overflow:auto;padding-left:18px}
.blocks li{margin:2px 0}
.type{display:inline-block;min-width:26px;text-align:center;border-radius:3px;color:#fff;padding:0 4px;font-size:11px}
.diag{font-size:12px;margin-top:6px}
.diag code{background:#fff3cd;padding:0 4px;border-radius:3px}
.caption{color:#b02a37}
</style></head><body>`)
	b.WriteString("<h1>owl debug view — " + html.EscapeString(doc.Source.Name) + "</h1>")
	var docDiags []Diagnostic
	for _, d := range doc.Diagnostics {
		if d.Page == 0 {
			docDiags = append(docDiags, d)
		}
	}
	if len(docDiags) > 0 {
		b.WriteString(`<div class="diag"><strong>document diagnostics</strong><ul>`)
		for _, d := range docDiags {
			b.WriteString("<li><code>" + html.EscapeString(d.Code) + "</code> " + string(d.Severity) + " — " + html.EscapeString(d.Message) + "</li>")
		}
		b.WriteString("</ul></div>")
	}

	for i, rp := range rendered {
		// Page facts are positional (doc.Pages holds exactly the parsed
		// pages); rp.num is the original document page number under selection.
		facts := doc.Pages[i]
		sx := float64(rp.width) / facts.Width
		sy := float64(rp.height) / facts.Height
		b.WriteString(fmt.Sprintf(`<section class="page" id="p%d"><h2>Page %d</h2><div class="canvas"><img src="data:image/png;base64,%s" width="%d" height="%d">`,
			rp.num, rp.num, base64.StdEncoding.EncodeToString(rp.png), rp.width, rp.height))
		var svg strings.Builder
		svg.WriteString(fmt.Sprintf(`<svg width="%d" height="%d" xmlns="http://www.w3.org/2000/svg">`, rp.width, rp.height))
		for _, bl := range blocks {
			if bl.page != rp.num {
				continue
			}
			c := debugColor(bl.label)
			x0, y0 := bl.rect.X0*sx, bl.rect.Y0*sy
			x1, y1 := bl.rect.X1*sx, bl.rect.Y1*sy
			svg.WriteString(fmt.Sprintf(`<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="none" stroke="%s" stroke-width="1.5"/>`, x0, y0, x1-x0, y1-y0, c))
			svg.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" font-size="11" fill="%s" font-weight="bold">%d</text>`, x0, y0-2, c, bl.order))
			if bl.isTable {
				for _, g := range grids {
					if g.page != rp.num || g.rect != bl.rect {
						continue
					}
					for _, ry := range g.rowY {
						y := ry * sy
						svg.WriteString(fmt.Sprintf(`<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="0.6" stroke-dasharray="3,2"/>`, x0, y, x1, y, c))
					}
					for _, cx := range g.colX {
						x := cx * sx
						svg.WriteString(fmt.Sprintf(`<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="0.6" stroke-dasharray="3,2"/>`, x, y0, x, y1, c))
					}
				}
			}
			if bl.caption != "" {
				svg.WriteString(fmt.Sprintf(`<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="none" stroke="#b02a37" stroke-width="2" stroke-dasharray="6,3"/>`, x0-2, y0-2, x1-x0+4, y1-y0+4))
			}
		}
		svg.WriteString("</svg></div>")
		b.WriteString(svg.String())
		b.WriteString(`<ol class="blocks">`)
		for _, bl := range blocks {
			if bl.page != rp.num {
				continue
			}
			b.WriteString(fmt.Sprintf(`<li><span class="type" style="background:%s">%d</span> <strong>%s</strong>`, debugColor(bl.label), bl.order, html.EscapeString(bl.label)))
			if bl.text != "" {
				b.WriteString(" — " + html.EscapeString(bl.text))
			}
			if bl.caption != "" {
				b.WriteString(` <span class="caption">caption: ` + html.EscapeString(bl.caption) + "</span>")
			}
			b.WriteString("</li>")
		}
		b.WriteString("</ol>")
		var pageDiags []Diagnostic
		for _, d := range doc.Diagnostics {
			if d.Page == rp.num {
				pageDiags = append(pageDiags, d)
			}
		}
		if len(pageDiags) > 0 {
			b.WriteString(`<div class="diag"><strong>diagnostics</strong><ul>`)
			for _, d := range pageDiags {
				b.WriteString("<li><code>" + html.EscapeString(d.Code) + "</code> " + string(d.Severity))
				if d.Count > 0 {
					b.WriteString(fmt.Sprintf(" ×%d", d.Count))
				}
				b.WriteString(" — " + html.EscapeString(d.Message) + "</li>")
			}
			b.WriteString("</ul></div>")
		}
		b.WriteString("</section>")
	}
	b.WriteString("</body></html>")
	_, err := io.WriteString(w, b.String())
	return err
}
