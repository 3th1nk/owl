package font

// Widths holds font width metrics in 1/1000 text space units (ISO 32000
// 9.2.1). Semantics follow ISO 32000 9.7.4.3 (simple font /Widths) and
// 9.7.6.2 (Type0 /DW and /W); fault tolerance follows hayro-font
// (Apache-2.0, see NOTICE).
type Widths struct {
	kind     Kind
	defaultW float64         // default width: MissingWidth for simple fonts, /DW for Type0
	table    map[int]float64 // simple font: code -> width; Type0: CID -> width
	ranges   []widthRange    // Type0 /W range format
	first    int             // simple font /FirstChar
}

type widthRange struct {
	lo, hi int
	single float64
}

// WidthEntry is one entry of a Type0 /W array: a non-nil List is the item
// format (starting at First), otherwise the range format (First..Last share
// width Single).
type WidthEntry struct {
	First  int
	Last   int
	Single float64
	List   []float64
}

// ParseSimpleWidths parses simple font widths: the /Widths array (from
// /FirstChar) and /MissingWidth from /FontDescriptor. Default estimate is 500.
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

// ListWidthEntry builds the item-list format.
func ListWidthEntry(first int, list []float64) WidthEntry {
	return WidthEntry{First: first, List: list}
}

// RangeWidthEntry builds the range uniform-width format.
func RangeWidthEntry(first, last int, single float64) WidthEntry {
	return WidthEntry{First: first, Last: last, Single: single}
}

// ParseCIDWidths parses Type0 widths: the /DW default and /W entries.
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

// GlyphWidth returns the width of a code (simple font) or CID (Type0).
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
