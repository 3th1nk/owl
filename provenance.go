package owl

// Provenance 为节点的溯源信息，容纳页码、页内矩形、文本偏移与格式内定位符，
// 后端按自身能力填写。切片存在多个元素表示节点内容分布在多处。
type Provenance struct {
	Page     int       `json:"page,omitempty"`   // 页码，从 1 开始；不分页格式为 0
	BBox     *Rect     `json:"bbox,omitempty"`   // 页内矩形，坐标原点在左上角
	Offset   int       `json:"offset,omitempty"` // 在源文本流中的起始偏移
	Length   int       `json:"length,omitempty"` // 源文本流中的长度
	Locators []Locator `json:"locators,omitempty"`
}

// Rect 为页内矩形，单位 pt。
type Rect struct {
	X0 float64 `json:"x0"`
	Y0 float64 `json:"y0"`
	X1 float64 `json:"x1"`
	Y1 float64 `json:"y1"`
}

// LocatorKind 为格式内定位符的类型，开放枚举。
type LocatorKind string

// 内置的定位符类型。
const (
	LocatorSheet  LocatorKind = "sheet"  // 值为工作表名
	LocatorRange  LocatorKind = "range"  // 值为单元格范围，如 "A1:D4"
	LocatorLine   LocatorKind = "line"   // 值为行号或行范围，如 "12" 或 "12-15"
	LocatorDOM    LocatorKind = "dom"    // 值为 DOM 路径
	LocatorAnchor LocatorKind = "anchor" // 值为格式内置锚点，如 DOCX 书签
)

// Locator 为格式内的定位符，与页码矩形无关的另一套定位体系。
type Locator struct {
	Kind  LocatorKind `json:"kind"`
	Value string      `json:"value"`
}
