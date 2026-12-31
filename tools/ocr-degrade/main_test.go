package main

import (
	"image"
	"image/color"
	"testing"
)

func TestNormalizeAndMetrics(t *testing.T) {
	if got := normalizeText("Hello, World! 2026"); got != "helloworld2026" {
		t.Errorf("normalizeText = %q", got)
	}
	if got := levenshteinRunes([]rune("abc"), []rune("abd")); got != 1 {
		t.Errorf("levenshtein = %d, want 1", got)
	}
	if got := tokenF1("alpha beta gamma", "alpha beta delta"); got <= 0 || got >= 1 {
		t.Errorf("tokenF1 partial overlap = %v, want (0,1)", got)
	}
	if got := tokenF1("same words", "same words"); got != 1 {
		t.Errorf("identical tokenF1 = %v, want 1", got)
	}
}

func TestRotate90(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 2, 1))
	red := color.RGBA{255, 0, 0, 255}
	blue := color.RGBA{0, 0, 255, 255}
	src.Set(0, 0, red)
	src.Set(1, 0, blue)
	dst := rotate90(src, 90)
	if dst.Bounds().Dx() != 1 || dst.Bounds().Dy() != 2 {
		t.Fatalf("rot90 dimensions = %v, want 1x2", dst.Bounds())
	}
	// Clockwise 90: original left pixel (0,0) goes to (0,0); right pixel (1,0) goes to (0,1).
	if got := dst.RGBAAt(0, 0); got.R != 255 || got.B != 0 {
		t.Errorf("rot90 (0,0) = %v, want red", got)
	}
	if got := dst.RGBAAt(0, 1); got.B != 255 || got.R != 0 {
		t.Errorf("rot90 (0,1) = %v, want blue", got)
	}
	if got := rotate90(src, 180); got.Bounds().Dx() != 2 || got.RGBAAt(1, 0).R != 255 {
		t.Errorf("rot180 mismatch: %v", got.Bounds())
	}
}

func TestImageDegradations(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 16, 12))
	for y := 0; y < 12; y++ {
		for x := 0; x < 16; x++ {
			src.SetRGBA(x, y, color.RGBA{uint8(x * 16), uint8(y * 20), 128, 255})
		}
	}
	for name, fn := range map[string]func(*image.RGBA) *image.RGBA{
		"blur": boxBlur, "noise": addNoise, "uneven": unevenLighting,
		"invert": invertRGBA, "watermark": overlayWatermark,
	} {
		got := fn(src)
		if got.Bounds().Dx() != 16 || got.Bounds().Dy() != 12 {
			t.Errorf("%s changed dimensions: %v", name, got.Bounds())
		}
	}
	// Deterministic noise: two calls produce identical output.
	a, b := addNoise(src), addNoise(src)
	for i := range a.Pix {
		if a.Pix[i] != b.Pix[i] {
			t.Fatalf("addNoise not deterministic at %d", i)
		}
	}
	if got := scaleContrast(src, 0.5); got.RGBAAt(15, 0).R >= src.RGBAAt(15, 0).R {
		t.Errorf("contrast scaling did not compress the channel range")
	}
	if got := invertRGBA(src); got.RGBAAt(0, 0).R != 255 || got.RGBAAt(0, 0).G != 255 || got.RGBAAt(0, 0).B != 127 {
		t.Errorf("invertRGBA(0,0) = %v", got.RGBAAt(0, 0))
	}
}

func TestParseDPIs(t *testing.T) {
	got, err := parseDPIs("200,300")
	if err != nil || len(got) != 2 || got[0] != 200 || got[1] != 300 {
		t.Errorf("parseDPIs = %v, %v", got, err)
	}
	if _, err := parseDPIs("abc"); err == nil {
		t.Error("bad dpi accepted")
	}
	if knownArm("bogus") || !knownArm("skew5") {
		t.Error("arm validation mismatch")
	}
}
