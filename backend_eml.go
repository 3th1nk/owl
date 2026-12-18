package owl

import (
	"bytes"
	"context"
	"strings"
)

// parseEML parses EML (RFC 5322 mail) into IR: headers go into root node attrs
// (eml.subject/from/to/cc/date/message-id), Subject produces a title node, and
// the body prefers text/html (via the HTML backend), otherwise text/plain parts
// are joined.
func parseEML(ctx context.Context, doc *Document, data []byte) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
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
		if err := parseHTMLWith(ctx, doc, htmlParts[0].text(), doc.Root, false); err != nil {
			return err
		}
		setRootAttrIfAbsent(doc, "eml.mode", "html")
		return nil
	}
	if len(textParts) > 0 {
		parts := make([][]byte, 0, len(textParts))
		for _, e := range textParts {
			if err := ctxErr(ctx); err != nil {
				return err
			}
			parts = append(parts, e.text())
		}
		if err := parseText(ctx, doc, bytes.Join(parts, []byte("\n\n"))); err != nil {
			return err
		}
		setRootAttrIfAbsent(doc, "eml.mode", "text")
		return nil
	}
	return nil
}
