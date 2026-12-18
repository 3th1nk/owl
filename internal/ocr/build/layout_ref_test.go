// Numerical cross-check of the layout model (PP-DocLayoutV2) against onnxruntime
// (M1/M2 modes): references are dumped by a script (one forward per page); the
// Go side compiles the full graph with CompileLayout, aligning [N,8] detected
// rows (class/score/box/reading-order key) and [B] boxes per page.
// Gated by env vars:
//
//	OWL_LAYOUT_REF  reference dump prefix (.image/.imshape/.scale/.dets/.counts)
//	OWL_LAYOUT_MODEL  layout ONNX path (default /tmp/layout-onnx/pp_doc_layoutv2.onnx,
//	                  official Apache-2.0 weights; see docs/models.md for download)
package build_test

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"sort"
	"testing"

	"github.com/gomlx/compute/gobackend"
	"github.com/gomlx/gomlx/core/tensors"

	"github.com/3th1nk/owl/internal/ocr/build"
	"github.com/3th1nk/owl/internal/ocr/onnx"
)

func readF32(t *testing.T, path string) []float32 {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("missing reference dump %s: %v", path, err)
	}
	out := make([]float32, len(raw)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[4*i:]))
	}
	return out
}

func TestLayoutReferenceCompare(t *testing.T) {
	prefix := os.Getenv("OWL_LAYOUT_REF")
	if prefix == "" {
		t.Skip("OWL_LAYOUT_REF (reference dump prefix) not set, skipping")
	}
	modelPath := os.Getenv("OWL_LAYOUT_MODEL")
	if modelPath == "" {
		modelPath = "/tmp/layout-onnx/pp_doc_layoutv2.onnx"
	}
	nchw := readF32(t, prefix+".image")
	imShape := readF32(t, prefix+".imshape")
	scale := readF32(t, prefix+".scale")
	wantDets := readF32(t, prefix+".dets")
	rawCounts, err := os.ReadFile(prefix + ".counts")
	if err != nil {
		t.Skipf("missing counts: %v", err)
	}
	const b, c, hh, w = 1, 3, 800, 800
	if len(nchw) != b*c*hh*w {
		t.Fatalf("image dump size %d != %d", len(nchw), b*c*hh*w)
	}
	nhwc := make([]float32, len(nchw))
	for cc := 0; cc < c; cc++ {
		for y := 0; y < hh; y++ {
			for x := 0; x < w; x++ {
				nhwc[(((y)*w)+x)*c+cc] = nchw[(((cc)*hh+y)*w)+x]
			}
		}
	}

	backend, err := gobackend.New("")
	if err != nil {
		t.Fatalf("backend: %v", err)
	}
	data, err := os.ReadFile(modelPath)
	if err != nil {
		t.Skipf("missing model: %v", err)
	}
	m, err := onnx.Parse(data)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	exec, err := build.CompileLayout(backend, m, build.Options{BatchSize: 1})
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	defer exec.Finalize()
	// Inputs in graph declaration order (im_shape/image/scale_factor); image is physical NHWC.
	outs := exec.MustRunLayout(
		tensors.FromFlatDataAndDimensions(imShape, 1, 2),
		tensors.FromFlatDataAndDimensions(nhwc, b, hh, w, c),
		tensors.FromFlatDataAndDimensions(scale, 1, 2),
	)
	if len(outs) != 2 {
		t.Fatalf("got %d outputs != 2", len(outs))
	}
	var gotDets []float32
	if err := outs[0].ConstFlatData(func(v any) { gotDets = v.([]float32) }); err != nil {
		t.Fatal(err)
	}
	if len(gotDets) != len(wantDets) {
		t.Fatalf("dets element count %d != %d", len(gotDets), len(wantDets))
	}
	// Set-pairing cross-check: row order is decided by TopK/argsort ties (owl
	// reorders by order key, so row order is irrelevant); greedily pair rows then
	// compare L-infinity distance.
	// 1e-2: cross-engine floating-point accumulation difference (gomlx vs ort
	// reduction order); measured reading-order sort gap >= 2.7e-2, far above this
	// threshold
	const tol = 1e-2
	cols := outs[0].Shape().Dimensions[1]
	rows := len(wantDets) / cols
	type pair struct {
		d    float64
		g, w int
	}
	var pairs []pair
	for i := 0; i < rows; i++ {
		for j := 0; j < rows; j++ {
			m := 0.0
			for k := 0; k < cols; k++ {
				if d := math.Abs(float64(gotDets[i*cols+k] - wantDets[j*cols+k])); d > m {
					m = d
				}
			}
			pairs = append(pairs, pair{m, i, j})
		}
	}
	sort.Slice(pairs, func(a, b int) bool { return pairs[a].d < pairs[b].d })
	usedG := map[int]bool{}
	usedW := map[int]bool{}
	maxDiff := 0.0
	unmatched := 0
	gotDist := map[int]float64{}
	for _, p := range pairs {
		if usedG[p.g] || usedW[p.w] {
			continue
		}
		usedG[p.g] = true
		usedW[p.w] = true
		gotDist[p.g] = p.d
		if p.d > maxDiff {
			maxDiff = p.d
		}
		if p.d > tol {
			unmatched++
		}
	}
	var gotCounts []int32
	if err := outs[1].ConstFlatData(func(v any) {
		switch x := v.(type) {
		case []int32:
			gotCounts = x
		case []int64:
			gotCounts = make([]int32, len(x))
			for i, y := range x {
				gotCounts[i] = int32(y)
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	wantCounts := make([]int32, len(rawCounts)/4)
	for i := range wantCounts {
		wantCounts[i] = int32(binary.LittleEndian.Uint32(rawCounts[4*i:]))
	}
	okCounts := len(gotCounts) == len(wantCounts)
	if okCounts {
		for i := range wantCounts {
			if gotCounts[i] != wantCounts[i] {
				okCounts = false
			}
		}
	}
	if unmatched > 0 || !okCounts {
		// Diagnostic: per-column diff pattern of rows over threshold (to find systematic offset)
		badList := []int{}
		for i := 0; i < rows; i++ {
			if gotDist[i] > tol {
				badList = append(badList, i)
			}
		}
		// prioritize the 4 worst rows
		sort.Slice(badList, func(a, b int) bool { return gotDist[badList[a]] > gotDist[badList[b]] })
		for _, i := range badList {
			if len(badList) > 0 && i != badList[0] && i != badList[1] && i != badList[2] && i != badList[3] {
				continue
			}
			bestJ, bestD := -1, math.Inf(1)
			for j := 0; j < rows; j++ {
				m := 0.0
				for k := 0; k < cols; k++ {
					if d := math.Abs(float64(gotDets[i*cols+k] - wantDets[j*cols+k])); d > m {
						m = d
					}
				}
				if m < bestD {
					bestD, bestJ = m, j
				}
			}
			var cols80 []string
			for k := 0; k < cols; k++ {
				cols80 = append(cols80, fmt.Sprintf("c%d:%.3f/%.3f", k, gotDets[i*cols+k], wantDets[bestJ*cols+k]))
			}
			t.Logf("unmatched got row %d vs want row %d (L∞=%.3f): %v", i, bestJ, bestD, cols80)
			if i > 12 {
				break
			}
		}
		t.Errorf("pairs over threshold %d/%d, max pair diff %.3e, counts match=%v", unmatched, rows, maxDiff, okCounts)
	}
	t.Logf("dets %d rows set-paired, max pair diff %.3e, over threshold %d, counts match=%v", rows, maxDiff, unmatched, okCounts)
}
