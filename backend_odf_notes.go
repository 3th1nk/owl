package owl

import (
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// appendODFNotes extracts ODT text:note footnotes/endnotes and office:annotation
// comments in document order into the notes layer (inline body text already
// skips note/annotation; matching the DOCX footnote/comment projection convention).
func appendODFNotes(doc *Document, root *ooxml.TreeNode) {
	if root == nil {
		return
	}
	var walk func(*ooxml.TreeNode)
	walk = func(n *ooxml.TreeNode) {
		for _, c := range n.Children {
			if c.Name == "note" {
				appendODFNote(doc, c)
				continue
			}
			if c.Name == "annotation" {
				appendODFAnnotation(doc, c)
				continue
			}
			walk(c)
		}
	}
	walk(root)
}

// appendODFAnnotation appends the paragraph text of an office:annotation as a
// notes-layer node (metadata elements like dc:creator/dc:date produce nothing).
func appendODFAnnotation(doc *Document, ann *ooxml.TreeNode) {
	var parts []string
	var walk func(*ooxml.TreeNode)
	walk = func(n *ooxml.TreeNode) {
		for _, c := range n.Children {
			switch c.Name {
			case "p", "h":
				if t := strings.TrimSpace(odfInlineText(c)); t != "" {
					parts = append(parts, t)
				}
			case "note":
			default:
				walk(c)
			}
		}
	}
	walk(ann)
	if len(parts) == 0 {
		return
	}
	id := doc.NewNode()
	n := doc.Node(id)
	n.Layer = LayerNotes
	n.Type = LabelText
	n.Text = strings.Join(parts, "\n")
	n.Attrs = Attrs{"odf.part": "annotation"}
	doc.AddChild(doc.Root, id)
}

// appendODFNote appends the note-body paragraph text of a text:note as a notes-layer node.
func appendODFNote(doc *Document, note *ooxml.TreeNode) {
	kind := strings.ToLower(strings.TrimSpace(note.Attr("note-class")))
	if kind == "" {
		kind = "footnote"
	}
	body := findODFChild(note, "note-body")
	if body == nil {
		return
	}
	var parts []string
	var walk func(*ooxml.TreeNode)
	walk = func(n *ooxml.TreeNode) {
		for _, c := range n.Children {
			switch c.Name {
			case "p", "h":
				if t := strings.TrimSpace(odfInlineText(c)); t != "" {
					parts = append(parts, t)
				}
			case "note":
			default:
				walk(c)
			}
		}
	}
	walk(body)
	if len(parts) == 0 {
		return
	}
	id := doc.NewNode()
	n := doc.Node(id)
	n.Layer = LayerNotes
	n.Type = LabelText
	n.Text = strings.Join(parts, "\n")
	n.Attrs = Attrs{"odf.part": kind}
	doc.AddChild(doc.Root, id)
}
