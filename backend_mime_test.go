package owl

import (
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
