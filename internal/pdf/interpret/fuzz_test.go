package interpret

import "testing"

// FuzzContent fuzzes content stream tokenization (design ch. 12 mandatory
// item: native fuzz for content stream parsing). Covers operator dispatch,
// operand stack, text decoding, and font fallbacks; the output cap truncates
// to keep failures fast.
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
