package pipeline

import (
	"math"
	"strings"

	"github.com/3th1nk/owl/internal/ocr/imops"
)

// Table structure recognition (SLANet-plus). Pre/post-processing semantics
// aligned with RapidTable's TablePreprocess / TableLabelDecode / TableMatch
// (behavior taken from reference, not code); the model itself runs end-to-end
// through onnx-gomlx (ocr/table.go).

// TableSideLen is the input side limit (official default 488; narrow tall tables
// improve significantly at higher input sizes, see the size sweep experiments
// in M5-b and the TEDS quantitative batch).
const TableSideLen = 488

// tableMaxSteps is the decoding step limit: Loop iteration limit is 1024, but
// token/bbox buffers are 501 long (discarded once full), so output is at most 501 steps.
const tableMaxSteps = 501

// TablePreprocess preprocesses: resize proportionally within the side limit
// (bilinear), ImageNet normalize, pad right/bottom with zeros to square; returns
// NHWC data (graph builder input layout) and effective width/height.
// Semantics aligned with RapidTable TablePreprocess (resize_image + normalize + pad_img).
func TablePreprocess(im *imops.Image) (data []float32, rw, rh int) {
	return TablePreprocessSide(im, TableSideLen)
}

// TablePreprocessSide is like TablePreprocess with an explicit input side limit.
func TablePreprocessSide(im *imops.Image, side int) (data []float32, rw, rh int) {
	ratio := float64(side) / math.Max(float64(im.W), float64(im.H))
	rw, rh = int(float64(im.W)*ratio), int(float64(im.H)*ratio)
	if rw < 1 {
		rw = 1
	}
	if rh < 1 {
		rh = 1
	}
	f := imops.ResizeF32(im, rw, rh)
	data = make([]float32, side*side*3)
	for y := 0; y < rh; y++ {
		for x := 0; x < rw; x++ {
			src := (y*rw + x) * 3
			dst := (y*side + x) * 3
			for c := 0; c < 3; c++ {
				data[dst+c] = (f[src+c]/255 - DET_MEAN[c]) / DET_STD[c]
			}
		}
	}
	return data, rw, rh
}

// TableSeq is the complete output of one decode.
type TableSeq struct {
	Tokens []int        // argmax token id per step
	Logits [][]float32  // raw 50-class logits per step (caller softmaxes as needed)
	Boxes  [][8]float32 // per-step cell bbox (sigmoid-normalized to [0,1], x1y1x2y2x3y3x4y4)
}

// TableCell is one decoded cell: logical grid position and geometry box.
type TableCell struct {
	Row, Col         int
	RowSpan, ColSpan int
	Box              [8]float64 // in original crop image coordinates (x1y1...x4y4), treated as axis-aligned
	Valid            bool       // bbox valid (produced on <td step)
}

// TableStruct is the structure decoding result: token sequence (BOS/EOS stripped),
// logical grid and each cell's bbox.
type TableStruct struct {
	Tokens []string
	Cells  []TableCell
	Rows   int
	Cols   int
}

// TableStructure structure postprocessing: token sequence -> logical grid
// (rowspan/colspan occupancy advance, aligned with RapidTable
// decode_one_logic_points); at a td token step take that step's bbox and convert
// from model input 488 coordinates back to original crop image size
// (x = norm*488/ratio, ratio is preprocessing scale, equivalent to
// norm*max(origH, origW)).
// structure_probs is per-class post-softmax probabilities (confidence projection
// is no longer used here; the main table can be derived from seq.Logits if needed).
func TableStructure(seq *TableSeq, chars []string, origW, origH int) *TableStruct {
	st := &TableStruct{}
	occupied := map[[2]int]bool{}
	row, col := 0, 0
	for idx, tok := range seq.Tokens {
		if idx > 0 && tok == len(chars)-1 { // EOS
			break
		}
		if tok == 0 { // BOS
			continue
		}
		text := chars[tok]
		st.Tokens = append(st.Tokens, text)
		switch text {
		case "<tr>":
			col = 0
		case "</tr>":
			row++
		}
		if text != "<td" && text != "<td></td>" {
			continue
		}
		span, rowspan := 1, 1
		// attribute tokens (colspan="n"/rowspan="n") follow <td
		for j := idx + 1; j < len(seq.Tokens); j++ {
			t := chars[seq.Tokens[j]]
			v := parseSpanAttr(t)
			if v == 0 {
				break
			}
			if t[1] == 'c' {
				span = v
			} else {
				rowspan = v
			}
		}
		for occupied[[2]int{row, col}] {
			col++
		}
		cell := TableCell{Row: row, Col: col, RowSpan: rowspan, ColSpan: span}
		if idx < len(seq.Boxes) {
			b := seq.Boxes[idx]
			scale := math.Max(float64(origW), float64(origH))
			for k, v := range b {
				cell.Box[k] = float64(v) * scale
			}
			cell.Valid = true
		}
		for r := row; r < row+rowspan; r++ {
			for c := col; c < col+span; c++ {
				occupied[[2]int{r, c}] = true
			}
		}
		st.Cells = append(st.Cells, cell)
		if row+rowspan > st.Rows {
			st.Rows = row + rowspan
		}
		if col+span > st.Cols {
			st.Cols = col + span
		}
		col += span
	}
	return st
}

// parseSpanAttr parses the numeric value of a ' colspan="n"' / ' rowspan="n"' token.
func parseSpanAttr(t string) int {
	if len(t) < 10 || t[0] != ' ' {
		return 0
	}
	kind := 0
	if t[:9] == ` colspan=` {
		kind = 1
	} else if t[:9] == ` rowspan=` {
		kind = 2
	}
	if kind == 0 {
		return 0
	}
	num := t[9:]
	if len(num) >= 2 && num[0] == '"' {
		num = num[1 : len(num)-1]
	}
	v := 0
	for i := 0; i < len(num); i++ {
		if num[i] < '0' || num[i] > '9' {
			return 0
		}
		v = v*10 + int(num[i]-'0')
	}
	return v
}

// MatchLines matches text lines (polygon + text) to cells by IoU and L1 distance
// (aligned with RapidTable TableMatch.filter_ocr_result + match_result).
// Returns cell index -> list of line indices.
func MatchLines(cells []TableCell, polys [][4][2]float64, texts []string) map[int][]int {
	if len(cells) == 0 || len(polys) == 0 {
		return nil
	}
	// filter above the table header (page header): bounded by the minimum y of cell top edges
	y1 := math.Inf(1)
	for _, c := range cells {
		if !c.Valid {
			continue
		}
		if v := c.Box[1]; v < y1 {
			y1 = v
		}
	}
	matched := map[int][]int{}
	for i, poly := range polys {
		if texts[i] == "" {
			continue
		}
		maxY := math.Max(poly[0][1], math.Max(poly[1][1], math.Max(poly[2][1], poly[3][1])))
		if maxY < y1 {
			continue
		}
		x0, x3, y0, y3 := aabb(poly)
		gt := [4]float64{x0, y0, x3, y3}
		bestJ, bestKey := -1, [2]float64{1, math.Inf(1)}
		for j, c := range cells {
			if !c.Valid {
				continue
			}
			pb := cellAABB(c.Box)
			iou := iouBox(gt, pb)
			l1 := math.Abs(gt[0]-pb[0]) + math.Abs(gt[1]-pb[1]) + math.Abs(gt[2]-pb[2]) + math.Abs(gt[3]-pb[3])
			key := [2]float64{1 - iou, l1}
			if bestJ == -1 || key[0] < bestKey[0] || (key[0] == bestKey[0] && key[1] < bestKey[1]) {
				bestJ, bestKey = j, key
			}
		}
		if bestJ >= 0 && bestKey[0] < 1-1e-8 {
			matched[bestJ] = append(matched[bestJ], i)
		}
	}
	return matched
}

// CellText merges line texts into each cell according to matched (multi-line
// joined with \n for fidelity; in-cell line breaks are rendered by the export
// layer: md pipeline tables convert to <br/>, plain text collapses to space).
func CellText(matched map[int][]int, texts []string) map[int]string {
	out := map[int]string{}
	for j, idxs := range matched {
		var parts []string
		for _, i := range idxs {
			if texts[i] == "" {
				continue
			}
			parts = append(parts, texts[i])
		}
		if len(parts) > 0 {
			out[j] = strings.Join(parts, "\n")
		}
	}
	return out
}

func aabb(poly [4][2]float64) (x0, x1, y0, y1 float64) {
	x0, x1 = poly[0][0], poly[0][0]
	y0, y1 = poly[0][1], poly[0][1]
	for _, p := range poly[1:] {
		x0 = math.Min(x0, p[0])
		x1 = math.Max(x1, p[0])
		y0 = math.Min(y0, p[1])
		y1 = math.Max(y1, p[1])
	}
	return x0, x1, y0, y1
}

// cellAABB returns the axis-aligned bounding box of the four-corner box.
func cellAABB(b [8]float64) [4]float64 {
	x0, x1, y0, y1 := b[0], b[0], b[1], b[1]
	for k := 2; k < 8; k += 2 {
		x0 = math.Min(x0, b[k])
		x1 = math.Max(x1, b[k])
		y0 = math.Min(y0, b[k+1])
		y1 = math.Max(y1, b[k+1])
	}
	return [4]float64{x0, y0, x1, y1}
}

func iouBox(a, b [4]float64) float64 {
	x0 := math.Max(a[0], b[0])
	y0 := math.Max(a[1], b[1])
	x1 := math.Min(a[2], b[2])
	y1 := math.Min(a[3], b[3])
	if x1 <= x0 || y1 <= y0 {
		return 0
	}
	inter := (x1 - x0) * (y1 - y0)
	area := func(r [4]float64) float64 { return (r[2] - r[0]) * (r[3] - r[1]) }
	union := area(a) + area(b) - inter
	if union <= 0 {
		return 0
	}
	return inter / union
}
