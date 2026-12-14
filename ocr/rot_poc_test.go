package ocr

import (
	"image/png"
	"os"
	"testing"

	"github.com/3th1nk/owl/internal/ocr/imops"
)

// 旋转表 PoC：同一表格裁剪，原样（页面内旋转 90°）vs 转正，SLANet 结构对比。
func TestRotatedTablePoC(t *testing.T) {
	e, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	run := func(name, path string) {
		f, err := os.Open(path)
		if err != nil {
			t.Skip("无样本图")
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
		res, err := e.RecognizeTable(&imops.Image{W: w, H: h, RGB: rgb}, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		nonEmpty := 0
		for _, c := range res.Cells {
			if c.Text != "" {
				nonEmpty++
			}
		}
		t.Logf("%s: rows=%d cols=%d cells=%d 非空=%d", name, res.Rows, res.Cols, len(res.Cells), nonEmpty)
	}
	run("原样(旋转内容)", "/Users/tantao/owl-work/low-tables/7_crop.png")
	run("转正后", "/Users/tantao/owl-work/low-tables/7_upright.png")
}
