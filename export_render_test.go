package owl

// RenderPage 公共渲染包装的回归测试（testdata/pdf 长尾收口批样本，
// SHA 记 testdata/README.md）。

import (
	"image"
	"os"
	"testing"
)

func renderPageTest(t *testing.T, name string, page int, opts ...Option) *RenderPageResult {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Skipf("样本不可用: %v", err)
	}
	res, err := RenderPage(t.Context(), data, page, opts...)
	if err != nil {
		t.Fatalf("%s 第 %d 页渲染: %v", name, page, err)
	}
	return res
}

func nonWhiteCountRGBA(img *image.RGBA) int {
	n := 0
	b := img.Pix
	for i := 0; i+3 < len(b); i += 4 {
		if b[i] != 255 || b[i+1] != 255 || b[i+2] != 255 {
			n++
		}
	}
	return n
}

func TestRenderPageBasic(t *testing.T) {
	res := renderPageTest(t, "testdata/pdf/pdfjs-issue11555-noembedcid.pdf", 1)
	if res.Image == nil || res.Image.Bounds().Empty() {
		t.Fatalf("issue11555 无位图输出")
	}
	if nonWhiteCountRGBA(res.Image) == 0 {
		t.Errorf("issue11555 渲染空白")
	}
	if res.PageW <= 0 || res.PageH <= 0 {
		t.Errorf("页面 pt 尺寸异常: %gx%g", res.PageW, res.PageH)
	}
}

func TestRenderPageBoundaries(t *testing.T) {
	data, err := os.ReadFile("testdata/pdf/pdfjs-issue11555-noembedcid.pdf")
	if err != nil {
		t.Skipf("样本不可用: %v", err)
	}
	if _, err := RenderPage(t.Context(), data, 0); err == nil {
		t.Errorf("页码 0 应报越界")
	}
	if _, err := RenderPage(t.Context(), data, 2); err == nil {
		t.Errorf("单页文档页码 2 应报越界")
	}
}

func TestRenderPageEmptyInput(t *testing.T) {
	if _, err := RenderPage(t.Context(), nil, 1); err == nil {
		t.Errorf("空输入应报错")
	}
}

func TestRenderPageEncrypted(t *testing.T) {
	// 空用户密码的标准加密样本：无密码直接渲染成功。
	res := renderPageTest(t, "testdata/pdf/pdf-aes.pdf", 1)
	if nonWhiteCountRGBA(res.Image) == 0 {
		t.Errorf("pdf-aes 渲染空白")
	}
}

func TestRenderPageDPIOption(t *testing.T) {
	lo := renderPageTest(t, "testdata/pdf/pdfjs-issue11555-noembedcid.pdf", 1, WithRenderDPI(36))
	hi := renderPageTest(t, "testdata/pdf/pdfjs-issue11555-noembedcid.pdf", 1, WithRenderDPI(144))
	if hi.Image.Bounds().Dx() <= lo.Image.Bounds().Dx() {
		t.Errorf("144 DPI 输出应宽于 36 DPI：got %dx%d vs %dx%d",
			hi.Image.Bounds().Dx(), hi.Image.Bounds().Dy(), lo.Image.Bounds().Dx(), lo.Image.Bounds().Dy())
	}
	// pt 尺寸与 DPI 无关（同一页面）。
	if hi.PageW != lo.PageW || hi.PageH != lo.PageH {
		t.Errorf("pt 尺寸应与 DPI 无关: %gx%g vs %gx%g", hi.PageW, hi.PageH, lo.PageW, lo.PageH)
	}
}
