// PP-FormulaNet formula recognition preprocessing.
//
// The chain follows MinerU pp_formulanet_plus_m/processors.py (same origin as
// RapidDoc) segment by segment: crop_margin (bounding box of pixels <200 after
// normalization as ink) -> short-side resize to 384 (PIL BILINEAR, anti-aliased
// downscaling) -> thumbnail long side 384 -> center pad black border -> normalize
// (x/255-0.7931)/0.1738 -> grayscale 0.114R+0.587G+0.299B (processors apply BGR
// weights to RGB arrays -- the reversed wiring, consistent across three sources)
// -> pad to multiple of 16 (constant 1).
package pipeline

import (
	"math"

	"github.com/3th1nk/owl/internal/ocr/imops"
)

// FormulaInputSize is the model input side length (inference.yml UniMERNetImgDecode).
const FormulaInputSize = 384

// FormulaPreprocess converts a formula crop image to model input [H,W] float32
// (padded to a multiple of 16, row-major single channel).
func FormulaPreprocess(im *imops.Image) []float32 {
	im = formulaCropMargin(im)
	if im.H == 0 || im.W == 0 {
		return nil
	}
	im = formulaResizeShort(im, FormulaInputSize)
	im = formulaThumbnail(im, FormulaInputSize)
	// center pad black (0): delta//2 on top/left, remainder on bottom/right
	dw := FormulaInputSize - im.W
	dh := FormulaInputSize - im.H
	pl, pt := dw/2, dh/2
	// center pad is RGB black (ImageOps.expand default fill=0); black in the normalized domain is not 0
	gray := make([]float32, FormulaInputSize*FormulaInputSize)
	blackNorm := (float32(0)/255 - 0.7931) / 0.1738
	for i := range gray {
		gray[i] = blackNorm
	}
	for y := 0; y < im.H; y++ {
		for x := 0; x < im.W; x++ {
			r, g, b := im.At(x, y)
			// weight channels after normalization: gray = 0.114R + 0.587G + 0.299B
			vg := (float32(r)/255-0.7931)/0.1738*0.114 +
				(float32(g)/255-0.7931)/0.1738*0.587 +
				(float32(b)/255-0.7931)/0.1738*0.299
			gray[(y+pt)*FormulaInputSize+(x+pl)] = vg
		}
	}
	return formulaPad16(gray, FormulaInputSize, FormulaInputSize, 0, 0)
}

// formulaPad16 pads a [h,w] grayscale image to multiples of 16 (pad right/bottom
// with constant 1, the white background in the UniMERNet normalized domain).
// Returns [H16,W16].
func formulaPad16(gray []float32, w, h, offX, offY int) []float32 {
	hw := (h + 15) / 16 * 16
	ww := (w + 15) / 16 * 16
	if hw == h && ww == w && offX == 0 && offY == 0 {
		return gray
	}
	out := make([]float32, hw*ww)
	for i := range out {
		out[i] = 1
	}
	for y := 0; y < h; y++ {
		copy(out[(y+offY)*ww+offX:], gray[y*w:y*w+w])
	}
	return out
}

// formulaCropMargin follows UniMERNetImgDecode.crop_margin: grayscale (PIL L
// transform) normalized by min/max, pixels <200 are ink; crop to the ink bounding
// box; returns the original image if no ink or uniform color.
func formulaCropMargin(im *imops.Image) *imops.Image {
	minV, maxV := 255, 0
	gray := make([]uint8, im.W*im.H)
	for y := 0; y < im.H; y++ {
		for x := 0; x < im.W; x++ {
			r, g, b := im.At(x, y)
			// PIL convert("L"): L = (R*299 + G*587 + B*114) / 1000 (truncated)
			l := (int(r)*299 + int(g)*587 + int(b)*114) / 1000
			if l < 0 {
				l = 0
			} else if l > 255 {
				l = 255
			}
			gray[y*im.W+x] = uint8(l)
			if l < minV {
				minV = l
			}
			if l > maxV {
				maxV = l
			}
		}
	}
	if maxV == minV {
		return im
	}
	x0, y0, x1, y1 := im.W, im.H, -1, -1
	for y := 0; y < im.H; y++ {
		for x := 0; x < im.W; x++ {
			// <200 after normalization is ink (floating-point comparison matches reference)
			if float64(int(gray[y*im.W+x])-minV)/float64(maxV-minV)*255 < 200 {
				if x < x0 {
					x0 = x
				}
				if y < y0 {
					y0 = y
				}
				if x > x1 {
					x1 = x
				}
				if y > y1 {
					y1 = y
				}
			}
		}
	}
	if x1 < x0 {
		return im
	}
	out := &imops.Image{W: x1 - x0 + 1, H: y1 - y0 + 1, RGB: make([]uint8, (x1-x0+1)*(y1-y0+1)*3)}
	for y := 0; y < out.H; y++ {
		for x := 0; x < out.W; x++ {
			r, g, b := im.At(x0+x, y0+y)
			out.Set(x, y, r, g, b)
		}
	}
	return out
}

// formulaResizeShort scales the short side to size (long side proportional), PIL BILINEAR semantics.
func formulaResizeShort(im *imops.Image, size int) *imops.Image {
	short, long := im.W, im.H
	if im.H < short {
		short, long = im.H, im.W
	}
	newShort := size
	newLong := int(float64(size) * float64(long) / float64(short))
	var nw, nh int
	if im.W <= im.H {
		nw, nh = newShort, newLong
	} else {
		nw, nh = newLong, newShort
	}
	return pilResizeBilinear(im, nw, nh)
}

// formulaThumbnail follows PIL Image.thumbnail: MinerU processors.py img_decode
// calls img.thumbnail((384,384)) without resample, so Pillow defaults apply
// (BICUBIC + reducing_gap=2.0); aligned with actual behavior, see thumbnailBicubic.
func formulaThumbnail(im *imops.Image, size int) *imops.Image {
	return thumbnailBicubic(im, size)
}

// thumbnailBicubic replicates PIL Image.thumbnail defaults: BICUBIC scaling +
// reducing_gap=2.0 two-step (integer reduce, then bicubic resize).
func thumbnailBicubic(im *imops.Image, size int) *imops.Image {
	im0W, im0H := im.W, im.H
	nw, nh := thumbnailSize(im, size)
	if nw == im.W && nh == im.H {
		return im
	}
	// reducing_gap=2.0: integer reduce then resize (source factor = int(orig/target/2), 0 becomes 1)
	fx := int(float64(im.W) / float64(nw) / 2.0)
	if fx == 0 {
		fx = 1
	}
	fy := int(float64(im.H) / float64(nh) / 2.0)
	if fy == 0 {
		fy = 1
	}
	if fx > 1 || fy > 1 {
		im = pilReduce(im, fx, fy)
		// PIL uses the original box divided by factor as the box for subsequent
		// resize: right/bottom edge = orig width/factor (may be .5); scale uses it
		// instead of the reduced image size -- center and window therefore differ
		return pilResizeBicubicBox(im, float64(im0W)/float64(fx), float64(im0H)/float64(fy), nw, nh)
	}
	return pilResizeBicubic(im, nw, nh)
}

// thumbnailSize replicates PIL thumbnail preserve_aspect_ratio: long side <= size,
// edge chosen as floor/ceil closer to target (round_aspect; both branch metrics
// are equivalent to closeness to number itself, ties take floor).
func thumbnailSize(im *imops.Image, size int) (int, int) {
	if im.W <= size && im.H <= size {
		return im.W, im.H
	}
	aspect := float64(im.W) / float64(im.H)
	if float64(size)/float64(size) >= aspect { // portrait: height = size
		return roundAspect(float64(size) * aspect), size
	}
	return size, roundAspect(float64(size) / aspect)
}

// roundAspect replicates PIL round_aspect: pick whichever of floor(n)/ceil(n) is
// closer to n, at least 1.
func roundAspect(n float64) int {
	f, c := math.Floor(n), math.Ceil(n)
	r := f // ties take floor (PIL min first-wins)
	if math.Abs(c-n) < math.Abs(f-n) {
		r = c
	}
	v := int(r)
	if v < 1 {
		v = 1
	}
	return v
}

// pilReduce follows PIL Image.reduce (Reduce.c): output size rounds up; whole
// blocks use (ss+block/2)*multiplier>>24 fixed-point averaging (multiplier
// computed by float division then truncated), odd-size trailing row/col/corner
// are completed with partial-block averages (ImagingReduceCorners).
func pilReduce(im *imops.Image, fx, fy int) *imops.Image {
	nw := (im.W + fx - 1) / fx
	nh := (im.H + fy - 1) / fy
	out := &imops.Image{W: nw, H: nh, RGB: make([]uint8, nw*nh*3)}
	// PIL division_UINT32(scale, 8) = UINT32(2^32 / (2^8 * scale)) (float truncation)
	mul := func(scale int) uint64 {
		return uint64((1 << 30) * 4.0 / (float64(1<<8) * float64(scale)))
	}
	mulFull := mul(fx * fy)
	at := func(x, y int) (uint8, uint8, uint8) { return im.At(x, y) }
	avg := func(x0, y0, w, h int, m uint64) (uint8, uint8, uint8) {
		var acc [3]uint64
		for yy := y0; yy < y0+h; yy++ {
			for xx := x0; xx < x0+w; xx++ {
				r, g, b := at(xx, yy)
				acc[0] += uint64(r)
				acc[1] += uint64(g)
				acc[2] += uint64(b)
			}
		}
		amend := uint64(w*h) / 2
		sh := func(v uint64) uint8 {
			o := (v + amend) * m >> 24
			if o > 255 {
				o = 255
			}
			if o < 0 {
				o = 0
			}
			return uint8(o)
		}
		return sh(acc[0]), sh(acc[1]), sh(acc[2])
	}
	fullW, fullH := im.W/fx, im.H/fy
	for y := 0; y < fullH; y++ {
		for x := 0; x < fullW; x++ {
			r, g, b := avg(x*fx, y*fy, fx, fy, mulFull)
			out.Set(x, y, r, g, b)
		}
	}
	// trailing column (full row height x remaining width)
	if remW := im.W % fx; remW > 0 {
		m := mul(remW * fy)
		for y := 0; y < fullH; y++ {
			r, g, b := avg(fullW*fx, y*fy, remW, fy, m)
			out.Set(fullW, y, r, g, b)
		}
	}
	// trailing row (full block width x remaining height)
	if remH := im.H % fy; remH > 0 {
		m := mul(fx * remH)
		for x := 0; x < fullW; x++ {
			r, g, b := avg(x*fx, fullH*fy, fx, remH, m)
			out.Set(x, fullH, r, g, b)
		}
	}
	// bottom-right corner (remaining width x remaining height)
	if remW := im.W % fx; remW > 0 {
		if remH := im.H % fy; remH > 0 {
			m := mul(remW * remH)
			r, g, b := avg(fullW*fx, fullH*fy, remW, remH, m)
			out.Set(fullW, fullH, r, g, b)
		}
	}
	return out
}

// pilResizeBilinear implements PIL Image.resize(BILINEAR) semantics (triangle kernel, support 1).
func pilResizeBilinear(im *imops.Image, dw, dh int) *imops.Image {
	return pilResize(im, dw, dh, triKernel, 1.0)
}

// pilResizeBicubic implements PIL Image.resize(BICUBIC) semantics (Catmull-Rom a=-0.5, support 2).
func pilResizeBicubic(im *imops.Image, dw, dh int) *imops.Image {
	return pilResize(im, dw, dh, cubicKernel, 2.0)
}

// pilResizeBicubicBox is BICUBIC with a box: scale uses box size (floating-point,
// float32 at the PIL C end), window clamping still uses actual image size.
func pilResizeBicubicBox(im *imops.Image, inWF, inHF float64, dw, dh int) *imops.Image {
	return pilResizeBox(im, inWF, inHF, dw, dh, cubicKernel, 2.0)
}

// triKernel is PIL BILINEAR's triangle kernel.
func triKernel(x float64) float64 {
	x = math.Abs(x)
	if x < 1 {
		return 1 - x
	}
	return 0
}

// cubicKernel is the PIL BICUBIC kernel (a=-0.5).
func cubicKernel(x float64) float64 {
	x = math.Abs(x)
	if x < 1 {
		return 1.5*x*x*x - 2.5*x*x + 1
	}
	if x < 2 {
		return -0.5*x*x*x + 2.5*x*x - 4*x + 2
	}
	return 0
}

// pilResize implements PIL Image.resize semantics (aligned segment by segment
// with _imagingresample.c): horizontal then vertical two passes (intermediate
// uint8); weights computed in float64 then fixed-pointed to int32 (x2^22 rounded),
// accumulation int64 with 2^21 half-point bias, output arithmetic right shift 22
// then clamp (Pillow 8bpc path).
func pilResize(im *imops.Image, dw, dh int, kernel func(float64) float64, baseSupport float64) *imops.Image {
	return pilResizeBox(im, float64(im.W), float64(im.H), dw, dh, kernel, baseSupport)
}

// pilResizeBox is the box-generic version of pilResize: scale uses floating-point
// box size (cast to float32 to match PIL C float parameters), window clamping uses
// actual image size.
func pilResizeBox(im *imops.Image, inWF, inHF float64, dw, dh int, kernel func(float64) float64, baseSupport float64) *imops.Image {
	// PIL precompute_coeffs in0/in1 are C float
	inWF = float64(float32(inWF))
	inHF = float64(float32(inHF))
	wx := pilResizeWeightsBox(im.W, inWF, dw, kernel, baseSupport)
	wy := pilResizeWeightsBox(im.H, inHF, dh, kernel, baseSupport)
	// horizontal pass: HxW -> Hxdw (uint8, PIL intermediate buffer is uint8)
	mid := make([]uint8, im.H*dw*3)
	for y := 0; y < im.H; y++ {
		for x := 0; x < dw; x++ {
			var acc [3]int64
			for _, w := range wx[x] {
				r, g, b := im.At(w.Pos, y)
				acc[0] += int64(r) * int64(w.K)
				acc[1] += int64(g) * int64(w.K)
				acc[2] += int64(b) * int64(w.K)
			}
			o := (y*dw + x) * 3
			mid[o] = pilFix8(acc[0])
			mid[o+1] = pilFix8(acc[1])
			mid[o+2] = pilFix8(acc[2])
		}
	}
	// vertical pass: Hxdw -> dhxdw
	out := &imops.Image{W: dw, H: dh, RGB: make([]uint8, dw*dh*3)}
	for y := 0; y < dh; y++ {
		for x := 0; x < dw; x++ {
			var acc [3]int64
			for _, w := range wy[y] {
				o := (w.Pos*dw + x) * 3
				acc[0] += int64(mid[o]) * int64(w.K)
				acc[1] += int64(mid[o+1]) * int64(w.K)
				acc[2] += int64(mid[o+2]) * int64(w.K)
			}
			dst := (y*dw + x) * 3
			out.RGB[dst] = pilFix8(acc[0])
			out.RGB[dst+1] = pilFix8(acc[1])
			out.RGB[dst+2] = pilFix8(acc[2])
		}
	}
	return out
}

// pilWeight is a single fixed-point weight (K is the x2^22 fixed-point value,
// Pos is the input index).
type pilWeight struct {
	Pos int
	K   int32
}

// pilPrecisionBits is the fixed-point precision of the Pillow 8bpc path (32-8-2).
const pilPrecisionBits = 22

// pilFix8 matches Pillow clip8: add the 2^(P-1) half-point bias to the fixed-point
// sum, arithmetic right shift, clamp to 0-255.
func pilFix8(acc int64) uint8 {
	v := (acc + 1<<(pilPrecisionBits-1)) >> pilPrecisionBits
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

// pilResizeWeights computes 1D PIL resampling fixed-point weights (source
// precompute_coeffs + normalize_coeffs_8bpc): center=(i+0.5)*scale; window
// [round(center-support), round(center+support)] (clamped); weights
// filter(d/filterscale) normalized then fixed-pointed with +/-0.5 bias by sign
// (round half away from zero).
func pilResizeWeights(sx, dx int, kernel func(float64) float64, baseSupport float64) [][]pilWeight {
	return pilResizeWeightsBox(sx, float64(sx), dx, kernel, baseSupport)
}

// pilResizeWeightsBox: scale uses the floating-point box size inF, window clamp
// uses actual image size sx.
func pilResizeWeightsBox(sx int, inF float64, dx int, kernel func(float64) float64, baseSupport float64) [][]pilWeight {
	scale := inF / float64(dx)
	filterscale := scale
	if filterscale < 1 {
		filterscale = 1
	}
	support := baseSupport * filterscale
	invScale := 1.0 / filterscale
	out := make([][]pilWeight, dx)
	for i := 0; i < dx; i++ {
		center := (float64(i)+0.5)*scale - 0.5 + 0.5 // = (i+0.5)*scale (kernel argument includes +0.5)
		lo := int(center - support + 0.5)
		if lo < 0 {
			lo = 0
		}
		hi := int(center + support + 0.5)
		if hi > sx {
			hi = sx
		}
		var ws []pilWeight
		sum := 0.0
		raw := make([]float64, 0, hi-lo)
		for x := lo; x < hi; x++ {
			w := kernel((float64(x) - center + 0.5) * invScale)
			raw = append(raw, w)
			sum += w
		}
		if sum == 0 {
			// PIL: when ww==0 weights stay all-zero (black output). Use nearest point as defense.
			x := int(math.Round(center - 0.5))
			if x < 0 {
				x = 0
			} else if x > sx-1 {
				x = sx - 1
			}
			return append(out[:i:i], []pilWeight{{x, 1 << pilPrecisionBits}})
		}
		for _, w := range raw {
			fn := w / sum
			k := fn * (1 << pilPrecisionBits)
			var ki int64
			if k < 0 {
				ki = int64(k - 0.5)
			} else {
				ki = int64(k + 0.5)
			}
			_ = ki
			ws = append(ws, pilWeight{Pos: 0, K: int32(ki)})
		}
		for j := range ws {
			ws[j].Pos = lo + j
		}
		out[i] = ws
	}
	return out
}
