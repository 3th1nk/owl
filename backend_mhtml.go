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

// parseMHTML parses MHTML (multipart/related-packaged HTML) into the IR:
// selects the main HTML part using multipart/related start/first-part and
// multipart/alternative last-part rules, then runs the HTML backend (including
// Readability main-content extraction); falls back to the first text/plain part
// when there is no HTML. Archive images are resolved by Content-Location /
// Content-ID (including base href and srcset fallback) and stored in
// ResourceStore through the HTML media path.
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
		// Prefer the part matching the top-level Content-Location when it points at the main document; otherwise take the first HTML part.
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

// selectMHTMLRoot picks the root document using DocVortex MhtmlArchive._select_root rules:
// multipart/related uses the start parameter to locate the root part by
// Content-ID (default: first part); multipart/alternative takes the last usable
// HTML/related/alternative child.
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

// htmlBaseHrefRe matches the first <base href> in the HTML head (base URL for relative URL resolution).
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

// mhtmlMedia builds the resolution context for MHTML archive images: locates
// parts by cid:/Content-Location (including base href, relative URL resolution,
// and filename fallback) and returns their bytes.
func mhtmlMedia(ctx context.Context, store ResourceStore, ent, pick *mimeEntity, htmlBytes []byte) *htmlMedia {
	byLoc := map[string]*mimeEntity{}
	byCID := map[string]*mimeEntity{}
	byName := map[string]*mimeEntity{}
	// Document base: main part Content-Location -> Snapshot-Content-Location ->
	// top-level Content-Location/Content-Base, then overlaid with the HTML <base href>.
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
				// Blink saves inline resources with Content-Location: cid:...; standard Content-ID takes precedence.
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
				ref = cid // when a cid: reference has no Content-Location, use Content-ID as the reference name (avoids colons in filenames)
			}
		}
		return ref, part.Body, part.MediaType, true
	}}
}

// stripURLFragment strips the #fragment part of a URL/path.
func stripURLFragment(s string) string {
	if i := strings.Index(s, "#"); i >= 0 {
		return s[:i]
	}
	return s
}
