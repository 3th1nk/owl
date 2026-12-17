package owl

// TableData 为表格节点的单元格网格。Cells 按行组织，含合并跨度与表头标记。
type TableData struct {
	Rows  int      `json:"rows"` // 逻辑行数（含表头）
	Cols  int      `json:"cols"` // 逻辑列数
	Cells [][]Cell `json:"cells"`
}

// Border 为单元格单边边框，线型对齐 OOXML w:tcBorders/w:val 与 ODF
// fo:border；长度单位 pt，颜色 "#RRGGBB"。
type Border struct {
	Style string  `json:"style,omitempty"` // single/double/dashed/dotted/wave/none 等
	Width float64 `json:"width,omitempty"` // pt
	Color string  `json:"color,omitempty"` // #RRGGBB
}

// CellBorders 为单元格边框（各边 nil 表示该边未提供）。
type CellBorders struct {
	Top          *Border `json:"top,omitempty"`
	Right        *Border `json:"right,omitempty"`
	Bottom       *Border `json:"bottom,omitempty"`
	Left         *Border `json:"left,omitempty"`
	DiagonalDown *Border `json:"diagonal_down,omitempty"` // OOXML tl2br / Excel diagonalDown
	DiagonalUp   *Border `json:"diagonal_up,omitempty"`   // OOXML tr2bl / Excel diagonalUp
}

// Cell.VAlign 的取值，对齐 ODF style:vertical-align / XLSX alignment
// vertical（OOXML w:vAlign 的 center 统一记为 middle）；空串表示未指定。
const (
	VAlignTop    = "top"
	VAlignMiddle = "middle"
	VAlignBottom = "bottom"
)

// Cell 为单元格。RowSpan、ColSpan 的零值与 1 同义（不跨行、不跨列）。
// 字段按标准表格/电子表格单元格属性设计：几何（跨度/表头）、排版
// （Style 承载字体与水平对齐 Align，VAlign/Wrap/Background/Borders
// 对齐 OOXML w:tcPr、ODF table-cell、XLSX alignment/border/fill）与
// 内容语义（Formula/Value/NumberFormat/Links/Comment 对齐电子表格与
// 富表格单元格模型）。
type Cell struct {
	Text    string `json:"text,omitempty"`
	RowSpan int    `json:"rowspan,omitempty"` // 跨行数，缺省为 1
	ColSpan int    `json:"colspan,omitempty"` // 跨列数，缺省为 1
	Header  bool   `json:"header,omitempty"`  // 是否为表头单元格

	Style         *Style       `json:"style,omitempty"`          // 单元格文本样式（字体 + Style.Align 水平对齐）
	VAlign        string       `json:"valign,omitempty"`         // 垂直对齐，见 VAlign* 常量
	Wrap          bool         `json:"wrap,omitempty"`           // 自动换行（OOXML w:noWrap 取反 / XLSX wrapText）
	Background    string       `json:"background,omitempty"`     // 底纹/填充色 #RRGGBB（OOXML w:shd fill / XLSX fill / ODF fo:background-color）
	Borders       *CellBorders `json:"borders,omitempty"`        // 四边与对角线边框
	Formula       string       `json:"formula,omitempty"`        // 公式原文（OOXML f / ODF table:formula）
	Value         string       `json:"value,omitempty"`          // 原始值文本，未经数字格式渲染（OOXML v / ODF office:value*）
	NumberFormat  string       `json:"number_format,omitempty"`  // 数字格式代码（OOXML numFmt formatCode / ODF data-style）
	Links         []string     `json:"links,omitempty"`          // 超链接目标（OOXML w:hyperlink / ODF text:a / XLSX hyperlink）
	Comment       string       `json:"comment,omitempty"`        // 批注文本
	CommentAuthor string       `json:"comment_author,omitempty"` // 批注作者

	Attrs Attrs `json:"attrs,omitempty"` // 格式特有补充信息

	// NestedTables 为格内嵌套表格（真嵌套语义，docling 同款：格为富
	// 容器持有子表；DOCX 格内 w:tbl 来源）。Text 不含嵌套表内容，
	// 消费方按需组合。
	NestedTables []*TableData `json:"nested_tables,omitempty"`
}
