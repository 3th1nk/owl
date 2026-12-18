package raster

import (
	"math"
	"sort"
)

// rgbColor is an 8-bit RGB color (after PDF color space normalization).
type rgbColor struct{ r, g, b uint8 }

var (
	black = rgbColor{0, 0, 0}
	white = rgbColor{255, 255, 255}
)

// fillRule is the path fill rule.
type fillRule int

const (
	fillNonZero fillRule = iota
	fillEvenOdd
)

// canvas is the page bitmap: opaque RGBA (white background) or transparent
// background (pattern cell tiles/transparency groups).
type canvas struct {
	w, h   int
	pix    []uint8
	opaque bool
	// Non-nil knock indicates a knockout group (/K true): each blend uses that
	// initial backdrop pixel as the backdrop and overwrites the target, so later
	// elements knock out earlier ones.
	knock []uint8
}

func newCanvas(w, h int) *canvas {
	c := &canvas{w: w, h: h, pix: make([]uint8, w*h*4), opaque: true}
	for i := 0; i < len(c.pix); i += 4 {
		c.pix[i], c.pix[i+1], c.pix[i+2], c.pix[i+3] = 255, 255, 255, 255
	}
	return c
}

func newTransparentCanvas(w, h int) *canvas {
	return &canvas{w: w, h: h, pix: make([]uint8, w*h*4)}
}

// blendMode is a PDF blend mode (ISO 32000 11.3.5; all 16 modes).
type blendMode int

const (
	blendNormal blendMode = iota
	blendMultiply
	blendScreen
	blendOverlay
	blendDarken
	blendLighten
	blendColorDodge
	blendColorBurn
	blendHardLight
	blendSoftLight
	blendDifference
	blendExclusion
	blendHue
	blendSaturation
	blendColor
	blendLuminosity
)

func blendModeOfName(name string) (blendMode, bool) {
	switch name {
	case "Normal", "Compatible":
		return blendNormal, true
	case "Multiply":
		return blendMultiply, true
	case "Screen":
		return blendScreen, true
	case "Overlay":
		return blendOverlay, true
	case "Darken":
		return blendDarken, true
	case "Lighten":
		return blendLighten, true
	case "ColorDodge":
		return blendColorDodge, true
	case "ColorBurn":
		return blendColorBurn, true
	case "HardLight":
		return blendHardLight, true
	case "SoftLight":
		return blendSoftLight, true
	case "Difference":
		return blendDifference, true
	case "Exclusion":
		return blendExclusion, true
	case "Hue":
		return blendHue, true
	case "Saturation":
		return blendSaturation, true
	case "Color":
		return blendColor, true
	case "Luminosity":
		return blendLuminosity, true
	}
	return blendNormal, false
}

func blendSep(mode blendMode, cb, cs float64) float64 {
	switch mode {
	case blendMultiply:
		return cb * cs
	case blendScreen:
		return cb + cs - cb*cs
	case blendOverlay:
		if cb <= 0.5 {
			return 2 * cb * cs
		}
		return 1 - 2*(1-cb)*(1-cs)
	case blendDarken:
		return math.Min(cb, cs)
	case blendLighten:
		return math.Max(cb, cs)
	case blendColorDodge:
		if cb <= 0 {
			return 0
		}
		if cs >= 1 {
			return 1
		}
		return math.Min(1, cb/(1-cs))
	case blendColorBurn:
		if cb >= 1 {
			return 1
		}
		if cs <= 0 {
			return 0
		}
		return 1 - math.Min(1, (1-cb)/cs)
	case blendHardLight:
		if cs <= 0.5 {
			return 2 * cb * cs
		}
		return 1 - 2*(1-cb)*(1-cs)
	case blendSoftLight:
		if cs <= 0.5 {
			return cb - (1-2*cs)*cb*(1-cb)
		}
		var d float64
		if cb <= 0.25 {
			d = ((16*cb-12)*cb + 4) * cb
		} else {
			d = math.Sqrt(cb)
		}
		return cb + (2*cs-1)*(d-cb)
	case blendDifference:
		return math.Abs(cb - cs)
	case blendExclusion:
		return cb + cs - 2*cb*cs
	}
	return cs
}

func lumRGB(r, g, b float64) float64 { return 0.3*r + 0.59*g + 0.11*b }

func clipColor(r, g, b float64) (float64, float64, float64) {
	l := lumRGB(r, g, b)
	n := math.Min(r, math.Min(g, b))
	x := math.Max(r, math.Max(g, b))
	if n < 0 && l-n > 1e-12 {
		r = l + (r-l)*l/(l-n)
		g = l + (g-l)*l/(l-n)
		b = l + (b-l)*l/(l-n)
	}
	if x > 1 && x-l > 1e-12 {
		r = l + (r-l)*(1-l)/(x-l)
		g = l + (g-l)*(1-l)/(x-l)
		b = l + (b-l)*(1-l)/(x-l)
	}
	return r, g, b
}

func setLum(r, g, b, l float64) (float64, float64, float64) {
	d := l - lumRGB(r, g, b)
	return clipColor(r+d, g+d, b+d)
}

func satRGB(r, g, b float64) float64 {
	return math.Max(r, math.Max(g, b)) - math.Min(r, math.Min(g, b))
}

func setSat(r, g, b, s float64) (float64, float64, float64) {
	// Scale a normalized [0,1] triple by saturation (PDF 11.3.5.2)
	arr := [3]float64{r, g, b}
	order := [3]int{0, 1, 2}
	for i := 0; i < len(order); i++ {
		for j := i + 1; j < len(order); j++ {
			if arr[order[j]] < arr[order[i]] {
				order[i], order[j] = order[j], order[i]
			}
		}
	}
	mn, md, mx := arr[order[0]], arr[order[1]], arr[order[2]]
	out := [3]float64{}
	if mx > mn {
		out[order[1]] = (md - mn) * s / (mx - mn)
		out[order[2]] = s
	}
	out[order[0]] = 0
	return out[0], out[1], out[2]
}

func blendNonSep(mode blendMode, br, bg, bb, sr, sg, sb float64) (float64, float64, float64) {
	switch mode {
	case blendHue:
		r, g, b := setSat(sr, sg, sb, satRGB(br, bg, bb))
		return setLum(r, g, b, lumRGB(br, bg, bb))
	case blendSaturation:
		r, g, b := setSat(br, bg, bb, satRGB(sr, sg, sb))
		return setLum(r, g, b, lumRGB(br, bg, bb))
	case blendColor:
		return setLum(sr, sg, sb, lumRGB(br, bg, bb))
	case blendLuminosity:
		return setLum(br, bg, bb, lumRGB(sr, sg, sb))
	}
	return sr, sg, sb
}

func blendRGB(mode blendMode, br, bg, bb, sr, sg, sb float64) (float64, float64, float64) {
	switch mode {
	case blendNormal, blendMultiply, blendScreen, blendOverlay, blendDarken, blendLighten,
		blendColorDodge, blendColorBurn, blendHardLight, blendSoftLight, blendDifference, blendExclusion:
		return blendSep(mode, br, sr), blendSep(mode, bg, sg), blendSep(mode, bb, sb)
	case blendHue, blendSaturation, blendColor, blendLuminosity:
		return blendNonSep(mode, br, bg, bb, sr, sg, sb)
	}
	return sr, sg, sb
}

// blend blends one pixel into the canvas with alpha (0..1) and a blend mode
// (transparent canvas writes RGBA directly).
func (c *canvas) blend(x, y int, col rgbColor, alpha float64, mode blendMode) {
	if alpha <= 0 || x < 0 || y < 0 || x >= c.w || y >= c.h {
		return
	}
	if alpha > 1 {
		alpha = 1
	}
	i := (y*c.w + x) * 4
	if mode == blendNormal && c.knock == nil {
		if c.opaque {
			if alpha >= 1 {
				c.pix[i], c.pix[i+1], c.pix[i+2] = col.r, col.g, col.b
				return
			}
			a := uint32(alpha*65535 + 0.5)
			inv := 65535 - a
			c.pix[i] = uint8((uint32(col.r)*a + uint32(c.pix[i])*inv + 32767) / 65535)
			c.pix[i+1] = uint8((uint32(col.g)*a + uint32(c.pix[i+1])*inv + 32767) / 65535)
			c.pix[i+2] = uint8((uint32(col.b)*a + uint32(c.pix[i+2])*inv + 32767) / 65535)
			return
		}
		// Transparent canvas: fully opaque and empty pixels take integer fast paths.
		switch c.pix[i+3] {
		case 255:
			if alpha >= 1 {
				c.pix[i], c.pix[i+1], c.pix[i+2], c.pix[i+3] = col.r, col.g, col.b, 255
				return
			}
			a := uint32(alpha*65535 + 0.5)
			inv := 65535 - a
			c.pix[i] = uint8((uint32(col.r)*a + uint32(c.pix[i])*inv + 32767) / 65535)
			c.pix[i+1] = uint8((uint32(col.g)*a + uint32(c.pix[i+1])*inv + 32767) / 65535)
			c.pix[i+2] = uint8((uint32(col.b)*a + uint32(c.pix[i+2])*inv + 32767) / 65535)
			return
		case 0:
			c.pix[i], c.pix[i+1], c.pix[i+2] = col.r, col.g, col.b
			c.pix[i+3] = uint8(alpha*255 + 0.5)
			return
		}
	}
	da := 1.0
	br, bg, bb := float64(c.pix[i])/255, float64(c.pix[i+1])/255, float64(c.pix[i+2])/255
	if c.knock != nil {
		ko := i
		if ko+3 < len(c.knock) {
			da = float64(c.knock[ko+3]) / 255
			br, bg, bb = float64(c.knock[ko])/255, float64(c.knock[ko+1])/255, float64(c.knock[ko+2])/255
		} else {
			da = 0
			br, bg, bb = 0, 0, 0
		}
	} else if !c.opaque {
		da = float64(c.pix[i+3]) / 255
	}
	sr, sg, sb := float64(col.r)/255, float64(col.g)/255, float64(col.b)/255
	var r, g, b float64
	if mode == blendNormal {
		r, g, b = sr, sg, sb
	} else {
		r, g, b = blendRGB(mode, br, bg, bb, sr, sg, sb)
	}
	outA := alpha + da - alpha*da
	if outA <= 1e-9 {
		c.pix[i], c.pix[i+1], c.pix[i+2], c.pix[i+3] = 0, 0, 0, 0
		return
	}
	// PDF 11.3.6 compositing formula (degenerates to Cb + alpha_s*(B-Cb) when the backdrop is opaque)
	premulR := (1-da)*alpha*sr + da*alpha*r + (1-alpha)*da*br
	premulG := (1-da)*alpha*sg + da*alpha*g + (1-alpha)*da*bg
	premulB := (1-da)*alpha*sb + da*alpha*b + (1-alpha)*da*bb
	clamp := func(v float64) uint8 {
		if v < 0 {
			return 0
		}
		if v > 1 {
			return 255
		}
		return uint8(v*255 + 0.5)
	}
	c.pix[i] = clamp(premulR / outA)
	c.pix[i+1] = clamp(premulG / outA)
	c.pix[i+2] = clamp(premulB / outA)
	if !c.opaque {
		c.pix[i+3] = clamp(outA)
	}
}

// clipMask is a device-space clip mask: full-page uint8 coverage, 255 means
// fully visible. x0/y0/x1/y1 is the visible bounding box (half-open interval),
// used by gradient shading and similar on-demand iteration.
type clipMask struct {
	w, h           int
	x0, y0, x1, y1 int
	a              []uint8
}

func fullClip(w, h int) *clipMask {
	m := &clipMask{w: w, h: h, x0: 0, y0: 0, x1: w, y1: h, a: make([]uint8, w*h)}
	for i := range m.a {
		m.a[i] = 255
	}
	return m
}

// coverage is the coverage mask after rasterizing a path (bounding-box range only).
type coverage struct {
	x0, y0, w, h int
	a            []uint8
}

// crossing is a scanline-edge intersection.
type crossing struct {
	x   float64
	dir int8 // edge downward (y2>y1) is +1, upward is -1
}

const subSamples = 4 // vertical subsamples per pixel row

// rasterize rasterizes a device-space path into a coverage mask per fill rule.
// Scanlines take subSamples vertical subsamples and analytic interval-overlap
// coverage horizontally; the antialiasing quality is sufficient for OCR.
func rasterize(p path, rule fillRule, pageW, pageH int) *coverage {
	minX, minY, maxX, maxY, ok := p.bounds()
	if !ok {
		return nil
	}
	x0 := clampInt(int(math.Floor(minX)), 0, pageW)
	y0 := clampInt(int(math.Floor(minY)), 0, pageH)
	x1 := clampInt(int(math.Ceil(maxX)), 0, pageW)
	y1 := clampInt(int(math.Ceil(maxY)), 0, pageH)
	bw, bh := x1-x0, y1-y0
	if bw <= 0 || bh <= 0 {
		return nil
	}
	rows := make([][]crossing, bh*subSamples)
	// Add intersections for each edge to the sub-scanlines it covers.
	for _, sp := range p {
		n := len(sp.pts)
		if n < 2 {
			continue
		}
		edges := n - 1
		if sp.closed {
			edges = n
		}
		for i := 0; i < edges; i++ {
			a := sp.pts[i]
			b := sp.pts[(i+1)%n]
			if a.y == b.y {
				continue
			}
			lo, hi := a.y, b.y
			dir := int8(1)
			start, end := a, b
			if b.y < a.y {
				lo, hi = b.y, a.y
				dir = -1
				start, end = b, a
			}
			kMin := int(math.Ceil((lo-float64(y0))*subSamples - 0.5))
			kMax := int(math.Ceil((hi-float64(y0))*subSamples - 0.5))
			if kMin < 0 {
				kMin = 0
			}
			if kMax > bh*subSamples {
				kMax = bh * subSamples
			}
			dxdy := (end.x - start.x) / (end.y - start.y)
			for k := kMin; k < kMax; k++ {
				ys := float64(y0) + (float64(k)+0.5)/subSamples
				x := start.x + (ys-start.y)*dxdy
				rows[k] = append(rows[k], crossing{x: x, dir: dir})
			}
		}
	}
	out := &coverage{x0: x0, y0: y0, w: bw, h: bh, a: make([]uint8, bw*bh)}
	cov := make([]float32, bw)
	invS := float32(1.0 / subSamples)
	addSpan := func(xa, xb float64) {
		if xb <= xa {
			return
		}
		if xa < float64(x0) {
			xa = float64(x0)
		}
		if xb > float64(x1) {
			xb = float64(x1)
		}
		if xb <= xa {
			return
		}
		px0 := int(math.Floor(xa - float64(x0)))
		px1 := int(math.Ceil(xb-float64(x0))) - 1
		if px0 < 0 {
			px0 = 0
		}
		if px1 >= bw {
			px1 = bw - 1
		}
		for px := px0; px <= px1; px++ {
			l := math.Max(xa, float64(x0+px))
			r := math.Min(xb, float64(x0+px+1))
			if r > l {
				cov[px] += float32(r-l) * invS
			}
		}
	}
	for r := 0; r < bh; r++ {
		base := r * subSamples
		any := false
		for s := 0; s < subSamples; s++ {
			if len(rows[base+s]) == 0 {
				continue
			}
			any = true
		}
		if !any {
			continue
		}
		for i := range cov {
			cov[i] = 0
		}
		for s := 0; s < subSamples; s++ {
			cs := rows[base+s]
			if len(cs) == 0 {
				continue
			}
			sort.Slice(cs, func(i, j int) bool { return cs[i].x < cs[j].x })
			switch rule {
			case fillEvenOdd:
				for i := 0; i+1 < len(cs); i += 2 {
					addSpan(cs[i].x, cs[i+1].x)
				}
			default:
				winding := 0
				spanStart := 0.0
				for _, c := range cs {
					before := winding
					winding += int(c.dir)
					if before == 0 && winding != 0 {
						spanStart = c.x
					} else if before != 0 && winding == 0 {
						addSpan(spanStart, c.x)
					}
				}
			}
		}
		row := out.a[r*bw : (r+1)*bw]
		for i := 0; i < bw; i++ {
			v := cov[i]
			if v <= 0 {
				continue
			}
			if v >= 1 {
				row[i] = 255
			} else {
				row[i] = uint8(v*255 + 0.5)
			}
		}
	}
	return out
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// drawCoverage blends a coverage mask into the canvas with color and alpha
// (accounting for the clip mask).
func (c *canvas) drawCoverage(cov *coverage, col rgbColor, alpha float64, clip *clipMask, mode blendMode) {
	if cov == nil || alpha <= 0 {
		return
	}
	for y := 0; y < cov.h; y++ {
		py := cov.y0 + y
		if py < 0 || py >= c.h {
			continue
		}
		row := cov.a[y*cov.w : (y+1)*cov.w]
		for x := 0; x < cov.w; x++ {
			m := row[x]
			if m == 0 {
				continue
			}
			px := cov.x0 + x
			if px < 0 || px >= c.w {
				continue
			}
			a := float64(m) / 255 * alpha
			if clip != nil {
				a *= float64(clip.a[py*clip.w+px]) / 255
			}
			c.blend(px, py, col, a, mode)
		}
	}
}

// fillPath draws a path per fill rule.
func (c *canvas) fillPath(p path, rule fillRule, col rgbColor, alpha float64, clip *clipMask, mode blendMode) {
	if len(p) == 0 || alpha <= 0 {
		return
	}
	// Non-closed subpaths are implicitly closed for filling (PDF fill semantics).
	closedPath := closeForFill(p)
	cov := rasterize(closedPath, rule, c.w, c.h)
	c.drawCoverage(cov, col, alpha, clip, mode)
}

func closeForFill(p path) path {
	out := make(path, len(p))
	for i, sp := range p {
		out[i] = sp
		out[i].closed = true
	}
	return out
}

// intersectClip updates the clip mask with a path (old may be nil, meaning the full page is visible).
func intersectClip(old *clipMask, p path, rule fillRule, w, h int) *clipMask {
	closed := closeForFill(p)
	cov := rasterize(closed, rule, w, h)
	if old == nil {
		old = fullClip(w, h)
	}
	out := &clipMask{w: w, h: h, a: make([]uint8, w*h)}
	minX, minY, maxX, maxY := w, h, -1, -1
	if cov != nil {
		for y := 0; y < cov.h; y++ {
			row := cov.a[y*cov.w : (y+1)*cov.w]
			base := (cov.y0+y)*w + cov.x0
			for x := 0; x < cov.w; x++ {
				if row[x] == 0 {
					continue
				}
				v := uint8(uint32(old.a[base+x]) * uint32(row[x]) / 255)
				if v == 0 {
					continue
				}
				out.a[base+x] = v
				px, py := cov.x0+x, cov.y0+y
				if px < minX {
					minX = px
				}
				if px > maxX {
					maxX = px
				}
				if py < minY {
					minY = py
				}
				if py > maxY {
					maxY = py
				}
			}
		}
	}
	if maxX >= minX && maxY >= minY {
		out.x0, out.y0, out.x1, out.y1 = minX, minY, maxX+1, maxY+1
	} else {
		out.x0, out.y0, out.x1, out.y1 = 0, 0, 0, 0
	}
	return out
}
