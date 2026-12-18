package docx

import (
	"testing"

	"github.com/3th1nk/owl/internal/ooxml"
)

func TestOMMLToLatex(t *testing.T) {
	cases := []struct {
		name string
		xml  string
		want string
	}{
		{
			name: "quadratic formula (fraction+radical+sub/superscript+plus-minus)",
			xml: `<m:oMath xmlns:m="urn:m">
				<m:r><m:t>x=</m:t></m:r>
				<m:f>
					<m:num><m:r><m:t>−b±</m:t></m:r><m:rad><m:radPr><m:degHide m:val="1"/></m:radPr><m:e><m:sSup><m:e><m:r><m:t>b</m:t></m:r></m:e><m:sup><m:r><m:t>2</m:t></m:r></m:sup></m:sSup><m:r><m:t>−4ac</m:t></m:r></m:e></m:rad></m:num>
					<m:den><m:r><m:t>2a</m:t></m:r></m:den>
				</m:f>
			</m:oMath>`,
			want: `x=\frac{-b\pm\sqrt{b^{2}-4ac}}{2a}`,
		},
		{
			name: "n-ary sum and default integral",
			xml: `<m:oMath xmlns:m="urn:m">
				<m:nary><m:naryPr><m:chr m:val="∑"/></m:naryPr><m:sub><m:r><m:t>i=1</m:t></m:r></m:sub><m:sup><m:r><m:t>n</m:t></m:r></m:sup><m:e><m:sSub><m:e><m:r><m:t>x</m:t></m:r></m:e><m:sub><m:r><m:t>i</m:t></m:r></m:sub></m:sSub></m:e></m:nary>
				<m:r><m:t>=</m:t></m:r>
				<m:nary><m:sub><m:r><m:t>0</m:t></m:r></m:sub><m:sup><m:r><m:t>∞</m:t></m:r></m:sup><m:e><m:r><m:t>f(t)dt</m:t></m:r></m:e></m:nary>
			</m:oMath>`,
			want: `\sum_{i=1}^{n} x_{i}=\int_{0}^{\infty} f(t)dt`,
		},
		{
			name: "cube root and sub/superscript",
			xml: `<m:oMath xmlns:m="urn:m">
				<m:rad><m:deg><m:r><m:t>3</m:t></m:r></m:deg><m:e><m:sSubSup><m:e><m:r><m:t>a</m:t></m:r></m:e><m:sub><m:r><m:t>k</m:t></m:r></m:sub><m:sup><m:r><m:t>2</m:t></m:r></m:sup></m:sSubSup></m:e></m:rad>
			</m:oMath>`,
			want: `\sqrt[3]{a_{k}^{2}}`,
		},
		{
			name: "matrix and delimiter brackets",
			xml: `<m:oMath xmlns:m="urn:m">
				<m:d><m:dPr><m:begChr m:val="["/><m:endChr m:val="]"/></m:dPr><m:e>
					<m:m><m:mr><m:e><m:r><m:t>1</m:t></m:r></m:e><m:e><m:r><m:t>0</m:t></m:r></m:e></m:mr><m:mr><m:e><m:r><m:t>0</m:t></m:r></m:e><m:e><m:r><m:t>1</m:t></m:r></m:e></m:mr></m:m>
				</m:e></m:d>
			</m:oMath>`,
			want: `\left[\begin{matrix}1 & 0 \\ 0 & 1\end{matrix}\right]`,
		},
		{
			name: "functions, limits, accents, Greek letters without gluing",
			xml: `<m:oMath xmlns:m="urn:m">
				<m:limLow><m:e><m:r><m:t>lim</m:t></m:r></m:e><m:lim><m:r><m:t>x→0</m:t></m:r></m:lim></m:limLow>
				<m:func><m:fName><m:r><m:t>sin</m:t></m:r></m:fName><m:e><m:r><m:t>αx</m:t></m:r></m:e></m:func>
				<m:r><m:t>+</m:t></m:r>
				<m:acc><m:accPr><m:chr m:val="→"/></m:accPr><m:e><m:r><m:t>v</m:t></m:r></m:e></m:acc>
			</m:oMath>`,
			want: `\lim_{x\rightarrow0}\sin \alpha x+\vec{v}`,
		},
		{
			name: "equation array and over/under braces",
			xml: `<m:oMath xmlns:m="urn:m">
				<m:eqArr><m:e><m:bar><m:e><m:r><m:t>x</m:t></m:r></m:e></m:bar><m:r><m:t>=1</m:t></m:r></m:e><m:e><m:groupChr><m:groupChrPr><m:pos m:val="bot"/></m:groupChrPr><m:e><m:r><m:t>a+b</m:t></m:r></m:e></m:groupChr></m:e></m:eqArr>
			</m:oMath>`,
			want: `\begin{aligned}\overline{x}=1 \\ \underbrace{a+b}\end{aligned}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, _ := ooxml.ParseTree([]byte(tc.xml))
			if got := ommlToLatex(root); got != tc.want {
				t.Errorf("ommlToLatex =\n  %q\nwant:\n  %q", got, tc.want)
			}
		})
	}
}
