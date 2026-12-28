package owl

// OFD layout enhancement (core logic modeled on DocVortex ofd/geometry.py,
// path.py, table.py, and reading_order.py): PathObject axis-aligned segment
// extraction, bordered table recovery from horizontal/vertical lines and text
// boxes, and XYCut reading-order projection of page elements (text
// lines/tables/images).

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
	"github.com/3th1nk/owl/internal/xycut"
)

const mmToPt = 72.0 / 25.4

// ofdBox is an axis-aligned bounding box in millimeter coordinates.
type ofdBox struct {
	x0, y0, x1, y1 float64
}

func (b ofdBox) width() float64  { return b.x1 - b.x0 }
func (b ofdBox) height() float64 { return b.y1 - b.y0 }
func (b ofdBox) area() float64   { return b.width() * b.height() }
func (b ofdBox) center() (float64, float64) {
	return (b.x0 + b.x1) / 2, (b.y0 + b.y1) / 2
}
func (b ofdBox) valid() bool {
	for _, v := range [4]float64{b.x0, b.y0, b.x1, b.y1} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return b.x1 > b.x0 && b.y1 > b.y0
}

func ofdBoxIntersect(a, b ofdBox) (ofdBox, bool) {
	out := ofdBox{
		x0: math.Max(a.x0, b.x0),
		y0: math.Max(a.y0, b.y0),
		x1: math.Min(a.x1, b.x1),
		y1: math.Min(a.y1, b.y1),
	}
	if out.x1 <= out.x0 || out.y1 <= out.y0 {
		return ofdBox{}, false
	}
	return out, true
}

func ofdBoxUnion(a, b ofdBox) ofdBox {
	return ofdBox{
		x0: math.Min(a.x0, b.x0),
		y0: math.Min(a.y0, b.y0),
		x1: math.Max(a.x1, b.x1),
		y1: math.Max(a.y1, b.y1),
	}
}

func ofdParseNumbers(s string, expected int) ([]float64, bool) {
	if strings.TrimSpace(s) == "" {
		return nil, false
	}
	fields := strings.Fields(strings.ReplaceAll(s, ",", " "))
	if expected >= 0 && len(fields) != expected {
		return nil, false
	}
	out := make([]float64, 0, len(fields))
	for _, f := range fields {
		v, err := strconv.ParseFloat(f, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, false
		}
		out = append(out, v)
	}
	return out, true
}

func ofdParseStBox(s string) (ofdBox, bool) {
	nums, ok := ofdParseNumbers(s, 4)
	if !ok || nums[2] <= 0 || nums[3] <= 0 {
		return ofdBox{}, false
	}
	return ofdBox{x0: nums[0], y0: nums[1], x1: nums[0] + nums[2], y1: nums[1] + nums[3]}, true
}

// ofdAffine is a six-parameter affine matrix (a b c d e f).
type ofdAffine struct {
	a, b, c, d, e, f float64
}

func ofdIdentityAffine() ofdAffine { return ofdAffine{a: 1, d: 1} }

func (m ofdAffine) apply(x, y float64) (float64, float64) {
	return m.a*x + m.c*y + m.e, m.b*x + m.d*y + m.f
}

func (m ofdAffine) compose(inner ofdAffine) ofdAffine {
	return ofdAffine{
		a: m.a*inner.a + m.c*inner.b,
		b: m.b*inner.a + m.d*inner.b,
		c: m.a*inner.c + m.c*inner.d,
		d: m.b*inner.c + m.d*inner.d,
		e: m.a*inner.e + m.c*inner.f + m.e,
		f: m.b*inner.e + m.d*inner.f + m.f,
	}
}

func ofdTranslation(x, y float64) ofdAffine { return ofdAffine{a: 1, d: 1, e: x, f: y} }

func ofdParseAffine(s string) ofdAffine {
	nums, ok := ofdParseNumbers(s, 6)
	if !ok {
		return ofdIdentityAffine()
	}
	return ofdAffine{a: nums[0], b: nums[1], c: nums[2], d: nums[3], e: nums[4], f: nums[5]}
}

func ofdTransformBox(b ofdBox, m ofdAffine) (ofdBox, bool) {
	if m == ofdIdentityAffine() {
		return b, b.valid()
	}
	pts := [4][2]float64{{b.x0, b.y0}, {b.x1, b.y0}, {b.x1, b.y1}, {b.x0, b.y1}}
	var out ofdBox
	for i, p := range pts {
		x, y := m.apply(p[0], p[1])
		if i == 0 {
			out = ofdBox{x, y, x, y}
			continue
		}
		out.x0 = math.Min(out.x0, x)
		out.y0 = math.Min(out.y0, y)
		out.x1 = math.Max(out.x1, x)
		out.y1 = math.Max(out.y1, y)
	}
	if !out.valid() {
		return ofdBox{}, false
	}
	return out, true
}

// ofdAxisLine is a horizontal or vertical axis-aligned segment extracted from
// a path (box includes line width).
type ofdAxisLine struct {
	horizontal bool
	box        ofdBox
	width      float64
	order      int
}

func (l ofdAxisLine) coord() float64 {
	if l.horizontal {
		return (l.box.y0 + l.box.y1) / 2
	}
	return (l.box.x0 + l.box.x1) / 2
}

func (l ofdAxisLine) interval() (float64, float64) {
	if l.horizontal {
		return l.box.x0, l.box.x1
	}
	return l.box.y0, l.box.y1
}

// ---- PathObject command parsing ----

type ofdPathCmd struct {
	op     string
	values []float64
}

var ofdPathTokenRe = regexp.MustCompile(`CM|[SMLQBAC]|[-+]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][-+]?\d+)?`)

var ofdPathArity = map[string]int{"S": 2, "M": 2, "L": 2, "Q": 4, "B": 6, "A": 7, "CM": 2}

// ofdParsePathCommands parses AbbreviatedData (tolerates commas/whitespace
// between operators and numbers).
func ofdParsePathCommands(value string) ([]ofdPathCmd, bool) {
	matches := ofdPathTokenRe.FindAllStringIndex(value, -1)
	var cmds []ofdPathCmd
	operator := ""
	var params []float64
	cursor := 0
	pending := false
	for _, m := range matches {
		if strings.Trim(value[cursor:m[0]], " \t\r\n,") != "" {
			return nil, false
		}
		cursor = m[1]
		token := value[m[0]:m[1]]
		if token == "C" || token == "CM" || token == "S" || token == "M" || token == "L" || token == "Q" || token == "B" || token == "A" {
			if len(params) > 0 {
				return nil, false
			}
			if token == "C" {
				cmds = append(cmds, ofdPathCmd{op: "C"})
				operator = ""
				pending = false
				continue
			}
			operator = token
			pending = true
			continue
		}
		if operator == "" {
			return nil, false
		}
		v, err := strconv.ParseFloat(token, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, false
		}
		params = append(params, v)
		if len(params) == ofdPathArity[operator] {
			if operator == "A" {
				if params[0] < 0 || params[1] < 0 || (params[3] != 0 && params[3] != 1) || (params[4] != 0 && params[4] != 1) {
					return nil, false
				}
			}
			cmds = append(cmds, ofdPathCmd{op: operator, values: append([]float64(nil), params...)})
			params = nil
			pending = false
		}
	}
	if pending || len(params) > 0 || strings.TrimSpace(value[cursor:]) != "" {
		return nil, false
	}
	return cmds, true
}

type ofdSegment struct {
	x1, y1, x2, y2 float64
}

// ofdCommandSegments extracts line segments from path commands (curves only
// advance the endpoint; closed paths add the closing segment).
func ofdCommandSegments(cmds []ofdPathCmd, transform ofdAffine) []ofdSegment {
	var out []ofdSegment
	hasCurrent := false
	var curX, curY, startX, startY float64
	for _, cmd := range cmds {
		if cmd.op == "C" {
			if hasCurrent && (curX != startX || curY != startY) {
				x1, y1 := transform.apply(curX, curY)
				x2, y2 := transform.apply(startX, startY)
				out = append(out, ofdSegment{x1, y1, x2, y2})
			}
			curX, curY = startX, startY
			continue
		}
		n := len(cmd.values)
		ex, ey := cmd.values[n-2], cmd.values[n-1]
		switch cmd.op {
		case "S", "M":
			curX, curY = ex, ey
			startX, startY = ex, ey
			hasCurrent = true
		case "L", "CM":
			if hasCurrent {
				x1, y1 := transform.apply(curX, curY)
				x2, y2 := transform.apply(ex, ey)
				out = append(out, ofdSegment{x1, y1, x2, y2})
			}
			curX, curY = ex, ey
			hasCurrent = true
		default: // Q / B / A: advance endpoint only
			curX, curY = ex, ey
			hasCurrent = true
		}
	}
	return out
}

func ofdAttrOr(node *ooxml.TreeNode, key, def string) string {
	if v := strings.TrimSpace(node.Attr(key)); v != "" {
		return v
	}
	return def
}

func ofdBoolAttr(node *ooxml.TreeNode, key, def string) bool {
	v := strings.ToLower(ofdAttrOr(node, key, def))
	return v != "false" && v != "0"
}

// ofdPathAxisLines extracts visible axis-aligned segments from one PathObject.
func ofdPathAxisLines(obj *ooxml.TreeNode, clip ofdBox, order int) []ofdAxisLine {
	if !ofdBoolAttr(obj, "Visible", "true") {
		return nil
	}
	if ofdAttrOr(obj, "Alpha", "255") == "0" {
		return nil
	}
	boundary, ok := ofdParseStBox(obj.Attr("Boundary"))
	if !ok {
		return nil
	}
	objectClip, ok := ofdBoxIntersect(boundary, clip)
	if !ok {
		return nil
	}
	lineWidth := 0.353
	if v, err := strconv.ParseFloat(ofdAttrOr(obj, "LineWidth", ""), 64); err == nil && v > 0 {
		lineWidth = v
	}
	if lineWidth < 0.1 {
		lineWidth = 0.1
	}
	ctm := ofdParseAffine(obj.Attr("CTM"))
	transform := ofdTranslation(boundary.x0, boundary.y0).compose(ctm)
	var data *ooxml.TreeNode
	for _, d := range obj.Descendants("AbbreviatedData") {
		data = d
		break
	}
	if data == nil {
		return nil
	}
	cmds, ok := ofdParsePathCommands(data.DeepText())
	if !ok {
		return nil
	}
	for _, c := range cmds {
		if c.op == "Q" || c.op == "B" || c.op == "A" {
			return nil
		}
	}
	segments := ofdCommandSegments(cmds, transform)
	stroke := ofdBoolAttr(obj, "Stroke", "true")
	fill := ofdBoolAttr(obj, "Fill", "false")
	if fill && !stroke {
		// Only reduce a single thin closed rectangle to its centerline (some
		// generators write table borders as filled rectangles).
		if len(segments) != 4 || len(cmds) == 0 || cmds[len(cmds)-1].op != "C" {
			return nil
		}
		points := map[[2]float64]bool{}
		xsSet, ysSet := map[float64]bool{}, map[float64]bool{}
		for _, s := range segments {
			if s.x1 != s.x2 && s.y1 != s.y2 {
				return nil
			}
			points[[2]float64{s.x1, s.y1}] = true
			points[[2]float64{s.x2, s.y2}] = true
			xsSet[s.x1], xsSet[s.x2] = true, true
			ysSet[s.y1], ysSet[s.y2] = true, true
		}
		if len(points) != 4 || len(xsSet) != 2 || len(ysSet) != 2 {
			return nil
		}
		var xs, ys []float64
		for x := range xsSet {
			xs = append(xs, x)
		}
		for y := range ysSet {
			ys = append(ys, y)
		}
		sort.Float64s(xs)
		sort.Float64s(ys)
		dx, dy := xs[1]-xs[0], ys[1]-ys[0]
		if dx <= 0 || dy <= 0 || math.Max(dx, dy) < 5*math.Min(dx, dy) {
			return nil
		}
		clipped, ok := ofdBoxIntersect(ofdBox{xs[0], ys[0], xs[1], ys[1]}, objectClip)
		if !ok {
			return nil
		}
		horizontal := dx >= dy
		width := math.Min(dx, dy)
		return []ofdAxisLine{{horizontal: horizontal, box: clipped, width: width, order: order}}
	}
	if !stroke {
		return nil
	}
	scale := math.Max(math.Hypot(ctm.a, ctm.b), math.Hypot(ctm.c, ctm.d))
	if scale <= 0 {
		scale = 1
	}
	thickness := math.Max(lineWidth*scale, 0.1)
	var out []ofdAxisLine
	for _, seg := range segments {
		dx, dy := seg.x2-seg.x1, seg.y2-seg.y1
		length := math.Hypot(dx, dy)
		if length <= 0 {
			continue
		}
		tolerance := math.Max(0.2, 0.02*length)
		var lineBox ofdBox
		var horizontal bool
		switch {
		case math.Abs(dy) <= tolerance:
			horizontal = true
			lineBox = ofdBox{
				x0: math.Min(seg.x1, seg.x2),
				y0: math.Min(seg.y1, seg.y2) - thickness/2,
				x1: math.Max(seg.x1, seg.x2),
				y1: math.Max(seg.y1, seg.y2) + thickness/2,
			}
		case math.Abs(dx) <= tolerance:
			horizontal = false
			lineBox = ofdBox{
				x0: math.Min(seg.x1, seg.x2) - thickness/2,
				y0: math.Min(seg.y1, seg.y2),
				x1: math.Max(seg.x1, seg.x2) + thickness/2,
				y1: math.Max(seg.y1, seg.y2),
			}
		default:
			continue
		}
		clipped, ok := ofdBoxIntersect(lineBox, objectClip)
		if !ok {
			continue
		}
		out = append(out, ofdAxisLine{horizontal: horizontal, box: clipped, width: thickness, order: order})
	}
	return out
}

// ---- Table recovery ----

const (
	ofdCoordTolerance        = 0.6
	ofdIntersectionTolerance = 0.8
	ofdMaxGridCells          = 10000
	ofdMaxTableAxisLines     = 2000
)

type ofdTableCell struct {
	row, col       int
	endRow, endCol int // exclusive
}

func ofdTouches(a, b ofdAxisLine) bool {
	if a.horizontal == b.horizontal {
		if math.Abs(a.coord()-b.coord()) > ofdCoordTolerance {
			return false
		}
		a0, a1 := a.interval()
		b0, b1 := b.interval()
		return math.Min(a1, b1)+ofdIntersectionTolerance >= math.Max(a0, b0)
	}
	h, v := a, b
	if !a.horizontal {
		h, v = b, a
	}
	x := v.coord()
	y := h.coord()
	return h.bboxX0()-ofdIntersectionTolerance <= x && x <= h.bboxX1()+ofdIntersectionTolerance &&
		v.bboxY0()-ofdIntersectionTolerance <= y && y <= v.bboxY1()+ofdIntersectionTolerance
}

func (l ofdAxisLine) bboxX0() float64 { return l.box.x0 }
func (l ofdAxisLine) bboxX1() float64 { return l.box.x1 }
func (l ofdAxisLine) bboxY0() float64 { return l.box.y0 }
func (l ofdAxisLine) bboxY1() float64 { return l.box.y1 }

func ofdNormalizeAxisLines(lines []ofdAxisLine) []ofdAxisLine {
	sorted := append([]ofdAxisLine(nil), lines...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].horizontal != sorted[j].horizontal {
			return sorted[i].horizontal
		}
		ci, cj := sorted[i].coord(), sorted[j].coord()
		if ci != cj {
			return ci < cj
		}
		a0, a1 := sorted[i].interval()
		b0, b1 := sorted[j].interval()
		if a0 != b0 {
			return a0 < b0
		}
		return a1 < b1
	})
	var tracks [][]ofdAxisLine
	for _, line := range sorted {
		if len(tracks) > 0 {
			last := tracks[len(tracks)-1]
			if line.horizontal == last[0].horizontal && math.Abs(line.coord()-last[0].coord()) <= ofdCoordTolerance {
				tracks[len(tracks)-1] = append(last, line)
				continue
			}
		}
		tracks = append(tracks, []ofdAxisLine{line})
	}
	var out []ofdAxisLine
	for _, track := range tracks {
		coordSum := 0.0
		width := 0.0
		order := track[0].order
		type iv struct{ a, b float64 }
		var intervals []iv
		for _, l := range track {
			coordSum += l.coord()
			if l.width > width {
				width = l.width
			}
			if l.order < order {
				order = l.order
			}
			a, b := l.interval()
			intervals = append(intervals, iv{a, b})
		}
		coordinate := coordSum / float64(len(track))
		sort.Slice(intervals, func(i, j int) bool {
			if intervals[i].a != intervals[j].a {
				return intervals[i].a < intervals[j].a
			}
			return intervals[i].b < intervals[j].b
		})
		var merged []iv
		for _, cur := range intervals {
			if len(merged) > 0 && cur.a <= merged[len(merged)-1].b+ofdIntersectionTolerance {
				if cur.b > merged[len(merged)-1].b {
					merged[len(merged)-1].b = cur.b
				}
			} else {
				merged = append(merged, cur)
			}
		}
		for _, m := range merged {
			var box ofdBox
			if track[0].horizontal {
				box = ofdBox{x0: m.a, y0: coordinate - width/2, x1: m.b, y1: coordinate + width/2}
			} else {
				box = ofdBox{x0: coordinate - width/2, y0: m.a, x1: coordinate + width/2, y1: m.b}
			}
			out = append(out, ofdAxisLine{horizontal: track[0].horizontal, box: box, width: width, order: order})
		}
	}
	return out
}

func ofdCoversInterval(lines []ofdAxisLine, start, end float64) bool {
	type iv struct{ a, b float64 }
	var intervals []iv
	for _, l := range lines {
		a, b := l.interval()
		intervals = append(intervals, iv{a, b})
	}
	sort.Slice(intervals, func(i, j int) bool {
		if intervals[i].a != intervals[j].a {
			return intervals[i].a < intervals[j].a
		}
		return intervals[i].b < intervals[j].b
	})
	cursor := start
	for _, in := range intervals {
		if in.b < cursor-ofdIntersectionTolerance {
			continue
		}
		if in.a > cursor+ofdIntersectionTolerance {
			return false
		}
		if in.b > cursor {
			cursor = in.b
		}
		if cursor >= end-ofdIntersectionTolerance {
			return true
		}
	}
	return cursor >= end-ofdIntersectionTolerance
}

func ofdLineComponents(lines []ofdAxisLine) [][]ofdAxisLine {
	parents := make([]int, len(lines))
	for i := range parents {
		parents[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		for parents[i] != i {
			parents[i] = parents[parents[i]]
			i = parents[i]
		}
		return i
	}
	for i := 0; i < len(lines); i++ {
		for j := i + 1; j < len(lines); j++ {
			if ofdTouches(lines[i], lines[j]) {
				ri, rj := find(i), find(j)
				if ri != rj {
					if ri > rj {
						ri, rj = rj, ri
					}
					parents[rj] = ri
				}
			}
		}
	}
	grouped := map[int][]ofdAxisLine{}
	var order []int
	for i, l := range lines {
		r := find(i)
		if _, ok := grouped[r]; !ok {
			order = append(order, r)
		}
		grouped[r] = append(grouped[r], l)
	}
	out := make([][]ofdAxisLine, 0, len(order))
	for _, r := range order {
		out = append(out, grouped[r])
	}
	return out
}

func ofdClusterCoordinates(values []float64) []float64 {
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	var clusters [][]float64
	for _, v := range sorted {
		if len(clusters) == 0 || v-clusters[len(clusters)-1][len(clusters[len(clusters)-1])-1] > ofdCoordTolerance {
			clusters = append(clusters, []float64{v})
		} else {
			clusters[len(clusters)-1] = append(clusters[len(clusters)-1], v)
		}
	}
	out := make([]float64, len(clusters))
	for i, c := range clusters {
		sum := 0.0
		for _, v := range c {
			sum += v
		}
		out[i] = sum / float64(len(c))
	}
	return out
}

func ofdComponentGrid(component []ofdAxisLine) ([]float64, []float64, ofdBox, bool) {
	var horizontal, vertical []ofdAxisLine
	var hCoords, vCoords []float64
	for _, l := range component {
		if l.horizontal {
			horizontal = append(horizontal, l)
			hCoords = append(hCoords, l.coord())
		} else {
			vertical = append(vertical, l)
			vCoords = append(vCoords, l.coord())
		}
	}
	if len(horizontal) < 2 || len(vertical) < 2 {
		return nil, nil, ofdBox{}, false
	}
	xs := ofdClusterCoordinates(vCoords)
	ys := ofdClusterCoordinates(hCoords)
	if len(xs) < 2 || len(ys) < 2 || (len(xs)-1)*(len(ys)-1) > ofdMaxGridCells {
		return nil, nil, ofdBox{}, false
	}
	left, right := xs[0], xs[len(xs)-1]
	top, bottom := ys[0], ys[len(ys)-1]
	filterCoord := func(lines []ofdAxisLine, coord float64) []ofdAxisLine {
		var out []ofdAxisLine
		for _, l := range lines {
			if math.Abs(l.coord()-coord) <= ofdCoordTolerance {
				out = append(out, l)
			}
		}
		return out
	}
	topOK := ofdCoversInterval(filterCoord(horizontal, top), left, right)
	bottomOK := ofdCoversInterval(filterCoord(horizontal, bottom), left, right)
	leftOK := ofdCoversInterval(filterCoord(vertical, left), top, bottom)
	rightOK := ofdCoversInterval(filterCoord(vertical, right), top, bottom)
	if !(topOK && bottomOK && leftOK && rightOK) {
		return nil, nil, ofdBox{}, false
	}
	return xs, ys, ofdBox{x0: left, y0: top, x1: right, y1: bottom}, true
}

func ofdCellIndex(values []float64, coord float64) (int, bool) {
	for i := 0; i+1 < len(values); i++ {
		if values[i]-ofdCoordTolerance <= coord && coord <= values[i+1]+ofdCoordTolerance {
			return i, true
		}
	}
	return 0, false
}

func ofdLogicalCells(xs, ys []float64, lines []ofdAxisLine) ([]ofdTableCell, bool) {
	rows, cols := len(ys)-1, len(xs)-1
	if rows <= 0 || cols <= 0 || rows*cols > ofdMaxGridCells {
		return nil, false
	}
	parents := make([]int, rows*cols)
	for i := range parents {
		parents[i] = i
	}
	var root func(int) int
	root = func(i int) int {
		for parents[i] != i {
			parents[i] = parents[parents[i]]
			i = parents[i]
		}
		return i
	}
	boundaryState := func(horizontal bool, coordinate, start, end float64) int {
		var aligned []ofdAxisLine
		for _, l := range lines {
			if l.horizontal == horizontal && math.Abs(l.coord()-coordinate) <= ofdCoordTolerance {
				aligned = append(aligned, l)
			}
		}
		if ofdCoversInterval(aligned, start, end) {
			return 1
		}
		for _, l := range aligned {
			a, b := l.interval()
			if math.Min(b, end)-math.Max(a, start) > ofdIntersectionTolerance {
				return -1
			}
		}
		return 0
	}
	type edge struct{ a, b int }
	var presentEdges []edge
	for row := 0; row < rows; row++ {
		for col := 0; col < cols; col++ {
			current := row*cols + col
			if col+1 < cols {
				state := boundaryState(false, xs[col+1], ys[row], ys[row+1])
				if state < 0 {
					return nil, false
				}
				if state == 0 {
					ra, rb := root(current), root(current+1)
					if ra != rb {
						parents[rb] = ra
					}
				} else {
					presentEdges = append(presentEdges, edge{current, current + 1})
				}
			}
			if row+1 < rows {
				state := boundaryState(true, ys[row+1], xs[col], xs[col+1])
				if state < 0 {
					return nil, false
				}
				if state == 0 {
					ra, rb := root(current), root(current+cols)
					if ra != rb {
						parents[rb] = ra
					}
				} else {
					presentEdges = append(presentEdges, edge{current, current + cols})
				}
			}
		}
	}
	for _, e := range presentEdges {
		if root(e.a) == root(e.b) {
			return nil, false
		}
	}
	groups := map[int][][2]int{}
	for idx := 0; idx < rows*cols; idx++ {
		r := root(idx)
		groups[r] = append(groups[r], [2]int{idx / cols, idx % cols})
	}
	var cells []ofdTableCell
	for _, members := range groups {
		top, left := members[0][0], members[0][1]
		bottom, right := top, left
		for _, m := range members {
			if m[0] < top {
				top = m[0]
			}
			if m[1] < left {
				left = m[1]
			}
			if m[0] > bottom {
				bottom = m[0]
			}
			if m[1] > right {
				right = m[1]
			}
		}
		bottom++
		right++
		if (bottom-top)*(right-left) != len(members) {
			return nil, false
		}
		cells = append(cells, ofdTableCell{row: top, col: left, endRow: bottom, endCol: right})
	}
	sort.Slice(cells, func(i, j int) bool {
		if cells[i].row != cells[j].row {
			return cells[i].row < cells[j].row
		}
		return cells[i].col < cells[j].col
	})
	return cells, true
}

type ofdTextLine struct {
	box      ofdBox
	hasBox   bool
	text     string
	order    int
	fontName string
	fontPt   float64
	bold     bool
	italic   bool
}

type ofdTable struct {
	box      ofdBox
	xs, ys   []float64
	cells    []ofdTableCell
	lines    []int // indices into page text lines
	consumed map[int]bool
	order    int
	td       *TableData
}

func ofdCellLines(table *ofdTable, lines []ofdTextLine) map[[2]int][]ofdTextLine {
	occupancy := map[[2]int][2]int{}
	for _, cell := range table.cells {
		for r := cell.row; r < cell.endRow; r++ {
			for c := cell.col; c < cell.endCol; c++ {
				occupancy[[2]int{r, c}] = [2]int{cell.row, cell.col}
			}
		}
	}
	out := map[[2]int][]ofdTextLine{}
	for _, idx := range table.lines {
		line := lines[idx]
		cx, cy := line.box.center()
		col, ok1 := ofdCellIndex(table.xs, cx)
		row, ok2 := ofdCellIndex(table.ys, cy)
		if !ok1 || !ok2 {
			continue
		}
		anchor, ok := occupancy[[2]int{row, col}]
		if !ok {
			continue
		}
		out[anchor] = append(out[anchor], line)
	}
	for _, items := range out {
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].box.y0 != items[j].box.y0 {
				return items[i].box.y0 < items[j].box.y0
			}
			if items[i].box.x0 != items[j].box.x0 {
				return items[i].box.x0 < items[j].box.x0
			}
			return items[i].order < items[j].order
		})
	}
	return out
}

func ofdBuildTableData(table *ofdTable, lines []ofdTextLine) *TableData {
	rows, cols := len(table.ys)-1, len(table.xs)-1
	td := &TableData{Rows: rows, Cols: cols}
	td.Cells = make([][]Cell, rows)
	for r := range td.Cells {
		td.Cells[r] = make([]Cell, cols)
	}
	cellLines := ofdCellLines(table, lines)
	for _, cell := range table.cells {
		if cell.row < 0 || cell.row >= rows || cell.col < 0 || cell.col >= cols {
			continue
		}
		items := cellLines[[2]int{cell.row, cell.col}]
		var parts []string
		for _, it := range items {
			if t := strings.TrimSpace(it.text); t != "" {
				parts = append(parts, t)
			}
		}
		if len(parts) == 0 {
			continue
		}
		c := Cell{Text: strings.Join(parts, "\n")}
		if cell.endRow-cell.row > 1 {
			c.RowSpan = cell.endRow - cell.row
		}
		if cell.endCol-cell.col > 1 {
			c.ColSpan = cell.endCol - cell.col
		}
		td.Cells[cell.row][cell.col] = c
	}
	return td
}

func ofdRecoverTables(axisLines []ofdAxisLine, lines []ofdTextLine) []*ofdTable {
	normalized := ofdNormalizeAxisLines(axisLines)
	if len(normalized) < 4 || len(lines) < 2 || len(normalized) > ofdMaxTableAxisLines {
		return nil
	}
	var candidates []*ofdTable
	for _, component := range ofdLineComponents(normalized) {
		xs, ys, box, ok := ofdComponentGrid(component)
		if !ok {
			continue
		}
		cells, ok := ofdLogicalCells(xs, ys, component)
		if !ok {
			continue
		}
		var contained []int
		for idx, line := range lines {
			if !line.hasBox {
				continue
			}
			cx, cy := line.box.center()
			if _, ok := ofdBoxIntersect(line.box, box); ok && box.x0 <= cx && cx <= box.x1 && box.y0 <= cy && cy <= box.y1 {
				contained = append(contained, idx)
			}
		}
		if len(contained) < 2 {
			continue
		}
		order := component[0].order
		for _, l := range component[1:] {
			if l.order < order {
				order = l.order
			}
		}
		consumed := make(map[int]bool, len(contained))
		for _, idx := range contained {
			consumed[idx] = true
		}
		candidates = append(candidates, &ofdTable{
			box: box, xs: xs, ys: ys, cells: cells, lines: contained, consumed: consumed, order: order,
		})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].box.area() != candidates[j].box.area() {
			return candidates[i].box.area() > candidates[j].box.area()
		}
		if candidates[i].box.y0 != candidates[j].box.y0 {
			return candidates[i].box.y0 < candidates[j].box.y0
		}
		return candidates[i].box.x0 < candidates[j].box.x0
	})
	var selected []*ofdTable
	for _, cand := range candidates {
		overlap := false
		for _, ex := range selected {
			if _, ok := ofdBoxIntersect(cand.box, ex.box); ok {
				overlap = true
				break
			}
		}
		if overlap {
			continue
		}
		// Require at least one cell with two or more lines (or at least two
		// lines falling inside cells), aligned with the DocVortex criterion.
		cellLines := ofdCellLines(cand, lines)
		total := 0
		for _, items := range cellLines {
			total += len(items)
		}
		if total < 2 {
			continue
		}
		cand.td = ofdBuildTableData(cand, lines)
		selected = append(selected, cand)
	}
	sort.SliceStable(selected, func(i, j int) bool {
		if selected[i].box.y0 != selected[j].box.y0 {
			return selected[i].box.y0 < selected[j].box.y0
		}
		if selected[i].box.x0 != selected[j].box.x0 {
			return selected[i].box.x0 < selected[j].box.x0
		}
		return selected[i].order < selected[j].order
	})
	return selected
}

// ofdBuildRawLines converts text objects into unmerged raw line entries (for
// table cell claiming), one line per text object.
func ofdBuildRawLines(items []ofdTextItem) []ofdTextLine {
	var out []ofdTextLine
	for _, it := range items {
		text := strings.TrimSpace(it.text)
		if text == "" {
			continue
		}
		line := ofdTextLine{text: text, order: len(out), fontName: it.fontName, fontPt: it.fontPt, bold: it.bold, italic: it.italic}
		if it.w > 0 && it.h > 0 {
			line.box = ofdBox{x0: it.x, y0: it.y, x1: it.x + it.w, y1: it.y + it.h}
			line.hasBox = true
		}
		out = append(out, line)
	}
	return out
}

// ofdMergeVisualLines clusters raw lines not consumed by tables into visual
// lines by vertical center; within a line, adjacent pieces are concatenated
// only when their gap is at most 0.8x the font size (and heights are similar),
// avoiding merging multi-column/side-by-side pieces into one line.
func ofdMergeVisualLines(lines []ofdTextLine) []ofdTextLine {
	if len(lines) == 0 {
		return nil
	}
	type piece struct {
		line ofdTextLine
		cy   float64
	}
	pieces := make([]piece, 0, len(lines))
	for _, l := range lines {
		cy := 0.0
		if l.hasBox {
			_, cy = l.box.center()
		}
		pieces = append(pieces, piece{line: l, cy: cy})
	}
	sort.SliceStable(pieces, func(i, j int) bool {
		if math.Abs(pieces[i].cy-pieces[j].cy) > 1e-9 {
			return pieces[i].cy < pieces[j].cy
		}
		if pieces[i].line.hasBox && pieces[j].line.hasBox && pieces[i].line.box.x0 != pieces[j].line.box.x0 {
			return pieces[i].line.box.x0 < pieces[j].line.box.x0
		}
		return pieces[i].line.order < pieces[j].line.order
	})
	type cluster struct {
		centerY float64
		pieces  []piece
	}
	var clusters []cluster
	for _, p := range pieces {
		h := 1.0
		if p.line.hasBox {
			h = math.Max(p.line.box.height(), 1)
		}
		tol := math.Max(0.6*h, 0.8)
		placed := false
		if len(clusters) > 0 {
			last := &clusters[len(clusters)-1]
			if math.Abs(p.cy-last.centerY) <= tol {
				last.pieces = append(last.pieces, p)
				placed = true
			}
		}
		if !placed {
			clusters = append(clusters, cluster{centerY: p.cy, pieces: []piece{p}})
		}
	}
	var out []ofdTextLine
	for _, cl := range clusters {
		sort.SliceStable(cl.pieces, func(i, j int) bool {
			if cl.pieces[i].line.hasBox && cl.pieces[j].line.hasBox && cl.pieces[i].line.box.x0 != cl.pieces[j].line.box.x0 {
				return cl.pieces[i].line.box.x0 < cl.pieces[j].line.box.x0
			}
			return cl.pieces[i].line.order < cl.pieces[j].line.order
		})
		var assembled *ofdTextLine
		for _, p := range cl.pieces {
			cur := p.line
			if assembled == nil {
				assembled = &cur
				continue
			}
			merge := false
			if assembled.hasBox && cur.hasBox {
				ha, hb := assembled.box.height(), cur.box.height()
				size := math.Min(ha, hb)
				if size > 0 && math.Max(ha, hb) <= 1.35*size {
					gap := cur.box.x0 - assembled.box.x1
					if gap >= -0.25*size && gap <= 0.8*size {
						merge = true
					}
				}
			}
			if merge {
				assembled.text += " " + cur.text
				assembled.box = ofdBoxUnion(assembled.box, cur.box)
				if cur.order < assembled.order {
					assembled.order = cur.order
				}
				if assembled.fontName == "" {
					assembled.fontName = cur.fontName
				}
				if assembled.fontPt == 0 {
					assembled.fontPt = cur.fontPt
				}
				if !assembled.bold {
					assembled.bold = cur.bold
				}
				if !assembled.italic {
					assembled.italic = cur.italic
				}
			} else {
				out = append(out, *assembled)
				curCopy := cur
				assembled = &curCopy
			}
		}
		if assembled != nil {
			out = append(out, *assembled)
		}
	}
	return out
}

// ofdPageEntry is a page entry participating in XYCut reading-order sorting.
type ofdPageEntry struct {
	kind    int // 0 text line, 1 table, 2 image
	lineIdx int
	table   *ofdTable
	img     ofdImageItem
	box     ofdBox
	hasBox  bool
	order   int
}

// ofdSortPageEntries sorts page entries with XYCut and returns the projection order.
func ofdSortPageEntries(entries []ofdPageEntry) []int {
	boxes := make([]xycut.Entry, len(entries))
	for i, e := range entries {
		var b [4]float64
		if e.hasBox && e.box.valid() {
			b = [4]float64{
				e.box.x0 * mmToPt, e.box.y0 * mmToPt,
				e.box.x1 * mmToPt, e.box.y1 * mmToPt,
			}
		}
		boxes[i] = xycut.Entry{BBox: b}
	}
	return xycut.Sort(boxes)
}

func ofdProvBox(b ofdBox) *Rect {
	return &Rect{
		X0: b.x0 * mmToPt,
		Y0: b.y0 * mmToPt,
		X1: b.x1 * mmToPt,
		Y1: b.y1 * mmToPt,
	}
}
