package raster

// 长尾收口批回归：非嵌入字体替代字形与容错行为（pdf.js 语料样本，
// SHA-256 记 testdata/README.md）。

import (
	"os"
	"testing"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

func renderSampleFile(t *testing.T, path string) (nonWhite int, warnings map[string]int) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读样本: %v", err)
	}
	return renderSampleBytes(t, data)
}

func renderSampleBytes(t *testing.T, data []byte) (nonWhite int, warnings map[string]int) {
	t.Helper()
	pdf, err := syntax.OpenWithContext(t.Context(), data, syntax.DefaultLimits(), "")
	if err != nil {
		t.Fatalf("打开: %v", err)
	}
	pagesDict, ok := pdf.Resolve(pdf.Root().Get("Pages")).(*syntax.Dict)
	if !ok {
		t.Fatalf("无页面树")
	}
	pages := collectTestPages(pdf, pagesDict)
	if len(pages) == 0 {
		t.Fatalf("无页面")
	}
	pg, err := RenderPage(pdf, pages[0], Options{DPI: 72, Context: t.Context()})
	if err != nil {
		t.Fatalf("渲染: %v", err)
	}
	for i := 0; i+3 < len(pg.Image.Pix); i += 4 {
		if pg.Image.Pix[i] != 255 || pg.Image.Pix[i+1] != 255 || pg.Image.Pix[i+2] != 255 {
			nonWhite++
		}
	}
	return nonWhite, pg.Warnings
}

func assertPainted(t *testing.T, name string, nonWhite int, warnings map[string]int) {
	t.Helper()
	if nonWhite <= 0 {
		t.Errorf("%s 渲染空白（非白像素=%d），替代字形链路失效", name, nonWhite)
	}
	for k := range warnings {
		t.Errorf("%s 出现告警 %q", name, k)
	}
}

// 非嵌入 Type0（预定义 CMap 90ms-RKSJ-V + Ordering Japan1）经 Droid
// 替代字形出字：CID→Unicode 走文本路径同源语义。
func TestRenderNoEmbedCIDFallback(t *testing.T) {
	nw, warn := renderSampleFile(t, "../../../testdata/pdf/pdfjs-issue11555-noembedcid.pdf")
	assertPainted(t, "issue11555", nw, warn)
}

// 非嵌入 Type0 Identity-H：CID 恒等直通（码即 Unicode）→ Droid 出字。
func TestRenderNoEmbedIdentityCJK(t *testing.T) {
	// "测试"（U+6D4B U+8BD5），非嵌入 CIDFontType2（无 FontFile2）。
	data := buildNoEmbedIdentityPDF()
	nw, warn := renderSampleBytes(t, []byte(data))
	assertPainted(t, "identity-cjk", nw, warn)
}

// cmap 显式映射到 GID0 的含轮廓字形须绘制（issue8234 空格码藏字形）。
func TestRenderGID0ExplicitHit(t *testing.T) {
	nw, warn := renderSampleFile(t, "../../../testdata/pdf/pdfjs-issue8234-gid0.pdf")
	assertPainted(t, "issue8234", nw, warn)
}

// 内容流 /Length 截断于字符串中间：按 endstream 扫描恢复（qpdf/GS
// 修复行为一致），此前整行丢失。
func TestRenderTruncatedStreamRecovery(t *testing.T) {
	nw, warn := renderSampleFile(t, "../../../testdata/pdf/pdfjs-issue6069-truncstream.pdf")
	assertPainted(t, "issue6069", nw, warn)
}

// 非嵌入 ZapfDingbats（/Differences aNN 名）经 dingbats 名表 + Droid
// 出字，且平铺图案内容流的字体资源正确接入。
func TestRenderDingbatsPatternFont(t *testing.T) {
	nw, warn := renderSampleFile(t, "../../../testdata/pdf/pdfjs-issue15716-dingbats.pdf")
	assertPainted(t, "issue15716", nw, warn)
}

// Type3 字形流内的颜色算子忽略：字形按调用时的填充色绘制
// （poppler/GS 同口径；样本字形流以 rg 白色覆盖页面黑色）。
func TestRenderType3GlyphColorLock(t *testing.T) {
	nw, warn := renderSampleFile(t, "../../../testdata/pdf/pdfjs-issue12705-type3color.pdf")
	assertPainted(t, "issue12705", nw, warn)
}

// buildNoEmbedIdentityPDF 手工构造最小非嵌入 Identity-H 中文 PDF。
func buildNoEmbedIdentityPDF() string {
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Count 1 /Kids [3 0 R] >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 100] /Contents 4 0 R /Resources << /Font << /F0 5 0 R >> >> >>",
		"<< /Length 46 >>\nstream\nBT\n/F0 24 Tf\n20 40 Td\n<6D4B8BD5> Tj\nET\nendstream",
		"<< /Type /Font /Subtype /Type0 /BaseFont /Test-CJK /Encoding /Identity-H /DescendantFonts [6 0 R] >>",
		"<< /Type /Font /Subtype /CIDFontType2 /BaseFont /Test-CJK /CIDSystemInfo << /Registry (Adobe) /Ordering (Identity) /Supplement 0 >> /FontDescriptor 7 0 R /DW 1000 >>",
		"<< /Type /FontDescriptor /FontName /Test-CJK /Flags 4 /FontBBox [0 0 1000 1000] /ItalicAngle 0 /Ascent 800 /Descent -200 /CapHeight 700 /StemV 80 >>",
	}
	out := []byte("%PDF-1.7\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = len(out)
		out = append(out, []byte("\n"+itoa(i+1)+" 0 obj\n"+o+"\nendobj")...)
	}
	xref := len(out)
	out = append(out, []byte("\nxref\n0 "+itoa(len(objs)+1)+"\n0000000000 65535 f \n")...)
	for _, off := range offsets {
		out = append(out, []byte(pad10(off)+" 00000 n \n")...)
	}
	out = append(out, []byte("trailer\n<< /Size "+itoa(len(objs)+1)+" /Root 1 0 R >>\nstartxref\n"+itoa(xref)+"\n%%EOF")...)
	return string(out)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func pad10(n int) string {
	s := itoa(n)
	for len(s) < 10 {
		s = "0" + s
	}
	return s
}
