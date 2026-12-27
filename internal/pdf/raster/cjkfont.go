package raster

import (
	_ "embed"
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

// droidFont returns the renderer-local Droid Sans Fallback instance. The
// x/image sfnt.Font carries mutable state and is not safe for concurrent use,
// so instances must not be shared across renderers: a package-level singleton
// raced under concurrent rendering (garbled glyphs, spurious panics,
// nondeterministic output). Lazy-loaded per renderer; nil on parse failure and
// callers treat that as no fallback glyphs.
func (r *renderer) droidFont() *sfntFont {
	if r.droidSF == nil {
		r.droidSF, _ = newSFNT(droidSansFallback)
	}
	return r.droidSF
}
