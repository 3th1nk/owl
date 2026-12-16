package ocr_test

// 后端选择的行为约束：未注册的后端名必须返回错误而不是让进程崩掉
// （compute.NewWithConfig 在后端未注册时 panic，如 linux 上未导入 mps）。

import (
	"strings"
	"testing"

	"github.com/3th1nk/owl/ocr"
)

func TestUnknownBackendReturnsError(t *testing.T) {
	eng, err := ocr.New(ocr.WithBackend("no-such-backend"))
	if err == nil {
		eng.Close()
		t.Fatal("未注册后端名应返回错误")
	}
	if !strings.Contains(err.Error(), "no-such-backend") {
		t.Errorf("错误信息应含后端名,实得: %v", err)
	}
}
