package owl

import (
	"fmt"
	"strings"
)

// parseMHTML 把 MHTML（multipart/related 打包的 HTML）解析为 IR：
// 取主 HTML 部件走 HTML 后端（含 Readability 正文抽取）；无 HTML 时
// 回退首个 text/plain 部件。
func parseMHTML(doc *Document, data []byte) error {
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
		if err := parseHTML(doc, pick.text()); err != nil {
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
