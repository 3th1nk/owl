// Package pipeline 组装 PP-OCR 管线的检测、方向分类与识别三个模块的
// 前后处理(语义对齐 paddlex 3.8 源码,规格核对记录见会话台账)。
package pipeline

import (
	"math"

	"github.com/3th1nk/owl/internal/ocr/geom"
	"github.com/3th1nk/owl/internal/ocr/imops"
)

// RoundHalfEven 半偶取整(Python 的 round;det 尺寸与坐标换算依赖它)。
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

// DetInput 为检测模型的输入(NHWC float32,已归一化)。
type DetInput struct {
	Data           []float32
	W, H           int // 网络输入尺寸(32 倍数)
	SrcW, SrcH     int // 原图尺寸
	RatioW, RatioH float64
}

// DetPreprocess 检测前处理:RGB 图 → 缩放(limit_type=min)→ 归一化(ImageNet)。
// 语义对齐 paddlex DetResizeForTest(resize_type 0)+ NormalizeImage。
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
	// 归一化:RGB × 1/255,减 ImageNet 均值除方差(通道维 stride 3)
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

// 检测参数(OCR.yaml 官方缺省)。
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

// DetPostprocess DB 后处理:概率图 → 原图坐标四点框(已排序)。
// prob 为 det 输出 (1,1,nh,nw) 逻辑 NCHW 的连续数据。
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
	if debugPost != nil {
		debugPost.Logf("contours=%d", len(contours))
	}
	if len(contours) > p.MaxCand {
		contours = contours[:p.MaxCand]
	}
	var out [][4][2]float64
	for i3, contour := range contours {
		box, sside := geom.MiniBoxes(contour)
		if debugPost != nil {
			mnx, mxx, mny, mxy := 1<<30, -1, 1<<30, -1
			for _, q := range contour {
				if q.X < mnx {
					mnx = q.X
				}
				if q.X > mxx {
					mxx = q.X
				}
				if q.Y < mny {
					mny = q.Y
				}
				if q.Y > mxy {
					mxy = q.Y
				}
			}
			debugPost.Logf("  contour %d: 点 %d 范围 x[%d,%d] y[%d,%d] sside %.1f", i3, len(contour), mnx, mxx, mny, mxy, sside)
		}
		if sside < 3 {
			continue
		}
		pts := make([][2]float64, 4)
		copy(pts, box[:])
		score := geom.ScoreInsideBox(prob, nw, nh, pts)
		if debugPost != nil {
			debugPost.Logf("  score %.3f", score)
		}
		if p.BoxThresh > score {
			continue
		}
		// 圆角外扩(pyclipper 整数坐标)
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
		// 映射回原图坐标(round 半偶 + clip)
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

// DetParams 为检测后处理的参数集合(由引擎选项填充)。
type DetParams struct {
	Thresh    float64
	BoxThresh float64
	Unclip    float64
	MaxCand   int
	Dilate    bool
}

// dilate3x3 对二值图做 3×3 最大值膨胀(官方 dilated=True 时的形态学膨胀)。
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

// CropLine 对应 get_minarea_rect_crop:最小面积矩形规范化 + 透视裁剪;
// 高宽比 ≥ 1.5 时旋转 90°。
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

var debugPost interface {
	Logf(format string, args ...any)
}

// SetDebugPost 挂接调试日志(测试用)。
func SetDebugPost(l interface {
	Logf(format string, args ...any)
}) {
	debugPost = l
}
