package owl

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestParseSourceMetadata(t *testing.T) {
	doc := parseSource(t, "样例.txt", "内容")
	if doc.Schema != SchemaVersion {
		t.Errorf("schema = %d, 期望 %d", doc.Schema, SchemaVersion)
	}
	if doc.Format != FormatText {
		t.Errorf("format = %q, 期望 %q", doc.Format, FormatText)
	}
	if doc.Source.MIME != "text/plain" {
		t.Errorf("mime = %q, 期望 text/plain", doc.Source.MIME)
	}
	if doc.Source.Size != int64(len("内容")) {
		t.Errorf("size = %d, 期望 %d", doc.Source.Size, len("内容"))
	}
	if len(doc.Source.SHA256) != 64 {
		t.Errorf("sha256 长度 = %d, 期望 64", len(doc.Source.SHA256))
	}
}

func TestParseBrokenDocumentErrors(t *testing.T) {
	// 已支持格式的内容损坏时返回解析错误（而非 ErrUnsupported 占位）。
	_, err := Parse(t.Context(), NewSource("文档.pdf", strings.NewReader("%PDF-1.7\n垃圾内容")))
	if err == nil || errors.Is(err, ErrUnsupported) {
		t.Errorf("损坏 PDF 应返回解析错误, 得到 %v", err)
	}
	_, err = Parse(t.Context(), NewSource("空.docx", strings.NewReader("PK\x03\x04残")))
	if err == nil {
		t.Error("损坏 DOCX 应返回解析错误")
	}
}

func TestParseUnknownFormat(t *testing.T) {
	_, err := Parse(t.Context(), NewSource("未知.bin", strings.NewReader("\x00\x01\x02\x03")))
	if !errors.Is(err, ErrUnknownFormat) {
		t.Errorf("二进制乱流应返回 ErrUnknownFormat, 得到 %v", err)
	}
}

func TestParseEmptySource(t *testing.T) {
	if _, err := Parse(t.Context(), NewSource("空.txt", strings.NewReader(""))); !errors.Is(err, ErrEmptySource) {
		t.Errorf("空输入应返回 ErrEmptySource, 得到 %v", err)
	}
	if _, err := Parse(t.Context(), nil); !errors.Is(err, ErrEmptySource) {
		t.Errorf("nil 输入应返回 ErrEmptySource, 得到 %v", err)
	}
}

func TestParseContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	// 已取消的 context：全部格式（含轻格式）立即返回取消错误
	//（设计十二章"全部接口接受 context"）。
	if _, err := Parse(ctx, NewSource("a.txt", strings.NewReader("内容"))); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消的 context 下解析应返回 context.Canceled, 得到 %v", err)
	}
}
