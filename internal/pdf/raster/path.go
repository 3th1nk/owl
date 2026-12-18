package raster

import "math"

// point is a device pixel coordinate (origin top-left, y down).
type point struct{ x, y float64 }

// subpath is one subpath; pts is flattened to a polyline in device pixel coordinates.
type subpath struct {
	pts    []point
	closed bool
}

// path is a device-space path (collection of polygons/polylines).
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

// curveTo appends a cubic Bezier curve, flattened to a polyline by adaptive
// subdivision based on flatness.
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

// quadTo appends a quadratic Bezier curve (used for TrueType glyph outlines).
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
	// Quadratic to cubic: control points C1=P0+2/3(Q-P0), C2=P2+2/3(Q-P2).
	c1x, c1y := x0+2.0*(x1-x0)/3.0, y0+2.0*(y1-y0)/3.0
	c2x, c2y := x2+2.0*(x1-x2)/3.0, y2+2.0*(y1-y2)/3.0
	pts = flattenCubic(pts, x0, y0, c1x, c1y, c2x, c2y, x2, y2, 0)
	(*p)[last].pts = pts
}

// rect appends an axis-aligned rectangle subpath (device coordinates).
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
	flatTolerance = 0.25 // max curve flattening deviation (device pixels)
	flatMaxDepth  = 12
)

// flattenCubic recursively subdivides a cubic Bezier by flatness and appends it to pts.
func flattenCubic(pts []point, x0, y0, x1, y1, x2, y2, x3, y3 float64, depth int) []point {
	if depth >= flatMaxDepth || cubicFlat(x0, y0, x1, y1, x2, y2, x3, y3) {
		return append(pts, point{x3, y3})
	}
	// de Casteljau midpoint split
	x01, y01 := (x0+x1)/2, (y0+y1)/2
	x12, y12 := (x1+x2)/2, (y1+y2)/2
	x23, y23 := (x2+x3)/2, (y2+y3)/2
	x012, y012 := (x01+x12)/2, (y01+y12)/2
	x123, y123 := (x12+x23)/2, (y12+y23)/2
	pts = flattenCubic(pts, x0, y0, x01, y01, x012, y012, (x012+x123)/2, (y012+y123)/2, depth+1)
	pts = flattenCubic(pts, (x012+x123)/2, (y012+y123)/2, x123, y123, x23, y23, x3, y3, depth+1)
	return pts
}

// cubicFlat reports whether the max deviation of a cubic Bezier from its chord is within tolerance.
func cubicFlat(x0, y0, x1, y1, x2, y2, x3, y3 float64) bool {
	dx, dy := x3-x0, y3-y0
	l := math.Hypot(dx, dy)
	if l < 1e-9 {
		// Degenerate segment: check control-point distances from the start
		d1 := math.Hypot(x1-x0, y1-y0)
		d2 := math.Hypot(x2-x0, y2-y0)
		return d1 <= flatTolerance && d2 <= flatTolerance
	}
	d1 := math.Abs((x1-x0)*dy-(y1-y0)*dx) / l
	d2 := math.Abs((x2-x0)*dy-(y2-y0)*dx) / l
	return d1 <= flatTolerance && d2 <= flatTolerance
}

// bounds returns the device-space bounding box of the path (pixel coordinates, unrounded).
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
