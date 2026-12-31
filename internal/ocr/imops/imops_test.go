package imops

import "testing"

func TestResizeF32IntoMatchesResizeF32(t *testing.T) {
	src := &Image{W: 7, H: 5, RGB: make([]uint8, 7*5*3)}
	for i := range src.RGB {
		src.RGB[i] = uint8((i*37 + 11) % 256)
	}
	const sentinel = float32(12345)
	for _, c := range []struct{ dw, dh, stride int }{
		{3, 4, 3}, {10, 6, 13}, {1, 1, 1}, {7, 5, 9},
	} {
		want := ResizeF32(src, c.dw, c.dh)
		dst := make([]float32, c.dh*c.stride*3)
		for i := range dst {
			dst[i] = sentinel
		}
		ResizeF32Into(src, dst, c.stride, c.dw, c.dh)
		for y := 0; y < c.dh; y++ {
			for x := 0; x < c.stride; x++ {
				o := (y*c.stride + x) * 3
				if x < c.dw {
					wo := (y*c.dw + x) * 3
					if dst[o] != want[wo] || dst[o+1] != want[wo+1] || dst[o+2] != want[wo+2] {
						t.Fatalf("%+v pixel (%d,%d) = %v, want %v", c, x, y, dst[o:o+3], want[wo:wo+3])
					}
				} else if dst[o] != sentinel || dst[o+1] != sentinel || dst[o+2] != sentinel {
					t.Fatalf("%+v padding pixel (%d,%d) = %v, want sentinel", c, x, y, dst[o:o+3])
				}
			}
		}
	}
}

func TestResizeF32SinglePixelDimension(t *testing.T) {
	for _, sz := range [][2]int{{1, 1}, {1, 7}, {7, 1}} {
		im := &Image{W: sz[0], H: sz[1], RGB: make([]uint8, sz[0]*sz[1]*3)}
		for i := 0; i < sz[0]*sz[1]; i++ {
			im.RGB[i*3] = 10
			im.RGB[i*3+1] = 20
			im.RGB[i*3+2] = 30
		}
		out := ResizeF32(im, 4, 6)
		if len(out) != 4*6*3 {
			t.Fatalf("%v: len %d, want %d", sz, len(out), 4*6*3)
		}
		for i := 0; i < len(out); i += 3 {
			if out[i] != 10 || out[i+1] != 20 || out[i+2] != 30 {
				t.Fatalf("%v: pixel %d = %v, want [10 20 30]", sz, i/3, out[i:i+3])
			}
		}
	}
}
