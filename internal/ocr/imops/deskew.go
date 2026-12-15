package imops

import "math"

// 扫描件 deskew（小角度倾斜矫正，投影法）：灰度降采样二值化后按候选
// 角度做行剪切投影，投影方差最大的角度即页面倾斜角（文本行对齐时行
// 内墨迹在投影直方图上聚峰）；|角度| 达阈值才对全分辨率图做双线性旋
// 转。范围 ±MaxDeskewAngle——更大角度属 90/180/270° 页面方向问题，
// 归方向分类与 EXIF 处理，不在此矫正。

const (
	// MaxDeskewAngle 为矫正角度上限（度）。
	MaxDeskewAngle = 5.0
	// DeskewMinAngle 为触发旋转的最小角度（度）：更小的倾斜对 det 无益。
	DeskewMinAngle = 0.3
	// deskewDetectWidth 为角度检测用的降采样宽度（像素）。
	deskewDetectWidth = 400
	// deskewStep / deskewFineStep 为粗扫与细化步长（度）。
	deskewStep     = 0.5
	deskewFineStep = 0.1
)

// DetectSkew 检测页面倾斜角度（度，正值=文本行顺时针倾斜、右端下
// 沉，矫正需逆时针旋回）。基于二值墨迹的行剪切投影集中度。
func DetectSkew(im *Image) float64 {
	// 灰度降采样（保持纵横比，宽度封顶 deskewDetectWidth）。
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
	// Otsu 二值化：墨迹 = 1（gray 原地改写为 0/1 掩码）。
	if binarizeInk(gray, dw, dh) == 0 {
		return 0 // 空白页
	}

	// 粗扫：剪切投影的行直方图，方差最大处为对齐角。
	best, bestScore := 0.0, math.Inf(-1)
	for ang := -MaxDeskewAngle; ang <= MaxDeskewAngle+1e-9; ang += deskewStep {
		if s := skewScore(gray, dw, dh, ang); s > bestScore {
			bestScore, best = s, ang
		}
	}
	// 细化：峰值 ±1 步长内按细步长重扫。
	lo := math.Max(best-deskewStep, -MaxDeskewAngle)
	hi := math.Min(best+deskewStep, MaxDeskewAngle)
	for ang := lo; ang <= hi+1e-9; ang += deskewFineStep {
		if s := skewScore(gray, dw, dh, ang); s > bestScore {
			bestScore, best = s, ang
		}
	}
	return best
}

// skewScore 计算角度 ang 下的行剪切投影集中度：内容倾斜 ang 度时
// 逐行加剪切量补偿，使同行文本落入同一直方图位，对齐时直方图呈尖峰
// （正角=内容顺时针倾斜，y 向下栅格下低行右移）。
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
	// 墨迹集中度 Σv²/Σv（与直方图宽度无关——剪切会改变 bins 数，
	// 带均值项的方差公式会系统性偏好大角度，实测打满 ±5° 量程边界）。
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

// binarizeInk 以 Otsu 阈值二值化灰度图，返回墨迹（暗）像素数。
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

// Deskew 检测并矫正小角度倾斜：|角度| < DeskewMinAngle 时原样返回
// （零拷贝），否则全分辨率双线性旋转旋回水平（正检测角逆时针旋回），
// 空白填充白色。
func Deskew(im *Image) (*Image, float64) {
	ang := DetectSkew(im)
	if math.Abs(ang) < DeskewMinAngle {
		return im, 0
	}
	return RotateBilinear(im, -ang), ang
}

// RotateBilinear 旋转图像：正角=内容顺时针（右端下沉，y 向下栅格），
// 输出尺寸扩大到容下旋转后的整图，角落空白填白。dst(x,y) 反映射回
// src 采样，双线性插值。
func RotateBilinear(im *Image, ang float64) *Image {
	rad := ang * math.Pi / 180
	sin, cos := math.Sin(rad), math.Cos(rad)
	// 输出尺寸：四角变换后的包围盒。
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
	// dst 中心对应 src 中心：反映射取源像素，越界保持白底。
	cxD, cyD := float64(dw)/2, float64(dh)/2
	cxS, cyS := float64(im.W)/2, float64(im.H)/2
	// 反向旋转矩阵（角度取负）。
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

// rotatePt 逆时针旋转点（用于输出包围盒计算）。
func rotatePt(x, y float64, cos, sin float64) [2]float64 {
	return [2]float64{x*cos - y*sin, x*sin + y*cos}
}
