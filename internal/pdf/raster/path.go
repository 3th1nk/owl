package raster

import "math"

// point 为设备像素坐标（原点左上，y 向下）。
type point struct{ x, y float64 }

// subpath 为一条子路径；pts 已展平为折线（设备像素坐标）。
type subpath struct {
	pts    []point
	closed bool
}

// path 为设备空间的路径（多边形/折线集合）。
type path []subpath

func (p *path) moveTo(x, y float64) {
	*p = append(*p, subpath{pts: []point{{x, y}}})
}

func (p *path) lineTo(x, y float64) {
	if len(*p) == 0 {
		p.moveTo(x, y)
		return
	}
	last := len(*p) - 1
	(*p)[last].pts = append((*p)[last].pts, point{x, y})
}

func (p *path) close() {
	if len(*p) == 0 {
		return
	}
	last := len(*p) - 1
	(*p)[last].closed = true
}

// curveTo 追加三次贝塞尔曲线，按平坦度自适应细分后展平为折线。
func (p *path) curveTo(x1, y1, x2, y2, x3, y3 float64) {
	if len(*p) == 0 {
		p.moveTo(x1, y1)
	}
	last := len(*p) - 1
	pts := (*p)[last].pts
	if len(pts) == 0 {
		pts = append(pts, point{x1, y1})
	}
	x0, y0 := pts[len(pts)-1].x, pts[len(pts)-1].y
	pts = flattenCubic(pts, x0, y0, x1, y1, x2, y2, x3, y3, 0)
	(*p)[last].pts = pts
}

// quadTo 追加二次贝塞尔曲线（用于 TrueType 字形轮廓）。
func (p *path) quadTo(x1, y1, x2, y2 float64) {
	if len(*p) == 0 {
		p.moveTo(x1, y1)
	}
	last := len(*p) - 1
	pts := (*p)[last].pts
	if len(pts) == 0 {
		pts = append(pts, point{x1, y1})
	}
	x0, y0 := pts[len(pts)-1].x, pts[len(pts)-1].y
	// 二次转三次：控制点 C1=P0+2/3(Q-P0)、C2=P2+2/3(Q-P2)。
	c1x, c1y := x0+2.0*(x1-x0)/3.0, y0+2.0*(y1-y0)/3.0
	c2x, c2y := x2+2.0*(x1-x2)/3.0, y2+2.0*(y1-y2)/3.0
	pts = flattenCubic(pts, x0, y0, c1x, c1y, c2x, c2y, x2, y2, 0)
	(*p)[last].pts = pts
}

// rect 追加轴对齐矩形子路径（设备坐标）。
func (p *path) rect(x0, y0, x1, y1 float64) {
	if x1 < x0 {
		x0, x1 = x1, x0
	}
	if y1 < y0 {
		y0, y1 = y1, y0
	}
	*p = append(*p, subpath{pts: []point{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}}, closed: true})
}

const (
	flatTolerance = 0.25 // 曲线展平最大偏差（设备像素）
	flatMaxDepth  = 12
)

// flattenCubic 把三次贝塞尔曲线按平坦度递归细分并追加到 pts。
func flattenCubic(pts []point, x0, y0, x1, y1, x2, y2, x3, y3 float64, depth int) []point {
	if depth >= flatMaxDepth || cubicFlat(x0, y0, x1, y1, x2, y2, x3, y3) {
		return append(pts, point{x3, y3})
	}
	// de Casteljau 中点分割
	x01, y01 := (x0+x1)/2, (y0+y1)/2
	x12, y12 := (x1+x2)/2, (y1+y2)/2
	x23, y23 := (x2+x3)/2, (y2+y3)/2
	x012, y012 := (x01+x12)/2, (y01+y12)/2
	x123, y123 := (x12+x23)/2, (y12+y23)/2
	pts = flattenCubic(pts, x0, y0, x01, y01, x012, y012, (x012+x123)/2, (y012+y123)/2, depth+1)
	pts = flattenCubic(pts, (x012+x123)/2, (y012+y123)/2, x123, y123, x23, y23, x3, y3, depth+1)
	return pts
}

// cubicFlat 判断三次贝塞尔相对弦的最大偏差是否在容差内。
func cubicFlat(x0, y0, x1, y1, x2, y2, x3, y3 float64) bool {
	dx, dy := x3-x0, y3-y0
	l := math.Hypot(dx, dy)
	if l < 1e-9 {
		// 退化簇：看控制点与起点距离
		d1 := math.Hypot(x1-x0, y1-y0)
		d2 := math.Hypot(x2-x0, y2-y0)
		return d1 <= flatTolerance && d2 <= flatTolerance
	}
	d1 := math.Abs((x1-x0)*dy-(y1-y0)*dx) / l
	d2 := math.Abs((x2-x0)*dy-(y2-y0)*dx) / l
	return d1 <= flatTolerance && d2 <= flatTolerance
}

// bounds 返回路径的设备空间包围盒（像素坐标，未取整）。
func (p path) bounds() (minX, minY, maxX, maxY float64, ok bool) {
	minX, minY = math.Inf(1), math.Inf(1)
	maxX, maxY = math.Inf(-1), math.Inf(-1)
	for _, sp := range p {
		for _, pt := range sp.pts {
			if math.IsNaN(pt.x) || math.IsNaN(pt.y) || math.IsInf(pt.x, 0) || math.IsInf(pt.y, 0) {
				continue
			}
			if pt.x < minX {
				minX = pt.x
			}
			if pt.y < minY {
				minY = pt.y
			}
			if pt.x > maxX {
				maxX = pt.x
			}
			if pt.y > maxY {
				maxY = pt.y
			}
		}
	}
	return minX, minY, maxX, maxY, maxX > minX || maxY > minY
}
