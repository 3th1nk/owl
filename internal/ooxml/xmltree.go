package ooxml

import (
	"encoding/xml"
	"fmt"
	"io"
	"strings"
)

// TreeNode 为轻量 XML 树节点，属性与元素名按 Local 名存取。
// OOXML 各命名空间的 Local 名在各自子树内唯一，按上下文遍历即可区分；
// 相比流式状态机更不易出错，文档部件（通常 < 10MB）可接受。
type TreeNode struct {
	Name     string
	Attrs    map[string]string
	Children []*TreeNode
	Text     strings.Builder // 直接文本内容（CharData 累积）
	// Content 按文档序保留文本段与子元素的交错顺序（混合内容，如 ODF
	// 段落的 text:s/text:tab/span）；Children/Text 仍保留便于既有遍历。
	Content []TreeNodeContent
	Parent  *TreeNode
}

// TreeNodeContent 为混合内容的一项：Node 非空为子元素，否则为文本段。
type TreeNodeContent struct {
	Text string
	Node *TreeNode
}

// ParseTree 把 XML 字节解析为树，返回文档根元素。空输入返回空节点；
// 解析中断时返回已解析的部分并携带错误。
func ParseTree(data []byte) (*TreeNode, error) {
	dec := xml.NewDecoder(strings.NewReader(string(data)))
	dec.Strict = false
	sentinel := &TreeNode{}
	root := sentinel
	cur := sentinel
	for {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				break
			}
			// 容忍截断：返回已解析的部分，但保留错误供调用方感知。
			return root, fmt.Errorf("ooxml: xml parse aborted: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			node := &TreeNode{
				Name:   t.Name.Local,
				Attrs:  map[string]string{},
				Parent: cur,
			}
			for _, a := range t.Attr {
				if _, dup := node.Attrs[a.Name.Local]; dup && a.Name.Space != "" {
					// 同 Local 名冲突（如 sldId 的裸 id 与 r:id）：
					// 带命名空间前缀者胜出，关系引用属性更常被需要。
					node.Attrs[a.Name.Local] = a.Value
					continue
				}
				if _, dup := node.Attrs[a.Name.Local]; !dup {
					node.Attrs[a.Name.Local] = a.Value
				}
			}
			cur.Children = append(cur.Children, node)
			cur.Content = append(cur.Content, TreeNodeContent{Node: node})
			cur = node
			if root == sentinel {
				root = node // 记录文档根元素
			}
		case xml.EndElement:
			if cur.Parent != nil {
				cur = cur.Parent
			}
		case xml.CharData:
			cur.Text.Write(t)
			if len(t) > 0 {
				cur.Content = append(cur.Content, TreeNodeContent{Text: string(t)})
			}
		}
	}
	root.Parent = nil // 断开哨兵，根元素即树顶
	return root, nil
}

// Child 返回第一个指定名的子元素，缺失返回 nil。
func (n *TreeNode) Child(name string) *TreeNode {
	for _, c := range n.Children {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// ChildrenOf 返回全部指定名的子元素。
func (n *TreeNode) ChildrenOf(name string) []*TreeNode {
	var out []*TreeNode
	for _, c := range n.Children {
		if c.Name == name {
			out = append(out, c)
		}
	}
	return out
}

// Attr 返回属性值，缺失返回空串。
func (n *TreeNode) Attr(name string) string { return n.Attrs[name] }

// Descendants 先序收集子树内全部指定名元素（不含 n 自身）。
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

// DeepText 拼接子树内全部文本。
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
