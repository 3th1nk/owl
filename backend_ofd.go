package owl

import (
	"context"
	"fmt"
	"math"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// ofdTextItem 为页内一个文本对象的版面与文本。
type ofdTextItem struct {
	x, y, w, h float64
	text       string
}

// parseOFD 解析 OFD（GB/T 33190 版式文档）输入：OFD.xml → DocRoot
// Document.xml → 页面 Content.xml（含模板页 TemplatePage）提取文本对象，
// 按页面阅读位置（行聚类 + x 排序）投影为文本节点。
func parseOFD(ctx context.Context, doc *Document, data []byte) error {
	z, err := openZipPackage(data, 20000, 256<<20, 512<<20)
	if err != nil {
		return err
	}
	ofdData, err := z.Read("OFD.xml")
	if err != nil {
		return fmt.Errorf("ofd: 缺 OFD.xml: %w", err)
	}
	ofdTree, err := ooxml.ParseTree(decodeXMLCharset(ofdData))
	if err != nil && ofdTree == nil {
		return fmt.Errorf("ofd: OFD.xml 解析失败: %w", err)
	}
	var docRoots []string
	for _, n := range ofdTree.Descendants("DocRoot") {
		if p := strings.TrimSpace(n.DeepText()); p != "" {
			docRoots = append(docRoots, normalizeZipName(p))
		}
	}
	if len(docRoots) == 0 {
		return fmt.Errorf("ofd: OFD.xml 无 DocRoot")
	}
	pageNo := 0
	for _, docRoot := range docRoots {
		docData, err := z.Read(docRoot)
		if err != nil {
			return fmt.Errorf("ofd: 读取 Document.xml 失败: %w", err)
		}
		docTree, err := ooxml.ParseTree(decodeXMLCharset(docData))
		if err != nil && docTree == nil {
			return fmt.Errorf("ofd: Document.xml 解析失败: %w", err)
		}
		baseDir := path.Dir(docRoot)
		if baseDir == "." {
			baseDir = ""
		}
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
			if pageTree != nil {
				// 页面可引用模板页（背景/前景），模板文本一并纳入。
				for _, tpl := range pageTree.Descendants("Template") {
					if id := tpl.Attr("TemplateID"); id != "" {
						if loc, ok := templates[id]; ok {
							tplPath := normalizeZipName(path.Join(baseDir, strings.TrimPrefix(loc, "/")))
							items = append(items, loadItems(tplPath)...)
						}
					}
				}
			}
			items = append(items, loadItems(pagePath)...)
			ofdEmitPage(doc, items, pageNo)
			if pageW > 0 && pageH > 0 {
				const mmToPt = 72.0 / 25.4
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

// ofdEmitPage 按版面位置排序文本对象并产出文本节点：先按垂直中心聚类
// 成行，行内按 x 排序；行间按 y 排序。
func ofdEmitPage(doc *Document, items []ofdTextItem, pageNo int) {
	if len(items) == 0 {
		return
	}
	sort.SliceStable(items, func(i, j int) bool {
		ci := items[i].y + items[i].h/2
		cj := items[j].y + items[j].h/2
		if math.Abs(ci-cj) > 1e-9 {
			return ci < cj
		}
		return items[i].x < items[j].x
	})
	type line struct {
		centerY float64
		items   []ofdTextItem
	}
	var lines []line
	for _, it := range items {
		cy := it.y + it.h/2
		placed := false
		if len(lines) > 0 {
			last := &lines[len(lines)-1]
			tol := 0.6 * math.Max(it.h, 1)
			if tol < 0.8 {
				tol = 0.8
			}
			if math.Abs(cy-last.centerY) <= tol {
				last.items = append(last.items, it)
				placed = true
			}
		}
		if !placed {
			lines = append(lines, line{centerY: cy, items: []ofdTextItem{it}})
		}
	}
	const mmToPt = 72.0 / 25.4
	for _, ln := range lines {
		sort.SliceStable(ln.items, func(i, j int) bool { return ln.items[i].x < ln.items[j].x })
		var parts []string
		for _, it := range ln.items {
			if t := strings.TrimSpace(it.text); t != "" {
				parts = append(parts, t)
			}
		}
		text := strings.Join(parts, " ")
		if text == "" {
			continue
		}
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelText
		n.Text = text
		prov := Provenance{Page: pageNo}
		if len(ln.items) > 0 {
			it := ln.items[0]
			if it.w > 0 || it.h > 0 {
				prov.BBox = &Rect{
					X0: it.x * mmToPt,
					Y0: it.y * mmToPt,
					X1: (it.x + it.w) * mmToPt,
					Y1: (it.y + it.h) * mmToPt,
				}
			}
		}
		n.Prov = []Provenance{prov}
		doc.AddChild(doc.Root, id)
	}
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
