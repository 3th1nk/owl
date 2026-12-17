package owl

import (
	"archive/zip"
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
)

// testPNG 为一个合法的最小 1×1 PNG 字节（测试归档图片用）。
func testPNG(t *testing.T) []byte {
	t.Helper()
	b, err := hex.DecodeString("89504e470d0a1a0a0000000d4948445200000001000000010802000000907753de0000000c49444154789c63f8cfc0000003010100c9fe92ef0000000049454e44ae426082")
	if err != nil {
		t.Fatalf("hex: %v", err)
	}
	return b
}

func buildTestEPUB(t *testing.T) []byte {
	t.Helper()
	entries := []struct {
		name, body string
		stored     bool
	}{
		{"mimetype", "application/epub+zip", true},
		{"META-INF/container.xml", `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`, false},
		{"OEBPS/content.opf", `<?xml version="1.0" encoding="utf-8"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>测试书</dc:title></metadata><manifest><item id="ch1" href="text/ch1.xhtml" media-type="application/xhtml+xml"/><item id="ch2" href="text/ch2.xhtml" media-type="application/xhtml+xml"/><item id="aux" href="text/aux.xhtml" media-type="application/xhtml+xml"/><item id="img1" href="images/a.png" media-type="image/png"/></manifest><spine><itemref idref="ch1"/><itemref idref="ch2"/><itemref idref="aux" linear="no"/></spine></package>`, false},
		{"OEBPS/images/a.png", string(testPNG(t)), false},
		{"OEBPS/text/ch1.xhtml", `<?xml version="1.0" encoding="utf-8"?><html xmlns="http://www.w3.org/1999/xhtml"><head><title>第一章标题</title></head><body><h1>第一章</h1><p>第一章正文<img src="../images/a.png" alt="插图"/></p></body></html>`, false},
		{"OEBPS/text/ch2.xhtml", `<?xml version="1.0" encoding="utf-8"?><html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops"><head><title>第二章标题</title></head><body><h2>第二章</h2><p>第二章正文<a epub:type="noteref" href="#fn1">[1]</a></p><aside epub:type="footnote" id="fn1"><p>第二章脚注</p></aside></body></html>`, false},
		{"OEBPS/text/aux.xhtml", `<?xml version="1.0" encoding="utf-8"?><html xmlns="http://www.w3.org/1999/xhtml"><body><p>辅助内容</p></body></html>`, false},
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.stored {
			hdr.Method = zip.Store
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("zip.CreateHeader: %v", err)
		}
		if _, err := w.Write([]byte(e.body)); err != nil {
			t.Fatalf("write %s: %v", e.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	return buf.Bytes()
}

func TestParseEPUB(t *testing.T) {
	doc := parseSourceBytes(t, "book.epub", buildTestEPUB(t))
	if doc.Format != FormatEPUB {
		t.Fatalf("Format = %q, 期望 epub", doc.Format)
	}
	if doc.Source.MIME != "application/epub+zip" {
		t.Errorf("MIME = %q", doc.Source.MIME)
	}
	if got := doc.Node(doc.Root).Attrs["epub.title"]; got != "测试书" {
		t.Errorf("epub.title = %v", got)
	}
	var texts []string
	Walk(doc, func(n *Node) bool {
		if n.Text != "" {
			texts = append(texts, string(n.Type)+":"+n.Text)
		}
		return true
	})
	joined := strings.Join(texts, "|")
	if !strings.Contains(joined, "title:测试书") {
		t.Errorf("缺少书籍标题: %q", joined)
	}
	i1 := strings.Index(joined, "第一章")
	i2 := strings.Index(joined, "第二章")
	if i1 < 0 || i2 < 0 || i1 > i2 {
		t.Errorf("章节顺序/内容不符: %q", joined)
	}
	if !strings.Contains(joined, "第一章正文") || !strings.Contains(joined, "第二章正文") {
		t.Errorf("章节正文缺失: %q", joined)
	}
	if strings.Contains(joined, "辅助内容") {
		t.Errorf("linear=no 章节不应进入阅读序: %q", joined)
	}
	if strings.Contains(joined, "第一章标题") || strings.Contains(joined, "第二章标题") {
		t.Errorf("章节 <title> 不应重复产出: %q", joined)
	}
	// 标题节点：书籍标题 L1 + 章节 h1（HTML 后端口径 title）/h2（section_header）。
	if !strings.Contains(joined, ":第一章|") || !strings.Contains(joined, "section_header:第二章") {
		t.Errorf("章节标题类型不符: %q", joined)
	}
	// EPUB 脚注（epub:type=footnote）进入 notes 层而非正文流。
	var noteOK, bodyLeak bool
	Walk(doc, func(n *Node) bool {
		if n.Layer == LayerNotes && n.Text == "第二章脚注" && n.Attrs["html.part"] == "footnote" {
			noteOK = true
		}
		if n.Layer != LayerNotes && strings.Contains(n.Text, "第二章脚注") {
			bodyLeak = true
		}
		return true
	})
	if !noteOK {
		t.Error("EPUB 脚注未进入 notes 层（html.part=footnote）")
	}
	if bodyLeak {
		t.Error("脚注文本不应留在正文节点")
	}
}

// TestParseEPUBArchiveImages 验证 EPUB 章节图片按相对路径解析并写入
// ResourceStore（Media.Ref/元数据回填 + picture 节点；无存储时保留包内路径）。
func TestParseEPUBArchiveImages(t *testing.T) {
	data := buildTestEPUB(t)

	// 无存储：Ref 保留包内归一化路径。
	doc := parseSourceBytes(t, "book.epub", data)
	if len(doc.Media) != 1 || doc.Media[0].Ref != "OEBPS/images/a.png" {
		t.Fatalf("无存储时 Media = %+v", doc.Media)
	}
	var pics int
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pics++
			if n.Media == nil || n.Media.Index != 0 {
				t.Errorf("picture 引用不符: %+v", n.Media)
			}
		}
		return true
	})
	if pics != 1 {
		t.Errorf("picture 节点数 = %d, 期望 1", pics)
	}

	// 注入存储：字节写入、元数据回填。
	store := newMemStore()
	doc2, err := Parse(t.Context(), NewSource("book.epub", bytes.NewReader(data)), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(doc2.Media) != 1 {
		t.Fatalf("Media 数 = %d", len(doc2.Media))
	}
	m := doc2.Media[0]
	if m.Ref != "stored/a.png" || m.Name != "a.png" || m.MIMEType != "image/png" {
		t.Errorf("Media 元数据不符: %+v", m)
	}
	if got := store.written["a.png"]; !bytes.Equal(got, testPNG(t)) {
		t.Errorf("写入字节不符: %d 字节", len(got))
	}
	if m.Size != int64(len(testPNG(t))) || m.SHA256 == "" {
		t.Errorf("Size/SHA256 未回填: %+v", m)
	}
}

// TestParseEPUBSVGSpine 验证独立 SVG spine 项（image/svg+xml）的文本与
// 图片投影（对齐 DocVortex convert_svg_spine 的最小对应）。
func TestParseEPUBSVGSpine(t *testing.T) {
	entries := map[string]string{
		"mimetype":               "application/epub+zip",
		"META-INF/container.xml": `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`,
		"OEBPS/content.opf":      `<?xml version="1.0" encoding="utf-8"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>SVG 书</dc:title></metadata><manifest><item id="svg1" href="text/page.svg" media-type="image/svg+xml"/><item id="img1" href="images/a.png" media-type="image/png"/></manifest><spine><itemref idref="svg1"/></spine></package>`,
		"OEBPS/images/a.png":     string(testPNG(t)),
		"OEBPS/text/page.svg":    `<?xml version="1.0" encoding="UTF-8"?><svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink"><title>图表标题</title><text x="10" y="20">标签 <tspan>A</tspan></text><image xlink:href="../images/a.png"/></svg>`,
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		hdr := &zip.FileHeader{Name: name, Method: zip.Deflate}
		if name == "mimetype" {
			hdr.Method = zip.Store
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("zip: %v", err)
		}
		w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("svg.epub", bytes.NewReader(buf.Bytes())), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	txt := collectText(doc)
	if !strings.Contains(txt, "图表标题") || !strings.Contains(txt, "标签 A") {
		t.Errorf("SVG 文本缺失: %q", txt)
	}
	if len(doc.Media) != 1 || doc.Media[0].Ref != "stored/a.png" || !bytes.Equal(store.written["a.png"], testPNG(t)) {
		t.Errorf("SVG 图片媒体不符: %+v", doc.Media)
	}
	pics := 0
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pics++
		}
		return true
	})
	if pics != 1 {
		t.Errorf("SVG picture 节点数 = %d, 期望 1", pics)
	}
}

// TestParseHTMLFootnotes 验证通用 HTML 的脚注语义（epub:type / class token）
// 进入 notes 层。
func TestParseHTMLFootnotes(t *testing.T) {
	data := `<html><head><title>脚注页</title></head><body><p>正文段落</p><div class="footnote"><p>类名脚注</p></div><aside epub:type="endnote"><p>尾注内容</p></aside></body></html>`
	doc := parseSource(t, "notes.html", data)
	notes := map[string]string{}
	var bodyHasNote bool
	Walk(doc, func(n *Node) bool {
		if n.Layer == LayerNotes {
			if part, _ := n.Attrs["html.part"].(string); part != "" {
				notes[n.Text] = part
			}
		} else if strings.Contains(n.Text, "类名脚注") || strings.Contains(n.Text, "尾注内容") {
			bodyHasNote = true
		}
		return true
	})
	if notes["类名脚注"] != "footnote" || notes["尾注内容"] != "endnote" {
		t.Errorf("HTML 脚注 notes 层不符: %+v", notes)
	}
	if bodyHasNote {
		t.Error("脚注文本不应留在正文")
	}
}
