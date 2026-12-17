package owl

import (
	"context"
	"fmt"
	"net/url"
	"path"
	"strings"
)

// parseMHTML 把 MHTML（multipart/related 打包的 HTML）解析为 IR：
// 取主 HTML 部件走 HTML 后端（含 Readability 正文抽取）；无 HTML 时
// 回退首个 text/plain 部件。归档内图片按 Content-Location / Content-ID
// 解析，经 HTML 媒体链路写入 ResourceStore。
func parseMHTML(ctx context.Context, doc *Document, data []byte, opts parseOptions) error {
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
	if len(htmlParts) > 0 {
		pick := htmlParts[0]
		// 顶层 Content-Location 指向主文档时优先匹配该部件，否则取首 HTML。
		if loc := strings.TrimSpace(ent.Header.Get("Content-Location")); loc != "" {
			for _, e := range htmlParts {
				if strings.EqualFold(strings.TrimSpace(e.Header.Get("Content-Location")), loc) {
					pick = e
					break
				}
			}
		}
		media := mhtmlMedia(ctx, opts.store, ent, pick)
		if err := parseHTMLWith(doc, pick.text(), doc.Root, true, media); err != nil {
			return err
		}
		setRootAttrIfAbsent(doc, "mhtml.mode", "html")
		return nil
	}
	if len(textParts) > 0 {
		if err := parseText(doc, textParts[0].text()); err != nil {
			return err
		}
		setRootAttrIfAbsent(doc, "mhtml.mode", "text")
		return nil
	}
	return fmt.Errorf("mhtml: 未找到 HTML 或文本正文部件")
}

// mhtmlMedia 构造 MHTML 归档图片的解析上下文：按 cid:/Content-Location
// （含相对 URL 解析与文件名兜底）定位部件并返回字节。
func mhtmlMedia(ctx context.Context, store ResourceStore, ent, pick *mimeEntity) *htmlMedia {
	byLoc := map[string]*mimeEntity{}
	byCID := map[string]*mimeEntity{}
	byName := map[string]*mimeEntity{}
	walkMIMELeaves(ent, func(e *mimeEntity) {
		loc := strings.TrimSpace(e.Header.Get("Content-Location"))
		if loc != "" {
			key := stripURLFragment(loc)
			if _, dup := byLoc[key]; !dup {
				byLoc[key] = e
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
	base := strings.TrimSpace(pick.Header.Get("Content-Location"))
	if base == "" {
		base = strings.TrimSpace(ent.Header.Get("Content-Location"))
	}
	baseURL, _ := url.Parse(base)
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
		}
		if part == nil {
			key := stripURLFragment(raw)
			part = byLoc[key]
			if part == nil && baseURL != nil {
				if u, err := baseURL.Parse(raw); err == nil {
					resolved := stripURLFragment(u.String())
					if p, ok := byLoc[resolved]; ok {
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
