package raster

import "math"

const strokeEps = 1e-6

// strokeOutline expands a device-space stroked path into fillable polygons
// (nonzero winding). width is the device-pixel line width; capMode/joinMode are
// PDF constants (cap: 0 butt, 1 round, 2 square; join: 0 miter, 1 round, 2 bevel);
// miterLimit is the miter limit; dash and phase are already in device pixels.
//
// Conservative approximation: an independent quad per segment plus vertex join
// triangles (miter/bevel/round), merged into one path and filled once with
// nonzero winding to avoid per-segment overdraw.
func strokeOutline(p path, width, miterLimit float64, capMode, joinMode int, dash []float64, phase float64) path {
	if width <= 0 {
		width = 1
	}
	halfw := width / 2
	if miterLimit <= 0 {
		miterLimit = 10
	}
	var out path
	addPoly := func(pts ...point) {
		if len(pts) < 3 {
			return
		}
		area2 := 0.0
		for i := range pts {
			j := (i + 1) % len(pts)
			area2 += pts[i].x*pts[j].y - pts[j].x*pts[i].y
		}
		if math.Abs(area2) < 1e-12 {
			return
		}
		if area2 < 0 {
			for i, j := 0, len(pts)-1; i < j; i, j = i+1, j-1 {
				pts[i], pts[j] = pts[j], pts[i]
			}
		}
		out = append(out, subpath{pts: pts, closed: true})
	}
	addCircle := func(cx, cy, r float64) {
		const n = 24
		pts := make([]point, 0, n)
		for i := 0; i < n; i++ {
			a := 2 * math.Pi * float64(i) / n
			pts = append(pts, point{cx + r*math.Cos(a), cy + r*math.Sin(a)})
		}
		addPoly(pts...)
	}
	// join connects incoming direction u and outgoing direction v (unit vectors) at vertex V.
	join := func(prev, v, next point) {
		ux, uy := v.x-prev.x, v.y-prev.y
		ul := math.Hypot(ux, uy)
		vx, vy := next.x-v.x, next.y-v.y
		vl := math.Hypot(vx, vy)
		if ul < strokeEps || vl < strokeEps {
			return
		}
		ux, uy = ux/ul, uy/ul
		vx, vy = vx/vl, vy/vl
		if joinMode == 1 {
			addCircle(v.x, v.y, halfw)
			return
		}
		cross := ux*vy - uy*vx
		for _, s := range []float64{1, -1} {
			ax, ay := v.x+s*(-uy)*halfw, v.y+s*(ux)*halfw
			bx, by := v.x+s*(-vy)*halfw, v.y+s*(vx)*halfw
			if joinMode == 0 && math.Abs(cross) > 1e-6 {
				// Intersection of offset lines A + t*u = B + q*v (miter)
				bax, bay := bx-ax, by-ay
				t := (bax*vy - bay*vx) / cross
				mx, my := ax+t*ux, ay+t*uy
				if math.Hypot(mx-v.x, my-v.y) <= miterLimit*halfw {
					addPoly(v, point{ax, ay}, point{mx, my}, point{bx, by})
					continue
				}
			}
			addPoly(v, point{ax, ay}, point{bx, by})
		}
	}
	seg := func(a, b point) {
		dx, dy := b.x-a.x, b.y-a.y
		l := math.Hypot(dx, dy)
		if l < strokeEps {
			return
		}
		nx, ny := -dy/l*halfw, dx/l*halfw
		addPoly(point{a.x + nx, a.y + ny}, point{b.x + nx, b.y + ny}, point{b.x - nx, b.y - ny}, point{a.x - nx, a.y - ny})
	}
	capAt := func(p, dir point) {
		dx, dy := dir.x-p.x, dir.y-p.y
		l := math.Hypot(dx, dy)
		if l < strokeEps {
			return
		}
		dx, dy = dx/l, dy/l
		switch capMode {
		case 1:
			addCircle(p.x, p.y, halfw)
		case 2:
			nx, ny := -dy*halfw, dx*halfw
			q := point{p.x - dx*halfw, p.y - dy*halfw}
			addPoly(point{p.x + nx, p.y + ny}, point{q.x + nx, q.y + ny}, point{q.x - nx, q.y - ny}, point{p.x - nx, p.y - ny})
		}
	}
	strokeOpen := func(pts []point) {
		// Remove consecutive duplicate points
		clean := pts[:0]
		for _, pt := range pts {
			if len(clean) == 0 || math.Hypot(pt.x-clean[len(clean)-1].x, pt.y-clean[len(clean)-1].y) > 1e-9 {
				clean = append(clean, pt)
			}
		}
		if len(clean) < 2 {
			if len(clean) == 1 && capMode == 1 {
				addCircle(clean[0].x, clean[0].y, halfw)
			}
			return
		}
		for i := 0; i+1 < len(clean); i++ {
			seg(clean[i], clean[i+1])
		}
		for i := 1; i+1 < len(clean); i++ {
			join(clean[i-1], clean[i], clean[i+1])
		}
		capAt(clean[0], clean[1])
		capAt(clean[len(clean)-1], clean[len(clean)-2])
	}
	strokeClosed := func(pts []point) {
		if len(pts) < 2 {
			return
		}
		n := len(pts)
		for i := 0; i < n; i++ {
			a, b := pts[i], pts[(i+1)%n]
			seg(a, b)
			join(pts[(i-1+n)%n], a, b)
		}
	}
	dashPattern := normalizeDash(dash)
	for _, sp := range p {
		pts := append([]point(nil), sp.pts...)
		if sp.closed && len(pts) > 1 {
			// Closed subpaths repeat the start point at the end for dashing; without dashes take the closed branch.
			if math.Hypot(pts[0].x-pts[len(pts)-1].x, pts[0].y-pts[len(pts)-1].y) > 1e-9 {
				if len(dashPattern) == 0 {
					strokeClosed(pts)
					continue
				}
				pts = append(pts, pts[0])
			}
		}
		if len(dashPattern) == 0 {
			if sp.closed {
				strokeClosed(pts)
			} else {
				strokeOpen(pts)
			}
			continue
		}
		if len(pts) < 2 {
			continue
		}
		for _, piece := range dashPolyline(pts, dashPattern, phase) {
			strokeOpen(piece)
		}
	}
	return out
}

func normalizeDash(dash []float64) []float64 {
	if len(dash) == 0 {
		return nil
	}
	out := make([]float64, 0, len(dash))
	sum := 0.0
	for _, d := range dash {
		if d < 0 || math.IsNaN(d) || math.IsInf(d, 0) {
			d = 0
		}
		out = append(out, d)
		sum += d
	}
	if sum <= 0 {
		return nil
	}
	if len(out)%2 == 1 {
		out = append(out, out...)
	}
	return out
}

// dashPolyline splits a polyline into open polylines by the dash pattern
// (phase already converted to device pixels).
func dashPolyline(pts []point, pattern []float64, phase float64) [][]point {
	period := 0.0
	for _, d := range pattern {
		period += d
	}
	if period <= 0 {
		return [][]point{pts}
	}
	phase = math.Mod(math.Mod(phase, period)+period, period)
	idx := 0
	remaining := pattern[0]
	drawing := true
	for phase > 0 {
		if phase < remaining {
			remaining -= phase
			break
		}
		phase -= remaining
		idx = (idx + 1) % len(pattern)
		remaining = pattern[idx]
		drawing = idx%2 == 0
	}
	var out [][]point
	var cur []point
	for i := 0; i+1 < len(pts); i++ {
		a, b := pts[i], pts[i+1]
		segLen := math.Hypot(b.x-a.x, b.y-a.y)
		if segLen < 1e-12 {
			continue
		}
		pos := 0.0
		for pos < segLen-1e-12 {
			step := remaining
			if step > segLen-pos {
				step = segLen - pos
			}
			if step <= 1e-12 && remaining <= 1e-12 {
				idx = (idx + 1) % len(pattern)
				remaining = pattern[idx]
				drawing = idx%2 == 0
				continue
			}
			t0, t1 := pos/segLen, (pos+step)/segLen
			if drawing {
				if len(cur) == 0 {
					cur = append(cur, point{a.x + (b.x-a.x)*t0, a.y + (b.y-a.y)*t0})
				}
				cur = append(cur, point{a.x + (b.x-a.x)*t1, a.y + (b.y-a.y)*t1})
			}
			pos += step
			remaining -= step
			if remaining <= 1e-12 {
				if drawing && len(cur) > 0 {
					out = append(out, cur)
					cur = nil
				}
				idx = (idx + 1) % len(pattern)
				remaining = pattern[idx]
				drawing = idx%2 == 0
			}
		}
	}
	if drawing && len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// strokePath draws a path with the stroke color.
func (c *canvas) strokePath(p path, width, miterLimit float64, capMode, joinMode int, dash []float64, phase float64, col rgbColor, alpha float64, clip *clipMask, mode blendMode) {
	if len(p) == 0 || alpha <= 0 {
		return
	}
	outline := strokeOutline(p, width, miterLimit, capMode, joinMode, dash, phase)
	if len(outline) == 0 {
		return
	}
	cov := rasterize(outline, fillNonZero, c.w, c.h)
	c.drawCoverage(cov, col, alpha, clip, mode)
}
