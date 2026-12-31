package pipeline_test

import (
	"math"
	"testing"

	"github.com/3th1nk/owl/internal/ocr/imops"
	"github.com/3th1nk/owl/internal/ocr/pipeline"
)

func solidImage(w, h int, r, g, b uint8) *imops.Image {
	im := &imops.Image{W: w, H: h, RGB: make([]uint8, w*h*3)}
	for i := 0; i < w*h; i++ {
		im.RGB[i*3] = r
		im.RGB[i*3+1] = g
		im.RGB[i*3+2] = b
	}
	return im
}

func defaultDetParams() pipeline.DetPreprocessParams {
	return pipeline.DetPreprocessParams{
		LimitSideLen: pipeline.DET_LIMIT,
		LimitType:    "min",
		MaxSideLimit: pipeline.DET_MAX_SIDE,
		Mean:         [3]float64{0.485, 0.456, 0.406},
		Std:          [3]float64{0.229, 0.224, 0.225},
	}
}

func closeF32(a, b float32) bool {
	return math.Abs(float64(a-b)) < 1e-5
}

func TestDetPreprocessDefaultMin(t *testing.T) {
	im := solidImage(100, 40, 200, 100, 50)
	in, err := pipeline.DetPreprocess(im, defaultDetParams())
	if err != nil {
		t.Fatal(err)
	}
	// min side 40 < 64 -> ratio 64/40 = 1.6 -> 100*1.6=160 x 40*1.6=64.
	if in.W != 160 || in.H != 64 || in.SrcW != 100 || in.SrcH != 40 {
		t.Fatalf("got %dx%d src %dx%d, want 160x64 src 100x40", in.W, in.H, in.SrcW, in.SrcH)
	}
	if in.RatioW != 1.6 || in.RatioH != 1.6 {
		t.Fatalf("ratios %v/%v, want 1.6/1.6", in.RatioW, in.RatioH)
	}
	want := [3]float32{
		(200.0/255.0 - 0.485) / 0.229,
		(100.0/255.0 - 0.456) / 0.224,
		(50.0/255.0 - 0.406) / 0.225,
	}
	for i := 0; i < len(in.Data); i += 3 {
		for c := 0; c < 3; c++ {
			if !closeF32(in.Data[i+c], want[c]) {
				t.Fatalf("pixel %d ch %d = %v, want %v", i/3, c, in.Data[i+c], want[c])
			}
		}
	}
}

func TestDetPreprocessMaxLimitAndNormalize(t *testing.T) {
	p := pipeline.DetPreprocessParams{
		LimitSideLen: 100,
		LimitType:    "max",
		MaxSideLimit: 4000,
		Mean:         [3]float64{1, 2, 3},
		Std:          [3]float64{2, 4, 5},
	}
	im := solidImage(300, 80, 255, 128, 0)
	in, err := pipeline.DetPreprocess(im, p)
	if err != nil {
		t.Fatal(err)
	}
	// max side 300 > 100 -> ratio 1/3 -> 26.67x100 -> rounded to 32 (26/32=.8125) x 96 (100/32=3.125).
	if in.W != 96 || in.H != 32 {
		t.Fatalf("got %dx%d, want 96x32", in.W, in.H)
	}
	want := [3]float32{
		(float32(255)/255 - 1) / 2,
		(float32(128)/255 - 2) / 4,
		(float32(0)/255 - 3) / 5,
	}
	for i := 0; i < len(in.Data); i += 3 {
		for c := 0; c < 3; c++ {
			if !closeF32(in.Data[i+c], want[c]) {
				t.Fatalf("pixel %d ch %d = %v, want %v", i/3, c, in.Data[i+c], want[c])
			}
		}
	}
}

func TestDetPreprocessMaxNoResize(t *testing.T) {
	p := defaultDetParams()
	p.LimitType = "max"
	p.LimitSideLen = 1000
	// 80x300 stays 1:1; 80/32=2.5 rounds half-even to 2 (64), 300/32=9.375 -> 9 (288).
	in, err := pipeline.DetPreprocess(solidImage(300, 80, 10, 20, 30), p)
	if err != nil {
		t.Fatal(err)
	}
	if in.W != 288 || in.H != 64 {
		t.Fatalf("got %dx%d, want 288x64", in.W, in.H)
	}
}

func TestDetPreprocessMinNoResize(t *testing.T) {
	p := defaultDetParams()
	// min side 96 >= 64 stays 1:1; 304/32=9.5 rounds half-even to 10 (320).
	in, err := pipeline.DetPreprocess(solidImage(304, 96, 10, 20, 30), p)
	if err != nil {
		t.Fatal(err)
	}
	if in.W != 320 || in.H != 96 {
		t.Fatalf("got %dx%d, want 320x96", in.W, in.H)
	}
}

func TestDetPreprocessMaxSideLimitAndFloor(t *testing.T) {
	cases := []struct {
		name     string
		w, h     int
		wantW    int
		wantH    int
		wantSrcW int
		wantSrcH int
	}{
		// 1x1000 -> ratio 64 -> 64x64000 clamped by max_side_limit 4000 -> 4x4000 -> 32x4000.
		{"wide", 1000, 1, 4000, 32, 1000, 1},
		// 1000x1 -> ratio 64 -> 4000x4 -> 4000x32.
		{"tall", 1, 1000, 32, 4000, 1, 1000},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in, err := pipeline.DetPreprocess(solidImage(c.w, c.h, 1, 2, 3), defaultDetParams())
			if err != nil {
				t.Fatal(err)
			}
			if in.W != c.wantW || in.H != c.wantH || in.SrcW != c.wantSrcW || in.SrcH != c.wantSrcH {
				t.Fatalf("got %dx%d src %dx%d, want %dx%d src %dx%d",
					in.W, in.H, in.SrcW, in.SrcH, c.wantW, c.wantH, c.wantSrcW, c.wantSrcH)
			}
		})
	}
}

func TestDetPreprocessCustomMaxSideLimit(t *testing.T) {
	p := defaultDetParams()
	p.MaxSideLimit = 256
	in, err := pipeline.DetPreprocess(solidImage(400, 100, 0, 0, 0), p)
	if err != nil {
		t.Fatal(err)
	}
	// min side 100 >= 64 keeps 1:1 (400x100); the 256 long-side cap scales both
	// sides by 0.64 -> 256x64.
	if in.W != 256 || in.H != 64 {
		t.Fatalf("got %dx%d, want 256x64", in.W, in.H)
	}
}

func TestDetPreprocessSmallImagePadding(t *testing.T) {
	in, err := pipeline.DetPreprocess(solidImage(20, 10, 1, 2, 3), defaultDetParams())
	if err != nil {
		t.Fatal(err)
	}
	// 10+20 < 64 -> padded to 32x32, then min limit 64 doubles to 64x64.
	if in.W != 64 || in.H != 64 || in.SrcW != 32 || in.SrcH != 32 {
		t.Fatalf("got %dx%d src %dx%d, want 64x64 src 32x32", in.W, in.H, in.SrcW, in.SrcH)
	}
}

func TestDetPreprocessIntoMatchesDetPreprocess(t *testing.T) {
	cases := []struct {
		name string
		w, h int
		p    pipeline.DetPreprocessParams
	}{
		{"default", 100, 40, defaultDetParams()},
		{"max", 300, 80, func() pipeline.DetPreprocessParams {
			p := defaultDetParams()
			p.LimitType = "max"
			p.LimitSideLen = 100
			p.Mean = [3]float64{1, 2, 3}
			p.Std = [3]float64{2, 4, 5}
			return p
		}()},
		{"small padding", 20, 10, defaultDetParams()},
		{"extreme wide", 1000, 1, defaultDetParams()},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			im := solidImage(c.w, c.h, 200, 100, 50)
			want, err := pipeline.DetPreprocess(im, c.p)
			if err != nil {
				t.Fatal(err)
			}
			w, h, err := pipeline.DetPreprocessSize(im, c.p)
			if err != nil {
				t.Fatal(err)
			}
			if w != want.W || h != want.H {
				t.Fatalf("size %dx%d, want %dx%d", w, h, want.W, want.H)
			}
			dst := make([]float32, w*h*3)
			for i := range dst {
				dst[i] = 42
			}
			got, err := pipeline.DetPreprocessInto(dst, im, c.p)
			if err != nil {
				t.Fatal(err)
			}
			if got.W != want.W || got.H != want.H || got.SrcW != want.SrcW || got.SrcH != want.SrcH ||
				got.RatioW != want.RatioW || got.RatioH != want.RatioH {
				t.Fatalf("metadata %+v, want %+v", got, want)
			}
			for i := range want.Data {
				if got.Data[i] != want.Data[i] {
					t.Fatalf("data differs at %d: got %v, want %v", i, got.Data[i], want.Data[i])
				}
			}
			if _, err := pipeline.DetPreprocessInto(make([]float32, len(dst)-1), im, c.p); err == nil {
				t.Fatal("short destination should return an error")
			}
		})
	}
}

func TestDetPreprocessInvalidLimitType(t *testing.T) {
	p := defaultDetParams()
	p.LimitType = "bogus"
	if _, err := pipeline.DetPreprocess(solidImage(100, 40, 0, 0, 0), p); err == nil {
		t.Fatal("invalid limit type should return an error")
	}
}
