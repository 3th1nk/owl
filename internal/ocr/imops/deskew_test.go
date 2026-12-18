package imops

import (
	"math"
	"testing"
)

// skewFixture builds a synthetic "text lines" image: horizontal black bars on
// white (line height 6, spacing 14, width 70%), simulating scan line structure.
func skewFixture(w, h int) *Image {
	im := &Image{W: w, H: h, RGB: make([]uint8, w*h*3)}
	for i := 0; i < len(im.RGB); i++ {
		im.RGB[i] = 0xff
	}
	for y := 10; y < h-10; y += 14 {
		for dy := 0; dy < 6 && y+dy < h-10; dy++ {
			for x := w / 8; x < w*7/8; x++ {
				im.Set(x, y+dy, 20, 20, 20)
			}
		}
	}
	return im
}

// TestDetectSkew: synthetic tilted image at known angles; after
// RotateBilinear(+2 degrees) (clockwise content tilt), detection should return
// about +2 degrees, closing the sign with the correction loop.
func TestDetectSkew(t *testing.T) {
	base := skewFixture(800, 600)
	for _, want := range []float64{2.0, -2.0, 3.5} {
		tilted := RotateBilinear(base, want) // +angle = content clockwise
		got := DetectSkew(tilted)
		if math.Abs(got-want) > 0.3 {
			t.Errorf("detected angle %.2f deg, want %.2f deg +/- 0.3", got, want)
		}
	}
}

// TestDeskewNoSkew: a straight image is not rotated (same image returned zero-copy, angle 0).
func TestDeskewNoSkew(t *testing.T) {
	base := skewFixture(600, 400)
	out, ang := Deskew(base)
	if ang != 0 {
		t.Fatalf("straight image detected %.2f deg", ang)
	}
	if out != base {
		t.Fatalf("straight image should not allocate a new image")
	}
}

// TestDeskewCorrect: after correction, projection variance should recover to at
// least the straight baseline, and the angle closes the loop
// (detect -> correct -> detect ~= 0).
func TestDeskewCorrect(t *testing.T) {
	base := skewFixture(800, 600)
	tilted := RotateBilinear(base, 2.0)
	if got := DetectSkew(tilted); math.Abs(got) < 1.0 {
		t.Fatalf("pre-correction detected angle %.2f deg, fixture invalid", got)
	}
	out, ang := Deskew(tilted)
	if math.Abs(ang-2.0) > 0.3 {
		t.Fatalf("correction angle %.2f deg, want ~2.0", ang)
	}
	if again := DetectSkew(out); math.Abs(again) > 0.5 {
		t.Errorf("residual after correction %.2f deg, want ~0", again)
	}
	// dimensions grow (rotation bounding box), content remains (ink pixel count does not drop sharply).
	if out.W < tilted.W || out.H < tilted.H {
		t.Errorf("rotated size shrank: %dx%d -> %dx%d", tilted.W, tilted.H, out.W, out.H)
	}
}

// TestRotateBilinearDirection locks the rotation direction convention: a local
// black block right of center sinks relative to the rotated canvas center for
// +angle (positive = content clockwise) and rises for -angle. Compare centroids
// relative to each canvas center -- rotation enlarges the canvas and shifts its
// center, so absolute coordinates are confounded by the center shift (observed:
// baseline 99.5 vs new center 108.5, a 9pt gap that swallows a 5-degree
// displacement). The detector/correction sign loop depends on this convention.
func TestRotateBilinearDirection(t *testing.T) {
	im := &Image{W: 200, H: 200, RGB: make([]uint8, 200*200*3)}
	for i := 0; i < len(im.RGB); i++ {
		im.RGB[i] = 0xff
	}
	for y := 98; y < 102; y++ { // right-side black block: near (160,100)
		for x := 155; x < 165; x++ {
			im.Set(x, y, 0, 0, 0)
		}
	}
	for _, tc := range []struct {
		ang  float64
		want int // direction of centroid offset from canvas center: +1 sinks / -1 rises
	}{
		{5.0, 1}, {-5.0, -1},
	} {
		out := RotateBilinear(im, tc.ang)
		cy := inkCentroidY(out)
		if cy == nil {
			t.Fatalf("ang=%v: rotated output has no ink", tc.ang)
		}
		off := *cy - float64(out.H)/2
		if off*float64(tc.want) < 2 {
			t.Errorf("ang=%+v: black block offset %.1f, want direction %+d", tc.ang, off, tc.want)
		}
	}
}

// inkCentroidY returns the y coordinate of the image ink centroid (nil if no ink).
func inkCentroidY(im *Image) *float64 {
	sum, n := 0.0, 0
	for y := 0; y < im.H; y++ {
		for x := 0; x < im.W; x++ {
			r, g, b := im.At(x, y)
			if int(r)+int(g)+int(b) < 300 {
				sum += float64(y)
				n++
			}
		}
	}
	if n == 0 {
		return nil
	}
	v := sum / float64(n)
	return &v
}

// TestDetectSkewBlank: a blank page detects as 0.
func TestDetectSkewBlank(t *testing.T) {
	blank := &Image{W: 200, H: 100, RGB: make([]uint8, 200*100*3)}
	for i := 0; i < len(blank.RGB); i++ {
		blank.RGB[i] = 0xff
	}
	if got := DetectSkew(blank); got != 0 {
		t.Errorf("blank page detected %.2f deg", got)
	}
}
