package font

import "testing"

// Decode-reliability reporting (DecodeExState): the untrusted flag marks text
// produced without positive mapping evidence. It drives the selective OCR
// fallback and must not change the decoded text.

func TestDecodeTrustSimple(t *testing.T) {
	// Declared encoding table: trusted.
	f := &Font{Kind: KindSimple, Encoding: "WinAnsiEncoding"}
	if _, _, untrusted := f.DecodeExState([]byte("Hi")); untrusted {
		t.Errorf("declared WinAnsi reported untrusted")
	}
	// No declared encoding, no built-in, no ToUnicode: speculative default-table
	// decode is unproven.
	g := &Font{Kind: KindSimple}
	if _, _, untrusted := g.DecodeExState([]byte("Hi")); !untrusted {
		t.Errorf("undeclared simple font reported trusted")
	}
	// Embedded CFF built-in encoding: trusted.
	h := &Font{Kind: KindSimple, Builtin: &[256]rune{}}
	h.Builtin['H'] = 'H'
	if _, _, untrusted := h.DecodeExState([]byte("H")); untrusted {
		t.Errorf("built-in encoding reported untrusted")
	}
	// ToUnicode override on a declared table: trusted.
	cmap := ParseCMap("beginbfchar\n<41> <4E2D>\nendbfchar")
	k := &Font{Kind: KindSimple, Encoding: "WinAnsiEncoding", ToUnicode: cmap}
	if _, _, untrusted := k.DecodeExState([]byte{0x41}); untrusted {
		t.Errorf("ToUnicode override reported untrusted")
	}
	// Nil font: raw passthrough is unproven.
	if _, _, untrusted := (*Font)(nil).DecodeExState([]byte("Hi")); !untrusted {
		t.Errorf("nil font reported trusted")
	}
}

func TestDecodeTrustType0(t *testing.T) {
	// ToUnicode hit: trusted.
	cmap := ParseCMap("beginbfchar\n<4E2D> <4E2D>\nendbfchar")
	f := &Font{Kind: KindType0, ToUnicode: cmap}
	text, _, untrusted := f.DecodeExState([]byte{0x4E, 0x2D})
	if text != "中" || untrusted {
		t.Errorf("ToUnicode hit: text=%q untrusted=%v", text, untrusted)
	}
	// ToUnicode miss (uncovered CID produces nothing, poppler parity): the
	// decode is positive-failure evidence -> untrusted.
	g := &Font{Kind: KindType0, ToUnicode: cmap}
	if _, _, untrusted := g.DecodeExState([]byte{0xFF, 0xFF}); !untrusted {
		t.Errorf("ToUnicode miss reported trusted")
	}
	// No Unicode source at all (identity CID passthrough, poppler parity):
	// unproven mapping -> untrusted.
	h := &Font{Kind: KindType0}
	text, _, untrusted = h.DecodeExState([]byte{0x4E, 0x2D})
	if text != "\u4E2D" || !untrusted {
		t.Errorf("identity passthrough: text=%q untrusted=%v", text, untrusted)
	}
}

func TestDecodeTrustTextUnchanged(t *testing.T) {
	// The trust report must not alter DecodeEx results: compare both entry
	// points on the same inputs.
	cmap := ParseCMap("beginbfchar\n<4E2D> <4E2D>\n<6587> <6587>\nendbfchar")
	for _, f := range []*Font{
		{Kind: KindSimple, Encoding: "WinAnsiEncoding"},
		{Kind: KindSimple},
		{Kind: KindType0, ToUnicode: cmap},
		{Kind: KindType0},
	} {
		data := []byte{0x4E, 0x2D, 0x65, 0x87, 0x41}
		a, l := f.DecodeEx(data)
		b, l2, _ := f.DecodeExState(data)
		if a != b || l != l2 {
			t.Errorf("DecodeEx %q/%v vs DecodeExState %q/%v", a, l, b, l2)
		}
	}
}
