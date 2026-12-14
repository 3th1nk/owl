package detect

import (
	"archive/zip"
	"bytes"
	"testing"
)

// zipBytes 构造一个含指定文件的 zip 字节流，用于 OOXML 魔数测试。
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
		{"pdf 魔数", []byte("%PDF-1.7\n..."), PDF},
		{"docx 部件", zipBytes(t, "word/document.xml", "[Content_Types].xml"), DOCX},
		{"xlsx 部件", zipBytes(t, "xl/workbook.xml", "[Content_Types].xml"), XLSX},
		{"pptx 部件", zipBytes(t, "ppt/slides/slide1.xml", "[Content_Types].xml"), PPTX},
		{"普通 zip 不是 OOXML", zipBytes(t, "misc/data.txt"), Unknown},
		{"html doctype", []byte("<!DOCTYPE html><html></html>"), HTML},
		{"html 大写标签", []byte("  <HTML><BODY>x</BODY></HTML>"), HTML},
		{"html 带 BOM", append([]byte("\xef\xbb\xbf"), []byte("<!doctype html>")...), HTML},
	}
	for _, c := range cases {
		if got := Sniff(c.name+".bin", c.data); got != c.want {
			t.Errorf("Sniff(%q) = %q, 期望 %q", c.name, got, c.want)
		}
	}
}

func TestSniffExtension(t *testing.T) {
	cases := []struct {
		name string
		want Format
	}{
		{"手册.pdf", PDF},
		{"手册.docx", DOCX},
		{"手册.md", Markdown},
		{"手册.markdown", Markdown},
		{"手册.csv", CSV},
		{"手册.txt", Text},
		{"手册.htm", HTML},
	}
	// 纯文本内容无魔数，格式由扩展名决定。
	body := []byte("普通文本内容")
	for _, c := range cases {
		if got := Sniff(c.name, body); got != c.want {
			t.Errorf("Sniff(%q) = %q, 期望 %q", c.name, got, c.want)
		}
	}
}

func TestSniffFallback(t *testing.T) {
	// 无扩展名且无魔数：HTML 形态内容按 HTML，其余按纯文本。
	if got := Sniff("", []byte("<!doctype html><p>x</p>")); got != HTML {
		t.Errorf("无扩展名 HTML 内容 = %q, 期望 %q", got, HTML)
	}
	if got := Sniff("", []byte("只是普通文本")); got != Text {
		t.Errorf("无扩展名纯文本 = %q, 期望 %q", got, Text)
	}
	// 魔数优先于扩展名：pdf 内容配 txt 扩展名仍是 PDF。
	if got := Sniff("伪装.txt", []byte("%PDF-1.4")); got != PDF {
		t.Errorf("魔数应优先于扩展名 = %q, 期望 %q", got, PDF)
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
		{"图.png", []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), Image},
		{"anim.gif", []byte("GIF89a\x01\x00\x01\x00"), Image},
		{"old.gif", []byte("GIF87a\x01\x00\x01\x00"), Image},
		{"scan.bmp", bmp(0), Image},           // 长度场为 0 也算
		{"scan2.bmp", bmp(uint32(66)), Image}, // 长度场与实际一致
		{"page.tif", []byte("II*\x00\x08\x00\x00\x00"), Image},
		{"big.tiff", []byte("MM\x00*\x00\x00\x00\x08"), Image},
		{"anim.webp", []byte("RIFF\x24\x00\x00\x00WEBPVP8 "), Image},
		{"logo.webp", []byte("RIFF\xd0\x07\x00\x00WEBPVP8L"), Image},
		{"report.png", []byte("普通文本内容"), Image}, // 扩展名回退
	}
	for _, c := range cases {
		if got := Sniff(c.name, c.data); got != c.want {
			t.Errorf("Sniff(%q) = %q, 期望 %q", c.name, got, c.want)
		}
	}
	// BMP 魔数仅 2 字节，长度场不合理的按纯文本处理（防 "BM…" 文本误判）。
	if got := Sniff("", []byte("BMW is a car brand")); got != Text {
		t.Errorf("BM 开头的纯文本 = %q, 期望 %q", got, Text)
	}
}
