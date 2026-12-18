package raster

import (
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// shadeFunc is a PDF shading function (FunctionType 0-4): evaluates the input stackwise and fills out.
type shadeFunc interface {
	eval(in []float64, out []float64)
}

// shading is a parsed gradient shading (ShadingType 1 function-based, 2 axial,
// 3 radial, 4-7 mesh).
type shading struct {
	kind       int
	cs         colorSpace
	fn         shadeFunc
	domain     []float64
	coords     []float64
	extend     [2]bool
	matrix     matrix // Type 1 /Matrix (shading space -> user space)
	background *rgbColor
	mesh       *meshData // ShadingType 4-7
}

// patternSpec is a fill/stroke pattern (PatternType 1 tiling pattern / 2 shading pattern).
type patternSpec struct {
	kind    int
	shading *shading
	matrix  matrix

	// PatternType 1 (tiling pattern)
	stream    *syntax.Stream
	bbox      [4]float64
	xstep     float64
	ystep     float64
	paintType int // 1 colored / 2 uncolored
	baseColor rgbColor
}

func (r *renderer) floatArray(v syntax.Object) []float64 {
	arr, ok := r.resolve(v).(syntax.Array)
	if !ok {
		return nil
	}
	out := make([]float64, 0, len(arr))
	for _, item := range arr {
		if f, ok := numOf(r.resolve(item)); ok {
			out = append(out, f)
		} else {
			out = append(out, 0)
		}
	}
	return out
}

func (r *renderer) matrixOf(v syntax.Object) matrix {
	arr := r.floatArray(v)
	if len(arr) < 6 {
		return identity
	}
	return matrix{arr[0], arr[1], arr[2], arr[3], arr[4], arr[5]}
}

// parseShading parses a /Shading dictionary (types 1-7: function/axial/radial/mesh shading).
func (r *renderer) parseShading(obj syntax.Object) (*shading, error) {
	if obj == nil {
		return nil, errors.New("shading: missing")
	}
	obj = r.resolve(obj)
	var dict *syntax.Dict
	var stm *syntax.Stream
	switch t := obj.(type) {
	case *syntax.Stream:
		dict, stm = t.Dict, t
	case *syntax.Dict:
		dict = t
	default:
		return nil, errors.New("shading: not a dictionary")
	}
	st := int(intOf(r.resolve(dict.Get("ShadingType"))))
	if st < 1 || st > 7 {
		return nil, errors.New("shading: unsupported type")
	}
	sh := &shading{kind: st, cs: r.parseColorSpace(dict.Get("ColorSpace")), matrix: identity}
	if bg := r.floatArray(dict.Get("Background")); len(bg) > 0 {
		c := csValsToRGB(sh.cs, bg)
		sh.background = &c
	}
	if st >= 4 {
		if stm == nil {
			return nil, errors.New("shading: mesh gradient missing stream")
		}
		if fobj := dict.Get("Function"); fobj != nil {
			fn, err := r.parseFunction(fobj, 0)
			if err != nil || fn == nil {
				return nil, errors.New("shading: invalid Function")
			}
			sh.fn = fn
		}
		if err := r.parseMeshShading(sh, stm, st); err != nil {
			return nil, err
		}
		return sh, nil
	}
	if st == 1 {
		if arr := r.floatArray(dict.Get("Domain")); len(arr) >= 2 {
			sh.domain = arr
		} else {
			sh.domain = []float64{0, 1, 0, 1}
		}
		sh.matrix = r.matrixOf(dict.Get("Matrix"))
	} else {
		if arr := r.floatArray(dict.Get("Domain")); len(arr) >= 2 {
			sh.domain = arr
		} else {
			sh.domain = []float64{0, 1}
		}
		sh.coords = r.floatArray(dict.Get("Coords"))
		if st == 2 && len(sh.coords) < 4 {
			return nil, errors.New("shading: missing Coords")
		}
		if st == 3 && len(sh.coords) < 6 {
			return nil, errors.New("shading: missing Coords")
		}
		if ext, ok := r.resolve(dict.Get("Extend")).(syntax.Array); ok {
			for i := 0; i < 2 && i < len(ext); i++ {
				sh.extend[i] = truthy(r.resolve(ext[i]))
			}
		}
	}
	fn, err := r.parseFunction(dict.Get("Function"), 0)
	if err != nil || fn == nil {
		return nil, errors.New("shading: missing or invalid Function")
	}
	sh.fn = fn
	return sh, nil
}

// parsePattern parses a fill pattern resource (PatternType 1 tiling and PatternType 2 shading).
func (r *renderer) parsePattern(obj syntax.Object) *patternSpec {
	if obj == nil {
		return nil
	}
	obj = r.resolve(obj)
	var dict *syntax.Dict
	var stm *syntax.Stream
	switch t := obj.(type) {
	case *syntax.Stream:
		dict, stm = t.Dict, t
	case *syntax.Dict:
		dict = t
	default:
		return nil
	}
	pt := int(intOf(r.resolve(dict.Get("PatternType"))))
	if pt == 1 {
		if stm == nil {
			r.warn("tiling pattern missing content stream")
			return nil
		}
		bbox := r.floatArray(dict.Get("BBox"))
		if len(bbox) < 4 {
			r.warn("tiling pattern missing BBox")
			return nil
		}
		xs, _ := numOf(r.resolve(dict.Get("XStep")))
		ys, _ := numOf(r.resolve(dict.Get("YStep")))
		if xs == 0 || ys == 0 {
			r.warn("invalid tiling pattern step")
			return nil
		}
		ptype := int(intOf(r.resolve(dict.Get("PaintType"))))
		if ptype != 2 {
			ptype = 1
		}
		return &patternSpec{
			kind: 1, matrix: r.matrixOf(dict.Get("Matrix")),
			stream: stm,
			bbox:   [4]float64{bbox[0], bbox[1], bbox[2], bbox[3]},
			xstep:  xs, ystep: ys, paintType: ptype,
		}
	}
	if pt != 2 {
		r.warn("unsupported pattern type")
		return nil
	}
	sh, err := r.parseShading(dict.Get("Shading"))
	if err != nil {
		r.warn("failed to parse pattern shading")
		return nil
	}
	return &patternSpec{kind: 2, shading: sh, matrix: r.matrixOf(dict.Get("Matrix"))}
}

// shadingToDevice computes the shading-coordinate-space -> device-pixel transform (including the optional pattern matrix).
func shadingToDevice(sh *shading, patMatrix matrix, ctm matrix) matrix {
	if sh.kind == 1 {
		return mul(sh.matrix, mul(patMatrix, ctm))
	}
	return mul(patMatrix, ctm)
}

// evalAt evaluates the color at shading coordinate (sx,sy); ok=false means the point is not painted (outside the domain and no background).
func (sh *shading) evalAt(sx, sy float64, inBuf []float64, outBuf []float64) (rgbColor, bool) {
	switch sh.kind {
	case 1:
		x0, x1, y0, y1 := sh.domain[0], sh.domain[1], 0.0, 1.0
		if len(sh.domain) >= 4 {
			y0, y1 = sh.domain[2], sh.domain[3]
		}
		if x1 < x0 {
			x0, x1 = x1, x0
		}
		if y1 < y0 {
			y0, y1 = y1, y0
		}
		if sx < x0 || sx > x1 || sy < y0 || sy > y1 {
			if sh.background != nil {
				return *sh.background, true
			}
			return rgbColor{}, false
		}
		in := inBuf[:0]
		in = append(in, sx, sy)
		sh.fn.eval(in, outBuf)
		return csValsToRGB(sh.cs, outBuf), true
	case 2:
		x0, y0, x1, y1 := sh.coords[0], sh.coords[1], sh.coords[2], sh.coords[3]
		dx, dy := x1-x0, y1-y0
		den := dx*dx + dy*dy
		s := 0.0
		if den > 0 {
			s = ((sx-x0)*dx + (sy-y0)*dy) / den
		}
		t0, t1 := sh.domain[0], sh.domain[1]
		var u float64
		switch {
		case s < 0:
			if !sh.extend[0] {
				if sh.background != nil {
					return *sh.background, true
				}
				return rgbColor{}, false
			}
			u = t0
		case s > 1:
			if !sh.extend[1] {
				if sh.background != nil {
					return *sh.background, true
				}
				return rgbColor{}, false
			}
			u = t1
		default:
			u = t0 + s*(t1-t0)
		}
		inBuf[0] = u
		sh.fn.eval(inBuf[:1], outBuf)
		return csValsToRGB(sh.cs, outBuf), true
	case 3:
		x0, y0, r0 := sh.coords[0], sh.coords[1], sh.coords[2]
		x1, y1, r1 := sh.coords[3], sh.coords[4], sh.coords[5]
		dcx, dcy, dr := x1-x0, y1-y0, r1-r0
		fx, fy := sx-x0, sy-y0
		A := dcx*dcx + dcy*dcy - dr*dr
		B := -2 * (fx*dcx + fy*dcy + r0*dr)
		C := fx*fx + fy*fy - r0*r0
		s := -1.0
		if math.Abs(A) < 1e-12 {
			if math.Abs(B) > 1e-12 {
				s = -C / B
				if r0+s*dr < 0 {
					s = -1
				}
			}
		} else {
			disc := B*B - 4*A*C
			if disc >= 0 {
				sq := math.Sqrt(disc)
				roots := [2]float64{(-B - sq) / (2 * A), (-B + sq) / (2 * A)}
				if roots[1] < roots[0] {
					roots[0], roots[1] = roots[1], roots[0]
				}
				for _, rt := range roots {
					if rt >= -1e-9 && rt <= 1+1e-9 && r0+rt*dr >= -1e-9 {
						if rt < 0 {
							rt = 0
						}
						if rt > 1 {
							rt = 1
						}
						s = rt
						break
					}
				}
			}
		}
		t0, t1 := sh.domain[0], sh.domain[1]
		var u float64
		if s < 0 {
			// No valid root: determine whether the point is inside the start circle (start side) or outside (end side)
			d0 := fx*fx + fy*fy
			gx, gy := sx-x1, sy-y1
			d1 := gx*gx + gy*gy
			if d0 <= r0*r0 {
				if !sh.extend[0] {
					if sh.background != nil {
						return *sh.background, true
					}
					return rgbColor{}, false
				}
				u = t0
			} else {
				_ = d1
				if !sh.extend[1] {
					if sh.background != nil {
						return *sh.background, true
					}
					return rgbColor{}, false
				}
				u = t1
			}
		} else {
			u = t0 + s*(t1-t0)
		}
		inBuf[0] = u
		sh.fn.eval(inBuf[:1], outBuf)
		return csValsToRGB(sh.cs, outBuf), true
	}
	return rgbColor{}, false
}

func (r *renderer) outComps(cs colorSpace) int {
	if len(cs.palette) > 0 && cs.kind == csIndexed {
		return 1
	}
	if cs.comps > 0 {
		return cs.comps
	}
	return 3
}

// pixelColor evaluates the shading color at a device pixel center (reuses caller buffers to reduce allocations).
func (sh *shading) pixelColor(devToShade matrix, px, py float64, inBuf, outBuf []float64) (rgbColor, bool) {
	if len(inBuf) < 2 {
		inBuf = make([]float64, 2)
	}
	sx, sy := devToShade.apply(px, py)
	return sh.evalAt(sx, sy, inBuf, outBuf)
}

// paintShading paints a shading within the current clip region (sh operator).
func (r *renderer) paintShading(sh *shading, shadeToDev matrix, clip *clipMask, alpha float64, mode blendMode) {
	if sh == nil || alpha <= 0 {
		return
	}
	if sh.mesh != nil {
		r.paintMeshShading(sh, shadeToDev, clip, nil, alpha, mode)
		return
	}
	devToShade, ok := shadeToDev.invert()
	if !ok {
		return
	}
	x0, y0, x1, y1 := 0, 0, r.cw, r.ch
	if clip != nil {
		x0, y0, x1, y1 = clip.x0, clip.y0, clip.x1, clip.y1
	}
	// Type 1: intersect with the device bounding box of the transformed domain rectangle to reduce scanning
	if sh.kind == 1 && len(sh.domain) >= 2 {
		dx0, dx1, dy0, dy1 := sh.domain[0], sh.domain[1], 0.0, 1.0
		if len(sh.domain) >= 4 {
			dy0, dy1 = sh.domain[2], sh.domain[3]
		}
		// Device bbox of the domain rectangle transformed by shadeToDev (outside-domain background ignored)
		minX, minY := math.Inf(1), math.Inf(1)
		maxX, maxY := math.Inf(-1), math.Inf(-1)
		for _, c := range [4][2]float64{{dx0, dy0}, {dx1, dy0}, {dx1, dy1}, {dx0, dy1}} {
			x, y := shadeToDev.apply(c[0], c[1])
			minX, maxX = math.Min(minX, x), math.Max(maxX, x)
			minY, maxY = math.Min(minY, y), math.Max(maxY, y)
		}
		if ix0 := int(math.Floor(minX)); ix0 > x0 {
			x0 = ix0
		}
		if iy0 := int(math.Floor(minY)); iy0 > y0 {
			y0 = iy0
		}
		if ix1 := int(math.Ceil(maxX)); ix1 < x1 {
			x1 = ix1
		}
		if iy1 := int(math.Ceil(maxY)); iy1 < y1 {
			y1 = iy1
		}
	}
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > r.cw {
		x1 = r.cw
	}
	if y1 > r.ch {
		y1 = r.ch
	}
	inBuf := make([]float64, 2)
	outN := r.outComps(sh.cs)
	outBuf := make([]float64, outN)
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			a := alpha
			if clip != nil {
				m := clip.a[y*clip.w+x]
				if m == 0 {
					continue
				}
				a *= float64(m) / 255
			}
			col, ok := sh.pixelColor(devToShade, float64(x)+0.5, float64(y)+0.5, inBuf, outBuf)
			if !ok {
				continue
			}
			r.canvas.blend(x, y, col, a, mode)
		}
	}
}

// fillPathWithPattern fills a path with a shading pattern (clipped by path coverage).
func (r *renderer) fillPathWithPattern(p path, rule fillRule, pat *patternSpec, alpha float64, clip *clipMask, mode blendMode) {
	if pat == nil || alpha <= 0 {
		return
	}
	if pat.kind == 1 {
		r.fillPathWithTiling(p, rule, pat, alpha, clip, mode)
		return
	}
	if pat.kind != 2 || pat.shading == nil {
		return
	}
	sh := pat.shading
	// The Matrix of a shading pattern (PatternType 2) is in the parent content
	// stream's default user space and is not affected by the current CTM's
	// content stream cm (ISO 32000 8.7.3; consistent with Ghostscript).
	shadeToDev := shadingToDevice(sh, pat.matrix, r.baseCTM)
	cov := rasterize(closeForFill(p), rule, r.cw, r.ch)
	if cov == nil {
		return
	}
	if sh.mesh != nil {
		r.paintMeshShading(sh, shadeToDev, clip, cov, alpha, mode)
		return
	}
	devToShade, ok := shadeToDev.invert()
	if !ok {
		return
	}
	inBuf := make([]float64, 2)
	outBuf := make([]float64, r.outComps(sh.cs))
	for y := 0; y < cov.h; y++ {
		py := cov.y0 + y
		if py < 0 || py >= r.ch {
			continue
		}
		row := cov.a[y*cov.w : (y+1)*cov.w]
		for x := 0; x < cov.w; x++ {
			m := row[x]
			if m == 0 {
				continue
			}
			px := cov.x0 + x
			if px < 0 || px >= r.cw {
				continue
			}
			a := float64(m) / 255 * alpha
			if clip != nil {
				a *= float64(clip.a[py*clip.w+px]) / 255
			}
			if a <= 0 {
				continue
			}
			col, ok := sh.pixelColor(devToShade, float64(px)+0.5, float64(py)+0.5, inBuf, outBuf)
			if !ok {
				continue
			}
			r.canvas.blend(px, py, col, a, mode)
		}
	}
}

// fillPathWithTiling fills a path with a PatternType 1 tiling pattern: first
// renders one pattern cell as a transparent tile at device resolution, then
// samples it modulo XStep/YStep for tiling.
func (r *renderer) fillPathWithTiling(p path, rule fillRule, pat *patternSpec, alpha float64, clip *clipMask, mode blendMode) {
	if r.depth >= 16 {
		r.warn("pattern recursion too deep; skipped")
		return
	}
	patToDev := mul(pat.matrix, r.gs.ctm)
	devToPat, ok := patToDev.invert()
	if !ok {
		return
	}
	bx0, by0, bx1, by1 := pat.bbox[0], pat.bbox[1], pat.bbox[2], pat.bbox[3]
	if bx1 < bx0 {
		bx0, bx1 = bx1, bx0
	}
	if by1 < by0 {
		by0, by1 = by1, by0
	}
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, c := range [4][2]float64{{bx0, by0}, {bx1, by0}, {bx1, by1}, {bx0, by1}} {
		x, y := patToDev.apply(c[0], c[1])
		minX, maxX = math.Min(minX, x), math.Max(maxX, x)
		minY, maxY = math.Min(minY, y), math.Max(maxY, y)
	}
	tileX0, tileY0 := int(math.Floor(minX)), int(math.Floor(minY))
	tw, th := int(math.Ceil(maxX))-tileX0, int(math.Ceil(maxY))-tileY0
	if tw <= 0 || th <= 0 || int64(tw)*int64(th) > int64(r.maxPixels) {
		if int64(tw)*int64(th) > int64(r.maxPixels) {
			r.warn("tiling pattern cell too large; skipped")
		}
		return
	}
	tileDev := mul(patToDev, translate(-float64(tileX0), -float64(tileY0)))
	sub := &renderer{
		pdf:       r.pdf,
		ctx:       r.ctx,
		canvas:    newTransparentCanvas(tw, th),
		cw:        tw,
		ch:        th,
		limits:    r.limits,
		maxPixels: r.maxPixels,
		userToDev: tileDev,
		baseCTM:   tileDev,
		fontCache: r.fontCache,
		sfntCache: r.sfntCache,
		active:    map[*syntax.Stream]bool{},
		tm:        identity,
		tlm:       identity,
		depth:     r.depth + 1,
		warnings:  r.warnings,
	}
	sub.gs = gstate{
		ctm:         tileDev,
		fill:        black,
		stroke:      black,
		fillCS:      colorSpace{kind: csGray, comps: 1},
		strokeCS:    colorSpace{kind: csGray, comps: 1},
		fillAlpha:   1,
		strokeAlpha: 1,
		lineWidth:   1,
		miterLimit:  10,
		hScale:      1,
	}
	if pat.paintType == 2 {
		sub.gs.fill = pat.baseColor
		sub.gs.stroke = pat.baseColor
	}
	p0 := applyPt(tileDev, bx0, by0)
	p1 := applyPt(tileDev, bx1, by0)
	p2 := applyPt(tileDev, bx1, by1)
	p3 := applyPt(tileDev, bx0, by1)
	bboxClip := path{{pts: []point{p0, p1, p2, p3}, closed: true}}
	sub.gs.clip = intersectClip(fullClip(tw, th), bboxClip, fillNonZero, tw, th)
	var pres *resources
	if rd, ok := r.resolve(pat.stream.Dict.Get("Resources")).(*syntax.Dict); ok {
		pres = &resources{r: sub, dict: rd, parent: r.res}
	} else {
		pres = r.res
	}
	content := r.pdf.ReadStreamData(pat.stream)
	_ = sub.runContent(content, pres)
	tile := sub.canvas

	cov := rasterize(closeForFill(p), rule, r.cw, r.ch)
	if cov == nil {
		return
	}
	xs, ys := math.Abs(pat.xstep), math.Abs(pat.ystep)
	if xs == 0 || ys == 0 {
		return
	}
	for y := 0; y < cov.h; y++ {
		py := cov.y0 + y
		if py < 0 || py >= r.ch {
			continue
		}
		row := cov.a[y*cov.w : (y+1)*cov.w]
		for x := 0; x < cov.w; x++ {
			m := row[x]
			if m == 0 {
				continue
			}
			px := cov.x0 + x
			if px < 0 || px >= r.cw {
				continue
			}
			a := float64(m) / 255 * alpha
			if clip != nil {
				a *= float64(clip.a[py*clip.w+px]) / 255
			}
			if a <= 0 {
				continue
			}
			dx, dy := devToPat.apply(float64(px)+0.5, float64(py)+0.5)
			lx := bx0 + posMod(dx-bx0, xs)
			ly := by0 + posMod(dy-by0, ys)
			qx, qy := patToDev.apply(lx, ly)
			tx := int(math.Floor(qx - float64(tileX0)))
			ty := int(math.Floor(qy - float64(tileY0)))
			if tx < 0 || ty < 0 || tx >= tw || ty >= th {
				continue
			}
			o := (ty*tw + tx) * 4
			ta := tile.pix[o+3]
			if ta == 0 {
				continue
			}
			col := rgbColor{tile.pix[o], tile.pix[o+1], tile.pix[o+2]}
			r.canvas.blend(px, py, col, a*float64(ta)/255, mode)
		}
	}
}

func posMod(v, step float64) float64 {
	if step <= 0 {
		return v
	}
	m := math.Mod(v, step)
	if m < 0 {
		m += step
	}
	return m
}

// Functions (FunctionType 0-4).

func (r *renderer) parseFunction(obj syntax.Object, depth int) (shadeFunc, error) {
	if obj == nil || depth > 8 {
		return nil, errors.New("function: missing or nested too deep")
	}
	obj = r.resolve(obj)
	var dict *syntax.Dict
	var stm *syntax.Stream
	switch t := obj.(type) {
	case *syntax.Stream:
		dict, stm = t.Dict, t
	case *syntax.Dict:
		dict = t
	default:
		return nil, errors.New("function: not a dictionary")
	}
	ft := int(intOf(r.resolve(dict.Get("FunctionType"))))
	domain := r.floatArray(dict.Get("Domain"))
	rangeArr := r.floatArray(dict.Get("Range"))
	clampRange := func(out []float64) {
		if len(rangeArr) >= 2*len(out) {
			for i := range out {
				lo, hi := rangeArr[2*i], rangeArr[2*i+1]
				if lo > hi {
					lo, hi = hi, lo
				}
				if out[i] < lo {
					out[i] = lo
				}
				if out[i] > hi {
					out[i] = hi
				}
			}
		}
	}
	switch ft {
	case 0, 1:
		data := []byte(nil)
		if stm != nil {
			data = r.pdf.ReadStreamData(stm)
		}
		bits := int(intOf(r.resolve(dict.Get("BitsPerSample"))))
		if bits <= 0 {
			bits = 8
		}
		sizeArr := r.floatArray(dict.Get("Size"))
		size := make([]int, len(sizeArr))
		total := 1
		for i, v := range sizeArr {
			size[i] = int(v)
			if size[i] <= 0 {
				size[i] = 1
			}
			if total <= 1<<24/size[i] {
				total *= size[i]
			}
		}
		enc := r.floatArray(dict.Get("Encode"))
		dec := r.floatArray(dict.Get("Decode"))
		return &sampledFunc{
			domain: domain, size: size, bits: bits, data: data,
			encode: enc, decode: dec, total: total, clamp: clampRange,
		}, nil
	case 2:
		if len(domain) < 2 {
			domain = []float64{0, 1}
		}
		c0 := r.floatArray(dict.Get("C0"))
		c1 := r.floatArray(dict.Get("C1"))
		n := 1.0
		if v, ok := numOf(r.resolve(dict.Get("N"))); ok {
			n = v
		}
		return &expFunc{domain: domain, c0: c0, c1: c1, n: n, clamp: clampRange}, nil
	case 3:
		if len(domain) < 2 {
			domain = []float64{0, 1}
		}
		funcsArr, ok := r.resolve(dict.Get("Functions")).(syntax.Array)
		if !ok || len(funcsArr) == 0 {
			return nil, errors.New("function: stitching missing sub-functions")
		}
		var subs []shadeFunc
		for _, item := range funcsArr {
			fn, err := r.parseFunction(item, depth+1)
			if err != nil || fn == nil {
				return nil, errors.New("function: invalid sub-function")
			}
			subs = append(subs, fn)
		}
		return &stitchFunc{
			domain: domain,
			subs:   subs,
			bounds: r.floatArray(dict.Get("Bounds")),
			encode: r.floatArray(dict.Get("Encode")),
			clamp:  clampRange,
		}, nil
	case 4:
		if stm == nil {
			return nil, errors.New("function: Type4 missing stream")
		}
		data := string(r.pdf.ReadStreamData(stm))
		prog, err := parsePSProgram(data)
		if err != nil {
			return nil, err
		}
		return &psFunc{prog: prog, clamp: clampRange}, nil
	default:
		return nil, errors.New("function: unsupported type")
	}
}

// sampledFunc is FunctionType 0/1 (sampled function).
type sampledFunc struct {
	domain []float64
	size   []int
	bits   int
	data   []byte
	encode []float64
	decode []float64
	total  int
	clamp  func([]float64)
}

func (f *sampledFunc) sampleAt(idx, outN, comp int) float64 {
	if idx < 0 || idx >= f.total || len(f.size) == 0 {
		return 0
	}
	pos := idx*outN + comp
	switch f.bits {
	case 8:
		if pos < len(f.data) {
			return float64(f.data[pos])
		}
	case 16:
		p := pos * 2
		if p+1 < len(f.data) {
			return float64(int(f.data[p])<<8 | int(f.data[p+1]))
		}
	default:
		bitPos := pos * f.bits
		v := 0
		for k := 0; k < f.bits; k++ {
			bp := bitPos + k
			if bp/8 >= len(f.data) {
				return 0
			}
			bit := (f.data[bp/8] >> (7 - uint(bp%8))) & 1
			v = v<<1 | int(bit)
		}
		return float64(v)
	}
	return 0
}

func (f *sampledFunc) eval(in []float64, out []float64) {
	outN := len(out)
	dims := len(f.size)
	if dims == 0 {
		for i := range out {
			out[i] = 0
		}
		return
	}
	var idxArr [4]int
	var fracArr [4]float64
	indices := idxArr[:0]
	fracs := fracArr[:0]
	if dims > 4 {
		indices = make([]int, 0, dims)
		fracs = make([]float64, 0, dims)
	}
	indices = indices[:dims]
	fracs = fracs[:dims]
	for j := 0; j < dims; j++ {
		x := 0.0
		if j < len(in) {
			x = in[j]
		}
		d0, d1 := 0.0, 1.0
		if len(f.domain) >= 2*(j+1) {
			d0, d1 = f.domain[2*j], f.domain[2*j+1]
		}
		if x < d0 {
			x = d0
		}
		if x > d1 {
			x = d1
		}
		t := 0.0
		if d1 > d0 {
			t = (x - d0) / (d1 - d0)
		}
		e0, e1 := 0.0, float64(f.size[j]-1)
		if len(f.encode) >= 2*(j+1) {
			e0, e1 = f.encode[2*j], f.encode[2*j+1]
		}
		pos := e0 + t*(e1-e0)
		if pos < 0 {
			pos = 0
		}
		if pos > float64(f.size[j]-1) {
			pos = float64(f.size[j] - 1)
		}
		i0 := int(math.Floor(pos))
		fracs[j] = pos - float64(i0)
		indices[j] = i0
	}
	maxVal := float64(int64(1)<<uint(f.bits)) - 1
	decodeComp := func(c int, raw float64) float64 {
		lo, hi := 0.0, 1.0
		if len(f.decode) >= 2*(c+1) {
			lo, hi = f.decode[2*c], f.decode[2*c+1]
		}
		if maxVal > 0 {
			return lo + raw*(hi-lo)/maxVal
		}
		return lo
	}
	flat := 0
	if dims == 1 {
		flat = indices[0]
		i1 := flat + 1
		if i1 >= f.size[0] {
			i1 = flat
		}
		for c := 0; c < outN; c++ {
			v0 := f.sampleAt(flat, outN, c)
			v1 := f.sampleAt(i1, outN, c)
			raw := v0 + (v1-v0)*fracs[0]
			out[c] = decodeComp(c, raw)
		}
	} else {
		// Multidimensional: use the nearest sample (sampled functions are rarely used in multidimensional shadings)
		idx := 0
		for j := 0; j < dims; j++ {
			ij := indices[j]
			if fracs[j] >= 0.5 && ij+1 < f.size[j] {
				ij++
			}
			idx = idx*f.size[j] + ij
		}
		for c := 0; c < outN; c++ {
			out[c] = decodeComp(c, f.sampleAt(idx, outN, c))
		}
	}
	if f.clamp != nil {
		f.clamp(out)
	}
}

// expFunc is FunctionType 2 (exponential interpolation).
type expFunc struct {
	domain []float64
	c0, c1 []float64
	n      float64
	clamp  func([]float64)
}

func (f *expFunc) eval(in []float64, out []float64) {
	x := 0.0
	if len(in) > 0 {
		x = in[0]
	}
	d0, d1 := f.domain[0], f.domain[1]
	if x < d0 {
		x = d0
	}
	if x > d1 {
		x = d1
	}
	t := 0.0
	if d1 > d0 {
		t = (x - d0) / (d1 - d0)
	}
	if f.n != 1 {
		t = math.Pow(t, f.n)
	}
	for i := range out {
		v0 := 0.0
		if i < len(f.c0) {
			v0 = f.c0[i]
		}
		v1 := 1.0
		if i < len(f.c1) {
			v1 = f.c1[i]
		}
		out[i] = v0 + (v1-v0)*t
	}
	if f.clamp != nil {
		f.clamp(out)
	}
}

// stitchFunc is FunctionType 3 (stitching).
type stitchFunc struct {
	domain []float64
	subs   []shadeFunc
	bounds []float64
	encode []float64
	clamp  func([]float64)
}

func (f *stitchFunc) eval(in []float64, out []float64) {
	x := 0.0
	if len(in) > 0 {
		x = in[0]
	}
	d0, d1 := f.domain[0], f.domain[1]
	if x < d0 {
		x = d0
	}
	if x > d1 {
		x = d1
	}
	n := len(f.subs)
	idx := 0
	for idx < len(f.bounds) && idx < n-1 && x > f.bounds[idx] {
		idx++
	}
	lo := d0
	if idx > 0 && idx-1 < len(f.bounds) {
		lo = f.bounds[idx-1]
	}
	hi := d1
	if idx < len(f.bounds) {
		hi = f.bounds[idx]
	}
	e0, e1 := 0.0, 1.0
	if len(f.encode) >= 2*(idx+1) {
		e0, e1 = f.encode[2*idx], f.encode[2*idx+1]
	}
	t := e0
	if hi > lo {
		t = e0 + (x-lo)/(hi-lo)*(e1-e0)
	}
	var buf [1]float64
	buf[0] = t
	f.subs[idx].eval(buf[:], out)
	if f.clamp != nil {
		f.clamp(out)
	}
}

// FunctionType 4 (PostScript calculator).

type psTok struct {
	isBlock bool
	block   []psTok
	op      string
	num     float64
}

type psFunc struct {
	prog  []psTok
	clamp func([]float64)
}

func parsePSProgram(src string) ([]psTok, error) {
	// Strip leading/trailing braces if present
	s := strings.TrimSpace(src)
	if strings.HasPrefix(s, "{") {
		if end := strings.LastIndex(s, "}"); end > 0 {
			s = s[1:end]
		}
	}
	pos := 0
	toks, err := parsePSBlock(s, &pos, 0)
	if err != nil {
		return nil, err
	}
	return toks, nil
}

func parsePSBlock(s string, pos *int, depth int) ([]psTok, error) {
	if depth > 8 {
		return nil, errors.New("ps: nesting too deep")
	}
	var out []psTok
	for *pos < len(s) {
		for *pos < len(s) {
			c := s[*pos]
			if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
				*pos++
				continue
			}
			if c == '%' {
				for *pos < len(s) && s[*pos] != '\n' && s[*pos] != '\r' {
					*pos++
				}
				continue
			}
			break
		}
		if *pos >= len(s) {
			break
		}
		c := s[*pos]
		if c == '}' {
			if depth == 0 {
				return out, nil
			}
			*pos++
			return out, nil
		}
		if c == '{' {
			*pos++
			blk, err := parsePSBlock(s, pos, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, psTok{isBlock: true, block: blk})
			continue
		}
		start := *pos
		for *pos < len(s) {
			ch := s[*pos]
			if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' || ch == '{' || ch == '}' {
				break
			}
			*pos++
		}
		tok := s[start:*pos]
		if f, err := strconv.ParseFloat(tok, 64); err == nil {
			out = append(out, psTok{num: f})
		} else {
			out = append(out, psTok{op: tok})
		}
	}
	return out, nil
}

// psVal is a PostScript calculator stack element: number or procedure block (for if/ifelse).
type psVal struct {
	num   float64
	blk   []psTok
	isBlk bool
}

func (f *psFunc) eval(in []float64, out []float64) {
	stack := make([]psVal, 0, len(in)+8)
	for _, v := range in {
		stack = append(stack, psVal{num: v})
	}
	f.exec(f.prog, &stack, 0)
	n := len(out)
	for i := range out {
		out[i] = 0
	}
	cnt := 0
	for i := len(stack) - 1; i >= 0 && cnt < n; i-- {
		if stack[i].isBlk {
			continue
		}
		out[n-1-cnt] = stack[i].num
		cnt++
	}
	if f.clamp != nil {
		f.clamp(out)
	}
}

func (f *psFunc) exec(prog []psTok, sp *[]psVal, depth int) {
	if depth > 8 {
		return
	}
	stack := *sp
	pushN := func(v float64) {
		if len(stack) < 256 {
			stack = append(stack, psVal{num: v})
		}
	}
	popV := func() psVal {
		if len(stack) == 0 {
			return psVal{}
		}
		v := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		return v
	}
	pop := func() float64 { return popV().num }
	steps := 0
	for _, tok := range prog {
		steps++
		if steps > 4096 {
			break
		}
		if tok.isBlock {
			if len(stack) < 256 {
				stack = append(stack, psVal{blk: tok.block, isBlk: true})
			}
			continue
		}
		if tok.op == "" {
			pushN(tok.num)
			continue
		}
		switch tok.op {
		case "add":
			b, a := pop(), pop()
			pushN(a + b)
		case "sub":
			b, a := pop(), pop()
			pushN(a - b)
		case "mul":
			b, a := pop(), pop()
			pushN(a * b)
		case "div":
			b, a := pop(), pop()
			if b != 0 {
				pushN(a / b)
			} else {
				pushN(0)
			}
		case "idiv":
			b, a := pop(), pop()
			if b != 0 {
				pushN(float64(int(a) / int(b)))
			} else {
				pushN(0)
			}
		case "mod":
			b, a := pop(), pop()
			if int(b) != 0 {
				pushN(float64(int(a) % int(b)))
			} else {
				pushN(0)
			}
		case "neg":
			pushN(-pop())
		case "abs":
			pushN(math.Abs(pop()))
		case "ceiling":
			pushN(math.Ceil(pop()))
		case "floor":
			pushN(math.Floor(pop()))
		case "round":
			pushN(math.Round(pop()))
		case "truncate":
			pushN(math.Trunc(pop()))
		case "sqrt":
			pushN(math.Sqrt(math.Abs(pop())))
		case "sin":
			pushN(math.Sin(pop() * math.Pi / 180))
		case "cos":
			pushN(math.Cos(pop() * math.Pi / 180))
		case "atan":
			x := pop()
			y := pop()
			ang := math.Atan2(x, y) * 180 / math.Pi
			if ang < 0 {
				ang += 360
			}
			pushN(ang)
		case "exp":
			b, a := pop(), pop()
			pushN(math.Pow(a, b))
		case "log":
			pushN(math.Log10(pop()))
		case "ln":
			pushN(math.Log(pop()))
		case "dup":
			if len(stack) > 0 {
				if len(stack) < 256 {
					stack = append(stack, stack[len(stack)-1])
				}
			}
		case "pop":
			popV()
		case "exch":
			if len(stack) >= 2 {
				n := len(stack)
				stack[n-1], stack[n-2] = stack[n-2], stack[n-1]
			}
		case "copy":
			n := int(pop())
			if n > 0 && n <= len(stack) {
				seg := append([]psVal(nil), stack[len(stack)-n:]...)
				for _, v := range seg {
					if len(stack) < 256 {
						stack = append(stack, v)
					}
				}
			}
		case "index":
			n := int(pop())
			if n >= 0 && n < len(stack) {
				if len(stack) < 256 {
					stack = append(stack, stack[len(stack)-1-n])
				}
			} else {
				pushN(0)
			}
		case "roll":
			j := int(pop())
			n := int(pop())
			if n > 0 && n <= len(stack) {
				if j < 0 {
					j = -((-j) % n)
					j += n
				}
				j %= n
				if j != 0 {
					start := len(stack) - n
					seg := append([]psVal(nil), stack[start:]...)
					for k := 0; k < n; k++ {
						stack[start+(k+j)%n] = seg[k]
					}
				}
			}
		case "clear":
			stack = stack[:0]
		case "count":
			pushN(float64(len(stack)))
		case "true":
			pushN(1)
		case "false":
			pushN(0)
		case "eq":
			b, a := pop(), pop()
			if a == b {
				pushN(1)
			} else {
				pushN(0)
			}
		case "ne":
			b, a := pop(), pop()
			if a != b {
				pushN(1)
			} else {
				pushN(0)
			}
		case "gt":
			b, a := pop(), pop()
			if a > b {
				pushN(1)
			} else {
				pushN(0)
			}
		case "ge":
			b, a := pop(), pop()
			if a >= b {
				pushN(1)
			} else {
				pushN(0)
			}
		case "lt":
			b, a := pop(), pop()
			if a < b {
				pushN(1)
			} else {
				pushN(0)
			}
		case "le":
			b, a := pop(), pop()
			if a <= b {
				pushN(1)
			} else {
				pushN(0)
			}
		case "and":
			b, a := pop(), pop()
			pushN(float64(int(a) & int(b)))
		case "or":
			b, a := pop(), pop()
			pushN(float64(int(a) | int(b)))
		case "xor":
			b, a := pop(), pop()
			pushN(float64(int(a) ^ int(b)))
		case "not":
			v := pop()
			if v == 0 {
				pushN(1)
			} else {
				pushN(0)
			}
		case "bitshift":
			sh := int(pop())
			v := int(pop())
			if sh >= 0 {
				pushN(float64(v << uint(sh)))
			} else {
				pushN(float64(v >> uint(-sh)))
			}
		case "cvi":
			pushN(float64(int(pop())))
		case "cvr":
			pushN(pop())
		case "if":
			proc := popV()
			cond := pop()
			if cond != 0 && proc.isBlk {
				f.exec(proc.blk, sp, depth+1)
				stack = *sp
			}
		case "ifelse":
			proc2 := popV()
			proc1 := popV()
			cond := pop()
			var chosen psVal
			if cond != 0 {
				chosen = proc1
			} else {
				chosen = proc2
			}
			if chosen.isBlk {
				f.exec(chosen.blk, sp, depth+1)
				stack = *sp
			}
		}
	}
	*sp = stack
}
