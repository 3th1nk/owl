package raster

import (
	_ "embed"
	"sync"
)

// droidSansFallback is the fallback glyph source for non-embedded fonts:
// CJK/symbol glyphs for non-embedded CID/Type0 fonts (same font as the GS
// and MuPDF CIDFSubst fallback, behavior aligned), plus most symbol-block
// glyphs for non-embedded Symbol/ZapfDingbats. Apache License 2.0 (The
// Android Open Source Project, see NOTICE); SHA-256 registered for the
// ghostpdl CIDFSubst distribution.
//
//go:embed data/DroidSansFallback.ttf
var droidSansFallback []byte

var (
	droidOnce sync.Once
	droidSF   *sfntFont
)

// droidSFNT returns the parsed embedded Droid Sans Fallback (lazy-loaded;
// returns nil on parse failure, and callers treat it as no fallback glyphs).
func droidSFNT() *sfntFont {
	droidOnce.Do(func() {
		if sf, err := newSFNT(droidSansFallback); err == nil {
			droidSF = sf
		}
	})
	return droidSF
}
