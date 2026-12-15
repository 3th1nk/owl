package owl

// PDF 内嵌图片提取（WithPDFMedia + ResourceStore）：图像 Do 的流按
// 滤镜形态落盘——JPEG（DCTDecode 链）字节透传，其余已解滤镜位图
// （8bpc 灰度/RGB/Indexed 与 1bpp，CCITT 已入滤镜层）解码转 PNG；
// ImageMask、JBIG2/JPX 与病态声明跳过。同对象跨页共享一份 Media。
// 对齐 MinerU 的 img_path 形态（content_list 的 image 块）。

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"math"
	"sort"
	"strconv"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// mediaPlacement 为一页内收集到的图像放置：对象号与用户空间包围盒
// （原点左下）。
type mediaPlacement struct {
	refNum int
	bbox   [4]float64
}

// mediaNode 为待投影的图片节点载荷：Media 在 doc.Media 的下标、页码
// 与顶原点包围盒（供阅读序插入）。
type mediaNode struct {
	mediaIdx int
	pageNum  int
	bbox     Rect
}

// extractPageMedia 提取一页收集到的图像放置：解码/透传后写入 store
// 并登记 doc.Media，返回按顶边 Y0 排序的待投影载荷。shared 记录对象
// 号 → 已有载荷（同对象再次放置如跨页 logo 复用同一 Media 条目）。
func extractPageMedia(doc *Document, pdf *syntax.Document, ctx context.Context, placements []mediaPlacement, store ResourceStore, shared map[int]mediaNode, pageNum int, pageH float64) []mediaNode {
	if store == nil || len(placements) == 0 {
		return nil
	}
	var out []mediaNode
	for _, mp := range placements {
		if mn, ok := shared[mp.refNum]; ok {
			cp := mn
			cp.pageNum, cp.bbox = pageNum, flipBBox(mp.bbox, pageH)
			out = append(out, cp)
			continue
		}
		stm, ok := pdf.Resolve(syntax.Ref{Num: mp.refNum}).(*syntax.Stream)
		if !ok || stm.Subtype() != "Image" || stm.Dict.Get("ImageMask") != nil {
			continue
		}
		iw, ih := int(toFloat(stm.Dict.Get("Width"))), int(toFloat(stm.Dict.Get("Height")))
		if iw <= 0 || ih <= 0 || iw*ih > 1<<28 {
			continue // 上限约 268M 像素，防病态声明
		}
		data, ext := mediaBytes(pdf, stm, iw, ih)
		if len(data) == 0 {
			continue
		}
		m := Media{}
		storeMedia(ctx, store, &m, "img-"+strconv.Itoa(mp.refNum)+"."+ext, data)
		if m.Ref == "" {
			continue // 写入失败：无落盘引用的图片节点无下游价值
		}
		mn := mediaNode{
			mediaIdx: len(doc.Media),
			pageNum:  pageNum,
			bbox:     flipBBox(mp.bbox, pageH),
		}
		doc.Media = append(doc.Media, m)
		shared[mp.refNum] = mn
		out = append(out, mn)
	}
	sortMediaNodes(out)
	return out
}

// mediaBytes 取图像流的落盘字节：JPEG 链透传原始字节（滤镜链在 DCT
// 处提前返回，前置 ASCIIHex/ASCII85/Flate 已解），其余按已解滤镜产出
// 的像素解码为 RGB 后编码 PNG。失败返回 nil。
func mediaBytes(pdf *syntax.Document, stm *syntax.Stream, iw, ih int) ([]byte, string) {
	data := pdf.ReadStreamData(stm)
	if len(data) == 0 {
		return nil, ""
	}
	if filterHasDCT(stm.Dict) {
		return data, "jpg"
	}
	rgb, ok := decodePageImage(pdf, stm, iw, ih)
	if !ok {
		return nil, ""
	}
	rgba := image.NewRGBA(image.Rect(0, 0, iw, ih))
	for i, j := 0, 0; i < len(rgb); i, j = i+3, j+4 {
		rgba.Pix[j], rgba.Pix[j+1], rgba.Pix[j+2], rgba.Pix[j+3] = rgb[i], rgb[i+1], rgb[i+2], 0xff
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, rgba); err != nil {
		return nil, ""
	}
	return buf.Bytes(), "png"
}

// flipBBox 把用户空间包围盒（原点左下）翻转为 IR 的顶原点坐标。
func flipBBox(b [4]float64, pageH float64) Rect {
	return Rect{X0: b[0], Y0: pageH - b[3], X1: b[2], Y1: pageH - b[1]}
}

// sortMediaNodes 按顶边 Y0 排序（阅读序插入按顶边推进）。
func sortMediaNodes(nodes []mediaNode) {
	mn := mediaNodeSlice(nodes)
	sort.Sort(mn)
}

type mediaNodeSlice []mediaNode

func (s mediaNodeSlice) Len() int           { return len(s) }
func (s mediaNodeSlice) Less(i, j int) bool { return s[i].bbox.Y0 < s[j].bbox.Y0 }
func (s mediaNodeSlice) Swap(i, j int)      { s[i], s[j] = s[j], s[i] }

// picture 投影图片节点（Media 已提取落盘；说明文本已由
// associateCaptions 记入 pdf.caption）。
func (p *pdfProjector) picture(mn mediaNode) {
	id := p.doc.NewNode()
	n := p.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelPicture
	n.Media = &MediaRef{Index: mn.mediaIdx}
	n.Prov = []Provenance{{Page: mn.pageNum, BBox: &mn.bbox}}
	p.doc.AddChild(p.doc.Root, id)
}

// associateCaptions 图表说明关联（投影后全树一遍）：
//   - 图片（WithPDFMedia 产出，无图片节点时自然为空）：紧贴下缘的首个
//     正文行 → pdf.caption（content_list image_caption 读取）；
//   - 表格（线框/结构树/版面表格，常开——纯元数据不动正文流，对拍
//     零影响）：紧贴上缘的首个正文行 → pdf.table_caption（MinerU 的
//     table_caption 口径，表题在表上方）。
//
// 正文流保持原样；同一正文行只归属一个图表（图片先认领）。
func associateCaptions(doc *Document) {
	const (
		maxImageGap = 16.0 // pt，图片下缘与说明行顶边的最大间距
		maxTableGap = 10.0 // pt，表格上缘与表题行底边的最大间距
		edgeOverlap = 2.0  // pt，容贴边重叠
	)
	var pics, tables []*Node
	texts := map[*Node]bool{}
	Walk(doc, func(n *Node) bool {
		switch n.Layer {
		case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
			return false
		}
		if len(n.Prov) == 0 || n.Prov[0].BBox == nil {
			return true
		}
		switch n.Type {
		case LabelPicture:
			pics = append(pics, n)
		case LabelTable:
			tables = append(tables, n)
		case LabelText, LabelUnknown:
			if n.Layer == LayerBody && n.Text != "" {
				texts[n] = true
			}
		}
		return true
	})
	// nearestClaim 在候选说明行中找与图表 bbox 贴合最近的一行并认领。
	nearestClaim := func(blocks []*Node, attr string, maxGap float64, above bool) {
		for _, blk := range blocks {
			bb := blk.Prov[0].BBox
			best, bestGap := (*Node)(nil), math.Inf(1)
			for n := range texts {
				tb := n.Prov[0].BBox
				// 水平重叠须过半（说明行横跨图表主体，非边栏文字）。
				ov := math.Min(bb.X1, tb.X1) - math.Max(bb.X0, tb.X0)
				if ov < 0.5*(tb.X1-tb.X0) {
					continue
				}
				var gap float64
				if above { // 表题：表格上缘 − 行底边
					gap = bb.Y0 - tb.Y1
				} else { // 图注：行顶边 − 图片下缘
					gap = tb.Y0 - bb.Y1
				}
				if gap < -edgeOverlap || gap > maxGap {
					continue
				}
				if gap < bestGap {
					best, bestGap = n, gap
				}
			}
			if best != nil {
				if blk.Attrs == nil {
					blk.Attrs = Attrs{}
				}
				blk.Attrs[attr] = best.Text
				delete(texts, best) // 一行说明只归属一个图表
			}
		}
	}
	nearestClaim(pics, "pdf.caption", maxImageGap, false)
	nearestClaim(tables, "pdf.table_caption", maxTableGap, true)
}
