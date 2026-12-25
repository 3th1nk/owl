package ocr

// PP-DocLayoutV4 decoder (manifest box_format "detr"). The official ONNX export
// emits raw DETR query outputs instead of fused detection rows: [class_id,
// score, x1, y1, ..., x4, y4] rows in source-image pixels, the row count, each
// row's query index, and pairwise reading-order relation logits over the
// queries. The post-processing mirrors the pipeline the model authors ship for
// it (PaddleX layout_analysis with the PaddleOCR-VL layout settings, commit
// 2528f220): threshold, D2RO reading-order decoding, quad NMS, the large-image
// rule, containment merges, page clamping and the overlap filter. The
// pipeline's unclip ratio of 1.0 is the identity; formula splitting and the
// page deformation parameters (output 5) are not used.
//
// Two deliberate differences from upstream, because owl consumes the region
// list itself instead of feeding it to a VLM pipeline: the overlap filter
// keeps inline formulas (owl recognizes them per region) and reference blocks
// (their text lines need the region), where upstream drops every reference
// block and every inline formula that a host block covers by more than half.
// A self-intersecting quad counts both of its lobes (upstream's zero-buffer
// repair keeps one).

import (
	"fmt"
	"math"
	"slices"
	"sort"

	"github.com/gomlx/gomlx/core/tensors"

	"github.com/3th1nk/owl"
	"github.com/3th1nk/owl/internal/ocr/infer"
)

// validateDETRGraph checks the raw query outputs of the detr schema against
// the graph declaration: at least five outputs, with the query index and the
// two square relation matrices agreeing on their declared query count.
func validateDETRGraph(m *infer.Model) error {
	if m.NumOutputs() < 5 {
		return fmt.Errorf("box_format detr needs 5 outputs (rows, row count, query index, relation matrices), got %d", m.NumOutputs())
	}
	qi, rel, roor := m.OutputDims(2), m.OutputDims(3), m.OutputDims(4)
	if len(qi) != 2 || len(rel) != 3 || len(roor) != 3 {
		return fmt.Errorf("box_format detr outputs 2-4 must be [N,Q], [N,Q,Q], [N,Q,Q], got %v, %v, %v", qi, rel, roor)
	}
	if q := rel[1]; q > 0 && (rel[2] != q || roor[1] != q || roor[2] != q || qi[1] != q) {
		return fmt.Errorf("box_format detr relation outputs disagree on the query count: %v, %v, %v", qi, rel, roor)
	}
	return nil
}

// detrRow is one query kept after thresholding, in model output order.
type detrRow struct {
	class int
	score float64
	quad  [4][2]float64 // predicted corners, source-image pixels
	box   [4]int        // AABB of the quad: rounded, then clamped to the page
	qi    int           // query index into the relation matrices
	order int           // reading-order rank; rows of one query share it
}

// decodeLayoutDETR turns the raw query outputs of one page into regions in
// reading order. Outputs in graph order: rows, row count, per-row query index,
// relative-order logits and successor logits (both [queries x queries]).
func decodeLayoutDETR(outs []*tensors.Tensor, p layoutProfile, w, h int) ([]owl.LayoutRegion, error) {
	if len(outs) < 5 {
		return nil, fmt.Errorf("detr output contract needs 5 outputs, got %d", len(outs))
	}
	raw, err := detrFloats(outs[0])
	if err != nil {
		return nil, fmt.Errorf("detr rows: %w", err)
	}
	count, err := detrInts(outs[1])
	if err != nil {
		return nil, fmt.Errorf("detr row count: %w", err)
	}
	if len(count) == 0 {
		return nil, fmt.Errorf("detr row count output is empty")
	}
	qi, err := detrInts(outs[2])
	if err != nil {
		return nil, fmt.Errorf("detr query index: %w", err)
	}
	rel, err := detrFloats(outs[3])
	if err != nil {
		return nil, fmt.Errorf("detr relative-order logits: %w", err)
	}
	roor, err := detrFloats(outs[4])
	if err != nil {
		return nil, fmt.Errorf("detr successor logits: %w", err)
	}
	// The query count is the declared side of the relation matrices; the
	// query-index output has one entry per row.
	dims := outs[3].Shape().Dimensions
	nq := dims[len(dims)-1]
	if nq <= 0 || len(rel) != nq*nq || len(roor) != nq*nq {
		return nil, fmt.Errorf("detr relation matrices (%d and %d entries) do not match %d queries", len(rel), len(roor), nq)
	}
	num := max(0, min(count[0], len(raw)/10, len(qi)))
	rows := raw[:num*10]

	// Threshold: rows above the class threshold with a valid class id.
	kept := make([]detrRow, 0, 32)
	for i := 0; i < num; i++ {
		row := rows[i*10 : i*10+10]
		class := int(row[0])
		if class < 0 || class >= len(p.Labels) {
			continue
		}
		th := p.DefaultThresh
		if t, ok := p.PerClassThresh[p.Labels[class]]; ok {
			th = t
		}
		if float64(row[1]) <= th {
			continue
		}
		if qi[i] < 0 || qi[i] >= nq {
			return nil, fmt.Errorf("detr query index %d out of range (%d queries)", qi[i], nq)
		}
		r := detrRow{class: class, score: float64(row[1]), qi: qi[i]}
		for k := range r.quad {
			r.quad[k][0] = float64(row[2+2*k])
			r.quad[k][1] = float64(row[3+2*k])
		}
		r.box = detrRoundBox(r.quad)
		kept = append(kept, r)
	}

	// Reading order from the relation matrices.
	qis := make([]int, len(kept))
	for i := range kept {
		qis[i] = kept[i].qi
	}
	ranks := detrReadingOrder(qis, rel, roor, nq)
	for i := range kept {
		kept[i].order = ranks[i]
	}

	kept = detrNMS(kept)

	// Large-image rule: drop "image" boxes covering nearly the whole page,
	// unless every kept box is such an image.
	if len(kept) > 1 {
		if ii := slices.Index(p.Labels, "image"); ii >= 0 {
			areaThres := 0.93
			if w > h {
				areaThres = 0.82
			}
			large := make([]bool, len(kept))
			allLarge := true
			for i := range kept {
				large[i] = kept[i].class == ii && quadArea(kept[i].quad) > areaThres*float64(w)*float64(h)
				allLarge = allLarge && large[i]
			}
			if !allLarge {
				st := kept[:0]
				for i, r := range kept {
					if !large[i] {
						st = append(st, r)
					}
				}
				kept = st
			}
		}
	}
	kept = detrDropContained(kept, p.Labels)

	sort.SliceStable(kept, func(i, j int) bool { return kept[i].order < kept[j].order })

	// Clamp to the page; empty boxes go.
	boxes := make([]detrRow, 0, len(kept))
	for _, r := range kept {
		r.box = [4]int{max(0, r.box[0]), max(0, r.box[1]), min(w, r.box[2]), min(h, r.box[3])}
		if r.box[2] <= r.box[0] || r.box[3] <= r.box[1] {
			continue
		}
		boxes = append(boxes, r)
	}
	boxes = detrFilterOverlap(boxes, p.Labels)

	regions := make([]owl.LayoutRegion, len(boxes))
	for i, r := range boxes {
		regions[i] = owl.LayoutRegion{
			Class:  p.Labels[r.class],
			Score:  r.score,
			Box:    [4]float64{float64(r.box[0]), float64(r.box[1]), float64(r.box[2]), float64(r.box[3])},
			OrderA: float64(i),
			Poly:   r.quad,
		}
	}
	return regions, nil
}

// detrRoundBox is the AABB of the quad rounded half to even (numpy rounding).
func detrRoundBox(q [4][2]float64) [4]int {
	b := aabbOfPoly(q)
	for i := range b {
		b[i] = math.RoundToEven(b[i])
	}
	return [4]int{int(b[0]), int(b[1]), int(b[2]), int(b[3])}
}

// detrFloats reads a float32 tensor as a flat slice.
func detrFloats(t *tensors.Tensor) ([]float32, error) {
	var f []float32
	err := t.ConstFlatData(func(v any) {
		if a, ok := v.([]float32); ok {
			f = a
		}
	})
	if err != nil {
		return nil, err
	}
	if f == nil {
		return nil, fmt.Errorf("expected a float32 tensor")
	}
	return f, nil
}

// detrInts reads an int32 or int64 tensor as a flat slice.
func detrInts(t *tensors.Tensor) ([]int, error) {
	var out []int
	err := t.ConstFlatData(func(v any) {
		switch a := v.(type) {
		case []int32:
			out = make([]int, len(a))
			for i, x := range a {
				out[i] = int(x)
			}
		case []int64:
			out = make([]int, len(a))
			for i, x := range a {
				out[i] = int(x)
			}
		}
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, fmt.Errorf("expected an int32 or int64 tensor")
	}
	return out, nil
}

// detrReadingOrder returns the reading-order rank of each query index in qi
// (rows of one query share a rank). rel and roor are the [nq x nq] relation
// logits over all queries.
func detrReadingOrder(qi []int, rel, roor []float32, nq int) []int {
	ranks := make([]int, len(qi))
	if len(qi) <= 1 {
		return ranks
	}
	uq := append([]int(nil), qi...)
	sort.Ints(uq)
	uq = slices.Compact(uq)
	n := len(uq)
	subRel, subRoor := make([]float64, n*n), make([]float64, n*n)
	local := make(map[int]int, n)
	for a, qa := range uq {
		local[qa] = a
		for b, qb := range uq {
			subRel[a*n+b] = float64(rel[qa*nq+qb])
			subRoor[a*n+b] = float64(roor[qa*nq+qb])
		}
	}
	pos := detrOrder(subRoor, subRel, n)
	for i, q := range qi {
		ranks[i] = pos[local[q]]
	}
	return ranks
}

// detrOrder is the D2RO decoder: the reading-order rank of each of n nodes from
// the direct-successor logits (roor) and the global relative-order logits
// (rel), both n x n. Successor edges above zero form a graph; cycles are broken
// at their least confident edge; each connected component is topologically
// sorted with ties broken by precedence votes, and components are ordered by
// their mean vote.
func detrOrder(roor, rel []float64, n int) []int {
	var edges []detrEdge
	index := make(map[[2]int]int)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if i != j && roor[i*n+j] > 0 {
				index[[2]int{i, j}] = len(edges)
				edges = append(edges, detrEdge{i, j, roor[i*n+j]})
			}
		}
	}
	active := make([]bool, len(edges))
	for i := range active {
		active[i] = true
	}
	for {
		cycle := detrFindCycle(n, edges, active)
		if cycle == nil {
			break
		}
		lowest, lowConf := -1, 1e8
		for k, from := range cycle {
			if e, ok := index[[2]int{from, cycle[(k+1)%len(cycle)]}]; ok && active[e] && edges[e].conf < lowConf {
				lowest, lowConf = e, edges[e].conf
			}
		}
		if lowest < 0 {
			break
		}
		active[lowest] = false
	}

	// Connected components of the undirected view.
	parent := make([]int, n)
	for i := range parent {
		parent[i] = i
	}
	find := func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	for i, e := range edges {
		if active[i] {
			if ra, rb := find(e.from), find(e.to); ra != rb {
				parent[ra] = rb
			}
		}
	}
	var comps [][]int
	rootComp := make(map[int]int)
	for i := 0; i < n; i++ {
		r := find(i)
		if c, ok := rootComp[r]; ok {
			comps[c] = append(comps[c], i)
		} else {
			rootComp[r] = len(comps)
			comps = append(comps, []int{i})
		}
	}

	// Precedence votes: column sums of the sigmoid relative-order scores.
	votes := make([]float64, n)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if i != j {
				votes[j] += detrSigmoid(rel[i*n+j])
			}
		}
	}
	meanVote := make([]float64, len(comps))
	ranked := make([]int, len(comps))
	for ci, comp := range comps {
		s := 0.0
		for _, node := range comp {
			s += votes[node]
		}
		meanVote[ci] = s / float64(len(comp))
		ranked[ci] = ci
	}
	sort.SliceStable(ranked, func(a, b int) bool { return meanVote[ranked[a]] < meanVote[ranked[b]] })

	pos := make([]int, n)
	rank := 0
	for _, ci := range ranked {
		for _, node := range detrComponentOrder(comps[ci], edges, active, rel, n) {
			pos[node] = rank
			rank++
		}
	}
	return pos
}

type detrEdge struct {
	from, to int
	conf     float64
}

// detrFindCycle returns the nodes of the first cycle found by a depth-first
// search over the active edges (adjacency in edge order), or nil.
func detrFindCycle(n int, edges []detrEdge, active []bool) []int {
	graph := make([][]int, n)
	for i, e := range edges {
		if active[i] {
			graph[e.from] = append(graph[e.from], e.to)
		}
	}
	visited, onStack := make([]bool, n), make([]bool, n)
	var path []int
	var dfs func(v int) []int
	dfs = func(v int) []int {
		visited[v], onStack[v] = true, true
		path = append(path, v)
		for _, next := range graph[v] {
			if !visited[next] {
				if cycle := dfs(next); cycle != nil {
					return cycle
				}
			} else if onStack[next] {
				return append([]int(nil), path[slices.Index(path, next):]...)
			}
		}
		path = path[:len(path)-1]
		onStack[v] = false
		return nil
	}
	for v := 0; v < n; v++ {
		if !visited[v] {
			if cycle := dfs(v); cycle != nil {
				return cycle
			}
		}
	}
	return nil
}

// detrComponentOrder sorts one connected component topologically, choosing
// among the predecessor-free nodes the one with the highest vote sum against
// the other candidates. rel is the full [n x n] matrix over all nodes.
func detrComponentOrder(comp []int, edges []detrEdge, active []bool, rel []float64, n int) []int {
	if len(comp) == 1 {
		return comp
	}
	m := len(comp)
	local := make([]int, n)
	inComp := make([]bool, n)
	for k, node := range comp {
		local[node], inComp[node] = k, true
	}
	var mapped [][2]int
	for i, e := range edges {
		if active[i] && inComp[e.from] && inComp[e.to] {
			mapped = append(mapped, [2]int{local[e.from], local[e.to]})
		}
	}
	lrel := make([]float64, m*m)
	for a, na := range comp {
		for b, nb := range comp {
			lrel[a*m+b] = detrSigmoid(rel[na*n+nb])
		}
	}
	order := make([]int, m)
	for k, v := range detrTopoSort(m, mapped, lrel) {
		order[k] = comp[v]
	}
	return order
}

// detrTopoSort is Kahn's algorithm: at each step the predecessor-free node
// with the highest vote sum against the other candidates goes first.
func detrTopoSort(m int, edges [][2]int, rel []float64) []int {
	inDegree := make([]int, m)
	next := make([][]int, m)
	for _, e := range edges {
		next[e[0]] = append(next[e[0]], e[1])
		inDegree[e[1]]++
	}
	var candidates []int
	for v := 0; v < m; v++ {
		if inDegree[v] == 0 {
			candidates = append(candidates, v)
		}
	}
	order := make([]int, 0, m)
	for len(candidates) > 0 {
		best := 0
		if len(candidates) > 1 {
			bestScore := -1.0
			for ci, c := range candidates {
				score := 0.0
				for _, o := range candidates {
					if o != c {
						score += rel[c*m+o]
					}
				}
				if score > bestScore || (score == bestScore && c < candidates[best]) {
					bestScore, best = score, ci
				}
			}
		}
		v := candidates[best]
		candidates = append(candidates[:best], candidates[best+1:]...)
		order = append(order, v)
		for _, nb := range next[v] {
			if inDegree[nb]--; inDegree[nb] == 0 {
				candidates = append(candidates, nb)
			}
		}
	}
	return order
}

// detrSigmoid is stable for the +-1e4 masked logits.
func detrSigmoid(x float64) float64 {
	e := math.Exp(-math.Abs(x))
	if x >= 0 {
		return 1 / (1 + e)
	}
	return e / (1 + e)
}

// detrFilterOverlap removes overlapping boxes like the upstream filter: tiny
// boxes, and of two boxes whose overlap exceeds 70% of the smaller one the
// smaller by quad area, except pairs from the image/table/seal/chart family
// (see detrKeepPair). Inline formulas are not filtered against other classes
// (owl consumes them); two inline formulas overlapping by more than half keep
// the larger one. Reference blocks are kept.
func detrFilterOverlap(boxes []detrRow, labels []string) []detrRow {
	n := len(boxes)
	g := detrGeometry(boxes)
	inline := make([]bool, n)
	for i := range boxes {
		inline[i] = labels[boxes[i].class] == "inline_formula"
	}
	dropped := make([]bool, n)
	for i := range boxes {
		b := boxes[i].box
		if b[2]-b[0] < 6 || b[3]-b[1] < 6 {
			dropped[i] = true
		}
		for j := i + 1; j < n; j++ {
			if dropped[i] || dropped[j] {
				continue
			}
			ratio := g.overlap(i, j)
			switch {
			case inline[i] != inline[j]:
				continue // inline formula inside its host block
			case inline[i]:
				if ratio > 0.5 {
					detrDropSmaller(dropped, g.areas, i, j)
				}
			case ratio > 0.7 && !detrKeepPair(labels[boxes[i].class], labels[boxes[j].class]):
				detrDropSmaller(dropped, g.areas, i, j)
			}
		}
	}
	out := make([]detrRow, 0, n)
	for i, r := range boxes {
		if !dropped[i] {
			out = append(out, r)
		}
	}
	return out
}

// detrGeom is the quad geometry of a row list, built once for the quadratic passes.
type detrGeom struct {
	areas    []float64      // shoelace area: picks the larger box
	tris     [][2][3]detrXY // triangle cover of each quad
	polyArea []float64      // area of that cover
	aabb     [][4]float64
}

func detrGeometry(rows []detrRow) detrGeom {
	g := detrGeom{
		areas:    make([]float64, len(rows)),
		tris:     make([][2][3]detrXY, len(rows)),
		polyArea: make([]float64, len(rows)),
		aabb:     make([][4]float64, len(rows)),
	}
	for i := range rows {
		g.areas[i] = quadArea(rows[i].quad)
		g.tris[i] = quadTriangles(rows[i].quad)
		for _, t := range g.tris[i] {
			g.polyArea[i] += math.Abs(detrCross(t[0], t[1], t[2])) / 2
		}
		g.aabb[i] = aabbOfPoly(rows[i].quad)
	}
	return g
}

// inter is the area shared by two quads.
func (g detrGeom) inter(i, j int) float64 {
	return detrInterArea(g.tris[i], g.tris[j], g.aabb[i], g.aabb[j])
}

// overlap is the shared area relative to the smaller quad.
func (g detrGeom) overlap(i, j int) float64 {
	small := math.Min(g.polyArea[i], g.polyArea[j])
	if small <= 0 {
		return 0
	}
	return g.inter(i, j) / small
}

// detrNMS is the upstream layout NMS: in descending score order a box
// suppresses the remaining ones overlapping it with an IoU of at least 0.6
// within its class or 0.98 across classes.
func detrNMS(rows []detrRow) []detrRow {
	g := detrGeometry(rows)
	rank := make([]int, len(rows))
	for i := range rank {
		rank[i] = i
	}
	sort.SliceStable(rank, func(a, b int) bool { return rows[rank[a]].score > rows[rank[b]].score })
	out := make([]detrRow, 0, len(rows))
	for len(rank) > 0 {
		cur := rank[0]
		rank = rank[1:]
		out = append(out, rows[cur])
		rest := rank[:0]
		for _, i := range rank {
			union := g.polyArea[cur] + g.polyArea[i] - g.inter(cur, i)
			iou := 0.0
			if union > 0 {
				iou = g.inter(cur, i) / union
			}
			limit := 0.98
			if rows[cur].class == rows[i].class {
				limit = 0.6
			}
			if iou < limit {
				rest = append(rest, i)
			}
		}
		rank = rest
	}
	return out
}

// detrAbsorbing are the classes whose boxes absorb whatever lies inside them
// (upstream merge mode "large" in the PaddleOCR-VL pipeline).
var detrAbsorbing = []string{"chart", "display_formula", "doc_title", "inline_formula", "paragraph_title"}

// detrDropContained removes boxes with at least 90% of their area inside a box
// of an absorbing class.
func detrDropContained(rows []detrRow, labels []string) []detrRow {
	g := detrGeometry(rows)
	dropped := make([]bool, len(rows))
	for i := range rows {
		if g.polyArea[i] <= 0 {
			continue
		}
		for j := range rows {
			if i != j && slices.Contains(detrAbsorbing, labels[rows[j].class]) && g.inter(i, j)/g.polyArea[i] >= 0.9 {
				dropped[i] = true
				break
			}
		}
	}
	out := make([]detrRow, 0, len(rows))
	for i, r := range rows {
		if !dropped[i] {
			out = append(out, r)
		}
	}
	return out
}

func detrDropSmaller(dropped []bool, areas []float64, i, j int) {
	if areas[i] >= areas[j] {
		dropped[j] = true
	} else {
		dropped[i] = true
	}
}

// detrFamily are the classes whose overlaps with other classes upstream
// leaves alone (see detrKeepPair).
var detrFamily = []string{"image", "table", "seal", "chart"}

// detrKeepPair reports whether upstream leaves an overlapping pair alone: a
// box of the image/table/seal/chart family against a box of another class,
// unless that other class is a table outsider (table against text drops).
func detrKeepPair(li, lj string) bool {
	if li == lj {
		return false
	}
	liF, ljF := slices.Contains(detrFamily, li), slices.Contains(detrFamily, lj)
	if !liF && !ljF {
		return false
	}
	if li == "table" || lj == "table" {
		return liF && ljF
	}
	return true
}

// quadArea returns the shoelace area of a quad.
func quadArea(q [4][2]float64) float64 {
	return math.Abs(detrShoelace([4]detrXY{{q[0][0], q[0][1]}, {q[1][0], q[1][1]}, {q[2][0], q[2][1]}, {q[3][0], q[3][1]}})) / 2
}

type detrXY struct {
	x, y float64
}

func detrCross(o, a, b detrXY) float64 {
	return (a.x-o.x)*(b.y-o.y) - (a.y-o.y)*(b.x-o.x)
}

func detrShoelace(v [4]detrXY) float64 {
	s := 0.0
	for i := range v {
		j := (i + 1) % 4
		s += v[i].x*v[j].y - v[j].x*v[i].y
	}
	return s
}

// quadTriangles splits a quad into two triangles whose union is its interior:
// along the diagonal through a reflex vertex, or the two lobes of a
// self-intersecting quad (upstream repairs the latter with a zero buffer,
// which keeps a single lobe).
func quadTriangles(q [4][2]float64) [2][3]detrXY {
	v := [4]detrXY{{q[0][0], q[0][1]}, {q[1][0], q[1][1]}, {q[2][0], q[2][1]}, {q[3][0], q[3][1]}}
	if x, ok := detrSegCross(v[0], v[1], v[2], v[3]); ok {
		return [2][3]detrXY{{v[0], x, v[3]}, {v[1], v[2], x}}
	}
	if x, ok := detrSegCross(v[1], v[2], v[3], v[0]); ok {
		return [2][3]detrXY{{v[0], v[1], x}, {x, v[2], v[3]}}
	}
	orient := detrShoelace(v)
	for r := range v {
		if c := detrCross(v[(r+3)%4], v[r], v[(r+1)%4]); c*orient < 0 {
			return [2][3]detrXY{{v[r], v[(r+1)%4], v[(r+2)%4]}, {v[r], v[(r+2)%4], v[(r+3)%4]}}
		}
	}
	return [2][3]detrXY{{v[0], v[1], v[2]}, {v[0], v[2], v[3]}}
}

// detrSegCross returns the interior crossing point of segments p1-p2 and p3-p4.
func detrSegCross(p1, p2, p3, p4 detrXY) (detrXY, bool) {
	d1x, d1y := p2.x-p1.x, p2.y-p1.y
	d2x, d2y := p4.x-p3.x, p4.y-p3.y
	den := d1x*d2y - d1y*d2x
	if den == 0 {
		return detrXY{}, false
	}
	t := ((p3.x-p1.x)*d2y - (p3.y-p1.y)*d2x) / den
	u := ((p3.x-p1.x)*d1y - (p3.y-p1.y)*d1x) / den
	if t <= 0 || t >= 1 || u <= 0 || u >= 1 {
		return detrXY{}, false
	}
	return detrXY{p1.x + t*d1x, p1.y + t*d1y}, true
}

// detrInterArea returns the area shared by two quads, each given with its
// triangle cover and AABB; disjoint AABBs short-circuit.
func detrInterArea(ta, tb [2][3]detrXY, ba, bb [4]float64) float64 {
	if ba[2] <= bb[0] || bb[2] <= ba[0] || ba[3] <= bb[1] || bb[3] <= ba[1] {
		return 0
	}
	area := 0.0
	for _, a := range ta {
		for _, b := range tb {
			area += detrClipArea(a, b)
		}
	}
	return area
}

// detrClipArea returns the area of triangle a clipped by triangle b.
func detrClipArea(a, b [3]detrXY) float64 {
	if detrCross(a[0], a[1], a[2]) < 0 {
		a[1], a[2] = a[2], a[1]
	}
	if detrCross(b[0], b[1], b[2]) < 0 {
		b[1], b[2] = b[2], b[1]
	}
	var buf [2][8]detrXY
	cur, other := buf[0][:3], buf[1][:0]
	copy(cur, a[:])
	for i := 0; i < 3 && len(cur) > 0; i++ {
		c, d := b[i], b[(i+1)%3]
		other = other[:0]
		for j := range cur {
			p, q := cur[(j+len(cur)-1)%len(cur)], cur[j]
			pIn, qIn := detrCross(c, d, p) >= 0, detrCross(c, d, q) >= 0
			if pIn != qIn {
				pc, qc := detrCross(c, d, p), detrCross(c, d, q)
				t := pc / (pc - qc)
				other = append(other, detrXY{p.x + t*(q.x-p.x), p.y + t*(q.y-p.y)})
			}
			if qIn {
				other = append(other, q)
			}
		}
		cur, other = other, cur
	}
	if len(cur) < 3 {
		return 0
	}
	s := 0.0
	for i := range cur {
		j := (i + 1) % len(cur)
		s += cur[i].x*cur[j].y - cur[j].x*cur[i].y
	}
	return math.Abs(s) / 2
}
