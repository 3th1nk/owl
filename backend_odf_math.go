package owl

import (
	"strings"

	"github.com/3th1nk/owl/internal/archive"
	"github.com/3th1nk/owl/internal/mathml"
	"github.com/3th1nk/owl/internal/ooxml"
)

// inlineODFEmbeddedMath recursively preprocesses the tree: replaces a formula
// subdocument (Object N/content.xml, containing math:math) referenced by
// draw:frame/draw:object inline with a math node so odfInlineText/odfOnlyMath
// uniformly produce LaTeX.
func inlineODFEmbeddedMath(z *archive.Package, n *ooxml.TreeNode) {
	if n == nil {
		return
	}
	for i := 0; i < len(n.Children); i++ {
		c := n.Children[i]
		if c.Name == "frame" || c.Name == "object" {
			if m := resolveODFObjectMath(z, c); m != nil {
				n.Children[i] = m
				for j := range n.Content {
					if n.Content[j].Node == c {
						n.Content[j].Node = m
					}
				}
				continue
			}
		}
		inlineODFEmbeddedMath(z, c)
	}
}

// resolveODFObjectMath resolves draw:object xlink:href inside frame/object, reads
// the target object part ("<object dir>/content.xml"), and returns its math:math subtree.
func resolveODFObjectMath(z *archive.Package, node *ooxml.TreeNode) *ooxml.TreeNode {
	tree := resolveODFObjectContent(z, node)
	if tree == nil {
		return nil
	}
	if tree.Name == "math" {
		return tree
	}
	return findDescendantByName(tree, "math")
}

// findDescendantByName finds a descendant with the given Local name depth-first (excluding self).
func findDescendantByName(n *ooxml.TreeNode, name string) *ooxml.TreeNode {
	for _, c := range n.Children {
		if c.Name == name {
			return c
		}
		if r := findDescendantByName(c, name); r != nil {
			return r
		}
	}
	return nil
}

// odfOnlyMath reports whether the paragraph contains only a single math child
// element (no other text/elements), returning its LaTeX if so (matching
// DocVortex pure-formula paragraph -> formula block).
func odfOnlyMath(n *ooxml.TreeNode) string {
	var mathNode *ooxml.TreeNode
	for _, seg := range n.Content {
		if seg.Node == nil {
			if strings.TrimSpace(seg.Text) != "" {
				return ""
			}
			continue
		}
		if mathNode != nil || seg.Node.Name != "math" {
			return ""
		}
		mathNode = seg.Node
	}
	if mathNode == nil {
		return ""
	}
	return mathml.ToLaTeX(mathNode)
}

func (op *odfParse) odtAddFormulaNode(parent NodeID, latex string) {
	id := op.doc.NewNode()
	n := op.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelFormula
	n.Text = latex
	op.doc.AddChild(parent, id)
}
