package ocr

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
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
		t.Logf("%s: rows=%d cols=%d cells=%d 非空=%d", name, res.Rows, res.Cols, len(res.Cells), nonEmpty)
	}
	dir := os.Getenv("OWL_ROT_TABLE_DIR")
	if dir == "" {
		t.Skip("设置 OWL_ROT_TABLE_DIR 指向含 7_crop.png 与 7_upright.png 的样本目录")
	}
	run("原样(旋转内容)", filepath.Join(dir, "7_crop.png"))
	run("转正后", filepath.Join(dir, "7_upright.png"))
}

// 旋转变换的纯数学守卫：3 宽 × 2 高标记图（像素值 = y*3+x+1）与一个
// 已知行框，顺/逆时针各转一次，断言像素与坐标映射。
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

	// 顺时针：a b c / d e f → d a / e b / f c（新宽=旧高 2，新高=旧宽 3）
	rc, rw, rh := rotCrop(src, cw, ch, true)
	if rw != 2 || rh != 3 {
		t.Fatalf("顺时针新尺寸 (%d,%d)，应为 (2,3)", rw, rh)
	}
	for x := 0; x < cw; x++ {
		for y := 0; y < ch; y++ {
			want := uint8(y*cw + x + 1)
			got := rc[(x*rw+(ch-1-y))*3]
			if got != want {
				t.Fatalf("顺时针像素 (%d,%d)=%d，应为 %d", x, ch-1-y, got, want)
			}
		}
	}
	rl := rotLines(lines, cw, ch, true)
	if rl[0].Poly[0] != [2]float64{float64(ch) - 1, 0} { // (0,0) → (旧高-1, 0)
		t.Fatalf("顺时针行框 (0,0)→%v", rl[0].Poly[0])
	}

	// 逆时针：a b c / d e f → c f / b e / a d
	rc2, rw2, rh2 := rotCrop(src, cw, ch, false)
	if rw2 != 2 || rh2 != 3 {
		t.Fatalf("逆时针新尺寸 (%d,%d)，应为 (2,3)", rw2, rh2)
	}
	for x := 0; x < cw; x++ {
		for y := 0; y < ch; y++ {
			want := uint8(y*cw + x + 1)
			got := rc2[((cw-1-x)*rw2+y)*3]
			if got != want {
				t.Fatalf("逆时针像素 (%d,%d)=%d，应为 %d", cw-1-x, y, got, want)
			}
		}
	}
	rl2 := rotLines(lines, cw, ch, false)
	if rl2[0].Poly[0] != [2]float64{0, float64(cw) - 1} { // (0,0) → (0, 旧宽-1)
		t.Fatalf("逆时针行框 (0,0)→%v", rl2[0].Poly[0])
	}
}
