package owl

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

func buildTestEPUB(t *testing.T) []byte {
	t.Helper()
	entries := []struct {
		name, body string
		stored     bool
	}{
		{"mimetype", "application/epub+zip", true},
		{"META-INF/container.xml", `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`, false},
		{"OEBPS/content.opf", `<?xml version="1.0" encoding="utf-8"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>测试书</dc:title></metadata><manifest><item id="ch1" href="text/ch1.xhtml" media-type="application/xhtml+xml"/><item id="ch2" href="text/ch2.xhtml" media-type="application/xhtml+xml"/><item id="aux" href="text/aux.xhtml" media-type="application/xhtml+xml"/><item id="img1" href="images/a.png" media-type="image/png"/></manifest><spine><itemref idref="ch1"/><itemref idref="ch2"/><itemref idref="aux" linear="no"/></spine></package>`, false},
		{"OEBPS/text/ch1.xhtml", `<?xml version="1.0" encoding="utf-8"?><html xmlns="http://www.w3.org/1999/xhtml"><head><title>第一章标题</title></head><body><h1>第一章</h1><p>第一章正文</p></body></html>`, false},
		{"OEBPS/text/ch2.xhtml", `<?xml version="1.0" encoding="utf-8"?><html xmlns="http://www.w3.org/1999/xhtml"><head><title>第二章标题</title></head><body><h2>第二章</h2><p>第二章正文</p></body></html>`, false},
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
}
