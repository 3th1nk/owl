package owl

// SchemaVersion 为 IR 结构版本号，发生破坏性变更时递增。
const SchemaVersion = 1

// Document 为解析结果：节点树 + 页面事实 + 媒体索引 + 格式扩展。
type Document struct {
	Schema int     `json:"schema"`          // 取 SchemaVersion
	Source Source  `json:"source"`          // 文件名、MIME、大小、摘要
	Format Format  `json:"format"`          // 实际使用的后端标识
	Root   NodeID  `json:"root"`            // 根节点，虚拟容器
	Nodes  []*Node `json:"nodes"`           // 节点池，下标即 NodeID
	Pages  []Page  `json:"pages,omitempty"` // 仅分页格式填写
	Media  []Media `json:"media,omitempty"` // 图片与附件的元数据
	Ext    Ext     `json:"ext,omitempty"`   // 格式专属扩展，仅对应后端填写
}

// Node 返回节点池中下标为 id 的节点，越界时返回 nil。
func (d *Document) Node(id NodeID) *Node {
	if id < 0 || int(id) >= len(d.Nodes) {
		return nil
	}
	return d.Nodes[id]
}

// NewNode 追加一个空节点到节点池并返回其 ID。
func (d *Document) NewNode() NodeID {
	d.Nodes = append(d.Nodes, &Node{ID: NodeID(len(d.Nodes))})
	return NodeID(len(d.Nodes) - 1)
}

// AddChild 把 child 追加为 parent 的子节点，并回填 child 的 Parent 与 ID 字段。
func (d *Document) AddChild(parent, child NodeID) {
	p, c := d.Node(parent), d.Node(child)
	if p == nil || c == nil {
		return
	}
	c.ID, c.Parent = child, parent
	p.Children = append(p.Children, child)
}

// Ext 按格式分槽存放专属扩展，只有对应后端填写对应槽。
type Ext struct {
	PDF      *PDFExt      `json:"pdf,omitempty"`
	Workbook *WorkbookExt `json:"workbook,omitempty"`
	Slides   *SlidesExt   `json:"slides,omitempty"`
}

// PDFExt 为 PDF 专属扩展槽。
type PDFExt struct{}

// WorkbookExt 为电子表格专属扩展槽。
type WorkbookExt struct{}

// SlidesExt 为演示文稿专属扩展槽。
type SlidesExt struct{}
