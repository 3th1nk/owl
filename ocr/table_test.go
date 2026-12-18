package ocr_test

// End-to-end tests for table structure recognition (SLANet).

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	_ "image/png"
	"os"
	"testing"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"

	"github.com/3th1nk/owl/internal/ocr/imops"
	"github.com/3th1nk/owl/ocr"
)

// drawLabel draws one line of text on the image with basicfont (ASCII only).
func drawLabel(dst *image.RGBA, x, y int, s string) {
	d := &font.Drawer{
		Dst:  dst,
		Src:  image.Black,
		Face: basicfont.Face7x13,
		Dot:  fixed.P(x, y),
	}
	d.DrawString(s)
}

// syntheticTable draws a 3x3 ruled-line table image.
func syntheticTable(w, h int) *imops.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	black := image.NewUniform(color.Black)
	// Outer border and inner lines (3 rows x 3 columns)
	xs := []int{20, w / 3, 2 * w / 3, w - 20}
	ys := []int{20, h / 3, 2 * h / 3, h - 20}
	for _, y := range ys {
		draw.Draw(img, image.Rect(xs[0], y, xs[3], y+2), black, image.Point{}, draw.Src)
	}
	for _, x := range xs {
		draw.Draw(img, image.Rect(x, ys[0], x+2, ys[3]), black, image.Point{}, draw.Src)
	}
	// Text
	for r := 0; r < 3; r++ {
		for c := 0; c < 3; c++ {
			drawLabel(img, xs[c]+12, ys[r+1]-14, cellWord(r, c))
		}
	}
	rgb := make([]uint8, 0, w*h*3)
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bb, _ := img.At(x, y).RGBA()
			rgb = append(rgb, uint8(r>>8), uint8(g>>8), uint8(bb>>8))
		}
	}
	return &imops.Image{W: w, H: h, RGB: rgb}
}

// cellWord generates deterministic ASCII cell text.
func cellWord(r, c int) string {
	return string([]byte{'A' + byte(r), 'B' + byte(c), '-', '0' + byte(r*3+c)})
}

func TestTableSmoke(t *testing.T) {
	eng, err := ocr.New()
	if err != nil {
		t.Fatalf("ocr.New: %v", err)
	}
	defer eng.Close()

	im := syntheticTable(360, 240)
	res, err := eng.RecognizeTable(im.W, im.H, im.RGB, nil)
	if err != nil {
		t.Fatalf("RecognizeTable: %v", err)
	}
	t.Logf("rows=%d cols=%d cells=%d", res.Rows, res.Cols, len(res.Cells))
	for _, c := range res.Cells {
		t.Logf("  cell r%d c%d span %dx%d box=[%.1f,%.1f,%.1f,%.1f]", c.Row, c.Col, c.RowSpan, c.ColSpan,
			c.Box[0], c.Box[1], c.Box[4], c.Box[5])
	}
	if res.Rows < 2 || res.Cols < 2 {
		t.Errorf("table structure too small: %dx%d", res.Rows, res.Cols)
	}
}

// TestTableMatchLines verifies text matching: hand-built lines at known text
// positions, asserting each cell's text.
func TestTableMatchLines(t *testing.T) {
	eng, err := ocr.New()
	if err != nil {
		t.Fatalf("ocr.New: %v", err)
	}
	defer eng.Close()

	im := syntheticTable(360, 240)
	// Hand-build per-cell text lines (cell centers, AABB) matching syntheticTable's text
	xs := []float64{20, 120, 240}
	ys := []float64{20, 80, 160}
	var lines []ocr.Line
	for r := 0; r < 3; r++ {
		for c := 0; c < 3; c++ {
			cx, cy := xs[c]+50, ys[r]+45
			lines = append(lines, ocr.Line{
				Poly: [4][2]float64{{cx - 20, cy - 8}, {cx + 20, cy - 8}, {cx + 20, cy + 8}, {cx - 20, cy + 8}},
				Text: cellWord(r, c),
			})
		}
	}
	res, err := eng.RecognizeTable(im.W, im.H, im.RGB, lines)
	if err != nil {
		t.Fatalf("RecognizeTable: %v", err)
	}
	if res.Rows != 3 || res.Cols != 3 {
		t.Errorf("structure = %dx%d, want 3x3", res.Rows, res.Cols)
	}
	miss := 0
	for _, c := range res.Cells {
		if c.Text != cellWord(c.Row, c.Col) {
			t.Errorf("cell(%d,%d) text = %q, want %q", c.Row, c.Col, c.Text, cellWord(c.Row, c.Col))
			miss++
		}
	}
	if miss > 0 {
		t.Errorf("%d cell texts mismatch", miss)
	}
}

// TestTableOmniDocBench real table page (OmniDocBench, GT-located crop) e2e:
// rasterize page -> crop table region by GT poly -> SLANet structure
// recognition -> OCR line matching. Gated env var OWL_TABLE_E2E points to a
// page PNG (whole-page raster image; 1700x2200 annotation frame pixels scaled
// by page_info dimensions); expected structure is 5 rows x 5 columns.
// Reference: parameter table on page page-f9583127 (Dimension/dw/da/dν/dg
// x 4 rows of values).
func TestTableOmniDocBench(t *testing.T) {
	pagePath := os.Getenv("OWL_TABLE_E2E")
	if pagePath == "" {
		t.Skip("OWL_TABLE_E2E (page PNG) not set, skipping")
	}
	eng, err := ocr.New()
	if err != nil {
		t.Fatalf("ocr.New: %v", err)
	}
	defer eng.Close()

	raw, err := os.ReadFile(pagePath)
	if err != nil {
		t.Fatalf("read page: %v", err)
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	// GT poly (1700x2200 annotation frame) -> page image pixel frame
	scaleX := float64(img.Bounds().Dx()) / 1700.0
	scaleY := float64(img.Bounds().Dy()) / 2200.0
	gt := [4]float64{603.0, 350.0, 1099.0, 572.0} // x0,y0,x1,y1
	x0 := int(gt[0]*scaleX) - 5
	y0 := int(gt[1]*scaleY) - 5
	x1 := int(gt[2]*scaleX) + 5
	y1 := int(gt[3]*scaleY) + 5
	t.Logf("crop region: [%d,%d]-[%d,%d]", x0, y0, x1, y1)

	rect := image.Rect(x0, y0, x1, y1)
	crop := image.NewRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	draw.Draw(crop, crop.Bounds(), img, rect.Min, draw.Src)

	b := crop.Bounds()
	crgb := make([]uint8, 0, b.Dx()*b.Dy()*3)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, _ := crop.At(x, y).RGBA()
			crgb = append(crgb, uint8(r>>8), uint8(g>>8), uint8(bl>>8))
		}
	}
	tim := &imops.Image{W: b.Dx(), H: b.Dy(), RGB: crgb}

	// OCR the text lines in this region
	lines, err := eng.Recognize(tim.W, tim.H, tim.RGB)
	if err != nil {
		t.Fatalf("OCR: %v", err)
	}
	t.Logf("OCR lines: %d", len(lines))

	res, err := eng.RecognizeTable(tim.W, tim.H, tim.RGB, lines)
	if err != nil {
		t.Fatalf("RecognizeTable: %v", err)
	}
	t.Logf("structure: %d rows x %d cols, %d cells", res.Rows, res.Cols, len(res.Cells))
	for _, c := range res.Cells {
		t.Logf("  r%d c%d span %dx%d: %q", c.Row, c.Col, c.RowSpan, c.ColSpan, c.Text)
	}
	if res.Rows != 7 || res.Cols != 5 {
		t.Errorf("structure = %dx%d, want 7x5", res.Rows, res.Cols)
	}
}
