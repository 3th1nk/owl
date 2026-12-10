package owl

// Walk 从根开始深度优先遍历文档节点。fn 对每个节点调用，
// 返回 false 时跳过其子树。已访问的节点不重复进入。
func Walk(doc *Document, fn func(n *Node) bool) {
	walkFrom(doc, doc.Root, map[NodeID]bool{}, fn)
}

func walkFrom(doc *Document, id NodeID, seen map[NodeID]bool, fn func(n *Node) bool) {
	if seen[id] {
		return
	}
	seen[id] = true
	n := doc.Node(id)
	if n == nil {
		return
	}
	if !fn(n) {
		return
	}
	for _, c := range n.Children {
		walkFrom(doc, c, seen, fn)
	}
}
