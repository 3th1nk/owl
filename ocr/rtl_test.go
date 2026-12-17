package ocr

// OCR 路径 RTL 归一与外部识别模型目录选项的约束测试。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRTLNormalize RTL 脚本视觉序→逻辑序归一：
// 识别模型输出视觉序（倒的），整行反转还原；非 RTL 行原样返回。
func TestRTLNormalize(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"ملاعلاب ابحرم", "مرحبا بالعالم"}, // 视觉序 → 逻辑序
		{"", ""},
		{"Hello world", "Hello world"},
		{"中文行文本", "中文行文本"},
		{"abc م", "abc م"}, // RTL 字符未过半：原样
		{"안녕하세요", "안녕하세요"},
	}
	for _, c := range cases {
		if got := rtlNormalize(c.in); got != c.want {
			t.Errorf("rtlNormalize(%q) = %q, 期望 %q", c.in, got, c.want)
		}
	}
}

// TestIsRTLChar 范围判定：阿拉伯基本区、希伯来、呈现形式算，拉丁/中文/数字不算。
func TestIsRTLChar(t *testing.T) {
	rtl := []rune{'م', 'ا', 'ש', 'א', '\uFB1D', '\uFE70'}
	not := []rune{'a', '中', '1', ' ', '한'}
	for _, r := range rtl {
		if !isRTLChar(r) {
			t.Errorf("isRTLChar(%q) 应为 true", r)
		}
	}
	for _, r := range not {
		if isRTLChar(r) {
			t.Errorf("isRTLChar(%q) 应为 false", r)
		}
	}
}

// TestRecModelDirMissingErrors WithRecModelDir 指向缺 rec.onnx 的目录：
// 构造期即报错，不能到识别时才失败。
func TestRecModelDirMissingErrors(t *testing.T) {
	dir := t.TempDir()
	eng, err := New(WithRecModelDir(dir))
	if err == nil {
		eng.Close()
		t.Fatal("目录缺 rec.onnx 应返回错误")
	}
	if !strings.Contains(err.Error(), "rec.onnx") {
		t.Errorf("错误信息应提到 rec.onnx, 实得: %v", err)
	}
}

// TestRecModelDirBadOnnxErrors 目录里有 rec.onnx 但不是有效 ONNX：报错。
func TestRecModelDirBadOnnxErrors(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "rec.onnx"), []byte("not an onnx"), 0o644); err != nil {
		t.Fatal(err)
	}
	eng, err := New(WithRecModelDir(dir))
	if err == nil {
		eng.Close()
		t.Fatal("损坏的 rec.onnx 应返回错误")
	}
}
