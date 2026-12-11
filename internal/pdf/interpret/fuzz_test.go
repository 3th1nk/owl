package interpret

import "testing"

// FuzzContent 内容流词法模糊测试（设计十二章强制项：内容流词法启用
// 原生 fuzz）。覆盖算子分派、操作数栈、文本解码与字体回退，输出
// 上限截断保证快速失败。
func FuzzContent(f *testing.F) {
	f.Add([]byte("BT /F1 12 Tf 72 720 Td (Hello) Tj ET"))
	f.Add([]byte("BT [ (a) -20 (b) ] TJ ET 100 100 m 200 200 l S"))
	f.Add([]byte("/Fm0 Do q Q 0.5 0 0.5 rg re f"))
	f.Add([]byte("] [ ) <ff> \\401 TJ"))

	f.Fuzz(func(t *testing.T, content []byte) {
		in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 4096)
		in.Run(content, nil)
	})
}
