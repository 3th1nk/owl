package raster

import (
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// applySoftMask handles ExtGState /SMask (soft mask dictionary /S Alpha|Luminosity
// + /G transparency group XObject): renders the mask group in the current user
// space as a transparent bitmap, converts it to a multiply alpha mask, and
// intersects it with the current clip mask (subsequent drawing applies it
// uniformly via clip multiplication).
func (r *renderer) applySoftMask(sd *syntax.Dict) {
	if sd == nil || r.depth >= 16 {
		return
	}
	mode := nameOf(r.resolve(sd.Get("S")))
	if mode != "Alpha" && mode != "Luminosity" {
		return
	}
	gStm, ok := r.resolve(sd.Get("G")).(*syntax.Stream)
	if !ok || gStm == nil {
		return
	}
	w, h := r.cw, r.ch
	sub := &renderer{
		pdf:       r.pdf,
		ctx:       r.ctx,
		canvas:    newTransparentCanvas(w, h),
		cw:        w,
		ch:        h,
		limits:    r.limits,
		maxPixels: r.maxPixels,
		userToDev: r.gs.ctm,
		baseCTM:   r.gs.ctm,
		fontCache: r.fontCache,
		sfntCache: r.sfntCache,
		active:    map[*syntax.Stream]bool{},
		tm:        identity,
		tlm:       identity,
		depth:     r.depth + 1,
		warnings:  r.warnings,
	}
	sub.gs = gstate{
		ctm:         r.gs.ctm,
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
	sub.runForm(gStm, r.res)

	bc := black
	if arr := r.floatArray(sd.Get("BC")); len(arr) > 0 {
		cs := colorSpace{kind: csGray, comps: 1}
		switch len(arr) {
		case 3:
			cs = colorSpace{kind: csRGB, comps: 3}
		case 4:
			cs = colorSpace{kind: csCMYK, comps: 4}
		}
		bc = csValsToRGB(cs, arr)
	} else if mode == "Luminosity" {
		// Missing /BC: the backdrop takes the group color space's initial
		// value (11.6.5.2) -- all-zero DeviceCMYK is white (issue14200),
		// all-zero RGB/Gray is black.
		cs := colorSpace{kind: csGray, comps: 1}
		if gd, ok := r.resolve(gStm.Dict.Get("Group")).(*syntax.Dict); ok {
			cs = r.parseColorSpace(gd.Get("CS"))
		}
		zeros := make([]float64, max(cs.comps, 1))
		bc = csValsToRGB(cs, zeros)
	}
	mask := &clipMask{w: w, h: h, a: make([]uint8, w*h)}
	minX, minY, maxX, maxY := w, h, -1, -1
	pix := sub.canvas.pix
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			o := (y*w + x) * 4
			pa := float64(pix[o+3]) / 255
			var v float64
			if mode == "Alpha" {
				v = pa
			} else {
				pr := float64(pix[o]) / 255
				pg := float64(pix[o+1]) / 255
				pb := float64(pix[o+2]) / 255
				br := float64(bc.r) / 255
				bg := float64(bc.g) / 255
				bb := float64(bc.b) / 255
				cr := pr*pa + br*(1-pa)
				cg := pg*pa + bg*(1-pa)
				cb := pb*pa + bb*(1-pa)
				v = 0.3*cr + 0.59*cg + 0.11*cb
			}
			if v <= 0 {
				continue
			}
			if v > 1 {
				v = 1
			}
			mv := uint8(v*255 + 0.5)
			if mv == 0 {
				continue
			}
			mask.a[y*w+x] = mv
			if x < minX {
				minX = x
			}
			if x > maxX {
				maxX = x
			}
			if y < minY {
				minY = y
			}
			if y > maxY {
				maxY = y
			}
		}
	}
	if maxX >= minX && maxY >= minY {
		mask.x0, mask.y0, mask.x1, mask.y1 = minX, minY, maxX+1, maxY+1
	} else {
		mask.x0, mask.y0, mask.x1, mask.y1 = 0, 0, 0, 0
	}
	if r.gs.clip == nil {
		r.gs.clip = mask
		return
	}
	old := r.gs.clip
	for i := range mask.a {
		if mask.a[i] != 0 {
			mask.a[i] = uint8(uint32(mask.a[i]) * uint32(old.a[i]) / 255)
		}
	}
	if mask.x0 < old.x0 {
		mask.x0 = old.x0
	}
	if mask.y0 < old.y0 {
		mask.y0 = old.y0
	}
	if mask.x1 > old.x1 {
		mask.x1 = old.x1
	}
	if mask.y1 > old.y1 {
		mask.y1 = old.y1
	}
	r.gs.clip = mask
}
