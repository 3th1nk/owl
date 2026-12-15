// PP-FormulaNet 公式识别前处理。
//
// 链路逐段对齐 MinerU pp_formulanet_plus_m/processors.py（RapidDoc 同源）：
// crop_margin（归一化后 <200 为墨迹的包围盒）→ 短边 resize 384（PIL BILINEAR，
// 缩小带抗混叠）→ thumbnail 长边 384 → 居中 pad 黑边 → 归一化
// (x/255−0.7931)/0.1738 → 灰度 0.114R+0.587G+0.299B（处理器对 RGB 数组按
// BGR 权重求灰度的"反接"，三源一致）→ pad 至 16 倍数（常量 1）。
package pipeline

import (
	"math"

	"github.com/3th1nk/owl/internal/ocr/imops"
)

// FormulaInputSize 为模型输入边长（inference.yml UniMERNetImgDecode）。
const FormulaInputSize = 384

// FormulaPreprocess 把公式裁剪图转为模型输入 [H,W] float32（已 pad 到 16 倍数，
// 行优先单通道）。
func FormulaPreprocess(im *imops.Image) []float32 {
	im = formulaCropMargin(im)
	if im.H == 0 || im.W == 0 {
		return nil
	}
	im = formulaResizeShort(im, FormulaInputSize)
	im = formulaThumbnail(im, FormulaInputSize)
	// 居中 pad 黑（0）：delta//2 在左上，其余在右下
	dw := FormulaInputSize - im.W
	dh := FormulaInputSize - im.H
	pl, pt := dw/2, dh/2
	// 居中 pad 为 RGB 黑（ImageOps.expand 缺省 fill=0），归一化域的黑不是 0
	gray := make([]float32, FormulaInputSize*FormulaInputSize)
	blackNorm := (float32(0)/255 - 0.7931) / 0.1738
	for i := range gray {
		gray[i] = blackNorm
	}
	for y := 0; y < im.H; y++ {
		for x := 0; x < im.W; x++ {
			r, g, b := im.At(x, y)
			// 归一化后按通道加权：灰度 = 0.114R + 0.587G + 0.299B
			vg := (float32(r)/255-0.7931)/0.1738*0.114 +
				(float32(g)/255-0.7931)/0.1738*0.587 +
				(float32(b)/255-0.7931)/0.1738*0.299
			gray[(y+pt)*FormulaInputSize+(x+pl)] = vg
		}
	}
	return formulaPad16(gray, FormulaInputSize, FormulaInputSize, 0, 0)
}

// formulaPad16 把 [h,w] 灰度图 pad 到 16 倍数（右/下补常量 1，UniMERNet 归一化
// 域的白色背景）。返回 [H16,W16]。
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

// formulaCropMargin 对齐 UniMERNetImgDecode.crop_margin：灰度（PIL L 变换）
// 按 min/max 归一化后 <200 为墨迹，取墨迹包围盒裁剪；无墨迹或全同色返回原图。
func formulaCropMargin(im *imops.Image) *imops.Image {
	minV, maxV := 255, 0
	gray := make([]uint8, im.W*im.H)
	for y := 0; y < im.H; y++ {
		for x := 0; x < im.W; x++ {
			r, g, b := im.At(x, y)
			// PIL convert("L")：L = (R*299 + G*587 + B*114) / 1000（截断）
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
			// 归一化后 <200 即墨迹（浮点比较与参照一致）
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

// formulaResizeShort 把短边缩放到 size（长边等比），PIL BILINEAR 语义。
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

// formulaThumbnail 对齐 PIL Image.thumbnail（缺省 resample=BILINEAR 由 processors
// 显式传入？否——processors 调 thumbnail 不传 resample，走缺省 BICUBIC！见
// formulaThumbnailImpl 注释）。
//
// 注意：MinerU processors.py 的 img_decode 调 img.thumbnail((384,384)) 未传
// resample，Pillow 缺省 BICUBIC + reducing_gap=2.0。此处按其真实行为对齐，
// 详见 thumbnailBicubic。
func formulaThumbnail(im *imops.Image, size int) *imops.Image {
	return thumbnailBicubic(im, size)
}

// thumbnailBicubic 复刻 PIL Image.thumbnail 缺省形态：BICUBIC 缩放 +
// reducing_gap=2.0 两步（整数倍 reduce 后再 bicubic resize）。
func thumbnailBicubic(im *imops.Image, size int) *imops.Image {
	im0W, im0H := im.W, im.H
	nw, nh := thumbnailSize(im, size)
	if nw == im.W && nh == im.H {
		return im
	}
	// reducing_gap=2.0：整数倍 reduce 后再缩（源码 factor = int(原/目标/2)，0 取 1）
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
		// PIL 把原 box 同除 factor 作为后续 resize 的 box：右/下边界 = 原宽/factor
		// （可为 .5），scale 用它而非 reduce 后的图尺寸——中心与窗口因此有差
		return pilResizeBicubicBox(im, float64(im0W)/float64(fx), float64(im0H)/float64(fy), nw, nh)
	}
	return pilResizeBicubic(im, nw, nh)
}

// thumbnailSize 复刻 PIL thumbnail 的 preserve_aspect_ratio：长边不超 size，
// 边长取 floor/ceil 中更接近目标的（round_aspect；两个分支的衡量公式等价于
// 接近 number 本身，平局取 floor）。
func thumbnailSize(im *imops.Image, size int) (int, int) {
	if im.W <= size && im.H <= size {
		return im.W, im.H
	}
	aspect := float64(im.W) / float64(im.H)
	if float64(size)/float64(size) >= aspect { // 竖图：height 取 size
		return roundAspect(float64(size) * aspect), size
	}
	return size, roundAspect(float64(size) / aspect)
}

// roundAspect 复刻 PIL round_aspect：floor(n)/ceil(n) 取更接近 n 者，至少 1。
func roundAspect(n float64) int {
	f, c := math.Floor(n), math.Ceil(n)
	r := f // 平局取 floor（PIL min 的先见者胜）
	if math.Abs(c-n) < math.Abs(f-n) {
		r = c
	}
	v := int(r)
	if v < 1 {
		v = 1
	}
	return v
}

// pilReduce 对齐 PIL Image.reduce（Reduce.c）：输出尺寸向上取整；整块区域
// (ss+块/2)×multiplier>>24 定点平均（multiplier 按 float 除后截断），奇数尺寸的
// 尾行/尾列/角由部分块平均补齐（ImagingReduceCorners）。
func pilReduce(im *imops.Image, fx, fy int) *imops.Image {
	nw := (im.W + fx - 1) / fx
	nh := (im.H + fy - 1) / fy
	out := &imops.Image{W: nw, H: nh, RGB: make([]uint8, nw*nh*3)}
	// PIL division_UINT32(scale, 8) = UINT32(2^32 / (2^8 × scale))（float 截断）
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
	// 尾列（整行高 × 余宽）
	if remW := im.W % fx; remW > 0 {
		m := mul(remW * fy)
		for y := 0; y < fullH; y++ {
			r, g, b := avg(fullW*fx, y*fy, remW, fy, m)
			out.Set(fullW, y, r, g, b)
		}
	}
	// 尾行（整块宽 × 余高）
	if remH := im.H % fy; remH > 0 {
		m := mul(fx * remH)
		for x := 0; x < fullW; x++ {
			r, g, b := avg(x*fx, fullH*fy, fx, remH, m)
			out.Set(x, fullH, r, g, b)
		}
	}
	// 右下角（余宽 × 余高）
	if remW := im.W % fx; remW > 0 {
		if remH := im.H % fy; remH > 0 {
			m := mul(remW * remH)
			r, g, b := avg(fullW*fx, fullH*fy, remW, remH, m)
			out.Set(fullW, fullH, r, g, b)
		}
	}
	return out
}

// pilResizeBilinear 为 PIL Image.resize(BILINEAR) 语义（三角形核，support 1）。
func pilResizeBilinear(im *imops.Image, dw, dh int) *imops.Image {
	return pilResize(im, dw, dh, triKernel, 1.0)
}

// pilResizeBicubic 为 PIL Image.resize(BICUBIC) 语义（Catmull-Rom a=−0.5，support 2）。
func pilResizeBicubic(im *imops.Image, dw, dh int) *imops.Image {
	return pilResize(im, dw, dh, cubicKernel, 2.0)
}

// pilResizeBicubicBox 为带 box 的 BICUBIC：scale 按 box 尺寸（浮点，PIL C 端
// float32），窗口 clamp 仍按图实际尺寸。
func pilResizeBicubicBox(im *imops.Image, inWF, inHF float64, dw, dh int) *imops.Image {
	return pilResizeBox(im, inWF, inHF, dw, dh, cubicKernel, 2.0)
}

// triKernel 为 PIL BILINEAR 的三角形核。
func triKernel(x float64) float64 {
	x = math.Abs(x)
	if x < 1 {
		return 1 - x
	}
	return 0
}

// cubicKernel 为 PIL BICUBIC 核（a=−0.5）。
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

// pilResize 为 PIL Image.resize 语义（源码 _imagingresample.c 逐段对齐）：
// 水平→竖直两趟（中间 uint8）；权重 float64 计算后定点化为 int32（×2^22 取整），
// 累加 int64 带 2^21 半点偏置，输出算术右移 22 位后 clamp（Pillow 8bpc 路径）。
func pilResize(im *imops.Image, dw, dh int, kernel func(float64) float64, baseSupport float64) *imops.Image {
	return pilResizeBox(im, float64(im.W), float64(im.H), dw, dh, kernel, baseSupport)
}

// pilResizeBox 为 pilResize 的 box 泛型版：scale 按浮点 box 尺寸（float32 化对齐
// PIL 的 C 端 float 参数），窗口 clamp 按图实际尺寸。
func pilResizeBox(im *imops.Image, inWF, inHF float64, dw, dh int, kernel func(float64) float64, baseSupport float64) *imops.Image {
	// PIL precompute_coeffs 的 in0/in1 是 C float
	inWF = float64(float32(inWF))
	inHF = float64(float32(inHF))
	wx := pilResizeWeightsBox(im.W, inWF, dw, kernel, baseSupport)
	wy := pilResizeWeightsBox(im.H, inHF, dh, kernel, baseSupport)
	// 水平趟：H×W → H×dw（uint8，PIL 中间缓冲即 uint8）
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
	// 竖直趟：H×dw → dh×dw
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

// pilWeight 为单个定点权重（K 为 ×2^22 定点值，Pos 为输入下标）。
type pilWeight struct {
	Pos int
	K   int32
}

// pilPrecisionBits 为 Pillow 8bpc 路径的定点精度（32−8−2）。
const pilPrecisionBits = 22

// pilFix8 对齐 Pillow clip8：定点和加 2^(P−1) 半点偏置后算术右移，0–255 截断。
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

// pilResizeWeights 计算一维的 PIL 重采样定点权重（源码 precompute_coeffs +
// normalize_coeffs_8bpc）：center=(i+0.5)×scale；窗口 [round(center−support),
// round(center+support)]（clamp）；权重 filter(d/filterscale) 归一化后按符号
// ±0.5 偏置定点化（round half away from zero）。
func pilResizeWeights(sx, dx int, kernel func(float64) float64, baseSupport float64) [][]pilWeight {
	return pilResizeWeightsBox(sx, float64(sx), dx, kernel, baseSupport)
}

// pilResizeWeightsBox：scale 用 box 浮点尺寸 inF，窗口 clamp 用图实际尺寸 sx。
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
		center := (float64(i)+0.5)*scale - 0.5 + 0.5 // = (i+0.5)×scale（kernel 参数含 +0.5）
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
			// PIL：ww==0 时权重保持全零（输出黑）。取最近点防御。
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
