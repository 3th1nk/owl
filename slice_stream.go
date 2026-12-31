package owl

// Streaming-backed slice generation: slices are produced directly from the
// streaming backends where available, so the whole-document IR (and, for
// block formats such as DOCX/ODT/DOC, the whole XML/paragraph pass) is never
// materialized at once. Formats without a streaming backend fall back to
// Parse + Manifest/Slice.

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/detect"
	"github.com/3th1nk/owl/internal/ooxml/xlsx"
)

// StreamSlices parses src and yields each slice in document order as a
// standalone IR document, returning the slice manifest. yield receives the
// slice's manifest entry (ID/Label/Width/Height; File/Bytes left for the
// caller to fill) and the standalone slice document. Returning a non-nil error
// from yield stops the stream and is returned unchanged.
//
// Streaming backends are used for XLSX/XLSB, XLS, ODS (one slice per
// worksheet), PPTX and PPT (slides), PDF and OFD (pages), EPUB (chapters), and
// DOCX/ODT/DOC (one flow slice assembled block by block). Other formats fall
// back to Parse + Manifest/Slice (e.g. ODP slides). Streamed sheet slices
// carry the worksheet group and its streamed table grid, including empty and
// hidden worksheets, comments, hyperlink markers and table-part metadata for
// XLSX/XLSB/XLS (XLS/ODS chart and image nodes remain Parse-only).
func StreamSlices(ctx context.Context, src *Source, yield func(entry SliceEntry, doc *Document) error, opts ...Option) (SliceManifest, error) {
	if src == nil {
		return SliceManifest{}, ErrEmptySource
	}
	if yield == nil {
		return SliceManifest{}, fmt.Errorf("owl: StreamSlices: nil yield callback")
	}
	data, err := src.ReadAll()
	if err != nil {
		return SliceManifest{}, err
	}
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	if err := ctxErr(ctx); err != nil {
		return SliceManifest{}, err
	}
	// Format detection mirrors Parse: encrypted OOXML sniffs the decrypted zip.
	clear, derr := prepareEncryptedOOXML(data, o.password)
	if derr != nil {
		return SliceManifest{}, derr
	}
	format := Format(detect.Sniff(src.Name, clear))
	src.MIME = mimeOf(format)
	m := SliceManifest{
		Kind:   SliceManifestKind,
		Schema: SchemaVersion,
		Format: format,
		Source: *src,
	}
	emit := func(entry SliceEntry, doc *Document) error {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		if err := yield(entry, doc); err != nil {
			return err
		}
		m.Entries = append(m.Entries, entry)
		return nil
	}

	switch format {
	case FormatXLSX, FormatXLSB:
		m.Slices = SliceKindSheets
		err = streamXLSXSlices(ctx, src, format, emit, opts)
	case FormatODS:
		m.Slices = SliceKindSheets
		err = streamSheetRowsSlices(ctx, src, format, emit, func(row func(sheet string, rowNo int, cells []Cell) error) error {
			return StreamODS(ctx, src, func(r ODSRow) error {
				return row(r.Sheet, r.Row, r.Cells)
			}, opts...)
		})
	case FormatXLS:
		m.Slices = SliceKindSheets
		err = streamXLSSlices(ctx, src, emit, opts)
	case FormatPPTX:
		m.Slices = SliceKindSlides
		next := 0
		err = StreamPPTX(ctx, src, func(s PPTXSlide) error {
			next++
			entry := SliceEntry{
				ID:     "slide-" + strconv.Itoa(next),
				Label:  streamSlideLabel(s.Document, "slide-"+strconv.Itoa(next)),
				Width:  s.Width,
				Height: s.Height,
			}
			return emit(entry, s.Document)
		}, opts...)
	case FormatPPT:
		m.Slices = SliceKindSlides
		next := 0
		err = StreamPPT(ctx, src, func(s PPTSlide) error {
			next++
			entry := SliceEntry{
				ID:    "slide-" + strconv.Itoa(next),
				Label: streamSlideLabel(s.Document, "slide-"+strconv.Itoa(next)),
			}
			return emit(entry, s.Document)
		}, opts...)
	case FormatPDF:
		m.Slices = SliceKindPages
		next := 0
		err = StreamPDF(ctx, src, func(p PDFPage) error {
			next++
			entry := SliceEntry{
				ID:     "page-" + strconv.Itoa(next),
				Label:  "Page " + strconv.Itoa(next),
				Width:  p.Width,
				Height: p.Height,
			}
			return emit(entry, p.Document)
		}, opts...)
	case FormatOFD:
		m.Slices = SliceKindPages
		next := 0
		err = StreamOFD(ctx, src, func(p OFDPage) error {
			next++
			entry := SliceEntry{
				ID:     "page-" + strconv.Itoa(next),
				Label:  "Page " + strconv.Itoa(next),
				Width:  p.Width,
				Height: p.Height,
			}
			return emit(entry, p.Document)
		}, opts...)
	case FormatEPUB:
		m.Slices = SliceKindChapters
		next := 0
		err = StreamEPUB(ctx, src, func(ch EPUBChapter) error {
			next++
			label := ch.ID
			if label == "" {
				label = ch.Path
			}
			entry := SliceEntry{
				ID:    "chapter-" + strconv.Itoa(next),
				Label: label,
			}
			return emit(entry, ch.Document)
		}, opts...)
	case FormatDOCX:
		m.Slices = SliceKindNone
		err = streamFlowDocSlices(ctx, src, format, emit, func(dst *Document) error {
			return StreamDOCX(ctx, src, func(b DOCXBlock) error {
				appendFlowDoc(dst, b.Document)
				return nil
			}, opts...)
		})
	case FormatODT:
		m.Slices = SliceKindNone
		err = streamFlowDocSlices(ctx, src, format, emit, func(dst *Document) error {
			return StreamODT(ctx, src, func(b ODTBlock) error {
				appendFlowDoc(dst, b.Document)
				return nil
			}, opts...)
		})
	case FormatDOC:
		m.Slices = SliceKindNone
		err = streamFlowDocSlices(ctx, src, format, emit, func(dst *Document) error {
			return StreamDOC(ctx, src, func(b DOCBlock) error {
				appendFlowDoc(dst, b.Document)
				return nil
			}, opts...)
		})
	default:
		// Fallback: whole-document Parse, then Manifest/Slice (e.g. ODP slides,
		// markup/text formats, containers with attachments).
		fm, ferr := streamParsedSlices(ctx, src, opts, yield)
		if ferr != nil {
			if fm.Format == "" {
				return m, ferr
			}
			return fm, ferr
		}
		return fm, nil
	}
	if err != nil {
		return m, err
	}
	if len(m.Entries) == 0 {
		// Streaming yielded no units (e.g. empty workbook or zero-chapter EPUB):
		// mirror Parse's single flow slice or error.
		fm, ferr := streamParsedSlices(ctx, src, opts, yield)
		if ferr != nil {
			if fm.Format == "" {
				return m, ferr
			}
			return fm, ferr
		}
		return fm, nil
	}
	return m, nil
}

// streamParsedSlices parses the whole document and yields its Manifest/Slice
// units; it is the fallback for formats without a streaming slice builder.
func streamParsedSlices(ctx context.Context, src *Source, opts []Option, yield func(SliceEntry, *Document) error) (SliceManifest, error) {
	doc, err := Parse(ctx, src, opts...)
	if err != nil {
		return SliceManifest{}, err
	}
	m := Manifest(doc)
	for i, entry := range m.Entries {
		if err := ctxErr(ctx); err != nil {
			return m, err
		}
		sliceDoc := Slice(doc, i)
		if sliceDoc == nil {
			return m, ErrSliceRange
		}
		if err := yield(entry, sliceDoc); err != nil {
			return m, err
		}
	}
	return m, nil
}

// streamXLSXSlices builds complete worksheet slices (including empty sheets,
// hidden state, table-part metadata, hyperlinks marker and comments) from the
// streaming worksheet reader.
func streamXLSXSlices(ctx context.Context, src *Source, format Format, emit func(SliceEntry, *Document) error, opts []Option) error {
	var (
		curDoc      *Document
		curGroup    NodeID
		curName     string
		curRows     [][]Cell
		curTables   []xlsx.TablePart
		curComments []xlsx.Comment
		curHasLinks bool
		sheetNo     int
	)
	flush := func() error {
		if curDoc == nil {
			return nil
		}
		td := buildStreamSheetTable(curRows, true)
		tblID := curDoc.NewNode()
		tbl := curDoc.Node(tblID)
		tbl.Layer = LayerBody
		tbl.Type = LabelTable
		tbl.Table = td
		tbl.Prov = streamSheetTableProv(curName, td)
		if len(curTables) > 0 {
			tbl.Attrs = Attrs{"xlsx.tables": xlsxTablesMeta(curTables)}
		}
		curDoc.AddChild(curGroup, tblID)
		addXLSXComments(curDoc, curGroup, curName, curComments)
		if curHasLinks {
			g := curDoc.Node(curGroup)
			if g.Attrs == nil {
				g.Attrs = Attrs{}
			}
			g.Attrs["xlsx.hasLinks"] = true
		}
		sheetNo++
		doc, name := curDoc, curName
		curDoc, curGroup, curRows, curTables, curComments, curHasLinks = nil, 0, nil, nil, nil, false
		return emit(SliceEntry{ID: "sheet-" + strconv.Itoa(sheetNo), Label: name}, doc)
	}
	hooks := &xlsxStreamHooks{
		sheetStart: func(entry *xlsx.SheetEntry) error {
			if curDoc != nil {
				if err := flush(); err != nil {
					return err
				}
			}
			doc := newStreamSliceDoc(src, format)
			group := addStreamSheetGroup(doc, entry.Name)
			if entry.State != "" && !strings.EqualFold(entry.State, "visible") {
				doc.Node(group).Attrs = Attrs{"xlsx.state": entry.State}
			}
			curDoc, curGroup, curName = doc, group, entry.Name
			return nil
		},
		sheetMeta: func(entry *xlsx.SheetEntry, meta *xlsx.StreamMeta) error {
			curTables = append(curTables[:0], meta.Tables...)
			return nil
		},
		sheetEnd: func(entry *xlsx.SheetEntry, comments []xlsx.Comment, ok bool) error {
			if !ok {
				curDoc, curGroup, curRows, curTables, curComments, curHasLinks = nil, 0, nil, nil, nil, false
				return nil
			}
			curComments = comments
			return flush()
		},
	}
	return streamXLSXWithHooks(ctx, src, func(r XLSXRow) error {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		row := make([]Cell, len(r.Cells))
		copy(row, r.Cells)
		for _, c := range row {
			if len(c.Links) > 0 {
				curHasLinks = true
			}
		}
		curRows = append(curRows, row)
		return nil
	}, opts, hooks)
}

// streamXLSSlices builds complete worksheet slices from the legacy XLS stream
// (including empty sheets and hidden state; charts/images stay Parse-only).
func streamXLSSlices(ctx context.Context, src *Source, emit func(SliceEntry, *Document) error, opts []Option) error {
	var (
		curDoc   *Document
		curGroup NodeID
		curName  string
		curRows  [][]Cell
		sheetNo  int
	)
	flush := func() error {
		if curDoc == nil {
			return nil
		}
		if len(curRows) > 0 {
			td := buildStreamSheetTable(curRows, true)
			tblID := curDoc.NewNode()
			tbl := curDoc.Node(tblID)
			tbl.Layer = LayerBody
			tbl.Type = LabelTable
			tbl.Table = td
			tbl.Prov = streamSheetTableProv(curName, td)
			curDoc.AddChild(curGroup, tblID)
		}
		sheetNo++
		doc, name := curDoc, curName
		curDoc, curGroup, curRows = nil, 0, nil
		return emit(SliceEntry{ID: "sheet-" + strconv.Itoa(sheetNo), Label: name}, doc)
	}
	hooks := &xlsStreamHooks{
		sheetStart: func(name string, hidden bool) error {
			if curDoc != nil {
				if err := flush(); err != nil {
					return err
				}
			}
			doc := newStreamSliceDoc(src, FormatXLS)
			group := addStreamSheetGroup(doc, name)
			if hidden {
				doc.Node(group).Attrs = Attrs{"xls.state": "hidden"}
			}
			curDoc, curGroup, curName = doc, group, name
			return nil
		},
	}
	err := streamXLSWithHooks(ctx, src, func(r XLSRow) error {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		if r.Row > len(curRows)+1 {
			for len(curRows) < r.Row-1 {
				curRows = append(curRows, nil)
			}
		}
		row := make([]Cell, len(r.Cells))
		copy(row, r.Cells)
		curRows = append(curRows, row)
		return nil
	}, opts, hooks)
	if err != nil {
		return err
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	return flush()
}

func newStreamSliceDoc(src *Source, format Format) *Document {
	doc := &Document{Schema: SchemaVersion, Format: format}
	doc.Source = *src
	doc.newRoot()
	return doc
}

func addStreamSheetGroup(doc *Document, name string) NodeID {
	id := doc.NewNode()
	g := doc.Node(id)
	g.Layer = LayerBody
	g.Type = LabelGroup
	g.Group = &Group{Kind: GroupSheet, Label: name}
	g.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorSheet, Value: name}}}}
	doc.AddChild(doc.Root, id)
	return id
}

func streamSheetTableProv(sheet string, td *TableData) []Provenance {
	if td != nil && td.Rows > 0 && td.Cols > 0 {
		return []Provenance{{Locators: []Locator{
			{Kind: LocatorSheet, Value: sheet},
			{Kind: LocatorRange, Value: "A1:" + colName(td.Cols) + strconv.Itoa(td.Rows)},
		}}}
	}
	return []Provenance{{Locators: []Locator{{Kind: LocatorSheet, Value: sheet}}}}
}

// streamSheetRowsSlices groups a row stream into one standalone sheet-document
// per worksheet and emits it when the sheet changes or the stream ends.
func streamSheetRowsSlices(ctx context.Context, src *Source, format Format, emit func(SliceEntry, *Document) error, run func(func(sheet string, rowNo int, cells []Cell) error) error) error {
	var (
		curSheet string
		curGroup NodeID
		curDoc   *Document
		rows     [][]Cell
		sheetNo  int
	)
	flush := func() error {
		if curDoc == nil {
			return nil
		}
		td := buildStreamSheetTable(rows, format != FormatODS)
		tblID := curDoc.NewNode()
		tbl := curDoc.Node(tblID)
		tbl.Layer = LayerBody
		tbl.Type = LabelTable
		tbl.Table = td
		if td.Rows > 0 && td.Cols > 0 {
			tbl.Prov = []Provenance{{Locators: []Locator{
				{Kind: LocatorSheet, Value: curSheet},
				{Kind: LocatorRange, Value: "A1:" + colName(td.Cols) + strconv.Itoa(td.Rows)},
			}}}
		} else {
			tbl.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorSheet, Value: curSheet}}}}
		}
		curDoc.AddChild(curGroup, tblID)
		sheetNo++
		entry := SliceEntry{
			ID:    "sheet-" + strconv.Itoa(sheetNo),
			Label: curSheet,
		}
		doc := curDoc
		curDoc = nil
		rows = nil
		return emit(entry, doc)
	}
	err := run(func(sheet string, rowNo int, cells []Cell) error {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		if curDoc == nil || sheet != curSheet {
			if err := flush(); err != nil {
				return err
			}
			curSheet = sheet
			curDoc = &Document{Schema: SchemaVersion, Format: format}
			curDoc.Source = *src
			curDoc.newRoot()
			curGroup = curDoc.NewNode()
			g := curDoc.Node(curGroup)
			g.Layer = LayerBody
			g.Type = LabelGroup
			g.Group = &Group{Kind: GroupSheet, Label: sheet}
			g.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorSheet, Value: sheet}}}}
			curDoc.AddChild(curDoc.Root, curGroup)
		}
		// Legacy XLS rows carry sparse worksheet row numbers (empty rows are
		// not emitted): preserve the dense grid slots Parse produces. ODS is
		// currently the only caller of this helper (XLS uses streamXLSSlices);
		// the branch stays for shared row-slice semantics if XLS routes here.
		if format == FormatXLS && rowNo > len(rows)+1 {
			for len(rows) < rowNo-1 {
				rows = append(rows, nil)
			}
		}
		row := make([]Cell, len(cells))
		copy(row, cells)
		rows = append(rows, row)
		return nil
	})
	if err != nil {
		return err
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	return flush()
}

// buildStreamSheetTable builds a TableData from streamed rows. XLSX/XLS Parse
// pad rows to the sheet-wide column count; ODS keeps rows unpadded (only Cols
// records the widest row), so pad mirrors that per-format behavior.
func buildStreamSheetTable(rows [][]Cell, pad bool) *TableData {
	td := &TableData{Rows: len(rows), Cells: rows}
	for _, row := range rows {
		if len(row) > td.Cols {
			td.Cols = len(row)
		}
	}
	if pad {
		for i := range td.Cells {
			if len(td.Cells[i]) < td.Cols {
				td.Cells[i] = append(td.Cells[i], make([]Cell, td.Cols-len(td.Cells[i]))...)
			}
		}
	}
	return td
}

// streamFlowDocSlices builds the single flow slice by running a block stream
// into one document.
func streamFlowDocSlices(ctx context.Context, src *Source, format Format, emit func(SliceEntry, *Document) error, run func(dst *Document) error) error {
	doc := &Document{Schema: SchemaVersion, Format: format}
	doc.Source = *src
	doc.newRoot()
	if err := run(doc); err != nil {
		return err
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	return emit(SliceEntry{ID: "doc"}, doc)
}

// streamSlideLabel resolves the slide group label from a slide document,
// falling back to the given default.
func streamSlideLabel(doc *Document, fallback string) string {
	if doc != nil && doc.Node(doc.Root) != nil {
		for _, id := range doc.Node(doc.Root).Children {
			n := doc.Node(id)
			if n != nil && n.Group != nil && n.Group.Kind == GroupSlide && n.Group.Label != "" {
				return n.Group.Label
			}
		}
	}
	return fallback
}

// appendFlowDoc appends a standalone block document into dst, remapping node
// and media indexes. Media entries with an identical Ref, MIMEType and Name are
// deduplicated, which relies on the streamed refs identifying content (DOCX
// refs come from the package part path, DOC refs from a document-wide
// ordinal); media without a Ref is never merged.
func appendFlowDoc(dst, src *Document) {
	sr := src.Node(src.Root)
	dr := dst.Node(dst.Root)
	if sr == nil || dr == nil {
		return
	}
	if len(sr.Attrs) > 0 {
		if dr.Attrs == nil {
			dr.Attrs = Attrs{}
		}
		for k, v := range sr.Attrs {
			if _, ok := dr.Attrs[k]; !ok {
				dr.Attrs[k] = v
			}
		}
	}
	if len(dst.Pages) == 0 && len(src.Pages) > 0 {
		dst.Pages = append([]Page(nil), src.Pages...)
	}
	mediaMap := make([]int, len(src.Media))
	for i, m := range src.Media {
		merged := -1
		if m.Ref != "" {
			for j := range dst.Media {
				dm := dst.Media[j]
				if dm.Ref == m.Ref && dm.MIMEType == m.MIMEType && dm.Name == m.Name {
					merged = j
					break
				}
			}
		}
		if merged < 0 {
			merged = len(dst.Media)
			dst.Media = append(dst.Media, m)
		}
		mediaMap[i] = merged
	}
	idmap := map[NodeID]NodeID{src.Root: dst.Root}
	srcIDs := make([]NodeID, 0, len(src.Nodes))
	for oldID, n := range src.Nodes {
		if oldID == int(src.Root) || n == nil {
			continue
		}
		newID := dst.NewNode()
		out := dst.Node(newID)
		copyNodeContent(out, n)
		if out.Media != nil {
			if out.Media.Index >= 0 && out.Media.Index < len(mediaMap) {
				out.Media.Index = mediaMap[out.Media.Index]
			}
		}
		if out.Table != nil {
			remapTableMedia(out.Table, mediaMap)
		}
		idmap[NodeID(oldID)] = newID
		srcIDs = append(srcIDs, NodeID(oldID))
	}
	for _, oldID := range srcIDs {
		sn := src.Node(oldID)
		dn := dst.Node(idmap[oldID])
		if sn.Parent == src.Root {
			dn.Parent = dst.Root
		} else if p, ok := idmap[sn.Parent]; ok {
			dn.Parent = p
		}
		for _, c := range sn.Children {
			if m, ok := idmap[c]; ok {
				dn.Children = append(dn.Children, m)
			}
		}
	}
	for _, c := range sr.Children {
		if m, ok := idmap[c]; ok {
			dr.Children = append(dr.Children, m)
		}
	}
	dst.Diagnostics = append(dst.Diagnostics, src.Diagnostics...)
}

// remapTableMedia rewrites cell media indexes in a freshly cloned table.
func remapTableMedia(td *TableData, mediaMap []int) {
	if td == nil {
		return
	}
	for r := range td.Cells {
		for c := range td.Cells[r] {
			cell := &td.Cells[r][c]
			if len(cell.Media) > 0 {
				idx := make([]int, len(cell.Media))
				for i, old := range cell.Media {
					if old >= 0 && old < len(mediaMap) {
						idx[i] = mediaMap[old]
					} else {
						idx[i] = old
					}
				}
				cell.Media = idx
			}
			for _, nt := range cell.NestedTables {
				remapTableMedia(nt, mediaMap)
			}
		}
	}
}
