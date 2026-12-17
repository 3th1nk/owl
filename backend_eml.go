package owl

import (
	"bytes"
	"strings"
)

// parseEML 把 EML（RFC 5322 邮件）解析为 IR：邮件头进根节点属性
// （eml.subject/from/to/cc/date/message-id），Subject 产出标题节点，
// 正文优先 text/html（走 HTML 后端）否则拼接 text/plain。
func parseEML(doc *Document, data []byte) error {
	ent, err := parseMIME(data)
	if err != nil {
		return err
	}
	root := doc.Node(doc.Root)
	if root.Attrs == nil {
		root.Attrs = Attrs{}
	}
	for _, key := range []string{"Subject", "From", "To", "Cc", "Date", "Message-ID"} {
		val := mimeDecodeHeader(ent.Header.Get(key))
		if val == "" {
			continue
		}
		root.Attrs["eml."+strings.ToLower(key)] = val
		if key == "Subject" {
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			n.Type = LabelTitle
			n.Level = 1
			n.Text = val
			doc.AddChild(doc.Root, id)
		}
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
		if err := parseHTMLWith(doc, htmlParts[0].text(), doc.Root, false); err != nil {
			return err
		}
		setRootAttrIfAbsent(doc, "eml.mode", "html")
		return nil
	}
	if len(textParts) > 0 {
		parts := make([][]byte, 0, len(textParts))
		for _, e := range textParts {
			parts = append(parts, e.text())
		}
		if err := parseText(doc, bytes.Join(parts, []byte("\n\n"))); err != nil {
			return err
		}
		setRootAttrIfAbsent(doc, "eml.mode", "text")
		return nil
	}
	return nil
}
