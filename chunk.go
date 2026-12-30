package owl

import (
	"strconv"
	"strings"
)

// Chunk is one retrieval passage built from the IR: a section-bounded group
// of body content that traces back to its source locations.
type Chunk struct {
	// Text is the source content of the passage (blocks newline-joined,
	// tables as GFM pipe tables or HTML for span/nested structure). Repeated
	// context (repeated table headers from row splitting) is NOT part of
	// Text.
	Text string `json:"text"`
	// Context carries context repeated across split chunks (the GFM header
	// block repeated above each data-row group of a split table). Context +
	// "\n" + Text forms a complete table; removing Context and concatenating
	// the Text rows reconstructs the source rows in order without omissions
	// or duplicates.
	Context string `json:"context,omitempty"`
	// HeadingPath is the chain of headings (and sheet/slide group labels)
	// governing the passage, outermost first, including the heading directly
	// above it.
	HeadingPath []string `json:"heading_path,omitempty"`
	// NodeIDs are the contributing IR nodes' original pool identifiers.
	NodeIDs []NodeID `json:"nodes,omitempty"`
	// Prov aggregates all contributing source locations: page rectangles,
	// anchors, DOM paths, line ranges, and synthesized sheet ranges for
	// spreadsheet row groups.
	Prov []Provenance `json:"prov,omitempty"`
	// Oversized marks a passage whose single source element (one table row,
	// one paragraph, an unsplittable complex table) exceeds the budget: it is
	// kept whole, larger than the budget, rather than split mid-element.
	Oversized bool `json:"oversized,omitempty"`
}

// ChunkOptions configures Chunks.
type ChunkOptions struct {
	// Budget is the size cap per chunk. Measured in runes when Count is nil,
	// in whatever unit the caller's Count returns (typically tokens) when
	// set. Zero or negative means unbounded: each section stays one chunk and
	// nothing splits.
	Budget int
	// Count measures a text piece in the budget's unit when Budget > 0
	// (caller-supplied token counting; nil = rune count).
	Count func(string) int
	// Overlap carries trailing blocks from a finished passage into the next
	// one (same unit as Budget), so answers cut near a boundary stay
	// retrievable from both sides. Overlap applies only to block-boundary
	// splits within one section: section boundaries do not overlap (the
	// heading path changes), and split tables repeat their header instead
	// (the header is the table's context). Zero disables overlap.
	Overlap int
}

// headingEntry is one segment of the heading path stack.
type headingEntry struct {
	level int // heading level (1-based); 0 for sheet/slide group labels
	text  string
}

// chunkLine is one block accumulated into the current passage.
type chunkLine struct {
	text      string
	node      NodeID
	prov      []Provenance
	size      int // measured size of text
	oversized bool
}

// chunker accumulates passages during one tree walk.
type chunker struct {
	opts  ChunkOptions
	out   []Chunk
	stack []headingEntry // heading path stack (outermost first)
	sheet string         // nearest GroupSheet label, for range synthesis

	lines []chunkLine
}

// Chunks splits a parsed document into retrieval passages: body-layer content
// grouped by section boundaries (a heading starts a new passage), each
// carrying its heading path and every source location it was built from.
// Character or token budgets split passages at block boundaries (with
// optional overlap); oversized tables split at row boundaries with their
// header repeated into Context. Sheet and slide slices for lazy loading
// (Slice/SliceJSON) are unaffected: chunks walk the same tree the slices
// shard.
func Chunks(doc *Document, opts ChunkOptions) []Chunk {
	c := &chunker{opts: opts}
	c.walk(doc, doc.Root)
	c.flush()
	return c.out
}

// measure reports the budget size of one piece.
func (c *chunker) measure(s string) int {
	if c.opts.Count != nil {
		return c.opts.Count(s)
	}
	return len([]rune(s))
}

// pathSnapshot copies the current heading path.
func (c *chunker) pathSnapshot() []string {
	out := make([]string, len(c.stack))
	for i, e := range c.stack {
		out[i] = e.text
	}
	return out
}

// emit appends one chunk from the given lines.
func (c *chunker) emit(lines []chunkLine, path []string) {
	if len(lines) == 0 {
		return
	}
	texts := make([]string, len(lines))
	var nodes []NodeID
	var prov []Provenance
	oversized := false
	for i, l := range lines {
		texts[i] = l.text
		nodes = append(nodes, l.node)
		prov = append(prov, l.prov...)
		if l.oversized {
			oversized = true
		}
	}
	c.out = append(c.out, Chunk{
		Text:        strings.Join(texts, "\n"),
		HeadingPath: path,
		NodeIDs:     nodes,
		Prov:        dedupProv(prov),
		Oversized:   oversized,
	})
}

// flush emits the accumulated passage (if any) and empties the accumulator.
func (c *chunker) flush() {
	c.emit(c.lines, c.pathSnapshot())
	c.lines = nil
}

// flushCarry emits the accumulated passage, then re-seeds the accumulator
// with a trailing overlap window (at most Overlap measured units, and never
// the whole passage). No-op without Overlap or single-line passages.
func (c *chunker) flushCarry() {
	if c.opts.Overlap <= 0 || len(c.lines) <= 1 {
		c.flush()
		return
	}
	carrySize := 0
	start := len(c.lines)
	for i := len(c.lines) - 1; i >= 1; i-- {
		sz := c.lines[i].size + 1 // + join newline
		if carrySize+sz > c.opts.Overlap {
			break
		}
		carrySize += sz
		start = i
	}
	if start >= len(c.lines) {
		c.flush()
		return
	}
	carry := append([]chunkLine(nil), c.lines[start:]...)
	c.emit(c.lines, c.pathSnapshot())
	c.lines = carry
}

// totalSize is the measured size of the accumulator joined by newlines.
func (c *chunker) totalSize() int {
	size := 0
	for i, l := range c.lines {
		if i > 0 {
			size++
		}
		size += l.size
	}
	return size
}

// addLine appends one text block to the current passage, splitting at the
// budget when the passage already has content. A single oversized block is
// kept whole and flagged.
func (c *chunker) addLine(n *Node, text string) {
	sz := c.measure(text)
	if c.opts.Budget > 0 && len(c.lines) > 0 && c.totalSize()+1+sz > c.opts.Budget {
		c.flushCarry()
	}
	oversized := c.opts.Budget > 0 && sz > c.opts.Budget
	if oversized {
		c.flush()
	}
	c.lines = append(c.lines, chunkLine{text: text, node: n.ID, prov: n.Prov, size: sz, oversized: oversized})
	if oversized {
		c.flush()
	}
}

// setHeading flushes the current passage and installs a heading on the path
// stack: siblings and shallower headings pop, the heading starts the next
// passage (its text lives in HeadingPath, not duplicated in Text).
func (c *chunker) setHeading(n *Node) {
	c.flush()
	level := n.Level
	if level < 1 {
		level = 1
	}
	for len(c.stack) > 0 && c.stack[len(c.stack)-1].level >= level {
		c.stack = c.stack[:len(c.stack)-1]
	}
	c.stack = append(c.stack, headingEntry{level: level, text: n.Text})
}

// pushGroup installs a sheet/slide container label on the path stack.
func (c *chunker) pushGroup(label string) {
	c.stack = append(c.stack, headingEntry{level: 0, text: label})
}

// popGroup removes the innermost group label (group labels carry level 0 and
// survive heading pops).
func (c *chunker) popGroup() {
	if n := len(c.stack); n > 0 && c.stack[n-1].level == 0 {
		c.stack = c.stack[:n-1]
	}
}

// walk traverses the tree in document order, skipping export-hidden layers.
func (c *chunker) walk(doc *Document, id NodeID) {
	n := doc.Node(id)
	if n == nil {
		return
	}
	switch n.Layer {
	case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
		return
	}
	if n.Type == LabelGroup && n.Group != nil && (n.Group.Kind == GroupSheet || n.Group.Kind == GroupSlide || n.Group.Kind == GroupAttachment) {
		if n.Group.Label != "" {
			c.pushGroup(n.Group.Label)
			if n.Group.Kind == GroupSheet {
				c.sheet = n.Group.Label
			}
		}
		for _, ch := range n.Children {
			c.walk(doc, ch)
		}
		if n.Group.Label != "" {
			c.popGroup()
		}
		if n.Group.Kind == GroupSheet {
			c.sheet = ""
		}
		return
	}

	switch n.Type {
	case LabelTitle, LabelSectionHeader:
		if n.Text != "" {
			c.setHeading(n)
		}
	case LabelText, LabelUnknown, LabelListItem, LabelFormula, LabelCode:
		if strings.TrimSpace(n.Text) != "" {
			c.addLine(n, n.Text)
		}
	case LabelTable:
		c.addTable(n)
	case LabelPicture:
		if cap, _ := n.Attrs["pdf.caption"].(string); cap != "" {
			c.addLine(n, cap) // the caption stays with its figure
		} else if n.Media != nil && n.Media.Desc != "" {
			c.addLine(n, n.Media.Desc)
		}
	}

	for _, ch := range n.Children {
		c.walk(doc, ch)
	}
}

// addTable adds a table to the passage flow. Tables render as GFM pipe
// tables; span/nested structure keeps HTML and never splits (a whole
// oversized complex table is flagged instead). Plain oversized tables split
// at data-row boundaries with the header block repeated into Context.
func (c *chunker) addTable(n *Node) {
	td := n.Table
	if td == nil || len(td.Cells) == 0 {
		return
	}
	if !gfmPlainTable(td) {
		// Span/nested tables lose semantics when split: keep whole.
		c.addLine(n, tableHTML(td))
		return
	}
	full := tableGFM(td)
	if c.opts.Budget <= 0 || c.measure(full) <= c.opts.Budget {
		c.addLine(n, full)
		return
	}
	header := 0
	for header < len(td.Cells) && rowHasHeader(td.Cells[header]) {
		header++
	}
	// Split at data-row boundaries: the GFM header block repeats as Context,
	// data rows serialize as pipe lines so Context + "\n" + Text is a
	// complete table and removing Context reconstructs the source rows in
	// order.
	c.flush()
	ctx := gfmHeaderBlock(td, header)
	ctxSize := c.measure(ctx)
	sheet := c.sheetName(n)
	split := func(r1, r2 int, text string, oversized bool) {
		c.out = append(c.out, Chunk{
			Text:        text,
			Context:     ctx,
			HeadingPath: c.pathSnapshot(),
			NodeIDs:     []NodeID{n.ID},
			Prov:        append(c.tableProv(td, sheet, r1, r2), n.Prov...),
			Oversized:   oversized,
		})
	}
	group := []string{}
	groupSize := 0
	rStart, rEnd := 0, 0
	for r := header; r < len(td.Cells); r++ {
		row := gfmPipeRow(td.Cells[r])
		sz := c.measure(row)
		if sz+ctxSize > c.opts.Budget {
			// Single row exceeding the budget (header included): keep it
			// whole and report it.
			split(r, r, row, true)
			continue
		}
		if len(group) > 0 && groupSize+1+sz+ctxSize > c.opts.Budget {
			split(rStart, rEnd, strings.Join(group, "\n"), false)
			group = nil
			groupSize = 0
		}
		if len(group) == 0 {
			rStart = r
		}
		group = append(group, row)
		rEnd = r
		groupSize += sz
		if len(group) > 1 {
			groupSize++
		}
	}
	if len(group) > 0 {
		split(rStart, rEnd, strings.Join(group, "\n"), false)
	}
}

// gfmHeaderBlock serializes the leading header rows as a GFM block: first
// header row, separator, then any remaining header rows.
func gfmHeaderBlock(td *TableData, header int) string {
	if header <= 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(gfmPipeRow(td.Cells[0]) + "\n")
	b.WriteString("|")
	for range td.Cells[0] {
		b.WriteString(" --- |")
	}
	b.WriteString("\n")
	for r := 1; r < header; r++ {
		b.WriteString(gfmPipeRow(td.Cells[r]) + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// gfmPipeRow renders one grid row as a GFM pipe line.
func gfmPipeRow(row []Cell) string {
	var b strings.Builder
	b.WriteString("|")
	for _, c := range row {
		b.WriteString(" " + gfmCellText(c.Text) + " |")
	}
	return b.String()
}

// sheetName resolves the spreadsheet name for synthesized range locators:
// the table node's own sheet locator first, the enclosing GroupSheet label
// otherwise (empty outside workbooks).
func (c *chunker) sheetName(n *Node) string {
	for _, p := range n.Prov {
		for _, l := range p.Locators {
			if l.Kind == LocatorSheet {
				return l.Value
			}
		}
	}
	return c.sheet
}

// tableProv synthesizes the sheet-range locator covering one split's source
// rows (grid indices r1..r2; source rows resolve per cell — explicit Cell.Row
// when the dense slot deviates, grid position otherwise — and the column span
// covers the widest included cells).
func (c *chunker) tableProv(td *TableData, sheet string, r1, r2 int) []Provenance {
	lo, hi, colLo, colHi := 0, 0, 0, 0
	for r := r1; r <= r2 && r < len(td.Cells); r++ {
		for cIdx, cell := range td.Cells[r] {
			row, col := cell.Row, cell.Column
			if row <= 0 {
				row = r + 1
			}
			if col <= 0 {
				col = cIdx + 1
			}
			if lo == 0 || row < lo {
				lo = row
			}
			if row > hi {
				hi = row
			}
			if colLo == 0 || col < colLo {
				colLo = col
			}
			if col > colHi {
				colHi = col
			}
		}
	}
	if lo == 0 || sheet == "" {
		return nil
	}
	return []Provenance{{Locators: []Locator{
		{Kind: LocatorSheet, Value: sheet},
		{Kind: LocatorRange, Value: colName(colLo) + strconv.Itoa(lo) + ":" + colName(colHi) + strconv.Itoa(hi)},
	}}}
}

// colName renders a 1-based spreadsheet column number as letters (1 → A, 27 → AA).
func colName(col int) string {
	var b []byte
	for col > 0 {
		b = append([]byte{byte('A' + (col-1)%26)}, b...)
		col = (col - 1) / 26
	}
	return string(b)
}

// dedupProv drops byte-identical consecutive provenance entries.
func dedupProv(in []Provenance) []Provenance {
	if len(in) == 0 {
		return nil
	}
	out := in[:1]
	for _, p := range in[1:] {
		last := &out[len(out)-1]
		if provEqual(*last, p) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// provEqual compares two provenance entries field-wise.
func provEqual(a, b Provenance) bool {
	if a.Page != b.Page || a.Offset != b.Offset || a.Length != b.Length {
		return false
	}
	if (a.BBox == nil) != (b.BBox == nil) {
		return false
	}
	if a.BBox != nil && *a.BBox != *b.BBox {
		return false
	}
	if len(a.Locators) != len(b.Locators) {
		return false
	}
	for i, l := range a.Locators {
		if l != b.Locators[i] {
			return false
		}
	}
	return true
}

// SectionText returns the full text of the section containing chunk c — the
// "big" side of small-to-big retrieval: index the budget-split chunks, then
// expand a retrieval hit to its whole section with one call. It re-chunks the
// document without a budget (deterministic, same rendering) and returns the
// passage whose heading path matches c's and whose nodes contain any of c's
// nodes; "" when c does not belong to this document (or the section is empty).
func SectionText(doc *Document, c Chunk) string {
	sections := Chunks(doc, ChunkOptions{})
	for _, s := range sections {
		if !sameStrings(s.HeadingPath, c.HeadingPath) {
			continue
		}
		for _, id := range c.NodeIDs {
			for _, sid := range s.NodeIDs {
				if sid == id {
					return s.Text
				}
			}
		}
	}
	return ""
}

// sameStrings compares two string slices element-wise.
func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
