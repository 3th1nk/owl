package raster

import (
	"sync"

	"github.com/3th1nk/owl/internal/pdf/font"
	"github.com/3th1nk/owl/internal/pdf/syntax"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gobolditalic"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/gomonobold"
	"golang.org/x/image/font/gofont/gomonobolditalic"
	"golang.org/x/image/font/gofont/gomonoitalic"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/sfnt"
)

// sfntFont is a parsed SFNT/OpenType font (TrueType or OpenType CFF) used
// for glyph outline loading. Glyph coordinates are em-normalized (1 em = 1).
type sfntFont struct {
	f        *sfnt.Font
	buf      sfnt.Buffer
	rawData  []byte // raw font data (for lazy parsing of the raw-code cmap fallback)
	nameMu   sync.Mutex
	names    map[string]sfnt.GlyphIndex
	runeGIDs map[rune]sfnt.GlyphIndex

	codeOnce sync.Once
	codeFont *ttFont
}

func newSFNT(data []byte) (*sfntFont, error) {
	if len(data) >= 4 && string(data[:4]) == "ttcf" {
		col, err := sfnt.ParseCollection(data)
		if err == nil && col.NumFonts() > 0 {
			if f, err2 := col.Font(0); err2 == nil {
				return &sfntFont{f: f, rawData: data}, nil
			}
		}
	}
	f, err := sfnt.Parse(data)
	if err != nil {
		return nil, err
	}
	return &sfntFont{f: f, rawData: data}, nil
}

// glyphForPDFCode looks up a GID by PDF character code through the
// MacRoman(1,0)/Symbol(3,0) cmap (fallback for subset TrueType simple fonts
// with no glyph names and no Unicode cmap coverage).
// The second return value reports an explicit cmap hit (including GID0 --
// issue8234 maps the space code to a glyph with contours; distinct from "not
// found, return 0").
func (sf *sfntFont) glyphForPDFCode(code int) (sfnt.GlyphIndex, bool) {
	sf.codeOnce.Do(func() {
		if tt, err := parseTT(sf.rawData); err == nil {
			sf.codeFont = tt
		}
	})
	if sf.codeFont == nil {
		return 0, false
	}
	g, hit := sf.codeFont.glyphForPDFCode(code)
	return sfnt.GlyphIndex(g), hit
}

func (sf *sfntFont) numGlyphs() int { return sf.f.NumGlyphs() }

func (sf *sfntFont) glyphForRune(r rune) sfnt.GlyphIndex {
	if r <= 0 {
		return 0
	}
	gid, err := sf.f.GlyphIndex(&sf.buf, r)
	if err == nil && gid != 0 {
		return gid
	}
	// Missing or non-covering cmap (common in subset fonts): reverse-lookup GID by post glyph name.
	sf.nameMu.Lock()
	defer sf.nameMu.Unlock()
	if sf.runeGIDs == nil {
		sf.runeGIDs = map[rune]sfnt.GlyphIndex{}
		n := sf.f.NumGlyphs()
		if n > 70000 {
			n = 70000
		}
		var buf sfnt.Buffer
		for i := 0; i < n; i++ {
			gn, err := sf.f.GlyphName(&buf, sfnt.GlyphIndex(i))
			if err != nil || gn == "" {
				continue
			}
			if ru := font.GlyphNameRune(gn); ru > 0 {
				if _, dup := sf.runeGIDs[ru]; !dup {
					sf.runeGIDs[ru] = sfnt.GlyphIndex(i)
				}
			}
		}
	}
	return sf.runeGIDs[r]
}

func (sf *sfntFont) glyphByName(name string) sfnt.GlyphIndex {
	if name == "" {
		return 0
	}
	sf.nameMu.Lock()
	defer sf.nameMu.Unlock()
	if sf.names == nil {
		sf.names = map[string]sfnt.GlyphIndex{}
		n := sf.f.NumGlyphs()
		if n > 70000 {
			n = 70000
		}
		var buf sfnt.Buffer
		for i := 0; i < n; i++ {
			gn, err := sf.f.GlyphName(&buf, sfnt.GlyphIndex(i))
			if err == nil && gn != "" {
				if _, dup := sf.names[gn]; !dup {
					sf.names[gn] = sfnt.GlyphIndex(i)
				}
			}
		}
	}
	if gid, ok := sf.names[name]; ok {
		return gid
	}
	return 0
}

type progKind int

const (
	progNone progKind = iota
	progTrueType
	progOpenType
	progType1
	progType1C
	progCIDCFF
)

type fontProgram struct {
	kind progKind
	data []byte
}

func (r *renderer) fontProgram(desc *syntax.Dict) fontProgram {
	if desc == nil {
		return fontProgram{}
	}
	if stm, ok := r.resolve(desc.Get("FontFile")).(*syntax.Stream); ok {
		return fontProgram{kind: progType1, data: r.pdf.ReadStreamData(stm)}
	}
	if stm, ok := r.resolve(desc.Get("FontFile2")).(*syntax.Stream); ok {
		return fontProgram{kind: progTrueType, data: r.pdf.ReadStreamData(stm)}
	}
	if stm, ok := r.resolve(desc.Get("FontFile3")).(*syntax.Stream); ok {
		data := r.pdf.ReadStreamData(stm)
		switch stm.Subtype() {
		case "OpenType":
			return fontProgram{kind: progOpenType, data: data}
		case "Type1C":
			return fontProgram{kind: progType1C, data: data}
		case "CIDFontType0C":
			return fontProgram{kind: progCIDCFF, data: data}
		default:
			return fontProgram{kind: progOpenType, data: data}
		}
	}
	return fontProgram{}
}

// renderFont is a render-time font: widths, encoding, and glyph outline source.
type renderFont struct {
	name       string
	subtype    string
	type0      bool
	codeBytes  int // 1 or 2; 0 means variable-length/unsupported (treated as 2)
	widths     *font.Widths
	advScale   float64 // width -> text-space factor (0.001 or Type3 FontMatrix[0])
	decodeRune *[256]rune
	diffNames  map[byte]string

	// Outline source (exactly one)
	sf       *sfntFont
	tt       *ttFont    // TrueType fallback reader when sfnt parsing fails (missing/abnormal cmap)
	cff      *cffFont   // bare CFF (Type1C / CIDFontType0C) Type2 outlines
	t1       *type1Font // embedded Type 1 (FontFile, PFB/PFA) outlines
	subsIdx  *sfntFont  // base14/non-embedded substitute Go font
	subsMode int        // 0 = no substitute (embedded outlines exist), 1 = substitute
	t3       *type3Font

	// Type0 CID -> GID map (nil means Identity)
	cidToGID []uint16
	// Type0 non-identity encoding: embedded CMap stream or predefined CMap name (code -> CID)
	encCMap    *font.EncodingCMap
	predefCMap string
	// Non-embedded Type0 fallback: CID -> Unicode semantic bridge (font.Font,
	// ToUnicode -> Ordering table -> identity fallback, same as the text path)
	// and Droid fallback glyphs; cidRunes is a lazy CID -> rune cache.
	encName  string
	cidFont  *font.Font
	cidSubs  *sfntFont
	cidRunes map[int]rune
	// Simple embedded TrueType/OpenType fallback flag: whether embedded outlines exist
	hasOutline bool
}

type type3Font struct {
	procs      map[byte]*syntax.Stream
	resDict    *syntax.Dict
	fontMatrix matrix
}

// loadFont resolves a font from the resource dict (cached by font dict pointer).
func (r *renderer) loadFont(name string, res *resources) *renderFont {
	obj := res.lookup("Font", name)
	fd, ok := r.resolve(obj).(*syntax.Dict)
	if !ok {
		return nil
	}
	if rf, ok := r.fontCache[fd]; ok {
		return rf
	}
	rf := r.buildFont(fd)
	r.fontCache[fd] = rf
	return rf
}

func (r *renderer) buildFont(fd *syntax.Dict) *renderFont {
	subtype := nameOf(r.resolve(fd.Get("Subtype")))
	rf := &renderFont{
		name:      nameOf(r.resolve(fd.Get("BaseFont"))),
		subtype:   subtype,
		codeBytes: 1,
		advScale:  0.001,
	}
	switch subtype {
	case "Type0":
		rf.type0 = true
		rf.codeBytes = 2
		r.buildType0(rf, fd)
	case "Type3":
		rf.codeBytes = 1
		r.buildType3(rf, fd)
	default:
		rf.codeBytes = 1
		r.buildSimple(rf, fd, subtype)
	}
	return rf
}

// encodingSimple parses a simple font's /Encoding name and Differences.
func (r *renderer) encodingSimple(fd *syntax.Dict) (string, map[byte]rune, map[byte]string) {
	enc := r.resolve(fd.Get("Encoding"))
	switch t := enc.(type) {
	case syntax.Name:
		return string(t), nil, nil
	case *syntax.Dict:
		base := nameOf(r.resolve(t.Get("BaseEncoding")))
		arr, ok := r.resolve(t.Get("Differences")).(syntax.Array)
		if !ok {
			return base, nil, nil
		}
		diffs := map[byte]rune{}
		names := map[byte]string{}
		code := -1
		for _, item := range arr {
			item = r.resolve(item)
			switch v := item.(type) {
			case syntax.Int:
				code = int(v)
			case syntax.Real:
				code = int(v)
			case syntax.Name:
				if code >= 0 && code <= 255 {
					names[byte(code)] = string(v)
					if ru := font.GlyphNameRune(string(v)); ru >= 0 {
						diffs[byte(code)] = ru
					}
					code++
				}
			}
		}
		return base, diffs, names
	}
	return "", nil, nil
}

// widthsSimple parses simple font widths (falls back to base14 metrics when /Widths is missing).
func (r *renderer) widthsSimple(fd *syntax.Dict, subtype, encoding string, diffs map[byte]rune) *font.Widths {
	first := 0
	if v, ok := numOf(r.resolve(fd.Get("FirstChar"))); ok {
		first = int(v)
	}
	var widths []float64
	hasWidths := false
	if arr, ok := r.resolve(fd.Get("Widths")).(syntax.Array); ok {
		hasWidths = true
		for _, item := range arr {
			if v, ok := numOf(r.resolve(item)); ok {
				widths = append(widths, v)
			} else {
				widths = append(widths, 0)
			}
		}
	}
	if subtype == "Type3" {
		for i := range widths {
			if widths[i] == 0 {
				widths[i] = 500
			}
		}
	} else if !hasWidths {
		if w := font.Base14Widths(nameOf(r.resolve(fd.Get("BaseFont"))), encoding, diffs); w != nil {
			return w
		}
	}
	missing := 0.0
	if desc, ok := r.resolve(fd.Get("FontDescriptor")).(*syntax.Dict); ok {
		if v, ok := numOf(r.resolve(desc.Get("MissingWidth"))); ok {
			missing = v
		}
	}
	return font.ParseSimpleWidths(first, widths, missing)
}

func (r *renderer) buildSimple(rf *renderFont, fd *syntax.Dict, subtype string) {
	encoding, diffs, names := r.encodingSimple(fd)
	rf.widths = r.widthsSimple(fd, subtype, encoding, diffs)
	rf.diffNames = names
	// Unicode decode table (used for substitute fonts and glyph-name mapping)
	var cmapData []byte
	if tu, ok := r.resolve(fd.Get("ToUnicode")).(*syntax.Stream); ok {
		cmapData = r.pdf.ReadStreamData(tu)
	}
	desc, _ := r.resolve(fd.Get("FontDescriptor")).(*syntax.Dict)
	prog := r.fontProgram(desc)
	embeddedForBuiltin := []byte(nil)
	if prog.kind == progType1C || prog.kind == progType1 {
		embeddedForBuiltin = prog.data
	}
	ff := font.FromDict(subtype, encoding, diffs, rf.widths, cmapData, embeddedForBuiltin)
	var table [256]rune
	for c := 0; c < 256; c++ {
		s, _ := ff.DecodeEx([]byte{byte(c)})
		if s != "" {
			for _, ru := range s {
				table[c] = ru
				break
			}
		}
	}
	rf.decodeRune = &table
	// ZapfDingbats-specific glyph names (aNN) are not in the AGL: fill in
	// difference codes DecodeEx cannot decode via the name table (issue15716's
	// /Differences [1 /a109 ...]).
	if containsASCII(lowerASCII(rf.name), "dingbat") {
		for c, name := range names {
			if table[c] == 0 {
				if r := font.DingbatsNameRune(name); r != 0 {
					table[c] = r
				}
			}
		}
	}
	// Outline source: embedded TrueType/OpenType first; otherwise base14/Go font fallback.
	switch prog.kind {
	case progTrueType, progOpenType:
		if sf, err := newSFNT(prog.data); err == nil {
			rf.sf = sf
			rf.hasOutline = true
			return
		}
		if tt, err := parseTT(prog.data); err == nil {
			rf.tt = tt
			rf.hasOutline = true
			return
		}
		r.warn("failed to parse embedded TrueType/OpenType")
	case progType1C:
		if cf, err := parseCFF(prog.data); err == nil {
			rf.cff = cf
			rf.hasOutline = true
			return
		}
		// Some generators label OpenType as Type1C: try parsing as SFNT
		if sf, err := newSFNT(prog.data); err == nil {
			rf.sf = sf
			rf.hasOutline = true
			return
		}
		// Corrupt data: fall back to a substitute font rather than giving up drawing.
		r.warn("failed to parse embedded Type1C (CFF)")
	case progType1:
		if t1, err := parseType1(prog.data); err == nil {
			rf.t1 = t1
			rf.hasOutline = true
			return
		}
		r.warn("failed to parse embedded Type1")
	}
	// Non-embedded or unparseable: substitute a Go font
	if sub := r.substituteFont(rf.name, subtype); sub != nil {
		rf.subsIdx = sub
		rf.subsMode = 1
	} else if containsASCII(lowerASCII(rf.name), "symbol") || containsASCII(lowerASCII(rf.name), "dingbat") {
		// Symbol/ZapfDingbats: Go fonts lack dingbat/math symbol glyphs, so use
		// Droid (its dingbats block covers 174/192; bullets/checks/crosses/stars
		// all hit).
		if d := r.droidFont(); d != nil {
			rf.subsIdx = d
			rf.subsMode = 1
		}
	}
}

func (r *renderer) buildType0(rf *renderFont, fd *syntax.Dict) {
	// Encoding: Identity-H/V (2 bytes) or OneByteIdentityH (1 byte)
	encObj := r.resolve(fd.Get("Encoding"))
	switch t := encObj.(type) {
	case syntax.Name:
		name := string(t)
		rf.encName = name
		switch name {
		case "OneByteIdentityH":
			rf.codeBytes = 1
		case "Identity-H", "Identity-V":
			rf.codeBytes = 2
		default:
			if _, ok := font.PredefDecodeCID(name, nil); ok {
				rf.predefCMap = name
				rf.codeBytes = 0
			} else {
				rf.codeBytes = 2
				r.warn("Type0 predefined CMap not built in (" + name + "), approximating as 2-byte identity")
			}
		}
	case *syntax.Stream:
		data := r.pdf.ReadStreamData(t)
		if font.EncodingCMapIdentity(string(data)) == 1 {
			rf.codeBytes = 1
		} else if cm := font.ParseEncodingCMap(string(data)); cm != nil {
			rf.encCMap = cm
			rf.codeBytes = 0
		} else {
			rf.codeBytes = 2
			name := nameOf(r.resolve(t.Dict.Get("CMapName")))
			if name != "" && name != "Identity-H" && name != "Identity-V" {
				r.warn("Type0 embedded CMap approximated as 2-byte identity (" + name + ")")
			}
		}
	}
	var desc *syntax.Dict
	var dw float64 = 1000
	var entries []font.WidthEntry
	if dfs, ok := r.resolve(fd.Get("DescendantFonts")).(syntax.Array); ok && len(dfs) > 0 {
		desc, _ = r.resolve(dfs[0]).(*syntax.Dict)
	}
	if desc != nil {
		if v, ok := numOf(r.resolve(desc.Get("DW"))); ok && v > 0 {
			dw = v
		}
		entries = parseWArray(r, r.resolve(desc.Get("W")))
		// FontMatrix (CID fonts normally default to 0.001)
		if arr, ok := r.resolve(desc.Get("FontMatrix")).(syntax.Array); ok && len(arr) == 6 {
			if v, _ := numOf(r.resolve(arr[0])); v > 0 {
				rf.advScale = v
			}
		}
	}
	rf.widths = font.ParseCIDWidths(dw, entries)
	if !rf.hasOutline {
		// Non-embedded (no FontFile outlines): CID -> Unicode goes through
		// font.Font (ToUnicode first -> Ordering table -> identity fallback,
		// same semantics as the text path); glyphs use embedded Droid Sans
		// Fallback -- GS/MuPDF substitute this font for non-embedded CID fonts
		// (CIDFSubst), so behavior matches.
		var cmapData []byte
		if tu, ok := r.resolve(fd.Get("ToUnicode")).(*syntax.Stream); ok {
			cmapData = r.pdf.ReadStreamData(tu)
		}
		ordering := ""
		if desc != nil {
			if cs, ok := r.resolve(desc.Get("CIDSystemInfo")).(*syntax.Dict); ok {
				if s, ok := r.resolve(cs.Get("Ordering")).(syntax.String); ok {
					ordering = syntax.TextString(s)
				}
			}
		}
		ff := font.FromDict("Type0", rf.encName, nil, nil, cmapData, nil)
		font.AttachPredef(ff, rf.encName, ordering)
		rf.cidFont = ff
		rf.cidSubs = r.droidFont()
	}
	if desc == nil {
		return
	}
	// CIDToGIDMap: Identity (default) or a 2-byte mapping stream
	if stm, ok := r.resolve(desc.Get("CIDToGIDMap")).(*syntax.Stream); ok {
		data := r.pdf.ReadStreamData(stm)
		n := len(data) / 2
		rf.cidToGID = make([]uint16, n)
		for i := 0; i < n; i++ {
			rf.cidToGID[i] = uint16(data[i*2])<<8 | uint16(data[i*2+1])
		}
	}
	ddesc, _ := r.resolve(desc.Get("FontDescriptor")).(*syntax.Dict)
	prog := r.fontProgram(ddesc)
	switch prog.kind {
	case progTrueType, progOpenType:
		if sf, err := newSFNT(prog.data); err == nil {
			rf.sf = sf
			rf.hasOutline = true
		} else if tt, err2 := parseTT(prog.data); err2 == nil {
			rf.tt = tt
			rf.hasOutline = true
		} else {
			r.warn("failed to parse embedded CID TrueType/OpenType")
		}
	case progCIDCFF, progType1C:
		if cf, err := parseCFF(prog.data); err == nil {
			rf.cff = cf
			rf.hasOutline = true
		} else if sf, err2 := newSFNT(prog.data); err2 == nil {
			// Some generators label OpenType/TrueType as CIDFontType0C.
			rf.sf = sf
			rf.hasOutline = true
		} else if tt, err3 := parseTT(prog.data); err3 == nil {
			rf.tt = tt
			rf.hasOutline = true
		} else {
			r.warn("failed to parse embedded CID CFF")
		}
	case progType1:
		// FontFile may also mis-container CFF data (identified by the 0x01 header).
		if cf, err := parseCFF(prog.data); err == nil {
			rf.cff = cf
			rf.hasOutline = true
		} else if t1, err2 := parseType1(prog.data); err2 == nil {
			rf.t1 = t1
			rf.hasOutline = true
		} else {
			r.warn("CID embedded Type1 outlines not supported (advance only)")
		}
	}
}

func (r *renderer) buildType3(rf *renderFont, fd *syntax.Dict) {
	fm := matrix{0.001, 0, 0, 0.001, 0, 0}
	if arr, ok := r.resolve(fd.Get("FontMatrix")).(syntax.Array); ok && len(arr) == 6 {
		var m [6]float64
		for i := range arr {
			m[i], _ = numOf(r.resolve(arr[i]))
		}
		fm = matrix{m[0], m[1], m[2], m[3], m[4], m[5]}
	}
	rf.advScale = fm[0]
	if rf.advScale == 0 {
		rf.advScale = 0.001
	}
	rf.widths = r.widthsSimple(fd, "Type3", "", nil)
	_, _, names := r.encodingSimple(fd)
	procs := map[byte]*syntax.Stream{}
	if cp, ok := r.resolve(fd.Get("CharProcs")).(*syntax.Dict); ok {
		for code, name := range names {
			if stm, ok := r.resolve(cp.Get(name)).(*syntax.Stream); ok {
				procs[code] = stm
			}
		}
	}
	// When encoding is a name, look up CharProcs keys directly by name (for codes not covered by Differences)
	rf.t3 = &type3Font{procs: procs, resDict: nil, fontMatrix: fm}
	if rd, ok := r.resolve(fd.Get("Resources")).(*syntax.Dict); ok {
		rf.t3.resDict = rd
	}
}

// parseWArray parses a Type0 /W array (same semantics as the backend parseWArray).
func parseWArray(r *renderer, v syntax.Object) []font.WidthEntry {
	arr, ok := r.resolve(v).(syntax.Array)
	if !ok {
		return nil
	}
	var out []font.WidthEntry
	var cids []int
	flushRange := func(width float64) {
		if len(cids) >= 2 {
			out = append(out, font.RangeWidthEntry(cids[0], cids[1], width))
		}
		cids = cids[:0]
	}
	for _, item := range arr {
		item = r.resolve(item)
		switch t := item.(type) {
		case syntax.Int, syntax.Real:
			f, _ := numOf(t)
			if len(cids) == 2 {
				flushRange(f)
				continue
			}
			cids = append(cids, int(f))
		case syntax.Array:
			if len(cids) >= 1 {
				var list []float64
				for _, w := range t {
					fv, _ := numOf(r.resolve(w))
					list = append(list, fv)
				}
				out = append(out, font.ListWidthEntry(cids[0], list))
			}
			cids = cids[:0]
		}
	}
	return out
}

// Go font substitution (base14 / non-embedded fonts)

type goFontKey int

const (
	gfRegular goFontKey = iota
	gfBold
	gfItalic
	gfBoldItalic
	gfMono
	gfMonoBold
	gfMonoItalic
	gfMonoBoldItalic
)

// goFontsLR holds renderer-local instances of the embedded Go substitute
// fonts. x/image sfnt.Font is stateful and not concurrency-safe, so instances
// are built per renderer instead of shared (see droidFont).
func (r *renderer) goFont(k goFontKey) *sfntFont {
	if r.goFontsLR == nil {
		r.goFontsLR = map[goFontKey]*sfntFont{}
	}
	if f, ok := r.goFontsLR[k]; ok {
		return f
	}
	datas := map[goFontKey][]byte{
		gfRegular:        goregular.TTF,
		gfBold:           gobold.TTF,
		gfItalic:         goitalic.TTF,
		gfBoldItalic:     gobolditalic.TTF,
		gfMono:           gomono.TTF,
		gfMonoBold:       gomonobold.TTF,
		gfMonoItalic:     gomonoitalic.TTF,
		gfMonoBoldItalic: gomonobolditalic.TTF,
	}
	var f *sfntFont
	if sf, err := newSFNT(datas[k]); err == nil {
		f = sf
	}
	r.goFontsLR[k] = f
	return f
}

func (r *renderer) substituteFont(name, subtype string) *sfntFont {
	lower := lowerASCII(name)
	if containsASCII(lower, "symbol") || containsASCII(lower, "dingbat") {
		return nil
	}
	mono := containsASCII(lower, "courier") || containsASCII(lower, "mono") || containsASCII(lower, "consolas")
	bold := containsASCII(lower, "bold") || containsASCII(lower, "black") || containsASCII(lower, "heavy") || containsASCII(lower, "semibold")
	italic := containsASCII(lower, "italic") || containsASCII(lower, "oblique")
	var k goFontKey
	if mono {
		switch {
		case bold && italic:
			k = gfMonoBoldItalic
		case bold:
			k = gfMonoBold
		case italic:
			k = gfMonoItalic
		default:
			k = gfMono
		}
	} else {
		switch {
		case bold && italic:
			k = gfBoldItalic
		case bold:
			k = gfBold
		case italic:
			k = gfItalic
		default:
			k = gfRegular
		}
	}
	return r.goFont(k)
}

// base14RenderFont builds a base14 font (WinAnsi + Go font fallback) for
// annotations, FreeText default appearance, and other font-resource-less cases.
func (r *renderer) base14RenderFont(name string) *renderFont {
	rf := &renderFont{name: name, subtype: "Type1", codeBytes: 1, advScale: 0.001}
	enc := "WinAnsiEncoding"
	rf.widths = font.Base14Widths(name, enc, nil)
	if rf.widths == nil {
		rf.widths = font.ParseSimpleWidths(0, nil, 500)
	}
	ff := font.FromDict("Type1", enc, nil, rf.widths, nil, nil)
	var table [256]rune
	for c := 0; c < 256; c++ {
		s, _ := ff.DecodeEx([]byte{byte(c)})
		for _, ru := range s {
			table[c] = ru
			break
		}
	}
	rf.decodeRune = &table
	if sub := r.substituteFont(name, "Type1"); sub != nil {
		rf.subsIdx = sub
		rf.subsMode = 1
	}
	return rf
}

func lowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func containsASCII(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// Text display

// showText draws a string and advances the text matrix by glyph widths.
func (r *renderer) showText(data []byte) {
	if r.analyze {
		if r.gs.renderMode != 3 {
			r.stats.TextShows++
		}
		return
	}
	f := r.gs.font
	if f == nil {
		// No font: blindly advance with width 500 (tolerant)
		for _, c := range data {
			r.advanceGlyph(500, c == 32 && f == nil && r.codeIsSimple())
		}
		return
	}
	if f.type0 {
		if f.encCMap != nil {
			cids, _, _ := f.encCMap.Decode(data)
			for _, cid := range cids {
				r.showCode(f, int(cid), false)
			}
			return
		}
		if f.predefCMap != "" {
			if cids, ok := font.PredefDecodeCID(f.predefCMap, data); ok {
				for _, cid := range cids {
					r.showCode(f, int(cid), false)
				}
				return
			}
		}
		if f.codeBytes == 1 {
			for _, c := range data {
				r.showCode(f, int(c), false)
			}
			return
		}
		for i := 0; i+1 < len(data); i += 2 {
			code := int(data[i])<<8 | int(data[i+1])
			r.showCode(f, code, false)
		}
		return
	}
	for _, c := range data {
		r.showCode(f, int(c), c == 32)
	}
}

func (r *renderer) codeIsSimple() bool {
	return r.gs.font == nil || !r.gs.font.type0
}

// cidRune maps a Type0 CID to Unicode via the cidFont semantic bridge
// (lazy cache; 0 means missing glyph).
func (f *renderFont) cidRune(cid int) rune {
	if r, ok := f.cidRunes[cid]; ok {
		return r
	}
	var r rune
	if f.cidFont != nil {
		r = f.cidFont.CIDToRune(uint32(cid))
	}
	if f.cidRunes == nil {
		f.cidRunes = map[int]rune{}
	}
	f.cidRunes[cid] = r
	return r
}

// showCode draws a single character code and advances the text matrix.
func (r *renderer) showCode(f *renderFont, code int, isSpace bool) {
	// Text rendering matrix Trm = [Tfs*Th 0 0 Tfs 0 Ts] * Tm * CTM
	fs := matrix{r.gs.fontSize * r.gs.hScale, 0, 0, r.gs.fontSize, 0, r.gs.rise}
	trm := mul(fs, mul(r.tm, r.gs.ctm))
	switch r.gs.renderMode {
	case 3:
		// Invisible text (OCR hidden layer): do not paint
	default:
		if f.t3 != nil {
			r.drawType3Glyph(f, byte(code), trm)
		} else {
			gp := r.glyphPath(f, code, trm)
			if len(gp) > 0 {
				r.paintTextPath(gp, trm, f)
			}
		}
	}
	// Advance the text matrix
	w := 500.0
	if f.widths != nil {
		w = f.widths.GlyphWidth(code)
	}
	ws := 0.0
	if isSpace && !f.type0 {
		ws = r.gs.wordSpace
	}
	tx := w*f.advScale*r.gs.fontSize + r.gs.charSpace + ws
	tx *= r.gs.hScale
	r.tm = mul(translate(tx, 0), r.tm)
}

func (r *renderer) advanceGlyph(w float64, isSpace bool) {
	ws := 0.0
	if isSpace {
		ws = r.gs.wordSpace
	}
	tx := w*0.001*r.gs.fontSize + r.gs.charSpace + ws
	tx *= r.gs.hScale
	r.tm = mul(translate(tx, 0), r.tm)
}

// glyphPath returns a single glyph's device-space outline (sfnt: em
// coordinates transformed by trm; Type3 executes via drawType3Glyph).
func (r *renderer) glyphPath(f *renderFont, code int, trm matrix) path {
	if f.t1 != nil {
		var name string
		if f.type0 {
			name = f.t1.glyphForCID(code)
		} else {
			var diffName string
			if f.diffNames != nil {
				diffName = f.diffNames[byte(code)]
			}
			var ru rune
			if f.decodeRune != nil && code >= 0 && code < 256 {
				ru = f.decodeRune[code]
			}
			name = f.t1.glyphForCode(diffName, ru)
		}
		if name == "" {
			return nil
		}
		scaleF := f.advScale
		if scaleF <= 0 {
			scaleF = 0.001
		}
		gtm := mul(matrix{scaleF, 0, 0, scaleF, 0, 0}, trm)
		var out path
		f.t1.outline(name, gtm, &out)
		return out
	}
	if f.cff != nil {
		var gid int
		if f.type0 {
			gid = f.cff.glyphByCID(code)
		} else {
			if f.diffNames != nil {
				if name, ok := f.diffNames[byte(code)]; ok {
					gid = f.cff.glyphByName(name)
				}
			}
			if gid == 0 && f.decodeRune != nil && code >= 0 && code < 256 {
				gid = f.cff.glyphForRune(f.decodeRune[code])
			}
		}
		if gid <= 0 {
			return nil
		}
		scaleF := f.advScale
		if scaleF <= 0 {
			scaleF = 0.001
		}
		gtm := mul(matrix{scaleF, 0, 0, scaleF, 0, 0}, trm)
		var out path
		f.cff.cffOutline(gid, gtm, &out)
		return out
	}
	if f.tt != nil {
		gid := -1
		ttExplicit := false
		if f.type0 {
			cid := code
			if f.cidToGID != nil {
				if cid < 0 || cid >= len(f.cidToGID) {
					return nil
				}
				gid = int(f.cidToGID[cid])
			} else {
				gid = cid
			}
		} else {
			if f.decodeRune != nil && code >= 0 && code < 256 {
				gid = f.tt.glyphForRune(f.decodeRune[code])
			}
			if gid <= 0 && f.diffNames != nil {
				gid = f.tt.glyphByName(f.diffNames[byte(code)])
			}
			if gid <= 0 {
				if g, hit := f.tt.glyphForPDFCode(code); hit {
					// explicit cmap hit (including GID0 contour glyph, issue8234).
					gid, ttExplicit = g, true
				}
			}
		}
		if gid <= 0 && !ttExplicit {
			return nil
		}
		contours := f.tt.glyphContours(gid)
		if len(contours) == 0 {
			return nil
		}
		var out path
		appendTTContours(&out, contours, trm, f.tt.unitsPerEm)
		return out
	}
	var sf *sfntFont
	var gid sfnt.GlyphIndex
	var sfExplicit bool
	switch {
	case f.sf != nil:
		sf = f.sf
		if f.type0 {
			cid := code
			if f.cidToGID != nil {
				if cid < 0 || cid >= len(f.cidToGID) {
					return nil
				}
				gid = sfnt.GlyphIndex(f.cidToGID[cid])
			} else {
				gid = sfnt.GlyphIndex(cid)
			}
		} else {
			if f.decodeRune != nil && code >= 0 && code < 256 {
				gid = sf.glyphForRune(f.decodeRune[code])
			}
			if gid == 0 && f.diffNames != nil {
				gid = sf.glyphByName(f.diffNames[byte(code)])
			}
			if gid == 0 {
				if g, hit := sf.glyphForPDFCode(code); hit {
					gid, sfExplicit = g, true
				}
			}
		}
	case f.subsMode == 1 && f.subsIdx != nil:
		sf = f.subsIdx
		if f.decodeRune != nil && code >= 0 && code < 256 {
			gid = sf.glyphForRune(f.decodeRune[code])
		}
	case f.cidSubs != nil:
		// Non-embedded Type0: CID -> Unicode (same semantics as text path) -> Droid glyph.
		sf = f.cidSubs
		gid = sf.glyphForRune(f.cidRune(code))
	default:
		return nil
	}
	if sf == nil || gid == 0 && !sfExplicit {
		return nil
	}
	segs, err := sf.f.LoadGlyph(&sf.buf, gid, 64, nil)
	if err != nil || len(segs) == 0 {
		return nil
	}
	// Convert em coordinates (Y down, from sfnt) to Y up, then transform to device space via trm.
	var out path
	cur := point{}
	hasCur := false
	for _, seg := range segs {
		switch seg.Op {
		case sfnt.SegmentOpMoveTo:
			x := float64(seg.Args[0].X) / 64
			y := -float64(seg.Args[0].Y) / 64
			px, py := trm.apply(x, y)
			out.moveTo(px, py)
			cur = point{px, py}
			hasCur = true
		case sfnt.SegmentOpLineTo:
			if !hasCur {
				continue
			}
			x := float64(seg.Args[0].X) / 64
			y := -float64(seg.Args[0].Y) / 64
			px, py := trm.apply(x, y)
			out.lineTo(px, py)
			cur = point{px, py}
		case sfnt.SegmentOpQuadTo:
			if !hasCur {
				continue
			}
			cx := float64(seg.Args[0].X) / 64
			cy := -float64(seg.Args[0].Y) / 64
			ex := float64(seg.Args[1].X) / 64
			ey := -float64(seg.Args[1].Y) / 64
			pcx, pcy := trm.apply(cx, cy)
			pex, pey := trm.apply(ex, ey)
			out.quadTo(pcx, pcy, pex, pey)
			cur = point{pex, pey}
		case sfnt.SegmentOpCubeTo:
			if !hasCur {
				continue
			}
			c1x := float64(seg.Args[0].X) / 64
			c1y := -float64(seg.Args[0].Y) / 64
			c2x := float64(seg.Args[1].X) / 64
			c2y := -float64(seg.Args[1].Y) / 64
			ex := float64(seg.Args[2].X) / 64
			ey := -float64(seg.Args[2].Y) / 64
			p1x, p1y := trm.apply(c1x, c1y)
			p2x, p2y := trm.apply(c2x, c2y)
			pex, pey := trm.apply(ex, ey)
			out.curveTo(p1x, p1y, p2x, p2y, pex, pey)
			cur = point{pex, pey}
		}
	}
	_ = cur
	// Glyph outline subpaths are closed by default
	for i := range out {
		out[i].closed = true
	}
	return out
}

// paintTextPath fills/strokes/clips a glyph path according to the text rendering mode.
func (r *renderer) paintTextPath(gp path, trm matrix, f *renderFont) {
	mode := r.gs.renderMode
	doFill := mode == 0 || mode == 2 || mode == 4 || mode == 6
	doStroke := mode == 1 || mode == 2 || mode == 5 || mode == 6
	doClip := mode == 4 || mode == 5 || mode == 6 || mode == 7
	if doClip {
		if !r.textClipActive {
			r.textClipBase = r.gs.clip
			r.textClipActive = true
			r.textClip = nil
		}
		r.textClip = append(r.textClip, gp...)
	}
	if doFill {
		if r.gs.fillPattern != nil {
			r.fillPathWithPattern(gp, fillNonZero, r.gs.fillPattern, r.gs.fillAlpha, r.gs.clip, r.gs.blend)
		} else {
			r.canvas.fillPath(gp, fillNonZero, r.gs.fill, r.gs.fillAlpha, r.gs.clip, r.gs.blend)
		}
	}
	if doStroke {
		scale := r.gs.ctm.scaleFactor()
		width := r.gs.lineWidth * scale
		if width <= 0 {
			width = 1
		}
		r.canvas.strokePath(gp, width, r.gs.miterLimit, r.gs.lineCap, r.gs.lineJoin, nil, 0, r.gs.stroke, r.gs.strokeAlpha, r.gs.clip, r.gs.blend)
	}
}

// drawType3Glyph executes a Type3 CharProc: the glyph coordinate system is transformed by FontMatrix * Trm.
func (r *renderer) drawType3Glyph(f *renderFont, code byte, trm matrix) {
	if f.t3 == nil || r.depth >= 24 {
		return
	}
	proc := f.t3.procs[code]
	if proc == nil {
		return
	}
	glyphM := mul(f.t3.fontMatrix, trm)
	savedGS := r.gs.clone()
	stackBase := len(r.stack)
	r.depth++
	r.t3Glyph++
	savedRes := r.res
	if f.t3.resDict != nil {
		r.res = &resources{r: r, dict: f.t3.resDict, parent: r.res}
	}
	savedTm, savedTlm := r.tm, r.tlm
	r.tm, r.tlm = identity, identity
	r.gs.ctm = glyphM
	content := r.pdf.ReadStreamData(proc)
	_ = r.runContent(content, r.res)
	r.tm, r.tlm = savedTm, savedTlm
	r.res = savedRes
	r.depth--
	r.t3Glyph--
	r.gs = savedGS
	if len(r.stack) > stackBase {
		r.stack = r.stack[:stackBase]
	}
}
