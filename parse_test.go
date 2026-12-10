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

func TestParseUnsupportedFormat(t *testing.T) {
	_, err := Parse(t.Context(), NewSource("文档.pdf", strings.NewReader("%PDF-1.7\n垃圾内容")))
	if !errors.Is(err, ErrUnsupported) {
		t.Errorf("PDF 应返回 ErrUnsupported, 得到 %v", err)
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
	// 已取消的 context：解析仍可能成功完成（轻格式不检查 ctx），
	// 此处只验证接口不崩溃。
	if _, err := Parse(ctx, NewSource("a.txt", strings.NewReader("内容"))); err != nil {
		t.Logf("取消的 context 下解析返回: %v", err)
	}
}
