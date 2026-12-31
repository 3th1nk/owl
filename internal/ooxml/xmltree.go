package ooxml

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
)

// TreeNode is a lightweight XML tree node; attributes and element names are
// keyed by Local name. Local names are unique within each OOXML namespace's
// subtree, so context-driven traversal can distinguish them; this is less
// error-prone than a streaming state machine and acceptable for document parts
// (usually < 10MB).
type TreeNode struct {
	Name     string
	Attrs    map[string]string
	Children []*TreeNode
	Text     strings.Builder // direct text content (accumulated CharData)
	// Content preserves the document-order interleaving of text segments and
	// child elements (mixed content, e.g. ODF paragraph text:s/text:tab/span);
	// Children/Text are kept for existing traversal.
	Content []TreeNodeContent
	Parent  *TreeNode
}

// TreeNodeContent is one mixed-content item: a non-nil Node is a child element,
// otherwise a text segment.
type TreeNodeContent struct {
	Text string
	Node *TreeNode
}

// ParseTree parses XML bytes into a tree and returns the document root element.
// Empty input returns an empty node; on parse abort it returns the parsed
// partial tree along with the error.
func ParseTree(data []byte) (*TreeNode, error) {
	return ParseTreeCtx(nil, data)
}

// parseTreeCtxInterval is how often (in tokens) ParseTreeCtx polls ctx — one
// increment + masked compare per token otherwise, so cancellation latency
// stays far below a second on document-scale parts.
const parseTreeCtxInterval = 8192

// ParseTreeCtx is ParseTree with cooperative cancellation: ctx may be nil
// (no polling). The tree build dominates large OOXML parts' parse time, so
// this is where context cancellation becomes responsive for DOCX-class
// formats.
func ParseTreeCtx(ctx context.Context, data []byte) (*TreeNode, error) {
	dec := NewXMLDecoder(bytes.NewReader(data))
	sentinel := &TreeNode{}
	root := sentinel
	cur := sentinel
	tokens := 0
	for {
		if ctx != nil {
			if tokens++; tokens&parseTreeCtxInterval == 0 {
				if err := ctx.Err(); err != nil {
					return root, fmt.Errorf("ooxml: xml parse aborted: %w", err)
				}
			}
		}
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				break
			}
			// Tolerate truncation: return the parsed partial tree but keep the error visible to callers.
			return root, fmt.Errorf("ooxml: xml parse aborted: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			node := buildTreeNode(t, cur)
			cur.Children = append(cur.Children, node)
			cur.Content = append(cur.Content, TreeNodeContent{Node: node})
			cur = node
			if root == sentinel {
				root = node
			}
		case xml.EndElement:
			if cur.Parent != nil {
				cur = cur.Parent
			}
		case xml.CharData:
			appendTreeNodeText(cur, t)
		}
	}
	root.Parent = nil // detach sentinel; root is the tree top
	return root, nil
}

// NewXMLDecoder returns the lenient XML decoder configuration shared by tree
// and streaming part readers.
func NewXMLDecoder(r io.Reader) *xml.Decoder {
	dec := xml.NewDecoder(r)
	dec.Strict = false
	return dec
}

// NewTreeNode builds a tree node from a start element (the streaming caller
// reads the element body separately).
func NewTreeNode(t xml.StartElement) *TreeNode {
	return buildTreeNode(t, nil)
}

// buildTreeNode creates a tree node for a start element with the shared
// attribute-local-name collision rule.
func buildTreeNode(t xml.StartElement, parent *TreeNode) *TreeNode {
	node := &TreeNode{Name: t.Name.Local, Parent: parent}
	// Attrs stays nil for the many attribute-less elements (w:p, w:r, w:t,
	// ...): nil maps read as absent, so only allocate when the element
	// actually carries attributes.
	if len(t.Attr) > 0 {
		node.Attrs = make(map[string]string, len(t.Attr))
		for _, a := range t.Attr {
			if _, dup := node.Attrs[a.Name.Local]; dup && a.Name.Space != "" {
				// Same Local-name conflict (e.g. bare id and r:id on sldId):
				// the namespace-prefixed attribute wins, as relationship
				// attributes are needed more often.
				node.Attrs[a.Name.Local] = a.Value
				continue
			}
			if _, dup := node.Attrs[a.Name.Local]; !dup {
				node.Attrs[a.Name.Local] = a.Value
			}
		}
	}
	return node
}

// appendTreeNodeText records character data on a tree node.
func appendTreeNodeText(cur *TreeNode, t xml.CharData) {
	cur.Text.Write(t)
	if len(t) > 0 {
		cur.Content = append(cur.Content, TreeNodeContent{Text: string(t)})
	}
}

// ReadSubtreeCtx consumes tokens from dec through the end element matching
// start (already consumed by the caller) and returns the built subtree. It is
// the streaming counterpart of ParseTreeCtx for one element and polls ctx
// every parseTreeCtxInterval tokens.
func ReadSubtreeCtx(ctx context.Context, dec *xml.Decoder, start xml.StartElement) (*TreeNode, error) {
	root := buildTreeNode(start, nil)
	cur := root
	tokens := 0
	for {
		if ctx != nil {
			if tokens++; tokens&parseTreeCtxInterval == 0 {
				if err := ctx.Err(); err != nil {
					return root, fmt.Errorf("ooxml: xml parse aborted: %w", err)
				}
			}
		}
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				return root, nil
			}
			return root, fmt.Errorf("ooxml: xml parse aborted: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			node := buildTreeNode(t, cur)
			cur.Children = append(cur.Children, node)
			cur.Content = append(cur.Content, TreeNodeContent{Node: node})
			cur = node
		case xml.EndElement:
			if cur == root {
				return root, nil
			}
			cur = cur.Parent
		case xml.CharData:
			appendTreeNodeText(cur, t)
		}
	}
}

// Child returns the first child element with the given name, or nil.
func (n *TreeNode) Child(name string) *TreeNode {
	for _, c := range n.Children {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// ChildrenOf returns all child elements with the given name.
func (n *TreeNode) ChildrenOf(name string) []*TreeNode {
	var out []*TreeNode
	for _, c := range n.Children {
		if c.Name == name {
			out = append(out, c)
		}
	}
	return out
}

// Attr returns the attribute value, or "" if absent.
func (n *TreeNode) Attr(name string) string { return n.Attrs[name] }

// Descendants collects all elements with the given name in pre-order
// (excluding n itself).
func (n *TreeNode) Descendants(name string) []*TreeNode {
	var out []*TreeNode
	var walk func(*TreeNode)
	walk = func(p *TreeNode) {
		for _, c := range p.Children {
			if c.Name == name {
				out = append(out, c)
			}
			walk(c)
		}
	}
	walk(n)
	return out
}

// DeepText concatenates all text in the subtree.
func (n *TreeNode) DeepText() string {
	var b strings.Builder
	var walk func(*TreeNode)
	walk = func(p *TreeNode) {
		b.WriteString(p.Text.String())
		for _, c := range p.Children {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}
