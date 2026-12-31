package owl

import (
	"context"
	"fmt"
	"math"
	"path"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/archive"
	"github.com/3th1nk/owl/internal/ooxml"
)

// ofdTextItem is the layout and text of one text object on a page.
type ofdTextItem struct {
	x, y, w, h float64
	text       string
	fontName   string
	fontPt     float64
	bold       bool
	italic     bool
}

// ofdImageItem is the layout and resource ID of one ImageObject on a page.
type ofdImageItem struct {
	x, y, w, h float64
	resID      int
}

// parseOFD parses OFD (GB/T 33190 fixed-layout document) input: OFD.xml ->
// DocRoot Document.xml -> page Content.xml (including template pages TemplatePage),
// extracting text objects and ImageObject images; projects text by page reading
// position (line clustering + x sort) to text nodes, stores images via
// ResourceStore, and emits picture nodes with Prov bounding boxes.
func parseOFD(ctx context.Context, doc *Document, data []byte, store ResourceStore) error {
	mediaIdx := map[string]int{}
	return walkOFDPages(ctx, data, func(pg *ofdPageData) error {
		ofdProjectPage(doc, ctx, store, pg.z, mediaIdx, pg.resources, pg.pageNo, pg.items, pg.images, pg.axisLines)
		doc.Pages = append(doc.Pages, pg.size)
		return nil
	})
}

// ofdPageData is one rendered OFD page ready for projection.
type ofdPageData struct {
	z         *archive.Package
	pageNo    int
	size      Page
	resources map[int]string
	items     []ofdTextItem
	images    []ofdImageItem
	axisLines []ofdAxisLine
}

// walkOFDPages reads the OFD package structure and yields each readable page
// in document order. Shared by parseOFD and StreamOFD.
func walkOFDPages(ctx context.Context, data []byte, yield func(*ofdPageData) error) error {
	z, err := archive.OpenPackage(data, 20000, 256<<20, 512<<20)
	if err != nil {
		return err
	}
	ofdData, err := z.Read("OFD.xml")
	if err != nil {
		return fmt.Errorf("ofd: missing OFD.xml: %w", err)
	}
	ofdTree, err := ooxml.ParseTree(decodeXMLCharset(ofdData))
	if err != nil && ofdTree == nil {
		return fmt.Errorf("ofd: parse OFD.xml: %w", err)
	}
	var docRoots []string
	for _, n := range ofdTree.Descendants("DocRoot") {
		if p := strings.TrimSpace(n.DeepText()); p != "" {
			docRoots = append(docRoots, archive.NormalizeName(p))
		}
	}
	if len(docRoots) == 0 {
		return fmt.Errorf("ofd: OFD.xml has no DocRoot")
	}
	pageNo := 0
	for _, docRoot := range docRoots {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		docData, err := z.Read(docRoot)
		if err != nil {
			return fmt.Errorf("ofd: read Document.xml: %w", err)
		}
		docTree, err := ooxml.ParseTree(decodeXMLCharset(docData))
		if err != nil && docTree == nil {
			return fmt.Errorf("ofd: parse Document.xml: %w", err)
		}
		baseDir := path.Dir(docRoot)
		if baseDir == "." {
			baseDir = ""
		}
		resources := ofdLoadResources(z, docTree, baseDir)
		fonts := ofdLoadFonts(z, docTree, baseDir)
		templates := map[string]string{}
		var pageW, pageH float64
		if common := findODFChild(docTree, "CommonData"); common != nil {
			for _, tp := range common.ChildrenOf("TemplatePage") {
				if id := tp.Attr("ID"); id != "" {
					templates[id] = archive.NormalizeName(tp.Attr("BaseLoc"))
				}
			}
			if area := findODFChild(common, "PageArea"); area != nil {
				if box := findODFChild(area, "PhysicalBox"); box != nil {
					if nums := parseOFDFloats(box.DeepText()); len(nums) >= 4 {
						pageW = math.Abs(nums[2] - nums[0])
						pageH = math.Abs(nums[3] - nums[1])
					}
				}
			}
		}
		pages := findODFChild(docTree, "Pages")
		if pages == nil {
			continue
		}
		contentCache := map[string][]ofdTextItem{}
		imageCache := map[string][]ofdImageItem{}
		loadImages := func(p string) []ofdImageItem {
			if imgs, ok := imageCache[p]; ok {
				return imgs
			}
			raw, err := z.Read(p)
			if err != nil {
				imageCache[p] = nil
				return nil
			}
			tree, err := ooxml.ParseTree(decodeXMLCharset(raw))
			if tree == nil {
				imageCache[p] = nil
				return nil
			}
			_ = err
			var imgs []ofdImageItem
			for _, obj := range tree.Descendants("ImageObject") {
				if strings.EqualFold(strings.TrimSpace(obj.Attr("Visible")), "false") {
					continue
				}
				resStr := obj.Attr("ResourceID")
				if resStr == "" {
					resStr = obj.Attr("ResouceID") // compatibility with generators that misspell it
				}
				rid, err := strconv.Atoi(strings.TrimSpace(resStr))
				if err != nil {
					continue
				}
				it := ofdImageItem{resID: rid}
				if nums := parseOFDFloats(obj.Attr("Boundary")); len(nums) >= 4 {
					it.x, it.y, it.w, it.h = nums[0], nums[1], nums[2], nums[3]
				}
				imgs = append(imgs, it)
			}
			imageCache[p] = imgs
			return imgs
		}
		loadItems := func(p string) []ofdTextItem {
			if items, ok := contentCache[p]; ok {
				return items
			}
			raw, err := z.Read(p)
			if err != nil {
				contentCache[p] = nil
				return nil
			}
			tree, err := ooxml.ParseTree(decodeXMLCharset(raw))
			if tree == nil {
				contentCache[p] = nil
				return nil
			}
			_ = err
			var items []ofdTextItem
			for _, obj := range tree.Descendants("TextObject") {
				bx, by, bw, bh := 0.0, 0.0, 0.0, 0.0
				if nums := parseOFDFloats(obj.Attr("Boundary")); len(nums) >= 4 {
					bx, by, bw, bh = nums[0], nums[1], nums[2], nums[3]
				}
				fontMM := 0.0
				if v, ok := parseOFDFFloat1(obj.Attr("Size")); ok && v > 0 {
					fontMM = v // millimetres, same unit as the boundary
				}
				fontPt := fontMM * mmToPt
				var font ofdFont
				if id, err := strconv.Atoi(strings.TrimSpace(obj.Attr("Font"))); err == nil {
					font = fonts[id]
				}
				for _, tc := range obj.Descendants("TextCode") {
					text := strings.TrimSpace(tc.DeepText())
					if text == "" {
						continue
					}
					it := ofdTextItem{text: text, fontName: font.name, fontPt: fontPt, bold: font.bold, italic: font.italic}
					x, y := 0.0, 0.0
					if v, ok := parseOFDFFloat1(tc.Attr("X")); ok {
						x = v
					}
					if v, ok := parseOFDFFloat1(tc.Attr("Y")); ok {
						y = v
					}
					// Glyph-level placement: the TextCode origin is relative to
					// the object boundary and its Y is the baseline, so the
					// line box spans one font height above the baseline. Width
					// comes from the DeltaX run when declared, else the rest of
					// the boundary.
					x0 := math.Max(bx, math.Min(bx+x, bx+bw))
					if fontMM > 0 && by+y-fontMM >= by {
						it.y, it.h = by+y-fontMM, fontMM
					} else {
						it.y, it.h = by, bh
					}
					it.x, it.w = x0, math.Max(bx+bw-x0, 0.1)
					if deltas := parseOFDFloats(tc.Attr("DeltaX")); len(deltas) > 0 {
						sum := 0.0
						for _, d := range deltas {
							sum += math.Abs(d)
						}
						if sum > 0 {
							it.w = math.Min(sum, math.Max(bx+bw-x0, sum))
						}
					}
					items = append(items, it)
				}
			}
			contentCache[p] = items
			return items
		}
		pageClip := ofdBox{x0: -1e9, y0: -1e9, x1: 1e9, y1: 1e9}
		if pageW > 0 && pageH > 0 {
			pageClip = ofdBox{x0: 0, y0: 0, x1: pageW, y1: pageH}
		}
		pathCache := map[string][]ofdAxisLine{}
		loadPaths := func(p string) []ofdAxisLine {
			key := fmt.Sprintf("%s|%.3f,%.3f,%.3f,%.3f", p, pageClip.x0, pageClip.y0, pageClip.x1, pageClip.y1)
			if lines, ok := pathCache[key]; ok {
				return lines
			}
			raw, err := z.Read(p)
			if err != nil {
				pathCache[key] = nil
				return nil
			}
			tree, err := ooxml.ParseTree(decodeXMLCharset(raw))
			if tree == nil {
				pathCache[key] = nil
				return nil
			}
			_ = err
			var lines []ofdAxisLine
			for idx, obj := range tree.Descendants("PathObject") {
				lines = append(lines, ofdPathAxisLines(obj, pageClip, idx)...)
			}
			pathCache[key] = lines
			return lines
		}
		for _, pageNode := range pages.ChildrenOf("Page") {
			if err := ctxErr(ctx); err != nil {
				return err
			}
			baseLoc := pageNode.Attr("BaseLoc")
			if baseLoc == "" {
				continue
			}
			pagePath := archive.NormalizeName(path.Join(baseDir, strings.TrimPrefix(baseLoc, "/")))
			raw, err := z.Read(pagePath)
			if err != nil {
				continue
			}
			pageTree, _ := ooxml.ParseTree(decodeXMLCharset(raw))
			pageNo++
			var items []ofdTextItem
			var images []ofdImageItem
			var axisLines []ofdAxisLine
			if pageTree != nil {
				// Pages may reference template pages (background/foreground); include template text/images/paths as well.
				for _, tpl := range pageTree.Descendants("Template") {
					if id := tpl.Attr("TemplateID"); id != "" {
						if loc, ok := templates[id]; ok {
							tplPath := archive.NormalizeName(path.Join(baseDir, strings.TrimPrefix(loc, "/")))
							items = append(items, loadItems(tplPath)...)
							images = append(images, loadImages(tplPath)...)
							axisLines = append(axisLines, loadPaths(tplPath)...)
						}
					}
				}
			}
			items = append(items, loadItems(pagePath)...)
			images = append(images, loadImages(pagePath)...)
			axisLines = append(axisLines, loadPaths(pagePath)...)
			size := Page{}
			if pageW > 0 && pageH > 0 {
				size = Page{Width: pageW * mmToPt, Height: pageH * mmToPt}
			}
			if err := yield(&ofdPageData{
				z:         z,
				pageNo:    pageNo,
				size:      size,
				resources: resources,
				items:     items,
				images:    images,
				axisLines: axisLines,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// ofdProjectPage projects a page's text lines, border tables and images to IR
// nodes in XYCut reading order: tables consume text lines inside their bounding
// boxes; remaining lines/images/tables are sorted together.
func ofdProjectPage(doc *Document, ctx context.Context, store ResourceStore, z *archive.Package, mediaIdx map[string]int, resources map[int]string, pageNo int, items []ofdTextItem, images []ofdImageItem, axisLines []ofdAxisLine) {
	rawLines := ofdBuildRawLines(items)
	tables := ofdRecoverTables(axisLines, rawLines)
	consumed := map[int]bool{}
	for _, t := range tables {
		for idx := range t.consumed {
			consumed[idx] = true
		}
	}
	var remaining []ofdTextLine
	for i, line := range rawLines {
		if !consumed[i] {
			remaining = append(remaining, line)
		}
	}
	lines := ofdMergeVisualLines(remaining)
	var entries []ofdPageEntry
	for _, t := range tables {
		entries = append(entries, ofdPageEntry{kind: 1, table: t, box: t.box, hasBox: true, order: t.order})
	}
	for i, line := range lines {
		entries = append(entries, ofdPageEntry{kind: 0, lineIdx: i, box: line.box, hasBox: line.hasBox, order: line.order})
	}
	for i, img := range images {
		box := ofdBox{x0: img.x, y0: img.y, x1: img.x + img.w, y1: img.y + img.h}
		entries = append(entries, ofdPageEntry{
			kind: 2, img: img, box: box, hasBox: img.w > 0 && img.h > 0, order: 100000 + i,
		})
	}
	for _, idx := range ofdSortPageEntries(entries) {
		e := entries[idx]
		switch e.kind {
		case 0:
			line := lines[e.lineIdx]
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			n.Type = LabelText
			n.Text = line.text
			if line.fontPt > 0 || line.fontName != "" || line.bold || line.italic {
				n.Style = &Style{FontName: line.fontName, FontSize: line.fontPt, Bold: line.bold, Italic: line.italic}
			}
			prov := Provenance{Page: pageNo}
			if line.hasBox {
				prov.BBox = ofdProvBox(line.box)
			}
			n.Prov = []Provenance{prov}
			doc.AddChild(doc.Root, id)
		case 1:
			if e.table == nil || e.table.td == nil {
				continue
			}
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			n.Type = LabelTable
			n.Table = e.table.td
			n.Prov = []Provenance{{Page: pageNo, BBox: ofdProvBox(e.table.box)}}
			doc.AddChild(doc.Root, id)
		case 2:
			ofdEmitPicture(doc, ctx, store, z, mediaIdx, e.img, resources, pageNo)
		}
	}
}

// ofdLoadResources parses the PublicRes/DocumentRes resource tables declared
// in Document.xml and returns MultiMedia ID -> package media path (matching
// DocVortex resources.py: combining Res@BaseLoc with MediaFile relative paths).
func ofdLoadResources(z *archive.Package, docTree *ooxml.TreeNode, baseDir string) map[int]string {
	out := map[int]string{}
	common := findODFChild(docTree, "CommonData")
	if common == nil {
		return out
	}
	for _, tag := range []string{"PublicRes", "DocumentRes"} {
		el := findODFChild(common, tag)
		if el == nil {
			continue
		}
		loc := strings.TrimSpace(el.DeepText())
		if loc == "" {
			continue
		}
		resPath := archive.NormalizeName(path.Join(baseDir, strings.TrimPrefix(loc, "/")))
		raw, err := z.Read(resPath)
		if err != nil {
			continue
		}
		tree, _ := ooxml.ParseTree(decodeXMLCharset(raw))
		if tree == nil {
			continue
		}
		assetDir := path.Dir(resPath)
		if assetDir == "." {
			assetDir = ""
		}
		if baseLoc := strings.TrimSpace(tree.Attr("BaseLoc")); baseLoc != "" {
			assetDir = archive.NormalizeName(path.Join(assetDir, baseLoc))
		}
		for _, mm := range tree.Descendants("MultiMedia") {
			id, err := strconv.Atoi(strings.TrimSpace(mm.Attr("ID")))
			if err != nil {
				continue
			}
			mf := findODFChild(mm, "MediaFile")
			if mf == nil {
				continue
			}
			file := strings.TrimSpace(mf.DeepText())
			if file == "" {
				continue
			}
			out[id] = archive.NormalizeName(path.Join(assetDir, file))
		}
	}
	return out
}

// ofdEmitPicture emits a page picture node: media is deduplicated by package
// path, bytes are written to ResourceStore, and the node carries the page number
// and Boundary bounding box (mm -> pt).
// ofdFont is a font table entry: the font name (FontName, falling back to the
// optional FamilyName) and the optional Bold/Italic flags (OFD 11.1).
type ofdFont struct {
	name   string
	bold   bool
	italic bool
}

// ofdLoadFonts parses the PublicRes/DocumentRes font tables (same layout as
// the multimedia resources) and returns Font ID -> font entry.
func ofdLoadFonts(z *archive.Package, docTree *ooxml.TreeNode, baseDir string) map[int]ofdFont {
	out := map[int]ofdFont{}
	common := findODFChild(docTree, "CommonData")
	if common == nil {
		return out
	}
	for _, tag := range []string{"PublicRes", "DocumentRes"} {
		el := findODFChild(common, tag)
		if el == nil {
			continue
		}
		loc := strings.TrimSpace(el.DeepText())
		if loc == "" {
			continue
		}
		resPath := archive.NormalizeName(path.Join(baseDir, strings.TrimPrefix(loc, "/")))
		raw, err := z.Read(resPath)
		if err != nil {
			continue
		}
		tree, _ := ooxml.ParseTree(decodeXMLCharset(raw))
		if tree == nil {
			continue
		}
		for _, f := range tree.Descendants("Font") {
			id, err := strconv.Atoi(strings.TrimSpace(f.Attr("ID")))
			if err != nil {
				continue
			}
			name := strings.TrimSpace(f.Attr("FontName"))
			if name == "" {
				name = strings.TrimSpace(f.Attr("FamilyName"))
			}
			if name == "" {
				continue
			}
			if _, dup := out[id]; !dup {
				out[id] = ofdFont{name: name, bold: ofdBoolAttr(f, "Bold", "false"), italic: ofdBoolAttr(f, "Italic", "false")}
			}
		}
	}
	return out
}

func ofdEmitPicture(doc *Document, ctx context.Context, store ResourceStore, z *archive.Package, mediaIdx map[string]int, it ofdImageItem, resources map[int]string, pageNo int) {
	part, ok := resources[it.resID]
	if !ok || part == "" {
		return
	}
	idx, ok := mediaIdx[part]
	if !ok {
		idx = len(doc.Media)
		m := Media{Ref: part}
		if data, err := z.Read(part); err == nil {
			storeMedia(ctx, store, &m, part, data)
		}
		mediaIdx[part] = idx
		doc.Media = append(doc.Media, m)
	}
	id := doc.NewNode()
	n := doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelPicture
	n.Media = &MediaRef{Index: idx}
	prov := Provenance{Page: pageNo}
	if it.w > 0 || it.h > 0 {
		prov.BBox = &Rect{
			X0: it.x * mmToPt,
			Y0: it.y * mmToPt,
			X1: (it.x + it.w) * mmToPt,
			Y1: (it.y + it.h) * mmToPt,
		}
	}
	n.Prov = []Provenance{prov}
	doc.AddChild(doc.Root, id)
}

// parseOFDFloats parses a space-separated float list from an OFD attribute.
// parseOFDFFloat1 parses a single float attribute value.
func parseOFDFFloat1(s string) (float64, bool) {
	if nums := parseOFDFloats(s); len(nums) >= 1 {
		return nums[0], true
	}
	return 0, false
}

func parseOFDFloats(s string) []float64 {
	fields := strings.Fields(s)
	out := make([]float64, 0, len(fields))
	for _, f := range fields {
		v, err := strconv.ParseFloat(f, 64)
		if err != nil {
			return out
		}
		out = append(out, v)
	}
	return out
}
