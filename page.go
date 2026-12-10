package owl

// Page 为分页格式的单页事实。仅分页格式（PDF、DOCX、PPTX）填写。
type Page struct {
	Width    float64 `json:"width"`              // 页宽，单位 pt
	Height   float64 `json:"height"`             // 页高，单位 pt
	Rotation int     `json:"rotation,omitempty"` // 顺时针旋转角度，0 表示无旋转
}
