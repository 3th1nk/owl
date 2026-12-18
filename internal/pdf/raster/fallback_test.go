package raster

// Long-tail regression tests for non-embedded font fallback glyphs and
// tolerant parsing (pdf.js corpus samples; SHA-256 listed in testdata/README.md).

import (
	"os"
	"testing"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

func renderSampleFile(t *testing.T, path string) (nonWhite int, warnings map[string]int) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read sample: %v", err)
	}
	return renderSampleBytes(t, data)
}

func renderSampleBytes(t *testing.T, data []byte) (nonWhite int, warnings map[string]int) {
	t.Helper()
	pdf, err := syntax.OpenWithContext(t.Context(), data, syntax.DefaultLimits(), "")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	pagesDict, ok := pdf.Resolve(pdf.Root().Get("Pages")).(*syntax.Dict)
	if !ok {
		t.Fatalf("no page tree")
	}
	pages := collectTestPages(pdf, pagesDict)
	if len(pages) == 0 {
		t.Fatalf("no pages")
	}
	pg, err := RenderPage(pdf, pages[0], Options{DPI: 72, Context: t.Context()})
	if err != nil {
		t.Fatalf("render: %v", err)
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
		t.Errorf("%s rendered blank (non-white pixels=%d), fallback glyph path failed", name, nonWhite)
	}
	for k := range warnings {
		t.Errorf("%s produced warning %q", name, k)
	}
}

// Non-embedded Type0 (predefined CMap 90ms-RKSJ-V + Ordering Japan1) renders
// via Droid fallback glyphs; CID->Unicode shares the text-path semantics.
func TestRenderNoEmbedCIDFallback(t *testing.T) {
	nw, warn := renderSampleFile(t, "../../../testdata/pdf/pdfjs-issue11555-noembedcid.pdf")
	assertPainted(t, "issue11555", nw, warn)
}

// Non-embedded Type0 Identity-H: CID passes through unchanged (code ==
// Unicode) -> Droid glyphs.
func TestRenderNoEmbedIdentityCJK(t *testing.T) {
	// U+6D4B U+8BD5 (two CJK chars), non-embedded CIDFontType2 (no FontFile2).
	data := buildNoEmbedIdentityPDF()
	nw, warn := renderSampleBytes(t, []byte(data))
	assertPainted(t, "identity-cjk", nw, warn)
}

// A glyph with contours explicitly mapped to GID0 by cmap must be drawn
// (issue8234 hides a glyph under the space code).
func TestRenderGID0ExplicitHit(t *testing.T) {
	nw, warn := renderSampleFile(t, "../../../testdata/pdf/pdfjs-issue8234-gid0.pdf")
	assertPainted(t, "issue8234", nw, warn)
}

// Content stream /Length truncated mid-string: recovered by scanning to
// endstream (matches qpdf/GS repair); the whole line was previously lost.
func TestRenderTruncatedStreamRecovery(t *testing.T) {
	nw, warn := renderSampleFile(t, "../../../testdata/pdf/pdfjs-issue6069-truncstream.pdf")
	assertPainted(t, "issue6069", nw, warn)
}

// Non-embedded ZapfDingbats (/Differences aNN names) renders via the
// dingbats name table + Droid, and tiling-pattern content streams wire in
// their font resources correctly.
func TestRenderDingbatsPatternFont(t *testing.T) {
	nw, warn := renderSampleFile(t, "../../../testdata/pdf/pdfjs-issue15716-dingbats.pdf")
	assertPainted(t, "issue15716", nw, warn)
}

// Color operators inside Type3 glyph streams are ignored: glyphs paint with
// the fill color active at the call site (same as poppler/GS; the sample
// glyph stream uses white rg over black page text).
func TestRenderType3GlyphColorLock(t *testing.T) {
	nw, warn := renderSampleFile(t, "../../../testdata/pdf/pdfjs-issue12705-type3color.pdf")
	assertPainted(t, "issue12705", nw, warn)
}

// buildNoEmbedIdentityPDF hand-builds a minimal non-embedded Identity-H CJK PDF.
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
