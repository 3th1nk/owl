package ocr

// PP-DocLayoutV2 layout detection (P0-1 layout model batch): region routing,
// title signals and reading order. Weights are not embedded (204MB):
// owl.WithLayoutModelDir specifies the directory containing layout.onnx
// (official Apache-2.0 weights PaddlePaddle/PP-DocLayoutV2_onnx; sources and
// SHA-256 in docs/models.md). The per-model contract (input side, label table,
// thresholds, output schema) comes from the optional layout.json manifest
// beside the weights (layout_manifest.go); without one the embedded
// PP-DocLayoutV2 profile applies. Input BGR + x1/255; resizing uses imops
// bilinear (MinerU uses Lanczos; downsampling difference has negligible impact
// on mAP). Coordinates are already mapped back to source-image scale via
// scale_factor inside the graph; no post-processing scaling needed.

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os"

	"github.com/gomlx/gomlx/core/tensors"

	"github.com/3th1nk/owl"
	"github.com/3th1nk/owl/internal/ocr/imops"
	"github.com/3th1nk/owl/internal/ocr/infer"
)

// Debug environment switches, read once at package init (same rationale as
// the root package's switches: process-wide decision, one initialization
// read instead of per-call lookups).
var (
	layoutDebugEnabled = os.Getenv("OWL_LAYOUT_DEBUG") != ""
	layoutDumpPath     = os.Getenv("OWL_LAYOUT_DUMP")
)

// layout lazily compiles the layout model (loaded from external directory).
func (e *Engine) layout() (*infer.Exec, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.layoutExec != nil {
		return e.layoutExec, nil
	}
	if e.opts.LayoutModelDir == "" {
		return nil, errInvalid("layout model not configured: set WithLayoutModelDir to the directory containing layout.onnx")
	}
	prof, err := loadLayoutProfile(e.opts.LayoutModelDir)
	if err != nil {
		return nil, err
	}
	data, err := readModel(e.opts.LayoutModelDir, "layout.onnx")
	if err != nil {
		return nil, fmt.Errorf("ocr: layout model: %w", err)
	}
	m, err := infer.Load(data)
	if err != nil {
		return nil, fmt.Errorf("ocr: layout model: %w", err)
	}
	if err := validateProfileGraph(m, prof); err != nil {
		m.Finalize()
		return nil, fmt.Errorf("ocr: layout model: %w", err)
	}
	// Input order matches the model declarations (V2: im_shape/image/
	// scale_factor); the image is fed NHWC and transposed in-graph.
	side := prof.InputSide
	exec, err := m.Compile(e.backend, []int{1, 2}, []int{1, side, side, 3}, []int{1, 2})
	if err != nil {
		m.Finalize()
		return nil, fmt.Errorf("ocr: compile layout model: %w", err)
	}
	e.layoutModel, e.layoutExec, e.layoutProf = m, exec, prof
	return exec, nil
}

// RecognizeLayout recognizes layout regions of one image (coordinates in
// source image pixels). rgb is 8-bit RGB in row-major HxWx3. ctx may be nil;
// when canceled the engine returns a context error before the inference.
func (e *Engine) RecognizeLayout(ctx context.Context, w, h int, rgb []uint8) ([]owl.LayoutRegion, error) {
	if err := e.enter(); err != nil {
		return nil, err
	}
	defer e.leave()
	if err := pollCtx(ctx); err != nil {
		return nil, err
	}
	im := &imops.Image{W: w, H: h, RGB: rgb}
	exec, err := e.layout()
	if err != nil {
		return nil, err
	}
	prof := e.layoutProf
	side := prof.InputSide
	// Preprocessing: bilinear resize to the profile input side, RGB->BGR,
	// x1/255, NHWC layout
	sm := imops.ResizeF32(im, side, side)
	arr := make([]float32, side*side*3)
	for i := 0; i < side*side; i++ {
		arr[i*3+0] = sm[i*3+2] / 255
		arr[i*3+1] = sm[i*3+1] / 255
		arr[i*3+2] = sm[i*3+0] / 255
	}
	imShape := []float32{float32(side), float32(side)}
	scale := []float32{float32(side) / float32(im.H), float32(side) / float32(im.W)}
	if layoutDumpPath != "" {
		p := layoutDumpPath
		os.WriteFile(p+"_rgb.raw", im.RGB, 0644)
		b := make([]byte, len(arr)*4)
		for i, v := range arr {
			binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(v))
		}
		os.WriteFile(p+"_arr.f32", b, 0644)
		os.WriteFile(p+"_meta.txt", []byte(fmt.Sprintf("%d %d\n", im.W, im.H)), 0644)
	}
	imShapeT := tensors.FromFlatDataAndDimensions(imShape, 1, 2)
	arrT := tensors.FromFlatDataAndDimensions(arr, 1, side, side, 3)
	scaleT := tensors.FromFlatDataAndDimensions(scale, 1, 2)
	outs := exec.MustRun(imShapeT, arrT, scaleT)
	finalizeTensors(imShapeT, arrT, scaleT)
	defer finalizeTensors(outs...)
	var regions []owl.LayoutRegion
	if prof.BoxFormat == "detr" {
		// Raw query outputs (PP-DocLayoutV4): regions are decoded host-side.
		if regions, err = decodeLayoutDETR(outs, prof, im.W, im.H); err != nil {
			return nil, fmt.Errorf("ocr: layout model: %w", err)
		}
	} else {
		var dets []float32
		if err := outs[0].ConstFlatData(func(v any) {
			if f, ok := v.([]float32); ok {
				dets = f
			}
		}); err != nil {
			return nil, err
		}
		regions = parseLayoutRows(dets, prof)
	}
	if layoutDebugEnabled {
		for _, r := range regions {
			fmt.Printf("[dbg-region] %s %.2f box=%v\n", r.Class, r.Score, r.Box)
		}
	}
	return regions, nil
}

// RecognizeLayoutPage implements the owl.LayoutEngine interface. ctx may be
// nil; when canceled the engine returns a context error before the inference.
func (e *Engine) RecognizeLayoutPage(ctx context.Context, w, h int, rgb []uint8) ([]owl.LayoutRegion, error) {
	if err := e.enter(); err != nil {
		return nil, err
	}
	defer e.leave()
	return e.RecognizeLayout(ctx, w, h, rgb)
}

// RecognizeTableRegion implements the owl.TableRecognizer interface: crops the
// layout table region, shifts the OCR lines inside by the crop offset, and
// passes them to SLANet for cell text matching, returning logical grid cells.
func (e *Engine) RecognizeTableRegion(w, h int, rgb []uint8, box [4]float64, lines []owl.OCRLine) ([]owl.LayoutTableCell, error) {
	if err := e.enter(); err != nil {
		return nil, err
	}
	defer e.leave()
	x0 := int(math.Floor(math.Max(0, box[0])))
	y0 := int(math.Floor(math.Max(0, box[1])))
	x1 := int(math.Ceil(math.Min(float64(w), box[2])))
	y1 := int(math.Ceil(math.Min(float64(h), box[3])))
	cw, ch := x1-x0, y1-y0
	if cw < 60 || ch < 60 {
		return nil, nil
	}
	crop := make([]uint8, cw*ch*3)
	for y := 0; y < ch; y++ {
		srcBase := (y0+y)*w + x0
		dstBase := y * cw * 3
		for x := 0; x < cw; x++ {
			crop[dstBase+x*3] = rgb[(srcBase+x)*3]
			crop[dstBase+x*3+1] = rgb[(srcBase+x)*3+1]
			crop[dstBase+x*3+2] = rgb[(srcBase+x)*3+2]
		}
	}
	var cropLines []Line
	sumV, sumH := 0.0, 0.0
	for _, ol := range lines {
		inside := true
		poly := ol.Poly
		for i := range poly {
			px, py := poly[i][0]-float64(x0), poly[i][1]-float64(y0)
			if px < 0 || py < 0 || px > float64(cw) || py > float64(ch) {
				inside = false
				break
			}
			poly[i][0], poly[i][1] = px, py
		}
		if !inside {
			continue
		}
		// Orientation stats: lines with AABB height > 2x width count as vertical;
		// also accumulate total length in each direction (sumV/sumH) for criteria
		// and debugging
		minx, miny := math.Inf(1), math.Inf(1)
		maxx, maxy := math.Inf(-1), math.Inf(-1)
		for _, pt := range poly {
			minx = math.Min(minx, pt[0])
			miny = math.Min(miny, pt[1])
			maxx = math.Max(maxx, pt[0])
			maxy = math.Max(maxy, pt[1])
		}
		w, h := maxx-minx, maxy-miny
		if h > 2*w {
			sumV += h
		} else {
			sumH += w
		}
		cropLines = append(cropLines, Line{Poly: poly, Text: ol.Text})
	}
	if layoutDebugEnabled {
		fmt.Fprintf(os.Stderr, "[dbg] table region %v lines=%d vertical=%d sumV=%.0f sumH=%.0f\n", box, len(cropLines), countVerticalLines(cropLines), sumV, sumH)
	}
	// Rotated tables and wire-less table fallbacks are handled uniformly by RecognizeTableCrop
	res, err := e.RecognizeTableCrop(cw, ch, crop, cropLines)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, nil
	}
	out := make([]owl.LayoutTableCell, 0, len(res.Cells))
	for _, c := range res.Cells {
		if c.Text == "" {
			continue
		}
		out = append(out, owl.LayoutTableCell{
			Row: c.Row, Col: c.Col, RowSpan: c.RowSpan, ColSpan: c.ColSpan, Text: c.Text,
		})
	}
	return out, nil
}

// RecognizeTableCrop recognizes a cropped table-region image and its text lines
// (coordinates in im pixel system). Includes orientation normalization: when
// lines are mostly vertical (more than half have AABB height > 2x width), try
// clockwise and counterclockwise rotation once each and pick the direction with
// the higher strict line-match count (correct orientation gives high
// line-to-cell placement; wrong orientation yields near-zero overlap between
// vertical bars and horizontal cells); ties pick clockwise. Grid semantics
// (rows/cols/spans/text) are rotation-invariant, so no coordinate restoration
// is needed. Matches MinerU's 0/90/270 degree criterion.
//
// Wire-less tables (no grid lines, dotted lines, or whitespace columns) are
// handled by the geometric fallback inside RecognizeTable (see table_geo.go).
func (e *Engine) RecognizeTableCrop(w, h int, rgb []uint8, lines []Line) (*TableResult, error) {
	if err := e.enter(); err != nil {
		return nil, err
	}
	defer e.leave()
	if w <= 0 || h <= 0 || len(rgb) == 0 {
		return nil, nil
	}
	im := &imops.Image{W: w, H: h, RGB: rgb}
	vertical := countVerticalLines(lines)
	if len(lines) > 0 && vertical*2 > len(lines) {
		bestScore := -1
		var dbgScores [2]int
		var res *TableResult
		for di, cwDir := range [2]bool{true, false} {
			rc, rw, rh := rotCrop(im.RGB, im.W, im.H, cwDir)
			rl := rotLines(lines, im.W, im.H, cwDir)
			r2, err := e.RecognizeTable(rw, rh, rc, rl)
			if err != nil || r2 == nil {
				continue
			}
			dbgScores[di] = rotMatchScore(r2.Cells, rl)
			if dbgScores[di] > bestScore {
				res, bestScore = r2, dbgScores[di]
			}
		}
		if layoutDebugEnabled {
			fmt.Fprintf(os.Stderr, "[dbg] rotation trial cw=%d ccw=%d\n", dbgScores[0], dbgScores[1])
		}
		return res, nil
	}
	return e.RecognizeTable(im.W, im.H, im.RGB, lines)
}

// countVerticalLines counts vertical lines (AABB height > 2x width), the criterion for rotated tables.
func countVerticalLines(lines []Line) int {
	n := 0
	for _, l := range lines {
		minx, miny := math.Inf(1), math.Inf(1)
		maxx, maxy := math.Inf(-1), math.Inf(-1)
		for _, p := range l.Poly {
			minx = math.Min(minx, p[0])
			miny = math.Min(miny, p[1])
			maxx = math.Max(maxx, p[0])
			maxy = math.Max(maxy, p[1])
		}
		if maxy-miny > 2*(maxx-minx) {
			n++
		}
	}
	return n
}

// rotCrop rotates the crop 90 degrees: cwDir=true is clockwise (new row=x,
// col=old height-1-y), otherwise counterclockwise (new row=old width-1-x,
// col=y); the new image dimensions are always (old height, old width).
func rotCrop(crop []uint8, cw, ch int, cwDir bool) ([]uint8, int, int) {
	rot := make([]uint8, len(crop))
	for y := 0; y < ch; y++ {
		for x := 0; x < cw; x++ {
			src := (y*cw + x) * 3
			var dst int
			if cwDir {
				dst = (x*ch + (ch - 1 - y)) * 3
			} else {
				dst = ((cw-1-x)*ch + y) * 3
			}
			rot[dst] = crop[src]
			rot[dst+1] = crop[src+1]
			rot[dst+2] = crop[src+2]
		}
	}
	return rot, ch, cw
}

// rotLines rotates line boxes in the same direction as the crop. Poly is a
// fixed-size array, so copy each line by value first (mutating directly would
// pollute the input slice and the second direction would receive already
// rotated coordinates).
func rotLines(lines []Line, cw, ch int, cwDir bool) []Line {
	out := make([]Line, len(lines))
	for i := range lines {
		out[i] = lines[i]
		for j := range out[i].Poly {
			px, py := out[i].Poly[j][0], out[i].Poly[j][1]
			if cwDir {
				out[i].Poly[j][0], out[i].Poly[j][1] = float64(ch)-1-py, px
			} else {
				out[i].Poly[j][0], out[i].Poly[j][1] = py, float64(cw)-1-px
			}
		}
	}
	return out
}

// rotMatchScore counts strictly matched lines: a line AABB with IoU >= 0.5
// against some cell Box (in original crop dimensions) counts once. Guards
// against spurious matches: a false alignment only produces partial overlap
// with low IoU, unable to reach 0.5.
func rotMatchScore(cells []TableCell, lines []Line) int {
	n := 0
	for _, ln := range lines {
		minx, miny := math.Inf(1), math.Inf(1)
		maxx, maxy := math.Inf(-1), math.Inf(-1)
		for _, pt := range ln.Poly {
			minx = math.Min(minx, pt[0])
			miny = math.Min(miny, pt[1])
			maxx = math.Max(maxx, pt[0])
			maxy = math.Max(maxy, pt[1])
		}
		la := [4]float64{minx, miny, maxx, maxy}
		for _, c := range cells {
			if iouAABB(la, boxAABB(c.Box)) >= 0.5 {
				n++
				break
			}
		}
	}
	return n
}

// boxAABB computes the AABB of four corner points.
func boxAABB(b [8]float64) [4]float64 {
	minx, miny := math.Inf(1), math.Inf(1)
	maxx, maxy := math.Inf(-1), math.Inf(-1)
	for i := 0; i < 8; i += 2 {
		minx = math.Min(minx, b[i])
		maxx = math.Max(maxx, b[i])
		miny = math.Min(miny, b[i+1])
		maxy = math.Max(maxy, b[i+1])
	}
	return [4]float64{minx, miny, maxx, maxy}
}

// iouAABB returns the IoU of two AABBs.
func iouAABB(a, b [4]float64) float64 {
	iw := math.Min(a[2], b[2]) - math.Max(a[0], b[0])
	ih := math.Min(a[3], b[3]) - math.Max(a[1], b[1])
	if iw <= 0 || ih <= 0 {
		return 0
	}
	inter := iw * ih
	return inter / ((a[2]-a[0])*(a[3]-a[1]) + (b[2]-b[0])*(b[3]-b[1]) - inter)
}

// closeLayout releases the layout model (called by Close).
func (e *Engine) closeLayout() {
	if e.layoutExec != nil {
		e.layoutExec.Finalize()
	}
	e.layoutExec = nil
	e.layoutModel = nil
}
