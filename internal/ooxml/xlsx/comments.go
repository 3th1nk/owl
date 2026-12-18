package xlsx

import (
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// Comment is a cell comment: ref is the anchor reference (e.g. "B2"), text is the comment text.
type Comment struct {
	Ref  string
	Text string
}

// ReadComments reads the comments part (commentList in xl/comments*.xml).
// Returns nil if the part is missing.
func ReadComments(p *ooxml.Package, name string) []Comment {
	data, err := p.Part(name)
	if err != nil {
		return nil
	}
	root, _ := ooxml.ParseTree(data)
	var out []Comment
	for _, cl := range root.Descendants("commentList") {
		for _, c := range cl.ChildrenOf("comment") {
			var text strings.Builder
			for _, t := range c.Descendants("t") {
				text.WriteString(t.Text.String())
			}
			if s := strings.TrimSpace(text.String()); s != "" {
				out = append(out, Comment{Ref: c.Attr("ref"), Text: s})
			}
		}
	}
	return out
}
