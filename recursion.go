package owl

// Attachment recursive parsing: when enabled via WithRecursion, container
// backends (EML/MSG/ZIP/MHTML) offer their attachments to
// parseAttachmentDocument, which sniffs the bytes and, for a supported
// format, parses a child IR and merges it into the parent document under a
// GroupAttachment subtree (the Tika-style flat embedding: one container IR,
// attachment content delimited by group nodes).

import (
	"context"
	"fmt"

	"github.com/3th1nk/owl/internal/detect"
)

// Shared-budget defaults for a whole parse task.
const (
	maxAttachmentFiles = 200       // parsed attachments per task
	maxAttachmentBytes = 256 << 20 // cumulative bytes of parsed attachments per task
	attachmentGroupFmt = "attachment:%s"
)

// recursionState is the task-shared budget counter threaded through nested
// parses via parseOptions (a pointer survives the per-document option copy).
type recursionState struct {
	depth int   // remaining recursion depth
	files int   // parsed attachment count
	bytes int64 // cumulative bytes of parsed attachments
}

// prefixedStore namespaces a child document's media refs under the parent
// store so same-named entries (e.g. every page's img-5.png) cannot collide.
type prefixedStore struct {
	inner  ResourceStore
	prefix string
}

func (s *prefixedStore) Put(ctx context.Context, name string, r ReadSeeker) (string, error) {
	return s.inner.Put(ctx, s.prefix+name, r)
}

// supportedAttachmentFormat reports whether a sniffed format has a backend
// worth recursing into (structured documents and text-family formats).
func supportedAttachmentFormat(f Format) bool {
	switch f {
	case FormatPDF, FormatDOCX, FormatXLSX, FormatXLSB, FormatPPTX,
		FormatDOC, FormatXLS, FormatPPT, FormatMSG, FormatZIP, FormatTAR, FormatEML, FormatMHTML,
		FormatEPUB, FormatODT, FormatODS, FormatODP, FormatOFD, FormatRTF,
		FormatHTML, FormatMarkdown, FormatText, FormatCSV, FormatTSV:
		return true
	}
	return false
}

// parseAttachmentDocument sniffs an attachment and, when recursion is enabled
// and budgeted, parses it into a child IR merged under parent. Returns false
// when the attachment stays plain media (recursion off, unsupported format,
// budget exhausted or child parse failed) — the caller keeps its media node.
func parseAttachmentDocument(ctx context.Context, doc *Document, parent NodeID, path string, data []byte, o parseOptions) bool {
	rs := o.recursion
	if rs == nil || len(data) == 0 {
		return false
	}
	clear, derr := prepareEncryptedOOXML(data, o.password)
	if derr != nil {
		o.diags.add("container.attachment_failed", SeverityWarning, 0,
			fmt.Sprintf("attachment parse failed, kept as media: %s: %v", path, derr))
		return false
	}
	data = clear
	format := Format(detect.Sniff(path, data))
	if !supportedAttachmentFormat(format) {
		o.diags.add("container.attachment_skipped", SeverityInfo, 0,
			"attachment format not parsed recursively: "+path)
		return false
	}
	if rs.depth <= 0 || rs.files >= maxAttachmentFiles || rs.bytes+int64(len(data)) > maxAttachmentBytes {
		o.diags.add("container.limit_exceeded", SeverityWarning, 0,
			fmt.Sprintf("attachment recursion budget exhausted (%d files, %d bytes); kept as media: %s",
				rs.files, rs.bytes, path))
		return false
	}
	if err := ctxErr(ctx); err != nil {
		return false
	}
	rs.depth--
	defer func() { rs.depth++ }() // siblings each get the full depth budget
	rs.files++
	rs.bytes += int64(len(data))

	childO := o
	childO.diags = &diagnosticSink{}
	childO.recursion = rs
	childO.store = &prefixedStore{inner: childO.store, prefix: fmt.Sprintf("att-%d/", rs.files)}
	childSrc := &Source{Name: path}
	child, err := parseSniffed(ctx, childSrc, data, childO)
	if err != nil {
		o.diags.add("container.attachment_failed", SeverityWarning, 0,
			fmt.Sprintf("attachment parse failed, kept as media: %s: %v", path, err))
		return false
	}
	mergeAttachmentDocument(doc, parent, child, path)
	o.diags.add("container.attachment_parsed", SeverityInfo, 0,
		fmt.Sprintf("attachment parsed recursively: %s (%s, %d nodes)", path, format, len(child.Nodes)-1))
	return true
}

// mergeAttachmentDocument folds a child IR into the parent document under an
// attachment group node: nodes are re-numbered into the parent pool, media
// entries are appended (refs stay store-resolved), pages are appended with
// child provenance offset accordingly, and the child's top-level nodes carry
// the attachment anchor so exports and chunks trace back to the container.
func mergeAttachmentDocument(doc *Document, parent NodeID, child *Document, path string) {
	pageOffset := len(doc.Pages)
	mediaOffset := len(doc.Media)
	doc.Media = append(doc.Media, child.Media...)
	doc.Pages = append(doc.Pages, child.Pages...)
	doc.Diagnostics = append(doc.Diagnostics, child.Diagnostics...)
	if doc.Ext == (Ext{}) {
		doc.Ext = child.Ext
	}

	groupID := doc.NewNode()
	g := doc.Node(groupID)
	g.Layer = LayerBody
	g.Type = LabelGroup
	g.Group = &Group{Kind: GroupAttachment, Label: path}
	g.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: fmt.Sprintf(attachmentGroupFmt, path)}}}}
	doc.AddChild(parent, groupID)

	idMap := make(map[NodeID]NodeID, len(child.Nodes))
	// First pass: allocate a parent node per child node (root excluded).
	for _, cn := range child.Nodes {
		if cn.ID == child.Root {
			continue
		}
		idMap[cn.ID] = doc.NewNode()
	}
	anchor := Locator{Kind: LocatorAnchor, Value: fmt.Sprintf(attachmentGroupFmt, path)}
	// Second pass: copy payloads; AddChild rebuilds the tree (Children lists
	// and Parent links), so they are reset here — setting Children explicitly
	// AND calling AddChild duplicates every entry. Top-level child nodes hang
	// off the attachment group (not the document root), so the group truly
	// contains the attachment content.
	for _, cn := range child.Nodes {
		nid, ok := idMap[cn.ID]
		if !ok {
			continue // child root
		}
		n := doc.Node(nid)
		*n = *cn
		n.ID = nid
		n.Parent = 0
		n.Children = nil
		// Media references shift by the parent's media offset.
		if n.Media != nil && n.Media.Index >= 0 {
			n.Media.Index += mediaOffset
		}
		// Provenance: page numbers shift by the parent's page offset; every
		// merged node gains the attachment anchor (chunks aggregate leaf-node
		// provenance, so the anchor must sit on content nodes too).
		for i := range n.Prov {
			if n.Prov[i].Page > 0 {
				n.Prov[i].Page += pageOffset
			}
			n.Prov[i].Locators = append([]Locator{anchor}, n.Prov[i].Locators...)
		}
		pid := groupID
		if cn.Parent != child.Root && cn.Parent != 0 {
			if mapped, ok := idMap[cn.Parent]; ok {
				pid = mapped
			}
		}
		doc.AddChild(pid, nid)
	}
}
