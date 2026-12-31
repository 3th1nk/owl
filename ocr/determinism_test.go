package ocr_test

// Determinism round test: gobackend's arm64 SME assembly kernels on
// darwin/arm64 + GOEXPERIMENT=simd once had output nondeterminism
// (gomlx/compute#108: under contention a worker exited early and returned an
// unwritten buffer, which deeper conv layers amplified into full-frame errors).
// This test runs the full pipeline (det/cls/rec) for 10 rounds on a synthetic
// page with embedded weights and compares output across rounds:
//   - Fixed upstream in v0.1.42 (#109) and re-verified on the fixed version
//     (2026-12-14, without GOMLX_GO_SIMD_SME=false); the deployment-side env
//     var was removed;
//   - Kept as an **upstream regression alarm**: if a future compute version
//     fails randomly again, that signals a recurrence of the same defect family;
//     inspect upstream changes and consider reintroducing the deployment workaround.
// Note: after the upstream fix, a single Conv still has ~9e-7 F32 ULP variance
// (FMA accumulation order differs between FMOPA/NEON mixed execution; upstream
// explicitly accepts this). The pipeline argmax criterion is unaffected, but if
// the byte-identical assertion fails in the future, first distinguish ULP-level
// from corruption-level differences.

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"os"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"

	"github.com/3th1nk/owl"
	"github.com/3th1nk/owl/ocr"
)

func TestDeterminismRounds(t *testing.T) {
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" &&
		ocr.Capabilities().SIMD && os.Getenv("GOMLX_GO_SIMD_SME") != "false" {
		t.Log("darwin/arm64 + SIMD with SME enabled: a failure here is a gomlx/compute#108 defect alarm; after setting GOMLX_GO_SIMD_SME=false a rerun should pass reliably")
	}
	eng, err := ocr.New()
	if err != nil {
		t.Fatalf("ocr.New: %v", err)
	}
	defer eng.Close()

	w, h := 320, 120
	rgb := syntheticPage(w, h)
	// Non-SIMD builds have no SME defect; 3 rounds guard against regressions;
	// the full 10-round criterion is reserved for SIMD builds.
	rounds := 10
	if !ocr.Capabilities().SIMD {
		rounds = 3
	}
	var sig0 string
	for round := 1; round <= rounds; round++ {
		lines, err := eng.RecognizePage(nil, w, h, rgb)
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		sig := signature(lines)
		if round == 1 {
			if len(lines) == 0 {
				t.Fatalf("no text lines detected on synthetic page, pipeline did not actually run, test is ineffective")
			}
			sig0 = sig
			continue
		}
		if sig != sig0 {
			t.Fatalf("round %d output differs from round 1 (nondeterministic gomlx execution):\n--- round 1 ---\n%s--- round %d ---\n%s", round, sig0, round, sig)
		}
	}
}

// syntheticPage renders three lines of black text on white (bitmap font; realistic text shapes ensure DBNet detection).
func syntheticPage(w, h int) []uint8 {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.White}, image.Point{}, draw.Src)
	d := &font.Drawer{Dst: img, Src: image.Black, Face: basicfont.Face7x13}
	rows := []string{
		"OWL OCR DETERMINISM CHECK 0123",
		"THE QUICK BROWN FOX JS 456789",
		"PACK MY BOX WITH GOOD OLD RGB",
	}
	for i, s := range rows {
		d.Dot = fixed.P(16, 24+i*34)
		d.DrawString(s)
	}
	return rgbaToRGB(img)
}

func rgbaToRGB(img *image.RGBA) []uint8 {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	out := make([]uint8, w*h*3)
	for y := 0; y < h; y++ {
		row := img.Pix[y*img.Stride : y*img.Stride+w*4]
		for x := 0; x < w; x++ {
			copy(out[(y*w+x)*3:(y*w+x)*3+3], row[x*4:x*4+3])
		}
	}
	return out
}

func signature(lines []owl.OCRLine) string {
	var b strings.Builder
	for _, ln := range lines {
		fmt.Fprintf(&b, "%v %q\n", ln.Poly, ln.Text)
	}
	return b.String()
}
