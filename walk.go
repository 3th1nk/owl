package owl

// Walk traverses document nodes depth-first from the root. fn is called for
// each node; returning false skips its subtree. Already visited nodes are not
// entered again.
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
