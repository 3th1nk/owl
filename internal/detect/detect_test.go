package detect

import (
	"archive/zip"
	"bytes"
	"testing"
)

// zipBytes builds a zip byte stream containing the named files for OOXML magic-number tests.
func zipBytes(t *testing.T, names ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range names {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip.Create: %v", err)
		}
		w.Write([]byte("x"))
	}
	zw.Close()
	return buf.Bytes()
}

func TestSniffMagic(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		want Format
	}{
		{"pdf magic", []byte("%PDF-1.7\n..."), PDF},
		{"docx parts", zipBytes(t, "word/document.xml", "[Content_Types].xml"), DOCX},
		{"xlsb parts", zipBytes(t, "xl/styles.bin", "xl/workbook.bin"), XLSB},
		{"xlsx with macros", zipBytes(t, "xl/vbaProject.bin", "xl/workbook.xml"), XLSX},
		{"xlsx parts", zipBytes(t, "xl/workbook.xml", "[Content_Types].xml"), XLSX},
		{"pptx parts", zipBytes(t, "ppt/slides/slide1.xml", "[Content_Types].xml"), PPTX},
		{"plain zip is a generic ZIP archive", zipBytes(t, "misc/data.txt"), ZIP},
		{"html doctype", []byte("<!DOCTYPE html><html></html>"), HTML},
		{"html uppercase tags", []byte("  <HTML><BODY>x</BODY></HTML>"), HTML},
		{"html with BOM", append([]byte("\xef\xbb\xbf"), []byte("<!doctype html>")...), HTML},
	}
	for _, c := range cases {
		if got := Sniff(c.name+".bin", c.data); got != c.want {
			t.Errorf("Sniff(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSniffExtension(t *testing.T) {
	cases := []struct {
		name string
		want Format
	}{
		{"manual.pdf", PDF},
		{"manual.docx", DOCX},
		{"sales.XLSB", XLSB},
		{"manual.md", Markdown},
		{"manual.markdown", Markdown},
		{"manual.csv", CSV},
		{"manual.txt", Text},
		{"manual.htm", HTML},
	}
	// Plain text has no magic number; the format is decided by extension.
	body := []byte("plain text content")
	for _, c := range cases {
		if got := Sniff(c.name, body); got != c.want {
			t.Errorf("Sniff(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSniffFallback(t *testing.T) {
	// No extension and no magic: HTML-like content is HTML, otherwise plain text.
	if got := Sniff("", []byte("<!doctype html><p>x</p>")); got != HTML {
		t.Errorf("extensionless HTML content = %q, want %q", got, HTML)
	}
	if got := Sniff("", []byte("just plain text")); got != Text {
		t.Errorf("extensionless plain text = %q, want %q", got, Text)
	}
	// Magic takes priority over extension: PDF content named .txt is still PDF.
	if got := Sniff("fake.txt", []byte("%PDF-1.4")); got != PDF {
		t.Errorf("magic should win over extension = %q, want %q", got, PDF)
	}
}

func TestSniffImageMagic(t *testing.T) {
	bmp := func(size uint32) []byte {
		data := []byte("BM")
		data = append(data, byte(size), byte(size>>8), byte(size>>16), byte(size>>24))
		return append(data, make([]byte, 60)...)
	}
	cases := []struct {
		name string
		data []byte
		want Format
	}{
		{"photo.jpg", []byte("\xff\xd8\xff\xe0\x00\x10JFIF"), Image},
		{"img.png", []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), Image},
		{"anim.gif", []byte("GIF89a\x01\x00\x01\x00"), Image},
		{"old.gif", []byte("GIF87a\x01\x00\x01\x00"), Image},
		{"scan.bmp", bmp(0), Image},           // size field 0 is accepted
		{"scan2.bmp", bmp(uint32(66)), Image}, // size field matches actual length
		{"page.tif", []byte("II*\x00\x08\x00\x00\x00"), Image},
		{"big.tiff", []byte("MM\x00*\x00\x00\x00\x08"), Image},
		{"anim.webp", []byte("RIFF\x24\x00\x00\x00WEBPVP8 "), Image},
		{"logo.webp", []byte("RIFF\xd0\x07\x00\x00WEBPVP8L"), Image},
		{"report.png", []byte("plain text content"), Image}, // extension fallback
	}
	for _, c := range cases {
		if got := Sniff(c.name, c.data); got != c.want {
			t.Errorf("Sniff(%q) = %q, want %q", c.name, got, c.want)
		}
	}
	// BMP magic is only 2 bytes; an implausible size field is treated as plain text
	// (avoids misclassifying "BM..." text).
	if got := Sniff("", []byte("BMW is a car brand")); got != Text {
		t.Errorf("plain text starting with BM = %q, want %q", got, Text)
	}
}
