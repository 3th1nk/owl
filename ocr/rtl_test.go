package ocr

// Constraint tests for OCR-path RTL normalization and the external recognition
// model directory option.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRTLNormalize verifies visual-order -> logical-order normalization for RTL
// scripts: the recognition model outputs visual order (reversed); reversing
// the whole line restores it; non-RTL lines are returned unchanged.
func TestRTLNormalize(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"ملاعلاب ابحرم", "مرحبا بالعالم"}, // visual order -> logical order
		{"", ""},
		{"Hello world", "Hello world"},
		{"中文行文本", "中文行文本"},
		{"abc م", "abc م"}, // RTL characters not over half: unchanged
		{"안녕하세요", "안녕하세요"},
	}
	for _, c := range cases {
		if got := rtlNormalize(c.in); got != c.want {
			t.Errorf("rtlNormalize(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestIsRTLChar range checks: Arabic base block, Hebrew and presentation forms
// count; Latin/Chinese/digits do not.
func TestIsRTLChar(t *testing.T) {
	rtl := []rune{'م', 'ا', 'ש', 'א', '\uFB1D', '\uFE70'}
	not := []rune{'a', '中', '1', ' ', '한'}
	for _, r := range rtl {
		if !isRTLChar(r) {
			t.Errorf("isRTLChar(%q) should be true", r)
		}
	}
	for _, r := range not {
		if isRTLChar(r) {
			t.Errorf("isRTLChar(%q) should be false", r)
		}
	}
}

// TestRecModelDirMissingErrors: WithRecModelDir pointing at a directory missing
// rec.onnx errors at construction, not at recognition time.
func TestRecModelDirMissingErrors(t *testing.T) {
	dir := t.TempDir()
	eng, err := New(WithRecModelDir(dir))
	if err == nil {
		eng.Close()
		t.Fatal("missing rec.onnx in directory should return an error")
	}
	if !strings.Contains(err.Error(), "rec.onnx") {
		t.Errorf("error message should mention rec.onnx, got: %v", err)
	}
}

// TestRecModelDirBadOnnxErrors: rec.onnx exists in the directory but is not
// valid ONNX: returns an error.
func TestRecModelDirBadOnnxErrors(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "rec.onnx"), []byte("not an onnx"), 0o644); err != nil {
		t.Fatal(err)
	}
	eng, err := New(WithRecModelDir(dir))
	if err == nil {
		eng.Close()
		t.Fatal("corrupt rec.onnx should return an error")
	}
}
