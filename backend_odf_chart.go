package owl

// ODF charts: the chart subdocument (Object N/content.xml) referenced by
// draw:frame/draw:object contains chart:chart and table:table data tables; crop
// a data grid by the chart cell reference range and project it to an IR table
// node (matching DocVortex odf/chart.py's exact-reference-first, unique
// non-empty table fallback rules).

import (
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/archive"
	"github.com/3th1nk/owl/internal/ooxml"
)

// resolveODFObjectContent resolves the object part pointed to by draw:object's
// xlink:href inside frame/object ("<object dir>/content.xml" or an href pointing
// directly at XML) and returns its root tree.
func resolveODFObjectContent(z *archive.Package, node *ooxml.TreeNode) *ooxml.TreeNode {
	var obj *ooxml.TreeNode
	if node.Name == "object" {
		obj = node
	} else {
		obj = findODFElement(node, "object")
	}
	if obj == nil {
		return nil
	}
	href := strings.TrimSpace(obj.Attr("href"))
	if href == "" {
		return nil
	}
	if i := strings.IndexAny(href, "#?"); i >= 0 {
		href = href[:i]
	}
	if u, err := url.PathUnescape(href); err == nil {
		href = u
	}
	clean := archive.NormalizeName(href)
	if clean == "" {
		return nil
	}
	candidates := []string{
		archive.NormalizeName(path.Join(clean, "content.xml")),
		clean,
	}
	for _, p := range candidates {
		raw, err := z.Read(p)
		if err != nil {
			continue
		}
		tree, _ := ooxml.ParseTree(decodeXMLCharset(raw))
		if tree != nil {
			return tree
		}
	}
	return nil
}

// odfCellRange is a 0-based cell rectangle.
type odfCellRange struct {
	r0, c0, r1, c1 int
}

// odfParseA1 parses a cell reference like "$A$1" into 0-based row/col.
func odfParseA1(s string) (row, col int, ok bool) {
	s = strings.TrimSpace(strings.ReplaceAll(s, "$", ""))
	i := 0
	for i < len(s) && ((s[i] >= 'A' && s[i] <= 'Z') || (s[i] >= 'a' && s[i] <= 'z')) {
		ch := s[i]
		if ch >= 'a' && ch <= 'z' {
			ch -= 'a' - 'A'
		}
		col = col*26 + int(ch-'A') + 1
		i++
	}
	if i == 0 || i >= len(s) {
		return 0, 0, false
	}
	n, err := strconv.Atoi(s[i:])
	if err != nil || n <= 0 {
		return 0, 0, false
	}
	return n - 1, col - 1, true
}

// odfParseCellRange parses a cell range address (optionally prefixed with a
// sheet name; after the last "." is "$A$1:$C$5" or a single cell) and returns a
// 0-based rectangle.
func odfParseCellRange(s string) []odfCellRange {
	if i := strings.LastIndexByte(s, '.'); i >= 0 {
		s = s[i+1:]
	}
	parts := strings.SplitN(s, ":", 2)
	r0, c0, ok := odfParseA1(parts[0])
	if !ok {
		return nil
	}
	r1, c1 := r0, c0
	if len(parts) == 2 {
		var ok2 bool
		r1, c1, ok2 = odfParseA1(parts[1])
		if !ok2 {
			return nil
		}
	}
	if r0 > r1 {
		r0, r1 = r1, r0
	}
	if c0 > c1 {
		c0, c1 = c1, c0
	}
	return []odfCellRange{{r0: r0, c0: c0, r1: r1, c1: c1}}
}

// odfChartRangeBounds returns the union bounds of all cell-range attributes in the chart object.
func odfChartRangeBounds(tree *ooxml.TreeNode) (odfCellRange, bool) {
	var out odfCellRange
	found := false
	keys := []string{"values-cell-range-address", "label-cell-address", "cell-range-address"}
	var walk func(*ooxml.TreeNode)
	walk = func(n *ooxml.TreeNode) {
		for _, key := range keys {
			v := n.Attr(key)
			if v == "" {
				continue
			}
			for _, rng := range odfParseCellRange(v) {
				if !found {
					out, found = rng, true
					continue
				}
				if rng.r0 < out.r0 {
					out.r0 = rng.r0
				}
				if rng.c0 < out.c0 {
					out.c0 = rng.c0
				}
				if rng.r1 > out.r1 {
					out.r1 = rng.r1
				}
				if rng.c1 > out.c1 {
					out.c1 = rng.c1
				}
			}
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(tree)
	return out, found
}

// odfCropTable crops the table grid to the 0-based range (out-of-bounds parts are truncated).
func odfCropTable(td *TableData, b odfCellRange) *TableData {
	if td == nil || len(td.Cells) == 0 || b.r0 < 0 || b.c0 < 0 || b.r1 < b.r0 || b.c1 < b.c0 {
		return nil
	}
	if b.r1 >= len(td.Cells) {
		b.r1 = len(td.Cells) - 1
	}
	out := &TableData{}
	for r := b.r0; r <= b.r1; r++ {
		row := td.Cells[r]
		if b.c0 >= len(row) {
			continue
		}
		c1 := b.c1
		if c1 >= len(row) {
			c1 = len(row) - 1
		}
		cells := make([]Cell, 0, c1-b.c0+1)
		for c := b.c0; c <= c1; c++ {
			cells = append(cells, row[c])
		}
		out.Cells = append(out.Cells, cells)
		if len(cells) > out.Cols {
			out.Cols = len(cells)
		}
	}
	if len(out.Cells) == 0 {
		return nil
	}
	out.Rows = len(out.Cells)
	return out
}

// odfChartTable tries to parse the chart subdocument referenced by frame/object as a data table.
func (op *odfParse) odfChartTable(frame *ooxml.TreeNode) *TableData {
	tree := resolveODFObjectContent(op.z, frame)
	if tree == nil || findODFElement(tree, "chart") == nil {
		return nil
	}
	var grids []*TableData
	for _, tbl := range tree.Descendants("table") {
		if td := op.odfTable(tbl, false); td != nil && len(td.Cells) > 0 {
			grids = append(grids, td)
		}
	}
	if len(grids) == 0 {
		return nil
	}
	if b, ok := odfChartRangeBounds(tree); ok {
		if cropped := odfCropTable(grids[0], b); cropped != nil {
			return cropped
		}
	}
	if len(grids) == 1 {
		return grids[0]
	}
	return nil
}

// odfAddChartTable projects a chart data grid to a table node (Attrs marks the source).
func (op *odfParse) odfAddChartTable(parent NodeID, td *TableData) {
	id := op.doc.NewNode()
	n := op.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelTable
	n.Table = td
	n.Attrs = Attrs{"odf.part": "chart"}
	op.doc.AddChild(parent, id)
}

// odsCellCharts projects draw:frame/draw:object chart objects inside worksheet
// cells to data table nodes (attached inside the sheet container, matching
// DocVortex cell-anchored chart semantics).
func (op *odfParse) odsCellCharts(tbl *ooxml.TreeNode, parent NodeID) {
	for _, frame := range tbl.Descendants("frame") {
		if td := op.odfChartTable(frame); td != nil {
			op.odfAddChartTable(parent, td)
		}
	}
}
