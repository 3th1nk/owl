package raster

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// Reference values below were produced by an independent numpy implementation
// of the same spec math (spec-literal CalRGB/CalGray/Lab matrices, true
// Bradford adaptation with LMS-domain white ratios -- poppler semantics, not
// pdf.js's simplified XYZ-ratio variant, sRGB D65 (0.9505 1 1.089) target).

func expectRGB(t *testing.T, name string, got rgbColor, want [3]int) {
	t.Helper()
	if int(got.r) != want[0] || int(got.g) != want[1] || int(got.b) != want[2] {
		t.Fatalf("%s: got (%d,%d,%d), want (%d,%d,%d)", name, got.r, got.g, got.b, want[0], want[1], want[2])
	}
}

// TestCalRGB checks the CIE-based RGB transform against reference values:
// spec defaults (identity matrix, D65 white) and a gamma/custom-white case.
func TestCalRGB(t *testing.T) {
	defWP := [3]float64{0.9505, 1.0, 1.0890}
	cal := newCalSpace(false, false, defWP, [3]float64{1, 1, 1}, [3]*iccCurve{}, identity3(), [4]float64{})
	if cal == nil {
		t.Fatal("default white point rejected")
	}
	expectRGB(t, "white", cal.rgbf(1, 1, 1), [3]int{255, 249, 244})
	expectRGB(t, "red", cal.rgbf(1, 0, 0), [3]int{255, 0, 67})
	expectRGB(t, "blue", cal.rgbf(0, 0, 1), [3]int{0, 57, 255})
	expectRGB(t, "mid", cal.rgbf(0.5, 0.5, 0.5), [3]int{204, 183, 180})
	// Gamma 2.2 with a D50 white point.
	cal22 := newCalSpace(false, false, [3]float64{0.9642, 1.0, 0.8249}, [3]float64{2.2, 2.2, 2.2}, [3]*iccCurve{}, identity3(), [4]float64{})
	expectRGB(t, "gamma2.2 mid", cal22.rgbf(0.5, 0.5, 0.5), [3]int{130, 127, 142})
	// 8-bit path agrees with the float path within one LSB of quantization.
	a, b := cal22.rgbf(128.0/255, 128.0/255, 128.0/255), cal22.rgb8(128, 128, 128)
	if abs8(int(a.r), int(b.r)) > 1 || abs8(int(a.g), int(b.g)) > 1 || abs8(int(a.b), int(b.b)) > 1 {
		t.Fatalf("rgb8 deviates from rgbf: %v vs %v", a, b)
	}
	// Invalid white points (negative / YW != 1) reject the transform.
	if newCalSpace(false, false, [3]float64{-1, 1, 1}, [3]float64{1, 1, 1}, [3]*iccCurve{}, identity3(), [4]float64{}) != nil {
		t.Fatal("negative white point accepted")
	}
	if newCalSpace(false, false, [3]float64{0.95, 2, 1}, [3]float64{1, 1, 1}, [3]*iccCurve{}, identity3(), [4]float64{}) != nil {
		t.Fatal("YW=2 white point accepted")
	}
}

// TestCalGray checks the CIE-based gray transform (XYZ = WhitePoint * v^gamma).
func TestCalGray(t *testing.T) {
	defWP := [3]float64{0.9505, 1.0, 1.0890}
	cal := newCalSpace(true, false, defWP, [3]float64{1, 1, 1}, [3]*iccCurve{}, diag3(defWP), [4]float64{})
	expectRGB(t, "gray 0.5", cal.grayf(0.5), [3]int{188, 188, 188})
	cal22 := newCalSpace(true, false, defWP, [3]float64{2.2, 2.2, 2.2}, [3]*iccCurve{}, diag3(defWP), [4]float64{})
	expectRGB(t, "gray 0.5 g2.2", cal22.grayf(0.5), [3]int{128, 128, 128})
	// Calibrated white at full value renders as display white.
	d50 := newCalSpace(true, false, [3]float64{0.9642, 1.0, 0.8249}, [3]float64{2.2, 2.2, 2.2}, [3]*iccCurve{}, diag3([3]float64{0.9642, 1.0, 0.8249}), [4]float64{})
	expectRGB(t, "gray 1.0 g2.2 d50", d50.grayf(1.0), [3]int{255, 255, 255})
}

// TestCalLab checks Lab conversion including /Range clamping.
func TestCalLab(t *testing.T) {
	defWP := [3]float64{0.9505, 1.0, 1.0890}
	cal := newCalSpace(false, true, defWP, [3]float64{1, 1, 1}, [3]*iccCurve{}, identity3(), [4]float64{-100, 100, -100, 100})
	expectRGB(t, "lab white", cal.labToRGB(100, 0, 0), [3]int{255, 255, 255})
	expectRGB(t, "lab 50", cal.labToRGB(50, 0, 0), [3]int{119, 119, 119})
	expectRGB(t, "lab chroma", cal.labToRGB(50, -20, 30), [3]int{102, 127, 66})
	expectRGB(t, "lab clamp a=200", cal.labToRGB(50, 200, 0), [3]int{255, 0, 123})
	d50 := newCalSpace(false, true, [3]float64{0.9642, 1.0, 0.8249}, [3]float64{1, 1, 1}, [3]*iccCurve{}, identity3(), [4]float64{-100, 100, -100, 100})
	expectRGB(t, "lab d50 60,20,-40", d50.labToRGB(60, 20, -40), [3]int{151, 134, 216})
}

// iccTag is one synthetic ICC tag entry.
type iccTag struct {
	sig  string
	data []byte
}

// assembleICC lays out a minimal v2 profile: 128-byte header, tag count,
// 12-byte tag records, then payloads. Payload offsets are computed after the
// tag list is known (body follows the record table).
func assembleICC(deviceSpace string, tags []iccTag) []byte {
	bodyStart := 128 + 4 + len(tags)*12
	hdr := make([]byte, 128)
	binary.BigEndian.PutUint32(hdr[0:4], uint32(bodyStart))
	copy(hdr[12:16], "mntr")
	copy(hdr[16:20], deviceSpace)
	copy(hdr[20:24], "XYZ ")
	binary.BigEndian.PutUint32(hdr[36:40], 0x61637370) // 'acsp'
	table := make([]byte, 4, 4+len(tags)*12)
	binary.BigEndian.PutUint32(table[0:4], uint32(len(tags)))
	var body []byte
	off := bodyStart
	for _, tg := range tags {
		row := make([]byte, 12)
		copy(row[0:4], tg.sig)
		binary.BigEndian.PutUint32(row[4:8], uint32(off))
		binary.BigEndian.PutUint32(row[8:12], uint32(len(tg.data)))
		table = append(table, row...)
		body = append(body, tg.data...)
		off += len(tg.data)
	}
	return append(append(hdr, table...), body...)
}

func xyzTag(v [3]float64) []byte {
	b := make([]byte, 12)
	for i := 0; i < 3; i++ {
		binary.BigEndian.PutUint32(b[i*4:], uint32(int32(v[i]*65536)))
	}
	return b
}

func gammaCurvTag(g float64) []byte {
	b := make([]byte, 14)
	copy(b[0:4], "curv")
	binary.BigEndian.PutUint32(b[8:12], 1)
	binary.BigEndian.PutUint16(b[12:14], uint16(g*256))
	return b
}

// buildTestICC constructs a minimal v2 ICC profile with the given tag set for
// unit-testing the matrix/TRC parser.
func buildTestICC(deviceSpace string, n int, wtpt [3]float64, primaries [3][3]float64, gamma float64) []byte {
	tags := []iccTag{{sig: "desc", data: []byte("test")}}
	if deviceSpace == "RGB " {
		tags = append(tags,
			iccTag{"rXYZ", xyzTag(primaries[0])},
			iccTag{"gXYZ", xyzTag(primaries[1])},
			iccTag{"bXYZ", xyzTag(primaries[2])},
			iccTag{"rTRC", gammaCurvTag(gamma)},
			iccTag{"gTRC", gammaCurvTag(gamma)},
			iccTag{"bTRC", gammaCurvTag(gamma)},
		)
	} else {
		tags = append(tags, iccTag{"kTRC", gammaCurvTag(gamma)})
	}
	tags = append(tags, iccTag{"wtpt", xyzTag(wtpt)})
	return assembleICC(deviceSpace, tags)
}

// TestICCRGBProfile checks matrix/TRC profile parsing and conversion with the
// sRGB primaries (D50-adapted) and a gamma-2.0 curve.
func TestICCRGBProfile(t *testing.T) {
	primaries := [3][3]float64{
		{0.4360747, 0.2225045, 0.0139322}, // rXYZ
		{0.3850649, 0.7168786, 0.0971045}, // gXYZ
		{0.1430804, 0.0606169, 0.7141733}, // bXYZ
	}
	prof := buildTestICC("RGB ", 3, [3]float64{0.9642, 1.0, 0.8249}, primaries, 2.0)
	cal, ok := iccProfileToCal(prof, 3)
	if !ok || cal == nil {
		t.Fatal("profile rejected")
	}
	expectRGB(t, "icc red", cal.rgbf(1, 0, 0), [3]int{255, 0, 0})
	expectRGB(t, "icc green", cal.rgbf(0, 1, 0), [3]int{0, 255, 0})
	expectRGB(t, "icc white", cal.rgbf(1, 1, 1), [3]int{255, 255, 255})
	expectRGB(t, "icc quarter", cal.rgbf(0.25, 0.25, 0.25), [3]int{71, 71, 71})
	// 8-bit LUT path stays within one LSB of the exact path.
	a, b := cal.rgbf(64.0/255, 64.0/255, 64.0/255), cal.rgb8(64, 64, 64)
	if abs8(int(a.r), int(b.r)) > 1 || abs8(int(a.g), int(b.g)) > 1 || abs8(int(a.b), int(b.b)) > 1 {
		t.Fatalf("rgb8 deviates from rgbf: %v vs %v", a, b)
	}
	// N mismatch rejects the profile.
	if _, ok := iccProfileToCal(prof, 4); ok {
		t.Fatal("RGB profile accepted for N=4")
	}
}

func abs8(a, b int) int {
	if a > b {
		return a - b
	}
	return b - a
}

// TestICCGrayProfile checks a 'GRAY' profile with kTRC.
func TestICCGrayProfile(t *testing.T) {
	prof := buildTestICC("GRAY", 1, [3]float64{0.9642, 1.0, 0.8249}, [3][3]float64{}, 2.0)
	cal, ok := iccProfileToCal(prof, 1)
	if !ok || cal == nil {
		t.Fatal("profile rejected")
	}
	expectRGB(t, "iccgray 0.25", cal.grayf(0.25), [3]int{71, 71, 71})
	expectRGB(t, "iccgray 1.0", cal.grayf(1.0), [3]int{255, 255, 255})
	if _, ok := iccProfileToCal(prof, 3); ok {
		t.Fatal("GRAY profile accepted for N=3")
	}
}

// TestICCParaCurve checks a 'para' function type 3 curve (the sRGB-like
// parametric function with a linear toe) end to end.
func TestICCParaCurve(t *testing.T) {
	fixed := func(v float64) uint32 { return uint32(int32(v * 65536)) }
	g, a := 2.4, 1/1.055
	b, c, d := 0.05213270141245882, 0.055, 0.04045
	primaries := [3][3]float64{
		{0.4360747, 0.2225045, 0.0139322}, // rXYZ
		{0.3850649, 0.7168786, 0.0971045}, // gXYZ
		{0.1430804, 0.0606169, 0.7141733}, // bXYZ
	}
	para := make([]byte, 12+4*5)
	copy(para[0:4], "para")
	binary.BigEndian.PutUint16(para[8:10], 3) // ICC function type 3
	for i, v := range []float64{g, a, b, c, d} {
		binary.BigEndian.PutUint32(para[12+i*4:], fixed(v))
	}
	prof := assembleICC("RGB ", []iccTag{
		{"rXYZ", xyzTag(primaries[0])},
		{"gXYZ", xyzTag(primaries[1])},
		{"bXYZ", xyzTag(primaries[2])},
		{"rTRC", para},
		{"gTRC", para},
		{"bTRC", para},
		{"wtpt", xyzTag([3]float64{0.9642, 1.0, 0.8249})},
	})

	cal, ok := iccProfileToCal(prof, 3)
	if !ok || cal == nil {
		t.Fatal("profile rejected")
	}
	expectRGB(t, "para3 mid", cal.rgbf(0.30, 0.30, 0.30), [3]int{76, 76, 77})
	expectRGB(t, "para3 zero", cal.rgbf(0, 0, 0), [3]int{0, 0, 0})
	expectRGB(t, "para3 one", cal.rgbf(1, 1, 1), [3]int{255, 255, 255})
}

// TestICCTableCurve checks a 'curv' table with linear interpolation
// (3-entry table [0, 0.5, 1.0] evaluated at 100/255 -> 168 gray).
func TestICCTableCurve(t *testing.T) {
	curv := make([]byte, 12+3*2)
	copy(curv[0:4], "curv")
	binary.BigEndian.PutUint32(curv[8:12], 3)
	for i, v := range []float64{0, 0.5, 1.0} {
		binary.BigEndian.PutUint16(curv[12+i*2:], uint16(v*65535))
	}
	prof := assembleICC("GRAY", []iccTag{
		{"kTRC", curv},
		{"wtpt", xyzTag([3]float64{0.9505, 1.0, 1.0890})},
	})

	cal, ok := iccProfileToCal(prof, 1)
	if !ok || cal == nil {
		t.Fatal("profile rejected")
	}
	expectRGB(t, "table 100/255", cal.grayf(100.0/255), [3]int{168, 168, 168})
}

// TestICCRejects checks malformed profile bytes keep the legacy fallback.
func TestICCRejects(t *testing.T) {
	if _, ok := iccProfileToCal([]byte("short"), 3); ok {
		t.Fatal("short profile accepted")
	}
	prof := buildTestICC("RGB ", 3, [3]float64{0.9642, 1.0, 0.8249}, [3][3]float64{
		{0.4360747, 0.3850649, 0.1430804}, {0.2225045, 0.7168786, 0.0606169}, {0.0139322, 0.0971045, 0.7141733},
	}, 2.2)
	badSig := append([]byte(nil), prof...)
	badSig[36] = 'X'
	if _, ok := iccProfileToCal(badSig, 3); ok {
		t.Fatal("bad acsp signature accepted")
	}
	// A CMYK-profile-shaped header (device space CMYK) is not matrix/TRC.
	cmyk := append([]byte(nil), prof...)
	copy(cmyk[16:20], "CMYK")
	if _, ok := iccProfileToCal(cmyk, 4); ok {
		t.Fatal("CMYK device space accepted")
	}
}

// TestIndexedLabBase checks Indexed palette entries in a Lab base space:
// 8-bit samples map to L over [0,100] and a/b over /Range (pdf.js LabCS
// getRgbBuffer convention), then convert through the calibrated path.
func TestIndexedLabBase(t *testing.T) {
	defWP := [3]float64{0.9505, 1.0, 1.0890}
	cal := newCalSpace(false, true, defWP, [3]float64{1, 1, 1}, [3]*iccCurve{}, identity3(), [4]float64{-100, 100, -100, 100})
	lDef := labBaseRange(cal)
	cases := map[[3]uint8][3]int{
		{180, 130, 40}:  {0, 179, 255},
		{90, 60, 200}:   {0, 100, 0},
		{220, 150, 90}:  {222, 207, 255},
		{255, 255, 255}: {255, 147, 49},
	}
	for bytes, want := range cases {
		got := labBaseToRGB(cal, lDef, bytes[0], bytes[1], bytes[2])
		expectRGB(t, "indexed lab", got, want)
	}
}

// TestRenderCalibratedColor locks the end-to-end calibrated rendering path:
// a CalRGB fill and an ICCBased flat image must come out in Bradford-adapted
// sRGB (reference values from the independent numpy implementation).
func TestRenderCalibratedColor(t *testing.T) {
	// 1) CalRGB fill (gamma 2.2, spec default white point).
	content := "/CS0 cs 0.5 0.25 0.75 sc 10 10 80 80 re f\n"
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << /ColorSpace << /CS0 [/CalRGB << /WhitePoint [0.9505 1.0 1.0890] /Gamma [2.2 2.2 2.2] >>] >> >> /Contents 4 0 R >>"),
		4: streamBody("", []byte(content)),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	want := [3]int{163, 0, 198}
	for _, pt := range [][2]int{{50, 50}, {30, 30}} {
		c := px(pg, pt[0], pt[1])
		if [3]int{int(c.R), int(c.G), int(c.B)} != want {
			t.Fatalf("calrgb fill at %v: got (%d,%d,%d), want %v", pt, c.R, c.G, c.B, want)
		}
	}

	// 2) ICCBased flat image (sRGB primaries, D50 wtpt, gamma 2.0 curve);
	// a 3x1 image of 0.5-gray triplets drawn over most of the page.
	primaries := [3][3]float64{
		{0.4360747, 0.2225045, 0.0139322},
		{0.3850649, 0.7168786, 0.0971045},
		{0.1430804, 0.0606169, 0.7141733},
	}
	profile := buildTestICC("RGB ", 3, [3]float64{0.9642, 1.0, 0.8249}, primaries, 2.0)
	imageData := bytes.Repeat([]byte{128, 128, 128}, 9) // 3x1 pixels, 8bpc RGB
	objs2 := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << /ColorSpace << /CS1 [/ICCBased 5 0 R] >> /XObject << /Im0 6 0 R >> >> /Contents 4 0 R >>"),
		4: streamBody("", []byte("q 90 0 0 30 5 5 cm /Im0 Do Q\n")),
		5: streamBody("/N 3", profile),
		6: streamBody("/Type /XObject /Subtype /Image /Width 3 /Height 1 /ColorSpace /CS1 /BitsPerComponent 8", imageData),
	}
	pg2, _ := renderTestPDF(t, objs2, 72)
	iccWant := [3]int{137, 137, 137}
	for _, pt := range [][2]int{{50, 80}, {20, 70}} {
		c := px(pg2, pt[0], pt[1])
		// The 8-bit image path encodes through a 4096-entry LUT: allow +-1 LSB.
		if abs8(int(c.R), iccWant[0]) > 1 || abs8(int(c.G), iccWant[1]) > 1 || abs8(int(c.B), iccWant[2]) > 1 {
			t.Fatalf("icc image at %v: got (%d,%d,%d), want %v", pt, c.R, c.G, c.B, iccWant)
		}
	}
}
