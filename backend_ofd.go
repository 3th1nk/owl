package owl

import (
	"context"
	"fmt"
	"math"
	"path"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// ofdTextItem 为页内一个文本对象的版面与文本。
type ofdTextItem struct {
	x, y, w, h float64
	text       string
}

// ofdImageItem 为页内一个 ImageObject 的版面与资源号。
type ofdImageItem struct {
	x, y, w, h float64
	resID      int
}

// parseOFD 解析 OFD（GB/T 33190 版式文档）输入：OFD.xml → DocRoot
// Document.xml → 页面 Content.xml（含模板页 TemplatePage）提取文本对象
// 与 ImageObject 图片，按页面阅读位置（行聚类 + x 排序）投影为文本节点，
// 图片经 ResourceStore 落盘并产出带 Prov 包围盒的 picture 节点。
func parseOFD(ctx context.Context, doc *Document, data []byte, store ResourceStore) error {
	z, err := openZipPackage(data, 20000, 256<<20, 512<<20)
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
			docRoots = append(docRoots, normalizeZipName(p))
		}
	}
	if len(docRoots) == 0 {
		return fmt.Errorf("ofd: OFD.xml has no DocRoot")
	}
	pageNo := 0
	mediaIdx := map[string]int{}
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
		templates := map[string]string{}
		var pageW, pageH float64
		if common := findODFChild(docTree, "CommonData"); common != nil {
			for _, tp := range common.ChildrenOf("TemplatePage") {
				if id := tp.Attr("ID"); id != "" {
					templates[id] = normalizeZipName(tp.Attr("BaseLoc"))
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
					resStr = obj.Attr("ResouceID") // 兼容拼写缺陷的生成器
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
				text := ofdObjectText(obj)
				if text == "" {
					continue
				}
				it := ofdTextItem{text: text}
				if nums := parseOFDFloats(obj.Attr("Boundary")); len(nums) >= 4 {
					it.x, it.y, it.w, it.h = nums[0], nums[1], nums[2], nums[3]
				}
				items = append(items, it)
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
			pagePath := normalizeZipName(path.Join(baseDir, strings.TrimPrefix(baseLoc, "/")))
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
				// 页面可引用模板页（背景/前景），模板文本/图片/路径一并纳入。
				for _, tpl := range pageTree.Descendants("Template") {
					if id := tpl.Attr("TemplateID"); id != "" {
						if loc, ok := templates[id]; ok {
							tplPath := normalizeZipName(path.Join(baseDir, strings.TrimPrefix(loc, "/")))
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
			ofdProjectPage(doc, ctx, store, z, mediaIdx, resources, pageNo, items, images, axisLines)
			if pageW > 0 && pageH > 0 {
				doc.Pages = append(doc.Pages, Page{Width: pageW * mmToPt, Height: pageH * mmToPt})
			} else {
				doc.Pages = append(doc.Pages, Page{})
			}
		}
	}
	return nil
}

// ofdObjectText 提取 TextObject 内全部 TextCode 的文本（多行以换行连接）。
func ofdObjectText(obj *ooxml.TreeNode) string {
	var parts []string
	for _, tc := range obj.Descendants("TextCode") {
		if t := strings.TrimSpace(tc.DeepText()); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n")
}

// ofdProjectPage 把一页的文本行、边框表格与图片统一按 XYCut 阅读序
// 投影为 IR 节点：表格消费其包围盒内的文字行；其余行/图/表参与排序。
func ofdProjectPage(doc *Document, ctx context.Context, store ResourceStore, z *zipPackage, mediaIdx map[string]int, resources map[int]string, pageNo int, items []ofdTextItem, images []ofdImageItem, axisLines []ofdAxisLine) {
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

// ofdLoadResources 解析 Document.xml 声明的 PublicRes/DocumentRes 资源表，
// 返回 MultiMedia ID → 包内媒体路径（对齐 DocVortex resources.py：
// Res@BaseLoc 与 MediaFile 相对路径组合）。
func ofdLoadResources(z *zipPackage, docTree *ooxml.TreeNode, baseDir string) map[int]string {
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
		resPath := normalizeZipName(path.Join(baseDir, strings.TrimPrefix(loc, "/")))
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
			assetDir = normalizeZipName(path.Join(assetDir, baseLoc))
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
			out[id] = normalizeZipName(path.Join(assetDir, file))
		}
	}
	return out
}

// ofdEmitImages 输出页面图片节点：媒体按包内路径去重，字节写入
// ResourceStore，节点携带页号与 Boundary 包围盒（mm→pt）。
func ofdEmitPicture(doc *Document, ctx context.Context, store ResourceStore, z *zipPackage, mediaIdx map[string]int, it ofdImageItem, resources map[int]string, pageNo int) {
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

// parseOFDFloats 解析 OFD 属性中的空格分隔数值列表。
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
