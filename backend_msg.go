package owl

// MSG backend: Outlook .msg ([MS-OXMSG]) projected with EML parity — header
// fields as root attrs, subject as a title node, body in whichever of the
// three encodings the message carries, attachments as media plus notes-layer
// nodes (opt-in recursive parsing through the shared attachment hook).

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/msg"
	"github.com/3th1nk/owl/internal/rtf"
)

func parseMSG(ctx context.Context, doc *Document, data []byte, o parseOptions) error {
	m, err := msg.Parse(data)
	if err != nil {
		return err
	}
	root := doc.Node(doc.Root)
	if root.Attrs == nil {
		root.Attrs = Attrs{}
	}
	if m.Subject != "" {
		root.Attrs["msg.subject"] = m.Subject
	}
	if m.SenderName != "" {
		root.Attrs["msg.sender"] = m.SenderName
	}
	if !m.SubmitTime.IsZero() {
		root.Attrs["msg.submitted"] = m.SubmitTime.Format("2006-01-02 15:04:05")
	}
	var to, cc []string
	for _, r := range m.To {
		to = append(to, msgRecipientLabel(r))
	}
	for _, r := range m.Cc {
		cc = append(cc, msgRecipientLabel(r))
	}
	if len(to) > 0 {
		root.Attrs["msg.to"] = strings.Join(to, "; ")
	}
	if len(cc) > 0 {
		root.Attrs["msg.cc"] = strings.Join(cc, "; ")
	}
	if len(m.Attachments) > 0 {
		root.Attrs["msg.attachments"] = len(m.Attachments)
	}

	if m.Subject != "" {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelTitle
		n.Level = 1
		n.Text = m.Subject
		n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: "header:Subject"}}}}
		doc.AddChild(doc.Root, id)
	}

	// Body: plain text -> HTML -> decompressed RTF (blocks keep paragraphs and
	// tables; list projection is RTF-backend depth and stays out here).
	bodyMode := ""
	switch {
	case len(m.BodyText) > 0:
		bodyMode = "text"
		if err := parseText(ctx, doc, m.BodyText); err != nil {
			return err
		}
	case len(m.BodyHTML) > 0:
		bodyMode = "html"
		if err := parseHTMLWith(ctx, doc, m.BodyHTML, doc.Root, false); err != nil {
			return err
		}
	case len(m.BodyRTF) > 0:
		bodyMode = "rtf"
		blocks, _, err := rtf.Parse(m.BodyRTF)
		if err != nil {
			return err
		}
		projectRTFBlocks(doc, blocks)
	default:
		bodyMode = "empty"
	}
	root.Attrs["msg.mode"] = bodyMode

	for _, a := range m.Attachments {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		idx := len(doc.Media)
		media := Media{Name: a.Name, MIMEType: a.MIME}
		storeMedia(ctx, o.store, &media, "msg-attachment-"+strconv.Itoa(idx+1)+"/"+emlRefName(a.Name), a.Data)
		doc.Media = append(doc.Media, media)

		attachID := doc.NewNode()
		n := doc.Node(attachID)
		n.Layer = LayerNotes
		n.Type = LabelText
		n.Text = a.Name
		n.Media = &MediaRef{Index: idx}
		n.Attrs = Attrs{"msg.part": "attachment"}
		n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: "attachment:" + a.Name}}}}
		doc.AddChild(doc.Root, attachID)

		// Opt-in recursion: supported attachments fold in as content subtrees
		// behind the attachment node.
		parseAttachmentDocument(ctx, doc, doc.Root, a.Name, a.Data, o)
	}
	return nil
}

func msgRecipientLabel(r msg.Recipient) string {
	switch {
	case r.Name != "" && r.Email != "":
		return r.Name + " <" + r.Email + ">"
	case r.Email != "":
		return r.Email
	default:
		return r.Name
	}
}

// projectRTFBlocks projects RTF parser blocks (MSG RTF-body path): paragraphs
// as styled text, tables as grid nodes. Formula blocks keep their LaTeX text.
func projectRTFBlocks(doc *Document, blocks []rtf.Block) {
	for _, b := range blocks {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerBody
		n.Text = strings.TrimSpace(b.Text)
		switch b.Kind {
		case rtf.Table:
			n.Type = LabelTable
			n.Table = rtfRowsTableData(b.Rows)
			if strings.TrimSpace(b.Text) == "" {
				n.Text = ""
			}
		case rtf.Formula:
			n.Type = LabelFormula
		default:
			if b.Level > 0 {
				if b.Level == 1 {
					n.Type = LabelTitle
				} else {
					n.Type = LabelSectionHeader
				}
				n.Level = b.Level
			} else {
				n.Type = LabelText
			}
		}
		if n.Text == "" && n.Table == nil {
			continue
		}
		n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: fmt.Sprintf("rtf:block:%d", len(doc.Nodes))}}}}
		doc.AddChild(doc.Root, id)
	}
}
