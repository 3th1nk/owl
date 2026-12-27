package raster

import (
	"math"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/pdf/font"
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// drawDefaultAnnotation synthesizes default appearances per PDF spec/reader
// conventions for common annotations without /AP appearance streams (the four
// Markup types, Square/Circle/Line/Ink/Polygon/PolyLine, and basic FreeText
// layout). Used only for OCR-level page fidelity.
func (r *renderer) drawDefaultAnnotation(ann *syntax.Dict) {
	subtype := nameOf(r.resolve(ann.Get("Subtype")))
	switch subtype {
	case "Highlight", "Underline", "StrikeOut", "Squiggly":
		r.drawMarkupAnnotation(ann, subtype)
		return
	case "Square", "Circle", "Line", "Ink", "Polygon", "PolyLine":
		r.drawGeometryAnnotation(ann, subtype)
		return
	case "FreeText":
		r.drawFreeTextAnnotation(ann)
		return
	case "Widget":
		r.drawWidgetDefault(ann)
		return
	case "Text", "FileAttachment", "Stamp", "Caret", "Redact":
		// Icon-like annotations without appearance streams have no inferable drawing: skip
		return
	}
	r.warn("annotation without appearance stream not supported (" + subtype + ")")
}

// annotResetState resets rendering state to the default paint state in page
// user space and returns a restore function.
func (r *renderer) annotResetState() func() {
	saved := r.gs.clone()
	r.gs = gstate{
		ctm:         r.userToDev,
		fill:        black,
		stroke:      black,
		fillCS:      colorSpace{kind: csGray, comps: 1},
		strokeCS:    colorSpace{kind: csGray, comps: 1},
		fillAlpha:   1,
		strokeAlpha: 1,
		lineWidth:   1,
		miterLimit:  10,
		hScale:      1,
	}
	return func() { r.gs = saved }
}

func (r *renderer) annotColor(v syntax.Object) (rgbColor, bool) {
	arr := r.floatArray(v)
	switch len(arr) {
	case 1:
		g := uint8(clamp01(arr[0])*255 + 0.5)
		return rgbColor{g, g, g}, true
	case 3:
		return rgbColor{
			uint8(clamp01(arr[0])*255 + 0.5),
			uint8(clamp01(arr[1])*255 + 0.5),
			uint8(clamp01(arr[2])*255 + 0.5),
		}, true
	case 4:
		rr, gg, bb := cmykToRGB(
			uint8(clamp01(arr[0])*255),
			uint8(clamp01(arr[1])*255),
			uint8(clamp01(arr[2])*255),
			uint8(clamp01(arr[3])*255),
		)
		return rgbColor{rr, gg, bb}, true
	}
	return black, false
}

func (r *renderer) annotAlpha(ann *syntax.Dict) float64 {
	if v, ok := numOf(r.resolve(ann.Get("CA"))); ok {
		return clamp01(v)
	}
	return 1
}

func (r *renderer) annotRect(ann *syntax.Dict) (x0, y0, x1, y1 float64, ok bool) {
	rect := r.floatArray(ann.Get("Rect"))
	if len(rect) < 4 {
		return 0, 0, 0, 0, false
	}
	x0, y0, x1, y1 = rect[0], rect[1], rect[2], rect[3]
	if x1 < x0 {
		x0, x1 = x1, x0
	}
	if y1 < y0 {
		y0, y1 = y1, y0
	}
	if x1 <= x0 || y1 <= y0 {
		return 0, 0, 0, 0, false
	}
	return x0, y0, x1, y1, true
}

func (r *renderer) annotBorderWidth(ann *syntax.Dict, def float64) float64 {
	if bs, ok := r.resolve(ann.Get("BS")).(*syntax.Dict); ok {
		if v, ok := numOf(r.resolve(bs.Get("W"))); ok && v > 0 {
			return v
		}
	}
	if v, ok := numOf(r.resolve(ann.Get("Border"))); ok {
		_ = v
	}
	return def
}

// annotPolygonPath converts a user-space polyline to a device path (optionally closed).
func (r *renderer) annotPolygonPath(points [][2]float64, closed bool) path {
	var p path
	for i, pt := range points {
		dx, dy := r.userToDev.apply(pt[0], pt[1])
		if i == 0 {
			p.moveTo(dx, dy)
		} else {
			p.lineTo(dx, dy)
		}
	}
	if closed {
		p.close()
	}
	return p
}

type annotQuad struct {
	poly           [4][2]float64 // UL, UR, LR, LL
	x0, y0, x1, y1 float64
}

func (r *renderer) annotQuads(ann *syntax.Dict) []annotQuad {
	floats := r.floatArray(ann.Get("QuadPoints"))
	var out []annotQuad
	for i := 0; i+7 < len(floats); i += 8 {
		x1, y1 := floats[i], floats[i+1]
		x2, y2 := floats[i+2], floats[i+3]
		x3, y3 := floats[i+4], floats[i+5]
		x4, y4 := floats[i+6], floats[i+7]
		q := annotQuad{
			poly: [4][2]float64{{x1, y1}, {x2, y2}, {x4, y4}, {x3, y3}},
			x0:   math.Min(math.Min(x1, x2), math.Min(x3, x4)),
			x1:   math.Max(math.Max(x1, x2), math.Max(x3, x4)),
			y0:   math.Min(math.Min(y1, y2), math.Min(y3, y4)),
			y1:   math.Max(math.Max(y1, y2), math.Max(y3, y4)),
		}
		out = append(out, q)
	}
	return out
}

func (r *renderer) drawMarkupAnnotation(ann *syntax.Dict, subtype string) {
	quads := r.annotQuads(ann)
	if len(quads) == 0 {
		return
	}
	restore := r.annotResetState()
	defer restore()
	alpha := r.annotAlpha(ann)
	switch subtype {
	case "Highlight":
		col, ok := r.annotColor(ann.Get("C"))
		if !ok {
			col = rgbColor{255, 255, 0} // Acrobat default yellow
		}
		var p path
		for _, q := range quads {
			pts := q.poly[:]
			for i, pt := range pts {
				dx, dy := r.userToDev.apply(pt[0], pt[1])
				if i == 0 {
					p = append(p, subpath{pts: []point{{dx, dy}}})
				} else {
					p[len(p)-1].pts = append(p[len(p)-1].pts, point{dx, dy})
				}
			}
			if len(p) > 0 {
				p[len(p)-1].closed = true
			}
		}
		r.canvas.fillPath(p, fillNonZero, col, alpha, nil, blendMultiply)
	case "Underline", "StrikeOut":
		col, ok := r.annotColor(ann.Get("C"))
		if !ok {
			col = black
		}
		var p path
		for _, q := range quads {
			var y float64
			if subtype == "Underline" {
				y = q.y0 + 1.3
			} else {
				y = (q.y0 + q.y1) / 2
			}
			x0, yy0 := r.userToDev.apply(q.x0, y)
			x1, yy1 := r.userToDev.apply(q.x1, y)
			p.moveTo(x0, yy0)
			p.lineTo(x1, yy1)
		}
		w := 0.571
		r.canvas.strokePath(p, w*r.userToDev.scaleFactor(), 10, 0, 0, nil, 0, col, alpha, nil, blendNormal)
	case "Squiggly":
		col, ok := r.annotColor(ann.Get("C"))
		if !ok {
			col = black
		}
		var p path
		for _, q := range quads {
			dy := (q.y1 - q.y0) / 6
			if dy == 0 {
				dy = 1
			}
			shift := dy
			x := q.x0
			first := true
			for {
				y := q.y0 + shift
				dxp, dyp := r.userToDev.apply(x, y)
				if first {
					p.moveTo(dxp, dyp)
					first = false
				} else {
					p.lineTo(dxp, dyp)
				}
				x += 2
				if shift == 0 {
					shift = dy
				} else {
					shift = 0
				}
				if x >= q.x1 {
					break
				}
			}
		}
		r.canvas.strokePath(p, 1*r.userToDev.scaleFactor(), 10, 0, 0, nil, 0, col, alpha, nil, blendNormal)
	}
}

func (r *renderer) drawGeometryAnnotation(ann *syntax.Dict, subtype string) {
	restore := r.annotResetState()
	defer restore()
	col, hasColor := r.annotColor(ann.Get("C"))
	if !hasColor {
		col = black
	}
	ic, hasIC := r.annotColor(ann.Get("IC"))
	alpha := r.annotAlpha(ann)
	bw := r.annotBorderWidth(ann, 1)
	switch subtype {
	case "Square", "Circle":
		x0, y0, x1, y1, ok := r.annotRect(ann)
		if !ok {
			return
		}
		var pts [][2]float64
		if subtype == "Square" {
			pts = [][2]float64{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}}
		} else {
			cx, cy := (x0+x1)/2, (y0+y1)/2
			rx, ry := (x1-x0)/2, (y1-y0)/2
			const n = 48
			pts = make([][2]float64, n)
			for i := 0; i < n; i++ {
				a := 2 * math.Pi * float64(i) / n
				pts[i] = [2]float64{cx + rx*math.Cos(a), cy + ry*math.Sin(a)}
			}
		}
		p := r.annotPolygonPath(pts, true)
		if hasIC {
			r.canvas.fillPath(p, fillNonZero, ic, alpha, nil, blendNormal)
		}
		if hasColor || bw > 0 {
			r.canvas.strokePath(p, math.Max(bw, 0.5)*r.userToDev.scaleFactor(), 10, 0, 0, nil, 0, col, alpha, nil, blendNormal)
		}
	case "Line":
		l := r.floatArray(ann.Get("L"))
		if len(l) < 4 {
			return
		}
		p := r.annotPolygonPath([][2]float64{{l[0], l[1]}, {l[2], l[3]}}, false)
		r.canvas.strokePath(p, math.Max(bw, 0.5)*r.userToDev.scaleFactor(), 10, 0, 0, nil, 0, col, alpha, nil, blendNormal)
	case "Ink":
		listArr, ok := r.resolve(ann.Get("InkList")).(syntax.Array)
		if !ok {
			return
		}
		var p path
		for _, strokeArr := range listArr {
			arr, ok := r.resolve(strokeArr).(syntax.Array)
			if !ok {
				continue
			}
			first := true
			for i := 0; i+1 < len(arr); i += 2 {
				x, _ := numOf(r.resolve(arr[i]))
				y, _ := numOf(r.resolve(arr[i+1]))
				dx, dy := r.userToDev.apply(x, y)
				if first {
					p.moveTo(dx, dy)
					first = false
				} else {
					p.lineTo(dx, dy)
				}
			}
		}
		if len(p) > 0 {
			r.canvas.strokePath(p, math.Max(bw, 0.5)*r.userToDev.scaleFactor(), 10, 1, 1, nil, 0, col, alpha, nil, blendNormal)
		}
	case "Polygon", "PolyLine":
		v := r.floatArray(ann.Get("Vertices"))
		var pts [][2]float64
		for i := 0; i+1 < len(v); i += 2 {
			pts = append(pts, [2]float64{v[i], v[i+1]})
		}
		if len(pts) < 2 {
			return
		}
		closed := subtype == "Polygon"
		p := r.annotPolygonPath(pts, closed)
		if closed && hasIC {
			r.canvas.fillPath(p, fillNonZero, ic, alpha, nil, blendNormal)
		}
		if hasColor || bw > 0 {
			r.canvas.strokePath(p, math.Max(bw, 0.5)*r.userToDev.scaleFactor(), 10, 0, 0, nil, 0, col, alpha, nil, blendNormal)
		}
	}
}

// drawWidgetDefault draws a basic appearance for form widgets without /AP:
// text fields/choice widgets lay out text per /DA and /V; other widget types
// are skipped when no appearance stream exists.
func (r *renderer) drawWidgetDefault(ann *syntax.Dict) {
	ft := nameOf(r.resolve(ann.Get("FT")))
	if ft != "Tx" && ft != "Ch" {
		if ft == "Btn" {
			return
		}
		return
	}
	content := ""
	if s, ok := r.resolve(ann.Get("V")).(syntax.String); ok {
		content = syntax.TextString(s)
	}
	if strings.TrimSpace(content) == "" {
		return
	}
	da := ""
	if s, ok := r.resolve(ann.Get("DA")).(syntax.String); ok {
		da = string(s)
	}
	r.annotDrawText(ann, content, da)
}

// drawFreeTextAnnotation parses /DA (font/size/color) and draws /Contents
// text from the Rect top-left using a base14 substitute font (basic default
// appearance).
func (r *renderer) drawFreeTextAnnotation(ann *syntax.Dict) {
	content := ""
	if s, ok := r.resolve(ann.Get("Contents")).(syntax.String); ok {
		content = syntax.TextString(s)
	}
	if strings.TrimSpace(content) == "" {
		return
	}
	da := ""
	if s, ok := r.resolve(ann.Get("DA")).(syntax.String); ok {
		da = string(s)
	}
	r.annotDrawText(ann, content, da)
}

func (r *renderer) annotDrawText(ann *syntax.Dict, content, da string) {
	x0, y0, x1, y1, ok := r.annotRect(ann)
	if !ok {
		return
	}
	fontName := "Helvetica"
	fontSize := 12.0
	fill := black
	fields := strings.Fields(da)
	for i := 0; i < len(fields); i++ {
		switch fields[i] {
		case "Tf":
			if i >= 2 {
				if strings.HasPrefix(fields[i-2], "/") {
					fname := fields[i-2][1:]
					lower := lowerASCII(fname)
					switch {
					case strings.Contains(lower, "cour"):
						fontName = "Courier"
					case strings.Contains(lower, "times") || strings.HasPrefix(lower, "ti"):
						fontName = "Times-Roman"
					}
				}
				if v, err := strconv.ParseFloat(fields[i-1], 64); err == nil && v > 0 {
					fontSize = v
				}
			}
		case "g":
			if i >= 1 {
				if v, err := strconv.ParseFloat(fields[i-1], 64); err == nil {
					g := uint8(clamp01(v)*255 + 0.5)
					fill = rgbColor{g, g, g}
				}
			}
		case "rg":
			if i >= 3 {
				var c [3]float64
				good := true
				for k := 0; k < 3; k++ {
					v, err := strconv.ParseFloat(fields[i-3+k], 64)
					if err != nil {
						good = false
						break
					}
					c[k] = v
				}
				if good {
					fill = rgbColor{
						uint8(clamp01(c[0])*255 + 0.5),
						uint8(clamp01(c[1])*255 + 0.5),
						uint8(clamp01(c[2])*255 + 0.5),
					}
				}
			}
		case "k":
			if i >= 4 {
				var c [4]float64
				good := true
				for k := 0; k < 4; k++ {
					v, err := strconv.ParseFloat(fields[i-4+k], 64)
					if err != nil {
						good = false
						break
					}
					c[k] = v
				}
				if good {
					rr, gg, bb := cmykToRGB(
						uint8(clamp01(c[0])*255), uint8(clamp01(c[1])*255),
						uint8(clamp01(c[2])*255), uint8(clamp01(c[3])*255))
					fill = rgbColor{rr, gg, bb}
				}
			}
		}
	}
	rf := r.base14RenderFont(fontName)
	if rf == nil {
		return
	}
	restore := r.annotResetState()
	defer restore()
	r.gs.font = rf
	r.gs.fontSize = fontSize
	r.gs.fill = fill
	r.gs.fillAlpha = r.annotAlpha(ann)
	// rune -> WinAnsi code encoding table (base14 substitute fonts decode as WinAnsi)
	win := font.WinAnsiRunes()
	rev := map[rune]byte{}
	for c, ru := range win {
		if ru > 0 {
			if _, dup := rev[ru]; !dup {
				rev[ru] = byte(c)
			}
		}
	}
	encodeLine := func(s string) []byte {
		var b []byte
		for _, ru := range s {
			if c, ok := rev[ru]; ok {
				b = append(b, c)
			} else if ru < 128 {
				b = append(b, byte(ru))
			} else {
				b = append(b, '?')
			}
		}
		return b
	}
	measure := func(s string) float64 {
		w := 0.0
		for _, ru := range s {
			if c, ok := rev[ru]; ok {
				w += rf.widths.GlyphWidth(int(c))
			} else {
				w += 500
			}
		}
		return w * rf.advScale * fontSize
	}
	maxW := (x1 - x0) - 4
	if maxW < fontSize {
		maxW = fontSize
	}
	var drawLines []string
	for _, para := range strings.FieldsFunc(content, func(c rune) bool { return c == '\n' || c == '\r' }) {
		var cur []rune
		curW := 0.0
		flush := func() {
			drawLines = append(drawLines, string(cur))
			cur = cur[:0]
			curW = 0
		}
		for _, ru := range para {
			rw := measure(string(ru))
			if curW+rw > maxW && len(cur) > 0 {
				flush()
			}
			cur = append(cur, ru)
			curW += rw
		}
		drawLines = append(drawLines, string(cur))
	}
	leading := fontSize * 1.2
	y := y1 - fontSize
	for _, line := range drawLines {
		if strings.TrimSpace(line) != "" {
			r.tm = translate(x0+2, y)
			r.showText(encodeLine(line))
		}
		y -= leading
		if y < y0-fontSize {
			break
		}
	}
}
