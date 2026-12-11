package xlsx

import (
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// Comment 为单元格批注：ref 为锚点引用（如 "B2"），text 为批注文本。
type Comment struct {
	Ref  string
	Text string
}

// ReadComments 读取批注部件（xl/comments*.xml 的 commentList）。
// 部件缺失返回 nil。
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
