package owl

import (
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// odfLinks collects xlink:href of text:a inside the element in document order, deduplicated.
func odfLinks(n *ooxml.TreeNode) []string {
	var out []string
	seen := map[string]bool{}
	var walk func(*ooxml.TreeNode)
	walk = func(p *ooxml.TreeNode) {
		for _, c := range p.Children {
			switch c.Name {
			case "a":
				if href := strings.TrimSpace(c.Attr("href")); href != "" && !seen[href] {
					seen[href] = true
					out = append(out, href)
				}
				walk(c)
			case "note", "annotation":
			default:
				walk(c)
			}
		}
	}
	walk(n)
	return out
}

// addODFLinks appends text:a link targets to the node's Links (deduplicated in appearance order).
func addODFLinks(doc *Document, id NodeID, links []string) {
	links = dedupeStrings(links)
	if len(links) == 0 {
		return
	}
	n := doc.Node(id)
	if n == nil {
		return
	}
	n.Links = dedupeStrings(append(append([]string(nil), n.Links...), links...))
}

// dedupeStrings deduplicates by first appearance and drops empty strings.
func dedupeStrings(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
