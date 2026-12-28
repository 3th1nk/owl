package xlsx

import (
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// Comment is a cell comment: ref is the anchor reference (e.g. "B2"), text is
// the comment text, author the commenting user (empty when absent).
type Comment struct {
	Ref    string
	Text   string
	Author string
}

// ReadComments reads the comments part (commentList in xl/comments*.xml).
// The author comes from the comment's author attribute, falling back to the
// legacy authorId index into the authors list. Returns nil if the part is
// missing.
func ReadComments(p *ooxml.Package, name string) []Comment {
	data, err := p.Part(name)
	if err != nil {
		return nil
	}
	root, _ := ooxml.ParseTree(data)
	var authors []string
	for _, al := range root.Descendants("authors") {
		for _, a := range al.ChildrenOf("author") {
			authors = append(authors, strings.TrimSpace(a.Text.String()))
		}
	}
	var out []Comment
	for _, cl := range root.Descendants("commentList") {
		for _, c := range cl.ChildrenOf("comment") {
			var text strings.Builder
			for _, t := range c.Descendants("t") {
				text.WriteString(t.Text.String())
			}
			if s := strings.TrimSpace(text.String()); s != "" {
				author := strings.TrimSpace(c.Attr("author"))
				if author == "" {
					if id, err := strconv.Atoi(strings.TrimSpace(c.Attr("authorId"))); err == nil && id >= 0 && id < len(authors) {
						author = authors[id]
					}
				}
				out = append(out, Comment{Ref: c.Attr("ref"), Text: s, Author: author})
			}
		}
	}
	return out
}
