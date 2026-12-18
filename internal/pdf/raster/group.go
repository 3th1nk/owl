package raster

import (
	"math"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// formGroup is a Form XObject transparency group dict (/Group << /S /Transparency >>).
type formGroup struct {
	isolated bool
	knockout bool
	gray     bool // group color space is single-component (DeviceGray / ICCBased N=1, etc.)
}

func formMatrix(r *renderer, stm *syntax.Stream) matrix {
	if arr, ok := r.resolve(stm.Dict.Get("Matrix")).(syntax.Array); ok && len(arr) == 6 {
		var m [6]float64
		for i := range arr {
			m[i], _ = numOf(r.resolve(arr[i]))
		}
		return matrix{m[0], m[1], m[2], m[3], m[4], m[5]}
	}
	return identity
}

func (r *renderer) transparencyGroup(stm *syntax.Stream) *formGroup {
	gd, ok := r.resolve(stm.Dict.Get("Group")).(*syntax.Dict)
	if !ok || gd == nil {
		return nil
	}
	if nameOf(r.resolve(gd.Get("S"))) != "Transparency" {
		return nil
	}
	g := &formGroup{
		isolated: truthy(r.resolve(gd.Get("I"))),
		knockout: truthy(r.resolve(gd.Get("K"))),
	}
	if csObj := gd.Get("CS"); csObj != nil {
		cs := r.parseColorSpace(csObj)
		if cs.kind == csGray {
			g.gray = true
		}
	}
	return g
}

// groupNeedsLayer reports whether a transparency group requires offscreen
// layer compositing: isolated, knockout, or gray groups, or groups with
// non-trivial alpha/blend mode use an offscreen tile; non-isolated,
// non-knockout, Normal-blend, opaque groups can be drawn directly (equivalent
// to the spec).
func (r *renderer) groupNeedsLayer(g *formGroup) bool {
	if g.isolated || g.knockout || g.gray {
		return true
	}
	if r.gs.fillAlpha != 1 || r.gs.strokeAlpha != 1 || r.gs.blend != blendNormal {
		return true
	}
	return false
}

// runFormLayer renders the transparency-group Form to an offscreen transparent
// or backdrop tile, then composites it back into the parent canvas using the
// group-level alpha/blend mode/clip.
func (r *renderer) runFormLayer(stm *syntax.Stream, parent *resources, g *formGroup) {
	clip := r.gs.clip
	x0, y0, x1, y1 := 0, 0, r.cw, r.ch
	if clip != nil {
		if clip.x0 > x0 {
			x0 = clip.x0
		}
		if clip.y0 > y0 {
			y0 = clip.y0
		}
		if clip.x1 < x1 {
			x1 = clip.x1
		}
		if clip.y1 < y1 {
			y1 = clip.y1
		}
	}
	if bb, ok := r.resolve(stm.Dict.Get("BBox")).(syntax.Array); ok && len(bb) == 4 {
		bx0, _ := numOf(r.resolve(bb[0]))
		by0, _ := numOf(r.resolve(bb[1]))
		bx1, _ := numOf(r.resolve(bb[2]))
		by1, _ := numOf(r.resolve(bb[3]))
		if bx1 < bx0 {
			bx0, bx1 = bx1, bx0
		}
		if by1 < by0 {
			by0, by1 = by1, by0
		}
		ctm := mul(formMatrix(r, stm), r.gs.ctm)
		minX, minY := math.Inf(1), math.Inf(1)
		maxX, maxY := math.Inf(-1), math.Inf(-1)
		for _, c := range [4][2]float64{{bx0, by0}, {bx1, by0}, {bx1, by1}, {bx0, by1}} {
			px, py := ctm.apply(c[0], c[1])
			minX, maxX = math.Min(minX, px), math.Max(maxX, px)
			minY, maxY = math.Min(minY, py), math.Max(maxY, py)
		}
		if ix := int(math.Floor(minX)); ix > x0 {
			x0 = ix
		}
		if iy := int(math.Floor(minY)); iy > y0 {
			y0 = iy
		}
		if ix := int(math.Ceil(maxX)); ix < x1 {
			x1 = ix
		}
		if iy := int(math.Ceil(maxY)); iy < y1 {
			y1 = iy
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
	if x1 <= x0 || y1 <= y0 {
		return
	}
	tw, th := x1-x0, y1-y0
	off := translate(-float64(x0), -float64(y0))
	subCanvas := newTransparentCanvas(tw, th)
	// Non-isolated group with outer Normal blend (and not gray): copy the
	// current parent canvas as the group's initial backdrop so group objects
	// composite against the real backdrop per spec; replace the parent region
	// at the end.
	copyBackdrop := !g.isolated && !g.gray && r.gs.blend == blendNormal
	if copyBackdrop {
		for y := 0; y < th; y++ {
			src := ((y0+y)*r.cw + x0) * 4
			dst := y * tw * 4
			copy(subCanvas.pix[dst:dst+tw*4], r.canvas.pix[src:src+tw*4])
		}
		subCanvas.opaque = r.canvas.opaque
	}
	if g.knockout {
		if copyBackdrop {
			subCanvas.knock = append([]uint8(nil), subCanvas.pix...)
		} else {
			subCanvas.knock = make([]uint8, len(subCanvas.pix))
		}
	}
	sub := &renderer{
		pdf:       r.pdf,
		ctx:       r.ctx,
		canvas:    subCanvas,
		cw:        tw,
		ch:        th,
		limits:    r.limits,
		maxPixels: r.maxPixels,
		userToDev: mul(r.userToDev, off),
		baseCTM:   mul(r.baseCTM, off),
		fontCache: r.fontCache,
		sfntCache: r.sfntCache,
		active:    r.active,
		depth:     r.depth,
		warnings:  r.warnings,
		tm:        identity,
		tlm:       identity,
	}
	sub.gs = r.gs.clone()
	sub.gs.ctm = mul(r.gs.ctm, off)
	sub.gs.clip = fullClip(tw, th)
	// Transparency groups inherit graphics state but reset blend mode and alpha constants.
	sub.gs.fillAlpha = 1
	sub.gs.strokeAlpha = 1
	sub.gs.blend = blendNormal
	sub.runFormContent(stm, parent)
	for _, k := range sub.warnOrder {
		found := false
		for _, x := range r.warnOrder {
			if x == k {
				found = true
				break
			}
		}
		if !found {
			r.warnOrder = append(r.warnOrder, k)
		}
	}
	if g.gray {
		for i := 0; i+3 < len(subCanvas.pix); i += 4 {
			y := uint32(subCanvas.pix[i+0])*54 + uint32(subCanvas.pix[i+1])*183 + uint32(subCanvas.pix[i+2])*19
			v := uint8((y + 128) / 256)
			subCanvas.pix[i], subCanvas.pix[i+1], subCanvas.pix[i+2] = v, v, v
		}
	}
	alpha := r.gs.fillAlpha
	mode := r.gs.blend
	for y := 0; y < th; y++ {
		py := y0 + y
		if py < 0 || py >= r.ch {
			continue
		}
		for x := 0; x < tw; x++ {
			px := x0 + x
			if px < 0 || px >= r.cw {
				continue
			}
			cov := alpha
			if clip != nil {
				if px < clip.x0 || px >= clip.x1 || py < clip.y0 || py >= clip.y1 {
					continue
				}
				m := clip.a[py*clip.w+px]
				if m == 0 {
					continue
				}
				cov *= float64(m) / 255
			}
			if cov <= 0 {
				continue
			}
			o := (y*tw + x) * 4
			if copyBackdrop {
				r.compositeReplacePixel(px, py, subCanvas.pix[o:o+4], cov)
				continue
			}
			sa := float64(subCanvas.pix[o+3]) / 255
			if sa <= 0 {
				continue
			}
			col := rgbColor{subCanvas.pix[o], subCanvas.pix[o+1], subCanvas.pix[o+2]}
			r.canvas.blend(px, py, col, cov*sa, mode)
		}
	}
}

// compositeReplacePixel replaces a parent canvas pixel with the group result
// at the end of a non-isolated group: blends with weight w in premultiplied
// alpha space (parent backdrop B and group result R are both straight RGBA).
func (r *renderer) compositeReplacePixel(px, py int, src []uint8, w float64) {
	di := (py*r.cw + px) * 4
	d := r.canvas.pix[di : di+4]
	ba := float64(d[3]) / 255
	sa := float64(src[3]) / 255
	oa := ba*(1-w) + sa*w
	if oa <= 1e-6 {
		d[0], d[1], d[2], d[3] = 0, 0, 0, 0
		return
	}
	clamp := func(v float64) uint8 {
		if v < 0 {
			return 0
		}
		if v > 1 {
			return 1
		}
		return uint8(v*255 + 0.5)
	}
	for c := 0; c < 3; c++ {
		bp := (float64(d[c]) / 255) * ba
		sp := (float64(src[c]) / 255) * sa
		op := bp*(1-w) + sp*w
		d[c] = clamp(op / oa)
	}
	d[3] = clamp(oa)
}
