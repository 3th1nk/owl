package ocr

// RTL normalization on the OCR path: recognition models output line text for
// RTL scripts in **visual order** (character order left-to-right as seen in the
// image, i.e. "م ل ا ع ل ا ب ..."), while logical order should follow the
// original text ("مرحبا بالعالم"). The PDF text path already had RTL
// normalization (assembly layer's isRTLText/bidiLine); the image/scan path did
// not -- after multilingual recognition was added, Arabic and other RTL script
// output came out reversed.
//
// Criterion: decide per line (RTL characters over half -> RTL) and reverse the
// whole line by rune. Mixed lines (digits/Latin inside RTL text) are not split
// at run level -- a simplification at the same line-level granularity as the
// PDF path.

// isRTLChar reports whether r is a bidirectional RTL character (major scripts:
// Hebrew, Arabic, Syriac, Thaana, NKo, Samaritan, Mandaic).
func isRTLChar(r rune) bool {
	switch {
	case r >= 0x0590 && r <= 0x05FF: // Hebrew
		return true
	case r >= 0x0600 && r <= 0x07BF: // Arabic, Syriac, Arabic Supplement
		return true
	case r >= 0x0800 && r <= 0x083F: // Samaritan
		return true
	case r >= 0x0840 && r <= 0x085F: // Mandaic
		return true
	case r >= 0x08A0 && r <= 0x08FF: // Arabic Extended-A
		return true
	case r >= 0xFB1D && r <= 0xFDFF: // Hebrew/Arabic presentation forms
		return true
	case r >= 0xFE70 && r <= 0xFEFF: // Arabic Supplement-B
		return true
	}
	return false
}

// rtlNormalize converts visual-order RTL line text to logical order; non-RTL
// lines are returned unchanged.
func rtlNormalize(s string) string {
	if s == "" {
		return s
	}
	rtl, total := 0, 0
	for _, r := range s {
		if r == ' ' || r == '\n' {
			continue
		}
		total++
		if isRTLChar(r) {
			rtl++
		}
	}
	if total == 0 || rtl*2 <= total {
		return s
	}
	rs := []rune(s)
	for i, j := 0, len(rs)-1; i < j; i, j = i+1, j-1 {
		rs[i], rs[j] = rs[j], rs[i]
	}
	return string(rs)
}

// rtlNormalizeAll normalizes a batch in place, preserving order.
func rtlNormalizeAll(texts []string) {
	for i, t := range texts {
		texts[i] = rtlNormalize(t)
	}
}
