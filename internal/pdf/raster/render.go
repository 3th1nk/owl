package raster

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// Options are render parameters.
type Options struct {
	// DPI is the output resolution; 0 selects the default 200 (OCR-grade 150-200 DPI).
	DPI float64
	// MaxPixels is the per-page pixel limit (guards against pathological page
	// declarations); 0 selects the default 32M.
	MaxPixels int
	// Analyze, when true, only counts page drawing content (does not decode
	// images or produce a bitmap), for the OCR fast-path decision.
	Analyze bool
	// Context is the cancellation signal; nil is treated as non-cancellable.
	Context context.Context
}

// PageStats counts page drawing content (produced in Analyze mode; used to
// decide whether OCR can take the "single full-page image" native pixel fast path).
type PageStats struct {
	Images      int     // image draw count (Image XObject + inline images)
	ImageArea   float64 // sum of image device bounding box areas / page area (approximate)
	TextShows   int     // visible text-show operator call count
	PathPaints  int     // path fill/stroke count
	Annotations int     // visible annotations with appearance streams
}

// SimpleFullImage reports whether the page is a "single full-page image" (condition for the OCR native pixel fast path).
func (s *PageStats) SimpleFullImage() bool {
	return s != nil && s.Images == 1 && s.ImageArea >= 0.9 &&
		s.TextShows == 0 && s.PathPaints == 0 && s.Annotations == 0
}

// AnalyzePage only counts page drawing content (no bitmap produced).
func AnalyzePage(pdf *syntax.Document, pageDict *syntax.Dict) (*PageStats, error) {
	pg, err := RenderPage(pdf, pageDict, Options{Analyze: true})
	if err != nil {
		return nil, err
	}
	return pg.Stats, nil
}

const (
	// DefaultDPI is the default render resolution.
	DefaultDPI = 200
	// DefaultMaxPixels is the per-page pixel limit.
	DefaultMaxPixels = 32 << 20
)

// Page is the render result for one page.
type Page struct {
	Image   *image.RGBA // opaque white-background bitmap (top-left origin); nil in Analyze mode
	Width   int
	Height  int
	PageW   float64 // display width (pt, after /Rotate and /CropBox)
	PageH   float64
	Rotate  int // 0/90/180/270
	devToUs matrix
	// Warnings counts degradation items encountered during rendering (e.g. unsupported fonts/filters).
	Warnings map[string]int
	// Stats is the Analyze-mode page drawing statistics (nil for normal rendering).
	Stats *PageStats
}

// PixelToUser maps bitmap pixel coordinates (continuous values, top-left origin,
// y down) back to PDF user space (the MediaBox coordinate system, y up).
func (p *Page) PixelToUser(px, py float64) (x, y float64) {
	return p.devToUs.apply(px, py)
}

// PageBox is the page display geometry (after /CropBox clipping and /Rotate normalization).
type PageBox struct {
	X0, Y0  float64 // CropBox lower-left (user space)
	Width   float64 // clipped box width (unrotated)
	Height  float64 // clipped box height (unrotated)
	Rotate  int     // 0/90/180/270 (clockwise)
	MediaW  float64 // MediaBox width
	MediaH  float64 // MediaBox height
	MediaX0 float64
	MediaY0 float64
}

// BoxOf reads page geometry: MediaBox/CropBox/Rotate all support page tree
// inheritance; CropBox defaults to MediaBox and is clipped to MediaBox.
func BoxOf(pdf *syntax.Document, pageDict *syntax.Dict) PageBox {
	b := PageBox{X0: 0, Y0: 0, Width: 595.28, Height: 841.89, MediaW: 595.28, MediaH: 841.89}
	if mb := inheritedBox(pdf, pageDict, "MediaBox"); mb != nil {
		x0, y0, x1, y1 := mb[0], mb[1], mb[2], mb[3]
		if x1 < x0 {
			x0, x1 = x1, x0
		}
		if y1 < y0 {
			y0, y1 = y1, y0
		}
		b.MediaX0, b.MediaY0 = x0, y0
		b.MediaW, b.MediaH = x1-x0, y1-y0
		b.X0, b.Y0, b.Width, b.Height = x0, y0, b.MediaW, b.MediaH
		if b.Width <= 0 {
			b.Width = 595.28
		}
		if b.Height <= 0 {
			b.Height = 841.89
		}
	}
	if cb := inheritedBox(pdf, pageDict, "CropBox"); cb != nil {
		cx0, cy0, cx1, cy1 := cb[0], cb[1], cb[2], cb[3]
		if cx1 < cx0 {
			cx0, cx1 = cx1, cx0
		}
		if cy1 < cy0 {
			cy0, cy1 = cy1, cy0
		}
		// Clip to MediaBox
		mx0, my0 := b.MediaX0, b.MediaY0
		mx1, my1 := b.MediaX0+b.MediaW, b.MediaY0+b.MediaH
		cx0, cy0 = math.Max(cx0, mx0), math.Max(cy0, my0)
		cx1, cy1 = math.Min(cx1, mx1), math.Min(cy1, my1)
		if cx1 > cx0 && cy1 > cy0 {
			b.X0, b.Y0, b.Width, b.Height = cx0, cy0, cx1-cx0, cy1-cy0
		}
	}
	rot := 0
	if v := inheritedObj(pdf, pageDict, "Rotate"); v != nil {
		rot = int(intOf(v))
	}
	rot = ((rot % 360) + 360) % 360
	rot = (rot / 90) * 90
	b.Rotate = rot
	return b
}

func inheritedObj(pdf *syntax.Document, dict *syntax.Dict, key string) syntax.Object {
	for depth := 0; depth < 64 && dict != nil; depth++ {
		if v := dict.Get(key); v != nil {
			return pdf.Resolve(v)
		}
		next, _ := pdf.Resolve(dict.Get("Parent")).(*syntax.Dict)
		dict = next
	}
	return nil
}

// pageResources builds the page-level resource lookup chain: the page's own
// /Resources takes priority, ancestor Pages /Resources serve as fallback (some
// generators write broken page Resources that shadow inherited entries, e.g.
// pdf.js issue5954; viewers generally merge them).
func pageResources(pdf *syntax.Document, pageDict *syntax.Dict) (head, parent *syntax.Dict) {
	if v := pdf.Resolve(pageDict.Get("Resources")); v != nil {
		if d, ok := v.(*syntax.Dict); ok {
			for cur, depth := pdf.Resolve(pageDict.Get("Parent")).(*syntax.Dict), 0; cur != nil && depth < 64; depth++ {
				if pv := pdf.Resolve(cur.Get("Resources")); pv != nil {
					if pd, ok := pv.(*syntax.Dict); ok {
						return d, pd
					}
				}
				next, _ := pdf.Resolve(cur.Get("Parent")).(*syntax.Dict)
				cur = next
			}
			return d, nil
		}
	}
	v := inheritedObj(pdf, pageDict, "Resources")
	d, _ := v.(*syntax.Dict)
	return d, nil
}

func inheritedBox(pdf *syntax.Document, dict *syntax.Dict, key string) []float64 {
	arr, ok := inheritedObj(pdf, dict, key).(syntax.Array)
	if !ok || len(arr) != 4 {
		return nil
	}
	out := make([]float64, 4)
	for i := range arr {
		v, _ := numOf(pdf.Resolve(arr[i]))
		out[i] = v
	}
	return out
}

// resources is the resource dictionary lookup chain (a Form XObject's own /Resources overrides the parent).
type resources struct {
	r      *renderer
	dict   *syntax.Dict
	parent *resources
}

func (res *resources) lookup(kind, name string) syntax.Object {
	for cur := res; cur != nil; cur = cur.parent {
		if cur.dict == nil {
			continue
		}
		d, _ := cur.r.resolve(cur.dict.Get(kind)).(*syntax.Dict)
		if d == nil {
			continue
		}
		if v := d.Get(name); v != nil {
			return v
		}
	}
	return nil
}

// gstate is the graphics state (saved/restored by q/Q).
type gstate struct {
	ctm                    matrix
	fill, stroke           rgbColor
	fillCS, strokeCS       colorSpace
	fillPattern            *patternSpec
	strokePattern          *patternSpec
	fillAlpha, strokeAlpha float64
	lineWidth              float64
	lineCap, lineJoin      int
	miterLimit             float64
	dash                   []float64
	dashPhase              float64
	font                   *renderFont
	fontSize               float64
	charSpace, wordSpace   float64
	hScale                 float64
	leading, rise          float64
	renderMode             int
	blend                  blendMode
	clip                   *clipMask
}

func (g gstate) clone() gstate {
	if len(g.dash) > 0 {
		g.dash = append([]float64(nil), g.dash...)
	}
	return g
}

type renderer struct {
	pdf       *syntax.Document
	ctx       context.Context
	canvas    *canvas
	cw, ch    int
	limits    syntax.Limits
	maxPixels int
	userToDev matrix
	baseCTM   matrix // default user space -> device for the current content stream (pattern Matrix baseline)
	gs        gstate
	stack     []gstate
	res       *resources
	fontCache map[*syntax.Dict]*renderFont
	sfntCache map[*syntax.Dict]*sfntFont
	calCache  map[*syntax.Stream]*calSpace // ICCBased profile streams: nil value = fallback decision cached
	droidSF   *sfntFont                    // renderer-local Droid fallback (x/image sfnt is not concurrency-safe)
	goFontsLR map[goFontKey]*sfntFont      // renderer-local Go substitute fonts
	depth     int
	t3Glyph   int // Type3 glyph stream nesting depth (color operators ignored when >0)
	active    map[*syntax.Stream]bool

	tm, tlm matrix

	path        path
	cur         point
	hasCur      bool
	subStart    point
	clipPending bool
	clipRule    fillRule

	warnings  map[string]int
	warnOrder []string

	analyze bool
	stats   *PageStats
	ops     int

	// Text clipping mode (Tr 4-7) glyph outline accumulation: merged into a clip mask before ET/q/Q/drawing
	textClip       path
	textClipBase   *clipMask
	textClipActive bool
}

// errTooManyOps is the per-page content stream operator limit (guards against pathological streams occupying time).
var errTooManyOps = errors.New("raster: too many content stream operators")

func (r *renderer) warn(key string) {
	if r.warnings == nil {
		r.warnings = map[string]int{}
	}
	if r.warnings[key] == 0 {
		r.warnOrder = append(r.warnOrder, key)
	}
	r.warnings[key]++
}

// RenderPage rasterizes one PDF page to a bitmap (OCR-grade fidelity).
func RenderPage(pdf *syntax.Document, pageDict *syntax.Dict, opts Options) (pg *Page, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			pg, err = nil, fmt.Errorf("raster: page render failed: %v", rec)
		}
	}()
	if pdf == nil || pageDict == nil {
		return nil, errors.New("raster: empty page")
	}
	ctx := opts.Context
	if ctx == nil {
		ctx = pdf.Context()
	}
	dpi := opts.DPI
	if dpi <= 0 {
		dpi = DefaultDPI
	}
	if dpi < 24 {
		dpi = 24
	}
	if dpi > 1200 {
		dpi = 1200
	}
	maxPixels := opts.MaxPixels
	if maxPixels <= 0 {
		maxPixels = DefaultMaxPixels
	}
	box := BoxOf(pdf, pageDict)
	wpt, hpt := box.Width, box.Height
	if box.Rotate == 90 || box.Rotate == 270 {
		wpt, hpt = hpt, wpt
	}
	if wpt <= 0 || hpt <= 0 {
		return nil, errors.New("raster: invalid page dimensions")
	}
	scale := dpi / 72
	W := int(math.Round(wpt * scale))
	H := int(math.Round(hpt * scale))
	if W < 1 {
		W = 1
	}
	if H < 1 {
		H = 1
	}
	r := &renderer{
		pdf:       pdf,
		ctx:       ctx,
		cw:        W,
		ch:        H,
		limits:    syntax.DefaultLimits(),
		maxPixels: maxPixels,
		fontCache: map[*syntax.Dict]*renderFont{},
		sfntCache: map[*syntax.Dict]*sfntFont{},
		calCache:  map[*syntax.Stream]*calSpace{},
		active:    map[*syntax.Stream]bool{},
		tm:        identity,
		tlm:       identity,
		analyze:   opts.Analyze,
		stats:     &PageStats{},
	}
	if int64(W)*int64(H) > int64(maxPixels) {
		f := math.Sqrt(float64(maxPixels) / (float64(W) * float64(H)))
		W = int(float64(W) * f)
		H = int(float64(H) * f)
		if W < 1 {
			W = 1
		}
		if H < 1 {
			H = 1
		}
		r.cw, r.ch = W, H
		r.warn("page exceeds pixel limit; downsampled")
	}
	sx := float64(W) / wpt
	sy := float64(H) / hpt
	u2d := userToDevice(box, sx, sy)
	r.userToDev = u2d
	r.baseCTM = u2d
	if !r.analyze {
		// The PDF page's initial backdrop is transparent black for blending
		// (the white paper is the final display backdrop); content is flattened
		// onto white after all drawing completes.
		r.canvas = newTransparentCanvas(W, H)
	}
	r.gs = gstate{
		ctm:         u2d,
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
	// Page resources (page /Resources first, ancestor Pages as fallback)
	headRes, parentRes := pageResources(pdf, pageDict)
	pageRes := &resources{r: r, dict: headRes}
	if parentRes != nil && parentRes != headRes {
		pageRes.parent = &resources{r: r, dict: parentRes}
	}
	r.res = pageRes
	content := pageContent(pdf, pageDict)
	if len(content) > 0 {
		if err := r.runContent(content, pageRes); err != nil {
			return nil, err
		}
	}
	r.flushTextClip()
	r.res = pageRes
	if r.analyze {
		r.countAnnotations(pageDict)
	} else {
		r.drawAnnotations(pageDict, pageRes)
	}
	d2u, ok := u2d.invert()
	if !ok {
		return nil, errors.New("raster: singular page transform")
	}
	var rgba *image.RGBA
	if !r.analyze {
		rgba = flattenOnWhite(r.canvas)
	}
	out := &Page{Image: rgba, Width: W, Height: H, PageW: wpt, PageH: hpt, Rotate: box.Rotate, devToUs: d2u}
	if r.analyze {
		out.Stats = r.stats
	}
	if len(r.warnings) > 0 {
		out.Warnings = map[string]int{}
		for _, k := range r.warnOrder {
			out.Warnings[k] = r.warnings[k]
		}
	}
	return out, nil
}

// flattenOnWhite composites the transparent canvas onto white with straight alpha, producing opaque RGBA output.
func flattenOnWhite(c *canvas) *image.RGBA {
	out := image.NewRGBA(image.Rect(0, 0, c.w, c.h))
	for i := 0; i < len(c.pix); i += 4 {
		a := uint32(c.pix[i+3])
		if a == 255 {
			out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = c.pix[i], c.pix[i+1], c.pix[i+2], 255
			continue
		}
		if a == 0 {
			out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = 255, 255, 255, 255
			continue
		}
		inv := 255 - a
		out.Pix[i] = uint8((uint32(c.pix[i])*a + 255*inv + 127) / 255)
		out.Pix[i+1] = uint8((uint32(c.pix[i+1])*a + 255*inv + 127) / 255)
		out.Pix[i+2] = uint8((uint32(c.pix[i+2])*a + 255*inv + 127) / 255)
		out.Pix[i+3] = 255
	}
	return out
}

// userToDevice builds the user space -> device pixel matrix (including /CropBox origin and /Rotate).
func userToDevice(b PageBox, sx, sy float64) matrix {
	cx1, cy1 := b.X0+b.Width, b.Y0+b.Height
	switch b.Rotate {
	case 90:
		// px = (y-y0)*sx, py = (x-x0)*sy
		return matrix{0, sy, sx, 0, -sx * b.Y0, -sy * b.X0}
	case 180:
		// px = (x1-x)*sx, py = (y-y0)*sy
		return matrix{-sx, 0, 0, sy, sx * cx1, -sy * b.Y0}
	case 270:
		// px = (y1-y)*sx, py = (x1-x)*sy
		return matrix{0, -sy, -sx, 0, sx * cy1, sy * cx1}
	default:
		// px = (x-x0)*sx, py = (y1-y)*sy
		return matrix{sx, 0, 0, -sy, -sx * b.X0, sy * cy1}
	}
}

// pageContent reads the page /Contents (single stream or array of streams; arrays are concatenated into one stream).
func pageContent(pdf *syntax.Document, pageDict *syntax.Dict) []byte {
	switch c := pdf.Resolve(pageDict.Get("Contents")).(type) {
	case *syntax.Stream:
		return pdf.ReadStreamData(c)
	case syntax.Array:
		var out []byte
		for _, item := range c {
			if stm, ok := pdf.Resolve(item).(*syntax.Stream); ok {
				out = append(out, pdf.ReadStreamData(stm)...)
				out = append(out, '\n')
			}
		}
		return out
	}
	return nil
}

func (r *renderer) pushState() {
	if len(r.stack) >= 64 {
		return
	}
	r.stack = append(r.stack, r.gs.clone())
}

func (r *renderer) popState() {
	if len(r.stack) == 0 {
		return
	}
	r.gs = r.stack[len(r.stack)-1]
	r.stack = r.stack[:len(r.stack)-1]
}

// colorFromComponents converts sc/scn/SC/SCN components to RGB per the color space.
func colorFromComponents(cs colorSpace, vals []float64) rgbColor {
	clamp01 := func(v float64) float64 {
		if v < 0 {
			return 0
		}
		if v > 1 {
			return 1
		}
		return v
	}
	switch cs.kind {
	case csSeparation, csDeviceN:
		// ISO 32000 8.6.6.6/8.6.6.7: the component (tint) values transform
		// through the tint function into the alternate space, which then
		// converts as usual. Without a transform the gray fallback below applies.
		if cs.tint != nil && cs.sub != nil {
			out := make([]float64, cs.sub.comps)
			in := make([]float64, cs.comps)
			for i := 0; i < cs.comps && i < len(vals); i++ {
				in[i] = clamp01(vals[i])
			}
			cs.tint.eval(in, out)
			return colorFromComponents(*cs.sub, out)
		}
	case csRGB:
		if len(vals) >= 3 {
			if cs.cal != nil {
				return cs.cal.rgbf(clamp01(vals[0]), clamp01(vals[1]), clamp01(vals[2]))
			}
			return rgbColor{uint8(clamp01(vals[0])*255 + 0.5), uint8(clamp01(vals[1])*255 + 0.5), uint8(clamp01(vals[2])*255 + 0.5)}
		}
	case csCMYK:
		if len(vals) >= 4 {
			c := uint8(clamp01(vals[0]) * 255)
			m := uint8(clamp01(vals[1]) * 255)
			y := uint8(clamp01(vals[2]) * 255)
			k := uint8(clamp01(vals[3]) * 255)
			rr, gg, bb := cmykToRGB(c, m, y, k)
			return rgbColor{rr, gg, bb}
		}
	case csGray:
		if len(vals) >= 1 {
			if cs.cal != nil {
				return cs.cal.grayf(clamp01(vals[0]))
			}
			g := uint8(clamp01(vals[0]) * 255)
			return rgbColor{g, g, g}
		}
	case csLab:
		if len(vals) >= 3 {
			if cs.cal != nil {
				return cs.cal.labToRGB(vals[0], vals[1], vals[2])
			}
			return labToRGB(vals[0], vals[1], vals[2])
		}
	}
	// Unknown/default: first component as gray, otherwise black
	if len(vals) >= 1 {
		g := uint8(clamp01(vals[0]) * 255)
		return rgbColor{g, g, g}
	}
	return black
}

// applyExtGState applies common ExtGState dictionary entries (alpha/line style/blending).
func (r *renderer) applyExtGState(dict *syntax.Dict) {
	if dict == nil {
		return
	}
	if v, ok := numOf(r.resolve(dict.Get("CA"))); ok {
		r.gs.strokeAlpha = clamp01(v)
	}
	if v, ok := numOf(r.resolve(dict.Get("ca"))); ok {
		r.gs.fillAlpha = clamp01(v)
	}
	if v, ok := numOf(r.resolve(dict.Get("LW"))); ok && v >= 0 {
		r.gs.lineWidth = v
	}
	if v, ok := numOf(r.resolve(dict.Get("LC"))); ok {
		r.gs.lineCap = int(v)
	}
	if v, ok := numOf(r.resolve(dict.Get("LJ"))); ok {
		r.gs.lineJoin = int(v)
	}
	if v, ok := numOf(r.resolve(dict.Get("ML"))); ok && v > 0 {
		r.gs.miterLimit = v
	}
	if sm, ok := r.resolve(dict.Get("SMask")).(*syntax.Dict); ok {
		r.applySoftMask(sm)
	}
	if arr, ok := r.resolve(dict.Get("D")).(syntax.Array); ok && len(arr) >= 2 {
		if dashArr, ok := r.resolve(arr[0]).(syntax.Array); ok {
			var dash []float64
			for _, item := range dashArr {
				if f, ok := numOf(r.resolve(item)); ok && f >= 0 {
					dash = append(dash, f)
				}
			}
			r.gs.dash = dash
		}
		if ph, ok := numOf(r.resolve(arr[1])); ok {
			r.gs.dashPhase = ph
		}
	}
	// Blend mode: /BM may be a single name or an array of names (first supported one is used).
	switch bm := r.resolve(dict.Get("BM")).(type) {
	case syntax.Name:
		if m, ok := blendModeOfName(string(bm)); ok {
			r.gs.blend = m
		} else {
			r.gs.blend = blendNormal
			r.warn("blend mode fallback to Normal (" + string(bm) + ")")
		}
	case syntax.Array:
		found := false
		for _, item := range bm {
			if m, ok := blendModeOfName(nameOf(r.resolve(item))); ok {
				r.gs.blend = m
				found = true
				break
			}
		}
		if !found {
			r.gs.blend = blendNormal
		}
	}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// drawAnnotations draws page annotations (form fields, highlights, stamps, etc.)
// using their /AP /N appearance streams. Annotations without appearance streams
// (most simple geometric annotations may be omitted) are skipped as fallback.
func (r *renderer) drawAnnotations(pageDict *syntax.Dict, pageRes *resources) {
	annots, ok := r.resolve(pageDict.Get("Annots")).(syntax.Array)
	if !ok || len(annots) == 0 {
		return
	}
	for _, item := range annots {
		if r.ctx != nil && r.ctx.Err() != nil {
			return
		}
		ann, ok := r.resolve(item).(*syntax.Dict)
		if !ok {
			continue
		}
		subtype := nameOf(r.resolve(ann.Get("Subtype")))
		if subtype == "Popup" || subtype == "Link" {
			continue
		}
		flags := intOf(r.resolve(ann.Get("F")))
		if flags&(1|2|32) != 0 { // Invisible / Hidden / NoView
			continue
		}
		ap, _ := r.resolve(ann.Get("AP")).(*syntax.Dict)
		if ap == nil {
			r.drawDefaultAnnotation(ann)
			continue
		}
		var stm *syntax.Stream
		switch n := r.resolve(ap.Get("N")).(type) {
		case *syntax.Stream:
			stm = n
		case *syntax.Dict:
			var state string
			if s, ok := r.resolve(ann.Get("AS")).(syntax.Name); ok {
				state = string(s)
			}
			if state != "" {
				stm, _ = r.resolve(n.Get(state)).(*syntax.Stream)
			}
			if stm == nil {
				for _, key := range []string{"On", "Off"} {
					if s, ok := r.resolve(n.Get(key)).(*syntax.Stream); ok {
						stm = s
						break
					}
				}
			}
			if stm == nil {
				keys := n.Keys()
				sortStrings(keys)
				for _, key := range keys {
					if s, ok := r.resolve(n.Get(key)).(*syntax.Stream); ok {
						stm = s
						break
					}
				}
			}
		}
		if stm == nil {
			r.drawDefaultAnnotation(ann)
			continue
		}
		rectArr, ok := r.resolve(ann.Get("Rect")).(syntax.Array)
		if !ok || len(rectArr) < 4 {
			continue
		}
		rx0, _ := numOf(r.resolve(rectArr[0]))
		ry0, _ := numOf(r.resolve(rectArr[1]))
		rx1, _ := numOf(r.resolve(rectArr[2]))
		ry1, _ := numOf(r.resolve(rectArr[3]))
		if rx1 < rx0 {
			rx0, rx1 = rx1, rx0
		}
		if ry1 < ry0 {
			ry0, ry1 = ry1, ry0
		}
		rw, rh := rx1-rx0, ry1-ry0
		if rw <= 0 || rh <= 0 {
			continue
		}
		// Appearance BBox and Matrix (default BBox is the Rect size, Matrix is identity)
		bx0, by0, bx1, by1 := 0.0, 0.0, rw, rh
		if bb, ok := r.resolve(stm.Dict.Get("BBox")).(syntax.Array); ok && len(bb) >= 4 {
			bx0, _ = numOf(r.resolve(bb[0]))
			by0, _ = numOf(r.resolve(bb[1]))
			bx1, _ = numOf(r.resolve(bb[2]))
			by1, _ = numOf(r.resolve(bb[3]))
		}
		mm := identity
		if arr, ok := r.resolve(stm.Dict.Get("Matrix")).(syntax.Array); ok && len(arr) == 6 {
			var mv [6]float64
			for i := range arr {
				mv[i], _ = numOf(r.resolve(arr[i]))
			}
			mm = matrix{mv[0], mv[1], mv[2], mv[3], mv[4], mv[5]}
		}
		// Axis-aligned bounding box of the BBox transformed by Matrix
		minX, minY := math.Inf(1), math.Inf(1)
		maxX, maxY := math.Inf(-1), math.Inf(-1)
		for _, c := range [4][2]float64{{bx0, by0}, {bx1, by0}, {bx1, by1}, {bx0, by1}} {
			x, y := mm.apply(c[0], c[1])
			minX, maxX = math.Min(minX, x), math.Max(maxX, x)
			minY, maxY = math.Min(minY, y), math.Max(maxY, y)
		}
		var fit matrix
		if maxX == minX || maxY == minY {
			fit = translate(rx0, ry0)
		} else {
			xr := rw / (maxX - minX)
			yr := rh / (maxY - minY)
			fit = matrix{xr, 0, 0, yr, rx0 - minX*xr, ry0 - minY*yr}
		}
		annotToUser := mul(mm, fit)
		savedGS := r.gs.clone()
		stackBase := len(r.stack)
		r.depth++
		oldRes := r.res
		if rd, ok := r.resolve(stm.Dict.Get("Resources")).(*syntax.Dict); ok {
			r.res = &resources{r: r, dict: rd, parent: pageRes}
		} else {
			r.res = pageRes
		}
		savedTm, savedTlm := r.tm, r.tlm
		r.tm, r.tlm = identity, identity
		r.gs.ctm = mul(annotToUser, r.userToDev)
		// Clip to the appearance BBox (appearance coordinates transformed to device space via ctm)
		p0 := applyPt(r.gs.ctm, bx0, by0)
		p1 := applyPt(r.gs.ctm, bx1, by0)
		p2 := applyPt(r.gs.ctm, bx1, by1)
		p3 := applyPt(r.gs.ctm, bx0, by1)
		clipP := path{{pts: []point{p0, p1, p2, p3}, closed: true}}
		r.gs.clip = intersectClip(r.gs.clip, clipP, fillNonZero, r.cw, r.ch)
		_ = r.runContent(r.pdf.ReadStreamData(stm), r.res)
		r.tm, r.tlm = savedTm, savedTlm
		r.res = oldRes
		r.depth--
		r.gs = savedGS
		if len(r.stack) > stackBase {
			r.stack = r.stack[:stackBase]
		}
	}
}

// recordImage records one image draw and its device bounding box area ratio in Analyze mode.
func (r *renderer) recordImage() {
	if r.stats == nil {
		return
	}
	r.stats.Images++
	ctm := r.gs.ctm
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, c := range [4][2]float64{{0, 0}, {1, 0}, {1, 1}, {0, 1}} {
		x, y := ctm.apply(c[0], c[1])
		minX, maxX = math.Min(minX, x), math.Max(maxX, x)
		minY, maxY = math.Min(minY, y), math.Max(maxY, y)
	}
	x0 := math.Max(0, minX)
	y0 := math.Max(0, minY)
	x1 := math.Min(float64(r.cw), maxX)
	y1 := math.Min(float64(r.ch), maxY)
	if x1 > x0 && y1 > y0 {
		r.stats.ImageArea += (x1 - x0) * (y1 - y0) / (float64(r.cw) * float64(r.ch))
	}
}

// countAnnotations counts visible annotations in Analyze mode.
func (r *renderer) countAnnotations(pageDict *syntax.Dict) {
	annots, ok := r.resolve(pageDict.Get("Annots")).(syntax.Array)
	if !ok {
		return
	}
	for _, item := range annots {
		ann, ok := r.resolve(item).(*syntax.Dict)
		if !ok {
			continue
		}
		subtype := nameOf(r.resolve(ann.Get("Subtype")))
		if subtype == "Popup" || subtype == "Link" {
			continue
		}
		flags := intOf(r.resolve(ann.Get("F")))
		if flags&(1|2|32) != 0 {
			continue
		}
		ap, _ := r.resolve(ann.Get("AP")).(*syntax.Dict)
		if ap != nil && r.resolve(ap.Get("N")) != nil {
			r.stats.Annotations++
			continue
		}
		switch subtype {
		case "Highlight", "Underline", "StrikeOut", "Squiggly",
			"Square", "Circle", "Line", "Ink", "Polygon", "PolyLine", "FreeText":
			r.stats.Annotations++
		}
	}
}

// sortStrings sorts small string slices (avoids extra allocations on the render hot path).
func sortStrings(a []string) {
	for i := 1; i < len(a); i++ {
		for j := i; j > 0 && a[j] < a[j-1]; j-- {
			a[j], a[j-1] = a[j-1], a[j]
		}
	}
}
