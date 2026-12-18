package ocr

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// Rotated table PoC: same table crop, as-is (rotated 90 degrees on the page)
// vs upright, comparing SLANet structure.
func TestRotatedTablePoC(t *testing.T) {
	e, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	run := func(name, path string) {
		f, err := os.Open(path)
		if err != nil {
			t.Skip("no sample image")
		}
		defer f.Close()
		src, err := png.Decode(f)
		if err != nil {
			t.Fatal(err)
		}
		b := src.Bounds()
		w, h := b.Dx(), b.Dy()
		rgb := make([]uint8, w*h*3)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				r, g, bb, _ := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
				rgb[(y*w+x)*3] = uint8(r >> 8)
				rgb[(y*w+x)*3+1] = uint8(g >> 8)
				rgb[(y*w+x)*3+2] = uint8(bb >> 8)
			}
		}
		res, err := e.RecognizeTable(w, h, rgb, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		nonEmpty := 0
		for _, c := range res.Cells {
			if c.Text != "" {
				nonEmpty++
			}
		}
		t.Logf("%s: rows=%d cols=%d cells=%d non-empty=%d", name, res.Rows, res.Cols, len(res.Cells), nonEmpty)
	}
	dir := os.Getenv("OWL_ROT_TABLE_DIR")
	if dir == "" {
		t.Skip("set OWL_ROT_TABLE_DIR to a sample directory containing 7_crop.png and 7_upright.png")
	}
	run("as-is (rotated content)", filepath.Join(dir, "7_crop.png"))
	run("after uprighting", filepath.Join(dir, "7_upright.png"))
}

// Pure math guard for rotation transforms: a 3-wide x 2-high marker image
// (pixel value = y*3+x+1) and a known line box; rotate clockwise and
// counterclockwise once each and assert pixel and coordinate mapping.
func TestRotTransforms(t *testing.T) {
	cw, ch := 3, 2
	src := make([]uint8, cw*ch*3)
	for y := 0; y < ch; y++ {
		for x := 0; x < cw; x++ {
			v := uint8(y*cw + x + 1)
			src[(y*cw+x)*3], src[(y*cw+x)*3+1], src[(y*cw+x)*3+2] = v, v, v
		}
	}
	lines := []Line{{Poly: [4][2]float64{{0, 0}, {2, 0}, {2, 1}, {0, 1}}}}

	// Clockwise: a b c / d e f -> d a / e b / f c (new width = old height 2, new height = old width 3)
	rc, rw, rh := rotCrop(src, cw, ch, true)
	if rw != 2 || rh != 3 {
		t.Fatalf("clockwise new size (%d,%d), want (2,3)", rw, rh)
	}
	for x := 0; x < cw; x++ {
		for y := 0; y < ch; y++ {
			want := uint8(y*cw + x + 1)
			got := rc[(x*rw+(ch-1-y))*3]
			if got != want {
				t.Fatalf("clockwise pixel (%d,%d)=%d, want %d", x, ch-1-y, got, want)
			}
		}
	}
	rl := rotLines(lines, cw, ch, true)
	if rl[0].Poly[0] != [2]float64{float64(ch) - 1, 0} { // (0,0) -> (old height-1, 0)
		t.Fatalf("clockwise line box (0,0) -> %v", rl[0].Poly[0])
	}

	// Counterclockwise: a b c / d e f -> c f / b e / a d
	rc2, rw2, rh2 := rotCrop(src, cw, ch, false)
	if rw2 != 2 || rh2 != 3 {
		t.Fatalf("counterclockwise new size (%d,%d), want (2,3)", rw2, rh2)
	}
	for x := 0; x < cw; x++ {
		for y := 0; y < ch; y++ {
			want := uint8(y*cw + x + 1)
			got := rc2[((cw-1-x)*rw2+y)*3]
			if got != want {
				t.Fatalf("counterclockwise pixel (%d,%d)=%d, want %d", cw-1-x, y, got, want)
			}
		}
	}
	rl2 := rotLines(lines, cw, ch, false)
	if rl2[0].Poly[0] != [2]float64{0, float64(cw) - 1} { // (0,0) -> (0, old width-1)
		t.Fatalf("counterclockwise line box (0,0) -> %v", rl2[0].Poly[0])
	}
}
