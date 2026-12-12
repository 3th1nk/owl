// Package imops 提供文本管线所需的图像操作:双线性缩放、透视变换
// (双三次 + 边界复制)、旋转,语义对齐 OpenCV(cv2.resize INTER_LINEAR、
// cv2.warpPerspective INTER_CUBIC + BORDER_REPLICATE、cv2.rotate)。
package imops

import "math"

// Image 为 8 位 RGB 图(解码后即 RGB,无需 BGR 转换)。
type Image struct {
	W, H int
	RGB  []uint8 // H×W×3,行优先
}

func (im *Image) At(x, y int) (uint8, uint8, uint8) {
	o := (y*im.W + x) * 3
	return im.RGB[o], im.RGB[o+1], im.RGB[o+2]
}

func (im *Image) Set(x, y int, r, g, b uint8) {
	o := (y*im.W + x) * 3
	im.RGB[o], im.RGB[o+1], im.RGB[o+2] = r, g, b
}

// ResizeF32 把图像缩放到 (dw, dh),返回 HWC float32(RGB 序,0–255)。
// 双线性、半像素中心、边缘 clamp,输出取整(语义对应 cv2.resize INTER_LINEAR
// 的 uint8 输出;不取整会在归一化域留 ±0.5/255 的残差,经模型放大改变 det
// 概率图的边缘像素)。
// resizeCoefScale 为 OpenCV INTER_RESIZE_COEF_SCALE(2^11)。
const resizeCoefScale = 2048

func ResizeF32(im *Image, dw, dh int) []float32 {
	out := make([]float32, dw*dh*3)
	sx := float64(im.W) / float64(dw)
	sy := float64(im.H) / float64(dh)
	scaleF32 := float32(1.0 / float64(resizeCoefScale*resizeCoefScale))
	for y := 0; y < dh; y++ {
		fy := (float64(y)+0.5)*sy - 0.5
		y0 := int(math.Floor(fy))
		ty := fy - float64(y0)
		if y0 < 0 {
			y0, ty = 0, 0
		}
		if y0 > im.H-2 {
			y0, ty = im.H-2, 1
		}
		y1 := y0 + 1
		cy0 := int64(math.Round((1 - ty) * resizeCoefScale))
		cy1 := int64(math.Round(ty * resizeCoefScale))
		for x := 0; x < dw; x++ {
			fx := (float64(x)+0.5)*sx - 0.5
			x0 := int(math.Floor(fx))
			tx := fx - float64(x0)
			if x0 < 0 {
				x0, tx = 0, 0
			}
			if x0 > im.W-2 {
				x0, tx = im.W-2, 1
			}
			x1 := x0 + 1
			cx0 := int64(math.Round((1 - tx) * resizeCoefScale))
			cx1 := int64(math.Round(tx * resizeCoefScale))
			o := (y*dw + x) * 3
			for ch := 0; ch < 3; ch++ {
				s00 := int64(im.RGB[(y0*im.W+x0)*3+ch])
				s01 := int64(im.RGB[(y0*im.W+x1)*3+ch])
				s10 := int64(im.RGB[(y1*im.W+x0)*3+ch])
				s11 := int64(im.RGB[(y1*im.W+x1)*3+ch])
				sum := (cx0*cy0)*s00 + (cx1*cy0)*s01 + (cx0*cy1)*s10 + (cx1*cy1)*s11
				v := math.RoundToEven(float64(float32(sum) * scaleF32))
				if v < 0 {
					v = 0
				}
				if v > 255 {
					v = 255
				}
				out[o+ch] = float32(v)
			}
		}
	}
	return out
}

// cubic 权重(OpenCV 的 a=-0.75)。采样点 = ix+t(t∈[0,1)),四邻域
// ix-1/ix/ix+1/ix+2 的距离分别为 t+1/t/1-t/2-t,权重下标与之一一对应。
func cubicW(t float64) [4]float64 {
	t = math.Abs(t)
	return [4]float64{poly7(t + 1), poly7(t), poly7(1 - t), poly7(2 - t)}
}

func poly7(x float64) float64 {
	x = math.Abs(x)
	if x <= 1 {
		return 1.5*x*x*x - 2.5*x*x + 1
	}
	if x < 2 {
		return -0.5*x*x*x + 2.5*x*x - 4*x + 2
	}
	return 0
}

// sampleClamp 双三次采样(坐标 clamp 到边缘,对应 BORDER_REPLICATE)。
func (im *Image) sampleCubic(fx, fy float64, ch int) float64 {
	ix := int(math.Floor(fx))
	iy := int(math.Floor(fy))
	dx, dy := fx-math.Floor(fx), fy-math.Floor(fy)
	wx := cubicW(dx)
	wy := cubicW(dy)
	clamp := func(v, hi int) int {
		if v < 0 {
			return 0
		}
		if v > hi {
			return hi
		}
		return v
	}
	var acc float64
	for r := 0; r < 4; r++ {
		yy := clamp(iy-1+r, im.H-1)
		var row float64
		for cc := 0; cc < 4; cc++ {
			xx := clamp(ix-1+cc, im.W-1)
			row += wx[cc] * float64(im.RGB[(yy*im.W+xx)*3+ch])
		}
		acc += wy[r] * row
	}
	return acc
}

// WarpPerspective 透视变换到 (dw, dh),双三次插值 + 边界复制。
// M 为 3×3(输出→输入的逆映射由调用方传入 src→dst 的矩阵求逆后使用,
// 此处直接收逆映射)。
func WarpPerspective(im *Image, inv [9]float64, dw, dh int) *Image {
	out := &Image{W: dw, H: dh, RGB: make([]uint8, dw*dh*3)}
	for y := 0; y < dh; y++ {
		for x := 0; x < dw; x++ {
			d := inv[6]*float64(x) + inv[7]*float64(y) + inv[8]
			if d == 0 {
				continue
			}
			fx := (inv[0]*float64(x) + inv[1]*float64(y) + inv[2]) / d
			fy := (inv[3]*float64(x) + inv[4]*float64(y) + inv[5]) / d
			if math.IsNaN(fx) || math.IsNaN(fy) {
				continue
			}
			o := (y*dw + x) * 3
			for ch := 0; ch < 3; ch++ {
				v := im.sampleCubic(fx, fy, ch)
				t := int(v + 0.5)
				if t < 0 {
					t = 0
				}
				if t > 255 {
					t = 255
				}
				out.RGB[o+ch] = uint8(t)
			}
		}
	}
	return out
}

// Invert3x3 求 3×3 矩阵逆;奇异返回 false。
func Invert3x3(m [9]float64) ([9]float64, bool) {
	a, b, c := m[0], m[1], m[2]
	d, e, f := m[3], m[4], m[5]
	g, h, i := m[6], m[7], m[8]
	det := a*(e*i-f*h) - b*(d*i-f*g) + c*(d*h-e*g)
	if det == 0 {
		return [9]float64{}, false
	}
	inv := [9]float64{
		(e*i - f*h) / det, (c*h - b*i) / det, (b*f - c*e) / det,
		(f*g - d*i) / det, (a*i - c*g) / det, (c*d - a*f) / det,
		(d*h - e*g) / det, (b*g - a*h) / det, (a*e - b*d) / det,
	}
	return inv, true
}

// CropAffine 对应 get_rotate_crop_image:四点(逻辑 NCHW 域顺序为
// 规范化后的 box)透视裁剪到轴对齐矩形,双三次 + 边界复制;
// 高宽比 ≥1.5 时逆时针旋转 90°(np.rot90)。
func CropAffine(im *Image, box [4][2]float64) *Image {
	cw := int(math.Max(dist(box[0], box[1]), dist(box[2], box[3])))
	ch := int(math.Max(dist(box[0], box[3]), dist(box[1], box[2])))
	if cw < 1 {
		cw = 1
	}
	if ch < 1 {
		ch = 1
	}
	// src→dst 透视矩阵(4 点对,8 自由度),语义对应 cv2.getPerspectiveTransform
	dst := [4][2]float64{{0, 0}, {float64(cw), 0}, {float64(cw), float64(ch)}, {0, float64(ch)}}
	m, ok := perspectiveMatrix(box, dst)
	if !ok {
		return &Image{W: 1, H: 1, RGB: make([]uint8, 3)}
	}
	inv, ok := Invert3x3(m)
	if !ok {
		return &Image{W: 1, H: 1, RGB: make([]uint8, 3)}
	}
	out := WarpPerspective(im, inv, cw, ch)
	if float64(out.H)/float64(out.W) >= 1.5 {
		out = Rot90(out)
	}
	return out
}

// perspectiveMatrix 解 4 点对的透视变换矩阵(src→dst),高斯消元。
func perspectiveMatrix(src, dst [4][2]float64) ([9]float64, bool) {
	var A [8][9]float64
	for i := 0; i < 4; i++ {
		x, y := src[i][0], src[i][1]
		u, v := dst[i][0], dst[i][1]
		A[i*2] = [9]float64{x, y, 1, 0, 0, 0, -x * u, -y * u, u}
		A[i*2+1] = [9]float64{0, 0, 0, x, y, 1, -x * v, -y * v, v}
	}
	x := gaussSolve(A[:])
	if x == nil {
		return [9]float64{}, false
	}
	return [9]float64{x[0], x[1], x[2], x[3], x[4], x[5], x[6], x[7], 1}, true
}

// gaussSolve 解 n 元线性方程组(部分主元高斯消元)。
func gaussSolve(a [][9]float64) []float64 {
	n := len(a)
	for col := 0; col < n; col++ {
		piv := col
		for r := col + 1; r < n; r++ {
			if math.Abs(a[r][col]) > math.Abs(a[piv][col]) {
				piv = r
			}
		}
		if math.Abs(a[piv][col]) < 1e-12 {
			return nil
		}
		a[col], a[piv] = a[piv], a[col]
		for r := 0; r < n; r++ {
			if r == col {
				continue
			}
			f := a[r][col] / a[col][col]
			for c2 := col; c2 <= n; c2++ {
				a[r][c2] -= f * a[col][c2]
			}
		}
	}
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		out[i] = a[i][n] / a[i][i]
	}
	return out
}

func dist(a, b [2]float64) float64 {
	dx, dy := b[0]-a[0], b[1]-a[1]
	return math.Sqrt(dx*dx + dy*dy)
}

// Rot90 逆时针旋转 90°(np.rot90 语义:新第 0 行 = 原第 0 列)。
func Rot90(im *Image) *Image {
	out := &Image{W: im.H, H: im.W, RGB: make([]uint8, len(im.RGB))}
	for y := 0; y < im.H; y++ {
		for x := 0; x < im.W; x++ {
			// np.rot90: out[H-1-x][y] = in[y][x]
			out.RGB[((im.W-1-x)*im.H+y)*3+0] = im.RGB[(y*im.W+x)*3+0]
			out.RGB[((im.W-1-x)*im.H+y)*3+1] = im.RGB[(y*im.W+x)*3+1]
			out.RGB[((im.W-1-x)*im.H+y)*3+2] = im.RGB[(y*im.W+x)*3+2]
		}
	}
	return out
}

// Rot180 旋转 180°(按像素,通道顺序不变)。
func Rot180(im *Image) *Image {
	out := &Image{W: im.W, H: im.H, RGB: make([]uint8, len(im.RGB))}
	np := im.W * im.H
	for p := 0; p < np; p++ {
		q := np - 1 - p
		out.RGB[p*3+0] = im.RGB[q*3+0]
		out.RGB[p*3+1] = im.RGB[q*3+1]
		out.RGB[p*3+2] = im.RGB[q*3+2]
	}
	return out
}
