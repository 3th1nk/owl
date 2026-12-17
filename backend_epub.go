package owl

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"path"
	"strings"
)

// parseEPUB 解析 EPUB 输入：container.xml → OPF manifest/spine → 按
// 阅读顺序逐章走 HTML 后端（不重复产出各章 <title>）。书籍元数据标题
// 作为一级标题置顶，并写入根节点属性 epub.title；章节内图片按包内
// 相对路径读取，经 HTML 媒体链路写入 ResourceStore。
func parseEPUB(ctx context.Context, doc *Document, data []byte, opts parseOptions) error {
	z, err := openZipPackage(data, 20000, 256<<20, 512<<20)
	if err != nil {
		return err
	}
	containerPath := "META-INF/container.xml"
	container, err := z.Read(containerPath)
	if err != nil {
		return fmt.Errorf("epub: 缺 %s: %w", containerPath, err)
	}
	opfPath, err := epubRootfile(decodeXMLCharset(container))
	if err != nil {
		return err
	}
	opfData, err := z.Read(opfPath)
	if err != nil {
		return fmt.Errorf("epub: 读取 OPF 失败: %w", err)
	}
	pkg, err := parseOPF(decodeXMLCharset(opfData))
	if err != nil {
		return err
	}
	if pkg.Title != "" {
		root := doc.Node(doc.Root)
		if root.Attrs == nil {
			root.Attrs = Attrs{}
		}
		root.Attrs["epub.title"] = pkg.Title
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelTitle
		n.Level = 1
		n.Text = pkg.Title
		doc.AddChild(doc.Root, id)
	}
	opfDir := path.Dir(opfPath)
	if opfDir == "." {
		opfDir = ""
	}
	// manifest 包内路径 → MIME（供归档图片回填）。
	itemTypes := map[string]string{}
	for _, it := range pkg.Items {
		if it.Href == "" || it.MediaType == "" {
			continue
		}
		h := it.Href
		if i := strings.IndexAny(h, "#?"); i >= 0 {
			h = h[:i]
		}
		if u, err := url.PathUnescape(h); err == nil {
			h = u
		}
		itemTypes[normalizeZipName(path.Join(opfDir, strings.TrimPrefix(h, "/")))] = it.MediaType
	}
	for _, ref := range pkg.Spine {
		if strings.EqualFold(ref.Linear, "no") {
			continue
		}
		item, ok := pkg.Items[ref.IDRef]
		if !ok || item.Href == "" {
			continue
		}
		mt := strings.ToLower(item.MediaType)
		if mt != "" && mt != "application/xhtml+xml" && mt != "text/html" && mt != "application/xml" {
			continue
		}
		href := item.Href
		if i := strings.IndexAny(href, "#?"); i >= 0 {
			href = href[:i]
		}
		if u, err := url.PathUnescape(href); err == nil {
			href = u
		}
		full := path.Clean(path.Join(opfDir, strings.TrimPrefix(href, "/")))
		chapter, err := z.Read(full)
		if err != nil {
			continue // 单章缺失不拖垮整书
		}
		chapterDir := path.Dir(full)
		media := &htmlMedia{ctx: ctx, store: opts.store, resolve: func(src string) (string, []byte, string, bool) {
			href := strings.TrimSpace(src)
			if href == "" {
				return "", nil, "", false
			}
			if i := strings.IndexAny(href, "#?"); i >= 0 {
				href = href[:i]
			}
			if u, err := url.PathUnescape(href); err == nil {
				href = u
			}
			var ref string
			if strings.HasPrefix(href, "/") {
				ref = normalizeZipName(strings.TrimPrefix(href, "/"))
			} else {
				ref = normalizeZipName(path.Join(chapterDir, href))
			}
			img, err := z.Read(ref)
			if err != nil {
				return "", nil, "", false
			}
			return ref, img, itemTypes[ref], true
		}}
		if err := parseHTMLWith(doc, decodeXMLCharset(chapter), doc.Root, false, media); err != nil {
			return err
		}
	}
	return nil
}

// epubRootfile 从 container.xml 取首个 rootfile 的 full-path。
func epubRootfile(data []byte) (string, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("epub: container.xml 解析失败: %w", err)
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "rootfile" {
			if p := xmlAttr(se, "full-path"); p != "" {
				return normalizeZipName(p), nil
			}
		}
	}
	return "", fmt.Errorf("epub: container.xml 无 rootfile")
}

type opfItem struct {
	Href      string
	MediaType string
}

type opfSpineRef struct {
	IDRef  string
	Linear string
}

type opfPackage struct {
	Title   string
	Items   map[string]opfItem
	Spine   []opfSpineRef
	Version string
}

// parseOPF 读取 OPF 的元数据标题、manifest 与 spine。
func parseOPF(data []byte) (*opfPackage, error) {
	p := &opfPackage{Items: map[string]opfItem{}}
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	var stack []string
	var titleBuf strings.Builder
	inTitle := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("epub: OPF 解析失败: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := t.Name.Local
			stack = append(stack, local)
			switch local {
			case "package":
				p.Version = xmlAttr(t, "version")
			case "title":
				if nodeAt(stack, "metadata") {
					inTitle = true
					titleBuf.Reset()
				}
			case "item":
				if nodeAt(stack, "manifest") {
					id := xmlAttr(t, "id")
					if id != "" {
						p.Items[id] = opfItem{Href: xmlAttr(t, "href"), MediaType: xmlAttr(t, "media-type")}
					}
				}
			case "itemref":
				if nodeAt(stack, "spine") {
					p.Spine = append(p.Spine, opfSpineRef{IDRef: xmlAttr(t, "idref"), Linear: xmlAttr(t, "linear")})
				}
			}
		case xml.EndElement:
			if t.Name.Local == "title" && inTitle {
				inTitle = false
				if p.Title == "" {
					p.Title = strings.TrimSpace(titleBuf.String())
				}
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if inTitle {
				titleBuf.Write(t)
			}
		}
	}
	return p, nil
}

// nodeAt 报告栈中是否存在指定元素名。
func nodeAt(stack []string, name string) bool {
	for _, s := range stack {
		if s == name {
			return true
		}
	}
	return false
}

// xmlAttr 取 XML 起始元素的属性值（按 Local 名匹配）。
func xmlAttr(se xml.StartElement, name string) string {
	for _, a := range se.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}
