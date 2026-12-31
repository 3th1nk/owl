package owl

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// parseEML parses EML (RFC 5322 mail) into IR: headers go into root node attrs
// (eml.subject/from/to/cc/date/message-id), Subject produces a title node, and
// the body prefers text/html (via the HTML backend), otherwise text/plain parts
// are joined. Attachments (explicit attachment disposition and attached RFC822
// messages) register in the media list and surface as notes-layer nodes
// carrying the file name. Inline images the HTML body references by cid: URL
// resolve to their MIME part and register through the HTML media path.
func parseEML(ctx context.Context, doc *Document, data []byte, o parseOptions) error {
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
			n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: "header:Subject"}}}}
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
	body := selectEMLHTML(ent)
	if body == nil && len(htmlParts) > 0 {
		body = htmlParts[0]
	}

	for i, att := range emlAttachmentList(ent) {
		name := att.name
		m := Media{Name: name, MIMEType: att.mime}
		// Attachment bytes are in hand regardless of a store: derive the
		// metadata here (storeMedia only fills it when it writes).
		if len(att.body) > 0 {
			sum := sha256.Sum256(att.body)
			m.SHA256 = hex.EncodeToString(sum[:])
			m.Size = int64(len(att.body))
		}
		ref := fmt.Sprintf("eml-attachment-%d/%s", i+1, emlRefName(name))
		storeMedia(ctx, o.store, &m, ref, att.body)
		idx := len(doc.Media)
		doc.Media = append(doc.Media, m)

		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerNotes
		n.Type = LabelText
		n.Text = name
		n.Media = &MediaRef{Index: idx}
		n.Attrs = Attrs{"eml.part": "attachment"}
		n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: "attachment:" + name}}}}
		doc.AddChild(doc.Root, id)

		// Opt-in recursion: supported attachments fold in as content subtrees
		// behind the attachment node.
		parseAttachmentDocument(ctx, doc, doc.Root, name, att.body, o)
	}

	if len(htmlParts) > 0 {
		if err := parseHTMLWith(ctx, doc, body.text(), doc.Root, false, emlMedia(ctx, o.store, ent)); err != nil {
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
	}
	return nil
}

// selectEMLHTML picks the HTML body part with the MHTML multipart/alternative
// rule: the last usable HTML within the first multipart/alternative encountered
// (mail clients render the richest alternative), else nil -- the caller falls
// back to the first HTML part for messages without an alternative container.
func selectEMLHTML(e *mimeEntity) *mimeEntity {
	if e == nil {
		return nil
	}
	if e.Disposition != "attachment" {
		switch e.MediaType {
		case "text/html", "application/xhtml+xml":
			return e
		case "multipart/alternative":
			for i := len(e.Parts) - 1; i >= 0; i-- {
				if r := selectEMLHTML(e.Parts[i]); r != nil {
					return r
				}
			}
			return nil
		}
	}
	if len(e.Parts) > 0 {
		// Prefer an alternative subtree, then any nested multipart in order.
		for _, c := range e.Parts {
			if c.MediaType == "multipart/alternative" {
				if r := selectEMLHTML(c); r != nil {
					return r
				}
			}
		}
		for _, c := range e.Parts {
			if strings.HasPrefix(c.MediaType, "multipart/") {
				if r := selectEMLHTML(c); r != nil {
					return r
				}
			}
		}
	}
	return nil
}

// emlMedia builds the resolution context for inline images the HTML body
// references by cid: URL (RFC 2392): parts are located by Content-ID. Parts
// carrying an attachment disposition, and everything inside an attached RFC822
// message, are left to the attachment path so one payload is not registered
// twice. Returns nil when the message has no Content-ID parts.
func emlMedia(ctx context.Context, store ResourceStore, ent *mimeEntity) *htmlMedia {
	byCID := map[string]*mimeEntity{}
	var walk func(e *mimeEntity)
	walk = func(e *mimeEntity) {
		if e.MediaType == "message/rfc822" {
			return
		}
		if len(e.Parts) > 0 {
			for _, c := range e.Parts {
				walk(c)
			}
			return
		}
		if e.Disposition == "attachment" {
			return
		}
		if id := strings.Trim(strings.TrimSpace(e.Header.Get("Content-Id")), "<>"); id != "" {
			if _, dup := byCID[id]; !dup {
				byCID[id] = e
			}
			byCID[strings.ToLower(id)] = e
		}
	}
	walk(ent)
	if len(byCID) == 0 {
		return nil
	}
	return &htmlMedia{ctx: ctx, store: store, resolve: func(src string) (string, []byte, string, bool) {
		raw := strings.TrimSpace(src)
		if len(raw) < 4 || !strings.EqualFold(raw[:4], "cid:") {
			return "", nil, "", false
		}
		cid := strings.Trim(strings.TrimSpace(raw[4:]), "<>")
		part := byCID[cid]
		if part == nil {
			part = byCID[strings.ToLower(cid)]
		}
		if part == nil {
			return "", nil, "", false
		}
		ref := strings.TrimSpace(part.Header.Get("Content-Location"))
		if ref == "" {
			ref = cid // Content-ID as the reference name: unique per part, no colons
		}
		return ref, part.Body, part.MediaType, true
	}}
}

// collectEMLAttachments gathers entities carrying attachment payloads: parts
// with an explicit attachment disposition and attached RFC822 messages (whose
// decoded body is the attached email bytes). Nested messages are scanned too,
// so attachments of an attached mail land in the same flat list.
func collectEMLAttachments(e *mimeEntity, atts *[]*mimeEntity) {
	if e.MediaType == "message/rfc822" {
		*atts = append(*atts, e)
	} else if e.Disposition == "attachment" {
		*atts = append(*atts, e)
		return
	}
	for _, c := range e.Parts {
		collectEMLAttachments(c, atts)
	}
}

// emlAttachment is one attachment payload with its display name and MIME type.
type emlAttachment struct {
	name string
	mime string
	body []byte
}

// emlAttachmentList resolves the ordered attachment list (names follow
// parseEML's fallbacks: attached-N.eml for messages, attachment-N.bin
// otherwise).
func emlAttachmentList(ent *mimeEntity) []emlAttachment {
	var atts []*mimeEntity
	collectEMLAttachments(ent, &atts)
	out := make([]emlAttachment, 0, len(atts))
	for i, e := range atts {
		name := e.Filename
		if name == "" {
			if e.MediaType == "message/rfc822" {
				name = fmt.Sprintf("attached-%d.eml", i+1)
			} else {
				name = fmt.Sprintf("attachment-%d.bin", i+1)
			}
		}
		out = append(out, emlAttachment{name: name, mime: e.MediaType, body: e.Body})
	}
	return out
}

// emlRefName sanitizes a file name into a nominal in-package media reference
// segment (no store: the ref documents the origin; with a store the resource
// name comes from the file name anyway).
func emlRefName(name string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':':
			return '_'
		}
		return r
	}, name)
}
