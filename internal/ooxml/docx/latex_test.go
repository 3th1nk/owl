package docx

// LaTeX 数学子集解析与 OMML 写出测试：往返对拍（latex → OMML →
// ommlToLatex 读方向还原，方言严格互为镜像）、非法输入失败、
// MathML 断言在根包 export_math_test.go。

import (
	"strings"
	"testing"

	"github.com/3th1nk/owl/internal/ooxml"
)

// latexRoundTrip 经 reader 全路径回拍：OMML XML → TreeNode → ommlToLatex。
func latexRoundTrip(t *testing.T, omml string) string {
	t.Helper()
	tree, err := ooxml.ParseTree([]byte(`<m:oMath xmlns:m="http://schemas.openxmlformats.org/officeDocument/2006/math">` + omml + `</m:oMath>`))
	if err != nil {
		t.Fatalf("OMML XML 解析失败: %v", err)
	}
	// ParseTree 的根是合成外壳；定位 oMath 子树。
	om := tree.Child("oMath")
	if om == nil {
		om = tree
	}
	return strings.TrimSpace(ommlToLatex(om))
}

func TestLatexOMMLRoundTrip(t *testing.T) {
	cases := []struct{ in, want string }{
		{`\frac{a}{b}`, `\frac{a}{b}`},
		{`x^{2}+y_{1}`, `x^{2}+y_{1}`},
		{`x^{a}_{b}`, `x_{b}^{a}`}, // reader 的 sSubSup 输出序为下标在前
		{`\sqrt{x}`, `\sqrt{x}`},
		{`\sqrt[3]{x}`, `\sqrt[3]{x}`},
		{`\left(a+b\right)`, `\left(a+b\right)`},
		{`\alpha+\beta`, `\alpha+\beta`},     // reader 输出规范形态为宏
		{`a\times b\le c`, `a\times b\le c`}, // 同上
		{`\infty`, `\infty`},                 // 同上
		{`\sin x`, `\sin x`},                 // 函数应用：正体名 + 空格 + 参数
		{`\lim_{n}`, `lim_{n}`},              // limlow 渲染为 lim 正体 + 下限
		{`\sum_{i=1}^{n}a_{i}`, `\sum_{i=1}^{n} a_{i}`},
		{`\int_{0}^{1}f(x)dx`, `\int_{0}^{1} f(x)dx`},
		{`\overline{x}`, `\overline{x}`},
		{`\begin{matrix}a&b\\c&d\end{matrix}`, `\begin{matrix}a & b \\ c & d\end{matrix}`}, // reader 渲染带空格
	}
	for _, tc := range cases {
		omml := LatexToOMML(tc.in)
		if omml == "" {
			t.Errorf("%q: OMML 输出为空（解析失败）", tc.in)
			continue
		}
		if got := latexRoundTrip(t, omml); got != tc.want {
			t.Errorf("%q: 往返不符\n got %q\nwant %q", tc.in, got, tc.want)
		}
	}
}

// TestLatexParseFailures 严格非法输入必须失败（供导出侧降级）。
func TestLatexParseFailures(t *testing.T) {
	for _, bad := range []string{`{未闭合`, `\frac{a}`, `\frac`, `\left(a`} {
		if omml := LatexToOMML(bad); omml != "" {
			t.Errorf("%q: 应解析失败，得到 %q", bad, omml)
		}
	}
}

// TestLatexPartialTolerance 宽容输入（缺参宏）产出部分结果不算失败。
func TestLatexPartialTolerance(t *testing.T) {
	if omml := LatexToOMML(`x^`); omml == "" {
		t.Logf(`x^ 缺上标：容忍为空或部分结果（现返回 %q）`, omml)
	}
}
