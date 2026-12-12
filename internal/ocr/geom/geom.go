// Package geom 实现文本检测后处理所需的多边形几何:连通域轮廓提取、
// 最小面积外接矩形、周长/面积、圆角外扩、多边形栅格化均值与排序。
// 语义对齐 OpenCV(findContours RETR_LIST/CHAIN_APPROX_SIMPLE、minAreaRect、
// arcLength、contourArea)与 Clipper 的 JT_ROUND 偏移;对齐依据见各函数注释。
package geom

import (
	"math"
	"sort"
)

// Point 为整数坐标点(OpenCV 轮廓点为像素坐标)。
type Point struct{ X, Y int }

// Rect 为最小面积外接矩形(语义对应 cv2.RotatedRect)。
type Rect struct {
	Cx, Cy float64 // 中心
	W, H   float64 // 边长
	Theta  float64 // W 边的方向角(弧度)
}

// MinAreaRect 返回点集的最小面积外接矩形。顺序无关(仅依赖凸包),
// 对 OpenCV 的 contour 点集(边界像素)与其凸包一致。
func MinAreaRect(pts []Point) Rect {
	if len(pts) == 0 {
		return Rect{}
	}
	if len(pts) == 1 {
		return Rect{Cx: float64(pts[0].X), Cy: float64(pts[0].Y)}
	}
	hull := convexHull(pts)
	if len(hull) == 1 {
		return Rect{Cx: float64(hull[0].X), Cy: float64(hull[0].Y)}
	}
	if len(hull) == 2 {
		a, b := hull[0], hull[1]
		return Rect{
			Cx: float64(a.X+b.X) / 2, Cy: float64(a.Y+b.Y) / 2,
			W: math.Hypot(float64(b.X-a.X), float64(b.Y-a.Y)),
		}
	}
	best := Rect{W: math.Inf(1), H: math.Inf(1)}
	bestArea := math.Inf(1)
	for i := 0; i < len(hull); i++ {
		p, q := hull[i], hull[(i+1)%len(hull)]
		ex, ey := float64(q.X-p.X), float64(q.Y-p.Y)
		ln := math.Hypot(ex, ey)
		if ln == 0 {
			continue
		}
		ex, ey = ex/ln, ey/ln // 凸包边的单位向量
		minU, maxU, minV, maxV := math.Inf(1), math.Inf(-1), math.Inf(1), math.Inf(-1)
		for _, pt := range hull {
			u := float64(pt.X)*ex + float64(pt.Y)*ey
			v := -float64(pt.X)*ey + float64(pt.Y)*ex
			minU, maxU = math.Min(minU, u), math.Max(maxU, u)
			minV, maxV = math.Min(minV, v), math.Max(maxV, v)
		}
		area := (maxU - minU) * (maxV - minV)
		if area < bestArea {
			bestArea = area
			cu, cv := (minU+maxU)/2, (minV+maxV)/2
			best = Rect{
				Cx:    cu*ex - cv*ey,
				Cy:    cu*ey + cv*ex,
				W:     maxU - minU,
				H:     maxV - minV,
				Theta: math.Atan2(ey, ex),
			}
		}
	}
	return best
}

// BoxPoints 返回矩形的四角(语义对应 cv2.boxPoints 的四角集合;
// 顺序在消费方 get_mini_boxes 中按 x 重排,此处以边的方向顺序给出)。
func (r Rect) BoxPoints() [4][2]float64 {
	// 角 = 中心 ± e·(W/2) ± n·(H/2),e 为 W 边方向、n 为其法向(H 边方向)
	ex, ey := math.Cos(r.Theta), math.Sin(r.Theta)
	hx, hy := -ey, ex
	hw, hh := r.W/2, r.H/2
	cx, cy := r.Cx, r.Cy
	return [4][2]float64{
		{cx - ex*hw - hx*hh, cy - ey*hw - hy*hh},
		{cx + ex*hw - hx*hh, cy + ey*hw - hy*hh},
		{cx + ex*hw + hx*hh, cy + ey*hw + hy*hh},
		{cx - ex*hw + hx*hh, cy - ey*hw + hy*hh},
	}
}

// ConvexHull 返回点集凸包(Andrew 单调链,逆时针,无共线点)。
func convexHull(pts []Point) []Point {
	if len(pts) < 3 {
		out := append([]Point(nil), pts...)
		sort.Slice(out, func(i, j int) bool {
			if out[i].X != out[j].X {
				return out[i].X < out[j].X
			}
			return out[i].Y < out[j].Y
		})
		return out
	}
	p := append([]Point(nil), pts...)
	sort.Slice(p, func(i, j int) bool {
		if p[i].X != p[j].X {
			return p[i].X < p[j].X
		}
		return p[i].Y < p[j].Y
	})
	// 去重
	uniq := p[:1]
	for _, q := range p[1:] {
		if q != uniq[len(uniq)-1] {
			uniq = append(uniq, q)
		}
	}
	p = uniq
	if len(p) < 3 {
		return p
	}
	cross := func(o, a, b Point) int {
		return (a.X-o.X)*(b.Y-o.Y) - (a.Y-o.Y)*(b.X-o.X)
	}
	lo := make([]Point, 0, len(p))
	for _, q := range p {
		for len(lo) >= 2 && cross(lo[len(lo)-2], lo[len(lo)-1], q) <= 0 {
			lo = lo[:len(lo)-1]
		}
		lo = append(lo, q)
	}
	up := make([]Point, 0, len(p))
	for i := len(p) - 1; i >= 0; i-- {
		q := p[i]
		for len(up) >= 2 && cross(up[len(up)-2], up[len(up)-1], q) <= 0 {
			up = up[:len(up)-1]
		}
		up = append(up, q)
	}
	lo = lo[:len(lo)-1]
	up = up[:len(up)-1]
	return append(lo, up...)
}

// PolyArea 计算多边形面积(shoelace,绝对值;语义对应 cv2.contourArea)。
func PolyArea(pts [][2]float64) float64 {
	var a float64
	for i := range pts {
		j := (i + 1) % len(pts)
		a += pts[i][0]*pts[j][1] - pts[j][0]*pts[i][1]
	}
	return math.Abs(a) / 2
}

// PolyPerimeter 计算闭合多边形周长(语义对应 cv2.arcLength(closed=true))。
func PolyPerimeter(pts [][2]float64) float64 {
	var l float64
	for i := range pts {
		j := (i + 1) % len(pts)
		l += math.Hypot(pts[j][0]-pts[i][0], pts[j][1]-pts[i][1])
	}
	return l
}

// OffsetRound 对凸多边形做 JT_ROUND 外扩(语义对应 pyclipper
// PyclipperOffset + AddPath(JT_ROUND, ET_CLOSEDPOLYGON) + Execute(delta))。
// 输入与输出均为整数坐标(pyclipper 内部按整数坐标工作);凸角加圆弧近似,
// 凹角直接交点。圆弧步数按 Clipper 的 ArcTolerance 公式(缺省容差 0.25)。
func OffsetRound(poly [][2]float64, delta float64) [][2]float64 {
	n := len(poly)
	if n < 3 || delta <= 0 {
		return nil
	}
	// 保证外环方向为逆时针(Clipper 对正方向环外扩)
	area := PolyArea(poly)
	if signedArea(poly) < 0 {
		reverse(poly)
		_ = area
	}
	// 每条边的外法线与偏移边
	edges := make([][4]float64, n) // 偏移后的边 (x1,y1,x2,y2)
	norms := make([][2]float64, n)
	for i := 0; i < n; i++ {
		j := (i + 1) % n
		ex, ey := poly[j][0]-poly[i][0], poly[j][1]-poly[i][1]
		ln := math.Hypot(ex, ey)
		if ln == 0 {
			return nil
		}
		nx, ny := ey/ln, -ex/ln // 逆时针环的外法线(右侧)
		if signedArea(poly) < 0 {
			nx, ny = -nx, -ny
		}
		norms[i] = [2]float64{nx * delta, ny * delta}
		edges[i] = [4]float64{
			poly[i][0] + norms[i][0], poly[i][1] + norms[i][1],
			poly[j][0] + norms[i][0], poly[j][1] + norms[i][1],
		}
	}
	out := make([][2]float64, 0, n*4)
	for i := 0; i < n; i++ {
		j := (i + 1) % n
		ax2, ay2 := edges[i][2], edges[i][3]
		// 顶点 poly[j] 处的偏移连接:凸角加圆弧(边 i 法线 → 边 j 法线),
		// 圆心为原顶点、半径 delta
		vx1, vy1 := norms[i][0], norms[i][1]
		vx2, vy2 := norms[j][0], norms[j][1]
		cross := vx1*vy2 - vy1*vx2
		dot := vx1*vx2 + vy1*vy2
		ang := math.Atan2(cross, dot)
		if ang < 0 {
			ang += 2 * math.Pi
		}
		if ang < 1e-9 {
			// 平行(直边):取交点(即偏移边端点)
			out = append(out, [2]float64{ax2, ay2})
			continue
		}
		steps := arcSteps(delta, ang)
		a0 := math.Atan2(vy1, vx1)
		for s := 0; s <= steps; s++ {
			t := a0 + ang*float64(s)/float64(steps)
			out = append(out, [2]float64{
				math.Round(poly[j][0] + delta*math.Cos(t)),
				math.Round(poly[j][1] + delta*math.Sin(t)),
			})
		}
	}
	return out
}

// arcSteps 按 Clipper 的圆弧步数公式:steps = ceil(pi / acos(1 - tol/|delta|)),
// tol 取 pyclipper/Clipper 缺省 ArcTolerance 0.25。
func arcSteps(delta, ang float64) int {
	const tol = 0.25
	d := math.Abs(delta)
	if d <= tol {
		return 1
	}
	r := 1 - tol/d
	if r <= -1 {
		return 1
	}
	steps := int(math.Ceil(math.Pi / math.Acos(r) * (ang / (2 * math.Pi))))
	if steps < 2 {
		steps = 2
	}
	return steps
}

func signedArea(pts [][2]float64) float64 {
	var a float64
	for i := range pts {
		j := (i + 1) % len(pts)
		a += pts[i][0]*pts[j][1] - pts[j][0]*pts[i][1]
	}
	return a / 2
}

func reverse(pts [][2]float64) {
	for i, j := 0, len(pts)-1; i < j; i, j = i+1, j-1 {
		pts[i], pts[j] = pts[j], pts[i]
	}
}

// Contours 提取二值图(非零为前景)的全部轮廓点集,语义对齐
// cv2.findContours(RETR_LIST):前景外边界与内孔边界(均为前景像素),
// 外边界按 8 连通、孔按 4 连通背景。顺序无关(消费方仅做 minAreaRect)。
func Contours(bitmap []uint8, w, h int) [][]Point {
	fg := func(x, y int) bool {
		return x >= 0 && x < w && y >= 0 && y < h && bitmap[y*w+x] != 0
	}
	// 前景 8 连通域标记
	label := make([]int, w*h)
	labels := 0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if bitmap[y*w+x] == 0 || label[y*w+x] != 0 {
				continue
			}
			labels++
			stack := []Point{{x, y}}
			label[y*w+x] = labels
			for len(stack) > 0 {
				p := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				for dy := -1; dy <= 1; dy++ {
					for dx := -1; dx <= 1; dx++ {
						nx, ny := p.X+dx, p.Y+dy
						if fg(nx, ny) && label[ny*w+nx] == 0 {
							label[ny*w+nx] = labels
							stack = append(stack, Point{nx, ny})
						}
					}
				}
			}
		}
	}
	// 背景从图像边界 flood fill(4 连通);未达背景即孔
	fill := make([]bool, w*h)
	stack := make([]Point, 0, w*h/4)
	push := func(x, y int) {
		if x >= 0 && x < w && y >= 0 && y < h && !fill[y*w+x] && bitmap[y*w+x] == 0 {
			fill[y*w+x] = true
			stack = append(stack, Point{x, y})
		}
	}
	for x := 0; x < w; x++ {
		push(x, 0)
		push(x, h-1)
	}
	for y := 0; y < h; y++ {
		push(0, y)
		push(w-1, y)
	}
	for len(stack) > 0 {
		p := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		push(p.X+1, p.Y)
		push(p.X-1, p.Y)
		push(p.X, p.Y+1)
		push(p.X, p.Y-1)
	}

	var out [][]Point
	// 每个前景连通域一条外边界(域内与非本域像素 4 邻接的像素)
	byLabel := map[int][]Point{}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if bitmap[y*w+x] == 0 {
				continue
			}
			edge := false
			for _, d := range [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
				nx, ny := x+d[0], y+d[1]
				if !fg(nx, ny) || label[ny*w+nx] != label[y*w+x] {
					edge = true
					break
				}
			}
			if edge {
				byLabel[label[y*w+x]] = append(byLabel[label[y*w+x]], Point{x, y})
			}
		}
	}
	for _, pts := range byLabel {
		out = append(out, pts)
	}
	// 孔:未从边界到达的背景像素按 4 连通分组,每孔一条边界(邻接前景像素)
	holeLabel := make([]int, w*h)
	holes := 0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if bitmap[y*w+x] != 0 || fill[y*w+x] || holeLabel[y*w+x] != 0 {
				continue
			}
			holes++
			stack := []Point{{x, y}}
			holeLabel[y*w+x] = holes
			for len(stack) > 0 {
				p := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				for _, d := range [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
					nx, ny := p.X+d[0], p.Y+d[1]
					if nx < 0 || nx >= w || ny < 0 || ny >= h {
						continue
					}
					if bitmap[ny*w+nx] == 0 && !fill[ny*w+nx] && holeLabel[ny*w+nx] == 0 {
						holeLabel[ny*w+nx] = holes
						stack = append(stack, Point{nx, ny})
					}
				}
			}
		}
	}
	holeEdge := map[int][]Point{}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if bitmap[y*w+x] != 0 || fill[y*w+x] {
				continue
			}
			hl := holeLabel[y*w+x]
			if hl == 0 {
				continue
			}
			for _, d := range [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
				nx, ny := x+d[0], y+d[1]
				if fg(nx, ny) {
					holeEdge[hl] = append(holeEdge[hl], Point{nx, ny})
				}
			}
		}
	}
	for _, pts := range holeEdge {
		out = append(out, pts)
	}
	return out
}

// ScoreInsideBox 计算 bitmap 在多边形内(含边界)的像素均值
// (语义对应 box_score_fast 的 fillPoly + cv2.mean)。
func ScoreInsideBox(bitmap []float32, w, h int, poly [][2]float64) float64 {
	xmin := math.Floor(minX(poly))
	if xmin < 0 {
		xmin = 0
	}
	xmax := math.Ceil(maxX(poly))
	if xmax > float64(w-1) {
		xmax = float64(w - 1)
	}
	ymin := math.Floor(minY(poly))
	if ymin < 0 {
		ymin = 0
	}
	ymax := math.Ceil(maxY(poly))
	if ymax > float64(h-1) {
		ymax = float64(h - 1)
	}
	var sum float64
	var cnt int
	for y := int(ymin); y <= int(ymax); y++ {
		for x := int(xmin); x <= int(xmax); x++ {
			if pointInPoly(float64(x), float64(y), poly) {
				sum += float64(bitmap[y*w+x])
				cnt++
			}
		}
	}
	if cnt == 0 {
		return 0
	}
	return sum / float64(cnt)
}

func pointInPoly(px, py float64, poly [][2]float64) bool {
	// 边界(点在线段上)视为内部
	n := len(poly)
	for i := 0; i < n; i++ {
		a, b := poly[i], poly[(i+1)%n]
		if onSegment(px, py, a[0], a[1], b[0], b[1]) {
			return true
		}
	}
	inside := false
	for i := 0; i < n; i++ {
		a, b := poly[i], poly[(i+1)%n]
		if (a[1] > py) != (b[1] > py) {
			xi := a[0] + (py-a[1])*(b[0]-a[0])/(b[1]-a[1])
			if px < xi {
				inside = !inside
			}
		}
	}
	return inside
}

func onSegment(px, py, ax, ay, bx, by float64) bool {
	cross := (px-ax)*(by-ay) - (py-ay)*(bx-ax)
	if math.Abs(cross) > 1e-9 {
		return false
	}
	return px >= math.Min(ax, bx)-1e-9 && px <= math.Max(ax, bx)+1e-9 &&
		py >= math.Min(ay, by)-1e-9 && py <= math.Max(ay, by)+1e-9
}

func minX(p [][2]float64) float64 {
	m := math.Inf(1)
	for _, q := range p {
		m = math.Min(m, q[0])
	}
	return m
}

func maxX(p [][2]float64) float64 {
	m := math.Inf(-1)
	for _, q := range p {
		m = math.Max(m, q[0])
	}
	return m
}

func minY(p [][2]float64) float64 {
	m := math.Inf(1)
	for _, q := range p {
		m = math.Min(m, q[1])
	}
	return m
}

func maxY(p [][2]float64) float64 {
	m := math.Inf(-1)
	for _, q := range p {
		m = math.Max(m, q[1])
	}
	return m
}

// MiniBoxes 对应 paddlex 的 get_mini_boxes:minAreaRect → boxPoints →
// 按 x 排序 → 4 点规范化;返回点与短边。
func MiniBoxes(pts []Point) ([4][2]float64, float64) {
	r := MinAreaRect(pts)
	corners := r.BoxPoints()
	sorted := make([][2]float64, 4)
	copy(sorted, corners[:])
	sort.Slice(sorted, func(i, j int) bool { return sorted[i][0] < sorted[j][0] })
	i1, i4 := 0, 1
	if sorted[1][1] > sorted[0][1] {
		i1, i4 = 0, 1
	} else {
		i1, i4 = 1, 0
	}
	i2, i3 := 2, 3
	if sorted[3][1] > sorted[2][1] {
		i2, i3 = 2, 3
	} else {
		i2, i3 = 3, 2
	}
	box := [4][2]float64{sorted[i1], sorted[i2], sorted[i3], sorted[i4]}
	sside := math.Min(r.W, r.H)
	return box, sside
}

// SortQuad 对应 SortQuadBoxes:按左上角 (y,x) 排序,近行(<10px)冒泡按 x。
func SortQuad(polys [][4][2]float64) {
	sort.SliceStable(polys, func(i, j int) bool {
		if polys[i][0][1] != polys[j][0][1] {
			return polys[i][0][1] < polys[j][0][1]
		}
		return polys[i][0][0] < polys[j][0][0]
	})
	for i := 0; i < len(polys)-1; i++ {
		for j := i; j >= 0; j-- {
			if math.Abs(polys[j+1][0][1]-polys[j][0][1]) < 10 && polys[j+1][0][0] < polys[j][0][0] {
				polys[j], polys[j+1] = polys[j+1], polys[j]
			} else {
				break
			}
		}
	}
}
