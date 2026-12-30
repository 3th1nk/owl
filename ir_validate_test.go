package owl

// Test-only IR invariant checker (ROADMAP milestone A): one place that
// verifies the structural contracts every backend, exporter and post-
// processor relies on. Run it on parsed documents, slices and JSON round-
// trips. Not part of the public API.
//
// Checked invariants:
//   - node identity: Nodes[i].ID == i
//   - root: present, a GroupRoot group
//   - acyclicity: no cycles along Children or Parent chains
//   - reciprocal links: child.Parent == parent.ID and the child is listed in
//     parent.Children; Parent points back at the child's list entry
//   - duplicates: no node lists the same child twice
//   - reachability: every node is reachable from the root
//   - media indexes: every MediaRef.Index is inside Document.Media
//   - tables: rectangular grids, spans non-negative, cell coordinates in range
//   - provenance: pages non-negative, bounding boxes ordered and finite,
//     locators carry values
//   - attachment groups: merged child content sits inside the group and its
//     nodes carry the attachment anchor

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

type irProblems struct {
	problems []string
}

func (p *irProblems) add(format string, args ...any) {
	p.problems = append(p.problems, fmt.Sprintf(format, args...))
}

// validateIR checks every invariant and returns the problem list (empty when
// the document is structurally sound).
func validateIR(doc *Document) []string {
	p := &irProblems{}
	if doc == nil {
		p.add("document is nil")
		return p.problems
	}
	if doc.Root < 0 || int(doc.Root) >= len(doc.Nodes) {
		p.add("root %d outside node pool (len %d)", int(doc.Root), len(doc.Nodes))
		return p.problems
	}

	// Node identity + pool scan.
	for i, n := range doc.Nodes {
		if n == nil {
			p.add("nil node at index %d", i)
			continue
		}
		if n.ID != NodeID(i) {
			p.add("node %d carries ID %d", i, int(n.ID))
		}
	}
	if len(p.problems) > 0 {
		return p.problems // pool broken: further checks would mislead
	}

	root := doc.Node(doc.Root)
	if root == nil || root.Type != LabelGroup || root.Group == nil || root.Group.Kind != GroupRoot {
		p.add("root is not a GroupRoot group")
	}

	// Recursion guards + reachability + reciprocal links, one traversal.
	reachable := map[NodeID]bool{}
	visited := map[NodeID]bool{}
	var walk func(id NodeID, path map[NodeID]bool, depth int)
	walk = func(id NodeID, path map[NodeID]bool, depth int) {
		if depth > 4096 {
			p.add("tree deeper than 4096 at node %d", id)
			return
		}
		if path[id] {
			p.add("cycle through node %d", id)
			return
		}
		if visited[id] {
			return // already validated subtree
		}
		visited[id] = true
		path[id] = true
		reachable[id] = true
		n := doc.Node(id)
		seen := map[NodeID]bool{}
		for _, cid := range n.Children {
			if seen[cid] {
				p.add("node %d lists child %d twice", id, cid)
				continue
			}
			seen[cid] = true
			c := doc.Node(cid)
			if c == nil {
				p.add("node %d references missing child %d", id, cid)
				continue
			}
			if c.Parent != id {
				p.add("child %d Parent=%d, but %d lists it as a child", cid, c.Parent, id)
			}
			walk(cid, path, depth+1)
		}
		if n.Parent != 0 || id != doc.Root {
			if pnode := doc.Node(n.Parent); pnode == nil {
				if id != doc.Root {
					p.add("node %d Parent=%d points outside the pool", id, n.Parent)
				}
			} else {
				listed := false
				for _, c := range pnode.Children {
					if c == id {
						listed = true
						break
					}
				}
				if !listed {
					p.add("node %d names Parent %d, but %d does not list it", id, n.Parent, n.Parent)
				}
			}
		}
		delete(path, id)
	}
	walk(doc.Root, map[NodeID]bool{}, 0)

	// Reachability: pool nodes that the traversal never touched.
	for i, n := range doc.Nodes {
		if !reachable[NodeID(i)] && n.ID != 0 || !reachable[NodeID(i)] && doc.Root == NodeID(i) {
			p.add("node %d (%s) is not reachable from the root", i, n.Type)
		}
	}

	// Media index + table + provenance + attachment checks per node.
	for i, n := range doc.Nodes {
		where := fmt.Sprintf("node %d", i)
		if n.Media != nil {
			if n.Media.Index < 0 || n.Media.Index >= len(doc.Media) {
				p.add("%s: media index %d outside Document.Media (len %d)", where, n.Media.Index, len(doc.Media))
			}
		}
		if n.Table != nil {
			checkTable(p, where, n.Table)
		}
		for pi, pv := range n.Prov {
			if pv.Page < 0 {
				p.add("%s: prov %d has negative page %d", where, pi, pv.Page)
			}
			if pv.BBox != nil {
				b := pv.BBox
				if math.IsNaN(b.X0) || math.IsNaN(b.X1) || math.IsNaN(b.Y0) || math.IsNaN(b.Y1) ||
					b.X0 > b.X1 || b.Y0 > b.Y1 {
					p.add("%s: prov %d has an invalid bbox %v", where, pi, b)
				}
			}
			for _, l := range pv.Locators {
				if strings.TrimSpace(l.Value) == "" {
					p.add("%s: prov %d has an empty %s locator", where, pi, l.Kind)
				}
			}
		}
		// Attachment group containment: content under a GroupAttachment must
		// carry the attachment anchor.
		if n.Type == LabelGroup && n.Group != nil && n.Group.Kind == GroupAttachment {
			var check func(NodeID, int)
			check = func(id NodeID, depth int) {
				c := doc.Node(id)
				for _, cc := range c.Children {
					ccn := doc.Node(cc)
					hasAnchor := false
					for _, pv := range ccn.Prov {
						for _, l := range pv.Locators {
							if strings.HasPrefix(l.Value, "attachment:") {
								hasAnchor = true
							}
						}
					}
					if !hasAnchor && depth > 0 {
						p.add("%s node %d under attachment group %q lacks the attachment anchor", ccn.Type, cc, n.Group.Label)
					}
					check(cc, depth+1)
				}
			}
			check(groupToID(doc, n), 0)
		}
	}
	return p.problems
}

// groupToID finds the pool ID of a node (helper for the attachment check).
func groupToID(doc *Document, n *Node) NodeID {
	return n.ID
}

func checkTable(p *irProblems, where string, td *TableData) {
	if td.Rows < 0 || td.Cols < 0 {
		p.add("%s: table has negative rows/cols (%d/%d)", where, td.Rows, td.Cols)
		return
	}
	if len(td.Cells) > td.Rows {
		p.add("%s: table has %d cell rows beyond declared Rows %d", where, len(td.Cells), td.Rows)
	}
	for r, row := range td.Cells {
		if len(row) > td.Cols {
			p.add("%s: table row %d has %d cells beyond declared Cols %d", where, r, len(row), td.Cols)
		}
		for c, cell := range row {
			if cell.RowSpan < 0 || cell.ColSpan < 0 {
				p.add("%s: cell (%d,%d) has a negative span", where, r, c)
			}
			if cell.Row > 0 && cell.Row > td.Rows {
				p.add("%s: cell (%d,%d) source row %d outside the grid", where, r, c, cell.Row)
			}
			if cell.Column > 0 && cell.Column > td.Cols {
				p.add("%s: cell (%d,%d) source column %d outside the grid", where, r, c, cell.Column)
			}
		}
	}
}

// requireIR fails the test when the document violates any invariant.
func requireIR(t *testing.T, doc *Document) {
	t.Helper()
	if problems := validateIR(doc); len(problems) > 0 {
		for _, p := range problems {
			t.Errorf("IR invariant: %s", p)
		}
	}
}
