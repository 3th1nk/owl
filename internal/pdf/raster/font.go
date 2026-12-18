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

// sfntFont 为解析后的 SFNT/OpenType 字体（TrueType 或 OpenType CFF），
// 供字形轮廓加载。字形坐标为 em 归一化（1 em = 1）。
type sfntFont struct {
	f        *sfnt.Font
	buf      sfnt.Buffer
	rawData  []byte // 原始字体数据（惰性解析原始码 cmap 兜底用）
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

// glyphForPDFCode 按 PDF 字符码经 MacRoman(1,0)/Symbol(3,0) cmap 查 GID
// （无字形名且 Unicode cmap 不覆盖的子集 TrueType 简单字体兜底）。
// 第二个返回值表示 cmap 显式命中（含 GID0——issue8234 的子集字体把
// 空格码映射到含轮廓字形；与"查不到返回 0"区分）。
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
	// cmap 缺失/不含该字符（子集字体常见）：按 post 字形名反查 GID。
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

// renderFont 为渲染用字体：宽度、编码与字形轮廓来源。
type renderFont struct {
	name       string
	subtype    string
	type0      bool
	codeBytes  int // 1 或 2；0 表示变长/不支持（按 2 处理）
	widths     *font.Widths
	advScale   float64 // 宽度→文本空间系数（0001 或 Type3 FontMatrix[0]）
	decodeRune *[256]rune
	diffNames  map[byte]string

	// 轮廓来源（多选一）
	sf       *sfntFont
	tt       *ttFont    // sfnt 解析失败时的 TrueType 兜底读取器（cmap 缺失/异常）
	cff      *cffFont   // 裸 CFF（Type1C / CIDFontType0C）Type2 轮廓
	t1       *type1Font // 嵌入 Type 1（FontFile，PFB/PFA）轮廓
	subsIdx  *sfntFont  // base14/非嵌入替代 Go 字体
	subsMode int        // 0 不替代（已有嵌入轮廓），1 替代
	t3       *type3Font

	// Type0 的 CID→GID 映射（nil 表示 Identity）
	cidToGID []uint16
	// Type0 非恒等编码：嵌入 CMap 流或预定义 CMap 名（code→CID）
	encCMap    *font.EncodingCMap
	predefCMap string
	// 非嵌入 Type0 的替代：CID→Unicode 语义桥（font.Font，ToUnicode →
	// Ordering 表 → 恒等回退，与文本路径同源）与 Droid 替代字形，
	// cidRunes 为 CID→rune 惰性缓存。
	encName  string
	cidFont  *font.Font
	cidSubs  *sfntFont
	cidRunes map[int]rune
	// 简单嵌入 TrueType/OpenType 的替代标记：嵌入轮廓存在与否
	hasOutline bool
}

type type3Font struct {
	procs      map[byte]*syntax.Stream
	resDict    *syntax.Dict
	fontMatrix matrix
}

// loadFont 从资源字典解析字体（缓存按字体字典指针）。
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

// encodingSimple 解析简单字体 /Encoding 的名字与 Differences。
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

// widthsSimple 解析简单字体宽度（缺 /Widths 时按 base14 度量兜底）。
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
	// Unicode 解码表（替代字体与字形名称映射用）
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
	// ZapfDingbats 的专属字形名（aNN）不在 AGL：DecodeEx 解不出的差异
	// 码位按名表补齐（issue15716 的 /Differences [1 /a109 …]）。
	if containsASCII(lowerASCII(rf.name), "dingbat") {
		for c, name := range names {
			if table[c] == 0 {
				if r := font.DingbatsNameRune(name); r != 0 {
					table[c] = r
				}
			}
		}
	}
	// 轮廓来源：嵌入 TrueType/OpenType 优先；否则按 base14/Go 字体替代。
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
		r.warn("嵌入 TrueType/OpenType 解析失败")
	case progType1C:
		if cf, err := parseCFF(prog.data); err == nil {
			rf.cff = cf
			rf.hasOutline = true
			return
		}
		// 某些生成器把 OpenType 标为 Type1C：尝试按 SFNT 解析
		if sf, err := newSFNT(prog.data); err == nil {
			rf.sf = sf
			rf.hasOutline = true
			return
		}
		// 数据损坏：回退替代字体而不是放弃绘制。
		r.warn("嵌入 Type1C(CFF) 解析失败")
	case progType1:
		if t1, err := parseType1(prog.data); err == nil {
			rf.t1 = t1
			rf.hasOutline = true
			return
		}
		r.warn("嵌入 Type1 解析失败")
	}
	// 非嵌入或无法解析：用 Go 字体替代
	if sub := substituteFont(rf.name, subtype); sub != nil {
		rf.subsIdx = sub
		rf.subsMode = 1
	} else if containsASCII(lowerASCII(rf.name), "symbol") || containsASCII(lowerASCII(rf.name), "dingbat") {
		// Symbol/ZapfDingbats：Go 字体无 dingbat/数学符号字形，用 Droid
		//（其 dingbats 区覆盖 174/192，项目符号/勾叉/星形全命中）。
		if d := droidSFNT(); d != nil {
			rf.subsIdx = d
			rf.subsMode = 1
		}
	}
}

func (r *renderer) buildType0(rf *renderFont, fd *syntax.Dict) {
	// 编码：Identity-H/V（2 字节）或 OneByteIdentityH（1 字节）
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
				r.warn("Type0 预定义 CMap 未内置（" + name + "），按 2 字节恒等近似")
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
				r.warn("Type0 嵌入 CMap 按 2 字节恒等近似（" + name + "）")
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
		// FontMatrix（CID 字体通常缺省 0.001）
		if arr, ok := r.resolve(desc.Get("FontMatrix")).(syntax.Array); ok && len(arr) == 6 {
			if v, _ := numOf(r.resolve(arr[0])); v > 0 {
				rf.advScale = v
			}
		}
	}
	rf.widths = font.ParseCIDWidths(dw, entries)
	if !rf.hasOutline {
		// 非嵌入（无 FontFile 轮廓）：CID→Unicode 走 font.Font
		//（ToUnicode 优先 → Ordering 表 → 恒等回退，与文本路径同语义），
		// 字形用内嵌 Droid Sans Fallback 替代——GS/MuPDF 对非嵌入
		// CID 字体统一替换该字体（CIDFSubst），行为口径一致。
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
		rf.cidSubs = droidSFNT()
	}
	if desc == nil {
		return
	}
	// CIDToGIDMap：Identity（缺省）或 2 字节映射流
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
			r.warn("CID 嵌入 TrueType/OpenType 解析失败")
		}
	case progCIDCFF, progType1C:
		if cf, err := parseCFF(prog.data); err == nil {
			rf.cff = cf
			rf.hasOutline = true
		} else if sf, err2 := newSFNT(prog.data); err2 == nil {
			// 部分生成器把 OpenType/TrueType 标为 CIDFontType0C。
			rf.sf = sf
			rf.hasOutline = true
		} else if tt, err3 := parseTT(prog.data); err3 == nil {
			rf.tt = tt
			rf.hasOutline = true
		} else {
			r.warn("CID 嵌入 CFF 解析失败")
		}
	case progType1:
		// FontFile 中同样可能误放 CFF 数据（以 0x01 头部识别）。
		if cf, err := parseCFF(prog.data); err == nil {
			rf.cff = cf
			rf.hasOutline = true
		} else if t1, err2 := parseType1(prog.data); err2 == nil {
			rf.t1 = t1
			rf.hasOutline = true
		} else {
			r.warn("CID 嵌入 Type1 轮廓未支持（仅推进）")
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
	// 编码为名字时也允许 CharProcs 键直接按名字查（Differences 未覆盖的码位）
	rf.t3 = &type3Font{procs: procs, resDict: nil, fontMatrix: fm}
	if rd, ok := r.resolve(fd.Get("Resources")).(*syntax.Dict); ok {
		rf.t3.resDict = rd
	}
}

// parseWArray 解析 Type0 /W 数组（同后端 parseWArray 语义）。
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

// ---- Go 字体替代（base14 / 非嵌入字体） ----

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

var (
	goFontOnce sync.Once
	goFonts    map[goFontKey]*sfntFont
)

func goFont(k goFontKey) *sfntFont {
	goFontOnce.Do(func() {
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
		goFonts = map[goFontKey]*sfntFont{}
		for k, d := range datas {
			if sf, err := newSFNT(d); err == nil {
				goFonts[k] = sf
			}
		}
	})
	return goFonts[k]
}

func substituteFont(name, subtype string) *sfntFont {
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
	return goFont(k)
}

// base14RenderFont 构造 base14 字体（WinAnsi + Go 字体替代）供注释
// FreeText 默认外观等无字体资源场景使用。
func base14RenderFont(name string) *renderFont {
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
	if sub := substituteFont(name, "Type1"); sub != nil {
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

// ---- 文本显示 ----

// showText 绘制一段字符串并按宽度度量推进文本矩阵。
func (r *renderer) showText(data []byte) {
	if r.analyze {
		if r.gs.renderMode != 3 {
			r.stats.TextShows++
		}
		return
	}
	f := r.gs.font
	if f == nil {
		// 无字体：按 500 宽度盲推进（容错）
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

// cidRune 把 Type0 的 CID 映射为 Unicode（cidFont 语义桥，惰性缓存；
// 0 为缺字形）。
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

// showCode 绘制单个字符码并推进文本矩阵。
func (r *renderer) showCode(f *renderFont, code int, isSpace bool) {
	// 文本渲染矩阵 Trm = [Tfs*Th 0 0 Tfs 0 Ts] × Tm × CTM
	fs := matrix{r.gs.fontSize * r.gs.hScale, 0, 0, r.gs.fontSize, 0, r.gs.rise}
	trm := mul(fs, mul(r.tm, r.gs.ctm))
	switch r.gs.renderMode {
	case 3:
		// 不可见文本（OCR 隐藏层）：不绘制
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
	// 推进文本矩阵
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

// glyphPath 返回单字形在设备空间的轮廓（sfnt：em 坐标经 trm 变换；
// Type3 走 drawType3Glyph 直接执行）。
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
					// cmap 显式命中（含 GID0 的轮廓字形，issue8234）。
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
		// 非嵌入 Type0：CID→Unicode（文本路径同语义）→ Droid 字形。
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
	// 把 em 坐标（Y 向下，来自 sfnt）转为 Y 向上后经 trm 变换到设备空间。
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
	// 字形轮廓子路径默认闭合
	for i := range out {
		out[i].closed = true
	}
	return out
}

// paintTextPath 按文本渲染模式绘制/裁剪字形路径。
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

// drawType3Glyph 执行 Type3 CharProc：字形坐标系经 FontMatrix × Trm 变换。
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
