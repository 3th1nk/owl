package owl

// Regression tests for the public RenderPage wrapper (long-tail closing batch
// samples in testdata/pdf; SHAs recorded in testdata/README.md).

import (
	"image"
	"os"
	"testing"
)

func renderPageTest(t *testing.T, name string, page int, opts ...Option) *RenderPageResult {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Skipf("sample unavailable: %v", err)
	}
	res, err := RenderPage(t.Context(), data, page, opts...)
	if err != nil {
		t.Fatalf("%s page %d render: %v", name, page, err)
	}
	return res
}

func nonWhiteCountRGBA(img *image.RGBA) int {
	n := 0
	b := img.Pix
	for i := 0; i+3 < len(b); i += 4 {
		if b[i] != 255 || b[i+1] != 255 || b[i+2] != 255 {
			n++
		}
	}
	return n
}

func TestRenderPageBasic(t *testing.T) {
	res := renderPageTest(t, "testdata/pdf/pdfjs-issue11555-noembedcid.pdf", 1)
	if res.Image == nil || res.Image.Bounds().Empty() {
		t.Fatalf("issue11555 produced no bitmap")
	}
	if nonWhiteCountRGBA(res.Image) == 0 {
		t.Errorf("issue11555 rendered blank")
	}
	if res.PageW <= 0 || res.PageH <= 0 {
		t.Errorf("page pt dimensions invalid: %gx%g", res.PageW, res.PageH)
	}
}

func TestRenderPageBoundaries(t *testing.T) {
	data, err := os.ReadFile("testdata/pdf/pdfjs-issue11555-noembedcid.pdf")
	if err != nil {
		t.Skipf("sample unavailable: %v", err)
	}
	if _, err := RenderPage(t.Context(), data, 0); err == nil {
		t.Errorf("page 0 should be out of range")
	}
	if _, err := RenderPage(t.Context(), data, 2); err == nil {
		t.Errorf("single-page document page 2 should be out of range")
	}
}

func TestRenderPageEmptyInput(t *testing.T) {
	if _, err := RenderPage(t.Context(), nil, 1); err == nil {
		t.Errorf("empty input should return an error")
	}
}

func TestRenderPageEncrypted(t *testing.T) {
	// Standard encrypted sample with empty user password: renders without a password.
	res := renderPageTest(t, "testdata/pdf/pdf-aes.pdf", 1)
	if nonWhiteCountRGBA(res.Image) == 0 {
		t.Errorf("pdf-aes rendered blank")
	}
}

func TestRenderPageDPIOption(t *testing.T) {
	lo := renderPageTest(t, "testdata/pdf/pdfjs-issue11555-noembedcid.pdf", 1, WithRenderDPI(36))
	hi := renderPageTest(t, "testdata/pdf/pdfjs-issue11555-noembedcid.pdf", 1, WithRenderDPI(144))
	if hi.Image.Bounds().Dx() <= lo.Image.Bounds().Dx() {
		t.Errorf("144 DPI output should be wider than 36 DPI: got %dx%d vs %dx%d",
			hi.Image.Bounds().Dx(), hi.Image.Bounds().Dy(), lo.Image.Bounds().Dx(), lo.Image.Bounds().Dy())
	}
	// pt dimensions are independent of DPI (same page).
	if hi.PageW != lo.PageW || hi.PageH != lo.PageH {
		t.Errorf("pt dimensions should be independent of DPI: %gx%g vs %gx%g", hi.PageW, hi.PageH, lo.PageW, lo.PageH)
	}
}
