package raster

import (
	"math"
	"sort"
)

// rgbColor 为 8 位 RGB 颜色（PDF 颜色空间归一化后）。
type rgbColor struct{ r, g, b uint8 }

var (
	black = rgbColor{0, 0, 0}
	white = rgbColor{255, 255, 255}
)

// fillRule 为路径填充规则。
type fillRule int

const (
	fillNonZero fillRule = iota
	fillEvenOdd
)

// canvas 为页面位图：不透明 RGBA（白底），alpha 恒为 255。
type canvas struct {
	w, h int
	pix  []uint8
}

func newCanvas(w, h int) *canvas {
	c := &canvas{w: w, h: h, pix: make([]uint8, w*h*4)}
	for i := 0; i < len(c.pix); i += 4 {
		c.pix[i], c.pix[i+1], c.pix[i+2], c.pix[i+3] = 255, 255, 255, 255
	}
	return c
}

// blend 将一个像素按 alpha（0..1）混合到画布。
func (c *canvas) blend(x, y int, col rgbColor, alpha float64) {
	if alpha <= 0 || x < 0 || y < 0 || x >= c.w || y >= c.h {
		return
	}
	if alpha > 1 {
		alpha = 1
	}
	i := (y*c.w + x) * 4
	if alpha >= 1 {
		c.pix[i], c.pix[i+1], c.pix[i+2] = col.r, col.g, col.b
		return
	}
	a := uint32(alpha*65535 + 0.5)
	inv := 65535 - a
	c.pix[i] = uint8((uint32(col.r)*a + uint32(c.pix[i])*inv + 32767) / 65535)
	c.pix[i+1] = uint8((uint32(col.g)*a + uint32(c.pix[i+1])*inv + 32767) / 65535)
	c.pix[i+2] = uint8((uint32(col.b)*a + uint32(c.pix[i+2])*inv + 32767) / 65535)
}

// clipMask 为设备空间裁剪蒙版：全页 uint8 覆盖率，255 为完全可见。
type clipMask struct {
	w, h int
	a    []uint8
}

func fullClip(w, h int) *clipMask {
	m := &clipMask{w: w, h: h, a: make([]uint8, w*h)}
	for i := range m.a {
		m.a[i] = 255
	}
	return m
}

// coverage 为某个路径栅格化后的覆盖率蒙版（仅包围盒范围）。
type coverage struct {
	x0, y0, w, h int
	a            []uint8
}

// crossing 为扫描线与边的交点。
type crossing struct {
	x   float64
	dir int8 // 边向下（y2>y1）为 +1，向上为 -1
}

const subSamples = 4 // 每像素行纵向子采样数

// rasterize 将设备空间路径按填充规则栅格化为覆盖率蒙版。
// 扫描线在纵向取 subSamples 个子采样、横向按区间重叠长度做解析
// 覆盖，抗锯齿质量对 OCR 足够。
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
	// 每条边按覆盖的子扫描线填交点。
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

// drawCoverage 将覆盖率蒙版按颜色与 alpha 混合到画布（考虑裁剪蒙版）。
func (c *canvas) drawCoverage(cov *coverage, col rgbColor, alpha float64, clip *clipMask) {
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
			c.blend(px, py, col, a)
		}
	}
}

// fillPath 按填充规则绘制路径。
func (c *canvas) fillPath(p path, rule fillRule, col rgbColor, alpha float64, clip *clipMask) {
	if len(p) == 0 || alpha <= 0 {
		return
	}
	// 对非闭合子路径，填充时隐式闭合（PDF 填充语义）。
	closedPath := closeForFill(p)
	cov := rasterize(closedPath, rule, c.w, c.h)
	c.drawCoverage(cov, col, alpha, clip)
}

func closeForFill(p path) path {
	out := make(path, len(p))
	for i, sp := range p {
		out[i] = sp
		out[i].closed = true
	}
	return out
}

// intersectClip 以路径更新裁剪蒙版（旧蒙版可空，表示全页可见）。
func intersectClip(old *clipMask, p path, rule fillRule, w, h int) *clipMask {
	closed := closeForFill(p)
	cov := rasterize(closed, rule, w, h)
	if old == nil {
		old = fullClip(w, h)
	}
	out := &clipMask{w: w, h: h, a: make([]uint8, w*h)}
	if cov == nil {
		return out
	}
	for y := 0; y < cov.h; y++ {
		row := cov.a[y*cov.w : (y+1)*cov.w]
		base := (cov.y0+y)*w + cov.x0
		for x := 0; x < cov.w; x++ {
			if row[x] == 0 {
				continue
			}
			out.a[base+x] = uint8(uint32(old.a[base+x]) * uint32(row[x]) / 255)
		}
	}
	return out
}
