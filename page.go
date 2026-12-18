package owl

// Page holds per-page facts for paginated formats; filled only for paginated
// formats (PDF, DOCX, PPTX).
type Page struct {
	Width    float64 `json:"width"`              // page width in pt
	Height   float64 `json:"height"`             // page height in pt
	Rotation int     `json:"rotation,omitempty"` // clockwise rotation in degrees; 0 means no rotation
}
