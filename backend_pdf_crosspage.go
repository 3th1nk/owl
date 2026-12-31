package owl

// Cross-page content merging: paragraphs whose sentence continues onto the
// next page and tables continued across a page break join into single nodes.
// Conservative guards only -- this pass intentionally misses merges over
// aggressive heuristics. OCR and digital text paths share the pass (both
// project LabelText body nodes with per-node provenance).

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/3th1nk/owl/internal/pdf/assemble"
)

// mergeCrossPage joins body content split across page boundaries, in place.
// Guards: consecutive pages in provenance, uninterrupted adjacency in reading
// order (furniture and notes in between do not break adjacency, body nodes
// do), matching node kinds, no terminal punctuation on the leading text span,
// no list marker starting the continuation, and column overlap between the
// provenance boxes (two-column pages must not fuse columns). Absorbed nodes
// are compacted out of the node pool.
func mergeCrossPage(doc *Document) {
	root := doc.Node(doc.Root)
	if root == nil {
		return
	}
	merged := mergeStructTableSegments(doc, root)
	var (
		keep     []NodeID
		lastID   NodeID
		lastPage int
		lastKind int // 0 none, 1 text, 2 table
	)
	absorb := func() { merged++ } // absorbed nodes are dropped from keep
	for _, id := range root.Children {
		n := doc.Node(id)
		if n == nil || n.Layer != LayerBody {
			keep = append(keep, id)
			continue
		}
		page := 0
		if len(n.Prov) > 0 {
			page = n.Prov[0].Page
		}
		did := false
		if lastID != 0 && page == lastPage+1 {
			switch lastKind {
			case 1:
				did = joinParagraphs(doc.Node(lastID), n)
			case 2:
				did = mergeContinuedTable(doc.Node(lastID), n)
			}
		}
		if did {
			// The surviving node now spans both locations: absorbed nodes'
			// provenance joins the leader's (multi-entry Prov = content
			// spanning multiple locations, per the provenance contract).
			if lead := doc.Node(lastID); lead != nil {
				lead.Prov = append(lead.Prov, n.Prov...)
			}
			absorb()
			continue // chains: the leading node stays as lastID
		}
		keep = append(keep, id)
		switch {
		case textCandidate(n):
			lastID, lastPage, lastKind = id, page, 1
		case tableCandidate(n):
			lastID, lastPage, lastKind = id, page, 2
		default:
			lastID, lastPage, lastKind = 0, 0, 0
		}
	}
	if merged > 0 {
		root.Children = keep
		compactNodes(doc)
	}
}

// textCandidate reports whether a node can participate in a cross-page
// paragraph merge: plain body text, no heading level, no attached payloads.
func textCandidate(n *Node) bool {
	return n.Type == LabelText && n.Level == 0 && n.Table == nil &&
		n.Media == nil && n.Group == nil && n.Text != ""
}

// tableCandidate reports whether a node can participate in a cross-page table
// continuation: a table with more than one column (single-column "tables" are
// layout boxes).
func tableCandidate(n *Node) bool {
	return n.Type == LabelTable && n.Table != nil && n.Table.Cols > 1
}

// joinParagraphs appends next's text to lead when the sentence continues:
// the continuation must start with a lowercase letter (or a caseless/CJK
// script), both spans must carry letters (page numbers and bare digits do not
// join), and the leading span must not end with terminal punctuation.
func joinParagraphs(lead, next *Node) bool {
	if lead == nil || next == nil || !textCandidate(lead) || !textCandidate(next) {
		return false
	}
	if endsSentence(lead.Text) {
		return false
	}
	if _, list := assemble.MatchListItem(next.Text); list {
		return false
	}
	if !continuationStart(next.Text) || !hasLetter(lead.Text) || !hasLetter(next.Text) {
		return false
	}
	// Repeated page furniture in body clothing (print slugs like
	// "p20-40.qxd ... Page 12" / "Page 13"): the continuation starting with
	// the same word as the leading span is a repeated slug, not prose.
	if spanFirstWord(lead.Text) == spanFirstWord(next.Text) {
		return false
	}
	// Bound pathological flows (whole-document lowercase text): a merged span
	// past ~8KB stops absorbing further pages.
	if len(lead.Text) > 8192 {
		return false
	}
	if !sameColumn(lead, next) {
		return false
	}
	lead.Text = joinSpanText(lead.Text, next.Text)
	return true
}

// spanFirstWord returns the first whitespace-delimited token, lowercased.
func spanFirstWord(text string) string {
	t := strings.Fields(text)
	if len(t) == 0 {
		return ""
	}
	return strings.ToLower(strings.Trim(t[0], ".,;:"))
}

// continuationStart reports whether a span can continue a sentence: a
// lowercase letter, or a letter of a caseless script (CJK/Hangul/Kana,
// Arabic, Hebrew). Uppercase starts and bare digits are new content.
func continuationStart(text string) bool {
	t := strings.TrimLeft(text, " \t\n")
	if t == "" {
		return false
	}
	r, _ := utf8.DecodeRuneInString(t)
	return unicode.IsLower(r) || noSpaceScript(r) ||
		unicode.Is(unicode.Arabic, r) || unicode.Is(unicode.Hebrew, r)
}

// hasLetter reports whether the text contains any letter.
func hasLetter(text string) bool {
	for _, r := range text {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

// mergeStructTableSegments rejoins segments split from one structure-tree
// /Table across pages (same owner identity), regardless of intervening page
// furniture or text nodes. Segments that cannot be appended (column-count
// mismatch) stay separate. Structure-tree tables without explicit /TH header
// markers then get the project-wide first-row-text convention (markHeaderRow).
func mergeStructTableSegments(doc *Document, root *Node) int {
	leads := map[int]NodeID{}
	keep := make([]NodeID, 0, len(root.Children))
	merged := 0
	for _, id := range root.Children {
		n := doc.Node(id)
		if n != nil && n.Type == LabelTable && n.Table != nil && n.structTableOwner != 0 {
			if leadID, ok := leads[n.structTableOwner]; ok {
				if lead := doc.Node(leadID); lead != nil && lead.Table != nil && appendTableRows(lead.Table, n.Table) {
					lead.Prov = append(lead.Prov, n.Prov...)
					merged++
					continue
				}
			} else {
				leads[n.structTableOwner] = id
			}
		}
		keep = append(keep, id)
	}
	root.Children = keep
	for _, id := range keep {
		n := doc.Node(id)
		if n != nil && n.Type == LabelTable && n.Table != nil && n.structTableOwner != 0 {
			markStructHeader(n.Table)
		}
	}
	return merged
}

// markStructHeader applies the first-row-text header convention to a
// structure-tree table only when the producer supplied no explicit /TH
// header cells.
func markStructHeader(td *TableData) {
	for _, row := range td.Cells {
		for _, c := range row {
			if c.Header {
				return
			}
		}
	}
	markHeaderRow(td)
}

// mergeContinuedTable appends next's rows to lead's grid when the tables look
// like one continued table: same column count and uninterrupted adjacency. A
// repeated header row (cells equal to the leading table's first row) is
// dropped, and the appended cells' stale source coordinates are cleared.
// colAlignTol is the column-boundary alignment tolerance for cross-page
// table continuation: continued tables render at the same margins, so their
// internal column boundaries should coincide within a few points.
const colAlignTol = 3.0

func mergeContinuedTable(lead, next *Node) bool {
	if lead == nil || next == nil || !tableCandidate(lead) || !tableCandidate(next) {
		return false
	}
	at, bt := lead.Table, next.Table
	if at.Cols == 0 || at.Cols != bt.Cols {
		return false
	}
	// Column-geometry alignment: a continued table renders at the same
	// margins, so internal column boundaries must line up within 3pt. Paths
	// without column geometry (nil ColX) skip this check.
	if len(at.ColX) == at.Cols+1 && len(bt.ColX) == bt.Cols+1 {
		for c := 1; c < at.Cols; c++ {
			if math.Abs(at.ColX[c]-bt.ColX[c]) > colAlignTol {
				return false
			}
		}
	}
	return appendTableRows(at, bt)
}

// appendTableRows appends bt's rows to at, dropping a repeated first row and
// clearing stale source coordinates.
func appendTableRows(at, bt *TableData) bool {
	if at == nil || bt == nil || at.Cols == 0 || at.Cols != bt.Cols {
		return false
	}
	rows := bt.Cells
	if len(rows) > 0 && len(at.Cells) > 0 && firstRowRepeated(at.Cells[0], rows[0]) {
		rows = rows[1:]
	}
	if len(rows) == 0 {
		rows = nil
	}
	for _, row := range rows {
		for j := range row {
			row[j].Row, row[j].Column = 0, 0
		}
	}
	at.Cells = append(at.Cells, rows...)
	at.Rows += len(rows)
	return true
}

// firstRowRepeated reports whether row repeats the header row column-wise
// (every non-empty cell matches; at least one non-empty cell required).
func firstRowRepeated(header, row []Cell) bool {
	if len(header) == 0 || len(row) != len(header) {
		return false
	}
	any := false
	for j := range row {
		if strings.TrimSpace(row[j].Text) == "" {
			continue
		}
		if strings.TrimSpace(row[j].Text) != strings.TrimSpace(header[j].Text) {
			return false
		}
		any = true
	}
	return any
}

// endsSentence reports whether the text ends with terminal punctuation
// (closing quotes and brackets are looked past).
func endsSentence(text string) bool {
	t := strings.TrimRight(text, " \t\n")
	for {
		r, size := utf8.DecodeLastRuneInString(t)
		if size == 0 {
			return false
		}
		switch r {
		case '"', '”', '』', '」', '】', '〉', '》', '»', '\'', '’', ')', '）', ']':
			t = t[:len(t)-size]
			continue
		}
		switch r {
		case '.', '!', '?', '。', '！', '？', '…', ';', '；', ':', '：':
			return true
		}
		return false
	}
}

// joinSpanText joins two split text spans: hyphenated line breaks dehyphenate,
// CJK/Hangul/Kana joins without a space, scripts otherwise join with one.
func joinSpanText(a, b string) string {
	at := strings.TrimRight(a, " \t\n")
	bt := strings.TrimLeft(b, " \t\n")
	if hr, size := utf8.DecodeLastRuneInString(at); size > 0 &&
		(hr == '-' || hr == '–' || hr == '‐' || hr == '‑' || hr == 0x00AD) {
		if br, _ := utf8.DecodeRuneInString(bt); br == utf8.RuneError ||
			unicode.IsLower(br) || unicode.IsDigit(br) {
			return at[:len(at)-size] + bt
		}
	}
	ar, _ := utf8.DecodeLastRuneInString(at)
	br, _ := utf8.DecodeRuneInString(bt)
	if noSpaceScript(ar) || noSpaceScript(br) {
		return at + bt
	}
	return at + " " + bt
}

// noSpaceScript reports whether a rune joins without an intervening space
// (CJK ideographs, kana, hangul).
func noSpaceScript(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) ||
		(r >= 0x3000 && r <= 0x303F)
}

// sameColumn requires the provenance boxes to overlap horizontally by at
// least half of the narrower box (two-column pages must not fuse columns);
// missing geometry skips the check.
func sameColumn(a, b *Node) bool {
	pa, pb := provBox(a), provBox(b)
	if pa == nil || pb == nil {
		return true
	}
	wa, wb := pa.X1-pa.X0, pb.X1-pb.X0
	if wa <= 0 || wb <= 0 {
		return true
	}
	ov := minF(pa.X1, pb.X1) - maxF(pa.X0, pb.X0)
	if ov <= 0 {
		return false
	}
	return ov >= 0.5*minF(wa, wb)
}

// provBox returns the first provenance box, or nil.
func provBox(n *Node) *Rect {
	if len(n.Prov) > 0 {
		return n.Prov[0].BBox
	}
	return nil
}

func minF(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func maxF(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

// compactNodes drops nodes unreachable from the root and renumbers NodeIDs
// (root/parent/children are rewritten; no other structure carries node IDs).
func compactNodes(doc *Document) {
	reachable := map[NodeID]NodeID{} // old -> new
	order := []NodeID{}
	var walk func(id NodeID)
	walk = func(id NodeID) {
		if _, ok := reachable[id]; ok {
			return
		}
		reachable[id] = NodeID(len(order))
		order = append(order, id)
		if n := doc.Node(id); n != nil {
			for _, c := range n.Children {
				walk(c)
			}
		}
	}
	walk(doc.Root)
	nodes := make([]*Node, len(order))
	for old, new := range reachable {
		n := doc.Node(old)
		n.ID = new
		nodes[new] = n
	}
	doc.Nodes = nodes
	doc.Root = reachable[doc.Root]
	for _, n := range doc.Nodes {
		n.Parent = reachable[n.Parent]
		for i, c := range n.Children {
			n.Children[i] = reachable[c]
		}
	}
}
