package ocr

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultLayoutProfile(t *testing.T) {
	p := defaultLayoutProfile()
	if p.InputSide != 800 || len(p.Labels) != 25 || p.OrderColumns != 2 || p.BoxFormat != "aabb" {
		t.Fatalf("unexpected V2 default: side=%d labels=%d order=%d box=%s", p.InputSide, len(p.Labels), p.OrderColumns, p.BoxFormat)
	}
	if p.Labels[0] != "abstract" || p.Labels[24] != "vision_footnote" {
		t.Fatalf("label order changed: %v...%v", p.Labels[0], p.Labels[24])
	}
	if p.DefaultThresh != 0.45 || p.PerClassThresh["abstract"] != 0.5 || p.PerClassThresh["text"] != 0.4 {
		t.Fatalf("unexpected thresholds: %v %v", p.DefaultThresh, p.PerClassThresh)
	}
	if profileCols(p) != 8 {
		t.Fatalf("V2 row width = %d, want 8", profileCols(p))
	}
}

func TestLoadLayoutProfile(t *testing.T) {
	dir := t.TempDir()

	// No manifest: embedded default.
	p, err := loadLayoutProfile(dir)
	if err != nil {
		t.Fatalf("missing manifest: %v", err)
	}
	if p.InputSide != 800 {
		t.Fatalf("missing manifest should yield the default profile")
	}

	// A PP-DocLayoutV3-style manifest: single reading-order column.
	v3 := `{
	  "input_side": 800,
	  "labels": ["abstract", "algorithm", "aside_text", "chart", "content", "display_formula", "doc_title", "figure_title", "footer", "footer_image", "footnote", "formula_number", "header", "header_image", "image", "inline_formula", "number", "paragraph_title", "reference", "reference_content", "seal", "table", "text", "vertical_text", "vision_footnote"],
	  "default_threshold": 0.45,
	  "box_format": "aabb",
	  "order_columns": 1
	}`
	v3Dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(v3Dir, "layout.json"), []byte(v3), 0644); err != nil {
		t.Fatal(err)
	}
	p, err = loadLayoutProfile(v3Dir)
	if err != nil {
		t.Fatalf("v3 manifest: %v", err)
	}
	if profileCols(p) != 7 {
		t.Fatalf("v3 row width = %d, want 7", profileCols(p))
	}

	// A complete quad-generation manifest.
	quad := `{
	  "input_side": 1024,
	  "labels": ["text", "table", "figure"],
	  "default_threshold": 0.4,
	  "per_class_threshold": {"table": 0.35},
	  "box_format": "quad",
	  "order_columns": 2
	}`
	quadDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(quadDir, "layout.json"), []byte(quad), 0644); err != nil {
		t.Fatal(err)
	}
	p, err = loadLayoutProfile(quadDir)
	if err != nil {
		t.Fatalf("quad manifest: %v", err)
	}
	if p.InputSide != 1024 || p.BoxFormat != "quad" || profileCols(p) != 14 {
		t.Fatalf("quad profile misparsed: %+v cols=%d", p, profileCols(p))
	}

	// A PP-DocLayoutV4-style manifest: raw query outputs, order decoded host-side.
	detr := `{
	  "input_side": 800,
	  "labels": ["text", "table"],
	  "default_threshold": 0.5,
	  "box_format": "detr",
	  "order_columns": 0
	}`
	detrDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(detrDir, "layout.json"), []byte(detr), 0644); err != nil {
		t.Fatal(err)
	}
	p, err = loadLayoutProfile(detrDir)
	if err != nil {
		t.Fatalf("detr manifest: %v", err)
	}
	if p.BoxFormat != "detr" || profileCols(p) != 10 {
		t.Fatalf("detr profile misparsed: %+v cols=%d", p, profileCols(p))
	}

	// Typos must fail loudly instead of silently keeping defaults.
	for name, bad := range map[string]string{
		"unknown field":      `{"input_side": 800, "labels": ["a"], "default_threshold": 0.4, "box_format": "aabb", "order_columns": 2, "side": 800}`,
		"bad box format":     `{"input_side": 800, "labels": ["a"], "default_threshold": 0.4, "box_format": "polygon", "order_columns": 2}`,
		"bad threshold":      `{"input_side": 800, "labels": ["a"], "default_threshold": 1.4, "box_format": "aabb", "order_columns": 2}`,
		"no labels":          `{"input_side": 800, "labels": [], "default_threshold": 0.4, "box_format": "aabb", "order_columns": 2}`,
		"bad order cols":     `{"input_side": 800, "labels": ["a"], "default_threshold": 0.4, "box_format": "aabb", "order_columns": 3}`,
		"detr order columns": `{"input_side": 800, "labels": ["a"], "default_threshold": 0.4, "box_format": "detr", "order_columns": 2}`,
	} {
		badDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(badDir, "layout.json"), []byte(bad), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := loadLayoutProfile(badDir); err == nil {
			t.Fatalf("%s: expected an error", name)
		}
	}
}

func TestParseLayoutRowsAABB(t *testing.T) {
	p := defaultLayoutProfile()
	// Row 0: text (class 22, threshold 0.4) above threshold.
	// Row 1: abstract (class 0, threshold 0.5) below threshold -> dropped.
	// Row 2: class id out of range -> dropped.
	dets := []float32{
		22, 0.7, 10, 20, 110, 120, 3, 1,
		0, 0.49, 5, 5, 50, 50, 0, 0,
		99, 0.9, 1, 2, 3, 4, 0, 0,
	}
	regions := parseLayoutRows(dets, p)
	if len(regions) != 1 {
		t.Fatalf("got %d regions, want 1", len(regions))
	}
	r := regions[0]
	if r.Class != "text" || r.Score != float64(float32(0.7)) || r.OrderA != 3 || r.OrderB != 1 {
		t.Fatalf("unexpected region: %+v", r)
	}
	if r.Box != ([4]float64{10, 20, 110, 120}) || r.Poly != ([4][2]float64{}) {
		t.Fatalf("unexpected geometry: %+v", r)
	}
}

func TestParseLayoutRowsQuad(t *testing.T) {
	p := defaultLayoutProfile()
	p.BoxFormat = "quad"
	// text region: center (60,60), corners relative: (+-50,+-10) -> tilted band.
	dets := []float32{
		22, 0.8, 60, 60, -50, -10, 50, -10, 50, 10, -50, 10, 7, 2,
	}
	regions := parseLayoutRows(dets, p)
	if len(regions) != 1 {
		t.Fatalf("got %d regions, want 1", len(regions))
	}
	r := regions[0]
	wantPoly := [4][2]float64{{10, 50}, {110, 50}, {110, 70}, {10, 70}}
	if r.Poly != wantPoly {
		t.Fatalf("poly = %v, want %v", r.Poly, wantPoly)
	}
	if r.Box != ([4]float64{10, 50, 110, 70}) {
		t.Fatalf("AABB = %v", r.Box)
	}
	if r.OrderA != 7 || r.OrderB != 2 {
		t.Fatalf("order keys = %v/%v", r.OrderA, r.OrderB)
	}
}
