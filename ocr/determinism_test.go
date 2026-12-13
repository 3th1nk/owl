package ocr_test

// 确定性轮次测试:gobackend 在 darwin/arm64 + GOEXPERIMENT=simd 下的 arm64
// SME 汇编内核曾有输出不确定性缺陷(gomlx/compute#108,竞争下 worker 提前
// 退出返回未写 buffer,深层 conv 放大为满幅错误)。本测试以内嵌权重对合成
// 页连续跑 10 轮完整管线(det/cls/rec),逐轮比较输出是否一致:
//   - 上游 v0.1.42(#109)修复,已在修复版本上复跑通过(2026-12-14,未设
//     GOMLX_GO_SIMD_SME=false),部署侧环境变量已移除(docs/design.md 8.2);
//   - 本测试保留作**上游回归警报**:若未来 compute 版本再次随机失败,
//     即为同族缺陷复发的信号,应检查上游改动并评估重新引入部署侧规避。
// 注意上游修复后仍有单 Conv ~9e-7 的 F32 ULP 方差(FMOPA/NEON 混合执行的
// FMA 累加序差,上游明示接受)——管线 argmax 口径不受影响,但逐字节一致
// 断言若未来失败,先分辨 ULP 级与 corruption 级。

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
		t.Log("darwin/arm64 + SIMD 且未关 SME:若失败即为 gomlx/compute#108 缺陷警报,设 GOMLX_GO_SIMD_SME=false 后复跑应稳定通过")
	}
	eng, err := ocr.New()
	if err != nil {
		t.Fatalf("ocr.New: %v", err)
	}
	defer eng.Close()

	w, h := 320, 120
	rgb := syntheticPage(w, h)
	// 非 SIMD 构建无 SME 缺陷,3 轮防退化即可;10 轮完整口径留给 SIMD 构建。
	rounds := 10
	if !ocr.Capabilities().SIMD {
		rounds = 3
	}
	var sig0 string
	for round := 1; round <= rounds; round++ {
		lines, err := eng.RecognizePage(w, h, rgb)
		if err != nil {
			t.Fatalf("轮 %d: %v", round, err)
		}
		sig := signature(lines)
		if round == 1 {
			if len(lines) == 0 {
				t.Fatalf("合成页未检出任何文本行,管线未真正执行,测试无效")
			}
			sig0 = sig
			continue
		}
		if sig != sig0 {
			t.Fatalf("轮 %d 输出与轮 1 不一致(gomlx 执行非确定):\n--- 轮 1 ---\n%s--- 轮 %d ---\n%s", round, sig0, round, sig)
		}
	}
}

// syntheticPage 渲染白底黑字的三行文本(位图字体,真实文本形态保证 DBNet 检出)。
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
