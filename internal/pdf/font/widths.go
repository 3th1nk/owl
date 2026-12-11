package font

// Widths 为字体的宽度度量：宽度以 1/1000 字号单位表示（ISO 32000
// 9.2.1）。语义按 ISO 32000 9.7.4.3（简单字体 /Widths）与 9.7.6.2
// （Type0 的 /DW 与 /W），容错参照 hayro-font（Apache-2.0，见 NOTICE）。
type Widths struct {
	kind     Kind
	defaultW float64         // 缺省宽度：简单字体 MissingWidth，Type0 为 /DW
	table    map[int]float64 // 简单字体：码位 → 宽度；Type0：CID → 宽度
	ranges   []widthRange    // Type0 /W 的区间格式
	first    int             // 简单字体 /FirstChar
}

type widthRange struct {
	lo, hi int
	single float64
}

// WidthEntry 为 Type0 /W 数组的单条目：List 非空为逐项格式
// （First 起逐项），否则为区间格式（First–Last 同宽 Single）。
type WidthEntry struct {
	First  int
	Last   int
	Single float64
	List   []float64
}

// ParseSimpleWidths 解析简单字体宽度：/Widths 数组（/FirstChar 起）
// 与 /FontDescriptor 的 /MissingWidth。缺省估值 500。
func ParseSimpleWidths(first int, widths []float64, missingWidth float64) *Widths {
	w := &Widths{kind: KindSimple, defaultW: missingWidth, first: first}
	if len(widths) > 0 && first >= 0 {
		w.table = map[int]float64{}
		for i, width := range widths {
			w.table[first+i] = width
		}
	}
	if w.defaultW == 0 {
		w.defaultW = 500
	}
	return w
}

// WidthEntry 构造辅助：逐项列表格式。
func ListWidthEntry(first int, list []float64) WidthEntry {
	return WidthEntry{First: first, List: list}
}

// RangeWidthEntry 构造辅助：区间同宽格式。
func RangeWidthEntry(first, last int, single float64) WidthEntry {
	return WidthEntry{First: first, Last: last, Single: single}
}

// ParseCIDWidths 解析 Type0 宽度：/DW 缺省与 /W 各条目。
func ParseCIDWidths(dw float64, entries []WidthEntry) *Widths {
	w := &Widths{kind: KindType0, defaultW: dw, table: map[int]float64{}}
	if w.defaultW == 0 {
		w.defaultW = 1000
	}
	for _, e := range entries {
		switch {
		case e.List != nil:
			for i, width := range e.List {
				w.table[e.First+i] = width
			}
		case e.Last >= e.First:
			w.ranges = append(w.ranges, widthRange{lo: e.First, hi: e.Last, single: e.Single})
		}
	}
	return w
}

// GlyphWidth 返回码位（简单字体）或 CID（Type0）的宽度。
func (w *Widths) GlyphWidth(code int) float64 {
	if w == nil {
		return 500
	}
	if v, ok := w.table[code]; ok {
		return v
	}
	if w.kind == KindType0 {
		for _, r := range w.ranges {
			if code >= r.lo && code <= r.hi {
				return r.single
			}
		}
		return w.defaultW
	}
	if w.first > 0 && code >= w.first && code <= w.first+4096 {
		return w.defaultW
	}
	return w.defaultW
}
