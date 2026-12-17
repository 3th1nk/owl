package owl

import (
	"bytes"
	"strings"
	"testing"
)

func TestParseMHTML(t *testing.T) {
	data := "MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/related; boundary=\"boundary42\"\r\n" +
		"Content-Location: http://example.com/page.html\r\n\r\n" +
		"--boundary42\r\n" +
		"Content-Type: text/html; charset=utf-8\r\n" +
		"Content-Transfer-Encoding: quoted-printable\r\n" +
		"Content-Location: http://example.com/page.html\r\n\r\n" +
		"<html><head><title>Test Page</title></head><body><h1>Hello MHTML</h1><p>Body=20text=20=E4=BD=A0=E5=A5=BD</p></body></html>\r\n" +
		"--boundary42\r\n" +
		"Content-Type: image/png\r\n" +
		"Content-Transfer-Encoding: base64\r\n" +
		"Content-Location: http://example.com/a.png\r\n\r\n" +
		"iVBORw0KGgo=\r\n" +
		"--boundary42--\r\n"
	doc := parseSource(t, "page.mht", data)
	if doc.Format != FormatMHTML {
		t.Fatalf("Format = %q, 期望 mhtml", doc.Format)
	}
	if doc.Source.MIME != "multipart/related" {
		t.Errorf("MIME = %q", doc.Source.MIME)
	}
	var sb strings.Builder
	hasTitle := false
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTitle && n.Text == "Test Page" {
			hasTitle = true
		}
		if n.Text != "" {
			sb.WriteString(n.Text + "\n")
		}
		return true
	})
	text := sb.String()
	if !hasTitle {
		t.Errorf("缺少 HTML 原标题: %q", text)
	}
	if !strings.Contains(text, "Hello MHTML") || !strings.Contains(text, "你好") {
		t.Errorf("正文缺失: %q", text)
	}
	if doc.Node(doc.Root).Attrs["mhtml.mode"] != "html" {
		t.Errorf("mhtml.mode = %v", doc.Node(doc.Root).Attrs["mhtml.mode"])
	}
}

// TestParseMHTMLArchiveImages 验证 MHTML 归档图片按相对 Content-Location
// 与 cid:Content-ID 解析，经 HTML 媒体链路写入 ResourceStore。
func TestParseMHTMLArchiveImages(t *testing.T) {
	data := "MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/related; boundary=\"b1\"\r\n" +
		"Content-Location: http://example.com/dir/page.html\r\n\r\n" +
		"--b1\r\n" +
		"Content-Type: text/html; charset=utf-8\r\n" +
		"Content-Location: http://example.com/dir/page.html\r\n\r\n" +
		`<html><body><p>正文<img src="a.png"/><img src="cid:img1@example"/><img src="missing.png"/></p></body></html>` + "\r\n" +
		"--b1\r\n" +
		"Content-Type: image/png\r\n" +
		"Content-Transfer-Encoding: base64\r\n" +
		"Content-Location: http://example.com/dir/a.png\r\n\r\n" +
		"iVBORw0KGgo=\r\n" +
		"--b1\r\n" +
		"Content-Type: image/png\r\n" +
		"Content-ID: <img1@example>\r\n\r\n" +
		"CIDBYTES\r\n" +
		"--b1--\r\n"
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("page.mht", bytes.NewReader([]byte(data))), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(doc.Media) != 3 {
		t.Fatalf("Media 数 = %d, 期望 3: %+v", len(doc.Media), doc.Media)
	}
	// 相对 URL 解析匹配 Content-Location。
	m0 := doc.Media[0]
	if m0.Ref != "stored/a.png" || m0.MIMEType != "image/png" {
		t.Errorf("相对 URL 图片媒体不符: %+v", m0)
	}
	if got := store.written["a.png"]; !bytes.Equal(got, []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}) {
		t.Errorf("a.png 写入字节不符: %x", got)
	}
	// cid: 匹配 Content-ID（尖括号剥离）。
	m1 := doc.Media[1]
	if m1.Ref != "stored/img1@example" || !bytes.Equal(store.written["img1@example"], []byte("CIDBYTES")) {
		t.Errorf("cid 图片媒体不符: %+v: %q", m1, store.written["img1@example"])
	}
	// 未命中的图片保持原始 src。
	if doc.Media[2].Ref != "missing.png" {
		t.Errorf("未命中图片 Ref = %q", doc.Media[2].Ref)
	}
}

func TestParseMHTMLPlainFallback(t *testing.T) {
	data := "MIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n\r\n" +
		"纯文本 MHTML 正文\r\n"
	doc := parseSource(t, "plain.mhtml", data)
	if doc.Node(doc.Root).Attrs["mhtml.mode"] != "text" {
		t.Errorf("mhtml.mode = %v", doc.Node(doc.Root).Attrs["mhtml.mode"])
	}
	if !strings.Contains(Text(doc), "纯文本 MHTML 正文") {
		t.Errorf("正文缺失: %q", Text(doc))
	}
}

func TestParseEML(t *testing.T) {
	data := "From: =?UTF-8?B?5byg5LiJ?= <zhang@example.com>\r\n" +
		"To: li@example.com\r\n" +
		"Subject: =?UTF-8?B?5rWL6K+V6YKu5Lu2?=\r\n" +
		"Date: Wed, 17 Dec 2025 10:00:00 +0800\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/alternative; boundary=\"alt\"\r\n\r\n" +
		"--alt\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n纯文本正文\r\n" +
		"--alt\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" +
		"<html><body><h2>章节标题</h2><p>HTML 正文</p></body></html>\r\n" +
		"--alt--\r\n"
	doc := parseSource(t, "mail.eml", data)
	if doc.Format != FormatEML {
		t.Fatalf("Format = %q, 期望 eml", doc.Format)
	}
	if doc.Source.MIME != "message/rfc822" {
		t.Errorf("MIME = %q", doc.Source.MIME)
	}
	root := doc.Node(doc.Root)
	if root.Attrs["eml.subject"] != "测试邮件" {
		t.Errorf("subject = %v", root.Attrs["eml.subject"])
	}
	if root.Attrs["eml.from"] != "张三 <zhang@example.com>" {
		t.Errorf("from = %v", root.Attrs["eml.from"])
	}
	if root.Attrs["eml.date"] != "Wed, 17 Dec 2025 10:00:00 +0800" {
		t.Errorf("date = %v", root.Attrs["eml.date"])
	}
	if root.Attrs["eml.mode"] != "html" {
		t.Errorf("eml.mode = %v", root.Attrs["eml.mode"])
	}
	var sb strings.Builder
	hasTitle := false
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTitle && n.Text == "测试邮件" {
			hasTitle = true
		}
		if n.Text != "" {
			sb.WriteString(n.Text + "\n")
		}
		return true
	})
	text := sb.String()
	if !hasTitle {
		t.Errorf("Subject 未产出标题节点: %q", text)
	}
	if !strings.Contains(text, "章节标题") || !strings.Contains(text, "HTML 正文") {
		t.Errorf("HTML 正文缺失: %q", text)
	}
	if strings.Contains(text, "纯文本正文") {
		t.Errorf("应优先 HTML 正文而非纯文本: %q", text)
	}
}

func TestParseEMLPlain(t *testing.T) {
	data := "From: a@example.com\r\nSubject: Plain Mail\r\n\r\n第一段\r\n\r\n第二段\r\n"
	doc := parseSource(t, "plain.eml", data)
	if got := doc.Node(doc.Root).Attrs["eml.mode"]; got != "text" {
		t.Errorf("eml.mode = %v", got)
	}
	txt := Text(doc)
	if !strings.Contains(txt, "第一段") || !strings.Contains(txt, "第二段") {
		t.Errorf("正文缺失: %q", txt)
	}
}

// TestParseMHTMLRootBaseSrcset 验证 MHTML multipart/related start 根部件
// 选择、HTML <base href> 相对解析与 img srcset 归档回退（对齐 DocVortex）。
func TestParseMHTMLRootBaseSrcset(t *testing.T) {
	data := "MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/related; boundary=\"b2\"; start=\"main@id\"\r\n\r\n" +
		"--b2\r\n" +
		"Content-Type: text/html; charset=utf-8\r\n" +
		"Content-ID: <wrong@id>\r\n" +
		"Content-Location: http://example.com/wrong.html\r\n\r\n" +
		"<html><body><p>错误根文本</p></body></html>\r\n" +
		"--b2\r\n" +
		"Content-Type: text/html; charset=utf-8\r\n" +
		"Content-ID: <main@id>\r\n" +
		"Content-Location: http://example.com/dir/page.html\r\n\r\n" +
		`<html><head><base href="http://example.com/sub/"/></head><body><p>主体文本<img src="pic.png"/><img src="fallback.png" srcset="fallback.png 1x, real.png 2x"/></p></body></html>` + "\r\n" +
		"--b2\r\n" +
		"Content-Type: image/png\r\n" +
		"Content-Location: http://example.com/sub/pic.png\r\n\r\n" +
		"PIC\r\n" +
		"--b2\r\n" +
		"Content-Type: image/png\r\n" +
		"Content-Location: http://example.com/sub/real.png\r\n\r\n" +
		"REAL\r\n" +
		"--b2--\r\n"
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("page.mht", bytes.NewReader([]byte(data))), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	txt := collectText(doc)
	if !strings.Contains(txt, "主体文本") || strings.Contains(txt, "错误根文本") {
		t.Errorf("start 根部件选择不符: %q", txt)
	}
	if len(doc.Media) != 2 {
		t.Fatalf("Media 数 = %d, 期望 2: %+v", len(doc.Media), doc.Media)
	}
	if doc.Media[0].Ref != "stored/pic.png" || string(store.written["pic.png"]) != "PIC" {
		t.Errorf("base href 图片解析不符: %+v %q", doc.Media[0], store.written["pic.png"])
	}
	if doc.Media[1].Ref != "stored/real.png" || string(store.written["real.png"]) != "REAL" {
		t.Errorf("srcset 回退图片解析不符: %+v %q", doc.Media[1], store.written["real.png"])
	}
}
