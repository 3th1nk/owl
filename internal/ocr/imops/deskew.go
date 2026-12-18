package imops

import "math"

// Scanned-page deskew (small-angle skew correction, projection method):
// grayscale downsample and binarize, then shear-project rows at candidate
// angles; the angle with the highest projection variance is the page skew
// (aligned text lines concentrate ink into peaks in the row histogram). Only
// when |angle| reaches the threshold is the full-resolution image bilinearly
// rotated. Range +/-MaxDeskewAngle -- larger angles are 90/180/270-degree page
// orientation issues handled by orientation classification and EXIF, not here.

const (
	// MaxDeskewAngle is the upper bound of the correction angle (degrees).
	MaxDeskewAngle = 5.0
	// DeskewMinAngle is the minimum angle to trigger rotation (degrees): smaller skew does not help det.
	DeskewMinAngle = 0.3
	// deskewDetectWidth is the downsampled width for angle detection (pixels).
	deskewDetectWidth = 400
	// deskewStep / deskewFineStep are coarse and fine sweep steps (degrees).
	deskewStep     = 0.5
	deskewFineStep = 0.1
)

// DetectSkew detects the page skew angle (degrees; positive = text lines tilted
// clockwise with the right end lower, so correction rotates counter-clockwise).
// Based on row shear-projection concentration of binary ink.
func DetectSkew(im *Image) float64 {
	// grayscale downsample (keeps aspect ratio, width capped at deskewDetectWidth).
	scale := 1.0
	dw := im.W
	if im.W > deskewDetectWidth {
		scale = float64(deskewDetectWidth) / float64(im.W)
		dw = deskewDetectWidth
	}
	dh := int(float64(im.H)*scale + 0.5)
	if dh < 16 || dw < 16 {
		return 0
	}
	gray := make([]uint8, dw*dh)
	for y := 0; y < dh; y++ {
		sy := int((float64(y) + 0.5) / scale)
		if sy >= im.H {
			sy = im.H - 1
		}
		for x := 0; x < dw; x++ {
			sx := int((float64(x) + 0.5) / scale)
			if sx >= im.W {
				sx = im.W - 1
			}
			r, g, b := im.At(sx, sy)
			gray[y*dw+x] = uint8((int(r)*299 + int(g)*587 + int(b)*114) / 1000)
		}
	}
	// Otsu binarization: ink = 1 (gray rewritten in place as a 0/1 mask).
	if binarizeInk(gray, dw, dh) == 0 {
		return 0 // blank page
	}

	// coarse sweep: row histogram of the shear projection; maximum variance is the alignment angle.
	best, bestScore := 0.0, math.Inf(-1)
	for ang := -MaxDeskewAngle; ang <= MaxDeskewAngle+1e-9; ang += deskewStep {
		if s := skewScore(gray, dw, dh, ang); s > bestScore {
			bestScore, best = s, ang
		}
	}
	// refine: rescan within +/-1 step of the peak at the fine step.
	lo := math.Max(best-deskewStep, -MaxDeskewAngle)
	hi := math.Min(best+deskewStep, MaxDeskewAngle)
	for ang := lo; ang <= hi+1e-9; ang += deskewFineStep {
		if s := skewScore(gray, dw, dh, ang); s > bestScore {
			bestScore, best = s, ang
		}
	}
	return best
}

// skewScore computes row shear-projection concentration at angle ang: when
// content is tilted by ang degrees, add a per-row shear compensation so text on
// the same line lands in the same histogram bin; aligned text forms a sharp
// peak (positive = content tilted clockwise; lower rows shift right in a y-down
// raster).
func skewScore(ink []uint8, w, h int, ang float64) float64 {
	t := math.Tan(ang * math.Pi / 180)
	shift := int(math.Ceil(float64(h)/2*math.Abs(t))) + 1
	bins := make([]int, w+2*shift)
	for y := 0; y < h; y++ {
		dx := int(math.Round((float64(y) - float64(h)/2) * t))
		base := y * w
		for x := 0; x < w; x++ {
			if ink[base+x] != 0 {
				bins[x+dx+shift]++
			}
		}
	}
	// ink concentration sum(v^2)/sum(v) (independent of histogram width -- shear
	// changes the bin count, and a variance formula with a mean term systematically
	// favors large angles, measured hitting the +/-5 degree range boundary).
	sum, sq := 0, 0.0
	for _, v := range bins {
		sum += v
		sq += float64(v) * float64(v)
	}
	if sum == 0 {
		return 0
	}
	return sq / float64(sum)
}

// binarizeInk binarizes grayscale with an Otsu threshold and returns the ink (dark) pixel count.
func binarizeInk(gray []uint8, w, h int) int {
	hist := [256]int{}
	for _, v := range gray {
		hist[v]++
	}
	total := w * h
	sumAll := 0
	for v, c := range hist {
		sumAll += v * c
	}
	sumB, wB, best, thresh := 0.0, 0.0, 0.0, 128
	for v := 0; v < 256; v++ {
		wB += float64(hist[v])
		if wB == 0 {
			continue
		}
		wF := float64(total) - wB
		if wF == 0 {
			break
		}
		sumB += float64(v * hist[v])
		mB := sumB / wB
		mF := (float64(sumAll) - sumB) / wF
		if between := wB * wF * (mB - mF) * (mB - mF); between > best {
			best, thresh = between, v
		}
	}
	count := 0
	for i, v := range gray {
		if int(v) < thresh {
			gray[i] = 1
			count++
		} else {
			gray[i] = 0
		}
	}
	return count
}

// Deskew detects and corrects small-angle skew: returns im as-is (zero-copy)
// when |angle| < DeskewMinAngle; otherwise rotates the full-resolution image
// bilinearly back to horizontal (a positive detected angle rotates
// counter-clockwise), filling empty areas with white.
func Deskew(im *Image) (*Image, float64) {
	ang := DetectSkew(im)
	if math.Abs(ang) < DeskewMinAngle {
		return im, 0
	}
	return RotateBilinear(im, -ang), ang
}

// RotateBilinear rotates the image: positive angle = content clockwise (right
// end lowers, y-down raster); output size expands to fit the rotated image and
// empty corners are white. dst(x,y) is inverse-mapped back to src and sampled
// bilinearly.
func RotateBilinear(im *Image, ang float64) *Image {
	rad := ang * math.Pi / 180
	sin, cos := math.Sin(rad), math.Cos(rad)
	// output size: bounding box of the transformed corners.
	corners := [4][2]float64{
		rotatePt(0, 0, cos, sin), rotatePt(float64(im.W), 0, cos, sin),
		rotatePt(0, float64(im.H), cos, sin), rotatePt(float64(im.W), float64(im.H), cos, sin),
	}
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, c := range corners {
		minX, maxX = math.Min(minX, c[0]), math.Max(maxX, c[0])
		minY, maxY = math.Min(minY, c[1]), math.Max(maxY, c[1])
	}
	dw, dh := int(math.Ceil(maxX-minX)), int(math.Ceil(maxY-minY))
	out := &Image{W: dw, H: dh, RGB: make([]uint8, dw*dh*3)}
	for i := 0; i < len(out.RGB); i += 3 {
		out.RGB[i], out.RGB[i+1], out.RGB[i+2] = 0xff, 0xff, 0xff
	}
	// dst center maps to src center: inverse-map source pixels; out-of-bounds stays white.
	cxD, cyD := float64(dw)/2, float64(dh)/2
	cxS, cyS := float64(im.W)/2, float64(im.H)/2
	// inverse rotation matrix (negated angle).
	rsin, rcos := math.Sin(-rad), math.Cos(-rad)
	for y := 0; y < dh; y++ {
		fy := float64(y) - cyD
		for x := 0; x < dw; x++ {
			fx := float64(x) - cxD
			sx := fx*rcos - fy*rsin + cxS
			sy := fx*rsin + fy*rcos + cyS
			if sx < 0 || sy < 0 || sx > float64(im.W-1) || sy > float64(im.H-1) {
				continue
			}
			x0, y0 := int(math.Floor(sx)), int(math.Floor(sy))
			x1, y1 := x0+1, y0+1
			if x1 >= im.W {
				x1 = im.W - 1
			}
			if y1 >= im.H {
				y1 = im.H - 1
			}
			tx, ty := sx-float64(x0), sy-float64(y0)
			o := (y*dw + x) * 3
			for ch := 0; ch < 3; ch++ {
				p00 := float64(im.RGB[(y0*im.W+x0)*3+ch])
				p01 := float64(im.RGB[(y0*im.W+x1)*3+ch])
				p10 := float64(im.RGB[(y1*im.W+x0)*3+ch])
				p11 := float64(im.RGB[(y1*im.W+x1)*3+ch])
				top := p00 + (p01-p00)*tx
				bot := p10 + (p11-p10)*tx
				out.RGB[o+ch] = uint8(top + (bot-top)*ty + 0.5)
			}
		}
	}
	return out
}

// rotatePt rotates a point counter-clockwise (used for output bounding-box calculation).
func rotatePt(x, y float64, cos, sin float64) [2]float64 {
	return [2]float64{x*cos - y*sin, x*sin + y*cos}
}
