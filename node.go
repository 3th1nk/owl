package owl

// NodeID 为节点在 Document.Nodes 节点池中的下标。ID 一经分配不变，
// 删除节点不回收下标；根节点的 Parent 指向自身，表示无父节点。
type NodeID int

// Layer 标记节点所属的内容层。空值表示未标注，按正文理解。
type Layer string

// 内置的内容层。
const (
	LayerBody       Layer = "body"       // 正文
	LayerFurniture  Layer = "furniture"  // 页面家具：页眉、页脚、页码
	LayerBackground Layer = "background" // 背景层：水印等
	LayerInvisible  Layer = "invisible"  // 隐藏文本：如扫描件自带的 OCR 文本层
	LayerNotes      Layer = "notes"      // 备注：批注、演讲者备注
)

// GroupKind 为容器节点的语义。
type GroupKind string

// 内置的容器语义。
const (
	GroupRoot    GroupKind = "root"    // 根虚拟容器
	GroupList    GroupKind = "list"    // 列表，子节点为列表项
	GroupSheet   GroupKind = "sheet"   // 电子表格工作表
	GroupSlide   GroupKind = "slide"   // 幻灯片
	GroupChapter GroupKind = "chapter" // 章节等逻辑分组
)

// Group 为容器节点的语义信息。
type Group struct {
	Kind  GroupKind `json:"kind"`
	Label string    `json:"label,omitempty"` // 容器名称，如工作表名
}

// Style 为节点文本的排版样式，字段与取值对齐主流文档规范（OOXML
// w:rPr/w:pPr、ODF style:text-properties/paragraph-properties、RTF
// 字符/段落属性、XLSX font/alignment），供后续后端填全而不变更契约。
// 零值表示未提供或未指定；长度单位统一为 pt；颜色统一为 "#RRGGBB"。
// 指针为 nil 表示该格式未提供任何样式信息。
type Style struct {
	FontName  string  `json:"font_name,omitempty"`
	FontSize  float64 `json:"font_size,omitempty"` // 单位 pt
	Bold      bool    `json:"bold,omitempty"`
	Italic    bool    `json:"italic,omitempty"`
	Underline string  `json:"underline,omitempty"`  // 下划线线型，见 Underline* 常量
	Strike    bool    `json:"strike,omitempty"`     // 删除线（OOXML w:strike / ODF text-line-through-style）
	VertAlign string  `json:"vert_align,omitempty"` // 上标/下标，见 VertAlign* 常量（OOXML w:vertAlign）
	Color     string  `json:"color,omitempty"`      // 前景色 #RRGGBB（OOXML w:color / ODF fo:color）
	Highlight string  `json:"highlight,omitempty"`  // 文本高亮/底纹 #RRGGBB（OOXML w:highlight/w:shd fill / ODF fo:background-color）
	Align     string  `json:"align,omitempty"`      // 水平对齐，见 Align* 常量（OOXML w:jc / ODF fo:text-align）
}

// Style.Underline 的取值，对齐 OOXML w:u@w:val 与 ODF
// style:text-underline-style 的常用线型；空串表示未指定。
const (
	UnderlineNone   = "none"
	UnderlineSingle = "single"
	UnderlineDouble = "double"
	UnderlineDotted = "dotted"
	UnderlineDashed = "dashed"
	UnderlineWave   = "wave"
)

// Style.VertAlign 的取值，对齐 OOXML w:vertAlign（ST_VerticalAlignRun）；
// 空串与 VertAlignBaseline 均表示基线对齐。
const (
	VertAlignBaseline    = "baseline"
	VertAlignSuperscript = "superscript"
	VertAlignSubscript   = "subscript"
)

// Style.Align 的取值，对齐 OOXML w:jc 与 ODF fo:text-align；
// 空串表示未指定。
const (
	AlignStart      = "start"
	AlignEnd        = "end"
	AlignLeft       = "left"
	AlignCenter     = "center"
	AlignRight      = "right"
	AlignJustify    = "justify"
	AlignDistribute = "distribute"
)

// Attrs 携带格式特有的补充信息，键名须带命名空间前缀，如 "md.link"。
type Attrs map[string]any

// Node 为树上的通用节点：所有类型共用一组字段，类型专属内容放扩展字段。
// 空值语义：指针为 nil、切片为 nil 表示"该格式不具备此能力"；
// 非 nil 的空集合表示"具备但此处恰好为空"。
type Node struct {
	ID       NodeID   `json:"id"`   // 节点池下标，文档内稳定
	Type     Label    `json:"type"` // 语义类型，见 Label
	Layer    Layer    `json:"layer,omitempty"`
	Parent   NodeID   `json:"parent,omitempty"`
	Children []NodeID `json:"children,omitempty"`

	Text  string       `json:"text,omitempty"`  // 文本类节点的纯文本
	Links []string     `json:"links,omitempty"` // 超链接目标（按文档序去重；OOXML w:hyperlink / ODF text:a / HTML a@href）
	Level int          `json:"level,omitempty"` // 标题层级，非标题为 0
	Group *Group       `json:"group,omitempty"` // 容器语义，仅 group 节点填写
	Table *TableData   `json:"table,omitempty"` // 单元格网格，仅 table 节点填写
	Media *MediaRef    `json:"media,omitempty"` // 图片或附件的引用，二进制不入 IR
	Style *Style       `json:"style,omitempty"` // 排版样式，供下游二次判定
	Prov  []Provenance `json:"prov,omitempty"`  // 溯源，按后端能力填写
	Attrs Attrs        `json:"attrs,omitempty"` // 格式特有补充信息
}
