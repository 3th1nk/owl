package ocr_test

// 确定性轮次测试:gobackend 在 darwin/arm64 + GOEXPERIMENT=simd 下的 arm64
// SME 汇编内核存在输出不确定性缺陷(gomlx/compute#108),表现为同 Executable
// 同输入多次执行结果不同,深层 conv 网络放大为满幅错误。本测试以内嵌权重对
// 合成页连续跑 10 轮完整管线(det/cls/rec),逐轮比较输出是否一致——是上游
// 修复验证清单("≥10 轮输出一致")的可复跑载体:
//   - 设 GOMLX_GO_SIMD_SME=false(或非 SIMD 构建、linux/amd64)应稳定通过;
//   - darwin/arm64 + SIMD 且未关 SME 时本测试即缺陷警报,随机失败属预期。
//
// 上游修复合入后,在修复版本上复跑本测试通过即可移除部署侧的
// GOMLX_GO_SIMD_SME=false(方案见 docs/design.md 8.2)。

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
