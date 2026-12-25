package ocr

// Layout model manifest: the optional layout.json beside layout.onnx describes
// the per-model contract (input side, label table, per-class thresholds, box
// schema) so newer upstream layout generations (PP-DocLayoutV3/V4) can be
// adopted as directory options without code changes. A directory without
// layout.json means the embedded PP-DocLayoutV2 profile.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/3th1nk/owl"
	"github.com/3th1nk/owl/internal/ocr/infer"
)

// layoutProfile is one layout model generation's inference contract. All
// fields are required in a manifest except per_class_threshold; class ids in
// the model output are row indices into Labels, and per-class thresholds are
// keyed by class name.
type layoutProfile struct {
	InputSide      int                `json:"input_side"`
	Labels         []string           `json:"labels"`
	DefaultThresh  float64            `json:"default_threshold"`
	PerClassThresh map[string]float64 `json:"per_class_threshold,omitempty"`
	BoxFormat      string             `json:"box_format"`    // "aabb" | "quad" | "detr"
	OrderColumns   int                `json:"order_columns"` // trailing reading-order columns: 0, 1 (single key) or 2 (dual keys)
}

// defaultLayoutProfile is the embedded PP-DocLayoutV2 contract: 25 classes in
// inference.yml original order, MinerU default thresholds, [cid, score, x1, y1,
// x2, y2, orderA, orderB] rows.
func defaultLayoutProfile() layoutProfile {
	return layoutProfile{
		InputSide: 800,
		Labels: []string{
			"abstract", "algorithm", "aside_text", "chart", "content", "display_formula",
			"doc_title", "figure_title", "footer", "footer_image", "footnote", "formula_number",
			"header", "header_image", "image", "inline_formula", "number", "paragraph_title",
			"reference", "reference_content", "seal", "table", "text", "vertical_text",
			"vision_footnote",
		},
		DefaultThresh: 0.45,
		PerClassThresh: map[string]float64{
			"abstract": 0.5, "display_formula": 0.4, "doc_title": 0.4,
			"paragraph_title": 0.4, "text": 0.4, "vertical_text": 0.4,
		},
		BoxFormat:    "aabb",
		OrderColumns: 2,
	}
}

// loadLayoutProfile reads layout.json from the model directory; a missing
// file yields the embedded PP-DocLayoutV2 default. Decoding is strict (all
// fields required, unknown fields rejected) so manifest typos fail loudly
// instead of silently falling back to the default contract.
func loadLayoutProfile(dir string) (layoutProfile, error) {
	if dir == "" {
		return defaultLayoutProfile(), nil
	}
	data, err := os.ReadFile(filepath.Join(dir, "layout.json"))
	if os.IsNotExist(err) {
		return defaultLayoutProfile(), nil
	}
	if err != nil {
		return layoutProfile{}, fmt.Errorf("ocr: layout manifest: %w", err)
	}
	var p layoutProfile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return layoutProfile{}, fmt.Errorf("ocr: layout manifest: %w", err)
	}
	if err := p.validate(); err != nil {
		return layoutProfile{}, fmt.Errorf("ocr: layout manifest: %w", err)
	}
	return p, nil
}

func (p *layoutProfile) validate() error {
	if p.InputSide <= 0 {
		return fmt.Errorf("input_side must be positive")
	}
	if len(p.Labels) == 0 {
		return fmt.Errorf("labels must not be empty")
	}
	if p.DefaultThresh < 0 || p.DefaultThresh >= 1 {
		return fmt.Errorf("default_threshold must be in [0,1)")
	}
	for name, t := range p.PerClassThresh {
		if t < 0 || t >= 1 {
			return fmt.Errorf("per_class_threshold[%s] must be in [0,1)", name)
		}
	}
	switch p.BoxFormat {
	case "aabb", "quad", "detr":
	default:
		return fmt.Errorf(`box_format must be "aabb", "quad" or "detr"`)
	}
	if p.OrderColumns < 0 || p.OrderColumns > 2 {
		return fmt.Errorf("order_columns must be 0, 1 or 2")
	}
	if p.BoxFormat == "detr" && p.OrderColumns != 0 {
		return fmt.Errorf(`order_columns must be 0 for box_format "detr": the reading order is decoded from the relation outputs`)
	}
	return nil
}

// profileCols returns the detection row width implied by the profile:
// [class_id, score, box..., order columns...].
func profileCols(p layoutProfile) int {
	cols := 2 + 4
	switch p.BoxFormat {
	case "quad":
		cols = 2 + 10
	case "detr":
		cols = 2 + 8
	}
	return cols + p.OrderColumns
}

// validateProfileGraph checks the manifest against the actual ONNX graph
// declaration: the PP-DocLayout input family (im_shape/image/scale_factor),
// at least one detection output (further outputs, e.g. keep-count tensors,
// are ignored like the pre-manifest reader did), and a row width matching the
// box schema when the output's last dimension is declared (dynamic dims pass).
func validateProfileGraph(m *infer.Model, p layoutProfile) error {
	if m.NumInputs() != 3 {
		return fmt.Errorf("expected 3 inputs (im_shape/image/scale_factor), got %d", m.NumInputs())
	}
	if m.NumOutputs() < 1 {
		return fmt.Errorf("expected at least 1 output, got %d", m.NumOutputs())
	}
	want := profileCols(p)
	if dims := m.OutputDims(0); len(dims) > 0 {
		if last := dims[len(dims)-1]; last > 0 && last != want {
			return fmt.Errorf("output row width %d does not match the manifest schema (%d columns)", last, want)
		}
	}
	if p.BoxFormat == "detr" {
		return validateDETRGraph(m)
	}
	return nil
}

// parseLayoutRows decodes the flat detection output into regions per the
// profile schema. Rows below the class threshold and rows with an out-of-range
// class id are dropped. quad rows hold [cid, score, cx, cy, dx1, dy1, ...,
// dx4, dy4]: the four corners are reconstructed relative to the center and
// Box is set to their AABB.
func parseLayoutRows(dets []float32, p layoutProfile) []owl.LayoutRegion {
	cols := profileCols(p)
	if cols == 0 {
		return nil
	}
	rows := len(dets) / cols
	out := make([]owl.LayoutRegion, 0, 32)
	for i := 0; i < rows; i++ {
		row := dets[i*cols : i*cols+cols]
		cid := int(row[0])
		if cid < 0 || cid >= len(p.Labels) {
			continue
		}
		score := float64(row[1])
		class := p.Labels[cid]
		th := p.DefaultThresh
		if t, ok := p.PerClassThresh[class]; ok {
			th = t
		}
		if score < th {
			continue
		}
		reg := owl.LayoutRegion{Class: class, Score: score}
		o := 2
		if p.BoxFormat == "quad" {
			cx, cy := float64(row[2]), float64(row[3])
			for k := 0; k < 4; k++ {
				reg.Poly[k][0] = cx + float64(row[4+2*k])
				reg.Poly[k][1] = cy + float64(row[5+2*k])
			}
			reg.Box = aabbOfPoly(reg.Poly)
			o = 12
		} else {
			reg.Box = [4]float64{float64(row[2]), float64(row[3]), float64(row[4]), float64(row[5])}
			o = 6
		}
		if p.OrderColumns > 0 {
			reg.OrderA = float64(row[o])
			if p.OrderColumns > 1 {
				reg.OrderB = float64(row[o+1])
			}
		}
		out = append(out, reg)
	}
	return out
}

// aabbOfPoly returns the axis-aligned bounding box of four points.
func aabbOfPoly(q [4][2]float64) [4]float64 {
	minx, miny, maxx, maxy := q[0][0], q[0][1], q[0][0], q[0][1]
	for _, pt := range q[1:] {
		if pt[0] < minx {
			minx = pt[0]
		}
		if pt[0] > maxx {
			maxx = pt[0]
		}
		if pt[1] < miny {
			miny = pt[1]
		}
		if pt[1] > maxy {
			maxy = pt[1]
		}
	}
	return [4]float64{minx, miny, maxx, maxy}
}
