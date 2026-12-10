package owl

// TableData 为表格节点的单元格网格。Cells 按行组织，含合并跨度与表头标记。
type TableData struct {
	Rows  int      `json:"rows"` // 逻辑行数（含表头）
	Cols  int      `json:"cols"` // 逻辑列数
	Cells [][]Cell `json:"cells"`
}

// Cell 为单元格。RowSpan、ColSpan 的零值与 1 同义（不跨行、不跨列）。
type Cell struct {
	Text    string `json:"text,omitempty"`
	RowSpan int    `json:"rowspan,omitempty"` // 跨行数，缺省为 1
	ColSpan int    `json:"colspan,omitempty"` // 跨列数，缺省为 1
	Header  bool   `json:"header,omitempty"`  // 是否为表头单元格
	Style   *Style `json:"style,omitempty"`   // 单元格级样式，如 XLSX
	Attrs   Attrs  `json:"attrs,omitempty"`   // 单元格级补充信息，如公式缓存值
}
