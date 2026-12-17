package owl

// EPUB 3 导出（写方向首件，打通 writer 基建）：IR → ZIP 容器。
// 结构为最小合法集——mimetype（首条目 STORED 不压缩）、META-INF/
// container.xml、OEBPS/content.opf（元数据/清单/spine）、OEBPS/
// nav.xhtml（一级标题锚点目录）、OEBPS/content.xhtml（单内容文件）、
// OEBPS/styles.css、OEBPS/images/*。输出字节确定（uuid 与
// dcterms:modified 由内容派生/固定），同文档重复导出逐字节一致。
// 投影口径与 Markdown/HTML 一致：页面家具、背景、隐藏文本与备注层
// 不输出；公式 latex 经转义写入（XHTML 严格性要求，& 对齐符不得
// 裸写）。

import (
	"archive/zip"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// epubEpoch 为固定时间戳：导出字节确定性（同文档重复导出逐字节一致，
// 攒批逐字节 diff 纪律友好）；EPUB 语义上的修改时间由 dcterms:modified
// 承担（同为固定值）。
var epubEpoch = time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

// epubZeroTime 为 ZIP 条目用的零时间戳：archive/zip 仅在条目 Modified 非零
// 时写扩展时间戳 extra field（0x5455），而 OCF 规范禁止 mimetype 条目带
// extra field（epubcheck PKG-005）。mimetype 条目用零时间戳——既无 extra
// field，又保持导出字节确定性。
var epubZeroTime = time.Time{}

// epubUUID 由文档节点数、文件名与内容摘要派生的确定性 UUID（v4 格式位）。
func epubUUID(doc *Document) string {
	h := sha256.New()
	fmt.Fprintf(h, "%d|%s|%s", len(doc.Nodes), doc.Source.Name, doc.Source.SHA256)
	s := fmt.Sprintf("%x", h.Sum(nil))
	return s[:8] + "-" + s[8:12] + "-4" + s[13:16] + "-8" + s[17:20] + "-" + s[20:32]
}

// epubExt 由 MIME 推断媒体扩展名（未知返回 bin）。
func epubExt(mime string) string {
	switch mime {
	case "image/jpeg":
		return "jpg"
	case "image/png":
		return "png"
	case "image/gif":
		return "gif"
	case "image/bmp":
		return "bmp"
	case "image/webp":
		return "webp"
	}
	return "bin"
}

// epubMedia 为内嵌媒体条目：idx 为 doc.Media 下标（文件名与去重键），
// href 为 OEBPS 内相对路径，seq 为清单序号（1 起）。
type epubMedia struct {
	idx  int
	href string
	seq  int
	data []byte
	mime string
}

// EPUB 把文档投影为 EPUB 3 容器写入 w。媒体文件按 Media.Ref 经
// WithMediaSource 注入的读取源取字节（缺省从磁盘路径读），读取失败
// 的图片降级为替代文本段落。封面/章节拆分与样式定制为后续批次。
func EPUB(doc *Document, w io.Writer, opts ...Option) error {
	if doc == nil {
		return ErrEmptySource
	}
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	readMedia := func(ref string) ([]byte, error) {
		if o.mediaSource != nil {
			return o.mediaSource(ref)
		}
		return os.ReadFile(ref)
	}

	// 收集正文使用的媒体（按首次引用序唯一化），逐个读取一次。
	var used []int
	seen := map[int]bool{}
	Walk(doc, func(n *Node) bool {
		switch n.Layer {
		case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
			return false
		}
		if n.Type == LabelPicture && n.Media != nil {
			mi := n.Media.Index
			if mi >= 0 && mi < len(doc.Media) && !seen[mi] {
				seen[mi] = true
				used = append(used, mi)
			}
		}
		return true
	})
	mediaBy := map[int]int{} // doc.Media 下标 → 清单序号（1 起，0 = 未内嵌）
	degraded := map[int]bool{}
	var media []epubMedia
	for _, mi := range used {
		m := doc.Media[mi]
		data, err := readMedia(m.Ref)
		if err != nil || len(data) == 0 {
			degraded[mi] = true // 读取失败：图片降级为节点上的替代文本
			continue
		}
		mime := m.MIMEType
		if mime == "" {
			mime = mimeByExt(m.Ref)
		}
		media = append(media, epubMedia{
			idx:  mi,
			href: "images/img-" + strconv.Itoa(mi) + "." + epubExt(mime),
			seq:  len(media) + 1,
			data: data,
			mime: mime,
		})
		mediaBy[mi] = len(media)
	}

	// 内容 XHTML：单文件；一级标题加锚点供 nav 引用。
	var body strings.Builder
	anchor := 0
	epubBody(doc, doc.Root, &body, mediaBy, degraded, &anchor)
	title := firstTitle(doc)
	content := epubWrapXHTML(title, `<link rel="stylesheet" type="text/css" href="styles.css"/>`, body.String())
	nav := epubWrapXHTML("导航", "", fmt.Sprintf(`<nav epub:type="toc" id="toc"><h2>目录</h2><ol>%s</ol></nav>`, epubNavItems(doc)))
	opf := epubOPF(doc, title, media)
	container := `<?xml version="1.0" encoding="utf-8"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles>
    <rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/>
  </rootfiles>
</container>
`
	css := `body { font-family: serif; margin: 1em; }
h1, h2, h3, h4, h5, h6 { font-family: sans-serif; }
table { border-collapse: collapse; margin: 1em 0; }
td, th { border: 1px solid #999; padding: 2pt 6pt; }
figure { margin: 1em 0; text-align: center; }
p.formula { text-align: center; }
`

	zw := zip.NewWriter(w)
	// mimetype 必须为首个条目、不压缩、且不带 extra field（EPUB/OCF 规范；
	// epubcheck PKG-005）——用零时间戳让 archive/zip 不写扩展时间戳字段。
	mh := &zip.FileHeader{Name: "mimetype", Method: zip.Store, Modified: epubZeroTime}
	mf, err := zw.CreateHeader(mh)
	if err != nil {
		return err
	}
	if _, err := mf.Write([]byte("application/epub+zip")); err != nil {
		return err
	}
	files := []struct{ name, data string }{
		{"META-INF/container.xml", container},
		{"OEBPS/content.opf", opf},
		{"OEBPS/nav.xhtml", nav},
		{"OEBPS/content.xhtml", content},
		{"OEBPS/styles.css", css},
	}
	for _, f := range files {
		fh := &zip.FileHeader{Name: f.name, Method: zip.Deflate, Modified: epubEpoch}
		fw, err := zw.CreateHeader(fh)
		if err != nil {
			return err
		}
		if _, err := io.WriteString(fw, f.data); err != nil {
			return err
		}
	}
	for _, em := range media {
		fh := &zip.FileHeader{Name: "OEBPS/" + em.href, Method: zip.Deflate, Modified: epubEpoch}
		fw, err := zw.CreateHeader(fh)
		if err != nil {
			return err
		}
		if _, err := fw.Write(em.data); err != nil {
			return err
		}
	}
	return zw.Close()
}

// epubNavItems 收集一级标题锚点目录；无一级标题退化为单条全文链接。
func epubNavItems(doc *Document) string {
	var items strings.Builder
	id := 0
	Walk(doc, func(n *Node) bool {
		switch n.Layer {
		case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
			return false
		}
		if n.Type == LabelTitle && n.Level <= 1 && n.Text != "" {
			id++
			items.WriteString(fmt.Sprintf(`<li><a href="content.xhtml#h-%d">%s</a></li>`, id, escapeHTML(n.Text)))
		}
		return true
	})
	if id == 0 {
		return `<li><a href="content.xhtml">全文</a></li>`
	}
	return items.String()
}

// epubWrapXHTML 包一层 XHTML 壳（EPUB 3 content/nav 共用形态）。
func epubWrapXHTML(title, headExtra, body string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n")
	b.WriteString("<!DOCTYPE html>\n")
	b.WriteString(`<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops">` + "\n<head>\n")
	b.WriteString("<title>" + escapeHTML(title) + "</title>\n")
	if headExtra != "" {
		b.WriteString(headExtra + "\n")
	}
	b.WriteString("</head>\n<body>\n" + body + "\n</body>\n</html>\n")
	return b.String()
}

// epubBody 递归输出 XHTML 内容体。与 HTML 投影的差异：公式转义
// （XHTML 严格性）、图片 src 重写到 OEBPS 内路径、读取失败的图片
// 降级为替代文本、一级标题加锚点 id。
func epubBody(doc *Document, id NodeID, b *strings.Builder, mediaBy map[int]int, degraded map[int]bool, anchor *int) {
	n := doc.Node(id)
	if n == nil {
		return
	}
	switch n.Layer {
	case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
		return
	}

	switch n.Type {
	case LabelTitle, LabelSectionHeader:
		lvl := n.Level
		if lvl < 1 {
			lvl = 1
		}
		if lvl > 6 {
			lvl = 6
		}
		t := strconv.Itoa(lvl)
		open := "<h" + t + ">"
		if n.Type == LabelTitle && n.Level <= 1 {
			*anchor++
			open = fmt.Sprintf(`<h%d id="h-%d">`, lvl, *anchor)
		}
		b.WriteString(open + escapeHTML(n.Text) + "</h" + t + ">\n")
	case LabelText, LabelUnknown:
		if n.Text != "" {
			b.WriteString("<p>" + escapeHTML(n.Text) + "</p>\n")
		}
	case LabelListItem:
		if parent := doc.Node(n.Parent); parent == nil || parent.Group == nil || parent.Group.Kind != GroupList {
			if n.Text != "" {
				b.WriteString("<p>" + escapeHTML(n.Text) + "</p>\n")
			}
		}
	case LabelCode:
		lang, _ := n.Attrs["md.lang"].(string)
		cls := ""
		if lang != "" {
			cls = ` class="language-` + escapeHTML(lang) + `"`
		}
		b.WriteString("<pre><code" + cls + ">" + escapeHTML(strings.TrimRight(n.Text, "\n")) + "</code></pre>\n")
	case LabelTable:
		b.WriteString(tableHTML(n.Table))
	case LabelPicture:
		if n.Media == nil {
			return
		}
		mi := n.Media.Index
		if degraded[mi] || mi < 0 || mi >= len(doc.Media) {
			// 媒体读取失败：降级为节点上的替代文本段落。
			if n.Media.Desc != "" {
				b.WriteString("<p>" + escapeHTML(n.Media.Desc) + "</p>\n")
			}
			return
		}
		seq := mediaBy[mi]
		if seq == 0 {
			return // 未内嵌（异常引用）
		}
		href := "images/img-" + strconv.Itoa(mi) + "." + epubExt(doc.Media[mi].MIMEType)
		alt := ""
		if n.Media.Desc != "" {
			alt = ` alt="` + escapeHTML(n.Media.Desc) + `"`
		}
		b.WriteString(`<p><img src="` + href + `"` + alt + `/></p>` + "\n")
	case LabelFormula:
		// 公式：MathML 显示（EPUB 3 允许；片段自带 xmlns 声明），解析
		// 失败降级为转义 latex 文本。
		if mml := LatexToMathML(n.Text); mml != "" {
			b.WriteString(`<p class="formula">` + mml + `</p>` + "\n")
		} else if n.Text != "" {
			b.WriteString(`<p class="formula">$$` + escapeHTML(n.Text) + `$$</p>` + "\n")
		}
	case LabelGroup:
		if n.Group != nil && n.Group.Kind == GroupList {
			tag := "ul"
			if ordered, _ := n.Attrs["md.ordered"].(bool); ordered {
				tag = "ol"
			}
			b.WriteString("<" + tag + ">\n")
			for _, c := range n.Children {
				cn := doc.Node(c)
				if cn == nil || (cn.Text == "" && len(cn.Children) == 0) {
					continue
				}
				text := cn.Text
				if marker, _ := cn.Attrs["docx.marker"].(string); marker != "" {
					text = marker + " " + text
				}
				b.WriteString("<li>" + escapeHTML(text))
				for _, gc := range cn.Children {
					epubBody(doc, gc, b, mediaBy, degraded, anchor)
				}
				b.WriteString("</li>\n")
			}
			b.WriteString("</" + tag + ">\n")
			return // 列表项已消费
		}
	}

	for _, c := range n.Children {
		epubBody(doc, c, b, mediaBy, degraded, anchor)
	}
}

// epubOPF 构造 package 文档（元数据/清单/spine）。
func epubOPF(doc *Document, title string, media []epubMedia) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n")
	b.WriteString(`<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="bookid">` + "\n")
	b.WriteString(`  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">` + "\n")
	fmt.Fprintf(&b, "    <dc:identifier id=\"bookid\">urn:uuid:%s</dc:identifier>\n", epubUUID(doc))
	fmt.Fprintf(&b, "    <dc:title>%s</dc:title>\n", escapeHTML(title))
	b.WriteString("    <dc:language>und</dc:language>\n")
	b.WriteString("    <meta property=\"dcterms:modified\">2026-12-15T00:00:00Z</meta>\n")
	b.WriteString("  </metadata>\n  <manifest>\n")
	b.WriteString(`    <item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>` + "\n")
	b.WriteString(`    <item id="content" href="content.xhtml" media-type="application/xhtml+xml"/>` + "\n")
	b.WriteString(`    <item id="css" href="styles.css" media-type="text/css"/>` + "\n")
	for _, em := range media {
		fmt.Fprintf(&b, "    <item id=\"img-%d\" href=\"%s\" media-type=\"%s\"/>\n", em.seq, em.href, em.mime)
	}
	b.WriteString("  </manifest>\n  <spine>\n")
	b.WriteString(`    <itemref idref="nav"/>` + "\n")
	b.WriteString(`    <itemref idref="content"/>` + "\n")
	b.WriteString("  </spine>\n</package>\n")
	return b.String()
}
