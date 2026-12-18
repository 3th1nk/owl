// Package pipeline assembles the pre/post-processing of the PP-OCR pipeline's
// detection, direction classification and recognition modules (semantics
// aligned with the paddlex 3.8 source).
package pipeline

import (
	"math"

	"github.com/3th1nk/owl/internal/ocr/geom"
	"github.com/3th1nk/owl/internal/ocr/imops"
)

// RoundHalfEven rounds half to even (Python's round; det size and coordinate
// conversions depend on it).
func RoundHalfEven(v float64) float64 {
	f := math.Floor(v)
	diff := v - f
	if diff > 0.5 {
		return f + 1
	}
	if diff < 0.5 {
		return f
	}
	if int(f)%2 == 0 {
		return f
	}
	return f + 1
}

// DetInput is the detection model input (NHWC float32, normalized).
type DetInput struct {
	Data           []float32
	W, H           int // network input size (multiple of 32)
	SrcW, SrcH     int // source image size
	RatioW, RatioH float64
}

// DetPreprocess performs detection preprocessing: RGB image -> resize
// (limit_type=min) -> normalize (ImageNet).
// Semantics aligned with paddlex DetResizeForTest(resize_type 0) + NormalizeImage.
func DetPreprocess(im *imops.Image) (*DetInput, error) {
	h, w := im.H, im.W
	if h+w < 64 {
		nw, nh := w, h
		if nw < 32 {
			nw = 32
		}
		if nh < 32 {
			nh = 32
		}
		pad := &imops.Image{W: nw, H: nh, RGB: make([]uint8, nw*nh*3)}
		for y := 0; y < h; y++ {
			copy(pad.RGB[y*nw*3:(y*nw+w)*3], im.RGB[y*w*3:(y*w+w)*3])
		}
		im, h, w = pad, nh, nw
	}
	ratio := 1.0
	if math.Min(float64(h), float64(w)) < DET_LIMIT {
		if h < w {
			ratio = DET_LIMIT / float64(h)
		} else {
			ratio = DET_LIMIT / float64(w)
		}
	}
	rh, rw := int(float64(h)*ratio), int(float64(w)*ratio)
	if maxI(rh, rw) > DET_MAX_SIDE {
		r2 := float64(DET_MAX_SIDE) / float64(maxI(rh, rw))
		rh, rw = int(float64(rh)*r2), int(float64(rw)*r2)
	}
	nh := int(RoundHalfEven(float64(rh)/32) * 32)
	nw := int(RoundHalfEven(float64(rw)/32) * 32)
	if nh < 32 {
		nh = 32
	}
	if nw < 32 {
		nw = 32
	}
	data := imops.ResizeF32(im, nw, nh)
	// normalize: RGB * 1/255, subtract ImageNet mean and divide by std (channel stride 3)
	for p := 0; p < len(data); p += 3 {
		data[p] = (data[p]/255 - DET_MEAN[0]) / DET_STD[0]
		data[p+1] = (data[p+1]/255 - DET_MEAN[1]) / DET_STD[1]
		data[p+2] = (data[p+2]/255 - DET_MEAN[2]) / DET_STD[2]
	}
	return &DetInput{
		Data: data, W: nw, H: nh, SrcW: w, SrcH: h,
		RatioW: float64(nw) / float64(w), RatioH: float64(nh) / float64(h),
	}, nil
}

func maxI(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// Detection parameters (official OCR.yaml defaults).
const (
	DET_LIMIT    = 64
	DET_MAX_SIDE = 4000
	DB_THRESH    = 0.3
	DB_BOX_TH    = 0.6
	DB_UNCLIP    = 1.5
	DB_MAX_CAND  = 3000
)

var (
	DET_MEAN = [3]float32{0.485, 0.456, 0.406}
	DET_STD  = [3]float32{0.229, 0.224, 0.225}
)

// DetPostprocess is DB postprocessing: probability map -> sorted 4-point boxes
// in source-image coordinates.
// prob is det output (1,1,nh,nw) in contiguous logical NCHW layout.
func (p *DetParams) DetPostprocess(prob []float32, nw, nh, srcW, srcH int) [][4][2]float64 {
	if p.Thresh == 0 {
		p.Thresh = DB_THRESH
	}
	if p.BoxThresh == 0 {
		p.BoxThresh = DB_BOX_TH
	}
	if p.Unclip == 0 {
		p.Unclip = DB_UNCLIP
	}
	if p.MaxCand == 0 {
		p.MaxCand = DB_MAX_CAND
	}
	bitmap := make([]uint8, nw*nh)
	th := float32(p.Thresh)
	for i, v := range prob {
		if v > th {
			bitmap[i] = 1
		}
	}
	if p.Dilate {
		dilate3x3(bitmap, nw, nh)
	}
	contours := geom.Contours(bitmap, nw, nh)
	if len(contours) > p.MaxCand {
		contours = contours[:p.MaxCand]
	}
	var out [][4][2]float64
	for _, contour := range contours {
		box, sside := geom.MiniBoxes(contour)
		if sside < 3 {
			continue
		}
		pts := make([][2]float64, 4)
		copy(pts, box[:])
		score := geom.ScoreInsideBox(prob, nw, nh, pts)
		if p.BoxThresh > score {
			continue
		}
		// unclip rounded corners (pyclipper integer coordinates)
		ipts := make([][2]float64, 4)
		for i, q := range pts {
			ipts[i] = [2]float64{math.Round(q[0]), math.Round(q[1])}
		}
		area := geom.PolyArea(pts)
		per := geom.PolyPerimeter(pts)
		if per == 0 {
			continue
		}
		delta := area * p.Unclip / per
		expanded := geom.OffsetRound(ipts, delta)
		if len(expanded) < 3 {
			continue
		}
		pts2 := make([]geom.Point, len(expanded))
		for i, p := range expanded {
			pts2[i] = geom.Point{X: int(p[0]), Y: int(p[1])}
		}
		box2, sside2 := geom.MiniBoxes(pts2)
		if sside2 < 5 { // min_size + 2
			continue
		}
		// map back to source image coordinates (round half even + clip)
		ws := float64(srcW) / float64(nw)
		hs := float64(srcH) / float64(nh)
		var poly [4][2]float64
		for i := 0; i < 4; i++ {
			x := int(RoundHalfEven(box2[i][0] * ws))
			y := int(RoundHalfEven(box2[i][1] * hs))
			if x < 0 {
				x = 0
			}
			if y < 0 {
				y = 0
			}
			if x > srcW {
				x = srcW
			}
			if y > srcH {
				y = srcH
			}
			poly[i] = [2]float64{float64(x), float64(y)}
		}
		out = append(out, poly)
	}
	geom.SortQuad(out)
	return out
}

// DetParams holds detection postprocessing parameters (populated from engine options).
type DetParams struct {
	Thresh    float64
	BoxThresh float64
	Unclip    float64
	MaxCand   int
	Dilate    bool
}

// dilate3x3 applies a 3x3 max dilation to the binary bitmap (morphological
// dilation when official dilated=True).
func dilate3x3(bitmap []uint8, w, h int) {
	out := make([]uint8, len(bitmap))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var v uint8
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					nx, ny := x+dx, y+dy
					if nx < 0 || nx >= w || ny < 0 || ny >= h {
						continue
					}
					if bitmap[ny*w+nx] > v {
						v = bitmap[ny*w+nx]
					}
				}
			}
			out[y*w+x] = v
		}
	}
	copy(bitmap, out)
}

// CropLine corresponds to get_minarea_rect_crop: minimum-area rectangle
// normalization + perspective crop; rotates 90 degrees when aspect ratio >= 1.5.
func CropLine(im *imops.Image, pts [][2]float64) *imops.Image {
	ip := make([]geom.Point, len(pts))
	for i, p := range pts {
		ip[i] = geom.Point{X: int(math.Round(p[0])), Y: int(math.Round(p[1]))}
	}
	box, _ := geom.MiniBoxes(ip)
	var b4 [4][2]float64
	copy(b4[:], box[:])
	return imops.CropAffine(im, b4)
}
