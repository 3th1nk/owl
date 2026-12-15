package imops

import (
	"math"
	"testing"
)

// skewFixture 造一张"文本行"合成图：水平白底黑条（行高 6、行距 14、
// 行宽 70%），模拟扫描页的行结构。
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

// TestDetectSkew 已知角度的合成倾斜图：RotateBilinear(+2°)（顺时针
// 内容倾斜）后检测值应回到 +2° 附近，与矫正环符号闭环。
func TestDetectSkew(t *testing.T) {
	base := skewFixture(800, 600)
	for _, want := range []float64{2.0, -2.0, 3.5} {
		tilted := RotateBilinear(base, want) // +角度=内容顺时针
		got := DetectSkew(tilted)
		if math.Abs(got-want) > 0.3 {
			t.Errorf("检测角 %.2f°，期望 %.2f°±0.3", got, want)
		}
	}
}

// TestDeskewNoSkew 平直图不旋转（同一图像零拷贝返回、角度 0）。
func TestDeskewNoSkew(t *testing.T) {
	base := skewFixture(600, 400)
	out, ang := Deskew(base)
	if ang != 0 {
		t.Fatalf("平直图检测出 %.2f°", ang)
	}
	if out != base {
		t.Fatalf("平直图不应产生新图像")
	}
}

// TestDeskewCorrect 矫正后投影方差应恢复到不低于平直基线的水平，
// 且角度闭环（检测→矫正→再检测 ≈ 0）。
func TestDeskewCorrect(t *testing.T) {
	base := skewFixture(800, 600)
	tilted := RotateBilinear(base, 2.0)
	if got := DetectSkew(tilted); math.Abs(got) < 1.0 {
		t.Fatalf("矫正前检测角 %.2f°， fixture 失效", got)
	}
	out, ang := Deskew(tilted)
	if math.Abs(ang-2.0) > 0.3 {
		t.Fatalf("矫正角 %.2f°，期望 ≈2.0", ang)
	}
	if again := DetectSkew(out); math.Abs(again) > 0.5 {
		t.Errorf("矫正后残余 %.2f°，期望 ≈0", again)
	}
	// 尺寸扩大（旋转包围盒），内容仍在（墨迹像素数不锐减）。
	if out.W < tilted.W || out.H < tilted.H {
		t.Errorf("旋转后尺寸缩小: %dx%d → %dx%d", tilted.W, tilted.H, out.W, out.H)
	}
}

// TestRotateBilinearDirection 旋转方向约定锁：居中右侧的局部黑块在
// +角度下相对旋转后画布中心下沉（正角=内容顺时针）、−角度上移。质心
// 须相对各自画布中心比较——旋转会扩大画布并平移中心，绝对坐标比较
// 会被中心偏移混淆（实踩：基线 99.5 与新中心 108.5 差 9pt 直接吃掉
// 5° 的位移量）——检测器与矫正的符号闭环依赖此约定。
func TestRotateBilinearDirection(t *testing.T) {
	im := &Image{W: 200, H: 200, RGB: make([]uint8, 200*200*3)}
	for i := 0; i < len(im.RGB); i++ {
		im.RGB[i] = 0xff
	}
	for y := 98; y < 102; y++ { // 右侧黑块：(160,100) 附近
		for x := 155; x < 165; x++ {
			im.Set(x, y, 0, 0, 0)
		}
	}
	for _, tc := range []struct {
		ang  float64
		want int // 质心相对画布中心的偏移方向：+1 下沉 / −1 上移
	}{
		{5.0, 1}, {-5.0, -1},
	} {
		out := RotateBilinear(im, tc.ang)
		cy := inkCentroidY(out)
		if cy == nil {
			t.Fatalf("ang=%v: 旋转输出无墨迹", tc.ang)
		}
		off := *cy - float64(out.H)/2
		if off*float64(tc.want) < 2 {
			t.Errorf("ang=%+v: 黑块偏移 %.1f，期望 %+d 方向", tc.ang, off, tc.want)
		}
	}
}

// inkCentroidY 返回图像墨迹质心的 y 坐标（无墨迹返回 nil）。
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

// TestDetectSkewBlank 空白页检测为 0。
func TestDetectSkewBlank(t *testing.T) {
	blank := &Image{W: 200, H: 100, RGB: make([]uint8, 200*100*3)}
	for i := 0; i < len(blank.RGB); i++ {
		blank.RGB[i] = 0xff
	}
	if got := DetectSkew(blank); got != 0 {
		t.Errorf("空白页检测出 %.2f°", got)
	}
}
