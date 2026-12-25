package ocr

import (
	"embed"
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gomlx/gomlx/core/tensors"

	"github.com/3th1nk/owl"
)

// The fixtures under testdata/layout_detr are PP-DocLayoutV4 raw outputs (model
// SHA-256 47e158c8..., threshold 0.3) recorded 2026-12-26 on ten sample pages
// (newspaper, handwritten notes, exam and textbook pages with formulas, a
// table page, a Chinese textbook, a slide, Korean text), with the relation
// matrices compacted to the queries kept after thresholding. Each <id>.json
// holds the upstream post-processing result (PaddleX layout_analysis, commit
// 2528f220, PaddleOCR-VL layout settings) before ("pre") and after ("final")
// its overlap filter; "final" indexes "pre".

//go:embed testdata/layout_detr
var detrFixtures embed.FS

type detrOracleBox struct {
	Label      string      `json:"label"`
	Cls        int         `json:"cls"`
	Score      float64     `json:"score"`
	Coordinate []int       `json:"coordinate"`
	Quad       [][]float64 `json:"quad"`
}

type detrOraclePage struct {
	W     int             `json:"w"`
	H     int             `json:"h"`
	Pre   []detrOracleBox `json:"pre"`
	Final []detrOracleBox `json:"final"`
}

func TestLayoutDETRFixtures(t *testing.T) {
	p := defaultLayoutProfile()
	p.BoxFormat, p.DefaultThresh, p.OrderColumns, p.PerClassThresh = "detr", 0.3, 0, nil
	bins, err := filepath.Glob("testdata/layout_detr/*.bin")
	if err != nil || len(bins) == 0 {
		t.Fatalf("fixtures missing: %v ( %d )", err, len(bins))
	}
	slices.Sort(bins)
	for _, bin := range bins {
		name := strings.TrimSuffix(filepath.Base(bin), ".bin")
		raw, err := os.ReadFile(bin)
		if err != nil {
			t.Fatal(err)
		}
		count, q := int(int32(binary.LittleEndian.Uint32(raw))), int(int32(binary.LittleEndian.Uint32(raw[4:])))
		at := 8
		rows := detrTestF32(raw[at : at+count*40])
		at += count * 40
		qis := make([]int64, count)
		for i := range qis {
			qis[i] = int64(binary.LittleEndian.Uint64(raw[at+i*8:]))
		}
		at += count * 8
		rel := detrTestF32(raw[at : at+q*q*4])
		at += q * q * 4
		roor := detrTestF32(raw[at : at+q*q*4])
		at += q * q * 4
		if at != len(raw) {
			t.Fatalf("%s: %d trailing bytes", name, len(raw)-at)
		}
		var fx struct {
			W     int             `json:"w"`
			H     int             `json:"h"`
			Pre   []detrOracleBox `json:"pre"`
			Final []int           `json:"final"`
		}
		if err := json.Unmarshal(detrTestRead(t, "testdata/layout_detr", name+".json"), &fx); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		page := detrOraclePage{W: fx.W, H: fx.H, Pre: fx.Pre}
		for _, i := range fx.Final {
			page.Final = append(page.Final, fx.Pre[i])
		}
		got, err := decodeLayoutDETR(detrTestOutputs(rows, count, qis, rel, roor, q), p, page.W, page.H)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(got) == 0 {
			t.Fatalf("%s: no regions", name)
		}
		detrCompareOracle(t, name, got, page, p.Labels)
	}
}

// Oracle comparison on a dump directory (gated). Set OWL_LAYOUT_DETR_REF=<dump
// dir> and OWL_LAYOUT_DETR_ORACLE=<oracle.json> and run
//
//	go test ./ocr/ -run TestLayoutDETRAgainstOracle -v -count=1
//
// The dump dir holds raw PP-DocLayoutV4 outputs per page as little-endian flat
// files <tag>_out0.f32 (rows), <tag>_out2.i64 (query index) and
// <tag>_out{3,4}.f32 ([300 x 300] relation matrices); the oracle JSON holds
// "threshold" and per page (keyed by tag) the same reference lists as the
// fixtures.
func TestLayoutDETRAgainstOracle(t *testing.T) {
	dumpDir, oraclePath := os.Getenv("OWL_LAYOUT_DETR_REF"), os.Getenv("OWL_LAYOUT_DETR_ORACLE")
	if dumpDir == "" || oraclePath == "" {
		t.Skip("set OWL_LAYOUT_DETR_REF and OWL_LAYOUT_DETR_ORACLE to compare with the upstream reference")
	}
	var oracle struct {
		Threshold float64                   `json:"threshold"`
		Pages     map[string]detrOraclePage `json:"pages"`
	}
	if err := json.Unmarshal(detrTestRead(t, filepath.Dir(oraclePath), filepath.Base(oraclePath)), &oracle); err != nil {
		t.Fatal(err)
	}
	p := defaultLayoutProfile()
	p.BoxFormat, p.DefaultThresh, p.OrderColumns, p.PerClassThresh = "detr", oracle.Threshold, 0, nil
	names := make([]string, 0, len(oracle.Pages))
	for name := range oracle.Pages {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		page := oracle.Pages[name]
		rows := detrTestF32(detrTestRead(t, dumpDir, name+"_out0.f32"))
		qiRaw := detrTestRead(t, dumpDir, name+"_out2.i64")
		q := len(qiRaw) / 8
		qis := make([]int64, q)
		for i := range qis {
			qis[i] = int64(binary.LittleEndian.Uint64(qiRaw[i*8:]))
		}
		rel := detrTestF32(detrTestRead(t, dumpDir, name+"_out3.f32"))
		roor := detrTestF32(detrTestRead(t, dumpDir, name+"_out4.f32"))
		got, err := decodeLayoutDETR(detrTestOutputs(rows, len(rows)/10, qis, rel, roor, q), p, page.W, page.H)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		detrCompareOracle(t, name, got, page, p.Labels)
	}
	t.Logf("%d pages compared", len(names))
}

// detrTestOutputs builds the five decoder inputs from flat data.
func detrTestOutputs(rows []float32, count int, qis []int64, rel, roor []float32, q int) []*tensors.Tensor {
	return []*tensors.Tensor{
		tensors.FromFlatDataAndDimensions(rows, len(rows)/10, 10),
		tensors.FromFlatDataAndDimensions([]int32{int32(count)}, 1),
		tensors.FromFlatDataAndDimensions(qis, 1, len(qis)),
		tensors.FromFlatDataAndDimensions(rel, 1, q, q),
		tensors.FromFlatDataAndDimensions(roor, 1, q, q),
	}
}

// detrCompareOracle checks owl's regions against the upstream result: every
// class but inline formulas must equal the upstream final list as a sequence,
// and the inline formulas must run in the same relative order as upstream's
// pre-filter list, leaving out only boxes overlapping a kept inline formula by
// more than half.
func detrCompareOracle(t *testing.T, name string, got []owl.LayoutRegion, page detrOraclePage, labels []string) {
	t.Helper()
	coord := func(b detrOracleBox) [4]int {
		return [4]int{b.Coordinate[0], b.Coordinate[1], b.Coordinate[2], b.Coordinate[3]}
	}
	sameGeometry := func(r owl.LayoutRegion, b detrOracleBox) bool {
		if [4]int{int(r.Box[0]), int(r.Box[1]), int(r.Box[2]), int(r.Box[3])} != coord(b) {
			return false
		}
		for k := 0; k < 4; k++ {
			if math.Abs(r.Poly[k][0]-b.Quad[k][0]) > 1e-3 || math.Abs(r.Poly[k][1]-b.Quad[k][1]) > 1e-3 {
				return false
			}
		}
		return true
	}
	same := func(r owl.LayoutRegion, b detrOracleBox) bool {
		return r.Class == b.Label && math.Abs(r.Score-b.Score) <= 1e-6 && sameGeometry(r, b)
	}
	inline := func(class string) bool { return class == "inline_formula" }
	for _, b := range page.Pre {
		if labels[b.Cls] != b.Label {
			t.Fatalf("%s: label table mismatch: class %d is %q upstream, %q in owl", name, b.Cls, b.Label, labels[b.Cls])
		}
	}
	var gotRest, gotInline []owl.LayoutRegion
	for _, r := range got {
		if inline(r.Class) {
			gotInline = append(gotInline, r)
		} else {
			gotRest = append(gotRest, r)
		}
	}
	var wantRest, wantInline []detrOracleBox
	for _, b := range page.Pre {
		if inline(b.Label) {
			wantInline = append(wantInline, b)
		}
	}
	for _, b := range page.Final {
		if !inline(b.Label) && b.Label != "reference" {
			wantRest = append(wantRest, b)
		}
	}
	if len(gotRest) != len(wantRest) {
		t.Errorf("%s: %d regions, upstream %d", name, len(gotRest), len(wantRest))
	}
	for i := 0; i < len(gotRest) && i < len(wantRest); i++ {
		if !same(gotRest[i], wantRest[i]) {
			t.Errorf("%s: region %d of %d: got %s %.4f box=%v, upstream %s %.4f box=%v", name, i, len(wantRest),
				gotRest[i].Class, gotRest[i].Score, gotRest[i].Box, wantRest[i].Label, wantRest[i].Score, wantRest[i].Coordinate)
			break
		}
	}
	kept := 0
	for _, b := range wantInline {
		if kept < len(gotInline) && same(gotInline[kept], b) {
			kept++
			continue
		}
		covered := false
		for _, r := range gotInline {
			if detrTestOverlap(r.Poly, detrTestQuad(b)) > 0.5 {
				covered = true
				break
			}
		}
		if !covered {
			t.Errorf("%s: inline formula %s %.4f box=%v is missing or out of order", name, b.Label, b.Score, b.Coordinate)
		}
	}
	if kept != len(gotInline) {
		t.Errorf("%s: %d of %d inline formulas are not in the upstream pre-filter list", name, len(gotInline)-kept, len(gotInline))
	}
	for i, r := range got {
		if r.OrderA != float64(i) {
			t.Errorf("%s: region %d has order key %v", name, i, r.OrderA)
			break
		}
	}
}

func TestDETRDecode(t *testing.T) {
	p := defaultLayoutProfile()
	p.BoxFormat, p.DefaultThresh, p.OrderColumns, p.PerClassThresh = "detr", 0.3, 0, nil
	const (
		text, title, image, table, inline, reference, abstract = 22, 17, 14, 21, 15, 18, 0
	)
	rect := func(x1, y1, x2, y2 float32) [4][2]float64 {
		return [4][2]float64{{float64(x1), float64(y1)}, {float64(x2), float64(y1)}, {float64(x2), float64(y2)}, {float64(x1), float64(y2)}}
	}
	// One row per query, query index = row index; quads are axis-aligned.
	rows := []struct {
		class int
		score float32
		quad  [4][2]float64
	}{
		{text, 0.9, rect(10, 10, 110, 40)},         // kept
		{title, 0.95, rect(200, 10, 380, 30)},      // kept
		{text, 0.6, rect(210, 12, 370, 28)},        // inside the title: dropped (titles absorb)
		{image, 0.8, rect(10, 50, 200, 150)},       // kept
		{table, 0.9, rect(30, 60, 120, 140)},       // kept: table inside image
		{text, 0.7, rect(40, 70, 110, 100)},        // inside the table: dropped (table against text)
		{text, 0.7, rect(130, 70, 190, 100)},       // inside the image only: kept (family exception)
		{text, 0.9, rect(10, 170, 380, 200)},       // kept
		{inline, 0.8, rect(30, 175, 90, 195)},      // inline formula inside the text: kept
		{inline, 0.6, rect(32, 177, 88, 193)},      // inside the other inline formula: NMS
		{abstract, 0.25, rect(300, 220, 380, 240)}, // below the threshold
		{-1, 0.9, rect(200, 200, 300, 220)},        // no class
		{text, 0.9, rect(300, 10, 304, 20)},        // narrower than 6 px
		{reference, 0.9, rect(10, 250, 200, 270)},  // kept (owl keeps reference blocks)
		{text, 0.99, rect(380, 250, 450, 270)},     // clamped to the page
		{image, 0.85, rect(1, 1, 399, 299)},        // nearly the whole page: dropped
		{text, 0.5, rect(230, 220, 370, 245)},      // kept
		{text, 0.45, rect(232, 222, 368, 243)},     // mostly inside the previous text: NMS
	}
	flat := make([]float32, 0, len(rows)*10)
	for _, r := range rows {
		flat = append(flat, float32(r.class), r.score,
			float32(r.quad[0][0]), float32(r.quad[0][1]), float32(r.quad[1][0]), float32(r.quad[1][1]),
			float32(r.quad[2][0]), float32(r.quad[2][1]), float32(r.quad[3][0]), float32(r.quad[3][1]))
	}
	n := len(rows)
	qis := make([]int64, n)
	roor := make([]float32, n*n)
	for i := range qis {
		qis[i] = int64(i)
	}
	// Successor chain reference -> first text -> title; every other query is isolated.
	roor[13*n+0], roor[0*n+1] = 2, 2

	got, err := decodeLayoutDETR(detrTestOutputs(flat, n, qis, make([]float32, n*n), roor, n), p, 400, 300)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		class string
		score float64
		box   [4]float64
		quad  [4][2]float64
	}{
		{"reference", 0.9, [4]float64{10, 250, 200, 270}, rows[13].quad},
		{"text", 0.9, [4]float64{10, 10, 110, 40}, rows[0].quad},
		{"paragraph_title", 0.95, [4]float64{200, 10, 380, 30}, rows[1].quad},
		{"image", 0.8, [4]float64{10, 50, 200, 150}, rows[3].quad},
		{"table", 0.9, [4]float64{30, 60, 120, 140}, rows[4].quad},
		{"text", 0.7, [4]float64{130, 70, 190, 100}, rows[6].quad},
		{"text", 0.9, [4]float64{10, 170, 380, 200}, rows[7].quad},
		{"inline_formula", 0.8, [4]float64{30, 175, 90, 195}, rows[8].quad},
		{"text", 0.99, [4]float64{380, 250, 400, 270}, rows[14].quad},
		{"text", 0.5, [4]float64{230, 220, 370, 245}, rows[16].quad},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d regions, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		r := got[i]
		if r.Class != w.class || r.Box != w.box || r.Poly != w.quad || r.OrderA != float64(i) || math.Abs(r.Score-w.score) > 1e-6 {
			t.Errorf("region %d: got %s %.3f box=%v poly=%v order=%v, want %s %.3f box=%v", i,
				r.Class, r.Score, r.Box, r.Poly, r.OrderA, w.class, w.score, w.box)
		}
	}

	// Contract violations are reported, not panicked on.
	outs := detrTestOutputs(flat, n, qis, make([]float32, n*n), roor, n)
	if _, err := decodeLayoutDETR(outs[:4], p, 400, 300); err == nil {
		t.Errorf("missing relation outputs: expected an error")
	}
	qis[0] = int64(n)
	if _, err := decodeLayoutDETR(detrTestOutputs(flat, n, qis, make([]float32, n*n), roor, n), p, 400, 300); err == nil {
		t.Errorf("query index out of range: expected an error")
	}
}

func TestDETRReadingOrder(t *testing.T) {
	mat := func(n int, set map[[2]int]float64) []float64 {
		m := make([]float64, n*n)
		for k, v := range set {
			m[k[0]*n+k[1]] = v
		}
		return m
	}
	// Successor chain 2 -> 0 -> 1; node 3 is isolated and has the most
	// precedence votes, so it comes last.
	roor := mat(4, map[[2]int]float64{{2, 0}: 5, {0, 1}: 3})
	rel := mat(4, map[[2]int]float64{{0, 3}: 20, {1, 3}: 20, {2, 3}: 20, {3, 2}: 5})
	if got := detrOrder(roor, rel, 4); !slices.Equal(got, []int{1, 2, 0, 3}) {
		t.Errorf("chain + isolated node: ranks %v, want [1 2 0 3]", got)
	}
	// A cycle is broken at its least confident edge (2 -> 0).
	roor = mat(3, map[[2]int]float64{{0, 1}: 5, {1, 2}: 9, {2, 0}: 1})
	if got := detrOrder(roor, mat(3, nil), 3); !slices.Equal(got, []int{0, 1, 2}) {
		t.Errorf("cycle: ranks %v, want [0 1 2]", got)
	}
	// Two predecessor-free nodes: the one with the higher precedence sum goes first.
	roor = mat(3, map[[2]int]float64{{2, 0}: 4, {2, 1}: 4})
	rel = mat(3, map[[2]int]float64{{0, 1}: 3, {1, 0}: -3})
	if got := detrOrder(roor, rel, 3); !slices.Equal(got, []int{1, 2, 0}) {
		t.Errorf("vote tie-break: ranks %v, want [1 2 0]", got)
	}
	// Rows of one query share its rank. The matrices are reduced to the kept
	// queries {1, 2, 3}, which leaves no successor edge (the chain above runs
	// through query 0), so precedence votes order them 1, 2, 3.
	qis := []int{1, 3, 1, 2}
	rel32, roor32 := make([]float32, 16), make([]float32, 16)
	rel32[0*4+3], rel32[1*4+3], rel32[2*4+3], rel32[3*4+2] = 20, 20, 20, 5
	roor32[2*4+0], roor32[0*4+1] = 5, 3
	if got := detrReadingOrder(qis, rel32, roor32, 4); !slices.Equal(got, []int{0, 2, 0, 1}) {
		t.Errorf("shared query: ranks %v, want [0 2 0 1]", got)
	}
	if got := detrReadingOrder([]int{2, 2}, rel32, roor32, 4); !slices.Equal(got, []int{0, 0}) {
		t.Errorf("single query: ranks %v, want [0 0]", got)
	}
}

func TestQuadTrianglesAndIntersection(t *testing.T) {
	area := func(q [4][2]float64) float64 {
		s := 0.0
		for _, tr := range quadTriangles(q) {
			s += math.Abs(detrCross(tr[0], tr[1], tr[2])) / 2
		}
		return s
	}
	square := [4][2]float64{{0, 0}, {4, 0}, {4, 4}, {0, 4}}
	if got := area(square); got != 16 {
		t.Errorf("square area %v, want 16", got)
	}
	dart := [4][2]float64{{0, 0}, {2, 0}, {2, 2}, {1, 0.5}}
	if got := area(dart); got != 1.5 {
		t.Errorf("concave quad area %v, want 1.5", got)
	}
	bowTie := [4][2]float64{{0, 0}, {2, 2}, {2, 0}, {0, 2}}
	if got := area(bowTie); got != 2 {
		t.Errorf("self-intersecting quad area %v, want 2 (both lobes)", got)
	}
	inter := func(a, b [4][2]float64) float64 {
		return detrInterArea(quadTriangles(a), quadTriangles(b), aabbOfPoly(a), aabbOfPoly(b))
	}
	if got := inter(square, [4][2]float64{{2, 2}, {6, 2}, {6, 6}, {2, 6}}); got != 4 {
		t.Errorf("square overlap %v, want 4", got)
	}
	if got := inter(square, [4][2]float64{{2, 0}, {4, 2}, {2, 4}, {0, 2}}); got != 8 {
		t.Errorf("diamond inside square %v, want 8", got)
	}
	if got := inter(square, bowTie); got != 2 {
		t.Errorf("bow tie inside square %v, want 2", got)
	}
	if got := inter(dart, [4][2]float64{{0, 0}, {1, 0}, {1, 2}, {0, 2}}); math.Abs(got-0.25) > 1e-9 {
		t.Errorf("concave quad clipped at x=1 %v, want 0.25", got)
	}
	if got := inter(square, [4][2]float64{{4, 0}, {8, 0}, {8, 4}, {4, 4}}); got != 0 {
		t.Errorf("touching squares %v, want 0", got)
	}
	if got := quadArea(dart); got != 1.5 {
		t.Errorf("quadArea %v, want 1.5", got)
	}
}

func detrTestQuad(b detrOracleBox) [4][2]float64 {
	var q [4][2]float64
	for k := range q {
		q[k][0], q[k][1] = b.Quad[k][0], b.Quad[k][1]
	}
	return q
}

// detrTestOverlap is the overlap of two quads relative to the smaller one.
func detrTestOverlap(a, b [4][2]float64) float64 {
	ta, tb := quadTriangles(a), quadTriangles(b)
	area := func(t [2][3]detrXY) float64 {
		return (math.Abs(detrCross(t[0][0], t[0][1], t[0][2])) + math.Abs(detrCross(t[1][0], t[1][1], t[1][2]))) / 2
	}
	small := math.Min(area(ta), area(tb))
	if small <= 0 {
		return 0
	}
	return detrInterArea(ta, tb, aabbOfPoly(a), aabbOfPoly(b)) / small
}

func detrTestRead(t *testing.T, dir, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func detrTestF32(b []byte) []float32 {
	out := make([]float32, len(b)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return out
}
