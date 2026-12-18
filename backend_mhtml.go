package owl

import (
	"context"
	"fmt"
	stdhtml "html"
	"net/url"
	"path"
	"regexp"
	"strings"
)

// parseMHTML 把 MHTML（multipart/related 打包的 HTML）解析为 IR：
// 按 multipart/related 的 start/首部件与 multipart/alternative 末选
// 规则选主 HTML 部件走 HTML 后端（含 Readability 正文抽取）；无 HTML 时
// 回退首个 text/plain 部件。归档内图片按 Content-Location / Content-ID
// 解析（含 base href 与 srcset 回退），经 HTML 媒体链路写入 ResourceStore。
func parseMHTML(ctx context.Context, doc *Document, data []byte, opts parseOptions) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	ent, err := parseMIME(data)
	if err != nil {
		return err
	}
	var htmlParts, textParts []*mimeEntity
	walkMIMELeaves(ent, func(e *mimeEntity) {
		if e.Disposition == "attachment" {
			return
		}
		switch e.MediaType {
		case "text/html", "application/xhtml+xml":
			htmlParts = append(htmlParts, e)
		case "text/plain":
			textParts = append(textParts, e)
		}
	})
	pick := selectMHTMLRoot(ent)
	if pick != nil && pick.MediaType != "text/html" && pick.MediaType != "application/xhtml+xml" {
		pick = nil
	}
	if pick == nil && len(htmlParts) > 0 {
		pick = htmlParts[0]
		// 顶层 Content-Location 指向主文档时优先匹配该部件，否则取首 HTML。
		if loc := strings.TrimSpace(ent.Header.Get("Content-Location")); loc != "" {
			for _, e := range htmlParts {
				if strings.EqualFold(strings.TrimSpace(e.Header.Get("Content-Location")), loc) {
					pick = e
					break
				}
			}
		}
	}
	if pick != nil {
		htmlBytes := pick.text()
		media := mhtmlMedia(ctx, opts.store, ent, pick, htmlBytes)
		if err := parseHTMLWith(ctx, doc, htmlBytes, doc.Root, true, media); err != nil {
			return err
		}
		setRootAttrIfAbsent(doc, "mhtml.mode", "html")
		return nil
	}
	if len(textParts) > 0 {
		if err := parseText(ctx, doc, textParts[0].text()); err != nil {
			return err
		}
		setRootAttrIfAbsent(doc, "mhtml.mode", "text")
		return nil
	}
	return fmt.Errorf("mhtml: no HTML or plain-text body part found")
}

// selectMHTMLRoot 按 DocVortex MhtmlArchive._select_root 规则选根文档：
// multipart/related 用 start 参数按 Content-ID 定位根部件（缺省首部件），
// multipart/alternative 取最后一个可用的 HTML/related/alternative 子件。
func selectMHTMLRoot(e *mimeEntity) *mimeEntity {
	if e == nil {
		return nil
	}
	if e.MediaType == "text/html" || e.MediaType == "application/xhtml+xml" {
		return e
	}
	if e.MediaType == "multipart/related" && len(e.Parts) > 0 {
		target := e.Parts[0]
		if start := strings.Trim(strings.TrimSpace(e.Params["start"]), "<>"); start != "" {
			for _, c := range e.Parts {
				cid := strings.Trim(strings.TrimSpace(c.Header.Get("Content-Id")), "<>")
				if cid != "" && strings.EqualFold(cid, start) {
					target = c
					break
				}
			}
		}
		return selectMHTMLRoot(target)
	}
	if e.MediaType == "multipart/alternative" {
		for i := len(e.Parts) - 1; i >= 0; i-- {
			c := e.Parts[i]
			switch c.MediaType {
			case "text/html", "application/xhtml+xml", "multipart/related", "multipart/alternative":
				if r := selectMHTMLRoot(c); r != nil {
					return r
				}
			}
		}
	}
	return nil
}

// htmlBaseHref 从 HTML 头部的首个 <base href> 取基址（用于相对 URL 解析）。
var htmlBaseHrefRe = regexp.MustCompile(`(?is)<base\b[^>]*\bhref\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)

func htmlBaseHref(data []byte) string {
	m := htmlBaseHrefRe.FindSubmatch(data)
	if m == nil {
		return ""
	}
	for _, g := range m[1:] {
		if len(g) > 0 {
			return stdhtml.UnescapeString(strings.TrimSpace(string(g)))
		}
	}
	return ""
}

// mhtmlMedia 构造 MHTML 归档图片的解析上下文：按 cid:/Content-Location
// （含 base href、相对 URL 解析与文件名兜底）定位部件并返回字节。
func mhtmlMedia(ctx context.Context, store ResourceStore, ent, pick *mimeEntity, htmlBytes []byte) *htmlMedia {
	byLoc := map[string]*mimeEntity{}
	byCID := map[string]*mimeEntity{}
	byName := map[string]*mimeEntity{}
	// 文档基址：主部件 Content-Location → Snapshot-Content-Location →
	// 顶层 Content-Location/Content-Base，再叠加 HTML <base href>。
	base := strings.TrimSpace(pick.Header.Get("Content-Location"))
	if base == "" {
		base = strings.TrimSpace(ent.Header.Get("Snapshot-Content-Location"))
	}
	if base == "" {
		base = strings.TrimSpace(ent.Header.Get("Content-Location"))
	}
	if base == "" {
		base = strings.TrimSpace(ent.Header.Get("Content-Base"))
	}
	baseURL, _ := url.Parse(base)
	if bh := htmlBaseHref(htmlBytes); bh != "" {
		if baseURL != nil {
			if resolved, err := baseURL.Parse(bh); err == nil {
				baseURL = resolved
			}
		} else if u, err := url.Parse(bh); err == nil {
			baseURL = u
		}
	}
	baseStr := ""
	if baseURL != nil {
		baseStr = baseURL.String()
	}
	addLoc := func(key string, e *mimeEntity) {
		if key == "" {
			return
		}
		if _, dup := byLoc[key]; !dup {
			byLoc[key] = e
		}
	}
	walkMIMELeaves(ent, func(e *mimeEntity) {
		loc := strings.TrimSpace(e.Header.Get("Content-Location"))
		if loc != "" {
			key := stripURLFragment(loc)
			addLoc(loc, e)
			addLoc(key, e)
			if baseStr != "" {
				if bu, err := url.Parse(baseStr); err == nil {
					if u, err := bu.Parse(loc); err == nil {
						addLoc(u.String(), e)
						addLoc(stripURLFragment(u.String()), e)
					}
				}
			}
			if b := path.Base(key); b != "" && b != "." && b != "/" {
				lk := strings.ToLower(b)
				if _, dup := byName[lk]; !dup {
					byName[lk] = e
				}
			}
		}
		if id := strings.Trim(strings.TrimSpace(e.Header.Get("Content-Id")), "<>"); id != "" {
			if _, dup := byCID[id]; !dup {
				byCID[id] = e
			}
			byCID[strings.ToLower(id)] = e
		}
	})
	return &htmlMedia{ctx: ctx, store: store, resolve: func(src string) (string, []byte, string, bool) {
		raw := strings.TrimSpace(src)
		if raw == "" {
			return "", nil, "", false
		}
		lower := strings.ToLower(raw)
		if strings.HasPrefix(lower, "data:") {
			return "", nil, "", false
		}
		var part *mimeEntity
		cid := ""
		if strings.HasPrefix(lower, "cid:") {
			cid = strings.Trim(strings.TrimSpace(raw[4:]), "<>")
			part = byCID[cid]
			if part == nil {
				part = byCID[strings.ToLower(cid)]
			}
			if part == nil {
				// Blink 用 Content-Location: cid:... 保存内联资源，标准 Content-ID 优先。
				part = byLoc[raw]
			}
		}
		if part == nil {
			key := stripURLFragment(raw)
			part = byLoc[raw]
			if part == nil {
				part = byLoc[key]
			}
			if part == nil && baseURL != nil {
				if u, err := baseURL.Parse(raw); err == nil {
					if p, ok := byLoc[u.String()]; ok {
						part = p
					} else if p, ok := byLoc[stripURLFragment(u.String())]; ok {
						part = p
					}
				}
			}
			if part == nil {
				if p, ok := byName[strings.ToLower(path.Base(key))]; ok {
					part = p
				}
			}
		}
		if part == nil {
			return "", nil, "", false
		}
		ref := strings.TrimSpace(part.Header.Get("Content-Location"))
		if ref == "" {
			ref = raw
			if cid != "" {
				ref = cid // cid 引用无 Content-Location 时以 Content-ID 为引用名（避免冒号文件名）
			}
		}
		return ref, part.Body, part.MediaType, true
	}}
}

// stripURLFragment 去掉 URL/路径的 #fragment 部分。
func stripURLFragment(s string) string {
	if i := strings.Index(s, "#"); i >= 0 {
		return s[:i]
	}
	return s
}
