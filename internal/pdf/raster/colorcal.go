package raster

// Calibrated (CIE-based) and ICC-based color space transforms.
//
// ISO 32000 8.6.5 defines the CalGray/CalRGB/Lab dictionaries (WhitePoint,
// Gamma, Matrix, Range); 8.6.5.6 defines ICCBased streams. Device values are
// linearized (gamma / ICC transfer curve), projected to XYZ, chromatically
// adapted to sRGB's D65 white point via Bradford (pdf.js colorspace.js
// reference; lcms2 is the behavioral reference for ICC parametric curves),
// converted through the sRGB matrix and encoded.
//
// ICC profiles outside the matrix/TRC subset (LUT A2B tables, CMYK device
// spaces) keep the legacy component-count fallback. Invalid dictionaries
// (negative white point, YW != 1) fall back to plain device space, matching
// pdf.js "no fallback available" handling.

import (
	"encoding/binary"
	"math"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// Bradford chromatic adaptation (poppler GfxState.cc bradford_transform_to_d65
// is the behavioral reference: LMS-domain white ratios; brucelindbloom.com
// constants). pdf.js scales by XYZ-domain ratios instead -- a simplified
// variant not followed here.
var (
	bradford     = [9]float64{0.8951, 0.2664, -0.1614, -0.7502, 1.7135, 0.0367, 0.0389, -0.0685, 1.0296}
	bradfordInv  = [9]float64{0.9869929, -0.1470543, 0.1599627, 0.4323053, 0.5183603, 0.0492912, -0.0085287, 0.0400428, 0.9684867}
	srgbXYZToRGB = [9]float64{3.2404542, -1.5371385, -0.4985314, -0.9692660, 1.8760108, 0.0415560, 0.0556434, -0.2040259, 1.0572252}
	d65White     = [3]float64{0.9505, 1.0, 1.0890}
	// specDefaultWhite is the CIE-based dictionaries' default WhitePoint
	// (ISO 32000 8.6.5.2-8.6.5.5 default [0.9505 1.0 1.0890]).
	specDefaultWhite = [3]float64{0.9505, 1.0, 1.0890}
)

// matVec multiplies a row-major 3x3 matrix by a vector.
func matVec(m [9]float64, v [3]float64) [3]float64 {
	return [3]float64{
		m[0]*v[0] + m[1]*v[1] + m[2]*v[2],
		m[3]*v[0] + m[4]*v[1] + m[5]*v[2],
		m[6]*v[0] + m[7]*v[1] + m[8]*v[2],
	}
}

// matMul returns the row-major product a*b.
func matMul(a, b [9]float64) [9]float64 {
	var out [9]float64
	for row := 0; row < 3; row++ {
		for col := 0; col < 3; col++ {
			out[row*3+col] = a[row*3]*b[col] + a[row*3+1]*b[3+col] + a[row*3+2]*b[6+col]
		}
	}
	return out
}

// bradfordAdapt composes the XYZ->XYZ matrix adapting the given white point to
// sRGB's D65: B^-1 * diag(B*D65 / B*wp) * B. The diagonal ratio lives in the
// Bradford (LMS) domain, as true Bradford adaptation does (poppler
// bradford_transform_to_d65); when wp == D65 the result is the identity.
func bradfordAdapt(wp [3]float64) [9]float64 {
	sw := matVec(bradford, wp)
	dw := matVec(bradford, d65White)
	scale := [9]float64{
		dw[0] / sw[0], 0, 0,
		0, dw[1] / sw[1], 0,
		0, 0, dw[2] / sw[2],
	}
	return matMul(bradfordInv, matMul(scale, bradford))
}

// srgbEncodeLinear encodes a linear intensity with the sRGB transfer function.
func srgbEncodeLinear(v float64) float64 {
	if v <= 0.0031308 {
		return 12.92 * v
	}
	return 1.055*math.Pow(v, 1/2.4) - 0.055
}

// iccCurve is one ICC transfer curve ('curv' or 'para' tag).
type iccCurve struct {
	gamma float64   // 'curv' count==1 (u8Fixed8) or 'para' type 0
	table []float64 // 'curv' uInt16 table, normalized 0..1
	pType int       // 'para' function type (1..5 in lcms numbering = ICC 0..4)
	p     []float64 // 'para' parameters g,a,b,c,d,e,f prefixes
}

// eval maps a device component (0..1) to linear intensity. lcms2
// DefaultEvalParametricFn is the behavioral reference (its Type N is ICC
// function type N-1).
func (c *iccCurve) eval(x float64) float64 {
	switch {
	case c == nil:
		return x // identity
	case len(c.table) > 0:
		n := len(c.table)
		if n == 1 {
			return c.table[0]
		}
		t := x * float64(n-1)
		i := int(t)
		if i < 0 {
			i = 0
		}
		if i >= n-1 {
			return c.table[n-1]
		}
		frac := t - float64(i)
		return c.table[i]*(1-frac) + c.table[i+1]*frac
	case c.pType > 0 || len(c.p) > 0: // parametric curve (pType = ICC function type 0-4)
		p := c.p
		switch c.pType {
		case 0: // ICC type 0: Y = X^g
			if x < 0 {
				return 0
			}
			return math.Pow(x, p[0])
		case 1: // ICC type 1: Y=(aX+b)^g | X >= -b/a; 0 else
			if p[1] == 0 {
				return 0
			}
			disc := -p[2] / p[1]
			if disc < 0 {
				disc = 0
			}
			if x < disc {
				return 0
			}
			e := p[1]*x + p[2]
			if e <= 0 {
				return 0
			}
			return math.Pow(e, p[0])
		case 2: // ICC type 2: Y=(aX+b)^g+c | X >= -b/a; c else
			if p[1] == 0 {
				return 0
			}
			disc := -p[2] / p[1]
			if disc < 0 {
				disc = 0
			}
			if x < disc {
				return p[3]
			}
			e := p[1]*x + p[2]
			if e <= 0 {
				return 0
			}
			return math.Pow(e, p[0]) + p[3]
		case 3: // ICC type 3: Y=(aX+b)^g | X >= d; c*X else
			if x >= p[4] {
				e := p[1]*x + p[2]
				if e <= 0 {
					return 0
				}
				return math.Pow(e, p[0])
			}
			return p[3] * x
		case 4: // ICC type 4: Y=(aX+b)^g+e | X >= d; cX+f else
			if x >= p[4] {
				e := p[1]*x + p[2]
				if e <= 0 {
					return p[5]
				}
				return math.Pow(e, p[0]) + p[5]
			}
			return p[3]*x + p[6]
		}
		return x
	default:
		if x < 0 {
			if c.gamma == 1 {
				return x
			}
			return 0
		}
		return math.Pow(x, c.gamma)
	}
}

// calSpace holds the transform of a calibrated (CIE-based) or ICC matrix/TRC
// color space into sRGB display values.
type calSpace struct {
	gray  bool // single-channel space (CalGray / ICC gray): one device channel
	lab   bool // Lab input (natural units); no gamma/matrix stage
	gamma [3]float64
	trc   [3]*iccCurve // non-nil entries take precedence over gamma
	// toSRGB maps linear device channels to linear sRGB (adapt * matrix
	// composed at construction; for Lab it is the adaptation matrix alone).
	toSRGB [9]float64
	wp     [3]float64 // the space's white point (used by the Lab XYZ stage)
	// Lab /Range components (amin amax bmin bmax).
	amin, amax, bmin, bmax float64
	// encLUT[i] is the 8-bit sRGB encoding of linear intensity i/4096.
	encLUT [4097]uint8
	// inLUT8[ch][b] linearizes device byte b of channel ch.
	inLUT8 [3][256]float64
}

// newCalSpace validates the white point (ISO requirement: YW == 1, XW/ZW >= 0;
// violation keeps the legacy device behavior, pdf.js "no fallback available")
// and precomputes the composed transform and lookup tables.
func newCalSpace(gray, lab bool, wp [3]float64, gamma [3]float64, trc [3]*iccCurve, matrix [9]float64, range4 [4]float64) *calSpace {
	if wp[1] != 1 || wp[0] < 0 || wp[2] < 0 {
		return nil
	}
	c := &calSpace{gray: gray, lab: lab, gamma: gamma, trc: trc, amin: range4[0], amax: range4[1], bmin: range4[2], bmax: range4[3], wp: wp}
	if lab {
		// Lab produces absolute XYZ at the space's white point: adapt to D65,
		// then the sRGB matrix.
		c.toSRGB = matMul(srgbXYZToRGB, bradfordAdapt(wp))
	} else {
		// Calibrated device: linear channels -> XYZ via the space matrix, then
		// Bradford to D65, then the sRGB matrix.
		c.toSRGB = matMul(srgbXYZToRGB, matMul(bradfordAdapt(wp), matrix))
	}
	for i := 0; i < 4097; i++ {
		c.encLUT[i] = uint8(clamp01(srgbEncodeLinear(float64(i)/4096))*255 + 0.5)
	}
	for ch := 0; ch < 3; ch++ {
		for b := 0; b < 256; b++ {
			c.inLUT8[ch][b] = c.linearize(ch, float64(b)/255)
		}
	}
	return c
}

// linearize maps device component v (0..1) to linear intensity.
func (c *calSpace) linearize(ch int, v float64) float64 {
	if trc := c.trc[ch]; trc != nil {
		return trc.eval(v)
	}
	g := c.gamma[ch]
	if g == 1 {
		return v
	}
	if v < 0 {
		return 0
	}
	return math.Pow(v, g)
}

// encode8 converts linear sRGB intensities to 8-bit display values via encLUT.
func (c *calSpace) encode8(l [3]float64) rgbColor {
	q := func(v float64) uint8 {
		if v < 0 {
			v = 0
		} else if v > 1 {
			v = 1
		}
		return c.encLUT[int(v*4096+0.5)]
	}
	return rgbColor{q(l[0]), q(l[1]), q(l[2])}
}

// encodeExact converts linear sRGB intensities to 8-bit display values with
// the exact transfer function (no LUT quantization; vector-color path).
func encodeExact(l [3]float64) rgbColor {
	q := func(v float64) uint8 {
		return uint8(clamp01(srgbEncodeLinear(v))*255 + 0.5)
	}
	return rgbColor{q(l[0]), q(l[1]), q(l[2])}
}

// rgb8 maps device 8-bit channel values through the space into display RGB.
func (c *calSpace) rgb8(r, g, b uint8) rgbColor {
	var lin [3]float64
	lin[0], lin[1], lin[2] = c.inLUT8[0][r], c.inLUT8[1][g], c.inLUT8[2][b]
	return c.encode8(matVec(c.toSRGB, lin))
}

// rgbf maps device-normalized channel values (0..1) into display RGB. Used on
// the vector-color path and for 16-bit image samples (no LUT quantization).
func (c *calSpace) rgbf(r, g, b float64) rgbColor {
	var lin [3]float64
	lin[0], lin[1], lin[2] = c.linearize(0, r), c.linearize(1, g), c.linearize(2, b)
	return encodeExact(matVec(c.toSRGB, lin))
}

// grayf maps one device-gray component (0..1) into display RGB. The channel
// broadcasts across the diagonal white-point matrix, so R=G=B holds when the
// calibrated white point matches sRGB's (poppler/lcms semantics: calibrated
// gray renders as sRGB-encoded luminance, unlike pdf.js's L*-scale shortcut).
func (c *calSpace) grayf(v float64) rgbColor {
	lin := c.linearize(0, v)
	return encodeExact(matVec(c.toSRGB, [3]float64{lin, lin, lin}))
}

// gray8 is grayf for a device byte.
func (c *calSpace) gray8(v uint8) rgbColor {
	lin := c.inLUT8[0][v]
	return c.encode8(matVec(c.toSRGB, [3]float64{lin, lin, lin}))
}

// labToRGB converts CIELAB components (natural units: L 0..100, a/b in
// /Range) into display RGB: Lab -> XYZ at the space's white point (ISO 32000
// 8.6.5.5 fn_g), Bradford adaptation, sRGB matrix and encoding.
func (c *calSpace) labToRGB(L, a, b float64) rgbColor {
	if a > c.amax {
		a = c.amax
	} else if a < c.amin {
		a = c.amin
	}
	if b > c.bmax {
		b = c.bmax
	} else if b < c.bmin {
		b = c.bmin
	}
	if L < 0 {
		L = 0
	}
	m := (L + 16) / 116
	l := m + a/500
	n := m - b/200
	// XYZ at the space's white point (fn_g of M is the Y component).
	xyz := [3]float64{c.wp[0] * labFnG(l), c.wp[1] * labFnG(m), c.wp[2] * labFnG(n)}
	return encodeExact(matVec(c.toSRGB, xyz))
}

// labFnG is the ISO 32000 8.6.5.5 g(x) function (Lab -> XYZ).
func labFnG(x float64) float64 {
	if x >= 6.0/29.0 {
		return x * x * x
	}
	return (108.0 / 841.0) * (x - 4.0/29.0)
}

// labBaseRange returns the natural-unit sample ranges of a Lab space
// (L over [0,100], a/b over /Range).
func labBaseRange(cal *calSpace) [6]float64 {
	lDef := [6]float64{0, 100, -100, 100, -100, 100}
	if cal != nil {
		lDef[2], lDef[3] = cal.amin, cal.amax
		lDef[4], lDef[5] = cal.bmin, cal.bmax
	}
	return lDef
}

// labBaseToRGB converts 8-bit Lab samples (Indexed palette entries in a Lab
// base space) into display RGB.
func labBaseToRGB(cal *calSpace, lDef [6]float64, lb, ab, bb uint8) rgbColor {
	L := float64(lb) * lDef[1] / 255
	a := lDef[2] + float64(ab)*(lDef[3]-lDef[2])/255
	b := lDef[4] + float64(bb)*(lDef[5]-lDef[4])/255
	if cal != nil {
		return cal.labToRGB(L, a, b)
	}
	return labToRGB(L, a, b)
}

// ---- CIE-based dictionary builders ----

// dictFloats reads a name key as an array of up to n floats.
func (r *renderer) dictFloats(d *syntax.Dict, name string, n int) []float64 {
	arr, ok := r.resolve(d.Get(name)).(syntax.Array)
	if !ok {
		return nil
	}
	out := make([]float64, 0, n)
	for _, item := range arr {
		if v, ok := numOf(r.resolve(item)); ok {
			out = append(out, v)
		}
		if len(out) == n {
			break
		}
	}
	return out
}

// validWP reports whether the white point can be used (pdf.js: XW < 0 ||
// ZW < 0 || YW != 1 is invalid with no fallback).
func validWP(wp []float64) bool {
	return len(wp) == 3 && wp[0] >= 0 && wp[2] >= 0 && wp[1] == 1
}

// calGrayFromDict builds the transform for [/CalGray dict] (ISO 32000
// 8.6.5.2): gamma decode then XYZ = WhitePoint * linear (diagonal matrix).
func (r *renderer) calGrayFromDict(d *syntax.Dict) *calSpace {
	wp := specDefaultWhite
	if w := r.dictFloats(d, "WhitePoint", 3); validWP(w) {
		copy(wp[:], w)
	}
	g := float64(1)
	if gv := r.dictFloats(d, "Gamma", 1); len(gv) == 1 && gv[0] >= 0 {
		g = gv[0]
	}
	// Gray: XYZ = WhitePoint * linear (diagonal white-point matrix; the single
	// channel broadcasts across it).
	return newCalSpace(true, false, wp, [3]float64{g, g, g}, [3]*iccCurve{}, diag3(wp), [4]float64{})
}

// calRGBFromDict builds the transform for [/CalRGB dict] (ISO 32000 8.6.5.3):
// per-channel gamma decode, /Matrix (rows X Y Z) to XYZ, Bradford to D65.
func (r *renderer) calRGBFromDict(d *syntax.Dict) *calSpace {
	wp := specDefaultWhite
	if w := r.dictFloats(d, "WhitePoint", 3); validWP(w) {
		copy(wp[:], w)
	}
	gamma := [3]float64{1, 1, 1}
	if gv := r.dictFloats(d, "Gamma", 3); len(gv) == 3 {
		for i, g := range gv {
			if g >= 0 {
				gamma[i] = g
			}
		}
	}
	// /Matrix rows are [XA YA ZA XB YB ZB XC YC ZC]: columns hold the A/B/C
	// channels (pdf.js X = MXA*A + MXB*B + MXC*C).
	m := identity3()
	if mv := r.dictFloats(d, "Matrix", 9); len(mv) == 9 {
		m = [9]float64{mv[0], mv[3], mv[6], mv[1], mv[4], mv[7], mv[2], mv[5], mv[8]}
	}
	return newCalSpace(false, false, wp, gamma, [3]*iccCurve{}, m, [4]float64{})
}

// calLabFromDict builds the transform for [/Lab dict] (ISO 32000 8.6.5.5);
// /Range defaults to [-100 100 -100 100] and clamps out-of-range components.
func (r *renderer) calLabFromDict(d *syntax.Dict) *calSpace {
	wp := specDefaultWhite
	if w := r.dictFloats(d, "WhitePoint", 3); validWP(w) {
		copy(wp[:], w)
	}
	rng := [4]float64{-100, 100, -100, 100}
	if rv := r.dictFloats(d, "Range", 4); len(rv) == 4 && rv[0] <= rv[1] && rv[2] <= rv[3] {
		copy(rng[:], rv)
	}
	return newCalSpace(false, true, wp, [3]float64{1, 1, 1}, [3]*iccCurve{}, identity3(), rng)
}

func identity3() [9]float64 {
	return [9]float64{1, 0, 0, 0, 1, 0, 0, 0, 1}
}

func diag3(v [3]float64) [9]float64 {
	return [9]float64{v[0], 0, 0, 0, v[1], 0, 0, 0, v[2]}
}

// ---- ICC profile parsing (matrix/TRC subset) ----

// calFromICC parses an ICCBased profile stream into a transform. Only the
// matrix/TRC subset is converted: 'RGB ' profiles with rXYZ/gXYZ/bXYZ and
// rTRC/gTRC/bTRC tags, and 'GRAY' profiles with kTRC; wtpt provides the media
// white point. Other classes (CMYK, LUT A2B, Lab PCS, abstract, device link)
// return ok=false and keep the legacy component-count fallback.
func (r *renderer) calFromICC(stm *syntax.Stream, n int) (cal *calSpace, ok bool) {
	if stm == nil {
		return nil, false
	}
	if r.calCache == nil {
		r.calCache = map[*syntax.Stream]*calSpace{}
	}
	if c, hit := r.calCache[stm]; hit {
		return c, c != nil
	}
	c, good := r.parseICCProfile(stm, n)
	r.calCache[stm] = c // nil caches the fallback decision too
	return c, good
}

// iccMaxProfile bounds the stream read for profile parsing.
const iccMaxProfile = 16 << 20

func (r *renderer) parseICCProfile(stm *syntax.Stream, n int) (*calSpace, bool) {
	if l := int(intOf(r.resolve(stm.Dict.Get("Length")))); l <= 0 || l > iccMaxProfile {
		return nil, false
	}
	return iccProfileToCal(r.pdf.ReadStreamData(stm), n)
}

// iccProfileToCal converts ICC profile bytes into a transform (pure; testable
// without a document). ok=false keeps the legacy component-count fallback.
func iccProfileToCal(data []byte, n int) (*calSpace, bool) {
	if len(data) < 132 || binary.BigEndian.Uint32(data[36:40]) != 0x61637370 { // 'acsp'
		return nil, false
	}
	if size := binary.BigEndian.Uint32(data[0:4]); size < 132 || int(size) > len(data) {
		return nil, false
	}
	deviceSpace := string(data[16:20])
	pcs := string(data[20:24])
	if pcs != "XYZ " {
		return nil, false
	}
	// Tag table: signature, offset, size per entry (ICC v2/v4 layout).
	tagCount := int(binary.BigEndian.Uint32(data[128:132]))
	if tagCount <= 0 || tagCount > 512 || 132+tagCount*12 > len(data) {
		return nil, false
	}
	tags := map[string][2]int{}
	for i := 0; i < tagCount; i++ {
		rec := data[132+i*12:]
		sig := string(rec[0:4])
		off := int(binary.BigEndian.Uint32(rec[4:8]))
		sz := int(binary.BigEndian.Uint32(rec[8:12]))
		if off < 0 || sz < 0 || off+sz > len(data) {
			return nil, false
		}
		if _, dup := tags[sig]; !dup {
			tags[sig] = [2]int{off, sz}
		}
	}
	wpTag, ok := tags["wtpt"]
	if !ok {
		return nil, false
	}
	wp, wpOK := iccXYZ(data[wpTag[0] : wpTag[0]+wpTag[1]])
	if !wpOK {
		return nil, false
	}
	switch deviceSpace {
	case "RGB ":
		if n != 3 {
			return nil, false
		}
		var colorant [3]*[3]float64
		for i, sig := range []string{"rXYZ", "gXYZ", "bXYZ"} {
			t, ok := tags[sig]
			if !ok {
				return nil, false
			}
			v, ok := iccXYZ(data[t[0] : t[0]+t[1]])
			if !ok {
				return nil, false
			}
			colorant[i] = &v
		}
		var trc [3]*iccCurve
		for i, sig := range []string{"rTRC", "gTRC", "bTRC"} {
			t, ok := tags[sig]
			if !ok {
				return nil, false
			}
			c, ok := iccCurveTag(data[t[0] : t[0]+t[1]])
			if !ok {
				return nil, false
			}
			trc[i] = c
		}
		// Matrix rows are XYZ, columns the R/G/B device channels.
		m := [9]float64{colorant[0][0], colorant[1][0], colorant[2][0], colorant[0][1], colorant[1][1], colorant[2][1], colorant[0][2], colorant[1][2], colorant[2][2]}
		return newCalSpace(false, false, wp, [3]float64{1, 1, 1}, trc, m, [4]float64{}), true
	case "GRAY":
		if n != 1 {
			return nil, false
		}
		t, ok := tags["kTRC"]
		if !ok {
			return nil, false
		}
		c, ok := iccCurveTag(data[t[0] : t[0]+t[1]])
		if !ok {
			return nil, false
		}
		return newCalSpace(true, false, wp, [3]float64{1, 1, 1}, [3]*iccCurve{c}, diag3(wp), [4]float64{}), true
	}
	return nil, false
}

// iccXYZ reads an 'XYZ ' tag value (three s15Fixed16 numbers).
func iccXYZ(b []byte) ([3]float64, bool) {
	var out [3]float64
	if len(b) < 12 {
		return out, false
	}
	for i := 0; i < 3; i++ {
		out[i] = float64(int32(binary.BigEndian.Uint32(b[i*4:]))) / 65536
	}
	return out, true
}

// iccCurveTag parses 'curv' (identity / u8Fixed8 gamma / uInt16 table) and
// 'para' (parametric function types 0-4) tags.
func iccCurveTag(b []byte) (*iccCurve, bool) {
	if len(b) < 12 {
		return nil, false
	}
	switch string(b[0:4]) {
	case "curv":
		count := int(binary.BigEndian.Uint32(b[8:12]))
		switch {
		case count == 0:
			return &iccCurve{gamma: 1}, true // identity
		case count == 1:
			if len(b) < 14 {
				return nil, false
			}
			return &iccCurve{gamma: float64(binary.BigEndian.Uint16(b[12:14])) / 256}, true
		case count > 0 && count <= 0x100000 && len(b) >= 12+count*2:
			table := make([]float64, count)
			for i := 0; i < count; i++ {
				table[i] = float64(binary.BigEndian.Uint16(b[12+i*2:])) / 65535
			}
			return &iccCurve{table: table}, true
		}
		return nil, false
	case "para":
		pType := int(binary.BigEndian.Uint16(b[8:10]))
		params := map[int]int{0: 1, 1: 3, 2: 4, 3: 5, 4: 7}[pType]
		if params == 0 || len(b) < 12+params*4 {
			return nil, false
		}
		p := make([]float64, params)
		for i := 0; i < params; i++ {
			p[i] = float64(int32(binary.BigEndian.Uint32(b[12+i*4:]))) / 65536
		}
		return &iccCurve{pType: pType, p: p}, true // pType = ICC function type (0-4)
	}
	return nil, false
}
